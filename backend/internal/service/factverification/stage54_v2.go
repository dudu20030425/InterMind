package factverification

import (
	"context"
	"fmt"
	"slices"
	"strings"

	fact "ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
)

type Stage54V2Config struct {
	Stage53V2Config
	Semantic         Stage54SemanticConfig
	BusinessContexts []Stage54BusinessContext
}

type Stage54BusinessContext struct {
	ClaimID           string
	CoreTarget        string
	EngineeringImpact string
	EvidenceIDs       []string
	// TrustedBasisHash is set only by the server-side project Fact builder after
	// validating the published Question Basis and its required project_fact
	// assessment point. Caller-provided text/evidence alone never upgrades a
	// private refutation's severity.
	TrustedBasisHash string
}

type Stage54V2Result struct {
	Stage53  Stage53V2Result
	Envelope fact.VerificationEnvelopeV2
	Metrics  fact.Stage54ExecutionMetrics
}

func RunStage54V2(ctx context.Context, ledger *fact.VerificationBudgetLedger, config Stage54V2Config) (Stage54V2Result, error) {
	if ledger == nil || config.Semantic.Model == nil {
		return Stage54V2Result{}, fact.ErrVerificationBinding
	}
	if config.Public != nil {
		if _, ok := config.Public.(interface {
			RecheckPublishedEvidence(context.Context, string, []string) error
		}); !ok {
			return Stage54V2Result{}, fact.ErrVerificationBinding
		}
	}
	if config.Code != nil {
		if _, ok := config.Code.(interface {
			RecheckCodeRAGPublication(context.Context, CodeRAGVerificationRequest, CodeRAGVerificationResult) (CodeRAGExecutionMetrics, error)
		}); !ok {
			return Stage54V2Result{}, fact.ErrVerificationBinding
		}
	}
	runner, err := newStage54EvidenceRunner(config.Semantic)
	if err != nil {
		return Stage54V2Result{}, err
	}
	result, err := runStageV2Attempt(ctx, ledger, config.Stage53V2Config, func(
		runCtx context.Context,
		l *fact.VerificationBudgetLedger,
		reservation fact.VerificationReservation,
		task fact.VerificationTask,
		stageConfig Stage53V2Config,
		plan fact.VerificationPlanV2,
		codePublications map[string]stage53CodePublication,
		metrics *Stage53Metrics,
	) (Stage53TaskResult, *Stage53EvidenceBatchInput) {
		return executeStage54Batch(runCtx, l, reservation, task, stageConfig, plan, codePublications, metrics, runner)
	})
	if err != nil {
		return Stage54V2Result{}, err
	}
	var request fact.VerificationRouteRequestV2
	var plan fact.VerificationPlanV2
	if result.Reservation.ID == "" {
		request, err = ledger.SourceV2()
		plan = result.Plan
	} else {
		request, plan, err = ledger.V2Source(config.RequestID)
	}
	if err != nil {
		return Stage54V2Result{}, err
	}
	budget, revision := ledger.SnapshotV2()
	envelope, err := finalizeStage54(result, runner, request, plan, budget, revision, config)
	if err != nil {
		return Stage54V2Result{}, fmt.Errorf("stage54 finalize: %w", err)
	}
	result.Metrics.ActualEvidenceGenerate = envelope.Metrics.ActualEvidenceGenerate
	result.Metrics.ActualModelCalls = envelope.Metrics.ActualEvidenceGenerate
	return Stage54V2Result{Stage53: result, Envelope: envelope, Metrics: envelope.Metrics}, nil
}

