package indexing

import "context"

func (s *ManagedService) allTasks(ctx context.Context, g GenerationState) ([]ImportState, error) {
	ts := make([]ImportState, 0, len(g.Imports))
	for _, summary := range g.Imports {
		if err := contextError(ctx); err != nil {
			return nil, err
		}
		out, err := s.loadTask(ctx, summary.ImportID)
		if err != nil {
			return nil, err
		}
		if out.State.GenerationID != g.Manifest.GenerationID {
			return nil, ErrPlan
		}
		ts = append(ts, out.State)
	}
	return ts, nil
}
func (s *ManagedService) snapshot(ctx context.Context, g GenerationState) (StorageSnapshot, error) {
	if err := contextError(ctx); err != nil {
		return StorageSnapshot{}, err
	}
	snap, err := s.verify.Snapshot(ctx, VerificationTarget{g.Manifest.Scope, g.Manifest.Database, g.Manifest.Collection, g.Manifest.Profile})
	if err != nil {
		return StorageSnapshot{}, safeError(ErrVerification, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return StorageSnapshot{}, err
	}
	return snap, nil
}
func (s *ManagedService) verifyImport(ctx context.Context, g GenerationState, out ManagedResult) (ManagedResult, error) {
	ts, err := s.allTasks(ctx, g)
	if err != nil {
		return s.fail(ctx, out, err)
	}
	snap, err := s.snapshot(ctx, g)
	if err != nil {
		return s.fail(ctx, out, err)
	}
	missing, err := compareStorage(snap, g, ts, false)
	if err != nil {
		return s.fail(ctx, out, err)
	}
	for _, r := range out.State.Plan.Records {
		if missing[string(r.ChunkID)] {
			return s.fail(ctx, out, ErrRecoveryRequired)
		}
	}
	c := taskChange(out.State, VerifyImport)
	c.Proof = out.State.PlanDigest
	out, err = s.apply(ctx, out, c)
	if err != nil {
		return s.fail(ctx, out, err)
	}
	return out, nil
}

// Recover never invokes Embedding. Replay is opt-in and permitted only after
// repository-confirmed quiescence; an expired ctx is not such a confirmation.
func (s *ManagedService) Recover(ctx context.Context, id string, allowReplay bool) (ManagedResult, error) {
	if err := contextError(ctx); err != nil {
		return ManagedResult{}, err
	}
	if !s.valid() {
		return ManagedResult{}, ErrConfig
	}
	out, err := s.loadTask(ctx, id)
	if err != nil {
		return out, err
	}
	g, err := s.loadGeneration(ctx, out.State.GenerationID)
	if err != nil {
		return out, err
	}
	a, ok := approvalFor(g.Manifest, out.State.DocumentID)
	if !ok {
		return out, ErrPlan
	}
	if err := s.checkApproval(ctx, a); err != nil {
		return out, err
	}
	if out.State.Running || g.Writer != "" {
		return out, ErrBusy
	}
	if out.State.Status == Verified {
		return out, nil
	}
	if g.Status != Staging {
		return out, ErrPublished
	}
	if out.State.Plan == nil || out.State.PlanDigest != out.State.Plan.Digest || validatePlan(out.State.Plan, g.Manifest, a) != nil {
		return out, ErrPlan
	}
	out, err = s.acquire(ctx, out, AcquireRecovery)
	if err != nil {
		return out, err
	}
	if err := (milvusAdapter{client: s.bound.Client, config: importConfig(g.Manifest, a)}).checkSchema(ctx); err != nil {
		return s.fail(ctx, out, err)
	}
	ts, err := s.allTasks(ctx, g)
	if err != nil {
		return s.fail(ctx, out, err)
	}
	snap, err := s.snapshot(ctx, g)
	if err != nil {
		return s.fail(ctx, out, err)
	}
	missing, err := compareStorage(snap, g, ts, false)
	if err != nil {
		return s.fail(ctx, out, err)
	}
	needed := false
	for _, r := range out.State.Plan.Records {
		needed = needed || missing[string(r.ChunkID)]
	}
	if needed && !allowReplay {
		return s.fail(ctx, out, ErrRecoveryRequired)
	}
	if needed {
		out, err = s.writeFrozen(ctx, g, out, missing)
		if err != nil {
			return s.fail(ctx, out, err)
		}
	}
	return s.verifyImport(ctx, g, out)
}
