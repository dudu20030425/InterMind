package factverification

import (
	"strings"
	"testing"

	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

func TestLocateAndValidateQuote(t *testing.T) {
	for _, tc := range []struct {
		name, answer, quote string
		occurrence          int
		want                QuoteSpan
		bad                 bool
	}{
		{"ascii", "abcabc", "abc", 2, QuoteSpan{3, 6}, false},
		{"chinese", "支持并发", "支持", 1, QuoteSpan{0, 6}, false},
		{"mixed", "Go支持并发", "支持", 1, QuoteSpan{2, 8}, false},
		{"emoji", "🙂🙂", "🙂", 2, QuoteSpan{4, 8}, false},
		{"overlap", "aaaa", "aa", 3, QuoteSpan{2, 4}, false},
		{"overlap_unicode", "哈哈哈", "哈哈", 2, QuoteSpan{3, 9}, false},
		{"no_normalization", "é", "e\u0301", 1, QuoteSpan{}, true},
		{"case", "Go", "go", 1, QuoteSpan{}, true},
		{"whitespace_preserved", " a ", " a ", 1, QuoteSpan{0, 3}, false},
		{"missing", "abc", "d", 1, QuoteSpan{}, true},
		{"empty", "abc", "", 1, QuoteSpan{}, true},
		{"zero", "abc", "a", 0, QuoteSpan{}, true},
		{"negative", "abc", "a", -1, QuoteSpan{}, true},
		{"too_many", "aaa", "aa", 3, QuoteSpan{}, true},
		{"invalid_answer", string([]byte{0xff}), "a", 1, QuoteSpan{}, true},
		{"invalid_quote", "abc", string([]byte{0xff}), 1, QuoteSpan{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := LocateQuote(tc.answer, tc.quote, tc.occurrence)
			if tc.bad {
				if err == nil || s != (QuoteSpan{}) {
					t.Fatalf("got %v,%v", s, err)
				}
				return
			}
			if err != nil || s != tc.want {
				t.Fatalf("got %v,%v want %v", s, err, tc.want)
			}
			if err = s.Validate(tc.answer, tc.quote); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, s := range []QuoteSpan{{-1, 2}, {0, 99}, {4, 3}, {2, 2}, {3, 8}, {2, 7}, {99, 100}} {
		if err := s.Validate("Go支持并发", "支持"); err == nil {
			t.Errorf("accepted invalid span %v", s)
		}
	}
	if err := (QuoteSpan{2, 8}).Validate("Go反对并发", "支持"); err == nil {
		t.Fatal("changed source accepted")
	}
}
func TestMultiSpanEnvelope(t *testing.T) {
	answer := "Go支持并发"
	for _, tc := range []struct {
		name   string
		spans  []QuoteSpan
		legacy string
		bad    bool
	}{
		{"gap", []QuoteSpan{{0, 2}, {8, 14}}, answer, false},
		{"adjacent", []QuoteSpan{{0, 2}, {2, 8}}, "Go支持", false},
		{"nil", nil, "", true},
		{"empty", []QuoteSpan{}, "", true},
		{"unsorted", []QuoteSpan{{8, 14}, {0, 2}}, answer, true},
		{"duplicate", []QuoteSpan{{0, 2}, {0, 2}}, "Go", true},
		{"overlap", []QuoteSpan{{0, 8}, {2, 14}}, answer, true},
		{"wrong_envelope", []QuoteSpan{{0, 2}, {8, 14}}, "Go并发", true},
		{"cut_rune", []QuoteSpan{{0, 3}}, "Go", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateQuoteSpans(answer, tc.spans, tc.legacy)
			if (err != nil) != tc.bad {
				t.Fatalf("error %v bad=%v", err, tc.bad)
			}
		})
	}
	if err := ValidateQuoteSpans("a b", []QuoteSpan{{1, 2}}, " "); err == nil {
		t.Fatal("blank fragment")
	}
	if err := ValidateQuoteSpans("a", make([]QuoteSpan, MaxSpans+1), "a"); err == nil {
		t.Fatal("span capacity")
	}
}
func TestInvalidDomainObjects(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*ExtractionEnvelope)
	}{
		{"schema", func(e *ExtractionEnvelope) { e.SchemaVersion = "v2" }},
		{"owner", func(e *ExtractionEnvelope) { e.InputRef.Owner.UserID = 0 }},
		{"report", func(e *ExtractionEnvelope) { e.InputRef.Owner.ReportID = 0 }},
		{"session", func(e *ExtractionEnvelope) { e.InputRef.Owner.SessionID = " " }},
		{"attempt", func(e *ExtractionEnvelope) { e.InputRef.AttemptID = "" }},
		{"question", func(e *ExtractionEnvelope) { e.InputRef.QuestionIndex = 0 }},
		{"dialogue", func(e *ExtractionEnvelope) { e.InputRef.DialogueID = 0 }},
		{"answer_hash", func(e *ExtractionEnvelope) { e.InputRef.AnswerHash = strings.Repeat("0", 64) }},
		{"entries_nil", func(e *ExtractionEnvelope) { e.Entries = nil }},
		{"complete_empty", func(e *ExtractionEnvelope) { e.Entries = []ExtractionEntry{} }},
		{"binding", func(e *ExtractionEnvelope) { e.Entries[0].Claim.InputRef.AttemptID = "other" }},
		{"claim_text", func(e *ExtractionEnvelope) { e.Entries[0].Claim.ClaimText = " " }},
		{"invalid_utf8", func(e *ExtractionEnvelope) { e.Entries[0].Claim.Candidates.Subject = string([]byte{0xff}) }},
		{"oversized_text", func(e *ExtractionEnvelope) { e.Entries[0].Claim.Formula = strings.Repeat("a", MaxTextBytes+1) }},
		{"oversized_id", func(e *ExtractionEnvelope) { e.ExtractionVersion = strings.Repeat("v", MaxIdentifierBytes+1) }},
		{"claim_type", func(e *ExtractionEnvelope) { e.Entries[0].Claim.ClaimType = intervieweval.ClaimType("bad") }},
		{"speech", func(e *ExtractionEnvelope) { e.Entries[0].Claim.SpeechAct = "bad" }},
		{"public", func(e *ExtractionEnvelope) { e.Entries[0].Claim.PublicCheckability = "bad" }},
		{"criticality", func(e *ExtractionEnvelope) { e.Entries[0].Claim.Criticality = "bad" }},
		{"negation", func(e *ExtractionEnvelope) { e.Entries[0].Claim.Negation = "bad" }},
		{"conditions_nil", func(e *ExtractionEnvelope) { e.Entries[0].Claim.Conditions.Texts = nil }},
		{"condition_status", func(e *ExtractionEnvelope) { e.Entries[0].Claim.Conditions.Status = "bad" }},
		{"condition_empty", func(e *ExtractionEnvelope) { e.Entries[0].Claim.Conditions.Status = Expressed }},
		{"condition_unexpressed", func(e *ExtractionEnvelope) { e.Entries[0].Claim.Conditions.Texts = []string{"n>0"} }},
		{"condition_blank", func(e *ExtractionEnvelope) { e.Entries[0].Claim.Conditions = Conditions{Expressed, []string{" "}} }},
		{"condition_capacity", func(e *ExtractionEnvelope) {
			e.Entries[0].Claim.Conditions = Conditions{Expressed, make([]string, MaxConditions+1)}
		}},
		{"version_status", func(e *ExtractionEnvelope) { e.Entries[0].Claim.VersionContext.Status = "bad" }},
		{"version_empty", func(e *ExtractionEnvelope) { e.Entries[0].Claim.VersionContext.Status = Expressed }},
		{"version_blank", func(e *ExtractionEnvelope) { e.Entries[0].Claim.VersionContext = VersionContext{Expressed, " "} }},
		{"version_inconsistent", func(e *ExtractionEnvelope) { e.Entries[0].Claim.VersionContext.Text = "Go 1.24" }},
		{"ordinal_negative", func(e *ExtractionEnvelope) { e.Entries[0].Claim.Ordinal = -1 }},
		{"ordinal_limit", func(e *ExtractionEnvelope) { e.Entries[0].Claim.Ordinal = MaxClaims }},
		{"ordinal_order", func(e *ExtractionEnvelope) { e.Entries[0].Claim.Ordinal = 1 }},
		{"duplicate_ordinal", func(e *ExtractionEnvelope) { e.Entries = append(e.Entries, e.Entries[0]) }},
		{"version_missing", func(e *ExtractionEnvelope) { e.ExtractionVersion = "" }},
		{"version_binding", func(e *ExtractionEnvelope) { e.Entries[0].Claim.ExtractionVersion = "other" }},
		{"profile_binding", func(e *ExtractionEnvelope) { e.Entries[0].Claim.ModelDeclaredProfile = "other" }},
		{"forged_id", func(e *ExtractionEnvelope) { e.Entries[0].Claim.ClaimID = "claim_fake" }},
		{"missing_id", func(e *ExtractionEnvelope) { e.Entries[0].Claim.ClaimID = "" }},
		{"coverage_status", func(e *ExtractionEnvelope) { e.Coverage.Status = "failed" }},
		{"coverage_reason", func(e *ExtractionEnvelope) { e.Coverage.Reason = "" }},
		{"false_no_claims", func(e *ExtractionEnvelope) { e.Coverage.Status = NoCheckableClaims }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := fixture(t, fixtureAnswer)
			tc.mutate(&e)
			if err := e.Validate(fixtureAnswer); err == nil {
				t.Fatal("invalid object validated")
			}
			if b, err := CanonicalEncode(fixtureAnswer, e); err == nil || b != nil {
				t.Fatal("invalid object encoded", err)
			}
			if h, err := ContentHash(fixtureAnswer, e); err == nil || h != "" {
				t.Fatal("invalid object hashed", err)
			}
		})
	}
}
func TestPreliminaryCombinations(t *testing.T) {
	for _, verdict := range []PreliminaryVerdict{ProvisionalCorrect, ProvisionalIncorrect, PreliminaryUnknown, "correct", "final_incorrect", ""} {
		for _, severity := range []PreliminarySeverity{SeverityNone, SeverityE1, SeverityE2, SeverityE3, "E4", ""} {
			p := PreliminaryLLM{verdict, severity, "模型理由", ""}
			if verdict == ProvisionalIncorrect {
				p.Correction = "建议修正"
			}
			want := ((verdict == ProvisionalCorrect || verdict == PreliminaryUnknown) && severity == SeverityNone) || (verdict == ProvisionalIncorrect && (severity == SeverityE1 || severity == SeverityE2 || severity == SeverityE3))
			if err := p.Validate(Assertion, PublicTechnical); (err == nil) != want {
				t.Errorf("%s/%s: %v", verdict, severity, err)
			}
		}
	}
	for _, act := range []SpeechAct{Opinion, Question, Hypothesis, Quotation, SpeechUnknown} {
		if err := (PreliminaryLLM{ProvisionalIncorrect, SeverityE2, "reason", "fix"}).Validate(act, PublicTechnical); err == nil {
			t.Errorf("nonassertive %s", act)
		}
	}
	for _, pub := range []PublicCheckability{PrivateProject, PublicNotApplicable, PublicUnknown} {
		for _, v := range []PreliminaryVerdict{ProvisionalCorrect, ProvisionalIncorrect} {
			p := PreliminaryLLM{v, SeverityNone, "reason", ""}
			if v == ProvisionalIncorrect {
				p.Severity = SeverityE1
				p.Correction = "fix"
			}
			if err := p.Validate(Assertion, pub); err == nil {
				t.Errorf("private/uncertain %s/%s", pub, v)
			}
		}
	}
	for _, p := range []PreliminaryLLM{{PreliminaryUnknown, SeverityNone, "", ""}, {PreliminaryUnknown, SeverityNone, "reason", "fix"}, {ProvisionalIncorrect, SeverityE1, "reason", " "}} {
		if err := p.Validate(Assertion, PublicTechnical); err == nil {
			t.Fatal("missing/inconsistent preliminary text")
		}
	}
}
func TestCoverageAndCapacity(t *testing.T) {
	for _, status := range []CoverageStatus{DeclaredIncomplete, NoCheckableClaims} {
		e := fixture(t, fixtureAnswer)
		e.Entries = []ExtractionEntry{}
		e.Coverage.Status = status
		if err := e.Validate(fixtureAnswer); err != nil {
			t.Fatal(status, err)
		}
	}
	e := fixture(t, fixtureAnswer)
	e.Coverage.Status = UncertainCandidates
	if err := e.Validate(fixtureAnswer); err != nil {
		t.Fatal(err)
	}
	e.Entries[0].Preliminary.Verdict = ProvisionalCorrect
	if err := e.Validate(fixtureAnswer); err == nil {
		t.Fatal("false uncertainty")
	}
	for _, n := range []int{-1, MaxClaims + 1} {
		if err := e.Coverage.Validate(n); err == nil {
			t.Fatal("count limit")
		}
	}
	answer := strings.Repeat("a", MaxAnswerBytes)
	e = fixture(t, answer)
	e.Entries[0].Claim.ClaimText = "bounded text"
	resign(t, answer, &e)
	if _, err := CanonicalEncode(answer, e); err != nil {
		t.Fatal("exact answer limit", err)
	}
	for _, bad := range []string{answer + "a", "", " ", string([]byte{0xff})} {
		if _, err := AnswerHash(bad); err == nil {
			t.Fatal("invalid answer")
		}
	}
	e = fixture(t, fixtureAnswer)
	base := e.Entries[0]
	for i := 1; i < MaxClaims; i++ {
		v := base
		v.Claim.Ordinal = i
		e.Entries = append(e.Entries, v)
	}
	resign(t, fixtureAnswer, &e)
	if _, err := CanonicalEncode(fixtureAnswer, e); err != nil {
		t.Fatal("exact claim limit", err)
	}
	e.Entries = append(e.Entries, base)
	if err := e.Validate(fixtureAnswer); err == nil {
		t.Fatal("claim limit")
	}
	e.Entries = e.Entries[:MaxClaims]
	for i := range e.Entries {
		e.Entries[i].Claim.Candidates.Subject = strings.Repeat("<", MaxTextBytes)
	}
	if b, err := CanonicalEncode(fixtureAnswer, e); err == nil || b != nil {
		t.Fatal("escaped encoding capacity")
	}
	if h, err := ContentHash(fixtureAnswer, e); err == nil || h != "" {
		t.Fatal("oversized hash")
	}
}

