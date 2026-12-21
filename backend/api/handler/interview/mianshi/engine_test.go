package mianshi

import (
	interviewsapi "ai-eino-interview-agent/api/model/interviews"
	"ai-eino-interview-agent/internal/model"
	interviewservice "ai-eino-interview-agent/internal/service/interviews"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

type recordStub struct {
	interviewservice.InterviewManager
	calls  int
	status string
	err    error
}

func (r *recordStub) UpdateInterviewRecord(_ context.Context, dto *interviewsapi.InterviewRecordDTO) error {
	r.calls++
	r.status = dto.Status
	return r.err
}

type eventWriter struct{ write func(string) error }

func (w eventWriter) Write(p []byte) (int, error) {
	if err := w.write(string(p)); err != nil {
		return 0, err
	}
	return len(p), nil
}

func TestInterviewLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name                                                   string
		endAt                                                  int
		genFail, saveFail, updateFail, publishFail, streamFail bool
		wantCount                                              int32
		wantErr                                                bool
	}{
		{name: "normal", wantCount: 20},
		{name: "manual_after_three", endAt: 3, wantCount: 3},
		{name: "end_immediately_after_last_submit", endAt: 20, wantCount: 20},
		{name: "agent_error", genFail: true, wantErr: true},
		{name: "save_error", saveFail: true, wantErr: true},
		{name: "record_update_error", endAt: 3, updateFail: true, wantCount: 3, wantErr: true},
		{name: "report_error", endAt: 3, publishFail: true, wantCount: 3, wantErr: true},
		{name: "stream_failure_after_accepted_answer", streamFail: true, wantCount: 1, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sm := &SessionManager{sessions: make(map[string]*InterviewSession)}
			s := sm.CreateSession(1, 1, 0, false, "", "", "", "")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s.SetCancel(cancel)
			record := &recordStub{}
			if tc.updateFail {
				record.err = errors.New("record unavailable")
			}
			e := NewInterviewEngine(sm, record, io.Discard)
			e.generate = func(context.Context, string) (string, error) {
				if tc.genFail {
					return "", errors.New("agent failure")
				}
				return "question", nil
			}
			var saved []*model.InterviewDialogue
			e.save = func(ctx context.Context, d *model.InterviewDialogue) error {
				if ctx.Err() != nil {
					t.Error("persistence inherited cancellation")
				}
				if tc.saveFail {
					return errors.New("database unavailable")
				}
				saved = append(saved, d)
				return nil
			}
			published := 0
			e.publish = func(context.Context, uint, uint64) error {
				published++
				if tc.publishFail {
					return errors.New("queue unavailable")
				}
				return nil
			}
			index := int32(0)
			e.writer = eventWriter{write: func(event string) error {
				if strings.Contains(event, "event: question\n") {
					index++
					if err := sm.SubmitAnswer(s.SessionID, index, fmt.Sprint(index)); err != nil {
						t.Fatal(err)
					}
					if index == int32(tc.endAt) {
						s.BeginEnd()
						s.BeginEnd()
					}
					if tc.streamFail {
						return io.ErrClosedPipe
					}
				}
				return nil
			}}
			e.RunInterviewLoop(ctx, s)
			select {
			case <-s.LoopDone:
			default:
				t.Fatal("missing completion")
			}
			_, count, _, err := s.Snapshot()
			if count != tc.wantCount || (err != nil) != tc.wantErr {
				t.Fatalf("count=%d err=%v", count, err)
			}
			if len(saved) != int(tc.wantCount) {
				t.Fatalf("saved %d", len(saved))
			}
			for i, d := range saved {
				if *d.QuestionIndex != int32(i+1) || d.Answer != fmt.Sprint(i+1) {
					t.Fatal("misattributed answer")
				}
			}
			e.Finish(s, nil)
			wantUpdates := 1
			if tc.publishFail {
				wantUpdates = 2
			}
			if record.calls != wantUpdates || published > 1 {
				t.Fatal("duplicate finalization")
			}
			if !tc.wantErr && count > 0 && published != 1 {
				t.Fatal("report not dispatched")
			}
			if (tc.genFail || tc.saveFail || tc.updateFail || tc.streamFail) && published != 0 {
				t.Fatal("report dispatched after failure")
			}
		})
	}
}

