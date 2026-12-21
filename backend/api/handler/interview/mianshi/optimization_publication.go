package mianshi

import (
	"context"
	"errors"
	"fmt"
	"time"

	"ai-eino-interview-agent/internal/perfdiag"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	service "ai-eino-interview-agent/internal/service/interviewpersistence"
)

func (e *InterviewEngine) publishOptimized(ctx context.Context, s *InterviewSession, d *service.Draft) error {
	x := s.optimizationRun
	started := time.Now()
	diag := func(stage, code string) {
		ended := time.Now()
		logPublishDiagnostic(
			x.owner.ReportID,
			d.QuestionIndex-1,
			d.QuestionIndex,
			stage,
			code,
			string(d.Strategy),
			started,
			ended,
			ended.Sub(started),
			errors.Is(ctx.Err(), context.DeadlineExceeded),
		)
	}
	if x.confirmed[d.QuestionIndex] {
		return nil
	}
	if x.sent[d.QuestionIndex] {
		diag("publish_guard", "publication_uncertain")
		return repo.ErrPublicationUncertain
	}
	if !d.Prepared {
		diag("publish_guard", "prepare_missing")
		return fmt.Errorf("question has not been prepared")
	}
	l, err := x.repository.LoadOwned(ctx, x.owner)
	if err != nil {
		diag("publish_load", "load_failed")
		return err
	}
	name := fmt.Sprintf("engine:delivery:%d", d.QuestionIndex)
	sending, err := storageRetry(ctx, func() (service.DeliveryRecord, error) {
		return x.service.RecordSending(ctx, x.owner, repo.CommandMeta{ID: name + ":sending", ExpectedVersion: l.Snapshot.Version}, d.QuestionIndex, name)
	})
	if err != nil {
		diag("publish_send_record", "sending_record_failed")
		return err
	}
	// This local, sole-owner fence is set BEFORE calling the transport. A replayed
	// Sending receipt is never interpreted as permission for another network send.
	x.sent[d.QuestionIndex] = true
	if !s.stagePublication(d.QuestionIndex) {
		diag("publish_guard", "answer_window_rejected")
		return context.Canceled
	}
	sendCtx, sendCancel := context.WithTimeout(ctx, perfdiag.SSEPublishTimeout)
	evidence, sendErr := x.options.Transport.SendQuestion(sendCtx, map[string]interface{}{"type": "question", "index": int(d.QuestionIndex), "total": int(x.options.TotalQuestions), "data": map[string]interface{}{"question_text": d.QuestionText}})
	sendCancel()
	status := evidence.Status
	if status != repo.SendFailed && status != repo.Uncertain && status != repo.Written {
		status = repo.Uncertain
	}
	if status == repo.Written && (sendErr != nil || evidence.Reference == "") {
		status = repo.Uncertain
	}
	if status != repo.Written && sendErr == nil {
		sendErr = ErrWriteEvidenceUnavailable
	}
	persistCtx, cancel := saveContext()
	defer cancel()
	delivery, err := storageRetry(persistCtx, func() (service.DeliveryRecord, error) {
		return x.service.RecordDeliveryResult(persistCtx, x.owner, repo.CommandMeta{ID: name + ":result", ExpectedVersion: sending.Receipt.Version}, d.QuestionIndex, name, status, sendErr)
	})
	if err != nil {
		diag("publish_delivery_record", "delivery_record_failed")
		return errors.Join(sendErr, err)
	}
	if status == repo.SendFailed {
		diag("publish_transport", "send_failed")
		return sendErr
	}
	if status != repo.Written {
		diag("publish_transport", "publication_uncertain")
		return errors.Join(sendErr, repo.ErrPublicationUncertain)
	}
	_, err = storageRetry(persistCtx, func() (repo.CommitReceipt, error) {
		return x.service.ConfirmPublication(persistCtx, x.owner, repo.CommandMeta{ID: name + ":confirm", ExpectedVersion: delivery.Receipt.Version}, repo.ConfirmationCommand{QuestionIndex: d.QuestionIndex, AttemptID: name, EventID: name + ":published", Basis: "server_write_accepted", Reference: evidence.Reference, Reason: "transport explicitly reported server write acceptance; not client receipt"})
	})
	if err != nil {
		diag("publish_confirm", "confirm_failed")
		return err
	}
	x.confirmed[d.QuestionIndex] = true
	if !s.confirmAnswerWindow(d.QuestionIndex) {
		diag("publish_confirm", "answer_window_mismatch")
		return fmt.Errorf("publication answer window mismatch")
	}
	diag("publish_confirm", "published")
	return nil
}
