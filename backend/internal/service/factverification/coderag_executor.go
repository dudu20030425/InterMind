package factverification

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	fact "ai-eino-interview-agent/chatApp/agent_service/fact"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	d "ai-eino-interview-agent/internal/domain/coderag"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	p "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
)

const (
	CodeRAGVerificationProtocol = "fact-code-rag-verification/v1"
	CodeRAGQueryProtocol        = "fact-code-rag-query/v1"
)

type CodeEvidenceSource string

const (
	EvidenceFromQuestionBasis CodeEvidenceSource = "question_basis"
	EvidenceFromNewCodeRAG    CodeEvidenceSource = "new_code_rag"
)

// VerificationRAG adapts one trusted READY snapshot and an existing Stage3
// HybridRetriever. The adapter keeps this package testable without exposing a
// second retrieval implementation.
type VerificationRAG interface {
	Build() p.IndexBuild
	Recheck(context.Context) error
	RetrieveEvidence(context.Context, d.CodeSearchRequest, rag.EvidenceOptions) (rag.EvidenceResult, error)
}

type Stage3VerificationRAG struct {
	retriever *rag.HybridRetriever
	snapshot  rag.Snapshot
}

func NewStage3VerificationRAG(retriever *rag.HybridRetriever, snapshot rag.Snapshot) (Stage3VerificationRAG, error) {
	if retriever == nil || snapshot.Build().Scope == (p.Scope{}) {
		return Stage3VerificationRAG{}, d.ErrRequest
	}
	return Stage3VerificationRAG{retriever: retriever, snapshot: snapshot}, nil
}

func (s Stage3VerificationRAG) Build() p.IndexBuild { return s.snapshot.Build() }
func (s Stage3VerificationRAG) Recheck(ctx context.Context) error {
	return s.snapshot.Recheck(ctx)
}
func (s Stage3VerificationRAG) RetrieveEvidence(ctx context.Context, q d.CodeSearchRequest, opts rag.EvidenceOptions) (rag.EvidenceResult, error) {
	return s.retriever.RetrieveEvidence(ctx, s.snapshot, q, opts)
}

type QuestionBasisReader interface {
	GetQuestionBasis(context.Context, ip.Scope, int32) (plan.QuestionBasis, error)
	CheckQuestionBasisPublication(context.Context, ip.Scope, int32, plan.PublicationBinding) error
}

type ProjectEvidenceSource interface {
	GetFile(context.Context, p.Scope, uint64) (p.ProjectFile, error)
	ReadReadyChunkSource(context.Context, p.Scope, string) (p.SourceLocation, []byte, error)
}

type CodeRAGExecutor struct {
	basis   QuestionBasisReader
	source  ProjectEvidenceSource
	rag     VerificationRAG
	options rag.EvidenceOptions
}

func NewCodeRAGExecutor(basis QuestionBasisReader, source ProjectEvidenceSource, retriever VerificationRAG, options rag.EvidenceOptions) (*CodeRAGExecutor, error) {
	if basis == nil || source == nil || retriever == nil || options.TokenLimit < 0 || options.TokenLimit > 0 && options.CountTokens == nil {
		return nil, d.ErrRequest
	}
	return &CodeRAGExecutor{basis: basis, source: source, rag: retriever, options: options}, nil
}

type CodeRAGVerificationRequest struct {
	Scope        ip.Scope
	QuestionText string
	ClaimID      string
	Answer       string
	RouteRequest fact.VerificationRouteRequestV2
	Routes       fact.VerificationRouteCandidatesV2
	Budget       d.SearchBudget
}

type QuestionBasisEvidenceIdentity struct {
	BasisHash        p.Hash `json:"basis_hash"`
	QuestionHash     p.Hash `json:"question_hash"`
	QuestionIndex    int32  `json:"question_index"`
	ProjectID        uint64 `json:"project_id"`
	ProjectVersionID uint64 `json:"project_version_id"`
	SnapshotBuildID  p.Hash `json:"snapshot_build_id"`
	SnapshotManifest p.Hash `json:"snapshot_manifest_hash"`
	PublicationID    uint64 `json:"publication_id"`
	PublicationEvent string `json:"publication_event_id"`
}

type ClaimCodeEvidence struct {
	Evidence             d.CodeEvidence       `json:"evidence"`
	Sources              []CodeEvidenceSource `json:"sources"`
	Roles                []d.EvidenceRole     `json:"roles"`
	BasisQuestionIndexes []int32              `json:"basis_question_indexes,omitempty"`
}

type ClaimEvidenceCoverage struct {
	RequiredRoles []d.EvidenceRole            `json:"required_roles"`
	FoundRoles    []d.EvidenceRole            `json:"found_roles"`
	MissingRoles  []d.EvidenceRole            `json:"missing_roles"`
	ByRole        map[d.EvidenceRole][]string `json:"by_role"`
	Gaps          []string                    `json:"gaps"`
}

type CodeRAGExecutionMetrics struct {
	QuestionBasisReadCalls   int                 `json:"question_basis_read_calls"`
	PublicationCheckCalls    int                 `json:"publication_check_calls"`
	SnapshotRechecks         int                 `json:"snapshot_rechecks"`
	BasisAssessmentPoints    int                 `json:"basis_assessment_points"`
	BasisRelevantPoints      int                 `json:"basis_relevant_points"`
	BasisEvidenceCandidates  int                 `json:"basis_evidence_candidates"`
	PreviousBasisReuseCount  int                 `json:"previous_basis_reuse_count"`
	ReusedEvidenceReadCount  int                 `json:"reused_evidence_read_count"`
	ReusedEvidenceCount      int                 `json:"reused_evidence_count"`
	ReusedEvidenceIDs        []string            `json:"reused_evidence_ids"`
	BasisSourceReadbackCalls int                 `json:"basis_source_readback_calls"`
	LogicalCodeRAGCalls      int                 `json:"logical_code_rag_calls"`
	CandidatesBeforeDedup    int                 `json:"candidates_before_dedup"`
	CandidatesAfterDedup     int                 `json:"candidates_after_dedup"`
	DuplicateEvidenceItems   int                 `json:"duplicate_evidence_items"`
	BasisReusedWithoutSearch bool                `json:"basis_reused_without_search"`
	BudgetFilteredEvidence   int                 `json:"budget_filtered_evidence"`
	FinalEvidenceCount       int                 `json:"final_evidence_count"`
	SourceBytes              int                 `json:"source_bytes"`
	ContextBytes             int                 `json:"context_bytes"`
	Tokenizer                d.TokenState        `json:"tokenizer_state"`
	TokenCount               int                 `json:"token_count"`
	TokenLimit               int                 `json:"token_limit"`
	ChatModelCalls           int                 `json:"chat_model_calls"`
	EmbeddingCalls           int                 `json:"embedding_calls"`
	MilvusSearchCalls        int                 `json:"milvus_search_calls"`
	KeywordLaneCalls         int                 `json:"keyword_lane_calls"`
	SymbolLaneCalls          int                 `json:"symbol_lane_calls"`
	Hybrid                   rag.HybridMetrics   `json:"hybrid_metrics"`
	Evidence                 rag.EvidenceMetrics `json:"evidence_metrics"`
	TotalTime                time.Duration       `json:"total_time"`
}

