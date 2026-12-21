package rules

import (
	"context"
	"errors"
	"fmt"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

// Only private trusted implementations can produce this method payload.
type verification struct {
	relation         Relation
	derivation       []string
	reason, expected string
	value            *Value
}

// Verify is a pure mathematical component, NOT a Ledger execution permit.
// Invalid authority/input returns zero+error. Execution failure/cancellation
// returns a validated nondecisive diagnostic+error; unrun/insufficient is normal.
func (r *Registry) Verify(ctx context.Context, answer string, req fv.VerificationRouteRequest, checked ApplicabilityResult) (RuleResult, error) {
	if ctx == nil {
		return RuleResult{}, fmt.Errorf("rule verify: nil context")
	}
	if err := checked.Validate(answer, req, r); err != nil {
		return RuleResult{}, err
	}
	e, ok := r.entries[checked.Input.Rule]
	if !ok || e.verify == nil {
		return RuleResult{}, fmt.Errorf("rule verify: unsupported exact version")
	}
	base := RuleResult{Method: fv.MethodRule, ExecutionStatus: NotRun, Check: checked.Clone(), Relation: None, Derivation: []string{}, ReasonCode: checked.ReasonCode, ErrorCode: "none"}
	failure := func(err error) (RuleResult, error) {
		v := base.Clone()
		v.ExecutionStatus, v.ErrorCode, v.ReasonCode = Failed, "execution_failed", "verifier_failed"
		if errors.Is(err, context.Canceled) {
			v.ExecutionStatus, v.ErrorCode, v.ReasonCode = Canceled, "canceled", "context_canceled"
		}
		if errors.Is(err, context.DeadlineExceeded) {
			v.ExecutionStatus, v.ErrorCode, v.ReasonCode = Deadline, "deadline_exceeded", "context_deadline"
		}
		if validation := v.Validate(answer, req, r); validation != nil {
			return RuleResult{}, validation
		}
		return v, err
	}
	if err := ctx.Err(); err != nil {
		return failure(err)
	}
	if checked.Applicability.Status != fv.RuleApplicable {
		if err := base.Validate(answer, req, r); err != nil {
			return RuleResult{}, err
		}
		if err := ctx.Err(); err != nil {
			return failure(err)
		}
		return base, nil
	}
	if checked.Input.SemanticSignature != e.spec.SemanticSignature || checked.Input.Form != e.spec.Form || !checked.Input.SemanticsBound || !schemaMatches(e.spec, checked.Input.Bindings) {
		return RuleResult{}, fmt.Errorf("rule verify: invalid checked schema")
	}
	payload, err := invokeVerify(ctx, e, cloneRecord(checkRecord{Input: checked.Input}).Input)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return failure(ctxErr)
	} // Discard any late payload.
	if err != nil {
		return failure(err)
	}
	result := base.Clone()
	result.ExecutionStatus, result.Relation, result.ReasonCode = Succeeded, payload.relation, payload.reason
	result.Derivation, result.ExpectedForm, result.Value = payload.derivation, payload.expected, payload.value
	result = result.Clone()
	if err = result.Validate(answer, req, r); err != nil {
		return failure(fmt.Errorf("rule verify output: %w", err))
	}
	if err = ctx.Err(); err != nil {
		return failure(err)
	}
	return result, nil
}

func invokeVerify(ctx context.Context, e registration, in RuleInput) (out verification, err error) {
	defer func() {
		if recover() != nil {
			err = fmt.Errorf("rule verifier: panic")
		}
	}()
	return e.verify(ctx, in)
}
