package mianshi

import (
	"context"
	"errors"
	"io"
	"time"
)

// RunOpt1Native keeps a synchronous Hertz handler alive through model
// generation. The caller must use the same HertzQuestionStream for engine
// events, question delivery, and this heartbeat. No producer outlives run.
func RunOpt1Native(ctx context.Context, writer *HertzQuestionStream, run func(context.Context)) error {
	return runOpt1Keepalive(ctx, writer, 15*time.Second, run)
}

func runOpt1Keepalive(parent context.Context, writer io.Writer, interval time.Duration, run func(context.Context)) error {
	ctx, cancel := context.WithCancelCause(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTicker(interval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if ctx.Err() != nil {
					return
				}
				if err := SendHeartbeatEvent(writer); err != nil {
					cancel(errors.Join(ErrWriteEvidenceUnavailable, err))
					return
				}
			}
		}
	}()
	defer func() { cancel(nil); <-done }()
	if ctx.Err() == nil {
		run(ctx)
	}
	return context.Cause(ctx)
}
