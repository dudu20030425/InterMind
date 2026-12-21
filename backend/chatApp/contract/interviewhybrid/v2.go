package interviewhybrid

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"unicode/utf8"

	"ai-eino-interview-agent/chatApp/agent_service/fact"
	a "ai-eino-interview-agent/chatApp/agent_service/fact/association"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
)

const SchemaV2 = "interview-verification/v2"

// CallsV2 keeps reserved and actual counters distinct at the persistence
// boundary. The nested Execution value is a copy of the Stage5.4 metrics.
type CallsV2 struct {
	QualityGenerate          int `json:"quality_generate"`
	AtomicExtractionGenerate int `json:"atomic_extraction_generate"`
	RuleCalls                int `json:"rule_calls"`
	PublicSelectCalls        int `json:"public_select_calls"`
	CodeSelectCalls          int `json:"code_select_calls"`
	PublicEmbeddingCalls     int `json:"public_embedding_calls"`
	PublicSearchCalls        int `json:"public_search_calls"`
	CodeEmbeddingCalls       int `json:"code_embedding_calls"`
	CodeSearchCalls          int `json:"code_search_calls"`
	EvidenceGenerate         int `json:"evidence_generate"`
	AssociationGenerate      int `json:"association_generate"`
	InterviewerGenerate      int `json:"interviewer_generate"`
	ReservedEvidenceBatch    int `json:"reserved_evidence_batch"`
	ReservedEvidenceLLM      int `json:"reserved_evidence_llm"`
	Execution                fact.Stage54ExecutionMetrics
}

// PayloadV2 is an independent versioned detail. It retains the full V2
// envelope for review while the stable FactIndexToClaimID slice prevents
// canonical fact indices from being rewritten after filtering.
type PayloadV2 struct {
	SchemaVersion           string
	StrategyVersion         string
	InputRef                fv.InputRef
	Envelope                fact.VerificationEnvelopeV2
	Fact                    p.RoleDTO[ie.FactAssessment]
	FactIndexToClaimID      []string
	Project                 fv.TrustedProjectBinding
	Association             *a.Plan
	Eligible                []int
	Calls                   CallsV2
	Error, AssociationError *p.ErrorDTO
	ProjectionHash          string
	FactRouting             []strategy.FactRoutingSignal `json:",omitempty"`
}

type BindingV2 struct {
	RunID   uint64
	Digest  string
	Payload PayloadV2
}

func ProjectionHashV2(fact p.RoleDTO[ie.FactAssessment]) string {
	data, _ := json.Marshal(fact)
	return fmt.Sprintf("%x", sha256.Sum256(append([]byte("hybrid-projection/v2\x00"), data...)))
}

func DigestV2(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(append([]byte("hybrid-verification/v2\x00"), data...)))
}

func EncodeV2(v PayloadV2) ([]byte, error) {
	if v.SchemaVersion != SchemaV2 || v.StrategyVersion != strategy.HybridPolicyV1 ||
		v.Eligible == nil || v.FactIndexToClaimID == nil ||
		len(v.FactIndexToClaimID) != len(v.Envelope.Claims) ||
		v.FactRouting != nil && len(v.FactRouting) != len(v.Envelope.Claims) {
		return nil, fmt.Errorf("hybrid v2 details version/eligibility/mapping")
	}
	if !v.HasEnvelope() && (v.Fact.Status == "succeeded" || v.Fact.Value != nil ||
		len(v.FactIndexToClaimID) != 0 || len(v.Eligible) != 0 ||
		v.Association != nil || v.Project.ProjectID != 0) {
		return nil, fmt.Errorf("hybrid v2 missing envelope on successful or enriched detail")
	}
	for i, claimID := range v.FactIndexToClaimID {
		if claimID == "" || claimID != v.Envelope.Claims[i].AtomicClaim.ClaimID {
			return nil, fmt.Errorf("hybrid v2 canonical mapping")
		}
	}
	data, err := json.Marshal(v)
	if err != nil || len(data) > MaxBytes {
		return nil, fmt.Errorf("hybrid v2 details encoding/capacity")
	}
	return data, nil
}

