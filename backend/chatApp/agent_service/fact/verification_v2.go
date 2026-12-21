package fact

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"sort"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

const (
	VerificationPlanSchemaV2       = "fact-verification-plan/v2"
	VerificationProjectBindingRole = "trusted_project_snapshot/v1"

	RouteClarification fv.RouteDisposition = "clarification"
)

// VerificationRouteRequestV2 is a versioned server-side input. Structural
// validation is not an authorization proof; the planner still recomputes all
// candidates and the ledger binds this package to the active Attempt.
type VerificationPlanV2 struct {
	SchemaVersion          string                        `json:"schema_version"`
	InputRef               fv.InputRef                   `json:"input_ref"`
	ExtractionContentHash  string                        `json:"extraction_content_hash"`
	RequirementContentHash string                        `json:"requirement_content_hash"`
	Context                fv.RoutingContext             `json:"context"`
	Budget                 VerificationBudgetV2          `json:"budget"`
	PrivateProject         fv.PrivateProjectAvailability `json:"private_project"`
	Claims                 []ClaimVerificationPlanV2     `json:"claims"`
	EvidenceBatches        []EvidenceBatchPlanV2         `json:"evidence_batches"`
}

type ClaimVerificationPlanV2 struct {
	ClaimID         string                  `json:"claim_id"`
	Ordinal         int                     `json:"ordinal"`
	Priority        int                     `json:"priority"`
	Risk            fv.RiskAssessment       `json:"risk"`
	Scope           fv.ClaimScope           `json:"scope"`
	Disposition     fv.RouteDisposition     `json:"disposition"`
	Reason          fv.RoutingReasonCode    `json:"reason"`
	RequiredDomains []fv.EvidenceDomain     `json:"required_domains"`
	MissingDomains  []fv.EvidenceDomain     `json:"missing_domains"`
	RequiredMethods []fv.VerificationMethod `json:"required_methods"`
	Rules           []fv.RuleReference      `json:"rules"`
	RuleCoverage    fv.RuleCoverage         `json:"rule_coverage"`
	QueryPlanKey    string                  `json:"query_plan_key"`
	Clarification   fv.ClarificationCode    `json:"clarification"`
	PlanComplete    bool                    `json:"plan_complete"`
	Demand          fv.BudgetDemand         `json:"demand"`
}

type EvidenceBatchPlanV2 struct {
	BatchID  string   `json:"batch_id"`
	ClaimIDs []string `json:"claim_ids"`
}

func (r VerificationRouteRequestV2) Validate(answer string) error {
	if r.SchemaVersion != VerificationRouteRequestSchemaV2 {
		return fmt.Errorf("verification route v2: unsupported request schema")
	}
	if err := r.Requirements.Validate(answer, r.Extraction); err != nil {
		return err
	}
	v1 := fv.VerificationRouteRequest{
		SchemaVersion:         fv.RoutingSchemaV1,
		Extraction:            r.Extraction,
		ExtractionContentHash: r.Requirements.ExtractionContentHash,
		Context:               r.Context,
	}
	if err := v1.Validate(answer); err != nil {
		return err
	}
	if err := r.PrivateProject.Validate(); err != nil {
		return err
	}
	if r.PrivateProject.Status == fv.ProjectAvailable &&
		r.PrivateProject.Project.OwnerID != r.Extraction.InputRef.Owner.UserID {
		return fmt.Errorf("verification route v2: project owner mismatch")
	}
	return nil
}

// PlanVerificationV2 recomputes candidates from the source-bound request. It
// never accepts an externally supplied candidate package as execution authority.
func PlanVerificationV2(ctx context.Context, answer string, req VerificationRouteRequestV2) (VerificationPlanV2, error) {
	return planVerificationV2WithBudget(ctx, answer, req, verificationBudgetFromSnapshot(req.Context.Budget))
}

