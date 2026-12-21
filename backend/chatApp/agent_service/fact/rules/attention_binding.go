package rules

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

// This exact server premise is used only by a statement explicitly referring
// to the question's Attention conditions. Same-topic text is never sufficient.
const AttentionTrustedPremise = "ATT-SDP: standard; Q=nq×dk; K=nk×dk; V=nk×dv; positive; mask=none"
const MaxAttentionDimension int64 = 1 << 26

type attentionStatement struct {
	role, candidate, scope, dkRaw, mode              string
	candidateStart, scopeEnd, dkStart                int
	dk                                               int64
	digits                                           int
	numeric, parsed, standard, otherVariant, trusted bool
	layout                                           attentionLayout
	partial                                          bool
	partialSuffix, uncovered                         string
}
type attentionLayout struct {
	q, k, v        [2]string
	mask           string
	present, valid bool
}

var layoutPattern = regexp.MustCompile(`^Q:([^;]+);K:([^;]+);V:([^;]+);positive;mask=(none|valid|all_masked|unknown)$`)
var roundingPattern = regexp.MustCompile(`^保留([0-8])位小数为(.+)$`)
var englishRounding = regexp.MustCompile(`^rounded to ([0-8]) decimal places is (.+)$`)
var decimalPattern = regexp.MustCompile(`^[+-]?[0-9]+(?:\.[0-9]+)?$`)

func parseLayout(raw string) attentionLayout {
	l := attentionLayout{present: true}
	m := layoutPattern.FindStringSubmatch(raw)
	if m == nil {
		return l
	}
	shapes := []*[2]string{&l.q, &l.k, &l.v}
	for i, dst := range shapes {
		parts := strings.Split(m[i+1], "×")
		if len(parts) != 2 {
			return l
		}
		for j, part := range parts {
			if !slices.Contains([]string{"nq", "nk", "dk", "dv"}, part) {
				n, err := strconv.ParseInt(part, 10, 64)
				if err != nil || n <= 0 || n > MaxAttentionDimension || strconv.FormatInt(n, 10) != part {
					return l
				}
			}
			dst[j] = part
		}
	}
	// Support precisely the named generic layout or a fully concrete layout.
	generic := l.q == [2]string{"nq", "dk"} && l.k == [2]string{"nk", "dk"} && l.v == [2]string{"nk", "dv"}
	concrete := true
	for _, shape := range shapes {
		for _, x := range shape {
			_, err := strconv.ParseInt(x, 10, 64)
			concrete = concrete && err == nil
		}
	}
	l.mask, l.valid = m[4], (generic || concrete) && l.q[1] == l.k[1] && l.k[0] == l.v[0]
	return l
}

