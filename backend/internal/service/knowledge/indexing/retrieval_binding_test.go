package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/milvus-io/milvus-sdk-go/v2/client"
)

func TestRetrievalMetadataAndTrustedRecordBinding(t *testing.T) {
	for _, mode := range []string{"invalid_utf8", "large", "duplicate_key", "unknown_field", "missing_field", "null_field", "owner_number", "owner_leading_zero", "owner_overflow", "case_field", "wrong_schema", "unknown_chunk", "scope", "version", "model", "source", "applicability", "locator", "self_consistent_content"} {
		t.Run(mode, func(t *testing.T) {
			h := newRetrievalHarness(t, false)
			kind := error(ErrRetrievedRecord)
			switch mode {
			case "invalid_utf8", "large", "duplicate_key", "unknown_field", "missing_field", "null_field", "owner_number", "owner_leading_zero", "owner_overflow", "case_field", "wrong_schema":
				kind = ErrSearchResult
			}
			h.sdk.searchFn = func(_ context.Context, c searchCall) ([]client.SearchResult, error) {
				row := cloneStored(h.sdk.rows[c.collection][0])
				var md recordMetadata
				if json.Unmarshal(row.Metadata, &md) != nil {
					t.Fatal("fixture")
				}
				switch mode {
				case "unknown_chunk":
					row.ChunkID = domain.ChunkID(strings.Repeat("f", 64))
				case "scope":
					md.Scope.KnowledgeBaseID = "other"
				case "version":
					md.Document.VersionID = domain.VersionID(strings.Repeat("f", 64))
				case "model":
					md.Embedding.Model = "other-model"
				case "source":
					md.Source.Title = "forged source"
				case "applicability":
					md.Document.TechnicalApplicability.Versions = []string{"Go 99"}
				case "locator":
					md.Chunk.Locator.StartByte++
					md.Chunk.Locator.EndByte++
				case "self_consistent_content":
					row.Content = "人工伪造的内部自洽片段\n"
					md.Chunk.ContentHash = domain.ContentHash(digestBytes([]byte(row.Content)))
					md.Chunk.Locator.EndByte = md.Chunk.Locator.StartByte + int64(len(row.Content))
				case "owner_leading_zero":
					md.Scope.OwnerID = "00"
				case "owner_overflow":
					md.Scope.OwnerID = "18446744073709551616"
				case "wrong_schema":
					md.SchemaVersion = 2
				}
				var err error
				row.Metadata, err = json.Marshal(md)
				if err != nil {
					t.Fatal(err)
				}
				if mode == "self_consistent_content" || mode == "locator" {
					score := 0.5
					doc := h.bundle.Document
					candidate := domain.Evidence{Source: h.bundle.Source, Document: doc, Chunk: domain.Chunk{Scope: doc.Scope, DocumentID: doc.DocumentID, VersionID: doc.VersionID, ChunkID: row.ChunkID, ChunkIndex: md.Chunk.ChunkIndex, SplitterVersion: md.Chunk.SplitterVersion, Content: row.Content, ContentHash: md.Chunk.ContentHash, Locator: md.Chunk.Locator}, EmbeddingModel: h.profile.Model, EmbeddingRevision: h.profile.ModelRevision, Metric: h.profile.Metric, Score: &score}
					if err := candidate.Validate(); err != nil {
						t.Fatal("attack must pass existing domain.Evidence.Validate", err)
					}
					t.Log("SELF_CONSISTENT_ATTACK passes domain validation, must fail frozen-record comparison: " + mode)
				}
				switch mode {
				case "invalid_utf8":
					row.Metadata = []byte{0xff}
				case "large":
					row.Metadata = []byte(strings.Repeat("x", MaxMetadataBytes+1))
				case "duplicate_key":
					row.Metadata = append([]byte(`{"schema_version":1,`), row.Metadata[1:]...)
				case "unknown_field", "missing_field", "null_field", "owner_number", "case_field":
					var obj map[string]json.RawMessage
					if json.Unmarshal(row.Metadata, &obj) != nil {
						t.Fatal("fixture")
					}
					switch mode {
					case "unknown_field":
						obj["extra"] = json.RawMessage(`true`)
					case "missing_field":
						delete(obj, "source")
					case "null_field":
						obj["schema_version"] = json.RawMessage(`null`)
					case "case_field":
						obj["Schema_Version"] = obj["schema_version"]
						delete(obj, "schema_version")
					case "owner_number":
						var scope map[string]json.RawMessage
						if json.Unmarshal(obj["scope"], &scope) != nil {
							t.Fatal("fixture")
						}
						scope["owner_id"] = json.RawMessage(`18446744073709551615`)
						obj["scope"], err = json.Marshal(scope)
						if err != nil {
							t.Fatal(err)
						}
					}
					row.Metadata, err = json.Marshal(obj)
					if err != nil {
						t.Fatal(err)
					}
				}
				return []client.SearchResult{searchResult([]StoredRecord{row}, []float32{.5})}, nil
			}
			out, err := h.backend.Retrieve(context.Background(), h.backend.route, h.request().Query, 3)
			zeroRetrieval(t, out, err, kind)
		})
	}
}

