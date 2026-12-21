//go:build integration

package interviewpersistence_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	api "ai-eino-interview-agent/api/model/mianshi"
	entry "ai-eino-interview-agent/chatApp/agent_service/evaluation"
	"ai-eino-interview-agent/chatApp/agent_service/reporting"
	rc "ai-eino-interview-agent/chatApp/contract/interviewreport"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	"ai-eino-interview-agent/internal/model"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type ciReportModel struct {
	calls  atomic.Int32
	mode   string
	before func()
}

func (m *ciReportModel) factory(_ context.Context, _ uint, kind reporting.Kind) (einomodel.ToolCallingChatModel, error) {
	return &reportModel{fn: func(ctx context.Context, messages []*schema.Message) (*schema.Message, error) {
		n := m.calls.Add(1)
		if len(messages) != 2 || messages[0].Role != schema.System || !strings.Contains(messages[0].Content, "Optimization01") {
			return nil, errors.New("actual report Agent instruction missing")
		}
		if m.before != nil {
			m.before()
		}
		if m.mode == "model_failed" {
			return nil, errors.New("controlled Mock model error")
		}
		if m.mode == "bad_json" {
			return schema.AssistantMessage("```json\n{}\n```", nil), nil
		}
		prefix := "固定context_hash="
		at := strings.Index(messages[1].Content, prefix)
		if at < 0 {
			return nil, errors.New("hash missing")
		}
		hash := strings.SplitN(messages[1].Content[at+len(prefix):], "\n", 2)[0]
		parts := strings.SplitN(messages[1].Content, "report_context=", 2)
		if len(parts) != 2 {
			return nil, errors.New("context missing")
		}
		var c rc.Context
		if e := json.Unmarshal([]byte(parts[1]), &c); e != nil {
			return nil, e
		}
		var output any
		if kind == reporting.Summary {
			dims := []map[string]any{}
			for i := 0; i < 6; i++ {
				score := 80
				if i == 5 {
					score = 81
				}
				dims = append(dims, map[string]any{"dimension_name": fmt.Sprintf("dimension-%d", i), "evaluation": "Mock explanation; fixed provenance prevails", "score": score})
			}
			output = map[string]any{"context_hash": hash, "comment": fmt.Sprintf("Mock narrative %d", n), "dimensions": dims}
		} else {
			items := []map[string]any{}
			for _, q := range c.Questions {
				if q.Answered {
					difficulty := "hard"
					if m.mode == "invalid_difficulty" {
						difficulty = "advanced"
					}
					items = append(items, map[string]any{"question_index": q.QuestionIndex, "comment": model.AnswerRecordComment{Score: 80, KeyPoints: "principle", Difficulty: difficulty, Strengths: "reasoning", Weaknesses: "boundary", Suggestion: "derive", KnowPoints: "technical fact", Thinking: "Mock analysis", Reference: "conditional reference reasoning"}})
				}
			}
			output = map[string]any{"context_hash": hash, "records": items}
		}
		b, e := json.Marshal(output)
		return schema.AssistantMessage(string(b), nil), e
	}}, nil
}
func ciReportService(t *testing.T, x *ciHarness, m *ciReportModel) (*reporting.Service, *reporting.GormStore) {
	t.Helper()
	g, e := reporting.NewGormStore(x.db)
	g = ok(t, g, e)
	s, e := reporting.New(g, m.factory)
	return ok(t, s, e), g
}
func TestCIMySQLReports(t *testing.T) {
	x := ciHarnessNew(t, 3, 2)
	x.secondReal(t)
	x.o.kind = interviewstate.StillIncorrect
	v := x.assess(t, 2)
	x.publish(t, 3)
	x.save(t, 3, v.Draft.QuestionText)
	x.w.mode = "correct"
	x.o.kind = interviewstate.Corrected
	x.assess(t, 3)
	ready := x.finish(t)
	m := &ciReportModel{}
	s, _ := ciReportService(t, x, m)
	sum, out, e := s.Summary(context.Background(), 7, x.k.ReportID)
	sum = ok(t, sum, e)
	if out.State != "completed" || sum.Score != 80.17 {
		t.Fatalf("DECIMAL round trip: %+v score=%v", out, sum.Score)
	}
	ans, aout, e := s.Answers(context.Background(), 7, x.k.ReportID)
	ans = ok(t, ans, e)
	if aout.State != "completed" || len(ans.Records) != 3 {
		t.Fatal("answer report missing")
	}
	var sm, am rc.Metadata
	if e = json.Unmarshal(sum.Dimensions[0].Optimization01, &sm); e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(ans.Records[0].Optimization01, &am); e != nil {
		t.Fatal(e)
	}
	if sm.ContextHash != am.ContextHash || sm.Context.ReadyVersion != ready.Version || sm.Context.Statistics.Errors != 1 || sm.Context.Statistics.Resolved != 1 || sm.Context.Errors[0].Record.FollowUps != 2 || sm.OutputHash == "" || am.OutputHash == "" {
		t.Fatal("fixed Ready/source/error aggregation lost")
	}
	x.db = x.database.reopen(t)
	s, _ = ciReportService(t, x, m)
	_, out, e = s.Summary(context.Background(), 7, x.k.ReportID)
	if e != nil || !out.Cached || m.calls.Load() != 2 {
		t.Fatal("actual JSON cache did not recover", e)
	}
	_, aout, e = s.Answers(context.Background(), 7, x.k.ReportID)
	if e != nil || !aout.Cached || m.calls.Load() != 2 {
		t.Fatal("duplicate job reran model", e)
	}
	t.Logf("PASS summary/answers ready=%d error=1 resolved=1 decimal=%0.2f context_hash=%s output_hash=%s", ready.Version, sum.Score, sm.ContextHash, sm.OutputHash)
}
func TestCIMySQLReportCompetition(t *testing.T) {
	x := ciHarnessNew(t, 1, 2)
	x.assess(t, 1)
	x.finish(t)
	entered, release := make(chan struct{}, 2), make(chan struct{})
	m := &ciReportModel{before: func() { entered <- struct{}{}; <-release }}
	s1, _ := ciReportService(t, x, m)
	x2 := *x
	x2.db = x.database.reopen(t)
	s2, _ := ciReportService(t, &x2, m)
	type result struct {
		v *model.InterviewEvaluation
		e error
	}
	out := make(chan result, 2)
	for _, s := range []*reporting.Service{s1, s2} {
		go func(s *reporting.Service) {
			v, _, e := s.Summary(context.Background(), 7, x.k.ReportID)
			out <- result{v, e}
		}(s)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-time.After(10 * time.Second):
			close(release)
			t.Fatal("two DB report models did not enter together")
		}
	}
	close(release)
	a, b := <-out, <-out
	if a.e != nil || b.e != nil {
		t.Fatalf("report competition errors %v / %v", a.e, b.e)
	}
	if a.v.ID != b.v.ID || a.v.Comment != b.v.Comment || ciCount(t, x.db, "interview_evaluation") != 1 {
		t.Fatal("real parent lock failed to return one winner")
	}
	t.Logf("PASS two independent pools/models -> one stored winner id=%d", a.v.ID)
}
func TestCIMySQLReportFailures(t *testing.T) {
	for _, mode := range []string{"not_ready", "model_failed", "bad_json", "save_failed"} {
		t.Run(mode, func(t *testing.T) {
			x := ciHarnessNew(t, 1, 2)
			if mode != "not_ready" {
				x.assess(t, 1)
				x.finish(t)
			}
			m := &ciReportModel{mode: mode}
			s, _ := ciReportService(t, x, m)
			if mode == "save_failed" {
				ciSQL(t, x.db, "CREATE TRIGGER ci_report_failure BEFORE INSERT ON interview_evaluation FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='ci report save failure'")
			}
			v, out, e := s.Summary(context.Background(), 7, x.k.ReportID)
			if e == nil || v != nil || out.State == "completed" || ciCount(t, x.db, "interview_evaluation") != 0 {
				t.Fatalf("false report success: %+v %v", out, e)
			}
		})
	}
}
func TestCIMySQLUint64AndCase(t *testing.T) {
	d := ciDB(t, true)
	k := ciParent(t, d.db, math.MaxUint64)
	k.SessionID = "Case-Sensitive-ID"
	r, e := repo.New(d.db, 15*time.Second)
	r = ok(t, r, e)
	_, e = r.CreateOwnedForReport(context.Background(), k, repo.CreateCommand{CommandID: "Create-Case", TotalLimit: 1, FollowUpLimit: 2})
	if e != nil {
		t.Fatal(e)
	}
	l, e := r.LoadOwned(context.Background(), k)
	l = ok(t, l, e)
	if l.Snapshot.Scope.ReportID != math.MaxUint64 {
		t.Fatal("uint64 precision lost")
	}
	k.SessionID = strings.ToLower(k.SessionID)
	if _, e = r.LoadOwned(context.Background(), k); !errors.Is(e, repo.ErrNotFound) {
		t.Fatal("VARBINARY identity folded case", e)
	}
	t.Log("PASS explicit max uint64 parent/report identity (not max auto-increment allocation), case-sensitive ID, command v2 / DTO v1")
}

