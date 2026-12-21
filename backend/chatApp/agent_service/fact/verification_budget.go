package fact

import (
	"context"
	"fmt"
	"slices"
	"sort"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

// PlanVerification constructs a logical plan against the supplied snapshot.
// It neither reserves shared resources nor authorizes retries of charged work.
// Callers must not mutate input during planning. All output collections are owned
// by the returned plan; concurrent plans still need Stage 5.3.3C reservation.
func PlanVerification(ctx context.Context, answer string, req fv.VerificationRouteRequest) (fv.RoutePlan, error) {
	if ctx == nil {
		return fv.RoutePlan{}, fmt.Errorf("verification budget: nil context")
	}
	if err := ctx.Err(); err != nil {
		return fv.RoutePlan{}, err
	}
	candidates, err := selectVerificationRoutes(ctx, answer, req)
	if err != nil {
		return fv.RoutePlan{}, err
	}
	b := req.Context.Policy.Budget
	remaining, charged := verificationRemainingBudget(b, req.Context.Budget)
	plan := fv.RoutePlan{SchemaVersion: fv.RoutingSchemaV1, InputRef: req.Extraction.InputRef,
		ExtractionContentHash: req.ExtractionContentHash, ExtractionCoverage: req.Extraction.Coverage,
		Context: cloneVerificationRoutingContext(req.Context), Claims: make([]fv.ClaimRoutePlan, len(candidates)), EvidenceBatches: []fv.EvidenceBatchDemand{}}
	indices := make([]int, 0, len(candidates))
	for i, c := range candidates {
		if err := ctx.Err(); err != nil {
			return fv.RoutePlan{}, err
		}
		if len(c.OptionalMethods) != 0 || (!c.Eligible && len(c.RequiredMethods) != 0) {
			return fv.RoutePlan{}, fmt.Errorf("verification budget: unsupported candidate methods")
		}
		risk := c.Risk
		risk.Flags = slices.Clone(c.Risk.Flags)
		item := fv.ClaimRoutePlan{ClaimID: c.ClaimID, Ordinal: c.Ordinal, Priority: c.Priority, Risk: risk,
			Disposition: fv.RouteBlocked, Reason: c.Reason, Clarification: c.Clarification,
			RequiredMethods: []fv.VerificationMethod{}, OptionalMethods: []fv.VerificationMethod{}, Rules: []fv.RuleReference{}, RuleCoverage: fv.CoverageNone}
		if c.Excluded {
			item.Disposition = fv.RouteExcluded
		} else if c.Eligible {
			item.Disposition, item.Reason, item.Clarification = fv.RouteDeferred, fv.ReasonBudgetExhausted, fv.ClarifyNone
			indices = append(indices, i)
		}
		plan.Claims[i] = item
	}
	sort.Slice(indices, func(i, j int) bool {
		a, z := candidates[indices[i]], candidates[indices[j]]
		if a.Priority != z.Priority {
			return a.Priority < z.Priority
		}
		return a.Ordinal < z.Ordinal
	})
	for _, index := range indices {
		if err := ctx.Err(); err != nil {
			return fv.RoutePlan{}, err
		}
		c := candidates[index]
		history, alreadyCharged := charged[c.ClaimID]
		demand, canAdd, err := verificationNewMethodDemand(c, history, alreadyCharged, b)
		if err != nil {
			return fv.RoutePlan{}, err
		}
		if !canAdd || req.Context.Budget.RemainingMS == 0 || demand.FactUnits > remaining.facts || demand.RuleCalls > remaining.rules || demand.SelectCalls > remaining.selects || demand.FollowupSelects > remaining.followups {
			continue
		}
		rag := demand.SelectCalls > 0
		newBatch := rag && (len(plan.EvidenceBatches) == 0 || len(plan.EvidenceBatches[len(plan.EvidenceBatches)-1].ClaimIDs) >= b.MaxClaimsPerBatch)
		if rag {
			if b.MaxClaimsPerBatch == 0 || b.ConcurrentSelects == 0 || b.ConcurrentEvidenceBatches == 0 || b.SelectMS == 0 || b.EvidenceBatchMS == 0 || (newBatch && (remaining.batches == 0 || remaining.llm == 0)) {
				continue
			}
			if err := ctx.Err(); err != nil { // Before building/altering a batch.
				return fv.RoutePlan{}, err
			}
		}
		// All required methods, history, pools and batch space are feasible.
		// Commit local accounting together; a deferred candidate consumes nothing.
		remaining.facts -= demand.FactUnits
		remaining.rules -= demand.RuleCalls
		remaining.selects -= demand.SelectCalls
		remaining.followups -= demand.FollowupSelects
		if rag {
			if newBatch {
				id := fmt.Sprintf("evidence_batch_%d", req.Context.Budget.ChargedEvidenceBatches+len(plan.EvidenceBatches)+1)
				plan.EvidenceBatches = append(plan.EvidenceBatches, fv.EvidenceBatchDemand{BatchID: id, ClaimIDs: []string{}})
				remaining.batches--
				remaining.llm--
			}
			batch := &plan.EvidenceBatches[len(plan.EvidenceBatches)-1]
			batch.ClaimIDs = append(batch.ClaimIDs, c.ClaimID)
		}
		item := &plan.Claims[index]
		item.Disposition, item.Reason, item.Clarification, item.Demand = fv.RoutePlanned, c.Reason, c.Clarification, demand
		item.RequiredMethods, item.OptionalMethods = slices.Clone(c.RequiredMethods), slices.Clone(c.OptionalMethods)
		item.Rules, item.RuleCoverage, item.QueryPlanKey = slices.Clone(c.Rules), c.RuleCoverage, c.QueryPlanKey
	}
	if err := ctx.Err(); err != nil {
		return fv.RoutePlan{}, err
	}
	if err := plan.Validate(answer, req); err != nil {
		return fv.RoutePlan{}, fmt.Errorf("verification budget output: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return fv.RoutePlan{}, err
	}
	return plan, nil
}

// Local arithmetic only, never a ledger or reservation identity. Inputs were
// validated by candidate selection, including bounds before these subtractions.
type verificationBudgetRemaining struct {
	facts, rules, selects, followups, batches, llm int
}

func verificationRemainingBudget(b fv.PolicyBudget, snapshot fv.BudgetSnapshot) (verificationBudgetRemaining, map[string]fv.FactBudgetCharge) {
	left := verificationBudgetRemaining{facts: b.MaxFurtherFacts - len(snapshot.Facts), rules: b.MaxRuleCalls, selects: b.MaxSelectCalls, followups: b.MaxFollowupSelects,
		batches: b.MaxEvidenceBatches - snapshot.ChargedEvidenceBatches, llm: b.MaxLLMCalls - snapshot.ChargedLLMCalls}
	charged := make(map[string]fv.FactBudgetCharge, len(snapshot.Facts))
	for _, f := range snapshot.Facts {
		charged[f.ClaimID] = f
		left.rules -= f.RuleCalls
		left.selects -= f.SelectCalls // Already includes followups; do not add them.
		left.followups -= f.FollowupSelects
	}
	return left, charged
}

func verificationNewMethodDemand(c verificationRouteCandidate, history fv.FactBudgetCharge, alreadyCharged bool, b fv.PolicyBudget) (fv.BudgetDemand, bool, error) {
	d := fv.BudgetDemand{}
	if len(c.OptionalMethods) != 0 || len(c.RequiredMethods) == 0 {
		return d, false, fmt.Errorf("verification budget: unsupported required/optional methods")
	}
	for _, method := range c.RequiredMethods {
		switch method {
		case fv.MethodRule:
			if d.RuleCalls != 0 {
				return fv.BudgetDemand{}, false, fmt.Errorf("verification budget: duplicate rule method")
			}
			d.RuleCalls = 1
		case fv.MethodRAG:
			if d.SelectCalls != 0 {
				return fv.BudgetDemand{}, false, fmt.Errorf("verification budget: duplicate RAG method")
			}
			d.SelectCalls = 1
		default:
			return fv.BudgetDemand{}, false, fmt.Errorf("verification budget: unsupported method")
		}
	}
	// Charged is not success, a retry permit or authorization for a followup.
	if (d.RuleCalls > 0 && history.RuleCalls > 0) || (d.SelectCalls > 0 && history.SelectCalls > 0) || history.RuleCalls+d.RuleCalls > b.MaxRulesPerClaim || history.SelectCalls+d.SelectCalls > b.MaxSelectsPerClaim {
		return fv.BudgetDemand{}, false, nil
	}
	if !alreadyCharged {
		d.FactUnits = 1
	}
	return d, true, nil // Every newly scheduled Select is initial: followups=0.
}

func cloneVerificationRoutingContext(c fv.RoutingContext) fv.RoutingContext {
	c.Topic.Prerequisites.Texts = slices.Clone(c.Topic.Prerequisites.Texts)
	c.Rules.Checks = slices.Clone(c.Rules.Checks)
	c.Budget.Facts = slices.Clone(c.Budget.Facts)
	c.Conflicts = slices.Clone(c.Conflicts)
	return c
}
