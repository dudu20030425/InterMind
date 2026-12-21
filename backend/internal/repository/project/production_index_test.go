package project

import (
	"context"
	"errors"
	"testing"

	p "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
)

func TestProductionIndexZeroCapabilityCannotClaimVerifyPublishOrResolve(t *testing.T) {
	ctx := context.Background()
	r := &MySQL{} // No SQL should run for unverified capability.
	i := &privateindex.LocalProduction{}
	e := p.IndexExecution{}
	_, claimErr := r.ClaimLocalProductionIndexJob(ctx, p.DefaultJobPolicy(), p.EmbeddingSpec{}, i)
	_, verifyErr := r.VerifyLocalProductionIndex(ctx, e, i)
	publishErr := r.PublishLocalProductionIndex(ctx, e, VerifiedLocalIndex{})
	_, resolveErr := r.ResolveLocalProductionIndex(ctx, p.Scope{}, i)
	cleanupErr := r.CleanupLocalProductionProject(ctx, 1, 1, i)
	for _, err := range []error{claimErr, verifyErr, publishErr, resolveErr, cleanupErr} {
		if !errors.Is(err, p.ErrProductionIndexDisabled) {
			t.Fatalf("unverified production operation was not rejected: %v", err)
		}
	}
}
