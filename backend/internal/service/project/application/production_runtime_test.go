package application

import (
	"context"
	"errors"
	"strings"
	"testing"

	p "ai-eino-interview-agent/internal/domain/project"
	projectservice "ai-eino-interview-agent/internal/service/project"
)

func TestLocalCleanupFailureStopsBothWorkersAndClosesAdmission(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	left := make(chan struct{}, 2)
	peer := runnerFunc(func(ctx context.Context) error {
		<-ctx.Done()
		left <- struct{}{}
		return ctx.Err()
	})
	delegate := &uploadDelegate{}
	rt := newTestRuntime(peer, peer, delegate)
	rt.cleanup = runnerFunc(func(context.Context) error { return p.ErrIndexIntegrity })
	if err := rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, rt.Done())
	if rt.State() != StateFailed || !errors.Is(rt.Failure(), ErrWorkerExited) || !strings.Contains(rt.Failure().Error(), "cleanup") || len(left) != 2 {
		t.Fatalf("unconfirmed shutdown: state=%s failure=%v peers=%d", rt.State(), rt.Failure(), len(left))
	}
	if _, err := rt.Upload().SubmitZIP(ctx, p.SubmitRequest{}, nil, 0); !errors.Is(err, projectservice.ErrUnavailable) || delegate.calls != 0 {
		t.Fatalf("upload was admitted after cleanup failure: %v", err)
	}
}
