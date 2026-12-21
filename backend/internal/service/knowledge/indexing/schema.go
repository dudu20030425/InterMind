package indexing

import (
	"encoding/json"
	"reflect"

	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

// ExpectedSchema is an offline specification, never a CreateCollection call.
// Its description pins scope/target/profile/input policy for this v1 collection.
// Future provisioners must create a separate collection, not alter old schemas.
func ExpectedSchema(cfg ImportConfig) (*entity.Schema, error) {
	if cfg.BatchSize == 0 {
		cfg.BatchSize = DefaultBatchSize
	}
	if !validConfig(cfg) {
		return nil, ErrConfig
	}
	manifest := struct {
		SchemaVersion int              `json:"index_schema_version"`
		Scope         storedScope      `json:"scope"`
		Database      string           `json:"database"`
		Collection    string           `json:"collection"`
		Profile       EmbeddingProfile `json:"embedding_profile"`
	}{1, storeScope(cfg.Scope), cfg.Database, cfg.Collection, cfg.Profile}
	description, err := json.Marshal(manifest)
	if err != nil || len(description) > 16384 {
		return nil, ErrConfig
	}
	return entity.NewSchema().WithName(cfg.Collection).WithDescription(string(description)).
		WithAutoID(false).WithDynamicFieldEnabled(false).
		WithField(entity.NewField().WithName("id").WithIsPrimaryKey(true).WithIsAutoID(false).
			WithDataType(entity.FieldTypeVarChar).WithMaxLength(64)).
		WithField(entity.NewField().WithName("content").WithDataType(entity.FieldTypeVarChar).WithMaxLength(4096)).
		WithField(entity.NewField().WithName("metadata").WithDataType(entity.FieldTypeJSON)).
		WithField(entity.NewField().WithName("vector").WithDataType(entity.FieldTypeFloatVector).WithDim(int64(cfg.Profile.Dimension))), nil
}

func matchesSchema(got *entity.Collection, want *entity.Schema) bool {
	if got == nil || got.Name != want.CollectionName || got.Schema == nil {
		return false
	}
	s := got.Schema
	if s.CollectionName != want.CollectionName || s.Description != want.Description || s.AutoID || s.EnableDynamicField || len(s.Fields) != len(want.Fields) {
		return false
	}
	fields := make(map[string]*entity.Field, len(s.Fields))
	for _, f := range s.Fields {
		if f == nil || fields[f.Name] != nil {
			return false
		}
		fields[f.Name] = f
	}
	for _, expected := range want.Fields {
		f := fields[expected.Name]
		if f == nil || f.PrimaryKey != expected.PrimaryKey || f.AutoID || f.IsDynamic || f.IsPartitionKey || f.IsClusteringKey ||
			f.DataType != expected.DataType || f.ElementType != expected.ElementType || !equalParams(f.TypeParams, expected.TypeParams) {
			return false
		}
	}
	return true
}

func equalParams(a, b map[string]string) bool {
	if len(a) == 0 && len(b) == 0 {
		return true // nil and empty server parameter maps are equivalent
	}
	return reflect.DeepEqual(a, b)
}
