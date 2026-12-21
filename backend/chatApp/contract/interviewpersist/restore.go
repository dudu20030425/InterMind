package interviewpersist

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"

	"ai-eino-interview-agent/chatApp/contract/interviewstate"
)

func stateSnapshot(scope Scope, version, lastSeq uint64, ledgerHash string, s interviewstate.State, bindings []ErrorSource, canonical []CanonicalRun) SnapshotDTO {
	b, _ := s.Budget()
	x := SnapshotDTO{SchemaVersion: SchemaV1, Scope: scope, Version: version, LastEventSeq: lastSeq, TotalLimit: s.TotalLimit, Published: s.Published, DefaultFollowUpLimit: s.DefaultFollowUpLimit, CurrentTopic: s.CurrentTopic, Ended: s.Ended, Budget: b, Topics: []TopicDTO{}, Questions: []QuestionDTO{}, Errors: []ErrorRecordDTO{}, ErrorSources: append([]ErrorSource{}, bindings...), CanonicalRuns: append([]CanonicalRun{}, canonical...)}
	x.LedgerHash = ledgerHash
	for _, t := range s.Topics {
		x.Topics = append(x.Topics, TopicDTO{ID: t.ID, MaxFollowUps: t.MaxFollowUps, FollowUpsUsed: t.FollowUpsUsed})
	}
	for _, q := range s.Questions {
		x.Questions = append(x.Questions, QuestionDTO{Index: q.Index, TopicID: q.TopicID, TargetErrorID: q.TargetErrorID, Strategy: q.Strategy})
	}
	for _, r := range s.Errors {
		e := ErrorRecordDTO{ID: r.ID, SessionID: r.SessionID, TopicID: r.TopicID, FirstQuestion: r.FirstQuestion, FirstFactIndex: r.FirstFactIndex, Original: r.Original, Status: r.Status, FollowUps: r.FollowUps, LastQuestion: r.LastQuestion, StopReasons: append([]interviewstate.StopReason{}, r.StopReasons...), History: []TransitionDTO{}}
		if r.Latest != nil {
			l := r.Latest
			e.Latest = &ObservationDTO{EventID: l.EventID, QuestionIndex: l.QuestionIndex, Kind: l.Kind, Reason: l.Reason, Fact: l.Fact}
		}
		for _, h := range r.History {
			e.History = append(e.History, TransitionDTO{EventID: h.EventID, QuestionIndex: h.QuestionIndex, Kind: h.Kind, From: h.From, To: h.To, Reason: h.Reason})
		}
		x.Errors = append(x.Errors, e)
	}
	return x
}

// FromState requires the actual ordered ledger and checks it against the entire
// source State, including audit-only events. Order is never inferred from Events.
func FromState(scope Scope, version uint64, s interviewstate.State, events []EventDTO, bindings []ErrorSource, sources SourceData) (SnapshotDTO, error) {
	var zero SnapshotDTO
	if s.SessionID != scope.SessionID {
		return zero, fmt.Errorf("snapshot session mismatch")
	}
	if err := s.Validate(); err != nil {
		return zero, fmt.Errorf("invalid state")
	}
	if len(s.Events) != len(events) {
		return zero, fmt.Errorf("state event count/watermark mismatch")
	}
	for id, e := range s.Events {
		if id != e.ID || e.SessionID != s.SessionID {
			return zero, fmt.Errorf("invalid state event registry")
		}
	}
	hash, err := ledgerDigest(events)
	if err != nil {
		return zero, err
	}
	x := stateSnapshot(scope, version, uint64(len(events)), hash, s, bindings, sources.CanonicalRuns)
	b, err := Marshal(x)
	if err != nil {
		return zero, err
	}
	x, err = Decode[SnapshotDTO](b)
	if err != nil {
		return zero, err
	}
	replayed, err := Restore(x, events, sources)
	if err != nil {
		return zero, err
	}
	if !reflect.DeepEqual(replayed, s) {
		return zero, fmt.Errorf("state differs from supplied ordered ledger")
	}
	return x, nil
}

