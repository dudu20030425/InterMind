package coderag

import (
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

func PrivateSchema(r Registration) (*entity.Schema, error) { return privateindex.PrivateSchema(r) }
func CompatibleSchema(got *entity.Collection, want *entity.Schema) bool {
	return privateindex.CompatibleSchema(got, want)
}
