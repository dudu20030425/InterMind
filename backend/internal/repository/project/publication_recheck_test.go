package project_test

import (
	"errors"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	interviewplanDomain "ai-eino-interview-agent/internal/domain/interviewplan"
	questiongeneration "ai-eino-interview-agent/internal/service/questiongeneration"
	questionplan "ai-eino-interview-agent/internal/service/questionplan"
)

func TestCheckQuestionBasisPublicationUsesExactTerminalDialogue(t *testing.T) {
	fixture := stage43Ready(t)
	initialEvidence, err := fixture.service.Run(jobContext, questionplan.Request{
		Scope: fixture.session, PlanRevision: fixture.plan.Plan.Revision,
		Snapshot: fixture.snapshot, Selection: fixture.selection,
		Budget: strategy.Budget{RemainingQuestions: 5}, Initial: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	questionService, err := questiongeneration.New(
		&stage45QuestionModel{}, fixture.repo,
		questiongeneration.Config{
			MaxInputBytes: 64 * 1024, MaxHistory: 6, ModelProfile: "mock-publication-recheck",
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	generated, err := questionService.Run(jobContext, questiongeneration.Request{
		Evidence: initialEvidence, QuestionIndex: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	question := generated.Candidate.QuestionText
	if err := fixture.repo.Stage45SeedPublicationForTest(
		fixture.session, 1, question, "published-q1", "confirmed",
	); err != nil {
		t.Fatal(err)
	}
	bound, err := fixture.repo.BindQuestionBasisPublication(
		jobContext, fixture.session, 1, "published-q1",
	)
	if err != nil || bound.Publication == nil {
		t.Fatalf("publication binding failed: %v", err)
	}
	if err := fixture.repo.Stage55SeedDialogueForTest(
		fixture.session, 1, question, "已保存回答",
	); err != nil {
		t.Fatal(err)
	}
	dialogues, err := fixture.repo.Stage55DialoguesForTest(fixture.session)
	if err != nil || len(dialogues) != 1 {
		t.Fatalf("dialogue seed failed: %v", err)
	}
	if err := fixture.repo.Stage55DBForTest().
		Table("interview_question_publications").
		Where("user_id = ? AND report_id = ? AND session_id = ? AND question_index = ?",
			fixture.session.UserID, fixture.session.ReportID, fixture.session.SessionID, 1).
		Updates(map[string]any{
			"question_draft": nil,
			"dialogue_id":    dialogues[0].ID,
		}).Error; err != nil {
		t.Fatal(err)
	}
	if err := fixture.repo.CheckQuestionBasisPublication(
		jobContext, fixture.session, 1, *bound.Publication,
	); err != nil {
		t.Fatalf("terminal confirmed publication was rejected: %v", err)
	}
	if err := fixture.repo.Stage55DBForTest().
		Table("interview_dialogues").
		Where("id = ?", dialogues[0].ID).
		Update("question", question+"-tampered").Error; err != nil {
		t.Fatal(err)
	}
	if err := fixture.repo.CheckQuestionBasisPublication(
		jobContext, fixture.session, 1, *bound.Publication,
	); !errors.Is(err, interviewplanDomain.ErrNotPublished) {
		t.Fatalf("mismatched terminal dialogue accepted: %v", err)
	}
}
