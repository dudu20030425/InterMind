package interviewpersistence_test

import (
	"ai-eino-interview-agent/api/handler/interview/mianshi"
	api "ai-eino-interview-agent/api/model/mianshi"
	verifier "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	reportentry "ai-eino-interview-agent/chatApp/agent_service/evaluation"
	"ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/reporting"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	hv "ai-eino-interview-agent/chatApp/contract/interviewhybrid"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	dbmodel "ai-eino-interview-agent/internal/model"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	service "ai-eino-interview-agent/internal/service/interviewpersistence"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type hybridModel struct {
	model.ToolCallingChatModel
	calls atomic.Int32
	reply func(context.Context, []*schema.Message) (string, error)
}

func (m *hybridModel) Generate(ctx context.Context, in []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.calls.Add(1)
	raw, err := m.reply(ctx, in)
	if err != nil {
		return nil, err
	}
	return schema.AssistantMessage(raw, nil), nil
}

type hybridHarness struct {
	x                      *engineHarness
	q, atomic, interviewer *hybridModel
	options                service.HybridOptions
}

func newHybridHarness(t *testing.T, answers []string) *hybridHarness {
	t.Helper()
	x := newEngineHarness(t, "incorrect", int32(len(answers)))
	h := &hybridHarness{x: x}
	h.q = &hybridModel{reply: func(context.Context, []*schema.Message) (string, error) {
		return `{"completeness":"sufficient","depth":"sufficient","reasoning":"sufficient","engineering":"not_applicable","innovation":"not_applicable","strengths":[],"deficiencies":[],"follow_up_topics":[]}`, nil
	}}
	h.atomic = &hybridModel{reply: func(_ context.Context, msg []*schema.Message) (string, error) {
		var in ie.AssessmentInput
		raw := msg[1].Content
		at := strings.Index(raw, "{")
		if at < 0 {
			return "", errors.New("no atomic input")
		}
		if err := json.Unmarshal([]byte(raw[at:]), &in); err != nil {
			return "", err
		}
		claims := []fact.DraftClaim{}
		if in.Answer != "我知道了" {
			for _, quote := range strings.Split(in.Answer, "\n") {
				kind := "principle"
				if strings.Contains(quote, "Attention") || strings.Contains(quote, "余弦") || strings.Contains(quote, "cosine") {
					kind = "formula"
				}
				claims = append(claims, fact.DraftClaim{Quotes: []fact.DraftQuote{{Quote: quote, Occurrence: "1"}}, Claim: quote, ClaimType: kind, Negation: "affirmed", ConditionStatus: "not_expressed", ConditionTexts: []string{}, VersionStatus: "not_expressed", SpeechAct: "assertion", PublicCheckability: "public_technical", ImportanceHint: "core", PreliminaryVerdict: "unknown", PreliminarySeverity: "none", Reason: "offline extraction"})
			}
		}
		coverage := "declared_complete"
		if len(claims) == 0 {
			coverage = "no_checkable_claims"
		}
		data, _ := json.Marshal(fact.DraftAssessment{CoverageStatus: coverage, CoverageReason: "offline fixture", Claims: claims})
		return string(data), nil
	}}
	h.interviewer = &hybridModel{reply: func(_ context.Context, msg []*schema.Message) (string, error) {
		if strings.Contains(msg[1].Content, `"correction"`) {
			t.Error("interviewer answer leaked")
		}
		return `{"question_text":"请解释当前结论的依据与适用条件。"}`, nil
	}}
	atomicService, err := fact.NewAtomicService(context.Background(), h.atomic)
	if err != nil {
		t.Fatal(err)
	}
	h.options = service.HybridOptions{Fact: &fact.Pipeline{Atomic: atomicService}, QualityModel: h.q, InterviewerModel: h.interviewer, Topic: func(context.Context, repo.LoadedSession, ie.AssessmentInput) (fv.TrustedTopicContext, error) {
		return fv.TrustedTopicContext{SnapshotID: "owned-question/v1", SourceRef: "server-question", Topic: fv.TrustedText{Status: fv.Unconfirmed}, Variant: fv.TrustedText{Status: fv.Unconfirmed}, Version: fv.TrustedText{Status: fv.Unconfirmed}, Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}}}, nil
	}}
	x.options.Repository = x.r
	x.options.Pipeline = nil
	x.options.Observer = nil
	x.options.Hybrid = &h.options
	x.options.ModelTimeout = 12 * time.Second
	x.options.Transport = engineTransport(func(_ context.Context, v map[string]interface{}) (mianshi.DeliveryEvidence, error) {
		index := v["index"].(int)
		x.sends++
		if err := x.sm.SubmitAnswer(x.s.SessionID, int32(index), answers[index-1]); err != nil {
			t.Error(err)
		}
		return mianshi.DeliveryEvidence{Status: repo.Written, Reference: "offline hybrid write accepted"}, nil
	})
	return h
}
func TestHybridEngineMathRecurrenceAndReport(t *testing.T) {
	h := newHybridHarness(t, []string{"标准Attention的分母为d_k。", "标准Attention的分母为sqrt(d_k)。", "标准Attention的分母为d_k。", "标准Attention的分母为sqrt(d_k)。"})
	h.x.run(t)
	loaded := h.x.load(t)
	if loaded.Sources.Runs[0].SchemaVersion != p.HybridAssessmentV2 {
		t.Fatal("hybrid codec version missing")
	}
	t.Logf("HYBRID_STATE published=%d ended=%v verifications=%d runs=%d", loaded.State.Published, loaded.State.Ended, len(loaded.Verifications), len(loaded.Sources.Runs))
	for _, run := range loaded.Sources.Runs {
		t.Logf("RUN_DIAGNOSTIC %d fact=%+v", run.RunID, run.Fact.Error)
	}
	for _, binding := range loaded.Verifications {
		t.Logf("DETAIL_DIAGNOSTIC %d failure=%s error=%+v", binding.RunID, binding.Payload.Result.Failure, binding.Payload.Error)
	}
	if !loaded.State.Ended || loaded.State.Published != 4 || len(loaded.Verifications) != 4 || len(loaded.State.Errors) != 2 {
		t.Fatal("hybrid engine failed", loaded.State)
	}
	for _, record := range loaded.State.Errors {
		t.Logf("HYBRID_ERROR ErrorID=%s first=%d fact=%d status=%s followups=%d", record.ID, record.FirstQuestion, record.FirstFactIndex, record.Status, record.FollowUps)
		if record.Status != "resolved" || record.FollowUps != 1 {
			t.Fatal(record)
		}
	}
	for id, topic := range loaded.State.Topics {
		t.Logf("HYBRID_BUDGET TopicID=%s used=%d limit=%d", id, topic.FollowUpsUsed, topic.MaxFollowUps)
	}
	if h.atomic.calls.Load() != 4 || h.q.calls.Load() != 4 || h.interviewer.calls.Load() != 3 {
		t.Fatal("unexpected logical Generate", h.atomic.calls.Load(), h.q.calls.Load(), h.interviewer.calls.Load())
	}
	for _, binding := range loaded.Verifications {
		if binding.Payload.Calls.Association != 0 || binding.Payload.Calls.Rule != 1 {
			t.Fatal(binding.Payload.Calls)
		}
	}
	reopened := repo.ReopenOfflineRepository(t, h.x.r)
	restored, err := reopened.LoadOwned(context.Background(), h.x.key)
	for _, source := range restored.Snapshot.ErrorSources {
		detail, e := reopened.LoadVerification(context.Background(), h.x.key, source.Source)
		if e != nil || detail == nil || len(detail.Result.Envelope.RuleResults) == 0 {
			t.Fatal("owned persisted Details source", e)
		}
	}
	if err != nil || !reflect.DeepEqual(restored.State, loaded.State) || len(restored.Verifications) != 4 {
		t.Fatal("hybrid restore", err)
	}
	read, err := reopened.ResolveReport(context.Background(), h.x.key.UserID, h.x.key.ReportID)
	if err != nil {
		t.Fatal(err)
	}
	report, err := reporting.BuildHybridContext(read)
	if err != nil || len(report.Verification) != 4 || report.Base.Statistics.Resolved != 2 {
		t.Fatal(report, err)
	}
	if len(report.Verification[2].Relations) != 1 || report.Verification[2].Relations[0].Relation != "recurrence" {
		t.Fatal("recurrence report relation lost", report.Verification[2])
	}
	t.Logf("HYBRID_RECURRENCE previous=%s question=3 relation=%s", report.Verification[2].Relations[0].ErrorID, report.Verification[2].Relations[0].Relation)
	t.Logf("HYBRID_GENERATE Quality=%d Atomic=%d Interviewer=%d Association=0; report errors=%d resolved=%d", h.q.calls.Load(), h.atomic.calls.Load(), h.interviewer.calls.Load(), report.Base.Statistics.Errors, report.Base.Statistics.Resolved)
}

