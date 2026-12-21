// Package perfdiag emits content-free latency diagnostics for the isolated
// latency experiment. It never emits model input/output, answers, resumes,
// repository content, credentials or raw error strings.
package perfdiag

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"sync/atomic"
	"time"
)

const Schema = "latency-diag/v1"

type scopeKey struct{}
type stageKey struct{}

type scope struct {
	reportID      uint64
	questionIndex int32
}

type stageState struct {
	name   string
	parent *stageState
	calls  atomic.Int32
}

type codedError struct {
	code  string
	cause error
}

func (e *codedError) Error() string {
	if e == nil || e.code == "" {
		return "diagnostic failure"
	}
	return e.code
}

func (e *codedError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

func (e *codedError) DiagnosticCode() string {
	if e == nil {
		return ""
	}
	return e.code
}

// WithCode attaches a stable content-free diagnostic code without exposing the
// wrapped error text through Error(). Unwrap remains available for standard
// context checks.
func WithCode(err error, code string) error {
	code = strings.TrimSpace(code)
	if code == "" {
		return err
	}
	return &codedError{code: code, cause: err}
}

// DiagnosticCode returns the nearest stable code attached by WithCode.
func DiagnosticCode(err error) string {
	if err == nil {
		return ""
	}
	var coded interface{ DiagnosticCode() string }
	if errors.As(err, &coded) {
		return strings.TrimSpace(coded.DiagnosticCode())
	}
	return ""
}

type Stage struct {
	ctx      context.Context
	started  time.Time
	stage    string
	parallel string
	scope    scope
	state    *stageState
	enabled  bool
}

// WithScope binds only non-sensitive record/question identifiers to a context.
func WithScope(ctx context.Context, reportID uint64, questionIndex int32) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, scopeKey{}, scope{reportID: reportID, questionIndex: questionIndex})
}

func scopeFrom(ctx context.Context) (scope, bool) {
	if ctx == nil {
		return scope{}, false
	}
	v, ok := ctx.Value(scopeKey{}).(scope)
	return v, ok && v.reportID > 0
}

// StartScoped creates a stage when the caller has explicit trusted identifiers.
// It is used at the outer boundaries of question retrieval and generation.
func StartScoped(
	ctx context.Context,
	stage, parallel string,
	reportID uint64,
	questionIndex int32,
) (context.Context, *Stage) {
	if ctx == nil {
		ctx = context.Background()
	}
	if reportID > 0 {
		ctx = WithScope(ctx, reportID, questionIndex)
	}
	return Start(ctx, stage, parallel)
}

// Start starts a nested stage. Model calls made with the returned context are
// counted on this stage and every parent stage.
func Start(ctx context.Context, stage, parallel string) (context.Context, *Stage) {
	if ctx == nil {
		ctx = context.Background()
	}
	sc, ok := scopeFrom(ctx)
	parent, _ := ctx.Value(stageKey{}).(*stageState)
	state := &stageState{name: stage, parent: parent}
	out := &Stage{
		ctx:      ctx,
		started:  time.Now(),
		stage:    stage,
		parallel: parallel,
		scope:    sc,
		state:    state,
		enabled:  ok,
	}
	if !out.enabled {
		return ctx, out
	}
	return context.WithValue(ctx, stageKey{}, state), out
}

// RecordModelCall records one outbound chat-model HTTP attempt. The returned
// function records completion without inspecting response content.
func RecordModelCall(ctx context.Context, started time.Time, statusCode int, err error) {
	if ctx == nil {
		return
	}
	state, _ := ctx.Value(stageKey{}).(*stageState)
	sc, scoped := scopeFrom(ctx)
	if state == nil || !scoped {
		return
	}
	for cur := state; cur != nil; cur = cur.parent {
		cur.calls.Add(1)
	}
	ended := time.Now()
	fields := map[string]any{
		"schema":           Schema,
		"report_id":        sc.reportID,
		"question_index":   sc.questionIndex,
		"stage":            "model_http",
		"parent_stage":     state.name,
		"started_at":       formatTime(started),
		"ended_at":         formatTime(ended),
		"elapsed_ms":       elapsedMS(started, ended),
		"status_code":      statusCode,
		"model_calls":      1,
		"deadline_reached": deadlineReached(ctx, err),
		"error_code":       ErrorCode(ctx, err, "model_call_failed"),
	}
	logEvent("LatencyModel", fields)
}

// Finish emits exactly one content-free stage event.
func (s *Stage) Finish(
	ctx context.Context,
	status, errorCode string,
	extra map[string]any,
) {
	if s == nil || !s.enabled {
		return
	}
	if ctx == nil {
		ctx = s.ctx
	}
	ended := time.Now()
	fields := map[string]any{
		"schema":           Schema,
		"report_id":        s.scope.reportID,
		"question_index":   s.scope.questionIndex,
		"stage":            s.stage,
		"started_at":       formatTime(s.started),
		"ended_at":         formatTime(ended),
		"elapsed_ms":       elapsedMS(s.started, ended),
		"status":           statusOrDefault(status),
		"error_code":       strings.TrimSpace(errorCode),
		"deadline_reached": deadlineReached(ctx, nil) || isDeadlineCode(errorCode),
		"model_calls":      int(s.state.calls.Load()),
	}
	if s.parallel != "" {
		fields["parallel_group"] = s.parallel
	}
	for key, value := range extra {
		if key == "" || value == nil {
			continue
		}
		fields[key] = value
	}
	logEvent("LatencyDiag", fields)
}

// ErrorCode converts an execution error to a stable, content-free code.
func ErrorCode(ctx context.Context, err error, fallback string) string {
	if err == nil {
		if ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "deadline_exceeded"
		}
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) || (ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)) {
		return "deadline_exceeded"
	}
	if errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled)) {
		return "canceled"
	}
	if code := DiagnosticCode(err); code != "" {
		return code
	}
	return strings.TrimSpace(fallback)
}

func statusOrDefault(status string) string {
	if strings.TrimSpace(status) == "" {
		return "completed"
	}
	return status
}

func isDeadlineCode(code string) bool {
	lower := strings.ToLower(strings.TrimSpace(code))
	return strings.Contains(lower, "deadline") || strings.Contains(lower, "timeout")
}

func deadlineReached(ctx context.Context, err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	return ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)
}

func elapsedMS(started, ended time.Time) int64 {
	ms := ended.Sub(started).Milliseconds()
	if ms < 0 {
		return 0
	}
	return ms
}

func formatTime(value time.Time) string {
	return value.UTC().Format(time.RFC3339Nano)
}

func logEvent(prefix string, fields map[string]any) {
	raw, err := json.Marshal(fields)
	if err != nil {
		return
	}
	log.Printf("[%s] %s", prefix, raw)
}
