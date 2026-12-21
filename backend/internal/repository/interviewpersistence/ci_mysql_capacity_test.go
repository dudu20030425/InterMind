//go:build integration

package interviewpersistence_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"sort"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/reporting"
	rc "ai-eino-interview-agent/chatApp/contract/interviewreport"
	"ai-eino-interview-agent/internal/model"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	svc "ai-eino-interview-agent/internal/service/interviewpersistence"
)

type ciTimedRepository struct {
	repo.Repository
	times map[string][]time.Duration
}

func (r *ciTimedRepository) record(name string, start time.Time) {
	r.times[name] = append(r.times[name], time.Since(start))
}
func (r *ciTimedRepository) LoadOwned(c context.Context, k repo.OwnerKey) (repo.LoadedSession, error) {
	defer r.record("LoadOwned", time.Now())
	return r.Repository.LoadOwned(c, k)
}
func (r *ciTimedRepository) CommitEvaluation(c context.Context, k repo.OwnerKey, m repo.CommandMeta, v repo.EvaluationCommand) (repo.CommitReceipt, error) {
	defer r.record("CommitEvaluation", time.Now())
	return r.Repository.CommitEvaluation(c, k, m, v)
}
func (r *ciTimedRepository) PrepareQuestion(c context.Context, k repo.OwnerKey, m repo.CommandMeta, v repo.PrepareQuestionCommand) (repo.CommitReceipt, error) {
	defer r.record("PrepareQuestion", time.Now())
	return r.Repository.PrepareQuestion(c, k, m, v)
}
func (r *ciTimedRepository) ConfirmPublication(c context.Context, k repo.OwnerKey, m repo.CommandMeta, v repo.ConfirmationCommand) (repo.CommitReceipt, error) {
	defer r.record("ConfirmPublication", time.Now())
	return r.Repository.ConfirmPublication(c, k, m, v)
}
func (r *ciTimedRepository) Finalize(c context.Context, k repo.OwnerKey, m repo.CommandMeta, v repo.FinalizeCommand) (repo.CommitReceipt, error) {
	defer r.record("Finalize", time.Now())
	return r.Repository.Finalize(c, k, m, v)
}
func (r *ciTimedRepository) LoadReadyBundle(c context.Context, k repo.OwnerKey) (repo.ReadyBundle, error) {
	defer r.record("LoadReadyBundle", time.Now())
	return r.Repository.LoadReadyBundle(c, k)
}

func TestCIMySQLTwentyQuestions(t *testing.T) {
	x := ciHarnessNew(t, 20, 2)
	x.w.mode = "correct"
	r := &ciTimedRepository{Repository: x.r, times: map[string][]time.Duration{}}
	contextBytes := 0
	// Always preserve completed measurements, including after a later report
	// assertion fails. Missing phases are explicit, never fabricated samples.
	defer func() { ciPrintCapacity(t, x, r, contextBytes) }()
	s, e := svc.New(r, x.w, x.o)
	x.s = ok(t, s, e)
	var last svc.Result
	for i := int32(1); i <= 20; i++ {
		start := time.Now()
		last = x.assess(t, i)
		t.Logf("ROUND question=%d assess_total_ms=%.3f", i, float64(time.Since(start))/float64(time.Millisecond))
		meta, command := ciCommand(t, x, fmt.Sprintf("evaluate-%d", i))
		start = time.Now()
		receipt, e := x.r.CommitEvaluation(context.Background(), x.k, meta, command)
		r.times["ExactRetry_full_audit"] = append(r.times["ExactRetry_full_audit"], time.Since(start))
		if e != nil || !reflect.DeepEqual(receipt, *last.EvaluationReceipt) {
			t.Fatal("healthy retry failed", e)
		}
		if i < 20 {
			if last.Draft == nil || !last.Draft.Prepared {
				t.Fatal("missing next draft")
			}
			x.publish(t, i+1)
			x.save(t, i+1, last.Draft.QuestionText)
		} else if last.Draft != nil {
			t.Fatal("published beyond total budget")
		}
	}
	x.finish(t)
	b, e := r.LoadReadyBundle(context.Background(), x.k)
	b = ok(t, b, e)
	if len(b.TerminalAssessments) != 20 || b.Session.State.Published != 20 {
		t.Fatal("last terminal answer missing")
	}
	start := time.Now()
	read, e := x.r.ResolveReport(context.Background(), 7, x.k.ReportID)
	read = ok(t, read, e)
	r.times["Report_ready_read_recover"] = []time.Duration{time.Since(start)}
	start = time.Now()
	c, e := reporting.BuildContext(read)
	c = ok(t, c, e)
	r.times["ReportContext_build"] = []time.Duration{time.Since(start)}
	contextJSON, e := json.Marshal(c)
	if e != nil {
		t.Fatal(e)
	}
	contextBytes = len(contextJSON)
	m := &ciReportModel{}
	_, g := ciReportService(t, x, m)
	reports, e := reporting.New(&ciTimedReportStore{Store: g, times: r.times}, m.factory)
	reports = ok(t, reports, e)
	start = time.Now()
	_, _, e = reports.Summary(context.Background(), 7, x.k.ReportID)
	r.times["Summary_model_mock_and_storage"] = []time.Duration{time.Since(start)}
	if e != nil {
		t.Fatal(e)
	}
	start = time.Now()
	_, _, e = reports.Answers(context.Background(), 7, x.k.ReportID)
	r.times["Answers_model_mock_and_storage"] = []time.Duration{time.Since(start)}
	if e != nil {
		t.Fatal(e)
	}
}

