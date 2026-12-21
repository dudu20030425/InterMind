package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"context"
)

func (s *ManagedService) checkWhole(ctx context.Context, g GenerationState) (string, error) {
	if g.Writer != "" {
		return "", ErrBusy
	}
	for _, a := range g.Manifest.Documents {
		if err := s.checkApproval(ctx, a); err != nil {
			return "", err
		}
	}
	ts, err := s.allTasks(ctx, g)
	if err != nil {
		return "", err
	}
	for _, t := range ts {
		if t.Running || t.Status != Verified {
			return "", ErrNotReady
		}
	}
	a := g.Manifest.Documents[0]
	if err := (milvusAdapter{client: s.bound.Client, config: importConfig(g.Manifest, a)}).checkSchema(ctx); err != nil {
		return "", err
	}
	snap, err := s.snapshot(ctx, g)
	if err != nil {
		return "", err
	}
	if _, err := compareStorage(snap, g, ts, true); err != nil {
		return "", err
	}
	return generationProof(g, ts)
}
func (s *ManagedService) VerifyGeneration(ctx context.Context, id string) (GenerationState, error) {
	g, err := s.loadGeneration(ctx, id)
	if err != nil {
		return g, err
	}
	proof, err := s.checkWhole(ctx, g)
	if err != nil {
		return g, err
	}
	sealed, err := s.repo.Seal(ctx, id, g.Version, proof)
	if err != nil {
		if contextError(ctx) != nil {
			return g, safeError(ErrJournal, err, ctx)
		}
		read, rerr := s.repo.Generation(ctx, id)
		if rerr == nil && read.Status != Staging && read.Proof == proof {
			return read, contextError(ctx)
		}
		return g, repoError(err, ctx)
	}
	return sealed, contextError(ctx)
}
func (s *ManagedService) Publish(ctx context.Context, p PublishRequest) (PublishReceipt, error) {
	g, err := s.loadGeneration(ctx, p.GenerationID)
	if err != nil {
		return PublishReceipt{}, err
	}
	proof, err := s.checkWhole(ctx, g)
	if err != nil {
		return PublishReceipt{}, err
	}
	if proof != p.Proof || g.Proof != proof {
		return PublishReceipt{}, ErrVerification
	}
	receipt, err := s.repo.Publish(ctx, p)
	if err != nil {
		if contextError(ctx) != nil {
			return receipt, safeError(ErrJournal, err, ctx)
		}
		// Exact repeat asks the atomic repository for the original receipt; it
		// cannot rewrite ExpectedActive to reactivate an older generation.
		read, readErr := s.repo.Generation(ctx, p.GenerationID)
		if readErr != nil {
			return receipt, repoError(readErr, ctx)
		}
		if err := contextError(ctx); err != nil {
			return receipt, err
		}
		if read.Status != Published {
			return receipt, repoError(err, ctx)
		}
		again, retryErr := s.repo.Publish(ctx, p)
		if retryErr == nil {
			return again, contextError(ctx)
		}
		return receipt, repoError(err, ctx)
	}
	return receipt, contextError(ctx)
}
func (s *ManagedService) ActiveGeneration(ctx context.Context, scope domain.KnowledgeScope) (ActiveGeneration, error) {
	if err := contextError(ctx); err != nil {
		return ActiveGeneration{}, err
	}
	if !s.valid() {
		return ActiveGeneration{}, ErrConfig
	}
	a, err := s.repo.Active(ctx, scope)
	if err != nil {
		return a, repoError(err, ctx)
	}
	return a, contextError(ctx)
}
