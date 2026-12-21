package factverification

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"

	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
)

type sourceRecheckTrace struct {
	ReportID             uint64
	QuestionIndex        int32
	ClaimID              string
	TaskIndex            int
	BasisQuestionIndex   int32
	BasisQuestionIndexes []int32
}

type sourceRecheckDiagnostic struct {
	Schema                     string   `json:"schema"`
	ReportID                   uint64   `json:"report_id"`
	QuestionIndex              int32    `json:"question_index"`
	ClaimID                    string   `json:"claim_id,omitempty"`
	TaskIndex                  int      `json:"task_index"`
	Stage                      string   `json:"stage"`
	ReasonCode                 string   `json:"reason_code"`
	BasisQuestionIndex         int32    `json:"basis_question_index,omitempty"`
	BasisQuestionIndexes       []int32  `json:"basis_question_indexes,omitempty"`
	ExpectedBasisQuestionIndex int32    `json:"expected_basis_question_index,omitempty"`
	ActualBasisQuestionIndex   int32    `json:"actual_basis_question_index,omitempty"`
	ExpectedBasisHash          string   `json:"expected_basis_hash,omitempty"`
	ActualBasisHash            string   `json:"actual_basis_hash,omitempty"`
	ExpectedQuestionHash       string   `json:"expected_question_hash,omitempty"`
	ActualQuestionHash         string   `json:"actual_question_hash,omitempty"`
	ExpectedPublicationID      uint64   `json:"expected_publication_id,omitempty"`
	ActualPublicationID        uint64   `json:"actual_publication_id,omitempty"`
	ExpectedProjectID          uint64   `json:"expected_project_id,omitempty"`
	ActualProjectID            uint64   `json:"actual_project_id,omitempty"`
	ExpectedVersionID          uint64   `json:"expected_version_id,omitempty"`
	ActualVersionID            uint64   `json:"actual_version_id,omitempty"`
	ExpectedBuildID            string   `json:"expected_build_id,omitempty"`
	ActualBuildID              string   `json:"actual_build_id,omitempty"`
	ExpectedManifestHash       string   `json:"expected_manifest_hash,omitempty"`
	ActualManifestHash         string   `json:"actual_manifest_hash,omitempty"`
	EvidenceID                 string   `json:"evidence_id,omitempty"`
	ComputedEvidenceID         string   `json:"computed_evidence_id,omitempty"`
	EvidenceSources            []string `json:"evidence_sources,omitempty"`
	EvidenceFileID             uint64   `json:"evidence_file_id,omitempty"`
	ExpectedStartLine          int      `json:"expected_start_line,omitempty"`
	ExpectedEndLine            int      `json:"expected_end_line,omitempty"`
	ActualStartLine            int      `json:"actual_start_line,omitempty"`
	ActualEndLine              int      `json:"actual_end_line,omitempty"`
	ExpectedStartByte          uint64   `json:"expected_start_byte,omitempty"`
	ExpectedEndByte            uint64   `json:"expected_end_byte,omitempty"`
	ActualStartByte            uint64   `json:"actual_start_byte,omitempty"`
	ActualEndByte              uint64   `json:"actual_end_byte,omitempty"`
	ExpectedFileHash           string   `json:"expected_file_hash,omitempty"`
	ActualFileHash             string   `json:"actual_file_hash,omitempty"`
	ExpectedContentHash        string   `json:"expected_content_hash,omitempty"`
	ActualContentHash          string   `json:"actual_content_hash,omitempty"`
	ComputedContentHash        string   `json:"computed_content_hash,omitempty"`
	SourceBytes                int      `json:"source_bytes,omitempty"`
	EvidenceReadBytes          int      `json:"evidence_read_bytes,omitempty"`
	LocationMatch              bool     `json:"location_match"`
	SourceMatch                bool     `json:"source_match"`
	ContentHashMatch           bool     `json:"content_hash_match"`
	EvidenceIDMatch            bool     `json:"evidence_id_match"`
}

func emitSourceRecheckDiagnostic(value sourceRecheckDiagnostic) {
	value.Schema = "fact-source-recheck/v1"
	data, err := json.Marshal(value)
	if err != nil {
		return
	}
	log.Printf("[FactSourceRecheck] %s", data)
}

func newSourceRecheckTrace(request CodeRAGVerificationRequest, result CodeRAGVerificationResult, taskIndex int) sourceRecheckTrace {
	trace := sourceRecheckTrace{
		ReportID:      request.RouteRequest.Extraction.InputRef.Owner.ReportID,
		QuestionIndex: request.RouteRequest.Extraction.InputRef.QuestionIndex,
		ClaimID:       result.ClaimID,
		TaskIndex:     taskIndex,
	}
	if result.QuestionBasis != nil {
		trace.BasisQuestionIndex = result.QuestionBasis.QuestionIndex
	}
	for _, identity := range result.QuestionBases {
		trace.BasisQuestionIndexes = append(trace.BasisQuestionIndexes, identity.QuestionIndex)
	}
	return trace
}