type CodeRAGVerificationResult struct {
	Protocol               string                          `json:"protocol"`
	ClaimID                string                          `json:"claim_id"`
	QueryID                string                          `json:"query_id"`
	Purpose                d.Purpose                       `json:"purpose"`
	ClaimText              string                          `json:"claim_text"`
	InputRef               fv.InputRef                     `json:"input_ref"`
	ExtractionContentHash  string                          `json:"extraction_content_hash"`
	RequirementContentHash string                          `json:"requirement_content_hash"`
	Method                 fv.VerificationMethod           `json:"method"`
	Scope                  p.Scope                         `json:"scope"`
	Snapshot               p.IndexBuild                    `json:"snapshot"`
	RequiredDomains        []fv.EvidenceDomain             `json:"required_domains"`
	QuestionBasis          *QuestionBasisEvidenceIdentity  `json:"question_basis,omitempty"`
	QuestionBases          []QuestionBasisEvidenceIdentity `json:"question_bases,omitempty"`
	Status                 d.Status                        `json:"status"`
	Evidence               []ClaimCodeEvidence             `json:"evidence"`
	Coverage               ClaimEvidenceCoverage           `json:"coverage"`
	Metrics                CodeRAGExecutionMetrics         `json:"metrics"`
}

func containsMethod(methods []fv.VerificationMethod, want fv.VerificationMethod) bool {
	return slices.Contains(methods, want)
}

