package strategy

import (
	"context"
	"fmt"
)

const HybridPolicyV1 = "hybrid-route/v1"

// The eligibility list is persisted in the Hybrid detail and replayed by every
// consumer; canonical facts and the frozen v1 Route are never rewritten.
func RouteHybrid(ctx context.Context, r Request, eligible []int) (Decision, error) {
	if err := ctx.Err(); err != nil {
		return Decision{}, err
	}
	if err := validate(r); err != nil {
		return Decision{}, err
	}
	allowed := map[int]bool{}
	for _, i := range eligible {
		if i < 0 || !r.Assessment.Fact.Success() || i >= len(r.Assessment.Fact.Value.Claims) || allowed[i] {
			return Decision{}, fmt.Errorf("hybrid eligibility invalid")
		}
		allowed[i] = true
	}
	return decideEligible(r, allowed), nil
}
