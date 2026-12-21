// Package questionplan builds one deterministic question goal and retrieves
// project evidence for it. It never generates or publishes an interview question.
package questionplan

import (
	"context"
	"errors"
	"fmt"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	d "ai-eino-interview-agent/internal/domain/coderag"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
	"ai-eino-interview-agent/internal/perfdiag"
	repo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
)

const DefaultMaxEvidenceViewBytes = 64 * 1024

var (
	ErrInvalid            = errors.New("invalid question plan service input")
	ErrRevisionConflict   = errors.New("topic plan revision changed")
	ErrEvidenceViewBudget = errors.New("model evidence view exceeds byte budget")
)

type Store interface {
	GetInterviewPlan(context.Context, ip.Scope) (plan.TopicPlan, error)
	GetTopicSet(context.Context, p.Scope, string) (topic.TopicSet, error)
}

var _ Store = (*repo.MySQL)(nil)

type Retriever interface {
	RetrieveEvidence(context.Context, rag.Snapshot, d.CodeSearchRequest, rag.EvidenceOptions) (rag.EvidenceResult, error)
}

var _ Retriever = (*rag.HybridRetriever)(nil)

type Config struct {
	Evidence             rag.EvidenceOptions
	MaxEvidenceViewBytes int
}

func DefaultConfig() Config {
	return Config{MaxEvidenceViewBytes: DefaultMaxEvidenceViewBytes}
}

func (c Config) validate() error {
	if c.MaxEvidenceViewBytes < 1 || c.MaxEvidenceViewBytes > 256*1024 || c.Evidence.TokenLimit < 0 || c.Evidence.TokenLimit > 0 && c.Evidence.CountTokens == nil {
		return ErrInvalid
	}
	return nil
}

type Service struct {
	store     Store
	retriever Retriever
	config    Config
}

func New(store Store, retriever Retriever, config Config) (*Service, error) {
	if store == nil || retriever == nil || config.validate() != nil {
		return nil, ErrInvalid
	}
	return &Service{store: store, retriever: retriever, config: config}, nil
}

type Request struct {
	Scope             ip.Scope
	PlanRevision      uint64
	Snapshot          rag.Snapshot
	Selection         plan.Selection
	Decision          strategy.Decision
	Budget            strategy.Budget
	Initial           bool
	Fact              *intervieweval.FactAssessment
	Quality           *intervieweval.QualityAssessment
	HistoricalErrorID string
}

type Status string

const (
	StatusFound        Status = "found"
	StatusPartial      Status = "partial"
	StatusNoMatch      Status = "no_match"
	StatusSkipped      Status = "skipped"
	StatusNotRequested Status = "not_requested"
	StatusError        Status = "error"
)

type Result struct {
	Status            Status
	FallbackReason    string
	FallbackCandidate string
	Question          plan.QuestionPlan
	SearchRequest     d.CodeSearchRequest
	Retrieval         rag.EvidenceResult
	View              EvidenceView
	PlanReadDuration  time.Duration
	PlanDuration      time.Duration
	RAGDuration       time.Duration
	ViewDuration      time.Duration
	CodeRAGCalls      int
	ChatCalls         int
	EmbeddingCalls    int
}

