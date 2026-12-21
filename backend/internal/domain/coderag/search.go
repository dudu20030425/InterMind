// Package coderag defines task intent independently from trusted project identity.
package coderag

import (
	"errors"
	"strings"
	"unicode/utf8"
)

var (
	ErrRequest       = errors.New("invalid code search request")
	ErrAuthorization = errors.New("code search authorization denied")
	ErrIntegrity     = errors.New("code search integrity failure")
	ErrExecution     = errors.New("code search execution failed")
)

type Purpose string

const (
	Question     Purpose = "question"
	Verification Purpose = "verification"
)

type EvidenceRole string

const (
	Definition     EvidenceRole = "definition"
	Implementation EvidenceRole = "implementation"
	Call           EvidenceRole = "call"
	Condition      EvidenceRole = "condition"
	Exception      EvidenceRole = "exception"
	Configuration  EvidenceRole = "configuration"
	Test           EvidenceRole = "test"
)

type SymbolHint struct{ QualifiedName, ShortName, Receiver, Package, File string }
type SearchBudget struct{ VectorHits, KeywordHits, SymbolHits, Seeds, Expanded, Final, SourceBytes int }

func DefaultSearchBudget() SearchBudget { return SearchBudget{12, 12, 8, 8, 16, 8, 16 * 1024} }

// P0 maxima; callers may lower any lane to zero, but must retain an output budget.
// SourceBytes counts original bytes, never tokens. No rerank or retry is enabled.
func (b SearchBudget) Validate() error {
	values := []int{b.VectorHits, b.KeywordHits, b.SymbolHits, b.Seeds, b.Expanded, b.Final, b.SourceBytes}
	max := DefaultSearchBudget()
	limits := []int{max.VectorHits, max.KeywordHits, max.SymbolHits, max.Seeds, max.Expanded, max.Final, max.SourceBytes}
	for i, n := range values {
		if n < 0 || n > limits[i] {
			return ErrRequest
		}
	}
	if b.Final == 0 || b.SourceBytes == 0 {
		return ErrRequest
	}
	return nil
}

type CodeSearchRequest struct {
	QueryID          string
	Purpose          Purpose
	SemanticQuery    string
	Keywords         []string
	Symbols          []SymbolHint
	RequiredEvidence []EvidenceRole
	Objective, Claim string
	PriorEvidenceIDs []string
	Budget           SearchBudget
}

func (r CodeSearchRequest) Validate() error {
	if !text(r.QueryID, 128) || (r.Purpose != Question && r.Purpose != Verification) || r.Budget.Validate() != nil || len(r.Keywords) > 32 || len(r.Symbols) > 16 || len(r.RequiredEvidence) > 7 || len(r.PriorEvidenceIDs) > 32 {
		return ErrRequest
	}
	if r.Purpose == Question && !text(r.Objective, 4096) || r.Purpose == Verification && !text(r.Claim, 4096) {
		return ErrRequest
	}
	if !optional(r.SemanticQuery, 4096) || !optional(r.Objective, 4096) || !optional(r.Claim, 4096) {
		return ErrRequest
	}
	if strings.TrimSpace(r.SemanticQuery) == "" && len(r.Keywords) == 0 && len(r.Symbols) == 0 {
		return ErrRequest
	}
	for _, s := range r.Keywords {
		if !text(s, 256) {
			return ErrRequest
		}
	}
	for _, s := range r.PriorEvidenceIDs {
		if !text(s, 128) {
			return ErrRequest
		}
	}
	for _, s := range r.Symbols {
		if s.QualifiedName == "" && s.ShortName == "" {
			return ErrRequest
		}
		for _, v := range []string{s.QualifiedName, s.ShortName, s.Receiver, s.Package, s.File} {
			if !optional(v, 512) {
				return ErrRequest
			}
		}
	}
	for _, role := range r.RequiredEvidence {
		switch role {
		case Definition, Implementation, Call, Condition, Exception, Configuration, Test:
		default:
			return ErrRequest
		}
	}
	return nil
}
func text(s string, n int) bool {
	return utf8.ValidString(s) && len(s) <= n && strings.TrimSpace(s) != ""
}
func optional(s string, n int) bool { return s == "" || text(s, n) }

type Status string

const (
	Found   Status = "found"
	Partial Status = "partial"
	NoMatch Status = "no_match"
)

// Status describes successful retrieval only. Execution, context and integrity
// failures are Go errors and must never be converted into NoMatch or Partial.
// Partial is reserved for later bounded multi-lane/evidence assembly.
