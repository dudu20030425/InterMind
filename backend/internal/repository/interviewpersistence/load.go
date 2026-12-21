package interviewpersistence

import (
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	"ai-eino-interview-agent/internal/model"
	"gorm.io/gorm"
)

type dialogueRow struct {
	ID            uint64
	UserID        uint64
	ReportID      uint64
	QuestionIndex *int32
	Question      string
	Answer        string
}

func load(tx *gorm.DB, k OwnerKey, root model.InterviewStateSession) (LoadedSession, error) {
	var zero LoadedSession
	s, err := p.Decode[p.SnapshotDTO](root.SnapshotJSON)
	if err != nil || s.Scope != k {
		return zero, ErrCorruptState
	}
	h, err := p.Hash(s)
	if err != nil || h != root.SnapshotHash || root.UserID != k.UserID || root.ReportID != k.ReportID || root.SessionID != k.SessionID || root.SchemaVersion != s.SchemaVersion || root.Version != s.Version || root.LastEventSeq != s.LastEventSeq || root.LedgerHash != s.LedgerHash || root.TotalLimit != s.TotalLimit || root.PublishedCount != s.Published || root.DefaultFollowUpLimit != s.DefaultFollowUpLimit || root.CurrentTopicID != s.CurrentTopic || root.Ended != s.Ended {
		return zero, ErrCorruptState
	}
	if root.Phase != "active" && root.Phase != "closed" {
		return zero, ErrCorruptState
	}
	if (root.Phase == "closed") != s.Ended || (root.Phase == "closed" && root.ReadyVersion == nil) || (root.ReadyVersion != nil && (root.Phase != "closed" || *root.ReadyVersion != s.Version)) {
		return zero, ErrCorruptState
	}
	j, err := decodeJournal(root.CommandsJSON, root.CommandsHash, root.Version)
	if err != nil {
		return zero, err
	}
	project, err := projectBindingFromJournal(j, k)
	if err != nil {
		return zero, err
	}
	l := LoadedSession{Project: project, Snapshot: s, Events: []p.EventDTO{}, Sources: p.SourceData{Dialogues: []p.DialogueSource{}, Runs: []p.AssessmentDTO{}, CanonicalRuns: []p.CanonicalRun{}}, Publications: []model.InterviewQuestionPublication{}, ReadyVersion: root.ReadyVersion, PendingDialogues: []PendingDialogue{}}
	var runs []model.InterviewAssessmentRun
	if err = owned(tx, k).Order("id ASC").Find(&runs).Error; err != nil {
		return zero, databaseError(err)
	}
	for _, r := range runs {
		a, e := decodeRun(r, k, s.Version)
		if e != nil {
			return zero, e
		}
		l.Sources.Runs = append(l.Sources.Runs, a)
	}
	if err = owned(tx, k).Order("question_index ASC").Find(&l.Publications).Error; err != nil {
		return zero, databaseError(err)
	}
	for _, q := range l.Publications {
		if q.UserID != k.UserID || q.ReportID != k.ReportID || q.SessionID != k.SessionID || q.SchemaVersion != 1 || q.BaseVersion >= root.Version || q.QuestionIndex <= 0 {
			return zero, ErrCorruptState
		}
		pin, e := pinTuple(q.CanonicalRunID, q.CanonicalAttemptID, q.CanonicalContentHash, &l, q.QuestionIndex)
		if e != nil {
			return zero, e
		}
		if pin != nil {
			a, _ := findRun(&l, pin.RunID)
			if !usable(a) || q.TerminalRunID == nil || *q.TerminalRunID != pin.RunID {
				return zero, ErrCorruptState
			}
			l.Sources.CanonicalRuns = append(l.Sources.CanonicalRuns, *pin)
		}
		if _, e = pinTuple(q.TerminalRunID, q.TerminalAttemptID, q.TerminalContentHash, &l, q.QuestionIndex); e != nil {
			return zero, e
		}
	}
	var dialogues []dialogueRow
	if err = tx.Table("interview_dialogues").Select("id, user_id, report_id, question_index, question, answer").Where("user_id = ? AND report_id = ?", k.UserID, k.ReportID).Order("question_index ASC").Find(&dialogues).Error; err != nil {
		return zero, databaseError(err)
	}
	seenQuestions := map[int32]bool{}
	for _, d := range dialogues {
		if d.QuestionIndex == nil {
			return zero, ErrCorruptState
		}
		if d.UserID != k.UserID || d.ReportID != k.ReportID || seenQuestions[*d.QuestionIndex] || *d.QuestionIndex <= 0 || int64(*d.QuestionIndex) > int64(s.Published)+1 {
			return zero, ErrCorruptState
		}
		seenQuestions[*d.QuestionIndex] = true
		source := p.DialogueSource{Scope: k, ID: d.ID, QuestionIndex: *d.QuestionIndex, Question: d.Question, Answer: d.Answer}
		if *d.QuestionIndex > s.Published {
			l.PendingDialogues = append(l.PendingDialogues, PendingDialogue{Dialogue: source})
		} else {
			l.Sources.Dialogues = append(l.Sources.Dialogues, source)
		}
	}
	var rows []model.InterviewStateEvent
	if err = owned(tx, k).Order("event_seq ASC").Find(&rows).Error; err != nil {
		return zero, databaseError(err)
	}
	for _, r := range rows {
		e, err := decodeEvent(r, k)
		if err != nil {
			return zero, err
		}
		l.Events = append(l.Events, e)
	}
	if err = loadHybrid(tx, k, j, &l); err != nil {
		return zero, err
	}
	// Runs not chosen as canonical still need full source/business validation.
	for _, a := range l.Sources.Runs {
		if err = p.ValidateAssessment(a, l.Sources); err != nil {
			return zero, ErrCorruptState
		}
	}
	l.State, err = p.Restore(s, l.Events, l.Sources)
	if err != nil {
		return zero, ErrCorruptState
	}
	if err = validatePublications(&l, j); err != nil {
		return zero, err
	}
	if err = validateReceipts(j, &l, runs); err != nil {
		return zero, err
	}
	if err = validateCommandLedger(j, &l); err != nil {
		return zero, err
	}
	if err = validatePendingDialogues(&l, j); err != nil {
		return zero, err
	}
	return l, nil
}
func validateReceipts(j commandJournal, l *LoadedSession, rows []model.InterviewAssessmentRun) error {
	var last uint64
	runIDs := map[uint64]bool{}
	for _, c := range j.Commands {
		r := c.Receipt
		if (r.FirstEventSeq == nil) != (r.LastEventSeq == nil) {
			return ErrCorruptState
		}
		if r.FirstEventSeq != nil {
			if *r.FirstEventSeq != last+1 || *r.LastEventSeq < *r.FirstEventSeq || *r.LastEventSeq > uint64(len(l.Events)) {
				return ErrCorruptState
			}
			for seq := *r.FirstEventSeq; seq <= *r.LastEventSeq; seq++ {
				if l.Events[seq-1].AppliedVersion != r.Version {
					return ErrCorruptState
				}
			}
			last = *r.LastEventSeq
		}
		if r.RunID != nil {
			found := false
			for _, row := range rows {
				if row.ID == *r.RunID {
					found = true
					if row.AppliedVersion != r.Version {
						return ErrCorruptState
					}
				}
			}
			if !found {
				return ErrCorruptState
			}
			if runIDs[*r.RunID] {
				return ErrCorruptState
			}
			runIDs[*r.RunID] = true
			if _, err := findRun(l, *r.RunID); err != nil {
				return ErrCorruptState
			}
		}
	}
	if last != l.Snapshot.LastEventSeq || len(runIDs) != len(l.Sources.Runs) {
		return ErrCorruptState
	}
	return nil
}
func validatePublications(l *LoadedSession, j commandJournal) error {
	confirmed := 0
	for _, q := range l.Publications {
		if q.QuestionIndex > l.State.Published+1 {
			return ErrCorruptState
		}
		proof, err := preparedAssociation(j, q.QuestionIndex)
		if err != nil {
			return err
		}
		if _, err := sourceDecision(q, l, proof); err != nil {
			return err
		}
		hasAnswer := false
		for _, d := range l.Sources.Dialogues {
			if d.QuestionIndex == q.QuestionIndex {
				hasAnswer = true
				if q.DialogueID != nil && *q.DialogueID != d.ID {
					return ErrCorruptState
				}
			}
		}
		if q.DialogueID == nil {
			if q.QuestionDraft == nil || q.CanonicalRunID != nil || q.TerminalRunID != nil {
				return ErrCorruptState
			}
			h, err := p.TextHash(*q.QuestionDraft)
			if err != nil || h != q.QuestionHash {
				return ErrCorruptState
			}
		} else {
			if q.QuestionDraft != nil || !hasAnswer {
				return ErrCorruptState
			}
			for _, d := range l.Sources.Dialogues {
				if d.ID == *q.DialogueID {
					h, err := p.TextHash(d.Question)
					if err != nil || h != q.QuestionHash {
						return ErrCorruptState
					}
				}
			}
		}
		errDTO, err := deliveryError(q.DeliveryErrorJSON)
		if err != nil {
			return err
		}
		status := DeliveryStatus(q.DeliveryStatus)
		switch status {
		case Prepared:
			if q.DeliveryAttemptID != nil || errDTO != nil {
				return ErrCorruptState
			}
		case Sending, Written:
			if q.DeliveryAttemptID == nil || errDTO != nil {
				return ErrCorruptState
			}
		case SendFailed, Uncertain:
			if q.DeliveryAttemptID == nil || errDTO == nil {
				return ErrCorruptState
			}
		case Confirmed:
			confirmed++
			if q.DeliveryAttemptID == nil || errDTO != nil || q.PublishedEventID == nil || q.ConfirmationBasis == nil || q.ConfirmationRef == nil {
				return ErrCorruptState
			}
			if *q.ConfirmationBasis != "server_write_accepted" && *q.ConfirmationBasis != "client_ack" {
				return ErrCorruptState
			}
			e, ok := l.State.Events[*q.PublishedEventID]
			if !ok || e.Kind != interviewstate.QuestionPublished || e.QuestionIndex != q.QuestionIndex || e.TopicID != q.TopicID || string(e.Strategy) != q.Strategy || e.TargetErrorID != q.TargetErrorID {
				return ErrCorruptState
			}
			question, ok := l.State.Questions[q.QuestionIndex]
			if !ok || question.TopicID != q.TopicID {
				return ErrCorruptState
			}
		case Abandoned:
			if !l.State.Ended || q.QuestionIndex != l.State.Published+1 {
				return ErrCorruptState
			}
		default:
			return ErrCorruptState
		}
		if status != Confirmed && (q.PublishedEventID != nil || q.ConfirmationBasis != nil || q.ConfirmationRef != nil || q.QuestionIndex <= l.State.Published) {
			return ErrCorruptState
		}
		if q.TerminalRunID != nil {
			a, err := findRun(l, *q.TerminalRunID)
			if err != nil || q.DialogueID == nil || a.Input.Current.DialogueID != *q.DialogueID {
				return ErrCorruptState
			}
		}
	}
	if confirmed != int(l.State.Published) {
		return ErrCorruptState
	}
	// A source pin can never be constructed from the snapshot itself.
	if len(l.Snapshot.CanonicalRuns) != len(l.Sources.CanonicalRuns) {
		return ErrCorruptState
	}
	return nil
}
