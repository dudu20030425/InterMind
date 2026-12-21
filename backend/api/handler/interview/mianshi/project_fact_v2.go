package mianshi

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	interviewplanDomain "ai-eino-interview-agent/internal/domain/interviewplan"
	"ai-eino-interview-agent/internal/perfdiag"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	projectrepo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
	factverification "ai-eino-interview-agent/internal/service/factverification"
	service "ai-eino-interview-agent/internal/service/interviewpersistence"
	"github.com/cloudwego/eino/components/model"
)

type projectFactV2Builder struct {
	repository     *projectrepo.MySQL
	snapshot       rag.Snapshot
	scope          repo.OwnerKey
	binding        fv.TrustedProjectBinding
	registry       *rules.Registry
	code           factverification.Stage53CodeExecutor
	public         func(context.Context, *fact.VerificationBudgetLedger) (factverification.Stage53PublicExecutor, error)
	publicSnapshot string
	semanticModel  model.ToolCallingChatModel
	campus         bool
}

func newProjectStage5FactV2Verifier(
	ctx context.Context,
	deps ProjectOptimizationDependencies,
	scope repo.OwnerKey,
	binding fv.TrustedProjectBinding,
	campus bool,
) (service.FactV2Verifier, error) {
	if ctx == nil || deps.ProjectRepository == nil || deps.Hybrid == nil ||
		deps.AtomicModel == nil || deps.SemanticModel == nil ||
		!deps.Snapshot.Build().Scope.Valid() {
		return nil, ErrProjectOptimizationUnavailable
	}
	if deps.PublicKnowledge != nil && strings.TrimSpace(deps.PublicSnapshotID) == "" {
		return nil, ErrProjectOptimizationUnavailable
	}
	if err := deps.Snapshot.Recheck(ctx); err != nil {
		return nil, err
	}
	stage3, err := factverification.NewStage3VerificationRAG(deps.Hybrid, deps.Snapshot)
	if err != nil {
		return nil, err
	}
	code, err := factverification.NewCodeRAGExecutor(
		deps.ProjectRepository,
		deps.ProjectRepository,
		stage3,
		rag.EvidenceOptions{},
	)
	if err != nil {
		return nil, err
	}
	atomic, err := fact.NewAtomicService(ctx, deps.AtomicModel)
	if err != nil {
		return nil, err
	}
	builder := &projectFactV2Builder{
		repository: deps.ProjectRepository, snapshot: deps.Snapshot,
		scope: scope, binding: binding, registry: rules.NewRegistry(),
		code: code, public: deps.PublicKnowledge, publicSnapshot: deps.PublicSnapshotID,
		semanticModel: deps.SemanticModel, campus: campus,
	}
	return service.NewStage54FactV2Verifier(atomic, builder)
}