func finalizeStage54(
	result Stage53V2Result,
	runner *stage54EvidenceRunner,
	request fact.VerificationRouteRequestV2,
	plan fact.VerificationPlanV2,
	budget fact.VerificationBudgetV2,
	revision uint64,
	config Stage54V2Config,
) (fact.VerificationEnvelopeV2, error) {
	inputs := map[string]Stage53EvidenceBatchInput{}
	for _, input := range result.Batches {
		inputs[input.BatchID] = input
	}
	tasks := map[string]fact.VerificationTask{}
	for _, task := range result.Reservation.Tasks {
		tasks[task.ID] = task
	}
	states := map[string]fact.VerificationTaskState{}
	for _, task := range result.Tasks {
		states[task.TaskID] = task.State
	}
	envelope := fact.VerificationEnvelopeV2{
		SchemaVersion: fv.FusionV2, InputRef: request.Extraction.InputRef,
		ExtractionContentHash:  request.Requirements.ExtractionContentHash,
		RequirementContentHash: request.Requirements.ContentHash,
		Request:                request, Requirements: request.Requirements, Plan: plan,
		Budget: budget, BudgetRevision: revision, Reservation: result.Reservation,
		Tasks: func() []fact.VerificationTask {
			owned := append([]fact.VerificationTask{}, result.Reservation.Tasks...)
			for i := range owned {
				if state, ok := states[owned[i].ID]; ok {
					owned[i].State = state
				}
			}
			return owned
		}(),
		Claims:       make([]fact.ClaimVerificationV2, 0, len(plan.Claims)),
		BatchResults: []fact.JointBatchResultV2{},
		Metrics:      runner.Metrics(),
	}
	for _, claim := range plan.Claims {
		entry := extractionEntryV2(request, claim.ClaimID)
		verification := fact.ClaimVerificationV2{
			AtomicClaim: entry.Claim, PreliminaryLLM: entry.Preliminary,
			RequiredDomains:        slices.Clone(claim.RequiredDomains),
			MethodResults:          []fact.MethodVerificationResultV2{},
			CorrectionEvidenceRefs: []string{},
			CitationIDs:            []string{}, UncertaintyCodes: []string{}, OperationalErrors: []string{},
			FinalVerdict: ie.VerdictUnknown, FinalizationStatus: fv.Finalized,
			Severity: ie.SeverityNone, DecisionBasis: "unverified", Reason: string(claim.Reason),
		}
		switch claim.Disposition {
		case fv.RouteDeferred:
			verification.FinalizationStatus = fv.DeferredBudget
		case fv.RouteExcluded:
			verification.FinalizationStatus = fv.PlannedSkip
		case fv.RouteBlocked, fv.RouteDisposition("clarification"):
			verification.FinalizationStatus = fv.RiskBlocked
		}
		if claim.Disposition != fv.RoutePlanned {
			envelope.Claims = append(envelope.Claims, verification)
			continue
		}
		semantic := stage54SemanticForClaim(runner, claim.ClaimID)
		if semantic != nil {
			verification.Semantic = semantic
			for _, domain := range semantic.DomainResults {
				for _, citation := range domain.Citations {
					verification.CitationIDs = append(verification.CitationIDs, citation.CitationID)
				}
			}
		}
		signal := stage54ClaimSignal(inputs, claim.ClaimID)
		needsBatch := stage54ClaimNeedsEvidenceBatch(plan, claim.ClaimID)
		batchState, batchTaskID := stage54BatchState(result, claim.ClaimID, states)
		published, publicationOK := runner.Published(batchTaskID)
		modelClaimPresent := slices.ContainsFunc(published.InputClaims, func(input fv.JointClaimInputV2) bool {
			return input.ClaimID == claim.ClaimID
		})
		normalNoEvidence := needsBatch && batchState == fact.VerificationSucceeded &&
			publicationOK && !modelClaimPresent
		methods, ruleRaw, methodFailure, methodCancel := stage54Methods(
			request, claim, tasks, states, batchState, semantic, normalNoEvidence,
			signal, config.Stage53V2Config, result.Reservation.RequestID,
		)
		verification.MethodResults = methods
		if methodFailure {
			verification.FinalizationStatus = fv.FinalizationFailed
			verification.OperationalErrors = append(verification.OperationalErrors, "required_method_failed")
		} else if methodCancel {
			verification.FinalizationStatus = fv.FinalizationCanceled
			verification.OperationalErrors = append(verification.OperationalErrors, "required_method_canceled")
		} else if needsBatch {
			if status, code := stage54PostBatchStatus(batchState, semantic != nil, publicationOK, modelClaimPresent); code != "" {
				verification.FinalizationStatus = status
				verification.OperationalErrors = append(verification.OperationalErrors, code)
			}
		}
		ruleRelation := ""
		for _, method := range methods {
			if method.Method == fv.MethodRule {
				ruleRelation = method.Relation
			}
		}
		decideStage54Claim(&verification, claim, semantic, ruleRaw, ruleRelation,
			stage54BusinessContext(config.BusinessContexts, claim.ClaimID), methodFailure, methodCancel)
		if verification.CitationIDs == nil {
			verification.CitationIDs = []string{}
		}
		envelope.Claims = append(envelope.Claims, verification)
	}
	envelope.BatchResults = make([]fact.JointBatchResultV2, 0, len(runner.published))
	for _, value := range runner.published {
		envelope.BatchResults = append(envelope.BatchResults, value.Batch)
	}
	slices.SortFunc(envelope.BatchResults, func(a, b fact.JointBatchResultV2) int {
		return strings.Compare(a.BatchID, b.BatchID)
	})
	envelope.Metrics.ReservedEvidenceLLMCalls = len(plan.EvidenceBatches)
	if err := envelope.Validate(config.Answer); err != nil {
		return fact.VerificationEnvelopeV2{}, err
	}
	countStage54FinalMetrics(&envelope.Metrics, envelope.Claims)
	return envelope, nil
}

