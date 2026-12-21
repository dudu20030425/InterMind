//go:build integration

package interviewpersistence_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	httpReport "ai-eino-interview-agent/api/handler/interview"
	api "ai-eino-interview-agent/api/model/mianshi"
	entry "ai-eino-interview-agent/chatApp/agent_service/evaluation"
	"ai-eino-interview-agent/chatApp/agent_service/reporting"
	"ai-eino-interview-agent/internal/model"
	"ai-eino-interview-agent/internal/mq"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	"github.com/cloudwego/hertz/pkg/app"
)

// Legacy model generation is controlled, but its actual unified Entry and
// original report tables/cache are exercised through BOTH HTTP and MQ.
func ciStoredLegacyEntry(t *testing.T, d *ciDatabase, mode repo.ReportDeploymentMode) (*entry.Entry, *atomic.Int32, *ciReportModel) {
	t.Helper()
	g, e := reporting.NewGormStoreWithMode(d.db, mode)
	g = ok(t, g, e)
	calls, m := &atomic.Int32{}, &ciReportModel{}
	s, e := entry.NewEntry(g, m.factory, func(ctx context.Context, u uint, r uint64) (*api.GetMianshiEvaluationResponse, error) {
		calls.Add(1)
		v := &model.InterviewEvaluation{UserID: u, ReportID: r, Comment: "legacy summary", Score: 80, Dimensions: []*model.EvaluationDimension{{DimensionName: "legacy", Evaluation: "legacy analysis", Score: 80}}}
		if e := d.db.WithContext(ctx).Create(v).Error; e != nil {
			return nil, e
		}
		return &api.GetMianshiEvaluationResponse{Comment: v.Comment, Dimensions: []*api.MianshiEvaluationDimension{{DimensionName: "legacy", Evaluation: "legacy analysis", Score: 80}}}, nil
	}, func(ctx context.Context, u uint, r uint64) (*model.AnswerReport, error) {
		calls.Add(1)
		v := &model.AnswerReport{UserID: u, ReportID: r, Records: []*model.AnswerRecordItem{{Order: 1, Content: "legacy question", Comment: &model.AnswerRecordComment{Score: 80}}}}
		return v, d.db.WithContext(ctx).Create(v).Error
	})
	return ok(t, s, e), calls, m
}
func ciReportHTTP(t *testing.T, e *entry.Entry, user uint, report uint64, answers bool) int {
	t.Helper()
	c := app.NewContext(0)
	c.Set("user_id", user)
	c.Request.SetMethod("GET")
	c.Request.SetRequestURI(fmt.Sprintf("/?report_id=%d", report))
	h := httpReport.ReportEndpoints{Reports: e}
	if answers {
		h.Answers(context.Background(), c)
	} else {
		h.Summary(context.Background(), c)
	}
	return c.Response.StatusCode()
}
func TestCIMySQLDeploymentHTTPMQ(t *testing.T) {
	for _, mode := range []repo.ReportDeploymentMode{repo.ReportsLegacyOnly, repo.ReportsMixed} {
		t.Run(string(mode), func(t *testing.T) {
			d := ciDB(t, mode == repo.ReportsMixed)
			k := ciParent(t, d.db, 0)
			e, calls, m := ciStoredLegacyEntry(t, d, mode)
			if ciReportHTTP(t, e, 7, k.ReportID, false) != 200 || ciReportHTTP(t, e, 7, k.ReportID, true) != 200 {
				t.Fatal("owned HTTP on-demand legacy report failed")
			}
			consumer := mq.NewConsumerHandlerWithReports(entryJobs{e})
			for repeat := 0; repeat < 2; repeat++ {
				for _, kind := range []mq.MessageType{mq.MessageTypeEvaluationReport, mq.MessageTypeTopicEvaluation} {
					if err := consumer.HandleMessage(context.Background(), &mq.Message{Type: kind, Payload: map[string]interface{}{"user_id": uint64(7), "report_id": k.ReportID}}); err != nil {
						t.Fatal(err)
					}
				}
			}
			if calls.Load() != 2 || m.calls.Load() != 0 || ciCount(t, d.db, "interview_evaluation") != 1 || ciCount(t, d.db, "answer_report") != 1 {
				t.Fatal("cache or unified mode gate bypassed")
			}
			if ciReportHTTP(t, e, 8, k.ReportID, false) == 200 || ciReportHTTP(t, e, 8, k.ReportID, true) == 200 {
				t.Fatal("cross-user HTTP accepted")
			}
			if err := consumer.HandleMessage(context.Background(), &mq.Message{Type: mq.MessageTypeEvaluationReport, Payload: map[string]interface{}{"user_id": uint64(8), "report_id": k.ReportID}}); err == nil {
				t.Fatal("cross-user MQ accepted")
			}
			t.Logf("PASS %s actual HTTP+MQ Entry, 2 on-demand callbacks then cache-only, cross-user refused", mode)
		})
	}
}
func TestCIMySQLDeploymentConflicts(t *testing.T) {
	for _, name := range []string{"mixed_missing", "mixed_partial", "mixed_missing_final_fk", "legacy_partial", "legacy_tables_even_empty", "existing_sessions", "structured_cache_other_user", "non_missing_sql_error", "canceled"} {
		t.Run(name, func(t *testing.T) {
			d := ciDB(t, false)
			k := ciParent(t, d.db, 0)
			mode := repo.ReportsLegacyOnly
			switch name {
			case "mixed_missing":
				mode = repo.ReportsMixed
			case "mixed_partial":
				mode = repo.ReportsMixed
				ciSQL(t, d.db, ciMigration(t, "up")[0])
			case "mixed_missing_final_fk":
				mode = repo.ReportsMixed
				statements := ciMigration(t, "up")
				for _, s := range statements[:len(statements)-1] {
					ciSQL(t, d.db, s)
				}
			case "legacy_partial":
				ciSQL(t, d.db, ciMigration(t, "up")[0])
			case "legacy_tables_even_empty":
				ciMigrate(t, d.db, "up")
			case "existing_sessions":
				ciMigrate(t, d.db, "up")
				_ = ciHarnessAt(t, d, 1, 2)
			case "structured_cache_other_user":
				v := model.InterviewEvaluation{UserID: 8, ReportID: k.ReportID + 100, Deleted: 1, Dimensions: []*model.EvaluationDimension{{DimensionName: "marker", Optimization01: json.RawMessage(`{"schema_version":1}`)}}}
				if e := d.db.Create(&v).Error; e != nil {
					t.Fatal(e)
				}
			case "non_missing_sql_error":
				ciSQL(t, d.db, "ALTER TABLE answer_report DROP COLUMN records")
			}
			e, calls, _ := ciStoredLegacyEntry(t, d, mode)
			ctx := context.Background()
			if name == "canceled" {
				c, cancel := context.WithCancel(ctx)
				cancel()
				ctx = c
			}
			if _, err := e.Summary(ctx, 7, k.ReportID); err == nil || calls.Load() != 0 {
				t.Fatal("unsafe summary fallback", err)
			}
			if _, err := e.Answers(ctx, 7, k.ReportID); err == nil || calls.Load() != 0 {
				t.Fatal("unsafe answers fallback", err)
			}
		})
	}
}
func TestCIMySQLMixedStructuredGate(t *testing.T) {
	x := ciHarnessNew(t, 1, 2)
	e, calls, m := ciStoredLegacyEntry(t, x.database, repo.ReportsMixed)
	if ciReportHTTP(t, e, 7, x.k.ReportID, false) == 200 || m.calls.Load() != 0 || calls.Load() != 0 {
		t.Fatal("unready mixed report reached model/legacy")
	}
	x.assess(t, 1)
	x.finish(t)
	for i := 0; i < 2; i++ {
		if ciReportHTTP(t, e, 7, x.k.ReportID, false) != 200 || ciReportHTTP(t, e, 7, x.k.ReportID, true) != 200 {
			t.Fatal("ready mixed report rejected")
		}
	}
	consumer := mq.NewConsumerHandlerWithReports(entryJobs{e})
	for _, kind := range []mq.MessageType{mq.MessageTypeEvaluationReport, mq.MessageTypeTopicEvaluation} {
		if err := consumer.HandleMessage(context.Background(), &mq.Message{Type: kind, Payload: map[string]interface{}{"user_id": uint64(7), "report_id": x.k.ReportID}}); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 0 || m.calls.Load() != 2 {
		t.Fatal("mixed structured cache duplicated model or used legacy")
	}
	ciSQL(t, x.db, "UPDATE interview_dialogues SET answer='tampered ready source' WHERE report_id=?", x.k.ReportID)
	if _, err := e.Summary(context.Background(), 7, x.k.ReportID); !errors.Is(err, repo.ErrCorruptState) {
		t.Fatal("known structured corruption fell back", err)
	}
	// Even after all new tables are dropped, the original structured cache is
	// independent surviving evidence forbidding a legacy-only downgrade.
	ciMigrate(t, x.db, "down")
	legacy, _, _ := ciStoredLegacyEntry(t, x.database, repo.ReportsLegacyOnly)
	if _, err := legacy.Summary(context.Background(), 7, x.k.ReportID); !errors.Is(err, repo.ErrReportDeployment) {
		t.Fatal("structured cache lost its mode protection", err)
	}
}
