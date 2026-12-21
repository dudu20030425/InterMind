package interviewpersistence

import (
	"ai-eino-interview-agent/chatApp/agent_service/fact"
	a "ai-eino-interview-agent/chatApp/agent_service/fact/association"
	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	"ai-eino-interview-agent/chatApp/agent_service/quality"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	hv "ai-eino-interview-agent/chatApp/contract/interviewhybrid"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	factverification "ai-eino-interview-agent/internal/service/factverification"
	"context"
	"fmt"
	"github.com/cloudwego/eino/components/model"
	"time"
)

type HybridOptions struct {
	Fact                                             *fact.Pipeline
	FactV2                                           FactV2Verifier
	QuestionGeneratorV2                              QuestionGeneratorV2
	QualityModel, InterviewerModel, AssociationModel model.ToolCallingChatModel
	PublishQuestionBasis                             func(context.Context, repo.OwnerKey, int32, string) error
	// ChecklistBasis resolves the already-published, server-owned assessment
	// points for the current question. When present, V2 quality evaluation uses
	// the existing Opt2 checklist evaluator so coverage can be updated from the
	// actual evaluation rather than from publication alone.
	ChecklistBasis func(context.Context, repo.OwnerKey, ie.AssessmentInput) (ie.ChecklistBasis, bool, error)
	// RecordEvaluation persists the validated checklist result through the
	// existing TopicPlan evaluation transition. Implementations must be
	// idempotent for the supplied evaluation ID.
	RecordEvaluation func(context.Context, repo.OwnerKey, ie.AssessmentInput, feedback.ParallelAssessment, string) error
	// EvaluationTimeout bounds fact verification, association and routing.
	// GenerationTimeout bounds next-question generation including the existing
	// single rewrite. The caller's whole-turn context remains the hard ceiling.
	EvaluationTimeout, AssociationBudget, GenerationTimeout time.Duration
	// Trusted question metadata only: precision directives/conditions must come
	// from owned question settings, never extraction-model auxiliary fields.
	Topic func(context.Context, repo.LoadedSession, ie.AssessmentInput) (fv.TrustedTopicContext, error)
}

type FactV2Outcome struct {
	Envelope                 fact.VerificationEnvelopeV2
	Metrics                  fact.Stage54ExecutionMetrics
	Stage53                  factverification.Stage53Metrics
	AtomicExtractionGenerate int
}

type FactV2Verifier interface {
	VerifyV2(context.Context, ie.AssessmentInput, fv.InputRef, fv.TrustedTopicContext) (FactV2Outcome, error)
}

type QuestionGeneratorV2 interface {
	GenerateVerified(
		context.Context,
		strategy.Request,
		strategy.Decision,
		*fv.VerificationContext,
		[]int,
	) (interviewnext.Question, error)
}

type VerifiedQuestion struct {
	Question            interviewnext.Question
	InterviewerGenerate int
	NewCodeRAGCalls     int
	NewEmbeddingCalls   int
}

type QuestionGeneratorV2WithMetrics interface {
	QuestionGeneratorV2
	GenerateVerifiedWithMetrics(
		context.Context,
		strategy.Request,
		strategy.Decision,
		*fv.VerificationContext,
		[]int,
	) (VerifiedQuestion, error)
}

// QuestionGeneratorCallCounter reports model calls made by the most recent
// GenerateVerified invocation. It is never a cumulative session counter.
type QuestionGeneratorCallCounter interface {
	GenerateCalls() int
}

func NewHybrid(repository repo.Repository, options HybridOptions) (*Service, error) {
	if _, ok := repository.(repo.HybridRepository); !ok ||
		(options.Fact == nil) == (options.FactV2 == nil) ||
		options.QualityModel == nil ||
		options.EvaluationTimeout < 0 || options.AssociationBudget < 0 || options.GenerationTimeout < 0 {
		return nil, ErrInvalid
	}
	if options.Fact != nil {
		if options.InterviewerModel == nil || options.QuestionGeneratorV2 != nil {
			return nil, ErrInvalid
		}
	} else if options.QuestionGeneratorV2 == nil {
		return nil, ErrInvalid
	}
	return &Service{repository: repository, hybrid: &options}, nil
}

type factCall func(context.Context, ie.AssessmentInput) (ie.FactAssessment, error)