func (b *projectFactV2Builder) BuildStage54V2(
	ctx context.Context,
	in ie.AssessmentInput,
	classified fact.ClassifiedAtomicExtraction,
	ref fv.InputRef,
	topic fv.TrustedTopicContext,
) (service.Stage54FactV2Bundle, error) {
	preflightCtx, preflightStage := perfdiag.Start(ctx, "fact_builder_preflight", "quality_fact")
	switch {
	case b == nil:
		err := perfdiag.WithCode(fmt.Errorf("stage63c fact builder nil"), "project_fact_builder_nil")
		preflightStage.Finish(preflightCtx, "failed", "project_fact_builder_nil", nil)
		return service.Stage54FactV2Bundle{}, err
	case b.repository == nil:
		err := perfdiag.WithCode(fmt.Errorf("stage63c fact repository nil"), "project_fact_repository_nil")
		preflightStage.Finish(preflightCtx, "failed", "project_fact_repository_nil", nil)
		return service.Stage54FactV2Bundle{}, err
	case b.registry == nil:
		err := perfdiag.WithCode(fmt.Errorf("stage63c fact registry nil"), "project_fact_registry_nil")
		preflightStage.Finish(preflightCtx, "failed", "project_fact_registry_nil", nil)
		return service.Stage54FactV2Bundle{}, err
	case b.code == nil:
		err := perfdiag.WithCode(fmt.Errorf("stage63c fact code executor nil"), "project_fact_code_executor_nil")
		preflightStage.Finish(preflightCtx, "failed", "project_fact_code_executor_nil", nil)
		return service.Stage54FactV2Bundle{}, err
	case b.semanticModel == nil:
		err := perfdiag.WithCode(fmt.Errorf("stage63c fact semantic model nil"), "project_fact_semantic_model_nil")
		preflightStage.Finish(preflightCtx, "failed", "project_fact_semantic_model_nil", nil)
		return service.Stage54FactV2Bundle{}, err
	case ctx == nil:
		err := perfdiag.WithCode(fmt.Errorf("stage63c fact context nil"), "project_fact_context_nil")
		preflightStage.Finish(preflightCtx, "failed", "project_fact_context_nil", nil)
		return service.Stage54FactV2Bundle{}, err
	}
	if ref.Owner.UserID != b.scope.UserID ||
		ref.Owner.ReportID != b.scope.ReportID || ref.Owner.SessionID != b.scope.SessionID ||
		ref.QuestionIndex != in.QuestionIndex {
		err := perfdiag.WithCode(fmt.Errorf("stage63c fact input scope"), "project_fact_input_scope_mismatch")
		preflightStage.Finish(preflightCtx, "failed", "project_fact_input_scope_mismatch", nil)
		return service.Stage54FactV2Bundle{}, err
	}
	preflightStage.Finish(preflightCtx, "succeeded", "", nil)

	recheckCtx, recheckStage := perfdiag.Start(ctx, "fact_builder_snapshot_recheck", "quality_fact")
	if err := b.snapshot.Recheck(recheckCtx); err != nil {
		code := "project_fact_snapshot_recheck_failed"
		recheckStage.Finish(recheckCtx, "failed", code, nil)
		return service.Stage54FactV2Bundle{}, perfdiag.WithCode(err, code)
	}
	recheckStage.Finish(recheckCtx, "succeeded", "", nil)

	basisCtx, basisStage := perfdiag.Start(ctx, "fact_builder_basis_load", "quality_fact")
	basis, err := b.repository.GetQuestionBasis(basisCtx, b.scope, in.QuestionIndex)
	if err != nil {
		code := "project_fact_basis_load_failed"
		basisStage.Finish(basisCtx, "failed", code, nil)
		return service.Stage54FactV2Bundle{}, perfdiag.WithCode(err, code)
	}
	basisStage.Finish(basisCtx, "succeeded", "", nil)

	bindingCtx, bindingStage := perfdiag.Start(ctx, "fact_builder_basis_binding", "quality_fact")
	if basis.Scope != b.scope || basis.QuestionText != in.Question ||
		basis.Publication == nil ||
		basis.ProjectID != b.binding.ProjectID ||
		basis.ProjectVersionID != b.binding.VersionID ||
		string(basis.SnapshotBuildID) != b.binding.SnapshotBuildID ||
		string(basis.SnapshotManifest) != b.binding.SnapshotManifestHash {
		identityCode := ""
		switch {
		case basis.Scope != b.scope:
			identityCode = "project_fact_basis_scope_mismatch"
		case basis.QuestionText != in.Question:
			identityCode = "project_fact_basis_question_mismatch"
		case basis.Publication == nil:
			identityCode = "project_fact_basis_publication_missing"
		case basis.ProjectID != b.binding.ProjectID:
			identityCode = "project_fact_basis_project_mismatch"
		case basis.ProjectVersionID != b.binding.VersionID:
			identityCode = "project_fact_basis_version_mismatch"
		case string(basis.SnapshotBuildID) != b.binding.SnapshotBuildID:
			identityCode = "project_fact_basis_build_mismatch"
		default:
			identityCode = "project_fact_basis_manifest_mismatch"
		}
		bindingStage.Finish(bindingCtx, "failed", identityCode, nil)
		return service.Stage54FactV2Bundle{}, perfdiag.WithCode(
			fmt.Errorf("stage63c fact basis identity mismatch"), identityCode,
		)
	}
	bindingStage.Finish(bindingCtx, "succeeded", "", nil)
	publicationCtx, publicationStage := perfdiag.Start(ctx, "fact_builder_publication_check", "quality_fact")
	if err := b.repository.CheckQuestionBasisPublication(
		publicationCtx, b.scope, in.QuestionIndex, *basis.Publication,
	); err != nil {
		code := "project_fact_basis_publication_mismatch"
		publicationStage.Finish(publicationCtx, "failed", code, nil)
		return service.Stage54FactV2Bundle{}, perfdiag.WithCode(err, code)
	}
	publicationStage.Finish(publicationCtx, "succeeded", "", nil)

	hashCtx, hashStage := perfdiag.Start(ctx, "fact_builder_content_hash", "quality_fact")
	contentHash, err := fv.ContentHash(in.Answer, classified.Extraction)
	if err != nil {
		code := "project_fact_content_hash_failed"
		hashStage.Finish(hashCtx, "failed", code, nil)
		return service.Stage54FactV2Bundle{}, perfdiag.WithCode(err, code)
	}
	hashStage.Finish(hashCtx, "succeeded", "", nil)
	policy := fv.DefaultRoutingPolicy()
	knowledge := fv.PublicKnowledgeAvailability{
		Status: fv.KnowledgeUnavailable, SnapshotRef: "stage63c/public-unconfigured",
	}
	if b.public != nil {
		knowledge = fv.PublicKnowledgeAvailability{
			Status: fv.KnowledgeAvailable, SnapshotRef: b.publicSnapshot,
		}
	}
	routing := fv.RoutingContext{
		Policy: policy, Topic: topic,
		Rules:     fv.RuleCatalogView{SnapshotID: b.registry.SnapshotID(), Checks: []fv.RuleApplicability{}},
		Knowledge: knowledge,
		Budget: fv.BudgetSnapshot{
			Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1,
			ChargedLLMCalls: 1,
			RemainingMS:     policy.Budget.TotalMS - policy.Budget.ExtractionMS,
		},
		Conflicts: []fv.TrustedConflict{},
	}
	v1Request := fv.VerificationRouteRequest{
		SchemaVersion: fv.RoutingSchemaV1,
		Extraction:    classified.Extraction, ExtractionContentHash: contentHash,
		Context: routing,
	}
	ruleCtx, ruleStage := perfdiag.Start(ctx, "fact_builder_rule_checks", "quality_fact")
	checks, err := b.ruleChecks(ruleCtx, in.Answer, v1Request)
	if err != nil {
		code := "project_fact_rule_checks_failed"
		ruleStage.Finish(ruleCtx, "failed", code, nil)
		return service.Stage54FactV2Bundle{}, perfdiag.WithCode(err, code)
	}
	ruleStage.Finish(ruleCtx, "succeeded", "", map[string]any{"checks": len(checks)})

	catalogCtx, catalogStage := perfdiag.Start(ctx, "fact_builder_rule_catalog", "quality_fact")
	catalog, err := b.registry.Catalog(in.Answer, v1Request, checks)
	if err != nil {
		code := "project_fact_rule_catalog_failed"
		catalogStage.Finish(catalogCtx, "failed", code, nil)
		return service.Stage54FactV2Bundle{}, perfdiag.WithCode(err, code)
	}
	catalogStage.Finish(catalogCtx, "succeeded", "", nil)
	routing.Rules = catalog
	privateProject := fv.PrivateProjectAvailability{Status: fv.ProjectAvailable, Project: b.binding}
	code := b.code
	if b.campus && basis.SourceIntent == interviewplanDomain.General {
		privateProject = fv.PrivateProjectAvailability{Status: fv.ProjectUnbound}
		code = nil
	}
	request := fact.VerificationRouteRequestV2{
		SchemaVersion: fact.VerificationRouteRequestSchemaV2,
		Extraction:    classified.Extraction, Requirements: classified.Requirements,
		Context:        routing,
		PrivateProject: privateProject,
	}
	routeCtx, routeStage := perfdiag.Start(ctx, "fact_builder_route_request", "quality_fact")
	if err := request.Validate(in.Answer); err != nil {
		code := "project_fact_route_request_invalid"
		routeStage.Finish(routeCtx, "failed", code, nil)
		return service.Stage54FactV2Bundle{}, perfdiag.WithCode(err, code)
	}
	routeStage.Finish(routeCtx, "succeeded", "", nil)
	return service.Stage54FactV2Bundle{
		Request:   request,
		RequestID: fmt.Sprintf("stage63c-%s-q%d", ref.Owner.SessionID, ref.QuestionIndex),
		Rule: func(ledger *fact.VerificationBudgetLedger) (factverification.Stage53RuleExecutor, error) {
			return fact.NewRuleExecutor(b.registry, ledger, checks)
		},
		Public: b.public, Code: code, SemanticModel: b.semanticModel,
		BusinessContexts: projectBusinessContexts(classified.Extraction, basis),
	}, nil
}

