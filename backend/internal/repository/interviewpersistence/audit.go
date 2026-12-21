package interviewpersistence

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
)

type storedRequest struct {
	SchemaVersion   uint16          `json:"schema_version"`
	Scope           OwnerKey        `json:"scope"`
	ExpectedVersion uint64          `json:"expected_version"`
	Kind            string          `json:"kind"`
	Body            json.RawMessage `json:"body"`
}

func readBody[T any](b []byte) (T, error) {
	var v T
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&v); err != nil {
		return v, ErrCorruptState
	}
	if d.Decode(new(any)) != io.EOF {
		return v, ErrCorruptState
	}
	return v, nil
}
func payloadFromDTO(a p.AssessmentDTO) AssessmentPayload {
	return AssessmentPayload{SchemaVersion: a.SchemaVersion, AttemptID: a.AttemptID, Input: a.Input, Quality: a.Quality, Fact: a.Fact, Status: a.Status, Error: a.Error, WorkflowStatus: a.WorkflowStatus, WorkflowError: a.WorkflowError, Decision: a.Decision, SelectedFactIndex: a.SelectedFactIndex, GeneratedQuestionHash: a.GeneratedQuestionHash}
}
func commandEvents(c commandRecord, l *LoadedSession) ([]EventPayload, error) {
	r, err := readBody[storedRequest]([]byte(c.Request))
	if err == nil && r.SchemaVersion != requestVersion(c.Kind) {
		return nil, ErrUnsupportedProtocol
	}
	if err != nil || r.Scope != l.Snapshot.Scope || r.Kind != c.Kind {
		return nil, ErrCorruptState
	}
	if c.Receipt.Version > 0 && r.ExpectedVersion != c.Receipt.Version-1 {
		return nil, ErrCorruptState
	}
	items := []EventPayload{}
	switch c.Kind {
	case "create":
		v, e := readBody[CreateCommand](r.Body)
		if e != nil || c.Receipt.Version != 0 || r.ExpectedVersion != 0 || v.CommandID != c.ID || v.TotalLimit != l.State.TotalLimit || v.FollowUpLimit != l.State.DefaultFollowUpLimit {
			return nil, ErrCorruptState
		}
	case "evaluation", "evaluation_hybrid":
		v, e := readBody[EvaluationCommand](r.Body)
		if c.Kind == "evaluation_hybrid" {
			var hybrid hybridRequest
			hybrid, e = readBody[hybridRequest](r.Body)
			v = hybrid.Evaluation
		}
		if e != nil || c.Receipt.RunID == nil {
			return nil, ErrCorruptState
		}
		a, e := findRun(l, *c.Receipt.RunID)
		if e != nil || !reflect.DeepEqual(payloadFromDTO(a), v.Assessment) {
			return nil, ErrCorruptState
		}
		q, e := findPublication(l, a.Input.Current.QuestionIndex)
		if e != nil {
			return nil, ErrCorruptState
		}
		if v.UseForReport && (q.TerminalRunID == nil || *q.TerminalRunID != a.RunID) {
			return nil, ErrCorruptState
		}
		if v.Adopt && (!v.UseForReport || !usable(a) || q.CanonicalRunID == nil || *q.CanonicalRunID != a.RunID) {
			return nil, ErrCorruptState
		}
		items = v.Events
	case "events":
		v, e := readBody[EventsCommand](r.Body)
		if e != nil {
			return nil, e
		}
		items = v.Events
	case "confirm":
		v, e := readBody[ConfirmationCommand](r.Body)
		if e != nil {
			return nil, e
		}
		q, e := findPublication(l, v.QuestionIndex)
		if e != nil || q.PublishedEventID == nil || *q.PublishedEventID != v.EventID || q.ConfirmationBasis == nil || *q.ConfirmationBasis != v.Basis || q.ConfirmationRef == nil || *q.ConfirmationRef != v.Reference || q.DeliveryAttemptID == nil || *q.DeliveryAttemptID != v.AttemptID {
			return nil, ErrCorruptState
		}
		items = []EventPayload{{ID: v.EventID, TopicID: q.TopicID, Kind: interviewstate.QuestionPublished, QuestionIndex: v.QuestionIndex, TargetErrorID: q.TargetErrorID, Strategy: strategy.Strategy(q.Strategy), Reason: v.Reason}}
	case "finalize":
		v, e := readBody[FinalizeCommand](r.Body)
		if e != nil || !l.State.Ended {
			return nil, ErrCorruptState
		}
		_, unanswered, e := terminalBundle(l)
		if e != nil || !reflect.DeepEqual(unanswered, v.Unanswered) {
			return nil, ErrCorruptState
		}
		items = []EventPayload{{ID: v.EndEventID, TopicID: l.State.CurrentTopic, Kind: interviewstate.InterviewEnded, QuestionIndex: l.State.Published, Reason: v.Reason}}
	case "prepare", "delivery":
		// Their immutable identity and projection are checked separately. They
		// cannot own FSM events or a newly allocated assessment RunID.
	default:
		return nil, ErrCorruptState
	}
	if c.Kind != "evaluation" && c.Kind != "evaluation_hybrid" && c.Receipt.RunID != nil {
		return nil, ErrCorruptState
	}
	return items, nil
}
func validateEventCommand(item EventPayload, e p.EventDTO, c commandRecord, l *LoadedSession) error {
	if item.ID != e.EventID || item.TopicID != e.TopicID || item.Kind != e.Kind || item.QuestionIndex != e.QuestionIndex || item.TargetErrorID != e.TargetErrorID || item.Strategy != e.Strategy || item.FactIndex != e.FactIndex || !reflect.DeepEqual(item.Fact, e.Fact) || !reflect.DeepEqual(item.AnswerRef, e.AnswerRef) || item.Reason != e.Reason {
		return ErrCorruptState
	}
	var current uint64
	if c.Receipt.RunID != nil {
		current = *c.Receipt.RunID
	}
	if item.Fact != nil {
		if hasObservationMetadata(item) {
			return ErrCorruptState
		}
		a, err := resolveRunRef(item.SourceRun, current, l)
		if err != nil || !usable(a) || e.Source == nil || e.Source.RunID != a.RunID || item.SourceFactIndex == nil || e.Source.FactIndex != *item.SourceFactIndex || item.FailureRun != nil {
			return ErrCorruptState
		}
	} else {
		if item.Kind == interviewstate.Corrected || item.Kind == interviewstate.PartlyCorrected || item.Kind == interviewstate.StillIncorrect {
			return ErrCorruptState
		}
		if item.SourceRun != nil || item.SourceFactIndex != nil || item.AnswerRef != nil {
			return ErrCorruptState
		}
		if item.Kind == interviewstate.Unconfirmed {
			if err := noFactObservation(item, current, l); err != nil {
				return ErrCorruptState
			}
		} else if hasObservationMetadata(item) {
			return ErrCorruptState
		} else if item.Kind == interviewstate.VerificationFailed {
			a, err := resolveRunRef(item.FailureRun, current, l)
			if err != nil || a.Input.Current.QuestionIndex != item.QuestionIndex || a.Fact.Status == feedback.Succeeded {
				return ErrCorruptState
			}
		} else if item.FailureRun != nil {
			return ErrCorruptState
		}
	}
	return nil
}
func validateCommandLedger(j commandJournal, l *LoadedSession) error {
	runVersions := map[uint64]uint64{}
	for _, c := range j.Commands {
		if c.Receipt.RunID != nil {
			runVersions[*c.Receipt.RunID] = c.Receipt.Version
		}
	}
	for _, c := range j.Commands {
		items, err := commandEvents(c, l)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			if c.Receipt.FirstEventSeq != nil || c.Receipt.LastEventSeq != nil {
				return ErrCorruptState
			}
			continue
		}
		if c.Receipt.FirstEventSeq == nil || c.Receipt.LastEventSeq == nil || uint64(len(items)) != *c.Receipt.LastEventSeq-*c.Receipt.FirstEventSeq+1 {
			return ErrCorruptState
		}
		for i, item := range items {
			seq := *c.Receipt.FirstEventSeq + uint64(i)
			if seq == 0 || seq > uint64(len(l.Events)) {
				return ErrCorruptState
			}
			if err = validateEventCommand(item, l.Events[seq-1], c, l); err != nil {
				return err
			}
			var current uint64
			if c.Receipt.RunID != nil {
				current = *c.Receipt.RunID
			}
			for _, ref := range []*RunRef{item.SourceRun, item.FailureRun, item.ObservationRun} {
				if ref != nil {
					a, err := resolveRunRef(ref, current, l)
					if err != nil {
						return ErrCorruptState
					}
					version, ok := runVersions[a.RunID]
					if !ok || version > l.Events[seq-1].AppliedVersion {
						return ErrCorruptState
					}
				}
			}
		}
	}
	return validatePublicationJournal(j, l)
}

