package factverification

import (
	"testing"

	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

const fixtureAnswer = "Go支持<&>\n\"🙂"

func fixture(t *testing.T, answer string) ExtractionEnvelope {
	t.Helper()
	h, err := AnswerHash(answer)
	if err != nil {
		t.Fatal(err)
	}
	r := InputRef{OwnerScope{1, 2, "session"}, "attempt", 1, 3, h}
	c := AtomicClaim{Ordinal: 0, InputRef: r, QuoteSpans: []QuoteSpan{{0, len(answer)}}, LegacyQuote: answer, ClaimText: answer, ClaimType: intervieweval.ClaimTypeDefinition,
		Negation: Affirmed, Conditions: Conditions{NotExpressed, []string{}}, VersionContext: VersionContext{ContextUnknown, ""}, SpeechAct: Assertion, PublicCheckability: PublicTechnical, Criticality: Core, ExtractionVersion: "extractor/v1"}
	if len(c.ClaimText) > MaxTextBytes {
		c.ClaimText = "bounded text"
	}
	c.ClaimID, err = GenerateClaimID(answer, c)
	if err != nil {
		t.Fatal(err)
	}
	return ExtractionEnvelope{SchemaV1, r, "extractor/v1", ExtractionCoverage{DeclaredComplete, "模型声明；非证明"}, []ExtractionEntry{{c, PreliminaryLLM{PreliminaryUnknown, SeverityNone, "未核验", ""}}}, ""}
}
func resign(t *testing.T, answer string, e *ExtractionEnvelope) {
	t.Helper()
	for i := range e.Entries {
		id, err := GenerateClaimID(answer, e.Entries[i].Claim)
		if err != nil {
			t.Fatal(err)
		}
		e.Entries[i].Claim.ClaimID = id
	}
}

func TestFrozenEnums(t *testing.T) {
	groups := []struct{ got, want string }{
		{string(Assertion) + "," + string(Opinion) + "," + string(Question) + "," + string(Hypothesis) + "," + string(Quotation) + "," + string(SpeechUnknown), "assertion,opinion,question,hypothesis,quotation,unknown"},
		{string(PublicTechnical) + "," + string(PrivateProject) + "," + string(PublicNotApplicable) + "," + string(PublicUnknown), "public_technical,private_project,not_applicable,unknown"},
		{string(Core) + "," + string(Secondary) + "," + string(CriticalityUnknown), "core,secondary,unknown"},
		{string(ContextUnknown) + "," + string(NotExpressed) + "," + string(Expressed), "unknown,not_expressed,expressed"},
		{string(Affirmed) + "," + string(Negated) + "," + string(NegationUnknown), "affirmed,negated,unknown"},
		{string(ProvisionalCorrect) + "," + string(ProvisionalIncorrect) + "," + string(PreliminaryUnknown), "provisional_correct,provisional_incorrect,unknown"},
		{string(SeverityNone) + "," + string(SeverityE1) + "," + string(SeverityE2) + "," + string(SeverityE3), "none,E1,E2,E3"},
		{string(DeclaredComplete) + "," + string(DeclaredIncomplete) + "," + string(NoCheckableClaims) + "," + string(UncertainCandidates), "declared_complete,declared_incomplete,no_checkable_claims,uncertain_candidates"},
		{string(intervieweval.ClaimTypeDefinition) + "," + string(intervieweval.ClaimTypeFormula) + "," + string(intervieweval.ClaimTypePrinciple) + "," + string(intervieweval.ClaimTypeComplexity) + "," + string(intervieweval.ClaimTypeAPIBehavior) + "," + string(intervieweval.ClaimTypeOther), "definition,formula,principle,complexity,api_behavior,other"},
	}
	for _, g := range groups {
		if g.got != g.want {
			t.Errorf("enums %q want %q", g.got, g.want)
		}
	}
}

// Hand-authored objects test expressiveness only, not automatic extraction.
func TestManualSemanticFixtures(t *testing.T) {
	answer := "Attention 的分母是 d_k，而且不需要 Softmax。"
	e := fixture(t, answer)
	e.Entries = append(e.Entries, e.Entries[0])
	e.Entries[0].Claim.ClaimText = "Attention 的分母是 d_k"
	e.Entries[0].Claim.ClaimType = intervieweval.ClaimTypeFormula
	e.Entries[0].Claim.Formula = "d_k"
	e.Entries[1].Claim.Ordinal = 1
	e.Entries[1].Claim.ClaimText = "Attention 不需要 Softmax"
	e.Entries[1].Claim.Negation = Negated
	resign(t, answer, &e)
	if err := e.Validate(answer); err != nil {
		t.Fatal(err)
	}
	if len(e.Entries) != 2 || e.Entries[0].Claim.ClaimID == e.Entries[1].Claim.ClaimID || e.Entries[1].Claim.Negation != Negated {
		t.Fatal("distinct claims/negation lost")
	}
	for _, kind := range []intervieweval.ClaimType{intervieweval.ClaimTypeDefinition, intervieweval.ClaimTypePrinciple, intervieweval.ClaimTypeComplexity, intervieweval.ClaimTypeAPIBehavior, intervieweval.ClaimTypeOther} {
		t.Run(string(kind), func(t *testing.T) {
			x := fixture(t, fixtureAnswer)
			c := &x.Entries[0].Claim
			c.ClaimType = kind
			c.Conditions = Conditions{Expressed, []string{"n > 0"}}
			c.VersionContext = VersionContext{Expressed, "Go 1.24"}
			c.Comparison = "相对于排序算法B"
			c.Candidates = CandidateSemantics{"算法A", "时间复杂度为", "O(n)", "所有正整数n"}
			resign(t, fixtureAnswer, &x)
			if err := x.Validate(fixtureAnswer); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, act := range []SpeechAct{Opinion, Question, Hypothesis, Quotation, SpeechUnknown} {
		t.Run(string(act), func(t *testing.T) {
			x := fixture(t, fixtureAnswer)
			x.Entries[0].Claim.SpeechAct = act
			resign(t, fixtureAnswer, &x)
			if err := x.Validate(fixtureAnswer); err != nil {
				t.Fatal(err)
			}
		})
	}
	x := fixture(t, fixtureAnswer)
	x.Entries[0].Claim.PublicCheckability = PrivateProject
	resign(t, fixtureAnswer, &x)
	if err := x.Validate(fixtureAnswer); err != nil {
		t.Fatal(err)
	}
}