func (b *projectFactV2Builder) AtomicExtractionFocus(
	ctx context.Context,
	in ie.AssessmentInput,
	_ fv.InputRef,
) (*fact.AtomicExtractionFocus, error) {
	if b == nil || b.repository == nil || ctx == nil {
		return nil, fmt.Errorf("stage63c fact focus unavailable")
	}
	basis, err := loadOptimizedQuestionBasis(ctx, b.repository, b.scope, b.binding, in)
	if err != nil {
		return nil, err
	}
	if basis.SourceIntent != interviewplanDomain.ProjectGrounded {
		return nil, nil
	}
	focus := &fact.AtomicExtractionFocus{
		ProjectGrounded: true,
		TargetName:      truncateAtomicFocusText(basis.QuestionPlan.TargetName, 256),
		Objective:       truncateAtomicFocusText(basis.QuestionPlan.Objective, 1024),
		MaxClaims:       fact.MaxProjectAtomicClaims,
	}
	if basis.Strategy == strategy.Clarification ||
		basis.Strategy == strategy.Deepening ||
		basis.Strategy == strategy.Corrective {
		focus.Targeted = true
		focus.MaxClaims = fact.MaxTargetedAtomicClaims
		for _, point := range basis.AssessmentPoints {
			if point.Kind == interviewplanDomain.ProjectFact &&
				point.Importance == interviewplanDomain.PointRequired {
				focus.FocusTarget = truncateAtomicFocusText(point.Description, 2048)
				break
			}
		}
		if focus.FocusTarget == "" {
			focus.FocusTarget = truncateAtomicFocusText(basis.QuestionText, 2048)
		}
		if basis.Strategy == strategy.Corrective {
			focus.CorrectionFocused = true
			focus.MaxClaims = 1
		}
	}
	for _, point := range basis.AssessmentPoints {
		if len(focus.AssessmentPoints) == fact.MaxProjectAtomicClaims {
			break
		}
		if point.Importance != interviewplanDomain.PointRequired ||
			point.Kind != interviewplanDomain.ProjectFact {
			continue
		}
		focus.AssessmentPoints = append(focus.AssessmentPoints, fact.AtomicFocusPoint{
			PointID:            truncateAtomicFocusText(point.PointID, 128),
			Description:        truncateAtomicFocusText(point.Description, 640),
			Kind:               string(point.Kind),
			Importance:         string(point.Importance),
			EvaluationCriteria: truncateAtomicFocusText(point.EvaluationCriteria, 640),
		})
	}
	return focus, nil
}

