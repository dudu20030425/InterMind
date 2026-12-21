// Package stage56 defines offline Stage5 evaluation data and pure metric
// helpers. It does not execute models, retrieve evidence, or alter production
// fact-verification behavior.
package stage56

import (
	"encoding/json"
	"fmt"
	"strings"
)

type ClaimScope string

const (
	ScopePublic  ClaimScope = "public"
	ScopePrivate ClaimScope = "private"
	ScopeMixed   ClaimScope = "mixed"
)

type Verdict string

const (
	VerdictCorrect      Verdict = "correct"
	VerdictIncorrect    Verdict = "incorrect"
	VerdictInsufficient Verdict = "insufficient"
	VerdictConflict     Verdict = "conflict"
	VerdictUnknown      Verdict = "unknown"
	VerdictNotVerified  Verdict = "not_verified"
)

type LabelStatus string

const (
	LabelHistoricalDevelopment LabelStatus = "historical_development_candidate"
	LabelIndependentCandidate  LabelStatus = "independent_candidate"
	LabelManualPending         LabelStatus = "manual_confirmation_pending"
)

type ExecutionStatus string

const (
	ExecutionOK       ExecutionStatus = "ok"
	ExecutionFailed   ExecutionStatus = "failed"
	ExecutionCanceled ExecutionStatus = "canceled"
	ExecutionMissing  ExecutionStatus = "missing"
	ExecutionPartial  ExecutionStatus = "partial"
)

type FollowUpCapability string

const (
	FollowUpSupported   FollowUpCapability = "supported"
	FollowUpUnsupported FollowUpCapability = "unsupported"
	FollowUpUnknown     FollowUpCapability = "unknown"
)

type EvidenceRef struct {
	EvidenceKey string `json:"evidence_key"`
	Path        string `json:"path"`
	Locator     string `json:"locator"`
	Reason      string `json:"reason"`
}

type AdditionalClaimReview struct {
	CaseID    string     `json:"case_id"`
	Quote     string     `json:"quote"`
	ClaimText string     `json:"claim_text"`
	Scope     ClaimScope `json:"scope"`
	Verdict   Verdict    `json:"reference_verdict"`
	Confirmed bool       `json:"confirmed"`
	Reviewer  string     `json:"reviewer,omitempty"`
}

type ProjectSnapshot struct {
	ProjectRef   string `json:"project_ref"`
	ProjectID    uint64 `json:"project_id"`
	VersionID    uint64 `json:"version_id"`
	BuildID      string `json:"build_id"`
	ManifestHash string `json:"manifest_hash"`
}

type HistoryState struct {
	PublishedQuestion    string `json:"published_question"`
	PriorAnswer          string `json:"prior_answer"`
	PriorErrorID         string `json:"prior_error_id"`
	PriorErrorObligation string `json:"prior_error_obligation"`
	Status               string `json:"status"`
	ReferenceRelation    string `json:"reference_relation"`
}

type GoldClaim struct {
	ClaimID             string        `json:"claim_id"`
	Quote               string        `json:"quote"`
	ClaimText           string        `json:"claim_text"`
	Scope               ClaimScope    `json:"scope"`
	ExpectedDomains     []string      `json:"expected_domains"`
	ReferenceVerdict    Verdict       `json:"reference_verdict"`
	RequiredEvidence    []EvidenceRef `json:"required_evidence"`
	AllowedAlternatives []EvidenceRef `json:"allowed_alternatives"`
	Conditions          []string      `json:"conditions"`
	ReferenceReason     string        `json:"reference_reason"`
	ReferenceCorrection string        `json:"reference_correction"`
	LabelStatus         LabelStatus   `json:"label_status"`
}

type EvaluationCase struct {
	CaseID           string         `json:"case_id"`
	Category         string         `json:"category"`
	Question         string         `json:"question"`
	CandidateAnswer  string         `json:"candidate_answer"`
	ProjectRef       string         `json:"project_ref,omitempty"`
	AssessmentIntent string         `json:"assessment_intent"`
	AllowedFollowUps []string       `json:"allowed_follow_ups"`
	ReferenceClaims  []GoldClaim    `json:"reference_claims"`
	History          []HistoryState `json:"history,omitempty"`
	SourceSet        string         `json:"source_set"`
	LabelStatus      LabelStatus    `json:"label_status"`
}

type Dataset struct {
	Profile          string                     `json:"profile"`
	Frozen           bool                       `json:"frozen"`
	ModelConfig      string                     `json:"model_config"`
	RetrievalProfile string                     `json:"retrieval_profile"`
	Projects         map[string]ProjectSnapshot `json:"projects"`
	Categories       []string                   `json:"categories"`
	Cases            []EvaluationCase           `json:"cases"`
}

var validFollowUps = map[string]bool{
	"STOP": true, "CORRECTIVE": true, "CLARIFICATION": true,
	"DEEPENING": true, "NEW_TOPIC": true,
}

func DecodeDataset(raw []byte) (Dataset, error) {
	var value Dataset
	if err := json.Unmarshal(raw, &value); err != nil {
		return Dataset{}, err
	}
	if err := value.Validate(); err != nil {
		return Dataset{}, err
	}
	return value, nil
}

