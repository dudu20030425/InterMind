package rules

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"sort"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

// No exported registration or arbitrary callback installation API exists.
type registration struct {
	spec   RuleSpec
	check  func(context.Context, checkData) (checkOutcome, error)
	verify func(context.Context, RuleInput) (verification, error)
}
type Registry struct {
	entries    map[fv.RuleReference]registration
	ordered    []RuleSpec
	snapshotID string
	testOnly   bool
}

// Built-in mathematical components only; deployment does not authorize Ledger work.
func NewRegistry() *Registry {
	r, err := newRegistry(append(append(attentionRegistrations(), loraRegistrations()...), vectorRegistrations()...), false)
	if err != nil {
		panic(err)
	}
	return r
}

func newRegistry(entries []registration, testOnly bool) (*Registry, error) {
	if len(entries) > MaxRules {
		return nil, fmt.Errorf("rule registry: capacity")
	}
	r := &Registry{entries: map[fv.RuleReference]registration{}, ordered: []RuleSpec{}, testOnly: testOnly}
	ids := map[string]bool{}
	for _, e := range entries {
		if err := e.spec.Validate(); err != nil {
			return nil, err
		}
		if e.check == nil || e.verify == nil || e.spec.ReviewedProvenance.TestOnly != testOnly {
			return nil, fmt.Errorf("rule registry: unimplemented or wrong deployment scope")
		}
		// One deployed version per RuleID, compatible with frozen CatalogView.
		if ids[e.spec.Rule.RuleID] {
			return nil, fmt.Errorf("rule registry: duplicate or mixed version")
		}
		ids[e.spec.Rule.RuleID] = true
		e.spec = cloneSpec(e.spec)
		r.entries[e.spec.Rule] = e
		r.ordered = append(r.ordered, cloneSpec(e.spec))
	}
	sort.Slice(r.ordered, func(i, j int) bool {
		a, b := r.ordered[i].Rule, r.ordered[j].Rule
		return a.RuleID < b.RuleID || a.RuleID == b.RuleID && a.RuleVersion < b.RuleVersion
	})
	encoded, _ := json.Marshal(struct {
		SchemaVersion string     `json:"schema_version"`
		Rules         []RuleSpec `json:"rules"`
	}{"fact-rule-catalog/v1", r.ordered})
	r.snapshotID = hashID("rule_catalog_", "fact-rule-catalog/v1\x00", encoded)
	return r, nil
}

func hashID(prefix, domain string, b []byte) string {
	h := sha256.Sum256(append([]byte(domain), b...))
	return fmt.Sprintf("%s%x", prefix, h)
}
func (r *Registry) SnapshotID() string {
	if r == nil {
		return ""
	}
	return r.snapshotID
}
func (r *Registry) Lookup(ref fv.RuleReference) (RuleSpec, bool) {
	if r == nil {
		return RuleSpec{}, false
	}
	e, ok := r.entries[ref]
	if !ok {
		return RuleSpec{}, false
	}
	return cloneSpec(e.spec), true
}
func (r *Registry) List() []RuleSpec {
	if r == nil {
		return []RuleSpec{}
	}
	out := slices.Clone(r.ordered)
	for i := range out {
		out[i] = cloneSpec(out[i])
	}
	return out
}

func (r *Registry) Catalog(answer string, req fv.VerificationRouteRequest, checks []ApplicabilityResult) (fv.RuleCatalogView, error) {
	if r == nil || r.snapshotID == "" || checks == nil || len(checks) > fv.MaxRoutingRuleChecks {
		return fv.RuleCatalogView{}, fmt.Errorf("rule catalog: invalid registry or capacity")
	}
	if err := req.Validate(answer); err != nil {
		return fv.RuleCatalogView{}, err
	}
	view := fv.RuleCatalogView{SnapshotID: r.snapshotID, Checks: []fv.RuleApplicability{}}
	ordinal := map[string]int{}
	for _, e := range req.Extraction.Entries {
		ordinal[e.Claim.ClaimID] = e.Claim.Ordinal
	}
	for _, c := range checks {
		if err := c.Validate(answer, req, r); err != nil {
			return fv.RuleCatalogView{}, err
		}
		view.Checks = append(view.Checks, c.Applicability)
	}
	sort.Slice(view.Checks, func(i, j int) bool {
		a, b := view.Checks[i], view.Checks[j]
		if ordinal[a.ClaimID] != ordinal[b.ClaimID] {
			return ordinal[a.ClaimID] < ordinal[b.ClaimID]
		}
		if a.Rule.RuleID != b.Rule.RuleID {
			return a.Rule.RuleID < b.Rule.RuleID
		}
		return a.Rule.RuleVersion < b.Rule.RuleVersion
	})
	if err := view.Validate(); err != nil {
		return fv.RuleCatalogView{}, err
	}
	return view, nil
}
