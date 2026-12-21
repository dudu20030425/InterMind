package privateindex

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	"encoding/json"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
	"reflect"
)

// PrivateSchema is an offline specification. It never provisions or loads.
// The profile encoding is private-raw-input-v1: + 64 hex = 85 ASCII bytes.
func PrivateSchema(r Registration) (*entity.Schema, error) {
	if !r.Valid() {
		return nil, d.ErrRequest
	}
	description, _ := json.Marshal(struct {
		Version      int
		Registration Registration
	}{1, r})
	s := entity.NewSchema().WithName(r.Collection).WithDescription(string(description)).WithAutoID(false).WithDynamicFieldEnabled(false)
	for _, f := range []struct {
		name   string
		length int64
	}{{"id", 64}, {"chunk_id", 64}, {"owner_id", 20}, {"project_id", 20}, {"project_version_id", 20}, {"build_id", 64}, {"manifest_hash", 64}, {"embedding_input_hash", 64}, {"embedding_profile", 85}} {
		s.WithField(entity.NewField().WithName(f.name).WithDataType(entity.FieldTypeVarChar).WithMaxLength(f.length).WithIsPrimaryKey(f.name == "id").WithIsAutoID(false))
	}
	s.WithField(entity.NewField().WithName("vector").WithDataType(entity.FieldTypeFloatVector).WithDim(int64(r.Embedding.Dimension)))
	return s, nil
}
func CompatibleSchema(got *entity.Collection, want *entity.Schema) bool {
	if want == nil || got == nil || got.Name != want.CollectionName || got.Schema == nil {
		return false
	}
	s := got.Schema
	if s.CollectionName != want.CollectionName || s.Description != want.Description || s.AutoID || s.EnableDynamicField || len(s.Fields) != len(want.Fields) {
		return false
	}
	fields := map[string]*entity.Field{}
	for _, f := range s.Fields {
		if f == nil || fields[f.Name] != nil {
			return false
		}
		fields[f.Name] = f
	}
	for _, w := range want.Fields {
		f := fields[w.Name]
		if f == nil || f.PrimaryKey != w.PrimaryKey || f.AutoID || f.IsDynamic || f.IsPartitionKey || f.IsClusteringKey || f.DataType != w.DataType || f.ElementType != w.ElementType || !reflect.DeepEqual(f.TypeParams, w.TypeParams) {
			return false
		}
	}
	return true
}
