package fact

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"ai-eino-interview-agent/chatApp/agent/fact_verifier"
	"ai-eino-interview-agent/chatApp/agent_service/structured"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	"ai-eino-interview-agent/internal/perfdiag"
	"github.com/cloudwego/eino/components/model"
)

const (
	// Latency experiment: widen the atomic extraction/classification window
	// while retaining a finite, enforced deadline.
	DefaultAtomicExtractionTimeout = perfdiag.AtomicExtractionTimeout
	MaxAtomicMessageBytes          = 48 << 10 // Controlled message text, not Provider wire size or tokens.
)

// AtomicService holds only immutable execution configuration. Every call creates
// its own Agent/Runner/session. Concurrent calls require a concurrency-safe
// injected model; cancellation requires that model's cooperation to stop work.
type AtomicService struct {
	model   model.ToolCallingChatModel
	timeout time.Duration
}

// NewAtomicService accepts zero or one positive timeout override. It validates
// construction without model execution, provider configuration or environment I/O.
func NewAtomicService(ctx context.Context, chatModel model.ToolCallingChatModel, timeout ...time.Duration) (*AtomicService, error) {
	budget := DefaultAtomicExtractionTimeout
	if len(timeout) > 1 {
		return nil, fmt.Errorf("atomic service: at most one timeout required")
	}
	if len(timeout) == 1 {
		budget = timeout[0]
	}
	if budget <= 0 {
		return nil, fmt.Errorf("atomic service: timeout must be positive")
	}
	if _, err := fact_verifier.NewAtomicAgent(ctx, chatModel); err != nil {
		return nil, err
	}
	return &AtomicService{model: chatModel, timeout: budget}, nil
}

func validateAtomicMessageCapacity(system, user string) error {
	if len(system) > MaxAtomicMessageBytes || len(user) > MaxAtomicMessageBytes-len(system) {
		return fmt.Errorf("atomic messages: controlled text capacity exceeded")
	}
	return nil
}

// atomicExecutionError deliberately discards provider/runner error text and
// unwrap chains. Only standard Context causes are allowed across this boundary.
func atomicExecutionError(ctx context.Context, stage string, cause error) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("atomic %s: %w", stage, err)
	}
	for _, err := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(cause, err) {
			return fmt.Errorf("atomic %s: %w", stage, err)
		}
	}
	return fmt.Errorf("atomic %s: failed", stage)
}

// ExtractAndPrecheck returns a validated extraction/preliminary envelope, never
// a final verdict. ref is trusted caller input, not a model assertion of identity.
// Callers must not mutate arguments while the initial snapshot is being copied.
// Later changes to their History backing array cannot change this execution.
func (s *AtomicService) ExtractAndPrecheck(ctx context.Context, input intervieweval.AssessmentInput, ref fv.InputRef) (fv.ExtractionEnvelope, error) {
	var zero fv.ExtractionEnvelope
	if ctx == nil {
		return zero, fmt.Errorf("atomic service: context is required")
	}
	if err := ctx.Err(); err != nil {
		return zero, fmt.Errorf("atomic context: %w", err)
	}
	if s == nil || s.model == nil || s.timeout <= 0 {
		return zero, fmt.Errorf("atomic service: uninitialized service")
	}
	execCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	snapshot := input
	snapshot.History = append([]intervieweval.DialogueTurn(nil), input.History...)
	payload, err := BuildAtomicExtractionInput(snapshot)
	if err != nil {
		return zero, atomicExecutionError(execCtx, "input", err)
	}
	if err = ref.Validate(snapshot.Answer); err != nil {
		return zero, atomicExecutionError(execCtx, "input_ref", err)
	}
	if ref.QuestionIndex != snapshot.QuestionIndex {
		return zero, atomicExecutionError(execCtx, "input_ref", nil)
	}
	if err = validateAtomicMessageCapacity(fact_verifier.AtomicExtractionInstruction, string(payload)); err != nil {
		return zero, atomicExecutionError(execCtx, "messages", err)
	}
	if err = execCtx.Err(); err != nil {
		return zero, atomicExecutionError(execCtx, "context", err)
	}
	a, err := fact_verifier.NewAtomicAgent(execCtx, s.model)
	if err != nil {
		return zero, atomicExecutionError(execCtx, "execution", err)
	}
	raw, err := structured.RunText(execCtx, a, string(payload))
	if execCtx.Err() != nil || err != nil {
		return zero, atomicExecutionError(execCtx, "execution", err)
	}
	draft, err := DecodeAtomicDraft(raw)
	if err != nil {
		return zero, atomicExecutionError(execCtx, "decode", err)
	}
	envelope, err := ConvertAtomicDraft(snapshot, ref, draft)
	if err != nil {
		return zero, atomicExecutionError(execCtx, "conversion", err)
	}
	if err = execCtx.Err(); err != nil {
		return zero, atomicExecutionError(execCtx, "context", err)
	}
	return envelope, nil
}

