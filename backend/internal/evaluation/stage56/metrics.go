package stage56

import (
	"sort"
	"strings"
)

type Ratio struct {
	Numerator   int      `json:"numerator"`
	Denominator int      `json:"denominator"`
	Value       *float64 `json:"value"`
	Status      string   `json:"status"`
	Definition  string   `json:"definition"`
	Pending     int      `json:"pending,omitempty"`
	Complete    bool     `json:"complete"`
}

func NewRatio(numerator, denominator int, definition string) Ratio {
	out := Ratio{Numerator: numerator, Denominator: denominator, Status: "N/A", Definition: definition, Complete: true}
	if denominator > 0 {
		value := float64(numerator) / float64(denominator)
		out.Value = &value
		out.Status = "measured"
	}
	return out
}

func newPartialRatio(numerator, denominator, pending int, definition string) Ratio {
	out := NewRatio(numerator, denominator, definition)
	out.Pending = pending
	out.Complete = pending == 0
	if out.Status == "measured" && pending > 0 {
		out.Status = "measured_resolved_subset"
	}
	return out
}

type CitationPrediction struct {
	EvidenceKey             string `json:"evidence_key"`
	Path                    string `json:"path"`
	Locator                 string `json:"locator"`
	SourceHash              string `json:"source_hash"`
	ReadbackVerified        bool   `json:"readback_verified"`
	SemanticSupport         bool   `json:"semantic_support"`
	SemanticSupportVerified bool   `json:"semantic_support_verified"`
	BindingStatus           string `json:"binding_status"`
}

type ClaimPrediction struct {
	ClaimID          string               `json:"claim_id,omitempty"`
	Quote            string               `json:"quote"`
	ClaimText        string               `json:"claim_text"`
	Scope            ClaimScope           `json:"scope,omitempty"`
	Domains          []string             `json:"domains"`
	Verdict          Verdict              `json:"verdict"`
	Citations        []CitationPrediction `json:"citations"`
	CorrectionStatus string               `json:"correction_status"`
}

type HistoricalAssociationPrediction struct {
	ClaimID    string `json:"claim_id"`
	ErrorID    string `json:"error_id"`
	Obligation string `json:"obligation"`
	Relation   string `json:"relation"`
	Status     string `json:"status"`
}

type Prediction struct {
	CaseID                 string                            `json:"case_id"`
	Claims                 []ClaimPrediction                 `json:"claims"`
	HistoricalAssociations []HistoricalAssociationPrediction `json:"historical_associations,omitempty"`
	FollowUpStatus         string                            `json:"follow_up_status"`
	FollowUpCapability     FollowUpCapability                `json:"follow_up_capability,omitempty"`
	Execution              ExecutionStatus                   `json:"execution"`
	CrediblePartialClaims  bool                              `json:"credible_partial_claims,omitempty"`
}

type ScopeReport struct {
	Scope                        ClaimScope `json:"scope"`
	ClaimRecall                  Ratio      `json:"claim_recall"`
	RoutingAccuracy              Ratio      `json:"routing_accuracy"`
	GivenClaimVerdictAccuracy    Ratio      `json:"given_claim_verdict_accuracy"`
	EndToEndVerdictAccuracy      Ratio      `json:"end_to_end_verdict_accuracy"`
	ErrorPrecision               Ratio      `json:"error_precision"`
	AllResolvedErrorPrecision    Ratio      `json:"all_resolved_error_precision"`
	ErrorRecall                  Ratio      `json:"error_recall"`
	ErrorF1                      Ratio      `json:"error_f1"`
	FalseAccusationCorrect       Ratio      `json:"false_accusation_on_correct"`
	FalseAccusationInsufficient  Ratio      `json:"false_accusation_on_insufficient"`
	UnknownRate                  Ratio      `json:"unknown_rate"`
	CitationStructureAccuracy    Ratio      `json:"citation_structure_accuracy"`
	CitationSemanticAccuracy     Ratio      `json:"citation_semantic_accuracy"`
	CorrectionSuggestionAccuracy Ratio      `json:"correction_suggestion_accuracy"`
	HistoricalCorrectionAccuracy Ratio      `json:"historical_correction_accuracy"`
	PendingAccusations           int        `json:"pending_accusations"`
	ConfirmedExtraTP             int        `json:"confirmed_extra_true_positive"`
	ConfirmedExtraFP             int        `json:"confirmed_extra_false_positive"`
}

