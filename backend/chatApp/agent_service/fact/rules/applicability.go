package rules

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"sort"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

type checkData struct {
	Claim       fv.AtomicClaim
	QuoteUnits  []string
	Bindings    []InputBinding
	Topic       fv.TrustedTopicContext
	WholeAnswer bool // A trusted source-boundary observation, never model metadata.
}
type checkOutcome struct {
	SemanticsBound bool
	Preconditions  []CheckedPrecondition
	Coverage       CoverageDescription
}
type checkRecord struct {
	Input         RuleInput
	Applicability fv.RuleApplicability
	ReasonCode    string
}
type checkSeal struct {
	registry *Registry
	record   checkRecord
}
type ApplicabilityResult struct {
	Input         RuleInput
	Applicability fv.RuleApplicability
	ReasonCode    string
	seal          *checkSeal // Runtime authority, not a signature or cross-process codec.
}

func emptyCoverage() CoverageDescription {
	return CoverageDescription{Coverage: fv.CoverageNone, Covered: []string{}, Uncovered: []string{}, Missing: []string{}}
}
func unchecked(s RuleSpec, reason string) []CheckedPrecondition {
	out := []CheckedPrecondition{}
	for _, p := range s.Preconditions {
		out = append(out, CheckedPrecondition{p.ID, fv.PrerequisitesNotChecked, "", reason})
	}
	return out
}

