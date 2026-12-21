package application

import (
	"context"
	"time"

	p "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/infrastructure/localembedding"
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
	repository "ai-eino-interview-agent/internal/repository/project"
	projectservice "ai-eino-interview-agent/internal/service/project"
	"ai-eino-interview-agent/internal/service/project/indexing"
)

// ProductionDependencies cannot authorize startup using a declared spec or an
// injected adapter. Only the checked local capabilities are accepted.
type ProductionDependencies struct {
	Repository *repository.MySQL
	Embedding  p.Embedder
	Index      p.IndexAdapter
	Config     Config
	Schema     string
}

func NewProduction(ctx context.Context, deps ProductionDependencies) (*Runtime, error) {
	if ctx == nil {
		return nil, p.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	model, modelOK := deps.Embedding.(*localembedding.LocalOllama)
	index, indexOK := deps.Index.(*privateindex.LocalProduction)
	if !modelOK || !indexOK || deps.Repository == nil {
		return nil, p.ErrProductionIndexDisabled
	}
	if err := index.CheckUse(index.Target(), model.Spec(), true); err != nil {
		return nil, err
	}
	if err := deps.Repository.VerifyLocalSchema(ctx, deps.Schema); err != nil {
		return nil, err
	}
	indexer, err := indexing.NewLocalProduction(deps.Repository, model, index, deps.Config.IndexWorker)
	if err != nil {
		return nil, err
	}
	cleanup, err := indexing.NewLocalCleanup(deps.Repository, index, 15*time.Second, 4)
	if err != nil {
		return nil, err
	}
	bindings, err := projectservice.NewLocalInterviewBindingResolver(deps.Repository, index)
	if err != nil {
		return nil, err
	}
	return assembleRunners(deps.Repository, bindings, indexer, cleanup, deps.Config)
}
