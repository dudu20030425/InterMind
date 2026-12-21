package factverification

import ie "ai-eino-interview-agent/chatApp/contract/intervieweval"

// Deliberately excludes Correction, expected answers and full evidence chunks.
type VerificationContext struct {
	TargetClaimID     string                 `json:"target_claim_id"`
	FactIndex         int                    `json:"fact_index"`
	ErrorID           string                 `json:"error_id,omitempty"`
	Verdict           ie.Verdict             `json:"verdict"`
	Severity          ie.Severity            `json:"severity"`
	DecisionBasis     string                 `json:"decision_basis"`
	Relation          string                 `json:"relation,omitempty"`
	Uncertainty       string                 `json:"uncertainty,omitempty"`
	OperationalErrors []string               `json:"operational_errors,omitempty"`
	CitationIDs       []string               `json:"citation_ids,omitempty"`
	Evidence          []EvidenceLocationV2   `json:"evidence,omitempty"`
	Project           *TrustedProjectBinding `json:"project,omitempty"`
}

// EvidenceLocationV2 exposes only the selected claim's verified source
// locations to the next question generator. It never embeds full source files.
type EvidenceLocationV2 struct {
	CitationID   string         `json:"citation_id"`
	EvidenceID   string         `json:"evidence_id"`
	Domain       EvidenceDomain `json:"evidence_domain"`
	Quote        string         `json:"quote"`
	GenerationID string         `json:"generation_id,omitempty"`
	DocumentID   string         `json:"document_id,omitempty"`
	VersionID    string         `json:"version_id,omitempty"`
	ChunkID      string         `json:"chunk_id,omitempty"`
	SourceID     string         `json:"source_id,omitempty"`
	ProjectID    uint64         `json:"project_id,omitempty"`
	BuildID      string         `json:"build_id,omitempty"`
	ManifestHash string         `json:"manifest_hash,omitempty"`
	FileID       uint64         `json:"file_id,omitempty"`
	Path         string         `json:"path,omitempty"`
	StartLine    int            `json:"start_line,omitempty"`
	EndLine      int            `json:"end_line,omitempty"`
	StartByte    int64          `json:"start_byte,omitempty"`
	EndByte      int64          `json:"end_byte,omitempty"`
	FileHash     string         `json:"file_hash,omitempty"`
	ContentHash  string         `json:"content_hash,omitempty"`
}
