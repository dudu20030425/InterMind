package interviewpersistence

import (
	"context"
	"errors"
	"testing"
)

func TestPersistenceStageErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		name      string
		err       error
		wantStage string
		wantCode  string
	}{
		{"version_conflict", ErrVersionConflict, "transaction", "version_conflict"},
		{"storage", ErrStorage, "transaction", "storage_error"},
		{"commit_unknown", ErrCommitUnknown, "transaction", "commit_unknown"},
		{"validation", ErrInvalid, "transaction", "validation_rejected"},
		{"canceled", context.Canceled, "transaction", "context_canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wrapped := wrapPersistenceStage(tc.err, "transaction", transactionFailureCode(tc.err))
			stage, code, ok := PersistenceFailure(wrapped)
			if !ok || stage != tc.wantStage || code != tc.wantCode {
				t.Fatalf("stage=%q code=%q ok=%t want=%q/%q", stage, code, ok, tc.wantStage, tc.wantCode)
			}
			if !errors.Is(wrapped, tc.err) {
				t.Fatal("stage wrapper lost the original error identity")
			}
		})
	}
}

func TestPersistenceStageWrapperPreservesInnerPreciseCode(t *testing.T) {
	inner := wrapPersistenceStage(ErrInvalid, "precondition", "hybrid_detail_invalid")
	outer := wrapPersistenceStage(inner, "transaction", "validation_rejected")
	stage, code, ok := PersistenceFailure(outer)
	if !ok || stage != "precondition" || code != "hybrid_detail_invalid" {
		t.Fatalf("stage=%q code=%q ok=%t", stage, code, ok)
	}
	if !errors.Is(outer, ErrInvalid) {
		t.Fatal("inner sentinel was lost")
	}
}

func TestCommitHybridEvaluationInvalidDetailsIsPrecondition(t *testing.T) {
	r := &MySQL{}
	_, err := r.CommitHybridEvaluation(
		context.Background(),
		OwnerKey{},
		CommandMeta{},
		HybridEvaluationCommand{Details: []byte(`{}`)},
	)
	stage, code, ok := PersistenceFailure(err)
	if !ok || stage != "precondition" || code != "hybrid_detail_invalid" || !errors.Is(err, ErrInvalid) {
		t.Fatalf("stage=%q code=%q ok=%t err=%v", stage, code, ok, err)
	}
}