func extractionEntryV2(request fact.VerificationRouteRequestV2, claimID string) fv.ExtractionEntry {
	for _, entry := range request.Extraction.Entries {
		if entry.Claim.ClaimID == claimID {
			return entry
		}
	}
	return fv.ExtractionEntry{}
}

func stage54SemanticForClaim(runner *stage54EvidenceRunner, claimID string) *fact.ClaimSemanticResultV2 {
	for _, batch := range runner.published {
		for _, result := range batch.Semantic {
			if result.ClaimID == claimID {
				owned := cloneSemanticResult(result)
				return &owned
			}
		}
	}
	return nil
}

func cloneSemanticResult(result fact.ClaimSemanticResultV2) fact.ClaimSemanticResultV2 {
	out := result
	out.DomainResults = slices.Clone(result.DomainResults)
	for i := range out.DomainResults {
		out.DomainResults[i].Citations = slices.Clone(out.DomainResults[i].Citations)
	}
	out.Unresolved = slices.Clone(result.Unresolved)
	return out
}

func stage54ClaimSignal(inputs map[string]Stage53EvidenceBatchInput, claimID string) *Stage53EvidenceSignal {
	for _, input := range inputs {
		for _, claim := range input.Claims {
			if claim.ClaimID != claimID {
				continue
			}
			for i := range claim.Signals {
				if claim.Signals[i].Published && claim.Signals[i].Rule != nil {
					return &claim.Signals[i]
				}
			}
		}
	}
	return nil
}

func stage54BatchState(result Stage53V2Result, claimID string, states map[string]fact.VerificationTaskState) (fact.VerificationTaskState, string) {
	for _, task := range result.Reservation.Tasks {
		if task.Kind == fact.VerificationEvidenceTask && slices.Contains(task.ClaimIDs, claimID) {
			return states[task.ID], task.ID
		}
	}
	return "", ""
}

func stage54ClaimNeedsEvidenceBatch(plan fact.VerificationPlanV2, claimID string) bool {
	for _, batch := range plan.EvidenceBatches {
		if slices.Contains(batch.ClaimIDs, claimID) {
			return true
		}
	}
	return false
}

func stage54PostBatchStatus(
	batchState fact.VerificationTaskState,
	semanticPresent bool,
	publicationPresent bool,
	modelClaimPresent bool,
) (fv.FinalizationStatus, string) {
	if batchState == fact.VerificationReserved || batchState == fact.VerificationRunning || batchState == "" {
		return fv.Pending, "evidence_batch_pending"
	}
	if batchState == fact.VerificationSucceeded && !semanticPresent &&
		(!publicationPresent || modelClaimPresent) {
		return fv.FinalizationFailed, "semantic_result_missing_after_success"
	}
	return "", ""
}

