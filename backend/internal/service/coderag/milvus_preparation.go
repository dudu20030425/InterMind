package coderag

import (
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
)

type PrivateIndexSDK = privateindex.SDK
type MilvusPreparation = privateindex.MilvusPreparation
type WriteProgress = privateindex.WriteProgress

func NewMilvusPreparation(r Registration, database string, sdk PrivateIndexSDK, batch int) (*MilvusPreparation, error) {
	return privateindex.NewMilvusPreparation(r, database, sdk, batch)
}
