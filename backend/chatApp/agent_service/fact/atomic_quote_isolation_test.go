package fact

import (
	"strings"
	"testing"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

func quoteIsolationInput(answer string) intervieweval.AssessmentInput {
	return intervieweval.AssessmentInput{
		QuestionIndex: 9,
		Question:      "说明项目中的实际行为",
		Answer:        answer,
		Domain:        "AI",
		Difficulty:    "medium",
	}
}

func quoteIsolationClaim(text string, quotes ...DraftQuote) DraftClaimV2 {
	return DraftClaimV2{
		Quotes: quotes, Claim: text, ClaimType: "principle",
		Negation: "affirmed", ConditionStatus: "not_expressed", ConditionTexts: []string{},
		VersionStatus: "not_expressed", SpeechAct: "assertion",
		VerificationScope: "private", EvidenceDomains: []string{"private_project"},
		ImportanceHint: "core", PreliminaryVerdict: "unknown",
		PreliminarySeverity: "none", Reason: "等待源码核验", Correction: "",
	}
}

func TestConvertAtomicDraftV2DeduplicatesExactQuotes(t *testing.T) {
	in := quoteIsolationInput("abcdefgh")
	draft := DraftAssessmentV2{
		CoverageStatus: "declared_complete", CoverageReason: "重复引用",
		Claims: []DraftClaimV2{
			quoteIsolationClaim("bc 是原始回答的一部分",
				DraftQuote{Quote: "bc", Occurrence: "1"},
				DraftQuote{Quote: "bc", Occurrence: "1"}),
		},
	}
	got, rejected, err := convertAtomicDraftV2Partial(in, atomicTestRef(t, in.Answer), draft)
	if err != nil || rejected != 0 || len(got.Extraction.Entries) != 1 {
		t.Fatalf("duplicate quote was not normalized: got=%+v rejected=%d err=%v", got, rejected, err)
	}
	claim := got.Extraction.Entries[0].Claim
	if len(claim.QuoteSpans) != 1 || claim.QuoteSpans[0] != (fv.QuoteSpan{Start: 1, End: 3}) ||
		claim.LegacyQuote != "bc" {
		t.Fatalf("duplicate span mismatch: spans=%+v legacy=%q", claim.QuoteSpans, claim.LegacyQuote)
	}
	if len(got.Requirements.Requirements) != 1 {
		t.Fatalf("requirements not aligned after duplicate removal: %+v", got.Requirements)
	}
}

func TestConvertAtomicDraftV2MergesContainedAndOverlappingQuotes(t *testing.T) {
	in := quoteIsolationInput("abcdefgh")
	draft := DraftAssessmentV2{
		CoverageStatus: "declared_complete", CoverageReason: "重叠引用",
		Claims: []DraftClaimV2{
			quoteIsolationClaim("abcdef 来自原始回答",
				DraftQuote{Quote: "ef", Occurrence: "1"},
				DraftQuote{Quote: "abcd", Occurrence: "1"},
				DraftQuote{Quote: "cdef", Occurrence: "1"},
				DraftQuote{Quote: "bc", Occurrence: "1"}),
		},
	}
	got, rejected, err := convertAtomicDraftV2Partial(in, atomicTestRef(t, in.Answer), draft)
	if err != nil || rejected != 0 || len(got.Extraction.Entries) != 1 {
		t.Fatalf("overlapping quotes were not normalized: got=%+v rejected=%d err=%v", got, rejected, err)
	}
	claim := got.Extraction.Entries[0].Claim
	if len(claim.QuoteSpans) != 1 || claim.QuoteSpans[0] != (fv.QuoteSpan{Start: 0, End: 6}) ||
		claim.LegacyQuote != "abcdef" {
		t.Fatalf("merged span does not match original answer slice: spans=%+v legacy=%q", claim.QuoteSpans, claim.LegacyQuote)
	}
	if err := claim.QuoteSpans[0].Validate(in.Answer, claim.LegacyQuote); err != nil {
		t.Fatalf("merged quote is not exact original text: %v", err)
	}
}

func TestConvertAtomicDraftV2KeepsAdjacentAndDistinctOccurrenceQuotes(t *testing.T) {
	in := quoteIsolationInput("GoGo")
	draft := DraftAssessmentV2{
		CoverageStatus: "declared_complete", CoverageReason: "不同位置的相邻引用",
		Claims: []DraftClaimV2{
			quoteIsolationClaim("两次出现 Go",
				DraftQuote{Quote: "Go", Occurrence: "1"},
				DraftQuote{Quote: "Go", Occurrence: "2"}),
		},
	}
	got, rejected, err := convertAtomicDraftV2Partial(in, atomicTestRef(t, in.Answer), draft)
	if err != nil || rejected != 0 || len(got.Extraction.Entries) != 1 {
		t.Fatalf("distinct occurrences were not retained: got=%+v rejected=%d err=%v", got, rejected, err)
	}
	spans := got.Extraction.Entries[0].Claim.QuoteSpans
	if len(spans) != 2 || spans[0] != (fv.QuoteSpan{Start: 0, End: 2}) ||
		spans[1] != (fv.QuoteSpan{Start: 2, End: 4}) ||
		got.Extraction.Entries[0].Claim.LegacyQuote != "GoGo" {
		t.Fatalf("adjacent/distinct spans changed unexpectedly: %+v", spans)
	}
}

func TestConvertAtomicDraftV2IsolatesForgedQuoteClaim(t *testing.T) {
	in := quoteIsolationInput("abcdefghij")
	draft := DraftAssessmentV2{
		CoverageStatus: "declared_complete", CoverageReason: "一个合法和一个伪造引用",
		Claims: []DraftClaimV2{
			quoteIsolationClaim("abcd 有效",
				DraftQuote{Quote: "abcd", Occurrence: "1"}),
			quoteIsolationClaim("包含伪造引用的 Claim",
				DraftQuote{Quote: "efgh", Occurrence: "1"},
				DraftQuote{Quote: "not-in-answer", Occurrence: "1"}),
		},
	}
	got, rejected, err := convertAtomicDraftV2Partial(in, atomicTestRef(t, in.Answer), draft)
	if err != nil || rejected != 1 || len(got.Extraction.Entries) != 1 || len(got.Requirements.Requirements) != 1 {
		t.Fatalf("forged quote claim was not isolated: entries=%d reqs=%d rejected=%d err=%v",
			len(got.Extraction.Entries), len(got.Requirements.Requirements), rejected, err)
	}
	claim := got.Extraction.Entries[0].Claim
	if claim.ClaimText != "abcd 有效" || claim.LegacyQuote != "abcd" ||
		got.Extraction.Coverage.Status != fv.DeclaredIncomplete {
		t.Fatalf("valid sibling claim changed after isolation: claim=%+v coverage=%+v", claim, got.Extraction.Coverage)
	}
}

func TestConvertAtomicDraftV2RejectsWholeBatchForClaimShapeError(t *testing.T) {
	in := quoteIsolationInput("abcdefghij")
	badShape := quoteIsolationClaim("结构错误的 Claim",
		DraftQuote{Quote: "not-in-answer", Occurrence: "1"})
	badShape.ClaimType = "invalid"
	draft := DraftAssessmentV2{
		CoverageStatus: "declared_complete", CoverageReason: "整体结构异常",
		Claims: []DraftClaimV2{
			badShape,
			quoteIsolationClaim("abcd 有效",
				DraftQuote{Quote: "abcd", Occurrence: "1"}),
		},
	}
	got, _, err := convertAtomicDraftV2Partial(in, atomicTestRef(t, in.Answer), draft)
	if err == nil || len(got.Extraction.Entries) != 0 || len(got.Requirements.Requirements) != 0 {
		t.Fatalf("malformed Claim shape was isolated instead of rejecting batch: got=%+v err=%v", got, err)
	}
	if !strings.Contains(err.Error(), "atomic v2 claims[0] structure") {
		t.Fatalf("unexpected structure error: %v", err)
	}
}

func TestConvertAtomicDraftV2AllForgedQuotesReturnQuoteError(t *testing.T) {
	in := quoteIsolationInput("abcdefghij")
	draft := DraftAssessmentV2{
		CoverageStatus: "declared_complete", CoverageReason: "所有 Claim 的引用均伪造",
		Claims: []DraftClaimV2{
			quoteIsolationClaim("伪造 Claim",
				DraftQuote{Quote: "not-in-answer", Occurrence: "1"}),
		},
	}
	got, rejected, err := convertAtomicDraftV2Partial(in, atomicTestRef(t, in.Answer), draft)
	if err == nil || rejected != 1 || len(got.Extraction.Entries) != 0 ||
		!strings.Contains(err.Error(), "no quote-valid claims remain") {
		t.Fatalf("all-forged quote result mismatch: rejected=%d got=%+v err=%v", rejected, got, err)
	}
}
