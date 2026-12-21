package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"math"
)

const (
	ErrEvidencePolicy    indexError = "evidence selection: invalid trusted policy"
	ErrEvidenceSelection indexError = "evidence selection: invalid retrieval result"
)

// Policy is trusted initialization data, not a request/LLM parameter. A required
// pointer distinguishes an omitted threshold from the valid explicit value 0.
// Construction snapshots the number; caller mutation cannot change the policy.
type EvidencePolicy struct {
	Version     string
	Profile     EmbeddingProfile
	QueryPolicy string
	MinScore    *float64
}

type EvidenceSelectorConfig struct {
	Retrieval RetrievalConfig
	Model     QueryEmbeddingBinding
	Sources   []domain.SourceRecord
	Policy    EvidencePolicy
}

type evidencePolicySnapshot struct {
	version     string
	profile     EmbeddingProfile
	queryPolicy string
	minScore    float64
}

func snapshotEvidencePolicy(p EvidencePolicy, m QueryEmbeddingBinding) (evidencePolicySnapshot, error) {
	if len(p.Version) > 128 || !fixedRevision(p.Version) || p.Profile.Validate() != nil || p.Profile != m.Profile || p.QueryPolicy != RawQueryV1 || p.QueryPolicy != m.QueryPolicy || p.MinScore == nil {
		return evidencePolicySnapshot{}, ErrEvidencePolicy
	}
	minScore := *p.MinScore
	if math.IsNaN(minScore) || math.IsInf(minScore, 0) || minScore < -1 || minScore > 1 {
		return evidencePolicySnapshot{}, ErrEvidencePolicy
	}
	return evidencePolicySnapshot{p.Version, p.Profile, p.QueryPolicy, minScore}, nil
}

// EvidenceSelector owns the actual validated retrieval composition. It cannot
// be constructed with an arbitrary Evidence list or replacement retrieval func.
type EvidenceSelector struct {
	service *access.Service
	policy  evidencePolicySnapshot
}

func NewEvidenceSelector(c EvidenceSelectorConfig, repo RetrievalRepository, bound BoundSearchClient, approval ApprovalBackend) (*EvidenceSelector, error) {
	p, err := snapshotEvidencePolicy(c.Policy, c.Model)
	if err != nil {
		return nil, err
	}
	backend, err := NewRetrievalBackend(c.Retrieval, repo, c.Model, bound, approval)
	if err != nil {
		return nil, err
	}
	service, err := access.NewService([]access.Registration{c.Retrieval.Registration}, c.Sources, backend)
	if err != nil {
		return nil, ErrConfig
	}
	return &EvidenceSelector{service: service, policy: p}, nil
}
