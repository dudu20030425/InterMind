package mq

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

type reportJobsStub struct {
	summary, answers int
	report           uint64
	err              error
}

func (s *reportJobsStub) Summary(_ context.Context, _ uint, r uint64) error {
	s.summary++
	s.report = r
	return s.err
}
func (s *reportJobsStub) Answers(_ context.Context, _ uint, r uint64) error {
	s.answers++
	s.report = r
	return s.err
}
func TestReportJobsExactIdentities(t *testing.T) {
	m, e := DecodeMessage([]byte(`{"type":"evaluation_report","payload":{"user_id":7,"report_id":18446744073709551615}}`))
	if e != nil {
		t.Fatal(e)
	}
	s := &reportJobsStub{}
	h := NewConsumerHandlerWithReports(s)
	if e = h.HandleMessage(context.Background(), &m); e != nil || s.report != ^uint64(0) {
		t.Fatal(s, e)
	}
	for _, v := range []interface{}{float64(9007199254740992), float64(1.5), float64(-1), json.Number("18446744073709551616"), json.Number("0"), nil, "7"} {
		if _, e := payloadID(v); e == nil {
			t.Fatal("unsafe identity accepted", v)
		}
	}
	for _, v := range []interface{}{uint(7), uint64(7), 7, float64(7), json.Number("7")} {
		if n, e := payloadID(v); e != nil || n != 7 {
			t.Fatal(n, e)
		}
	}
	s.err = errors.New("generation failed")
	m.Type = MessageTypeTopicEvaluation
	if e = h.HandleMessage(context.Background(), &m); e == nil || s.answers != 1 {
		t.Fatal("failed report job marked complete")
	}
	if e = h.HandleMessage(context.Background(), nil); e == nil {
		t.Fatal("nil message accepted")
	}
}

type reportQueueStub struct{ messages []*Message }

func (q *reportQueueStub) Publish(_ context.Context, m *Message) error {
	q.messages = append(q.messages, m)
	return nil
}
func (q *reportQueueStub) Subscribe(context.Context, MessageHandler) error { return nil }
func (q *reportQueueStub) Close() error                                    { return nil }
func TestReportPublishDoesNotRoundTripFloat(t *testing.T) {
	previous := globalMQ
	q := &reportQueueStub{}
	globalMQ = q
	defer func() { globalMQ = previous }()
	if e := PublishEvaluationReport(context.Background(), 7, ^uint64(0)); e != nil {
		t.Fatal(e)
	}
	if e := PublishTopicEvaluation(context.Background(), 7, ^uint64(0)); e != nil {
		t.Fatal(e)
	}
	for _, m := range q.messages {
		if m.Payload["report_id"] != ^uint64(0) {
			t.Fatal("publication lost identity precision")
		}
	}
}