func (e *CodeRAGExecutor) Run(ctx context.Context, request CodeRAGVerificationRequest) (out CodeRAGVerificationResult, err error) {
	started := time.Now()
	defer func() { out.Metrics.TotalTime = time.Since(started) }()
	if ctx == nil || e == nil || e.basis == nil || e.source == nil || e.rag == nil {
		return out, d.ErrRequest
	}
	if err = ctx.Err(); err != nil {
		return out, err
	}
	if request.Scope.UserID == 0 || request.Scope.ReportID == 0 || strings.TrimSpace(request.Scope.SessionID) == "" ||
		strings.TrimSpace(request.QuestionText) == "" || strings.TrimSpace(request.Answer) == "" {
		return out, d.ErrRequest
	}
	if _, err = verificationRequestBudget(request); err != nil {
		return out, err
	}
	if err = request.RouteRequest.Requirements.Validate(request.Answer, request.RouteRequest.Extraction); err != nil {
		return out, d.ErrRequest
	}
	if err = request.Routes.Validate(request.Answer, request.RouteRequest); err != nil {
		return out, d.ErrRequest
	}
	entry, requirement, candidate, err := authorizedCodeRAGCandidate(request)
	if err != nil {
		return out, fmt.Errorf("code rag candidate: %w", err)
	}
	build := e.rag.Build()
	if err = validateSnapshotBinding(request, build); err != nil {
		return out, fmt.Errorf("code rag snapshot: %w", err)
	}
	if err = e.rag.Recheck(ctx); err != nil {
		return out, fmt.Errorf("code rag snapshot recheck: %w", err)
	}
	out.Metrics.SnapshotRechecks++

	scope := p.Scope{OwnerID: request.Scope.UserID, ProjectID: build.Scope.ProjectID, VersionID: build.Scope.VersionID}
	currentBasis, err := e.readQuestionBasisEvidence(ctx, request, entry.Claim, scope, build)
	if err != nil {
		return out, fmt.Errorf("code rag question basis: %w", err)
	}
	out.Metrics.QuestionBasisReadCalls = currentBasis.BasisReadCalls
	out.Metrics.PublicationCheckCalls = currentBasis.PublicationCheckCalls
	out.Metrics.BasisSourceReadbackCalls = currentBasis.SourceReadbacks
	out.Metrics.BasisAssessmentPoints = currentBasis.BasisPointCount
	out.Metrics.BasisRelevantPoints = currentBasis.RelevantPointCount
	out.Metrics.BasisEvidenceCandidates = currentBasis.CandidateEvidenceCount
	reused := currentBasis.Evidence
	currentEvidenceIDs := evidenceIDs(reused)
	currentIdentity := currentBasis.Identity
	requiredRoles := requiredCodeEvidenceRoles(entry.Claim)
	query, err := buildVerificationSearchRequest(request, entry.Claim, build, nil)
	if err != nil {
		return out, err
	}
	reuseSelection, err := selectFinalEvidence(ctx, reused, requiredRoles, query.Budget, e.options)
	if err != nil {
		return out, err
	}
	previousEvidenceIDs := []string{}
	previousIdentity := (*QuestionBasisEvidenceIdentity)(nil)
	if len(reuseSelection.Coverage.MissingRoles) > 0 &&
		currentBasis.PublicationBindingChecked && currentBasis.Basis.QuestionIndex > 1 {
		previousBasis, previousErr := e.readPreviousTopicBasisEvidence(
			ctx, request, entry.Claim, scope, build, currentBasis.Basis,
		)
		if previousErr != nil {
			return out, fmt.Errorf("code rag previous topic basis: %w", previousErr)
		}
		out.Metrics.QuestionBasisReadCalls += previousBasis.BasisReadCalls
		out.Metrics.PublicationCheckCalls += previousBasis.PublicationCheckCalls
		out.Metrics.BasisSourceReadbackCalls += previousBasis.SourceReadbacks
		out.Metrics.BasisAssessmentPoints += previousBasis.BasisPointCount
		out.Metrics.BasisRelevantPoints += previousBasis.RelevantPointCount
		out.Metrics.BasisEvidenceCandidates += previousBasis.CandidateEvidenceCount
		if len(previousBasis.Evidence) > 0 {
			previousEvidenceIDs = evidenceIDs(previousBasis.Evidence)
			previousIdentity = previousBasis.Identity
			mergedReuse, _, mergeErr := mergeEvidenceLists(reused, previousBasis.Evidence)
			if mergeErr != nil {
				return out, mergeErr
			}
			reused = mergedReuse
			reuseSelection, err = selectFinalEvidence(ctx, reused, requiredRoles, query.Budget, e.options)
			if err != nil {
				return out, err
			}
		}
	}
	out.Metrics.ReusedEvidenceReadCount = len(reused)
	priorIDs := evidenceIDs(reuseSelection.Evidence)
	query, err = buildVerificationSearchRequest(request, entry.Claim, build, priorIDs)
	if err != nil {
		return out, err
	}
	retrievalPartial := false
	retrievalGaps := []string{}
	newEvidence := []ClaimCodeEvidence{}
	if len(reuseSelection.Coverage.MissingRoles) > 0 {
		if err = e.rag.Recheck(ctx); err != nil {
			return out, err
		}
		out.Metrics.SnapshotRechecks++
		out.Metrics.LogicalCodeRAGCalls = 1
		retrieved, retrievalErr := e.rag.RetrieveEvidence(ctx, query, e.options)
		out.Metrics.Hybrid = retrieved.HybridMetrics
		out.Metrics.Evidence = retrieved.Metrics
		out.Metrics.EmbeddingCalls = retrieved.HybridMetrics.EmbeddingCalls
		out.Metrics.MilvusSearchCalls = retrieved.HybridMetrics.SearchCalls
		out.Metrics.Tokenizer = retrieved.Tokens.State
		for _, lane := range retrieved.Lanes {
			if !lane.Started {
				continue
			}
			switch lane.Name {
			case "keyword":
				out.Metrics.KeywordLaneCalls++
			case "symbol":
				out.Metrics.SymbolLaneCalls++
			}
		}
		if retrievalErr != nil {
			return out, retrievalErr
		}
		if err = validateRetrieval(request, query, entry.Claim, build, retrieved); err != nil {
			return out, fmt.Errorf("code rag retrieval identity: %w", err)
		}
		retrievalPartial = retrieved.Status == d.Partial
		retrievalGaps = append(retrievalGaps, retrieved.Coverage.Gaps...)
		for _, evidence := range retrieved.Evidence {
			roles := rolesForEvidence(evidence.EvidenceID, retrieved.Coverage.ByRole)
			newEvidence = append(newEvidence, ClaimCodeEvidence{Evidence: evidence, Sources: []CodeEvidenceSource{EvidenceFromNewCodeRAG}, Roles: roles})
		}
	}
	candidatesBeforeDedup := len(reused) + len(newEvidence)
	merged, _, err := mergeEvidenceLists(reused, newEvidence)
	if err != nil {
		return out, err
	}
	finalSelection, err := selectFinalEvidence(ctx, merged, requiredRoles, query.Budget, e.options)
	if err != nil {
		return out, err
	}
	if err = e.rag.Recheck(ctx); err != nil {
		return out, err
	}
	out.Metrics.SnapshotRechecks++
	evidence := finalSelection.Evidence
	coverage := finalSelection.Coverage
	for _, gap := range retrievalGaps {
		if !slices.Contains(coverage.Gaps, gap) {
			coverage.Gaps = append(coverage.Gaps, gap)
		}
	}
	for _, item := range evidence {
		out.Metrics.SourceBytes += len(item.Evidence.Source)
		if slices.Contains(item.Sources, EvidenceFromQuestionBasis) {
			out.Metrics.ReusedEvidenceCount++
			out.Metrics.ReusedEvidenceIDs = append(out.Metrics.ReusedEvidenceIDs, item.Evidence.EvidenceID)
		}
		if slices.Contains(previousEvidenceIDs, item.Evidence.EvidenceID) {
			out.Metrics.PreviousBasisReuseCount++
		}
	}
	out.Metrics.CandidatesBeforeDedup = candidatesBeforeDedup
	out.Metrics.CandidatesAfterDedup = len(merged)
	sort.Strings(out.Metrics.ReusedEvidenceIDs)
	out.Metrics.ReusedEvidenceIDs = slices.Compact(out.Metrics.ReusedEvidenceIDs)
	out.Metrics.DuplicateEvidenceItems = candidatesBeforeDedup - len(merged)
	out.Metrics.BasisReusedWithoutSearch = out.Metrics.LogicalCodeRAGCalls == 0 &&
		out.Metrics.ReusedEvidenceCount > 0 && len(coverage.MissingRoles) == 0
	out.Metrics.BudgetFilteredEvidence = finalSelection.BudgetFiltered
	out.Metrics.FinalEvidenceCount = len(evidence)
	out.Metrics.ContextBytes = claimEvidenceBytes(evidence)
	out.Metrics.Tokenizer = finalSelection.Tokens.State
	out.Metrics.TokenCount = finalSelection.Tokens.Count
	out.Metrics.TokenLimit = finalSelection.Tokens.Limit
	budgetLimited := finalSelection.BudgetFiltered > 0
	status := d.Found
	switch {
	case len(evidence) == 0 && (budgetLimited || retrievalPartial):
		status = d.Partial
	case len(evidence) == 0:
		status = d.NoMatch
	case len(coverage.MissingRoles) > 0 || budgetLimited || retrievalPartial:
		status = d.Partial
	}
	basisIdentities := make([]QuestionBasisEvidenceIdentity, 0, 2)
	if currentIdentity != nil && evidenceContainsAnyID(evidence, currentEvidenceIDs) {
		basisIdentities = append(basisIdentities, *currentIdentity)
	}
	if previousIdentity != nil && evidenceContainsAnyID(evidence, previousEvidenceIDs) {
		basisIdentities = append(basisIdentities, *previousIdentity)
	}
	var basisIdentity *QuestionBasisEvidenceIdentity
	if len(basisIdentities) > 0 {
		primary := basisIdentities[0]
		basisIdentity = &primary
	} else {
		basisIdentity = nil
	}
	out = CodeRAGVerificationResult{
		Protocol: CodeRAGVerificationProtocol, ClaimID: entry.Claim.ClaimID,
		QueryID:                query.QueryID,
		Purpose:                query.Purpose,
		ClaimText:              query.Claim,
		InputRef:               request.RouteRequest.Extraction.InputRef,
		ExtractionContentHash:  request.RouteRequest.Requirements.ExtractionContentHash,
		RequirementContentHash: request.RouteRequest.Requirements.ContentHash,
		Method:                 fv.MethodCodeRAG, Scope: scope, Snapshot: build,
		RequiredDomains: slices.Clone(requirement.EvidenceDomains),
		QuestionBasis:   basisIdentity, QuestionBases: basisIdentities, Evidence: evidence, Coverage: coverage,
		Metrics: out.Metrics,
	}
	out.Status = status
	if out.Status == d.NoMatch {
		out.Evidence = []ClaimCodeEvidence{}
		out.QuestionBasis = nil
		out.QuestionBases = []QuestionBasisEvidenceIdentity{}
	}
	if candidate.ClaimID == "" || candidate.Scope != requirement.Scope {
		return CodeRAGVerificationResult{}, d.ErrIntegrity
	}
	return out, nil
}

