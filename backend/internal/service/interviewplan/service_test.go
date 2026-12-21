package interviewplan

import (
	"context"
	"errors"
	"testing"

	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
	projecttopic "ai-eino-interview-agent/internal/service/projecttopic"
)

type countingPlanStore struct {
	get, create, update int
}

func (s *countingPlanStore) GetInterviewPlan(context.Context, ip.Scope) (plan.TopicPlan, error) {
	s.get++
	return plan.TopicPlan{}, errors.New("unexpected read")
}

func (s *countingPlanStore) CreateInterviewPlan(context.Context, plan.TopicPlan) (plan.TopicPlan, bool, error) {
	s.create++
	return plan.TopicPlan{}, false, errors.New("unexpected create")
}

func (s *countingPlanStore) UpdateInterviewPlan(context.Context, plan.TopicPlan, uint64) error {
	s.update++
	return errors.New("unexpected update")
}

func TestEnsureRejectsFailedTopicResultBeforeStorage(t *testing.T) {
	store := &countingPlanStore{}
	service, _ := New(store, DefaultServiceConfig())
	session := SessionConfig{Scope: ip.Scope{UserID: 7, ReportID: 11, SessionID: "session"}, ProjectID: 3, ProjectVersionID: 4, InterviewType: "专项面试", Difficulty: "advanced"}
	for name, topicResult := range map[string]projecttopic.RunResult{
		"failed":       {Status: topic.GenerationFailed},
		"cancelled":    {Status: topic.GenerationCancelled},
		"ready_no_set": {Status: topic.GenerationReady},
	} {
		t.Run(name, func(t *testing.T) {
			result, err := service.Ensure(context.Background(), topicResult, nil, session, plan.CompetencyTargets{})
			if err == nil || result.Status != BuildTopicUnavailable {
				t.Fatalf("result=%+v err=%v", result, err)
			}
		})
	}
	result, err := service.Ensure(context.Background(), projecttopic.RunResult{Status: topic.GenerationReady}, errors.New("topic unavailable"), session, plan.CompetencyTargets{})
	if err == nil || result.Status != BuildTopicUnavailable {
		t.Fatalf("topic error result=%+v err=%v", result, err)
	}
	if store.get != 0 || store.create != 0 || store.update != 0 {
		t.Fatalf("topic failure touched store: %+v", store)
	}
}
