package association

import (
	"testing"
	"time"

	verifier "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
)

func polarityCorrectionPair() (v2Pair, verifier.AssociationRow) {
	pair, row := v2DraftFixture(ie.VerdictCorrect, fv.Finalized, "independently_verified")
	oldText := "ImportText 不会在入口拒绝空文本，而是将空文本交给 SplitMarkdown 分块阶段处理。"
	currentText := "ImportText 会在入口直接拒绝空字符串。"
	pair.History.Record.Original = ie.FactCheckResult{
		Quote: oldText, Claim: oldText, ClaimType: ie.ClaimTypeAPIBehavior,
		Verdict: ie.VerdictIncorrect, Severity: ie.SeverityE2, Reason: "old wrong claim",
	}
	old := &pair.History.VerificationV2.Claims[0].AtomicClaim
	old.ClaimText, old.LegacyQuote, old.Negation = oldText, oldText, fv.Negated
	old.Candidates = fv.CandidateSemantics{
		Subject: "ImportText 对空文本的入口处理", Relation: "不在入口拒绝，而是转交", Object: "SplitMarkdown 分块阶段",
	}
	pair.Claim.AtomicClaim.ClaimText = currentText
	pair.Claim.AtomicClaim.LegacyQuote = currentText
	pair.Claim.AtomicClaim.Negation = fv.Affirmed
	pair.Claim.AtomicClaim.Candidates = fv.CandidateSemantics{
		Subject: "ImportText", Relation: "直接拒绝", Object: "空字符串",
	}
	pair.Current.Answer = currentText
	row.OldQuote = oldText
	row.CurrentQuote = currentText
	row.Covered = []string{oldText}
	row.Missing = []string{}
	return pair, row
}

func TestAssociationV2AllowsPolarityChangeIntoVerifiedCorrection(t *testing.T) {
	pair, row := polarityCorrectionPair()
	if !compatibleV2(pair.Current, pair.Claim, pair.History) {
		t.Fatal("verified polarity correction was rejected before semantic Association")
	}
	draft := verifier.AssociationDraft{Results: []verifier.AssociationRow{row}}
	if _, err := validateDraftV2(draft, []v2Pair{pair}); err != nil {
		t.Fatalf("full verified correction rejected: %v", err)
	}

	pair.Claim.MethodResults = nil
	if _, err := validateDraftV2(draft, []v2Pair{pair}); err == nil {
		t.Fatal("Correct without verified evidence resolved historical error")
	}
}

func TestAssociationV2CorrectionRequiresCompleteOriginalCoverage(t *testing.T) {
	for _, edit := range []func(*verifier.AssociationRow){
		func(row *verifier.AssociationRow) { row.OldQuote = "ImportText 不会在入口拒绝空文本" },
		func(row *verifier.AssociationRow) { row.Covered = []string{"ImportText"} },
		func(row *verifier.AssociationRow) { row.Missing = []string{"SplitMarkdown 分块阶段处理"} },
	} {
		pair, row := polarityCorrectionPair()
		edit(&row)
		if _, err := validateDraftV2(
			verifier.AssociationDraft{Results: []verifier.AssociationRow{row}},
			[]v2Pair{pair},
		); err == nil {
			t.Fatalf("incomplete correction accepted: %+v", row)
		}
	}
}

func TestAssociationV2ScopeGuardsStillRejectDifferentFacts(t *testing.T) {
	pair, _ := polarityCorrectionPair()
	if !sameTechnicalIdentityV2(pair.History.VerificationV2.Claims[0].AtomicClaim, pair.Claim.AtomicClaim) {
		t.Fatal("same ImportText identity was rejected")
	}

	differentFunction := pair
	differentFunction.Claim.AtomicClaim = pair.Claim.AtomicClaim
	differentFunction.Claim.AtomicClaim.Candidates.Subject = "SplitMarkdown"
	differentFunction.Claim.AtomicClaim.Candidates.Object = "空白字符串"
	if sameTechnicalIdentityV2(
		pair.History.VerificationV2.Claims[0].AtomicClaim,
		differentFunction.Claim.AtomicClaim,
	) || compatibleV2(differentFunction.Current, differentFunction.Claim, differentFunction.History) {
		t.Fatal("different function opposite claim was treated as compatible")
	}

	differentVersion := pair
	differentVersion.Claim.AtomicClaim.VersionContext = fv.VersionContext{Status: fv.Expressed, Text: "v6"}
	if compatibleV2(differentVersion.Current, differentVersion.Claim, differentVersion.History) {
		t.Fatal("different version was treated as compatible")
	}

	differentConditions := pair
	differentConditions.Claim.AtomicClaim.Conditions = fv.Conditions{
		Status: fv.Expressed, Texts: []string{"仅空白字符"},
	}
	if compatibleV2(differentConditions.Current, differentConditions.Claim, differentConditions.History) {
		t.Fatal("different conditions were treated as compatible")
	}
}

func TestAssociationV2BudgetDefaultAndRemainingClamp(t *testing.T) {
	if got := (Matcher{}).matchBudget(2 * time.Minute); got != DefaultBudget || DefaultBudget != 30*time.Second {
		t.Fatalf("default budget=%s", got)
	}
	if got := (Matcher{Budget: 45 * time.Second}).matchBudget(2 * time.Minute); got != 45*time.Second {
		t.Fatalf("configured budget=%s", got)
	}
	if got := (Matcher{Budget: 45 * time.Second}).matchBudget(7 * time.Second); got != 7*time.Second {
		t.Fatalf("remaining clamp=%s", got)
	}
	if got := (Matcher{}).matchBudget(0); got != 0 {
		t.Fatalf("zero remaining budget=%s", got)
	}
}
