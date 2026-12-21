package interviewpersistence

import (
	"context"
	"errors"
)

// StageError attaches a stable, non-sensitive persistence stage and code to
// an existing error. Error() delegates to the wrapped cause; callers must not
// log arbitrary error text.
type StageError struct {
	Stage string
	Code  string
	Err   error
}

func (e *StageError) Error() string {
	if e == nil || e.Err == nil {
		return "persistence failure"
	}
	return e.Err.Error()
}

func (e *StageError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *StageError) PersistenceStage() (string, string) {
	if e == nil {
		return "", ""
	}
	return e.Stage, e.Code
}

// PersistenceFailure returns the first stable stage/code attached to err.
func PersistenceFailure(err error) (stage, code string, ok bool) {
	var carrier interface {
		PersistenceStage() (string, string)
	}
	if errors.As(err, &carrier) {
		stage, code = carrier.PersistenceStage()
		return stage, code, stage != "" || code != ""
	}
	return "", "", false
}

func wrapPersistenceStage(err error, stage, code string) error {
	if err == nil {
		return nil
	}
	if _, _, ok := PersistenceFailure(err); ok {
		return err
	}
	return &StageError{Stage: stage, Code: code, Err: err}
}

func transactionFailureCode(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "context_canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "context_deadline_exceeded"
	case errors.Is(err, ErrVersionConflict):
		return "version_conflict"
	case errors.Is(err, ErrIdempotencyConflict):
		return "duplicate_command"
	case errors.Is(err, ErrPublicationUncertain):
		return "publication_uncertain"
	case errors.Is(err, ErrOwnership):
		return "ownership_error"
	case errors.Is(err, ErrClosed):
		return "session_closed"
	case errors.Is(err, ErrCorruptState):
		return "corrupt_state"
	case errors.Is(err, ErrStorage):
		return "storage_error"
	case errors.Is(err, ErrCommitUnknown):
		return "commit_unknown"
	case errors.Is(err, ErrNotFound):
		return "not_found"
	case errors.Is(err, ErrInvalid):
		return "validation_rejected"
	default:
		return "transaction_rejected"
	}
}