func TestHybridTrustedQuestionPrecision(t *testing.T) {
	for _, mode := range []string{"unspecified", "round4", "strict"} {
		t.Run(mode, func(t *testing.T) {
			h := newHybridHarness(t, []string{"cosine(a=[1,0],b=[1,1])=0.7071。"})
			topic := h.options.Topic
			h.options.Topic = func(ctx context.Context, l repo.LoadedSession, in ie.AssessmentInput) (fv.TrustedTopicContext, error) {
				value, err := topic(ctx, l, in)
				if mode != "unspecified" {
					precision := "round_decimal_places=4"
					if mode == "strict" {
						precision = "absolute_tolerance=1e-9"
					}
					value.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{fmt.Sprintf("VEC-COS precision question=%d; dialogue=%d; %s", in.QuestionIndex, l.Sources.Dialogues[0].ID, precision)}}
				}
				return value, err
			}
			h.x.run(t)
			l := h.x.load(t)
			claim := l.Verifications[0].Payload.Result.Envelope.Claims[0]
			want := ie.VerdictUnknown
			if mode == "round4" {
				want = ie.VerdictCorrect
			}
			if mode == "strict" {
				want = ie.VerdictIncorrect
			}
			if claim.FinalVerdict != want {
				t.Fatal("trusted precision", mode, claim)
			}
		})
	}
}