// Hash the explicit order and all DTO metadata as well as event content. This
// detects accidental audit-only changes but is not authentication/signing.
func ledgerDigest(events []EventDTO) (string, error) {
	items := make([]json.RawMessage, 0, len(events))
	for _, event := range events {
		b, err := Marshal(event)
		if err != nil {
			return "", err
		}
		items = append(items, b)
	}
	b, err := json.Marshal(struct {
		SchemaVersion uint16            `json:"schema_version"`
		Events        []json.RawMessage `json:"events"`
	}{SchemaV1, items})
	if err != nil {
		return "", fmt.Errorf("encode ledger integrity document")
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}
func snapshotState(s SnapshotDTO) (interviewstate.State, error) {
	x, err := interviewstate.New(s.Scope.SessionID, s.TotalLimit, s.DefaultFollowUpLimit)
	if err != nil {
		return x, err
	}
	x.Published = s.Published
	x.CurrentTopic = s.CurrentTopic
	x.Ended = s.Ended
	for _, t := range s.Topics {
		if _, ok := x.Topics[t.ID]; ok {
			return x, fmt.Errorf("duplicate topic")
		}
		x.Topics[t.ID] = interviewstate.Topic{ID: t.ID, MaxFollowUps: t.MaxFollowUps, FollowUpsUsed: t.FollowUpsUsed}
	}
	for _, q := range s.Questions {
		if _, ok := x.Questions[q.Index]; ok {
			return x, fmt.Errorf("duplicate question")
		}
		x.Questions[q.Index] = interviewstate.PublishedQuestion{Index: q.Index, TopicID: q.TopicID, TargetErrorID: q.TargetErrorID, Strategy: q.Strategy}
	}
	for _, r := range s.Errors {
		if _, ok := x.Errors[r.ID]; ok {
			return x, fmt.Errorf("duplicate error")
		}
		e := interviewstate.ErrorRecord{ID: r.ID, SessionID: r.SessionID, TopicID: r.TopicID, FirstQuestion: r.FirstQuestion, FirstFactIndex: r.FirstFactIndex, Original: r.Original, Status: r.Status, FollowUps: r.FollowUps, LastQuestion: r.LastQuestion, StopReasons: append([]interviewstate.StopReason{}, r.StopReasons...), History: []interviewstate.Transition{}}
		if r.Latest != nil {
			l := r.Latest
			e.Latest = &interviewstate.Observation{EventID: l.EventID, QuestionIndex: l.QuestionIndex, Kind: l.Kind, Reason: l.Reason, Fact: l.Fact}
		}
		for _, h := range r.History {
			e.History = append(e.History, interviewstate.Transition{EventID: h.EventID, QuestionIndex: h.QuestionIndex, Kind: h.Kind, From: h.From, To: h.To, Reason: h.Reason})
		}
		x.Errors[r.ID] = e
	}
	return x, nil
}

func validateSources(scope Scope, s SourceData) error {
	dialogues := map[uint64]bool{}
	runs := map[uint64]bool{}
	attempts := map[string]bool{}
	questions := map[int32]bool{}
	for _, d := range s.Dialogues {
		if d.Scope != scope || dialogues[d.ID] {
			return fmt.Errorf("foreign/duplicate dialogue")
		}
		dialogues[d.ID] = true
		if _, err := Reference(d); err != nil {
			return err
		}
	}
	for _, r := range s.Runs {
		if r.Scope != scope || runs[r.RunID] {
			return fmt.Errorf("foreign/duplicate run")
		}
		runs[r.RunID] = true
		key := fmt.Sprintf("%d:%s", r.Input.Current.QuestionIndex, r.AttemptID)
		if attempts[key] {
			return fmt.Errorf("duplicate assessment attempt")
		}
		attempts[key] = true
	}
	for _, c := range s.CanonicalRuns {
		if questions[c.QuestionIndex] || c.QuestionIndex <= 0 || !runs[c.RunID] {
			return fmt.Errorf("invalid canonical registry")
		}
		questions[c.QuestionIndex] = true
		r, err := resolveRun(scope, c.RunID, s)
		if err != nil {
			return err
		}
		if r.Input.Current.QuestionIndex != c.QuestionIndex {
			return fmt.Errorf("canonical run question mismatch")
		}
	}
	return nil
}
func sameCanonical(a, b []CanonicalRun) bool {
	x := append([]CanonicalRun{}, a...)
	y := append([]CanonicalRun{}, b...)
	sort.Slice(x, func(i, j int) bool { return x[i].QuestionIndex < x[j].QuestionIndex })
	sort.Slice(y, func(i, j int) bool { return y[i].QuestionIndex < y[j].QuestionIndex })
	return reflect.DeepEqual(x, y)
}

// Restore replays the supplied ledger in its given order, checks all immutable
// sources, and compares the complete canonical snapshot. No state/map ordering
// is inferred. The returned replay state owns its maps, histories and pointers.
func Restore(snapshot SnapshotDTO, events []EventDTO, sources SourceData) (interviewstate.State, error) {
	var zero interviewstate.State
	if _, err := Marshal(snapshot); err != nil {
		return zero, err
	}
	if uint64(len(events)) != snapshot.LastEventSeq {
		return zero, fmt.Errorf("ledger watermark mismatch")
	}
	ledgerHash, err := ledgerDigest(events)
	if err != nil || ledgerHash != snapshot.LedgerHash {
		return zero, fmt.Errorf("ordered ledger integrity mismatch")
	}
	if err := validateSources(snapshot.Scope, sources); err != nil {
		return zero, err
	}
	if !sameCanonical(snapshot.CanonicalRuns, sources.CanonicalRuns) {
		return zero, fmt.Errorf("snapshot canonical registry differs from pinned sources")
	}
	for _, c := range snapshot.CanonicalRuns {
		r, err := resolveRun(snapshot.Scope, c.RunID, sources)
		if err != nil {
			return zero, err
		}
		if r.Decision != nil && r.Decision.BaseVersion > snapshot.Version {
			return zero, fmt.Errorf("decision base version exceeds snapshot")
		}
	}
	x, err := interviewstate.New(snapshot.Scope.SessionID, snapshot.TotalLimit, snapshot.DefaultFollowUpLimit)
	if err != nil {
		return zero, err
	}
	ids := map[string]bool{}
	bindings := []ErrorSource{}
	var lastVersion uint64
	for i, e := range events {
		if e.EventSeq != uint64(i)+1 || ids[e.EventID] || e.Scope != snapshot.Scope || e.AppliedVersion < lastVersion || e.AppliedVersion > snapshot.Version {
			return zero, fmt.Errorf("ledger order/identity/version mismatch")
		}
		ids[e.EventID] = true
		lastVersion = e.AppliedVersion
		v, err := eventValue(e, sources)
		if err != nil {
			return zero, err
		}
		x, err = interviewstate.Apply(x, v)
		if err != nil {
			return zero, fmt.Errorf("event %d rejected by state machine", i+1)
		}
		if e.Kind == interviewstate.Discover {
			id := interviewstate.ErrorID(e.Scope.SessionID, e.QuestionIndex, e.FactIndex)
			bindings = append(bindings, ErrorSource{ErrorID: id, Source: *e.Source})
		}
	}
	actual := stateSnapshot(snapshot.Scope, snapshot.Version, snapshot.LastEventSeq, ledgerHash, x, bindings, sources.CanonicalRuns)
	equal, err := Equal(actual, snapshot)
	if err != nil {
		return zero, err
	}
	if !equal {
		return zero, fmt.Errorf("snapshot differs from ordered replay or immutable error sources")
	}
	return x, nil
}
