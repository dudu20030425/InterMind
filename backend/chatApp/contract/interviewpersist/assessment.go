package interviewpersist

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

func validScope(s Scope) error {
	if s.UserID == 0 || s.ReportID == 0 || strings.TrimSpace(s.SessionID) == "" || len(s.SessionID) > 128 {
		return fmt.Errorf("invalid owner scope")
	}
	return nil
}
func validBudget(b strategy.Budget) error {
	if b.FollowUpsUsed < 0 || b.MaxFollowUps < 0 || b.RemainingQuestions < 0 || b.FollowUpsUsed > b.MaxFollowUps {
		return fmt.Errorf("invalid budget")
	}
	return nil
}
func validateRef(r DialogueRef) error {
	if r.DialogueID == 0 || r.QuestionIndex <= 0 || !validHash(r.QuestionHash) || !validHash(r.AnswerHash) {
		return fmt.Errorf("invalid dialogue reference")
	}
	return nil
}
func validateInput(in InputDTO) error {
	if in.SchemaVersion != SchemaV1 || strings.TrimSpace(in.Domain) == "" || strings.TrimSpace(in.Difficulty) == "" {
		return fmt.Errorf("invalid input DTO")
	}
	if err := validateRef(in.Current); err != nil {
		return err
	}
	for _, r := range in.History {
		if err := validateRef(r); err != nil {
			return err
		}
	}
	return nil
}
func validateRole[T any](r RoleDTO[T], stage ErrorStage) error {
	if err := validateError(r.Error); err != nil {
		return err
	}
	if r.Error != nil && r.Error.Stage != stage {
		return fmt.Errorf("role error stage mismatch")
	}
	switch r.Status {
	case feedback.Succeeded:
		if r.Value == nil || r.Error != nil {
			return fmt.Errorf("invalid successful role")
		}
	case feedback.Failed, feedback.Canceled, feedback.NotStarted:
		if r.Value != nil || r.Error == nil {
			return fmt.Errorf("failed/unfinished role requires error and no value")
		}
	default:
		return fmt.Errorf("invalid role status")
	}
	if r.Status == feedback.Canceled && !hasCode(r.Error, ContextCanceled) && !hasCode(r.Error, DeadlineExceeded) {
		return fmt.Errorf("canceled role lacks known cancellation")
	}
	return nil
}
func assessmentStatus(q, f feedback.ExecutionStatus, e *ErrorDTO) (AssessmentStatus, error) {
	if e != nil && e.Code == ContextCanceled {
		return AssessmentCanceled, nil
	}
	if e != nil && e.Code == DeadlineExceeded {
		return AssessmentDeadline, nil
	}
	if e != nil {
		if q == feedback.NotStarted && f == feedback.NotStarted {
			return PreflightFailed, nil
		}
		if q != feedback.Succeeded && f != feedback.Succeeded && hasCode(e, AllAssessmentsFailed) {
			return AssessmentFailed, nil
		}
		// A post-execution aggregate validation failure is still failure, never
		// promoted to success just because two role values happen to be present.
		return AssessmentFailed, nil
	}
	if q == feedback.Succeeded && f == feedback.Succeeded {
		return FullSuccess, nil
	}
	if (q == feedback.Succeeded && f == feedback.Failed) || (q == feedback.Failed && f == feedback.Succeeded) {
		return PartialSuccess, nil
	}
	if q == feedback.Failed && f == feedback.Failed {
		return AssessmentDegraded, nil
	}
	return "", fmt.Errorf("missing overall execution failure")
}

