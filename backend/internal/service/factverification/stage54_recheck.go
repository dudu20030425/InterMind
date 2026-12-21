package factverification

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"sort"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	d "ai-eino-interview-agent/internal/domain/coderag"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	p "ai-eino-interview-agent/internal/domain/project"
)

type codeEvidenceCheckResult struct {
	Fatal  bool
	Reason string
	Err    error
}

func (r codeEvidenceCheckResult) failed() bool { return r.Reason != "" }

type detailedCodeRAGPublicationRechecker interface {
	RecheckCodeRAGPublicationDetailed(
		context.Context,
		CodeRAGVerificationRequest,
		CodeRAGVerificationResult,
	) (CodeRAGVerificationResult, CodeRAGExecutionMetrics, []string, error)
}

// RecheckCodeRAGPublication keeps the existing metrics/error API. Callers that
// can isolate individual source failures use RecheckCodeRAGPublicationDetailed.
func (e *CodeRAGExecutor) RecheckCodeRAGPublication(
	ctx context.Context,
	request CodeRAGVerificationRequest,
	result CodeRAGVerificationResult,
) (CodeRAGExecutionMetrics, error) {
	_, metrics, _, err := e.RecheckCodeRAGPublicationDetailed(ctx, request, result)
	return metrics, err
}

// RecheckCodeRAGPublicationDetailed validates the READY snapshot, every
// participating current/previous Question Basis and every final source span
// again without rerunning retrieval.
//
// Identity, authorization, snapshot or publication failures remain fatal.
// Individual evidence span/content mismatches are returned in rejected so the
// caller can remove only those evidence items and preserve unaffected Claims.
func (e *CodeRAGExecutor) RecheckCodeRAGPublicationDetailed(
	ctx context.Context,
	request CodeRAGVerificationRequest,
	result CodeRAGVerificationResult,
) (CodeRAGVerificationResult, CodeRAGExecutionMetrics, []string, error) {
	var metrics CodeRAGExecutionMetrics
	trace := newSourceRecheckTrace(request, result, 0)
	if e == nil || ctx == nil {
		emitSourceRecheckDiagnostic(sourceRecheckInputRefDiagnostic(trace, "request", "nil_context_or_executor"))
		return result, metrics, nil, d.ErrRequest
	}
	if err := ctx.Err(); err != nil {
		emitSourceRecheckDiagnostic(sourceRecheckInputRefDiagnostic(trace, "context", sourceRecheckErrorCode(err)))
		return result, metrics, nil, err
	}
	build := e.rag.Build()
	if err := validateSnapshotBinding(request, build); err != nil {
		emitSourceRecheckDiagnostic(sourceRecheckInputRefDiagnostic(trace, "snapshot_binding", sourceRecheckErrorCode(err)))
		return result, metrics, nil, err
	}
	if err := e.rag.Recheck(ctx); err != nil {
		emitSourceRecheckDiagnostic(sourceRecheckInputRefDiagnostic(trace, "snapshot_recheck", sourceRecheckErrorCode(err)))
		return result, metrics, nil, err
	}
	metrics.SnapshotRechecks++
	if result.ClaimID != request.ClaimID || result.Method != fv.MethodCodeRAG ||
		result.ExtractionContentHash != request.RouteRequest.Requirements.ExtractionContentHash ||
		result.RequirementContentHash != request.RouteRequest.Requirements.ContentHash ||
		result.Scope.OwnerID != request.RouteRequest.PrivateProject.Project.OwnerID ||
		result.Scope.ProjectID != request.RouteRequest.PrivateProject.Project.ProjectID ||
		result.Scope.VersionID != request.RouteRequest.PrivateProject.Project.VersionID ||
		string(result.Snapshot.BuildID) != request.RouteRequest.PrivateProject.Project.SnapshotBuildID ||
		string(result.Snapshot.ManifestHash) != request.RouteRequest.PrivateProject.Project.SnapshotManifestHash {
		emitSourceRecheckDiagnostic(sourceRecheckInputRefDiagnostic(trace, "result_binding", "result_request_binding_mismatch"))
		return result, metrics, nil, d.ErrIntegrity
	}

	bases, identities, basisMetrics, err := e.recheckQuestionBases(ctx, request, result, build, trace)
	metrics.QuestionBasisReadCalls = basisMetrics.QuestionBasisReadCalls
	metrics.PublicationCheckCalls = basisMetrics.PublicationCheckCalls
	if err != nil {
		return result, metrics, nil, err
	}

	rejected := map[int]bool{}
	rejectedIDs := []string{}
	for index, item := range result.Evidence {
		metrics.ReusedEvidenceReadCount++
		if reason := validateCodeEvidenceBasisBinding(item, result.Scope, bases, identities); reason != "" {
			diag := sourceRecheckEvidenceDiagnostic(
				trace, "evidence_basis_binding", reason, item.Sources, item.Evidence,
				p.SourceLocation{}, nil, "",
			)
			emitSourceRecheckDiagnostic(diag)
			rejected[index] = true
			if item.Evidence.EvidenceID != "" {
				rejectedIDs = append(rejectedIDs, item.Evidence.EvidenceID)
			}
			continue
		}
		check := e.recheckCodeEvidence(ctx, result.Scope, item.Evidence, item.Sources, trace)
		if !check.failed() {
			continue
		}
		if check.Fatal {
			if check.Err == nil {
				check.Err = d.ErrIntegrity
			}
			return result, metrics, rejectedIDs, check.Err
		}
		rejected[index] = true
		if item.Evidence.EvidenceID != "" {
			rejectedIDs = append(rejectedIDs, item.Evidence.EvidenceID)
		}
	}
	if len(rejected) == 0 {
		return result, metrics, []string{}, nil
	}
	sanitized := sanitizeCodeRAGRecheckResult(
		result, rejected, request.RouteRequest.Extraction.InputRef.QuestionIndex,
	)
	sort.Strings(rejectedIDs)
	rejectedIDs = slices.Compact(rejectedIDs)
	return sanitized, metrics, rejectedIDs, nil
}

