package interviewpersistence

import (
	hv "ai-eino-interview-agent/chatApp/contract/interviewhybrid"
	"context"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

type Pipeline interface {
	Assess(context.Context, intervieweval.AssessmentInput, strategy.Budget) (feedback.ParallelAssessment, error)
	Generate(context.Context, strategy.Request, strategy.Decision, *interviewworkflow.HistoricalTarget) (interviewnext.Question, error)
}

// NewComposed opts into assessment -> association -> route -> target preflight
// -> generation. New and its post-workflow Observer baseline remain unchanged.
func NewComposed(repository repo.Repository, pipeline Pipeline, observer Observer) (*Service, error) {
	if absent(repository) || absent(pipeline) {
		return nil, ErrInvalid
	}
	if absent(observer) {
		observer = nil
	}
	return &Service{repository: repository, pipeline: pipeline, observer: observer}, nil
}

type composition struct {
	details          *hv.Payload
	detailsV2        *hv.PayloadV2
	result           interviewworkflow.Result
	observations     Observations
	associationError *p.ErrorDTO
	blocked          error
}

func (s *Service) compose(ctx context.Context, r Request, l repo.LoadedSession, input intervieweval.AssessmentInput, refs p.InputDTO, budget strategy.Budget) (out composition, fatal error) {
	out.observations = Observations{Corrections: []Observation{}, NewFactIndices: []int{}}
	assessmentInput, err := copyValue(input)
	if err != nil {
		return out, err
	}
	parallel, err := s.pipeline.Assess(ctx, assessmentInput, budget)
	out.result.Assessment, out.result.Err = parallel, err
	if err != nil {
		return out, nil
	}
	preview, err := assessmentPayload(input, refs, r.Identity.AttemptID, parallel, nil)
	if err != nil {
		return out, err
	}
	if err := ctx.Err(); err != nil {
		out.result.Err = err
		return out, nil
	}
	if s.observer != nil {
		view, err := copyValue(ObservationInput{Owner: r.Owner, Question: refs.Current, PublishedTarget: l.State.Questions[r.QuestionIndex].TargetErrorID, Assessment: preview})
		if err != nil {
			return out, err
		}
		out.observations, err = s.observer.Observe(ctx, view)
		if err != nil {
			out.associationError = p.CaptureError(err, p.StageWorkflow)
			out.observations = Observations{Corrections: []Observation{}, NewFactIndices: []int{}}
		}
	}
	request := strategy.Request{Input: input, Assessment: parallel, Budget: budget}
	out.result.Decision, err = strategy.Route(ctx, request)
	out.result.Err = err
	if err != nil {
		return out, nil
	}
	d := out.result.Decision
	preview.Decision = &p.DecisionDTO{BaseVersion: l.Snapshot.Version, Budget: budget, Decision: d}
	preview.SelectedFactIndex = d.FactIndex
	var draft *Draft
	if d.Status == strategy.Generate {
		draft = &Draft{QuestionIndex: input.QuestionIndex + 1, Strategy: d.Strategy, TopicID: l.State.CurrentTopic}
		if d.Strategy == strategy.NewTopic {
			draft.TopicID = r.NextTopicID
		}
	}
	// Reuse the exact event/FSM legality checks before calling the Interviewer.
	// This preview is neither a Generated result nor an allocated AssessmentDTO.
	command, _, blocked, err := eventsFor(r, l, preview, out.observations, out.associationError, draft)
	if err != nil {
		return out, err
	}
	if blocked != nil {
		out.blocked, out.result.Err = blocked, blocked
		return out, nil
	}
	if d.Status == strategy.Stop {
		return out, nil
	}
	var historical *interviewworkflow.HistoricalTarget
	if draft.AssociationEventID != nil {
		record := l.State.Errors[draft.TargetErrorID]
		historical = &interviewworkflow.HistoricalTarget{ErrorID: record.ID, FirstQuestion: record.FirstQuestion, OriginalFactIndex: record.FirstFactIndex, OriginalQuote: record.Original.Quote, OriginalClaim: record.Original.Claim, AssociationEventID: *draft.AssociationEventID, CurrentAttemptID: r.Identity.AttemptID}
		for _, source := range l.Snapshot.ErrorSources {
			if source.ErrorID == record.ID {
				historical.OriginalSourceRunID = source.Source.RunID
			}
		}
		for _, event := range command.Events {
			if event.ID == historical.AssociationEventID {
				historical.Observation = string(event.Kind)
			}
		}
		if historical.OriginalSourceRunID == 0 || historical.Observation == "" {
			return out, repo.ErrCorruptState
		}
	}
	// Generation receives separate data; its implementation cannot mutate the
	// evaluation retained for adapt/CommitEvaluation through pointer/slice aliases.
	generationInput, err := copyValue(input)
	if err != nil {
		return out, err
	}
	generationRoles, err := copyValue(preview)
	if err != nil {
		return out, err
	}
	request.Input = generationInput
	request.Assessment.Quality.Value = generationRoles.Quality.Value
	request.Assessment.Fact.Value = generationRoles.Fact.Value
	generationDecision, err := copyValue(d)
	if err != nil {
		return out, err
	}
	q, err := s.pipeline.Generate(ctx, request, generationDecision, historical)
	out.result.Err = err
	if err == nil {
		out.result.Question = &q
	}
	return out, nil
}