func validateAssessmentLocal(a AssessmentDTO) error {
	if a.SchemaVersion != SchemaV1 || a.RunID == 0 || strings.TrimSpace(a.AttemptID) == "" || len(a.AttemptID) > 128 {
		return fmt.Errorf("invalid assessment identity/version")
	}
	if err := validScope(a.Scope); err != nil {
		return err
	}
	if err := validateInput(a.Input); err != nil {
		return err
	}
	if err := validateRole(a.Quality, StageQuality); err != nil {
		return err
	}
	if err := validateRole(a.Fact, StageFact); err != nil {
		return err
	}
	if err := validateError(a.Error); err != nil {
		return err
	}
	if err := validateError(a.WorkflowError); err != nil {
		return err
	}
	if a.Error != nil && a.Error.Stage != StageAssessment {
		return fmt.Errorf("assessment error stage mismatch")
	}
	want, err := assessmentStatus(a.Quality.Status, a.Fact.Status, a.Error)
	if err != nil || want != a.Status {
		return fmt.Errorf("inconsistent overall assessment")
	}
	if a.Quality.Value != nil {
		if err := a.Quality.Value.Validate(); err != nil {
			return fmt.Errorf("invalid quality value")
		}
	}
	if a.Fact.Value != nil {
		if err := validateFactShape(*a.Fact.Value); err != nil {
			return err
		}
	}
	if a.Decision == nil && a.SelectedFactIndex != nil {
		return fmt.Errorf("fact selection without decision")
	}
	if a.Decision != nil {
		if a.Error != nil {
			return fmt.Errorf("decision after failed assessment")
		}
		if err := validBudget(a.Decision.Budget); err != nil {
			return err
		}
		if !reflect.DeepEqual(a.SelectedFactIndex, a.Decision.Decision.FactIndex) {
			return fmt.Errorf("selected fact does not match decision")
		}
		if err := validateDecisionShape(a.Decision.Decision); err != nil {
			return err
		}
		if i := a.SelectedFactIndex; i != nil {
			if a.Fact.Value == nil || *i < 0 || *i >= len(a.Fact.Value.Claims) {
				return fmt.Errorf("selected fact out of range")
			}
		}
	}
	if a.GeneratedQuestionHash != nil && !validHash(*a.GeneratedQuestionHash) {
		return fmt.Errorf("invalid generated question hash")
	}
	if a.WorkflowStatus != Generated && a.GeneratedQuestionHash != nil {
		return fmt.Errorf("question hash on unsuccessful generation")
	}
	switch a.WorkflowStatus {
	case NotRun:
		if a.WorkflowError != nil || a.Decision != nil {
			return fmt.Errorf("not-run workflow carries later results")
		}
	case Stopped:
		if a.WorkflowError != nil || a.Decision == nil || a.Decision.Decision.Status != strategy.Stop {
			return fmt.Errorf("invalid stopped workflow")
		}
	case Generated:
		if a.WorkflowError != nil || a.Decision == nil || a.Decision.Decision.Status != strategy.Generate || a.GeneratedQuestionHash == nil {
			return fmt.Errorf("invalid generated workflow")
		}
	case InterviewerFailed:
		if a.WorkflowError == nil || a.Decision == nil || a.Decision.Decision.Status != strategy.Generate {
			return fmt.Errorf("invalid interviewer failure")
		}
	case RoutingFailed:
		if a.WorkflowError == nil || a.Decision != nil || a.Error != nil {
			return fmt.Errorf("invalid routing failure")
		}
	case WorkflowAssessmentFailed:
		if a.WorkflowError == nil || a.Error == nil || a.Decision != nil {
			return fmt.Errorf("invalid workflow assessment failure")
		}
	case WorkflowCanceled:
		if !hasCode(a.WorkflowError, ContextCanceled) {
			return fmt.Errorf("invalid canceled workflow")
		}
	case WorkflowDeadline:
		if !hasCode(a.WorkflowError, DeadlineExceeded) {
			return fmt.Errorf("invalid deadline workflow")
		}
	default:
		return fmt.Errorf("invalid workflow status")
	}
	return nil
}
func validateFactShape(f intervieweval.FactAssessment) error {
	if (f.Status == intervieweval.FactStatusCompleted && len(f.Claims) == 0) || (f.Status == intervieweval.FactStatusNoCheckableClaims && len(f.Claims) != 0) {
		return fmt.Errorf("fact status/claims mismatch")
	}
	if f.Status != intervieweval.FactStatusCompleted && f.Status != intervieweval.FactStatusNoCheckableClaims {
		return fmt.Errorf("invalid fact status")
	}
	for _, c := range f.Claims {
		if err := c.Validate(c.Quote); err != nil {
			return fmt.Errorf("invalid fact value")
		}
	}
	return nil
}
func validateDecisionShape(d strategy.Decision) error {
	if strings.TrimSpace(d.Reason) == "" {
		return fmt.Errorf("missing decision reason")
	}
	if d.Status == strategy.Stop {
		if d.CanGenerate || d.Strategy != "" || d.FactIndex != nil || d.ReasonCode != strategy.QuestionsExhausted {
			return fmt.Errorf("invalid stop decision")
		}
	} else if d.Status == strategy.Generate {
		if !d.CanGenerate || !isStrategy(d.Strategy) {
			return fmt.Errorf("invalid generate decision")
		}
	} else {
		return fmt.Errorf("invalid decision status")
	}
	return nil
}

