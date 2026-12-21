package interviewpersistence

import (
	"context"
	"reflect"

	"ai-eino-interview-agent/chatApp/agent_service/fact"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/internal/perfdiag"
	factverification "ai-eino-interview-agent/internal/service/factverification"
	"github.com/cloudwego/eino/components/model"
)

// Stage54FactV2Bundle contains only fresh execution dependencies for one V2
// verification. It cannot supply a final Envelope or a precomputed verdict.
type Stage54FactV2Bundle struct {
	Request          fact.VerificationRouteRequestV2
	Rule             func(*fact.VerificationBudgetLedger) (factverification.Stage53RuleExecutor, error)
	Public           func(context.Context, *fact.VerificationBudgetLedger) (factverification.Stage53PublicExecutor, error)
	Code             factverification.Stage53CodeExecutor
	SemanticModel    model.ToolCallingChatModel
	RequestID        string
	BusinessContexts []factverification.Stage54BusinessContext
}

// Stage54FactV2Builder is the existing Stage5.1–5.4 assembly boundary. It must
// derive requirements, project authorization, Rule catalog and evidence
// executors from trusted server state; model output alone is insufficient.
type Stage54FactV2Builder interface {
	BuildStage54V2(
		context.Context,
		ie.AssessmentInput,
		fact.ClassifiedAtomicExtraction,
		fv.InputRef,
		fv.TrustedTopicContext,
	) (Stage54FactV2Bundle, error)
}

type AtomicFocusProvider interface {
	AtomicExtractionFocus(context.Context, ie.AssessmentInput, fv.InputRef) (*fact.AtomicExtractionFocus, error)
}

type Stage54FactV2BuilderFunc func(
	context.Context,
	ie.AssessmentInput,
	fact.ClassifiedAtomicExtraction,
	fv.InputRef,
	fv.TrustedTopicContext,
) (Stage54FactV2Bundle, error)

func (f Stage54FactV2BuilderFunc) BuildStage54V2(
	ctx context.Context,
	in ie.AssessmentInput,
	extraction fact.ClassifiedAtomicExtraction,
	ref fv.InputRef,
	topic fv.TrustedTopicContext,
) (Stage54FactV2Bundle, error) {
	return f(ctx, in, extraction, ref, topic)
}

type Stage54FactV2Verifier struct {
	Atomic          *fact.AtomicService
	Builder         Stage54FactV2Builder
	ExtractionCalls func() int
}

func NewStage54FactV2Verifier(
	atomic *fact.AtomicService,
	builder Stage54FactV2Builder,
	extractionCalls ...func() int,
) (*Stage54FactV2Verifier, error) {
	if atomic == nil || builder == nil || len(extractionCalls) > 1 ||
		len(extractionCalls) == 1 && extractionCalls[0] == nil {
		return nil, ErrInvalid
	}
	verifier := &Stage54FactV2Verifier{Atomic: atomic, Builder: builder}
	if len(extractionCalls) == 1 {
		verifier.ExtractionCalls = extractionCalls[0]
	}
	return verifier, nil
}