func stage54Methods(
	request fact.VerificationRouteRequestV2,
	claim fact.ClaimVerificationPlanV2,
	tasks map[string]fact.VerificationTask,
	states map[string]fact.VerificationTaskState,
	batchState fact.VerificationTaskState,
	semantic *fact.ClaimSemanticResultV2,
	normalNoEvidence bool,
	signal *Stage53EvidenceSignal,
	config Stage53V2Config,
	requestID string,
) ([]fact.MethodVerificationResultV2, *rules.RuleResult, bool, bool) {
	methods := []fact.MethodVerificationResultV2{}
	var raw *rules.RuleResult
	failed, canceled := stage54ClaimMethodTerminalFailure(claim, tasks, states)
	for _, method := range claim.RequiredMethods {
		var task fact.VerificationTask
		found := false
		for _, candidate := range tasks {
			if candidate.ClaimID == claim.ClaimID && candidate.Method == method {
				task, found = candidate, true
				break
			}
		}
		if !found {
			methods = append(methods, fact.MethodVerificationResultV2{
				Method: method, ExecutionStatus: "failed", Reason: "task_missing",
			})
			failed = true
			continue
		}
		state := states[task.ID]
		m := fact.MethodVerificationResultV2{
			Method: method, TaskID: task.ID, ReservationID: task.ReservationID,
			ExecutionStatus: string(state), Reason: "result_not_published",
		}
		if state == fact.VerificationFailed {
			failed = true
		}
		if state == fact.VerificationCanceled {
			canceled = true
		}
		if method == fv.MethodRule {
			if state == fact.VerificationSucceeded {
				if signal != nil && signal.Rule != nil && signal.Rule.Result != nil {
					raw = signal.Rule.Result
				} else if config.Rule != nil {
					if published, ok, publishedErr := config.Rule.Published(requestID, task.ID); publishedErr == nil && ok && published.Result != nil {
						raw = published.Result
					}
				}
			}
			if raw != nil {
				rawRelation := fact.TrustedNumericBusinessRelationV2(*raw, request.Context.Topic)
				m.Relation = rawRelation
				m.Coverage = semanticRuleCoverage(raw.Check.Input.Coverage.Coverage)
				m.Reason = raw.ReasonCode
				m.ExpectedForm = raw.ExpectedForm
				m.SemanticSignature = raw.Check.Input.SemanticSignature
				m.Form = raw.Check.Input.Form
				m.Bindings = append([]rules.InputBinding{}, raw.Check.Input.Bindings...)
			} else if state == fact.VerificationSucceeded {
				failed = true
				m.Reason = "rule_result_missing"
			}
		} else if state == fact.VerificationSucceeded {
			domain := fv.EvidenceDomainPublic
			m.Domain = domain
			if method == fv.MethodCodeRAG {
				m.Domain = fv.EvidenceDomainPrivate
			}
			if semantic != nil {
				if domainResult, ok := stage54DomainResult(semantic, m.Domain); ok {
					m.Relation = domainResult.Relation
					m.Coverage = domainResult.Coverage
					m.Reason = domainResult.Reason
					for _, citation := range domainResult.Citations {
						m.CitationIDs = append(m.CitationIDs, citation.CitationID)
					}
				} else if batchState == fact.VerificationFailed {
					failed = true
					m.Reason = "semantic_batch_failed"
				} else if batchState == fact.VerificationCanceled {
					canceled = true
					m.Reason = "semantic_batch_canceled"
				} else {
					m.Relation, m.Coverage, m.Reason = "insufficient", fv.SemanticCoverageNone, "semantic_result_missing"
				}
			} else if batchState == fact.VerificationFailed {
				failed = true
				m.Reason = "semantic_batch_failed"
			} else if batchState == fact.VerificationCanceled {
				canceled = true
				m.Reason = "semantic_batch_canceled"
			} else if failed {
				m.Reason = "not_evaluated_required_method_failed"
			} else if canceled {
				m.Reason = "not_evaluated_required_method_canceled"
			} else {
				m.Relation, m.Coverage, m.Reason = "insufficient", fv.SemanticCoverageNone, "semantic_result_missing"
				if normalNoEvidence {
					m.Reason = "no_model_evidence"
				}
			}
		}
		methods = append(methods, m)
	}
	return methods, raw, failed, canceled
}