func authorizedCodeRAGCandidate(request CodeRAGVerificationRequest) (fv.ExtractionEntry, fv.ClaimVerificationRequirement, fact.ClaimVerificationCandidateV2, error) {
	index := -1
	for i, candidate := range request.Routes.Candidates {
		if candidate.ClaimID != request.ClaimID {
			continue
		}
		if index >= 0 {
			return fv.ExtractionEntry{}, fv.ClaimVerificationRequirement{}, fact.ClaimVerificationCandidateV2{}, d.ErrIntegrity
		}
		index = i
	}
	if index < 0 || index >= len(request.RouteRequest.Extraction.Entries) || index >= len(request.RouteRequest.Requirements.Requirements) {
		return fv.ExtractionEntry{}, fv.ClaimVerificationRequirement{}, fact.ClaimVerificationCandidateV2{}, d.ErrRequest
	}
	candidate := request.Routes.Candidates[index]
	entry := request.RouteRequest.Extraction.Entries[index]
	requirement := request.RouteRequest.Requirements.Requirements[index]
	if candidate.ClaimID != entry.Claim.ClaimID || candidate.Scope != requirement.Scope ||
		candidate.Disposition != fact.VerificationCandidateEligible || !candidate.PlanComplete ||
		len(candidate.MissingDomains) != 0 || !containsMethod(candidate.RequiredMethods, fv.MethodCodeRAG) {
		return fv.ExtractionEntry{}, fv.ClaimVerificationRequirement{}, fact.ClaimVerificationCandidateV2{}, d.ErrRequest
	}
	if requirement.Scope != fv.ClaimScopePrivate && requirement.Scope != fv.ClaimScopeMixed {
		return fv.ExtractionEntry{}, fv.ClaimVerificationRequirement{}, fact.ClaimVerificationCandidateV2{}, d.ErrRequest
	}
	if request.ClaimID != request.RouteRequest.Extraction.Entries[index].Claim.ClaimID ||
		request.RouteRequest.Extraction.InputRef.Owner.UserID != request.Scope.UserID ||
		request.RouteRequest.Extraction.InputRef.Owner.ReportID != request.Scope.ReportID ||
		request.RouteRequest.Extraction.InputRef.Owner.SessionID != request.Scope.SessionID {
		return fv.ExtractionEntry{}, fv.ClaimVerificationRequirement{}, fact.ClaimVerificationCandidateV2{}, d.ErrIntegrity
	}
	return entry, requirement, candidate, nil
}

func validateSnapshotBinding(request CodeRAGVerificationRequest, build p.IndexBuild) error {
	if request.RouteRequest.Extraction.InputRef.QuestionIndex <= 0 || request.RouteRequest.PrivateProject.Status != fv.ProjectAvailable {
		return d.ErrAuthorization
	}
	binding := request.RouteRequest.PrivateProject.Project
	scope := p.Scope{OwnerID: request.Scope.UserID, ProjectID: binding.ProjectID, VersionID: binding.VersionID}
	if binding.OwnerID != request.Scope.UserID || !scope.Valid() || build.Scope != scope || string(build.BuildID) != binding.SnapshotBuildID ||
		string(build.ManifestHash) != binding.SnapshotManifestHash || !build.Target.Valid() {
		return d.ErrIntegrity
	}
	return nil
}

type basisEvidenceRead struct {
	Basis                     plan.QuestionBasis
	Evidence                  []ClaimCodeEvidence
	Identity                  *QuestionBasisEvidenceIdentity
	BasisReadCalls            int
	PublicationCheckCalls     int
	SourceReadbacks           int
	BasisPointCount           int
	RelevantPointCount        int
	CandidateEvidenceCount    int
	PublicationBindingChecked bool
}

func (e *CodeRAGExecutor) readQuestionBasisEvidence(
	ctx context.Context,
	request CodeRAGVerificationRequest,
	claim fv.AtomicClaim,
	scope p.Scope,
	build p.IndexBuild,
) (basisEvidenceRead, error) {
	basis, usable, reads, checks, err := e.loadPublishedQuestionBasis(
		ctx, request.Scope, scope, build,
		request.RouteRequest.Extraction.InputRef.QuestionIndex,
		request.QuestionText, "",
	)
	if err != nil {
		return basisEvidenceRead{}, err
	}
	out := basisEvidenceRead{
		Basis: basis, BasisReadCalls: reads, PublicationCheckCalls: checks,
		PublicationBindingChecked: usable,
	}
	if !usable {
		return out, nil
	}
	matched, err := e.readMatchedBasisEvidence(ctx, basis, claim, scope)
	if err != nil {
		return basisEvidenceRead{}, err
	}
	matched.BasisReadCalls = reads
	matched.PublicationCheckCalls = checks
	matched.PublicationBindingChecked = true
	return matched, nil
}

func (e *CodeRAGExecutor) readPreviousTopicBasisEvidence(
	ctx context.Context,
	request CodeRAGVerificationRequest,
	claim fv.AtomicClaim,
	scope p.Scope,
	build p.IndexBuild,
	current plan.QuestionBasis,
) (basisEvidenceRead, error) {
	if current.QuestionIndex <= 1 || strings.TrimSpace(current.QuestionPlan.TopicID) == "" {
		return basisEvidenceRead{}, nil
	}
	basis, usable, reads, checks, err := e.loadPublishedQuestionBasis(
		ctx, request.Scope, scope, build,
		current.QuestionIndex-1, "", current.QuestionPlan.TopicID,
	)
	if err != nil {
		return basisEvidenceRead{}, err
	}
	out := basisEvidenceRead{
		Basis: basis, BasisReadCalls: reads, PublicationCheckCalls: checks,
		PublicationBindingChecked: usable,
	}
	if !usable {
		return out, nil
	}
	matched, err := e.readMatchedBasisEvidence(ctx, basis, claim, scope)
	if err != nil {
		return basisEvidenceRead{}, err
	}
	matched.BasisReadCalls = reads
	matched.PublicationCheckCalls = checks
	matched.PublicationBindingChecked = true
	return matched, nil
}

