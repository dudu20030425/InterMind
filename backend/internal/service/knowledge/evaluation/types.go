// Package evaluation is a read-only offline experiment tool. It neither
// imports documents nor approves sources, verifies facts, or chooses a model.
package evaluation

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/indexing"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"unicode/utf8"
)

var (
	ErrDataset    = errors.New("evaluation: invalid dataset or annotation")
	ErrCorpus     = errors.New("evaluation: invalid corpus archive")
	ErrParameters = errors.New("evaluation: invalid experiment parameters")
	ErrPhase      = errors.New("evaluation: calibration/freeze/holdout phase violation")
	ErrIdentity   = errors.New("evaluation: generation or model identity changed")
	ErrPending    = errors.New("evaluation: corpus sources still pending review")
)

// Missing judgments mean UNJUDGED, never non-relevant. Complete requires an
// explicit true/false judgment for every source in Catalog. Sufficiency and
// fact labels are audit data and are never used to manufacture relevance.
type Case struct {
	CaseID             string              `json:"case_id"`
	Query              string              `json:"query"`
	Judgments          map[string]bool     `json:"semantic_relevance_judgments"`
	Complete           bool                `json:"semantic_judgments_complete"`
	Anchors            map[string][]string `json:"evidence_section_anchors"`
	SufficientEvidence *bool               `json:"sufficient_relevant_evidence"`
	FactJudgment       string              `json:"expected_fact_judgment"`
	AnnotationNote     string              `json:"annotation_note"`
}

type DatasetPair struct {
	Catalog        []string                    `json:"source_catalog"`
	Versions       map[string]domain.VersionID `json:"document_versions"`
	Calibration    []Case                      `json:"calibration"`
	Holdout        []Case                      `json:"holdout"`
	PendingSources bool                        `json:"pending_sources"`
}

func (d DatasetPair) Validate() error {
	if len(d.Calibration) == 0 || len(d.Holdout) == 0 || len(d.Calibration) > 128 || len(d.Holdout) > 128 {
		return ErrDataset
	}
	catalog, err := catalogSet(d.Catalog)
	if err != nil {
		return err
	}
	if len(d.Versions) != 0 {
		if len(d.Versions) != len(catalog) {
			return ErrDataset
		}
		for id, v := range d.Versions {
			if !catalog[id] || len(v) != 64 || strings.ToLower(string(v)) != string(v) {
				return ErrDataset
			}
			if _, err := hex.DecodeString(string(v)); err != nil {
				return ErrDataset
			}
		}
	}
	seen := map[string]bool{}
	calQueries := map[string]bool{}
	for split, cases := range [][]Case{d.Calibration, d.Holdout} {
		for _, c := range cases {
			if validateCase(c, catalog) != nil || seen[c.CaseID] {
				return ErrDataset
			}
			seen[c.CaseID] = true
			if split == 0 {
				calQueries[c.Query] = true
			} else if calQueries[c.Query] {
				return ErrDataset
			}
		}
	}
	return nil
}

func catalogSet(ids []string) (map[string]bool, error) {
	if len(ids) == 0 || len(ids) > indexing.MaxGenerationDocuments {
		return nil, ErrDataset
	}
	out := map[string]bool{}
	for _, id := range ids {
		if !text(id, 1024) || out[id] {
			return nil, ErrDataset
		}
		out[id] = true
	}
	return out, nil
}
func validateCase(c Case, catalog map[string]bool) error {
	if !text(c.CaseID, 128) || !text(c.Query, 4096) || c.Complete && len(c.Judgments) != len(catalog) {
		return ErrDataset
	}
	for id := range c.Judgments {
		if !catalog[id] {
			return ErrDataset
		}
	}
	for id, sections := range c.Anchors {
		if !catalog[id] || !c.Judgments[id] || len(sections) > 64 {
			return ErrDataset
		}
		for _, s := range sections {
			if !text(s, 1024) {
				return ErrDataset
			}
		}
	}
	return nil
}

func text(s string, n int) bool {
	return len(s) <= n && utf8.ValidString(s) && strings.TrimSpace(s) != ""
}
func digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func freezeData(d DatasetPair) DatasetPair {
	b, _ := json.Marshal(d)
	var copy DatasetPair
	_ = json.Unmarshal(b, &copy)
	return copy
}
func (d DatasetPair) Digest() string { b, _ := json.Marshal(d); return digest(b) }

type Point struct {
	TopK     int     `json:"top_k"`
	MinScore float64 `json:"min_score"`
}

func (p Point) validate(scope domain.KnowledgeScope) error {
	if (domain.RetrievalRequest{Query: "parameter check", Scope: scope, TopK: p.TopK}).Validate() != nil || math.IsNaN(p.MinScore) || math.IsInf(p.MinScore, 0) || p.MinScore < -1 || p.MinScore > 1 {
		return ErrParameters
	}
	return nil
}
func DefaultGrid() []Point {
	var out []Point
	for _, k := range []int{3, 5, 10} {
		for _, s := range []float64{.2, .4, .5, .6, .7, .8} {
			out = append(out, Point{k, s})
		}
	}
	return out
}

func sectionMatch(actual, anchor string) bool {
	return actual == anchor || strings.HasSuffix(actual, " / "+anchor)
}
