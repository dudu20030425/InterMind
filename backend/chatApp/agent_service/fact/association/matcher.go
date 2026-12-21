package association

import (
	verifier "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	"ai-eino-interview-agent/chatApp/agent_service/structured"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	st "ai-eino-interview-agent/chatApp/contract/interviewstate"
	"context"
	"encoding/json"
	"fmt"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"sort"
	"sync/atomic"
	"time"
)

const DefaultBudget = 30 * time.Second

type Matcher struct {
	Model  model.ToolCallingChatModel
	Budget time.Duration
}

// matchBudget derives the Association child budget from the caller's remaining
// evaluation budget. A configured Budget caps the child call; a zero value
// uses the experiment default. The returned context still inherits cancel and
// any earlier parent deadline, so it can never extend the outer turn/evaluation
// ceiling.
func (m Matcher) matchBudget(remaining time.Duration) time.Duration {
	if remaining <= 0 {
		return 0
	}
	limit := m.Budget
	if limit <= 0 {
		limit = DefaultBudget
	}
	if remaining < limit {
		limit = remaining
	}
	return limit
}

type pair struct {
	Claim   fv.ClaimVerification   `json:"current"`
	History HistoryErrorSource     `json:"-"`
	Topic   fv.TrustedTopicContext `json:"-"`
}
type modelPair struct {
	ClaimID         string          `json:"claim_id"`
	ErrorID         string          `json:"error_id"`
	CurrentQuote    string          `json:"current_quote"`
	OldQuote        string          `json:"old_quote"`
	CurrentVerdict  ie.Verdict      `json:"current_verdict"`
	EvidenceStatus  string          `json:"evidence_status"`
	PolarityChanged bool            `json:"polarity_changed"`
	Targeted        bool            `json:"targeted,omitempty"`
	CurrentClaim    fv.AtomicClaim  `json:"current_claim"`
	OldClaim        *fv.AtomicClaim `json:"old_claim,omitempty"`
}
type onceModel struct {
	model.ToolCallingChatModel
	calls atomic.Int32
}

func (m *onceModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !m.calls.CompareAndSwap(0, 1) {
		return nil, fmt.Errorf("association duplicate Generate")
	}
	return m.ToolCallingChatModel.Generate(ctx, in, opts...)
}

