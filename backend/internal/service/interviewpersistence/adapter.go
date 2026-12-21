package interviewpersistence

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"unicode/utf8"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

func copyValue[T any](v T) (T, error) {
	var zero T
	if !validStrings(reflect.ValueOf(v), 0) {
		return zero, ErrInvalid
	}
	b, err := json.Marshal(v)
	if err != nil {
		return zero, ErrInvalid
	}
	var out T
	if json.Unmarshal(b, &out) != nil {
		return zero, ErrInvalid
	}
	return out, nil
}

func validStrings(v reflect.Value, depth int) bool {
	if depth > 64 {
		return false
	}
	if v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return true
		}
		return validStrings(v.Elem(), depth+1)
	}
	switch v.Kind() {
	case reflect.String:
		return utf8.ValidString(v.String()) && len(v.String()) <= p.MaxStringBytes
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if !validStrings(v.Field(i), depth+1) {
				return false
			}
		}
	case reflect.Slice:
		for i := 0; i < v.Len(); i++ {
			if !validStrings(v.Index(i), depth+1) {
				return false
			}
		}
	case reflect.Map:
		it := v.MapRange()
		for it.Next() {
			if !validStrings(it.Key(), depth+1) || !validStrings(it.Value(), depth+1) {
				return false
			}
		}
	}
	return true
}
func absent(v any) bool {
	if v == nil {
		return true
	}
	x := reflect.ValueOf(v)
	switch x.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Func, reflect.Map, reflect.Slice:
		return x.IsNil()
	}
	return false
}
func validID(s string, max int) bool {
	_, err := p.TextHash(s)
	return err == nil && strings.TrimSpace(s) != "" && len(s) <= max
}
func validOwner(k repo.OwnerKey) bool {
	return k.UserID > 0 && k.ReportID > 0 && validID(k.SessionID, 128)
}
func rootCode(e *p.ErrorDTO, code p.ErrorCode) bool { return e != nil && e.Code == code }
func restoredError(e *p.ErrorDTO) error {
	x, err := p.RestoreError(e)
	if err != nil {
		return ErrInvalid
	}
	return x
}
func role[T any](r feedback.RoleResult[T], stage p.ErrorStage) (p.RoleDTO[T], error) {
	x := p.RoleDTO[T]{Status: r.Status, Value: r.Value, Error: p.CaptureError(r.Err, stage)}
	switch r.Status {
	case feedback.Succeeded:
		if r.Value == nil || r.Err != nil {
			return x, ErrInvalid
		}
	case feedback.Failed, feedback.NotStarted, feedback.Canceled:
		if r.Value != nil || r.Err == nil {
			return x, ErrInvalid
		}
		if r.Status == feedback.Canceled && !rootCode(x.Error, p.ContextCanceled) && !rootCode(x.Error, p.DeadlineExceeded) {
			return x, ErrInvalid
		}
	default:
		return x, ErrInvalid
	}
	return x, nil
}

// adapt constructs only an unallocated repository payload. No synthetic RunID
// is passed to FromWorkflow/Decode. Final DTO validation uses the real DB ID.
func adapt(ctx context.Context, input intervieweval.AssessmentInput, refs p.InputDTO, attempt string, base uint64, budget strategy.Budget, r interviewworkflow.Result, callErr error, eligible ...[]int) (repo.AssessmentPayload, *Draft, error) {
	var zero repo.AssessmentPayload
	if (r.Err == nil) != (callErr == nil) || !reflect.DeepEqual(p.CaptureError(r.Err, p.StageWorkflow), p.CaptureError(callErr, p.StageWorkflow)) {
		return zero, nil, adaptFailure(errAdaptInput, ErrInvalid)
	}
	parallel := r.Assessment
	a, err := assessmentPayload(input, refs, attempt, parallel, callErr)
	if err != nil {
		return zero, nil, adaptFailure(errAdaptAssessment, err)
	}
	if r.Decision.Status != "" {
		if parallel.Err != nil {
			return zero, nil, adaptFailure(errAdaptConsistency, ErrInvalid)
		}
		actual, err := strategy.Route(context.Background(), strategy.Request{Input: input, Assessment: parallel, Budget: budget})
		if len(eligible) > 0 {
			actual, err = strategy.RouteHybrid(context.Background(), strategy.Request{
				Input: input, Assessment: parallel, Budget: budget, FactRouting: r.FactRouting,
			}, eligible[0])
		}
		if err != nil || !reflect.DeepEqual(actual, r.Decision) {
			return zero, nil, adaptFailure(errAdaptRoute, ErrInvalid)
		}
		a.Decision = &p.DecisionDTO{BaseVersion: base, Budget: budget, Decision: r.Decision}
		a.SelectedFactIndex = r.Decision.FactIndex
	}
	if callErr != nil && r.Question != nil {
		return zero, nil, adaptFailure(errAdaptConsistency, ErrInvalid)
	}
	if a.Decision != nil && a.Decision.Decision.Status == strategy.Stop && r.Question != nil {
		return zero, nil, adaptFailure(errAdaptConsistency, ErrInvalid)
	}
	var draft *Draft
	switch {
	case rootCode(a.WorkflowError, p.ContextCanceled):
		a.WorkflowStatus = p.WorkflowCanceled
	case rootCode(a.WorkflowError, p.DeadlineExceeded):
		a.WorkflowStatus = p.WorkflowDeadline
	case a.WorkflowError != nil && a.Error != nil:
		a.WorkflowStatus = p.WorkflowAssessmentFailed
	case a.WorkflowError != nil && a.Decision == nil:
		a.WorkflowStatus = p.RoutingFailed
	case a.WorkflowError != nil:
		a.WorkflowStatus = p.InterviewerFailed
	case a.Decision != nil && a.Decision.Decision.Status == strategy.Stop:
		a.WorkflowStatus = p.Stopped
	case a.Decision != nil && a.Decision.Decision.Status == strategy.Generate && r.Question != nil:
		if !validID(r.Question.QuestionText, 65535) {
			return zero, nil, adaptFailure(errAdaptQuestion, ErrInvalid)
		}
		hash, err := p.TextHash(r.Question.QuestionText)
		if err != nil {
			return zero, nil, adaptFailure(errAdaptQuestion, err)
		}
		a.GeneratedQuestionHash = &hash
		a.WorkflowStatus = p.Generated
		draft = &Draft{QuestionIndex: input.QuestionIndex + 1, QuestionText: r.Question.QuestionText, Strategy: a.Decision.Decision.Strategy}
	default:
		return zero, nil, adaptFailure(errAdaptState, ErrInvalid)
	}
	// A late parent cancellation blocks generation. Persisting the terminal
	// audit later requires the caller to supply a fresh, bounded Resume context.
	if err := ctx.Err(); err != nil {
		a.WorkflowError = p.CaptureError(err, p.StageWorkflow)
		if err == context.DeadlineExceeded {
			a.WorkflowStatus = p.WorkflowDeadline
		} else {
			a.WorkflowStatus = p.WorkflowCanceled
		}
		a.GeneratedQuestionHash = nil
		draft = nil
	}
	a, err = copyValue(a)
	if err != nil {
		return zero, nil, adaptFailure(errAdaptProjection, err)
	}
	return a, draft, nil
}

