package interviewpersist

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
)

var ErrExecutionFailed = errors.New("persisted execution failed")

func errorInfo(code ErrorCode) (string, string) {
	switch code {
	case ContextCanceled:
		return "canceled", "Execution canceled"
	case DeadlineExceeded:
		return "deadline", "Execution deadline exceeded"
	case AllAssessmentsFailed:
		return "aggregate", "Both assessment roles failed"
	case ExecutionFailed:
		return "execution", "Execution failed"
	}
	return "", ""
}
func validStage(s ErrorStage) bool {
	return s == StageQuality || s == StageFact || s == StageAssessment || s == StageRouter || s == StageInterviewer || s == StageWorkflow
}
func sentinelCode(err error) ErrorCode {
	// No Error(), custom Is(), or unbounded errors.Is traversal is invoked.
	if reflect.TypeOf(err).Comparable() {
		switch err {
		case context.Canceled:
			return ContextCanceled
		case context.DeadlineExceeded:
			return DeadlineExceeded
		case feedback.ErrAllAssessmentsFailed:
			return AllAssessmentsFailed
		}
	}
	return ExecutionFailed
}

// CaptureError preserves only bounded standard Unwrap chains and known sentinel
// identities. Unknown types receive a fixed safe category; text is never copied.
// User-defined Unwrap methods are expected to terminate, like Go error contracts.
func CaptureError(err error, stage ErrorStage) *ErrorDTO {
	if err == nil {
		return nil
	}
	if !validStage(stage) {
		stage = StageWorkflow
	}
	remaining := MaxErrorNodes
	var walk func(error, int) *ErrorDTO
	walk = func(e error, depth int) *ErrorDTO {
		if e == nil || remaining == 0 || depth > MaxErrorDepth {
			return nil
		}
		remaining--
		code := sentinelCode(e)
		x := &ErrorDTO{Code: code, Stage: stage, Causes: []ErrorDTO{}}
		if depth == MaxErrorDepth {
			x.Category, x.SafeMessage = errorInfo(code)
			return x
		}
		var children []error
		if u, ok := e.(interface{ Unwrap() []error }); ok {
			children = u.Unwrap()
		} else if u, ok := e.(interface{ Unwrap() error }); ok {
			children = []error{u.Unwrap()}
		}
		for _, c := range children {
			if remaining == 0 {
				break
			}
			if child := walk(c, depth+1); child != nil {
				x.Causes = append(x.Causes, *child)
			}
		}
		// Preserve a wrapped sentinel at the root too. Aggregate takes precedence
		// over its role causes; cancellation of the parent is supplied separately.
		if code == ExecutionFailed {
			for _, c := range x.Causes {
				if c.Code == AllAssessmentsFailed {
					code = c.Code
					break
				}
			}
			if code == ExecutionFailed {
				for _, c := range x.Causes {
					if c.Code == ContextCanceled || c.Code == DeadlineExceeded {
						code = c.Code
						break
					}
				}
			}
		}
		x.Code = code
		x.Category, x.SafeMessage = errorInfo(code)
		return x
	}
	return walk(err, 1)
}

func validateError(x *ErrorDTO) error {
	count := 0
	var visit func(*ErrorDTO, int) error
	visit = func(e *ErrorDTO, depth int) error {
		if e == nil {
			return nil
		}
		count++
		if depth > MaxErrorDepth || count > MaxErrorNodes {
			return fmt.Errorf("error chain limit")
		}
		category, message := errorInfo(e.Code)
		if category == "" || !validStage(e.Stage) || e.Category != category || e.SafeMessage != message || e.Retryable || e.Causes == nil {
			return fmt.Errorf("invalid safe error protocol")
		}
		for i := range e.Causes {
			if err := visit(&e.Causes[i], depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return visit(x, 1)
}

// RestoreError does not reconstruct SDK concrete types or their raw messages.
func RestoreError(x *ErrorDTO) (error, error) {
	if err := validateError(x); err != nil {
		return nil, err
	}
	var restore func(*ErrorDTO) error
	restore = func(e *ErrorDTO) error {
		if e == nil {
			return nil
		}
		base := ErrExecutionFailed
		switch e.Code {
		case ContextCanceled:
			base = context.Canceled
		case DeadlineExceeded:
			base = context.DeadlineExceeded
		case AllAssessmentsFailed:
			base = feedback.ErrAllAssessmentsFailed
		}
		list := []error{base}
		for i := range e.Causes {
			list = append(list, restore(&e.Causes[i]))
		}
		return errors.Join(list...)
	}
	return restore(x), nil
}

func hasCode(e *ErrorDTO, code ErrorCode) bool {
	if e == nil {
		return false
	}
	if e.Code == code {
		return true
	}
	for i := range e.Causes {
		if hasCode(&e.Causes[i], code) {
			return true
		}
	}
	return false
}
