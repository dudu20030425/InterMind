package interviewpersistence

import (
	"ai-eino-interview-agent/chatApp/agent_service/fact"
	a "ai-eino-interview-agent/chatApp/agent_service/fact/association"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	"context"
	"reflect"
)

// Details is an optional trusted, read-only lookup of already retained new
// verification details. Missing legacy details never trigger model reconstruction.
type SourceResolver struct {
	Repository repo.Repository
	Details    func(context.Context, p.FactSource) (*fact.VerificationEnvelope, error)
}

func (r SourceResolver) Load(ctx context.Context, owner repo.OwnerKey, version uint64) (repo.LoadedSession, a.HistorySnapshot, error) {
	var h a.HistorySnapshot
	if ctx == nil || r.Repository == nil {
		return repo.LoadedSession{}, h, ErrInvalid
	}
	l, err := r.Repository.LoadOwned(ctx, owner)
	if err != nil {
		return l, h, err
	}
	if l.Snapshot.Scope != owner {
		return l, h, repo.ErrOwnership
	}
	if l.Snapshot.Version != version {
		return l, h, repo.ErrVersionConflict
	}
	restored, err := p.Restore(l.Snapshot, l.Events, l.Sources)
	if err != nil || !reflect.DeepEqual(restored, l.State) {
		return l, h, repo.ErrCorruptState
	}
	h = a.HistorySnapshot{Owner: owner, Version: version, TopicID: l.State.CurrentTopic, PublishedTarget: l.State.Questions[l.State.Published].TargetErrorID, Errors: []a.HistoryErrorSource{}}
	for _, binding := range l.Snapshot.ErrorSources {
		record, ok := l.State.Errors[binding.ErrorID]
		if !ok {
			return l, h, repo.ErrCorruptState
		}
		var run *p.AssessmentDTO
		for i := range l.Sources.Runs {
			if l.Sources.Runs[i].RunID == binding.Source.RunID {
				run = &l.Sources.Runs[i]
			}
		}
		if run == nil || run.Scope != owner || run.Fact.Value == nil || binding.Source.FactIndex < 0 || binding.Source.FactIndex >= len(run.Fact.Value.Claims) || !reflect.DeepEqual(run.Fact.Value.Claims[binding.Source.FactIndex], record.Original) {
			return l, h, repo.ErrCorruptState
		}
		pin, err := p.Pin(*run)
		if err != nil {
			return l, h, repo.ErrCorruptState
		}
		found := false
		for _, x := range l.Sources.CanonicalRuns {
			if x == pin {
				found = true
			}
		}
		if !found {
			return l, h, repo.ErrCorruptState
		}
		input, err := p.ResolveInput(owner, run.Input, l.Sources)
		if err != nil {
			return l, h, repo.ErrCorruptState
		}
		item := a.HistoryErrorSource{Record: record, Source: binding.Source, CanonicalRun: pin, Question: input.Question, Answer: input.Answer, TopicID: record.TopicID, EvidenceStatus: "legacy_unavailable"}
		for _, retained := range l.V2Verifications {
			if retained.RunID == run.RunID {
				item.EvidenceStatus = "independently_verified"
				item.VerificationV2 = &retained.Payload.Envelope
				break
			}
		}
		if item.VerificationV2 == nil && r.Details != nil {
			detail, err := r.Details(ctx, binding.Source)
			if err != nil {
				return l, h, err
			}
			if detail != nil {
				ref := detail.InputRef
				projected, err := fact.ProjectLegacy(*detail, input.Answer)
				if err != nil || ref.Owner.UserID != owner.UserID || ref.Owner.ReportID != owner.ReportID || ref.Owner.SessionID != owner.SessionID || ref.AttemptID != run.AttemptID || ref.DialogueID != run.Input.Current.DialogueID || ref.QuestionIndex != record.FirstQuestion || !reflect.DeepEqual(projected, run.Fact.Value) {
					return l, h, repo.ErrCorruptState
				}
				item.EvidenceStatus, item.Verification = "independently_verified", detail
			}
		}
		h.Errors = append(h.Errors, item)
	}
	return l, h, nil
}