func roleFrom[T any](r feedback.RoleResult[T], stage ErrorStage) RoleDTO[T] {
	return RoleDTO[T]{Status: r.Status, Value: r.Value, Error: CaptureError(r.Err, stage)}
}
func roleTo[T any](r RoleDTO[T]) feedback.RoleResult[T] {
	e, _ := RestoreError(r.Error)
	return feedback.RoleResult[T]{Status: r.Status, Value: r.Value, Err: e}
}
func asParallel(a AssessmentDTO) feedback.ParallelAssessment {
	e, _ := RestoreError(a.Error)
	return feedback.ParallelAssessment{
		QuestionIndex: a.Input.Current.QuestionIndex, Quality: roleTo(a.Quality), Fact: roleTo(a.Fact),
		Degraded: a.Status == AssessmentDegraded, Err: e,
	}
}

// FromParallel requires the resolved canonical input to validate quotes. It owns
// returned lists/pointers and does not retain caller-owned role values.
func FromParallel(scope Scope, runID uint64, attemptID string, input InputDTO, p feedback.ParallelAssessment, sources SourceData) (AssessmentDTO, error) {
	var zero AssessmentDTO
	if p.QuestionIndex != input.Current.QuestionIndex {
		return zero, fmt.Errorf("assessment question mismatch")
	}
	a := AssessmentDTO{SchemaVersion: SchemaV1, Scope: scope, RunID: runID, AttemptID: attemptID, Input: input, Quality: roleFrom(p.Quality, StageQuality), Fact: roleFrom(p.Fact, StageFact), Error: CaptureError(p.Err, StageAssessment), WorkflowStatus: NotRun}
	var err error
	a.Status, err = assessmentStatus(a.Quality.Status, a.Fact.Status, a.Error)
	if err != nil {
		return zero, err
	}
	// Existing business validators allow nil lists. The persistence contract uses
	// [] for lists and null only for pointers; normalize only these input lists.
	if a.Quality.Value != nil {
		q := *a.Quality.Value
		q.Strengths = append([]string{}, q.Strengths...)
		q.Deficiencies = append([]string{}, q.Deficiencies...)
		q.FollowUpTopics = append([]string{}, q.FollowUpTopics...)
		a.Quality.Value = &q
	}
	if a.Fact.Value != nil {
		f := *a.Fact.Value
		f.Claims = append([]intervieweval.FactCheckResult{}, f.Claims...)
		a.Fact.Value = &f
	}
	b, err := Marshal(a)
	if err != nil {
		return zero, err
	}
	a, err = Decode[AssessmentDTO](b)
	if err != nil {
		return zero, err
	}
	if err = ValidateAssessment(a, sources); err != nil {
		return zero, err
	}
	return a, nil
}