func stage54ClaimMethodTerminalFailure(
	claim fact.ClaimVerificationPlanV2,
	tasks map[string]fact.VerificationTask,
	states map[string]fact.VerificationTaskState,
) (failed, canceled bool) {
	for _, method := range claim.RequiredMethods {
		found := false
		for _, task := range tasks {
			if task.ClaimID != claim.ClaimID || task.Method != method {
				continue
			}
			found = true
			switch states[task.ID] {
			case fact.VerificationFailed:
				failed = true
			case fact.VerificationCanceled:
				canceled = true
			}
			break
		}
		if !found {
			failed = true
		}
	}
	return failed, canceled
}

func semanticRuleCoverage(coverage fv.RuleCoverage) fv.SemanticCoverageV2 {
	switch coverage {
	case fv.CoverageFull:
		return fv.SemanticCoverageFull
	case fv.CoveragePartial:
		return fv.SemanticCoveragePartial
	default:
		return fv.SemanticCoverageNone
	}
}

func stage54DomainResult(semantic *fact.ClaimSemanticResultV2, domain fv.EvidenceDomain) (fact.DomainSemanticResultV2, bool) {
	for _, result := range semantic.DomainResults {
		if result.Domain == domain {
			return result, true
		}
	}
	return fact.DomainSemanticResultV2{}, false
}

