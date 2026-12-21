package rules

import (
	"fmt"
	"math/big"
	"reflect"
	"regexp"
	"slices"
	"strings"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

type loraStatement struct {
	valid, numeric, general, swapped, square, trainOnlyAB bool
	role, candidate, model, partial, delta                string
	modelStart, candidateStart, contextIndex              int
	dims                                                  [3]*big.Int
	alpha                                                 *big.Int
}

var loraTrustedLayer = regexp.MustCompile(`^题目给定的LoRA层([A-Za-z][A-Za-z0-9_]{0,15})的`)

// Inline definitions specify one layer, positive integer dimensions and which
// named matrix plays each role. Extra training premises are accepted exclusively
// from one exact associated server premise, not from model metadata or answers.
func parseLoRAModel(p *loraStatement, s string, trusted bool) bool {
	parts := strings.Split(s, ";")
	if len(parts) < 2 || len(parts) > 9 {
		return false
	}
	start := 0
	if parts[0] == "positive-integers" {
		start = 1
	} else {
		if len(parts) < 4 {
			return false
		}
		for i, name := range []string{"d_in=", "d_out=", "r="} {
			if !strings.HasPrefix(parts[i], name) {
				return false
			}
			n, ok := loraInteger(strings.TrimPrefix(parts[i], name), MaxLoRADimensionDigits, true)
			if !ok {
				return false
			}
			p.dims[i] = n
		}
		p.numeric = true
		start = 3
	}
	if parts[start] != "layout=BA" && parts[start] != "layout=AB" {
		return false
	}
	p.swapped = parts[start] == "layout=AB"
	seen := map[string]bool{}
	for _, part := range parts[start+1:] {
		key := strings.SplitN(part, "=", 2)[0]
		if seen[key] {
			return false
		}
		seen[key] = true
		switch {
		case part == "square=true" && trusted:
			if p.numeric && p.dims[0].Cmp(p.dims[1]) != 0 {
				return false
			}
			p.square = true
		case part == "train=frozen+all_AB+no_extras" && trusted:
			p.trainOnlyAB = true
		case trusted && (part == "train=frozen+all_AB+bias" || part == "train=frozen+all_AB+other" || part == "train=base_and_AB" || part == "train=partial_AB"):
			// Matrix element counts remain available, but this premise cannot
			// justify equating them with all trainable parameters of the layer.
		case part == "delta=scaled":
			p.delta = "scaled"
		case part == "delta=unscaled":
			p.delta = "unscaled"
		case strings.HasPrefix(part, "alpha=") && p.numeric:
			s := strings.TrimPrefix(part, "alpha=")
			negative := strings.HasPrefix(s, "-")
			if negative {
				s = s[1:]
			}
			n, ok := loraInteger(s, MaxLoRADimensionDigits, false)
			if !ok {
				return false
			}
			if negative {
				n.Neg(n)
			}
			p.alpha = n
		default:
			return false
		}
	}
	return true
}

func parseLoRA(raw string, topic fv.TrustedTopicContext) loraStatement {
	p := loraStatement{model: raw, candidate: raw, contextIndex: -1}
	if !text(raw, true) {
		return p
	}
	s := raw
	for _, suffix := range []string{"，且GPU吞吐量为100TFLOPS。", "，且一定能提高所有GPU的训练速度。"} {
		if strings.HasSuffix(s, suffix) {
			p.partial = strings.TrimSuffix(strings.TrimPrefix(suffix, "，"), "。")
			s = strings.TrimSuffix(s, suffix) + "。"
			break
		}
	}
	if !strings.HasSuffix(s, "。") {
		return p
	}
	s = strings.TrimSuffix(s, "。")
	if strings.HasPrefix(s, "标准LoRA单层(") {
		start := len("标准LoRA单层(")
		end := strings.Index(s, ")的")
		if end < start {
			return p
		}
		p.model, p.modelStart = s[start:end], start
		if !parseLoRAModel(&p, p.model, false) {
			return p
		}
		s = s[end+len(")的"):]
	} else if m := loraTrustedLayer.FindStringSubmatch(s); m != nil {
		if topic.Topic.Status != fv.Confirmed || topic.Topic.Text != "LoRA" || topic.Prerequisites.Status != fv.Confirmed {
			return p
		}
		prefix := "LORA layer=" + m[1] + "; standard; "
		for i, premise := range topic.Prerequisites.Texts {
			if strings.HasPrefix(premise, prefix) {
				if p.contextIndex >= 0 {
					return loraStatement{contextIndex: -1}
				} // conflicting/duplicate association
				p.model, p.contextIndex = premise, i
			}
		}
		if p.contextIndex < 0 || !parseLoRAModel(&p, strings.TrimPrefix(p.model, prefix), true) {
			return p
		}
		s = s[len(m[0]):]
	} else {
		return p
	}
	if topic.Variant.Status == fv.Confirmed && topic.Variant.Text != "标准LoRA" {
		return p
	}
	// All remaining bytes belong to one positive assertion. Prefixes such as
	// quotations, negations, hypotheses and corrections cannot match this grammar.
	for _, sep := range []string{"一般为", "为"} {
		if i := strings.Index(s, sep); i > 0 {
			p.role, p.candidate, p.general = s[:i], s[i+len(sep):], sep == "一般为"
			// Derive the span by the exact parsed prefix, never by first numeric occurrence.
			p.candidateStart = strings.Index(raw, s) + i + len(sep)
			p.valid = len(p.candidate) > 0 && len(p.candidate) <= MaxLoRAExpressionBytes
			return p
		}
	}
	return p
}

func loraBindings(raw string, claim fv.AtomicClaim, topic fv.TrustedTopicContext) []InputBinding {
	p := parseLoRA(raw, topic)
	quote := func(name, position, s string, start int) InputBinding {
		return InputBinding{Name: name, ClaimID: claim.ClaimID, Value: Value{Kind: Expression, Text: s}, Unit: "dimensionless", Position: position, Source: AnswerQuote,
			Span: fv.QuoteSpan{Start: claim.QuoteSpans[0].Start + start, End: claim.QuoteSpans[0].Start + start + len(s)}, SourceRef: "answer", ContextIndex: -1, Raw: s}
	}
	bs := []InputBinding{quote("statement", "whole_statement", raw, 0)}
	if !p.valid {
		return append(bs, quote("candidate", "unparsed", raw, 0), quote("model", "unparsed", raw, 0))
	}
	bs = append(bs, quote("candidate", "candidate_expression", p.candidate, p.candidateStart))
	model := quote("model", "single_layer_definition", p.model, p.modelStart)
	if p.contextIndex >= 0 {
		model.Source, model.Span, model.SourceRef = TrustedPrerequisite, fv.QuoteSpan{}, topic.SourceRef
		model.ContextSnapshotID, model.ContextIndex = topic.SnapshotID, p.contextIndex
	}
	return append(bs, model)
}

// Proposed bindings carry literal source bytes, not LLM Formula/Candidates.
// CheckApplicability re-derives and compares all fields before trusting them.
func BindLoRA(answer string, req fv.VerificationRouteRequest, claimID string, ref fv.RuleReference) (BindingRequest, error) {
	if err := req.Validate(answer); err != nil {
		return BindingRequest{}, err
	}
	if ref.RuleVersion != "v1" || ref.RuleID != "LORA-SYM" && ref.RuleID != "LORA-NUM" {
		return BindingRequest{}, fmt.Errorf("lora binding: unsupported exact version")
	}
	for _, entry := range req.Extraction.Entries {
		c := entry.Claim
		if c.ClaimID != claimID {
			continue
		}
		span := c.QuoteSpans[0]
		raw := answer[span.Start:span.End]
		spec := loraSpec(ref.RuleID == "LORA-NUM")
		return BindingRequest{InputRef: req.Extraction.InputRef, ExtractionContentHash: req.ExtractionContentHash, ClaimID: claimID, Rule: ref, SemanticSignature: spec.SemanticSignature, Form: spec.Form, Bindings: loraBindings(raw, c, req.Context.Topic)}, nil
	}
	return BindingRequest{}, fmt.Errorf("lora binding: foreign claim")
}

func checkLoRA(numeric bool, d checkData) checkOutcome {
	out := checkOutcome{Coverage: emptyCoverage(), Preconditions: []CheckedPrecondition{}}
	for _, p := range loraSpec(numeric).Preconditions {
		out.Preconditions = append(out.Preconditions, CheckedPrecondition{p.ID, fv.PrerequisitesAmbiguous, "", "not established"})
	}
	missing := func(reason string) checkOutcome { out.Coverage.Missing = []string{reason}; return out }
	if !d.WholeAnswer || len(d.QuoteUnits) != 1 || d.Claim.ClaimText != d.QuoteUnits[0] || d.Claim.Negation != fv.Affirmed {
		return missing("require faithful whole answer and affirmative source semantics")
	}
	raw := d.QuoteUnits[0]
	expected := loraBindings(raw, d.Claim, d.Topic)
	slices.SortFunc(expected, func(a, b InputBinding) int { return strings.Compare(a.Name, b.Name) })
	if !reflect.DeepEqual(expected, d.Bindings) {
		return missing("binding role or source disagrees with original")
	}
	p, v, ok := loraCapability(raw, d.Topic, numeric)
	if !ok || v.relation != Supports && v.relation != Refutes {
		return missing("unsupported semantics, premises, expression or mathematical capability")
	}
	out.SemanticsBound = true
	ref := "answer"
	if p.contextIndex >= 0 {
		ref = d.Topic.SourceRef
	}
	for i := range out.Preconditions {
		out.Preconditions[i].Status = fv.PrerequisitesSatisfied
		out.Preconditions[i].SourceRef = ref
		out.Preconditions[i].Reason = "exact source, associated layer, and shared decisive capability checked"
	}
	out.Coverage = CoverageDescription{fv.CoverageFull, []string{p.role + ": " + p.candidate}, []string{}, []string{}}
	if p.partial != "" {
		out.Coverage.Coverage = fv.CoveragePartial
		out.Coverage.Uncovered = []string{p.partial}
	}
	return out
}