// loadPublishedQuestionBasis performs the complete trusted-basis boundary:
// canonical validation, exact owner/project/version/build/manifest binding,
// optional question hash binding, optional same-topic binding and live
// publication confirmation. It never turns an unavailable publication into a
// reuse failure; the caller falls back to a bounded incremental CodeRAG query.
func (e *CodeRAGExecutor) loadPublishedQuestionBasis(
	ctx context.Context,
	requestScope ip.Scope,
	scope p.Scope,
	build p.IndexBuild,
	questionIndex int32,
	questionText string,
	requiredTopicID string,
) (plan.QuestionBasis, bool, int, int, error) {
	reads, checks := 1, 0
	basis, err := e.basis.GetQuestionBasis(ctx, requestScope, questionIndex)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			return plan.QuestionBasis{}, false, reads, checks, nil
		}
		return plan.QuestionBasis{}, false, reads, checks, evidenceReadError(ctx, err)
	}
	if basis.Validate() != nil {
		return plan.QuestionBasis{}, false, reads, checks, d.ErrIntegrity
	}
	if basis.Scope != requestScope {
		return plan.QuestionBasis{}, false, reads, checks, d.ErrAuthorization
	}
	if basis.QuestionIndex != questionIndex ||
		basis.ProjectID != scope.ProjectID || basis.ProjectVersionID != scope.VersionID ||
		basis.SnapshotBuildID != build.BuildID || basis.SnapshotManifest != build.ManifestHash {
		return plan.QuestionBasis{}, false, reads, checks, d.ErrIntegrity
	}
	if questionText != "" {
		questionHash, hashErr := ip.TextHash(questionText)
		if hashErr != nil {
			return plan.QuestionBasis{}, false, reads, checks, d.ErrIntegrity
		}
		if basis.QuestionText != questionText || basis.QuestionHash != p.Hash(questionHash) {
			return basis, false, reads, checks, nil
		}
	}
	if requiredTopicID != "" && basis.QuestionPlan.TopicID != requiredTopicID {
		return basis, false, reads, checks, nil
	}
	if basis.Publication == nil {
		return basis, false, reads, checks, nil
	}
	if basis.Publication.Validate(basis) != nil {
		return plan.QuestionBasis{}, false, reads, checks, d.ErrIntegrity
	}
	checks++
	if err := e.basis.CheckQuestionBasisPublication(ctx, requestScope, basis.QuestionIndex, *basis.Publication); err != nil {
		if errors.Is(err, plan.ErrNotPublished) {
			return basis, false, reads, checks, nil
		}
		return plan.QuestionBasis{}, false, reads, checks, evidenceReadError(ctx, err)
	}
	return basis, true, reads, checks, nil
}

func (e *CodeRAGExecutor) readMatchedBasisEvidence(
	ctx context.Context,
	basis plan.QuestionBasis,
	claim fv.AtomicClaim,
	scope p.Scope,
) (basisEvidenceRead, error) {
	out := basisEvidenceRead{
		Basis: basis, Evidence: []ClaimCodeEvidence{},
		BasisPointCount: len(basis.AssessmentPoints),
	}
	refs := make(map[string]plan.EvidenceRef, len(basis.EvidenceRefs))
	for _, ref := range basis.EvidenceRefs {
		refs[ref.EvidenceID] = ref
	}
	matches := relevantBasisPoints(claim, basis)
	out.RelevantPointCount = len(matches)
	rolesByID := map[string][]d.EvidenceRole{}
	ordered := []string{}
	for _, index := range matches {
		point := basis.AssessmentPoints[index]
		for _, id := range point.EvidenceRefs {
			ref, ok := refs[id]
			if !ok {
				return basisEvidenceRead{}, d.ErrIntegrity
			}
			if _, exists := rolesByID[id]; !exists {
				ordered = append(ordered, id)
			}
			rolesByID[id] = append(rolesByID[id], ref.Roles...)
		}
	}
	out.CandidateEvidenceCount = len(ordered)
	for _, id := range ordered {
		ref := refs[id]
		out.SourceReadbacks++
		evidence, err := e.readerReadEvidenceRef(ctx, ref, scope)
		if err != nil {
			return basisEvidenceRead{}, fmt.Errorf("question basis evidence %s: %w", id, evidenceReadError(ctx, err))
		}
		roles := orderedRoles(rolesByID[id])
		out.Evidence = append(out.Evidence, ClaimCodeEvidence{
			Evidence:             evidence,
			Sources:              []CodeEvidenceSource{EvidenceFromQuestionBasis},
			Roles:                roles,
			BasisQuestionIndexes: []int32{basis.QuestionIndex},
		})
		out.Evidence[len(out.Evidence)-1].Evidence.SelectionReason = "published_question_basis"
	}
	if len(out.Evidence) > 0 {
		out.Identity = &QuestionBasisEvidenceIdentity{
			BasisHash: basis.BasisHash, QuestionHash: basis.QuestionHash, QuestionIndex: basis.QuestionIndex,
			ProjectID: basis.ProjectID, ProjectVersionID: basis.ProjectVersionID,
			SnapshotBuildID: basis.SnapshotBuildID, SnapshotManifest: basis.SnapshotManifest,
			PublicationID: basis.Publication.PublicationID, PublicationEvent: basis.Publication.EventID,
		}
	}
	return out, nil
}

type basisPointScore struct {
	index   int
	score   int
	strong  int
	lexical int
}

