// Package application assembles the project query, upload and worker services.
// It exposes an explicitly isolated fixture constructor and a production
// constructor whose capability gates remain closed until real validation.
package application

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	p "ai-eino-interview-agent/internal/domain/project"
	repository "ai-eino-interview-agent/internal/repository/project"
	projectservice "ai-eino-interview-agent/internal/service/project"
	"ai-eino-interview-agent/internal/service/project/indexing"
	"ai-eino-interview-agent/internal/service/project/worker"
)

var (
	ErrAlreadyStarted = errors.New("project application already started")
	ErrWorkerExited   = errors.New("project worker exited unexpectedly")
)

type State string

const (
	StateReady   State = "READY"
	StateRunning State = "RUNNING"
	StateStopped State = "STOPPED"
	StateFailed  State = "FAILED"
)

type Config struct {
	Limits      projectservice.Limits
	ParseWorker worker.Config
	IndexWorker indexing.Config
}

func DefaultConfig() Config {
	return Config{
		Limits:      projectservice.DefaultLimits(),
		ParseWorker: worker.DefaultConfig(),
		IndexWorker: indexing.DefaultConfig(),
	}
}

type runner interface {
	Run(context.Context) error
}

type uploader interface {
	SubmitZIP(context.Context, p.SubmitRequest, io.ReaderAt, int64) (p.SubmitResult, error)
}

type gatedUploader struct {
	mu        sync.Mutex
	inner     uploader
	accepting bool
	appCtx    context.Context
}

func (u *gatedUploader) open(ctx context.Context) {
	u.mu.Lock()
	u.appCtx = ctx
	u.accepting = true
	u.mu.Unlock()
}

func (u *gatedUploader) close() {
	u.mu.Lock()
	u.accepting = false
	u.appCtx = nil
	u.mu.Unlock()
}

func (u *gatedUploader) SubmitZIP(ctx context.Context, request p.SubmitRequest, archive io.ReaderAt, size int64) (p.SubmitResult, error) {
	u.mu.Lock()
	admitted := u.accepting && u.appCtx != nil && u.appCtx.Err() == nil
	u.mu.Unlock()
	if !admitted {
		return p.SubmitResult{}, projectservice.ErrUnavailable
	}
	return u.inner.SubmitZIP(ctx, request, archive, size)
}

type Runtime struct {
	query    *projectservice.QueryService
	upload   *gatedUploader
	bindings *projectservice.InterviewBindingResolver

	parse, index, cleanup runner

	mu      sync.Mutex
	state   State
	started bool
	cancel  context.CancelFunc
	done    chan struct{}
	closed  bool
	failure error
}

// NewIsolated assembles the complete pipeline only for an explicit offline
// fixture composition. Production configuration has no mode selector that can
// reach this constructor.
func NewIsolated(repository *repository.MySQL, embedding p.Embedder, index p.IndexAdapter, config Config) (*Runtime, error) {
	if repository == nil || embedding == nil || index == nil {
		return nil, p.ErrProductionIndexDisabled
	}
	if !embedding.Spec().Fixture || embedding.Spec().External || !index.Target().Fixture {
		return nil, p.ErrProductionIndexDisabled
	}
	if err := p.CheckEmbeddingUse(embedding.Spec(), false); err != nil {
		return nil, err
	}
	return assemble(repository, embedding, index, config)
}

func assemble(repository *repository.MySQL, embedding p.Embedder, index p.IndexAdapter, config Config) (*Runtime, error) {
	bindings, err := projectservice.NewInterviewBindingResolver(repository)
	if err != nil {
		return nil, err
	}
	indexer, err := indexing.New(repository, embedding, index, config.IndexWorker)
	if err != nil {
		return nil, err
	}
	return assembleRunners(repository, bindings, indexer, nil, config)
}

