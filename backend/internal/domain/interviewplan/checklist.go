package interviewplan

import (
	"fmt"

	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

// CoverageFromChecklist maps one question-local Checklist result to the
// question's already-bound topic CoverageKey. Extension points never create a
// completeness gap. One required point (or any not fully covered) remains
// partial rather than overstating whole-target coverage.
func CoverageFromChecklist(basis QuestionBasis, checklist intervieweval.ChecklistAssessment, answer string) ([]CoverageObservation, error) {
	if basis.Validate() != nil || basis.Publication == nil || basis.Publication.Validate(basis) != nil {
		return nil, ErrQuestionBasisInvalid
	}
	if basis.SourceMode == NeutralNoMatch || basis.SourceMode == ProjectEvidenceUnused {
		return nil, nil
	}
	pointIDs := make([]string, 0, len(basis.AssessmentPoints))
	for _, point := range basis.AssessmentPoints {
		pointIDs = append(pointIDs, point.PointID)
	}
	if err := checklist.Validate(answer, pointIDs); err != nil {
		return nil, fmt.Errorf("checklist answer provenance: %w", err)
	}
	items := map[string]intervieweval.ChecklistItem{}
	for _, item := range checklist.Items {
		items[item.PointID] = item
	}
	required, covered, partial, uncertain := 0, 0, 0, 0
	for _, point := range basis.AssessmentPoints {
		if point.Importance != PointRequired {
			continue
		}
		required++
		switch items[point.PointID].CoverageStatus {
		case intervieweval.ChecklistCovered:
			covered++
		case intervieweval.ChecklistPartial:
			partial++
		case intervieweval.ChecklistUncertain:
			uncertain++
		}
	}
	status := CoverageAsked
	switch {
	case required == 0:
		return nil, nil
	case covered+partial == 0 && uncertain == 0:
		return nil, nil
	case covered+partial == 0:
		status = CoverageUncertain
	case covered == required && basis.SourceIntent == General:
		status = CoverageSufficient
	default:
		// The current contract cannot prove whole-project-target coverage from a
		// question-local Checklist, even when every required point is covered.
		status = CoveragePartial
	}
	return []CoverageObservation{{Key: basis.QuestionPlan.CoverageKey, Status: status}}, nil
}

func CorrectnessFromFact(fact intervieweval.FactAssessment) AnswerCorrectness {
	if len(fact.Claims) == 0 {
		return CorrectnessNotAssessed
	}
	unknown := false
	for _, claim := range fact.Claims {
		if claim.Verdict == intervieweval.VerdictIncorrect {
			return CorrectnessIncorrect
		}
		if claim.Verdict == intervieweval.VerdictUnknown {
			unknown = true
		}
	}
	if unknown {
		return CorrectnessNotAssessed
	}
	return CorrectnessCorrect
}
