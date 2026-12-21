package indexing

import (
	"context"
	"reflect"
	"testing"

	p "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
)

func TestLocalCleanupRevisitsPriorAndUnconfirmedTombstones(t *testing.T) {
	var calls []uint64
	c := LocalCleanup{page: 1, list: func(_ context.Context, after, through uint64, limit int) ([]repo.CleanupScope, error) {
		if after >= through {
			return nil, nil
		}
		return []repo.CleanupScope{{OwnerID: 1, ProjectID: after + 1}}, nil
	}, pass: func(_ context.Context, _, project uint64) error {
		calls = append(calls, project)
		if len(calls) == 1 {
			return p.ErrIndexTemporary
		}
		return nil
	}}
	ctx := context.Background()
	var next uint64
	for range 4 {
		var err error
		next, err = c.step(ctx, next, 2)
		if err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(calls, []uint64{1, 2, 1}) {
		t.Fatalf("sweep did not revisit: %v", calls)
	}
}
