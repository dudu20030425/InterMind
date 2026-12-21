package interviewplan

import (
	"context"
	"errors"
	"fmt"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	repo "ai-eino-interview-agent/internal/repository/project"
	projecttopic "ai-eino-interview-agent/internal/service/projecttopic"
)

var (
	ErrInvalid          = errors.New("invalid interview plan service input/result")
	ErrTopicUnavailable = errors.New("authoritative project topic set unavailable")
)

type Store interface {
	GetInterviewPlan(context.Context, ip.Scope) (plan.TopicPlan, error)
	CreateInterviewPlan(context.Context, plan.TopicPlan) (plan.TopicPlan, bool, error)
	UpdateInterviewPlan(context.Context, plan.TopicPlan, uint64) error
}

var _ Store = (*repo.MySQL)(nil)

type SessionConfig struct {
	Scope            ip.Scope
	ProjectID        uint64
	ProjectVersionID uint64
	InterviewType    string
	Difficulty       string
	ResumeID         *uint64
	Campus           *plan.CampusContext
}

type ServiceConfig struct {
	Now func() time.Time
}

func DefaultServiceConfig() ServiceConfig {
	return ServiceConfig{Now: func() time.Time { return time.Now().UTC() }}
}

type Service struct {
	store  Store
	config ServiceConfig
}

func New(store Store, config ServiceConfig) (*Service, error) {
	if store == nil || config.Now == nil {
		return nil, ErrInvalid
	}
	return &Service{store: store, config: config}, nil
}

type BuildStatus string

const (
	BuildReady            BuildStatus = "ready"
	BuildReused           BuildStatus = "reused"
	BuildNoCandidates     BuildStatus = "no_candidates"
	BuildTopicUnavailable BuildStatus = "topic_unavailable"
	BuildFailed           BuildStatus = "failed"
)

type BuildResult struct {
	Status       BuildStatus
	Reason       string
	Reused       bool
	Plan         plan.TopicPlan
	PlanDuration time.Duration
	SaveDuration time.Duration
	ReadDuration time.Duration
	ChatCalls    int
	Embedding    int
	CodeRAG      int
}

func (s *Service) Ensure(ctx context.Context, topics projecttopic.RunResult, topicErr error, session SessionConfig, targets plan.CompetencyTargets) (out BuildResult, resultErr error) {
	started := time.Now()
	defer func() {
		if out.PlanDuration == 0 {
			out.PlanDuration = time.Since(started)
		}
	}()
	if s == nil || s.store == nil || ctx == nil || session.Scope.UserID == 0 || session.Scope.ReportID == 0 || session.Scope.SessionID == "" || session.ProjectID == 0 || session.ProjectVersionID == 0 {
		out.Status, out.Reason = BuildFailed, ErrInvalid.Error()
		return out, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		out.Status, out.Reason = BuildFailed, err.Error()
		return out, err
	}
	if topicErr != nil {
		out.Status, out.Reason = BuildTopicUnavailable, topicErr.Error()
		return out, topicErr
	}
	if topics.Status != "ready" && topics.Status != "reused" {
		out.Status, out.Reason = BuildTopicUnavailable, fmt.Sprintf("topic result status %s is not reusable", topics.Status)
		return out, ErrTopicUnavailable
	}
	if topics.Set.Validate() != nil {
		out.Status, out.Reason = BuildTopicUnavailable, "topic set failed authority validation"
		return out, ErrTopicUnavailable
	}
	set := topics.Set
	if set.Scope.OwnerID != session.Scope.UserID || set.Scope.ProjectID != session.ProjectID || set.Scope.VersionID != session.ProjectVersionID {
		out.Status, out.Reason = BuildTopicUnavailable, "topic and session project scope mismatch"
		return out, ErrTopicUnavailable
	}
	now := s.config.Now()
	building := plan.BuildInput{
		Scope: session.Scope, ProjectID: session.ProjectID, ProjectVersionID: session.ProjectVersionID,
		TopicProfile: set.Profile.ID(), TopicsHash: plan.TopicsHash(set.Topics),
		InterviewType: session.InterviewType, Difficulty: session.Difficulty, ResumeID: session.ResumeID,
		Targets: targets, Topics: set, Now: now, Campus: session.Campus,
	}
	candidate, err := plan.Build(building)
	out.PlanDuration = time.Since(started)
	if errors.Is(err, plan.ErrNoCandidates) {
		out.Status, out.Reason = BuildNoCandidates, err.Error()
		return out, err
	}
	if err != nil {
		out.Status, out.Reason = BuildFailed, err.Error()
		return out, err
	}
	saveStarted := time.Now()
	saved, reused, err := s.store.CreateInterviewPlan(ctx, candidate)
	out.SaveDuration = time.Since(saveStarted)
	if err != nil {
		out.Status, out.Reason = BuildFailed, err.Error()
		return out, err
	}
	readStarted := time.Now()
	readback, err := s.store.GetInterviewPlan(ctx, session.Scope)
	out.ReadDuration = time.Since(readStarted)
	if err != nil || readback.PlanHash != saved.PlanHash {
		out.Status, out.Reason = BuildFailed, fmt.Sprintf("authoritative plan readback failed: %v", err)
		if err == nil {
			err = repo.ErrIntegrity
		}
		return out, err
	}
	out.Plan, out.Reused = readback, reused
	out.Status = BuildReady
	if reused {
		out.Status = BuildReused
	}
	return out, nil
}