func parseAttention(raw string, topic fv.TrustedTopicContext) attentionStatement {
	p := attentionStatement{candidate: raw, scope: raw, mode: "exact", digits: -1}
	if !text(raw, true) {
		return p
	}
	s := raw
	for _, suffix := range []string{"，因此在所有GPU上速度都更快。", "，且GPU吞吐量为100TFLOPS。"} {
		if strings.HasSuffix(s, suffix) {
			p.partial, p.partialSuffix, p.uncovered = true, suffix, strings.TrimSuffix(strings.TrimPrefix(suffix, "，"), "。")
			s = strings.TrimSuffix(s, suffix) + "。"
			break
		}
	}
	english := false
	for _, prefix := range []string{"For standard scaled dot-product attention", "标准Scaled Dot-Product Attention", "标准缩放点积注意力", "标准Attention", "题目给定的Attention", "Linear Attention", "Attention"} {
		if strings.HasPrefix(s, prefix) {
			p.scope, p.scopeEnd = prefix, len(prefix)
			p.standard = strings.HasPrefix(prefix, "标准") || strings.HasPrefix(prefix, "For standard")
			p.otherVariant, p.trusted = prefix == "Linear Attention", prefix == "题目给定的Attention"
			english = strings.HasPrefix(prefix, "For ")
			s = s[len(prefix):]
			break
		}
	}
	if p.scopeEnd == 0 {
		return p
	}
	if strings.HasPrefix(s, "(") || strings.HasPrefix(s, "（") {
		open, close := "(", ")"
		if strings.HasPrefix(s, "（") {
			open, close = "（", "）"
		}
		end := strings.Index(s, close)
		if end < 0 {
			return p
		}
		p.layout = parseLayout(s[len(open):end])
		s = s[end+len(close):]
	}
	if p.trusted && topic.Prerequisites.Status == fv.Confirmed && slices.Contains(topic.Prerequisites.Texts, AttentionTrustedPremise) {
		p.standard = true
		if !p.layout.present {
			p.layout = parseLayout("Q:nq×dk;K:nk×dk;V:nk×dv;positive;mask=none")
		}
	}
	ending := "。"
	if english {
		ending = "."
	}
	if !strings.HasSuffix(s, ending) {
		return p
	}
	s = strings.TrimSuffix(s, ending)
	// A numeric template remains numeric even at d_k=1; no promotion to a law.
	marker, sep := "中，d_k=", "，"
	if english {
		marker, sep = ", d_k=", ", "
	}
	if strings.HasPrefix(s, marker) {
		p.numeric = true
		rest := strings.TrimPrefix(s, marker)
		dkRaw, tail, ok := strings.Cut(rest, sep)
		if !ok {
			return p
		}
		p.dkRaw = dkRaw
		p.dkStart = strings.Index(raw, marker) + len(marker)
		p.dk, _ = strconv.ParseInt(dkRaw, 10, 64)
		s = tail
	} else if english {
		if !strings.HasPrefix(s, ", ") {
			return p
		}
		s = strings.TrimPrefix(s, ", ")
	}
	type roleTemplate struct{ prefix, role string }
	templates := []roleTemplate{{"的一般缩放分母", "denominator"}, {"的缩放分母", "denominator"}, {"的分母", "denominator"}, {"的一般乘法缩放因子", "scale"}, {"的乘法缩放因子", "scale"}, {"的公式", "formula"}, {"的scores维度", "scores_shape"}, {"的输出维度", "output_shape"}, {"的Softmax方向", "softmax_axis"}}
	if p.numeric {
		templates = []roleTemplate{{"缩放分母", "denominator"}, {"分母", "denominator"}, {"乘法缩放因子", "scale"}}
	}
	if english {
		templates = []roleTemplate{{"the denominator ", "denominator"}, {"the multiplicative scale ", "scale"}}
	}
	for _, t := range templates {
		if !strings.HasPrefix(s, t.prefix) {
			continue
		}
		rest := strings.TrimPrefix(s, t.prefix)
		candidate := ""
		if english {
			if strings.HasPrefix(rest, "is approximately ") {
				p.mode, candidate = "approximate", strings.TrimPrefix(rest, "is approximately ")
			} else if m := englishRounding.FindStringSubmatch(rest); m != nil {
				p.mode, p.digits, candidate = "rounded", int(m[1][0]-'0'), m[2]
			} else if strings.HasPrefix(rest, "is ") {
				candidate = strings.TrimPrefix(rest, "is ")
			}
		} else {
			if strings.HasPrefix(rest, "约为") {
				p.mode, candidate = "approximate", strings.TrimPrefix(rest, "约为")
			} else if m := roundingPattern.FindStringSubmatch(rest); m != nil {
				p.mode, p.digits, candidate = "rounded", int(m[1][0]-'0'), m[2]
			} else if strings.HasPrefix(rest, "为") {
				candidate = strings.TrimPrefix(rest, "为")
			}
		}
		if !text(candidate, true) {
			return p
		}
		p.role, p.candidate, p.parsed = t.role, candidate, true
		// The recognized suffix uniquely determines the exact candidate span.
		baseEnd := len(raw) - len(ending)
		if p.partial {
			baseEnd = len(raw) - len(p.partialSuffix)
		}
		p.candidateStart = baseEnd - len(candidate)
		return p
	}
	return p
}

