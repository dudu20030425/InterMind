package interviewpersistence

import (
	"fmt"
	"reflect"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	"ai-eino-interview-agent/internal/model"
)

// The proof is persisted in the immutable original Prepare request, not copied
// from a snapshot or a transient caller assertion. No Model/SQL field is needed.
func preparedAssociation(j commandJournal, index int32) (*string, error) {
	var proof *string
	found := false
	for _, c := range j.Commands {
		if c.Kind != "prepare" {
			continue
		}
		r, err := readBody[storedRequest]([]byte(c.Request))
		if err != nil {
			return nil, err
		}
		if r.SchemaVersion != CommandSchemaVersion {
			return nil, ErrUnsupportedProtocol
		}
		v, err := readBody[prepareRequest](r.Body)
		if err != nil {
			return nil, err
		}
		if v.QuestionIndex != index {
			continue
		}
		if found {
			return nil, ErrCorruptState
		}
		found = true
		proof = v.AssociationEventID
	}
	if !found {
		return nil, ErrCorruptState
	}
	return proof, nil
}

// Reconstruct the historical state before preparation. Looking only at the
// current snapshot would reject a valid old challenge after a later correction,
// or accept a proof whose budget/target was invalid at the time of preparation.
func preparationState(l *LoadedSession, version uint64) (interviewstate.State, error) {
	s, err := interviewstate.New(l.Snapshot.Scope.SessionID, l.Snapshot.TotalLimit, l.Snapshot.DefaultFollowUpLimit)
	if err != nil {
		return s, ErrCorruptState
	}
	for _, dto := range l.Events {
		if dto.AppliedVersion > version {
			break
		}
		event, ok := l.State.Events[dto.EventID]
		if !ok {
			return s, ErrCorruptState
		}
		s, err = interviewstate.Apply(s, event)
		if err != nil {
			return s, ErrCorruptState
		}
	}
	return s, nil
}
func targetProof(q model.InterviewQuestionPublication, a p.AssessmentDTO, l *LoadedSession, proof *string) error {
	if q.TargetErrorID == "" {
		if proof != nil || q.Strategy == string(strategy.Corrective) {
			return ErrCorruptState
		}
		return nil
	}
	if q.Strategy != string(strategy.Corrective) && q.Strategy != string(strategy.Clarification) {
		return ErrCorruptState
	}
	record, ok := l.State.Errors[q.TargetErrorID]
	if !ok || record.SessionID != q.SessionID || record.TopicID != q.TopicID || a.SelectedFactIndex == nil {
		return ErrCorruptState
	}
	index := *a.SelectedFactIndex
	if a.Fact.Status != feedback.Succeeded || a.Fact.Value == nil || index < 0 || index >= len(a.Fact.Value.Claims) {
		return ErrCorruptState
	}
	if record.FirstQuestion == a.Input.Current.QuestionIndex {
		if proof != nil || q.Strategy != string(strategy.Corrective) || q.TargetErrorID != interviewstate.ErrorID(q.SessionID, record.FirstQuestion, index) {
			return ErrCorruptState
		}
		for _, binding := range l.Snapshot.ErrorSources {
			if binding.ErrorID == record.ID && binding.Source.RunID == a.RunID && binding.Source.FactIndex == index {
				return nil
			}
		}
		return ErrCorruptState
	}
	if record.FirstQuestion >= a.Input.Current.QuestionIndex || proof == nil || !validID(*proof, 256) {
		return ErrCorruptState
	}
	for _, e := range l.Events {
		if e.EventID != *proof {
			continue
		}
		published, ok := l.State.Questions[e.QuestionIndex]
		if !ok || published.TargetErrorID != record.ID || published.TopicID != record.TopicID || e.Scope != a.Scope || e.Scope != l.Snapshot.Scope || e.TopicID != record.TopicID || e.TargetErrorID != record.ID || e.QuestionIndex != a.Input.Current.QuestionIndex || e.Source == nil || e.Source.RunID != a.RunID || e.Source.FactIndex != index || e.Fact == nil || !reflect.DeepEqual(*e.Fact, a.Fact.Value.Claims[index]) || e.AnswerRef == nil || *e.AnswerRef != a.Input.Current || e.EventSeq == 0 || e.EventSeq > l.Snapshot.LastEventSeq || e.AppliedVersion == 0 || e.AppliedVersion > q.BaseVersion {
			return ErrCorruptState
		}
		if q.Strategy == string(strategy.Corrective) {
			if (e.Kind != interviewstate.StillIncorrect && e.Kind != interviewstate.PartlyCorrected) || e.Fact.Verdict != intervieweval.VerdictIncorrect || (e.Fact.Severity != intervieweval.SeverityE2 && e.Fact.Severity != intervieweval.SeverityE3) {
				return ErrCorruptState
			}
		} else if e.Kind != interviewstate.Unconfirmed || e.Fact.Verdict != intervieweval.VerdictUnknown || e.Fact.Severity != intervieweval.SeverityNone {
			return ErrCorruptState
		}
		return nil
	}
	return ErrCorruptState
}
func preparationAllowed(q model.InterviewQuestionPublication, a p.AssessmentDTO, l *LoadedSession) error {
	state, err := preparationState(l, q.BaseVersion)
	if err != nil {
		return err
	}
	if q.QuestionIndex != state.Published+1 {
		return ErrCorruptState
	}
	if !q.Initial {
		budget, err := state.Budget()
		if err != nil || state.Published != a.Input.Current.QuestionIndex || a.Decision == nil || a.Decision.Budget != budget {
			return ErrCorruptState
		}
	}
	id := fmt.Sprintf("prepare-audit:%d", q.QuestionIndex)
	for {
		if _, exists := state.Events[id]; !exists {
			break
		}
		id += "_"
	}
	_, err = interviewstate.Apply(state, interviewstate.Event{ID: id, SessionID: q.SessionID, TopicID: q.TopicID, Kind: interviewstate.QuestionPublished, QuestionIndex: q.QuestionIndex, TargetErrorID: q.TargetErrorID, Strategy: strategy.Strategy(q.Strategy), Reason: "historical preparation validation only"})
	if err != nil {
		return ErrCorruptState
	}
	return nil
}

