package mianshi

import (
	"context"

	"ai-eino-interview-agent/chatApp/chat"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/internal/infrastructure/localembedding"
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
	"ai-eino-interview-agent/internal/perfdiag"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	projectrepo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
	"github.com/cloudwego/eino/components/model"
)

// ProductionProjectOptimizationDependencies are fixed process-level services
// provisioned by the isolated full-version startup.
type ProductionProjectOptimizationDependencies struct {
	ProjectRepository *projectrepo.MySQL
	SessionRepository repo.HybridRepository
	Index             *privateindex.LocalProduction
	Embedding         *localembedding.LocalOllama
	TotalQuestions    int32
}

type productionProjectOptimizationFactory struct {
	projectRepository *projectrepo.MySQL
	sessionRepository repo.HybridRepository
	index             *privateindex.LocalProduction
	embedding         *localembedding.LocalOllama
	totalQuestions    int32
}

// NewProductionProjectOptimizationFactory builds per-request, version-bound
// project interview dependencies from the checked local Milvus/Ollama runtime.
func NewProductionProjectOptimizationFactory(
	deps ProductionProjectOptimizationDependencies,
) (ProjectOptimizationFactory, error) {
	if deps.ProjectRepository == nil || deps.SessionRepository == nil ||
		deps.Index == nil || deps.Embedding == nil {
		return nil, ErrProjectOptimizationUnavailable
	}
	total := deps.TotalQuestions
	if total == 0 {
		total = 20
	}
	if total < 1 || total > 20 {
		return nil, ErrProjectOptimizationUnavailable
	}
	return &productionProjectOptimizationFactory{
		projectRepository: deps.ProjectRepository,
		sessionRepository: deps.SessionRepository,
		index:             deps.Index,
		embedding:         deps.Embedding,
		totalQuestions:    total,
	}, nil
}

func (f *productionProjectOptimizationFactory) BuildProjectInterview(
	ctx context.Context,
	request ProjectOptimizationRequest,
) (OptimizationOptions, error) {
	campus := IsCampusInterview(request.Type, request.Domain)
	if f == nil || ctx == nil || request.UserID == 0 || request.ReportID == 0 ||
		request.SessionID == "" || request.Binding == nil || request.Binding.Validate() != nil ||
		request.Binding.OwnerID != uint64(request.UserID) || request.Binding.Fixture ||
		request.Binding.Mode != fv.LocalProjectBindingV1 ||
		(!campus && (request.Type != "专项面试" || request.Domain != "Python")) ||
		!availableTransport(request.Transport) {
		return OptimizationOptions{}, ErrProjectOptimizationUnavailable
	}

	boundary, err := rag.NewLocalProductionBoundary(f.projectRepository, request.Binding.OwnerID, f.index)
	if err != nil {
		return OptimizationOptions{}, err
	}
	snapshot, err := boundary.PrepareProduction(ctx, request.Binding.ProjectID, request.Binding.VersionID)
	if err != nil {
		return OptimizationOptions{}, err
	}
	queryBytes := f.embedding.Spec().MaxInputBytes
	if queryBytes > 4096 {
		queryBytes = 4096
	}
	queryEmbedding, err := rag.NewLocalQueryEmbedding(boundary, f.embedding, queryBytes, 0, "", nil)
	if err != nil {
		return OptimizationOptions{}, err
	}
	adapter, err := rag.NewLocalProductionAdapter(boundary, perfdiag.RetrievalTimeout)
	if err != nil {
		return OptimizationOptions{}, err
	}
	vectorRetriever, err := rag.NewVectorRetriever(queryEmbedding, adapter, perfdiag.RetrievalTimeout)
	if err != nil {
		return OptimizationOptions{}, err
	}
	keywordRetriever, err := rag.NewKeywordRetriever(boundary, perfdiag.RetrievalTimeout)
	if err != nil {
		return OptimizationOptions{}, err
	}
	symbolRetriever, err := rag.NewSymbolRetriever(boundary, perfdiag.RetrievalTimeout)
	if err != nil {
		return OptimizationOptions{}, err
	}
	hybrid, err := rag.NewHybridRetriever(vectorRetriever, keywordRetriever, symbolRetriever, perfdiag.RetrievalTimeout)
	if err != nil {
		return OptimizationOptions{}, err
	}

	models := make([]model.ToolCallingChatModel, 6)
	for i := range models {
		created, modelErr := chat.CreatOpenAiChatModel(ctx, request.UserID)
		if modelErr != nil {
			return OptimizationOptions{}, modelErr
		}
		models[i] = created
	}

	factory, err := NewProjectOptimizationFactory(ProjectOptimizationDependencies{
		ProjectRepository: f.projectRepository,
		SessionRepository: f.sessionRepository,
		Snapshot:          snapshot,
		Hybrid:            hybrid,
		TopicModel:        models[0],
		QuestionModel:     models[1],
		AtomicModel:       models[2],
		SemanticModel:     models[3],
		AssociationModel:  models[4],
		QualityModel:      models[5],
		TotalQuestions:    f.totalQuestions,
		Transport:         request.Transport,
	})
	if err != nil {
		return OptimizationOptions{}, err
	}
	return factory.BuildProjectInterview(ctx, request)
}