func attentionBindings(raw string, c fv.AtomicClaim, topic fv.TrustedTopicContext, numeric bool) []InputBinding {
	p := parseAttention(raw, topic)
	start := c.QuoteSpans[0].Start
	quote := func(name, position, val string, offset int) InputBinding {
		return InputBinding{Name: name, ClaimID: c.ClaimID, Value: Value{Kind: Expression, Text: val}, Unit: "dimensionless", Position: position, Source: AnswerQuote, Span: fv.QuoteSpan{Start: start + offset, End: start + offset + len(val)}, SourceRef: "answer", ContextIndex: -1, Raw: val}
	}
	bs := []InputBinding{quote("statement", "whole_statement", raw, 0)}
	if p.parsed {
		bs = append(bs, quote("candidate", p.role, p.candidate, p.candidateStart))
	} else {
		bs = append(bs, quote("candidate", "unparsed", raw, 0))
	}
	scope := quote("scope", "standard_attention_scope", p.scope, 0)
	if p.trusted && p.standard {
		scope.Source, scope.Span, scope.SourceRef, scope.ContextSnapshotID, scope.Raw, scope.Value.Text = TrustedPrerequisite, fv.QuoteSpan{}, topic.SourceRef, topic.SnapshotID, AttentionTrustedPremise, AttentionTrustedPremise
		scope.ContextIndex = slices.Index(topic.Prerequisites.Texts, AttentionTrustedPremise)
	}
	bs = append(bs, scope)
	if numeric {
		v := quote("dk", "qk_feature_dimension", raw, 0)
		if p.parsed && p.numeric {
			v = quote("dk", "qk_feature_dimension", p.dkRaw, p.dkStart)
		}
		v.Value = Value{Kind: Integer, Integer: p.dk}
		bs = append(bs, v)
	}
	return bs
}

// BindAttention proposes source-bound inputs using only this rule's finite
// grammar. CheckApplicability must still authenticate them. No caller value is
// an expected answer; the exact raw statement/candidate remains in each binding.
func BindAttention(answer string, req fv.VerificationRouteRequest, claimID string, ref fv.RuleReference) (BindingRequest, error) {
	if err := req.Validate(answer); err != nil {
		return BindingRequest{}, err
	}
	if ref.RuleVersion != "v1" || ref.RuleID != "ATT-SDP" && ref.RuleID != "ATT-SDP-NUM" {
		return BindingRequest{}, fmt.Errorf("attention binding: unsupported exact version")
	}
	for _, e := range req.Extraction.Entries {
		if e.Claim.ClaimID != claimID {
			continue
		}
		span := e.Claim.QuoteSpans[0]
		raw := answer[span.Start:span.End]
		numeric := ref.RuleID == "ATT-SDP-NUM"
		spec := attentionSpec(numeric)
		return BindingRequest{InputRef: req.Extraction.InputRef, ExtractionContentHash: req.ExtractionContentHash, ClaimID: claimID, Rule: ref, SemanticSignature: spec.SemanticSignature, Form: spec.Form, Bindings: attentionBindings(raw, e.Claim, req.Context.Topic, numeric)}, nil
	}
	return BindingRequest{}, fmt.Errorf("attention binding: foreign claim")
}

