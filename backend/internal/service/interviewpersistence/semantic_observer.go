package interviewpersistence

import (
	"ai-eino-interview-agent/chatApp/agent_service/fact"
	a "ai-eino-interview-agent/chatApp/agent_service/fact/association"
	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	st "ai-eino-interview-agent/chatApp/contract/interviewstate"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	"context"
	"reflect"
	"time"
)

// Explicit offline/opt-in adapter. It does not replace the default Observer or
// commit commands. The orchestrator pins Version before verification/model work.
type SemanticObserver struct {
	Resolver  SourceResolver
	Matcher   a.Matcher
	Version   uint64
	Remaining time.Duration
}
type SemanticResult struct {
	Plan             a.Plan
	Observations     Observations
	AssociationError *p.ErrorDTO
}

func (o SemanticObserver) Build(ctx context.Context, in ObservationInput, e fact.VerificationEnvelope) (SemanticResult, error) {
	l, h, err := o.Resolver.Load(ctx, in.Owner, o.Version)
	if err != nil {
		return SemanticResult{}, err
	}
	return o.build(ctx, in, e, l, h)
}
func (o SemanticObserver) build(ctx context.Context, in ObservationInput, e fact.VerificationEnvelope, l repo.LoadedSession, h a.HistorySnapshot) (SemanticResult, error) {
	out := SemanticResult{Observations: Observations{Corrections: []Observation{}, NewFactIndices: []int{}}}
	ref := e.InputRef
	if in.PublishedTarget != h.PublishedTarget || ref.Owner.UserID != in.Owner.UserID || ref.Owner.ReportID != in.Owner.ReportID || ref.Owner.SessionID != in.Owner.SessionID || ref.QuestionIndex != in.Question.QuestionIndex || ref.DialogueID != in.Question.DialogueID || ref.AttemptID != in.Assessment.AttemptID {
		return out, ErrInvalid
	}
	raw, err := p.ResolveInput(in.Owner, in.Assessment.Input, l.Sources)
	if err != nil || in.Question != in.Assessment.Input.Current {
		return out, ErrInvalid
	}
	projected, projectionErr := fact.ProjectLegacy(e, raw.Answer)
	if in.Assessment.Fact.Status == feedback.Succeeded && (projectionErr != nil || !reflect.DeepEqual(projected, in.Assessment.Fact.Value)) {
		return out, ErrInvalid
	}
	if in.Assessment.Fact.Status != feedback.Succeeded && in.Assessment.Fact.Value != nil {
		return out, ErrInvalid
	}
	plan, err := o.Matcher.Match(ctx, a.Current{Envelope: e, Answer: raw.Answer, TopicID: h.TopicID}, h, o.Remaining)
	if err != nil {
		return out, err
	}
	out.Plan = plan
	allowed := []int{}
	repeated := []int{}
	deferred := []int{}
	if projectionErr == nil && in.Assessment.Fact.Status == feedback.Succeeded {
		allowed = plan.DiscoverFactIndices
		repeated = plan.RepeatedFactIndices
		deferred = plan.DeferredFactIndices
	}
	out.Observations.NewFactIndices = allowed
	out.Observations.Discovery = &DiscoverySelection{Allowed: allowed, Repeated: repeated, Deferred: deferred}
	if in.PublishedTarget == "" {
		return out, nil
	}
	request := Request{Owner: in.Owner, Identity: Identity{OperationID: in.Assessment.AttemptID}}
	ob := Observation{EventID: eventID(request, "semantic-observation", 0), TargetErrorID: in.PublishedTarget, Question: in.Question, Reason: "no_verified_association", Kind: st.Unconfirmed}
	if in.Assessment.Fact.Status != feedback.Succeeded {
		ob.Kind, ob.Reason = st.VerificationFailed, "verification_failed"
		out.Observations.Corrections = append(out.Observations.Corrections, ob)
		return out, nil
	}
	for _, pr := range plan.Proposals {
		if pr.Status == "failed" {
			out.AssociationError = p.CaptureError(ErrAssociationUnavailable, p.StageWorkflow)
		}
		if pr.ErrorID != in.PublishedTarget {
			continue
		}
		index := pr.FactIndex
		c := e.Claims[index]
		switch pr.Relation {
		case a.Same, a.Paraphrase:
			ob.Kind = st.StillIncorrect
		case a.Corrected:
			ob.Kind = st.Corrected
		case a.Partly:
			ob.Kind = st.PartlyCorrected
		default:
			continue
		}
		if pr.Status != "confirmed" || c.FinalizationStatus != fv.Finalized {
			continue
		}
		ob.FactIndex = &index
		ob.Reason = pr.Reason
		break
	}
	if ob.FactIndex == nil {
		// Unknown remains a real unknown fact only with an explicitly matched target;
		// otherwise retain the existing no-associated-fact observation mechanism.
		for _, pr := range plan.Proposals {
			if pr.ErrorID == in.PublishedTarget && e.Claims[pr.FactIndex].FinalVerdict == ie.VerdictUnknown {
				index := pr.FactIndex
				ob.FactIndex = &index
			}
		}
		if out.AssociationError != nil {
			ob.NoFactReason = repo.AssociationFailed
		}
	}
	out.Observations.Corrections = append(out.Observations.Corrections, ob)
	return out, nil
}

// BuildEvents uses the original eventsFor/Apply. The caller can submit the
// resulting ordinary v2 command through the original owned repository, without
// changing canonical fact arrays or targetProof. Production wiring is deferred.
func (o SemanticObserver) BuildEvents(ctx context.Context, r Request, assessment repo.AssessmentPayload, e fact.VerificationEnvelope, draft *Draft) (repo.EvaluationCommand, []Linkage, SemanticResult, error) {
	l, h, err := o.Resolver.Load(ctx, r.Owner, o.Version)
	if err != nil {
		return repo.EvaluationCommand{}, nil, SemanticResult{}, err
	}
	in := ObservationInput{Owner: r.Owner, Question: assessment.Input.Current, PublishedTarget: h.PublishedTarget, Assessment: assessment}
	result, err := o.build(ctx, in, e, l, h)
	if err != nil {
		return repo.EvaluationCommand{}, nil, result, err
	}
	command, links, blocked, err := eventsFor(r, l, assessment, result.Observations, result.AssociationError, draft)
	if err != nil {
		return command, links, result, err
	}
	return command, links, result, blocked
}