// HasEnvelope is false only when verification ended before a V2 envelope
// existed. Partial envelopes are not treated as absence and must pass full
// VerificationEnvelopeV2 validation.
func (v PayloadV2) HasEnvelope() bool {
	return v.Envelope.SchemaVersion != "" ||
		v.Envelope.InputRef.AnswerHash != "" ||
		v.Envelope.InputRef.AttemptID != "" ||
		len(v.Envelope.Claims) != 0 ||
		len(v.Envelope.Tasks) != 0 ||
		len(v.Envelope.BatchResults) != 0
}

func DecodeV2(data []byte) (PayloadV2, error) {
	var v PayloadV2
	if len(data) > MaxBytes || !utf8.Valid(data) {
		return v, fmt.Errorf("hybrid v2 detail capacity/UTF-8")
	}
	checker := json.NewDecoder(bytes.NewReader(data))
	checker.UseNumber()
	if err := uniqueJSON(checker); err != nil {
		return v, err
	}
	if _, err := checker.Token(); err != io.EOF {
		return v, fmt.Errorf("hybrid v2 trailing data")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&v); err != nil {
		return v, err
	}
	_, err := EncodeV2(v)
	return v, err
}

func (v PayloadV2) Validate(
	k p.Scope,
	attempt string,
	in ie.AssessmentInput,
	dialogue uint64,
	role p.RoleDTO[ie.FactAssessment],
) error {
	ref := v.InputRef
	if v.SchemaVersion != SchemaV2 || v.StrategyVersion != strategy.HybridPolicyV1 ||
		ref.Owner.UserID != k.UserID || ref.Owner.ReportID != k.ReportID ||
		ref.Owner.SessionID != k.SessionID || ref.AttemptID != attempt ||
		ref.QuestionIndex != in.QuestionIndex || ref.DialogueID != dialogue ||
		ref.Validate(in.Answer) != nil ||
		v.ProjectionHash != ProjectionHashV2(role) {
		return fmt.Errorf("hybrid v2 detail source/projection binding")
	}
	if role.Status == "" || role.Status == "succeeded" && role.Value == nil ||
		role.Status != "succeeded" && role.Value != nil {
		return fmt.Errorf("hybrid v2 fact role mismatch")
	}
	if !v.HasEnvelope() {
		if role.Status == "succeeded" || role.Value != nil ||
			len(v.FactIndexToClaimID) != 0 || len(v.Eligible) != 0 ||
			v.Association != nil || v.Project.ProjectID != 0 {
			return fmt.Errorf("hybrid v2 missing envelope on successful or enriched detail")
		}
		return nil
	}
	if v.Envelope.InputRef != ref {
		return fmt.Errorf("hybrid v2 envelope input mismatch")
	}
	if err := v.Envelope.Validate(in.Answer); err != nil {
		return err
	}
	legacy, legacyErr := fact.ProjectLegacyV2(v.Envelope, in.Answer)
	if role.Value != nil && !sameV2Projection(legacy, *role.Value, legacyErr) {
		return fmt.Errorf("hybrid v2 strict projection mismatch")
	}
	if v.Association != nil && v.Association.InputRef != ref {
		return fmt.Errorf("hybrid v2 association input mismatch")
	}
	if v.Project != v.Envelope.Request.PrivateProject.Project {
		return fmt.Errorf("hybrid v2 project snapshot mismatch")
	}
	return nil
}

func sameV2Projection(legacy *ie.FactAssessment, role ie.FactAssessment, projectionErr error) bool {
	if projectionErr != nil || legacy == nil {
		return false
	}
	left, leftErr := json.Marshal(legacy)
	right, rightErr := json.Marshal(role)
	return leftErr == nil && rightErr == nil && bytes.Equal(left, right)
}
