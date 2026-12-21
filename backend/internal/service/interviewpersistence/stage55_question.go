package interviewpersistence

import (
	"context"
	"errors"
	"strings"

	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/internal/service/questiongeneration"
)

var ErrStage4QuestionBinding = errors.New("stage4.4 question does not match the V2 route")

// Stage4QuestionRequestBuilder is the narrow boundary to the existing Stage4.3
// TopicPlan/SelectionTarget/Code-RAG chain. The coordinator must build the
// QuestionPlan and Evidence result from owned state; model/caller data cannot
// choose the project, version, target or history.
type Stage4QuestionRequestBuilder interface {
	BuildVerifiedQuestionRequest(
		context.Context,
		strategy.Request,
		strategy.Decision,
		*fv.VerificationContext,
		[]int,
	) (questiongeneration.Request, error)
}

type Stage4QuestionRequestBuilderFunc func(
	context.Context,
	strategy.Request,
	strategy.Decision,
	*fv.VerificationContext,
	[]int,
) (questiongeneration.Request, error)

func (f Stage4QuestionRequestBuilderFunc) BuildVerifiedQuestionRequest(
	ctx context.Context,
	request strategy.Request,
	decision strategy.Decision,
	focus *fv.VerificationContext,
	eligible []int,
) (questiongeneration.Request, error) {
	return f(ctx, request, decision, focus, eligible)
}

// Stage4QuestionRunner is satisfied by *questiongeneration.Service. The adapter
// uses its normal Evidence-first generation, validation and QuestionBasis
// persistence/readback path; it does not create a second question generator.
type Stage4QuestionRunner interface {
	Run(context.Context, questiongeneration.Request) (questiongeneration.Result, error)
}

type Stage4QuestionGenerator struct {
	builder Stage4QuestionRequestBuilder
	runner  Stage4QuestionRunner
}

func NewStage4QuestionGenerator(
	builder Stage4QuestionRequestBuilder,
	runner Stage4QuestionRunner,
) (*Stage4QuestionGenerator, error) {
	if builder == nil || runner == nil {
		return nil, ErrInvalid
	}
	return &Stage4QuestionGenerator{builder: builder, runner: runner}, nil
}

func (g *Stage4QuestionGenerator) GenerateVerified(
	ctx context.Context,
	request strategy.Request,
	decision strategy.Decision,
	focus *fv.VerificationContext,
	eligible []int,
) (interviewnext.Question, error) {
	verified, err := g.GenerateVerifiedWithMetrics(ctx, request, decision, focus, eligible)
	return verified.Question, err
}

func (g *Stage4QuestionGenerator) GenerateVerifiedWithMetrics(
	ctx context.Context,
	request strategy.Request,
	decision strategy.Decision,
	focus *fv.VerificationContext,
	eligible []int,
) (VerifiedQuestion, error) {
	if g == nil || g.builder == nil || g.runner == nil || ctx == nil {
		return VerifiedQuestion{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return VerifiedQuestion{}, err
	}
	generation, err := g.builder.BuildVerifiedQuestionRequest(ctx, request, decision, focus, eligible)
	if err != nil {
		return VerifiedQuestion{}, err
	}
	if generation.QuestionIndex != request.Input.QuestionIndex+1 {
		return VerifiedQuestion{}, ErrStage4QuestionBinding
	}
	result, err := g.runner.Run(ctx, generation)
	verified := VerifiedQuestion{
		InterviewerGenerate: result.Metrics.ChatCalls,
		NewCodeRAGCalls:     result.Metrics.NewCodeRAGCalls,
		NewEmbeddingCalls:   result.Metrics.NewEmbeddingCalls,
	}
	if err != nil {
		return verified, err
	}
	if result.Status != questiongeneration.StatusGenerated ||
		strings.TrimSpace(result.Candidate.QuestionText) == "" ||
		result.Basis.Validate() != nil ||
		result.Basis.Publication != nil ||
		result.Basis.QuestionIndex != generation.QuestionIndex ||
		result.Basis.QuestionPlan.Strategy != decision.Strategy {
		return verified, ErrStage4QuestionBinding
	}
	if decision.Strategy == strategy.Corrective || decision.Strategy == strategy.Clarification {
		if focus == nil || decision.FactIndex == nil ||
			result.Basis.QuestionPlan.Claim == nil ||
			result.Basis.QuestionPlan.Claim.FactIndex != *decision.FactIndex ||
			focus.FactIndex != *decision.FactIndex {
			return verified, ErrStage4QuestionBinding
		}
	}
	if focus != nil && focus.Project != nil && focus.Project.ProjectID != 0 &&
		(result.Basis.ProjectID != focus.Project.ProjectID ||
			result.Basis.ProjectVersionID != focus.Project.VersionID ||
			string(result.Basis.SnapshotBuildID) != focus.Project.SnapshotBuildID ||
			string(result.Basis.SnapshotManifest) != focus.Project.SnapshotManifestHash) {
		return verified, ErrStage4QuestionBinding
	}
	verified.Question = interviewnext.Question{QuestionText: result.Candidate.QuestionText}
	return verified, nil
}
