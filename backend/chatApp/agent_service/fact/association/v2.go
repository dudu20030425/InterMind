package association

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	verifier "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	"ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/agent_service/structured"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	st "ai-eino-interview-agent/chatApp/contract/interviewstate"
)

// MatchV2 is the versioned adapter over the original association vocabulary
// and model protocol. It consumes only the lightweight claim fields needed for
// matching and never fabricates a V1 VerificationEnvelope.
func (m Matcher) MatchV2(
	ctx context.Context,
	cur CurrentV2,
	h HistorySnapshot,
	remaining time.Duration,
) (Plan, error) {
	out := Plan{
		InputRef: cur.Envelope.InputRef, SnapshotVersion: h.Version,
		Proposals: []Proposal{}, DiscoverFactIndices: []int{},
		RepeatedFactIndices: []int{}, DeferredFactIndices: []int{},
		ModelStatus: "not_required",
	}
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
	if h.Owner.UserID != ref.Owner.UserID || h.Owner.ReportID != ref.Owner.ReportID ||
		h.Owner.SessionID != ref.Owner.SessionID || cur.TopicID != h.TopicID {
		return out, fmt.Errorf("association owner/topic binding")
	}
	histories := append([]HistoryErrorSource{}, h.Errors...)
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
		if previous := historyClaimV2(old); previous != nil {
			for _, current := range cur.Envelope.Claims {
				oldRule, currentRule := sameRuleScopeV2(
					old.VerificationV2, *previous, cur.Envelope, current,
				)
				if oldRule != nil && currentRule != nil {
					relatedRule = true
					break
				}
			}
		}
		if old.TopicID == cur.TopicID || old.Record.ID == h.PublishedTarget || relatedRule {
			relevant = append(relevant, old)
		}
	}
	allRelevant := relevant
	truncated := len(relevant) > 8
	if truncated {
		relevant = relevant[:8]
	}
	out.CandidateCount = len(relevant)
	pending := []v2Pair{}
	resolved := map[int][]Proposal{}
	independent := map[int]int{}
	expected := map[int]int{}
	omitted := map[int]bool{}
	for _, c := range cur.Envelope.Claims {
		i := c.AtomicClaim.Ordinal
		proposal := Proposal{
			ClaimID: c.AtomicClaim.ClaimID, FactIndex: i, Relation: Unconfirmed,
			Status: "unconfirmed", Basis: "unverified", Reason: "no_verified_relation",
			Covered: []string{}, Missing: []string{},
		}
		if !decisiveV2(c) {
			proposal.Reason = "current_fact_unavailable"
			out.Proposals = append(out.Proposals, proposal)
			continue
		}
		if len(relevant) == 0 {
			proposal.Relation = independentRelationForVerdict(c.FinalVerdict)
			proposal.Status, proposal.Basis, proposal.Reason =
				"confirmed", "no_history", "no_relevant_history"
			out.Proposals = append(out.Proposals, proposal)
			continue
		}
		for _, old := range relevant {
			if out.PairCount >= 12 {
				omitted[i] = true
				proposal.Reason = "association_budget_exhausted"
				continue
			}
			out.PairCount++
			boundTarget := h.PublishedStrategy == strategy.Corrective &&
				h.PublishedTarget != "" && old.Record.ID == h.PublishedTarget &&
				decisiveV2(c)
			privateTarget := boundTarget && targetRequiresFixedProjectV2(old)
			boundCorrect := boundTarget && c.FinalVerdict == ie.VerdictCorrect
			boundRepeat := privateTarget && c.FinalVerdict == ie.VerdictIncorrect
			targeted := boundCorrect && compatibleCorrectionTargetV2(cur, c, old)
			if !targeted && boundRepeat {
				targeted = compatibleTargetedRepeatV2(cur, c, old)
			}
			if (boundCorrect || boundRepeat) && privateTarget && !targeted {
				independent[i]++
				continue
			}
			if relation, ok := deterministicPairV2(cur, c, old, targeted); ok {
				if relation == Independent || relation == IndependentFact {
					independent[i]++
				} else {
					match := makeProposalV2(c, old, relation, "deterministic", "verified_exact_claim_or_scope")
					if targeted {
						match.ScopeComparison = "targeted_corrective_same_owner_project_version_identity"
					}
					resolved[i] = append(resolved[i], match)
				}
				continue
			}
			if !targeted && !compatibleV2(cur, c, old) {
				independent[i]++
				continue
			}
			expected[i]++
			if len(pending) < 12 {
				pending = append(pending, v2Pair{Current: cur, Claim: c, History: old, Targeted: targeted})
			} else {
				omitted[i] = true
			}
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
			for _, pair := range pending {
				var old *fv.AtomicClaim
				polarityChanged := false
				if claim := historyClaimV2(pair.History); claim != nil {
					copy := claim.AtomicClaim
					old = &copy
					polarityChanged = copy.Negation != pair.Claim.AtomicClaim.Negation
				}
				payload.Pairs = append(payload.Pairs, modelPair{
					ClaimID: pair.Claim.AtomicClaim.ClaimID, ErrorID: pair.History.Record.ID,
					CurrentQuote: pair.Claim.AtomicClaim.LegacyQuote, OldQuote: pair.History.Record.Original.Quote,
					CurrentVerdict: pair.Claim.FinalVerdict, EvidenceStatus: pair.History.EvidenceStatus,
					PolarityChanged: polarityChanged, Targeted: pair.Targeted,
					CurrentClaim: pair.Claim.AtomicClaim, OldClaim: old,
				})
			}
			data, err := json.Marshal(payload)
			counted := &onceModel{ToolCallingChatModel: m.Model}
			errorCode := ""
			if err == nil {
				agent, agentErr := verifier.NewAssociationAgent(callCtx, counted)
				err = agentErr
				if err != nil {
					errorCode = "agent_setup"
				}
				if err == nil {
					var raw string
					raw, err = structured.RunText(callCtx, agent, string(data))
					if err != nil {
						errorCode = associationRunErrorCode(callCtx, err)
					}
					if err == nil {
						var draft verifier.AssociationDraft
						draft, err = verifier.DecodeAssociation(raw)
						if err != nil {
							errorCode = "output_decode"
						}
						if err == nil {
							answers, err = validateDraftV2(draft, pending)
							if err != nil {
								errorCode = associationValidationCode(err)
							}
						}
					}
				}
			} else {
				errorCode = "request_encode"
			}
			out.GenerateCalls = int(counted.calls.Load())
			out.ModelStatus = "succeeded"
			if err != nil || callCtx.Err() != nil {
				answers = map[string]verifier.AssociationRow{}
				out.ModelStatus = "failed"
				if callCtx.Err() != nil {
					out.ModelStatus = "canceled_or_timeout"
					errorCode = associationRunErrorCode(callCtx, err)
				}
				if errorCode == "" {
					errorCode = "model_failed"
				}
				out.ModelErrorCode = errorCode
			}
		}
	}
	for _, pair := range pending {
		row, ok := answers[pair.Claim.AtomicClaim.ClaimID+"\x00"+pair.History.Record.ID]
		if !ok {
			continue
		}
		if row.Relation == string(Independent) || row.Relation == string(IndependentFact) {
			independent[pair.Claim.AtomicClaim.Ordinal]++
			continue
		}
		if row.Relation == string(Unconfirmed) {
			continue
		}
		proposal := makeProposalV2(pair.Claim, pair.History, repeatedIf(pair.History, Relation(row.Relation)), "semantic_proposal", row.Reason)
		if pair.Targeted {
			proposal.ScopeComparison = "targeted_corrective_same_owner_project_version_identity"
		}
		proposal.OldQuote, proposal.CurrentQuote = row.OldQuote, row.CurrentQuote
		proposal.Covered, proposal.Missing = row.Covered, row.Missing
		resolved[pair.Claim.AtomicClaim.Ordinal] = append(resolved[pair.Claim.AtomicClaim.Ordinal], proposal)
	}
	for i := range out.Proposals {
		proposal := &out.Proposals[i]
		if proposal.Relation == Independent {
			continue
		}
		matches := resolved[proposal.FactIndex]
		target, targetOK := publishedTargetMatchV2(cur, h, allRelevant, matches)
		*proposal = selectV2AssociationResult(
			*proposal, target, targetOK, matches, omitted[proposal.FactIndex],
			independent[proposal.FactIndex], len(relevant),
			expected[proposal.FactIndex], out.ModelStatus,
			cur.Envelope.Claims[proposal.FactIndex].FinalVerdict,
		)
	}
	resolveV2AssociationConflicts(out.Proposals)
	for i := range out.Proposals {
		verdict := cur.Envelope.Claims[out.Proposals[i].FactIndex].FinalVerdict
		if out.Proposals[i].Relation == Independent && verdict != ie.VerdictIncorrect {
			out.Proposals[i].Relation = IndependentFact
		}
		if out.Proposals[i].Relation == IndependentFact && verdict == ie.VerdictIncorrect {
			out.Proposals[i].Relation = Independent
		}
	}
	for _, proposal := range out.Proposals {
		c := cur.Envelope.Claims[proposal.FactIndex]
		if c.FinalVerdict != ie.VerdictIncorrect || !decisiveV2(c) {
			continue
		}
		switch proposal.Relation {
		case Independent, Recurrence:
			out.DiscoverFactIndices = append(out.DiscoverFactIndices, proposal.FactIndex)
		case Same, Paraphrase:
			out.RepeatedFactIndices = append(out.RepeatedFactIndices, proposal.FactIndex)
		default:
			out.DeferredFactIndices = append(out.DeferredFactIndices, proposal.FactIndex)
		}
	}
	out.Target = buildTargetDiagnosticV2(h, out)
	return out, nil
}

