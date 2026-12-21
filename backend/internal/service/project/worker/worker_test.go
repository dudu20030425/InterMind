package worker

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestHeartbeatLifecycleAndLoss(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	renewed := make(chan struct{}, 1)
	done := heartbeat(ctx, time.Millisecond, func(context.Context) error {
		select {
		case renewed <- struct{}{}:
		default:
		}
		return nil
	}, func() { t.Error("unexpected loss") })
	select {
	case <-renewed:
	case <-time.After(2 * time.Second):
		t.Fatal("no heartbeat")
	}
	cancel()
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("heartbeat leak")
	}
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	lost := make(chan struct{}, 1)
	failure := errors.New("renewal unavailable")
	done = heartbeat(ctx, time.Millisecond, func(context.Context) error { return failure }, func() { lost <- struct{}{} })
	select {
	case e := <-done:
		if !errors.Is(e, failure) {
			t.Fatal(e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("heartbeat loss not returned")
	}
	select {
	case <-lost:
	default:
		t.Fatal("loss did not cancel processing")
	}
}
