package factverification

import (
	"encoding/json"
	"fmt"
)

const RequirementSchemaV2 = "fact-verification-requirement/v2"

// ClaimScope is a supplied semantic candidate. It never establishes project
// ownership, authorization, a snapshot identity or a final verification result.
type ClaimScope string

const (
	ClaimScopePublic        ClaimScope = "public"
	ClaimScopePrivate       ClaimScope = "private"
	ClaimScopeMixed         ClaimScope = "mixed"
	ClaimScopeUnknown       ClaimScope = "unknown"
	ClaimScopeNonAssertion  ClaimScope = "non_assertion"
	ClaimScopeNotApplicable ClaimScope = "not_applicable"
)

func (s ClaimScope) Valid() bool {
	switch s {
	case ClaimScopePublic, ClaimScopePrivate, ClaimScopeMixed, ClaimScopeUnknown, ClaimScopeNonAssertion, ClaimScopeNotApplicable:
		return true
	default:
		return false
	}
}

// EvidenceDomain is a required evidence class, not a physical collection or
// executable retrieval query.
type EvidenceDomain string

const (
	EvidenceDomainPublic  EvidenceDomain = "public_technical"
	EvidenceDomainPrivate EvidenceDomain = "private_project"
)

func (d EvidenceDomain) Valid() bool {
	return d == EvidenceDomainPublic || d == EvidenceDomainPrivate
}

// ClaimRequirementDraft contains only model-supplied classification fields.
// The builder binds it to an existing v1 claim and supplies all identities.
type ClaimRequirementDraft struct {
	Scope           ClaimScope
	EvidenceDomains []EvidenceDomain
}

// ClaimVerificationRequirement references, but does not duplicate, the claim,
// answer spans and evidence text held by ExtractionEnvelope. Criticality and
// PreliminaryLLM are copied only so the v2 requirement is self-describing;
// validation requires byte-for-byte agreement with the bound v1 entry.
type ClaimVerificationRequirement struct {
	ClaimID         string           `json:"claim_id"`
	Ordinal         int              `json:"ordinal"`
	Scope           ClaimScope       `json:"scope"`
	EvidenceDomains []EvidenceDomain `json:"evidence_domains"`
	Criticality     Criticality      `json:"criticality"`
	Preliminary     PreliminaryLLM   `json:"preliminary"`
}

// VerificationRequirementEnvelope is the V2 outer contract. ContentHash covers
// the exact ordered requirements and the bound V1 extraction content hash.
type VerificationRequirementEnvelope struct {
	SchemaVersion         string                         `json:"schema_version"`
	ExtractionSchema      string                         `json:"extraction_schema"`
	ExtractionContentHash string                         `json:"extraction_content_hash"`
	InputRef              InputRef                       `json:"input_ref"`
	Requirements          []ClaimVerificationRequirement `json:"requirements"`
	ContentHash           string                         `json:"content_hash"`
}

// NewVerificationRequirementEnvelope binds one semantic classification to each
// and only each extracted v1 claim. It rejects missing, extra, reordered or
// otherwise inconsistent classifications and never synthesizes claim text.
func NewVerificationRequirementEnvelope(answer string, extraction ExtractionEnvelope, drafts []ClaimRequirementDraft) (VerificationRequirementEnvelope, error) {
	var zero VerificationRequirementEnvelope
	if err := extraction.Validate(answer); err != nil {
		return zero, fmt.Errorf("verification requirements extraction: %w", err)
	}
	if drafts == nil || len(drafts) != len(extraction.Entries) {
		return zero, fmt.Errorf("verification requirements: exactly one classification per claim required")
	}
	out := VerificationRequirementEnvelope{
		SchemaVersion:    RequirementSchemaV2,
		ExtractionSchema: extraction.SchemaVersion,
		InputRef:         extraction.InputRef,
		Requirements:     make([]ClaimVerificationRequirement, 0, len(drafts)),
	}
	for i, draft := range drafts {
		entry := extraction.Entries[i]
		requirement := ClaimVerificationRequirement{
			ClaimID:         entry.Claim.ClaimID,
			Ordinal:         entry.Claim.Ordinal,
			Scope:           draft.Scope,
			EvidenceDomains: append([]EvidenceDomain{}, draft.EvidenceDomains...),
			Criticality:     entry.Claim.Criticality,
			Preliminary:     entry.Preliminary,
		}
		if err := validateRequirementSemantics(requirement, entry.Claim); err != nil {
			return zero, fmt.Errorf("verification requirements[%d]: %w", i, err)
		}
		out.Requirements = append(out.Requirements, requirement)
	}
	hash, err := requirementContentHash(answer, extraction, out)
	if err != nil {
		return zero, err
	}
	out.ExtractionContentHash = hash.extraction
	out.ContentHash = hash.requirements
	return out, nil
}

