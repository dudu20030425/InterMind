package interviewpersistence

import (
	"context"
	"reflect"
	"sort"
	"strings"

	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	"gorm.io/gorm"
)

func terminalBundle(l *LoadedSession) ([]p.AssessmentDTO, []int32, error) {
	terminal := []p.AssessmentDTO{}
	unanswered := []int32{}
	for index := int32(1); index <= l.State.Published; index++ {
		q, err := findPublication(l, index)
		if err != nil {
			return nil, nil, ErrCorruptState
		}
		hasAnswer := false
		for _, d := range l.Sources.Dialogues {
			if d.QuestionIndex == index {
				hasAnswer = true
			}
		}
		if !hasAnswer {
			if q.DialogueID != nil || q.TerminalRunID != nil {
				return nil, nil, ErrCorruptState
			}
			unanswered = append(unanswered, index)
			continue
		}
		if q.TerminalRunID == nil {
			return nil, nil, ErrNotReady
		}
		a, err := findRun(l, *q.TerminalRunID)
		if err != nil {
			return nil, nil, ErrCorruptState
		}
		terminal = append(terminal, a)
	}
	return terminal, unanswered, nil
}
func (r *MySQL) Finalize(ctx context.Context, k OwnerKey, m CommandMeta, c FinalizeCommand) (CommitReceipt, error) {
	c, err := freeze(c)
	if err != nil || !validID(c.EndEventID, 256) || strings.TrimSpace(c.Reason) == "" {
		return CommitReceipt{}, ErrInvalid
	}
	sort.Slice(c.Unanswered, func(i, j int) bool { return c.Unanswered[i] < c.Unanswered[j] })
	return r.mutate(ctx, k, m, "finalize", c, func(tx *gorm.DB, w *working, _ *CommitReceipt) error {
		_, unanswered, err := terminalBundle(&w.loaded)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(unanswered, c.Unanswered) {
			return invalid("unanswered questions must be explicitly acknowledged")
		}
		for i := range w.loaded.Publications {
			q := &w.loaded.Publications[i]
			if q.QuestionIndex <= w.loaded.State.Published {
				continue
			}
			if q.DeliveryStatus == string(Sending) || q.DeliveryStatus == string(Written) || q.DeliveryStatus == string(Uncertain) {
				return ErrPublicationUncertain
			}
			if !c.AbandonPrepared || (q.DeliveryStatus != string(Prepared) && q.DeliveryStatus != string(SendFailed)) {
				return ErrNotReady
			}
			q.DeliveryStatus = string(Abandoned)
			if err = savePublication(tx, k, q); err != nil {
				return err
			}
		}
		item := EventPayload{ID: c.EndEventID, TopicID: w.loaded.State.CurrentTopic, Kind: interviewstate.InterviewEnded, QuestionIndex: w.loaded.State.Published, Reason: c.Reason}
		if err = appendEvents(tx, w, []EventPayload{item}, 0, false, true); err != nil {
			return err
		}
		ready := w.root.Version + 1
		w.root.Phase = "closed"
		w.root.ReadyVersion = &ready
		return nil
	})
}
func (r *MySQL) LoadReadyBundle(ctx context.Context, k OwnerKey) (ReadyBundle, error) {
	var out ReadyBundle
	if validateOwner(k) != nil {
		return out, ErrInvalid
	}
	err := r.transaction(ctx, true, func(tx *gorm.DB) error {
		if err := parent(tx, k, false); err != nil {
			return err
		}
		root, err := rootRow(tx, k, false)
		if err != nil {
			return err
		}
		out, err = readyBundle(tx, k, root)
		return err
	})
	if err != nil {
		return ReadyBundle{}, err
	}
	return out, nil
}
