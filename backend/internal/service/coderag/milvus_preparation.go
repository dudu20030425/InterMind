package coderag

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

type PrivateIndexSDK = privateindex.SDK
type MilvusPreparation = privateindex.MilvusPreparation
type WriteProgress = privateindex.WriteProgress

func NewMilvusPreparation(r Registration, database string, sdk PrivateIndexSDK, batch int) (*MilvusPreparation, error) {
	return privateindex.NewMilvusPreparation(r, database, sdk, batch)
}
func validRecord(b p.IndexBuild, r p.VectorRecord) bool { return privateindex.ValidRecord(b, r) }
func privateColumns(rs []p.VectorRecord, dim int, v bool) client.ResultSet {
	return privateindex.Columns(rs, dim, v)
}
func searchResult(records []p.VectorRecord, scores []float32) client.SearchResult {
	ids := make([]string, len(records))
	for i, r := range records {
		ids[i] = r.VectorID
	}
	return client.SearchResult{ResultCount: len(records), IDs: entity.NewColumnVarChar("id", ids), Fields: privateColumns(records, 0, false), Scores: scores}
}
