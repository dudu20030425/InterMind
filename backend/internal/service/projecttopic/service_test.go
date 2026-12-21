package projecttopic

import (
	"context"
	"errors"
	"testing"

	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
	repo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
)

type countingTopicStore struct {
	get, save int
}

func (s *countingTopicStore) GetTopicSet(context.Context, p.Scope, string) (topic.TopicSet, error) {
	s.get++
	return topic.TopicSet{}, repo.ErrNotFound
}

func (s *countingTopicStore) SaveTopicSet(context.Context, topic.TopicSet) error {
	s.save++
	return nil
}

func TestServiceProfileMismatchPrecedesSnapshotAndSideEffects(t *testing.T) {
	store := &countingTopicStore{}
	modelImpl := &fixtureTopicModel{content: validTopicJSON}
	generatorProfile := topic.DefaultProfile("generator-profile")
	generator, _ := NewGenerator(modelImpl, GeneratorConfig{Profile: generatorProfile, MaxMessageBytes: 32 * 1024})
	service, _ := NewService(store, generator, DefaultServiceConfig())
	result, err := service.Ensure(context.Background(), rag.Snapshot{}, topic.DefaultProfile("request-profile"))
	if !errors.Is(err, ErrProfileMismatch) || result.Status != topic.GenerationFailed {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if modelImpl.calls != 0 || store.get != 0 || store.save != 0 {
		t.Fatalf("side effects: model=%d get=%d save=%d", modelImpl.calls, store.get, store.save)
	}
}
