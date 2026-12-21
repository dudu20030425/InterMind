package interviewpersistence_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ai-eino-interview-agent/api/handler/interview/mianshi"
	api "ai-eino-interview-agent/api/model/mianshi"
	reportentry "ai-eino-interview-agent/chatApp/agent_service/evaluation"
	"ai-eino-interview-agent/chatApp/agent_service/reporting"
	rc "ai-eino-interview-agent/chatApp/contract/interviewreport"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	"ai-eino-interview-agent/internal/model"
	"ai-eino-interview-agent/internal/mq"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type reportModel struct {
	fn func(context.Context, []*schema.Message) (*schema.Message, error)
}

func (m *reportModel) Generate(c context.Context, msg []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	return m.fn(c, msg)
}
func (m *reportModel) Stream(context.Context, []*schema.Message, ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("unexpected stream")
}
func (m *reportModel) WithTools([]*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return nil, errors.New("new report must not use mutable tools")
}

type reportHarness struct {
	x           *engineHarness
	store       *reporting.GormStore
	service     *reporting.Service
	entry       *reportentry.Entry
	calls       map[reporting.Kind]int
	captured    []rc.Context
	mode        string
	beforeReply func()
	factory     reporting.ModelFactory
}

func newReportHarness(t *testing.T, interviewMode string, total int32) *reportHarness {
	t.Helper()
	x := newEngineHarness(t, interviewMode, total)
	x.run(t)
	return attachReportHarness(t, x)
}
func attachReportHarness(t *testing.T, x *engineHarness) *reportHarness {
	t.Helper()
	store, e := reporting.NewGormStore(repo.OfflineReportDB(x.r))
	store = ok(t, store, e)
	h := &reportHarness{x: x, store: store, calls: map[reporting.Kind]int{}}
	factory := func(_ context.Context, _ uint, k reporting.Kind) (einomodel.ToolCallingChatModel, error) {
		return &reportModel{fn: func(ctx context.Context, msg []*schema.Message) (*schema.Message, error) {
			h.calls[k]++
			if len(msg) != 2 || msg[0].Role != schema.System || !strings.Contains(msg[0].Content, "Optimization01") {
				t.Error("original report Agent/system instruction not received")
			}
			parts := strings.SplitN(msg[1].Content, "report_context=", 2)
			if len(parts) != 2 {
				t.Fatal("structured report context absent")
			}
			var c rc.Context
			if e := json.Unmarshal([]byte(parts[1]), &c); e != nil {
				t.Fatal(e)
			}
			h.captured = append(h.captured, c)
			start := strings.Index(msg[1].Content, "固定context_hash=") + len("固定context_hash=")
			hash := strings.SplitN(msg[1].Content[start:], "\n", 2)[0]
			if h.beforeReply != nil {
				h.beforeReply()
			}
			if h.mode == "model_error" {
				return nil, errors.New("private provider payload")
			}
			if h.mode == "cancel" {
				return nil, context.Canceled
			}
			if h.mode == "bad_json" {
				return schema.AssistantMessage("```json\n{}\n```", nil), nil
			}
			if h.mode == "conflict" {
				return schema.AssistantMessage(fmt.Sprintf(`{"context_hash":%q,"comment":"analysis","dimensions":[],"error_count":0}`, hash), nil), nil
			}
			if h.mode == "wrong_hash" {
				hash = "other-source"
			}
			if k == reporting.Summary {
				dims := []map[string]interface{}{}
				for _, name := range []string{"技术理解与应用", "逻辑分析与推理", "知识广度与深度", "工程实践与取舍", "表达结构与完整", "学习改进与扩展"} {
					dims = append(dims, map[string]interface{}{"dimension_name": name, "evaluation": "模型解释；不覆盖固定事实", "score": 85})
				}
				text, _ := json.Marshal(map[string]interface{}{"context_hash": hash, "comment": "候选人在补充说明后有改进；具体错误状态以固定记录为准。", "dimensions": dims})
				return schema.AssistantMessage(string(text), nil), nil
			}
			items := []map[string]interface{}{}
			for _, q := range c.Questions {
				if q.Answered {
					items = append(items, map[string]interface{}{"question_index": q.QuestionIndex, "comment": model.AnswerRecordComment{Score: 85, KeyPoints: "知识点", Difficulty: "medium", Strengths: "能够说明思路", Weaknesses: "需要补充边界", Suggestion: "继续复习推导", KnowPoints: "技术原理", Thinking: "解释性模型分析", Reference: "参考思路及适用条件，不是外部引用"}})
				}
			}
			text, _ := json.Marshal(map[string]interface{}{"context_hash": hash, "records": items})
			return schema.AssistantMessage(string(text), nil), nil
		}}, nil
	}
	h.service, e = reporting.New(store, factory)
	h.factory = factory
	h.service = ok(t, h.service, e)
	h.entry, e = reportentry.NewEntry(store, factory, func(context.Context, uint, uint64) (*api.GetMianshiEvaluationResponse, error) {
		t.Fatal("new source fell back to legacy summary")
		return nil, nil
	}, func(context.Context, uint, uint64) (*model.AnswerReport, error) {
		t.Fatal("new source fell back to legacy answers")
		return nil, nil
	})
	h.entry = ok(t, h.entry, e)
	return h
}
func (h *reportHarness) summary(t *testing.T) *model.InterviewEvaluation {
	t.Helper()
	d, out, e := h.service.Summary(context.Background(), uint(h.x.key.UserID), h.x.key.ReportID)
	if e != nil {
		t.Fatal(e, out)
	}
	return d
}
func (h *reportHarness) answers(t *testing.T) *model.AnswerReport {
	t.Helper()
	d, out, e := h.service.Answers(context.Background(), uint(h.x.key.UserID), h.x.key.ReportID)
	if e != nil {
		t.Fatal(e, out)
	}
	return d
}