func (e *CodeRAGExecutor) recheckQuestionBases(
	ctx context.Context,
	request CodeRAGVerificationRequest,
	result CodeRAGVerificationResult,
	build p.IndexBuild,
	trace sourceRecheckTrace,
) (map[int32]plan.QuestionBasis, map[int32]QuestionBasisEvidenceIdentity, CodeRAGExecutionMetrics, error) {
	var metrics CodeRAGExecutionMetrics
	bases := map[int32]plan.QuestionBasis{}
	identities := map[int32]QuestionBasisEvidenceIdentity{}
	if len(result.QuestionBases) == 0 && result.QuestionBasis == nil {
		return bases, identities, metrics, nil
	}
	listed := append([]QuestionBasisEvidenceIdentity(nil), result.QuestionBases...)
	if len(listed) == 0 {
		listed = append(listed, *result.QuestionBasis)
	}
	if result.QuestionBasis == nil || !containsBasisIdentity(listed, *result.QuestionBasis) {
		emitSourceRecheckDiagnostic(sourceRecheckInputRefDiagnostic(
			trace, "basis_identity", "primary_question_basis_not_listed",
		))
		return bases, identities, metrics, d.ErrIntegrity
	}
	currentIndex := request.RouteRequest.Extraction.InputRef.QuestionIndex
	seen := map[int32]bool{}
	for _, identity := range listed {
		if seen[identity.QuestionIndex] ||
			(identity.QuestionIndex != currentIndex && identity.QuestionIndex != currentIndex-1) ||
			identity.QuestionIndex == currentIndex-1 && currentIndex <= 1 {
			emitSourceRecheckDiagnostic(sourceRecheckInputRefDiagnostic(
				trace, "basis_identity", "question_basis_index_not_allowed",
			))
			return bases, identities, metrics, d.ErrIntegrity
		}
		seen[identity.QuestionIndex] = true
	}

	cached := map[int32]plan.QuestionBasis{}
	load := func(index int32) (plan.QuestionBasis, error) {
		if basis, ok := cached[index]; ok {
			return basis, nil
		}
		metrics.QuestionBasisReadCalls++
		basis, err := e.basis.GetQuestionBasis(ctx, request.Scope, index)
		if err != nil {
			diag := sourceRecheckBaseDiagnostic(trace, "basis_read", sourceRecheckErrorCode(err))
			diag.ActualBasisQuestionIndex = index
			emitSourceRecheckDiagnostic(diag)
			return plan.QuestionBasis{}, evidenceReadError(ctx, err)
		}
		if basis.Validate() != nil || basis.Scope != request.Scope ||
			basis.ProjectID != result.Scope.ProjectID ||
			basis.ProjectVersionID != result.Scope.VersionID ||
			basis.SnapshotBuildID != build.BuildID ||
			basis.SnapshotManifest != build.ManifestHash {
			diag := sourceRecheckBaseDiagnostic(trace, "basis_identity", "question_basis_base_identity_mismatch")
			diag.ActualBasisQuestionIndex = basis.QuestionIndex
			diag.ActualBasisHash = string(basis.BasisHash)
			diag.ActualQuestionHash = string(basis.QuestionHash)
			diag.ActualProjectID = basis.ProjectID
			diag.ActualVersionID = basis.ProjectVersionID
			diag.ActualBuildID = string(basis.SnapshotBuildID)
			diag.ActualManifestHash = string(basis.SnapshotManifest)
			emitSourceRecheckDiagnostic(diag)
			return plan.QuestionBasis{}, d.ErrIntegrity
		}
		if basis.Publication == nil || basis.Publication.Validate(basis) != nil {
			diag := sourceRecheckBaseDiagnostic(trace, "basis_publication", "question_basis_publication_mismatch")
			diag.ActualBasisQuestionIndex = basis.QuestionIndex
			emitSourceRecheckDiagnostic(diag)
			return plan.QuestionBasis{}, d.ErrIntegrity
		}
		metrics.PublicationCheckCalls++
		if err := e.basis.CheckQuestionBasisPublication(
			ctx, request.Scope, basis.QuestionIndex, *basis.Publication,
		); err != nil {
			diag := sourceRecheckBaseDiagnostic(
				trace, "basis_publication",
				"question_basis_publication_check_"+sourceRecheckErrorCode(err),
			)
			diag.ActualBasisQuestionIndex = basis.QuestionIndex
			emitSourceRecheckDiagnostic(diag)
			return plan.QuestionBasis{}, evidenceReadError(ctx, err)
		}
		cached[index] = basis
		return basis, nil
	}

	var currentBasis plan.QuestionBasis
	currentLoaded := false
	currentBasis, err := load(currentIndex)
	if err != nil {
		return bases, identities, metrics, err
	}
	if currentBasis.QuestionText != request.QuestionText {
		diag := sourceRecheckBaseDiagnostic(trace, "basis_identity", "current_question_text_mismatch")
		diag.ActualBasisQuestionIndex = currentBasis.QuestionIndex
		emitSourceRecheckDiagnostic(diag)
		return bases, identities, metrics, d.ErrIntegrity
	}
	currentLoaded = true

	for _, identity := range listed {
		basis, err := load(identity.QuestionIndex)
		if err != nil {
			return bases, identities, metrics, err
		}
		if !basisIdentityMatches(basis, identity) {
			diag := sourceRecheckBasisDiagnostic(
				trace, build, basis.ProjectID, basis.ProjectVersionID, &identity,
				"question_basis_identity_mismatch",
			)
			diag.ActualBasisQuestionIndex = basis.QuestionIndex
			diag.ActualBasisHash = string(basis.BasisHash)
			diag.ActualQuestionHash = string(basis.QuestionHash)
			if basis.Publication != nil {
				diag.ActualPublicationID = basis.Publication.PublicationID
			}
			emitSourceRecheckDiagnostic(diag)
			return bases, identities, metrics, d.ErrIntegrity
		}
		if identity.QuestionIndex == currentIndex {
			if basis.QuestionText != request.QuestionText {
				diag := sourceRecheckBasisDiagnostic(
					trace, build, basis.ProjectID, basis.ProjectVersionID, &identity,
					"current_question_text_mismatch",
				)
				emitSourceRecheckDiagnostic(diag)
				return bases, identities, metrics, d.ErrIntegrity
			}
		} else if !currentLoaded ||
			currentBasis.QuestionPlan.TopicID == "" ||
			basis.QuestionPlan.TopicID != currentBasis.QuestionPlan.TopicID {
			diag := sourceRecheckBasisDiagnostic(
				trace, build, basis.ProjectID, basis.ProjectVersionID, &identity,
				"previous_basis_topic_binding_mismatch",
			)
			diag.ActualBasisQuestionIndex = basis.QuestionIndex
			emitSourceRecheckDiagnostic(diag)
			return bases, identities, metrics, d.ErrIntegrity
		}
		if basis.Publication.PublicationID != identity.PublicationID ||
			basis.Publication.EventID != identity.PublicationEvent {
			diag := sourceRecheckBasisDiagnostic(
				trace, build, basis.ProjectID, basis.ProjectVersionID, &identity,
				"question_basis_publication_mismatch",
			)
			diag.ActualBasisQuestionIndex = basis.QuestionIndex
			if basis.Publication != nil {
				diag.ActualPublicationID = basis.Publication.PublicationID
			}
			emitSourceRecheckDiagnostic(diag)
			return bases, identities, metrics, d.ErrIntegrity
		}
		bases[identity.QuestionIndex] = basis
		identities[identity.QuestionIndex] = identity
	}
	return bases, identities, metrics, nil
}

