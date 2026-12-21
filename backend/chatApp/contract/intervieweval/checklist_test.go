package intervieweval

import "testing"

func TestChecklistValidationKeepsCoverageAndQuotesSeparate(t *testing.T) {
	answer := "缓存方案只适用于读多写少。"
	valid := ChecklistAssessment{Items: []ChecklistItem{
		{PointID: "p1", CoverageStatus: ChecklistCovered, AnswerQuote: "读多写少", Reason: "说明了适用条件"},
		{PointID: "p2", CoverageStatus: ChecklistMissing, AnswerQuote: "", Reason: "没有讨论失败处理"},
		{PointID: "p3", CoverageStatus: ChecklistNotEvaluated, AnswerQuote: "", Reason: "模型未返回该项"},
	}}
	if err := valid.Validate(answer, []string{"p1", "p2", "p3"}); err != nil {
		t.Fatal(err)
	}
	valid.Items[0].AnswerQuote = "历史回答"
	if err := valid.Validate(answer, []string{"p1", "p2", "p3"}); err == nil {
		t.Fatal("non-answer quote accepted")
	}
	valid.Items[0].AnswerQuote = "读多写少"
	valid.Items[1].PointID = "unknown"
	if err := valid.Validate(answer, []string{"p1", "p2", "p3"}); err == nil {
		t.Fatal("unknown point accepted")
	}
	valid.Items[1].PointID = "p2"
	valid.Items[2].AnswerQuote = "读多写少"
	if err := valid.Validate(answer, []string{"p1", "p2", "p3"}); err == nil {
		t.Fatal("not_evaluated quote accepted")
	}
}