func TestReportActualReadyAgentsCacheAndHistory(t *testing.T) {
	h := newReportHarness(t, "incorrect", 3)
	s := h.summary(t)
	a := h.answers(t)
	if s.Score != 85 || len(s.Dimensions) != 6 || len(a.Records) != 3 {
		t.Fatal("legacy score or JSON shape changed")
	}
	if !strings.Contains(s.Comment, "稳定错误=1") || !strings.Contains(s.Comment, "最终=resolved") {
		t.Fatal("deterministic facts absent")
	}
	var sm, am rc.Metadata
	if e := json.Unmarshal(s.Dimensions[0].Optimization01, &sm); e != nil {
		t.Fatal(e)
	}
	if e := json.Unmarshal(a.Records[0].Optimization01, &am); e != nil {
		t.Fatal(e)
	}
	if sm.Context.ReadyVersion != am.Context.ReadyVersion || sm.ContextHash != am.ContextHash || sm.Context.Statistics.Errors != 1 || sm.Context.Statistics.Resolved != 1 || len(sm.Context.Errors) != 1 {
		t.Fatal("duplicated or inconsistent historical errors")
	}
	errRecord := sm.Context.Errors[0]
	if errRecord.Record.FirstQuestion != 1 || errRecord.Source.RunID != 1 || errRecord.Record.FollowUps != 2 || len(errRecord.Record.History) < 3 {
		t.Fatal("original pin or correction history lost")
	}
	if sm.Context.Questions[2].Assessment == nil || sm.Context.Questions[2].Assessment.WorkflowStatus != "stopped" {
		t.Fatal("last evaluation missing")
	}
	if len(h.captured) != 2 || h.captured[0].Statistics.Errors != 1 {
		t.Fatal("ADK did not receive structured source")
	}
	if _, e := h.entry.Summary(context.Background(), uint(h.x.key.UserID), h.x.key.ReportID); e != nil {
		t.Fatal(e)
	}
	if _, e := h.entry.Answers(context.Background(), uint(h.x.key.UserID), h.x.key.ReportID); e != nil {
		t.Fatal(e)
	}
	if h.calls[reporting.Summary] != 1 || h.calls[reporting.Answers] != 1 {
		t.Fatal("cache/on-demand reran models")
	}
	// New connection/Repository, then fresh report facade, sees the same source.
	r := repo.ReopenOfflineRepository(t, h.x.r)
	read, e := r.ResolveReport(context.Background(), h.x.key.UserID, h.x.key.ReportID)
	read = ok(t, read, e)
	c, e := reporting.BuildContext(read)
	c = ok(t, c, e)
	if !reflect.DeepEqual(c, sm.Context) {
		t.Fatal("recovered source differs")
	}
	t.Logf("ReadyVersion=%d stable_errors=1 first_run=1 followups=2 final=resolved summary_score=85 last_question=3", c.ReadyVersion)
	t.Logf("SUMMARY EXAMPLE %s", mustReportJSON(t, s))
	t.Logf("ANSWER EXAMPLE %s", mustReportJSON(t, a))
}
func mustReportJSON(t *testing.T, v interface{}) string {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}

