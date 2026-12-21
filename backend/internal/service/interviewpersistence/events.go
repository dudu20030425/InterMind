package interviewpersistence

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

func eventID(r Request, kind string, index int) string {
	b, _ := json.Marshal([]any{r.Owner.UserID, r.Owner.ReportID, r.Owner.SessionID, r.Identity.OperationID, kind, index})
	sum := sha256.Sum256(b)
	return "svc_" + hex.EncodeToString(sum[:])
}
func canAdopt(a repo.AssessmentPayload) bool {
	return a.Error == nil &&
		(a.Status == p.FullSuccess || a.Status == p.PartialSuccess || a.Status == p.AssessmentDegraded) &&
		a.WorkflowStatus != p.WorkflowCanceled && a.WorkflowStatus != p.WorkflowDeadline && a.WorkflowStatus != p.WorkflowAssessmentFailed
}

func eventsFor(r Request, l repo.LoadedSession, a repo.AssessmentPayload, observations Observations, associationError *p.ErrorDTO, draft *Draft) (repo.EvaluationCommand, []Linkage, error, error) {
	command := repo.EvaluationCommand{Assessment: a, UseForReport: true, Adopt: canAdopt(a), Events: []repo.EventPayload{}}
	links := []Linkage{}
	related := map[int]string{}
	relatedEvents := map[int]string{}
	unrelated := map[int]bool{}
	unclassified := map[int]bool{}
	state := l.State
	target := state.Questions[r.QuestionIndex].TargetErrorID
	input, err := p.ResolveInput(r.Owner, a.Input, l.Sources)
	if err != nil {
		return command, links, nil, ErrInvalid
	}
	claims := []intervieweval.FactCheckResult{}
	if a.Fact.Status == feedback.Succeeded && a.Fact.Value != nil {
		claims = a.Fact.Value.Claims
	}
	for _, index := range observations.NewFactIndices {
		if index < 0 || index >= len(claims) || unrelated[index] {
			return command, links, nil, ErrInvalid
		}
		unrelated[index] = true
	}
	selected := map[int]bool{}
	if observations.Discovery != nil {
		seen := map[int]bool{}
		for group, indices := range [][]int{observations.Discovery.Allowed, observations.Discovery.Repeated, observations.Discovery.Deferred} {
			for _, index := range indices {
				if index < 0 || index >= len(claims) || seen[index] || claims[index].Verdict != intervieweval.VerdictIncorrect {
					return command, links, nil, ErrInvalid
				}
				seen[index] = true
				if group == 0 {
					selected[index] = true
				}
			}
		}
		for i, c := range claims {
			if c.Verdict == intervieweval.VerdictIncorrect && !seen[i] {
				return command, links, nil, ErrInvalid
			}
		}
	}
	recorded := false
	ids := map[string]bool{}
	appendEvent := func(item repo.EventPayload, fact *intervieweval.FactCheckResult) error {
		e := interviewstate.Event{ID: item.ID, SessionID: r.Owner.SessionID, TopicID: item.TopicID, Kind: item.Kind, QuestionIndex: item.QuestionIndex, TargetErrorID: item.TargetErrorID, Strategy: item.Strategy, FactIndex: item.FactIndex, Fact: fact, Reason: item.Reason}
		if fact != nil {
			e.Answer = input.Answer
		}
		next, err := interviewstate.Apply(state, e)
		if err != nil {
			return ErrInvalid
		}
		state = next
		command.Events = append(command.Events, item)
		return nil
	}
	noFact := func(id, reason string, code repo.UnconfirmedReason) error {
		if !command.Adopt || a.Fact.Status != feedback.Succeeded || target == "" {
			return ErrInvalid
		}
		if code == "" {
			if associationError != nil {
				code = repo.AssociationFailed
			} else if len(claims) == 0 {
				code = repo.NoCheckableClaims
			} else {
				code = repo.NoAssociatedFact
			}
		}
		if code == repo.NoCheckableClaims && len(claims) != 0 || code == repo.NoAssociatedFact && len(claims) == 0 || code == repo.AssociationFailed && associationError == nil {
			return ErrInvalid
		}
		if code != repo.NoCheckableClaims && code != repo.NoAssociatedFact && code != repo.AssociationFailed {
			return ErrInvalid
		}
		ref := a.Input.Current
		item := repo.EventPayload{ID: id, Kind: interviewstate.Unconfirmed, TopicID: l.State.CurrentTopic, QuestionIndex: r.QuestionIndex, TargetErrorID: target, ObservationRun: &repo.RunRef{Current: true}, ObservationQuestion: &ref, UnconfirmedReason: code, Reason: reason}
		if code == repo.AssociationFailed {
			item.ObservationError = associationError
		}
		if ids[id] {
			return ErrInvalid
		}
		ids[id] = true
		if err := appendEvent(item, nil); err != nil {
			return err
		}
		recorded = true
		links = append(links, Linkage{TargetErrorID: target, Status: "not_linked", ReasonCode: string(code)})
		return nil
	}
	for _, ob := range observations.Corrections {
		if !validID(ob.EventID, 256) || ids[ob.EventID] || target == "" || ob.TargetErrorID != target || ob.Question != a.Input.Current || !validID(ob.Reason, p.MaxStringBytes) {
			return command, links, nil, ErrInvalid
		}
		record, ok := l.State.Errors[ob.TargetErrorID]
		if !ok || record.SessionID != r.Owner.SessionID || record.TopicID != l.State.CurrentTopic || record.FirstQuestion >= r.QuestionIndex {
			return command, links, nil, ErrInvalid
		}
		switch ob.Kind {
		case interviewstate.Corrected, interviewstate.PartlyCorrected, interviewstate.StillIncorrect, interviewstate.Unconfirmed, interviewstate.VerificationFailed:
		default:
			return command, links, nil, ErrInvalid
		}
		if ob.Kind == interviewstate.VerificationFailed {
			if ob.FactIndex != nil || ob.NoFactReason != "" || a.Fact.Status == feedback.Succeeded || a.Fact.Error == nil {
				return command, links, nil, ErrInvalid
			}
			item := repo.EventPayload{ID: ob.EventID, Kind: ob.Kind, TopicID: record.TopicID, QuestionIndex: r.QuestionIndex, TargetErrorID: record.ID, FailureRun: &repo.RunRef{Current: true}, Reason: ob.Reason}
			if err = appendEvent(item, nil); err != nil {
				return command, links, nil, err
			}
			ids[ob.EventID] = true
			recorded = true
			links = append(links, Linkage{TargetErrorID: record.ID, Status: "applied", ReasonCode: "explicit_verification_failure"})
			continue
		}
		if !command.Adopt || a.Fact.Status != feedback.Succeeded {
			links = append(links, Linkage{TargetErrorID: record.ID, Status: "not_linked", ReasonCode: "assessment_unavailable"})
			continue
		}
		if len(claims) == 0 || ob.FactIndex == nil {
			if ob.NoFactReason != "" && ob.Kind != interviewstate.Unconfirmed {
				return command, links, nil, ErrInvalid
			}
			if err = noFact(ob.EventID, ob.Reason, ob.NoFactReason); err != nil {
				return command, links, nil, err
			}
			continue
		}
		if ob.NoFactReason != "" {
			return command, links, nil, ErrInvalid
		}
		index := *ob.FactIndex
		if index < 0 || index >= len(claims) || related[index] != "" || unrelated[index] {
			return command, links, nil, ErrInvalid
		}
		related[index] = record.ID
		relatedEvents[index] = ob.EventID
		fact := claims[index]
		ref := a.Input.Current
		item := repo.EventPayload{ID: ob.EventID, Kind: ob.Kind, TopicID: record.TopicID, QuestionIndex: r.QuestionIndex, TargetErrorID: record.ID, Fact: &fact, AnswerRef: &ref, SourceRun: &repo.RunRef{Current: true}, SourceFactIndex: &index, Reason: ob.Reason}
		if err = appendEvent(item, &fact); err != nil {
			return command, links, nil, err
		}
		ids[ob.EventID] = true
		recorded = true
		links = append(links, Linkage{TargetErrorID: record.ID, FactIndex: &index, Status: "applied", ReasonCode: "explicit_current_fact"})
	}
	if target != "" && !recorded {
		if command.Adopt && a.Fact.Status == feedback.Succeeded {
			if err = noFact(eventID(r, "unconfirmed", 0), "current answer has no explicit associated fact; provisional correction remains unconfirmed", ""); err != nil {
				return command, links, nil, err
			}
		} else {
			links = append(links, Linkage{TargetErrorID: target, Status: "not_linked", ReasonCode: "assessment_unavailable"})
		}
	}
	if command.Adopt && a.Fact.Status == feedback.Succeeded {
		for index, fact := range claims {
			if fact.Verdict != intervieweval.VerdictIncorrect || related[index] != "" {
				continue
			}
			if observations.Discovery != nil && !selected[index] {
				i := index
				links = append(links, Linkage{FactIndex: &i, Status: "not_linked", ReasonCode: "semantic_repeat_or_uncertain"})
				continue
			}
			if target != "" && !unrelated[index] {
				i := index
				unclassified[index] = true
				links = append(links, Linkage{TargetErrorID: target, FactIndex: &i, Status: "not_linked", ReasonCode: "claim_identity_unclassified"})
				continue
			}
			index, fact := index, fact
			ref := a.Input.Current
			id := eventID(r, "discover", index)
			if ids[id] {
				return command, links, nil, ErrInvalid
			}
			ids[id] = true
			item := repo.EventPayload{ID: id, Kind: interviewstate.Discover, TopicID: l.State.CurrentTopic, QuestionIndex: r.QuestionIndex, TargetErrorID: interviewstate.ErrorID(r.Owner.SessionID, r.QuestionIndex, index), FactIndex: index, Fact: &fact, AnswerRef: &ref, SourceRun: &repo.RunRef{Current: true}, SourceFactIndex: &index, Reason: "adopted provisional model fact; not authoritative evidence"}
			if err = appendEvent(item, &fact); err != nil {
				return command, links, nil, err
			}
		}
	}
	var blocked error
	if draft != nil && (draft.Strategy == strategy.Corrective || draft.Strategy == strategy.Clarification) {
		if a.SelectedFactIndex == nil {
			return command, links, nil, ErrInvalid
		}
		index := *a.SelectedFactIndex
		if old := related[index]; old != "" {
			draft.TargetErrorID = old
			proof := relatedEvents[index]
			draft.AssociationEventID = &proof
		} else if observations.Discovery != nil && draft.Strategy == strategy.Clarification && target == "" && index >= 0 && index < len(claims) && claims[index].Verdict == intervieweval.VerdictUnknown {
			// A new unconfirmed claim may be clarified without inventing an ErrorID.
		} else if observations.Discovery != nil && !selected[index] || target != "" && (unclassified[index] || !unrelated[index]) {
			blocked = ErrAssociationUnavailable
		} else if draft.Strategy == strategy.Corrective {
			draft.TargetErrorID = interviewstate.ErrorID(r.Owner.SessionID, r.QuestionIndex, index)
			if _, ok := state.Errors[draft.TargetErrorID]; !ok {
				return command, links, nil, ErrInvalid
			}
		}
	}
	if draft != nil && blocked == nil {
		preflight := interviewstate.Event{ID: eventID(r, "publication_preflight", 0), SessionID: r.Owner.SessionID, TopicID: draft.TopicID, Kind: interviewstate.QuestionPublished, QuestionIndex: draft.QuestionIndex, TargetErrorID: draft.TargetErrorID, Strategy: draft.Strategy, Reason: "service publication preflight only"}
		if _, err := interviewstate.Apply(state, preflight); err != nil {
			blocked = ErrInvalid
		}
	}
	return command, links, blocked, nil
}