func (v *Stage54FactV2Verifier) VerifyV2(
	ctx context.Context,
	in ie.AssessmentInput,
	ref fv.InputRef,
	topic fv.TrustedTopicContext,
) (out FactV2Outcome, err error) {
	if v == nil || v.Atomic == nil || v.Builder == nil || ctx == nil {
		return out, ErrInvalid
	}
	ctx, totalStage := perfdiag.Start(ctx, "fact_total", "quality_fact")
	defer func() {
		status, code := "succeeded", ""
		if err != nil {
			status, code = "failed", perfdiag.ErrorCode(ctx, err, "fact_failed")
		}
		totalStage.Finish(ctx, status, code, factStageFields(out))
	}()
	before := 0
	if v.ExtractionCalls != nil {
		before = v.ExtractionCalls()
	}
	atomicCtx, atomicStage := perfdiag.Start(ctx, "fact_atomic", "quality_fact")
	var classified fact.ClassifiedAtomicExtraction
	var atomicErr error
	var focus *fact.AtomicExtractionFocus
	if provider, ok := v.Builder.(AtomicFocusProvider); ok {
		focus, atomicErr = provider.AtomicExtractionFocus(atomicCtx, in, ref)
	}
	if atomicErr == nil {
		classified, atomicErr = v.Atomic.ExtractAndClassifyWithFocus(atomicCtx, in, ref, focus)
	}
	if v.ExtractionCalls != nil {
		out.AtomicExtractionGenerate = v.ExtractionCalls() - before
	} else if atomicErr == nil {
		out.AtomicExtractionGenerate = 1
	}
	atomicStatus, atomicCode := "succeeded", ""
	if atomicErr != nil {
		atomicStatus = "failed"
		atomicCode = perfdiag.ErrorCode(atomicCtx, atomicErr, "fact_atomic_failed")
	}
	atomicStage.Finish(atomicCtx, atomicStatus, atomicCode, map[string]any{
		"atomic_generate":    out.AtomicExtractionGenerate,
		"classified_entries": len(classified.Extraction.Entries),
	})
	if atomicErr != nil {
		return out, atomicErr
	}
	ragCtx, ragStage := perfdiag.Start(ctx, "fact_rule_rag", "quality_fact")
	ragFinished := false
	defer func() {
		if ragFinished {
			return
		}
		status, code := "succeeded", ""
		if err != nil {
			status, code = "failed", perfdiag.ErrorCode(ragCtx, err, "fact_rule_rag_failed")
		}
		ragStage.Finish(ragCtx, status, code, factStageFields(out))
	}()
	bundle, err := v.Builder.BuildStage54V2(ragCtx, in, classified, ref, topic)
	if err != nil {
		return out, err
	}
	if bundle.SemanticModel == nil ||
		bundle.Request.Extraction.InputRef != ref ||
		bundle.Request.Requirements.InputRef != ref ||
		!reflect.DeepEqual(bundle.Request.Extraction, classified.Extraction) ||
		!reflect.DeepEqual(bundle.Request.Requirements, classified.Requirements) {
		return out, ErrInvalid
	}
	if err = bundle.Request.Validate(in.Answer); err != nil {
		return out, err
	}
	ledger, err := fact.NewVerificationBudgetLedgerV2(ragCtx, in.Answer, bundle.Request)
	if err != nil {
		return out, err
	}
	var rule factverification.Stage53RuleExecutor
	if bundle.Rule != nil {
		rule, err = bundle.Rule(ledger)
		if err != nil {
			return out, err
		}
	}
	var public factverification.Stage53PublicExecutor
	if bundle.Public != nil {
		public, err = bundle.Public(ragCtx, ledger)
		if err != nil {
			return out, err
		}
	}
	requestID := bundle.RequestID
	if requestID == "" {
		requestID = "stage54-v2:" + ref.Owner.SessionID + ":" + ref.AttemptID
	}
	result, err := factverification.RunStage54V2(ragCtx, ledger, factverification.Stage54V2Config{
		Stage53V2Config: factverification.Stage53V2Config{
			RequestID: requestID, Answer: in.Answer, QuestionText: in.Question,
			Scope: scopeForInputRef(ref), Rule: rule, Public: public,
			Code: bundle.Code,
		},
		Semantic: factverification.Stage54SemanticConfig{
			Model: bundle.SemanticModel,
		},
		BusinessContexts: bundle.BusinessContexts,
	})
	if err != nil {
		return out, err
	}
	out.Envelope, out.Metrics, out.Stage53 = result.Envelope, result.Metrics, result.Stage53.Metrics
	ragStage.Finish(ragCtx, "succeeded", "", factStageFields(out))
	ragFinished = true
	return out, nil
}

func factStageFields(out FactV2Outcome) map[string]any {
	correct, incorrect, unknown, other := 0, 0, 0, 0
	for i := range out.Envelope.Claims {
		switch out.Envelope.Claims[i].FinalVerdict {
		case ie.VerdictCorrect:
			correct++
		case ie.VerdictIncorrect:
			incorrect++
		case ie.VerdictUnknown:
			unknown++
		default:
			other++
		}
	}
	basisReuseRatio := 0.0
	if out.Stage53.FinalEvidenceCount > 0 {
		basisReuseRatio = float64(out.Stage53.ReusedEvidenceCount) / float64(out.Stage53.FinalEvidenceCount)
	}
	return map[string]any{
		"claims_count":                       len(out.Envelope.Claims),
		"verdict_correct":                    correct,
		"verdict_incorrect":                  incorrect,
		"verdict_unknown":                    unknown,
		"verdict_other":                      other,
		"rule_calls":                         out.Stage53.ActualRuleAttempts,
		"public_select_calls":                out.Stage53.ActualPublicSelectAttempts,
		"code_select_calls":                  out.Stage53.ActualCodeRAGAttempts,
		"incremental_code_rag_calls":         out.Stage53.ActualCodeLogicalRetrievals,
		"code_embedding_calls":               out.Stage53.CodeEmbeddingCalls,
		"code_search_calls":                  out.Stage53.CodeMilvusSearchCalls,
		"basis_assessment_points":            out.Stage53.BasisAssessmentPoints,
		"basis_relevant_points":              out.Stage53.BasisRelevantPoints,
		"basis_evidence_candidates":          out.Stage53.BasisEvidenceCandidates,
		"basis_reuse_count":                  out.Stage53.ReusedEvidenceCount,
		"basis_reuse_ratio":                  basisReuseRatio,
		"basis_reused_without_search_claims": out.Stage53.BasisReusedWithoutSearchClaims,
		"previous_basis_reuse_count":         out.Stage53.PreviousBasisReuseCount,
		"duplicate_evidence_items":           out.Stage53.DuplicateEvidenceItems,
		"evidence_generate_calls":            out.Metrics.ActualEvidenceGenerate,
		"model_claims":                       out.Metrics.ModelClaims,
		"valid_citations":                    out.Metrics.ValidCitations,
		"invalid_citations":                  out.Metrics.InvalidCitations,
	}
}

func scopeForInputRef(ref fv.InputRef) p.Scope {
	return p.Scope{
		UserID: ref.Owner.UserID, ReportID: ref.Owner.ReportID,
		SessionID: ref.Owner.SessionID,
	}
}