func TestReportFailureNoEmptySuccess(t *testing.T) {
	for _, mode := range []string{"model_error", "bad_json", "conflict", "wrong_hash", "cancel", "save_failed", "source_changed", "unknown_commit"} {
		t.Run(mode, func(t *testing.T) {
			h := newReportHarness(t, "none", 1)
			h.mode = mode
			if mode == "save_failed" {
				h.beforeReply = func() { h.x.store.FailNextSQL("INSERT INTO `interview_evaluation`") }
			}
			if mode == "source_changed" {
				h.beforeReply = func() { h.x.store.SetValue("interview_dialogues", 0, "answer", "tampered") }
			}
			if mode == "unknown_commit" {
				h.beforeReply = func() { h.x.store.LoseNextCommit(); h.beforeReply = nil }
			}
			d, out, e := h.service.Summary(context.Background(), uint(h.x.key.UserID), h.x.key.ReportID)
			if e == nil || d != nil || out.State == "completed" || out.Error == nil {
				t.Fatal("failure became a successful empty report", e, out)
			}
			if mode == "unknown_commit" {
				h.mode = ""
				h.summary(t)
				if h.calls[reporting.Summary] != 1 {
					t.Fatal("lost response reran model despite committed cache")
				}
			}
		})
	}
}

func TestReportOwnershipReadyAndCacheTamper(t *testing.T) {
	for _, kind := range []string{"wrong_user", "not_ready", "source", "metadata", "missing_root"} {
		t.Run(kind, func(t *testing.T) {
			h := newReportHarness(t, "none", 1)
			user := uint(h.x.key.UserID)
			if kind == "metadata" || kind == "missing_root" {
				h.summary(t)
			}
			switch kind {
			case "wrong_user":
				user++
			case "not_ready":
				h.x.store.SetValue("interview_state_sessions", 0, "phase", "active")
			case "source":
				h.x.store.SetValue("interview_dialogues", 0, "answer", "tampered")
			case "metadata":
				rows := h.x.store.Rows("interview_evaluation")
				raw := string(reportJSONBytes(rows[0]["dimensions"]))
				raw = strings.Replace(raw, `"ready_version":`, `"ready_version":999,"discarded":`, 1)
				h.x.store.SetValue("interview_evaluation", 0, "dimensions", []byte(raw))
			case "missing_root":
				h.x.store.SetValue("interview_state_sessions", 0, "report_id", int64(999))
			}
			if _, e := h.entry.Summary(context.Background(), user, h.x.key.ReportID); e == nil {
				t.Fatal("invalid source/cache accepted")
			}
		})
	}
}

func reportJSONBytes(v interface{}) []byte {
	switch x := v.(type) {
	case string:
		return []byte(x)
	case []byte:
		return x
	default:
		panic("unexpected JSON storage type")
	}
}

