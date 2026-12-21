package application

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	handler "ai-eino-interview-agent/api/handler/project"
	interviewrouter "ai-eino-interview-agent/api/router/interview"
	"ai-eino-interview-agent/internal/config"
	p "ai-eino-interview-agent/internal/domain/project"
	appmiddleware "ai-eino-interview-agent/internal/middleware"
	projectservice "ai-eino-interview-agent/internal/service/project"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
)

type runnerFunc func(context.Context) error

func (f runnerFunc) Run(ctx context.Context) error { return f(ctx) }

type uploadDelegate struct {
	calls int
}

func (u *uploadDelegate) SubmitZIP(context.Context, p.SubmitRequest, io.ReaderAt, int64) (p.SubmitResult, error) {
	u.calls++
	return p.SubmitResult{}, nil
}

func newTestRuntime(parse, index runner, upload uploader) *Runtime {
	return &Runtime{
		upload: &gatedUploader{inner: upload},
		parse:  parse,
		index:  index,
		state:  StateReady,
		done:   make(chan struct{}),
	}
}

func awaitClosed(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for runtime shutdown")
	}
}

func awaitSignal(t *testing.T, signal <-chan struct{}, label string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", label)
	}
}

func TestStage61CWorkerFailureRevokesUploadsAndCancelsPeer(t *testing.T) {
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseWorker := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseWorker)
	peerStarted := make(chan struct{})
	peerCancelled := make(chan struct{})
	delegate := &uploadDelegate{}
	runtime := newTestRuntime(
		runnerFunc(func(context.Context) error {
			<-release
			return errors.New("parse worker stopped")
		}),
		runnerFunc(func(ctx context.Context) error {
			close(peerStarted)
			<-ctx.Done()
			close(peerCancelled)
			return ctx.Err()
		}),
		delegate,
	)
	if err := runtime.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Start(context.Background()); !errors.Is(err, ErrAlreadyStarted) {
		t.Fatalf("duplicate start=%v", err)
	}
	awaitSignal(t, peerStarted, "parse worker start")
	releaseWorker()
	awaitClosed(t, runtime.Done())

	if runtime.State() != StateFailed || !errors.Is(runtime.Failure(), ErrWorkerExited) {
		t.Fatalf("state=%s failure=%v", runtime.State(), runtime.Failure())
	}
	awaitSignal(t, peerCancelled, "peer cancellation")
	if _, err := runtime.Upload().SubmitZIP(context.Background(), p.SubmitRequest{}, nil, 0); !errors.Is(err, projectservice.ErrUnavailable) {
		t.Fatalf("upload after failure=%v", err)
	}
	if delegate.calls != 0 {
		t.Fatalf("revoked upload reached delegate: %d", delegate.calls)
	}
	if err := runtime.Start(context.Background()); !errors.Is(err, ErrAlreadyStarted) {
		t.Fatalf("restart after failure=%v", err)
	}
}

func TestStage61CContextCancellationWaitsForBothWorkers(t *testing.T) {
	started := make(chan struct{}, 2)
	bothExited := make(chan struct{})
	var exited atomic.Int32
	worker := runnerFunc(func(ctx context.Context) error {
		started <- struct{}{}
		<-ctx.Done()
		if exited.Add(1) == 2 {
			close(bothExited)
		}
		return ctx.Err()
	})
	runtime := newTestRuntime(worker, worker, &uploadDelegate{})
	appCtx, cancel := context.WithCancel(context.Background())
	if err := runtime.Start(appCtx); err != nil {
		t.Fatal(err)
	}
	awaitSignal(t, started, "parse worker start")
	awaitSignal(t, started, "index worker start")
	cancel()
	awaitClosed(t, runtime.Done())
	awaitSignal(t, bothExited, "both worker exits")
	if runtime.State() != StateStopped || runtime.Failure() != nil {
		t.Fatalf("state=%s failure=%v", runtime.State(), runtime.Failure())
	}
	if _, err := runtime.Upload().SubmitZIP(context.Background(), p.SubmitRequest{}, nil, 0); !errors.Is(err, projectservice.ErrUnavailable) {
		t.Fatalf("upload after cancellation=%v", err)
	}
	if err := runtime.Start(context.Background()); !errors.Is(err, ErrAlreadyStarted) {
		t.Fatalf("restart after shutdown=%v", err)
	}
}

func TestStage61CProductionCapabilityRemainsClosed(t *testing.T) {
	if runtime, err := NewProduction(context.Background(), ProductionDependencies{}); runtime != nil || !errors.Is(err, p.ErrProductionIndexDisabled) {
		t.Fatalf("runtime=%v err=%v", runtime, err)
	}
	if runtime, err := NewProduction(nil, ProductionDependencies{}); runtime != nil || !errors.Is(err, p.ErrInvalid) {
		t.Fatalf("nil context runtime=%v err=%v", runtime, err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if runtime, err := NewProduction(cancelled, ProductionDependencies{}); runtime != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled context runtime=%v err=%v", runtime, err)
	}
	if runtime, err := NewIsolated(nil, nil, nil, DefaultConfig()); runtime != nil || !errors.Is(err, p.ErrProductionIndexDisabled) {
		t.Fatalf("fixture runtime=%v err=%v", runtime, err)
	}
}

func TestStage61CShutdownBeforeStartIsPermanent(t *testing.T) {
	worker := runnerFunc(func(ctx context.Context) error { return ctx.Err() })
	runtime := newTestRuntime(worker, worker, &uploadDelegate{})
	if err := runtime.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, runtime.Done())
	if err := runtime.Start(context.Background()); !errors.Is(err, ErrAlreadyStarted) {
		t.Fatalf("start after pre-start shutdown=%v", err)
	}
}