type PendingAccusation struct {
	CaseID    string     `json:"case_id"`
	Quote     string     `json:"quote"`
	ClaimText string     `json:"claim_text"`
	Scope     ClaimScope `json:"scope,omitempty"`
}

type Report struct {
	Overall                 ScopeReport                `json:"overall"`
	ByScope                 map[ClaimScope]ScopeReport `json:"by_scope"`
	FollowUpAppropriateness Ratio                      `json:"follow_up_appropriateness"`
	ExecutionFailures       int                        `json:"execution_failures"`
	Cancellations           int                        `json:"cancellations"`
	Cases                   int                        `json:"cases"`
	Claims                  int                        `json:"reference_claims"`
	MissingResults          int                        `json:"missing_results"`
	PartialResults          int                        `json:"credible_partial_results"`
	UnsupportedFollowUps    int                        `json:"unsupported_follow_ups"`
	MissingFollowUps        int                        `json:"missing_follow_ups"`
	ExecutionGatedFollowUps int                        `json:"execution_gated_follow_ups"`
	PendingAccusations      []PendingAccusation        `json:"pending_accusations"`
	FixtureOnly             bool                       `json:"fixture_only"`
	RealSemanticAccuracy    string                     `json:"real_semantic_accuracy"`
}

type claimOutcome struct {
	caseID string
	gold   GoldClaim
	pred   *ClaimPrediction
}

type unmatchedAccusation struct {
	caseID string
	pred   ClaimPrediction
}

func normalizedClaim(value string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
}

func exactClaimMatch(gold GoldClaim, pred ClaimPrediction) bool {
	gq, pq := normalizedClaim(gold.Quote), normalizedClaim(pred.Quote)
	gt, pt := normalizedClaim(gold.ClaimText), normalizedClaim(pred.ClaimText)
	return gq != "" && pq != "" && gq == pq || gt != "" && pt != "" && gt == pt
}

func containedClaimMatch(gold GoldClaim, pred ClaimPrediction) bool {
	gq, pq := normalizedClaim(gold.Quote), normalizedClaim(pred.Quote)
	gt, pt := normalizedClaim(gold.ClaimText), normalizedClaim(pred.ClaimText)
	return gq != "" && pq != "" && (strings.Contains(gq, pq) || strings.Contains(pq, gq)) ||
		gt != "" && pt != "" && (strings.Contains(gt, pt) || strings.Contains(pt, gt))
}

func matchClaims(gold []GoldClaim, predictions []ClaimPrediction) ([]claimOutcome, []ClaimPrediction) {
	used := make([]bool, len(predictions))
	out := make([]claimOutcome, len(gold))
	for i, claim := range gold {
		out[i].gold = claim
		for j, pred := range predictions {
			if !used[j] && exactClaimMatch(claim, pred) {
				used[j] = true
				prediction := pred
				out[i].pred = &prediction
				break
			}
		}
	}
	goldCandidates := make([][]int, len(gold))
	predCandidates := make([][]int, len(predictions))
	for i, claim := range gold {
		if out[i].pred != nil {
			continue
		}
		for j, pred := range predictions {
			if used[j] || !containedClaimMatch(claim, pred) {
				continue
			}
			goldCandidates[i] = append(goldCandidates[i], j)
			predCandidates[j] = append(predCandidates[j], i)
		}
	}
	for i := range goldCandidates {
		if len(goldCandidates[i]) != 1 {
			continue
		}
		j := goldCandidates[i][0]
		if used[j] || len(predCandidates[j]) != 1 || predCandidates[j][0] != i {
			continue
		}
		used[j] = true
		prediction := predictions[j]
		out[i].pred = &prediction
	}
	unmatched := []ClaimPrediction{}
	for i, pred := range predictions {
		if !used[i] {
			unmatched = append(unmatched, pred)
		}
	}
	return out, unmatched
}

