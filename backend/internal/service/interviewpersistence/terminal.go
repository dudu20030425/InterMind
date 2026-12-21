package interviewpersistence

import (
	"context"
	"fmt"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

// startTerminalFailure freezes a terminal error-only assessment for an answer
// whose original request context ended. It never invokes models or produces a
// question, but it does pin a real failed run so Finalize can close the session
// without fabricating a successful score or an unanswered question.
func (s *Service) startTerminalFailure(
	ctx context.Context,
	r Request,
	l repo.LoadedSession,
	input intervieweval.AssessmentInput,
	refs p.InputDTO,
	budget strategy.Budget,
) (*Operation, error) {
	cause := r.TerminalFailure
	if cause == nil {
		return nil, ErrInvalid
	}
	parallel := feedback.ParallelAssessment{
		QuestionIndex: input.QuestionIndex,
		Quality: feedback.RoleResult[intervieweval.QualityAssessment]{
			Status: feedback.NotStarted,
			Err:    cause,
		},
		Fact: feedback.RoleResult[intervieweval.FactAssessment]{
			Status: feedback.NotStarted,
			Err:    cause,
		},
		Err: cause,
	}
	returned := interviewworkflow.Result{Assessment: parallel, Err: cause}
	assessment, draft, err := adapt(
		ctx,
		input,
		refs,
		r.Identity.AttemptID,
		l.Snapshot.Version,
		budget,
		returned,
		cause,
	)
	if err != nil {
		return nil, err
	}
	if draft != nil {
		return nil, ErrInvalid
	}
	command, linkages, blocked, err := eventsFor(
		r,
		l,
		assessment,
		Observations{Corrections: []Observation{}, NewFactIndices: []int{}},
		nil,
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("build terminal failure events: %w", err)
	}
	op := &Operation{
		service:   s,
		owner:     r.Owner,
		meta:      repo.CommandMeta{ID: r.Identity.EvaluationCommandID, ExpectedVersion: l.Snapshot.Version},
		command:   command,
		prepareID: r.Identity.PrepareCommandID,
		blocked:   blocked,
	}
	op.result = Result{
		Assessment:     command.Assessment,
		Decision:       command.Assessment.Decision,
		Linkages:       linkages,
		ExecutionError: command.Assessment.WorkflowError,
	}
	return op, nil
}
