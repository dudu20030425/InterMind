package association

import (
	"ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	st "ai-eino-interview-agent/chatApp/contract/interviewstate"
	"reflect"
	"strings"
)

func historyClaim(h HistoryErrorSource) *fv.ClaimVerification {
	if h.Verification == nil || h.Source.FactIndex < 0 || h.Source.FactIndex >= len(h.Verification.Claims) {
		return nil
	}
	return &h.Verification.Claims[h.Source.FactIndex]
}
func compatible(h HistoryErrorSource, c fv.ClaimVerification, context ...fv.TrustedTopicContext) bool {
	if h.Verification != nil && len(context) > 0 {
		old, current := h.Verification.Plan.Context.Topic, context[0]
		if old.Version.Status == fv.Confirmed && current.Version.Status == fv.Confirmed && old.Version.Text != current.Version.Text {
			return false
		}
		if old.Variant.Status == fv.Confirmed && current.Variant.Status == fv.Confirmed && old.Variant.Text != current.Variant.Text {
			return false
		}
	}

	old := historyClaim(h)
	if old == nil {
		return true
	}
	a, b := old.AtomicClaim, c.AtomicClaim
	return a.Candidates.Quantifier == b.Candidates.Quantifier && a.Negation == b.Negation && a.Comparison == b.Comparison && reflect.DeepEqual(a.Conditions, b.Conditions) && a.VersionContext == b.VersionContext
}
func ruleFor(e *fact.VerificationEnvelope, id string) *rules.RuleResult {
	if e == nil {
		return nil
	}
	for _, r := range e.RuleResults {
		if r.ClaimID == id && r.Result != nil && r.Result.ExecutionStatus == rules.Succeeded && r.Result.Check.Input.Coverage.Coverage == fv.CoverageFull {
			return r.Result
		}
	}
	return nil
}
func sameRuleScope(a, b *rules.RuleResult) bool {
	if a == nil || b == nil {
		return false
	}
	x, y := a.Check.Input, b.Check.Input
	if x.Rule != y.Rule || x.SemanticSignature != y.SemanticSignature || x.Form != y.Form || x.TrustedContext.Version != y.TrustedContext.Version || x.TrustedContext.Variant != y.TrustedContext.Variant || !reflect.DeepEqual(x.TrustedContext.Prerequisites, y.TrustedContext.Prerequisites) {
		return false
	}
	// Coverage.Covered contains the candidate formula itself, so compare trusted
	// binding roles and all non-candidate operands instead of that literal text.
	if len(x.Bindings) != len(y.Bindings) {
		return false
	}
	for i, u := range x.Bindings {
		v := y.Bindings[i]
		if u.Name != v.Name || u.Position != v.Position || u.Unit != v.Unit {
			return false
		}
		if u.Name != "candidate" && u.Name != "statement" && u.Name != "scope" && !reflect.DeepEqual(u.Value, v.Value) {
			return false
		}
	}
	return true
}

// differentATTSDPObligations restores the original explicit distinction
// between Attention scaling and the Softmax calculation axis. Reciprocal
// denominator/scale expressions still describe the same scaling obligation.
func differentATTSDPObligations(
	ruleA, ruleB fv.RuleReference,
	bindingsA, bindingsB []rules.InputBinding,
) bool {
	if ruleA != ruleB || ruleA.RuleID != "ATT-SDP" {
		return false
	}
	position := func(bindings []rules.InputBinding) string {
		for _, binding := range bindings {
			if binding.Name == "candidate" {
				return binding.Position
			}
		}
		return ""
	}
	left, right := position(bindingsA), position(bindingsB)
	scaling := func(role string) bool {
		return role == "denominator" || role == "scale"
	}
	return left == "softmax_axis" && scaling(right) ||
		right == "softmax_axis" && scaling(left)
}

func deterministic(cur Current, c fv.ClaimVerification, h HistoryErrorSource) (Relation, bool) {
	if !decisive(c) || !compatible(h, c, cur.Envelope.Plan.Context.Topic) {
		return Unconfirmed, false
	}
	if c.FinalVerdict == ie.VerdictIncorrect && c.AtomicClaim.ClaimText == h.Record.Original.Claim && c.AtomicClaim.LegacyQuote == h.Record.Original.Quote {
		return repeated(h, Same), true
	}
	old := historyClaim(h)
	if old == nil {
		return Unconfirmed, false
	}
	a, b := ruleFor(h.Verification, old.AtomicClaim.ClaimID), ruleFor(&cur.Envelope, c.AtomicClaim.ClaimID)
	// Denominator/scale and Softmax axis are distinct obligations in ATT-SDP.
	// Do not infer disjointness for the reciprocal denominator/scale pair.
	if a != nil && b != nil && differentATTSDPObligations(
		a.Check.Input.Rule,
		b.Check.Input.Rule,
		a.Check.Input.Bindings,
		b.Check.Input.Bindings,
	) {
		return Independent, true
	}
	if !sameRuleScope(a, b) {
		return Unconfirmed, false
	}
	if c.FinalVerdict == ie.VerdictCorrect && h.EvidenceStatus == "independently_verified" && a.Relation == rules.Refutes && b.Relation == rules.Supports && a.ExpectedForm == b.ExpectedForm {
		return Corrected, true
	}
	if c.FinalVerdict == ie.VerdictIncorrect && a.Relation == rules.Refutes && b.Relation == rules.Refutes {
		for i, u := range a.Check.Input.Bindings {
			if u.Name == "candidate" && reflect.DeepEqual(u.Value, b.Check.Input.Bindings[i].Value) {
				return repeated(h, Paraphrase), true
			}
		}
	}
	return Unconfirmed, false
}
func repeated(h HistoryErrorSource, r Relation) Relation {
	if h.Record.Status == st.Resolved {
		return Recurrence
	}
	return r
}
func quoteIn(text, q string) bool { return strings.TrimSpace(q) != "" && strings.Contains(text, q) }