func selectV2AssociationResult(
	proposal Proposal,
	target Proposal,
	targetOK bool,
	matches []Proposal,
	omitted bool,
	independent, relevant, expected int,
	modelStatus string,
	currentVerdict ie.Verdict,
) Proposal {
	switch {
	case targetOK:
		return target
	case len(matches) == 1 && !omitted:
		return matches[0]
	case len(matches) > 1:
		proposal.Reason = "multiple_history_candidates"
	case omitted:
		proposal.Reason = "association_budget_exhausted"
	case independent == relevant && relevant > 0:
		proposal.Relation = independentRelationForVerdict(currentVerdict)
		proposal.Status = "confirmed"
		proposal.Basis = "scope_comparison"
		proposal.Reason = "independent_proposition"
	case expected > 0 && modelStatus != "succeeded":
		proposal.Status = "failed"
		proposal.Reason = "association_" + modelStatus
	}
	return proposal
}

func resolveV2AssociationConflicts(proposals []Proposal) {
	categories := map[string]Relation{}
	conflicts := map[string]bool{}
	for _, proposal := range proposals {
		if proposal.ErrorID == "" || proposal.Status != "confirmed" {
			continue
		}
		category := proposal.Relation
		if category == Paraphrase {
			category = Same
		}
		if previous, ok := categories[proposal.ErrorID]; ok && previous != category {
			conflicts[proposal.ErrorID] = true
		}
		categories[proposal.ErrorID] = category
	}
	for i := range proposals {
		if conflicts[proposals[i].ErrorID] {
			proposals[i].Relation = Unconfirmed
			proposals[i].Status = "unconfirmed"
			proposals[i].Reason = "conflicting_current_associations"
		}
	}
}

type v2Pair struct {
	Current  CurrentV2
	Claim    fact.ClaimVerificationV2
	History  HistoryErrorSource
	Targeted bool
}

func decisiveV2(c fact.ClaimVerificationV2) bool {
	return c.FinalizationStatus == fv.Finalized &&
		(c.FinalVerdict == ie.VerdictCorrect || c.FinalVerdict == ie.VerdictIncorrect)
}

func independentRelationForVerdict(verdict ie.Verdict) Relation {
	if verdict == ie.VerdictCorrect {
		return IndependentFact
	}
	return Independent
}

func historyClaimV2(h HistoryErrorSource) *fact.ClaimVerificationV2 {
	if h.VerificationV2 == nil || h.Source.FactIndex < 0 ||
		h.Source.FactIndex >= len(h.VerificationV2.Claims) {
		return nil
	}
	return &h.VerificationV2.Claims[h.Source.FactIndex]
}

func compatibleV2(cur CurrentV2, c fact.ClaimVerificationV2, h HistoryErrorSource) bool {
	old := historyClaimV2(h)
	if old == nil {
		if legacy := historyClaim(h); legacy != nil {
			a, b := legacy.AtomicClaim, c.AtomicClaim
			if h.Verification != nil && trustedTopicConflictV2(
				h.Verification.Plan.Context.Topic,
				cur.Envelope.Plan.Context.Topic,
			) {
				return false
			}
			if claimUsesPrivateEvidenceV2(cur.Envelope, c) {
				return false
			}
			return a.Candidates.Quantifier == b.Candidates.Quantifier &&
				a.Comparison == b.Comparison &&
				reflect.DeepEqual(a.Conditions, b.Conditions) &&
				a.VersionContext == b.VersionContext &&
				sameTechnicalIdentityV2(a, b)
		}
		if claimUsesPrivateEvidenceV2(cur.Envelope, c) {
			return false
		}
		return true
	}
	a, b := old.AtomicClaim, c.AtomicClaim
	// Negation is intentionally not an equality gate: a verified Correct claim
	// may correct an Incorrect opposite-polarity claim. Subject, predicate,
	// object, conditions and scope still reach the semantic Association call,
	// which must decide whether this is corrected, partial, repeated or
	// independent. Polarity alone can never produce a correction.
	if a.Candidates.Quantifier != b.Candidates.Quantifier ||
		a.Comparison != b.Comparison || !reflect.DeepEqual(a.Conditions, b.Conditions) ||
		a.VersionContext != b.VersionContext || !sameTechnicalIdentityV2(a, b) {
		return false
	}
	oldTopic := h.VerificationV2.Plan.Context.Topic
	currentTopic := cur.Envelope.Plan.Context.Topic
	if trustedTopicConflictV2(oldTopic, currentTopic) {
		return false
	}
	oldDomains := requiredDomainsV2(*h.VerificationV2, *old)
	oldPrivate := containsEvidenceDomainV2(oldDomains, fv.EvidenceDomainPrivate) ||
		claimUsesPrivateEvidenceV2(*h.VerificationV2, *old)
	if oldPrivate &&
		!historicalDomainsCoveredV2(cur.Envelope, c, oldDomains) {
		return false
	}
	if oldPrivate {
		return cur.Envelope.Request.PrivateProject.Project ==
			h.VerificationV2.Request.PrivateProject.Project
	}
	return true
}

