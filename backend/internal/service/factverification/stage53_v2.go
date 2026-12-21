package factverification

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"

	fact "ai-eino-interview-agent/chatApp/agent_service/fact"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	d "ai-eino-interview-agent/internal/domain/coderag"
)

const (
	Stage53BatchInputProtocol = "fact-evidence-batch-input/v2"
	Stage53BatchReady         = "ready"
	Stage53BatchPartial       = "partial"
	Stage53BatchFailed        = "failed"
)

type Stage53V2Config struct {
	RequestID    string
	Answer       string
	QuestionText string
	Scope        ip.Scope
	Rule         Stage53RuleExecutor
	Public       Stage53PublicExecutor
	Code         Stage53CodeExecutor
	CodeBudget   d.SearchBudget
}

type Stage53RuleExecutor interface {
	Execute(context.Context, string, string) (fact.RuleExecutionResult, error)
	Published(string, string) (fact.RuleExecutionResult, bool, error)
}

type Stage53PublicExecutor interface {
	ExecuteSelect(context.Context, string, string) (fact.SelectExecutionResult, error)
	PublishedSelect(string, string) (fact.SelectExecutionResult, bool, error)
}

type Stage53CodeExecutor interface {
	Run(context.Context, CodeRAGVerificationRequest) (CodeRAGVerificationResult, error)
}

type Stage53V2Result struct {
	Reservation fact.VerificationReservation `json:"reservation"`
	Plan        fact.VerificationPlanV2      `json:"plan"`
	Tasks       []Stage53TaskResult          `json:"tasks"`
	Batches     []Stage53EvidenceBatchInput  `json:"evidence_batches"`
	Metrics     Stage53Metrics               `json:"metrics"`
}

type Stage53TaskResult struct {
	TaskID         string                     `json:"task_id"`
	ClaimID        string                     `json:"claim_id"`
	BatchID        string                     `json:"batch_id,omitempty"`
	Kind           fact.VerificationTaskKind  `json:"kind"`
	Method         fv.VerificationMethod      `json:"method,omitempty"`
	EvidenceDomain fv.EvidenceDomain          `json:"evidence_domain,omitempty"`
	State          fact.VerificationTaskState `json:"state"`
	Error          string                     `json:"error,omitempty"`
	Published      bool                       `json:"published"`
}

type Stage53Metrics struct {
	ChargedFactUnits                int            `json:"charged_fact_units"`
	ReservedRuleCalls               int            `json:"reserved_rule_calls"`
	ReservedSelectCalls             int            `json:"reserved_select_calls"`
	ReservedPublicSelectCalls       int            `json:"reserved_public_select_calls"`
	ReservedCodeSelectCalls         int            `json:"reserved_code_select_calls"`
	ReservedEvidenceBatches         int            `json:"reserved_evidence_batches"`
	ReservedEvidenceLLMCalls        int            `json:"reserved_evidence_llm_calls"`
	ChargedExtractionCalls          int            `json:"charged_extraction_calls"`
	ActualRuleAttempts              int            `json:"actual_rule_attempts"`
	ActualPublicSelectAttempts      int            `json:"actual_public_select_attempts"`
	ActualCodeRAGAttempts           int            `json:"actual_code_rag_attempts"`
	ActualPublicLogicalRetrievals   int            `json:"actual_public_logical_retrievals"`
	ActualCodeLogicalRetrievals     int            `json:"actual_code_logical_retrievals"`
	PublicEmbeddingCalls            int            `json:"public_embedding_calls"`
	PublicMilvusSearchCalls         int            `json:"public_milvus_search_calls"`
	CodeEmbeddingCalls              int            `json:"code_embedding_calls"`
	CodeMilvusSearchCalls           int            `json:"code_milvus_search_calls"`
	CodeChatModelCalls              int            `json:"code_chat_model_calls"`
	QuestionBasisReadCalls          int            `json:"question_basis_read_calls"`
	PublicationCheckCalls           int            `json:"publication_check_calls"`
	BasisSourceReadbackCalls        int            `json:"basis_source_readback_calls"`
	BasisAssessmentPoints           int            `json:"basis_assessment_points"`
	BasisRelevantPoints             int            `json:"basis_relevant_points"`
	BasisEvidenceCandidates         int            `json:"basis_evidence_candidates"`
	PreviousBasisReuseCount         int            `json:"previous_basis_reuse_count"`
	BasisReusedWithoutSearchClaims  int            `json:"basis_reused_without_search_claims"`
	DuplicateEvidenceItems          int            `json:"duplicate_evidence_items"`
	CodeSourceReadbackCalls         int            `json:"code_source_readback_calls"`
	CodeReusedEvidenceReadSuccesses int            `json:"code_reused_evidence_read_successes"`
	CodeFinalReusedEvidenceCount    int            `json:"code_final_reused_evidence_count"`
	CodeReusedEvidenceIDs           []string       `json:"code_reused_evidence_ids"`
	CodeNewRetrievalRepositoryReads int            `json:"code_new_retrieval_repository_reads"`
	ReusedEvidenceCount             int            `json:"reused_evidence_count"`
	BudgetFilteredEvidence          int            `json:"budget_filtered_evidence"`
	FinalEvidenceCount              int            `json:"final_evidence_count"`
	SourceBytes                     int            `json:"source_bytes"`
	ContextBytes                    int            `json:"context_bytes"`
	TokenizerStates                 []d.TokenState `json:"tokenizer_states"`
	PublishedRuleResults            int            `json:"published_rule_results"`
	PublishedPublicEvidence         int            `json:"published_public_evidence"`
	PublishedPrivateEvidence        int            `json:"published_private_evidence"`
	EvidenceInputsPrepared          int            `json:"evidence_inputs_prepared"`
	ActualEvidenceGenerate          int            `json:"actual_evidence_generate"`
	ActualModelCalls                int            `json:"actual_model_calls"`
	SucceededTasks                  int            `json:"succeeded_tasks"`
	FailedTasks                     int            `json:"failed_tasks"`
	CanceledTasks                   int            `json:"canceled_tasks"`
}

