package worker

import (
	p "ai-eino-interview-agent/internal/domain/project"
	repository "ai-eino-interview-agent/internal/repository/project"
	service "ai-eino-interview-agent/internal/service/project"
	parsing "ai-eino-interview-agent/internal/service/project/parsing"
	"context"
	"errors"
	"time"
)

type Config struct {
	WorkerConcurrency               int
	Policy                          p.JobPolicy
	PollInterval, HeartbeatInterval time.Duration
	Splitter                        p.SplitterConfig
}

func DefaultConfig() Config {
	return Config{WorkerConcurrency: 1, Policy: p.DefaultJobPolicy(), PollInterval: 5 * time.Second, HeartbeatInterval: 15 * time.Second, Splitter: p.DefaultSplitterConfig()}
}
func (c Config) Validate() error {
	if c.WorkerConcurrency != 1 || c.Policy.Validate() != nil || c.PollInterval <= 0 || c.HeartbeatInterval <= 0 || c.HeartbeatInterval >= c.Policy.LeaseDuration || c.Splitter.Validate() != nil {
		return p.ErrInvalid
	}
	return nil
}

type Worker struct {
	repository *repository.MySQL
	config     Config
}
type RunResult struct {
	Claimed bool
	JobID   uint64
	Scope   p.Scope
	Outcome string
	Failure p.JobFailure
}

func New(r *repository.MySQL, c Config) (*Worker, error) {
	if r == nil || c.Validate() != nil {
		return nil, p.ErrInvalid
	}
	return &Worker{r, c}, nil
}
func classify(err error) p.JobFailure {
	switch {
	case errors.Is(err, repository.ErrIntegrity):
		return p.FailureIntegrity
	case errors.Is(err, p.ErrDerivedLimit):
		return p.FailureCapacity
	case errors.Is(err, repository.ErrConflict):
		return p.FailureConfiguration
	case errors.Is(err, p.ErrInvalid), errors.Is(err, repository.ErrImmutable), errors.Is(err, repository.ErrNotFound):
		return p.FailureContract
	default:
		return p.FailureTemporary
	}
}

// heartbeat is a small lifecycle helper. Its tests may substitute only the
// renewal callback; integration tests use the real Repository and services.
func heartbeat(ctx context.Context, interval time.Duration, renew func(context.Context) error, lost func()) <-chan error {
	done := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				done <- nil
				return
			case <-ticker.C:
				if e := renew(ctx); e != nil {
					if ctx.Err() != nil {
						done <- nil
						return
					}
					lost()
					done <- e
					return
				}
			}
		}
	}()
	return done
}
func (w *Worker) RunOnce(ctx context.Context) (RunResult, error) {
	claim, e := w.repository.ClaimJob(ctx, w.config.Policy)
	if errors.Is(e, repository.ErrNoJob) {
		return RunResult{Outcome: "idle"}, nil
	}
	if e != nil {
		return RunResult{}, e
	}
	out := RunResult{Claimed: true, JobID: claim.Job.JobID, Scope: claim.Execution.Scope}
	bound, e := w.repository.WithJobExecution(claim.Execution)
	if e != nil {
		return out, e
	}
	workCtx, cancelWork := context.WithCancel(ctx)
	defer cancelWork()
	hbCtx, stopHeartbeat := context.WithCancel(workCtx)
	done := heartbeat(hbCtx, w.config.HeartbeatInterval, func(c context.Context) error { return w.repository.HeartbeatJob(c, claim.Execution, w.config.Policy) }, cancelWork)
	parser, _ := parsing.New(bound)
	_, e = parser.ParseVersion(workCtx, claim.Execution.Scope)
	if e == nil {
		e = w.repository.AdvanceJobPhase(workCtx, claim.Execution)
	}
	if e == nil {
		builder, _ := service.NewDerivation(bound, w.config.Splitter)
		_, e = builder.BuildDerivedKnowledge(workCtx, claim.Execution.Scope)
	}
	// Join renewal before any lease-clearing lifecycle transition. A late ticker
	// cannot misinterpret our own completed handoff as somebody else's takeover.
	stopHeartbeat()
	heartbeatErr := <-done
	if heartbeatErr != nil {
		out.Outcome = "ownership_uncertain"
		if errors.Is(heartbeatErr, repository.ErrLeaseLost) || errors.Is(heartbeatErr, repository.ErrLeaseRequired) {
			out.Outcome = "lease_lost"
		}
		return out, heartbeatErr
	}
	if ctx.Err() != nil {
		out.Outcome = "cancelled"
		return out, ctx.Err()
	}
	if e != nil {
		if errors.Is(e, repository.ErrLeaseLost) || errors.Is(e, repository.ErrLeaseRequired) {
			out.Outcome = "lease_lost"
			return out, e
		}
		if errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) {
			out.Outcome = "cancelled"
			return out, e
		}
		out.Failure = classify(e)
		if updateErr := w.repository.FailJob(ctx, claim.Execution, w.config.Policy, out.Failure); updateErr != nil {
			out.Outcome = "failure_state_unknown"
			return out, updateErr
		}
		out.Outcome = "retry"
		if out.Failure != p.FailureTemporary || claim.Job.Attempts >= w.config.Policy.MaxAttempts {
			out.Outcome = "failed"
		}
		return out, e
	}
	if e = w.repository.CompleteDerivationJob(ctx, claim.Execution); e != nil {
		out.Outcome = "handoff_unconfirmed"
		return out, e
	}
	out.Outcome = "index_pending"
	return out, nil
}

// Run continues handled retry/terminal/lost-lease outcomes. Unconfirmed database
// lifecycle errors are returned to the caller; durable leases permit restart.
// This worker is not started from main or any production application initializer.
func (w *Worker) Run(ctx context.Context) error {
	for {
		result, e := w.RunOnce(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e != nil && result.Outcome != "retry" && result.Outcome != "failed" && result.Outcome != "lease_lost" {
			return e
		}
		timer := time.NewTimer(w.config.PollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
