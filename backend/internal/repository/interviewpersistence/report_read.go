package interviewpersistence

import (
	"context"
	"errors"

	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/internal/model"
	"gorm.io/gorm"
)

// ReportEventSource preserves command-side provenance absent from EventDTO v1.
// It is derived only after the existing complete recovery/command audit passes.
type ReportEventSource struct {
	EventID  string
	RunID    uint64
	Question *p.DialogueRef
	Reason   UnconfirmedReason
	Error    *p.ErrorDTO
}
type ReportRead struct {
	Legacy       bool
	Bundle       ReadyBundle
	EventSources []ReportEventSource
}

func readyBundle(tx *gorm.DB, k OwnerKey, root model.InterviewStateSession) (ReadyBundle, error) {
	l, err := load(tx, k, root)
	if err != nil {
		return ReadyBundle{}, err
	}
	if len(l.PendingDialogues) > 0 {
		return ReadyBundle{}, ErrPublicationUncertain
	}
	if root.Phase != "closed" || root.ReadyVersion == nil || *root.ReadyVersion != root.Version {
		return ReadyBundle{}, ErrNotReady
	}
	terminal, unanswered, err := terminalBundle(&l)
	if err != nil {
		return ReadyBundle{}, err
	}
	return ReadyBundle{Session: l, Version: root.Version, TerminalAssessments: terminal, Unanswered: unanswered}, nil
}

// ReadReportSnapshot does reads only on the caller's transaction. This permits
// report-cache publication under its parent-row lock without nested transactions.
// A missing feature TABLE is a storage error, never evidence of a legacy record.
func ReadReportSnapshot(tx *gorm.DB, user, report uint64) (ReportRead, error) {
	out := ReportRead{EventSources: []ReportEventSource{}}
	if tx == nil || user == 0 || report == 0 {
		return out, ErrInvalid
	}
	if tx.Statement == nil {
		return out, ErrInvalid
	}
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return out, ErrInvalid
	}
	k := OwnerKey{UserID: user, ReportID: report}
	if err := parent(tx, k, false); err != nil {
		return out, err
	}
	for _, table := range reportFeatureTables {
		if err := probeReportTable(tx, table); err != nil {
			return out, databaseError(err)
		}
	}
	if err := requireCompletedReportMigration(tx); err != nil {
		return out, err
	}
	var root model.InterviewStateSession
	err := tx.Where("report_id = ?", report).Take(&root).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		out.Legacy = true
		return out, nil
	}
	if err != nil {
		return out, databaseError(err)
	}
	if root.UserID != user || root.ReportID != report {
		return out, ErrOwnership
	}
	k.SessionID = root.SessionID
	if validateOwner(k) != nil {
		return out, ErrCorruptState
	}
	out.Bundle, err = readyBundle(tx, k, root)
	if err != nil {
		return out, err
	}
	j, err := decodeJournal(root.CommandsJSON, root.CommandsHash, root.Version)
	if err != nil {
		return out, err
	}
	for _, c := range j.Commands {
		items, err := commandEvents(c, &out.Bundle.Session)
		if err != nil {
			return out, err
		}
		var current uint64
		if c.Receipt.RunID != nil {
			current = *c.Receipt.RunID
		}
		for _, item := range items {
			ref := item.ObservationRun
			if ref == nil {
				ref = item.FailureRun
			}
			if ref == nil {
				continue
			}
			a, err := resolveRunRef(ref, current, &out.Bundle.Session)
			if err != nil {
				return out, ErrCorruptState
			}
			question := a.Input.Current
			out.EventSources = append(out.EventSources, ReportEventSource{EventID: item.ID, RunID: a.RunID, Question: &question, Reason: item.UnconfirmedReason, Error: item.ObservationError})
		}
	}
	return out, nil
}

// ResolveReport verifies persistent report -> session ownership and calls the
// same ReadyBundle/recovery checks as LoadReadyBundle. No session-memory lookup.
func (r *MySQL) ResolveReport(ctx context.Context, user, report uint64) (ReportRead, error) {
	var out ReportRead
	err := r.transaction(ctx, true, func(tx *gorm.DB) error { var err error; out, err = ReadReportSnapshot(tx, user, report); return err })
	return out, err
}