type Stage53EvidenceSignal struct {
	TaskID         string                     `json:"task_id"`
	ClaimID        string                     `json:"claim_id"`
	Method         fv.VerificationMethod      `json:"method"`
	EvidenceDomain fv.EvidenceDomain          `json:"evidence_domain"`
	State          fact.VerificationTaskState `json:"state"`
	Published      bool                       `json:"published"`
	Status         string                     `json:"status"`
	Reason         string                     `json:"reason,omitempty"`
	EvidenceIDs    []string                   `json:"evidence_ids"`
	SourceBytes    int                        `json:"source_bytes"`
	ContextBytes   int                        `json:"context_bytes"`
	TokenState     d.TokenState               `json:"tokenizer_state,omitempty"`
	Gaps           []string                   `json:"gaps"`
	Rule           *fact.RuleExecutionResult  `json:"rule,omitempty"`
	Public         []fact.RAGEvidence         `json:"public_evidence,omitempty"`
	Private        []ClaimCodeEvidence        `json:"private_evidence,omitempty"`
}

type Stage53BatchClaimInput struct {
	ClaimID         string                  `json:"claim_id"`
	RequiredDomains []fv.EvidenceDomain     `json:"required_domains"`
	Signals         []Stage53EvidenceSignal `json:"signals"`
	Status          string                  `json:"status"`
	Complete        bool                    `json:"complete"`
	Gaps            []string                `json:"gaps"`
}

type Stage53EvidenceBatchInput struct {
	Protocol string                   `json:"protocol"`
	BatchID  string                   `json:"batch_id"`
	ClaimIDs []string                 `json:"claim_ids"`
	Claims   []Stage53BatchClaimInput `json:"claims"`
	TaskIDs  []string                 `json:"task_ids"`
	Status   string                   `json:"status"`
	Complete bool                     `json:"complete"`
	Gaps     []string                 `json:"gaps"`
	Bytes    int                      `json:"bytes"`
}

type stage53CodePublication struct {
	result    CodeRAGVerificationResult
	published bool
	err       error
}

type stage53BatchRunner func(
	context.Context,
	*fact.VerificationBudgetLedger,
	fact.VerificationReservation,
	fact.VerificationTask,
	Stage53V2Config,
	fact.VerificationPlanV2,
	map[string]stage53CodePublication,
	*Stage53Metrics,
) (Stage53TaskResult, *Stage53EvidenceBatchInput)

// RunStage53V2 prepares, reserves and dispatches one explicit V2 Attempt. No
// executor is called before ReserveV2 succeeds. Evidence-batch tasks prepare
// input only; they do not call an Evidence Agent or produce a verdict.
func RunStage53V2(ctx context.Context, ledger *fact.VerificationBudgetLedger, config Stage53V2Config) (Stage53V2Result, error) {
	return runStageV2Attempt(ctx, ledger, config, prepareStage53Batch)
}

