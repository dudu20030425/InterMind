package interviewpersist

import (
	"fmt"
	"reflect"
	"strings"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
)

func isStrategy(s strategy.Strategy) bool {
	return s == strategy.Corrective || s == strategy.Clarification || s == strategy.Deepening || s == strategy.NewTopic
}
func validKind(k interviewstate.Kind) bool {
	switch k {
	case interviewstate.Discover, interviewstate.QuestionPlanned, interviewstate.GenerationFailed, interviewstate.QuestionPublished, interviewstate.Corrected, interviewstate.PartlyCorrected, interviewstate.StillIncorrect, interviewstate.Unconfirmed, interviewstate.VerificationFailed, interviewstate.BudgetExhausted, interviewstate.InterviewEnded:
		return true
	}
	return false
}
func validateEnum(v reflect.Value) error {
	if !v.CanInterface() {
		return nil
	}
	ok := true
	switch x := v.Interface().(type) {
	case feedback.ExecutionStatus:
		ok = x == feedback.Succeeded || x == feedback.Failed || x == feedback.Canceled || x == feedback.NotStarted
	case strategy.Strategy:
		ok = x == "" || isStrategy(x)
	case strategy.DecisionStatus:
		ok = x == strategy.Generate || x == strategy.Stop
	case strategy.ReasonCode:
		ok = x == strategy.QuestionsExhausted || x == strategy.FollowUpsExhausted || x == strategy.CriticalFactE3 || x == strategy.CoreFactE2 || x == strategy.UncertainFact || x == strategy.QualityInsufficient || x == strategy.MinorFactOnly || x == strategy.NoPriorityIssue
	case interviewstate.Kind:
		ok = validKind(x)
	case interviewstate.Status:
		ok = x == "" || x == interviewstate.Detected || x == interviewstate.Challenged || x == interviewstate.Resolved || x == interviewstate.Partial || x == interviewstate.Unresolved
	case interviewstate.StopReason:
		ok = x == interviewstate.TopicBudgetExhausted || x == interviewstate.SessionEnded
	case intervieweval.QualityLevel:
		ok = x == intervieweval.QualitySufficient || x == intervieweval.QualityInsufficient || x == intervieweval.QualityNotApplicable
	case intervieweval.ClaimType:
		ok = x == intervieweval.ClaimTypeDefinition || x == intervieweval.ClaimTypeFormula || x == intervieweval.ClaimTypePrinciple || x == intervieweval.ClaimTypeComplexity || x == intervieweval.ClaimTypeAPIBehavior || x == intervieweval.ClaimTypeOther
	case intervieweval.Verdict:
		ok = x == intervieweval.VerdictCorrect || x == intervieweval.VerdictIncorrect || x == intervieweval.VerdictUnknown
	case intervieweval.Severity:
		ok = x == intervieweval.SeverityNone || x == intervieweval.SeverityE1 || x == intervieweval.SeverityE2 || x == intervieweval.SeverityE3
	case intervieweval.FactStatus:
		ok = x == intervieweval.FactStatusCompleted || x == intervieweval.FactStatusNoCheckableClaims
	}
	if !ok {
		return fmt.Errorf("invalid protocol enum")
	}
	return nil
}
func validateDocument(v any) error {
	switch x := v.(type) {
	case InputDTO:
		return validateInput(x)
	case AssessmentDTO:
		return validateAssessmentLocal(x)
	case EventDTO:
		return validateEventLocal(x)
	case SnapshotDTO:
		return validateSnapshotLocal(x)
	}
	return fmt.Errorf("unsupported document")
}
func validateEventLocal(e EventDTO) error {
	if e.SchemaVersion != SchemaV1 || e.EventSeq == 0 || e.AppliedVersion == 0 || strings.TrimSpace(e.EventID) == "" || strings.TrimSpace(e.Reason) == "" || e.QuestionIndex < 0 || !validKind(e.Kind) {
		return fmt.Errorf("invalid event header")
	}
	if err := validScope(e.Scope); err != nil {
		return err
	}
	if e.Fact == nil {
		if e.AnswerRef != nil || e.Source != nil {
			return fmt.Errorf("source/reference without fact")
		}
	} else {
		if e.AnswerRef == nil || e.Source == nil || e.Source.RunID == 0 || e.Source.FactIndex < 0 {
			return fmt.Errorf("fact lacks source/reference")
		}
		if err := validateRef(*e.AnswerRef); err != nil {
			return err
		}
		if e.AnswerRef.QuestionIndex != e.QuestionIndex {
			return fmt.Errorf("event answer question mismatch")
		}
		if err := e.Fact.Validate(e.Fact.Quote); err != nil {
			return fmt.Errorf("invalid event fact")
		}
	}
	if e.Kind == interviewstate.Discover && (e.Fact == nil || e.Fact.Verdict != intervieweval.VerdictIncorrect || e.Source.FactIndex != e.FactIndex) {
		return fmt.Errorf("discovery requires canonical incorrect fact")
	}
	assessment := e.Kind == interviewstate.Corrected || e.Kind == interviewstate.PartlyCorrected || e.Kind == interviewstate.StillIncorrect || e.Kind == interviewstate.Unconfirmed || e.Kind == interviewstate.VerificationFailed
	publication := e.Kind == interviewstate.QuestionPlanned || e.Kind == interviewstate.GenerationFailed || e.Kind == interviewstate.QuestionPublished
	if (e.Fact != nil && e.Kind != interviewstate.Discover && !assessment) || (e.FactIndex != 0 && e.Kind != interviewstate.Discover) || (e.Strategy != "" && !publication) || (e.Kind == interviewstate.VerificationFailed && e.Fact != nil) {
		return fmt.Errorf("event payload/kind mismatch")
	}
	if publication && (!isStrategy(e.Strategy) || strings.TrimSpace(e.TopicID) == "") {
		return fmt.Errorf("invalid publication")
	}
	return nil
}
func validateSnapshotLocal(s SnapshotDTO) error {
	if !validHash(s.LedgerHash) {
		return fmt.Errorf("invalid ledger hash")
	}
	if s.SchemaVersion != SchemaV1 {
		return fmt.Errorf("unsupported snapshot version")
	}
	if err := validScope(s.Scope); err != nil {
		return err
	}
	if err := validBudget(s.Budget); err != nil {
		return err
	}
	x, err := snapshotState(s)
	if err != nil {
		return err
	}
	if err = x.Validate(); err != nil {
		return fmt.Errorf("invalid snapshot state")
	}
	b, err := x.Budget()
	if err != nil || b != s.Budget {
		return fmt.Errorf("snapshot budget mismatch")
	}
	ids := map[string]bool{}
	for _, b := range s.ErrorSources {
		if ids[b.ErrorID] || b.Source.RunID == 0 || b.Source.FactIndex < 0 {
			return fmt.Errorf("invalid/duplicate error source")
		}
		ids[b.ErrorID] = true
		if _, ok := x.Errors[b.ErrorID]; !ok {
			return fmt.Errorf("unknown error source")
		}
	}
	if len(ids) != len(x.Errors) {
		return fmt.Errorf("missing error source")
	}
	questions := map[int32]bool{}
	runs := map[uint64]bool{}
	for _, c := range s.CanonicalRuns {
		if c.QuestionIndex <= 0 || c.QuestionIndex > s.Published || c.RunID == 0 || strings.TrimSpace(c.AttemptID) == "" || !validHash(c.ContentHash) || questions[c.QuestionIndex] || runs[c.RunID] {
			return fmt.Errorf("invalid/duplicate canonical run")
		}
		questions[c.QuestionIndex] = true
		runs[c.RunID] = true
	}
	return nil
}
