package knowledge

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"fmt"
)

// Registration is trusted server configuration, never a query/LLM parameter.
// One complete scope owns one distinct (Database, Collection) pair, including
// disabled entries. Names are case-sensitive and are never normalized.
type Registration struct {
	Scope      domain.KnowledgeScope
	Enabled    bool
	Database   string
	Collection string
}

// Registry exposes no unauthenticated physical lookup or mutation API.
type Registry struct {
	records map[domain.KnowledgeScope]Registration
}

// physicalName is the v1 application allowlist, not server-side validation:
// ASCII [A-Za-z_][A-Za-z0-9_]{0,254}. No expression, path or quoted name.
func physicalName(s string) bool {
	if len(s) == 0 || len(s) > 255 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_'
		if !letter && !(i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func NewRegistry(entries []Registration) (*Registry, error) {
	r := &Registry{records: make(map[domain.KnowledgeScope]Registration, len(entries))}
	targets := make(map[[2]string]struct{}, len(entries))
	for i, e := range entries {
		if e.Scope.Validate() != nil || !physicalName(e.Database) || !physicalName(e.Collection) {
			return nil, fmt.Errorf("%w: entry[%d] invalid scope or physical name", ErrInvalidConfig, i)
		}
		if _, exists := r.records[e.Scope]; exists {
			return nil, fmt.Errorf("%w: entry[%d] duplicate scope", ErrInvalidConfig, i)
		}
		target := [2]string{e.Database, e.Collection}
		if _, exists := targets[target]; exists {
			return nil, fmt.Errorf("%w: entry[%d] physical target already assigned", ErrInvalidConfig, i)
		}
		r.records[e.Scope] = e // all fields are values, with no caller-owned maps/slices
		targets[target] = struct{}{}
	}
	return r, nil
}

func snapshot(r *Registry) (Registry, error) {
	if r == nil || r.records == nil {
		return Registry{}, ErrInvalidConfig
	}
	copy := Registry{records: make(map[domain.KnowledgeScope]Registration, len(r.records))}
	for k, v := range r.records {
		copy.records[k] = v
	}
	return copy, nil
}