type entryJobs struct{ e *reportentry.Entry }

func TestReportIgnoresNonterminalReassessment(t *testing.T) {
	x := newCombined(t, 1, 2)
	x.assess(t, 1)
	_, command := evaluation(t, x, "evaluate-1")
	l := x.load(t)
	command.Assessment.AttemptID = "reassessment"
	command.Assessment.Decision.BaseVersion = l.Snapshot.Version
	command.Assessment.Fact.Value.Claims[0].Verdict = "unknown"
	command.Assessment.Fact.Value.Claims[0].Severity = "none"
	command.UseForReport = false
	command.Adopt = false
	command.Events = []repo.EventPayload{}
	v, e := x.r.CommitEvaluation(context.Background(), x.k, repo.CommandMeta{ID: "reassessment", ExpectedVersion: l.Snapshot.Version}, command)
	v = ok(t, v, e)
	_, e = x.s.Finalize(context.Background(), x.k, repo.CommandMeta{ID: "end", ExpectedVersion: v.Version}, repo.FinalizeCommand{EndEventID: "end-event", Reason: "report test", Unanswered: []int32{}})
	if e != nil {
		t.Fatal(e)
	}
	read, e := x.r.ResolveReport(context.Background(), x.k.UserID, x.k.ReportID)
	read = ok(t, read, e)
	c, e := reporting.BuildContext(read)
	c = ok(t, c, e)
	if len(read.Bundle.Session.Sources.Runs) != 2 || len(read.Bundle.TerminalAssessments) != 1 || c.Statistics.Errors != 1 || c.Statistics.UnknownClaims != 0 || c.Questions[0].Assessment.RunID != 1 {
		t.Fatal("nonterminal attempt changed report facts")
	}
}

func TestReportLegacyCacheAndNoNewSourceFallback(t *testing.T) {
	r, store, k := repo.NewOfflineRepository(t)
	db := repo.OfflineReportDB(r)
	g, e := reporting.NewGormStore(db)
	g = ok(t, g, e)
	summaryCalls, answerCalls := 0, 0
	entry, e := reportentry.NewEntry(g, func(context.Context, uint, reporting.Kind) (einomodel.ToolCallingChatModel, error) {
		t.Fatal("legacy should not use new report models")
		return nil, nil
	}, func(context.Context, uint, uint64) (*api.GetMianshiEvaluationResponse, error) {
		summaryCalls++
		return &api.GetMianshiEvaluationResponse{Comment: "legacy", Dimensions: []*api.MianshiEvaluationDimension{{DimensionName: "legacy", Score: 80}}}, nil
	}, func(context.Context, uint, uint64) (*model.AnswerReport, error) {
		answerCalls++
		return &model.AnswerReport{UserID: uint(k.UserID), ReportID: k.ReportID, Records: []*model.AnswerRecordItem{{Order: 1, Content: "legacy"}}}, nil
	})
	entry = ok(t, entry, e)
	if _, e = entry.Summary(context.Background(), uint(k.UserID), k.ReportID); e != nil {
		t.Fatal(e)
	}
	if _, e = entry.Answers(context.Background(), uint(k.UserID), k.ReportID); e != nil {
		t.Fatal(e)
	}
	if summaryCalls != 1 || answerCalls != 1 {
		t.Fatal("legacy callback not selected")
	}
	if e = db.Create(&model.InterviewEvaluation{UserID: uint(k.UserID), ReportID: k.ReportID, Comment: "cached legacy", Dimensions: []*model.EvaluationDimension{{DimensionName: "legacy", Score: 80}}}).Error; e != nil {
		t.Fatal(e)
	}
	if _, e = entry.Summary(context.Background(), uint(k.UserID), k.ReportID); e != nil || summaryCalls != 1 {
		t.Fatal("legacy cache bypassed", e)
	}
	// A root belongs to this report even before ready. Cached legacy data must
	// not let on-demand/MQ generation skip that new-source readiness barrier.
	x, e := r.CreateOwnedForReport(context.Background(), k, repo.CreateCommand{CommandID: "create", TotalLimit: 1, FollowUpLimit: 2})
	ok(t, x, e)
	if _, e = entry.Summary(context.Background(), uint(k.UserID), k.ReportID); !errors.Is(e, repo.ErrNotReady) {
		t.Fatal("new not-ready source fell back to old cache", e)
	}
	_ = store
}