func runStageV2Attempt(ctx context.Context, ledger *fact.VerificationBudgetLedger, config Stage53V2Config, batchRunner stage53BatchRunner) (Stage53V2Result, error) {
	var out Stage53V2Result
	if ledger == nil || strings.TrimSpace(config.RequestID) == "" ||
		strings.TrimSpace(config.Answer) == "" || strings.TrimSpace(config.QuestionText) == "" {
		return out, fact.ErrVerificationBinding
	}
	request, err := ledger.SourceV2()
	if err != nil || !stage53ScopeMatches(config.Scope, request.Extraction.InputRef) {
		return out, fact.ErrVerificationBinding
	}
	answerHash, err := fv.AnswerHash(config.Answer)
	if err != nil || answerHash != request.Extraction.InputRef.AnswerHash {
		return out, fact.ErrVerificationBinding
	}
	budget := config.CodeBudget
	if budget == (d.SearchBudget{}) {
		budget = d.DefaultSearchBudget()
	}
	if budget.Validate() != nil {
		return out, d.ErrRequest
	}
	config.CodeBudget = budget
	proposal, err := ledger.PrepareV2(ctx)
	if err != nil {
		return out, err
	}
	if err := validateStage53Executors(proposal.Plan, config); err != nil {
		return out, err
	}
	if !stage53HasNewTasks(proposal.Plan) {
		out.Plan = proposal.Plan
		out.Tasks = []Stage53TaskResult{}
		out.Batches = []Stage53EvidenceBatchInput{}
		out.Metrics = stage53ReservationMetrics(proposal.Plan)
		out.Plan.Budget = proposal.Plan.Budget
		return out, nil
	}
	reservation, err := ledger.ReserveV2(ctx, config.RequestID, proposal)
	if err != nil {
		return out, err
	}
	request, plan, err := ledger.V2Source(config.RequestID)
	if err != nil {
		return out, err
	}
	out.Reservation, out.Plan = reservation, plan
	out.Tasks = make([]Stage53TaskResult, 0, len(reservation.Tasks))
	out.Batches = make([]Stage53EvidenceBatchInput, 0, len(plan.EvidenceBatches))
	out.Metrics = stage53ReservationMetrics(plan)

	codePublications := map[string]stage53CodePublication{}
	batchTasks := []fact.VerificationTask{}
	for _, task := range reservation.Tasks {
		if task.Kind == fact.VerificationEvidenceTask {
			batchTasks = append(batchTasks, task)
			continue
		}
		result := executeStage53Task(ctx, ledger, reservation, task, config, request, &out.Metrics, codePublications)
		out.Tasks = append(out.Tasks, result)
	}
	for _, task := range batchTasks {
		result, batch := batchRunner(ctx, ledger, reservation, task, config, plan, codePublications, &out.Metrics)
		out.Tasks = append(out.Tasks, result)
		if batch != nil {
			out.Batches = append(out.Batches, *batch)
		}
	}
	sort.Slice(out.Batches, func(i, j int) bool { return out.Batches[i].BatchID < out.Batches[j].BatchID })
	out.Metrics.PublishedRuleResults = countPublishedStage53(out.Tasks, fv.MethodRule)
	out.Metrics.PublishedPublicEvidence = countPublishedStage53(out.Tasks, fv.MethodRAG)
	out.Metrics.PublishedPrivateEvidence = countPublishedStage53(out.Tasks, fv.MethodCodeRAG)
	out.Metrics.ActualEvidenceGenerate = 0
	out.Metrics.ActualModelCalls = out.Metrics.CodeChatModelCalls
	sort.Strings(out.Metrics.CodeReusedEvidenceIDs)
	out.Metrics.CodeReusedEvidenceIDs = slices.Compact(out.Metrics.CodeReusedEvidenceIDs)
	return out, nil
}

func validateStage53Executors(plan fact.VerificationPlanV2, config Stage53V2Config) error {
	for _, claim := range plan.Claims {
		if claim.Disposition != fv.RoutePlanned {
			continue
		}
		for _, method := range claim.RequiredMethods {
			switch method {
			case fv.MethodRule:
				if config.Rule == nil {
					return fact.ErrVerificationBinding
				}
			case fv.MethodRAG:
				if config.Public == nil {
					return fact.ErrVerificationBinding
				}
			case fv.MethodCodeRAG:
				if config.Code == nil {
					return fact.ErrVerificationBinding
				}
			default:
				return fact.ErrVerificationBinding
			}
		}
	}
	return nil
}

func stage53HasNewTasks(plan fact.VerificationPlanV2) bool {
	for _, claim := range plan.Claims {
		if claim.Disposition == fv.RoutePlanned && claim.Demand.RuleCalls+claim.Demand.SelectCalls > 0 {
			return true
		}
	}
	return false
}

