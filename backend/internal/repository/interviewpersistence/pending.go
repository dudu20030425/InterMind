package interviewpersistence

import (
	"strings"

	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
)

// Called only after snapshot, event, publication, receipt and complete command
// provenance audits. Missing/pseudo sending evidence is never repaired here.
func validatePendingDialogues(l *LoadedSession, j commandJournal) error {
	if len(l.PendingDialogues) == 0 {
		return nil
	}
	if len(l.PendingDialogues) != 1 || l.State.Ended || l.ReadyVersion != nil {
		return ErrCorruptState
	}
	v := &l.PendingDialogues[0]
	d := v.Dialogue
	if d.Scope != l.Snapshot.Scope || int64(d.QuestionIndex) != int64(l.State.Published)+1 || d.QuestionIndex > l.State.TotalLimit || strings.TrimSpace(d.Answer) == "" {
		return ErrCorruptState
	}
	if _, err := p.Reference(d); err != nil {
		return ErrCorruptState
	}
	q, err := findPublication(l, d.QuestionIndex)
	if err != nil || q.UserID != d.Scope.UserID || q.ReportID != d.Scope.ReportID || q.SessionID != d.Scope.SessionID || q.DialogueID != nil || q.QuestionDraft == nil || *q.QuestionDraft != d.Question || q.CanonicalRunID != nil || q.TerminalRunID != nil || q.DeliveryAttemptID == nil || !validID(*q.DeliveryAttemptID, 128) {
		return ErrCorruptState
	}
	h, err := p.TextHash(d.Question)
	if err != nil || h != q.QuestionHash {
		return ErrCorruptState
	}
	switch DeliveryStatus(q.DeliveryStatus) {
	case Sending, Written, Uncertain:
	default:
		return ErrCorruptState
	}
	for _, a := range l.Sources.Runs {
		if a.Input.Current.QuestionIndex == d.QuestionIndex || a.Input.Current.DialogueID == d.ID {
			return ErrCorruptState
		}
	}
	for _, e := range l.Events {
		if e.QuestionIndex >= d.QuestionIndex {
			return ErrCorruptState
		}
	}
	for _, c := range j.Commands {
		if c.Kind != "prepare" {
			continue
		}
		r, e := readBody[storedRequest]([]byte(c.Request))
		if e != nil {
			return e
		}
		body, e := readBody[prepareRequest](r.Body)
		if e != nil {
			return e
		}
		if body.QuestionIndex != d.QuestionIndex {
			continue
		}
		if v.PrepareCommandID != "" || r.Scope != d.Scope || r.ExpectedVersion != q.BaseVersion || c.Receipt.Version != q.BaseVersion+1 || body.QuestionHash != h {
			return ErrCorruptState
		}
		v.PrepareCommandID = c.ID
		v.PrepareVersion = c.Receipt.Version
	}
	if v.PrepareCommandID == "" {
		return ErrCorruptState
	}
	v.PublicationID = q.ID
	v.DeliveryAttemptID = *q.DeliveryAttemptID
	v.DeliveryStatus = DeliveryStatus(q.DeliveryStatus)
	return nil
}

func confirmPending(l *LoadedSession, index int32) {
	remaining := make([]PendingDialogue, 0, len(l.PendingDialogues))
	for _, v := range l.PendingDialogues {
		if v.Dialogue.QuestionIndex == index {
			l.Sources.Dialogues = append(l.Sources.Dialogues, v.Dialogue)
		} else {
			remaining = append(remaining, v)
		}
	}
	l.PendingDialogues = remaining
}