func sourceRecheckBaseDiagnostic(trace sourceRecheckTrace, stage, reason string) sourceRecheckDiagnostic {
	return sourceRecheckDiagnostic{
		ReportID:             trace.ReportID,
		QuestionIndex:        trace.QuestionIndex,
		ClaimID:              trace.ClaimID,
		TaskIndex:            trace.TaskIndex,
		Stage:                stage,
		ReasonCode:           reason,
		BasisQuestionIndex:   trace.BasisQuestionIndex,
		BasisQuestionIndexes: append([]int32(nil), trace.BasisQuestionIndexes...),
	}
}

func sourceRecheckErrorCode(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, context.Canceled):
		return "context_canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "context_deadline_exceeded"
	case errors.Is(err, d.ErrAuthorization):
		return "authorization"
	case errors.Is(err, d.ErrRequest):
		return "invalid_request"
	case errors.Is(err, d.ErrIntegrity):
		return "integrity"
	case errors.Is(err, repo.ErrNotFound):
		return "not_found"
	case errors.Is(err, repo.ErrNotReady):
		return "not_ready"
	default:
		return "execution_failed"
	}
}

func sourceRecheckEvidenceSources(sources []CodeEvidenceSource) []string {
	out := make([]string, 0, len(sources))
	for _, source := range sources {
		out = append(out, string(source))
	}
	return out
}

func sourceRecheckMismatchCode(location, source, contentHash, evidenceID bool) string {
	parts := []string{}
	if !location {
		parts = append(parts, "location")
	}
	if !source {
		parts = append(parts, "source_bytes")
	}
	if !contentHash {
		parts = append(parts, "content_hash")
	}
	if !evidenceID {
		parts = append(parts, "evidence_id")
	}
	if len(parts) == 0 {
		return "matched"
	}
	return strings.Join(parts, "_") + "_mismatch"
}

func sourceRecheckBasisDiagnostic(
	trace sourceRecheckTrace,
	basis p.IndexBuild,
	project uint64,
	version uint64,
	identity *QuestionBasisEvidenceIdentity,
	reason string,
) sourceRecheckDiagnostic {
	out := sourceRecheckBaseDiagnostic(trace, "basis_identity", reason)
	out.ActualProjectID = project
	out.ActualVersionID = version
	out.ActualBuildID = string(basis.BuildID)
	out.ActualManifestHash = string(basis.ManifestHash)
	if identity != nil {
		out.ExpectedBasisQuestionIndex = identity.QuestionIndex
		out.ExpectedBasisHash = string(identity.BasisHash)
		out.ExpectedQuestionHash = string(identity.QuestionHash)
		out.ExpectedPublicationID = identity.PublicationID
		out.ExpectedProjectID = identity.ProjectID
		out.ExpectedVersionID = identity.ProjectVersionID
		out.ExpectedBuildID = string(identity.SnapshotBuildID)
		out.ExpectedManifestHash = string(identity.SnapshotManifest)
	}
	return out
}

func sourceRecheckEvidenceDiagnostic(
	trace sourceRecheckTrace,
	stage string,
	reason string,
	sources []CodeEvidenceSource,
	evidence d.CodeEvidence,
	actual p.SourceLocation,
	raw []byte,
	computedEvidenceID string,
) sourceRecheckDiagnostic {
	out := sourceRecheckBaseDiagnostic(trace, stage, reason)
	out.EvidenceID = evidence.EvidenceID
	out.ComputedEvidenceID = computedEvidenceID
	out.EvidenceSources = sourceRecheckEvidenceSources(sources)
	out.EvidenceFileID = evidence.Location.FileID
	out.ExpectedStartLine = evidence.Location.StartLine
	out.ExpectedEndLine = evidence.Location.EndLine
	out.ActualStartLine = actual.StartLine
	out.ActualEndLine = actual.EndLine
	out.ExpectedStartByte = evidence.Location.StartByte
	out.ExpectedEndByte = evidence.Location.EndByte
	out.ActualStartByte = actual.StartByte
	out.ActualEndByte = actual.EndByte
	out.ExpectedFileHash = string(evidence.Location.FileHash)
	out.ActualFileHash = string(actual.FileHash)
	out.ExpectedContentHash = string(evidence.Location.ContentHash)
	out.ActualContentHash = string(actual.ContentHash)
	out.ComputedContentHash = string(p.HashBytes(raw))
	out.SourceBytes = len(evidence.Source)
	out.EvidenceReadBytes = len(raw)
	out.LocationMatch = actual == evidence.Location
	out.SourceMatch = string(raw) == evidence.Source
	out.ContentHashMatch = p.HashBytes(raw) == evidence.Location.ContentHash
	out.EvidenceIDMatch = computedEvidenceID == evidence.EvidenceID
	return out
}

func sourceRecheckInputRefDiagnostic(trace sourceRecheckTrace, stage, reason string) sourceRecheckDiagnostic {
	return sourceRecheckBaseDiagnostic(trace, stage, reason)
}
