package fact

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

const (
	MaxAtomicProjectFocusPoints = 8
	MaxProjectAtomicClaims      = 4
	MaxTargetedAtomicClaims     = 2
)

// AtomicFocusPoint is a server-owned summary of one confirmed assessment point.
// It contains no source text and is used only to prioritize project evidence
// extraction; it never grants evidence, verdict or routing authority.
type AtomicFocusPoint struct {
	PointID            string `json:"point_id"`
	Description        string `json:"description"`
	Kind               string `json:"kind"`
	Importance         string `json:"importance"`
	EvaluationCriteria string `json:"evaluation_criteria,omitempty"`
}

type AtomicExtractionFocus struct {
	ProjectGrounded   bool               `json:"project_grounded"`
	Targeted          bool               `json:"targeted,omitempty"`
	CorrectionFocused bool               `json:"correction_focused,omitempty"`
	FocusTarget       string             `json:"focus_target,omitempty"`
	MaxClaims         int                `json:"max_claims,omitempty"`
	TargetName        string             `json:"target_name,omitempty"`
	Objective         string             `json:"objective,omitempty"`
	AssessmentPoints  []AtomicFocusPoint `json:"assessment_points,omitempty"`
}

func (f AtomicExtractionFocus) Validate() error {
	if !f.ProjectGrounded {
		return fmt.Errorf("atomic project focus: project_grounded required")
	}
	for _, field := range []struct {
		name, value string
		max         int
		required    bool
	}{
		{"target_name", f.TargetName, 512, false},
		{"objective", f.Objective, 2048, false},
		{"focus_target", f.FocusTarget, 2048, false},
	} {
		if (field.required && strings.TrimSpace(field.value) == "") ||
			!utf8.ValidString(field.value) || len(field.value) > field.max {
			return fmt.Errorf("atomic project focus: invalid %s", field.name)
		}
	}
	if f.MaxClaims < 0 || f.MaxClaims > MaxProjectAtomicClaims {
		return fmt.Errorf("atomic project focus: invalid max_claims")
	}
	if f.CorrectionFocused && !f.Targeted {
		return fmt.Errorf("atomic project focus: correction_focused requires targeted")
	}
	if f.Targeted && strings.TrimSpace(f.FocusTarget) == "" {
		return fmt.Errorf("atomic project focus: targeted focus requires focus_target")
	}
	if len(f.AssessmentPoints) > MaxAtomicProjectFocusPoints {
		return fmt.Errorf("atomic project focus: assessment point capacity exceeded")
	}
	for i, point := range f.AssessmentPoints {
		if strings.TrimSpace(point.PointID) == "" || strings.TrimSpace(point.Description) == "" ||
			!utf8.ValidString(point.PointID) || !utf8.ValidString(point.Description) ||
			!utf8.ValidString(point.EvaluationCriteria) ||
			len(point.PointID) > 128 || len(point.Description) > 2048 ||
			len(point.EvaluationCriteria) > 2048 {
			return fmt.Errorf("atomic project focus: invalid assessment point %d", i)
		}
	}
	return nil
}

type atomicExtractionInputWithFocus struct {
	intervieweval.AssessmentInput
	ExtractionFocus *AtomicExtractionFocus `json:"extraction_focus,omitempty"`
}

func BuildAtomicExtractionInputWithFocus(
	input intervieweval.AssessmentInput,
	focus *AtomicExtractionFocus,
) ([]byte, error) {
	if focus == nil || !focus.ProjectGrounded {
		return BuildAtomicExtractionInput(input)
	}
	if err := focus.Validate(); err != nil {
		return nil, err
	}
	prepared, err := prepareAtomicExtractionInput(input)
	if err != nil {
		return nil, err
	}
	return marshalAtomicExtractionInput(atomicExtractionInputWithFocus{
		AssessmentInput: prepared, ExtractionFocus: focus,
	})
}