// relevantBasisPoints is a deterministic relevance filter, not a truth
// judgment. It uses exact code identifiers and bounded CJK bigrams from the
// Claim and the already-published assessment point. At most two points are
// selected, and a weak single bigram overlap never admits a Basis file.
func relevantBasisPoints(claim fv.AtomicClaim, basis plan.QuestionBasis) []int {
	claimText := strings.Join([]string{
		claim.ClaimText, claim.Candidates.Subject, claim.Candidates.Relation,
		claim.Candidates.Object, claim.Formula,
	}, " ")
	claimIDs, claimGrams := basisTextFeatures(claimText)
	if len(claimIDs) == 0 && len(claimGrams) < 2 {
		return []int{}
	}
	exact := []int{}
	for index, point := range basis.AssessmentPoints {
		if len(point.EvidenceRefs) > 0 &&
			strings.Join(strings.Fields(point.Description), " ") ==
				strings.Join(strings.Fields(claim.ClaimText), " ") {
			exact = append(exact, index)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	scores := []basisPointScore{}
	for index, point := range basis.AssessmentPoints {
		if len(point.EvidenceRefs) == 0 {
			continue
		}
		if !basisPolarityCompatible(claim.ClaimText, point.Description) {
			continue
		}
		description := strings.Join([]string{
			point.Description, point.EvaluationCriteria,
			strings.Join(point.AcceptableAlternatives, " "),
		}, " ")
		pointIDs, pointGrams := basisTextFeatures(description)
		strong, lexical := 0, 0
		for value := range claimIDs {
			if _, ok := pointIDs[value]; ok {
				strong++
			}
		}
		for value := range claimGrams {
			if _, ok := pointGrams[value]; ok {
				lexical++
			}
		}
		relevant := strong >= 2 ||
			strong == 0 && (len(claimIDs) == 0 || len(pointIDs) == 0) &&
				lexical >= 4 && lexical*2 >= len(claimGrams)
		if !relevant {
			continue
		}
		scores = append(scores, basisPointScore{
			index: index, score: strong*5 + lexical, strong: strong, lexical: lexical,
		})
	}
	if len(scores) == 0 {
		return []int{}
	}
	sort.SliceStable(scores, func(i, j int) bool {
		if scores[i].score != scores[j].score {
			return scores[i].score > scores[j].score
		}
		if scores[i].strong != scores[j].strong {
			return scores[i].strong > scores[j].strong
		}
		return scores[i].index < scores[j].index
	})
	out := []int{scores[0].index}
	if len(scores) > 1 && scores[1].score*100 >= scores[0].score*85 {
		out = append(out, scores[1].index)
	}
	return out
}

func basisTextFeatures(text string) (map[string]struct{}, map[string]struct{}) {
	identifiers := map[string]struct{}{}
	token := make([]rune, 0, 24)
	flushIdentifier := func() {
		if len(token) < 2 {
			token = token[:0]
			return
		}
		value := string(token)
		if _, stop := basisIdentifierStopWords[strings.ToLower(value)]; !stop {
			identifiers[value] = struct{}{}
		}
		token = token[:0]
	}
	for _, r := range text {
		if r == '_' || unicode.IsDigit(r) || r >= 'a' && r <= 'z' {
			token = append(token, r)
			continue
		}
		if r >= 'A' && r <= 'Z' {
			token = append(token, r)
			continue
		}
		flushIdentifier()
	}
	flushIdentifier()

	grams := map[string]struct{}{}
	han := make([]rune, 0, 64)
	flushHan := func() {
		if len(han) < 2 {
			han = han[:0]
			return
		}
		for i := 0; i+1 < len(han); i++ {
			value := string(han[i : i+2])
			if _, stop := basisCJKStopBigrams[value]; !stop {
				grams[value] = struct{}{}
			}
		}
		han = han[:0]
	}
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			han = append(han, r)
			continue
		}
		flushHan()
	}
	flushHan()
	return identifiers, grams
}

func basisPolarityCompatible(left, right string) bool {
	return basisTextNegated(left) == basisTextNegated(right)
}

func basisTextNegated(text string) bool {
	lower := strings.ToLower(text)
	for _, marker := range []string{
		"不会", "不能", "不使用", "不是", "并非", "不直接", "不进入", "不调用",
		"不返回", "不包含", "不依赖", "不需要", "不拒绝", "没有",
		" does not ", " doesn't ", " do not ", " don't ", " will not ", " won't ",
		" cannot ", " can't ", " never ", " is not ", " are not ",
	} {
		if strings.Contains(" "+lower+" ", marker) {
			return true
		}
	}
	return false
}

var basisIdentifierStopWords = map[string]struct{}{
	"ctx": {}, "userid": {}, "true": {}, "false": {}, "nil": {}, "json": {},
	"field": {}, "value": {}, "error": {}, "string": {}, "return": {}, "source": {},
	"code": {}, "func": {}, "type": {}, "const": {}, "and": {}, "the": {}, "for": {},
}

var basisCJKStopBigrams = map[string]struct{}{
	"项目": {}, "使用": {}, "说明": {}, "准确": {}, "回答": {}, "要求": {}, "能够": {},
	"可以": {}, "以及": {}, "包括": {}, "分别": {}, "对应": {}, "实现": {}, "源码": {},
	"代码": {}, "系统": {}, "内容": {}, "问题": {}, "结果": {}, "行为": {}, "职责": {},
	"智能": {}, "能体": {}, "主要": {}, "不同": {}, "相关": {}, "依赖": {}, "基于": {},
	"需要": {}, "支持": {}, "调用": {}, "创建": {}, "进行": {}, "处理": {}, "逻辑": {},
	"条件": {}, "约束": {}, "实际": {}, "验证": {}, "覆盖": {}, "不得": {}, "是否": {},
	"每次": {}, "一个": {}, "两个": {}, "各自": {}, "共同": {}, "当前": {}, "功能": {},
	"文档": {}, "描述": {}, "方式": {}, "关系": {},
}

func evidenceContainsAnyID(evidence []ClaimCodeEvidence, ids []string) bool {
	if len(ids) == 0 {
		return false
	}
	for _, item := range evidence {
		if slices.Contains(ids, item.Evidence.EvidenceID) {
			return true
		}
	}
	return false
}

