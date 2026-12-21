package fact

import (
	"fmt"

	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
)

// ProjectLegacyV2 is an explicit V2 adapter. It keeps the original strict
// projection gate: an unrepresentable operational state fails the whole legacy
// assessment, while the complete V2 envelope remains available to the caller.
func ProjectLegacyV2(envelope VerificationEnvelopeV2, answer string) (*ie.FactAssessment, error) {
	if err := envelope.Validate(answer); err != nil {
		return nil, err
	}
	out := &ie.FactAssessment{Status: ie.FactStatusCompleted, Claims: []ie.FactCheckResult{}}
	if len(envelope.Claims) == 0 {
		if envelope.Request.Extraction.Coverage.Status != "no_checkable_claims" {
			return nil, fmt.Errorf("fusion v2 projection: extraction coverage incomplete")
		}
		out.Status = ie.FactStatusNoCheckableClaims
	}
	for _, claim := range envelope.Claims {
		switch claim.FinalizationStatus {
		case "finalized", "deferred_budget", "planned_skip", "risk_blocked":
		default:
			return nil, fmt.Errorf("fusion v2 projection: claim %s is %s", claim.AtomicClaim.ClaimID, claim.FinalizationStatus)
		}
		out.Claims = append(out.Claims, ie.FactCheckResult{
			Quote: claim.AtomicClaim.LegacyQuote, Claim: claim.AtomicClaim.ClaimText,
			ClaimType: claim.AtomicClaim.ClaimType, Verdict: claim.FinalVerdict,
			Severity: claim.Severity, Reason: claim.Reason, Correction: legacyCorrectionV2(claim),
		})
	}
	if err := out.Validate(answer); err != nil {
		return nil, err
	}
	return out, nil
}
