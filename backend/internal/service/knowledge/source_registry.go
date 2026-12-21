package knowledge

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"fmt"
	"strings"
	"unicode/utf8"
)

type sourceKey struct {
	scope domain.KnowledgeScope
	id    string
}

// SourceRegistry is a fixed trusted snapshot. It neither authenticates approval
// administrators nor observes live revocation. SourceID is one logical document
// within a scope; registration cannot prove that URI/content is genuine.
type SourceRegistry struct {
	bases   Registry
	records map[sourceKey]domain.SourceRecord
}

func NewSourceRegistry(bases *Registry, sources []domain.SourceRecord) (*SourceRegistry, error) {
	b, err := snapshot(bases)
	if err != nil {
		return nil, err
	}
	r := &SourceRegistry{bases: b, records: make(map[sourceKey]domain.SourceRecord, len(sources))}
	for i, s := range sources {
		if s.Validate() != nil {
			return nil, fmt.Errorf("%w: source[%d] invalid record", ErrInvalidConfig, i)
		}
		if _, exists := b.records[s.Scope]; !exists {
			return nil, fmt.Errorf("%w: source[%d] unregistered scope", ErrInvalidConfig, i)
		}
		k := sourceKey{s.Scope, s.SourceID}
		if _, exists := r.records[k]; exists {
			return nil, fmt.Errorf("%w: source[%d] duplicate identity", ErrInvalidConfig, i)
		}
		r.records[k] = s
	}
	return r, nil
}

// Lookup checks authorization before looking up the source. Pending/revoked
// records are visible only within an authorized scope, not eligible evidence.
func (r *SourceRegistry) Lookup(p Principal, scope domain.KnowledgeScope, sourceID string) (domain.SourceRecord, error) {
	var bases *Registry
	if r != nil {
		bases = &r.bases
	}
	if err := Authorize(p, scope, bases); err != nil {
		return domain.SourceRecord{}, err
	}
	if r.records == nil {
		return domain.SourceRecord{}, ErrInvalidConfig
	}
	if !utf8.ValidString(sourceID) || strings.TrimSpace(sourceID) == "" {
		return domain.SourceRecord{}, ErrInvalidRequest
	}
	s, exists := r.records[sourceKey{scope, sourceID}]
	if !exists {
		return domain.SourceRecord{}, ErrSourceUnavailable
	}
	return s, nil
}

// CheckCandidate returns only the trusted record after full field equality and
// domain eligibility checks. No Authority/ApprovalStatus/URI/Title is taken
// from chunk metadata, LLM declarations or an AuthorizedRoute supplied by caller.
func (r *SourceRegistry) CheckCandidate(p Principal, scope domain.KnowledgeScope, candidate domain.SourceRecord) (domain.SourceRecord, error) {
	s, err := r.Lookup(p, scope, candidate.SourceID)
	if err != nil {
		return domain.SourceRecord{}, err
	}
	if candidate.Validate() != nil {
		return domain.SourceRecord{}, ErrInvalidRequest
	}
	if candidate != s {
		return domain.SourceRecord{}, ErrSourceMismatch
	}
	if s.ValidateForEvidence() != nil {
		return domain.SourceRecord{}, ErrSourceUnavailable
	}
	return s, nil
}