func TestRetrievalPlanAuditAndCurrentApproval(t *testing.T) {
	for _, mode := range []string{"task_error", "status", "generation", "running", "attempt", "version", "pin", "plan_corrupt", "journal"} {
		t.Run(mode, func(t *testing.T) {
			h := newRetrievalHarness(t, false)
			kind := error(ErrRetrievedRecord)
			if mode == "task_error" {
				kind = ErrRetrievalRepository
			}
			h.read.taskFn = func(c context.Context, id string) (ImportState, error) {
				s, err := h.repo.Task(c, id)
				if err != nil {
					return s, err
				}
				switch mode {
				case "task_error":
					return ImportState{}, errors.New("PRIVATE_MARKER task read")
				case "status":
					s.Status = Pending
				case "generation":
					s.GenerationID = "history"
				case "running":
					s.Running = true
				case "attempt":
					s.AttemptID = ""
				case "version":
					s.Version++
				case "pin":
					s.PlanDigest = strings.Repeat("0", 64)
				case "plan_corrupt":
					s.Plan.Records[0].Vector[0] = 99
				case "journal":
					s.Batches[0].Status = SDKAcknowledged
				}
				return s, nil
			}
			out, err := h.backend.Retrieve(context.Background(), h.backend.route, h.request().Query, 3)
			zeroRetrieval(t, out, err, kind)
		})
	}
	for _, when := range []int32{1, 2} {
		t.Run(fmt.Sprint(when), func(t *testing.T) {
			h := newRetrievalHarness(t, false)
			h.backend.approval = approvalFunc(func(context.Context, DocumentApproval) error {
				if h.approvals.Add(1) == when {
					return errors.New("PRIVATE_MARKER revoked")
				}
				return nil
			})
			out, err := h.backend.Retrieve(context.Background(), h.backend.route, h.request().Query, 3)
			zeroRetrieval(t, out, err, ErrAuthorization)
			if when == 1 && h.sdk.searches.Load() != 0 || when == 2 && h.sdk.searches.Load() != 1 {
				t.Fatal("current approval boundary not enforced")
			}
		})
	}
}

func TestRetrievalMetadataOrderAndNilEmptyApplicability(t *testing.T) {
	for _, versions := range [][]string{nil, {}} {
		t.Run(fmt.Sprintf("nil_%v", versions == nil), func(t *testing.T) {
			in := buildInput(artificialBundle(t))
			in.TechnicalApplicability = domain.TechnicalApplicability{Status: domain.ApplicabilityUnknown, Versions: versions}
			b, err := document.Build(in)
			if err != nil {
				t.Fatal(err)
			}
			h := retrievalHarnessForBundle(t, b)
			h.sdk.searchFn = func(_ context.Context, c searchCall) ([]client.SearchResult, error) {
				rows := []StoredRecord{cloneStored(h.sdk.rows[c.collection][0])}
				var obj map[string]json.RawMessage
				if json.Unmarshal(rows[0].Metadata, &obj) != nil {
					t.Fatal("fixture")
				}
				keys := []string{"embedding", "chunk", "source", "scope", "document", "schema_version"}
				raw := []byte{'{'}
				for i, k := range keys {
					if i > 0 {
						raw = append(raw, ',')
					}
					name, _ := json.Marshal(k)
					raw = append(raw, name...)
					raw = append(raw, ':')
					raw = append(raw, obj[k]...)
				}
				rows[0].Metadata = append(raw, '}')
				return []client.SearchResult{searchResult(rows, []float32{0})}, nil
			}
			result, err := h.service.Retrieve(context.Background(), h.principal(), h.request())
			if err != nil || len(result.Evidence) != 1 {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(result.Evidence[0].Document.TechnicalApplicability.Versions, versions) {
				t.Fatal("nil/empty applicability changed")
			}
		})
	}
}