func TestCIMySQLInvalidReportDifficulty(t *testing.T) {
	x := ciHarnessNew(t, 1, 2)
	x.assess(t, 1)
	x.finish(t)
	m := &ciReportModel{mode: "invalid_difficulty"}
	s, _ := ciReportService(t, x, m)
	v, out, e := s.Answers(context.Background(), 7, x.k.ReportID)
	if !errors.Is(e, reporting.ErrInvalid) || v != nil || out.State == "completed" || ciCount(t, x.db, "answer_report") != 0 || m.calls.Load() != 1 {
		t.Fatal("advanced Mock difficulty was not explicitly rejected", out, e)
	}
}

func ciLegacyEntry(t *testing.T, d *ciDatabase, m *ciReportModel) (*entry.Entry, *atomic.Int32) {
	return ciLegacyEntryMode(t, d, m, repo.ReportsMixed)
}
func ciLegacyEntryMode(t *testing.T, d *ciDatabase, m *ciReportModel, mode repo.ReportDeploymentMode) (*entry.Entry, *atomic.Int32) {
	t.Helper()
	g, e := reporting.NewGormStoreWithMode(d.db, mode)
	g = ok(t, g, e)
	calls := &atomic.Int32{}
	s, e := entry.NewEntry(g, m.factory, func(context.Context, uint, uint64) (*api.GetMianshiEvaluationResponse, error) {
		calls.Add(1)
		return &api.GetMianshiEvaluationResponse{Comment: "legacy", Dimensions: []*api.MianshiEvaluationDimension{{DimensionName: "legacy", Score: 80}}}, nil
	}, func(context.Context, uint, uint64) (*model.AnswerReport, error) {
		calls.Add(1)
		return &model.AnswerReport{Records: []*model.AnswerRecordItem{{Order: 1, Content: "legacy"}}}, nil
	})
	return ok(t, s, e), calls
}