// ExtractAndClassify is the explicit Opt2 Stage5.1 path. It performs exactly
// one ChatModel Generate through the Eino Agent/Runner, then returns the
// unchanged V1 claim shape plus the V2 requirement outer contract. It performs
// no project read, route execution, budget allocation or final fact decision.
func (s *AtomicService) ExtractAndClassify(ctx context.Context, input intervieweval.AssessmentInput, ref fv.InputRef) (ClassifiedAtomicExtraction, error) {
	return s.ExtractAndClassifyWithFocus(ctx, input, ref, nil)
}

func (s *AtomicService) ExtractAndClassifyWithFocus(
	ctx context.Context,
	input intervieweval.AssessmentInput,
	ref fv.InputRef,
	focus *AtomicExtractionFocus,
) (ClassifiedAtomicExtraction, error) {
	var zero ClassifiedAtomicExtraction
	if ctx == nil {
		return zero, fmt.Errorf("atomic classification: context is required")
	}
	if err := ctx.Err(); err != nil {
		return zero, fmt.Errorf("atomic classification context: %w", err)
	}
	if s == nil || s.model == nil || s.timeout <= 0 {
		return zero, fmt.Errorf("atomic classification: uninitialized service")
	}
	execCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	focusPoints := 0
	if focus != nil {
		focusPoints = len(focus.AssessmentPoints)
	}
	snapshot := input
	snapshot.History = append([]intervieweval.DialogueTurn(nil), input.History...)
	payload, err := BuildAtomicExtractionInput(snapshot)
	if err != nil {
		return zero, perfdiag.WithCode(atomicExecutionError(execCtx, "input", err), "fact_atomic_input_invalid")
	}
	instruction := fact_verifier.AtomicClassificationInstruction
	if focus != nil && focus.ProjectGrounded {
		if err := focus.Validate(); err != nil {
			return zero, perfdiag.WithCode(atomicExecutionError(execCtx, "input", err), "fact_atomic_focus_invalid")
		}
		instruction = fact_verifier.ProjectAtomicClassificationInstruction
		focused, focusErr := BuildAtomicExtractionInputWithFocus(snapshot, focus)
		if focusErr == nil {
			payload = focused
		} else if !strings.Contains(focusErr.Error(), "capacity exceeded") {
			return zero, perfdiag.WithCode(atomicExecutionError(execCtx, "input", focusErr), "fact_atomic_focus_input_invalid")
		}
	}
	if err = ref.Validate(snapshot.Answer); err != nil {
		return zero, perfdiag.WithCode(atomicExecutionError(execCtx, "input_ref", err), "fact_atomic_input_ref_invalid")
	}
	if ref.QuestionIndex != snapshot.QuestionIndex {
		return zero, perfdiag.WithCode(atomicExecutionError(execCtx, "input_ref", nil), "fact_atomic_question_mismatch")
	}
	if err = validateAtomicMessageCapacity(instruction, string(payload)); err != nil {
		return zero, perfdiag.WithCode(atomicExecutionError(execCtx, "messages", err), "fact_atomic_message_capacity")
	}
	if err = execCtx.Err(); err != nil {
		return zero, perfdiag.WithCode(atomicExecutionError(execCtx, "context", err), atomicContextCode(err))
	}
	a, err := fact_verifier.NewAtomicClassificationAgentWithInstruction(execCtx, s.model, instruction)
	if err != nil {
		code := "fact_atomic_agent_construction_failed"
		if execCtx.Err() != nil {
			code = atomicContextCode(execCtx.Err())
		}
		return zero, perfdiag.WithCode(atomicExecutionError(execCtx, "execution", err), code)
	}
	collectCtx, collectStage := perfdiag.Start(execCtx, "fact_atomic_collect", "quality_fact")
	raw, err := structured.RunText(collectCtx, a, string(payload))
	if execCtx.Err() != nil || err != nil {
		info := structured.ClassifyRunError(err)
		code := atomicRunErrorCode(info.Code)
		if execCtx.Err() != nil {
			code = atomicContextCode(execCtx.Err())
		}
		collectStage.Finish(collectCtx, "failed", code, map[string]any{
			"runner_code":     info.Code,
			"candidate_count": info.Candidates,
			"response_bytes":  len(raw),
			"input_bytes":     len(payload),
			"focus_points":    focusPoints,
		})
		return zero, perfdiag.WithCode(atomicExecutionError(execCtx, "execution", err), code)
	}
	collectStage.Finish(collectCtx, "succeeded", "", map[string]any{
		"runner_code":     "ok",
		"candidate_count": 1,
		"response_bytes":  len(raw),
		"input_bytes":     len(payload),
		"focus_points":    focusPoints,
	})

	decodeCtx, decodeStage := perfdiag.Start(execCtx, "fact_atomic_decode", "quality_fact")
	draft, err := DecodeAtomicDraftV2(raw)
	if err != nil {
		code := atomicDecodeCode(err)
		decodeStage.Finish(decodeCtx, "failed", code, map[string]any{
			"output_bytes": len(raw),
			"claim_count":  0,
		})
		return zero, perfdiag.WithCode(atomicExecutionError(execCtx, "decode", err), code)
	}
	rawClaimCount := len(draft.Claims)
	projectSimplified := false
	if focus != nil && focus.ProjectGrounded {
		draft = simplifyProjectAtomicDraft(draft, focus)
		projectSimplified = true
	}
	decodeStage.Finish(decodeCtx, "succeeded", "", map[string]any{
		"output_bytes":       len(raw),
		"raw_claim_count":    rawClaimCount,
		"claim_count":        len(draft.Claims),
		"project_simplified": projectSimplified,
	})

	convertCtx, convertStage := perfdiag.Start(execCtx, "fact_atomic_convert", "quality_fact")
	result, rejectedClaimCount, err := convertAtomicDraftV2Partial(snapshot, ref, draft)
	if err != nil {
		code := atomicConversionCode(err)
		convertStage.Finish(convertCtx, "failed", code, map[string]any{
			"claim_count":          len(draft.Claims),
			"entry_count":          0,
			"output_bytes":         len(raw),
			"rejected_claim_count": rejectedClaimCount,
		})
		return zero, perfdiag.WithCode(atomicExecutionError(execCtx, "conversion", err), code)
	}
	convertStage.Finish(convertCtx, "succeeded", "", map[string]any{
		"claim_count":             len(draft.Claims),
		"entry_count":             len(result.Extraction.Entries),
		"rejected_claim_count":    rejectedClaimCount,
		"output_bytes":            len(raw),
		"condition_not_expressed": countAtomicConditions(result, fv.NotExpressed),
		"condition_expressed":     countAtomicConditions(result, fv.Expressed),
		"condition_unknown":       countAtomicConditions(result, fv.ContextUnknown),
		"negation_affirmed":       countAtomicNegations(result, fv.Affirmed),
		"negation_negated":        countAtomicNegations(result, fv.Negated),
		"negation_unknown":        countAtomicNegations(result, fv.NegationUnknown),
		"version_not_expressed":   countAtomicVersions(result, fv.NotExpressed),
		"version_expressed":       countAtomicVersions(result, fv.Expressed),
		"version_unknown":         countAtomicVersions(result, fv.ContextUnknown),
		"scope_public":            countAtomicScopes(result, fv.ClaimScopePublic),
		"scope_private":           countAtomicScopes(result, fv.ClaimScopePrivate),
		"scope_mixed":             countAtomicScopes(result, fv.ClaimScopeMixed),
		"scope_unknown":           countAtomicScopes(result, fv.ClaimScopeUnknown),
		"scope_non_assertion":     countAtomicScopes(result, fv.ClaimScopeNonAssertion),
		"scope_not_applicable":    countAtomicScopes(result, fv.ClaimScopeNotApplicable),
	})
	if err = execCtx.Err(); err != nil {
		return zero, perfdiag.WithCode(atomicExecutionError(execCtx, "context", err), atomicContextCode(err))
	}
	return result, nil
}

