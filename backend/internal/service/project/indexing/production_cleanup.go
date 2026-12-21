package indexing

import (
	"context"
	"errors"
	"time"

	p "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
	repo "ai-eino-interview-agent/internal/repository/project"
)

// LocalCleanup rotates through tombstones, including those previously cleaned.
// A canceled or uncertain Milvus Upsert can still arrive after a successful
// delete. Revisit confirmed tombstones even after process restart: do not
// treat a clean scan or a lease timeout as a remote write barrier.
type LocalCleanup struct {
	end      func(context.Context) (uint64, error)
	list     func(context.Context, uint64, uint64, int) ([]repo.CleanupScope, error)
	pass     func(context.Context, uint64, uint64) error
	interval time.Duration
	page     int
}

func NewLocalCleanup(r *repo.MySQL, index *privateindex.LocalProduction, interval time.Duration, page int) (*LocalCleanup, error) {
	if r == nil || interval < 5*time.Second || page < 1 || page > 64 {
		return nil, p.ErrInvalid
	}
	reg := index.Registration()
	if err := index.CheckUse(reg.Target, reg.Embedding, true); err != nil {
		return nil, err
	}
	return &LocalCleanup{
		list: r.ListCleanupTombstones, end: r.CleanupHighWater,
		pass: func(ctx context.Context, owner, project uint64) error {
			return r.CleanupLocalProductionProject(ctx, owner, project, index)
		},
		interval: interval, page: page,
	}, nil
}

func (c *LocalCleanup) step(ctx context.Context, after, through uint64) (uint64, error) {
	items, err := c.list(ctx, after, through, c.page)
	if err != nil {
		return after, err
	}
	if len(items) > c.page {
		return after, p.ErrIndexIntegrity
	}
	for _, item := range items {
		if item.OwnerID == 0 || item.ProjectID <= after || item.ProjectID > through {
			return after, p.ErrIndexIntegrity
		}
		if err = ctx.Err(); err != nil {
			return after, err
		}
		err = c.pass(ctx, item.OwnerID, item.ProjectID)
		if ctx.Err() != nil {
			return after, ctx.Err()
		}
		if err != nil && !errors.Is(err, p.ErrIndexTemporary) {
			return after, err
		}
		after = item.ProjectID
	}
	if len(items) < c.page {
		return 0, nil
	}
	return after, nil
}

func (c *LocalCleanup) Run(ctx context.Context) error {
	var next, through uint64
	for {
		var err error
		if next == 0 {
			through, err = c.end(ctx)
			if err != nil {
				return err
			}
		}
		if next, err = c.step(ctx, next, through); err != nil {
			return err
		}
		timer := time.NewTimer(c.interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