// compatibleCorrectionTargetV2 is the narrow CORRECTIVE path. It is consulted
// only for the already-published target ErrorID. Unlike ordinary Association,
// it lets a quantifier difference reach the existing semantic model, but it
// still requires a verified Correct claim, the same owner and fixed project
// snapshot, the same technical identity/conditions/version scope, and complete
// private-domain support. The model and validateDraftV2 remain responsible for
// deciding corrected vs partial vs independent and full old-quote coverage.
func compatibleCorrectionTargetV2(
	cur CurrentV2,
	c fact.ClaimVerificationV2,
	h HistoryErrorSource,
) bool {
	old := historyClaimV2(h)
	if old == nil || h.VerificationV2 == nil ||
		!verifiedCorrectClaimV2(cur.Envelope, c) ||
		old.FinalVerdict != ie.VerdictIncorrect ||
		h.EvidenceStatus != "independently_verified" {
		return false
	}
	switch h.Record.Status {
	case st.Challenged, st.Partial, st.Unresolved:
	default:
		return false
	}
	if h.Record.LastQuestion != cur.Envelope.InputRef.QuestionIndex ||
		h.Record.TopicID != cur.TopicID {
		return false
	}
	if cur.Envelope.InputRef.Owner != h.VerificationV2.InputRef.Owner ||
		h.Record.SessionID != cur.Envelope.InputRef.Owner.SessionID {
		return false
	}
	oldDomains := requiredDomainsV2(*h.VerificationV2, *old)
	if targetRequiresFixedProjectV2(h) {
		currentProject := cur.Envelope.Request.PrivateProject
		oldProject := h.VerificationV2.Request.PrivateProject
		if currentProject.Status != fv.ProjectAvailable ||
			oldProject.Status != fv.ProjectAvailable ||
			currentProject.Project != oldProject.Project {
			return false
		}
	}
	a, b := old.AtomicClaim, c.AtomicClaim
	// A correction commonly adds an explicit contrast ("rather than the old
	// behavior") that the original claim left implicit. An empty side may
	// therefore enter semantic comparison; two distinct non-empty comparison
	// scopes still fail closed.
	comparisonCompatible := a.Comparison == b.Comparison ||
		a.Comparison == "" || b.Comparison == ""
	if !comparisonCompatible ||
		!reflect.DeepEqual(a.Conditions, b.Conditions) ||
		a.VersionContext != b.VersionContext ||
		!sameTechnicalIdentityV2(a, b) ||
		!trustedCorrectionScopeV2(cur, c, h) {
		return false
	}
	return historicalDomainsCoveredV2(cur.Envelope, c, oldDomains)
}

// compatibleTargetedRepeatV2 lets a verified Incorrect answer to the bound
// CORRECTIVE question be compared with that bound project error even when the
// wording of quantifiers, comparison clauses or recovered conditions differs.
// The fixed owner/project snapshot, technical identity, version scope and
// private evidence coverage remain hard gates. Only the existing semantic
// Association model may confirm same_error/paraphrase_same_error, which then
// transitions the bound error to unresolved without creating a new ErrorID.
func compatibleTargetedRepeatV2(
	cur CurrentV2,
	c fact.ClaimVerificationV2,
	h HistoryErrorSource,
) bool {
	old := historyClaimV2(h)
	if old == nil || h.VerificationV2 == nil ||
		!decisiveV2(c) || c.FinalVerdict != ie.VerdictIncorrect ||
		old.FinalVerdict != ie.VerdictIncorrect ||
		h.EvidenceStatus != "independently_verified" ||
		!targetRequiresFixedProjectV2(h) {
		return false
	}
	switch h.Record.Status {
	case st.Challenged, st.Partial, st.Unresolved:
	default:
		return false
	}
	if h.Record.LastQuestion != cur.Envelope.InputRef.QuestionIndex ||
		h.Record.TopicID != cur.TopicID {
		return false
	}
	if cur.Envelope.InputRef.Owner != h.VerificationV2.InputRef.Owner ||
		h.Record.SessionID != cur.Envelope.InputRef.Owner.SessionID {
		return false
	}
	currentProject := cur.Envelope.Request.PrivateProject
	oldProject := h.VerificationV2.Request.PrivateProject
	if currentProject.Status != fv.ProjectAvailable ||
		oldProject.Status != fv.ProjectAvailable ||
		currentProject.Project != oldProject.Project {
		return false
	}
	a, b := old.AtomicClaim, c.AtomicClaim
	if a.VersionContext != b.VersionContext ||
		!sameTargetedConditionScopeV2(a, b) ||
		!sameTechnicalIdentityV2(a, b) ||
		!trustedCorrectionScopeV2(cur, c, h) {
		return false
	}
	oldDomains := requiredDomainsV2(*h.VerificationV2, *old)
	return historicalDomainsCoveredV2(cur.Envelope, c, oldDomains)
}

func sameTargetedConditionScopeV2(a, b fv.AtomicClaim) bool {
	if reflect.DeepEqual(a.Conditions, b.Conditions) {
		return true
	}
	if a.Conditions.Status == fv.ContextUnknown || b.Conditions.Status == fv.ContextUnknown {
		return false
	}
	if len(a.Conditions.Texts) == 0 || len(b.Conditions.Texts) == 0 {
		return a.Conditions.Status == fv.NotExpressed && b.Conditions.Status == fv.NotExpressed
	}
	left := strings.ToLower(strings.Join(a.Conditions.Texts, " "))
	right := strings.ToLower(strings.Join(b.Conditions.Texts, " "))
	if strings.Contains(left, right) || strings.Contains(right, left) {
		return true
	}
	leftClaim := strings.ToLower(strings.Join([]string{
		a.ClaimText, a.Candidates.Subject, a.Candidates.Relation, a.Candidates.Object,
	}, " "))
	rightClaim := strings.ToLower(strings.Join([]string{
		b.ClaimText, b.Candidates.Subject, b.Candidates.Relation, b.Candidates.Object,
	}, " "))
	for _, condition := range a.Conditions.Texts {
		core := conditionCoreV2(condition)
		if len([]rune(core)) >= 4 && strings.Contains(rightClaim, core) {
			return true
		}
	}
	for _, condition := range b.Conditions.Texts {
		core := conditionCoreV2(condition)
		if len([]rune(core)) >= 4 && strings.Contains(leftClaim, core) {
			return true
		}
	}
	leftIDs := identifiersFromTextV2(left)
	rightIDs := identifiersFromTextV2(right)
	for identifier := range leftIDs {
		if rightIDs[identifier] || strings.Contains(rightClaim, identifier) {
			return true
		}
	}
	for identifier := range rightIDs {
		if strings.Contains(leftClaim, identifier) {
			return true
		}
	}
	return false
}

