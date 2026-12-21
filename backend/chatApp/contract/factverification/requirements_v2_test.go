package factverification

import (
	"reflect"
	"testing"
)

func requirementFixture(t *testing.T, scope ClaimScope, domains ...EvidenceDomain) (ExtractionEnvelope, VerificationRequirementEnvelope) {
	t.Helper()
	answer := "标准 Attention uses sqrt(d_k)。"
	e := fixture(t, answer)
	e.Entries[0].Claim.ClaimText = answer
	e.Entries[0].Claim.SpeechAct = Assertion
	switch scope {
	case ClaimScopePrivate:
		e.Entries[0].Claim.PublicCheckability = PrivateProject
		e.Entries[0].Preliminary.Verdict = PreliminaryUnknown
	case ClaimScopeMixed, ClaimScopeUnknown:
		e.Entries[0].Claim.PublicCheckability = PublicUnknown
		e.Entries[0].Preliminary.Verdict = PreliminaryUnknown
	case ClaimScopeNonAssertion:
		e.Entries[0].Claim.SpeechAct = Hypothesis
		e.Entries[0].Claim.PublicCheckability = PublicNotApplicable
		e.Entries[0].Preliminary.Verdict = PreliminaryUnknown
	case ClaimScopeNotApplicable:
		e.Entries[0].Claim.PublicCheckability = PublicNotApplicable
		e.Entries[0].Preliminary.Verdict = PreliminaryUnknown
	}
	resign(t, answer, &e)
	r, err := NewVerificationRequirementEnvelope(answer, e, []ClaimRequirementDraft{{Scope: scope, EvidenceDomains: domains}})
	if err != nil {
		t.Fatal(err)
	}
	return e, r
}

func TestRequirementsV2BindEveryClaimAndPreserveV1Golden(t *testing.T) {
	answer := "标准 Attention uses sqrt(d_k)。"
	e := fixture(t, answer)
	e.Entries[0].Claim.ClaimText = answer
	resign(t, answer, &e)
	r, err := NewVerificationRequirementEnvelope(answer, e, []ClaimRequirementDraft{{
		Scope: ClaimScopePublic, EvidenceDomains: []EvidenceDomain{EvidenceDomainPublic},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Validate(answer, e); err != nil {
		t.Fatal(err)
	}
	if r.Requirements[0].ClaimID != e.Entries[0].Claim.ClaimID ||
		!reflect.DeepEqual(r.Requirements[0].Preliminary, e.Entries[0].Preliminary) ||
		r.Requirements[0].Criticality != e.Entries[0].Claim.Criticality {
		t.Fatal("V2 requirement did not retain the bound V1 claim metadata")
	}
	canonical, err := CanonicalEncode(answer, e)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := ContentHash(answer, e)
	if err != nil || hash != r.ExtractionContentHash {
		t.Fatal("V1 extraction hash binding", hash, r.ExtractionContentHash, err)
	}
	for _, tc := range []struct {
		name   string
		change func(*VerificationRequirementEnvelope)
	}{
		{"claim_id", func(x *VerificationRequirementEnvelope) { x.Requirements[0].ClaimID = goldenClaimID }},
		{"ordinal", func(x *VerificationRequirementEnvelope) { x.Requirements[0].Ordinal = 1 }},
		{"domains", func(x *VerificationRequirementEnvelope) {
			x.Requirements[0].EvidenceDomains = []EvidenceDomain{EvidenceDomainPrivate}
		}},
		{"preliminary", func(x *VerificationRequirementEnvelope) { x.Requirements[0].Preliminary.Reason = "tampered" }},
		{"extraction_hash", func(x *VerificationRequirementEnvelope) { x.ExtractionContentHash = hash[:63] + "0" }},
		{"content_hash", func(x *VerificationRequirementEnvelope) { x.ContentHash = hash }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := r
			bad.Requirements = append([]ClaimVerificationRequirement{}, r.Requirements...)
			tc.change(&bad)
			if err := bad.Validate(answer, e); err == nil {
				t.Fatal("tampered V2 requirement accepted")
			}
		})
	}
	if again, err := CanonicalEncode(answer, e); err != nil || !reflect.DeepEqual(canonical, again) {
		t.Fatal("V2 construction changed V1 canonical bytes", err)
	}
}

func TestRequirementsV2EvidenceScopeRules(t *testing.T) {
	for _, tc := range []struct {
		name   string
		scope  ClaimScope
		domain []EvidenceDomain
	}{
		{"public", ClaimScopePublic, []EvidenceDomain{EvidenceDomainPublic}},
		{"private", ClaimScopePrivate, []EvidenceDomain{EvidenceDomainPrivate}},
		{"mixed", ClaimScopeMixed, []EvidenceDomain{EvidenceDomainPublic, EvidenceDomainPrivate}},
		{"unknown_empty", ClaimScopeUnknown, []EvidenceDomain{}},
		{"unknown_private", ClaimScopeUnknown, []EvidenceDomain{EvidenceDomainPrivate}},
		{"non_assertion", ClaimScopeNonAssertion, []EvidenceDomain{}},
		{"not_applicable", ClaimScopeNotApplicable, []EvidenceDomain{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, r := requirementFixture(t, tc.scope, tc.domain...)
			if err := r.Validate("标准 Attention uses sqrt(d_k)。", e); err != nil {
				t.Fatal(err)
			}
		})
	}
	answer := "标准 Attention uses sqrt(d_k)。"
	e := fixture(t, answer)
	e.Entries[0].Claim.ClaimText = answer
	resign(t, answer, &e)
	for _, tc := range []struct {
		name   string
		drafts []ClaimRequirementDraft
	}{
		{"missing", nil},
		{"extra", []ClaimRequirementDraft{{Scope: ClaimScopePublic, EvidenceDomains: []EvidenceDomain{EvidenceDomainPublic}}, {Scope: ClaimScopePublic, EvidenceDomains: []EvidenceDomain{EvidenceDomainPublic}}}},
		{"bad_domain", []ClaimRequirementDraft{{Scope: ClaimScopePublic, EvidenceDomains: []EvidenceDomain{"invented"}}}},
		{"mixed_reversed", []ClaimRequirementDraft{{Scope: ClaimScopeMixed, EvidenceDomains: []EvidenceDomain{EvidenceDomainPrivate, EvidenceDomainPublic}}}},
		{"excluded_with_domain", []ClaimRequirementDraft{{Scope: ClaimScopeNotApplicable, EvidenceDomains: []EvidenceDomain{EvidenceDomainPublic}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := NewVerificationRequirementEnvelope(answer, e, tc.drafts); err == nil || !reflect.DeepEqual(got, VerificationRequirementEnvelope{}) {
				t.Fatal("invalid classification accepted", got, err)
			}
		})
	}
}
