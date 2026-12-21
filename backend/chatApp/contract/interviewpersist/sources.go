package interviewpersist

import (
	"fmt"
	"reflect"

	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
)

func Reference(d DialogueSource) (DialogueRef, error) {
	if err := validScope(d.Scope); err != nil {
		return DialogueRef{}, err
	}
	q, err := TextHash(d.Question)
	if err != nil {
		return DialogueRef{}, err
	}
	a, err := TextHash(d.Answer)
	if err != nil {
		return DialogueRef{}, err
	}
	r := DialogueRef{DialogueID: d.ID, QuestionIndex: d.QuestionIndex, QuestionHash: q, AnswerHash: a}
	return r, validateRef(r)
}
func resolveDialogue(scope Scope, r DialogueRef, s SourceData) (DialogueSource, error) {
	if err := validateRef(r); err != nil {
		return DialogueSource{}, err
	}
	var found *DialogueSource
	for i := range s.Dialogues {
		d := &s.Dialogues[i]
		if d.ID == r.DialogueID {
			if found != nil {
				return DialogueSource{}, fmt.Errorf("duplicate dialogue source")
			}
			found = d
		}
	}
	if found == nil || found.Scope != scope || found.QuestionIndex != r.QuestionIndex {
		return DialogueSource{}, fmt.Errorf("missing or foreign dialogue source")
	}
	actual, err := Reference(*found)
	if err != nil || actual != r {
		return DialogueSource{}, fmt.Errorf("canonical question/answer content changed")
	}
	return *found, nil
}

// ResolveInput returns a fresh history slice and exact canonical raw text.
func ResolveInput(scope Scope, in InputDTO, sources SourceData) (intervieweval.AssessmentInput, error) {
	var zero intervieweval.AssessmentInput
	if err := validScope(scope); err != nil {
		return zero, err
	}
	if _, err := Marshal(in); err != nil {
		return zero, err
	}
	d, err := resolveDialogue(scope, in.Current, sources)
	if err != nil {
		return zero, err
	}
	out := intervieweval.AssessmentInput{QuestionIndex: d.QuestionIndex, Question: d.Question, Answer: d.Answer, Domain: in.Domain, Difficulty: in.Difficulty, History: []intervieweval.DialogueTurn{}}
	seen := map[int32]bool{}
	for _, r := range in.History {
		if seen[r.QuestionIndex] || r.QuestionIndex >= d.QuestionIndex {
			return zero, fmt.Errorf("invalid historical question reference")
		}
		seen[r.QuestionIndex] = true
		h, e := resolveDialogue(scope, r, sources)
		if e != nil {
			return zero, e
		}
		out.History = append(out.History, intervieweval.DialogueTurn{QuestionIndex: h.QuestionIndex, Question: h.Question, Answer: h.Answer})
	}
	if err = out.Validate(); err != nil {
		return zero, fmt.Errorf("invalid resolved input")
	}
	return out, nil
}

// Pin fixes both attempt identity and full canonical run content. The caller
// retains this independently of future re-evaluations or loaded run rows.
func Pin(run AssessmentDTO) (CanonicalRun, error) {
	var hash string
	var err error
	if run.SchemaVersion == HybridAssessmentV2 {
		hash, err = HashHybrid(run)
	} else {
		hash, err = Hash(run)
	}
	if err != nil {
		return CanonicalRun{}, err
	}
	return CanonicalRun{QuestionIndex: run.Input.Current.QuestionIndex, RunID: run.RunID, AttemptID: run.AttemptID, ContentHash: hash}, nil
}

