package fact

import (
	"fmt"
	"slices"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
)

// ProjectLegacy returns nil on any unrepresentable execution failure. The
// caller retains the envelope, including confirmed errors from other claims.
func ProjectLegacy(e VerificationEnvelope, answer string) (*ie.FactAssessment, error) {
	e.Claims = slices.Clone(e.Claims)
	slices.SortFunc(e.Claims, func(a, b fv.ClaimVerification) int { return a.AtomicClaim.Ordinal - b.AtomicClaim.Ordinal })
	if err := e.Validate(answer); err != nil {
		return nil, err
	}
	out := &ie.FactAssessment{Status: ie.FactStatusCompleted, Claims: []ie.FactCheckResult{}}
	if len(e.Claims) == 0 {
		if e.Coverage.Status != fv.NoCheckableClaims {
			return nil, fmt.Errorf("fusion projection: extraction coverage incomplete")
		}
		out.Status = ie.FactStatusNoCheckableClaims
	}
	for _, c := range e.Claims {
		switch c.FinalizationStatus {
		case fv.Finalized, fv.DeferredBudget, fv.PlannedSkip, fv.RiskBlocked:
		default:
			return nil, fmt.Errorf("fusion projection: claim %s is %s", c.AtomicClaim.ClaimID, c.FinalizationStatus)
		}
		out.Claims = append(out.Claims, ie.FactCheckResult{Quote: c.AtomicClaim.LegacyQuote, Claim: c.AtomicClaim.ClaimText, ClaimType: c.AtomicClaim.ClaimType, Verdict: c.FinalVerdict, Severity: c.Severity, Reason: c.Reason, Correction: c.Correction})
	}
	if err := out.Validate(answer); err != nil {
		return nil, err
	}
	return out, nil
}