func executeStage53Task(
	ctx context.Context,
	ledger *fact.VerificationBudgetLedger,
	reservation fact.VerificationReservation,
	task fact.VerificationTask,
	config Stage53V2Config,
	request fact.VerificationRouteRequestV2,
	metrics *Stage53Metrics,
	codePublications map[string]stage53CodePublication,
) Stage53TaskResult {
	result := Stage53TaskResult{
		TaskID: task.ID, ClaimID: task.ClaimID, Kind: task.Kind,
		Method: task.Method, EvidenceDomain: task.EvidenceDomain,
	}
	var runErr error
	switch {
	case task.Kind == fact.VerificationRuleTask && task.Method == fv.MethodRule:
		metrics.ActualRuleAttempts++
		_, runErr = config.Rule.Execute(ctx, config.RequestID, task.ID)
		if runErr == nil {
			_, result.Published, runErr = config.Rule.Published(config.RequestID, task.ID)
		}
	case task.Kind == fact.VerificationSelectTask && task.Method == fv.MethodRAG && task.EvidenceDomain == fv.EvidenceDomainPublic:
		metrics.ActualPublicSelectAttempts++
		selected, selectErr := config.Public.ExecuteSelect(ctx, config.RequestID, task.ID)
		runErr = selectErr
		metrics.PublicEmbeddingCalls += selected.EmbeddingCalls
		metrics.PublicMilvusSearchCalls += selected.SearchCalls
		metrics.ActualPublicLogicalRetrievals += selected.LogicalSelectCalls
		if selectErr == nil {
			metrics.PublishedPublicEvidence++
			if selected.Payload != nil {
				metrics.FinalEvidenceCount += len(selected.Payload.Evidence)
				for _, evidence := range selected.Payload.Evidence {
					metrics.SourceBytes += len(evidence.Evidence.Chunk.Content)
				}
				if payload, marshalErr := json.Marshal(selected.Payload.Evidence); marshalErr == nil {
					metrics.ContextBytes += len(payload)
				}
			}
			result.Published = true
		}
	case task.Kind == fact.VerificationSelectTask && task.Method == fv.MethodCodeRAG && task.EvidenceDomain == fv.EvidenceDomainPrivate:
		metrics.ActualCodeRAGAttempts++
		var codeOut CodeRAGVerificationResult
		codeOut, runErr = executeStage53Code(ctx, ledger, reservation, task, config, request)
		publication := stage53CodePublication{result: codeOut, err: runErr}
		metrics.CodeEmbeddingCalls += codeOut.Metrics.EmbeddingCalls
		metrics.CodeMilvusSearchCalls += codeOut.Metrics.MilvusSearchCalls
		metrics.CodeChatModelCalls += codeOut.Metrics.ChatModelCalls
		metrics.QuestionBasisReadCalls += codeOut.Metrics.QuestionBasisReadCalls
		metrics.PublicationCheckCalls += codeOut.Metrics.PublicationCheckCalls
		metrics.BasisSourceReadbackCalls += codeOut.Metrics.BasisSourceReadbackCalls
		metrics.BasisAssessmentPoints += codeOut.Metrics.BasisAssessmentPoints
		metrics.BasisRelevantPoints += codeOut.Metrics.BasisRelevantPoints
		metrics.BasisEvidenceCandidates += codeOut.Metrics.BasisEvidenceCandidates
		metrics.PreviousBasisReuseCount += codeOut.Metrics.PreviousBasisReuseCount
		if codeOut.Metrics.BasisReusedWithoutSearch {
			metrics.BasisReusedWithoutSearchClaims++
		}
		metrics.DuplicateEvidenceItems += codeOut.Metrics.DuplicateEvidenceItems
		metrics.CodeSourceReadbackCalls += codeOut.Metrics.BasisSourceReadbackCalls
		metrics.CodeReusedEvidenceReadSuccesses += codeOut.Metrics.ReusedEvidenceReadCount
		metrics.CodeFinalReusedEvidenceCount += codeOut.Metrics.ReusedEvidenceCount
		for _, id := range codeOut.Metrics.ReusedEvidenceIDs {
			if !slices.Contains(metrics.CodeReusedEvidenceIDs, id) {
				metrics.CodeReusedEvidenceIDs = append(metrics.CodeReusedEvidenceIDs, id)
			}
		}
		metrics.CodeNewRetrievalRepositoryReads += sumStage53Reads(codeOut.Metrics.Evidence.FinalRepositoryReads)
		metrics.ReusedEvidenceCount += codeOut.Metrics.ReusedEvidenceCount
		metrics.ActualCodeLogicalRetrievals += codeOut.Metrics.LogicalCodeRAGCalls
		if codeOut.Metrics.Tokenizer != "" {
			metrics.TokenizerStates = append(metrics.TokenizerStates, codeOut.Metrics.Tokenizer)
		}
		if runErr == nil {
			metrics.BudgetFilteredEvidence += codeOut.Metrics.BudgetFilteredEvidence
			metrics.FinalEvidenceCount += codeOut.Metrics.FinalEvidenceCount
			metrics.SourceBytes += codeOut.Metrics.SourceBytes
			metrics.ContextBytes += codeOut.Metrics.ContextBytes
			publication.published = true
			result.Published = true
			metrics.PublishedPrivateEvidence++
		}
		codePublications[task.ID] = publication
	default:
		runErr = fact.ErrVerificationBinding
	}
	if state, stateErr := ledger.Task(reservation.ID, task.ID); stateErr == nil {
		result.State = state.State
	}
	countStage53State(metrics, result.State)
	if runErr != nil {
		result.Error = stage53ErrorClass(ctx, runErr)
	}
	return result
}