// assessmentPayload validates the completed evaluation before an optional
// generation phase. Its preview has no WorkflowStatus and is never persisted.
func assessmentPayload(input intervieweval.AssessmentInput, refs p.InputDTO, attempt string, parallel feedback.ParallelAssessment, callErr error) (repo.AssessmentPayload, error) {
	var zero repo.AssessmentPayload
	// Existing workflow Run returns an empty Assessment only before evaluation.
	// Record explicit not-started roles with errors, never successful zero values.
	if parallel.QuestionIndex == 0 && parallel.Quality.Status == "" && parallel.Fact.Status == "" && parallel.Quality.Value == nil && parallel.Fact.Value == nil && parallel.Err == nil && callErr != nil {
		parallel = feedback.ParallelAssessment{QuestionIndex: input.QuestionIndex, Quality: feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.NotStarted, Err: callErr}, Fact: feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.NotStarted, Err: callErr}, Err: callErr}
	}
	if parallel.QuestionIndex != input.QuestionIndex || (parallel.Err != nil && callErr == nil) {
		return zero, ErrInvalid
	}
	q, err := role(parallel.Quality, p.StageQuality)
	if err != nil {
		return zero, err
	}
	f, err := role(parallel.Fact, p.StageFact)
	if err != nil {
		return zero, err
	}
	if q.Value != nil {
		x := *q.Value
		if x.Validate() != nil {
			return zero, ErrInvalid
		}
		x.Strengths = append([]string{}, x.Strengths...)
		x.Deficiencies = append([]string{}, x.Deficiencies...)
		x.FollowUpTopics = append([]string{}, x.FollowUpTopics...)
		q.Value = &x
	}
	if f.Value != nil {
		x := *f.Value
		if x.Validate(input.Answer) != nil {
			return zero, ErrInvalid
		}
		x.Claims = append([]intervieweval.FactCheckResult{}, x.Claims...)
		f.Value = &x
	}
	a := repo.AssessmentPayload{SchemaVersion: 1, AttemptID: attempt, Input: refs, Quality: q, Fact: f, Error: p.CaptureError(parallel.Err, p.StageAssessment), WorkflowError: p.CaptureError(callErr, p.StageWorkflow)}
	switch {
	case rootCode(a.Error, p.ContextCanceled):
		a.Status = p.AssessmentCanceled
	case rootCode(a.Error, p.DeadlineExceeded):
		a.Status = p.AssessmentDeadline
	case a.Error != nil:
		if q.Status == feedback.NotStarted && f.Status == feedback.NotStarted {
			a.Status = p.PreflightFailed
		} else {
			a.Status = p.AssessmentFailed
		}
	case q.Status == feedback.Succeeded && f.Status == feedback.Succeeded:
		a.Status = p.FullSuccess
	case (q.Status == feedback.Succeeded && f.Status == feedback.Failed) || (q.Status == feedback.Failed && f.Status == feedback.Succeeded):
		a.Status = p.PartialSuccess
	case parallel.Degraded && q.Status == feedback.Failed && f.Status == feedback.Failed:
		a.Status = p.AssessmentDegraded
	default:
		return zero, ErrInvalid
	}
	return a, nil
}