func decideStage54Claim(
	verification *fact.ClaimVerificationV2,
	route fact.ClaimVerificationPlanV2,
	semantic *fact.ClaimSemanticResultV2,
	raw *rules.RuleResult,
	ruleRelation string,
	business *Stage54BusinessContext,
	failed, canceled bool,
) {
	if failed {
		verification.Reason = "required_method_failed"
		return
	}
	if canceled {
		verification.Reason = "required_method_canceled"
		return
	}
	if verification.FinalizationStatus != fv.Finalized {
		return
	}
	relations := map[fv.EvidenceDomain]string{}
	coverages := map[fv.EvidenceDomain]fv.SemanticCoverageV2{}
	citationIDs := []string{}
	if semantic != nil {
		citationIDs = append(citationIDs, citationIDsOfSemantic(*semantic)...)
		for _, domain := range semantic.DomainResults {
			relations[domain.Domain] = domain.Relation
			coverages[domain.Domain] = domain.Coverage
		}
	}
	if raw != nil && ruleRelation != "" && raw.Check.Input.Coverage.Coverage == fv.CoverageFull {
		existing, hasExisting := relations[fv.EvidenceDomainPublic]
		switch {
		case hasExisting && existing == "conflict":
			relations[fv.EvidenceDomainPublic] = "conflict"
		case hasExisting && existing != "" && existing != ruleRelation &&
			existing != "insufficient" && ruleRelation != "insufficient":
			relations[fv.EvidenceDomainPublic] = "conflict"
			coverages[fv.EvidenceDomainPublic] = fv.SemanticCoverageFull
		case !hasExisting || existing == "insufficient":
			relations[fv.EvidenceDomainPublic] = ruleRelation
			coverages[fv.EvidenceDomainPublic] = fv.SemanticCoverageFull
		}
	}
	supportDomains, conflicts, insufficient := 0, 0, 0
	for _, domain := range route.RequiredDomains {
		relation, ok := relations[domain]
		if !ok {
			insufficient++
			continue
		}
		switch relation {
		case "supports":
			if coverages[domain] == fv.SemanticCoverageFull {
				supportDomains++
			} else {
				insufficient++
			}
		case "refutes":
			if coverages[domain] != fv.SemanticCoverageFull {
				insufficient++
			}
		case "conflict":
			conflicts++
		default:
			insufficient++
		}
	}
	verification.CitationIDs = sortedUnique(citationIDs)
	if conflicts > 0 || semantic != nil && semantic.OverallRelation == "conflict" {
		verification.DecisionBasis, verification.Reason = "conflict", "conflicting_evidence"
		verification.UncertaintyCodes = append(verification.UncertaintyCodes, "conflicting_evidence")
		return
	}
	if len(route.RequiredDomains) == 1 && raw != nil &&
		ruleRelation == string(rules.Refutes) && raw.Check.Input.Coverage.Coverage == fv.CoverageFull {
		severity := stage54RuleSeverity(raw, verification.AtomicClaim, route)
		if severity != ie.SeverityNone && raw.ExpectedForm != "" {
			verification.FinalVerdict, verification.Severity = ie.VerdictIncorrect, severity
			verification.Correction, verification.Reason = raw.ExpectedForm, raw.ReasonCode
			verification.CorrectionSupportStatus = fv.CorrectionSupportSupported
			verification.DecisionBasis = "rule_refuted"
			return
		}
	}
	if raw != nil && ruleRelation == string(rules.Supports) && len(route.RequiredMethods) == 1 &&
		route.RequiredMethods[0] == fv.MethodRule && raw.Check.Input.Coverage.Coverage == fv.CoverageFull {
		verification.FinalVerdict = ie.VerdictCorrect
		verification.DecisionBasis, verification.Reason = "rule_verified", raw.ReasonCode
		return
	}
	if semantic == nil {
		verification.Reason = "semantic_result_missing"
		verification.UncertaintyCodes = append(verification.UncertaintyCodes, "semantic_result_missing")
		return
	}
	wholeRefuted := stage54WholeRefutation(route, relations, coverages)
	if semantic.OverallRelation == "refutes" && wholeRefuted {
		severity := stage54SemanticSeverity(verification.AtomicClaim, route, business, semantic)
		if severity != ie.SeverityNone {
			verification.FinalVerdict, verification.Severity = ie.VerdictIncorrect, severity
			verification.Reason = semantic.OverallReason
			verification.DecisionBasis = "semantic_refuted"
			if stage54SemanticCorrectionAvailable(*semantic) {
				verification.Correction = semantic.CorrectionText
				verification.CorrectionSupportStatus = fv.CorrectionSupportSupported
				verification.CorrectionEvidenceRefs = slices.Clone(semantic.CorrectionEvidenceRefs)
			} else {
				verification.Correction = ""
				verification.CorrectionSupportStatus = fv.CorrectionSupportUnavailable
				verification.CorrectionEvidenceRefs = []string{}
			}
			return
		}
	}
	if semantic.NecessaryPremise {
		verification.UncertaintyCodes = append(verification.UncertaintyCodes, "necessary_premise_untrusted")
	}
	requiredDomains := len(route.RequiredDomains)
	if semantic.OverallRelation == "supports" && supportDomains == requiredDomains && insufficient == 0 && conflicts == 0 {
		verification.FinalVerdict = ie.VerdictCorrect
		verification.DecisionBasis, verification.Reason = "semantic_all_domains_supported", semantic.OverallReason
		return
	}
	verification.Reason = semantic.OverallReason
	if verification.Reason == "" {
		verification.Reason = "evidence_insufficient"
	}
	verification.UncertaintyCodes = append(verification.UncertaintyCodes, "evidence_insufficient")
}

func citationIDsOfSemantic(semantic fact.ClaimSemanticResultV2) []string {
	out := []string{}
	for _, domain := range semantic.DomainResults {
		for _, citation := range domain.Citations {
			out = append(out, citation.CitationID)
		}
	}
	return out
}

func stage54WholeRefutation(
	route fact.ClaimVerificationPlanV2,
	relations map[fv.EvidenceDomain]string,
	coverages map[fv.EvidenceDomain]fv.SemanticCoverageV2,
) bool {
	if len(route.RequiredDomains) == 0 {
		return false
	}
	for _, domain := range route.RequiredDomains {
		if coverages[domain] != fv.SemanticCoverageFull || relations[domain] != "refutes" {
			return false
		}
	}
	return true
}

