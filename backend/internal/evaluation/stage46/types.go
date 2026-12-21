// Package stage46 defines offline evaluation data and pure metric helpers.
// It does not execute models or add a production evaluation path.
package stage46

import (
	"encoding/json"
	"fmt"
	"strings"
)

var (
	Categories = map[string]int{
		"project_initial":    8,
		"selection_boundary": 6,
		"corrective":         4,
		"clarification":      4,
		"deepening":          4,
		"new_topic":          2,
		"general":            2,
	}
	Strategies = map[string]bool{
		"NEW_TOPIC": true, "CORRECTIVE": true, "CLARIFICATION": true, "DEEPENING": true,
	}
)

type SourceSnapshot struct {
	ID         string   `json:"id"`
	BaseCommit string   `json:"base_commit"`
	Files      []string `json:"files"`
}

type ReferenceEvidence struct {
	Path   string `json:"path"`
	Symbol string `json:"symbol"`
	Reason string `json:"reason"`
}

type HistoryTurn struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

type EvaluationCase struct {
	CaseID                string              `json:"case_id"`
	Category              string              `json:"category"`
	ProjectRef            *string             `json:"project_ref"`
	SourceIntent          string              `json:"source_intent"`
	Initial               bool                `json:"initial"`
	Domain                string              `json:"domain"`
	Difficulty            string              `json:"difficulty"`
	CompetencyTargets     []string            `json:"competency_targets"`
	Intent                string              `json:"intent"`
	History               []HistoryTurn       `json:"history"`
	CandidateAnswer       string              `json:"candidate_answer"`
	QualityExpectation    string              `json:"quality_expectation"`
	FactExpectation       string              `json:"fact_expectation"`
	AllowedStrategies     []string            `json:"allowed_strategies"`
	AllowedDirections     []string            `json:"allowed_directions"`
	ReferenceEvidence     []ReferenceEvidence `json:"reference_evidence"`
	AcceptableAlternative []string            `json:"acceptable_alternatives"`
	Focus                 []string            `json:"focus"`
}

type Dataset struct {
	Profile        string           `json:"profile"`
	Frozen         bool             `json:"frozen"`
	DatasetSeed    int64            `json:"dataset_seed"`
	SourceSnapshot SourceSnapshot   `json:"source_snapshot"`
	CategoryCounts map[string]int   `json:"category_counts"`
	Cases          []EvaluationCase `json:"cases"`
}

func DecodeDataset(raw []byte) (Dataset, error) {
	var value Dataset
	if err := json.Unmarshal(raw, &value); err != nil {
		return Dataset{}, err
	}
	if err := value.Validate(); err != nil {
		return Dataset{}, err
	}
	return value, nil
}

func (d Dataset) Validate() error {
	if d.Profile != "optimization02-stage4.6-cases-v1" || !d.Frozen || d.DatasetSeed <= 0 ||
		strings.TrimSpace(d.SourceSnapshot.ID) == "" || len(d.SourceSnapshot.Files) == 0 ||
		len(d.Cases) != 30 {
		return fmt.Errorf("stage46 dataset header invalid")
	}
	files := map[string]bool{}
	for _, path := range d.SourceSnapshot.Files {
		if strings.TrimSpace(path) == "" || files[path] {
			return fmt.Errorf("stage46 snapshot file invalid")
		}
		files[path] = true
	}
	counts := map[string]int{}
	ids := map[string]bool{}
	for _, item := range d.Cases {
		if !validCase(item) || ids[item.CaseID] {
			return fmt.Errorf("stage46 case invalid: %s", item.CaseID)
		}
		ids[item.CaseID] = true
		counts[item.Category]++
		for _, ref := range item.ReferenceEvidence {
			if !files[ref.Path] {
				return fmt.Errorf("stage46 case %s references unlisted source %s", item.CaseID, ref.Path)
			}
		}
	}
	for category, want := range Categories {
		if counts[category] != want || d.CategoryCounts[category] != want {
			return fmt.Errorf("stage46 category count %s: got %d want %d", category, counts[category], want)
		}
	}
	return nil
}

func validCase(item EvaluationCase) bool {
	if strings.TrimSpace(item.CaseID) == "" || Categories[item.Category] == 0 ||
		(item.SourceIntent != "project_grounded" && item.SourceIntent != "general") ||
		item.Domain == "" || item.Difficulty == "" || len(item.CompetencyTargets) == 0 ||
		item.Intent == "" || item.CandidateAnswer == "" || len(item.AllowedStrategies) == 0 ||
		len(item.AllowedDirections) == 0 || item.AcceptableAlternative == nil || len(item.Focus) == 0 {
		return false
	}
	for _, strategy := range item.AllowedStrategies {
		if !Strategies[strategy] {
			return false
		}
	}
	if item.SourceIntent == "general" && item.ProjectRef != nil || item.SourceIntent == "project_grounded" && item.ProjectRef == nil {
		return false
	}
	return true
}

type Group struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Entrypoint    string `json:"entrypoint"`
	Retrieval     string `json:"retrieval"`
	Generation    string `json:"generation"`
	Checklist     bool   `json:"checklist"`
	EvidenceFirst bool   `json:"evidence_first"`
}

type ComparisonConfig struct {
	Profile                       string  `json:"profile"`
	ExecutionStage                string  `json:"execution_stage"`
	NormalGenerationOpportunities int     `json:"normal_generation_opportunities"`
	CaseCount                     int     `json:"case_count"`
	Groups                        []Group `json:"groups"`
}

func DecodeComparisonConfig(raw []byte) (ComparisonConfig, error) {
	var value ComparisonConfig
	if err := json.Unmarshal(raw, &value); err != nil {
		return ComparisonConfig{}, err
	}
	if err := value.Validate(); err != nil {
		return ComparisonConfig{}, err
	}
	return value, nil
}

func (c ComparisonConfig) Validate() error {
	if c.Profile != "optimization02-stage4.6-comparison-v1" || c.ExecutionStage != "4.6B_AUTHORIZATION_REQUIRED" ||
		c.CaseCount != 30 || c.NormalGenerationOpportunities != c.CaseCount*len(c.Groups) {
		return fmt.Errorf("stage46 comparison header invalid")
	}
	want := map[string]bool{"A": true, "B": true, "C": true, "D": true}
	for _, group := range c.Groups {
		if !want[group.ID] || group.Name == "" || group.Entrypoint == "" || group.Retrieval == "" || group.Generation == "" {
			return fmt.Errorf("stage46 group invalid")
		}
		delete(want, group.ID)
	}
	if len(want) != 0 {
		return fmt.Errorf("stage46 groups incomplete")
	}
	return nil
}