func TestHybridNonTargetCorrectionRemainsCandidate(t *testing.T) {
	h := newHybridHarness(t, []string{"标准Attention的分母为d_k。", "我知道了", "标准Attention的分母为sqrt(d_k)。", "我知道了"})
	reply := h.q.reply
	h.q.reply = func(ctx context.Context, msg []*schema.Message) (string, error) {
		raw, e := reply(ctx, msg)
		if strings.Contains(msg[1].Content, `"question_index":2`) {
			raw = strings.Replace(raw, `"depth":"sufficient"`, `"depth":"insufficient"`, 1)
		}
		return raw, e
	}
	h.x.run(t)
	l := h.x.load(t)
	plan := l.Verifications[2].Payload.Association
	if l.State.Questions[3].TargetErrorID != "" || plan == nil || len(plan.Proposals) != 1 || plan.Proposals[0].Relation != "corrected" {
		t.Fatal("non-target fixture", plan)
	}
	for _, record := range l.State.Errors {
		if record.Status == "resolved" {
			t.Fatal("spontaneous candidate resolved old target", record)
		}
	}
	read, err := h.x.r.ResolveReport(context.Background(), h.x.key.UserID, h.x.key.ReportID)
	if err != nil {
		t.Fatal(err)
	}
	c, err := reporting.BuildHybridContext(read)
	if err != nil || c.Base.Statistics.Resolved != 0 {
		t.Fatal("report promoted candidate", err)
	}
}

func TestHybridPrepareAndRepeatedPublicationBudget(t *testing.T) {
	x := newCombined(t, 2, 2)
	x.store.SetValue("interview_dialogues", 0, "answer", "标准Attention的分母为d_k。")
	h := newHybridHarness(t, []string{"unused"})
	hybrid, err := service.NewHybrid(x.r, h.options)
	if err != nil {
		t.Fatal(err)
	}
	x.s = hybrid
	result := x.assess(t, 1)
	before := x.load(t)
	if !result.Draft.Prepared || before.State.Topics[before.State.CurrentTopic].FollowUpsUsed != 0 {
		t.Fatal("prepare consumed budget", before.State)
	}
	x.publish(t, 2)
	after := x.load(t)
	if after.State.Topics[after.State.CurrentTopic].FollowUpsUsed != 1 {
		t.Fatal("publication budget", after.State)
	}
	for _, record := range journal(t, x).Commands {
		if record.ID != "send-2-confirm" {
			continue
		}
		var request requestWire
		var command repo.ConfirmationCommand
		if err = json.Unmarshal([]byte(record.Request), &request); err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(request.Body, &command); err != nil {
			t.Fatal(err)
		}
		receipt, e := x.r.ConfirmPublication(context.Background(), x.k, repo.CommandMeta{ID: record.ID, ExpectedVersion: request.ExpectedVersion}, command)
		if e != nil || !reflect.DeepEqual(receipt, record.Receipt) {
			t.Fatal("confirmation replay", e)
		}
	}
	restored := x.load(t)
	if !reflect.DeepEqual(after.State, restored.State) {
		t.Fatal("repeated confirmation consumed budget")
	}
	if h.atomic.calls.Load() != 1 || h.interviewer.calls.Load() != 1 {
		t.Fatal("publication replay reran models")
	}
}
func TestHybridSuppressedDuplicateContinuesAndSelectsIndependent(t *testing.T) {
	for _, independent := range []bool{false, true} {
		t.Run(fmt.Sprint(independent), func(t *testing.T) {
			third := "标准Attention的分母为d_k。"
			answers := []string{"标准Attention的分母为d_k。", "我知道了", third, "我知道了"}
			if independent {
				answers = []string{"Redis 的所有键永久存在。", "我知道了", "Redis 的所有键永久存在。\nHTTP 缓存不能过期。\nGo 的 goroutine 没有并发能力。\nRedis 不支持过期时间。\nHTTP 缓存始终不可配置。", "我知道了"}
			}
			h := newHybridHarness(t, answers)
			if independent {
				kb := newHybridRAG(t, false)
				cfg := kb.config(h.x.key.UserID, hybridEvidenceModel("refutes"), 3)
				h.options.Fact.RAG = &cfg
				h.options.AssociationModel = hybridIndependentModel()
			}
			limit := 3
			h.x.options.MaxFollowUps = &limit
			reply := h.q.reply
			h.q.reply = func(ctx context.Context, msg []*schema.Message) (string, error) {
				raw, e := reply(ctx, msg)
				var in ie.AssessmentInput
				_ = json.Unmarshal([]byte(msg[1].Content[strings.Index(msg[1].Content, "{"):]), &in)
				if in.QuestionIndex == 2 {
					raw = strings.Replace(raw, `"depth":"sufficient"`, `"depth":"insufficient"`, 1)
				}
				return raw, e
			}
			h.x.run(t)
			l := h.x.load(t)
			if l.State.Published != 4 || !l.State.Ended {
				t.Fatal("duplicate stalled Engine", l.State)
			}
			run := l.Sources.Runs[2]
			detail := l.Verifications[2].Payload
			if detail.Association == nil || len(detail.Association.RepeatedFactIndices) != 1 || detail.Association.RepeatedFactIndices[0] != 0 {
				t.Fatal("duplicate was not suppressed", detail.Association, detail.Result.Envelope.Claims, detail.Result.Envelope.Plan.Context.Rules)
			}
			want := 1
			if independent {
				want = 4
				calls := detail.Calls
				if calls.Quality+calls.Atomic+calls.Evidence+calls.Association+calls.Interviewer != 6 || calls.Evidence != 2 || calls.Select != 4 || calls.Search != 4 || detail.Result.Envelope.Claims[4].FinalizationStatus != fv.DeferredBudget {
					t.Fatal("budget/call bound", calls, detail.Result.Envelope.Claims[4])
				}
				t.Logf("HYBRID_MAX_CALLS Quality=%d Atomic=%d Evidence=%d Association=%d Interviewer=%d Select=%d Embedding=%d Search=%d total=6 fifth=deferred_budget", calls.Quality, calls.Atomic, calls.Evidence, calls.Association, calls.Interviewer, calls.Select, calls.Embedding, calls.Search)
				if run.Decision.Decision.FactIndex == nil || *run.Decision.Decision.FactIndex != 1 {
					t.Fatal("independent fact was not selected", run.Decision)
				}
			} else if run.Decision.Decision.Strategy != strategy.NewTopic {
				t.Fatal("no legal target fallback", run.Decision)
			}
			if independent && detail.Calls.Association != 1 {
				t.Fatal("association was not shared once", detail.Calls)
			}
			if len(l.State.Errors) != want {
				t.Fatal("duplicate counted", l.State.Errors)
			}
			if _, err := repo.ReopenOfflineRepository(t, h.x.r).LoadOwned(context.Background(), h.x.key); err != nil {
				t.Fatal("routing replay", err)
			}
			t.Logf("HYBRID_SUPPRESSION independent=%v errors=%d strategy=%s eligible=%v", independent, len(l.State.Errors), run.Decision.Decision.Strategy, detail.Eligible)
		})
	}
}

