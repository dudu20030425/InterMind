package projecttopic

import (
	"context"
	"errors"
	"fmt"
	"time"

	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
	repo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
)

var ErrProfileMismatch = errors.New("request profile does not match generator profile")

type Store interface {
	GetTopicSet(context.Context, p.Scope, string) (topic.TopicSet, error)
	SaveTopicSet(context.Context, topic.TopicSet) error
}

var _ Store = (*repo.MySQL)(nil)

type ServiceConfig struct {
	Navigation rag.TopicNavigationOptions
}

func DefaultServiceConfig() ServiceConfig {
	return ServiceConfig{Navigation: rag.DefaultTopicNavigationOptions()}
}

type Service struct {
	store     Store
	generator *Generator
	config    ServiceConfig
}

func NewService(store Store, generator *Generator, config ServiceConfig) (*Service, error) {
	if store == nil || generator == nil || config.Navigation.Validate() != nil {
		return nil, ErrOutput
	}
	return &Service{store: store, generator: generator, config: config}, nil
}

type RunResult struct {
	Status     topic.GenerationStatus
	Reason     string
	Reused     bool
	ModelCalls int
	Set        topic.TopicSet
	Input      topic.InputStats
	Navigation time.Duration
	Generation time.Duration
	Save       time.Duration
	Readback   time.Duration
}

// Ensure first reuses a complete saved set and otherwise performs one bounded
// navigation and at most one ChatModel Generate call. A failed call is not saved.
func (s *Service) Ensure(ctx context.Context, snapshot rag.Snapshot, profile topic.Profile) (out RunResult, err error) {
	if s == nil || s.store == nil || s.generator == nil || profile.Validate() != nil {
		out.Status, out.Reason = topic.GenerationFailed, ErrOutput.Error()
		return out, ErrOutput
	}
	if profile.ID() != s.generator.Profile().ID() {
		out.Status, out.Reason = topic.GenerationFailed, ErrProfileMismatch.Error()
		return out, ErrProfileMismatch
	}
	if err := snapshot.Recheck(ctx); err != nil {
		out.Status, out.Reason = cancelledStatus(err), err.Error()
		return out, err
	}
	scope := snapshot.Build().Scope
	if previous, err := s.store.GetTopicSet(ctx, scope, profile.ID()); err == nil {
		if err := snapshot.Recheck(ctx); err != nil {
			out.Status, out.Reason = cancelledStatus(err), err.Error()
			return out, err
		}
		out.Status, out.Reused, out.Set, out.Input = topic.GenerationReused, true, previous, previous.Input
		return out, nil
	} else if !errors.Is(err, repo.ErrNotFound) {
		out.Status, out.Reason = cancelledStatus(err), err.Error()
		return out, err
	}
	started := time.Now()
	navigation, err := snapshot.NavigateTopics(ctx, s.config.Navigation)
	out.Navigation = time.Since(started)
	if err != nil {
		out.Status, out.Reason = cancelledStatus(err), err.Error()
		return out, err
	}
	out.Input = navigation.InputStats()
	generated := s.generator.Generate(ctx, navigation)
	out.Generation = generated.Duration
	out.ModelCalls = generated.ModelCalls
	out.Input = generated.Input
	if generated.Status != topic.GenerationReady {
		out.Status, out.Reason, out.Set = generated.Status, generated.Reason, generated.Set
		return out, generationError(generated)
	}
	out.Set = generated.Set
	if err := snapshot.Recheck(ctx); err != nil {
		out.Status, out.Reason = cancelledStatus(err), err.Error()
		return out, err
	}
	started = time.Now()
	if err := s.store.SaveTopicSet(ctx, out.Set); err != nil {
		out.Save = time.Since(started)
		out.Status = cancelledStatus(err)
		out.Reason = err.Error()
		return out, err
	}
	out.Save = time.Since(started)
	started = time.Now()
	saved, err := s.store.GetTopicSet(ctx, scope, profile.ID())
	out.Readback = time.Since(started)
	if err != nil || saved.Status != topic.GenerationReady || saved.TopicsHash != out.Set.TopicsHash || saved.ModelCalls != out.ModelCalls {
		out.Status = cancelledStatus(err)
		out.Reason = fmt.Sprintf("authoritative readback failed: %v", err)
		if err == nil {
			err = repo.ErrIntegrity
		}
		return out, err
	}
	if err := snapshot.Recheck(ctx); err != nil {
		out.Status, out.Reason = cancelledStatus(err), err.Error()
		return out, err
	}
	out.Set, out.Status, out.Reason = saved, topic.GenerationReady, ""
	return out, nil
}

func generationError(result GenerationResult) error {
	if result.Status == topic.GenerationCancelled {
		return context.Canceled
	}
	switch result.Reason {
	case ErrModel.Error():
		return ErrModel
	case ErrBudget.Error():
		return ErrBudget
	default:
		return ErrOutput
	}
}