type ciTimedReportStore struct {
	reporting.Store
	times map[string][]time.Duration
}

func (s *ciTimedReportStore) PublishSummary(ctx context.Context, c rc.Context, v *model.InterviewEvaluation) (*model.InterviewEvaluation, error) {
	start := time.Now()
	out, e := s.Store.PublishSummary(ctx, c, v)
	s.times["Summary_publish_transaction"] = append(s.times["Summary_publish_transaction"], time.Since(start))
	return out, e
}
func (s *ciTimedReportStore) PublishAnswers(ctx context.Context, c rc.Context, v *model.AnswerReport) (*model.AnswerReport, error) {
	start := time.Now()
	out, e := s.Store.PublishAnswers(ctx, c, v)
	s.times["Answers_publish_transaction"] = append(s.times["Answers_publish_transaction"], time.Since(start))
	return out, e
}

func ciPrintCapacity(t *testing.T, x *ciHarness, r *ciTimedRepository, contextBytes int) {
	t.Helper()
	for _, name := range []string{"LoadOwned", "CommitEvaluation", "ExactRetry_full_audit", "PrepareQuestion", "ConfirmPublication", "Finalize", "LoadReadyBundle", "Report_ready_read_recover", "ReportContext_build", "Summary_model_mock_and_storage", "Summary_publish_transaction", "Answers_model_mock_and_storage", "Answers_publish_transaction"} {
		values := append([]time.Duration{}, r.times[name]...)
		if len(values) == 0 {
			t.Logf("PERF name=%s n=0 NOT_RUN", name)
			continue
		}
		sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
		pick := func(p float64) float64 {
			return float64(values[int(math.Ceil(p*float64(len(values))))-1]) / float64(time.Millisecond)
		}
		original := r.times[name]
		t.Logf("PERF name=%s n=%d p50_ms=%.3f p95_ms=%.3f first_ms=%.3f last_ms=%.3f", name, len(values), pick(.5), pick(.95), float64(original[0])/float64(time.Millisecond), float64(original[len(original)-1])/float64(time.Millisecond))
	}
	var size struct{ TextBytes, BinaryBytes int64 }
	if e := x.db.Raw("SELECT OCTET_LENGTH(CAST(commands_json AS CHAR)) AS text_bytes, JSON_STORAGE_SIZE(commands_json) AS binary_bytes FROM interview_state_sessions WHERE session_id=?", x.k.SessionID).Scan(&size).Error; e != nil {
		t.Error("capacity query failed", e)
		return
	}
	var row model.InterviewStateSession
	if e := x.db.Where("session_id=?", x.k.SessionID).Take(&row).Error; e != nil {
		t.Error(e)
		return
	}
	var journal journalWire
	if e := json.Unmarshal(row.CommandsJSON, &journal); e != nil {
		t.Error(e)
		return
	}
	canonical, e := json.Marshal(journal)
	if e != nil {
		t.Error(e)
		return
	}
	var reportBytes struct{ SummaryBytes, AnswersBytes int64 }
	if e := x.db.Raw("SELECT COALESCE(SUM(OCTET_LENGTH(CAST(dimensions AS CHAR))),0) AS summary_bytes FROM interview_evaluation WHERE report_id=?", x.k.ReportID).Scan(&reportBytes).Error; e != nil {
		t.Error(e)
	}
	var answerSize int64
	if e := x.db.Raw("SELECT COALESCE(SUM(OCTET_LENGTH(CAST(records AS CHAR))),0) FROM answer_report WHERE report_id=?", x.k.ReportID).Scan(&answerSize).Error; e != nil {
		t.Error(e)
	}
	reportBytes.AnswersBytes = answerSize
	t.Logf("CAPACITY published=%d runs=%d events=%d publications=%d commands_json_text_bytes=%d commands_json_binary_bytes=%d canonical_journal_bytes=%d context_bytes=%d summary_json_bytes=%d answers_json_bytes=%d journal_4MiB_canonical_ratio=%.4f report_context_8MiB_ratio=%.4f", row.PublishedCount, ciCount(t, x.db, "interview_assessment_runs"), ciCount(t, x.db, "interview_state_events"), ciCount(t, x.db, "interview_question_publications"), size.TextBytes, size.BinaryBytes, len(canonical), contextBytes, reportBytes.SummaryBytes, reportBytes.AnswersBytes, float64(len(canonical))/(4<<20), float64(contextBytes)/(8<<20))
	t.Log("shared hosted runner, one synthetic 20-question session; n=1 metrics have p50=p95; setup/first publication excluded from timed adapter, no production throughput claim")
}