func containsBasisIdentity(values []QuestionBasisEvidenceIdentity, target QuestionBasisEvidenceIdentity) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func basisIdentityMatches(basis plan.QuestionBasis, identity QuestionBasisEvidenceIdentity) bool {
	return basis.QuestionIndex == identity.QuestionIndex &&
		basis.BasisHash == identity.BasisHash &&
		basis.QuestionHash == identity.QuestionHash &&
		basis.ProjectID == identity.ProjectID &&
		basis.ProjectVersionID == identity.ProjectVersionID &&
		basis.SnapshotBuildID == identity.SnapshotBuildID &&
		basis.SnapshotManifest == identity.SnapshotManifest
}

func validateCodeEvidenceBasisBinding(
	item ClaimCodeEvidence,
	scope p.Scope,
	bases map[int32]plan.QuestionBasis,
	identities map[int32]QuestionBasisEvidenceIdentity,
) string {
	if !slices.Contains(item.Sources, EvidenceFromQuestionBasis) {
		return ""
	}
	indexes := append([]int32(nil), item.BasisQuestionIndexes...)
	if len(indexes) == 0 {
		for index, basis := range bases {
			if basisContainsMatchingEvidence(basis, scope, item.Evidence) {
				indexes = append(indexes, index)
			}
		}
		sort.Slice(indexes, func(i, j int) bool { return indexes[i] < indexes[j] })
	}
	if len(indexes) == 0 {
		return "basis_reference_missing"
	}
	for _, index := range indexes {
		basis, loaded := bases[index]
		if !loaded {
			return "basis_identity_missing"
		}
		if _, exists := identities[index]; !exists {
			return "basis_identity_missing"
		}
		ref, found := basisEvidenceRefByID(basis, item.Evidence.EvidenceID)
		if !found {
			return "basis_evidence_id_missing"
		}
		if reason := basisEvidenceRefMismatch(ref, scope, item.Evidence); reason != "" {
			return reason
		}
	}
	return ""
}