func TestUncertainAndCollectionBoundaries(t *testing.T) {
	e := fixture(t, fixtureAnswer)
	c := &e.Entries[0].Claim
	c.SpeechAct = SpeechUnknown
	c.PublicCheckability = PublicUnknown
	c.Criticality = CriticalityUnknown
	c.Negation = NegationUnknown
	c.Conditions.Status = ContextUnknown
	e.Coverage.Status = UncertainCandidates
	resign(t, fixtureAnswer, &e)
	if err := e.Validate(fixtureAnswer); err != nil {
		t.Fatal("explicit uncertainty", err)
	}
	c.Conditions = Conditions{Expressed, make([]string, MaxConditions)}
	for i := range c.Conditions.Texts {
		c.Conditions.Texts[i] = "明确条件"
	}
	resign(t, fixtureAnswer, &e)
	if err := e.Validate(fixtureAnswer); err != nil {
		t.Fatal("exact conditions limit", err)
	}
	spans := make([]QuoteSpan, MaxSpans)
	answer := strings.Repeat("a", MaxSpans)
	for i := range spans {
		spans[i] = QuoteSpan{i, i + 1}
	}
	if err := ValidateQuoteSpans(answer, spans, answer); err != nil {
		t.Fatal("exact spans limit", err)
	}
}