func (s *Service) Run(ctx context.Context, request Request) (out Result, err error) {
	started := time.Now()
	var stage *perfdiag.Stage
	if ctx != nil {
		ctx, stage = perfdiag.Start(ctx, "question_retrieval", "generation_sequential")
	}
	defer func() {
		if stage == nil {
			return
		}
		status, code := "completed", ""
		if err != nil {
			status = "failed"
			code = perfdiag.ErrorCode(ctx, err, "question_retrieval_failed")
		} else if out.Status != "" {
			status = string(out.Status)
		}
		stage.Finish(ctx, status, code, map[string]any{
			"project_id":              out.Question.ProjectID,
			"project_version_id":      out.Question.ProjectVersionID,
			"fallback_reason":         out.FallbackReason,
			"fallback_candidate":      out.FallbackCandidate,
			"candidate_count":         len(out.Retrieval.Evidence),
			"injected_count":          len(out.View.Context.Evidence),
			"retrieved_source_bytes":  out.View.RetrievedSourceBytes,
			"model_source_bytes":      out.View.ModelSourceBytes,
			"model_context_bytes":     out.View.ModelContextBytes,
			"budget_dropped_evidence": out.View.BudgetDroppedEvidence,
			"plan_read_ms":            out.PlanReadDuration.Milliseconds(),
			"plan_build_ms":           out.PlanDuration.Milliseconds(),
			"rag_ms":                  out.RAGDuration.Milliseconds(),
			"view_ms":                 out.ViewDuration.Milliseconds(),
			"code_rag_calls":          out.CodeRAGCalls,
			"chat_calls":              out.ChatCalls,
			"embedding_calls":         out.EmbeddingCalls,
		})
	}()
	defer func() {
		if out.RAGDuration == 0 && out.CodeRAGCalls > 0 {
			out.RAGDuration = time.Since(started)
		}
	}()
	if ctx == nil || s == nil || s.store == nil || s.retriever == nil || !validRequestScope(request.Scope) || request.PlanRevision == 0 || request.Budget.RemainingQuestions < 0 {
		out.Status = StatusError
		return out, ErrInvalid
	}
	if err = ctx.Err(); err != nil {
		out.Status = StatusError
		return out, err
	}
	if request.Budget.RemainingQuestions == 0 || !request.Initial && (request.Decision.Status == strategy.Stop || !request.Decision.CanGenerate) {
		out.Status, out.FallbackReason = StatusSkipped, "router_stop_or_zero_budget"
		return out, nil
	}
	if err = request.Snapshot.Recheck(ctx); err != nil {
		out.Status = StatusError
		return out, err
	}

	readStarted := time.Now()
	current, err := s.store.GetInterviewPlan(ctx, request.Scope)
	out.PlanReadDuration = time.Since(readStarted)
	if err != nil {
		out.Status = StatusError
		return out, err
	}
	if current.Scope != request.Scope || current.Revision != request.PlanRevision {
		out.Status = StatusError
		return out, fmt.Errorf("%w: got %d, want %d", ErrRevisionConflict, current.Revision, request.PlanRevision)
	}
	snapshotBuild := request.Snapshot.Build()
	scope := p.Scope{OwnerID: request.Scope.UserID, ProjectID: current.ProjectID, VersionID: current.ProjectVersionID}
	if snapshotBuild.Scope != scope {
		out.Status = StatusError
		return out, fmt.Errorf("%w: snapshot and plan", plan.ErrQuestionPlanBinding)
	}
	topics, err := s.store.GetTopicSet(ctx, scope, current.TopicProfile)
	if err != nil {
		out.Status = StatusError
		return out, err
	}

	buildStarted := time.Now()
	out.Question, err = plan.BuildQuestionPlan(ctx, plan.QuestionPlanInput{
		Plan: current, Snapshot: snapshotBuild, Topics: topics, Selection: request.Selection,
		Decision: request.Decision, Budget: request.Budget, Initial: request.Initial,
		Fact: request.Fact, Quality: request.Quality, HistoricalErrorID: request.HistoricalErrorID,
	})
	if errors.Is(err, plan.ErrNoQuestionPlan) {
		out.Status, out.FallbackReason, out.PlanDuration = StatusSkipped, "question_plan_not_permitted", time.Since(buildStarted)
		return out, nil
	}
	out.PlanDuration = time.Since(buildStarted)
	if err != nil {
		out.Status = StatusError
		return out, err
	}
	if out.Question.SourceIntent == plan.General {
		out.View = EvidenceView{Context: ModelEvidenceContext{
			Objective: out.Question.Objective,
			Evidence:  []ModelEvidence{},
		}}
		out.Status, out.FallbackReason = StatusNotRequested, "general_source_no_project_retrieval"
		return out, nil
	}
	out.SearchRequest, err = plan.BuildQuestionSearchRequest(out.Question, topics)
	if err != nil {
		out.Status = StatusError
		return out, err
	}

	out.CodeRAGCalls = 1
	ragStarted := time.Now()
	retrieval, retrieveErr := s.retriever.RetrieveEvidence(ctx, request.Snapshot, out.SearchRequest, s.config.Evidence)
	out.RAGDuration = time.Since(ragStarted)
	if retrieveErr != nil {
		out.Status = StatusError
		return out, retrieveErr
	}
	if retrieval.QueryID != out.SearchRequest.QueryID || retrieval.Purpose != d.Question || retrieval.Snapshot != snapshotBuild || retrieval.Objective != out.Question.Objective {
		out.Status = StatusError
		return out, d.ErrIntegrity
	}
	out.Retrieval = retrieval
	out.EmbeddingCalls = retrieval.HybridMetrics.EmbeddingCalls

	viewStarted := time.Now()
	out.View, err = BuildEvidenceView(out.Question, retrieval, s.config.MaxEvidenceViewBytes)
	out.ViewDuration = time.Since(viewStarted)
	if err != nil {
		out.Status = StatusError
		out.Retrieval = rag.EvidenceResult{}
		out.View = EvidenceView{}
		return out, err
	}
	out.Status = Status(retrieval.Status)
	switch retrieval.Status {
	case d.Found:
		if out.View.BudgetDroppedEvidence {
			out.Status = StatusPartial
			out.FallbackReason = "model_evidence_budget"
			out.FallbackCandidate = "narrow_project_target"
		}
	case d.Partial:
		out.FallbackCandidate = "narrow_project_target"
		if len(retrieval.Coverage.MissingRoles) > 0 {
			out.FallbackReason = "missing_evidence_roles"
		} else {
			out.FallbackReason = "retrieval_partial"
		}
	case d.NoMatch:
		out.FallbackReason = "project_evidence_no_match"
		out.FallbackCandidate = "neutral_clarification_or_general"
	default:
		out.Status = StatusError
		return out, d.ErrExecution
	}
	if err = request.Snapshot.Recheck(ctx); err != nil {
		out.Status = StatusError
		out.Retrieval = rag.EvidenceResult{}
		out.View = EvidenceView{}
		return out, err
	}
	return out, nil
}

func validRequestScope(scope ip.Scope) bool {
	return scope.UserID > 0 && scope.ReportID > 0 && len(scope.SessionID) > 0 && len(scope.SessionID) <= 128
}