func executeStage53Code(
	ctx context.Context,
	ledger *fact.VerificationBudgetLedger,
	reservation fact.VerificationReservation,
	task fact.VerificationTask,
	config Stage53V2Config,
	request fact.VerificationRouteRequestV2,
) (CodeRAGVerificationResult, error) {
	var out CodeRAGVerificationResult
	if reservation.RequirementContentHash != request.Requirements.ContentHash ||
		reservation.TrustedProjectBuildID != request.PrivateProject.Project.SnapshotBuildID ||
		reservation.TrustedProjectManifestHash != request.PrivateProject.Project.SnapshotManifestHash {
		return out, fact.ErrVerificationBinding
	}
	routes, err := fact.SelectVerificationRoutesV2(ctx, config.Answer, request)
	if err != nil {
		return out, err
	}
	candidateOK := false
	for _, candidate := range routes.Candidates {
		if candidate.ClaimID == task.ClaimID && candidate.Disposition == fact.VerificationCandidateEligible &&
			candidate.PlanComplete && containsMethod(candidate.RequiredMethods, fv.MethodCodeRAG) {
			candidateOK = true
			break
		}
	}
	if !candidateOK {
		return out, fact.ErrVerificationBinding
	}
	codeRequest := CodeRAGVerificationRequest{
		Scope: config.Scope, QuestionText: config.QuestionText, ClaimID: task.ClaimID,
		Answer: config.Answer, RouteRequest: request, Routes: routes, Budget: config.CodeBudget,
	}
	var codeErr error
	err = ledger.RunReserved(ctx, reservation.ID, task.ID, func(runCtx context.Context) error {
		out, codeErr = config.Code.Run(runCtx, codeRequest)
		if codeErr != nil {
			return codeErr
		}
		return validateStage53CodeBinding(out, task, request)
	})
	if err != nil {
		return out, err
	}
	if codeErr != nil {
		return out, codeErr
	}
	return out, nil
}

func validateStage53CodeBinding(out CodeRAGVerificationResult, task fact.VerificationTask, request fact.VerificationRouteRequestV2) error {
	if out.ClaimID != task.ClaimID || out.Method != fv.MethodCodeRAG ||
		out.ExtractionContentHash != request.Requirements.ExtractionContentHash ||
		out.RequirementContentHash != request.Requirements.ContentHash ||
		out.Scope.OwnerID != request.PrivateProject.Project.OwnerID ||
		out.Scope.ProjectID != request.PrivateProject.Project.ProjectID ||
		out.Scope.VersionID != request.PrivateProject.Project.VersionID ||
		string(out.Snapshot.BuildID) != request.PrivateProject.Project.SnapshotBuildID ||
		string(out.Snapshot.ManifestHash) != request.PrivateProject.Project.SnapshotManifestHash {
		return fact.ErrVerificationBinding
	}
	return nil
}

