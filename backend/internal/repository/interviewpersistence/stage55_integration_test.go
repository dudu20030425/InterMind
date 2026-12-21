package interviewpersistence_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/fact"
	a "ai-eino-interview-agent/chatApp/agent_service/fact/association"
	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/agent_service/reporting"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	hv "ai-eino-interview-agent/chatApp/contract/interviewhybrid"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	st "ai-eino-interview-agent/chatApp/contract/interviewstate"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	factverification "ai-eino-interview-agent/internal/service/factverification"
	svc "ai-eino-interview-agent/internal/service/interviewpersistence"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type stage55RuleV2Verifier struct{}

func (*stage55RuleV2Verifier) VerifyV2(
	ctx context.Context,
	in ie.AssessmentInput,
	ref fv.InputRef,
	topic fv.TrustedTopicContext,
) (svc.FactV2Outcome, error) {
	draft := fact.DraftAssessment{
		CoverageStatus: "declared_complete", CoverageReason: "stage55 rule fixture",
		Claims: []fact.DraftClaim{{
			Quotes: []fact.DraftQuote{{Quote: in.Answer, Occurrence: "1"}},
			Claim:  in.Answer, ClaimType: "formula", Negation: "affirmed",
			ConditionStatus: "not_expressed", ConditionTexts: []string{},
			VersionStatus: "not_expressed", SpeechAct: "assertion",
			PublicCheckability: "public_technical", ImportanceHint: "core",
			PreliminaryVerdict: "unknown", PreliminarySeverity: "none",
			Reason: "stage55 pending verification",
		}},
	}
	extraction, err := fact.ConvertAtomicDraft(in, ref, draft)
	if err != nil {
		return svc.FactV2Outcome{}, err
	}
	requirements, err := fv.NewVerificationRequirementEnvelope(
		in.Answer, extraction, []fv.ClaimRequirementDraft{{
			Scope: fv.ClaimScopePublic, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic},
		}})
	if err != nil {
		return svc.FactV2Outcome{}, err
	}
	routing := fv.RoutingContext{
		Policy: fv.DefaultRoutingPolicy(), Topic: topic,
		Rules:     fv.RuleCatalogView{SnapshotID: "stage55-rule-catalog/v1", Checks: []fv.RuleApplicability{}},
		Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeNotChecked},
		Budget: fv.BudgetSnapshot{
			Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1,
			ChargedLLMCalls: 1, RemainingMS: 8000,
		},
		Conflicts: []fv.TrustedConflict{},
	}
	hash, err := fv.ContentHash(in.Answer, extraction)
	if err != nil {
		return svc.FactV2Outcome{}, err
	}
	v1Request := fv.VerificationRouteRequest{
		SchemaVersion: fv.RoutingSchemaV1, Extraction: extraction,
		ExtractionContentHash: hash, Context: routing,
	}
	registry := rules.NewRegistry()
	binding, err := rules.BindAttention(in.Answer, v1Request,
		extraction.Entries[0].Claim.ClaimID, fv.RuleReference{RuleID: "ATT-SDP", RuleVersion: "v1"})
	if err != nil {
		return svc.FactV2Outcome{}, err
	}
	check, err := registry.CheckApplicability(ctx, in.Answer, v1Request, binding)
	if err != nil {
		return svc.FactV2Outcome{}, err
	}
	checks := []rules.ApplicabilityResult{check}
	routing.Rules, err = registry.Catalog(in.Answer, v1Request, checks)
	if err != nil {
		return svc.FactV2Outcome{}, err
	}
	request := fact.VerificationRouteRequestV2{
		SchemaVersion: fact.VerificationRouteRequestSchemaV2,
		Extraction:    extraction, Requirements: requirements, Context: routing,
		PrivateProject: fv.PrivateProjectAvailability{Status: fv.ProjectNotChecked},
	}
	if err := request.Validate(in.Answer); err != nil {
		return svc.FactV2Outcome{}, err
	}
	ledger, err := fact.NewVerificationBudgetLedgerV2(ctx, in.Answer, request)
	if err != nil {
		return svc.FactV2Outcome{}, err
	}
	ruleExecutor, err := fact.NewRuleExecutor(registry, ledger, checks)
	if err != nil {
		return svc.FactV2Outcome{}, err
	}
	result, err := factverification.RunStage54V2(ctx, ledger, factverification.Stage54V2Config{
		Stage53V2Config: factverification.Stage53V2Config{
			RequestID: "stage55-" + ref.AttemptID, Answer: in.Answer,
			QuestionText: in.Question,
			Scope: ip.Scope{
				UserID: ref.Owner.UserID, ReportID: ref.Owner.ReportID,
				SessionID: ref.Owner.SessionID,
			},
			Rule: ruleExecutor,
		},
		Semantic: factverification.Stage54SemanticConfig{Model: &stage55NoCallModel{}},
	})
	if err != nil {
		return svc.FactV2Outcome{}, err
	}
	return svc.FactV2Outcome{
		Envelope: result.Envelope, Metrics: result.Metrics, Stage53: result.Stage53.Metrics,
	}, nil
}

type stage55NoCallModel struct{}

func (*stage55NoCallModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return nil, errors.New("stage55 rule-only semantic call forbidden")
}

func (*stage55NoCallModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("stage55 rule-only stream forbidden")
}

func (*stage55NoCallModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return nil, errors.New("stage55 rule-only tools forbidden")
}