func (m Matcher) Match(ctx context.Context, cur Current, h HistorySnapshot, remaining time.Duration) (Plan, error) {
	out := Plan{InputRef: cur.Envelope.InputRef, SnapshotVersion: h.Version, Proposals: []Proposal{}, DiscoverFactIndices: []int{}, RepeatedFactIndices: []int{}, DeferredFactIndices: []int{}, ModelStatus: "not_required"}
	if ctx == nil {
		return out, fmt.Errorf("association context required")
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if err := cur.Envelope.Validate(cur.Answer); err != nil {
		return out, err
	}
	ref := out.InputRef
	if h.Owner.UserID != ref.Owner.UserID || h.Owner.ReportID != ref.Owner.ReportID || h.Owner.SessionID != ref.Owner.SessionID || cur.TopicID != h.TopicID {
		return out, fmt.Errorf("association owner/topic binding")
	}
	histories := append([]HistoryErrorSource{}, h.Errors...)
	// Fixed priority and stable tie-breaks; no map-order or similarity ranking.
	sort.SliceStable(histories, func(i, j int) bool {
		a, b := histories[i], histories[j]
		rank := func(x HistoryErrorSource) int {
			if x.Record.ID == h.PublishedTarget {
				return 0
			}
			if x.Record.Status == "resolved" {
				return 2
			}
			return 1
		}
		if rank(a) != rank(b) {
			return rank(a) < rank(b)
		}
		if a.Record.FirstQuestion != b.Record.FirstQuestion {
			return a.Record.FirstQuestion < b.Record.FirstQuestion
		}
		return a.Record.ID < b.Record.ID
	})
	relevant := []HistoryErrorSource{}
	for _, old := range histories {
		if old.Record.SessionID != h.Owner.SessionID || old.Record.FirstQuestion >= ref.QuestionIndex {
			return out, fmt.Errorf("association history binding")
		}
		relatedRule := false
		if previous := historyClaim(old); previous != nil {
			oldRule := ruleFor(old.Verification, previous.AtomicClaim.ClaimID)
			for _, c := range cur.Envelope.Claims {
				newRule := ruleFor(&cur.Envelope, c.AtomicClaim.ClaimID)
				if oldRule != nil && newRule != nil && oldRule.Check.Input.Rule == newRule.Check.Input.Rule {
					relatedRule = true
				}
			}
		}
		if old.TopicID == cur.TopicID || old.Record.ID == h.PublishedTarget || relatedRule {
			relevant = append(relevant, old)
		}
	}
	allRelevant := relevant // Retain source identities for resolved-predecessor comparison.
	truncated := len(relevant) > 8
	if truncated {
		relevant = relevant[:8]
	}
	out.CandidateCount = len(relevant)
	pending := []pair{}
	resolved := map[int][]Proposal{}
	independent := map[int]int{}
	expected := map[int]int{}
	omitted := map[int]bool{}
	for _, c := range cur.Envelope.Claims {
		i := c.AtomicClaim.Ordinal
		proposal := Proposal{ClaimID: c.AtomicClaim.ClaimID, FactIndex: i, Relation: Unconfirmed, Status: "unconfirmed", Basis: "unverified", Reason: "no_verified_relation", Covered: []string{}, Missing: []string{}}
		if !decisive(c) {
			proposal.Reason = "current_fact_unavailable"
			for _, old := range relevant {
				if old.Record.ID == h.PublishedTarget && c.AtomicClaim.ClaimText == old.Record.Original.Claim && c.AtomicClaim.LegacyQuote == old.Record.Original.Quote && compatible(old, c, cur.Envelope.Plan.Context.Topic) {
					proposal.ErrorID, proposal.OriginalSource = old.Record.ID, old.Source
				}
			}
			out.Proposals = append(out.Proposals, proposal)
			continue
		}
		if len(relevant) == 0 && !truncated {
			proposal.Relation, proposal.Status, proposal.Basis, proposal.Reason =
				independentRelationForVerdict(c.FinalVerdict), "confirmed", "no_history", "no_relevant_history"
			out.Proposals = append(out.Proposals, proposal)
			continue
		}
		for _, old := range relevant {
			if out.PairCount >= 12 {
				omitted[i] = true
				continue
			}
			out.PairCount++
			if rel, ok := deterministic(cur, c, old); ok {
				if rel == Independent || rel == IndependentFact {
					independent[i]++
				} else {
					resolved[i] = append(resolved[i], makeProposal(c, old, rel, "deterministic", "verified_rule_or_exact_source"))
				}
				continue
			}
			if !compatible(old, c, cur.Envelope.Plan.Context.Topic) {
				independent[i]++
				continue
			}
			expected[i]++
			if len(pending) >= 12 {
				omitted[i] = true
				continue
			}
			pending = append(pending, pair{c, old, cur.Envelope.Plan.Context.Topic})
		}
		if truncated {
			omitted[i] = true
		}
		out.Proposals = append(out.Proposals, proposal)
	}

	answers := map[string]verifier.AssociationRow{}
	if len(pending) > 0 {
		out.ModelStatus = "unavailable"
		if m.Model != nil && remaining > 0 {
			limit := m.matchBudget(remaining)
			callCtx, cancel := context.WithTimeout(ctx, limit)
			defer cancel()
			payload := struct {
				Pairs []modelPair `json:"pairs"`
			}{Pairs: []modelPair{}}
			for _, p := range pending {
				var old *fv.AtomicClaim
				polarityChanged := false
				if c := historyClaim(p.History); c != nil {
					copy := c.AtomicClaim
					old = &copy
					polarityChanged = copy.Negation != p.Claim.AtomicClaim.Negation
				}
				payload.Pairs = append(payload.Pairs, modelPair{
					ClaimID: p.Claim.AtomicClaim.ClaimID, ErrorID: p.History.Record.ID,
					CurrentQuote:   p.Claim.AtomicClaim.LegacyQuote,
					OldQuote:       p.History.Record.Original.Quote,
					CurrentVerdict: p.Claim.FinalVerdict, EvidenceStatus: p.History.EvidenceStatus,
					PolarityChanged: polarityChanged,
					CurrentClaim:    p.Claim.AtomicClaim, OldClaim: old,
				})
			}
			data, err := json.Marshal(payload)
			counted := &onceModel{ToolCallingChatModel: m.Model}
			if err == nil {
				agent, e := verifier.NewAssociationAgent(callCtx, counted)
				err = e
				if err == nil {
					var raw string
					raw, err = structured.RunText(callCtx, agent, string(data))
					if err == nil {
						var d verifier.AssociationDraft
						d, err = verifier.DecodeAssociation(raw)
						if err == nil {
							answers, err = validateDraft(d, pending)
						}
					}
				}
			}
			out.GenerateCalls = int(counted.calls.Load())
			out.ModelStatus = "succeeded"
			if err != nil || callCtx.Err() != nil {
				answers = map[string]verifier.AssociationRow{}
				out.ModelStatus = "failed"
				if callCtx.Err() != nil {
					out.ModelStatus = "canceled_or_timeout"
				}
			}
		}
	}
	for _, p := range pending {
		row, ok := answers[p.Claim.AtomicClaim.ClaimID+"\x00"+p.History.Record.ID]
		if !ok {
			continue
		}
		if row.Relation == string(Independent) || row.Relation == string(IndependentFact) {
			independent[p.Claim.AtomicClaim.Ordinal]++
			continue
		}
		if row.Relation == string(Unconfirmed) {
			continue
		}
		pr := makeProposal(p.Claim, p.History, repeatedIf(p.History, Relation(row.Relation)), "semantic_proposal", row.Reason)
		pr.OldQuote, pr.CurrentQuote, pr.Covered, pr.Missing = row.OldQuote, row.CurrentQuote, row.Covered, row.Missing
		resolved[p.Claim.AtomicClaim.Ordinal] = append(resolved[p.Claim.AtomicClaim.Ordinal], pr)
	}
	for i := range out.Proposals {
		p := &out.Proposals[i]
		if p.Relation == Independent || p.Relation == IndependentFact {
			continue
		}
		matches := resolved[p.FactIndex]
		if target, ok := publishedTargetMatch(cur, h, allRelevant, matches); ok {
			*p = target
		} else if len(matches) == 1 && !omitted[p.FactIndex] {
			*p = matches[0]
		} else if len(matches) > 1 {
			p.Reason = "multiple_history_candidates"
		} else if omitted[p.FactIndex] {
			p.Reason = "association_budget_exhausted"
		} else if independent[p.FactIndex] == len(relevant) && len(relevant) > 0 {
			p.Relation, p.Status, p.Basis, p.Reason =
				independentRelationForVerdict(cur.Envelope.Claims[p.FactIndex].FinalVerdict),
				"confirmed", "scope_comparison", "independent_proposition"
		} else if expected[p.FactIndex] > 0 && out.ModelStatus != "succeeded" {
			p.Status, p.Reason = "failed", "association_"+out.ModelStatus
		}
	}
	for i := range out.Proposals {
		c := cur.Envelope.Claims[out.Proposals[i].FactIndex]
		if out.Proposals[i].Relation == Independent && c.FinalVerdict != ie.VerdictIncorrect {
			out.Proposals[i].Relation = IndependentFact
		}
		if out.Proposals[i].Relation == IndependentFact && c.FinalVerdict == ie.VerdictIncorrect {
			out.Proposals[i].Relation = Independent
		}
	}
	// Conflicting current claims cannot resolve one error by array order.
	categories := map[string]Relation{}
	conflicts := map[string]bool{}
	for _, p := range out.Proposals {
		if p.ErrorID == "" || p.Status != "confirmed" {
			continue
		}
		category := p.Relation
		if category == Paraphrase {
			category = Same
		}
		if previous, ok := categories[p.ErrorID]; ok && previous != category {
			conflicts[p.ErrorID] = true
		}
		categories[p.ErrorID] = category
	}
	for i := range out.Proposals {
		if conflicts[out.Proposals[i].ErrorID] {
			out.Proposals[i].Relation, out.Proposals[i].Status, out.Proposals[i].Reason = Unconfirmed, "unconfirmed", "conflicting_current_associations"
		}
	}
	for _, p := range out.Proposals {
		c := cur.Envelope.Claims[p.FactIndex]
		if c.FinalVerdict != ie.VerdictIncorrect || !decisive(c) {
			continue
		}
		switch p.Relation {
		case Independent, Recurrence:
			out.DiscoverFactIndices = append(out.DiscoverFactIndices, p.FactIndex)
		case Same, Paraphrase:
			out.RepeatedFactIndices = append(out.RepeatedFactIndices, p.FactIndex)
		default:
			out.DeferredFactIndices = append(out.DeferredFactIndices, p.FactIndex)
		}
	}
	return out, nil
}
func makeProposal(c fv.ClaimVerification, h HistoryErrorSource, r Relation, basis, reason string) Proposal {
	comparison := "compatible_conditions_version_negation_quantifier_and_bound_scope"
	if historyClaim(h) == nil {
		comparison = "legacy_scope_unavailable"
	}
	errorID := h.Record.ID
	if r == Independent || r == IndependentFact {
		errorID = ""
	}
	return Proposal{ClaimID: c.AtomicClaim.ClaimID, FactIndex: c.AtomicClaim.Ordinal, ScopeComparison: comparison, ErrorID: errorID, OriginalSource: h.Source, Relation: r, Status: "confirmed", Basis: basis, Reason: reason, OldQuote: h.Record.Original.Quote, CurrentQuote: c.AtomicClaim.LegacyQuote, Covered: []string{h.Record.Original.Quote}, Missing: []string{}}
}
func repeatedIf(h HistoryErrorSource, r Relation) Relation {
	if r == Same || r == Paraphrase {
		return repeated(h, r)
	}
	return r
}

// A reliable match to the actual published target may outrank only resolved
// predecessors proven to express that same error. This compares old sources,
// not additional current/history pairs, and does not execute a rule or model.
func publishedTargetMatch(cur Current, h HistorySnapshot, histories []HistoryErrorSource, matches []Proposal) (Proposal, bool) {
	var target *HistoryErrorSource
	for i := range histories {
		if histories[i].Record.ID == h.PublishedTarget {
			target = &histories[i]
			break
		}
	}
	if target == nil || target.TopicID != h.TopicID || target.Record.LastQuestion != cur.Envelope.InputRef.QuestionIndex {
		return Proposal{}, false
	}
	switch target.Record.Status {
	case st.Challenged, st.Partial, st.Unresolved:
	default:
		return Proposal{}, false
	}
	var match Proposal
	for _, p := range matches {
		if p.ErrorID == h.PublishedTarget && p.Status == "confirmed" {
			match = p
			break
		}
	}
	switch match.Relation {
	case Same, Paraphrase, Corrected, Partly:
	default:
		return Proposal{}, false
	}
	for _, other := range histories {
		if other.Record.ID == target.Record.ID {
			continue
		}
		if other.Record.Status != st.Resolved || target.Verification == nil {
			return Proposal{}, false
		}
		original := historyClaim(*target)
		if original == nil {
			return Proposal{}, false
		}
		relation, ok := deterministic(Current{Envelope: *target.Verification}, *original, other)
		if !ok || relation != Recurrence {
			return Proposal{}, false
		}
	}
	return match, true
}