func conditionCoreV2(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	for _, prefix := range []string{
		"如果", "若", "仅当", "if ", "assuming ", "provided that ",
	} {
		value = strings.TrimSpace(strings.TrimPrefix(value, prefix))
	}
	for _, suffix := range []string{"情况下", "时"} {
		value = strings.TrimSpace(strings.TrimSuffix(value, suffix))
	}
	return value
}

func compatibleTargetedV2(
	cur CurrentV2,
	c fact.ClaimVerificationV2,
	h HistoryErrorSource,
) bool {
	switch c.FinalVerdict {
	case ie.VerdictCorrect:
		return compatibleCorrectionTargetV2(cur, c, h)
	case ie.VerdictIncorrect:
		return compatibleTargetedRepeatV2(cur, c, h)
	default:
		return false
	}
}

func targetRequiresFixedProjectV2(h HistoryErrorSource) bool {
	old := historyClaimV2(h)
	if old == nil || h.VerificationV2 == nil {
		return true
	}
	domains := requiredDomainsV2(*h.VerificationV2, *old)
	return containsEvidenceDomainV2(domains, fv.EvidenceDomainPrivate) ||
		claimUsesPrivateEvidenceV2(*h.VerificationV2, *old)
}

var technicalIdentifierV2 = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

var technicalStopwordV2 = map[string]bool{
	"error": true, "false": true, "func": true, "json": true, "node": true,
	"null": true, "return": true, "string": true, "true": true, "type": true,
	"var": true,
}

// technicalIdentifiersV2 returns stable code-like identifiers from the
// extracted subject/object, falling back to claim text when candidates are
// absent. It is a conservative disjointness guard only: zero identifiers on
// either side leaves semantic identity to the Association model.
func technicalIdentifiersV2(claim fv.AtomicClaim) map[string]bool {
	text := strings.TrimSpace(claim.Candidates.Subject + " " + claim.Candidates.Object)
	if text == "" {
		text = claim.ClaimText
	}
	return identifiersFromTextV2(text)
}

func identifiersFromTextV2(text string) map[string]bool {
	out := map[string]bool{}
	for _, token := range technicalIdentifierV2.FindAllString(text, -1) {
		lower := strings.ToLower(token)
		if len(token) < 4 || technicalStopwordV2[lower] {
			continue
		}
		specific := strings.Contains(token, "_")
		for _, r := range token {
			if unicode.IsUpper(r) {
				specific = true
				break
			}
		}
		if specific {
			out[lower] = true
		}
	}
	return out
}

