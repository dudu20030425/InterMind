package fact

import (
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	"fmt"
)

// Validate checks snapshot structure and source binding, not semantic truth.
func (e VerificationEnvelope) Validate(answer string) error {
	if e.SchemaVersion != fv.FusionV1 || e.ExtractionStatus != "succeeded" || e.Claims == nil || len(e.Claims) != len(e.Plan.Claims) || e.Plan.InputRef != e.InputRef || e.Plan.ExtractionContentHash != e.ExtractionContentHash || e.Plan.ExtractionCoverage != e.Coverage {
		return ErrVerificationBinding
	}
	extraction := fv.ExtractionEnvelope{SchemaVersion: fv.SchemaV1, InputRef: e.InputRef, ExtractionVersion: e.ExtractionVersion, ModelDeclaredProfile: e.ModelDeclaredProfile, Coverage: e.Coverage, Entries: []fv.ExtractionEntry{}}
	for i, c := range e.Claims {
		if c.AtomicClaim.Ordinal != i || e.Plan.Claims[i].ClaimID != c.AtomicClaim.ClaimID || e.Plan.Claims[i].Ordinal != i {
			return ErrVerificationBinding
		}
		extraction.Entries = append(extraction.Entries, fv.ExtractionEntry{Claim: c.AtomicClaim, Preliminary: c.PreliminaryLLM})
		switch c.FinalizationStatus {
		case fv.Finalized, fv.DeferredBudget, fv.PlannedSkip, fv.RiskBlocked, fv.FinalizationFailed, fv.FinalizationCanceled, fv.Pending:
		default:
			return fmt.Errorf("fusion: invalid finalization status")
		}
		if c.FinalizationStatus != fv.Finalized && c.FinalVerdict != ie.VerdictUnknown {
			return fmt.Errorf("fusion: uncompleted verdict")
		}
		if c.FinalVerdict == ie.VerdictUnknown && (c.Correction != "" || c.Severity != ie.SeverityNone) {
			return fmt.Errorf("fusion: unknown cannot confirm error")
		}
		fact := ie.FactCheckResult{Quote: c.AtomicClaim.LegacyQuote, Claim: c.AtomicClaim.ClaimText, ClaimType: c.AtomicClaim.ClaimType, Verdict: c.FinalVerdict, Severity: c.Severity, Reason: c.Reason, Correction: c.Correction}
		if err := fact.Validate(answer); err != nil {
			return err
		}
	}
	hash, err := fv.ContentHash(answer, extraction)
	if err != nil {
		return err
	}
	if hash != e.ExtractionContentHash {
		return ErrVerificationBinding
	}
	return nil
}