func stage55NewFactV2Adapter(t *testing.T) svc.FactV2Verifier {
	t.Helper()
	atomicModel := &hybridModel{reply: func(_ context.Context, messages []*schema.Message) (string, error) {
		var in ie.AssessmentInput
		raw := messages[1].Content
		start := strings.Index(raw, "{")
		if start < 0 || json.Unmarshal([]byte(raw[start:]), &in) != nil {
			return "", errors.New("stage55 adapter atomic input")
		}
		draft := fact.DraftAssessmentV2{
			CoverageStatus: "declared_complete", CoverageReason: "stage55 adapter fixture",
			Claims: []fact.DraftClaimV2{{
				Quotes: []fact.DraftQuote{{Quote: in.Answer, Occurrence: "1"}},
				Claim:  in.Answer, ClaimType: "formula",
				Subject: "Attention", Relation: "denominator", Object: in.Answer,
				Negation: "affirmed", ConditionStatus: "not_expressed", ConditionTexts: []string{},
				VersionStatus: "not_expressed", SpeechAct: "assertion",
				VerificationScope: "public", EvidenceDomains: []string{"public_technical"},
				ImportanceHint: "core", PreliminaryVerdict: "unknown", PreliminarySeverity: "none",
				Reason: "stage55 adapter extraction",
			}},
		}
		data, err := json.Marshal(draft)
		return string(data), err
	}}
	atomic, err := fact.NewAtomicService(context.Background(), atomicModel)
	if err != nil {
		t.Fatal(err)
	}
	adapter, err := svc.NewStage54FactV2Verifier(atomic,
		svc.Stage54FactV2BuilderFunc(func(
			ctx context.Context,
			in ie.AssessmentInput,
			classified fact.ClassifiedAtomicExtraction,
			ref fv.InputRef,
			topic fv.TrustedTopicContext,
		) (svc.Stage54FactV2Bundle, error) {
			hash, err := fv.ContentHash(in.Answer, classified.Extraction)
			if err != nil {
				return svc.Stage54FactV2Bundle{}, err
			}
			routing := fv.RoutingContext{
				Policy: fv.DefaultRoutingPolicy(), Topic: topic,
				Rules:     fv.RuleCatalogView{SnapshotID: "stage55-adapter-rules/v1", Checks: []fv.RuleApplicability{}},
				Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeNotChecked},
				Budget: fv.BudgetSnapshot{
					Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1,
					ChargedLLMCalls: 1, RemainingMS: 8000,
				},
				Conflicts: []fv.TrustedConflict{},
			}
			v1Request := fv.VerificationRouteRequest{
				SchemaVersion: fv.RoutingSchemaV1, Extraction: classified.Extraction,
				ExtractionContentHash: hash, Context: routing,
			}
			registry := rules.NewRegistry()
			binding, err := rules.BindAttention(in.Answer, v1Request,
				classified.Extraction.Entries[0].Claim.ClaimID,
				fv.RuleReference{RuleID: "ATT-SDP", RuleVersion: "v1"})
			if err != nil {
				return svc.Stage54FactV2Bundle{}, err
			}
			check, err := registry.CheckApplicability(ctx, in.Answer, v1Request, binding)
			if err != nil {
				return svc.Stage54FactV2Bundle{}, err
			}
			checks := []rules.ApplicabilityResult{check}
			routing.Rules, err = registry.Catalog(in.Answer, v1Request, checks)
			if err != nil {
				return svc.Stage54FactV2Bundle{}, err
			}
			request := fact.VerificationRouteRequestV2{
				SchemaVersion: fact.VerificationRouteRequestSchemaV2,
				Extraction:    classified.Extraction,
				Requirements:  classified.Requirements,
				Context:       routing,
				PrivateProject: fv.PrivateProjectAvailability{
					Status: fv.ProjectNotChecked,
				},
			}
			if err = request.Validate(in.Answer); err != nil {
				return svc.Stage54FactV2Bundle{}, err
			}
			return svc.Stage54FactV2Bundle{
				Request: request, RequestID: "stage55-adapter-" + ref.AttemptID,
				Rule: func(ledger *fact.VerificationBudgetLedger) (factverification.Stage53RuleExecutor, error) {
					return fact.NewRuleExecutor(registry, ledger, checks)
				},
				SemanticModel: &stage55NoCallModel{},
			}, nil
		}), func() int { return int(atomicModel.calls.Load()) })
	if err != nil {
		t.Fatal(err)
	}
	return adapter
}

type stage55FailedProjectionVerifier struct {
	inner stage55RuleV2Verifier
}

type stage55EarlyFailureVerifier struct {
	reason string
	err    error
}

func (v *stage55EarlyFailureVerifier) VerifyV2(
	context.Context,
	ie.AssessmentInput,
	fv.InputRef,
	fv.TrustedTopicContext,
) (svc.FactV2Outcome, error) {
	if v.err != nil {
		return svc.FactV2Outcome{}, v.err
	}
	return svc.FactV2Outcome{}, errors.New(v.reason)
}

type stage55LateVerifier struct {
	outcome svc.FactV2Outcome
	err     error
	started chan struct{}
	release chan struct{}
	done    chan struct{}
	once    sync.Once
}

func (v *stage55LateVerifier) VerifyV2(
	_ context.Context,
	in ie.AssessmentInput,
	ref fv.InputRef,
	topic fv.TrustedTopicContext,
) (svc.FactV2Outcome, error) {
	v.once.Do(func() { close(v.started) })
	<-v.release
	close(v.done)
	return v.outcome, v.err
}

func (v *stage55FailedProjectionVerifier) VerifyV2(
	ctx context.Context,
	in ie.AssessmentInput,
	ref fv.InputRef,
	topic fv.TrustedTopicContext,
) (svc.FactV2Outcome, error) {
	out, err := v.inner.VerifyV2(ctx, in, ref, topic)
	if err != nil || len(out.Envelope.Claims) != 1 {
		return out, err
	}
	claim := &out.Envelope.Claims[0]
	claim.FinalVerdict = ie.VerdictUnknown
	claim.FinalizationStatus = fv.FinalizationFailed
	claim.DecisionBasis = "operational_failure"
	claim.Severity = ie.SeverityNone
	claim.Reason = "synthetic independent task failure"
	claim.Correction = ""
	claim.CorrectionSupportStatus = ""
	claim.CorrectionEvidenceRefs = []string{}
	return out, nil
}

