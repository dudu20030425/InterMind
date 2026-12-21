package interview

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"

	"ai-eino-interview-agent/api/handler/interview/mianshi"
	interviewsapi "ai-eino-interview-agent/api/model/interviews"
	interviewservice "ai-eino-interview-agent/internal/service/interviews"
	"github.com/cloudwego/hertz/pkg/app"
)

func requestContext(t *testing.T, body map[string]interface{}) *app.RequestContext {
	t.Helper()
	c := app.NewContext(0)
	c.Set("user_id", uint(1))
	c.Request.SetMethod("POST")
	c.Request.Header.Set("Content-Type", "application/json")
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	c.Request.SetBody(data)
	c.Request.Header.SetContentLength(len(data))
	return c
}

func TestSubmitQuestionHTTPStatus(t *testing.T) {
	for _, tc := range []struct {
		index string
		open  bool
		want  int
	}{
		{"", true, 400}, {"abc", true, 400}, {"0", true, 400}, {"21", true, 400}, {"2147483648", true, 400},
		{"2", true, 409}, {"1", false, 409}, {"1", true, 200},
	} {
		sm := mianshi.GetGlobalSessionManager()
		s := sm.CreateSession(1, 1, 0, false, "", "", "", "")
		if tc.open {
			s.OpenAnswerWindow(1)
		}
		c := requestContext(t, map[string]interface{}{"session_id": s.SessionID, "answer": "answer", "metadata": map[string]string{"question_index": tc.index}})
		SubmitMianshiAnswer(context.Background(), c)
		if c.Response.StatusCode() != tc.want {
			t.Fatalf("index=%s got=%d body=%s", tc.index, c.Response.StatusCode(), c.Response.Body())
		}
		if tc.want == 200 {
			c2 := requestContext(t, map[string]interface{}{"session_id": s.SessionID, "answer": "duplicate", "metadata": map[string]string{"question_index": "1"}})
			SubmitMianshiAnswer(context.Background(), c2)
			if c2.Response.StatusCode() != 409 {
				t.Fatal("duplicate did not conflict")
			}
		}
		sm.DeleteSession(s.SessionID)
	}
}

type endRecordStub struct {
	interviewservice.InterviewManager
	err   error
	calls int
}

func (s *endRecordStub) UpdateInterviewRecord(context.Context, *interviewsapi.InterviewRecordDTO) error {
	s.calls++
	return s.err
}

func TestEndUsesActualResult(t *testing.T) {
	for _, fail := range []bool{false, true} {
		sm := mianshi.GetGlobalSessionManager()
		s := sm.CreateSession(1, 1, 0, false, "", "", "", "")
		svc := &endRecordStub{}
		if fail {
			svc.err = errors.New("database unavailable")
		}
		engine := mianshi.NewInterviewEngine(sm, svc, io.Discard)
		engine.Finish(s, nil)
		for i := 0; i < 2; i++ {
			c := requestContext(t, map[string]interface{}{"session_id": s.SessionID})
			EndMianshi(context.Background(), c)
			want := 200
			if fail {
				want = 500
			}
			if c.Response.StatusCode() != want {
				t.Fatalf("got=%d want=%d", c.Response.StatusCode(), want)
			}
		}
		if svc.calls != 1 {
			t.Fatal("end repeated persistence")
		}
		sm.DeleteSession(s.SessionID)
	}
}