func prepareStage53Batch(
	ctx context.Context,
	ledger *fact.VerificationBudgetLedger,
	reservation fact.VerificationReservation,
	task fact.VerificationTask,
	config Stage53V2Config,
	plan fact.VerificationPlanV2,
	codePublications map[string]stage53CodePublication,
	metrics *Stage53Metrics,
) (Stage53TaskResult, *Stage53EvidenceBatchInput) {
	result := Stage53TaskResult{
		TaskID: task.ID, BatchID: task.BatchID, Kind: task.Kind,
	}
	input, err := buildStage53BatchInput(ctx, ledger, reservation, task, config, plan, codePublications)
	if err != nil {
		result.Error = stage53ErrorClass(ctx, err)
		if state, stateErr := ledger.Task(reservation.ID, task.ID); stateErr == nil {
			result.State = state.State
		}
		countStage53State(metrics, result.State)
		return result, nil
	}
	payload, err := json.Marshal(input)
	if err != nil {
		err = fact.ErrVerificationBinding
	} else {
		err = ledger.RunReserved(ctx, reservation.ID, task.ID, func(context.Context) error {
			input.Bytes = len(payload)
			return nil
		})
	}
	if err != nil {
		result.Error = stage53ErrorClass(ctx, err)
	}
	if state, stateErr := ledger.Task(reservation.ID, task.ID); stateErr == nil {
		result.State = state.State
		countStage53State(metrics, state.State)
	}
	if result.State == fact.VerificationSucceeded {
		result.Published = true // Published batch input, not a semantic evidence result.
		metrics.EvidenceInputsPrepared++
		return result, &input
	}
	return result, nil
}

func buildStage53BatchInput(
	ctx context.Context,
	ledger *fact.VerificationBudgetLedger,
	reservation fact.VerificationReservation,
	task fact.VerificationTask,
	config Stage53V2Config,
	plan fact.VerificationPlanV2,
	codePublications map[string]stage53CodePublication,
) (Stage53EvidenceBatchInput, error) {
	out := Stage53EvidenceBatchInput{
		Protocol: Stage53BatchInputProtocol, BatchID: task.BatchID,
		ClaimIDs: append([]string(nil), task.ClaimIDs...), TaskIDs: append([]string(nil), task.DependsOn...),
		Claims: []Stage53BatchClaimInput{}, Gaps: []string{},
	}
	claimsByID := map[string]fact.ClaimVerificationPlanV2{}
	for _, claim := range plan.Claims {
		claimsByID[claim.ClaimID] = claim
	}
	tasksByID := map[string]fact.VerificationTask{}
	for _, item := range reservation.Tasks {
		tasksByID[item.ID] = item
	}
	dependenciesByClaim := map[string][]fact.VerificationTask{}
	seenDependencies := map[string]bool{}
	for _, taskID := range task.DependsOn {
		dependency, exists := tasksByID[taskID]
		if !exists || seenDependencies[taskID] || dependency.ReservationID != reservation.ID ||
			!slices.Contains(task.ClaimIDs, dependency.ClaimID) {
			return out, fact.ErrVerificationBinding
		}
		seenDependencies[taskID] = true
		claim, exists := claimsByID[dependency.ClaimID]
		if !exists || claim.Disposition != fv.RoutePlanned ||
			!slices.Contains(claim.RequiredMethods, dependency.Method) ||
			!stage53TaskDomainMatchesPlan(dependency, claim) {
			return out, fact.ErrVerificationBinding
		}
		dependenciesByClaim[dependency.ClaimID] = append(dependenciesByClaim[dependency.ClaimID], dependency)
	}
	for _, claimID := range task.ClaimIDs {
		claim, exists := claimsByID[claimID]
		if !exists || claim.Disposition != fv.RoutePlanned {
			return out, fact.ErrVerificationBinding
		}
		for _, method := range claim.RequiredMethods {
			count := 0
			for _, dependency := range dependenciesByClaim[claimID] {
				if dependency.Method == method {
					count++
				}
			}
			if count != 1 {
				return out, fact.ErrVerificationDependency
			}
		}
	}
	for _, claimID := range task.ClaimIDs {
		claim := claimsByID[claimID]
		claimInput := Stage53BatchClaimInput{
			ClaimID: claimID, RequiredDomains: append([]fv.EvidenceDomain(nil), claim.RequiredDomains...),
			Signals: []Stage53EvidenceSignal{}, Complete: true, Gaps: []string{},
		}
		for _, dependency := range dependenciesByClaim[claimID] {
			state, err := ledger.Task(reservation.ID, dependency.ID)
			if err != nil || state.State == fact.VerificationReserved || state.State == fact.VerificationRunning {
				return out, fact.ErrVerificationDependency
			}
			signal, err := stage53EvidenceSignal(ctx, reservation, state, config, codePublications)
			if err != nil {
				return out, err
			}
			claimInput.Signals = append(claimInput.Signals, signal)
			if !signal.Published || state.State != fact.VerificationSucceeded {
				claimInput.Complete = false
			}
			if signal.Status == "partial" || signal.Status == "no_match" ||
				signal.Status == "tokens_restricted" {
				claimInput.Complete = false
			}
			claimInput.Gaps = append(claimInput.Gaps, signal.Gaps...)
		}
		claimInput.Gaps = sortedUnique(claimInput.Gaps)
		claimInput.Status = stage53ClaimStatus(claimInput.Complete, claimInput.Signals)
		out.Claims = append(out.Claims, claimInput)
		if !claimInput.Complete {
			out.Gaps = append(out.Gaps, claimID+":"+claimInput.Status)
		}
	}
	out.Gaps = sortedUnique(out.Gaps)
	out.Complete = len(out.Claims) > 0 && allStage53ClaimsComplete(out.Claims)
	if out.Complete {
		out.Status = Stage53BatchReady
	} else if anyStage53ClaimUsable(out.Claims) {
		out.Status = Stage53BatchPartial
	} else {
		out.Status = Stage53BatchFailed
	}
	return out, nil
}