func (f factCall) VerifyFacts(ctx context.Context, in ie.AssessmentInput) (ie.FactAssessment, error) {
	return f(ctx, in)
}
func (s *Service) composeHybrid(ctx context.Context, r Request, l repo.LoadedSession, input ie.AssessmentInput, refs p.InputDTO, budget strategy.Budget) (out composition, fatal error) {
	if s.hybrid.FactV2 != nil {
		out, err := s.composeHybridV2(ctx, r, l, input, refs, budget)
		if err != nil {
			return out, fmt.Errorf("stage55 hybrid compose: %w", err)
		}
		return out, nil
	}
	evaluationStarted := time.Now()
	evaluationCtx, cancelEvaluation := context.WithTimeout(ctx, s.evaluationBudget())
	defer cancelEvaluation()
	hash, _ := fv.AnswerHash(input.Answer)
	ref := fv.InputRef{Owner: fv.OwnerScope{UserID: r.Owner.UserID, ReportID: r.Owner.ReportID, SessionID: r.Owner.SessionID}, AttemptID: r.Identity.AttemptID, QuestionIndex: input.QuestionIndex, DialogueID: refs.Current.DialogueID, AnswerHash: hash}
	details := &hv.Payload{SchemaVersion: hv.SchemaV1, StrategyVersion: strategy.HybridPolicyV1, InputRef: ref, Eligible: []int{}}
	out.details = details
	out.observations = Observations{Corrections: []Observation{}, NewFactIndices: []int{}}
	topic := fv.TrustedTopicContext{SnapshotID: "owned-question/v1", SourceRef: "owned-question", Topic: fv.TrustedText{Status: fv.Unconfirmed}, Variant: fv.TrustedText{Status: fv.Unconfirmed}, Version: fv.TrustedText{Status: fv.Unconfirmed}, Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}}}
	if s.hybrid.Topic != nil {
		var err error
		topic, err = s.hybrid.Topic(evaluationCtx, l, input)
		if err != nil {
			noteBudgetFailure(r.Owner.ReportID, "evaluation", ctx, evaluationCtx, evaluationStarted, err)
			return out, err
		}
	}
	qualityModel := &fact.CountedModel{ToolCallingChatModel: s.hybrid.QualityModel}
	qualityService, err := quality.NewService(evaluationCtx, qualityModel)
	if err != nil {
		noteBudgetFailure(r.Owner.ReportID, "evaluation", ctx, evaluationCtx, evaluationStarted, err)
		return out, err
	}
	counter := &fact.PipelineCounters{}
	done := make(chan fact.PipelineResult, 1)
	verifier := factCall(func(callCtx context.Context, in ie.AssessmentInput) (ie.FactAssessment, error) {
		result, e := s.hybrid.Fact.Verify(callCtx, in, ref, topic, counter)
		done <- result
		if result.Legacy != nil {
			return *result.Legacy, e
		}
		return ie.FactAssessment{}, e
	})
	evaluator, err := feedback.NewWithEvaluators(qualityService, verifier)
	if err != nil {
		return out, err
	}
	parallel, err := evaluator.AssessParallel(evaluationCtx, input)
	out.result.Assessment, out.result.Err = parallel, err
	select {
	case details.Result = <-done:
	default:
		details.Result.Failure = "canceled_before_fact_publication"
	}
	counter.Snapshot(&details.Result)
	details.Calls = hv.Calls{Quality: int(qualityModel.Calls.Load()), Atomic: details.Result.AtomicGenerate, Evidence: details.Result.EvidenceGenerate, Rule: details.Result.Rule, Select: details.Result.Select, EvidenceBatch: details.Result.EvidenceBatch, Embedding: details.Result.Embedding, Search: details.Result.Search}
	if parallel.Fact.Err != nil {
		details.Error = p.CaptureError(parallel.Fact.Err, p.StageFact)
	}
	if err != nil {
		details.Error = p.CaptureError(err, p.StageAssessment)
		noteBudgetFailure(r.Owner.ReportID, "evaluation", ctx, evaluationCtx, evaluationStarted, err)
		return out, nil
	}
	preview, err := assessmentPayload(input, refs, r.Identity.AttemptID, parallel, nil)
	if err != nil {
		return out, err
	}
	if details.Result.Envelope != nil {
		repository := s.repository.(repo.HybridRepository)
		resolver := SourceResolver{Repository: s.repository, Details: func(readCtx context.Context, source p.FactSource) (*fact.VerificationEnvelope, error) {
			detail, e := repository.LoadVerification(readCtx, r.Owner, source)
			if e != nil || detail == nil {
				return nil, e
			}
			return detail.Result.Envelope, nil
		}}
		remaining := time.Duration(0)
		if deadline, ok := evaluationCtx.Deadline(); ok {
			remaining = time.Until(deadline)
		}
		semantic, err := (SemanticObserver{Resolver: resolver, Matcher: a.Matcher{Model: s.hybrid.AssociationModel, Budget: s.associationBudget()}, Version: l.Snapshot.Version, Remaining: remaining}).Build(evaluationCtx, ObservationInput{Owner: r.Owner, Question: refs.Current, PublishedTarget: l.State.Questions[input.QuestionIndex].TargetErrorID, Assessment: preview}, *details.Result.Envelope)
		if err != nil {
			out.associationError = p.CaptureError(err, p.StageWorkflow)
			noteBudgetFailure(r.Owner.ReportID, "evaluation", ctx, evaluationCtx, evaluationStarted, err)
		} else {
			details.Association = &semantic.Plan
			out.observations = semantic.Observations
			out.associationError = semantic.AssociationError
			details.Calls.Association = semantic.Plan.GenerateCalls
		}
	} else if l.State.Questions[input.QuestionIndex].TargetErrorID != "" && parallel.Fact.Status != feedback.Succeeded {
		out.observations.Corrections = []Observation{{EventID: eventID(r, "hybrid-verification-failed", 0), TargetErrorID: l.State.Questions[input.QuestionIndex].TargetErrorID, Question: refs.Current, Kind: "verification_failed", Reason: "hybrid extraction or execution failed"}}
	}
	details.AssociationError = out.associationError
	request := strategy.Request{Input: input, Assessment: parallel, Budget: budget}
	if parallel.Fact.Success() {
		for i, c := range parallel.Fact.Value.Claims {
			eligible := false
			if out.observations.Discovery != nil {
				for _, index := range out.observations.Discovery.Allowed {
					if index == i {
						eligible = true
					}
				}
			}
			for _, ob := range out.observations.Corrections {
				if ob.FactIndex != nil && *ob.FactIndex == i {
					eligible = true
				}
			}
			if c.Verdict == ie.VerdictUnknown && l.State.Questions[input.QuestionIndex].TargetErrorID == "" {
				eligible = true
			}
			if eligible {
				details.Eligible = append(details.Eligible, i)
			}
		}
	}
	decision, err := strategy.RouteHybrid(evaluationCtx, request, details.Eligible)
	out.result.Decision, out.result.Err = decision, err
	if err != nil {
		noteBudgetFailure(r.Owner.ReportID, "evaluation", ctx, evaluationCtx, evaluationStarted, err)
		return out, nil
	}
	cancelEvaluation()
	preview.Decision = &p.DecisionDTO{BaseVersion: l.Snapshot.Version, Budget: budget, Decision: decision}
	preview.SelectedFactIndex = decision.FactIndex
	var draft *Draft
	if decision.Status == strategy.Generate {
		draft = &Draft{QuestionIndex: input.QuestionIndex + 1, Strategy: decision.Strategy, TopicID: l.State.CurrentTopic}
		if decision.Strategy == strategy.NewTopic {
			draft.TopicID = r.NextTopicID
		}
	}
	_, _, blocked, err := eventsFor(r, l, preview, out.observations, out.associationError, draft)
	if err != nil {
		return out, err
	}
	if blocked != nil {
		out.result.Err = blocked
		return out, nil
	}
	if decision.Status == strategy.Stop {
		return out, nil
	}
	var focus *fv.VerificationContext
	if details.Result.Envelope != nil && details.Association != nil {
		focus, err = a.BuildContext(a.Current{Envelope: *details.Result.Envelope, Answer: input.Answer, TopicID: l.State.CurrentTopic}, *details.Association, decision)
		if err != nil {
			return out, err
		}
	}
	generationStarted := time.Now()
	generationCtx, cancelGeneration := context.WithTimeout(ctx, s.generationBudget())
	defer cancelGeneration()
	model := &fact.CountedModel{ToolCallingChatModel: s.hybrid.InterviewerModel}
	interviewer, err := interviewworkflow.NewPythonInterviewer(generationCtx, model)
	if err != nil {
		noteBudgetFailure(r.Owner.ReportID, "generation", ctx, generationCtx, generationStarted, err)
		return out, err
	}
	question, err := interviewer.GenerateHybrid(generationCtx, request, decision, focus, details.Eligible)
	details.Calls.Interviewer = int(model.Calls.Load())
	out.result.Err = err
	noteBudgetFailure(r.Owner.ReportID, "generation", ctx, generationCtx, generationStarted, err)
	if err == nil {
		out.result.Question = &question
	}
	return out, nil
}