type prepareRequest struct {
	QuestionIndex      int32   `json:"question_index"`
	QuestionHash       string  `json:"question_hash"`
	TopicID            string  `json:"topic_id"`
	Strategy           string  `json:"strategy"`
	TargetErrorID      string  `json:"target_error_id"`
	Initial            bool    `json:"initial"`
	SourceRunID        *uint64 `json:"source_run_id"`
	AssociationEventID *string `json:"association_event_id"`
}

func validatePublicationJournal(j commandJournal, l *LoadedSession) error {
	statuses := map[int32]DeliveryStatus{}
	attempts := map[int32]*string{}
	failures := map[int32]*p.ErrorDTO{}
	for _, c := range j.Commands {
		r, err := readBody[storedRequest]([]byte(c.Request))
		if err != nil {
			return err
		}
		switch c.Kind {
		case "prepare":
			v, e := readBody[prepareRequest](r.Body)
			if e != nil {
				return e
			}
			q, e := findPublication(l, v.QuestionIndex)
			if e != nil {
				return ErrCorruptState
			}
			if _, exists := statuses[v.QuestionIndex]; exists {
				return ErrCorruptState
			}
			if q.BaseVersion != r.ExpectedVersion || q.QuestionHash != v.QuestionHash || q.TopicID != v.TopicID || q.Strategy != v.Strategy || q.TargetErrorID != v.TargetErrorID || q.Initial != v.Initial || !reflect.DeepEqual(q.SourceRunID, v.SourceRunID) {
				return ErrCorruptState
			}
			statuses[v.QuestionIndex] = Prepared
		case "delivery":
			v, e := readBody[DeliveryCommand](r.Body)
			if e != nil {
				return e
			}
			before := statuses[v.QuestionIndex]
			if v.Status == Sending {
				if before != Prepared || attempts[v.QuestionIndex] != nil || v.Error != nil {
					return ErrCorruptState
				}
				id := v.AttemptID
				attempts[v.QuestionIndex] = &id
			} else {
				if before != Sending || (v.Status != Written && v.Status != SendFailed && v.Status != Uncertain) || attempts[v.QuestionIndex] == nil || *attempts[v.QuestionIndex] != v.AttemptID || (v.Status == Written) != (v.Error == nil) {
					return ErrCorruptState
				}
			}
			if _, e = p.RestoreError(v.Error); e != nil {
				return ErrCorruptState
			}
			failures[v.QuestionIndex] = v.Error
			statuses[v.QuestionIndex] = v.Status
		case "confirm":
			v, e := readBody[ConfirmationCommand](r.Body)
			if e != nil || statuses[v.QuestionIndex] != Written || attempts[v.QuestionIndex] == nil || *attempts[v.QuestionIndex] != v.AttemptID {
				return ErrCorruptState
			}
			statuses[v.QuestionIndex] = Confirmed
		case "finalize":
			v, e := readBody[FinalizeCommand](r.Body)
			if e != nil {
				return e
			}
			for index, status := range statuses {
				if index > l.State.Published {
					if !v.AbandonPrepared || (status != Prepared && status != SendFailed) {
						return ErrCorruptState
					}
					statuses[index] = Abandoned
				}
			}
		}
	}
	if len(statuses) != len(l.Publications) {
		return ErrCorruptState
	}
	for _, q := range l.Publications {
		e, err := deliveryError(q.DeliveryErrorJSON)
		if err != nil || statuses[q.QuestionIndex] != DeliveryStatus(q.DeliveryStatus) || !reflect.DeepEqual(attempts[q.QuestionIndex], q.DeliveryAttemptID) || !reflect.DeepEqual(failures[q.QuestionIndex], e) {
			return ErrCorruptState
		}
	}
	return nil
}
