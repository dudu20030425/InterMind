package questiongeneration

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	qplan "ai-eino-interview-agent/internal/service/questionplan"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func captureQuestionGenerationDiagnostics(t *testing.T) *[]questionGenerationDiagnostic {
	t.Helper()
	previous := emitQuestionGenerationDiagnostic
	captured := []questionGenerationDiagnostic{}
	emitQuestionGenerationDiagnostic = func(value questionGenerationDiagnostic) {
		captured = append(captured, value)
	}
	t.Cleanup(func() { emitQuestionGenerationDiagnostic = previous })
	return &captured
}

func diagnosticCampusQuestion() (plan.QuestionPlan, qplan.Result) {
	question := syntheticQuestionPlan(plan.ProjectGrounded, "")
	question.Scope = ip.Scope{UserID: 7, ReportID: 62, SessionID: "session-campus-diagnostic"}
	question.ProjectID = 4
	question.ProjectVersionID = 5
	return question, syntheticStage43Result(question, qplan.StatusFound, 1)
}

type diagnosticChatFunc func(context.Context, []*schema.Message) (*schema.Message, error)

func (f diagnosticChatFunc) Generate(ctx context.Context, messages []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	return f(ctx, messages)
}

func TestQuestionGenerationDiagnosticsRewriteRecovery(t *testing.T) {
	_, result := diagnosticCampusQuestion()
	captured := captureQuestionGenerationDiagnostics(t)
	chat := &scriptedQuestionChat{responses: []string{
		projectModelOutput("first rejected question", "E9", "first invalid evidence reference"),
		projectModelOutput("rewritten valid question", "E1", "rewritten valid evidence reference"),
	}}
	store := newFakeBasisStore()
	service, err := New(chat, store, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	out, err := service.Run(context.Background(), Request{
		Evidence: result, QuestionIndex: 1, AllowRewrite: true,
	})
	if err != nil || out.Status != StatusGenerated || chat.calls != 2 || store.saves != 1 {
		t.Fatalf("rewrite recovery err=%v status=%s calls=%d saves=%d", err, out.Status, chat.calls, store.saves)
	}
	if len(out.Basis.EvidenceRefs) != 1 || out.Basis.EvidenceRefs[0].ModelRef != "E1" {
		t.Fatalf("rewritten basis did not preserve the accepted evidence mapping")
	}
	payloadStart := strings.Index(chat.users[1], "{")
	if payloadStart < 0 {
		t.Fatal("rewrite prompt did not contain a JSON payload")
	}
	var payload promptPayload
	if err := json.Unmarshal([]byte(chat.users[1][payloadStart:]), &payload); err != nil {
		t.Fatalf("rewrite prompt payload: %v", err)
	}
	if len(payload.ModelEvidenceContext.Evidence) != 1 ||
		payload.ModelEvidenceContext.Evidence[0].RefID != result.View.Context.Evidence[0].RefID {
		t.Fatalf("rewrite prompt evidence ref ids differ from validation input")
	}
	if len(*captured) != 1 {
		t.Fatalf("diagnostic lines=%d", len(*captured))
	}
	got := (*captured)[0]
	if got.ReportID != 62 || got.Stage != "basis_saved" || got.Attempt != "rewrite" ||
		got.FirstAttemptCode != "evidence_ref_unavailable" || !got.RewriteAttempted ||
		got.RewriteTriggerCode != "evidence_ref_unavailable" || got.RewriteAttemptCode != "ok" ||
		got.FinalErrorCode != "ok" || !got.WriteEntered || got.ChatCalls != 2 ||
		got.AvailableEvidenceRefs != 1 || got.OutputEvidenceRefs != 1 || got.ElapsedMS < 0 {
		t.Fatalf("unexpected recovery diagnostic: %+v", got)
	}
	if got.FirstAttemptDetail == nil || got.FirstAttemptDetail.Field != "assessment_points[1].evidence_refs" ||
		got.FirstAttemptDetail.PointIndex == nil || *got.FirstAttemptDetail.PointIndex != 1 {
		t.Fatalf("missing evidence field detail: %+v", got.FirstAttemptDetail)
	}
}

func TestQuestionGenerationDiagnosticsRewriteFailure(t *testing.T) {
	_, result := diagnosticCampusQuestion()
	captured := captureQuestionGenerationDiagnostics(t)
	chat := &scriptedQuestionChat{responses: []string{
		projectModelOutput("first invalid question", "E9", "first invalid evidence reference"),
		projectModelOutput("second invalid question", "E9", "second invalid evidence reference"),
	}}
	store := newFakeBasisStore()
	service, err := New(chat, store, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.Run(context.Background(), Request{Evidence: result, QuestionIndex: 1, AllowRewrite: true})
	if !errors.Is(err, ErrEvidenceReference) || chat.calls != 2 || store.saves != 0 {
		t.Fatalf("rewrite failure err=%v calls=%d saves=%d", err, chat.calls, store.saves)
	}
	if len(*captured) != 1 {
		t.Fatalf("diagnostic lines=%d", len(*captured))
	}
	got := (*captured)[0]
	if got.ReportID != 62 || got.Stage != "output_validation" || got.Attempt != "rewrite" ||
		got.FirstAttemptCode != "evidence_ref_unavailable" || !got.RewriteAttempted ||
		got.RewriteTriggerCode != "evidence_ref_unavailable" ||
		got.RewriteAttemptCode != "evidence_ref_unavailable" ||
		got.FinalErrorCode != "evidence_ref_unavailable" || got.WriteEntered || got.ChatCalls != 2 {
		t.Fatalf("unexpected rewrite failure diagnostic: %+v", got)
	}
}

func TestQuestionGenerationDiagnosticsWriteFailure(t *testing.T) {
	_, result := diagnosticCampusQuestion()
	captured := captureQuestionGenerationDiagnostics(t)
	chat := &scriptedQuestionChat{responses: []string{
		projectModelOutput("valid question", "E1", "valid evidence reference"),
	}}
	store := newFakeBasisStore()
	store.saveErr = errors.New("database unavailable")
	service, err := New(chat, store, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.Run(context.Background(), Request{Evidence: result, QuestionIndex: 1, AllowRewrite: true})
	if !errors.Is(err, ErrPersistence) || chat.calls != 1 || store.saves != 1 {
		t.Fatalf("write failure err=%v calls=%d saves=%d", err, chat.calls, store.saves)
	}
	if len(*captured) != 1 {
		t.Fatalf("diagnostic lines=%d", len(*captured))
	}
	got := (*captured)[0]
	if got.ReportID != 62 || got.Stage != "basis_write" || got.Attempt != "initial" ||
		got.FirstAttemptCode != "ok" || got.RewriteAttempted || got.FinalErrorCode != "basis_write_failed" ||
		!got.WriteEntered || got.ChatCalls != 1 {
		t.Fatalf("unexpected write failure diagnostic: %+v", got)
	}
}

func TestQuestionGenerationDiagnosticsJSONDecodeRewriteRecovery(t *testing.T) {
	_, result := diagnosticCampusQuestion()
	captured := captureQuestionGenerationDiagnostics(t)
	chat := &scriptedQuestionChat{responses: []string{
		`{"assessment_points":`,
		projectModelOutput("rewritten valid question", "E1", "valid evidence reference"),
	}}
	store := newFakeBasisStore()
	service, err := New(chat, store, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	out, err := service.Run(context.Background(), Request{Evidence: result, QuestionIndex: 1, AllowRewrite: true})
	if err != nil || out.Status != StatusGenerated || chat.calls != 2 || store.saves != 1 {
		t.Fatalf("json rewrite recovery err=%v status=%s calls=%d saves=%d", err, out.Status, chat.calls, store.saves)
	}
	if len(*captured) != 1 {
		t.Fatalf("diagnostic lines=%d", len(*captured))
	}
	got := (*captured)[0]
	if got.FirstAttemptCode != "json_decode_failed" || got.RewriteTriggerCode != "json_decode_failed" ||
		got.RewriteAttemptCode != "ok" || got.FinalErrorCode != "ok" || !got.WriteEntered {
		t.Fatalf("unexpected JSON rewrite diagnostic: %+v", got)
	}
}

func TestQuestionGenerationDiagnosticsAssistantTextUnavailable(t *testing.T) {
	_, result := diagnosticCampusQuestion()
	captured := captureQuestionGenerationDiagnostics(t)
	calls := 0
	chat := diagnosticChatFunc(func(context.Context, []*schema.Message) (*schema.Message, error) {
		calls++
		return &schema.Message{Role: schema.Assistant, Content: "not final text", ToolCalls: []schema.ToolCall{{}}}, nil
	})
	store := newFakeBasisStore()
	service, err := New(chat, store, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.Run(context.Background(), Request{Evidence: result, QuestionIndex: 1, AllowRewrite: true})
	if !errors.Is(err, ErrModelOutput) || calls != 1 || store.saves != 0 {
		t.Fatalf("assistant text failure err=%v calls=%d saves=%d", err, calls, store.saves)
	}
	if len(*captured) != 1 {
		t.Fatalf("diagnostic lines=%d", len(*captured))
	}
	got := (*captured)[0]
	if got.Stage != "assistant_message" || got.FirstAttemptCode != "assistant_text_unavailable" ||
		got.RewriteAttempted || got.FinalErrorCode != "assistant_text_unavailable" || got.WriteEntered {
		t.Fatalf("unexpected assistant text diagnostic: %+v", got)
	}
}

func TestQuestionGenerationDiagnosticCodes(t *testing.T) {
	for _, test := range []struct {
		err  error
		code string
	}{
		{ErrRequiredPoint, "required_point_missing"},
		{ErrEvidenceReference, "evidence_reference_invalid"},
		{ErrDuplicateQuestion, "duplicate_question"},
		{ErrModelOutput, "model_output_invalid"},
		{ErrInputBudget, "input_budget_exceeded"},
		{ErrEvidenceUnavailable, "evidence_unavailable"},
		{ErrInvalid, "request_invalid"},
		{context.DeadlineExceeded, "context_deadline_exceeded"},
	} {
		if got := generationDiagnosticCode(test.err); got != test.code {
			t.Fatalf("error=%v got=%s want=%s", test.err, got, test.code)
		}
	}
	if got := basisDiagnosticCode(context.DeadlineExceeded, "write"); got != "basis_write_timeout" {
		t.Fatalf("write timeout code=%s", got)
	}
	if got := basisDiagnosticCode(ErrQuestionBasisConflict, "readback"); got != "basis_readback_conflict" {
		t.Fatalf("readback conflict code=%s", got)
	}
}