// stage54SemanticCorrectionAvailable accepts a natural-language correction
// only when it is separated from the refutation verdict and explicitly bound
// to legal citations from full-refutes domains. It never requires the whole
// correction sentence to appear verbatim in source code.
func stage54SemanticCorrectionAvailable(semantic fact.ClaimSemanticResultV2) bool {
	if semantic.CorrectionSupportStatus != fv.CorrectionSupportSupported ||
		strings.TrimSpace(semantic.CorrectionText) == "" ||
		len(semantic.CorrectionText) > 2048 || len(semantic.CorrectionEvidenceRefs) == 0 ||
		len(semantic.Unresolved) != 0 {
		return false
	}
	allowed := map[string]bool{}
	for _, domain := range semantic.DomainResults {
		if domain.Relation != "refutes" || domain.Coverage != fv.SemanticCoverageFull {
			continue
		}
		for _, citation := range domain.Citations {
			if citation.CitationID != "" {
				allowed[citation.CitationID] = true
			}
		}
	}
	seen := map[string]bool{}
	for _, ref := range semantic.CorrectionEvidenceRefs {
		if ref == "" || seen[ref] || !allowed[ref] {
			return false
		}
		seen[ref] = true
	}
	return true
}

func stage54PublicSeverity(claim fv.AtomicClaim, route fact.ClaimVerificationPlanV2) ie.Severity {
	if route.Risk.EffectiveCriticality == fv.Core {
		switch claim.ClaimType {
		case ie.ClaimTypeDefinition, ie.ClaimTypeFormula, ie.ClaimTypePrinciple, ie.ClaimTypeComplexity:
			return ie.SeverityE2
		}
	}
	if route.Risk.EffectiveCriticality == fv.Secondary {
		return ie.SeverityE1
	}
	return ie.SeverityNone
}

func stage54RuleSeverity(raw *rules.RuleResult, claim fv.AtomicClaim, route fact.ClaimVerificationPlanV2) ie.Severity {
	if raw != nil && raw.Relation == rules.Refutes {
		return ie.SeverityE2
	}
	return stage54PublicSeverity(claim, route)
}

func stage54SemanticSeverity(
	claim fv.AtomicClaim,
	route fact.ClaimVerificationPlanV2,
	business *Stage54BusinessContext,
	semantic *fact.ClaimSemanticResultV2,
) ie.Severity {
	hasPrivate := slices.Contains(route.RequiredDomains, fv.EvidenceDomainPrivate)
	if !hasPrivate {
		return stage54PublicSeverity(claim, route)
	}
	if route.Risk.EffectiveCriticality == fv.Secondary {
		return ie.SeverityE1
	}
	// A core private refutation is E2 only when the server has bound it to a
	// validated, publication-bound Question Basis with a required project_fact
	// assessment point and source evidence IDs. Caller-provided text alone is
	// never sufficient to upgrade private severity.
	if semantic != nil && semantic.OverallRelation == "refutes" &&
		business != nil && strings.TrimSpace(business.CoreTarget) != "" &&
		len(business.EvidenceIDs) > 0 && validTrustedBasisHash(business.TrustedBasisHash) {
		return ie.SeverityE2
	}
	return ie.SeverityNone
}

func validTrustedBasisHash(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, r := range value {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			return false
		}
	}
	return true
}

func stage54BusinessContext(contexts []Stage54BusinessContext, claimID string) *Stage54BusinessContext {
	for i := range contexts {
		if contexts[i].ClaimID == claimID {
			owned := contexts[i]
			owned.EvidenceIDs = slices.Clone(contexts[i].EvidenceIDs)
			return &owned
		}
	}
	return nil
}

func countStage54FinalMetrics(metrics *fact.Stage54ExecutionMetrics, claims []fact.ClaimVerificationV2) {
	for _, claim := range claims {
		switch claim.FinalVerdict {
		case ie.VerdictCorrect:
			metrics.CorrectClaims++
		case ie.VerdictIncorrect:
			metrics.IncorrectClaims++
		default:
			metrics.UnknownClaims++
		}
		metrics.FinalizationCounts = append(metrics.FinalizationCounts, string(claim.FinalizationStatus))
		metrics.SeverityCounts = append(metrics.SeverityCounts, string(claim.Severity))
	}
}