func hybridEvidenceModel(relation string) *hybridModel {
	return &hybridModel{reply: func(_ context.Context, msg []*schema.Message) (string, error) {
		var in struct {
			Claims []struct {
				ClaimID  string `json:"claim_id"`
				Evidence []struct {
					CitationID string       `json:"citation_id"`
					Chunk      domain.Chunk `json:"chunk"`
				} `json:"evidence"`
			} `json:"claims"`
		}
		if err := json.Unmarshal([]byte(msg[1].Content), &in); err != nil {
			return "", err
		}
		draft := verifier.EvidenceBatchDraft{Results: []verifier.EvidenceClaimDraft{}}
		for _, claim := range in.Claims {
			row := verifier.EvidenceClaimDraft{ClaimID: claim.ClaimID, Relation: relation, Reason: "offline evidence judgement", Citations: []verifier.EvidenceCitationDraft{}}
			n := 1
			if relation == "conflict" {
				n = 2
			}
			if relation == "insufficient" {
				n = 0
			}
			if len(claim.Evidence) < n {
				return "", errors.New("fixture evidence absent")
			}
			for _, e := range claim.Evidence[:n] {
				row.Citations = append(row.Citations, verifier.EvidenceCitationDraft{CitationID: e.CitationID, Quote: e.Chunk.Content})
			}
			draft.Results = append(draft.Results, row)
		}
		raw, _ := json.Marshal(draft)
		return string(raw), nil
	}}
}

func hybridIndependentModel() *hybridModel {
	return &hybridModel{reply: func(_ context.Context, msg []*schema.Message) (string, error) {
		var in struct {
			Pairs []struct {
				ClaimID      string `json:"claim_id"`
				ErrorID      string `json:"error_id"`
				CurrentQuote string `json:"current_quote"`
				OldQuote     string `json:"old_quote"`
			} `json:"pairs"`
		}
		if err := json.Unmarshal([]byte(msg[1].Content), &in); err != nil {
			return "", err
		}
		draft := verifier.AssociationDraft{Results: []verifier.AssociationRow{}}
		for _, pair := range in.Pairs {
			draft.Results = append(draft.Results, verifier.AssociationRow{ClaimID: pair.ClaimID, ErrorID: pair.ErrorID, Relation: "independent_new_error", OldQuote: pair.OldQuote, CurrentQuote: pair.CurrentQuote, Covered: []string{}, Missing: []string{}, Reason: "distinct offline technical propositions"})
		}
		raw, _ := json.Marshal(draft)
		return string(raw), nil
	}}
}

