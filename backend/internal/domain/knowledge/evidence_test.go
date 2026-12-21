package knowledge

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func hash(s string) ContentHash {
	h := sha256.Sum256([]byte(s))
	return ContentHash(hex.EncodeToString(h[:]))
}

func fixture() Evidence {
	s := publicScope()
	d := DocumentVersion{
		Scope: s, SourceID: "source:one-document", DocumentID: DocumentID(strings.Repeat("1", 64)),
		VersionID: VersionID(strings.Repeat("2", 64)), Revision: "snapshot-2026-01",
		ContentHash: hash("前原文片段后"), TechnicalApplicability: TechnicalApplicability{Status: ApplicabilityUnknown},
	}
	v := 0.75
	return Evidence{
		Source:         SourceRecord{SourceID: d.SourceID, Scope: s, Title: "离线样例", URI: "fixture:manual/one", Authority: AuthorityOfficial, ApprovalStatus: ApprovalApproved},
		Document:       d,
		Chunk:          Chunk{Scope: s, DocumentID: d.DocumentID, VersionID: d.VersionID, ChunkID: ChunkID(strings.Repeat("3", 64)), SplitterVersion: "exact-v1", Content: "原文片段", ContentHash: hash("原文片段"), Locator: Locator{StartByte: 3, EndByte: 3 + int64(len("原文片段")), Section: "第一节"}},
		EmbeddingModel: "mock-embedding", EmbeddingRevision: "config-snapshot-1", Metric: MetricCOSINE, Score: &v,
	}
}

func TestEvidence(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(*Evidence)
		valid  bool
	}{
		{"valid", func(*Evidence) {}, true},
		{"zero_score", func(e *Evidence) { *e.Score = 0 }, true},
		{"cosine_min", func(e *Evidence) { *e.Score = -1 }, true},
		{"cosine_max", func(e *Evidence) { *e.Score = 1 }, true},
		{"private", func(e *Evidence) {
			e.Source.Scope = privateScope()
			e.Source.Authority = AuthorityProjectInternal
			e.Document.Scope = privateScope()
			e.Chunk.Scope = privateScope()
		}, true},
		{"score_missing", func(e *Evidence) { e.Score = nil }, false},
		{"nan", func(e *Evidence) { *e.Score = math.NaN() }, false},
		{"positive_inf", func(e *Evidence) { *e.Score = math.Inf(1) }, false},
		{"negative_inf", func(e *Evidence) { *e.Score = math.Inf(-1) }, false},
		{"score_high", func(e *Evidence) { *e.Score = 1.00001 }, false},
		{"score_low", func(e *Evidence) { *e.Score = -1.00001 }, false},
		{"metric_l2", func(e *Evidence) { e.Metric = "L2" }, false},
		{"metric_ip", func(e *Evidence) { e.Metric = "IP" }, false},
		{"metric_missing", func(e *Evidence) { e.Metric = "" }, false},
		{"model_missing", func(e *Evidence) { e.EmbeddingModel = " " }, false},
		{"model_revision_missing", func(e *Evidence) { e.EmbeddingRevision = "" }, false},
		{"model_revision_encoding", func(e *Evidence) { e.EmbeddingRevision = "\xff" }, false},
		{"source_missing", func(e *Evidence) { e.Source = SourceRecord{} }, false},
		{"document_missing", func(e *Evidence) { e.Document = DocumentVersion{} }, false},
		{"chunk_missing", func(e *Evidence) { e.Chunk = Chunk{} }, false},
		{"source_id", func(e *Evidence) { e.Document.SourceID = "other" }, false},
		{"source_scope", func(e *Evidence) { e.Source.Scope.KnowledgeBaseID = "other" }, false},
		{"document_scope", func(e *Evidence) { e.Document.Scope.KnowledgeBaseID = "other" }, false},
		{"chunk_scope", func(e *Evidence) { e.Chunk.Scope.KnowledgeBaseID = "other" }, false},
		{"document_identity", func(e *Evidence) { e.Chunk.DocumentID = DocumentID(strings.Repeat("b", 64)) }, false},
		{"version_identity", func(e *Evidence) { e.Chunk.VersionID = VersionID(strings.Repeat("c", 64)) }, false},
		{"content_integrity", func(e *Evidence) { e.Chunk.Content += "篡改" }, false},
		{"pending", func(e *Evidence) { e.Source.ApprovalStatus = ApprovalPending }, false},
		{"revoked", func(e *Evidence) { e.Source.ApprovalStatus = ApprovalRevoked }, false},
		{"unknown", func(e *Evidence) { e.Source.Authority = AuthorityUnknown }, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := fixture()
			tt.mutate(&e)
			if err := e.Validate(); (err == nil) != tt.valid {
				t.Fatalf("valid=%v: %v", tt.valid, err)
			}
		})
	}
}

func TestScoreJSONPresenceAndSafeErrors(t *testing.T) {
	for _, wire := range []string{`{}`, `{"score":null}`, `{"score":0}`} {
		var v struct {
			Score *float64 `json:"score"`
		}
		if err := json.Unmarshal([]byte(wire), &v); err != nil {
			t.Fatal(err)
		}
		e := fixture()
		e.Score = v.Score
		if valid := e.Validate() == nil; valid != (wire == `{"score":0}`) {
			t.Fatal("missing and zero score confused")
		}
	}
	e := fixture()
	e.Chunk.Content = "PRIVATE_DOCUMENT_DO_NOT_LOG"
	err := e.Validate()
	if err == nil || strings.Contains(err.Error(), e.Chunk.Content) {
		t.Fatal("error failed or leaked private content")
	}
}