type stage55QuestionGenerator struct {
	calls int
	focus []*fv.VerificationContext
}

func (g *stage55QuestionGenerator) GenerateVerified(
	ctx context.Context,
	request strategy.Request,
	decision strategy.Decision,
	focus *fv.VerificationContext,
	eligible []int,
) (interviewnext.Question, error) {
	if err := ctx.Err(); err != nil {
		return interviewnext.Question{}, err
	}
	expected, err := strategy.RouteHybrid(ctx, request, eligible)
	if err != nil || !reflect.DeepEqual(expected, decision) {
		return interviewnext.Question{}, errors.New("stage55 question decision binding")
	}
	g.calls++
	g.focus = append(g.focus, focus)
	return interviewnext.Question{QuestionText: "stage55 generated question"}, nil
}

func (g *stage55QuestionGenerator) GenerateCalls() int { return 1 }

func TestStage55PublicV2LifecyclePersistence(t *testing.T) {
	x := newCombined(t, 6, 6)
	quality := &hybridModel{reply: func(context.Context, []*schema.Message) (string, error) {
		return `{"completeness":"sufficient","depth":"sufficient","reasoning":"sufficient","engineering":"not_applicable","innovation":"not_applicable","strengths":[],"deficiencies":[],"follow_up_topics":[]}`, nil
	}}
	generator := &stage55QuestionGenerator{}
	basisPublications := []int32{}
	service, err := svc.NewHybrid(x.r, svc.HybridOptions{
		FactV2: stage55NewFactV2Adapter(t), QualityModel: quality,
		QuestionGeneratorV2: generator,
		PublishQuestionBasis: func(_ context.Context, _ repo.OwnerKey, index int32, _ string) error {
			basisPublications = append(basisPublications, index)
			return nil
		},
		Topic: func(context.Context, repo.LoadedSession, ie.AssessmentInput) (fv.TrustedTopicContext, error) {
			return fv.TrustedTopicContext{
				SnapshotID: "stage55-topic/v1", SourceRef: "stage55",
				Topic:   fv.TrustedText{Status: fv.Confirmed, Text: "Attention"},
				Variant: fv.TrustedText{Status: fv.Unconfirmed},
				Version: fv.TrustedText{Status: fv.Unconfirmed},
				Prerequisites: fv.TrustedPrerequisites{
					Status: fv.Unconfirmed, Texts: []string{},
				},
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	x.s = service
	if _, err = x.r.LoadOwned(context.Background(), x.k); err != nil {
		t.Fatalf("stage55 repository load before start: %v", err)
	}
	wrong := "标准Attention的分母为d_k。"
	paraphrased := "标准缩放点积注意力的分母为d_k。"
	corrected := "标准Attention的分母为sqrt(d_k)。"
	x.store.SetValue("interview_dialogues", 0, "answer", wrong)

	operation, err := x.s.Start(context.Background(), x.request(1))
	if err != nil {
		t.Fatalf("stage55 start: %v", err)
	}
	first, err := x.s.Resume(context.Background(), x.k, operation)
	if err != nil {
		t.Fatalf("stage55 resume: %v result=%+v", err, first)
	}
	errorID := st.ErrorID(x.k.SessionID, 1, 0)
	loaded := x.load(t)
	if first.Decision.Decision.Strategy != "CORRECTIVE" ||
		loaded.State.Errors[errorID].Status != st.Detected ||
		len(loaded.V2Verifications) != 1 {
		t.Fatalf("first V2 lifecycle: %+v %+v", first.Decision, loaded.State.Errors)
	}
	if generator.calls != 1 || len(generator.focus) != 1 ||
		generator.focus[0] == nil || generator.focus[0].DecisionBasis != "rule_refuted" {
		t.Fatalf("V2 question focus not bound: %+v", generator.focus)
	}
	firstBinding := loaded.V2Verifications[0]
	verificationV2, err := x.r.LoadVerificationV2(context.Background(), x.k,
		loaded.Snapshot.ErrorSources[0].Source)
	if err != nil || verificationV2 == nil ||
		verificationV2.Envelope.SchemaVersion != fv.FusionV2 ||
		verificationV2.FactIndexToClaimID[0] != verificationV2.Envelope.Claims[0].AtomicClaim.ClaimID {
		t.Fatalf("V2 detail readback: %v %+v", err, verificationV2)
	}

	x.publish(t, 2)
	x.store.SaveAnswer(x.k, 2, first.Draft.QuestionText, paraphrased)
	second := x.assess(t, 2)
	loaded = x.load(t)
	plan := latestAssociationV2(t, loaded)
	if len(loaded.State.Errors) != 1 ||
		loaded.State.Errors[errorID].Status != st.Unresolved ||
		len(plan.Proposals) == 0 || plan.Proposals[0].Relation != "paraphrase_same_error" {
		t.Fatalf("repeat V2 association: %+v %+v", plan, loaded.State.Errors)
	}
	if len(generator.focus) < 2 || generator.focus[1] == nil ||
		generator.focus[1].Relation != "paraphrase_same_error" ||
		generator.focus[1].ErrorID != errorID ||
		generator.focus[1].TargetClaimID == "" {
		t.Fatalf("repeat V2 question focus: %+v", generator.focus)
	}

	x.publish(t, 3)
	x.store.SaveAnswer(x.k, 3, second.Draft.QuestionText, corrected)
	third := x.assess(t, 3)
	loaded = x.load(t)
	plan = latestAssociationV2(t, loaded)
	if len(plan.Proposals) == 0 || plan.Proposals[0].Relation != "corrected" ||
		loaded.State.Errors[errorID].Status != st.Resolved {
		t.Fatalf("correction V2 association: %+v %+v", plan, loaded.State.Errors)
	}

	x.publish(t, 4)
	x.store.SaveAnswer(x.k, 4, third.Draft.QuestionText, wrong)
	fourth := x.assess(t, 4)
	loaded = x.load(t)
	plan = latestAssociationV2(t, loaded)
	recurrenceErrorID := st.ErrorID(x.k.SessionID, 4, 0)
	if len(loaded.State.Errors) != 2 || len(plan.Proposals) == 0 ||
		plan.Proposals[0].Relation != "recurrence" ||
		plan.Proposals[0].ErrorID != errorID ||
		fourth.Draft == nil || fourth.Draft.TargetErrorID != recurrenceErrorID ||
		firstBinding.Payload.Association == nil ||
		loaded.V2Verifications[len(loaded.V2Verifications)-1].Payload.Calls.InterviewerGenerate != 1 {
		t.Fatalf("recurrence V2 association: %+v %+v", plan, loaded.State.Errors)
	}
	errorASource := loaded.State.Errors[errorID]
	errorBSource := loaded.State.Errors[recurrenceErrorID]
	if errorASource.Status != st.Resolved || errorBSource.Status != st.Detected {
		t.Fatalf("pre-fifth-round error states: A=%s B=%s", errorASource.Status, errorBSource.Status)
	}

	x.publish(t, 5)
	x.store.SaveAnswer(x.k, 5, fourth.Draft.QuestionText, corrected)
	fifth := x.assess(t, 5)
	loaded = x.load(t)
	plan = latestAssociationV2(t, loaded)
	if len(loaded.State.Errors) != 2 ||
		loaded.State.Errors[errorID].Status != st.Resolved ||
		loaded.State.Errors[recurrenceErrorID].Status != st.Resolved ||
		len(plan.Proposals) == 0 || plan.Proposals[0].Relation != "corrected" ||
		plan.Proposals[0].Status != "confirmed" ||
		plan.Proposals[0].ErrorID != recurrenceErrorID {
		t.Fatalf("fifth corrected V2 association: %+v %+v", plan, loaded.State.Errors)
	}
	fifthBinding := loaded.V2Verifications[len(loaded.V2Verifications)-1]
	fifthClaim := loaded.State.Questions[5]
	if fifth.EvaluationReceipt == nil || fifth.EvaluationReceipt.RunID == nil ||
		plan.Proposals[0].OriginalSource.RunID == 0 ||
		plan.Proposals[0].OriginalSource.RunID == *fifth.EvaluationReceipt.RunID ||
		plan.Proposals[0].ClaimID != fifthBinding.Payload.FactIndexToClaimID[0] ||
		fifthClaim.TargetErrorID != recurrenceErrorID {
		t.Fatalf("fifth round source binding: proposal=%+v receipt=%+v question=%+v",
			plan.Proposals[0], fifth.EvaluationReceipt, fifthClaim)
	}
	foundFifthCorrected := false
	for _, event := range loaded.Events {
		if event.QuestionIndex == 5 && event.Kind == st.Corrected &&
			event.TargetErrorID == recurrenceErrorID {
			foundFifthCorrected = true
		}
	}
	if !foundFifthCorrected {
		t.Fatal("fifth corrected event missing")
	}
	var sourceRuns = map[string]uint64{}
	for _, source := range loaded.Snapshot.ErrorSources {
		sourceRuns[source.ErrorID] = source.Source.RunID
	}
	if sourceRuns[errorID] != 1 || sourceRuns[recurrenceErrorID] != 4 {
		t.Fatalf("fifth round fact sources: %+v", sourceRuns)
	}

	x.publish(t, 6)
	loaded = x.load(t)
	if _, err = x.s.Finalize(context.Background(), x.k,
		repo.CommandMeta{ID: "stage55-end", ExpectedVersion: loaded.Snapshot.Version},
		repo.FinalizeCommand{EndEventID: "stage55-ended", Reason: "stage55 five-round lifecycle complete", Unanswered: []int32{6}}); err != nil {
		t.Fatalf("stage55 finalize: %v", err)
	}
	if !reflect.DeepEqual(basisPublications, []int32{2, 3, 4, 5, 6}) {
		t.Fatalf("question basis publication callbacks: %v", basisPublications)
	}
	reopened := repo.ReopenOfflineRepository(t, x.r)
	restored, err := reopened.LoadOwned(context.Background(), x.k)
	if err != nil || len(restored.V2Verifications) != 5 ||
		restored.V2Verifications[0].Digest != firstBinding.Digest {
		t.Fatalf("reopen V2 persistence: %v %+v", err, restored.V2Verifications)
	}
	read, err := reopened.ResolveReport(context.Background(), x.k.UserID, x.k.ReportID)
	if err != nil {
		t.Fatalf("stage55 report read: %v", err)
	}
	report, err := reporting.BuildHybridContext(read)
	if err != nil || len(report.Verification) != 5 ||
		report.Verification[0].Status != "hybrid_v2" ||
		report.Verification[0].SchemaVersion != hv.SchemaV2 ||
		len(report.Verification[0].FactIndexToClaimID) != 1 ||
		len(report.Verification[0].Claims) != 1 ||
		len(report.Verification[0].Claims[0].MethodResultsV2) == 0 ||
		report.Verification[0].Claims[0].ClaimID != report.Verification[0].FactIndexToClaimID[0] ||
		len(report.Verification[2].Relations) == 0 ||
		report.Verification[2].Relations[0].Relation != "corrected" ||
		len(report.Verification[3].Relations) == 0 ||
		report.Verification[3].Relations[0].Relation != "recurrence" ||
		report.Verification[3].Relations[0].ErrorID != errorID ||
		len(report.Verification[4].Relations) == 0 ||
		report.Verification[4].Relations[0].Relation != "corrected" ||
		report.Verification[4].Relations[0].ErrorID != recurrenceErrorID {
		t.Fatalf("V2 report compatibility: %v %+v", err, report)
	}
	if evidenceDir := os.Getenv("STAGE55_EVIDENCE_DIR"); evidenceDir != "" {
		if err = os.MkdirAll(evidenceDir, 0o755); err != nil {
			t.Fatalf("create stage55 evidence dir: %v", err)
		}
		evidence := map[string]any{
			"kind": "stage55_public_v2_cross_round_offline_evidence",
			"rounds": []map[string]any{
				{
					"question_index": 1, "answer": wrong,
					"decision": first.Decision, "draft": first.Draft,
				},
				{
					"question_index": 2, "answer": paraphrased,
					"decision": second.Decision, "draft": second.Draft,
				},
				{
					"question_index": 3, "answer": corrected,
					"decision": third.Decision, "draft": third.Draft,
				},
				{
					"question_index": 4, "answer": wrong,
					"decision": fourth.Decision, "draft": fourth.Draft,
				},
				{
					"question_index": 5, "answer": corrected,
					"decision": fifth.Decision, "draft": fifth.Draft,
				},
			},
			"errors":          loaded.State.Errors,
			"events":          loaded.Events,
			"error_sources":   loaded.Snapshot.ErrorSources,
			"verifications":   restored.V2Verifications,
			"report":          report,
			"digest_readback": firstBinding.Digest,
			"fifth_round": map[string]any{
				"error_id": recurrenceErrorID, "predecessor_error_id": errorID,
				"proposal": plan.Proposals[0], "receipt": fifth.EvaluationReceipt,
				"statuses": map[string]string{
					errorID:           string(restored.State.Errors[errorID].Status),
					recurrenceErrorID: string(restored.State.Errors[recurrenceErrorID].Status),
				},
				"fact_sources": sourceRuns,
			},
		}
		data, marshalErr := json.MarshalIndent(evidence, "", "  ")
		if marshalErr != nil {
			t.Fatalf("marshal stage55 evidence: %v", marshalErr)
		}
		if err = os.WriteFile(filepath.Join(evidenceDir, "stage55-v2-lifecycle.json"), data, 0o600); err != nil {
			t.Fatalf("write stage55 lifecycle evidence: %v", err)
		}
	}
	t.Logf("STAGE55_V2_LIFECYCLE errors=%d statuses=A:%s/B:%s generate association=%d interviewer=%d",
		len(loaded.State.Errors), loaded.State.Errors[errorID].Status,
		loaded.State.Errors[recurrenceErrorID].Status,
		plan.GenerateCalls, generator.calls)
}

func latestAssociationV2(t *testing.T, loaded repo.LoadedSession) a.Plan {
	t.Helper()
	if len(loaded.V2Verifications) == 0 || loaded.V2Verifications[len(loaded.V2Verifications)-1].Payload.Association == nil {
		t.Fatal("missing V2 association plan")
	}
	return *loaded.V2Verifications[len(loaded.V2Verifications)-1].Payload.Association
}

func TestStage55ProjectionFailurePreservesEnvelopeWithoutEligibility(t *testing.T) {
	x := newCombined(t, 2, 1)
	quality := &hybridModel{reply: func(context.Context, []*schema.Message) (string, error) {
		return `{"completeness":"sufficient","depth":"sufficient","reasoning":"sufficient","engineering":"not_applicable","innovation":"not_applicable","strengths":[],"deficiencies":[],"follow_up_topics":[]}`, nil
	}}
	generator := &stage55QuestionGenerator{}
	service, err := svc.NewHybrid(x.r, svc.HybridOptions{
		FactV2: &stage55FailedProjectionVerifier{}, QualityModel: quality,
		QuestionGeneratorV2: generator,
	})
	if err != nil {
		t.Fatal(err)
	}
	x.s = service
	if _, err = x.r.LoadOwned(context.Background(), x.k); err != nil {
		t.Fatalf("stage55 failure load before start: %v", err)
	}
	x.store.SetValue("interview_dialogues", 0, "answer", "标准Attention的分母为d_k。")
	op, err := x.s.Start(context.Background(), x.request(1))
	if err != nil {
		t.Fatal(err)
	}
	result, err := x.s.Resume(context.Background(), x.k, op)
	if err != nil {
		t.Fatalf("stage55 projection failure resume: %v result=%+v", err, result)
	}
	loaded := x.load(t)
	if len(loaded.State.Errors) != 0 || len(loaded.V2Verifications) != 1 ||
		generator.calls != 1 {
		t.Fatalf("projection failure advanced lifecycle: state=%+v details=%+v", loaded.State.Errors, loaded.V2Verifications)
	}
	detail := loaded.V2Verifications[0].Payload
	if detail.Fact.Status != feedback.Failed || detail.Fact.Value != nil ||
		detail.Error == nil || len(detail.Eligible) != 0 ||
		len(detail.Envelope.Claims) != 1 ||
		detail.Envelope.Claims[0].FinalizationStatus != fv.FinalizationFailed {
		t.Fatalf("projection failure detail: %+v", detail)
	}
	reopened := repo.ReopenOfflineRepository(t, x.r)
	restored, err := reopened.LoadOwned(context.Background(), x.k)
	if err != nil || len(restored.V2Verifications) != 1 ||
		restored.V2Verifications[0].Digest != loaded.V2Verifications[0].Digest ||
		restored.V2Verifications[0].Payload.Envelope.Claims[0].FinalizationStatus != fv.FinalizationFailed {
		t.Fatalf("projection failure readback: %v %+v", err, restored.V2Verifications)
	}
}

func TestStage55EarlyFactFailurePersistsWithoutEnvelope(t *testing.T) {
	for _, reason := range []string{"extraction_failed", "planner_failed"} {
		t.Run(reason, func(t *testing.T) {
			x := newCombined(t, 2, 1)
			quality := &hybridModel{reply: func(context.Context, []*schema.Message) (string, error) {
				return `{"completeness":"sufficient","depth":"sufficient","reasoning":"sufficient","engineering":"not_applicable","innovation":"not_applicable","strengths":[],"deficiencies":[],"follow_up_topics":[]}`, nil
			}}
			generator := &stage55QuestionGenerator{}
			service, err := svc.NewHybrid(x.r, svc.HybridOptions{
				FactV2: &stage55EarlyFailureVerifier{reason: reason}, QualityModel: quality,
				QuestionGeneratorV2: generator,
			})
			if err != nil {
				t.Fatal(err)
			}
			x.s = service
			x.store.SetValue("interview_dialogues", 0, "answer", "标准Attention的分母为d_k。")
			op, err := x.s.Start(context.Background(), x.request(1))
			if err != nil {
				t.Fatal(err)
			}
			result, err := x.s.Resume(context.Background(), x.k, op)
			if err != nil {
				t.Fatalf("early failure resume: %v result=%+v", err, result)
			}
			loaded := x.load(t)
			if len(loaded.V2Verifications) != 1 || len(loaded.State.Errors) != 0 ||
				generator.calls != 1 {
				t.Fatalf("early failure lifecycle: details=%d errors=%+v", len(loaded.V2Verifications), loaded.State.Errors)
			}
			detail := loaded.V2Verifications[0].Payload
			if detail.HasEnvelope() || detail.Fact.Status != feedback.Failed ||
				detail.Fact.Value != nil || len(detail.Eligible) != 0 ||
				len(detail.FactIndexToClaimID) != 0 {
				t.Fatalf("early failure detail: %+v", detail)
			}
			reopened := repo.ReopenOfflineRepository(t, x.r)
			restored, err := reopened.LoadOwned(context.Background(), x.k)
			if err != nil || len(restored.V2Verifications) != 1 ||
				restored.V2Verifications[0].Payload.HasEnvelope() ||
				restored.V2Verifications[0].Payload.Fact.Status != feedback.Failed {
				t.Fatalf("early failure readback: %v %+v", err, restored.V2Verifications)
			}
		})
	}
}

func TestStage55RealAdapterExtractionFailureStopsBeforePlanner(t *testing.T) {
	atomicModel := &hybridModel{reply: func(context.Context, []*schema.Message) (string, error) {
		return "{", nil
	}}
	atomic, err := fact.NewAtomicService(context.Background(), atomicModel)
	if err != nil {
		t.Fatal(err)
	}
	builderCalls := 0
	adapter, err := svc.NewStage54FactV2Verifier(atomic,
		svc.Stage54FactV2BuilderFunc(func(
			context.Context,
			ie.AssessmentInput,
			fact.ClassifiedAtomicExtraction,
			fv.InputRef,
			fv.TrustedTopicContext,
		) (svc.Stage54FactV2Bundle, error) {
			builderCalls++
			return svc.Stage54FactV2Bundle{}, nil
		}), func() int { return int(atomicModel.calls.Load()) })
	if err != nil {
		t.Fatal(err)
	}
	answer := "标准Attention的分母为d_k。"
	hash, _ := fv.AnswerHash(answer)
	ref := fv.InputRef{
		Owner:     fv.OwnerScope{UserID: 1, ReportID: 2, SessionID: "session"},
		AttemptID: "attempt", QuestionIndex: 1, DialogueID: 1, AnswerHash: hash,
	}
	in := ie.AssessmentInput{
		QuestionIndex: 1, Question: "Attention?", Answer: answer,
		Domain: "AI", Difficulty: "advanced", History: []ie.DialogueTurn{},
	}
	outcome, err := adapter.VerifyV2(context.Background(), in, ref, fv.TrustedTopicContext{
		SnapshotID: "topic", SourceRef: "owned-question",
		Topic:         fv.TrustedText{Status: fv.Confirmed, Text: "Attention"},
		Variant:       fv.TrustedText{Status: fv.Unconfirmed},
		Version:       fv.TrustedText{Status: fv.Unconfirmed},
		Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}},
	})
	if err == nil || builderCalls != 0 || outcome.Envelope.SchemaVersion != "" ||
		atomicModel.calls.Load() != 1 {
		t.Fatalf("extraction failure outcome=%+v builder=%d calls=%d err=%v",
			outcome, builderCalls, atomicModel.calls.Load(), err)
	}
}

func TestStage55FactV2CancellationDiscardsLateSuccess(t *testing.T) {
	x := newCombined(t, 2, 1)
	quality := &hybridModel{reply: func(context.Context, []*schema.Message) (string, error) {
		return `{"completeness":"sufficient","depth":"sufficient","reasoning":"sufficient","engineering":"not_applicable","innovation":"not_applicable","strengths":[],"deficiencies":[],"follow_up_topics":[]}`, nil
	}}
	answer := "标准Attention的分母为d_k。"
	hash, _ := fv.AnswerHash(answer)
	lateOutcome, err := (&stage55RuleV2Verifier{}).VerifyV2(
		context.Background(),
		ie.AssessmentInput{
			QuestionIndex: 1, Question: "question-1", Answer: answer,
			Domain: "Python", Difficulty: "advanced", History: []ie.DialogueTurn{},
		},
		fv.InputRef{
			Owner: fv.OwnerScope{
				UserID: x.k.UserID, ReportID: x.k.ReportID, SessionID: x.k.SessionID,
			},
			AttemptID: "attempt-1", QuestionIndex: 1, DialogueID: 1, AnswerHash: hash,
		},
		fv.TrustedTopicContext{
			SnapshotID: "owned-question/v1", SourceRef: "owned-question",
			Topic:   fv.TrustedText{Status: fv.Unconfirmed},
			Variant: fv.TrustedText{Status: fv.Unconfirmed},
			Version: fv.TrustedText{Status: fv.Unconfirmed},
			Prerequisites: fv.TrustedPrerequisites{
				Status: fv.Unconfirmed, Texts: []string{},
			},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	late := &stage55LateVerifier{
		outcome: lateOutcome,
		started: make(chan struct{}), release: make(chan struct{}), done: make(chan struct{}),
	}
	service, err := svc.NewHybrid(x.r, svc.HybridOptions{
		FactV2: late, QualityModel: quality, QuestionGeneratorV2: &stage55QuestionGenerator{},
	})
	if err != nil {
		t.Fatal(err)
	}
	x.s = service
	x.store.SetValue("interview_dialogues", 0, "answer", answer)
	op, err := x.s.Start(context.Background(), x.request(1))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan svc.Result, 1)
	resumeErr := make(chan error, 1)
	go func() {
		value, callErr := x.s.Resume(ctx, x.k, op)
		result <- value
		resumeErr <- callErr
	}()
	select {
	case <-late.started:
	case <-time.After(2 * time.Second):
		t.Fatal("late verifier did not start")
	}
	cancel()
	select {
	case <-resumeErr:
	case <-time.After(2 * time.Second):
		t.Fatal("canceled resume did not return")
	}
	close(late.release)
	select {
	case <-late.done:
	case <-time.After(2 * time.Second):
		t.Fatal("late verifier did not finish")
	}
	time.Sleep(20 * time.Millisecond)
	loaded := x.load(t)
	if len(loaded.State.Errors) != 0 || len(loaded.V2Verifications) != 0 ||
		len(loaded.State.Questions) != 1 {
		t.Fatalf("late success escaped cancellation: state=%+v details=%d", loaded.State, len(loaded.V2Verifications))
	}
	select {
	case value := <-result:
		if value.Draft != nil {
			t.Fatalf("canceled result published generation: %+v", value)
		}
	default:
	}
}

func TestStage55BothFactAndQualityModelFailureDegradesAndContinues(t *testing.T) {
	x := newCombined(t, 2, 1)
	quality := &hybridModel{reply: func(context.Context, []*schema.Message) (string, error) {
		return "", errors.New("quality failed")
	}}
	service, err := svc.NewHybrid(x.r, svc.HybridOptions{
		FactV2: &stage55EarlyFailureVerifier{reason: "fact failed"}, QualityModel: quality,
		QuestionGeneratorV2: &stage55QuestionGenerator{},
	})
	if err != nil {
		t.Fatal(err)
	}
	x.s = service
	x.store.SetValue("interview_dialogues", 0, "answer", "标准Attention的分母为d_k。")
	op, err := x.s.Start(context.Background(), x.request(1))
	if err != nil {
		t.Fatal(err)
	}
	result, resumeErr := x.s.Resume(context.Background(), x.k, op)
	if resumeErr != nil {
		if loaded, loadErr := x.r.LoadOwned(context.Background(), x.k); loadErr == nil {
			for i, run := range loaded.Sources.Runs {
				t.Logf("degraded_failure_run[%d] status=%s workflow=%s decision=%+v hash=%v quality=%s fact=%s", i, run.Status, run.WorkflowStatus, run.Decision, run.GeneratedQuestionHash, run.Quality.Status, run.Fact.Status)
			}
		}
		t.Fatalf("degradable both-role failure closed the interview: %v", resumeErr)
	}
	loaded := x.load(t)
	if len(loaded.V2Verifications) != 1 || len(loaded.State.Errors) != 0 || len(loaded.Sources.Runs) == 0 {
		t.Fatalf("both-failure persistence: details=%d state=%+v", len(loaded.V2Verifications), loaded.State)
	}
	detail := loaded.V2Verifications[0].Payload
	if detail.HasEnvelope() || detail.Fact.Status != feedback.Failed ||
		detail.Fact.Value != nil || len(detail.Eligible) != 0 || detail.Error == nil {
		t.Fatalf("both-failure detail: %+v", detail)
	}
	run := loaded.Sources.Runs[len(loaded.Sources.Runs)-1]
	if result.Decision == nil || !result.Decision.Decision.Degraded ||
		result.Decision.Decision.Strategy != strategy.NewTopic ||
		result.Decision.Decision.ReasonCode != strategy.NoPriorityIssue ||
		result.Draft == nil || run.Status != ip.AssessmentDegraded ||
		run.Quality.Status != feedback.Failed || run.Fact.Status != feedback.Failed ||
		run.WorkflowStatus != ip.Generated {
		t.Fatalf("degraded continuation mismatch: result=%+v run=%+v", result, run)
	}
}

func TestStage55BothSevereFailuresRetainFatalPath(t *testing.T) {
	x := newCombined(t, 2, 1)
	quality := &hybridModel{reply: func(context.Context, []*schema.Message) (string, error) {
		return "", errors.New("quality failed")
	}}
	service, err := svc.NewHybrid(x.r, svc.HybridOptions{
		FactV2:       &stage55EarlyFailureVerifier{err: fact.ErrVerificationBinding},
		QualityModel: quality, QuestionGeneratorV2: &stage55QuestionGenerator{},
	})
	if err != nil {
		t.Fatal(err)
	}
	x.s = service
	x.store.SetValue("interview_dialogues", 0, "answer", "标准Attention的分母为d_k。")
	op, err := x.s.Start(context.Background(), x.request(1))
	if err != nil {
		t.Fatal(err)
	}
	result, resumeErr := x.s.Resume(context.Background(), x.k, op)
	if resumeErr == nil || !strings.Contains(resumeErr.Error(), "both assessment roles failed") {
		t.Fatalf("severe both-failure path changed: %v", resumeErr)
	}
	if result.Decision != nil || result.Draft != nil {
		t.Fatalf("severe failure projected a continuation: %+v", result)
	}
}

func TestStage55V1V2MixedSessionReadback(t *testing.T) {
	x := newCombined(t, 2, 1)
	quality := &hybridModel{reply: func(context.Context, []*schema.Message) (string, error) {
		return `{"completeness":"sufficient","depth":"sufficient","reasoning":"sufficient","engineering":"not_applicable","innovation":"not_applicable","strengths":[],"deficiencies":[],"follow_up_topics":[]}`, nil
	}}
	atomicModel := &hybridModel{reply: func(_ context.Context, messages []*schema.Message) (string, error) {
		var in ie.AssessmentInput
		raw := messages[1].Content
		start := strings.Index(raw, "{")
		if start < 0 || json.Unmarshal([]byte(raw[start:]), &in) != nil {
			return "", errors.New("stage55 mixed atomic input")
		}
		data, err := json.Marshal(fact.DraftAssessment{
			CoverageStatus: "declared_complete", CoverageReason: "stage55 mixed fixture",
			Claims: []fact.DraftClaim{{
				Quotes: []fact.DraftQuote{{Quote: in.Answer, Occurrence: "1"}},
				Claim:  in.Answer, ClaimType: "formula", Negation: "affirmed",
				ConditionStatus: "not_expressed", ConditionTexts: []string{},
				VersionStatus: "not_expressed", SpeechAct: "assertion",
				PublicCheckability: "public_technical", ImportanceHint: "core",
				PreliminaryVerdict: "unknown", PreliminarySeverity: "none",
				Reason: "stage55 mixed extraction",
			}},
		})
		return string(data), err
	}}
	atomic, err := fact.NewAtomicService(context.Background(), atomicModel)
	if err != nil {
		t.Fatal(err)
	}
	interviewer := &hybridModel{reply: func(context.Context, []*schema.Message) (string, error) {
		return `{"question_text":"stage55 V1 question"}`, nil
	}}
	v1, err := svc.NewHybrid(x.r, svc.HybridOptions{
		Fact: &fact.Pipeline{Atomic: atomic}, QualityModel: quality, InterviewerModel: interviewer,
	})
	if err != nil {
		t.Fatal(err)
	}
	x.s = v1
	if _, err = x.r.LoadOwned(context.Background(), x.k); err != nil {
		t.Fatalf("stage55 mixed load before start: %v", err)
	}
	x.store.SetValue("interview_dialogues", 0, "answer", "标准Attention的分母为d_k。")
	firstStart, err := x.s.Start(context.Background(), x.request(1))
	if err != nil {
		t.Fatal(err)
	}
	first, err := x.s.Resume(context.Background(), x.k, firstStart)
	if err != nil {
		t.Fatal(err)
	}
	x.publish(t, 2)
	generator := &stage55QuestionGenerator{}
	v2, err := svc.NewHybrid(x.r, svc.HybridOptions{
		FactV2: &stage55RuleV2Verifier{}, QualityModel: quality, QuestionGeneratorV2: generator,
		Topic: func(context.Context, repo.LoadedSession, ie.AssessmentInput) (fv.TrustedTopicContext, error) {
			return fv.TrustedTopicContext{
				SnapshotID: "stage55-mixed-topic/v1", SourceRef: "stage55-mixed",
				Topic:   fv.TrustedText{Status: fv.Confirmed, Text: "Attention"},
				Variant: fv.TrustedText{Status: fv.Unconfirmed},
				Version: fv.TrustedText{Status: fv.Unconfirmed},
				Prerequisites: fv.TrustedPrerequisites{
					Status: fv.Unconfirmed, Texts: []string{},
				},
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	x.s = v2
	x.store.SaveAnswer(x.k, 2, first.Draft.QuestionText, "标准Attention的分母为sqrt(d_k)。")
	secondStart, err := x.s.Start(context.Background(), x.request(2))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = x.s.Resume(context.Background(), x.k, secondStart); err != nil {
		t.Fatal(err)
	}
	loaded := x.load(t)
	if len(loaded.Verifications) != 1 || len(loaded.V2Verifications) != 1 ||
		len(loaded.Sources.Runs) != 2 {
		t.Fatalf("mixed history: v1=%d v2=%d runs=%d",
			len(loaded.Verifications), len(loaded.V2Verifications), len(loaded.Sources.Runs))
	}
	reopened := repo.ReopenOfflineRepository(t, x.r)
	restored, err := reopened.LoadOwned(context.Background(), x.k)
	if err != nil || len(restored.Verifications) != 1 || len(restored.V2Verifications) != 1 ||
		restored.Verifications[0].Digest != loaded.Verifications[0].Digest ||
		restored.V2Verifications[0].Digest != loaded.V2Verifications[0].Digest {
		t.Fatalf("mixed readback: %v v1=%+v v2=%+v", err, restored.Verifications, restored.V2Verifications)
	}
}