func TestHybridEngineRAGAndPartialDiagnostics(t *testing.T) {
	for _, mode := range []string{"supports", "refutes", "insufficient", "conflict", "no_match", "low", "unavailable", "partial", "bad_atomic", "quality_failure", "interviewer_failure", "both_failed", "rule_rag_conflict", "rag_failure"} {
		t.Run(mode, func(t *testing.T) {
			answer := "Redis 的所有键永久存在。"
			if mode == "rule_rag_conflict" {
				answer = "标准Attention的分母为d_k，且GPU吞吐量为100TFLOPS。"
			}
			if mode == "partial" {
				answer = "Redis 的所有键永久存在。\nGo 的 goroutine 没有并发能力。\nHTTP 缓存不能过期。\nRedis 不存在过期机制。"
			}
			h := newHybridHarness(t, []string{answer, "我知道了"})
			kb := newHybridRAG(t, false)
			m := hybridEvidenceModel(mode)
			if mode == "rag_failure" {
				m.reply = func(context.Context, []*schema.Message) (string, error) {
					return "", errors.New("offline evidence failure")
				}
			}
			if mode == "no_match" {
				kb.sdk.mode[1] = "empty"
			}
			if mode == "low" {
				kb.sdk.mode[1] = "low"
			}
			if mode == "unavailable" {
				kb.approval.revoked = true
			}
			if mode == "partial" {
				m = hybridEvidenceModel("refutes")
				reply := m.reply
				calls := 0
				m.reply = func(ctx context.Context, msg []*schema.Message) (string, error) {
					calls++
					if calls == 2 {
						return "", errors.New("offline second batch failure")
					}
					return reply(ctx, msg)
				}
			}
			if mode == "both_failed" {
				h.atomic.reply = func(context.Context, []*schema.Message) (string, error) { return `{}`, nil }
				h.q.reply = func(context.Context, []*schema.Message) (string, error) { return "", errors.New("offline both failed") }
			}
			if mode == "rule_rag_conflict" {
				m = hybridEvidenceModel("supports")
			}
			if mode == "bad_atomic" {
				h.atomic.reply = func(context.Context, []*schema.Message) (string, error) { return `{}`, nil }
			}
			if mode == "quality_failure" {
				h.q.reply = func(context.Context, []*schema.Message) (string, error) {
					return "", errors.New("offline quality failure")
				}
				m = hybridEvidenceModel("supports")
			}
			if mode == "interviewer_failure" {
				h.interviewer.reply = func(context.Context, []*schema.Message) (string, error) { return `{}`, nil }
				m = hybridEvidenceModel("supports")
			}
			cfg := kb.config(h.x.key.UserID, m, 3)
			h.options.Fact.RAG = &cfg
			h.x.run(t)
			l := h.x.load(t)
			if len(l.Verifications) == 0 {
				t.Fatal("no persisted failure diagnostics", l.State)
			}
			detail := l.Verifications[0].Payload
			run := l.Sources.Runs[0]
			switch mode {
			case "bad_atomic", "both_failed":
				if detail.Result.Envelope != nil || detail.Result.Failure != "extraction_failed" || run.Fact.Error == nil {
					t.Fatal(detail)
				}
			case "rag_failure":
				if detail.Result.Envelope == nil || run.Fact.Value != nil || len(l.State.Errors) != 0 || detail.Result.Envelope.Claims[0].FinalizationStatus != fv.FinalizationFailed {
					t.Fatal("RAG failure promoted", detail)
				}
			case "partial":
				if detail.Result.Envelope == nil || run.Fact.Value != nil || len(l.State.Errors) != 0 || detail.Result.Envelope.Claims[0].FinalVerdict != ie.VerdictIncorrect {
					t.Fatal("partial promoted or lost", detail.Result.Envelope.Claims, detail.Result.Envelope.Plan.Context.Rules)
				}
			default:
				if detail.Result.Envelope == nil {
					t.Fatal("envelope absent", detail)
				}
				claim := detail.Result.Envelope.Claims[0]
				if mode == "rule_rag_conflict" && (claim.DecisionBasis != "conflict" || detail.Calls.Rule != 1 || detail.Calls.Evidence != 1) {
					t.Fatal("real rule/RAG conflict absent", claim, detail.Calls)
				}
				if mode == "refutes" {
					if claim.FinalVerdict != ie.VerdictIncorrect || len(l.State.Errors) != 1 {
						t.Fatal(claim, l.State)
					}
				} else if mode == "supports" || mode == "quality_failure" || mode == "interviewer_failure" {
					if claim.FinalVerdict != ie.VerdictCorrect {
						t.Fatal(claim)
					}
				} else if claim.FinalVerdict != ie.VerdictUnknown || len(l.State.Errors) != 0 {
					t.Fatal("unverified became error", claim, l.State)
				}
			}
			if mode == "both_failed" && (run.Quality.Value != nil || run.Fact.Value != nil || run.WorkflowError == nil) {
				t.Fatal("both failures promoted", run)
			}
			if mode == "quality_failure" && (run.Quality.Error == nil || run.Fact.Value == nil) {
				t.Fatal("quality failure lost fact", run)
			}
			if mode == "interviewer_failure" && run.WorkflowError == nil {
				t.Fatal("interviewer failure lost")
			}
			reopened := repo.ReopenOfflineRepository(t, h.x.r)
			read, err := reopened.ResolveReport(context.Background(), h.x.key.UserID, h.x.key.ReportID)
			if err != nil {
				t.Fatal(err)
			}
			c, err := reporting.BuildHybridContext(read)
			if err != nil || len(c.Verification) == 0 {
				t.Fatal(c, err)
			}
			if mode == "refutes" || mode == "supports" {
				citation := c.Verification[0].Claims[0].Citations
				if len(citation) == 0 || citation[0].SourceID == "" || citation[0].Generation != kb.manifest.GenerationID {
					t.Fatal("persisted RAG citation missing", c)
				}
			}
			if detail.Calls.Embedding != detail.Calls.Search || detail.Calls.Search != detail.Calls.Select {
				t.Fatal("logical call accounting", detail.Calls)
			}
			if mode == "refutes" || mode == "partial" || mode == "rag_failure" {
				entry, calls := attachHybridReports(t, h)
				doc, e := entry.Summary(context.Background(), uint(h.x.key.UserID), h.x.key.ReportID)
				if e != nil {
					t.Fatal(e)
				}
				text := doc.(*dbmodel.InterviewEvaluation).Comment
				if mode != "rag_failure" && !strings.Contains(text, "CitationID=") {
					t.Fatal("formal report lacks persisted citation")
				}
				if mode == "rag_failure" && strings.Contains(text, "部分事实已完成核验") {
					t.Fatal("all failed report overstated completion")
				}
				if mode == "partial" && !strings.Contains(text, "未进入正式错误生命周期") {
					t.Fatal("partial report lifecycle overstated")
				}
				if calls.Load() != 1 {
					t.Fatal("report reran verification")
				}
			}
			t.Logf("HYBRID_RAG mode=%s atomic=%d evidence=%d select=%d rule=%d embedding=%d search=%d errors=%d failure=%s", mode, detail.Calls.Atomic, detail.Calls.Evidence, detail.Calls.Select, detail.Calls.Rule, kb.embedding.queries.Load(), kb.sdk.searches.Load(), len(l.State.Errors), detail.Result.Failure)
		})
	}
}