func assembleRunners(repository *repository.MySQL, bindings *projectservice.InterviewBindingResolver, indexer, cleanup runner, config Config) (*Runtime, error) {
	upload, err := projectservice.New(repository, config.Limits)
	if err != nil {
		return nil, err
	}
	query, err := projectservice.NewQueryService(repository)
	if err != nil {
		return nil, err
	}
	parse, err := worker.New(repository, config.ParseWorker)
	if err != nil {
		return nil, err
	}
	return &Runtime{
		query:    query,
		upload:   &gatedUploader{inner: upload},
		bindings: bindings,
		parse:    parse,
		index:    indexer,
		cleanup:  cleanup,
		state:    StateReady,
		done:     make(chan struct{}),
	}, nil
}

func (r *Runtime) Query() *projectservice.QueryService {
	if r == nil {
		return nil
	}
	return r.query
}

func (r *Runtime) Upload() uploader {
	if r == nil {
		return nil
	}
	return r.upload
}

func (r *Runtime) InterviewBindings() *projectservice.InterviewBindingResolver {
	if r == nil {
		return nil
	}
	return r.bindings
}

func (r *Runtime) State() State {
	if r == nil {
		return StateStopped
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state
}

func (r *Runtime) Failure() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.failure
}

func (r *Runtime) Done() <-chan struct{} {
	if r == nil {
		closed := make(chan struct{})
		close(closed)
		return closed
	}
	return r.done
}

// Start launches both workers under an application context. Start may be called
// once; shutdown and worker failure both permanently close upload admission.
func (r *Runtime) Start(parent context.Context) error {
	if r == nil || parent == nil {
		return p.ErrInvalid
	}
	r.mu.Lock()
	if r.started || r.state != StateReady {
		r.mu.Unlock()
		return ErrAlreadyStarted
	}
	if err := parent.Err(); err != nil {
		r.started = true
		r.state = StateStopped
		r.closed = true
		close(r.done)
		r.mu.Unlock()
		return err
	}
	r.started = true
	r.state = StateRunning
	ctx, cancel := context.WithCancel(parent)
	r.cancel = cancel
	r.upload.open(ctx)
	r.mu.Unlock()

	go r.supervise(ctx)
	return nil
}

type runResult struct {
	name string
	err  error
}

func (r *Runtime) supervise(ctx context.Context) {
	results := make(chan runResult, 3)
	run := func(name string, worker runner) {
		results <- runResult{name: name, err: worker.Run(ctx)}
	}
	go run("parse", r.parse)
	go run("index", r.index)
	count := 2
	if r.cleanup != nil {
		go run("cleanup", r.cleanup)
		count++
	}

	first := <-results
	r.upload.close()
	unexpected := ctx.Err() == nil
	if unexpected {
		r.cancel()
	}

	var failure error
	if unexpected {
		failure = fmt.Errorf("%w: %s: %v", ErrWorkerExited, first.name, first.err)
	}
	for i := 1; i < count; i++ {
		result := <-results
		if unexpected && result.err != nil && !errors.Is(result.err, context.Canceled) {
			failure = errors.Join(failure, fmt.Errorf("%s: %w", result.name, result.err))
		}
	}

	r.mu.Lock()
	r.failure = failure
	if failure == nil {
		r.state = StateStopped
	} else {
		r.state = StateFailed
	}
	r.closed = true
	r.mu.Unlock()
	close(r.done)
}

// Shutdown stops upload admission, cancels both workers and waits for both Run
// calls to return. A timeout reports that exit is not yet confirmed.
func (r *Runtime) Shutdown(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		return p.ErrInvalid
	}
	r.mu.Lock()
	if !r.started {
		r.upload.close()
		r.state = StateStopped
		if !r.closed {
			r.closed = true
			close(r.done)
		}
		r.mu.Unlock()
		return nil
	}
	r.upload.close()
	cancel := r.cancel
	done := r.done
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	select {
	case <-done:
		return r.Failure()
	case <-ctx.Done():
		return ctx.Err()
	}
}
