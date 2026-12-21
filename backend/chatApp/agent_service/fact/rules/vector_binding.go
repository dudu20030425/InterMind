package rules

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

type vectorStatement struct {
	valid                                bool
	a, b, candidate                      string
	aStart, bStart, cStart, contextIndex int
}

var vectorSentences = []*regexp.Regexp{
	regexp.MustCompile(`^向量a[ \t]*=[ \t]*(\[[^\[\]]*\])，向量b[ \t]*=[ \t]*(\[[^\[\]]*\])，(?:两者的)?余弦相似度为([^。]+)。$`),
	regexp.MustCompile(`^cosine\(a=(\[[^\[\]]*\]),b=(\[[^\[\]]*\])\)=([^。]+)。?$`),
	regexp.MustCompile(`^For a=(\[[^\[\]]*\]) and b=(\[[^\[\]]*\]), cosine similarity is (.+)\.$`),
}
var vectorPremise = regexp.MustCompile(`^VEC-COS question=([0-9]+); dialogue=([0-9]+); a=(\[[^\[\]]*\]); b=(\[[^\[\]]*\]); metric=cosine_similarity$`)

func vectorTrustedInputs(topic fv.TrustedTopicContext, ref fv.InputRef) (vectorStatement, bool) {
	p := vectorStatement{contextIndex: -1}
	if topic.Topic.Status != fv.Confirmed || topic.Topic.Text != "余弦相似度" || topic.Prerequisites.Status != fv.Confirmed {
		return p, true
	}
	prefix := fmt.Sprintf("VEC-COS question=%d; dialogue=%d;", ref.QuestionIndex, ref.DialogueID)
	for i, premise := range topic.Prerequisites.Texts {
		if !strings.HasPrefix(premise, prefix) {
			continue
		}
		m := vectorPremise.FindStringSubmatch(premise)
		if m == nil || p.contextIndex >= 0 {
			return vectorStatement{contextIndex: -1}, false
		}
		p.a, p.b, p.contextIndex, p.valid = m[3], m[4], i, true
	}
	return p, true
}

func parseVectorStatement(raw string, topic fv.TrustedTopicContext, ref fv.InputRef) vectorStatement {
	p := vectorStatement{contextIndex: -1}
	if !text(raw, true) {
		return p
	}
	if topic.Variant.Status == fv.Confirmed && topic.Variant.Text != "cosine_similarity" {
		return p
	}
	trusted, consistent := vectorTrustedInputs(topic, ref)
	if !consistent {
		return p
	}
	for _, pattern := range vectorSentences {
		m := pattern.FindStringSubmatchIndex(raw)
		if m == nil {
			continue
		}
		p.a, p.b, p.candidate = raw[m[2]:m[3]], raw[m[4]:m[5]], raw[m[6]:m[7]]
		// Explicit answer vectors cannot silently substitute for this question's
		// associated pair. Literal agreement is deliberately conservative.
		if trusted.valid && (p.a != trusted.a || p.b != trusted.b) {
			return vectorStatement{contextIndex: -1}
		}
		p.aStart, p.bStart, p.cStart, p.valid = m[2], m[4], m[6], true
		return p
	}
	// A bare numeric answer is meaningful only for this exact current question
	// AND dialogue, with one uniquely associated trusted cosine premise.
	if !trusted.valid {
		return p
	}
	s := raw
	start := 0
	for _, prefix := range []string{"题目给定的两个向量的余弦相似度为", "这两个向量的余弦相似度为"} {
		if strings.HasPrefix(s, prefix) {
			s = s[len(prefix):]
			start = len(prefix)
			break
		}
	}
	s = strings.TrimSuffix(s, "。")
	if _, ok := vectorNumber(s); !ok {
		return p
	}
	p.a, p.b, p.contextIndex = trusted.a, trusted.b, trusted.contextIndex
	p.candidate, p.cStart, p.valid = s, start, true
	return p
}

