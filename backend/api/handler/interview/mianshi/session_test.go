package mianshi

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"
)

func TestConcurrentSubmitAndCancel(t *testing.T) {
	sm := &SessionManager{sessions: make(map[string]*InterviewSession)}
	var wg sync.WaitGroup
	for j := 0; j < 2; j++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				s := sm.CreateSession(1, 1, 0, false, "", "", "", "")
				ctx, cancel := context.WithCancel(context.Background())
				s.SetCancel(cancel)
				s.OpenAnswerWindow(1)
				if err := sm.SubmitAnswer(s.SessionID, 2, "wrong"); err != ErrQuestionMismatch {
					t.Error(err)
				}
				if err := sm.SubmitAnswer(s.SessionID, 1, "accepted"); err != nil {
					t.Error(err)
				}
				if err := sm.SubmitAnswer(s.SessionID, 1, "duplicate"); err == nil {
					t.Error("duplicate accepted")
				}
				s.BeginEnd()
				a, ok := WaitForAnswerWithHeartbeat(ctx, sm, s.SessionID, time.Second, time.Hour, io.Discard)
				if !ok || a != "accepted" {
					t.Error("cancel lost accepted answer")
				}
				if _, ok := s.StopAndDrain(); ok {
					t.Error("duplicate consumed")
				}
			}
		}()
	}
	wg.Wait()
	if len(sm.sessions) != 200 {
		t.Fatal("session ID collision")
	}
}

func TestSubmitRacesStop(t *testing.T) {
	for i := 0; i < 500; i++ {
		sm := &SessionManager{sessions: make(map[string]*InterviewSession)}
		s := sm.CreateSession(1, 1, 0, false, "", "", "", "")
		s.OpenAnswerWindow(1)
		start := make(chan struct{})
		result := make(chan error, 1)
		go func() { <-start; result <- sm.SubmitAnswer(s.SessionID, 1, "a") }()
		close(start)
		a, ok := s.StopAndDrain()
		err := <-result
		if err == nil && (!ok || a != "a") {
			t.Fatal("accepted after drain")
		}
	}
}

func TestBoundedPipeWriter(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	writer := &BoundedPipeWriter{Pipe: w, Timeout: 10 * time.Millisecond}
	done := make(chan error, 1)
	go func() { _, err := writer.Write([]byte("blocked")); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("missing write failure")
		}
	case <-time.After(time.Second):
		t.Fatal("blocked pipe leaked")
	}
}
