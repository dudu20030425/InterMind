package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"context"
	"sort"
)

type EvidenceSelectionReason string

const (
	EvidenceAccepted       EvidenceSelectionReason = "accepted"
	EvidenceEmptySearch    EvidenceSelectionReason = "empty_search"
	EvidenceBelowThreshold EvidenceSelectionReason = "below_threshold"
)

type EvidenceSelectionSummary struct {
	PolicyVersion       string                  `json:"policy_version"`
	MinScore            float64                 `json:"min_score"`
	RawCount            int                     `json:"raw_count"`
	KeptCount           int                     `json:"kept_count"`
	BelowThresholdCount int                     `json:"below_threshold_count"`
	Reason              EvidenceSelectionReason `json:"reason"`
}
type EvidenceSelectionResult struct {
	Result  domain.RetrievalResult   `json:"result"`
	Summary EvidenceSelectionSummary `json:"summary"`
}

// Select always runs Knowledge Service, including SourceRegistry, before any
// threshold comparison. Context and all lower-layer failures produce zero data
// and no success summary. No second retrieval or TopK expansion is performed.
func (s *EvidenceSelector) Select(ctx context.Context, p access.Principal, request domain.RetrievalRequest) (EvidenceSelectionResult, error) {
	var zero EvidenceSelectionResult
	if err := contextError(ctx); err != nil {
		return zero, err
	}
	if s == nil || s.service == nil {
		return zero, ErrConfig
	}
	raw, err := s.service.Retrieve(ctx, p, request)
	if contextErr := contextError(ctx); contextErr != nil {
		return zero, contextErr
	}
	if err != nil {
		return zero, err
	} // actual Service already sanitizes backend errors
	return selectValidatedEvidence(ctx, raw, request, s.policy)
}

func copySelectedEvidence(e domain.Evidence) domain.Evidence {
	if e.Score != nil {
		score := *e.Score
		e.Score = &score
	}
	if e.Document.TechnicalApplicability.Versions != nil {
		e.Document.TechnicalApplicability.Versions = append([]string{}, e.Document.TechnicalApplicability.Versions...)
	}
	return e
}

// Private post-validation algorithm, NOT a trusted-evidence ingestion API.
// Its only production caller is Select after the real Service returns success.
// Domain validation alone cannot authenticate an externally supplied Evidence.
func selectValidatedEvidence(ctx context.Context, raw domain.RetrievalResult, request domain.RetrievalRequest, p evidencePolicySnapshot) (EvidenceSelectionResult, error) {
	var zero EvidenceSelectionResult
	if err := contextError(ctx); err != nil {
		return zero, err
	}
	// Validate ALL rows before discarding even one low-score row.
	if raw.ValidateFor(request) != nil {
		return zero, ErrEvidenceSelection
	}
	result := domain.RetrievalResult{Status: domain.RetrievalNoMatch, Evidence: make([]domain.Evidence, 0, len(raw.Evidence))}
	for _, e := range raw.Evidence {
		if err := contextError(ctx); err != nil {
			return zero, err
		}
		// SDK float32 scores have already been widened to float64. Compare the
		// exact values without epsilon, rounding, clamp or normalization.
		if *e.Score >= p.minScore {
			result.Evidence = append(result.Evidence, copySelectedEvidence(e))
		}
	}
	sort.Slice(result.Evidence, func(i, j int) bool {
		a, b := result.Evidence[i], result.Evidence[j]
		if *a.Score != *b.Score {
			return *a.Score > *b.Score
		}
		return a.Chunk.ChunkID < b.Chunk.ChunkID
	})
	summary := EvidenceSelectionSummary{PolicyVersion: p.version, MinScore: p.minScore, RawCount: len(raw.Evidence), KeptCount: len(result.Evidence), BelowThresholdCount: len(raw.Evidence) - len(result.Evidence), Reason: EvidenceEmptySearch}
	if len(result.Evidence) > 0 {
		result.Status = domain.RetrievalMatched
		summary.Reason = EvidenceAccepted
	} else if len(raw.Evidence) > 0 {
		summary.Reason = EvidenceBelowThreshold
	}
	if result.ValidateFor(request) != nil {
		return zero, ErrEvidenceSelection
	}
	if err := contextError(ctx); err != nil {
		return zero, err
	}
	return EvidenceSelectionResult{result, summary}, nil
}
