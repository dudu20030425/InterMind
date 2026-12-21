package association

import (
	verifier "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	"fmt"
)

func validateDraft(d verifier.AssociationDraft, pairs []pair) (map[string]verifier.AssociationRow, error) {
	out := map[string]verifier.AssociationRow{}
	allowed := map[string]pair{}
	for _, p := range pairs {
		allowed[p.Claim.AtomicClaim.ClaimID+"\x00"+p.History.Record.ID] = p
	}
	if len(d.Results) != len(pairs) {
		return nil, fmt.Errorf("association incomplete pairs")
	}
	for _, r := range d.Results {
		key := r.ClaimID + "\x00" + r.ErrorID
		p, ok := allowed[key]
		if !ok {
			return nil, fmt.Errorf("association foreign pair")
		}
		if _, exists := out[key]; exists {
			return nil, fmt.Errorf("association duplicate pair")
		}
		if !quoteIn(p.History.Record.Original.Quote, r.OldQuote) || !quoteIn(p.Claim.AtomicClaim.LegacyQuote, r.CurrentQuote) {
			return nil, fmt.Errorf("association invalid quote")
		}
		for _, text := range append(append([]string{}, r.Covered...), r.Missing...) {
			if !quoteIn(p.History.Record.Original.Quote, text) {
				return nil, fmt.Errorf("association obligation outside original")
			}
		}
		switch Relation(r.Relation) {
		case Same, Paraphrase:
			if p.Claim.FinalVerdict != ie.VerdictIncorrect {
				return nil, fmt.Errorf("association repeated requires incorrect")
			}
		case Corrected:
			if p.Claim.FinalVerdict != ie.VerdictCorrect || p.History.EvidenceStatus != "independently_verified" || len(r.Covered) == 0 || len(r.Missing) != 0 {
				return nil, fmt.Errorf("association corrected requires full verified coverage")
			}
		case Partly:
			if p.Claim.FinalVerdict != ie.VerdictIncorrect || p.History.EvidenceStatus != "independently_verified" || len(r.Covered) == 0 || len(r.Missing) == 0 {
				return nil, fmt.Errorf("association partial requires remaining confirmed error")
			}
			for _, x := range r.Covered {
				for _, y := range r.Missing {
					if x == y {
						return nil, fmt.Errorf("association contradictory coverage")
					}
				}
			}
		case Independent, IndependentFact, Unconfirmed:
			if Relation(r.Relation) == IndependentFact && p.Claim.FinalVerdict != ie.VerdictCorrect {
				return nil, fmt.Errorf("association independent fact requires correct")
			}
		default:
			return nil, fmt.Errorf("association unknown relation")
		}
		if !compatible(p.History, p.Claim, p.Topic) && Relation(r.Relation) != Independent &&
			Relation(r.Relation) != IndependentFact && Relation(r.Relation) != Unconfirmed {
			return nil, fmt.Errorf("association incompatible scope")
		}
		out[key] = r
	}
	return out, nil
}