func canonicalRun(run AssessmentDTO, s SourceData) error {
	actual, err := Pin(run)
	if err != nil {
		return err
	}
	count := 0
	for _, c := range s.CanonicalRuns {
		if c.QuestionIndex == actual.QuestionIndex {
			count++
			if c != actual {
				return fmt.Errorf("canonical assessment replacement refused")
			}
		}
	}
	if count != 1 {
		return fmt.Errorf("missing/duplicate pinned canonical assessment")
	}
	return nil
}
func resolveRun(scope Scope, id uint64, s SourceData) (AssessmentDTO, error) {
	var found *AssessmentDTO
	for i := range s.Runs {
		r := &s.Runs[i]
		if r.RunID == id {
			if found != nil {
				return AssessmentDTO{}, fmt.Errorf("duplicate assessment source")
			}
			found = r
		}
	}
	if found == nil || found.Scope != scope {
		return AssessmentDTO{}, fmt.Errorf("missing or foreign assessment source")
	}
	if err := canonicalRun(*found, s); err != nil {
		return AssessmentDTO{}, err
	}
	if err := ValidateAssessment(*found, s); err != nil {
		return AssessmentDTO{}, err
	}
	return *found, nil
}
func eventValue(e EventDTO, sources SourceData) (interviewstate.Event, error) {
	var zero interviewstate.Event
	if _, err := Marshal(e); err != nil {
		return zero, err
	}
	x := interviewstate.Event{ID: e.EventID, SessionID: e.Scope.SessionID, TopicID: e.TopicID, Kind: e.Kind, QuestionIndex: e.QuestionIndex, TargetErrorID: e.TargetErrorID, Strategy: e.Strategy, FactIndex: e.FactIndex, Reason: e.Reason}
	if e.Fact != nil {
		r, err := resolveRun(e.Scope, e.Source.RunID, sources)
		if err != nil {
			return zero, err
		}
		if r.Input.Current != *e.AnswerRef || r.Input.Current.QuestionIndex != e.QuestionIndex || r.Fact.Value == nil || e.Source.FactIndex >= len(r.Fact.Value.Claims) {
			return zero, fmt.Errorf("fact source association mismatch")
		}
		if !reflect.DeepEqual(r.Fact.Value.Claims[e.Source.FactIndex], *e.Fact) {
			return zero, fmt.Errorf("fact does not equal immutable assessment source")
		}
		d, err := resolveDialogue(e.Scope, *e.AnswerRef, sources)
		if err != nil {
			return zero, err
		}
		if err = e.Fact.Validate(d.Answer); err != nil {
			return zero, fmt.Errorf("fact quote not in canonical current answer")
		}
		f := *e.Fact
		x.Fact = &f
		x.Answer = d.Answer
	}
	return x, nil
}

// FromEvent requires the full canonical answer, not an extracted substring.
// source is necessary exactly when Fact exists; canonical sources are immutable.
func FromEvent(scope Scope, seq, version uint64, e interviewstate.Event, source *FactSource, sources SourceData) (EventDTO, error) {
	var zero EventDTO
	if e.SessionID != scope.SessionID {
		return zero, fmt.Errorf("event session mismatch")
	}
	x := EventDTO{SchemaVersion: SchemaV1, Scope: scope, EventSeq: seq, AppliedVersion: version, EventID: e.ID, TopicID: e.TopicID, Kind: e.Kind, QuestionIndex: e.QuestionIndex, TargetErrorID: e.TargetErrorID, Strategy: e.Strategy, FactIndex: e.FactIndex, Fact: e.Fact, Source: source, Reason: e.Reason}
	if e.Fact != nil {
		if source == nil {
			return zero, fmt.Errorf("missing fact source")
		}
		r, err := resolveRun(scope, source.RunID, sources)
		if err != nil {
			return zero, err
		}
		ref := r.Input.Current
		x.AnswerRef = &ref
	}
	b, err := Marshal(x)
	if err != nil {
		return zero, err
	}
	x, err = Decode[EventDTO](b)
	if err != nil {
		return zero, err
	}
	actual, err := eventValue(x, sources)
	if err != nil {
		return zero, err
	}
	if !reflect.DeepEqual(e, actual) {
		return zero, fmt.Errorf("event differs from canonical full answer or source")
	}
	return x, nil
}
