package interviewpersistence

import (
	"context"
	"errors"
	"strings"

	"ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	d "ai-eino-interview-agent/internal/domain/coderag"
	project "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/perfdiag"
	persistrepo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

// degradableBothAssessmentFailure permits the existing safe new-topic fallback
// only when both roles failed for model-output/evidence reasons. Identity,
// fixed-version, persistence, recovery and cancellation failures stay fatal.
func degradableBothAssessmentFailure(parallel feedback.ParallelAssessment, err error) bool {
	if err == nil || parallel.Quality.Success() || parallel.Fact.Success() ||
		!errors.Is(err, feedback.ErrAllAssessmentsFailed) {
		return false
	}
	return degradableRoleFailure(parallel.Quality.Err) && degradableRoleFailure(parallel.Fact.Err)
}

func degradableRoleFailure(err error) bool {
	if err == nil || errors.Is(err, feedback.ErrAllAssessmentsFailed) {
		return false
	}
	for _, severe := range []error{
		context.Canceled, context.DeadlineExceeded,
		ErrInvalid, ErrAlreadyAssessed, ErrRecoveryRequired, ErrTargetUnsupported,
		ErrStage4QuestionBinding,
		errAdaptInput, errAdaptAssessment, errAdaptRoute, errAdaptConsistency,
		errAdaptQuestion, errAdaptContext, errAdaptProjection, errAdaptState,
		errEventsFor, errHybridV1Encode, errHybridV2Encode,
		fact.ErrVerificationBinding, fact.ErrVerificationTask, fact.ErrVerificationDependency,
		fact.ErrVerificationNoTasks, fact.ErrVerificationPanic,
		d.ErrAuthorization, d.ErrIntegrity, d.ErrRequest, project.ErrInvalid,
		persistrepo.ErrInvalid, persistrepo.ErrOwnership, persistrepo.ErrNotFound,
		persistrepo.ErrVersionConflict, persistrepo.ErrIdempotencyConflict,
		persistrepo.ErrCorruptState, persistrepo.ErrNotReady, persistrepo.ErrClosed,
		persistrepo.ErrPublicationUncertain, persistrepo.ErrStorage, persistrepo.ErrCommitUnknown,
		persistrepo.ErrUnsupportedProtocol,
	} {
		if errors.Is(err, severe) {
			return false
		}
	}
	code := strings.ToLower(perfdiag.DiagnosticCode(err))
	for _, marker := range []string{
		"canceled", "deadline", "authorization", "ownership", "integrity",
		"binding", "persistence", "corrupt", "storage", "commit_unknown",
	} {
		if strings.Contains(code, marker) {
			return false
		}
	}
	return true
}
