package mianshi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/http1/resp"
	"github.com/google/uuid"
)

// HertzQuestionStream owns the native response writer for one HTTP/1 request.
// The caller must finish and join its SSE producers before returning the handler.
// Written means the server network writer accepted the flushed frame, not that
// Next forwarded it or that a browser received it.
type HertzQuestionStream struct {
	ctx  context.Context
	gate chan struct{}
	put  func([]byte, time.Duration) error
}

var _ QuestionTransport = (*HertzQuestionStream)(nil)
var _ io.Writer = (*HertzQuestionStream)(nil)

func NewHertzQuestionStream(ctx context.Context, c *app.RequestContext) (*HertzQuestionStream, error) {
	s, attach, err := PrepareHertzQuestionStream(ctx, c)
	if err != nil {
		return nil, err
	}
	attach()
	return s, nil
}

// PrepareHertzQuestionStream leaves the HTTP response untouched until attach.
func PrepareHertzQuestionStream(ctx context.Context, c *app.RequestContext) (*HertzQuestionStream, func(), error) {
	if ctx == nil || c == nil || c.GetConn() == nil || c.Response.GetHijackWriter() != nil || c.Response.IsBodyStream() {
		return nil, nil, ErrWriteEvidenceUnavailable
	}
	conn := c.GetConn()
	w := resp.NewChunkedBodyWriter(&c.Response, conn)
	attach := func() {
		c.SetStatusCode(http.StatusOK)
		c.Header("Content-Type", "text/event-stream; charset=utf-8")
		c.Header("Cache-Control", "no-cache, no-transform")
		c.Header("X-Accel-Buffering", "no")
		c.Response.HijackWriter(w)
	}
	return &HertzQuestionStream{ctx: ctx, gate: make(chan struct{}, 1), put: func(frame []byte, timeout time.Duration) error {
		if err := conn.SetWriteTimeout(timeout); err != nil {
			return err
		}
		n, err := w.Write(frame)
		if err != nil {
			return err
		}
		if n != len(frame) {
			return io.ErrShortWrite
		}
		return w.Flush()
	}}, attach, nil
}

func (s *HertzQuestionStream) write(ctx context.Context, frame []byte) error {
	select {
	case s.gate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
	defer func() { <-s.gate }()
	timeout := 5 * time.Second
	for _, c := range []context.Context{ctx, s.ctx} {
		if err := c.Err(); err != nil {
			return err
		}
		if deadline, ok := c.Deadline(); ok && time.Until(deadline) < timeout {
			timeout = time.Until(deadline)
		}
	}
	if timeout <= 0 {
		return context.DeadlineExceeded
	}
	if err := s.put(frame, timeout); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.ctx.Err()
}

// Write shares the same serialized output path with regular SSE events and
// keepalive frames. Existing SendSSEEvent writes a complete frame in one call.
func (s *HertzQuestionStream) Write(frame []byte) (int, error) {
	if err := s.write(s.ctx, frame); err != nil {
		return 0, err
	}
	return len(frame), nil
}

func (s *HertzQuestionStream) SendQuestion(ctx context.Context, event map[string]interface{}) (DeliveryEvidence, error) {
	if t, _ := event["type"].(string); t != "question" {
		return DeliveryEvidence{Status: repo.SendFailed}, ErrWriteEvidenceUnavailable
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return DeliveryEvidence{Status: repo.SendFailed}, err
	}
	id := uuid.NewString()
	frame := []byte(fmt.Sprintf("id: %s\nevent: question\ndata: %s\n\n", id, payload))
	if err := s.write(ctx, frame); err != nil {
		// An error or cancellation may have raced with a partial write.
		return DeliveryEvidence{Status: repo.Uncertain}, err
	}
	return DeliveryEvidence{Status: repo.Written, Reference: id}, nil
}