func TestHybridMixedHistoryAndLegacyDetails(t *testing.T) {
	x := newCombined(t, 2, 2)
	first := x.assess(t, 1)
	x.publish(t, 2)
	x.store.SaveAnswer(x.k, 2, first.Draft.QuestionText, "标准Attention的分母为d_k。")
	h := newHybridHarness(t, []string{"unused"})
	h.options.AssociationModel = hybridIndependentModel()
	hybrid, err := service.NewHybrid(x.r, h.options)
	if err != nil {
		t.Fatal(err)
	}
	op, err := hybrid.Start(context.Background(), x.request(2))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = hybrid.Resume(context.Background(), x.k, op); err != nil {
		t.Fatal(err)
	}
	l := x.load(t)
	_, err = hybrid.Finalize(context.Background(), x.k, repo.CommandMeta{ID: "mixed-end", ExpectedVersion: l.Snapshot.Version}, repo.FinalizeCommand{EndEventID: "mixed-ended", Reason: "mixed history complete", Unanswered: []int32{}})
	if err != nil {
		t.Fatal(err)
	}
	reopened := repo.ReopenOfflineRepository(t, x.r)
	read, err := reopened.ResolveReport(context.Background(), x.k.UserID, x.k.ReportID)
	if err != nil {
		t.Fatal(err)
	}
	c, err := reporting.BuildHybridContext(read)
	if err != nil || len(c.Verification) != 2 || c.Verification[0].Status != "legacy_unavailable" || c.Verification[1].Status != "hybrid" || c.Base.Statistics.Errors != 2 {
		t.Fatal("mixed history", c, err)
	}
	old, err := reopened.LoadVerification(context.Background(), x.k, p.FactSource{RunID: 1, FactIndex: 0})
	if err != nil || old != nil {
		t.Fatal("legacy source compatibility", err)
	}
	h.x.r, h.x.store, h.x.key = x.r, x.store, x.k
	entry, _ := attachHybridReports(t, h)
	if _, err = entry.Summary(context.Background(), uint(x.k.UserID), x.k.ReportID); err != nil {
		t.Fatal(err)
	}
}

func TestHybridEngineSingleSemanticAssociationLifecycle(t *testing.T) {
	for _, relation := range []string{"partly_corrected", "corrected", "failure"} {
		t.Run(relation, func(t *testing.T) {
			current := "Redis 键可过期但缓存不会失效。"
			if relation == "corrected" {
				current = "Redis 键支持过期失效。"
			}
			h := newHybridHarness(t, []string{"Redis 键永久存在且缓存不会失效。", current})
			kb := newHybridRAG(t, false)
			evidence := hybridEvidenceModel("refutes")
			if relation == "corrected" {
				refute, support := evidence.reply, hybridEvidenceModel("supports").reply
				evidence.reply = func(ctx context.Context, msg []*schema.Message) (string, error) {
					if strings.Contains(msg[1].Content, current) {
						return support(ctx, msg)
					}
					return refute(ctx, msg)
				}
			}
			cfg := kb.config(h.x.key.UserID, evidence, 3)
			h.options.Fact.RAG = &cfg
			semantic := hybridIndependentModel()
			semantic.reply = func(_ context.Context, msg []*schema.Message) (string, error) {
				if relation == "failure" {
					return `{}`, nil
				}
				var in struct {
					Pairs []struct {
						ClaimID      string `json:"claim_id"`
						ErrorID      string `json:"error_id"`
						OldQuote     string `json:"old_quote"`
						CurrentQuote string `json:"current_quote"`
					} `json:"pairs"`
				}
				if err := json.Unmarshal([]byte(msg[1].Content), &in); err != nil {
					return "", err
				}
				draft := verifier.AssociationDraft{Results: []verifier.AssociationRow{}}
				for _, pair := range in.Pairs {
					row := verifier.AssociationRow{ClaimID: pair.ClaimID, ErrorID: pair.ErrorID, Relation: relation, OldQuote: pair.OldQuote, CurrentQuote: pair.CurrentQuote, Covered: []string{pair.OldQuote}, Missing: []string{}, Reason: "offline verified obligation mapping"}
					if relation == "partly_corrected" {
						row.Covered = []string{"永久存在"}
						row.Missing = []string{"缓存不会失效"}
					}
					draft.Results = append(draft.Results, row)
				}
				raw, _ := json.Marshal(draft)
				return string(raw), nil
			}
			h.options.AssociationModel = semantic
			h.x.run(t)
			l := h.x.load(t)
			if len(l.Verifications) != 2 || len(l.State.Errors) != 1 || semantic.calls.Load() != 1 || l.Verifications[1].Payload.Calls.Association != 1 {
				t.Fatal("association repeated or lost", semantic.calls.Load(), l.State)
			}
			for _, record := range l.State.Errors {
				want := "partial"
				if relation == "corrected" {
					want = "resolved"
				}
				if relation == "failure" {
					want = "challenged"
				}
				if string(record.Status) != want {
					t.Fatal("semantic lifecycle", record)
				}
			}
			if relation == "failure" && l.Verifications[1].Payload.AssociationError == nil {
				t.Fatal("association failure diagnostics absent")
			}
			t.Logf("HYBRID_SEMANTIC relation=%s Generate=1 reused=preflight,prompt,events,commit,report", relation)
		})
	}
}

