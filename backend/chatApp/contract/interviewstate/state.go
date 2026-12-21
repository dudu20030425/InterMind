package interviewstate

import (
	"fmt"
	"reflect"
	"strings"

	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

func blank(s string) bool { return strings.TrimSpace(s) == "" }
func validStrategy(s strategy.Strategy) bool {
	return s == strategy.Corrective || s == strategy.Clarification || s == strategy.Deepening || s == strategy.NewTopic
}
func validStatus(s Status) bool {
	return s == Detected || s == Challenged || s == Resolved || s == Partial || s == Unresolved
}

func (s State) Validate() error {
	if blank(s.SessionID) || s.TotalLimit < 0 || s.DefaultFollowUpLimit < 0 || s.Published < 0 || s.Published > s.TotalLimit || s.Topics == nil || s.Errors == nil || s.Questions == nil || s.Events == nil {
		return fmt.Errorf("invalid state header")
	}
	if len(s.Questions) != int(s.Published) {
		return fmt.Errorf("published question registry mismatch")
	}
	if s.Published > 0 {
		if _, ok := s.Topics[s.CurrentTopic]; !ok {
			return fmt.Errorf("missing current topic")
		}
	}
	for id, t := range s.Topics {
		if blank(id) || t.ID != id || t.MaxFollowUps < 0 || t.FollowUpsUsed < 0 || t.FollowUpsUsed > t.MaxFollowUps {
			return fmt.Errorf("invalid topic %q", id)
		}
	}
	for i := int32(1); i <= s.Published; i++ {
		q, ok := s.Questions[i]
		if !ok || q.Index != i || !validStrategy(q.Strategy) {
			return fmt.Errorf("invalid question registry")
		}
		if _, ok := s.Topics[q.TopicID]; !ok {
			return fmt.Errorf("unknown question topic")
		}
		if q.TargetErrorID != "" {
			r, ok := s.Errors[q.TargetErrorID]
			if !ok || r.TopicID != q.TopicID || r.FirstQuestion >= i {
				return fmt.Errorf("invalid published error target")
			}
		}
		if (q.Strategy == strategy.NewTopic && q.TargetErrorID != "") || (q.Strategy == strategy.Corrective && q.TargetErrorID == "") {
			return fmt.Errorf("invalid published strategy/target")
		}
	}
	for id, r := range s.Errors {
		q, ok := s.Questions[r.FirstQuestion]
		if !ok || q.TopicID != r.TopicID || r.SessionID != s.SessionID || r.ID != id || id != ErrorID(s.SessionID, r.FirstQuestion, r.FirstFactIndex) || r.FirstFactIndex < 0 || !validStatus(r.Status) || r.FollowUps < 0 || r.LastQuestion < r.FirstQuestion || r.LastQuestion > s.Published {
			return fmt.Errorf("invalid error record %q", id)
		}
		if r.Original.Verdict != intervieweval.VerdictIncorrect {
			return fmt.Errorf("original error is not an incorrect provisional assessment")
		}
		if err := r.Original.Validate(r.Original.Quote); err != nil {
			return err
		}
		if r.Latest == nil || len(r.History) == 0 || r.History[len(r.History)-1].To != r.Status || r.Latest.QuestionIndex > r.LastQuestion {
			return fmt.Errorf("invalid lifecycle observation/history")
		}
		count := 0
		for _, published := range s.Questions {
			if published.TargetErrorID == id {
				count++
			}
		}
		if count != r.FollowUps {
			return fmt.Errorf("error follow-up count mismatch")
		}
	}
	for id, t := range s.Topics {
		count, starts := 0, 0
		for _, q := range s.Questions {
			if q.TopicID == id {
				if q.Strategy == strategy.NewTopic {
					starts++
				} else {
					count++
				}
			}
		}
		if count != t.FollowUpsUsed || starts != 1 {
			return fmt.Errorf("topic publication counts mismatch")
		}
	}
	if s.Published == 0 && (s.CurrentTopic != "" || len(s.Topics) != 0) {
		return fmt.Errorf("unpublished topic state")
	}
	if s.Published > 0 && s.Questions[s.Published].TopicID != s.CurrentTopic {
		return fmt.Errorf("current topic mismatch")
	}
	return nil
}
func copyFact(f *intervieweval.FactCheckResult) *intervieweval.FactCheckResult {
	if f == nil {
		return nil
	}
	x := *f
	return &x
}
func copyEvent(e Event) Event { e.Fact = copyFact(e.Fact); return e }
func clone(s State) State {
	x := s
	x.Topics = make(map[string]Topic, len(s.Topics))
	for k, v := range s.Topics {
		x.Topics[k] = v
	}
	x.Questions = make(map[int32]PublishedQuestion, len(s.Questions))
	for k, v := range s.Questions {
		x.Questions[k] = v
	}
	x.Events = make(map[string]Event, len(s.Events))
	for k, v := range s.Events {
		x.Events[k] = copyEvent(v)
	}
	x.Errors = make(map[string]ErrorRecord, len(s.Errors))
	for k, v := range s.Errors {
		v.History = append([]Transition(nil), v.History...)
		v.StopReasons = append([]StopReason(nil), v.StopReasons...)
		if v.Latest != nil {
			o := *v.Latest
			o.Fact = copyFact(o.Fact)
			v.Latest = &o
		}
		x.Errors[k] = v
	}
	return x
}

// Apply never mutates s or e. Same ID+same payload is an idempotent replay even
// after later transitions/end; reusing an ID with another payload is an error.
// Returned states own all maps, history slices and optional fact pointers.
func Apply(s State, e Event) (State, error) {
	if err := s.Validate(); err != nil {
		return State{}, err
	}
	if blank(e.ID) || e.SessionID != s.SessionID || blank(e.Reason) {
		return State{}, fmt.Errorf("invalid event identity/session/reason")
	}
	assessment := e.Kind == Corrected || e.Kind == PartlyCorrected || e.Kind == StillIncorrect || e.Kind == Unconfirmed || e.Kind == VerificationFailed
	publication := e.Kind == QuestionPlanned || e.Kind == GenerationFailed || e.Kind == QuestionPublished
	if (e.Fact != nil && e.Kind != Discover && !assessment) || (e.Strategy != "" && !publication) || (e.FactIndex != 0 && e.Kind != Discover) || (e.Answer != "" && e.Fact == nil) || ((e.Kind == BudgetExhausted || e.Kind == InterviewEnded) && e.TargetErrorID != "") {
		return State{}, fmt.Errorf("event payload does not match event kind")
	}
	if old, ok := s.Events[e.ID]; ok {
		if !reflect.DeepEqual(old, e) {
			return State{}, fmt.Errorf("event ID payload conflict")
		}
		return clone(s), nil
	}
	if s.Ended {
		return State{}, fmt.Errorf("interview ended; only exact event replay allowed")
	}
	x := clone(s)
	if err := apply(&x, e); err != nil {
		return State{}, err
	}
	x.Events[e.ID] = copyEvent(e)
	if err := x.Validate(); err != nil {
		return State{}, err
	}
	return x, nil
}
func transition(r *ErrorRecord, e Event, to Status) {
	r.History = append(r.History, Transition{e.ID, e.QuestionIndex, e.Kind, r.Status, to, e.Reason})
	r.Status = to
	if e.QuestionIndex > r.LastQuestion {
		r.LastQuestion = e.QuestionIndex
	}
}
func stopTopic(s *State, topic string, why StopReason, e Event) {
	for id, r := range s.Errors {
		if topic != "" && r.TopicID != topic {
			continue
		}
		seen := false
		for _, old := range r.StopReasons {
			seen = seen || old == why
		}
		if !seen {
			r.StopReasons = append(r.StopReasons, why)
			audit := e
			if why == TopicBudgetExhausted {
				audit.Kind = BudgetExhausted
				audit.Reason = "主题追问预算耗尽；触发依据：" + e.Reason
			}
			transition(&r, audit, r.Status)
			s.Errors[id] = r
		}
	}
}
func lookup(s *State, e Event) (ErrorRecord, error) {
	r, ok := s.Errors[e.TargetErrorID]
	if !ok || r.TopicID != e.TopicID || r.SessionID != e.SessionID {
		return r, fmt.Errorf("unknown/mismatched target error or topic")
	}
	if e.QuestionIndex < r.LastQuestion {
		return r, fmt.Errorf("stale error event question")
	}
	return r, nil
}
func apply(s *State, e Event) error {
	switch e.Kind {
	case QuestionPlanned, GenerationFailed:
		if !validStrategy(e.Strategy) || blank(e.TopicID) || e.QuestionIndex != s.Published+1 {
			return fmt.Errorf("invalid unissued-question event")
		}
		if e.TargetErrorID != "" {
			if _, err := lookup(s, e); err != nil {
				return err
			}
		}
		return nil // Audit only: no publication, counters or lifecycle transition.
	case QuestionPublished:
		if !validStrategy(e.Strategy) || blank(e.TopicID) || s.Published >= s.TotalLimit || e.QuestionIndex != s.Published+1 {
			return fmt.Errorf("publication index/strategy/total budget invalid")
		}
		if e.Strategy == strategy.NewTopic {
			if _, ok := s.Topics[e.TopicID]; ok || e.TargetErrorID != "" {
				return fmt.Errorf("NEW_TOPIC requires a fresh topic and no error target")
			}
			s.Topics[e.TopicID] = Topic{ID: e.TopicID, MaxFollowUps: s.DefaultFollowUpLimit}
			s.CurrentTopic = e.TopicID
		} else {
			t, ok := s.Topics[e.TopicID]
			if !ok || s.CurrentTopic != e.TopicID || t.FollowUpsUsed >= t.MaxFollowUps {
				return fmt.Errorf("follow-up topic/budget invalid")
			}
			if e.Strategy == strategy.Corrective && e.TargetErrorID == "" {
				return fmt.Errorf("corrective publication requires target error")
			}
			if e.TargetErrorID != "" {
				r, err := lookup(s, e)
				if err != nil {
					return err
				}
				waiting := r.Status == Challenged && (r.Latest == nil || r.Latest.QuestionIndex != r.LastQuestion || (r.Latest.Kind != Unconfirmed && r.Latest.Kind != VerificationFailed))
				if r.Stopped() || r.Status == Resolved || waiting {
					return fmt.Errorf("target cannot be challenged in its current state")
				}
				r.FollowUps++
				transition(&r, e, Challenged)
				s.Errors[r.ID] = r
			}
			t.FollowUpsUsed++
			s.Topics[e.TopicID] = t
		}
		s.Published++
		s.Questions[e.QuestionIndex] = PublishedQuestion{e.QuestionIndex, e.TopicID, e.TargetErrorID, e.Strategy}
		if t := s.Topics[e.TopicID]; t.FollowUpsUsed == t.MaxFollowUps {
			stopTopic(s, e.TopicID, TopicBudgetExhausted, e)
		}
		return nil
	case Discover:
		q, ok := s.Questions[e.QuestionIndex]
		if !ok || q.TopicID != e.TopicID || e.FactIndex < 0 || e.Fact == nil {
			return fmt.Errorf("invalid discovery question/topic/fact")
		}
		if err := e.Fact.Validate(e.Answer); err != nil {
			return err
		}
		if e.Fact.Verdict != intervieweval.VerdictIncorrect {
			return fmt.Errorf("discovery requires incorrect, not unknown/correct")
		}
		id := ErrorID(s.SessionID, e.QuestionIndex, e.FactIndex)
		if e.TargetErrorID != "" && e.TargetErrorID != id {
			return fmt.Errorf("discovery target ID mismatch")
		}
		if _, ok := s.Errors[id]; ok {
			return fmt.Errorf("error already discovered; replay original event instead")
		}
		r := ErrorRecord{ID: id, SessionID: s.SessionID, TopicID: e.TopicID, FirstQuestion: e.QuestionIndex, FirstFactIndex: e.FactIndex, Original: *e.Fact, LastQuestion: e.QuestionIndex}
		transition(&r, e, Detected)
		r.Latest = &Observation{e.ID, e.QuestionIndex, e.Kind, e.Reason, copyFact(e.Fact)}
		s.Errors[id] = r
		if t := s.Topics[e.TopicID]; t.FollowUpsUsed == t.MaxFollowUps {
			stopTopic(s, e.TopicID, TopicBudgetExhausted, e)
		}
		return nil
	case Corrected, PartlyCorrected, StillIncorrect, Unconfirmed, VerificationFailed:
		r, err := lookup(s, e)
		if err != nil {
			return err
		}
		q, ok := s.Questions[e.QuestionIndex]
		if !ok || q.TopicID != e.TopicID || q.TargetErrorID != r.ID || e.QuestionIndex <= r.FirstQuestion {
			return fmt.Errorf("evaluation is not linked to a published targeted follow-up")
		}
		if r.Status == Detected || r.Status == Resolved {
			return fmt.Errorf("evaluation not allowed in current lifecycle state")
		}
		if e.Kind == VerificationFailed && e.Fact != nil {
			return fmt.Errorf("execution failure must not supply a fact verdict")
		}
		if e.Fact != nil {
			if err := e.Fact.Validate(e.Answer); err != nil {
				return err
			}
		}
		if e.Fact != nil {
			v := e.Fact.Verdict
			if (e.Kind == Corrected && v != intervieweval.VerdictCorrect) || (e.Kind == StillIncorrect && v != intervieweval.VerdictIncorrect) || (e.Kind == Unconfirmed && v != intervieweval.VerdictUnknown) || (e.Kind == PartlyCorrected && v == intervieweval.VerdictUnknown) {
				return fmt.Errorf("fact verdict contradicts explicit correction outcome")
			}
		}
		to := r.Status
		switch e.Kind {
		case Corrected:
			to = Resolved
		case PartlyCorrected:
			to = Partial
		case StillIncorrect:
			to = Unresolved
		}
		transition(&r, e, to)
		r.Latest = &Observation{e.ID, e.QuestionIndex, e.Kind, e.Reason, copyFact(e.Fact)}
		s.Errors[r.ID] = r
		return nil
	case BudgetExhausted:
		t, ok := s.Topics[e.TopicID]
		if !ok || e.TopicID != s.CurrentTopic || t.FollowUpsUsed != t.MaxFollowUps || e.QuestionIndex != s.Published {
			return fmt.Errorf("budget is not exhausted for current topic/question")
		}
		stopTopic(s, e.TopicID, TopicBudgetExhausted, e)
		return nil
	case InterviewEnded:
		if e.QuestionIndex != s.Published || e.TopicID != s.CurrentTopic {
			return fmt.Errorf("end event does not match current question/topic")
		}
		s.Ended = true
		stopTopic(s, "", SessionEnded, e)
		return nil
	default:
		return fmt.Errorf("unknown event kind %q", e.Kind)
	}
}
