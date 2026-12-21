// Package interviewcycle connects a confirmed QuestionBasis to Checklist
// assessment, TopicPlan coverage and the existing Opt1 Router.
package interviewcycle

import (
	"context"
	"errors"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	interviewplansvc "ai-eino-interview-agent/internal/service/interviewplan"
)

var (
	ErrInvalid       = errors.New("invalid interview cycle input")
	ErrNotBound      = errors.New("question basis is not publication-bound")
	ErrChecklist     = errors.New("checklist assessment unavailable")
	ErrCoverageOrder = errors.New("question coverage was not marked asked")
)

type BasisStore interface {
	GetQuestionBasis(context.Context, ip.Scope, int32) (plan.QuestionBasis, error)
	BindQuestionBasisPublication(context.Context, ip.Scope, int32, string) (plan.QuestionBasis, error)
}

type PlanReader interface {
	GetInterviewPlan(context.Context, ip.Scope) (plan.TopicPlan, error)
}

type CoverageRecorder interface {
	RecordPublication(context.Context, ip.Scope, plan.PublicationEvent) (interviewplansvc.CoverageResult, error)
	RecordEvaluation(context.Context, ip.Scope, plan.EvaluationEvent) (interviewplansvc.CoverageResult, error)
}

type ChecklistAssessor interface {
	AssessParallelWithChecklist(context.Context, intervieweval.AssessmentInput, intervieweval.ChecklistBasis) (feedback.ParallelAssessment, error)
}

type Service struct {
	basis    BasisStore
	plans    PlanReader
	coverage CoverageRecorder
	assessor ChecklistAssessor
	now      func() time.Time
}

func New(basis BasisStore, plans PlanReader, coverage CoverageRecorder, assessor ChecklistAssessor, now func() time.Time) (*Service, error) {
	if basis == nil || plans == nil || coverage == nil || assessor == nil || now == nil {
		return nil, ErrInvalid
	}
	return &Service{basis: basis, plans: plans, coverage: coverage, assessor: assessor, now: now}, nil
}

type PublicationRequest struct {
	Scope         ip.Scope
	QuestionIndex int32
	EventID       string
}

type PublicationResult struct {
	Basis    plan.QuestionBasis
	Coverage plan.TopicPlan
	Changed  bool
}

// Publish records coverage only after the existing confirmed publication row
// and the current basis have been bound by the repository.
func (s *Service) Publish(ctx context.Context, request PublicationRequest) (PublicationResult, error) {
	var out PublicationResult
	if s == nil || ctx == nil || request.Scope.UserID == 0 || request.Scope.ReportID == 0 ||
		request.Scope.SessionID == "" || request.QuestionIndex < 1 || request.EventID == "" {
		return out, ErrInvalid
	}
	basis, err := s.basis.BindQuestionBasisPublication(ctx, request.Scope, request.QuestionIndex, request.EventID)
	if err != nil {
		return out, err
	}
	if basis.Publication == nil || basis.Publication.Validate(basis) != nil {
		return out, ErrNotBound
	}
	current, err := s.plans.GetInterviewPlan(ctx, request.Scope)
	if err != nil {
		return out, err
	}
	occurredAt := s.now().UTC()
	for _, publication := range current.Publications {
		if publication.QuestionID == request.EventID {
			occurredAt = publication.OccurredAt
			break
		}
	}
	coverage, err := s.coverage.RecordPublication(ctx, request.Scope, plan.PublicationEvent{
		SessionID: request.Scope.SessionID, QuestionID: request.EventID, QuestionIndex: request.QuestionIndex,
		EntryID: basis.QuestionPlan.EntryID, CoverageKeys: []string{basis.QuestionPlan.CoverageKey},
		Confirmed: true, OccurredAt: occurredAt,
	})
	if err != nil {
		return PublicationResult{Basis: basis}, err
	}
	out = PublicationResult{Basis: basis, Coverage: coverage.Plan, Changed: coverage.Changed}
	return out, nil
}

type EvaluationRequest struct {
	Scope        ip.Scope
	Input        intervieweval.AssessmentInput
	Budget       strategy.Budget
	EvaluationID string
}

type EvaluationResult struct {
	Assessment feedback.ParallelAssessment
	Coverage   plan.TopicPlan
	Changed    bool
	Decision   strategy.Decision
}

func (s *Service) Evaluate(ctx context.Context, request EvaluationRequest) (EvaluationResult, error) {
	var out EvaluationResult
	if s == nil || ctx == nil || request.Scope.UserID == 0 || request.Scope.ReportID == 0 ||
		request.Scope.SessionID == "" || request.Input.Validate() != nil || request.EvaluationID == "" {
		return out, ErrInvalid
	}
	basis, err := s.basis.GetQuestionBasis(ctx, request.Scope, request.Input.QuestionIndex)
	if err != nil {
		return out, err
	}
	if basis.Publication == nil || basis.Publication.Validate(basis) != nil {
		return out, ErrNotBound
	}
	current, err := s.plans.GetInterviewPlan(ctx, basis.Scope)
	if err != nil {
		return out, err
	}
	if !hasPublication(current, basis) {
		return out, ErrCoverageOrder
	}
	if request.Input.QuestionIndex != basis.QuestionIndex || request.Input.Question != basis.QuestionText {
		return out, ErrInvalid
	}
	assessment, err := s.assessor.AssessParallelWithChecklist(ctx, request.Input, basis.ChecklistBasis())
	out.Assessment = assessment
	if err != nil {
		return out, err
	}
	var observations []plan.CoverageObservation
	correctness := plan.CorrectnessNotAssessed
	if assessment.Quality.Success() {
		if assessment.Checklist == nil {
			return out, ErrChecklist
		}
		observations, err = plan.CoverageFromChecklist(basis, *assessment.Checklist, request.Input.Answer)
		if err != nil {
			return out, err
		}
		if len(observations) > 0 && assessment.Fact.Success() {
			correctness = plan.CorrectnessFromFact(*assessment.Fact.Value)
		}
	}
	decision, err := strategy.Route(ctx, strategy.Request{Input: request.Input, Assessment: assessment, Budget: request.Budget})
	if err != nil {
		return out, err
	}
	out.Decision = decision
	if len(observations) > 0 {
		occurredAt := s.now().UTC()
		if latest, readErr := s.plans.GetInterviewPlan(ctx, basis.Scope); readErr == nil {
			for _, evaluation := range latest.Evaluations {
				if evaluation.EvaluationID == request.EvaluationID {
					occurredAt = evaluation.OccurredAt
				}
			}
		}
		coverage, err := s.coverage.RecordEvaluation(ctx, basis.Scope, plan.EvaluationEvent{
			EvaluationID: request.EvaluationID, QuestionID: basis.Publication.EventID,
			Observations: observations, Correctness: correctness, Failed: false, OccurredAt: occurredAt,
		})
		if err != nil {
			return out, err
		}
		out.Changed = coverage.Changed
		out.Coverage = coverage.Plan
	}
	if out.Coverage.PlanHash == "" {
		out.Coverage = current
	}
	return out, nil
}

func hasPublication(value plan.TopicPlan, basis plan.QuestionBasis) bool {
	if basis.Publication == nil {
		return false
	}
	for _, publication := range value.Publications {
		if publication.QuestionID == basis.Publication.EventID &&
			publication.QuestionIndex == basis.QuestionIndex &&
			publication.EntryID == basis.QuestionPlan.EntryID {
			for _, key := range publication.CoverageKeys {
				if key == basis.QuestionPlan.CoverageKey {
					return true
				}
			}
		}
	}
	return false
}
