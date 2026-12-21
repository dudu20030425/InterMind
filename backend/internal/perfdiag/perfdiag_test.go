package perfdiag

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"strings"
	"testing"
	"time"
)

func captureLog(t *testing.T, fn func()) string {
	t.Helper()
	var out bytes.Buffer
	oldOut, oldFlags, oldPrefix := log.Writer(), log.Flags(), log.Prefix()
	log.SetOutput(&out)
	log.SetFlags(0)
	log.SetPrefix("")
	defer func() {
		log.SetOutput(oldOut)
		log.SetFlags(oldFlags)
		log.SetPrefix(oldPrefix)
	}()
	fn()
	return out.String()
}

func TestNestedModelCallsCountAndNoContent(t *testing.T) {
	ctx := WithScope(context.Background(), 99, 2)
	ctx, parent := Start(ctx, "fact_total", "assessment_parallel")
	ctx, child := Start(ctx, "fact_atomic", "assessment_parallel")
	RecordModelCall(ctx, time.Now(), 200, nil)
	child.Finish(ctx, "succeeded", "", map[string]any{"claims_count": 0})
	parent.Finish(ctx, "succeeded", "", map[string]any{"claims_count": 0})

	// Verify the JSON event content through a fresh recorder capture.
	got := captureLog(t, func() {
		cctx := WithScope(context.Background(), 100, 3)
		cctx, p := Start(cctx, "fact_total", "assessment_parallel")
		cctx, c := Start(cctx, "fact_atomic", "assessment_parallel")
		RecordModelCall(cctx, time.Now(), 200, nil)
		c.Finish(cctx, "succeeded", "", map[string]any{"claims_count": 0})
		p.Finish(cctx, "succeeded", "", map[string]any{"claims_count": 0})
	})
	if !strings.Contains(got, `"stage":"fact_total"`) ||
		!strings.Contains(got, `"model_calls":1`) ||
		!strings.Contains(got, `"report_id":100`) {
		t.Fatalf("missing nested diagnostic fields: %s", got)
	}
}

func TestDeadlineCodeIsContentFree(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if got := ErrorCode(ctx, ctx.Err(), "raw error should never be emitted"); got != "deadline_exceeded" {
		t.Fatalf("code=%q", got)
	}
	if got := ErrorCode(context.Background(), errors.New("secret prompt answer"), "stage_failed"); got != "stage_failed" {
		t.Fatalf("fallback=%q", got)
	}
}

func TestCodedErrorsKeepStableCodeWithoutRawText(t *testing.T) {
	cause := errors.New("secret prompt answer")
	err := WithCode(cause, "quality_dimension_enum")
	if err.Error() != "quality_dimension_enum" || DiagnosticCode(err) != "quality_dimension_enum" {
		t.Fatalf("coded error=%q diagnostic=%q", err.Error(), DiagnosticCode(err))
	}
	if !errors.Is(err, cause) {
		t.Fatal("coded error lost its cause chain")
	}
	if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "answer") {
		t.Fatalf("coded error leaked raw cause: %q", err.Error())
	}
	if got := ErrorCode(context.Background(), err, "fallback"); got != "quality_dimension_enum" {
		t.Fatalf("error code=%q", got)
	}
}

func TestDisabledStageWithoutScopeEmitsNothing(t *testing.T) {
	got := captureLog(t, func() {
		_, stage := Start(context.Background(), "quality", "assessment_parallel")
		stage.Finish(context.Background(), "succeeded", "", nil)
	})
	if got != "" {
		t.Fatalf("unexpected disabled log: %s", got)
	}
}

func TestMain(m *testing.M) {
	os.Exit(m.Run())
}
