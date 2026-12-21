package project

import (
	"context"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	interviews "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

const projectInterviewTotalQuestions int32 = 20
const projectInterviewFollowUpLimit = 2

type InterviewSessionStore interface {
	CreateOwnedForReport(context.Context, interviews.OwnerKey, interviews.CreateCommand) (interviews.CommitReceipt, error)
}

// ProjectInterviewRuntime is the explicit bridge from the interview entry to
// the existing project resolver and Opt1 state repository.
type ProjectInterviewRuntime struct {
	bindings *InterviewBindingResolver
	sessions InterviewSessionStore
}

func NewProjectInterviewRuntime(bindings *InterviewBindingResolver, sessions InterviewSessionStore) (*ProjectInterviewRuntime, error) {
	if bindings == nil || sessions == nil {
		return nil, ErrUnavailable
	}
	return &ProjectInterviewRuntime{bindings: bindings, sessions: sessions}, nil
}

func (r *ProjectInterviewRuntime) ResolveVersion(
	ctx context.Context,
	ownerID, projectID, versionID uint64,
) (*fv.TrustedProjectBinding, error) {
	if r == nil || r.bindings == nil {
		return nil, ErrUnavailable
	}
	return r.bindings.ResolveVersion(ctx, ownerID, projectID, versionID)
}

func (r *ProjectInterviewRuntime) PersistSession(
	ctx context.Context,
	ownerID, reportID uint64,
	sessionID string,
	binding *fv.TrustedProjectBinding,
) error {
	if r == nil || r.sessions == nil || ownerID == 0 || reportID == 0 || sessionID == "" ||
		binding == nil || binding.OwnerID != ownerID || binding.Validate() != nil {
		return ErrInvalid
	}
	_, err := r.sessions.CreateOwnedForReport(ctx, interviews.OwnerKey{
		UserID: ownerID, ReportID: reportID, SessionID: sessionID,
	}, interviews.CreateCommand{
		CommandID:     "engine:create",
		TotalLimit:    projectInterviewTotalQuestions,
		FollowUpLimit: projectInterviewFollowUpLimit,
		Project:       binding,
	})
	if err != nil {
		return err
	}
	return nil
}