func vectorBindings(raw string, c fv.AtomicClaim, topic fv.TrustedTopicContext) []InputBinding {
	if !text(raw, true) {
		return []InputBinding{}
	}
	p := parseVectorStatement(raw, topic, c.InputRef)
	quote := func(name, position, value string, start int) InputBinding {
		return InputBinding{Name: name, ClaimID: c.ClaimID, Value: Value{Kind: Expression, Text: value}, Unit: "dimensionless", Position: position, Source: AnswerQuote,
			Span: fv.QuoteSpan{Start: c.QuoteSpans[0].Start + start, End: c.QuoteSpans[0].Start + start + len(value)}, SourceRef: "answer", ContextIndex: -1, Raw: value}
	}
	bs := []InputBinding{quote("statement", "whole_statement", raw, 0)}
	if !p.valid {
		return append(bs, quote("a", "unparsed", raw, 0), quote("b", "unparsed", raw, 0), quote("candidate", "unparsed", raw, 0))
	}
	for _, item := range []struct {
		name, value string
		start       int
	}{{"a", p.a, p.aStart}, {"b", p.b, p.bStart}} {
		v := quote(item.name, "vector_"+item.name, item.value, item.start)
		if p.contextIndex >= 0 {
			v.Source, v.Span, v.Raw = TrustedPrerequisite, fv.QuoteSpan{}, topic.Prerequisites.Texts[p.contextIndex]
			v.SourceRef, v.ContextSnapshotID, v.ContextIndex = topic.SourceRef, topic.SnapshotID, p.contextIndex
		}
		bs = append(bs, v)
	}
	return append(bs, quote("candidate", "cosine_candidate", p.candidate, p.cStart))
}

func BindVector(answer string, req fv.VerificationRouteRequest, claimID string, ref fv.RuleReference) (BindingRequest, error) {
	if err := req.Validate(answer); err != nil {
		return BindingRequest{}, err
	}
	if ref != (fv.RuleReference{RuleID: "VEC-COS", RuleVersion: "v1"}) {
		return BindingRequest{}, fmt.Errorf("vector binding: unsupported exact version")
	}
	for _, entry := range req.Extraction.Entries {
		c := entry.Claim
		if c.ClaimID != claimID {
			continue
		}
		span := c.QuoteSpans[0]
		s := vectorSpec()
		return BindingRequest{InputRef: req.Extraction.InputRef, ExtractionContentHash: req.ExtractionContentHash, ClaimID: claimID, Rule: ref, SemanticSignature: s.SemanticSignature, Form: s.Form, Bindings: vectorBindings(answer[span.Start:span.End], c, req.Context.Topic)}, nil
	}
	return BindingRequest{}, fmt.Errorf("vector binding: foreign claim")
}

func checkVector(d checkData) checkOutcome {
	out := checkOutcome{Preconditions: []CheckedPrecondition{}, Coverage: emptyCoverage()}
	for _, p := range vectorSpec().Preconditions {
		out.Preconditions = append(out.Preconditions, CheckedPrecondition{p.ID, fv.PrerequisitesAmbiguous, "", "not established"})
	}
	missing := func(reason string) checkOutcome { out.Coverage.Missing = []string{reason}; return out }
	if !d.WholeAnswer || len(d.QuoteUnits) != 1 || d.Claim.ClaimText != d.QuoteUnits[0] || d.Claim.Negation != fv.Affirmed {
		return missing("faithful affirmative whole-answer semantics required")
	}
	raw := d.QuoteUnits[0]
	expected := vectorBindings(raw, d.Claim, d.Topic)
	slices.SortFunc(expected, func(a, b InputBinding) int { return strings.Compare(a.Name, b.Name) })
	if !reflect.DeepEqual(expected, d.Bindings) {
		return missing("vector roles, candidate or sources disagree with original")
	}
	p, _, ok := vectorCapability(raw, d.Topic, d.Claim.InputRef)
	if !ok {
		return missing("unsupported metric/grammar, missing associated vectors, invalid domain or bounded mathematical capability")
	}
	out.SemanticsBound = true
	for i := range out.Preconditions {
		out.Preconditions[i].Status = fv.PrerequisitesSatisfied
		out.Preconditions[i].SourceRef = "answer"
		out.Preconditions[i].Reason = "source and roles authenticated; shared exact mathematical capability established"
	}
	if p.contextIndex >= 0 {
		out.Preconditions[1].SourceRef = d.Topic.SourceRef
	}
	out.Coverage = CoverageDescription{fv.CoverageFull, []string{"cosine_similarity: " + p.candidate}, []string{}, []string{}}
	return out
}