func (s *Service) SelectInitial(ctx context.Context, value plan.TopicPlan, budget strategy.Budget) (plan.Selection, error) {
	if s == nil || s.store == nil {
		return plan.Selection{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return plan.Selection{}, err
	}
	return plan.SelectInitial(ctx, value, budget)
}

func (s *Service) SelectNext(ctx context.Context, value plan.TopicPlan, decision strategy.Decision, budget strategy.Budget, currentEntryID string, currentCoverageKey ...string) (plan.Selection, error) {
	if s == nil || s.store == nil {
		return plan.Selection{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return plan.Selection{}, err
	}
	return plan.SelectNext(ctx, value, decision, budget, currentEntryID, currentCoverageKey...)
}

type CoverageResult struct {
	Status     string
	Reason     string
	Plan       plan.TopicPlan
	Changed    bool
	LoadTime   time.Duration
	UpdateTime time.Duration
	ReadTime   time.Duration
}

func (s *Service) RecordPublication(ctx context.Context, scope ip.Scope, event plan.PublicationEvent) (CoverageResult, error) {
	if s == nil || s.store == nil || scope.UserID == 0 || scope.ReportID == 0 || scope.SessionID == "" {
		return CoverageResult{}, ErrInvalid
	}
	loadStarted := time.Now()
	current, err := s.store.GetInterviewPlan(ctx, scope)
	loaded := time.Since(loadStarted)
	if err != nil {
		return CoverageResult{LoadTime: loaded}, err
	}
	updated, changed, err := plan.ApplyPublication(current, event)
	result := CoverageResult{Plan: current, LoadTime: loaded}
	if errors.Is(err, plan.ErrNotPublished) {
		result.Status, result.Reason = "not_published", err.Error()
		return result, nil
	}
	if err != nil {
		return result, err
	}
	if !changed {
		result.Status, result.Plan = "unchanged", updated
		return result, nil
	}
	updateStarted := time.Now()
	if err = s.store.UpdateInterviewPlan(ctx, updated, current.Revision); err != nil {
		result.UpdateTime = time.Since(updateStarted)
		return result, err
	}
	result.UpdateTime = time.Since(updateStarted)
	readStarted := time.Now()
	readback, err := s.store.GetInterviewPlan(ctx, scope)
	result.ReadTime = time.Since(readStarted)
	if err != nil || readback.PlanHash != updated.PlanHash {
		return result, repo.ErrIntegrity
	}
	result.Status, result.Changed, result.Plan = "published", true, readback
	return result, nil
}

func (s *Service) RecordEvaluation(ctx context.Context, scope ip.Scope, event plan.EvaluationEvent) (CoverageResult, error) {
	if s == nil || s.store == nil || scope.UserID == 0 || scope.ReportID == 0 || scope.SessionID == "" {
		return CoverageResult{}, ErrInvalid
	}
	loadStarted := time.Now()
	current, err := s.store.GetInterviewPlan(ctx, scope)
	loaded := time.Since(loadStarted)
	if err != nil {
		return CoverageResult{LoadTime: loaded}, err
	}
	updated, changed, err := plan.ApplyEvaluation(current, event)
	result := CoverageResult{Plan: current, LoadTime: loaded}
	if err != nil {
		return result, err
	}
	if !changed {
		result.Status, result.Plan = "unchanged", updated
		if event.Failed {
			result.Status, result.Reason = "evaluation_failed", "evaluation failed; coverage unchanged"
		}
		return result, nil
	}
	updateStarted := time.Now()
	if err = s.store.UpdateInterviewPlan(ctx, updated, current.Revision); err != nil {
		result.UpdateTime = time.Since(updateStarted)
		return result, err
	}
	result.UpdateTime = time.Since(updateStarted)
	readStarted := time.Now()
	readback, err := s.store.GetInterviewPlan(ctx, scope)
	result.ReadTime = time.Since(readStarted)
	if err != nil || readback.PlanHash != updated.PlanHash {
		return result, repo.ErrIntegrity
	}
	result.Status, result.Changed, result.Plan = "evaluated", true, readback
	return result, nil
}