func (r VerificationRequirementEnvelope) Validate(answer string, extraction ExtractionEnvelope) error {
	if err := extraction.Validate(answer); err != nil {
		return fmt.Errorf("verification requirements extraction: %w", err)
	}
	if r.SchemaVersion != RequirementSchemaV2 || r.ExtractionSchema != SchemaV1 {
		return fmt.Errorf("verification requirements: unsupported schema")
	}
	if r.InputRef != extraction.InputRef {
		return fmt.Errorf("verification requirements: input_ref mismatch")
	}
	if r.Requirements == nil || len(r.Requirements) != len(extraction.Entries) {
		return fmt.Errorf("verification requirements: one requirement per claim required")
	}
	for i, req := range r.Requirements {
		entry := extraction.Entries[i]
		if req.ClaimID != entry.Claim.ClaimID || req.Ordinal != i || req.Ordinal != entry.Claim.Ordinal {
			return fmt.Errorf("verification requirements[%d]: claim binding/order mismatch", i)
		}
		if req.Criticality != entry.Claim.Criticality || req.Preliminary != entry.Preliminary {
			return fmt.Errorf("verification requirements[%d]: duplicated claim metadata mismatch", i)
		}
		if err := validateRequirementSemantics(req, entry.Claim); err != nil {
			return fmt.Errorf("verification requirements[%d]: %w", i, err)
		}
	}
	hash, err := requirementContentHash(answer, extraction, r)
	if err != nil {
		return err
	}
	if r.ExtractionContentHash != hash.extraction || r.ContentHash != hash.requirements {
		return fmt.Errorf("verification requirements: content hash mismatch")
	}
	return nil
}

func validateRequirementSemantics(req ClaimVerificationRequirement, claim AtomicClaim) error {
	if !req.Scope.Valid() || req.EvidenceDomains == nil {
		return fmt.Errorf("invalid scope or missing evidence domains")
	}
	for _, domain := range req.EvidenceDomains {
		if !domain.Valid() {
			return fmt.Errorf("invalid evidence domain")
		}
	}
	domainsMatch := func(want ...EvidenceDomain) bool {
		if len(req.EvidenceDomains) != len(want) {
			return false
		}
		for i := range want {
			if req.EvidenceDomains[i] != want[i] {
				return false
			}
		}
		return true
	}
	switch req.Scope {
	case ClaimScopePublic:
		if !domainsMatch(EvidenceDomainPublic) {
			return fmt.Errorf("public scope requires exactly the public domain")
		}
	case ClaimScopePrivate:
		if !domainsMatch(EvidenceDomainPrivate) {
			return fmt.Errorf("private scope requires exactly the private domain")
		}
	case ClaimScopeMixed:
		if !domainsMatch(EvidenceDomainPublic, EvidenceDomainPrivate) {
			return fmt.Errorf("mixed scope requires ordered public and private domains")
		}
	case ClaimScopeUnknown:
		seen := map[EvidenceDomain]bool{}
		last := 0
		for _, domain := range req.EvidenceDomains {
			if seen[domain] {
				return fmt.Errorf("duplicate evidence domain")
			}
			seen[domain] = true
			rank := 1
			if domain == EvidenceDomainPrivate {
				rank = 2
			}
			if rank <= last {
				return fmt.Errorf("unordered evidence domain")
			}
			last = rank
		}
	case ClaimScopeNonAssertion, ClaimScopeNotApplicable:
		if len(req.EvidenceDomains) != 0 {
			return fmt.Errorf("excluded scope cannot require evidence")
		}
	default:
		return fmt.Errorf("invalid scope")
	}
	switch req.Scope {
	case ClaimScopePublic, ClaimScopePrivate, ClaimScopeMixed:
		if claim.SpeechAct != Assertion {
			return fmt.Errorf("verifiable scope requires an assertion")
		}
		if req.Preliminary.Verdict != PreliminaryUnknown && req.Scope != ClaimScopePublic {
			return fmt.Errorf("non-public scope requires a preliminary unknown")
		}
	case ClaimScopeNonAssertion:
		if claim.SpeechAct == Assertion {
			return fmt.Errorf("non_assertion conflicts with assertion")
		}
	}
	return nil
}

type requirementHashes struct {
	extraction   string
	requirements string
}

func requirementContentHash(answer string, extraction ExtractionEnvelope, value VerificationRequirementEnvelope) (requirementHashes, error) {
	var zero requirementHashes
	extractionHash, err := ContentHash(answer, extraction)
	if err != nil {
		return zero, fmt.Errorf("verification requirements extraction hash: %w", err)
	}
	copy := value
	copy.ExtractionContentHash = extractionHash
	copy.ContentHash = ""
	b, err := json.Marshal(copy)
	if err != nil || len(b) > MaxCanonicalBytes {
		return zero, fmt.Errorf("verification requirements content encoding failed")
	}
	return requirementHashes{
		extraction:   extractionHash,
		requirements: digest("fact-verification-requirement/v2\x00", b),
	}, nil
}