func sameDomains(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := append([]string{}, a...), append([]string{}, b...)
	sort.Strings(x)
	sort.Strings(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

func evidenceMatches(citation CitationPrediction, claim GoldClaim) bool {
	if !citation.ReadbackVerified || citation.Path == "" || citation.Locator == "" || citation.SourceHash == "" {
		return false
	}
	for _, evidence := range append(append([]EvidenceRef{}, claim.RequiredEvidence...), claim.AllowedAlternatives...) {
		if citation.EvidenceKey == evidence.EvidenceKey && citation.Path == evidence.Path && citation.Locator == evidence.Locator {
			return true
		}
	}
	return false
}

type historyOutcome struct {
	caseID        string
	scope         ClaimScope
	history       HistoryState
	pred          *Prediction
	validClaimIDs map[string]bool
	eligible      bool
}

func reviewFor(
	caseID string,
	pred ClaimPrediction,
	reviews []AdditionalClaimReview,
) (AdditionalClaimReview, bool) {
	for _, review := range reviews {
		if review.CaseID != caseID || !review.Confirmed {
			continue
		}
		if exactClaimMatch(GoldClaim{Quote: review.Quote, ClaimText: review.ClaimText}, pred) ||
			containedClaimMatch(GoldClaim{Quote: review.Quote, ClaimText: review.ClaimText}, pred) {
			return review, true
		}
	}
	return AdditionalClaimReview{}, false
}

func scopeMatch(scope, value ClaimScope) bool {
	return scope == "" || scope == value
}

func historicalCorrectionCorrect(
	prediction *Prediction,
	history HistoryState,
	validClaimIDs map[string]bool,
) bool {
	if prediction == nil || history.PriorErrorID == "" || history.PriorErrorObligation == "" {
		return false
	}
	for _, association := range prediction.HistoricalAssociations {
		if association.ErrorID == history.PriorErrorID &&
			association.Obligation == history.PriorErrorObligation &&
			association.Relation == "corrected" &&
			association.Status == "confirmed" &&
			validClaimIDs[association.ClaimID] {
			return true
		}
	}
	return false
}

func evaluateScope(
	scope ClaimScope,
	outcomes []claimOutcome,
	unmatched []unmatchedAccusation,
	reviews []AdditionalClaimReview,
	histories []historyOutcome,
) ScopeReport {
	var matched, routed, verdicts, correctVerdicts, correctGold, insufficientGold int
	var incorrectGold, tp, fp, fn int
	var falseCorrect, falseInsufficient, unknown int
	var citations, structuredCitations, semanticCitations int
	var correctionDenominator, correctionCorrect, pending, extraTP, extraFP int
	var historyDenominator, historyCorrect int
	for _, outcome := range outcomes {
		if scope != "" && outcome.gold.Scope != scope {
			continue
		}
		gold := outcome.gold
		if gold.ReferenceVerdict == VerdictCorrect {
			correctGold++
		}
		if gold.ReferenceVerdict == VerdictInsufficient {
			insufficientGold++
		}
		if gold.ReferenceVerdict == VerdictIncorrect {
			incorrectGold++
			correctionDenominator++
		}
		if outcome.pred == nil {
			if gold.ReferenceVerdict == VerdictIncorrect {
				fn++
			}
			continue
		}
		pred := *outcome.pred
		matched++
		if sameDomains(gold.ExpectedDomains, pred.Domains) {
			routed++
		}
		if pred.Verdict == gold.ReferenceVerdict {
			verdicts++
			correctVerdicts++
		}
		if pred.Verdict == VerdictUnknown {
			unknown++
		}
		if gold.ReferenceVerdict == VerdictIncorrect && pred.Verdict == VerdictIncorrect {
			tp++
		}
		if gold.ReferenceVerdict == VerdictIncorrect && pred.Verdict != VerdictIncorrect {
			fn++
		}
		if gold.ReferenceVerdict != VerdictIncorrect && pred.Verdict == VerdictIncorrect {
			fp++
			switch gold.ReferenceVerdict {
			case VerdictCorrect:
				falseCorrect++
			case VerdictInsufficient:
				falseInsufficient++
			}
		}
		if gold.ReferenceVerdict == VerdictIncorrect {
			if pred.CorrectionStatus == gold.ReferenceCorrection {
				correctionCorrect++
			}
		}
		for _, citation := range pred.Citations {
			citations++
			if citation.ReadbackVerified && citation.Path != "" && citation.Locator != "" && citation.SourceHash != "" {
				structuredCitations++
				if citation.SemanticSupportVerified && evidenceMatches(citation, gold) {
					semanticCitations++
				}
			}
		}
	}
	for _, accusation := range unmatched {
		if accusation.pred.Verdict != VerdictIncorrect {
			continue
		}
		review, confirmed := reviewFor(accusation.caseID, accusation.pred, reviews)
		category := accusation.pred.Scope
		if confirmed {
			category = review.Scope
		}
		if !scopeMatch(scope, category) {
			continue
		}
		if !confirmed {
			pending++
			continue
		}
		if review.Verdict == VerdictIncorrect {
			extraTP++
		} else {
			extraFP++
		}
	}
	for _, history := range histories {
		if !scopeMatch(scope, history.scope) || history.history.ReferenceRelation != "corrected" {
			continue
		}
		historyDenominator++
		if history.eligible && historicalCorrectionCorrect(history.pred, history.history, history.validClaimIDs) {
			historyCorrect++
		}
	}
	// Recall, Precision and F1 use the frozen Gold error set. Extra reviews retain
	// a separate all-resolved accusation precision and never extend these counts.
	precisionDenominator := tp + fp
	recallDenominator := incorrectGold
	precision := NewRatio(tp, precisionDenominator, "fixed Gold TP/(TP+FP); confirmed extra accusations are reported separately")
	allResolvedPrecision := newPartialRatio(tp+extraTP, tp+fp+extraTP+extraFP, pending, "all resolved TP/(TP+FP), including independently confirmed extra accusations")
	f1 := NewRatio(2*tp, 2*tp+fp+fn, "fixed Gold 2TP/(2TP+FP+FN); ExtraTP and ExtraFP are excluded")
	recall := NewRatio(tp, recallDenominator, "TP/(TP+FN) over all reference-incorrect claims including missed extraction")
	return ScopeReport{
		Scope:                        scope,
		ClaimRecall:                  NewRatio(matched, len(outcomesForScope(outcomes, scope)), "matched reference claims / all reference claims; missed extraction is FN"),
		RoutingAccuracy:              NewRatio(routed, matched, "exact trusted domain-set match / matched claims"),
		GivenClaimVerdictAccuracy:    NewRatio(correctVerdicts, matched, "verdict matches / claims available for given-claim evaluation"),
		EndToEndVerdictAccuracy:      NewRatio(verdicts, len(outcomesForScope(outcomes, scope)), "verdict matches / all reference claims including missed extraction"),
		ErrorPrecision:               precision,
		AllResolvedErrorPrecision:    allResolvedPrecision,
		ErrorRecall:                  recall,
		ErrorF1:                      f1,
		FalseAccusationCorrect:       NewRatio(falseCorrect, correctGold, "correct references predicted incorrect / all correct references"),
		FalseAccusationInsufficient:  NewRatio(falseInsufficient, insufficientGold, "insufficient references predicted incorrect / all insufficient references"),
		UnknownRate:                  NewRatio(unknown, matched, "predicted unknown / matched claims"),
		CitationStructureAccuracy:    NewRatio(structuredCitations, citations, "returned citations with readback and complete locator / all returned citations"),
		CitationSemanticAccuracy:     NewRatio(semanticCitations, structuredCitations, "semantically supporting citations matching gold/alternatives / structurally valid citations"),
		CorrectionSuggestionAccuracy: NewRatio(correctionCorrect, correctionDenominator, "correct correction suggestion / all reference-incorrect claims, including missed extraction"),
		HistoricalCorrectionAccuracy: NewRatio(historyCorrect, historyDenominator, "confirmed corrected relation to the referenced prior ErrorID and obligation / historical correction obligations"),
		PendingAccusations:           pending,
		ConfirmedExtraTP:             extraTP,
		ConfirmedExtraFP:             extraFP,
	}
}

func outcomesForScope(outcomes []claimOutcome, scope ClaimScope) []claimOutcome {
	if scope == "" {
		return outcomes
	}
	var out []claimOutcome
	for _, outcome := range outcomes {
		if outcome.gold.Scope == scope {
			out = append(out, outcome)
		}
	}
	return out
}

func Evaluate(
	dataset Dataset,
	predictions []Prediction,
	reviewSets ...[]AdditionalClaimReview,
) Report {
	reviews := []AdditionalClaimReview{}
	for _, set := range reviewSets {
		reviews = append(reviews, set...)
	}
	byCase := map[string]Prediction{}
	for _, prediction := range predictions {
		byCase[prediction.CaseID] = prediction
	}
	var outcomes []claimOutcome
	var unmatched []unmatchedAccusation
	var histories []historyOutcome
	followUpCorrect, followUpDenominator := 0, 0
	executionFailures, cancellations, missingResults, partialResults := 0, 0, 0, 0
	unsupportedFollowUps, missingFollowUps, executionGatedFollowUps := 0, 0, 0
	pendingDetails := []PendingAccusation{}
	for _, item := range dataset.Cases {
		prediction, ok := byCase[item.CaseID]
		execution := ExecutionMissing
		if ok {
			execution = prediction.Execution
			if execution == "" {
				execution = ExecutionMissing
			}
		}
		switch execution {
		case ExecutionFailed:
			executionFailures++
		case ExecutionCanceled:
			cancellations++
		case ExecutionMissing:
			missingResults++
		case ExecutionPartial:
			if prediction.CrediblePartialClaims {
				partialResults++
			}
		}
		accepted := ok && (execution == ExecutionOK || execution == ExecutionPartial && prediction.CrediblePartialClaims)
		var claims []ClaimPrediction
		if accepted {
			claims = prediction.Claims
		}
		matched, extra := matchClaims(item.ReferenceClaims, claims)
		scope := ClaimScope("")
		if len(item.ReferenceClaims) > 0 {
			scope = item.ReferenceClaims[0].Scope
		}
		for i := range matched {
			matched[i].caseID = item.CaseID
			outcomes = append(outcomes, matched[i])
		}
		for _, claim := range extra {
			unmatched = append(unmatched, unmatchedAccusation{caseID: item.CaseID, pred: claim})
			if claim.Verdict == VerdictIncorrect {
				if _, confirmed := reviewFor(item.CaseID, claim, reviews); !confirmed {
					pendingDetails = append(pendingDetails, PendingAccusation{
						CaseID: item.CaseID, Quote: claim.Quote, ClaimText: claim.ClaimText, Scope: claim.Scope,
					})
				}
			}
		}
		validClaimIDs := map[string]bool{}
		if accepted {
			for _, outcome := range matched {
				if outcome.pred != nil && outcome.pred.ClaimID != "" && outcome.pred.Verdict != "" {
					validClaimIDs[outcome.pred.ClaimID] = true
				}
			}
		}
		for _, history := range item.History {
			var ptr *Prediction
			if ok {
				copy := prediction
				ptr = &copy
			}
			histories = append(histories, historyOutcome{
				caseID: item.CaseID, scope: scope, history: history, pred: ptr,
				validClaimIDs: validClaimIDs, eligible: accepted,
			})
		}
		capability := FollowUpSupported
		if ok && prediction.FollowUpCapability != "" {
			capability = prediction.FollowUpCapability
		}
		if capability == FollowUpUnsupported {
			unsupportedFollowUps++
			continue
		}
		if capability != FollowUpSupported {
			continue
		}
		followUpDenominator++
		if !accepted {
			executionGatedFollowUps++
			continue
		}
		actual := ""
		if ok {
			actual = prediction.FollowUpStatus
		}
		if actual == "" {
			missingFollowUps++
			continue
		}
		for _, allowed := range item.AllowedFollowUps {
			if actual == allowed {
				followUpCorrect++
				break
			}
		}
	}
	scopes := map[ClaimScope]ScopeReport{
		ScopePublic:  evaluateScope(ScopePublic, outcomes, unmatched, reviews, histories),
		ScopePrivate: evaluateScope(ScopePrivate, outcomes, unmatched, reviews, histories),
		ScopeMixed:   evaluateScope(ScopeMixed, outcomes, unmatched, reviews, histories),
	}
	return Report{
		Overall:                 evaluateScope("", outcomes, unmatched, reviews, histories),
		ByScope:                 scopes,
		FollowUpAppropriateness: NewRatio(followUpCorrect, followUpDenominator, "generated strategy or explicit STOP allowed by case / all cases"),
		ExecutionFailures:       executionFailures,
		Cancellations:           cancellations,
		Cases:                   len(dataset.Cases),
		Claims:                  len(outcomes),
		MissingResults:          missingResults,
		PartialResults:          partialResults,
		UnsupportedFollowUps:    unsupportedFollowUps,
		MissingFollowUps:        missingFollowUps,
		ExecutionGatedFollowUps: executionGatedFollowUps,
		PendingAccusations:      pendingDetails,
		FixtureOnly:             true,
		RealSemanticAccuracy:    "PENDING",
	}
}
