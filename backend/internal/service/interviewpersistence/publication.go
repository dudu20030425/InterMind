package interviewpersistence

import (
	"context"

	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

func (s *Service) CreateSession(ctx context.Context, k repo.OwnerKey, c repo.CreateCommand) (repo.CommitReceipt, error) {
	if err := s.check(ctx, k); err != nil {
		return repo.CommitReceipt{}, err
	}
	if !validID(c.CommandID, 256) {
		return repo.CommitReceipt{}, ErrInvalid
	}
	return s.repository.CreateOwnedForReport(ctx, k, c)
}
func (s *Service) PrepareInitial(ctx context.Context, k repo.OwnerKey, m repo.CommandMeta, text, topic string) (repo.CommitReceipt, error) {
	if err := s.check(ctx, k); err != nil {
		return repo.CommitReceipt{}, err
	}
	if !validID(m.ID, 256) || !validID(text, 65535) || !validID(topic, 256) {
		return repo.CommitReceipt{}, ErrInvalid
	}
	return s.repository.PrepareQuestion(ctx, k, m, repo.PrepareQuestionCommand{QuestionIndex: 1, QuestionText: text, TopicID: topic, Strategy: strategy.NewTopic, Initial: true})
}
func (s *Service) RecordSending(ctx context.Context, k repo.OwnerKey, m repo.CommandMeta, question int32, attempt string) (DeliveryRecord, error) {
	if err := s.check(ctx, k); err != nil {
		return DeliveryRecord{}, err
	}
	if !validID(m.ID, 256) || !validID(attempt, 128) || question <= 0 {
		return DeliveryRecord{}, ErrInvalid
	}
	r, err := s.repository.RecordDelivery(ctx, k, m, repo.DeliveryCommand{QuestionIndex: question, AttemptID: attempt, Status: repo.Sending})
	if err != nil {
		return DeliveryRecord{}, err
	}
	return DeliveryRecord{Receipt: r, NetworkSendPermitted: false}, nil
}
func (s *Service) RecordDeliveryResult(ctx context.Context, k repo.OwnerKey, m repo.CommandMeta, question int32, attempt string, status repo.DeliveryStatus, cause error) (DeliveryRecord, error) {
	if err := s.check(ctx, k); err != nil {
		return DeliveryRecord{}, err
	}
	if !validID(m.ID, 256) || !validID(attempt, 128) || question <= 0 || (status != repo.Written && status != repo.SendFailed && status != repo.Uncertain) || (status == repo.Written) != (cause == nil) {
		return DeliveryRecord{}, ErrInvalid
	}
	r, err := s.repository.RecordDelivery(ctx, k, m, repo.DeliveryCommand{QuestionIndex: question, AttemptID: attempt, Status: status, Error: p.CaptureError(cause, p.StageWorkflow)})
	if err != nil {
		return DeliveryRecord{}, err
	}
	return DeliveryRecord{Receipt: r, NetworkSendPermitted: false}, nil
}
func (s *Service) ConfirmPublication(ctx context.Context, k repo.OwnerKey, m repo.CommandMeta, c repo.ConfirmationCommand) (repo.CommitReceipt, error) {
	if err := s.check(ctx, k); err != nil {
		return repo.CommitReceipt{}, err
	}
	if !validID(m.ID, 256) {
		return repo.CommitReceipt{}, ErrInvalid
	}
	c, err := copyValue(c)
	if err != nil {
		return repo.CommitReceipt{}, err
	}
	receipt, err := s.repository.ConfirmPublication(ctx, k, m, c)
	if err != nil {
		return receipt, err
	}
	if s.hybrid != nil && s.hybrid.PublishQuestionBasis != nil {
		if err = s.hybrid.PublishQuestionBasis(ctx, k, c.QuestionIndex, c.EventID); err != nil {
			return receipt, err
		}
	}
	return receipt, nil
}
func (s *Service) Finalize(ctx context.Context, k repo.OwnerKey, m repo.CommandMeta, c repo.FinalizeCommand) (FinishResult, error) {
	if err := s.check(ctx, k); err != nil {
		return FinishResult{}, err
	}
	if !validID(m.ID, 256) {
		return FinishResult{}, ErrInvalid
	}
	c.Unanswered = append([]int32{}, c.Unanswered...)
	r, err := s.repository.Finalize(ctx, k, m, c)
	if err != nil {
		return FinishResult{}, err
	}
	result := FinishResult{Receipt: &r}
	bundle, err := s.LoadReadyBundle(ctx, k)
	if err != nil {
		return result, err
	}
	result.Bundle = &bundle
	return result, nil
}
func (s *Service) LoadReadyBundle(ctx context.Context, k repo.OwnerKey) (repo.ReadyBundle, error) {
	if err := s.check(ctx, k); err != nil {
		return repo.ReadyBundle{}, err
	}
	b, err := s.repository.LoadReadyBundle(ctx, k)
	if err != nil {
		return repo.ReadyBundle{}, err
	}
	if b.Session.Snapshot.Scope != k || b.Session.ReadyVersion == nil || *b.Session.ReadyVersion != b.Version {
		return repo.ReadyBundle{}, repo.ErrCorruptState
	}
	return copyValue(b)
}