func checkAttention(numeric bool, d checkData) checkOutcome {
	out := checkOutcome{Preconditions: []CheckedPrecondition{}, Coverage: emptyCoverage()}
	for _, id := range []string{"source_semantics", "standard_variant", "dimensions", "normalization"} {
		out.Preconditions = append(out.Preconditions, CheckedPrecondition{id, fv.PrerequisitesAmbiguous, "", "not reliably established"})
	}
	missing := func(reason string) checkOutcome { out.Coverage.Missing = []string{reason}; return out }
	if !d.WholeAnswer || len(d.QuoteUnits) != 1 || d.Claim.ClaimText != d.QuoteUnits[0] || d.Claim.Negation != fv.Affirmed {
		return missing("require one complete answer span, faithful ClaimText and affirmative semantics")
	}
	raw := d.QuoteUnits[0]
	p := parseAttention(raw, d.Topic)
	if !p.parsed {
		return missing("unsupported whole-statement grammar")
	}
	expected := attentionBindings(raw, d.Claim, d.Topic, numeric)
	sortBindings := func(bs []InputBinding) {
		slices.SortFunc(bs, func(a, b InputBinding) int { return strings.Compare(a.Name, b.Name) })
	}
	sortBindings(expected)
	if !reflect.DeepEqual(expected, d.Bindings) {
		return missing("parameter role, normalization or source disagrees with parsed original")
	}
	if numeric != p.numeric {
		return missing("symbolic law and numeric instance cannot share a rule")
	}
	if !numeric && (p.role == "denominator" || p.role == "scale") && p.layout.present && p.layout.q[1] != "dk" {
		return missing("a concrete layout scaling claim needs the explicit numeric d_k template")
	}
	out.SemanticsBound = true
	out.Preconditions[0] = CheckedPrecondition{"source_semantics", fv.PrerequisitesSatisfied, "answer", "whole original and exact role bindings checked; Formula ignored"}
	if p.otherVariant {
		out.Preconditions[1] = CheckedPrecondition{"standard_variant", fv.PrerequisitesNotSatisfied, "answer", "explicit different Attention family"}
		return missing("not standard scaled dot-product attention")
	}
	if !p.standard {
		return missing("standard variant not established by associated evidence")
	}
	if d.Topic.Variant.Status == fv.Confirmed && !slices.Contains([]string{"标准Attention", "标准Scaled Dot-Product Attention", "standard scaled dot-product attention"}, d.Topic.Variant.Text) {
		return missing("trusted variant conflicts or is not recognized")
	}
	ref := "answer"
	if p.trusted {
		ref = d.Topic.SourceRef
	}
	out.Preconditions[1] = CheckedPrecondition{"standard_variant", fv.PrerequisitesSatisfied, ref, "explicit standard scope or exact associated question premise"}
	if numeric && (p.dk <= 0 || p.dk > MaxAttentionDimension || strconv.FormatInt(p.dk, 10) != p.dkRaw) {
		out.Preconditions[2] = CheckedPrecondition{"dimensions", fv.PrerequisitesNotSatisfied, "answer", "d_k must be a canonical integer in 1..2^26"}
		return missing("invalid Q/K feature dimension")
	}
	if numeric && p.candidate != "d_k" && (len(p.candidate) > 64 || !decimalPattern.MatchString(p.candidate)) {
		return missing("unsupported finite decimal numeric claim")
	}
	needsLayout := p.role != "denominator" && p.role != "scale"
	if needsLayout && !p.layout.present {
		return missing("explicit Q/K/V row layout and mask contract required")
	}
	if p.layout.present && !p.layout.valid {
		out.Preconditions[2] = CheckedPrecondition{"dimensions", fv.PrerequisitesNotSatisfied, ref, "unsupported or incompatible positive Q/K/V dimensions"}
		return missing("invalid layout prerequisites")
	}
	if numeric && p.layout.present && p.layout.q[1] != "dk" && p.layout.q[1] != p.dkRaw {
		return missing("numeric d_k contradicts the explicit Q/K layout")
	}
	out.Preconditions[2] = CheckedPrecondition{"dimensions", fv.PrerequisitesSatisfied, "attention-definition", "positive symbolic dimensions in standard definition; explicit dimensions checked when supplied"}
	if numeric {
		out.Preconditions[2].SourceRef, out.Preconditions[2].Reason = "answer", "bounded positive integer d_k bound to this numeric statement"
	}
	if p.layout.present && p.layout.mask == "all_masked" {
		out.Preconditions[3] = CheckedPrecondition{"normalization", fv.PrerequisitesNotSatisfied, ref, "all keys masked; standard normalization undefined"}
		return missing("at least one visible key per query required")
	}
	if p.layout.present && p.layout.mask == "unknown" {
		return missing("mask behavior unspecified")
	}
	if p.role == "formula" && p.layout.mask == "valid" {
		return missing("masked full-formula notation is outside this rule; mask application cannot be omitted")
	}
	out.Preconditions[3] = CheckedPrecondition{"normalization", fv.PrerequisitesSatisfied, "attention-definition", "scaling law domain, or explicit none/valid mask guarantees visible keys"}
	if ok, reason := attentionCapability(p); !ok {
		if p.partial {
			out.Coverage.Uncovered = []string{p.uncovered}
		}
		return missing(reason)
	}
	out.Coverage = CoverageDescription{fv.CoverageFull, []string{p.role + ": " + p.candidate}, []string{}, []string{}}
	if p.partial {
		out.Coverage.Coverage, out.Coverage.Uncovered = fv.CoveragePartial, []string{p.uncovered}
	}
	return out
}
