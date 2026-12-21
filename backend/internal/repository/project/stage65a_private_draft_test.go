package project_test

import (
	"context"
	"encoding/json"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/fact"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	"github.com/cloudwego/eino/schema"
)

func TestStage65APrivateClarificationDraftConverts(t *testing.T) {
	answer := "项目快照没有校验 ManifestHash。并发更新条件也未知。"
	hash, err := fv.AnswerHash(answer)
	if err != nil {
		t.Fatal(err)
	}
	input := ie.AssessmentInput{
		QuestionIndex: 1, Question: "项目快照如何校验 ManifestHash？",
		Answer: answer, Domain: "Python", Difficulty: "advanced",
	}
	model := &stage63CAtomicModel{mode: "private-clarify"}
	message, err := model.Generate(context.Background(), []*schema.Message{
		schema.SystemMessage("fixture"),
		schema.UserMessage(`{"answer":"` + answer + `","question_index":1}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	var draft fact.DraftAssessmentV2
	if err := json.Unmarshal([]byte(message.Content), &draft); err != nil {
		t.Fatal(err)
	}
	if _, err := fact.ConvertAtomicDraftV2(input, fv.InputRef{
		Owner:     fv.OwnerScope{UserID: 7, ReportID: 9, SessionID: "stage65a"},
		AttemptID: "attempt", QuestionIndex: 1, DialogueID: 1, AnswerHash: hash,
	}, draft); err != nil {
		t.Fatal(err)
	}
}
