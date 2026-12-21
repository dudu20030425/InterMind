package interviewpersistence

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	"ai-eino-interview-agent/internal/model"
	"gorm.io/gorm"
)

func checkPrepareRetry(tx *gorm.DB, k OwnerKey, c PrepareQuestionCommand) error {
	var q model.InterviewQuestionPublication
	if err := owned(tx, k).Where("question_index = ?", c.QuestionIndex).Take(&q).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrCorruptState
		}
		return databaseError(err)
	}
	if q.QuestionDraft != nil {
		if *q.QuestionDraft != c.QuestionText {
			return ErrIdempotencyConflict
		}
		return nil
	}
	if q.DialogueID == nil {
		return ErrCorruptState
	}
	var d dialogueRow
	if err := tx.Table("interview_dialogues").Where("id = ? AND user_id = ? AND report_id = ?", *q.DialogueID, k.UserID, k.ReportID).Take(&d).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrCorruptState
		}
		return databaseError(err)
	}
	if d.QuestionIndex == nil || *d.QuestionIndex != c.QuestionIndex || d.Question != c.QuestionText {
		return ErrIdempotencyConflict
	}
	return nil
}

func (r *MySQL) PrepareQuestion(ctx context.Context, k OwnerKey, m CommandMeta, c PrepareQuestionCommand) (CommitReceipt, error) {
	c, err := freeze(c)
	if err != nil || !validID(c.TopicID, 256) || strings.TrimSpace(c.QuestionText) == "" || len(c.QuestionText) > 65535 {
		return CommitReceipt{}, ErrInvalid
	}
	h, err := p.TextHash(c.QuestionText)
	if err != nil {
		return CommitReceipt{}, ErrInvalid
	}
	return r.mutate(ctx, k, m, "prepare", c, func(tx *gorm.DB, w *working, _ *CommitReceipt) error {
		if c.QuestionIndex != w.loaded.State.Published+1 || w.loaded.State.Published >= w.loaded.State.TotalLimit {
			return ErrInvalid
		}
		for _, q := range w.loaded.Publications {
			if q.QuestionIndex == c.QuestionIndex {
				return ErrIdempotencyConflict
			}
		}
		q := model.InterviewQuestionPublication{UserID: k.UserID, ReportID: k.ReportID, SessionID: k.SessionID, SchemaVersion: 1, QuestionIndex: c.QuestionIndex, TopicID: c.TopicID, Strategy: string(c.Strategy), TargetErrorID: c.TargetErrorID, Initial: c.Initial, SourceRunID: c.SourceRunID, BaseVersion: w.root.Version, QuestionHash: h, QuestionDraft: &c.QuestionText, DeliveryStatus: string(Prepared)}
		if _, err := sourceDecision(q, &w.loaded, c.AssociationEventID); err != nil {
			return invalid("question is not backed by a generated decision/hash")
		}
		if !c.Initial {
			a, _ := findRun(&w.loaded, *c.SourceRunID)
			budget, e := w.loaded.State.Budget()
			if e != nil || a.Decision.Budget != budget {
				return invalid("question uses a changed budget")
			}
		}
		if c.Strategy == strategy.NewTopic {
			if _, exists := w.loaded.State.Topics[c.TopicID]; exists || c.TargetErrorID != "" {
				return ErrInvalid
			}
		} else {
			if c.TopicID != w.loaded.State.CurrentTopic {
				return ErrInvalid
			}
			if c.Strategy == strategy.Corrective {
				a, _ := findRun(&w.loaded, *c.SourceRunID)
				record, ok := w.loaded.State.Errors[c.TargetErrorID]
				if !ok || record.TopicID != c.TopicID {
					return ErrInvalid
				}
				matched := c.AssociationEventID != nil
				for _, b := range w.loaded.Snapshot.ErrorSources {
					if b.ErrorID == record.ID && b.Source.RunID == a.RunID && a.SelectedFactIndex != nil && b.Source.FactIndex == *a.SelectedFactIndex {
						matched = true
					}
				}
				if !matched {
					return ErrInvalid
				}
			}
		}
		// Apply on a copy validates publication legality, but planning does not
		// actually consume counters or transition an error to Challenged.
		test := interviewstate.Event{ID: "prepare-check:" + m.ID, SessionID: k.SessionID, TopicID: c.TopicID, Kind: interviewstate.QuestionPublished, QuestionIndex: c.QuestionIndex, TargetErrorID: c.TargetErrorID, Strategy: c.Strategy, Reason: "publication preflight"}
		if _, err = interviewstate.Apply(w.loaded.State, test); err != nil {
			return ErrInvalid
		}
		if err = tx.Create(&q).Error; err != nil {
			return databaseError(err)
		}
		w.loaded.Publications = append(w.loaded.Publications, q)
		return nil
	})
}
func (r *MySQL) RecordDelivery(ctx context.Context, k OwnerKey, m CommandMeta, c DeliveryCommand) (CommitReceipt, error) {
	c, err := freeze(c)
	if err != nil || !validID(c.AttemptID, 128) {
		return CommitReceipt{}, ErrInvalid
	}
	if _, err = p.RestoreError(c.Error); err != nil {
		return CommitReceipt{}, ErrInvalid
	}
	return r.mutate(ctx, k, m, "delivery", c, func(tx *gorm.DB, w *working, _ *CommitReceipt) error {
		q, err := findPublication(&w.loaded, c.QuestionIndex)
		if err != nil {
			return err
		}
		if q.DeliveryStatus == string(Uncertain) {
			return ErrPublicationUncertain
		}
		switch c.Status {
		case Sending:
			if q.DeliveryStatus != string(Prepared) || q.DeliveryAttemptID != nil || c.Error != nil {
				return ErrInvalid
			}
			q.DeliveryAttemptID = &c.AttemptID
		case Written, SendFailed, Uncertain:
			if q.DeliveryStatus != string(Sending) || q.DeliveryAttemptID == nil || *q.DeliveryAttemptID != c.AttemptID {
				return ErrInvalid
			}
			if (c.Status == Written) != (c.Error == nil) {
				return ErrInvalid
			}
		default:
			return ErrInvalid
		}
		q.DeliveryStatus = string(c.Status)
		q.DeliveryErrorJSON = nil
		if c.Error != nil {
			q.DeliveryErrorJSON, err = json.Marshal(c.Error)
			if err != nil {
				return ErrInvalid
			}
		}
		return savePublication(tx, k, q)
	})
}
func (r *MySQL) ConfirmPublication(ctx context.Context, k OwnerKey, m CommandMeta, c ConfirmationCommand) (CommitReceipt, error) {
	c, err := freeze(c)
	if err != nil || !validID(c.EventID, 256) || !validID(c.AttemptID, 128) || !validID(c.Reference, 256) || (c.Basis != "server_write_accepted" && c.Basis != "client_ack") || strings.TrimSpace(c.Reason) == "" {
		return CommitReceipt{}, ErrInvalid
	}
	return r.mutate(ctx, k, m, "confirm", c, func(tx *gorm.DB, w *working, _ *CommitReceipt) error {
		q, err := findPublication(&w.loaded, c.QuestionIndex)
		if err != nil {
			return err
		}
		if q.DeliveryStatus == string(Uncertain) || q.DeliveryStatus == string(Sending) {
			return ErrPublicationUncertain
		}
		if q.DeliveryStatus != string(Written) || q.DeliveryAttemptID == nil || *q.DeliveryAttemptID != c.AttemptID {
			return ErrInvalid
		}
		proof, err := preparedAssociation(w.journal, q.QuestionIndex)
		if err != nil {
			return err
		}
		if _, err = sourceDecision(*q, &w.loaded, proof); err != nil {
			return err
		}
		item := EventPayload{ID: c.EventID, TopicID: q.TopicID, Kind: interviewstate.QuestionPublished, QuestionIndex: q.QuestionIndex, TargetErrorID: q.TargetErrorID, Strategy: strategy.Strategy(q.Strategy), Reason: c.Reason}
		if err = appendEvents(tx, w, []EventPayload{item}, 0, true, false); err != nil {
			return err
		}
		q.DeliveryStatus = string(Confirmed)
		q.PublishedEventID = &c.EventID
		q.ConfirmationBasis = &c.Basis
		q.ConfirmationRef = &c.Reference
		// Publication consumes the FSM budget exactly once; only now may its
		// already-saved original answer become a normal assessment source.
		confirmPending(&w.loaded, c.QuestionIndex)
		return savePublication(tx, k, q)
	})
}