func stage53EvidenceSignal(
	ctx context.Context,
	reservation fact.VerificationReservation,
	task fact.VerificationTask,
	config Stage53V2Config,
	codePublications map[string]stage53CodePublication,
) (Stage53EvidenceSignal, error) {
	signal := Stage53EvidenceSignal{
		TaskID: task.ID, ClaimID: task.ClaimID, Method: task.Method,
		EvidenceDomain: task.EvidenceDomain, State: task.State,
		EvidenceIDs: []string{}, Gaps: []string{},
	}
	if task.State != fact.VerificationSucceeded {
		signal.Status = "failed"
		if task.State == fact.VerificationCanceled {
			signal.Status = "canceled"
		}
		signal.Gaps = append(signal.Gaps, string(task.State))
		return signal, nil
	}
	switch task.Method {
	case fv.MethodRule:
		rule, published, err := config.Rule.Published(reservation.RequestID, task.ID)
		if err != nil {
			return signal, err
		}
		if !published {
			return signal, fact.ErrVerificationBinding
		}
		signal.Published, signal.Status, signal.Rule = true, "succeeded", &rule
	case fv.MethodRAG:
		selected, published, err := config.Public.PublishedSelect(reservation.RequestID, task.ID)
		if err != nil {
			return signal, err
		}
		if !published {
			return signal, fact.ErrVerificationBinding
		}
		signal.Published, signal.Public = true, selected.Payload.Evidence
		signal.Reason = selected.Reason
		signal.Status = "succeeded"
		if len(selected.Payload.Evidence) == 0 {
			signal.Status = "no_match"
			signal.Gaps = append(signal.Gaps, "no_match")
		}
		for _, item := range selected.Payload.Evidence {
			signal.EvidenceIDs = append(signal.EvidenceIDs, item.CitationID)
			signal.SourceBytes += len(item.Evidence.Chunk.Content)
		}
	case fv.MethodCodeRAG:
		publication, exists := codePublications[task.ID]
		if !exists || !publication.published {
			return signal, fact.ErrVerificationBinding
		}
		private := publication.result
		signal.Published, signal.Private = true, private.Evidence
		signal.Reason, signal.SourceBytes, signal.ContextBytes = string(private.Status), private.Metrics.SourceBytes, private.Metrics.ContextBytes
		signal.TokenState = private.Metrics.Tokenizer
		signal.Gaps = append(signal.Gaps, private.Coverage.Gaps...)
		for _, item := range private.Evidence {
			signal.EvidenceIDs = append(signal.EvidenceIDs, item.Evidence.EvidenceID)
		}
		switch {
		case private.Metrics.Tokenizer == d.TokensRestricted:
			signal.Status = "tokens_restricted"
			signal.Private = []ClaimCodeEvidence{}
			signal.Gaps = append(signal.Gaps, "tokens_restricted")
		case private.Status == d.NoMatch:
			signal.Status = "no_match"
		case private.Status == d.Partial:
			signal.Status = "partial"
		case private.Status == d.Found:
			signal.Status = "succeeded"
		default:
			signal.Status = "failed"
		}
	default:
		return signal, fact.ErrVerificationBinding
	}
	sort.Strings(signal.EvidenceIDs)
	signal.Gaps = sortedUnique(signal.Gaps)
	select {
	case <-ctx.Done():
		return signal, ctx.Err()
	default:
		return signal, nil
	}
}

