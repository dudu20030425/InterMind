package mq

import (
	"ai-eino-interview-agent/chatApp/agent_service/evaluation"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
)

type ReportJobs interface {
	Summary(context.Context, uint, uint64) error
	Answers(context.Context, uint, uint64) error
}
type defaultReportJobs struct{}

func (defaultReportJobs) Summary(ctx context.Context, u uint, r uint64) error {
	_, err := evaluation.GenerateRecordEvaluation(ctx, u, r)
	return err
}
func (defaultReportJobs) Answers(ctx context.Context, u uint, r uint64) error {
	_, err := evaluation.GenerateAnswerRecordEvaluation(ctx, u, r)
	return err
}
func NewConsumerHandlerWithReports(jobs ReportJobs) *ConsumerHandler {
	return &ConsumerHandler{reports: jobs}
}

func payloadID(v interface{}) (uint64, error) {
	var n uint64
	switch x := v.(type) {
	case uint64:
		n = x
	case uint:
		n = uint64(x)
	case int:
		if x > 0 {
			n = uint64(x)
		}
	case json.Number:
		parsed, err := strconv.ParseUint(string(x), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid report identity")
		}
		n = parsed
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || x <= 0 || x > 9007199254740991 || math.Trunc(x) != x {
			return 0, fmt.Errorf("unsafe legacy report identity")
		}
		n = uint64(x)
	default:
		return 0, fmt.Errorf("invalid report identity type")
	}
	if n == 0 {
		return 0, fmt.Errorf("invalid zero report identity")
	}
	return n, nil
}
func DecodeMessage(data []byte) (Message, error) {
	var m Message
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := d.Decode(&m); err != nil {
		return m, err
	}
	if d.Decode(new(interface{})) != io.EOF {
		return m, fmt.Errorf("trailing message data")
	}
	return m, nil
}