// planVerificationV2WithBudget separates the immutable request contract from
// the current ledger charge view. The request retains its original V1-compatible
// snapshot for source validation, while allocation and Plan.Budget use exactly
// the dynamic V2 snapshot supplied by PrepareV2/ReserveV2.
func planVerificationV2WithBudget(ctx context.Context, answer string, req VerificationRouteRequestV2, budget VerificationBudgetV2) (VerificationPlanV2, error) {
	var zero VerificationPlanV2
	if ctx == nil {
		return zero, fmt.Errorf("verification budget v2: nil context")
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if err := req.Validate(answer); err != nil {
		return zero, err
	}
	if err := budget.Validate(req.Context.Policy); err != nil {
		return zero, err
	}
	candidates, err := SelectVerificationRoutesV2(ctx, answer, req)
	if err != nil {
		return zero, fmt.Errorf("verification budget v2 route: %w", err)
	}
	b := req.Context.Policy.Budget
	remaining, charged := verificationRemainingBudgetV2(b, budget)
	plan := VerificationPlanV2{
		SchemaVersion: VerificationPlanSchemaV2, InputRef: req.Extraction.InputRef,
		ExtractionContentHash:  req.Requirements.ExtractionContentHash,
		RequirementContentHash: req.Requirements.ContentHash,
		Context:                cloneVerificationRoutingContext(req.Context),
		Budget:                 budget,
		PrivateProject:         req.PrivateProject,
		Claims:                 make([]ClaimVerificationPlanV2, len(candidates.Candidates)),
		EvidenceBatches:        []EvidenceBatchPlanV2{},
	}
	eligible := make([]int, 0, len(candidates.Candidates))
	for i, candidate := range candidates.Candidates {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		risk := candidate.Risk
		risk.Flags = slices.Clone(candidate.Risk.Flags)
		item := ClaimVerificationPlanV2{
			ClaimID: candidate.ClaimID, Ordinal: candidate.Ordinal, Priority: candidate.Priority,
			Risk: risk, Scope: candidate.Scope, Reason: candidate.Reason,
			RequiredDomains: slices.Clone(candidate.RequiredDomains),
			MissingDomains:  slices.Clone(candidate.MissingDomains),
			RequiredMethods: []fv.VerificationMethod{}, Rules: []fv.RuleReference{},
			RuleCoverage: fv.CoverageNone, QueryPlanKey: "", Clarification: candidate.Clarification,
		}
		switch candidate.Disposition {
		case VerificationCandidateExcluded:
			item.Disposition, item.Clarification = fv.RouteExcluded, fv.ClarifyNone
		case VerificationCandidateBlocked:
			item.Disposition = fv.RouteBlocked
		case VerificationCandidateClarification:
			item.Disposition = RouteClarification
		case VerificationCandidateEligible:
			item.Disposition = fv.RouteDeferred
			item.Reason, item.Clarification = fv.ReasonBudgetExhausted, fv.ClarifyNone
			item.RequiredMethods = slices.Clone(candidate.RequiredMethods)
			item.Rules = slices.Clone(candidate.Rules)
			item.RuleCoverage = candidate.RuleCoverage
			item.QueryPlanKey = candidate.QueryPlanKey
			history, alreadyCharged := charged[candidate.ClaimID]
			item.Demand, _ = verificationDemandV2(candidate.RequiredMethods, history, alreadyCharged, b)
			eligible = append(eligible, i)
		default:
			return zero, fmt.Errorf("verification budget v2: invalid candidate disposition")
		}
		plan.Claims[i] = item
	}
	sort.Slice(eligible, func(i, j int) bool {
		a, z := candidates.Candidates[eligible[i]], candidates.Candidates[eligible[j]]
		if a.Priority != z.Priority {
			return a.Priority < z.Priority
		}
		return a.Ordinal < z.Ordinal
	})
	for _, index := range eligible {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		candidate := candidates.Candidates[index]
		history, alreadyCharged := charged[candidate.ClaimID]
		demand, canAdd := verificationDemandV2(candidate.RequiredMethods, history, alreadyCharged, b)
		item := &plan.Claims[index]
		item.Demand = demand
		if !canAdd || demand.FactUnits > remaining.facts || demand.RuleCalls > remaining.rules ||
			demand.SelectCalls > remaining.selects ||
			budget.RemainingMS == 0 {
			continue
		}
		needsBatch := demand.SelectCalls > 0
		newBatch := false
		if needsBatch {
			newBatch = len(plan.EvidenceBatches) == 0 ||
				len(plan.EvidenceBatches[len(plan.EvidenceBatches)-1].ClaimIDs) >= b.MaxClaimsPerBatch
			if b.MaxClaimsPerBatch == 0 || b.ConcurrentSelects == 0 || b.ConcurrentEvidenceBatches == 0 ||
				b.SelectMS == 0 || b.EvidenceBatchMS == 0 ||
				(newBatch && (remaining.batches == 0 || remaining.llm == 0)) {
				continue
			}
		}
		// All required methods and their semantic-evidence batch are funded
		// together. A candidate that cannot be completed remains uncharged.
		remaining.facts -= demand.FactUnits
		remaining.rules -= demand.RuleCalls
		remaining.selects -= demand.SelectCalls
		if needsBatch {
			if newBatch {
				id := fmt.Sprintf("evidence_batch_%d",
					budget.ChargedEvidenceBatches+len(plan.EvidenceBatches)+1)
				plan.EvidenceBatches = append(plan.EvidenceBatches, EvidenceBatchPlanV2{
					BatchID: id, ClaimIDs: []string{},
				})
				remaining.batches--
				remaining.llm--
			}
			batch := &plan.EvidenceBatches[len(plan.EvidenceBatches)-1]
			batch.ClaimIDs = append(batch.ClaimIDs, candidate.ClaimID)
		}
		item.Disposition = fv.RoutePlanned
		item.Reason = candidate.Reason
		item.Clarification = candidate.Clarification
		item.RequiredMethods = slices.Clone(candidate.RequiredMethods)
		item.Rules = slices.Clone(candidate.Rules)
		item.RuleCoverage = candidate.RuleCoverage
		item.QueryPlanKey = candidate.QueryPlanKey
		item.PlanComplete = true
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if err := plan.validateBindingWithBudget(answer, req, budget); err != nil {
		return zero, fmt.Errorf("verification budget v2 output: %w", err)
	}
	return plan, nil
}

func verificationDemandV2(methods []fv.VerificationMethod, history V2FactBudgetCharge, alreadyCharged bool, b fv.PolicyBudget) (fv.BudgetDemand, bool) {
	d := fv.BudgetDemand{}
	for _, method := range methods {
		switch method {
		case fv.MethodRule:
			d.RuleCalls++
		case fv.MethodRAG, fv.MethodCodeRAG:
			d.SelectCalls++
		default:
			return d, false
		}
	}
	if d.RuleCalls > 1 || d.SelectCalls > 2 ||
		(d.RuleCalls > 0 && history.RuleCalls > 0) ||
		(d.SelectCalls > 0 && history.SelectCalls > 0) ||
		history.RuleCalls+d.RuleCalls > b.MaxRulesPerClaim ||
		history.SelectCalls+d.SelectCalls > b.MaxSelectsPerClaim {
		return d, false
	}
	if !alreadyCharged {
		d.FactUnits = 1
	}
	return d, true
}

func (p VerificationPlanV2) ValidateBinding(answer string, req VerificationRouteRequestV2) error {
	return p.validateBindingWithBudget(answer, req, p.Budget)
}

func (p VerificationPlanV2) validateBindingWithBudget(answer string, req VerificationRouteRequestV2, budget VerificationBudgetV2) error {
	if err := req.Validate(answer); err != nil {
		return err
	}
	if err := budget.Validate(req.Context.Policy); err != nil {
		return err
	}
	if p.SchemaVersion != VerificationPlanSchemaV2 ||
		p.InputRef != req.Extraction.InputRef ||
		p.ExtractionContentHash != req.Requirements.ExtractionContentHash ||
		p.RequirementContentHash != req.Requirements.ContentHash ||
		!reflect.DeepEqual(p.Budget, budget) ||
		p.PrivateProject != req.PrivateProject ||
		!reflect.DeepEqual(p.Context, req.Context) ||
		p.Claims == nil || len(p.Claims) != len(req.Extraction.Entries) ||
		p.EvidenceBatches == nil {
		return fmt.Errorf("verification plan v2: source or trusted package mismatch")
	}
	for i, item := range p.Claims {
		entry := req.Extraction.Entries[i]
		if item.ClaimID != entry.Claim.ClaimID || item.Ordinal != i || item.RequiredDomains == nil ||
			item.MissingDomains == nil || item.RequiredMethods == nil || item.Rules == nil {
			return fmt.Errorf("verification plan v2 claims[%d]: binding mismatch", i)
		}
		switch item.Disposition {
		case fv.RoutePlanned:
			if !item.PlanComplete || len(item.RequiredMethods) == 0 {
				return fmt.Errorf("verification plan v2 claims[%d]: incomplete planned item", i)
			}
		case fv.RouteDeferred:
			if item.PlanComplete || item.Reason != fv.ReasonBudgetExhausted || len(item.RequiredMethods) == 0 {
				return fmt.Errorf("verification plan v2 claims[%d]: invalid deferral", i)
			}
		case fv.RouteBlocked, RouteClarification, fv.RouteExcluded:
			if item.PlanComplete || item.Demand != (fv.BudgetDemand{}) {
				return fmt.Errorf("verification plan v2 claims[%d]: unplanned item has demand", i)
			}
		default:
			return fmt.Errorf("verification plan v2 claims[%d]: invalid disposition", i)
		}
	}
	batchIDs, batchClaims := map[string]bool{}, map[string]bool{}
	for _, batch := range p.EvidenceBatches {
		if batch.BatchID == "" || batchIDs[batch.BatchID] || len(batch.ClaimIDs) == 0 ||
			len(batch.ClaimIDs) > req.Context.Policy.Budget.MaxClaimsPerBatch {
			return fmt.Errorf("verification plan v2: invalid evidence batch")
		}
		batchIDs[batch.BatchID] = true
		for _, claimID := range batch.ClaimIDs {
			if batchClaims[claimID] {
				return fmt.Errorf("verification plan v2: repeated batch claim")
			}
			batchClaims[claimID] = true
			found := false
			for _, item := range p.Claims {
				if item.ClaimID == claimID && item.Disposition == fv.RoutePlanned &&
					(item.requiredMethodsContains(fv.MethodRAG) || item.requiredMethodsContains(fv.MethodCodeRAG)) {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("verification plan v2: batch claim without Select")
			}
		}
	}
	for _, item := range p.Claims {
		if item.Disposition == fv.RoutePlanned &&
			(item.requiredMethodsContains(fv.MethodRAG) || item.requiredMethodsContains(fv.MethodCodeRAG)) &&
			!batchClaims[item.ClaimID] {
			return fmt.Errorf("verification plan v2: Select claim missing evidence batch")
		}
	}
	return nil
}

func (p ClaimVerificationPlanV2) requiredMethodsContains(want fv.VerificationMethod) bool {
	return slices.Contains(p.RequiredMethods, want)
}

func cloneVerificationPlanV2(p VerificationPlanV2) VerificationPlanV2 {
	out := p
	out.Context = cloneVerificationRoutingContext(p.Context)
	out.Budget.Facts = slices.Clone(p.Budget.Facts)
	out.Claims = slices.Clone(p.Claims)
	for i := range out.Claims {
		item := &out.Claims[i]
		item.Risk.Flags = slices.Clone(item.Risk.Flags)
		item.RequiredDomains = slices.Clone(item.RequiredDomains)
		item.MissingDomains = slices.Clone(item.MissingDomains)
		item.RequiredMethods = slices.Clone(item.RequiredMethods)
		item.Rules = slices.Clone(item.Rules)
	}
	out.EvidenceBatches = slices.Clone(p.EvidenceBatches)
	for i := range out.EvidenceBatches {
		out.EvidenceBatches[i].ClaimIDs = slices.Clone(out.EvidenceBatches[i].ClaimIDs)
	}
	return out
}