func sortedKeys(values map[string][]d.EvidenceRole) []string {
	out := make([]string, 0, len(values))
	for key := range values {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func (e *CodeRAGExecutor) readerReadEvidenceRef(ctx context.Context, ref plan.EvidenceRef, scope p.Scope) (d.CodeEvidence, error) {
	if ref.Validate(scope.VersionID) != nil {
		return d.CodeEvidence{}, d.ErrIntegrity
	}
	span := p.ByteSpan{StartByte: ref.StartByte, EndByte: ref.EndByte}
	expected := p.SourceLocation{
		Locator:   p.Locator{VersionID: scope.VersionID, FileID: ref.FileID, Path: ref.Path, FileHash: ref.FileHash, ByteSpan: span, ContentHash: ref.ContentHash},
		StartLine: ref.StartLine, EndLine: ref.EndLine,
	}
	var loc p.SourceLocation
	var raw []byte
	var err error
	if ref.ChunkID != "" {
		loc, raw, err = e.source.ReadReadyChunkSource(ctx, scope, ref.ChunkID)
	} else {
		var file p.ProjectFile
		file, err = e.source.GetFile(ctx, scope, ref.FileID)
		if err == nil {
			if file.VersionID != scope.VersionID || file.FileID != ref.FileID || file.Path != ref.Path ||
				file.ContentHash == nil || *file.ContentHash != ref.FileHash {
				return d.CodeEvidence{}, d.ErrIntegrity
			}
			loc, raw, err = p.NewLineIndex(file.RawContent).LocateVerifiedSpan(file, span)
		}
	}
	if err != nil {
		return d.CodeEvidence{}, err
	}
	if loc != expected || p.HashBytes(raw) != ref.ContentHash ||
		d.SourceEvidenceID(scope, loc) != ref.EvidenceID {
		return d.CodeEvidence{}, d.ErrIntegrity
	}
	return d.CodeEvidence{
		EvidenceID: ref.EvidenceID, Location: loc, Source: string(raw), ChunkID: ref.ChunkID,
		Origins: []d.EvidenceOrigin{}, Seeds: []d.EvidenceSeed{}, Relations: []d.EvidenceRelation{},
		Parents: []d.EvidenceParent{}, Roles: []d.EvidenceRoleAnchor{}, Targets: []d.EvidenceTargetAnchor{},
		SelectionReason: "published_question_basis",
	}, nil
}

func buildVerificationSearchRequest(request CodeRAGVerificationRequest, claim fv.AtomicClaim, build p.IndexBuild, prior []string) (d.CodeSearchRequest, error) {
	budget, err := verificationRequestBudget(request)
	if err != nil {
		return d.CodeSearchRequest{}, err
	}
	identity, _ := json.Marshal(struct {
		Protocol               string
		ClaimID                string
		ExtractionContentHash  string
		RequirementContentHash string
		BuildID                p.Hash
		ManifestHash           p.Hash
	}{CodeRAGQueryProtocol, claim.ClaimID, request.RouteRequest.Requirements.ExtractionContentHash, request.RouteRequest.Requirements.ContentHash, build.BuildID, build.ManifestHash})
	queryID := "qv2_" + string(p.HashBytes(identity))
	keywords := []string{}
	for _, value := range []string{claim.Candidates.Subject, claim.Candidates.Object, claim.Formula} {
		value = strings.TrimSpace(value)
		if value != "" && !slices.Contains(keywords, value) {
			keywords = append(keywords, truncateText(value, 256))
		}
	}
	prior = append([]string(nil), prior...)
	sort.Strings(prior)
	prior = slices.Compact(prior)
	if len(prior) > 32 {
		prior = prior[:32]
	}
	query := d.CodeSearchRequest{
		QueryID: queryID, Purpose: d.Verification, SemanticQuery: truncateText(claim.ClaimText+"；项目源码实现、调用、条件、异常处理或配置证据", 4096),
		Keywords: keywords, RequiredEvidence: requiredCodeEvidenceRoles(claim), Claim: claim.ClaimText,
		PriorEvidenceIDs: append([]string(nil), prior...), Budget: budget,
	}
	if err := query.Validate(); err != nil {
		return d.CodeSearchRequest{}, d.ErrRequest
	}
	return query, nil
}

func verificationRequestBudget(request CodeRAGVerificationRequest) (d.SearchBudget, error) {
	budget := request.Budget
	if budget == (d.SearchBudget{}) {
		budget = d.DefaultSearchBudget()
	}
	if budget.Validate() != nil {
		return d.SearchBudget{}, d.ErrRequest
	}
	return budget, nil
}

func requiredCodeEvidenceRoles(claim fv.AtomicClaim) []d.EvidenceRole {
	roles := []d.EvidenceRole{d.Implementation}
	if claim.Conditions.Status == fv.Expressed {
		roles = append(roles, d.Condition)
	}
	if claim.ClaimType == "api_behavior" {
		roles = append(roles, d.Call)
	}
	return roles
}

func validateRetrieval(request CodeRAGVerificationRequest, query d.CodeSearchRequest, claim fv.AtomicClaim, build p.IndexBuild, result rag.EvidenceResult) error {
	if result.QueryID != query.QueryID || result.Purpose != d.Verification || result.Claim != claim.ClaimText || result.Objective != query.Objective || result.Snapshot != build {
		return fmt.Errorf("%w: query, claim or snapshot package", d.ErrIntegrity)
	}
	switch result.Status {
	case d.Found, d.Partial, d.NoMatch:
	default:
		return fmt.Errorf("%w: retrieval status", d.ErrIntegrity)
	}
	if result.Status == d.NoMatch && len(result.Evidence) != 0 {
		return fmt.Errorf("%w: no_match evidence", d.ErrIntegrity)
	}
	seen := map[string]bool{}
	for _, evidence := range result.Evidence {
		loc := evidence.Location
		if evidence.EvidenceID == "" || seen[evidence.EvidenceID] || loc.VersionID != build.Scope.VersionID ||
			loc.FileID == 0 || loc.Path == "" || !loc.FileHash.Valid() || !loc.ContentHash.Valid() ||
			p.HashBytes([]byte(evidence.Source)) != loc.ContentHash ||
			evidence.EvidenceID != d.SourceEvidenceID(build.Scope, loc) {
			return fmt.Errorf("%w: evidence %q identity/location/hash", d.ErrIntegrity, evidence.EvidenceID)
		}
		seen[evidence.EvidenceID] = true
	}
	return nil
}

func rolesForEvidence(id string, byRole map[d.EvidenceRole][]string) []d.EvidenceRole {
	roles := []d.EvidenceRole{}
	for _, role := range orderedRoleList() {
		if slices.Contains(byRole[role], id) {
			roles = append(roles, role)
		}
	}
	return roles
}

func orderedRoleList() []d.EvidenceRole {
	return []d.EvidenceRole{d.Definition, d.Implementation, d.Call, d.Condition, d.Exception, d.Configuration, d.Test}
}

func orderedRoles(roles []d.EvidenceRole) []d.EvidenceRole {
	out := []d.EvidenceRole{}
	for _, role := range orderedRoleList() {
		if slices.Contains(roles, role) {
			out = append(out, role)
		}
	}
	return out
}

func mergeEvidenceLists(groups ...[]ClaimCodeEvidence) ([]ClaimCodeEvidence, int, error) {
	before := 0
	order := []string{}
	byID := map[string]ClaimCodeEvidence{}
	for _, group := range groups {
		for _, item := range group {
			before++
			existing := byID[item.Evidence.EvidenceID]
			if existing.Evidence.EvidenceID == "" {
				item.Sources = append([]CodeEvidenceSource(nil), item.Sources...)
				item.Roles = orderedRoles(item.Roles)
				item.BasisQuestionIndexes = append([]int32(nil), item.BasisQuestionIndexes...)
				byID[item.Evidence.EvidenceID] = item
				order = append(order, item.Evidence.EvidenceID)
				continue
			}
			if !reflect.DeepEqual(existing.Evidence.Location, item.Evidence.Location) ||
				existing.Evidence.Source != item.Evidence.Source || existing.Evidence.ChunkID != item.Evidence.ChunkID {
				return nil, before, d.ErrIntegrity
			}
			for _, origin := range item.Sources {
				if !slices.Contains(existing.Sources, origin) {
					existing.Sources = append(existing.Sources, origin)
				}
			}
			existing.Roles = orderedRoles(append(existing.Roles, item.Roles...))
			existing.BasisQuestionIndexes = append(existing.BasisQuestionIndexes, item.BasisQuestionIndexes...)
			sort.Slice(existing.BasisQuestionIndexes, func(i, j int) bool {
				return existing.BasisQuestionIndexes[i] < existing.BasisQuestionIndexes[j]
			})
			existing.BasisQuestionIndexes = slices.Compact(existing.BasisQuestionIndexes)
			byID[item.Evidence.EvidenceID] = existing
		}
	}
	out := make([]ClaimCodeEvidence, 0, len(order))
	for _, id := range order {
		item := byID[id]
		sort.Slice(item.Sources, func(i, j int) bool { return item.Sources[i] < item.Sources[j] })
		out = append(out, item)
	}
	return out, before, nil
}

func evidenceIDs(evidence []ClaimCodeEvidence) []string {
	out := make([]string, 0, len(evidence))
	for _, item := range evidence {
		out = append(out, item.Evidence.EvidenceID)
	}
	sort.Strings(out)
	return slices.Compact(out)
}

type finalEvidenceSelection struct {
	Evidence       []ClaimCodeEvidence
	Coverage       ClaimEvidenceCoverage
	BudgetFiltered int
	Tokens         d.EvidenceTokens
}

func selectFinalEvidence(ctx context.Context, candidates []ClaimCodeEvidence, required []d.EvidenceRole, budget d.SearchBudget, opts rag.EvidenceOptions) (finalEvidenceSelection, error) {
	var out finalEvidenceSelection
	if ctx == nil {
		return out, d.ErrRequest
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if err := budget.Validate(); err != nil {
		return out, d.ErrRequest
	}
	selected := make([]bool, len(candidates))
	selectedOrder := []int{}
	sourceBytes := 0
	sourceLimit := budget.SourceBytes
	if opts.TokenLimit == 0 {
		sourceLimit = min(sourceLimit, rag.UnknownTokenSourceLimit())
	}
	countLimited, sourceLimited := false, false
	add := func(index int) bool {
		if selected[index] {
			return true
		}
		if len(selectedOrder) >= budget.Final {
			countLimited = true
			return false
		}
		if sourceBytes+len(candidates[index].Evidence.Source) > sourceLimit {
			sourceLimited = true
			return false
		}
		selected[index] = true
		selectedOrder = append(selectedOrder, index)
		sourceBytes += len(candidates[index].Evidence.Source)
		return true
	}
	for _, role := range required {
		if selectedRoleCovered(candidates, selected, role) {
			continue
		}
		for i, item := range candidates {
			if !selected[i] && slices.Contains(item.Roles, role) {
				if add(i) {
					break
				}
			}
		}
	}
	for i := range candidates {
		add(i)
	}
	tokenLimited := false
	tokens := d.EvidenceTokens{State: d.TokensUnknown, Limit: opts.TokenLimit}
	if opts.TokenLimit > 0 {
		if opts.CountTokens == nil {
			return out, rag.ErrTokenBudget
		}
		for {
			evidence := selectedEvidence(candidates, selected)
			data, err := json.Marshal(evidence)
			if err != nil {
				return out, d.ErrExecution
			}
			count, err := opts.CountTokens(ctx, data)
			if err != nil {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return out, ctxErr
				}
				return out, rag.ErrTokenBudget
			}
			if count <= 0 {
				return out, rag.ErrTokenBudget
			}
			if count <= opts.TokenLimit {
				tokens = d.EvidenceTokens{State: d.TokensCounted, Limit: opts.TokenLimit, Count: count}
				break
			}
			if len(selectedOrder) == 0 {
				tokens = d.EvidenceTokens{State: d.TokensRestricted, Limit: opts.TokenLimit, Count: count}
				tokenLimited = true
				break
			}
			remove := selectedOrder[len(selectedOrder)-1]
			selectedOrder = selectedOrder[:len(selectedOrder)-1]
			selected[remove] = false
			sourceBytes -= len(candidates[remove].Evidence.Source)
			tokenLimited = true
		}
	}
	out.Evidence = selectedEvidence(candidates, selected)
	out.BudgetFiltered = len(candidates) - len(out.Evidence)
	out.Coverage = claimCoverage(required, out.Evidence)
	if countLimited {
		out.Coverage.Gaps = append(out.Coverage.Gaps, "final_evidence_count")
	}
	if sourceLimited {
		out.Coverage.Gaps = append(out.Coverage.Gaps, "source_bytes")
	}
	if tokenLimited {
		out.Coverage.Gaps = append(out.Coverage.Gaps, "token_budget")
	}
	out.Tokens = tokens
	return out, nil
}

func selectedRoleCovered(candidates []ClaimCodeEvidence, selected []bool, role d.EvidenceRole) bool {
	for i, item := range candidates {
		if selected[i] && slices.Contains(item.Roles, role) {
			return true
		}
	}
	return false
}

func selectedEvidence(candidates []ClaimCodeEvidence, selected []bool) []ClaimCodeEvidence {
	out := make([]ClaimCodeEvidence, 0, len(candidates))
	for i, item := range candidates {
		if selected[i] {
			out = append(out, item)
		}
	}
	return out
}

func claimCoverage(required []d.EvidenceRole, evidence []ClaimCodeEvidence) ClaimEvidenceCoverage {
	byRole := map[d.EvidenceRole][]string{}
	for _, item := range evidence {
		for _, role := range item.Roles {
			byRole[role] = append(byRole[role], item.Evidence.EvidenceID)
		}
	}
	found := []d.EvidenceRole{}
	missing := []d.EvidenceRole{}
	for _, role := range required {
		if len(byRole[role]) > 0 {
			found = append(found, role)
			sort.Strings(byRole[role])
		} else {
			missing = append(missing, role)
		}
	}
	gaps := []string{}
	if len(missing) > 0 {
		gaps = append(gaps, "required_roles")
	}
	return ClaimEvidenceCoverage{RequiredRoles: append([]d.EvidenceRole(nil), required...), FoundRoles: found, MissingRoles: missing, ByRole: byRole, Gaps: gaps}
}

func claimEvidenceBytes(evidence []ClaimCodeEvidence) int {
	data, _ := json.Marshal(evidence)
	return len(data)
}

func truncateText(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	runes := []rune(value)
	for len(string(runes)) > limit {
		runes = runes[:len(runes)-1]
	}
	return string(runes)
}

func evidenceReadError(ctx context.Context, err error) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	for _, value := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, value) {
			return value
		}
	}
	for _, value := range []error{d.ErrRequest, d.ErrAuthorization, d.ErrIntegrity, d.ErrExecution} {
		if errors.Is(err, value) {
			return value
		}
	}
	if errors.Is(err, repo.ErrNotFound) || errors.Is(err, repo.ErrNotReady) {
		return d.ErrAuthorization
	}
	if errors.Is(err, repo.ErrIntegrity) || errors.Is(err, p.ErrInvalid) {
		return d.ErrIntegrity
	}
	return d.ErrExecution
}