func TestStage61CFixParentCancellationRevokesUploadBeforeWorkerExit(t *testing.T) {
	started := make(chan struct{}, 2)
	observed := make(chan struct{}, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseWorkers := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseWorkers)
	worker := runnerFunc(func(ctx context.Context) error {
		started <- struct{}{}
		<-ctx.Done()
		observed <- struct{}{}
		<-release
		return ctx.Err()
	})
	delegate := &uploadDelegate{}
	runtime := newTestRuntime(worker, worker, delegate)
	if _, err := runtime.Upload().SubmitZIP(context.Background(), p.SubmitRequest{}, nil, 0); !errors.Is(err, projectservice.ErrUnavailable) {
		t.Fatalf("upload before start=%v", err)
	}
	parent, cancel := context.WithCancel(context.Background())
	if err := runtime.Start(parent); err != nil {
		t.Fatal(err)
	}
	awaitSignal(t, started, "parse worker start")
	awaitSignal(t, started, "index worker start")
	if _, err := runtime.Upload().SubmitZIP(context.Background(), p.SubmitRequest{}, nil, 0); err != nil || delegate.calls != 1 {
		t.Fatalf("normal upload err=%v calls=%d", err, delegate.calls)
	}
	cancel()
	awaitSignal(t, observed, "parse context cancellation")
	awaitSignal(t, observed, "index context cancellation")
	select {
	case <-runtime.Done():
		t.Fatal("Done closed before workers were released")
	default:
	}
	_, uploadErr := runtime.Upload().SubmitZIP(context.Background(), p.SubmitRequest{}, nil, 0)
	calls := delegate.calls
	releaseWorkers()
	awaitClosed(t, runtime.Done())
	if !errors.Is(uploadErr, projectservice.ErrUnavailable) || calls != 1 {
		t.Fatalf("upload during cancellation err=%v calls=%d", uploadErr, calls)
	}
	if runtime.State() != StateStopped {
		t.Fatalf("state=%s", runtime.State())
	}
}

func TestStage61CFixCancelledParentDoesNotStartWorkers(t *testing.T) {
	var workerCalls atomic.Int32
	worker := runnerFunc(func(context.Context) error {
		workerCalls.Add(1)
		return nil
	})
	delegate := &uploadDelegate{}
	runtime := newTestRuntime(worker, worker, delegate)
	parent, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runtime.Start(parent); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled parent start=%v", err)
	}
	awaitClosed(t, runtime.Done())
	if runtime.State() != StateStopped || workerCalls.Load() != 0 {
		t.Fatalf("state=%s worker_calls=%d", runtime.State(), workerCalls.Load())
	}
	if _, err := runtime.Upload().SubmitZIP(context.Background(), p.SubmitRequest{}, nil, 0); !errors.Is(err, projectservice.ErrUnavailable) || delegate.calls != 0 {
		t.Fatalf("upload after cancelled start err=%v calls=%d", err, delegate.calls)
	}
	if err := runtime.Start(context.Background()); !errors.Is(err, ErrAlreadyStarted) {
		t.Fatalf("restart after cancelled start=%v", err)
	}
}

func TestStage61CFixCancelledRuntimeHTTPUploadReturns503(t *testing.T) {
	started := make(chan struct{}, 2)
	observed := make(chan struct{}, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseWorkers := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseWorkers)
	worker := runnerFunc(func(ctx context.Context) error {
		started <- struct{}{}
		<-ctx.Done()
		observed <- struct{}{}
		<-release
		return ctx.Err()
	})
	delegate := &uploadDelegate{}
	runtime := newTestRuntime(worker, worker, delegate)
	parent, cancel := context.WithCancel(context.Background())
	if err := runtime.Start(parent); err != nil {
		t.Fatal(err)
	}
	awaitSignal(t, started, "parse worker start")
	awaitSignal(t, started, "index worker start")

	config.Global.Security.JWTSecret = "stage61c-fix-cancel-secret"
	config.Global.Security.JWTExpiration = "1h"
	token, err := appmiddleware.GenerateToken(7, "owner", "user")
	if err != nil {
		t.Fatal(err)
	}
	handler.ConfigureUpload(runtime.Upload())
	t.Cleanup(func() { handler.ConfigureUpload(nil) })
	h := server.New()
	h.Use(appmiddleware.JWTMiddlewareWithSkipper(interviewrouter.AuthSkipper()))
	h.POST("/api/projects", handler.CreateProject)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	file, err := writer.CreateFormFile("file", "source.zip")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = file.Write([]byte("not-reached"))
	_ = writer.WriteField("name", "cancelled")
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}

	cancel()
	awaitSignal(t, observed, "parse context cancellation")
	awaitSignal(t, observed, "index context cancellation")
	select {
	case <-runtime.Done():
		t.Fatal("Done closed before workers were released")
	default:
	}
	response := ut.PerformRequest(h.Engine, consts.MethodPost, "/api/projects",
		&ut.Body{Body: bytes.NewReader(body.Bytes()), Len: body.Len()},
		ut.Header{Key: "Content-Type", Value: writer.FormDataContentType()},
		ut.Header{Key: "Authorization", Value: "Bearer " + token},
	)
	if response.Code != consts.StatusServiceUnavailable || delegate.calls != 0 {
		t.Fatalf("cancelled HTTP upload status=%d calls=%d", response.Code, delegate.calls)
	}
	releaseWorkers()
	awaitClosed(t, runtime.Done())
}