func truncateAtomicFocusText(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	end := limit
	for end > 0 && !utf8.RuneStart(value[end]) {
		end--
	}
	return strings.TrimSpace(value[:end])
}

type projectRuleCandidate struct {
	ref  fv.RuleReference
	bind func(string, fv.VerificationRouteRequest, string, fv.RuleReference) (rules.BindingRequest, error)
}

func (b *projectFactV2Builder) ruleChecks(
	ctx context.Context,
	answer string,
	request fv.VerificationRouteRequest,
) ([]rules.ApplicabilityResult, error) {
	candidates := []projectRuleCandidate{
		{fv.RuleReference{RuleID: "ATT-SDP", RuleVersion: "v1"}, rules.BindAttention},
		{fv.RuleReference{RuleID: "ATT-SDP-NUM", RuleVersion: "v1"}, rules.BindAttention},
		{fv.RuleReference{RuleID: "LORA-SYM", RuleVersion: "v1"}, rules.BindLoRA},
		{fv.RuleReference{RuleID: "LORA-NUM", RuleVersion: "v1"}, rules.BindLoRA},
		{fv.RuleReference{RuleID: "VEC-COS", RuleVersion: "v1"}, rules.BindVector},
	}
	checks := []rules.ApplicabilityResult{}
	for _, entry := range request.Extraction.Entries {
		if entry.Claim.PublicCheckability != fv.PublicTechnical ||
			entry.Claim.SpeechAct != fv.Assertion {
			continue
		}
		accepted := 0
		for _, candidate := range candidates {
			binding, bindErr := candidate.bind(answer, request, entry.Claim.ClaimID, candidate.ref)
			if bindErr != nil {
				continue
			}
			check, checkErr := b.registry.CheckApplicability(ctx, answer, request, binding)
			if checkErr != nil {
				return nil, checkErr
			}
			if check.Applicability.Status == fv.RuleNotApplicable {
				continue
			}
			checks = append(checks, check)
			accepted++
			if accepted == fv.DefaultRoutingPolicy().Budget.MaxRulesPerClaim {
				break
			}
		}
	}
	return checks, nil
}

func projectBusinessContexts(
	extraction fv.ExtractionEnvelope,
	basis interviewplanDomain.QuestionBasis,
) []factverification.Stage54BusinessContext {
	evidenceIDs := make([]string, 0, len(basis.EvidenceRefs))
	for _, evidence := range basis.EvidenceRefs {
		evidenceIDs = append(evidenceIDs, evidence.EvidenceID)
	}
	trustedBasisHash := ""
	if basis.SourceIntent == interviewplanDomain.ProjectGrounded &&
		basis.Validate() == nil && basis.Publication != nil &&
		basis.Publication.Validate(basis) == nil {
		for _, point := range basis.AssessmentPoints {
			if point.Kind == interviewplanDomain.ProjectFact &&
				point.Importance == interviewplanDomain.PointRequired {
				trustedBasisHash = string(basis.BasisHash)
				break
			}
		}
	}
	out := make([]factverification.Stage54BusinessContext, 0, len(extraction.Entries))
	for _, entry := range extraction.Entries {
		out = append(out, factverification.Stage54BusinessContext{
			ClaimID: entry.Claim.ClaimID, CoreTarget: basis.QuestionPlan.Objective,
			EvidenceIDs: append([]string(nil), evidenceIDs...), TrustedBasisHash: trustedBasisHash,
		})
	}
	return out
}

var _ service.Stage54FactV2Builder = (*projectFactV2Builder)(nil)
