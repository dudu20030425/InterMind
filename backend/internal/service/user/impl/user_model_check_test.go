package impl

import (
	apperrors "ai-eino-interview-agent/internal/errors"
	"errors"
	"testing"

	"gorm.io/gorm"
)

func TestDefaultUserModelMissingErrorClassification(t *testing.T) {
	for _, err := range []error{
		apperrors.NewNotFoundError("DefaultUserModel"),
		gorm.ErrRecordNotFound,
	} {
		if !isMissingDefaultUserModel(err) {
			t.Fatalf("missing default model was not classified: %v", err)
		}
	}
	if isMissingDefaultUserModel(errors.New("database unavailable")) {
		t.Fatal("generic database error was misclassified as a missing default model")
	}
}
