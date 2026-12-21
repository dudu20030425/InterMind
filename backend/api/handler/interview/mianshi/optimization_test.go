package mianshi

import (
	"ai-eino-interview-agent/internal/model"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

func TestOptimizationSwitchAndFixedOwner(t *testing.T) {
	for _, tc := range []struct {
		name, kind, domain string
		enabled            bool
	}{
		{"disabled", "专项面试", "Python", false},
		{"school_disabled", "综合面试", "校招简历面试", false},
		{"social_disabled", "综合面试", "社招简历面试", false},
		{"other_specialty", "专项面试", "Go", true},
		{"comprehensive", "综合面试", "Python", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sm := NewSessionManager()
			s := sm.CreateSession(1, 1, 0, false, "", tc.kind, tc.domain, "advanced")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s.SetCancel(cancel)
			e := NewInterviewEngineWithOptimization(sm, &recordStub{}, io.Discard, OptimizationOptions{Enabled: tc.enabled})
			// If the wrong mode is selected, nil dependencies must fail explicitly,
			// so a successful legacy answer is evidence that isolation is preserved.
			e.generate = func(context.Context, string) (string, error) { return "legacy", nil }
			e.save = func(context.Context, *model.InterviewDialogue) error { return nil }
			e.publish = func(context.Context, uint, uint64) error { return nil }
			e.writer = eventWriter{write: func(sse string) error {
				if strings.Contains(sse, "event: question\n") {
					if err := sm.SubmitAnswer(s.SessionID, 1, "answer"); err != nil {
						return err
					}
					s.BeginEnd()
				}
				return nil
			}}
			e.RunInterviewLoop(ctx, s)
			_, count, _, err := s.Snapshot()
			if err != nil || count != 1 || s.optimized {
				t.Fatal(count, err)
			}
			other := NewInterviewEngineWithOptimization(sm, &recordStub{}, io.Discard, OptimizationOptions{Enabled: true})
			other.RunInterviewLoop(ctx, s)
			if s.optimized {
				t.Fatal("mode switched on retry")
			}
		})
	}
}

func TestStorageRetryNeverResendsOrRebases(t *testing.T) {
	for _, cause := range []error{repo.ErrVersionConflict, repo.ErrInvalid, repo.ErrCommitUnknown, repo.ErrStorage} {
		calls := 0
		value, err := storageRetry(context.Background(), func() (int, error) { calls++; return 3, cause })
		want := 1
		if errors.Is(cause, repo.ErrStorage) || errors.Is(cause, repo.ErrCommitUnknown) {
			want = 2
		}
		if calls != want || value != 3 || !errors.Is(err, cause) {
			t.Fatal(calls, value, err)
		}
	}
}

func TestOnlyRequestCancellationDoesNotMaskRealErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"cancel", context.Canceled, true},
		{"closed_pipe", io.ErrClosedPipe, true},
		{"joined_cancel", errors.Join(context.Canceled, io.ErrClosedPipe), true},
		{"joined_storage", errors.Join(context.Canceled, repo.ErrStorage), false},
		{"ordinary", errors.New("failure"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := onlyRequestCancellation(tc.err); got != tc.want {
				t.Fatalf("onlyRequestCancellation(%v)=%t want %t", tc.err, got, tc.want)
			}
		})
	}
}

func TestInitialStrictQuestionAndEvidenceGate(t *testing.T) {
	var missing testNilTransport
	if availableTransport(missing) {
		t.Fatal("typed nil transport accepted")
	}
	for _, text := range []string{`{"question_text":""}`, `{"question_text":"x","extra":1}`, "```json\n{}\n```", `{"question_text":"x"} trailing`} {
		if _, err := decodeInitialQuestion(text); err == nil {
			t.Fatal("invalid initial question accepted")
		}
	}
	if text, err := decodeInitialQuestion(`{"question_text":"valid"}`); err != nil || text != "valid" {
		t.Fatal(text, err)
	}
	if _, err := ConfiguredOptimization(context.Background(), 1, nil, nil, nil); !errors.Is(err, ErrWriteEvidenceUnavailable) {
		t.Fatal("configured construction queried model without transport", err)
	}
}

type testNilTransport func(context.Context, map[string]interface{}) (DeliveryEvidence, error)

func (t testNilTransport) SendQuestion(c context.Context, m map[string]interface{}) (DeliveryEvidence, error) {
	return t(c, m)
}

func TestSupportedOptimizationEntry(t *testing.T) {
	for _, tc := range []struct{ kind, domain string }{
		{"专项面试", "Python"}, {"综合面试", "校招简历面试"}, {"综合面试", "社招简历面试"},
	} {
		t.Run(tc.domain, func(t *testing.T) {
			sm := NewSessionManager()
			s := sm.CreateSession(1, 1, 0, false, "", tc.kind, tc.domain, "advanced")
			e := NewInterviewEngineWithOptimization(sm, &recordStub{}, io.Discard, OptimizationOptions{Enabled: true})
			e.RunInterviewLoop(context.Background(), s)
			_, _, _, err := s.Snapshot()
			if !s.optimized || !errors.Is(err, ErrWriteEvidenceUnavailable) {
				t.Fatal("entry/evidence gate", s.optimized, err)
			}
		})
	}
}