func TestEndWaitsForPersistence(t *testing.T) {
	sm := &SessionManager{sessions: make(map[string]*InterviewSession)}
	s := sm.CreateSession(1, 2, 0, false, "", "", "", "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.SetCancel(cancel)
	entered, release := make(chan struct{}), make(chan struct{})
	e := NewInterviewEngine(sm, &recordStub{}, io.Discard)
	e.generate = func(context.Context, string) (string, error) { return "q", nil }
	e.save = func(ctx context.Context, _ *model.InterviewDialogue) error {
		close(entered)
		<-release
		return ctx.Err()
	}
	e.publish = func(context.Context, uint, uint64) error { return nil }
	e.writer = eventWriter{write: func(event string) error {
		if strings.Contains(event, "event: question\n") {
			return sm.SubmitAnswer(s.SessionID, 1, "a")
		}
		return nil
	}}
	done := make(chan struct{})
	go func() { defer close(done); e.RunInterviewLoop(ctx, s) }()
	<-entered
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); s.BeginEnd(); s.Snapshot() }()
	}
	wg.Wait()
	select {
	case <-s.LoopDone:
		t.Fatal("ended before persistence")
	default:
	}
	close(release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("loop blocked")
	}
	_, count, _, err := s.Snapshot()
	if count != 1 || err != nil {
		t.Fatalf("%d %v", count, err)
	}
}

func TestAnswerTimeoutAndEmptyEnd(t *testing.T) {
	for _, manual := range []bool{false, true} {
		sm := &SessionManager{sessions: make(map[string]*InterviewSession)}
		s := sm.CreateSession(1, 2, 0, false, "", "", "", "")
		ctx, cancel := context.WithCancel(context.Background())
		s.SetCancel(cancel)
		e := NewInterviewEngine(sm, &recordStub{}, io.Discard)
		e.generate = func(context.Context, string) (string, error) { return "q", nil }
		e.answerTimeout = time.Millisecond
		e.publish = func(context.Context, uint, uint64) error { t.Fatal("empty report"); return nil }
		if manual {
			s.BeginEnd()
		}
		e.RunInterviewLoop(ctx, s)
		cancel()
		status, _, _, err := s.Snapshot()
		if manual && (status != "cancelled" || err != nil) {
			t.Fatal(status, err)
		}
		if !manual && (status != "failed" || err == nil) {
			t.Fatal(status, err)
		}
	}
}

func TestTwoEnginesConcurrent(t *testing.T) {
	sm := &SessionManager{sessions: make(map[string]*InterviewSession)}
	var wg sync.WaitGroup
	for user := uint(1); user <= 2; user++ {
		wg.Add(1)
		go func(user uint) {
			defer wg.Done()
			s := sm.CreateSession(user, uint64(user), 0, false, "", "", "", "")
			e := NewInterviewEngine(sm, &recordStub{}, io.Discard)
			e.generate = func(context.Context, string) (string, error) { return "q", nil }
			saved := 0
			e.save = func(_ context.Context, d *model.InterviewDialogue) error {
				saved++
				if d.UserID != user || d.ReportID != uint64(user) || *d.QuestionIndex != int32(saved) {
					t.Error("session mixed answers")
				}
				return nil
			}
			e.publish = func(context.Context, uint, uint64) error { return nil }
			index := int32(0)
			e.writer = eventWriter{write: func(event string) error {
				if strings.Contains(event, "event: question\n") {
					index++
					return sm.SubmitAnswer(s.SessionID, index, fmt.Sprint(user))
				}
				return nil
			}}
			e.RunInterviewLoop(context.Background(), s)
			_, count, _, err := s.Snapshot()
			if err != nil || count != 20 || saved != 20 {
				t.Errorf("count=%d saved=%d error=%v", count, saved, err)
			}
		}(user)
	}
	wg.Wait()
}
