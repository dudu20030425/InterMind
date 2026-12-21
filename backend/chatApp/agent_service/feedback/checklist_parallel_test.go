package feedback

import (
	"context"
	"errors"
	"testing"

	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

type checklistQualityStub struct {
	calls int
	fail  bool
}

func (s *checklistQualityStub) EvaluateQuality(context.Context, intervieweval.AssessmentInput) (intervieweval.QualityAssessment, error) {
	return intervieweval.QualityAssessment{}, errors.New("legacy quality path not expected")
}

func (s *checklistQualityStub) EvaluateQualityWithChecklist(_ context.Context, input intervieweval.AssessmentInput, basis intervieweval.ChecklistBasis) (intervieweval.Opt2QualityAssessment, error) {
	s.calls++
	if s.fail {
		return intervieweval.Opt2QualityAssessment{}, errors.New("quality failed")
	}
	quality := intervieweval.QualityAssessment{
		Completeness: intervieweval.QualityInsufficient, Depth: intervieweval.QualitySufficient,
		Reasoning: intervieweval.QualitySufficient, Engineering: intervieweval.QualityNotApplicable,
		Innovation: intervieweval.QualityNotApplicable, Strengths: []string{},
		Deficiencies: []string{"缺少失败处理"}, FollowUpTopics: []string{"失败处理"},
	}
	return intervieweval.Opt2QualityAssessment{
		Quality: quality,
		Checklist: []intervieweval.ChecklistItem{{
			PointID: basis.Points[0].PointID, CoverageStatus: intervieweval.ChecklistMissing,
			AnswerQuote: "", Reason: "当前回答未说明失败处理",
		}},
	}, nil
}

type factStub struct {
	calls int
	fail  bool
}

func (s *factStub) VerifyFacts(_ context.Context, input intervieweval.AssessmentInput) (intervieweval.FactAssessment, error) {
	s.calls++
	if s.fail {
		return intervieweval.FactAssessment{}, errors.New("fact failed")
	}
	return intervieweval.FactAssessment{Status: intervieweval.FactStatusNoCheckableClaims, Claims: []intervieweval.FactCheckResult{}}, nil
}

func TestAssessParallelWithChecklistPreservesQualityAndFactPaths(t *testing.T) {
	quality := &checklistQualityStub{}
	fact := &factStub{}
	service, err := NewWithEvaluators(quality, fact)
	if err != nil {
		t.Fatal(err)
	}
	input := parallelInput()
	basis := intervieweval.ChecklistBasis{
		UserID: 1, ReportID: 2, SessionID: "s", QuestionIndex: input.QuestionIndex,
		QuestionText: input.Question, QuestionHash: "hash", CoverageKey: "key",
		PublicationID: 1, PublicationEventID: "event",
		Points: []intervieweval.ChecklistPoint{{
			PointID: "p1", Description: "说明失败处理", Kind: "project_fact",
			Importance: "required", EvaluationCriteria: "说明条件", AcceptableAlternatives: []string{},
		}},
	}
	result, err := service.AssessParallelWithChecklist(context.Background(), input, basis)
	if err != nil || quality.calls != 1 || fact.calls != 1 || result.Checklist == nil ||
		!result.Quality.Success() || !result.Fact.Success() ||
		result.Quality.Value.Completeness != intervieweval.QualityInsufficient {
		t.Fatalf("result=%+v err=%v quality=%d fact=%d", result, err, quality.calls, fact.calls)
	}

	quality = &checklistQualityStub{fail: true}
	fact = &factStub{}
	service, _ = NewWithEvaluators(quality, fact)
	result, err = service.AssessParallelWithChecklist(context.Background(), input, basis)
	if err != nil || result.Checklist != nil || result.Quality.Status != Failed || !result.Fact.Success() {
		t.Fatalf("quality failure result=%+v err=%v", result, err)
	}

	quality = &checklistQualityStub{}
	fact = &factStub{fail: true}
	service, _ = NewWithEvaluators(quality, fact)
	result, err = service.AssessParallelWithChecklist(context.Background(), input, basis)
	if err != nil || result.Checklist == nil || !result.Quality.Success() || result.Fact.Status != Failed {
		t.Fatalf("fact failure lost checklist/quality: result=%+v err=%v", result, err)
	}
}
