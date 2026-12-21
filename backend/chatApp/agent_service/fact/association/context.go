package association

import (
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"fmt"
)

// BuildContext carries only the Router's selected fact, never an entire RAG
// document or correction. A failed whole-role projection remains unavailable to
// the old Router; valid subresults remain in Plan for offline diagnostics.
func BuildContext(cur Current, p Plan, d strategy.Decision) (*fv.VerificationContext, error) {
	if err := cur.Envelope.Validate(cur.Answer); err != nil {
		return nil, err
	}
	if p.InputRef != cur.Envelope.InputRef {
		return nil, fmt.Errorf("association context input mismatch")
	}
	if d.FactIndex == nil {
		return nil, nil
	}
	i := *d.FactIndex
	if i < 0 || i >= len(cur.Envelope.Claims) {
		return nil, fmt.Errorf("association context target")
	}
	c := cur.Envelope.Claims[i]
	out := &fv.VerificationContext{TargetClaimID: c.AtomicClaim.ClaimID, FactIndex: i, Verdict: c.FinalVerdict, Severity: c.Severity, DecisionBasis: c.DecisionBasis, CitationIDs: c.CitationIDs, OperationalErrors: c.OperationalErrors}
	if c.FinalVerdict == "unknown" {
		out.Uncertainty = c.Reason
	}
	for _, pr := range p.Proposals {
		if pr.FactIndex == i {
			out.Relation = string(pr.Relation)
			if pr.Status == "confirmed" {
				out.ErrorID = pr.ErrorID
			}
		}
	}
	return out, nil
}