func TestReportConcurrentPublicationReturnsOneWinner(t *testing.T) {
	h := newReportHarness(t, "none", 1)
	entered, release := make(chan struct{}, 2), make(chan struct{})
	var mu sync.Mutex
	var attempts atomic.Int32
	factory := func(ctx context.Context, u uint, k reporting.Kind) (einomodel.ToolCallingChatModel, error) {
		base, e := h.factory(ctx, u, k)
		if e != nil {
			return nil, e
		}
		return &reportModel{fn: func(ctx context.Context, msg []*schema.Message) (*schema.Message, error) {
			mu.Lock()
			v, e := base.Generate(ctx, msg)
			mu.Unlock()
			if e != nil {
				return v, e
			}
			var obj map[string]json.RawMessage
			if e = json.Unmarshal([]byte(v.Content), &obj); e != nil {
				return nil, e
			}
			comment, _ := json.Marshal(fmt.Sprintf("concurrent narrative %d", attempts.Add(1)))
			obj["comment"] = comment
			b, _ := json.Marshal(obj)
			entered <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return schema.AssistantMessage(string(b), nil), nil
		}}, nil
	}
	s, e := reporting.New(h.store, factory)
	s = ok(t, s, e)
	type result struct {
		doc *model.InterviewEvaluation
		err error
	}
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() {
			d, _, e := s.Summary(context.Background(), uint(h.x.key.UserID), h.x.key.ReportID)
			results <- result{d, e}
		}()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			close(release)
			t.Fatal("model phase serialized or held SQL transaction")
		}
	}
	close(release)
	var docs []*model.InterviewEvaluation
	for i := 0; i < 2; i++ {
		select {
		case v := <-results:
			if v.err != nil {
				t.Fatal(v.err)
			}
			docs = append(docs, v.doc)
		case <-time.After(5 * time.Second):
			t.Fatal("publication blocked")
		}
	}
	if docs[0].ID != docs[1].ID || docs[0].Comment != docs[1].Comment || len(h.x.store.Rows("interview_evaluation")) != 1 {
		t.Fatal("concurrent reports returned inconsistent winners")
	}
}

func TestReportUnansweredHasNoFabricatedScore(t *testing.T) {
	x := newEngineHarness(t, "none", 2)
	original := x.options.Transport
	x.options.Transport = engineTransport(func(ctx context.Context, event map[string]interface{}) (mianshi.DeliveryEvidence, error) {
		if event["index"].(int) == 2 {
			x.s.BeginEnd()
			return mianshi.DeliveryEvidence{Status: repo.Written, Reference: "explicit offline write"}, nil
		}
		return original.SendQuestion(ctx, event)
	})
	x.run(t)
	h := attachReportHarness(t, x)
	d := h.answers(t)
	if len(d.Records) != 2 || d.Records[1].Comment != nil || !strings.Contains(d.Records[1].Content, "未回答") {
		t.Fatal("unanswered question received a fake score")
	}
	var m rc.Metadata
	if e := json.Unmarshal(d.Records[0].Optimization01, &m); e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(m.Context.Statistics.Unanswered, []int32{2}) || m.Context.Statistics.Answered != 1 {
		t.Fatal("unanswered/evaluation failure confused")
	}
}