func basisContainsMatchingEvidence(basis plan.QuestionBasis, scope p.Scope, evidence d.CodeEvidence) bool {
	ref, found := basisEvidenceRefByID(basis, evidence.EvidenceID)
	return found && basisEvidenceRefMismatch(ref, scope, evidence) == ""
}

func basisEvidenceRefByID(basis plan.QuestionBasis, evidenceID string) (plan.EvidenceRef, bool) {
	for _, ref := range basis.EvidenceRefs {
		if ref.EvidenceID == evidenceID {
			return ref, true
		}
	}
	return plan.EvidenceRef{}, false
}

func basisEvidenceRefMismatch(ref plan.EvidenceRef, scope p.Scope, evidence d.CodeEvidence) string {
	loc := evidence.Location
	switch {
	case ref.EvidenceID != evidence.EvidenceID:
		return "basis_reference_evidence_id_mismatch"
	case ref.VersionID != scope.VersionID || loc.VersionID != scope.VersionID:
		return "basis_reference_version_mismatch"
	case ref.FileID != loc.FileID:
		return "basis_reference_file_id_mismatch"
	case ref.Path != loc.Path:
		return "basis_reference_path_mismatch"
	case ref.FileHash != loc.FileHash:
		return "basis_reference_file_hash_mismatch"
	case ref.ContentHash != loc.ContentHash:
		return "basis_reference_content_hash_mismatch"
	case ref.StartLine != loc.StartLine || ref.EndLine != loc.EndLine:
		return "basis_reference_line_mismatch"
	case ref.StartByte != loc.StartByte || ref.EndByte != loc.EndByte:
		return "basis_reference_byte_mismatch"
	case ref.ChunkID != evidence.ChunkID:
		return "basis_reference_chunk_mismatch"
	default:
		return ""
	}
}