func TestHybridEngineCancellationPreservesPublishedDiagnostics(t *testing.T) {
	h := newHybridHarness(t, []string{"标准Attention的分母为d_k。"})
	h.x.options.ModelTimeout = 60 * time.Millisecond
	ready := make(chan struct{})
	reply := h.q.reply
	h.q.reply = func(ctx context.Context, msg []*schema.Message) (string, error) {
		defer close(ready)
		return reply(ctx, msg)
	}
	h.atomic.reply = func(ctx context.Context, _ []*schema.Message) (string, error) {
		select {
		case <-ready:
		case <-ctx.Done():
		}
		<-ctx.Done()
		return "", ctx.Err()
	}
	h.x.run(t)
	l := h.x.load(t)
	if len(l.Verifications) != 1 || len(l.State.Errors) != 0 || l.Sources.Runs[0].Fact.Error == nil || l.Sources.Runs[0].Quality.Value == nil {
		t.Fatal("canceled fact lost role diagnostics", l.State)
	}
	calls := l.Verifications[0].Payload.Calls
	if calls.Atomic != 1 || calls.Quality != 1 || calls.Interviewer != 0 {
		t.Fatal("cancel accounting", calls)
	}
	t.Logf("HYBRID_CANCEL Atomic=1 Quality=1 Interviewer=0 committed_diagnostics=1 errors=0 failure=%s", l.Verifications[0].Payload.Result.Failure)
}

type hybridFaultRepo struct {
	repo.HybridRepository
	h       *hybridHarness
	t       *testing.T
	mode    string
	calls   int
	meta    repo.CommandMeta
	command repo.HybridEvaluationCommand
}

func (f *hybridFaultRepo) CommitHybridEvaluation(ctx context.Context, k repo.OwnerKey, m repo.CommandMeta, c repo.HybridEvaluationCommand) (repo.CommitReceipt, error) {
	f.calls++
	f.meta, f.command = m, c
	beforeRuns := len(f.h.x.store.Rows("interview_assessment_runs"))
	beforeDetails := len(f.h.x.store.Rows("interview_verification_details"))
	beforeEvents := len(f.h.x.store.Rows("interview_state_events"))
	if f.calls == 1 {
		if f.mode == "lost" {
			f.h.x.store.LoseNextCommit()
		} else {
			f.h.x.store.FailNextSQL(f.mode)
		}
	}
	result, err := f.HybridRepository.CommitHybridEvaluation(ctx, k, m, c)
	if f.calls == 1 && f.mode != "lost" {
		if err == nil {
			f.t.Error("SQL failure not reached")
		}
		if beforeRuns != len(f.h.x.store.Rows("interview_assessment_runs")) || beforeDetails != len(f.h.x.store.Rows("interview_verification_details")) || beforeEvents != len(f.h.x.store.Rows("interview_state_events")) {
			f.t.Error("transaction was not rolled back")
		}
	}
	return result, err
}

func TestHybridAtomicCommitReplayAndBindingCorruption(t *testing.T) {
	for _, mode := range []string{"INSERT INTO `interview_verification_details`", "INSERT INTO `interview_state_events`", "lost"} {
		t.Run(mode, func(t *testing.T) {
			h := newHybridHarness(t, []string{"标准Attention的分母为d_k。"})
			f := &hybridFaultRepo{HybridRepository: h.x.r, h: h, t: t, mode: mode}
			h.x.options.Repository = f
			h.x.run(t)
			l := h.x.load(t)
			if len(l.Verifications) != 1 || len(l.State.Errors) != 1 || h.atomic.calls.Load() != 1 || h.q.calls.Load() != 1 || f.calls != 2 {
				t.Fatal("frozen command reran work or duplicated rows", f.calls, l.State)
			}
			receipt, err := h.x.r.CommitHybridEvaluation(context.Background(), h.x.key, f.meta, f.command)
			if err != nil || (receipt.RunID == nil || *receipt.RunID != l.Sources.Runs[0].RunID) {
				t.Fatal("exact replay", receipt, err)
			}
			changed := f.command
			payload, err := hv.Decode(changed.Details)
			if err != nil {
				t.Fatal(err)
			}
			payload.Result.Failure = "changed diagnostics"
			changed.Details, err = hv.Encode(payload)
			if err != nil {
				t.Fatal(err)
			}
			changed.Digest = hv.Digest(changed.Details)
			if _, err = h.x.r.CommitHybridEvaluation(context.Background(), h.x.key, f.meta, changed); !errors.Is(err, repo.ErrIdempotencyConflict) {
				t.Fatal("changed digest replay accepted", err)
			}
			// Matching the replaceable row's self-reported hash cannot replace the journal binding.
			h.x.store.SetValue("interview_verification_details", 0, "payload_json", []byte(changed.Details))
			h.x.store.SetValue("interview_verification_details", 0, "content_hash", changed.Digest)
			if _, err = repo.ReopenOfflineRepository(t, h.x.r).LoadOwned(context.Background(), h.x.key); err == nil {
				t.Fatal("rehashed detail corruption accepted")
			}
			t.Logf("HYBRID_ATOMIC mode=%s commits=%d Atomic=1 Quality=1 Rule=1 replay=stable changed_digest=rejected", mode, f.calls)
		})
	}
}