func hasObservationMetadata(item EventPayload) bool {
	return item.ObservationRun != nil || item.ObservationQuestion != nil || item.UnconfirmedReason != "" || item.ObservationError != nil
}

// Shared by write validation and command-ledger recovery. Verification failure
// is deliberately excluded: it uses VerificationFailed/FailureRun instead.
func noFactObservation(item EventPayload, current uint64, l *LoadedSession) error {
	if item.Kind != interviewstate.Unconfirmed || item.Fact != nil || item.AnswerRef != nil || item.SourceRun != nil || item.SourceFactIndex != nil || item.FailureRun != nil || item.ObservationRun == nil || item.ObservationQuestion == nil {
		return ErrInvalid
	}
	a, err := resolveRunRef(item.ObservationRun, current, l)
	if err != nil || !usable(a) || a.Fact.Status != feedback.Succeeded || a.Fact.Value == nil || a.Fact.Error != nil || a.Scope != l.Snapshot.Scope || a.Input.Current != *item.ObservationQuestion || a.Input.Current.QuestionIndex != item.QuestionIndex {
		return ErrInvalid
	}
	canonical := false
	for _, pin := range l.Sources.CanonicalRuns {
		if pin.RunID == a.RunID {
			actual, err := p.Pin(a)
			canonical = err == nil && pin == actual
		}
	}
	if !canonical {
		return ErrInvalid
	}
	question, ok := l.State.Questions[item.QuestionIndex]
	record, exists := l.State.Errors[item.TargetErrorID]
	if !ok || !exists || question.TargetErrorID != record.ID || question.TopicID != item.TopicID || record.TopicID != item.TopicID || record.SessionID != a.Scope.SessionID || record.FirstQuestion >= item.QuestionIndex {
		return ErrInvalid
	}
	if _, err = p.ResolveInput(a.Scope, a.Input, l.Sources); err != nil {
		return ErrInvalid
	}
	switch item.UnconfirmedReason {
	case NoCheckableClaims:
		if a.Fact.Value.Status != intervieweval.FactStatusNoCheckableClaims || len(a.Fact.Value.Claims) != 0 || item.ObservationError != nil {
			return ErrInvalid
		}
	case NoAssociatedFact:
		if a.Fact.Value.Status != intervieweval.FactStatusCompleted || len(a.Fact.Value.Claims) == 0 || item.ObservationError != nil {
			return ErrInvalid
		}
	case AssociationFailed:
		if item.ObservationError == nil || item.ObservationError.Stage != p.StageWorkflow {
			return ErrInvalid
		}
		if _, err = p.RestoreError(item.ObservationError); err != nil {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	return nil
}