func (e *CodeRAGExecutor) recheckCodeEvidence(
	ctx context.Context,
	scope p.Scope,
	evidence d.CodeEvidence,
	sources []CodeEvidenceSource,
	trace sourceRecheckTrace,
) codeEvidenceCheckResult {
	loc := evidence.Location
	span := p.ByteSpan{StartByte: loc.StartByte, EndByte: loc.EndByte}
	var current p.SourceLocation
	var raw []byte
	var err error
	if evidence.ChunkID != "" {
		current, raw, err = e.source.ReadReadyChunkSource(ctx, scope, evidence.ChunkID)
	} else {
		var file p.ProjectFile
		file, err = e.source.GetFile(ctx, scope, loc.FileID)
		if err == nil {
			switch {
			case file.VersionID != scope.VersionID:
				err = fmt.Errorf("%w: file version mismatch", d.ErrIntegrity)
			case file.FileID != loc.FileID:
				err = fmt.Errorf("%w: file identity mismatch", d.ErrIntegrity)
			case file.Path != loc.Path:
				err = fmt.Errorf("%w: file path mismatch", d.ErrIntegrity)
			case file.ContentHash == nil || *file.ContentHash != loc.FileHash:
				err = fmt.Errorf("%w: file hash mismatch", d.ErrIntegrity)
			default:
				current, raw, err = p.NewLineIndex(file.RawContent).LocateVerifiedSpan(file, span)
			}
		}
	}
	if err != nil {
		diag := sourceRecheckEvidenceDiagnostic(
			trace, "evidence_read", sourceRecheckErrorCode(err), sources, evidence,
			current, raw, "",
		)
		emitSourceRecheckDiagnostic(diag)
		return codeEvidenceCheckResult{Fatal: true, Reason: sourceRecheckErrorCode(err), Err: evidenceReadError(ctx, err)}
	}
	computedEvidenceID := d.SourceEvidenceID(scope, current)
	locationMatch := current == loc
	sourceMatch := bytes.Equal(raw, []byte(evidence.Source))
	contentHashMatch := p.HashBytes(raw) == loc.ContentHash
	evidenceIDMatch := computedEvidenceID == evidence.EvidenceID
	if !locationMatch || !sourceMatch || !contentHashMatch || !evidenceIDMatch {
		reason := sourceRecheckMismatchCode(locationMatch, sourceMatch, contentHashMatch, evidenceIDMatch)
		diag := sourceRecheckEvidenceDiagnostic(
			trace, "evidence_verify", reason, sources, evidence, current, raw, computedEvidenceID,
		)
		emitSourceRecheckDiagnostic(diag)
		return codeEvidenceCheckResult{Fatal: false, Reason: reason, Err: d.ErrIntegrity}
	}
	return codeEvidenceCheckResult{}
}