// FromWorkflow stores the budget actually used and its base version. It never
// substitutes the current state budget for the historical decision context.
func FromWorkflow(scope Scope, runID uint64, attemptID string, input InputDTO, baseVersion uint64, budget strategy.Budget, r interviewworkflow.Result, sources SourceData) (AssessmentDTO, error) {
	var zero AssessmentDTO
	a, err := FromParallel(scope, runID, attemptID, input, r.Assessment, sources)
	if err != nil {
		return zero, err
	}
	if r.Decision.Status != "" {
		a.Decision = &DecisionDTO{BaseVersion: baseVersion, Budget: budget, Decision: r.Decision}
		a.SelectedFactIndex = r.Decision.FactIndex
	}
	a.WorkflowError = CaptureError(r.Err, StageWorkflow)
	switch {
	case a.WorkflowError != nil && a.WorkflowError.Code == ContextCanceled:
		a.WorkflowStatus = WorkflowCanceled
	case a.WorkflowError != nil && a.WorkflowError.Code == DeadlineExceeded:
		a.WorkflowStatus = WorkflowDeadline
	case r.Err != nil && a.Error != nil:
		a.WorkflowStatus = WorkflowAssessmentFailed
	case r.Err != nil && a.Decision == nil:
		a.WorkflowStatus = RoutingFailed
	case r.Err != nil:
		a.WorkflowStatus = InterviewerFailed
	case a.Decision != nil && a.Decision.Decision.Status == strategy.Stop:
		a.WorkflowStatus = Stopped
	case r.Question != nil && strings.TrimSpace(r.Question.QuestionText) != "":
		h, e := TextHash(r.Question.QuestionText)
		if e != nil {
			return zero, e
		}
		a.GeneratedQuestionHash = &h
		a.WorkflowStatus = Generated
	default:
		return zero, fmt.Errorf("workflow has no explicit terminal outcome")
	}
	if r.Question != nil && r.Err != nil {
		return zero, fmt.Errorf("failed workflow contains generated question")
	}
	b, err := Marshal(a)
	if err != nil {
		return zero, err
	}
	a, err = Decode[AssessmentDTO](b)
	if err != nil {
		return zero, err
	}
	if err = ValidateAssessment(a, sources); err != nil {
		return zero, err
	}
	return a, nil
}

// ToParallel restores safe error identities and returns owned successful values.
func ToParallel(a AssessmentDTO, sources SourceData) (feedback.ParallelAssessment, error) {
	if err := ValidateAssessment(a, sources); err != nil {
		return feedback.ParallelAssessment{}, err
	}
	b, err := Marshal(a)
	if err != nil {
		return feedback.ParallelAssessment{}, err
	}
	copy, err := Decode[AssessmentDTO](b)
	if err != nil {
		return feedback.ParallelAssessment{}, err
	}
	return asParallel(copy), nil
}

func ValidateAssessment(a AssessmentDTO, sources SourceData) error {
	if a.SchemaVersion == HybridAssessmentV2 {
		return validateHybridAssessment(a, sources)
	}
	if _, err := Marshal(a); err != nil {
		return err
	}
	input, err := ResolveInput(a.Scope, a.Input, sources)
	if err != nil {
		return err
	}
	if a.Fact.Value != nil {
		if err = a.Fact.Value.Validate(input.Answer); err != nil {
			return fmt.Errorf("fact does not match canonical answer")
		}
	}
	if a.Decision != nil {
		d, err := strategy.Route(context.Background(), strategy.Request{Input: input, Assessment: asParallel(a), Budget: a.Decision.Budget})
		if err != nil {
			return fmt.Errorf("invalid historical routing input")
		}
		if !reflect.DeepEqual(d, a.Decision.Decision) {
			return fmt.Errorf("historical decision does not match saved budget and assessment")
		}
	}
	return nil
}
