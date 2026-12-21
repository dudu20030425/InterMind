package indexing

import (
	"errors"
	"testing"

	p "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/infrastructure/localembedding"
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
)

func TestLocalProductionWorkerRejectsUnverifiedDependencies(t *testing.T) {
	for _, candidate := range []*privateindex.LocalProduction{nil, {}} {
		w, err := NewLocalProduction(nil, &localembedding.LocalOllama{}, candidate, DefaultConfig())
		if w != nil || !errors.Is(err, p.ErrProductionIndexDisabled) {
			t.Fatalf("unverified runtime enabled: %v", err)
		}
	}
}
