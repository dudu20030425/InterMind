package mianshi

import (
	"ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/chat"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	service "ai-eino-interview-agent/internal/service/interviewpersistence"
	"context"
)

// Explicit construction only. The default HTTP handler never calls this entry.
func ConfiguredHybridOptimization(ctx context.Context, user uint, repository repo.HybridRepository, transport QuestionTransport, rag *fact.RAGExecutorConfig, topic service.HybridOptions) (OptimizationOptions, error) {
	if ctx == nil || repository == nil || !availableTransport(transport) {
		return OptimizationOptions{}, ErrWriteEvidenceUnavailable
	}
	q, err := chat.CreatOpenAiChatModel(ctx, user)
	if err != nil {
		return OptimizationOptions{}, err
	}
	a, err := chat.CreatOpenAiChatModel(ctx, user)
	if err != nil {
		return OptimizationOptions{}, err
	}
	i, err := chat.CreatOpenAiChatModel(ctx, user)
	if err != nil {
		return OptimizationOptions{}, err
	}
	atomic, err := fact.NewAtomicService(ctx, a)
	if err != nil {
		return OptimizationOptions{}, err
	}
	topic.Fact = &fact.Pipeline{Atomic: atomic, RAG: rag}
	topic.QualityModel, topic.InterviewerModel, topic.AssociationModel = q, i, a
	return OptimizationOptions{Enabled: true, Repository: repository, Hybrid: &topic, Transport: transport}, nil
}
