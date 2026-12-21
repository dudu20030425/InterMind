package evaluation

import (
	"testing"

	api "ai-eino-interview-agent/api/model/mianshi"
	"ai-eino-interview-agent/internal/model"
)

func TestLegacyEmptyFallbackRejected(t *testing.T) {
	for _, raw := range []string{"", "invalid", "{}", `{"comment":"ok","dimensions":[null]}`, `{"comment":" ","dimensions":[]}`} {
		if validLegacySummary(buildEvaluationResponse(raw)) {
			t.Fatalf("empty/invalid summary accepted: %q", raw)
		}
	}
	for _, raw := range []string{"", "invalid", "{}", `{"records":[{}]}`} {
		if validLegacyAnswers(buildAnswerReportResponse(raw, 1, 2)) {
			t.Fatalf("empty/invalid answer report accepted: %q", raw)
		}
	}
	if !validLegacySummary(buildEvaluationResponse(`{"comment":"ok","dimensions":[{"dimension_name":"技术","evaluation":"legacy","score":80}]}`)) {
		t.Fatal("valid legacy summary rejected")
	}
	if !validLegacyAnswers(buildAnswerReportResponse(`{"records":[{"order":1,"content":"原问题","comment":{"score":80}}]}`, 1, 2)) {
		t.Fatal("valid legacy answer report rejected")
	}
	if validLegacySummary(&api.GetMianshiEvaluationResponse{Comment: "ok", Dimensions: []*api.MianshiEvaluationDimension{nil}}) || validLegacyAnswers(&model.AnswerReport{Records: []*model.AnswerRecordItem{nil}}) {
		t.Fatal("nil element accepted")
	}
}