func (r *Registry) CheckApplicability(ctx context.Context, answer string, req fv.VerificationRouteRequest, b BindingRequest) (ApplicabilityResult, error) {
	if ctx == nil || r == nil || r.snapshotID == "" {
		return ApplicabilityResult{}, fmt.Errorf("rule check: missing context/registry")
	}
	if err := ctx.Err(); err != nil {
		return ApplicabilityResult{}, err
	}
	if err := req.Validate(answer); err != nil {
		return ApplicabilityResult{}, err
	}
	if err := b.Rule.Validate(); err != nil {
		return ApplicabilityResult{}, err
	}
	if b.InputRef != req.Extraction.InputRef || b.ExtractionContentHash != req.ExtractionContentHash || !token(b.SemanticSignature) || (b.Form != "symbolic" && b.Form != "numeric") {
		return ApplicabilityResult{}, fmt.Errorf("rule check: source/signature mismatch")
	}
	var claim fv.AtomicClaim
	found := false
	for _, e := range req.Extraction.Entries {
		if e.Claim.ClaimID == b.ClaimID {
			claim = e.Claim
			found = true
			break
		}
	}
	if !found {
		return ApplicabilityResult{}, fmt.Errorf("rule check: foreign claim")
	}
	if err := validateBindings(answer, claim, req.Context.Topic, b.Bindings); err != nil {
		return ApplicabilityResult{}, err
	}
	bindings := cloneBindings(b.Bindings)
	sort.Slice(bindings, func(i, j int) bool { return bindings[i].Name < bindings[j].Name })
	spec, known := r.Lookup(b.Rule)
	in := RuleInput{InputRef: b.InputRef, ExtractionContentHash: b.ExtractionContentHash, ClaimID: b.ClaimID, Rule: b.Rule, PolicyVersion: RulePolicyV1, CatalogSnapshotID: r.snapshotID,
		SemanticSignature: b.SemanticSignature, Form: b.Form, TrustedContext: cloneTopic(req.Context.Topic), Bindings: bindings, CheckedPreconditions: unchecked(spec, "not_checked"), Coverage: emptyCoverage(), TestOnly: r.testOnly}
	a := fv.RuleApplicability{Rule: b.Rule, ClaimID: b.ClaimID, Status: fv.RuleNotApplicable, Prerequisites: fv.PrerequisitesNotSatisfied, Coverage: fv.CoverageNone, CheckError: fv.RuleCheckOK}
	reason := "unknown_rule"
	if claim.SpeechAct != fv.Assertion || claim.PublicCheckability != fv.PublicTechnical {
		reason = "scope_excluded"
	} else if known {
		reason = "signature_mismatch"
		if b.SemanticSignature == spec.SemanticSignature && b.Form == spec.Form {
			a.Status, a.Prerequisites, reason = fv.RuleAmbiguous, fv.PrerequisitesAmbiguous, "binding_ambiguous"
			if schemaMatches(spec, bindings) {
				c := claim
				c.QuoteSpans = slices.Clone(c.QuoteSpans)
				c.Conditions.Texts = slices.Clone(c.Conditions.Texts)
				data := checkData{Claim: c, QuoteUnits: []string{}, Bindings: cloneBindings(bindings), Topic: cloneTopic(req.Context.Topic), WholeAnswer: len(c.QuoteSpans) == 1 && c.QuoteSpans[0].Start == 0 && c.QuoteSpans[0].End == len(answer)}
				for _, span := range c.QuoteSpans {
					data.QuoteUnits = append(data.QuoteUnits, answer[span.Start:span.End])
				}
				out, err := invokeCheck(ctx, r.entries[b.Rule], data)
				if err == nil {
					out, err = validateOutcome(spec, out, data)
				}
				if err != nil {
					a.Status, a.Prerequisites, a.CheckError, reason = fv.RuleNotChecked, fv.PrerequisitesNotChecked, fv.RuleCheckFailed, "checker_failed"
					in.CheckedPreconditions = unchecked(spec, reason)
				} else {
					in.CheckedPreconditions, in.SemanticsBound = out.Preconditions, out.SemanticsBound
					all, failed := true, false
					for _, p := range out.Preconditions {
						all = all && p.Status == fv.PrerequisitesSatisfied
						failed = failed || p.Status == fv.PrerequisitesNotSatisfied
					}
					if failed {
						a.Status, a.Prerequisites, reason = fv.RuleNotApplicable, fv.PrerequisitesNotSatisfied, "prerequisites_not_satisfied"
					} else if all && out.SemanticsBound && out.Coverage.Coverage != fv.CoverageNone {
						a.Status, a.Prerequisites, a.Coverage, reason = fv.RuleApplicable, fv.PrerequisitesSatisfied, out.Coverage.Coverage, "applicable"
						in.Coverage = cloneCoverage(out.Coverage)
					} else {
						reason = "prerequisites_ambiguous"
					}
					// Keep trustworthy negative diagnostics, never a covered/proven
					// proposition when applicability was not established.
					if a.Status != fv.RuleApplicable {
						in.Coverage = cloneCoverage(out.Coverage)
						in.Coverage.Coverage = fv.CoverageNone
						in.Coverage.Covered = []string{}
					}
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return ApplicabilityResult{}, err
	}
	record := checkRecord{in, a, reason}
	record.Applicability.CheckRef = checkIdentity(record)
	if err := record.Applicability.Validate(); err != nil {
		return ApplicabilityResult{}, err
	}
	return ApplicabilityResult{Input: record.Input, Applicability: record.Applicability, ReasonCode: record.ReasonCode, seal: &checkSeal{r, cloneRecord(record)}}, nil
}

func validateBindings(answer string, c fv.AtomicClaim, topic fv.TrustedTopicContext, bindings []InputBinding) error {
	if bindings == nil || len(bindings) > MaxParameters {
		return fmt.Errorf("rule binding: invalid collection")
	}
	names := map[string]bool{}
	for _, b := range bindings {
		if !token(b.Name) || names[b.Name] || b.ClaimID != c.ClaimID || !token(b.Unit) || !token(b.Position) || !text(b.Raw, true) {
			return fmt.Errorf("rule binding: identity, duplicate or text bound")
		}
		names[b.Name] = true
		if err := b.Value.Validate(); err != nil {
			return err
		}
		switch b.Source {
		case AnswerQuote:
			if b.SourceRef != "answer" || b.ContextSnapshotID != "" || b.ContextIndex != -1 {
				return fmt.Errorf("rule binding: mixed answer provenance")
			}
			if err := b.Span.Validate(answer, b.Raw); err != nil {
				return err
			}
			inside := false
			for _, s := range c.QuoteSpans {
				inside = inside || b.Span.Start >= s.Start && b.Span.End <= s.End
			}
			if !inside {
				return fmt.Errorf("rule binding: outside current claim spans")
			}
		case TrustedPrerequisite:
			if b.Span != (fv.QuoteSpan{}) || b.SourceRef != topic.SourceRef || b.ContextSnapshotID != topic.SnapshotID || topic.Prerequisites.Status != fv.Confirmed || b.ContextIndex < 0 || b.ContextIndex >= len(topic.Prerequisites.Texts) || b.Raw != topic.Prerequisites.Texts[b.ContextIndex] {
				return fmt.Errorf("rule binding: unbound trusted premise")
			}
		case UnconfirmedCandidate:
			candidate := ""
			switch b.Position {
			case "formula":
				candidate = c.Formula
			case "subject":
				candidate = c.Candidates.Subject
			case "object":
				candidate = c.Candidates.Object
			case "relation":
				candidate = c.Candidates.Relation
			}
			if b.Span != (fv.QuoteSpan{}) || b.SourceRef != "model_candidate" || b.ContextSnapshotID != "" || b.ContextIndex != -1 || candidate == "" || b.Raw != candidate {
				return fmt.Errorf("rule binding: invalid candidate provenance")
			}
		default:
			return fmt.Errorf("rule binding: unsupported source")
		}
	}
	return nil
}

func schemaMatches(s RuleSpec, bs []InputBinding) bool {
	if len(bs) != len(s.InputSchema) || len(bs) > s.CostBound.MaxBindings {
		return false
	}
	for _, p := range s.InputSchema {
		found := false
		for _, b := range bs {
			if b.Name == p.Name {
				found = b.Source != UnconfirmedCandidate && b.Value.Kind == p.Kind && b.Unit == p.Unit && len(b.Value.Vector) <= s.CostBound.MaxVectorElements
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func invokeCheck(ctx context.Context, e registration, data checkData) (out checkOutcome, err error) {
	defer func() {
		if recover() != nil {
			err = fmt.Errorf("rule checker: panic")
		}
	}()
	return e.check(ctx, data)
}

func validateOutcome(s RuleSpec, o checkOutcome, data checkData) (checkOutcome, error) {
	if o.Preconditions == nil || len(o.Preconditions) != len(s.Preconditions) {
		return o, fmt.Errorf("rule checker: incomplete preconditions")
	}
	ordered := []CheckedPrecondition{}
	seen := map[string]bool{}
	for _, p := range o.Preconditions {
		if !token(p.PreconditionID) || seen[p.PreconditionID] || !text(p.Reason, true) {
			return o, fmt.Errorf("rule checker: invalid precondition")
		}
		seen[p.PreconditionID] = true
		if p.SourceRef != "" {
			bound := p.SourceRef == "answer" && len(data.QuoteUnits) > 0 || p.SourceRef == s.ReviewedProvenance.SourceRef
			for _, b := range data.Bindings {
				bound = bound || b.Source == TrustedPrerequisite && b.SourceRef == p.SourceRef
			}
			if !bound {
				return o, fmt.Errorf("rule checker: source is not an actual input or rule basis")
			}
		}
		switch p.Status {
		case fv.PrerequisitesSatisfied, fv.PrerequisitesNotSatisfied:
			if !sourceToken(p.SourceRef) {
				return o, fmt.Errorf("rule checker: missing premise source")
			}
		case fv.PrerequisitesAmbiguous, fv.PrerequisitesNotChecked:
			if p.SourceRef != "" && !sourceToken(p.SourceRef) {
				return o, fmt.Errorf("rule checker: invalid source")
			}
		default:
			return o, fmt.Errorf("rule checker: invalid prerequisite status")
		}
	}
	for _, p := range s.Preconditions {
		found := false
		for _, c := range o.Preconditions {
			if c.PreconditionID == p.ID {
				ordered = append(ordered, c)
				found = true
			}
		}
		if !found {
			return o, fmt.Errorf("rule checker: unknown precondition")
		}
	}
	if err := o.Coverage.Validate(); err != nil {
		return o, err
	}
	if s.OutputSchema.MaxCoverage == fv.CoveragePartial && o.Coverage.Coverage == fv.CoverageFull {
		return o, fmt.Errorf("rule checker: coverage exceeds specification")
	}
	o.Preconditions, o.Coverage = ordered, cloneCoverage(o.Coverage)
	return o, nil
}

func checkIdentity(record checkRecord) string {
	record.Applicability.CheckRef = ""
	b, _ := json.Marshal(record)
	return hashID("rule_check_", "fact-rule-applicability/v1\x00", b)
}
func cloneTopic(t fv.TrustedTopicContext) fv.TrustedTopicContext {
	t.Prerequisites.Texts = slices.Clone(t.Prerequisites.Texts)
	return t
}
func cloneRecord(c checkRecord) checkRecord {
	c.Input.TrustedContext = cloneTopic(c.Input.TrustedContext)
	c.Input.Bindings = cloneBindings(c.Input.Bindings)
	c.Input.CheckedPreconditions = slices.Clone(c.Input.CheckedPreconditions)
	c.Input.Coverage = cloneCoverage(c.Input.Coverage)
	return c
}
func (c ApplicabilityResult) Clone() ApplicabilityResult {
	record := cloneRecord(checkRecord{c.Input, c.Applicability, c.ReasonCode})
	c.Input, c.Applicability, c.ReasonCode = record.Input, record.Applicability, record.ReasonCode
	return c
}

func (c ApplicabilityResult) Validate(answer string, req fv.VerificationRouteRequest, r *Registry) error {
	if r == nil || c.seal == nil || c.seal.registry != r {
		return fmt.Errorf("rule check: no trusted runtime record")
	}
	if err := req.Validate(answer); err != nil {
		return err
	}
	record := checkRecord{c.Input, c.Applicability, c.ReasonCode}
	if !reflect.DeepEqual(record, c.seal.record) || c.Input.InputRef != req.Extraction.InputRef || c.Input.ExtractionContentHash != req.ExtractionContentHash || !reflect.DeepEqual(c.Input.TrustedContext, req.Context.Topic) || c.Input.CatalogSnapshotID != r.snapshotID || c.Applicability.CheckRef != checkIdentity(record) {
		return fmt.Errorf("rule check: record/source mismatch")
	}
	found := false
	for _, e := range req.Extraction.Entries {
		if e.Claim.ClaimID == c.Input.ClaimID {
			found = true
			if err := validateBindings(answer, e.Claim, req.Context.Topic, c.Input.Bindings); err != nil {
				return err
			}
		}
	}
	if !found {
		return fmt.Errorf("rule check: missing claim")
	}
	return c.Applicability.Validate()
}