func sameTechnicalIdentityV2(a, b fv.AtomicClaim) bool {
	leftSubject := identifiersFromTextV2(a.Candidates.Subject)
	rightSubject := identifiersFromTextV2(b.Candidates.Subject)
	if len(leftSubject) > 0 && len(rightSubject) > 0 {
		matched := false
		for identifier := range leftSubject {
			if rightSubject[identifier] {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	left, right := technicalIdentifiersV2(a), technicalIdentifiersV2(b)
	if len(left) == 0 || len(right) == 0 {
		return true
	}
	for identifier := range left {
		if right[identifier] {
			return true
		}
	}
	return false
}

func trustedTopicConflictV2(a, b fv.TrustedTopicContext) bool {
	return a.Version.Status == fv.Confirmed && b.Version.Status == fv.Confirmed &&
		a.Version.Text != b.Version.Text ||
		a.Variant.Status == fv.Confirmed && b.Variant.Status == fv.Confirmed &&
			a.Variant.Text != b.Variant.Text
}

func trustedCorrectionScopeV2(
	cur CurrentV2,
	c fact.ClaimVerificationV2,
	h HistoryErrorSource,
) bool {
	current := cur.Envelope.Plan.Context.Topic
	if current.SnapshotID == "" {
		return false
	}
	if old := historyClaimV2(h); old != nil && h.VerificationV2 != nil {
		previous := h.VerificationV2.Plan.Context.Topic
		return previous.SnapshotID != "" && !trustedTopicConflictV2(previous, current)
	}
	if h.Verification != nil {
		previous := h.Verification.Plan.Context.Topic
		return previous.SnapshotID != "" && !trustedTopicConflictV2(previous, current)
	}
	return false
}

func requiredDomainsV2(env fact.VerificationEnvelopeV2, c fact.ClaimVerificationV2) []fv.EvidenceDomain {
	if c.RequiredDomains != nil {
		return append([]fv.EvidenceDomain(nil), c.RequiredDomains...)
	}
	plan := claimPlanV2(env.Plan, c.AtomicClaim.ClaimID)
	if plan.RequiredDomains != nil {
		return append([]fv.EvidenceDomain(nil), plan.RequiredDomains...)
	}
	for _, requirement := range env.Requirements.Requirements {
		if requirement.ClaimID == c.AtomicClaim.ClaimID {
			return append([]fv.EvidenceDomain(nil), requirement.EvidenceDomains...)
		}
	}
	return nil
}

func containsEvidenceDomainV2(domains []fv.EvidenceDomain, want fv.EvidenceDomain) bool {
	for _, domain := range domains {
		if domain == want {
			return true
		}
	}
	return false
}

func historicalDomainsCoveredV2(
	cur fact.VerificationEnvelopeV2,
	c fact.ClaimVerificationV2,
	oldDomains []fv.EvidenceDomain,
) bool {
	currentDomains := requiredDomainsV2(cur, c)
	for _, required := range oldDomains {
		if !containsEvidenceDomainV2(currentDomains, required) ||
			!domainCompletedV2(c, required) {
			return false
		}
	}
	return len(oldDomains) > 0
}

func domainCompletedV2(c fact.ClaimVerificationV2, domain fv.EvidenceDomain) bool {
	for _, method := range c.MethodResults {
		if method.ExecutionStatus != "succeeded" ||
			method.Coverage != fv.SemanticCoverageFull ||
			method.Relation != "supports" && method.Relation != "refutes" {
			continue
		}
		if method.Domain == domain ||
			domain == fv.EvidenceDomainPublic && method.Method == fv.MethodRule {
			return true
		}
	}
	if c.Semantic == nil {
		return false
	}
	for _, result := range c.Semantic.DomainResults {
		if result.Domain == domain &&
			result.Coverage == fv.SemanticCoverageFull &&
			(result.Relation == "supports" || result.Relation == "refutes") &&
			(len(result.Citations) != 0 || result.Source == "rule") {
			return true
		}
	}
	return false
}

func verifiedCorrectClaimV2(env fact.VerificationEnvelopeV2, c fact.ClaimVerificationV2) bool {
	if c.FinalizationStatus != fv.Finalized || c.FinalVerdict != ie.VerdictCorrect {
		return false
	}
	required := requiredDomainsV2(env, c)
	if len(required) == 0 {
		return false
	}
	for _, domain := range required {
		if !domainSupportsV2(c, domain) {
			return false
		}
	}
	return true
}

func domainSupportsV2(c fact.ClaimVerificationV2, domain fv.EvidenceDomain) bool {
	for _, method := range c.MethodResults {
		if method.ExecutionStatus != "succeeded" || method.Relation != "supports" ||
			method.Coverage != fv.SemanticCoverageFull {
			continue
		}
		if method.Method == fv.MethodRule && domain == fv.EvidenceDomainPublic {
			return true
		}
		if method.Domain == domain && len(method.CitationIDs) > 0 {
			return true
		}
	}
	if c.Semantic == nil {
		return false
	}
	for _, result := range c.Semantic.DomainResults {
		if result.Domain == domain && result.Relation == "supports" &&
			result.Coverage == fv.SemanticCoverageFull &&
			(len(result.Citations) > 0 || result.Source == "rule") {
			return true
		}
	}
	return false
}

func claimUsesPrivateEvidenceV2(
	envelope fact.VerificationEnvelopeV2,
	claim fact.ClaimVerificationV2,
) bool {
	for _, requirement := range envelope.Requirements.Requirements {
		if requirement.ClaimID != claim.AtomicClaim.ClaimID {
			continue
		}
		for _, domain := range requirement.EvidenceDomains {
			if domain == fv.EvidenceDomainPrivate {
				return true
			}
		}
		return false
	}
	// A missing requirement cannot be treated as public.
	return true
}

func deterministicV2(cur CurrentV2, c fact.ClaimVerificationV2, h HistoryErrorSource) (Relation, bool) {
	return deterministicPairV2(cur, c, h, false)
}

func deterministicPairV2(
	cur CurrentV2,
	c fact.ClaimVerificationV2,
	h HistoryErrorSource,
	targeted bool,
) (Relation, bool) {
	compatible := compatibleV2(cur, c, h)
	if targeted {
		compatible = compatibleTargetedV2(cur, c, h)
	}
	if !decisiveV2(c) || !compatible {
		return Unconfirmed, false
	}
	old := historyClaimV2(h)
	if old == nil {
		legacy := historyClaim(h)
		if legacy == nil {
			return Unconfirmed, false
		}
		if differentLegacyRuleObligationsV2(
			h.Verification,
			*legacy,
			cur.Envelope,
			c,
		) {
			return Independent, true
		}
		if c.AtomicClaim.ClaimText == legacy.AtomicClaim.ClaimText &&
			c.AtomicClaim.LegacyQuote == legacy.AtomicClaim.LegacyQuote {
			if c.FinalVerdict == ie.VerdictIncorrect {
				return repeated(h, Same), true
			}
			if legacy.FinalVerdict == ie.VerdictIncorrect &&
				c.FinalVerdict == ie.VerdictCorrect &&
				h.EvidenceStatus == "independently_verified" &&
				verifiedCorrectClaimV2(cur.Envelope, c) &&
				trustedCorrectionScopeV2(cur, c, h) &&
				sameLegacyRuleScope(h.Verification, *legacy, cur.Envelope, c) {
				return Corrected, true
			}
		}
		if legacy.FinalVerdict == ie.VerdictIncorrect && c.FinalVerdict == ie.VerdictCorrect &&
			h.EvidenceStatus == "independently_verified" &&
			verifiedCorrectClaimV2(cur.Envelope, c) &&
			trustedCorrectionScopeV2(cur, c, h) &&
			sameLegacyRuleScope(h.Verification, *legacy, cur.Envelope, c) {
			return Corrected, true
		}
		return Unconfirmed, false
	}
	if c.AtomicClaim.ClaimText == old.AtomicClaim.ClaimText &&
		c.AtomicClaim.LegacyQuote == old.AtomicClaim.LegacyQuote {
		if c.FinalVerdict == ie.VerdictIncorrect {
			return repeated(h, Same), true
		}
		if old.FinalVerdict == ie.VerdictIncorrect && c.FinalVerdict == ie.VerdictCorrect &&
			h.EvidenceStatus == "independently_verified" &&
			verifiedCorrectClaimV2(cur.Envelope, c) &&
			trustedCorrectionScopeV2(cur, c, h) {
			return Corrected, true
		}
	}
	if differentRuleObligationsV2(h.VerificationV2, *old, cur.Envelope, c) {
		return Independent, true
	}
	oldRule, currentRule := sameRuleScopeV2(h.VerificationV2, *old, cur.Envelope, c)
	if oldRule != nil && currentRule != nil {
		if c.FinalVerdict == ie.VerdictCorrect && old.FinalVerdict == ie.VerdictIncorrect &&
			oldRule.Relation == "refutes" && currentRule.Relation == "supports" &&
			oldRule.ExpectedForm == currentRule.ExpectedForm &&
			h.EvidenceStatus == "independently_verified" &&
			verifiedCorrectClaimV2(cur.Envelope, c) &&
			trustedCorrectionScopeV2(cur, c, h) {
			return Corrected, true
		}
		if c.FinalVerdict == ie.VerdictIncorrect && old.FinalVerdict == ie.VerdictIncorrect &&
			oldRule.Relation == "refutes" && currentRule.Relation == "refutes" &&
			sameCandidateBindingV2(oldRule.Bindings, currentRule.Bindings) {
			return repeated(h, Paraphrase), true
		}
	}
	return Unconfirmed, false
}

func differentLegacyRuleObligationsV2(
	oldEnvelope *fact.VerificationEnvelope,
	oldClaim fv.ClaimVerification,
	currentEnvelope fact.VerificationEnvelopeV2,
	currentClaim fact.ClaimVerificationV2,
) bool {
	if oldEnvelope == nil {
		return false
	}
	oldRule := ruleFor(oldEnvelope, oldClaim.AtomicClaim.ClaimID)
	currentRule := ruleMethodV2(currentClaim)
	if oldRule == nil || currentRule == nil ||
		currentRule.ExecutionStatus != "succeeded" ||
		currentRule.Coverage != fv.SemanticCoverageFull {
		return false
	}
	oldPlan := claimPlanV1(oldEnvelope.Plan, oldClaim.AtomicClaim.ClaimID)
	currentPlan := claimPlanV2(currentEnvelope.Plan, currentClaim.AtomicClaim.ClaimID)
	if len(oldPlan.Rules) == 0 || !reflect.DeepEqual(oldPlan.Rules, currentPlan.Rules) {
		return false
	}
	for _, rule := range currentPlan.Rules {
		if rule == oldRule.Check.Input.Rule &&
			differentATTSDPObligations(
				oldRule.Check.Input.Rule,
				rule,
				oldRule.Check.Input.Bindings,
				currentRule.Bindings,
			) {
			return true
		}
	}
	return false
}

func differentRuleObligationsV2(
	oldEnvelope *fact.VerificationEnvelopeV2,
	oldClaim fact.ClaimVerificationV2,
	currentEnvelope fact.VerificationEnvelopeV2,
	currentClaim fact.ClaimVerificationV2,
) bool {
	if oldEnvelope == nil {
		return false
	}
	oldPlan := claimPlanV2(oldEnvelope.Plan, oldClaim.AtomicClaim.ClaimID)
	currentPlan := claimPlanV2(currentEnvelope.Plan, currentClaim.AtomicClaim.ClaimID)
	if len(oldPlan.Rules) == 0 || !reflect.DeepEqual(oldPlan.Rules, currentPlan.Rules) {
		return false
	}
	oldRule, currentRule := ruleMethodV2(oldClaim), ruleMethodV2(currentClaim)
	if oldRule == nil || currentRule == nil ||
		oldRule.ExecutionStatus != "succeeded" ||
		currentRule.ExecutionStatus != "succeeded" ||
		oldRule.Coverage != fv.SemanticCoverageFull ||
		currentRule.Coverage != fv.SemanticCoverageFull {
		return false
	}
	for _, rule := range oldPlan.Rules {
		if differentATTSDPObligations(rule, rule, oldRule.Bindings, currentRule.Bindings) {
			return true
		}
	}
	return false
}

func sameLegacyRuleScope(
	oldEnvelope *fact.VerificationEnvelope,
	oldClaim fv.ClaimVerification,
	currentEnvelope fact.VerificationEnvelopeV2,
	currentClaim fact.ClaimVerificationV2,
) bool {
	if oldEnvelope == nil {
		return false
	}
	oldRule := ruleFor(oldEnvelope, oldClaim.AtomicClaim.ClaimID)
	currentRule := ruleMethodV2(currentClaim)
	if oldRule == nil || currentRule == nil ||
		oldRule.ExecutionStatus != "succeeded" || currentRule.ExecutionStatus != "succeeded" ||
		oldRule.Relation != "refutes" || currentRule.Relation != "supports" ||
		oldRule.ExpectedForm != currentRule.ExpectedForm {
		return false
	}
	oldPlan := claimPlanV1(oldEnvelope.Plan, oldClaim.AtomicClaim.ClaimID)
	currentPlan := claimPlanV2(currentEnvelope.Plan, currentClaim.AtomicClaim.ClaimID)
	return len(oldPlan.Rules) > 0 &&
		reflect.DeepEqual(oldPlan.Rules, currentPlan.Rules) &&
		oldRule.Check.Input.SemanticSignature == currentRule.SemanticSignature &&
		oldRule.Check.Input.Form == currentRule.Form &&
		sameRuleBindings(oldRule.Check.Input.Bindings, currentRule.Bindings) &&
		sameTrustedTopic(oldEnvelope.Plan.Context.Topic, currentEnvelope.Plan.Context.Topic)
}

func claimPlanV1(plan fv.RoutePlan, claimID string) fv.ClaimRoutePlan {
	for _, claim := range plan.Claims {
		if claim.ClaimID == claimID {
			return claim
		}
	}
	return fv.ClaimRoutePlan{}
}

func sameRuleScopeV2(
	oldEnvelope *fact.VerificationEnvelopeV2,
	oldClaim fact.ClaimVerificationV2,
	currentEnvelope fact.VerificationEnvelopeV2,
	currentClaim fact.ClaimVerificationV2,
) (*fact.MethodVerificationResultV2, *fact.MethodVerificationResultV2) {
	if oldEnvelope == nil {
		return nil, nil
	}
	oldPlan := claimPlanV2(oldEnvelope.Plan, oldClaim.AtomicClaim.ClaimID)
	currentPlan := claimPlanV2(currentEnvelope.Plan, currentClaim.AtomicClaim.ClaimID)
	if len(oldPlan.Rules) == 0 || !reflect.DeepEqual(oldPlan.Rules, currentPlan.Rules) {
		return nil, nil
	}
	oldRule := ruleMethodV2(oldClaim)
	currentRule := ruleMethodV2(currentClaim)
	if oldRule == nil || currentRule == nil || oldRule.ExecutionStatus != "succeeded" ||
		currentRule.ExecutionStatus != "succeeded" || oldRule.Coverage != fv.SemanticCoverageFull ||
		currentRule.Coverage != fv.SemanticCoverageFull ||
		oldRule.SemanticSignature == "" || oldRule.SemanticSignature != currentRule.SemanticSignature ||
		oldRule.Form == "" || oldRule.Form != currentRule.Form ||
		!sameRuleBindings(oldRule.Bindings, currentRule.Bindings) ||
		!sameTrustedTopic(oldEnvelope.Plan.Context.Topic, currentEnvelope.Plan.Context.Topic) {
		return nil, nil
	}
	return oldRule, currentRule
}

func sameTrustedTopic(a, b fv.TrustedTopicContext) bool {
	return a.Version == b.Version &&
		a.Variant == b.Variant &&
		reflect.DeepEqual(a.Prerequisites, b.Prerequisites)
}

func sameRuleBindings(a, b []rules.InputBinding) bool {
	if a == nil || b == nil || len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.Name != y.Name || x.Position != y.Position || x.Unit != y.Unit {
			return false
		}
		if x.Name != "candidate" && x.Name != "statement" && x.Name != "scope" &&
			!reflect.DeepEqual(x.Value, y.Value) {
			return false
		}
	}
	return true
}

func sameCandidateBindingV2(a, b []rules.InputBinding) bool {
	for _, x := range a {
		if x.Name != "candidate" {
			continue
		}
		for _, y := range b {
			if y.Name == "candidate" {
				return reflect.DeepEqual(x.Value, y.Value)
			}
		}
		return false
	}
	return false
}

// The actual published target outranks resolved predecessors only when every
// predecessor is independently proven to express the same earlier error. This
// uses existing persisted V2 evidence and adds no pair or model call.
func publishedTargetMatchV2(
	cur CurrentV2,
	h HistorySnapshot,
	histories []HistoryErrorSource,
	matches []Proposal,
) (Proposal, bool) {
	var target *HistoryErrorSource
	for i := range histories {
		if histories[i].Record.ID == h.PublishedTarget {
			target = &histories[i]
			break
		}
	}
	if target == nil || target.TopicID != h.TopicID ||
		target.Record.LastQuestion != cur.Envelope.InputRef.QuestionIndex {
		return Proposal{}, false
	}
	switch target.Record.Status {
	case st.Challenged, st.Partial, st.Unresolved:
	default:
		return Proposal{}, false
	}
	var match Proposal
	for _, proposal := range matches {
		if proposal.ErrorID == h.PublishedTarget && proposal.Status == "confirmed" {
			match = proposal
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
		if other.Record.Status != st.Resolved || target.VerificationV2 == nil {
			return Proposal{}, false
		}
		original := historyClaimV2(*target)
		if original == nil {
			return Proposal{}, false
		}
		relation, ok := deterministicV2(
			CurrentV2{Envelope: *target.VerificationV2, Answer: target.Answer, TopicID: h.TopicID},
			*original, other,
		)
		if !ok || relation != Recurrence {
			return Proposal{}, false
		}
	}
	return match, true
}

func buildTargetDiagnosticV2(h HistorySnapshot, plan Plan) *TargetDiagnostic {
	if h.PublishedStrategy != strategy.Corrective || h.PublishedTarget == "" {
		return nil
	}
	out := &TargetDiagnostic{
		TargetErrorID: h.PublishedTarget, MatchResult: "not_matched",
		Coverage: "unavailable", StateTransition: "unavailable->unavailable",
		UnresolvedReason: "target_history_unavailable",
	}
	var target *HistoryErrorSource
	for i := range h.Errors {
		if h.Errors[i].Record.ID == h.PublishedTarget {
			target = &h.Errors[i]
			break
		}
	}
	if target == nil {
		return out
	}
	from := string(target.Record.Status)
	out.StateTransition = from + "->" + from
	var match, fallback *Proposal
	for i := range plan.Proposals {
		proposal := &plan.Proposals[i]
		if proposal.ErrorID != h.PublishedTarget {
			continue
		}
		if proposal.Status == "confirmed" {
			match = proposal
			break
		}
		if fallback == nil {
			fallback = proposal
		}
	}
	if match == nil {
		for i := range plan.Proposals {
			proposal := &plan.Proposals[i]
			if proposal.Status == "confirmed" && proposal.Relation == IndependentFact {
				match = proposal
				break
			}
			if fallback == nil {
				fallback = proposal
			}
		}
	}
	if match == nil {
		match = fallback
	}
	if match == nil {
		out.UnresolvedReason = targetModelFailureV2(plan)
		return out
	}
	out.MatchResult = string(match.Relation) + "/" + match.Status
	out.Coverage = targetCoverageV2(*match)
	to := target.Record.Status
	if match.Status == "confirmed" {
		switch match.Relation {
		case Corrected:
			to = st.Resolved
		case Partly:
			to = st.Partial
		case Same, Paraphrase:
			to = st.Unresolved
		}
	}
	out.StateTransition = from + "->" + string(to)
	if to == st.Resolved && match.Relation == Corrected && match.Status == "confirmed" {
		out.UnresolvedReason = ""
		return out
	}
	out.UnresolvedReason = targetUnresolvedReasonV2(plan, *match)
	return out
}

func targetCoverageV2(proposal Proposal) string {
	switch {
	case proposal.Relation == Corrected && proposal.Status == "confirmed" &&
		len(proposal.Covered) > 0 && len(proposal.Missing) == 0:
		return "full"
	case proposal.Relation == Partly || len(proposal.Missing) > 0:
		return "partial"
	default:
		return "none"
	}
}

func targetUnresolvedReasonV2(plan Plan, proposal Proposal) string {
	if proposal.Status == "failed" {
		return targetModelFailureV2(plan)
	}
	if proposal.Status == "confirmed" {
		switch proposal.Relation {
		case Partly:
			return "partial_correction"
		case Same, Paraphrase:
			return "repeat_error_not_corrected"
		case Independent, IndependentFact:
			if proposal.Basis == "scope_comparison" {
				return "target_scope_comparison"
			}
			return "independent_fact_not_correction"
		}
	}
	switch proposal.Reason {
	case "current_fact_unavailable", "multiple_history_candidates",
		"association_budget_exhausted", "conflicting_current_associations":
		return proposal.Reason
	}
	if proposal.Basis == "scope_comparison" {
		return "target_scope_comparison"
	}
	if plan.ModelStatus == "succeeded" {
		return "model_unconfirmed"
	}
	return targetModelFailureV2(plan)
}

func targetModelFailureV2(plan Plan) string {
	if plan.ModelErrorCode != "" {
		return plan.ModelErrorCode
	}
	if plan.ModelStatus != "" && plan.ModelStatus != "not_required" &&
		plan.ModelStatus != "succeeded" {
		return "association_" + plan.ModelStatus
	}
	return "unconfirmed_relation"
}

func claimPlanV2(plan fact.VerificationPlanV2, claimID string) fact.ClaimVerificationPlanV2 {
	for _, claim := range plan.Claims {
		if claim.ClaimID == claimID {
			return claim
		}
	}
	return fact.ClaimVerificationPlanV2{}
}

func ruleMethodV2(claim fact.ClaimVerificationV2) *fact.MethodVerificationResultV2 {
	for i := range claim.MethodResults {
		if claim.MethodResults[i].Method == fv.MethodRule {
			return &claim.MethodResults[i]
		}
	}
	return nil
}

func makeProposalV2(c fact.ClaimVerificationV2, h HistoryErrorSource, relation Relation, basis, reason string) Proposal {
	comparison := "compatible_conditions_version_quantifier_scope_and_technical_identity"
	if historyClaimV2(h) == nil {
		comparison = "legacy_scope_unavailable"
	}
	errorID := h.Record.ID
	if relation == Independent || relation == IndependentFact {
		errorID = ""
	}
	return Proposal{
		ClaimID: c.AtomicClaim.ClaimID, FactIndex: c.AtomicClaim.Ordinal,
		ScopeComparison: comparison, ErrorID: errorID, OriginalSource: h.Source,
		Relation: relation, Status: "confirmed", Basis: basis, Reason: reason,
		OldQuote: h.Record.Original.Quote, CurrentQuote: c.AtomicClaim.LegacyQuote,
		Covered: []string{h.Record.Original.Quote}, Missing: []string{},
	}
}

func validateDraftV2(
	draft verifier.AssociationDraft,
	pending []v2Pair,
) (map[string]verifier.AssociationRow, error) {
	if len(draft.Results) != len(pending) {
		return nil, fmt.Errorf("association v2 incomplete pairs")
	}
	allowed := map[string]v2Pair{}
	for _, pair := range pending {
		allowed[pair.Claim.AtomicClaim.ClaimID+"\x00"+pair.History.Record.ID] = pair
	}
	out := map[string]verifier.AssociationRow{}
	for _, row := range draft.Results {
		key := row.ClaimID + "\x00" + row.ErrorID
		pair, ok := allowed[key]
		if !ok || out[key].Relation != "" {
			return nil, fmt.Errorf("association v2 pair binding")
		}
		if !quoteIn(pair.History.Record.Original.Quote, row.OldQuote) ||
			!quoteIn(pair.Claim.AtomicClaim.LegacyQuote, row.CurrentQuote) {
			return nil, fmt.Errorf("association v2 quotes")
		}
		for _, obligation := range append(append([]string{}, row.Covered...), row.Missing...) {
			if !quoteIn(pair.History.Record.Original.Quote, obligation) {
				return nil, fmt.Errorf("association v2 obligation outside original")
			}
		}
		for _, covered := range row.Covered {
			for _, missing := range row.Missing {
				if covered == missing {
					return nil, fmt.Errorf("association v2 contradictory coverage")
				}
			}
		}
		relation := Relation(row.Relation)
		switch relation {
		case Same, Paraphrase:
			if !decisiveV2(pair.Claim) || pair.Claim.FinalVerdict != ie.VerdictIncorrect {
				return nil, fmt.Errorf("association v2 repeated requires verified incorrect")
			}
		case Corrected:
			switch {
			case !verifiedCorrectClaimV2(pair.Current.Envelope, pair.Claim):
				return nil, fmt.Errorf("association v2 corrected current unverified")
			case pair.History.EvidenceStatus != "independently_verified":
				return nil, fmt.Errorf("association v2 corrected history unverified")
			case len(row.Covered) == 0:
				return nil, fmt.Errorf("association v2 corrected empty coverage")
			case len(row.Missing) != 0:
				return nil, fmt.Errorf("association v2 corrected missing obligations")
			case row.OldQuote != pair.History.Record.Original.Quote:
				return nil, fmt.Errorf("association v2 corrected old quote incomplete")
			case !quoteFullyCoveredV2(pair.History.Record.Original.Quote, row.Covered):
				return nil, fmt.Errorf("association v2 corrected coverage incomplete")
			case !trustedCorrectionScopeV2(pair.Current, pair.Claim, pair.History):
				return nil, fmt.Errorf("association v2 corrected untrusted scope")
			}
		case Partly:
			if !decisiveV2(pair.Claim) || pair.Claim.FinalVerdict != ie.VerdictIncorrect ||
				pair.History.EvidenceStatus != "independently_verified" ||
				len(row.Covered) == 0 || len(row.Missing) == 0 ||
				!trustedCorrectionScopeV2(pair.Current, pair.Claim, pair.History) {
				return nil, fmt.Errorf("association v2 partial requires remaining verified error")
			}
		case Independent, IndependentFact, Unconfirmed:
			if relation == IndependentFact && !verifiedCorrectClaimV2(pair.Current.Envelope, pair.Claim) {
				return nil, fmt.Errorf("association v2 independent fact requires verified correct claim")
			}
		default:
			return nil, fmt.Errorf("association v2 relation")
		}
		compatible := compatibleV2(pair.Current, pair.Claim, pair.History)
		if pair.Targeted {
			compatible = compatibleTargetedV2(
				pair.Current, pair.Claim, pair.History,
			)
		}
		if relation != Independent && relation != IndependentFact && relation != Unconfirmed &&
			!compatible {
			return nil, fmt.Errorf("association v2 incompatible scope")
		}
		out[key] = row
	}
	return out, nil
}

func quoteFullyCoveredV2(original string, covered []string) bool {
	if strings.TrimSpace(original) == "" || len(covered) == 0 {
		return false
	}
	marked := make([]bool, len(original))
	for _, piece := range covered {
		if piece == "" {
			continue
		}
		for offset := 0; offset < len(original); {
			index := strings.Index(original[offset:], piece)
			if index < 0 {
				break
			}
			start := offset + index
			for i := start; i < start+len(piece) && i < len(marked); i++ {
				marked[i] = true
			}
			offset = start + len(piece)
		}
	}
	for index, r := range original {
		if marked[index] || unicode.IsSpace(r) || unicode.IsPunct(r) {
			continue
		}
		return false
	}
	return true
}

func associationRunErrorCode(ctx context.Context, err error) string {
	if errors.Is(err, context.DeadlineExceeded) || ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) || ctx != nil && errors.Is(ctx.Err(), context.Canceled) {
		return "canceled"
	}
	if info := structured.ClassifyRunError(err); info.Code != "" {
		return "model_" + info.Code
	}
	return "model_execution_failed"
}

func associationValidationCode(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	switch {
	case strings.Contains(text, "incomplete pairs"):
		return "output_pair_count"
	case strings.Contains(text, "pair binding"), strings.Contains(text, "foreign pair"),
		strings.Contains(text, "duplicate pair"):
		return "output_pair_binding"
	case strings.Contains(text, "quotes"):
		return "invalid_quotes"
	case strings.Contains(text, "obligation outside original"):
		return "obligation_outside_original"
	case strings.Contains(text, "contradictory coverage"):
		return "contradictory_coverage"
	case strings.Contains(text, "corrected current unverified"):
		return "corrected_current_unverified"
	case strings.Contains(text, "corrected history unverified"):
		return "corrected_history_unverified"
	case strings.Contains(text, "corrected empty coverage"):
		return "corrected_empty_coverage"
	case strings.Contains(text, "corrected missing obligations"):
		return "corrected_missing_obligations"
	case strings.Contains(text, "corrected old quote incomplete"):
		return "corrected_old_quote_incomplete"
	case strings.Contains(text, "corrected coverage incomplete"):
		return "corrected_coverage_incomplete"
	case strings.Contains(text, "corrected untrusted scope"):
		return "corrected_untrusted_scope"
	case strings.Contains(text, "partial requires remaining verified error"):
		return "partial_incomplete_or_unverified"
	case strings.Contains(text, "independent fact requires verified correct"):
		return "independent_fact_unverified"
	case strings.Contains(text, "incompatible scope"):
		return "incompatible_scope"
	default:
		return "output_validation"
	}
}

func BuildContextV2(cur CurrentV2, p Plan, d strategy.Decision) (*fv.VerificationContext, error) {
	if err := cur.Envelope.Validate(cur.Answer); err != nil {
		return nil, err
	}
	if p.InputRef != cur.Envelope.InputRef || d.FactIndex == nil {
		return nil, nil
	}
	i := *d.FactIndex
	if i < 0 || i >= len(cur.Envelope.Claims) {
		return nil, fmt.Errorf("association context target")
	}
	c := cur.Envelope.Claims[i]
	out := &fv.VerificationContext{
		TargetClaimID: c.AtomicClaim.ClaimID, FactIndex: i,
		Verdict: c.FinalVerdict, Severity: c.Severity,
		DecisionBasis: c.DecisionBasis, CitationIDs: append([]string(nil), c.CitationIDs...),
		OperationalErrors: append([]string(nil), c.OperationalErrors...),
		Evidence:          []fv.EvidenceLocationV2{},
	}
	if c.Semantic != nil {
		for _, domain := range c.Semantic.DomainResults {
			for _, citation := range domain.Citations {
				out.Evidence = append(out.Evidence, fv.EvidenceLocationV2{
					CitationID: citation.CitationID, EvidenceID: citation.EvidenceID,
					Domain: citation.Domain, Quote: citation.Quote,
					GenerationID: citation.GenerationID, DocumentID: citation.DocumentID,
					VersionID: citation.VersionID, ChunkID: citation.ChunkID,
					SourceID: citation.SourceID, ProjectID: citation.ProjectID,
					BuildID: citation.BuildID, ManifestHash: citation.ManifestHash,
					FileID: citation.FileID, Path: citation.Path,
					StartLine: citation.StartLine, EndLine: citation.EndLine,
					StartByte: citation.StartByte, EndByte: citation.EndByte,
					FileHash: citation.FileHash, ContentHash: citation.ContentHash,
				})
			}
		}
	}
	project := cur.Envelope.Request.PrivateProject.Project
	if project.ProjectID != 0 {
		out.Project = &project
	}
	if c.FinalVerdict == ie.VerdictUnknown {
		out.Uncertainty = c.Reason
	}
	for _, proposal := range p.Proposals {
		if proposal.FactIndex == i {
			out.Relation = string(proposal.Relation)
			if proposal.Status == "confirmed" {
				out.ErrorID = proposal.ErrorID
			}
		}
	}
	return out, nil
}