func countAtomicConditions(result ClassifiedAtomicExtraction, status fv.ContextStatus) int {
	count := 0
	for i := range result.Extraction.Entries {
		if result.Extraction.Entries[i].Claim.Conditions.Status == status {
			count++
		}
	}
	return count
}

func countAtomicNegations(result ClassifiedAtomicExtraction, value fv.Negation) int {
	count := 0
	for i := range result.Extraction.Entries {
		if result.Extraction.Entries[i].Claim.Negation == value {
			count++
		}
	}
	return count
}

func countAtomicVersions(result ClassifiedAtomicExtraction, status fv.ContextStatus) int {
	count := 0
	for i := range result.Extraction.Entries {
		if result.Extraction.Entries[i].Claim.VersionContext.Status == status {
			count++
		}
	}
	return count
}

func countAtomicScopes(result ClassifiedAtomicExtraction, scope fv.ClaimScope) int {
	count := 0
	for i := range result.Requirements.Requirements {
		if result.Requirements.Requirements[i].Scope == scope {
			count++
		}
	}
	return count
}

func atomicContextCode(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "fact_atomic_deadline_exceeded"
	case errors.Is(err, context.Canceled):
		return "fact_atomic_canceled"
	default:
		return "fact_atomic_context_failed"
	}
}