func sanitizeCodeRAGRecheckResult(
	result CodeRAGVerificationResult,
	rejected map[int]bool,
	currentQuestionIndex int32,
) CodeRAGVerificationResult {
	filtered := make([]ClaimCodeEvidence, 0, len(result.Evidence))
	for index, item := range result.Evidence {
		if rejected[index] {
			continue
		}
		filtered = append(filtered, item)
	}
	out := result
	out.Evidence = filtered

	usedBasis := map[int32]bool{}
	for _, item := range filtered {
		for _, index := range item.BasisQuestionIndexes {
			usedBasis[index] = true
		}
	}
	sourceIdentities := result.QuestionBases
	if len(sourceIdentities) == 0 && result.QuestionBasis != nil {
		sourceIdentities = []QuestionBasisEvidenceIdentity{*result.QuestionBasis}
	}
	keptIdentities := []QuestionBasisEvidenceIdentity{}
	for _, identity := range sourceIdentities {
		if usedBasis[identity.QuestionIndex] {
			keptIdentities = append(keptIdentities, identity)
		}
	}
	out.QuestionBases = keptIdentities
	out.QuestionBasis = nil
	if len(keptIdentities) > 0 {
		primary := keptIdentities[0]
		out.QuestionBasis = &primary
	}

	required := append([]d.EvidenceRole(nil), result.Coverage.RequiredRoles...)
	coverage := claimCoverage(required, filtered)
	coverage.Gaps = sortedUnique(append(coverage.Gaps, result.Coverage.Gaps...))
	coverage.Gaps = sortedUnique(append(coverage.Gaps, "source_recheck_excluded"))
	out.Coverage = coverage
	switch {
	case len(filtered) == 0:
		out.Status = d.NoMatch
	case len(coverage.MissingRoles) > 0 || len(coverage.Gaps) > 1:
		out.Status = d.Partial
	default:
		out.Status = result.Status
	}

	reused := 0
	reusedIDs := []string{}
	previousReuse := 0
	sourceBytes := 0
	for _, item := range filtered {
		sourceBytes += len(item.Evidence.Source)
		if slices.Contains(item.Sources, EvidenceFromQuestionBasis) {
			reused++
			reusedIDs = append(reusedIDs, item.Evidence.EvidenceID)
		}
		if slices.Contains(item.BasisQuestionIndexes, currentQuestionIndex-1) {
			previousReuse++
		}
	}
	sort.Strings(reusedIDs)
	out.Metrics.FinalEvidenceCount = len(filtered)
	out.Metrics.SourceBytes = sourceBytes
	out.Metrics.ContextBytes = claimEvidenceBytes(filtered)
	out.Metrics.ReusedEvidenceCount = reused
	out.Metrics.ReusedEvidenceIDs = slices.Compact(reusedIDs)
	out.Metrics.PreviousBasisReuseCount = previousReuse
	out.Metrics.BasisReusedWithoutSearch = out.Metrics.LogicalCodeRAGCalls == 0 &&
		reused > 0 && len(coverage.MissingRoles) == 0
	return out
}