func (d Dataset) Validate() error {
	if d.Profile != "optimization02-stage5.6-cases-v1" || !d.Frozen ||
		strings.TrimSpace(d.ModelConfig) == "" || strings.TrimSpace(d.RetrievalProfile) == "" ||
		len(d.Cases) < 12 || len(d.Cases) > 32 || len(d.Categories) == 0 {
		return fmt.Errorf("stage56 dataset header invalid")
	}
	categorySet := map[string]bool{}
	for _, category := range d.Categories {
		if !validText(category) || categorySet[category] {
			return fmt.Errorf("stage56 category invalid")
		}
		categorySet[category] = true
	}
	seenCases, seenClaims, seenEvidence := map[string]bool{}, map[string]bool{}, map[string]bool{}
	coveredCategories := map[string]bool{}
	for _, item := range d.Cases {
		if !validText(item.CaseID) || seenCases[item.CaseID] || !categorySet[item.Category] ||
			!validText(item.Question) || !validText(item.CandidateAnswer) ||
			!validText(item.AssessmentIntent) || !validText(item.SourceSet) ||
			len(item.ReferenceClaims) == 0 || len(item.AllowedFollowUps) == 0 || item.LabelStatus == "" {
			return fmt.Errorf("stage56 case invalid: %s", item.CaseID)
		}
		seenCases[item.CaseID] = true
		coveredCategories[item.Category] = true
		if item.ProjectRef != "" {
			if _, ok := d.Projects[item.ProjectRef]; !ok {
				return fmt.Errorf("stage56 project unavailable: %s", item.ProjectRef)
			}
		}
		for _, strategy := range item.AllowedFollowUps {
			if !validFollowUps[strategy] {
				return fmt.Errorf("stage56 follow-up invalid: %s", strategy)
			}
		}
		for _, claim := range item.ReferenceClaims {
			if !validClaim(claim) || seenClaims[claim.ClaimID] {
				return fmt.Errorf("stage56 claim invalid: %s", claim.ClaimID)
			}
			seenClaims[claim.ClaimID] = true
			for _, evidence := range append(append([]EvidenceRef{}, claim.RequiredEvidence...), claim.AllowedAlternatives...) {
				if !validEvidence(evidence) || seenEvidence[evidence.EvidenceKey] {
					return fmt.Errorf("stage56 evidence invalid: %s", evidence.EvidenceKey)
				}
				seenEvidence[evidence.EvidenceKey] = true
			}
		}
	}
	for category := range categorySet {
		if !coveredCategories[category] {
			return fmt.Errorf("stage56 category uncovered: %s", category)
		}
	}
	return nil
}

func validText(value string) bool {
	return strings.TrimSpace(value) != ""
}

func validClaim(claim GoldClaim) bool {
	if !validText(claim.ClaimID) || !validText(claim.Quote) || !validText(claim.ClaimText) ||
		!validText(claim.ReferenceReason) || !validText(string(claim.LabelStatus)) ||
		!validText(string(claim.ReferenceVerdict)) || len(claim.ExpectedDomains) == 0 ||
		len(claim.RequiredEvidence) == 0 || claim.AllowedAlternatives == nil || claim.Conditions == nil {
		return false
	}
	switch claim.Scope {
	case ScopePublic, ScopePrivate, ScopeMixed:
	default:
		return false
	}
	switch claim.ReferenceVerdict {
	case VerdictCorrect, VerdictIncorrect, VerdictInsufficient, VerdictConflict, VerdictUnknown, VerdictNotVerified:
	default:
		return false
	}
	switch claim.LabelStatus {
	case LabelHistoricalDevelopment, LabelIndependentCandidate, LabelManualPending:
	default:
		return false
	}
	return true
}

func validEvidence(value EvidenceRef) bool {
	return validText(value.EvidenceKey) && validText(value.Path) &&
		validText(value.Locator) && validText(value.Reason)
}

type Group struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	Entrypoint          string   `json:"entrypoint"`
	Retrieval           string   `json:"retrieval"`
	SupportsPrivate     bool     `json:"supports_private"`
	SupportsMixed       bool     `json:"supports_mixed"`
	SupportsAssociation bool     `json:"supports_association"`
	OfflineStatus       string   `json:"offline_status"`
	Limitations         []string `json:"limitations"`
}

type Comparison struct {
	Profile          string   `json:"profile"`
	FixedInputs      []string `json:"fixed_inputs"`
	EvaluationLayers []string `json:"evaluation_layers"`
	Groups           []Group  `json:"groups"`
}

func DecodeComparison(raw []byte) (Comparison, error) {
	var value Comparison
	if err := json.Unmarshal(raw, &value); err != nil {
		return Comparison{}, err
	}
	if err := value.Validate(); err != nil {
		return Comparison{}, err
	}
	return value, nil
}

func (c Comparison) Validate() error {
	if c.Profile != "optimization02-stage5.6-comparison-v1" ||
		len(c.FixedInputs) == 0 || len(c.EvaluationLayers) != 3 {
		return fmt.Errorf("stage56 comparison invalid")
	}
	want := map[string]bool{"A": true, "B": true, "C": true}
	for _, group := range c.Groups {
		if !want[group.ID] || !validText(group.Name) || !validText(group.Entrypoint) ||
			!validText(group.Retrieval) || !validText(group.OfflineStatus) || group.Limitations == nil {
			return fmt.Errorf("stage56 group invalid")
		}
		delete(want, group.ID)
	}
	if len(want) != 0 {
		return fmt.Errorf("stage56 groups incomplete")
	}
	return nil
}
