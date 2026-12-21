package interviewworkflow

import (
	"context"
	"strings"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"github.com/cloudwego/eino/schema"
)

func TestComposedHistoricalContextUsesActualPythonAgent(t *testing.T) {
	h := setup(t, [3]string{qJSON, fJSON, questionJSON}, [3]error{}, false)
	in, b := input(), budget()
	a, err := h.svc.Assess(context.Background(), in, b)
	if err != nil {
		t.Fatal(err)
	}
	r := strategy.Request{Input: in, Assessment: a, Budget: b}
	d, err := strategy.Route(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	focus := &HistoricalTarget{ErrorID: "stable-error", FirstQuestion: 1, OriginalSourceRunID: 77, OriginalFactIndex: 4, OriginalQuote: "原始引用", OriginalClaim: "原始主张", Observation: "still_incorrect", AssociationEventID: "explicit-association", CurrentAttemptID: "attempt:2"}
	q, err := h.svc.Generate(context.Background(), r, d, focus)
	if err != nil || q.QuestionText == "" {
		t.Fatal(q, err)
	}
	var messages []*schema.Message
	for i := 0; i < 3; i++ {
		c := recv(t, h.captures)
		if c.role == 2 {
			messages = c.messages
		}
	}
	if len(messages) != 2 || messages[0].Role != schema.System || !strings.Contains(messages[0].Content, "Python") {
		t.Fatal("original Python instruction absent")
	}
	text := messages[1].Content
	for _, token := range []string{`"historical_target"`, `"error_id":"stable-error"`, `"original_source_run_id":77`, `"association_event_id":"explicit-association"`, `"fact_index":1`, `"current_attempt_id":"attempt:2"`} {
		if !strings.Contains(text, token) {
			t.Fatal("missing actual model context", token)
		}
	}
	if strings.Contains(text, "SECRET_REFERENCE") || strings.Contains(text, `"correction"`) {
		t.Fatal("reference answer leaked")
	}
	t.Logf("actual ADK messages: system=Python; historical_error=stable-error origin_run=77 current_attempt=attempt:2 target_index=1 correction_absent=true")
}
