package feedback

import (
	"context"
	"strings"
	"testing"

	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

func TestFeedbackRejectsInvalidConstructionAndInput(t *testing.T) {
	if _, err := NewService(context.Background(), nil, nil); err == nil {
		t.Fatal("nil models accepted")
	}
	if _, err := (&Service{}).Assess(context.Background(), intervieweval.AssessmentInput{}); err == nil || !strings.Contains(err.Error(), "uninitialized") {
		t.Fatalf("zero service: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (&Service{}).Assess(ctx, intervieweval.AssessmentInput{}); err != context.Canceled {
		t.Fatalf("canceled assessment: %v", err)
	}
}