func attachHybridReports(t *testing.T, h *hybridHarness) (*reportentry.Entry, *atomic.Int32) {
	t.Helper()
	store, err := reporting.NewGormStore(repo.OfflineReportDB(h.x.r))
	if err != nil {
		t.Fatal(err)
	}
	calls := &atomic.Int32{}
	factory := func(_ context.Context, _ uint, kind reporting.Kind) (model.ToolCallingChatModel, error) {
		return &hybridModel{reply: func(_ context.Context, msg []*schema.Message) (string, error) {
			calls.Add(1)
			if !strings.Contains(msg[0].Content, "Hybrid报告v2") || strings.Contains(msg[0].Content, "Fact结论仅是模型初判，无RAG或外部证据") {
				t.Error("report prompt version mismatch")
			}
			parts := strings.SplitN(msg[1].Content, "report_context=", 2)
			if len(parts) != 2 {
				return "", errors.New("no report context")
			}
			var c reporting.HybridContext
			if err := json.Unmarshal([]byte(parts[1]), &c); err != nil {
				return "", err
			}
			if c.SchemaVersion != 2 || len(c.Verification) == 0 {
				t.Error("hybrid details did not reach report Agent")
			}
			start := strings.Index(msg[1].Content, "固定context_hash=") + len("固定context_hash=")
			hash := strings.SplitN(msg[1].Content[start:], "\n", 2)[0]
			if kind == reporting.Summary {
				dims := []map[string]interface{}{}
				for _, name := range []string{"知识", "推理", "深度", "边界", "表达"} {
					dims = append(dims, map[string]interface{}{"dimension_name": name, "evaluation": "模型解释", "score": 85})
				}
				raw, _ := json.Marshal(map[string]interface{}{"context_hash": hash, "comment": "模型分析", "dimensions": dims})
				return string(raw), nil
			}
			records := []map[string]interface{}{}
			for _, q := range c.Base.Questions {
				if q.Answered {
					records = append(records, map[string]interface{}{"question_index": q.QuestionIndex, "comment": dbmodel.AnswerRecordComment{Score: 85, KeyPoints: "原理", Difficulty: "medium", Strengths: "表达清楚", Weaknesses: "边界", Suggestion: "复习", KnowPoints: "知识", Thinking: "模型分析", Reference: "参考思路"}})
				}
			}
			raw, _ := json.Marshal(map[string]interface{}{"context_hash": hash, "records": records})
			return string(raw), nil
		}}, nil
	}
	entry, err := reportentry.NewEntry(store, factory, func(context.Context, uint, uint64) (*api.GetMianshiEvaluationResponse, error) {
		t.Error("hybrid fell back to legacy summary")
		return nil, errors.New("legacy forbidden")
	}, func(context.Context, uint, uint64) (*dbmodel.AnswerReport, error) {
		t.Error("hybrid fell back to legacy answers")
		return nil, errors.New("legacy forbidden")
	})
	if err != nil {
		t.Fatal(err)
	}
	return entry, calls
}

func TestHybridFormalReportsCacheAndCorruption(t *testing.T) {
	for _, mode := range []string{"cache", "metadata", "missing_detail", "unknown_detail", "rehashed_detail", "projection", "source", "routing"} {
		t.Run(mode, func(t *testing.T) {
			h := newHybridHarness(t, []string{"标准Attention的分母为d_k。", "标准Attention的分母为sqrt(d_k)。", "标准Attention的分母为d_k。", "标准Attention的分母为sqrt(d_k)。"})
			h.x.run(t)
			entry, calls := attachHybridReports(t, h)
			ctx := context.Background()
			user := uint(h.x.key.UserID)
			report := h.x.key.ReportID
			summary, err := entry.Summary(ctx, user, report)
			if err != nil {
				t.Fatal(err)
			}
			answers, err := entry.Answers(ctx, user, report)
			if err != nil || len(answers.Records) != 4 || !strings.Contains(summary.(*dbmodel.InterviewEvaluation).Comment, "Resolved=2") || !strings.Contains(summary.(*dbmodel.InterviewEvaluation).Comment, "rule_refuted") {
				t.Fatal("hybrid formal report absent", summary, err)
			}
			switch mode {
			case "metadata":
				rows := h.x.store.Rows("interview_evaluation")
				raw := strings.Replace(string(reportJSONBytes(rows[0]["dimensions"])), `"SchemaVersion":2`, `"SchemaVersion":99`, 1)
				h.x.store.SetValue("interview_evaluation", 0, "dimensions", []byte(raw))
			case "missing_detail":
				h.x.store.SetValue("interview_verification_details", 0, "run_id", int64(999))
			case "unknown_detail":
				h.x.store.SetValue("interview_verification_details", 0, "schema_version", "unsupported/v9")
			case "source":
				h.x.store.SetValue("interview_dialogues", 0, "answer", "altered answer")
			case "rehashed_detail", "projection", "routing":
				rows := h.x.store.Rows("interview_verification_details")
				payload, e := hv.Decode(reportJSONBytes(rows[0]["payload_json"]))
				if e != nil {
					t.Fatal(e)
				}
				if mode == "projection" {
					payload.ProjectionHash = strings.Repeat("0", 64)
				} else if mode == "routing" {
					payload.Eligible = []int{99}
				} else {
					payload.Result.Failure = "replaced"
				}
				raw, e := hv.Encode(payload)
				if e != nil {
					t.Fatal(e)
				}
				h.x.store.SetValue("interview_verification_details", 0, "payload_json", raw)
				h.x.store.SetValue("interview_verification_details", 0, "content_hash", hv.Digest(raw))
			}
			_, err = entry.Summary(ctx, user, report)
			if mode == "cache" {
				if err != nil {
					t.Fatal(err)
				}
				if _, err = entry.Answers(ctx, user, report); err != nil {
					t.Fatal(err)
				}
			} else if err == nil {
				t.Fatal("corrupt hybrid source/cache accepted")
			}
			if calls.Load() != 2 {
				t.Fatal("cache/corruption reran model", calls.Load())
			}
		})
	}
}