func atomicRunErrorCode(code string) string {
	switch code {
	case "deadline_exceeded":
		return "fact_atomic_collect_deadline_exceeded"
	case "canceled":
		return "fact_atomic_collect_canceled"
	case "no_final_assistant_text":
		return "fact_atomic_collect_no_final_text"
	case "multiple_final_assistant_texts":
		return "fact_atomic_collect_multiple_final_texts"
	case "model_finish_non_stop":
		return "fact_atomic_collect_non_final_finish"
	case "model_execution_failed":
		return "fact_atomic_collect_model_execution_failed"
	case "runner_streaming_unsupported":
		return "fact_atomic_collect_streaming_unsupported"
	case "runner_control_action":
		return "fact_atomic_collect_control_action"
	case "last_assistant_not_final":
		return "fact_atomic_collect_last_assistant_not_final"
	default:
		return "fact_atomic_collect_runner_failed"
	}
}

func atomicDecodeCode(err error) string {
	text := err.Error()
	switch {
	case strings.Contains(text, "empty or oversized output"):
		return "fact_atomic_output_empty_or_oversized"
	case strings.Contains(text, "invalid UTF-8"):
		return "fact_atomic_output_invalid_utf8"
	case strings.Contains(text, "invalid JSON"):
		return "fact_atomic_output_invalid_json"
	case strings.Contains(text, "invalid Unicode surrogate"):
		return "fact_atomic_output_invalid_surrogate"
	case strings.Contains(text, "strict JSON schema rejected"):
		return "fact_atomic_output_schema_invalid"
	default:
		return "fact_atomic_decode_failed"
	}
}

func atomicConversionCode(err error) string {
	text := err.Error()
	switch {
	case strings.Contains(text, "missing collection or capacity exceeded"):
		return "fact_atomic_conversion_collection_invalid"
	case strings.Contains(text, "invalid verification_scope"):
		return "fact_atomic_conversion_scope_invalid"
	case strings.Contains(text, "quotes: expected"):
		return "fact_atomic_conversion_quote_count_invalid"
	case strings.Contains(text, "condition_texts"):
		return "fact_atomic_conversion_conditions_invalid"
	case strings.Contains(text, ".quotes["):
		return "fact_atomic_conversion_quote_provenance_invalid"
	case strings.Contains(text, "quote-valid claims remain"):
		return "fact_atomic_conversion_quote_provenance_invalid"
	case strings.Contains(text, "atomic envelope") || strings.Contains(text, "atomic v2 extraction"):
		return "fact_atomic_conversion_envelope_invalid"
	case strings.Contains(text, "atomic canonical"):
		return "fact_atomic_conversion_canonical_invalid"
	default:
		return "fact_atomic_conversion_failed"
	}
}
