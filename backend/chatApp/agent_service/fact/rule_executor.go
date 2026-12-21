package fact

import (
	"context"
	"fmt"
	"reflect"
	"slices"

	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

// One executor reuses the orchestrator's existing single-Attempt ledger and the
// exact Registry that sealed its checks. It owns no budget, task state or cache.
type RuleExecutor struct {
	registry  *rules.Registry
	ledger    *VerificationBudgetLedger
	published map[string]RuleExecutionResult // guarded by ledger.mu; successful payloads only
	checks    map[ruleExecutionKey]rules.ApplicabilityResult
}

type ruleExecutionKey struct {
	claim string
	rule  fv.RuleReference
}

// Result is present only after this call obtained permission and the ledger
// finalized the task successfully. State is the actual ledger state, not a
// second lifecycle. A rejected replay can report a terminal State with no Result.
type RuleExecutionResult struct {
	ReservationID, TaskID, ClaimID string
	Rule                           fv.RuleReference
	CheckRef                       string
	State                          VerificationTaskState
	Result                         *rules.RuleResult
}

func NewRuleExecutor(registry *rules.Registry, ledger *VerificationBudgetLedger, checks []rules.ApplicabilityResult) (*RuleExecutor, error) {
	if registry == nil || ledger == nil || ledger.id == 0 || len(checks) > fv.MaxRoutingRuleChecks {
		return nil, ErrVerificationBinding
	}
	owned := make([]rules.ApplicabilityResult, len(checks))
	for i, c := range checks {
		owned[i] = c.Clone() // Keeps the authentic runtime seal, owns mutable slices.
	}
	// req/answer are independently owned and immutable after ledger construction.
	// Catalog authenticates every seal against this exact Registry and source.
	catalog, err := registry.Catalog(ledger.answer, ledger.req, owned)
	if err != nil {
		return nil, fmt.Errorf("rule executor catalog: %w: %v", ErrVerificationBinding, err)
	}
	if !reflect.DeepEqual(catalog, ledger.req.Context.Rules) {
		return nil, ErrVerificationBinding
	}
	e := &RuleExecutor{registry: registry, ledger: ledger, published: map[string]RuleExecutionResult{}, checks: make(map[ruleExecutionKey]rules.ApplicabilityResult, len(owned))}
	for _, c := range owned {
		e.checks[ruleExecutionKey{c.Applicability.ClaimID, c.Applicability.Rule}] = c
	}
	return e, nil
}

type authorizedRuleTask struct {
	reservation VerificationReservation
	task        VerificationTask
	check       rules.ApplicabilityResult
}

func (e *RuleExecutor) authorize(requestID, taskID string) (authorizedRuleTask, error) {
	if e == nil || e.registry == nil || e.ledger == nil {
		return authorizedRuleTask{}, ErrVerificationBinding
	}
	l := e.ledger
	r, err := l.Reservation(requestID)
	if err != nil {
		return authorizedRuleTask{}, err
	}
	t, err := l.Task(r.ID, taskID)
	if err != nil || t.Kind != VerificationRuleTask {
		return authorizedRuleTask{}, ErrVerificationTask
	}
	// The committed plan is immutable. Read the authoritative record under the
	// existing mutex, then validate outside it; no caller-chosen plan is accepted.
	l.mu.Lock()
	record := l.reservations[requestID]
	if record == nil {
		l.mu.Unlock()
		return authorizedRuleTask{}, ErrVerificationBinding
	}
	plan := record.proposal.Plan
	var planV2 *VerificationPlanV2
	if record.v2Proposal != nil {
		owned := cloneVerificationPlanV2(record.v2Proposal.Plan)
		planV2 = &owned
	}
	l.mu.Unlock()
	if r.InputRef != l.req.Extraction.InputRef || r.ExtractionContentHash != l.req.ExtractionContentHash {
		return authorizedRuleTask{}, ErrVerificationBinding
	}
	catalogSnapshot := plan.Context.Rules.SnapshotID
	if planV2 != nil {
		if r.RequirementContentHash != planV2.RequirementContentHash ||
			r.TrustedProjectBuildID != planV2.PrivateProject.Project.SnapshotBuildID ||
			r.TrustedProjectManifestHash != planV2.PrivateProject.Project.SnapshotManifestHash {
			return authorizedRuleTask{}, ErrVerificationBinding
		}
		catalogSnapshot = planV2.Context.Rules.SnapshotID
	} else if plan.InputRef != r.InputRef || plan.ExtractionContentHash != r.ExtractionContentHash {
		return authorizedRuleTask{}, ErrVerificationBinding
	}
	if catalogSnapshot != e.registry.SnapshotID() {
		return authorizedRuleTask{}, ErrVerificationBinding
	}
	c, ok := e.checks[ruleExecutionKey{t.ClaimID, t.Rule}]
	if !ok || c.Input.InputRef != r.InputRef || c.Input.ExtractionContentHash != r.ExtractionContentHash || c.Input.ClaimID != t.ClaimID || c.Input.Rule != t.Rule ||
		c.Input.CatalogSnapshotID != catalogSnapshot || c.Applicability.Status != fv.RuleApplicable || c.Applicability.Coverage != fv.CoverageFull && c.Applicability.Coverage != fv.CoveragePartial {
		return authorizedRuleTask{}, ErrVerificationBinding
	}
	if planV2 != nil {
		for _, route := range planV2.Claims {
			if route.ClaimID != t.ClaimID || route.Disposition != fv.RoutePlanned ||
				!slices.Contains(route.RequiredMethods, fv.MethodRule) || route.Demand.RuleCalls != 1 ||
				len(route.Rules) != 1 || route.Rules[0] != t.Rule || route.RuleCoverage != c.Applicability.Coverage {
				continue
			}
			for _, plannedCheck := range planV2.Context.Rules.Checks {
				if plannedCheck == c.Applicability {
					return authorizedRuleTask{r, t, c}, nil
				}
			}
		}
		return authorizedRuleTask{}, ErrVerificationBinding
	}
	for _, route := range plan.Claims {
		if route.ClaimID != t.ClaimID || route.Disposition != fv.RoutePlanned || !slices.Contains(route.RequiredMethods, fv.MethodRule) ||
			len(route.Rules) != 1 || route.Rules[0] != t.Rule || route.RuleCoverage != c.Applicability.Coverage {
			continue
		}
		for _, plannedCheck := range plan.Context.Rules.Checks {
			if plannedCheck == c.Applicability { // Includes the actual selected CheckRef.
				return authorizedRuleTask{r, t, c}, nil
			}
		}
	}
	return authorizedRuleTask{}, ErrVerificationBinding
}

func (e *RuleExecutor) validateResult(v rules.RuleResult, checked rules.ApplicabilityResult) error {
	if v.ExecutionStatus != rules.Succeeded || v.Check.Applicability != checked.Applicability {
		return ErrVerificationBinding
	}
	return v.Validate(e.ledger.answer, e.ledger.req, e.registry)
}

// Execute selects only an already committed task. Formal mathematics is called
// exclusively inside RunReserved; this method never reserves, charges or retries.
func (e *RuleExecutor) Execute(ctx context.Context, requestID, taskID string) (RuleExecutionResult, error) {
	if err := verificationContextError(ctx); err != nil {
		return RuleExecutionResult{}, err
	}
	a, err := e.authorize(requestID, taskID)
	if err != nil {
		return RuleExecutionResult{}, err
	}
	var result *rules.RuleResult
	err = e.ledger.RunReserved(ctx, a.reservation.ID, a.task.ID, func(runCtx context.Context) error {
		v, verifyErr := e.registry.Verify(runCtx, e.ledger.answer, e.ledger.req, a.check)
		if verifyErr != nil {
			return verifyErr
		}
		if verifyErr = e.validateResult(v, a.check); verifyErr != nil {
			return verifyErr
		}
		owned := v.Clone()
		result = &owned
		return nil
	})
	return e.publish(a, result, err)
}

// A mathematically valid callback payload is still provisional until the ledger
// finishes. Late cancellation/failure discards it, even when Verify succeeded.
func (e *RuleExecutor) publish(a authorizedRuleTask, result *rules.RuleResult, runErr error) (RuleExecutionResult, error) {
	out := RuleExecutionResult{ReservationID: a.reservation.ID, TaskID: a.task.ID, ClaimID: a.task.ClaimID, Rule: a.task.Rule, CheckRef: a.check.Applicability.CheckRef}
	finished, err := e.ledger.Task(a.reservation.ID, a.task.ID)
	if err != nil {
		return out, err
	}
	out.State = finished.State
	if runErr != nil {
		return out, runErr
	}
	if finished.State != VerificationSucceeded || result == nil {
		return out, ErrVerificationBinding
	}
	if err := e.validateResult(*result, a.check); err != nil {
		return out, err
	}
	owned := result.Clone()
	out.Result = &owned
	e.ledger.mu.Lock()
	e.published[out.TaskID] = cloneRuleExecution(out)
	e.ledger.mu.Unlock()
	return out, nil
}

// Published returns a successful deterministic result already committed by the
// shared ledger. A terminal task without a publication is not evidence.
func (e *RuleExecutor) Published(requestID, taskID string) (RuleExecutionResult, bool, error) {
	a, err := e.authorize(requestID, taskID)
	if err != nil {
		return RuleExecutionResult{}, false, err
	}
	finished, err := e.ledger.Task(a.reservation.ID, a.task.ID)
	if err != nil {
		return RuleExecutionResult{}, false, err
	}
	if finished.State != VerificationSucceeded {
		return RuleExecutionResult{}, false, nil
	}
	e.ledger.mu.Lock()
	result, exists := e.published[a.task.ID]
	e.ledger.mu.Unlock()
	if !exists || result.Result == nil || result.ReservationID != a.reservation.ID ||
		result.TaskID != a.task.ID || result.ClaimID != a.task.ClaimID {
		return RuleExecutionResult{}, false, ErrVerificationBinding
	}
	return cloneRuleExecution(result), true, nil
}