func (j entryJobs) Summary(c context.Context, u uint, r uint64) error {
	_, e := j.e.Summary(c, u, r)
	return e
}
func (j entryJobs) Answers(c context.Context, u uint, r uint64) error {
	_, e := j.e.Answers(c, u, r)
	return e
}
func TestReportDuplicateMQUsesSameReadyVersion(t *testing.T) {
	h := newReportHarness(t, "none", 1)
	consumer := mq.NewConsumerHandlerWithReports(entryJobs{h.entry})
	for i := 0; i < 2; i++ {
		for _, kind := range []mq.MessageType{mq.MessageTypeEvaluationReport, mq.MessageTypeTopicEvaluation} {
			if e := consumer.HandleMessage(context.Background(), &mq.Message{Type: kind, Payload: map[string]interface{}{"user_id": h.x.key.UserID, "report_id": h.x.key.ReportID}}); e != nil {
				t.Fatal(e)
			}
		}
	}
	if h.calls[reporting.Summary] != 1 || h.calls[reporting.Answers] != 1 {
		t.Fatal("duplicate jobs regenerated incompatible sources")
	}
}

func TestReportStatesFailuresAndNilFactProvenance(t *testing.T) {
	for _, tc := range []struct {
		mode   string
		status interviewstate.Status
	}{
		{"partial", interviewstate.Partial}, {"incorrect", interviewstate.Unresolved}, {"unknown", interviewstate.Challenged}, {"unlinked", interviewstate.Challenged}, {"no_associated", interviewstate.Challenged}, {"observer_failed", interviewstate.Challenged}, {"target_fact_failed", interviewstate.Challenged},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			h := newReportHarness(t, tc.mode, 2)
			s := h.summary(t)
			var m rc.Metadata
			if e := json.Unmarshal(s.Dimensions[0].Optimization01, &m); e != nil {
				t.Fatal(e)
			}
			if m.Context.Statistics.Errors != 1 || m.Context.Errors[0].Record.Status != tc.status || m.Context.Statistics.Resolved != 0 {
				t.Fatal("end/budget or report changed correction state")
			}
			if tc.mode == "unknown" && m.Context.Statistics.UnknownClaims != 1 {
				t.Fatal("unknown became failure or incorrect")
			}
			if tc.mode == "unlinked" || tc.mode == "no_associated" || tc.mode == "observer_failed" || tc.mode == "target_fact_failed" {
				found := false
				for _, o := range m.Context.Errors[0].Observations {
					if o.Event.QuestionIndex == 2 && (o.Event.Kind == interviewstate.Unconfirmed || o.Event.Kind == interviewstate.VerificationFailed) {
						found = true
						if o.Event.Fact != nil || o.ObservationRunID == nil || *o.ObservationRunID != 2 || o.QuestionRef == nil {
							t.Fatal("command-side source omitted or invented unknown")
						}
					}
				}
				if !found {
					t.Fatal("observation missing")
				}
			}
			if tc.mode == "observer_failed" && m.Context.Statistics.AssociationFailures != 1 {
				t.Fatal("associator failure lost")
			}
		})
	}
	for _, mode := range []string{"quality_failed", "fact_failed", "both_failed", "cancel", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			h := newReportHarness(t, mode, 1)
			s := h.summary(t)
			var m rc.Metadata
			if e := json.Unmarshal(s.Dimensions[0].Optimization01, &m); e != nil {
				t.Fatal(e)
			}
			q := m.Context.Questions[0]
			if !q.Answered || q.Assessment == nil {
				t.Fatal("failed evaluation treated as unanswered")
			}
			if mode == "fact_failed" && (m.Context.Statistics.Errors != 0 || m.Context.Statistics.PartialSuccess != 1 || q.Assessment.Fact.Value != nil) {
				t.Fatal("verification failure became candidate error")
			}
			if mode == "quality_failed" && m.Context.Statistics.PartialSuccess != 1 {
				t.Fatal("partial result lost")
			}
			if mode == "both_failed" && m.Context.Statistics.AssessmentFailures != 1 {
				t.Fatal("both failure lost")
			}
		})
	}
}