func stage53ReservationMetrics(plan fact.VerificationPlanV2) Stage53Metrics {
	out := Stage53Metrics{TokenizerStates: []d.TokenState{}}
	out.ChargedExtractionCalls = plan.Context.Budget.ChargedExtractionCalls
	seenFacts := map[string]bool{}
	for _, claim := range plan.Claims {
		if claim.Disposition != fv.RoutePlanned {
			continue
		}
		if !seenFacts[claim.ClaimID] {
			seenFacts[claim.ClaimID] = true
			out.ChargedFactUnits++
		}
		for _, method := range claim.RequiredMethods {
			switch method {
			case fv.MethodRule:
				out.ReservedRuleCalls++
			case fv.MethodRAG:
				out.ReservedSelectCalls++
				out.ReservedPublicSelectCalls++
			case fv.MethodCodeRAG:
				out.ReservedSelectCalls++
				out.ReservedCodeSelectCalls++
			}
		}
	}
	out.ReservedEvidenceBatches = len(plan.EvidenceBatches)
	out.ReservedEvidenceLLMCalls = len(plan.EvidenceBatches)
	return out
}

func countStage53State(metrics *Stage53Metrics, state fact.VerificationTaskState) {
	switch state {
	case fact.VerificationSucceeded:
		metrics.SucceededTasks++
	case fact.VerificationFailed:
		metrics.FailedTasks++
	case fact.VerificationCanceled:
		metrics.CanceledTasks++
	}
}

func countPublishedStage53(results []Stage53TaskResult, method fv.VerificationMethod) int {
	count := 0
	for _, result := range results {
		if result.Method == method && result.Published {
			count++
		}
	}
	return count
}

func stage53ErrorClass(ctx context.Context, err error) string {
	if ctx != nil && ctx.Err() != nil {
		return "context"
	}
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, d.ErrAuthorization):
		return "unauthorized"
	case errors.Is(err, d.ErrIntegrity):
		return "integrity"
	case errors.Is(err, d.ErrRequest):
		return "invalid_request"
	case errors.Is(err, fact.ErrVerificationTask):
		return "task_not_runnable"
	case errors.Is(err, fact.ErrVerificationDependency):
		return "dependency"
	default:
		return "execution_failed"
	}
}

func stage53ScopeMatches(scope ip.Scope, ref fv.InputRef) bool {
	return scope.UserID == ref.Owner.UserID && scope.ReportID == ref.Owner.ReportID &&
		scope.SessionID == ref.Owner.SessionID
}

func stage53ClaimStatus(complete bool, signals []Stage53EvidenceSignal) string {
	if complete {
		return "ready"
	}
	found := false
	for _, signal := range signals {
		if signal.Published && signal.Status != "failed" && signal.Status != "canceled" {
			found = true
		}
	}
	if found {
		return "partial"
	}
	return "failed"
}

func allStage53ClaimsComplete(claims []Stage53BatchClaimInput) bool {
	for _, claim := range claims {
		if !claim.Complete {
			return false
		}
	}
	return true
}

func anyStage53ClaimUsable(claims []Stage53BatchClaimInput) bool {
	for _, claim := range claims {
		if claim.Status == "ready" || claim.Status == "partial" {
			return true
		}
	}
	return false
}

func stage53TaskDomainMatchesPlan(task fact.VerificationTask, claim fact.ClaimVerificationPlanV2) bool {
	switch task.Method {
	case fv.MethodRule:
		return task.Kind == fact.VerificationRuleTask &&
			task.EvidenceDomain == fv.EvidenceDomainPublic &&
			slices.Contains(claim.Rules, task.Rule)
	case fv.MethodRAG:
		return task.Kind == fact.VerificationSelectTask &&
			task.EvidenceDomain == fv.EvidenceDomainPublic &&
			slices.Contains(claim.RequiredDomains, fv.EvidenceDomainPublic)
	case fv.MethodCodeRAG:
		return task.Kind == fact.VerificationSelectTask &&
			task.EvidenceDomain == fv.EvidenceDomainPrivate &&
			slices.Contains(claim.RequiredDomains, fv.EvidenceDomainPrivate)
	default:
		return false
	}
}

func sortedUnique(values []string) []string {
	out := append([]string(nil), values...)
	sort.Strings(out)
	return compactStrings(out)
}

func compactStrings(values []string) []string {
	if len(values) < 2 {
		return values
	}
	out := values[:1]
	for _, value := range values[1:] {
		if value != out[len(out)-1] {
			out = append(out, value)
		}
	}
	return out
}

func sumStage53Reads(reads map[string]int) int {
	total := 0
	for _, count := range reads {
		if count > 0 {
			total += count
		}
	}
	return total
}
