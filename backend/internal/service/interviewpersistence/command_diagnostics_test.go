package interviewpersistence

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

func TestPersistenceDiagnosticClassification(t *testing.T) {
	for _, tc := range []struct {
		name      string
		err       error
		wantStage string
		wantCode  string
	}{
		{"adapt_route", adaptFailure(errAdaptRoute, ErrInvalid), "adapt", "route_recheck_failed"},
		{"events", errors.Join(errEventsFor, ErrInvalid), "events_for", "events_rejected"},
		{"hybrid_encode", errors.Join(errHybridV2Encode, errors.New("hybrid v2 details")), "hybrid_encode", "hybrid_v2_encode_failed"},
		{"commit_transaction", &repo.StageError{Stage: "transaction", Code: "validation_rejected", Err: repo.ErrInvalid}, "transaction", "validation_rejected"},
		{"commit_precondition", &repo.StageError{Stage: "precondition", Code: "hybrid_detail_invalid", Err: repo.ErrInvalid}, "precondition", "hybrid_detail_invalid"},
		{"both_assessments", errors.Join(feedback.ErrAllAssessmentsFailed, errors.New("model output")), "assessment", "both_assessments_failed"},
		{"canceled", context.Canceled, "", "context_canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stage, code := persistenceErrorClassification(tc.err)
			if stage != tc.wantStage || code != tc.wantCode {
				t.Fatalf("stage=%q code=%q want stage=%q code=%q", stage, code, tc.wantStage, tc.wantCode)
			}
		})
	}
}

func TestPersistenceDiagnosticLogContainsNoRawError(t *testing.T) {
	var output bytes.Buffer
	oldWriter, oldFlags := log.Writer(), log.Flags()
	log.SetOutput(&output)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(oldWriter)
		log.SetFlags(oldFlags)
	}()

	sensitive := errors.New("SECRET_USER_PAYLOAD_DO_NOT_LOG")
	emitPersistenceDiagnostic(newPersistenceDiagnostic(
		65, 1, 2, "adapt", "NEW_TOPIC",
		adaptFailure(errAdaptRoute, sensitive),
		false, false, time.Now(),
	))
	line := strings.TrimSpace(output.String())
	if strings.Contains(line, "SECRET_USER_PAYLOAD_DO_NOT_LOG") {
		t.Fatal("diagnostic log leaked a raw error payload")
	}
	const prefix = "[InterviewPersistenceDiag] "
	if !strings.HasPrefix(line, prefix) {
		t.Fatalf("diagnostic prefix missing: %q", line)
	}
	var got persistenceDiagnostic
	if err := json.Unmarshal([]byte(strings.TrimPrefix(line, prefix)), &got); err != nil {
		t.Fatal(err)
	}
	if got.ReportID != 65 || got.CurrentQuestionIndex != 1 || got.NextQuestionIndex != 2 ||
		got.Stage != "adapt" || got.ErrorCode != "route_recheck_failed" || got.Strategy != "NEW_TOPIC" {
		t.Fatalf("diagnostic=%+v", got)
	}
}

func TestResumeDiagnosticRecordsCommitFailure(t *testing.T) {
	s, m, _, k := fixture(t, 2, 2, "incorrect", nil)
	op, err := s.Start(context.Background(), request(k, 1))
	op = must(t, op, err)

	m.failures["evaluate"] = []injectedFailure{{
		err: &repo.StageError{
			Stage: "transaction",
			Code:  "validation_rejected",
			Err:   repo.ErrInvalid,
		},
	}}

	var output bytes.Buffer
	oldWriter, oldFlags := log.Writer(), log.Flags()
	log.SetOutput(&output)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(oldWriter)
		log.SetFlags(oldFlags)
	}()

	_, err = s.Resume(context.Background(), k, op)
	if err == nil {
		t.Fatal("commit failure was not returned")
	}
	line := ""
	for _, candidate := range strings.Split(output.String(), "\n") {
		if strings.HasPrefix(candidate, "[InterviewPersistenceDiag] ") {
			line = candidate
		}
	}
	if line == "" {
		t.Fatal("resume diagnostic missing")
	}
	var got persistenceDiagnostic
	if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "[InterviewPersistenceDiag] ")), &got); err != nil {
		t.Fatal(err)
	}
	if got.ReportID != 11 || got.CurrentQuestionIndex != 1 || got.NextQuestionIndex != 2 ||
		got.Stage != "commit_evaluation" || got.CauseStage != "transaction" ||
		got.ErrorCode != "validation_rejected" || !got.CommitEntered || got.CommitSucceeded {
		t.Fatalf("resume diagnostic=%+v", got)
	}
}
