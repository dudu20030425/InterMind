package intervieweval

import (
	"fmt"
	"strings"
)

type ChecklistCoverageStatus string

const (
	ChecklistCovered   ChecklistCoverageStatus = "covered"
	ChecklistPartial   ChecklistCoverageStatus = "partial"
	ChecklistMissing   ChecklistCoverageStatus = "missing"
	ChecklistUncertain ChecklistCoverageStatus = "uncertain"
	// ChecklistNotEvaluated is server-generated when the model omits an item or
	// returns an item that fails independent provenance validation.
	ChecklistNotEvaluated ChecklistCoverageStatus = "not_evaluated"
)

func (s ChecklistCoverageStatus) Valid() bool {
	switch s {
	case ChecklistCovered, ChecklistPartial, ChecklistMissing, ChecklistUncertain, ChecklistNotEvaluated:
		return true
	default:
		return false
	}
}

type ChecklistItem struct {
	PointID        string                  `json:"point_id"`
	CoverageStatus ChecklistCoverageStatus `json:"coverage_status"`
	AnswerQuote    string                  `json:"answer_quote"`
	Reason         string                  `json:"reason"`
}

// Opt2QualityAssessment preserves the existing Quality protocol as a nested
// value while adding the Opt2-only Checklist output.
type Opt2QualityAssessment struct {
	Quality   QualityAssessment `json:"quality"`
	Checklist []ChecklistItem   `json:"checklist"`
}

// Validate checks structural integrity and quote provenance. It does not judge
// whether the semantic coverage classification is correct.
func (a ChecklistAssessment) Validate(answer string, pointIDs []string) error {
	if a.Items == nil {
		return fmt.Errorf("checklist: must be an array")
	}
	expected := map[string]bool{}
	for _, id := range pointIDs {
		expected[id] = true
	}
	if len(a.Items) != len(expected) {
		return fmt.Errorf("checklist: got %d items, want %d", len(a.Items), len(expected))
	}
	seen := map[string]bool{}
	for i, item := range a.Items {
		if !expected[item.PointID] {
			return fmt.Errorf("checklist[%d]: unknown point_id", i)
		}
		if seen[item.PointID] {
			return fmt.Errorf("checklist[%d]: duplicate point_id", i)
		}
		seen[item.PointID] = true
		if !item.CoverageStatus.Valid() {
			return fmt.Errorf("checklist[%d]: invalid coverage_status", i)
		}
		if strings.TrimSpace(item.Reason) == "" || len(item.Reason) > 1024 {
			return fmt.Errorf("checklist[%d]: reason is required and bounded", i)
		}
		switch item.CoverageStatus {
		case ChecklistCovered, ChecklistPartial:
			if strings.TrimSpace(item.AnswerQuote) == "" || !strings.Contains(answer, item.AnswerQuote) {
				return fmt.Errorf("checklist[%d]: answer_quote must occur verbatim in the current answer", i)
			}
		case ChecklistMissing:
			if item.AnswerQuote != "" {
				return fmt.Errorf("checklist[%d]: missing requires an empty answer_quote", i)
			}
		case ChecklistNotEvaluated:
			if item.AnswerQuote != "" {
				return fmt.Errorf("checklist[%d]: not_evaluated requires an empty answer_quote", i)
			}
		case ChecklistUncertain:
			if item.AnswerQuote != "" && !strings.Contains(answer, item.AnswerQuote) {
				return fmt.Errorf("checklist[%d]: answer_quote must occur verbatim in the current answer", i)
			}
		}
	}
	return nil
}

type ChecklistAssessment struct {
	Items []ChecklistItem `json:"checklist"`
}

// ChecklistBasis is the minimal confirmed-question projection needed by the
// Quality/Checklist evaluator. It contains no evidence source text.
type ChecklistPoint struct {
	PointID                string   `json:"point_id"`
	Description            string   `json:"description"`
	Kind                   string   `json:"kind"`
	Importance             string   `json:"importance"`
	EvaluationCriteria     string   `json:"evaluation_criteria"`
	AcceptableAlternatives []string `json:"acceptable_alternatives"`
}

type ChecklistBasis struct {
	UserID             uint64           `json:"user_id"`
	ReportID           uint64           `json:"report_id"`
	SessionID          string           `json:"session_id"`
	QuestionIndex      int32            `json:"question_index"`
	QuestionText       string           `json:"question_text"`
	QuestionHash       string           `json:"question_hash"`
	CoverageKey        string           `json:"coverage_key"`
	PublicationID      uint64           `json:"publication_id"`
	PublicationEventID string           `json:"publication_event_id"`
	Points             []ChecklistPoint `json:"assessment_points"`
}

func (b ChecklistBasis) Validate() error {
	if b.UserID == 0 || b.ReportID == 0 || strings.TrimSpace(b.SessionID) == "" ||
		b.QuestionIndex < 1 || strings.TrimSpace(b.QuestionText) == "" || strings.TrimSpace(b.QuestionHash) == "" ||
		strings.TrimSpace(b.CoverageKey) == "" || b.PublicationID == 0 || strings.TrimSpace(b.PublicationEventID) == "" ||
		b.Points == nil || len(b.Points) == 0 {
		return fmt.Errorf("checklist basis: invalid confirmed question identity")
	}
	for i, point := range b.Points {
		if strings.TrimSpace(point.PointID) == "" || strings.TrimSpace(point.Description) == "" ||
			strings.TrimSpace(point.EvaluationCriteria) == "" || point.AcceptableAlternatives == nil {
			return fmt.Errorf("checklist basis: invalid assessment point %d", i)
		}
	}
	return nil
}

func (a Opt2QualityAssessment) Validate(answer string, pointIDs []string) error {
	if err := a.Quality.Validate(); err != nil {
		return fmt.Errorf("quality: %w", err)
	}
	return (ChecklistAssessment{Items: a.Checklist}).Validate(answer, pointIDs)
}
