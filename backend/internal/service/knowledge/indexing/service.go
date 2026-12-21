package indexing

import (
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"context"
	"reflect"
)

type Service struct {
	config ImportConfig
	embed  EmbeddingBackend
	milvus milvusAdapter
}

// NewService freezes trusted initialization data and performs no IO. Dedicated
// DB binding must remain immutable; no read Principal is accepted as write proof.
func NewService(cfg ImportConfig, embed EmbeddingBackend, bound BoundClient) (*Service, error) {
	if cfg.BatchSize == 0 {
		cfg.BatchSize = DefaultBatchSize
	}
	if !validConfig(cfg) || nilValue(embed) || nilValue(bound.Client) || bound.Database != cfg.Database {
		return nil, ErrConfig
	}
	if cfg.ApprovedDocument.TechnicalApplicability.Versions != nil {
		cfg.ApprovedDocument.TechnicalApplicability.Versions = append([]string{}, cfg.ApprovedDocument.TechnicalApplicability.Versions...)
	}
	return &Service{config: cfg, embed: embed, milvus: milvusAdapter{client: bound.Client, config: cfg}}, nil
}

func physicalName(s string) bool {
	if len(s) == 0 || len(s) > 255 {
		return false
	}
	for i, c := range []byte(s) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func validConfig(c ImportConfig) bool {
	s, d := c.Source, c.ApprovedDocument
	if len(s.Scope.KnowledgeBaseID) > document.MaxIdentityFieldBytes || len(s.Scope.ProjectID) > document.MaxIdentityFieldBytes ||
		len(s.SourceID) > document.MaxIdentityFieldBytes || len(s.Title) > document.MaxMetadataBytes || len(s.URI) > document.MaxMetadataBytes ||
		len(d.Revision) > document.MaxIdentityFieldBytes || len(d.TechnicalApplicability.Versions) > document.MaxApplicableVersions {
		return false
	}
	for _, v := range d.TechnicalApplicability.Versions {
		if len(v) > document.MaxVersionLabelBytes {
			return false
		}
	}
	return c.Scope == s.Scope && c.Scope == d.Scope && s.SourceID == d.SourceID &&
		s.ValidateForEvidence() == nil && d.Validate() == nil && c.Profile.Validate() == nil &&
		physicalName(c.Database) && physicalName(c.Collection) && validText(c.SplitterVersion, document.MaxSplitterBytes) &&
		c.BatchSize > 0 && c.BatchSize <= MaxBatchSize
}

// Index is the only write entry. There is no exported prepared plan or arbitrary
// record writer: all vectors are validated before the first Insert is attempted.
func (s *Service) Index(ctx context.Context, b document.DocumentBundle) (Result, error) {
	if err := contextError(ctx); err != nil {
		return Result{}, err
	}
	if s == nil || !validConfig(s.config) || nilValue(s.embed) || nilValue(s.milvus.client) {
		return Result{}, ErrConfig
	}
	if err := document.ValidateBundle(b); err != nil {
		return Result{}, ErrDocument
	}
	if b.Source.Scope != s.config.Scope || b.Source != s.config.Source || b.Source.ValidateForEvidence() != nil ||
		!reflect.DeepEqual(b.Document, s.config.ApprovedDocument) || b.SplitterVersion != s.config.SplitterVersion {
		return Result{}, ErrAuthorization
	}
	if err := contextError(ctx); err != nil {
		return Result{}, err
	}
	if err := s.milvus.checkSchema(ctx); err != nil {
		return Result{}, err
	}
	records, err := prepareRecords(b, s.config)
	if err != nil {
		return Result{}, err
	}
	if err := embedRecords(ctx, s.embed, records, s.config); err != nil {
		return Result{}, err
	}
	return s.milvus.write(ctx, records)
}
