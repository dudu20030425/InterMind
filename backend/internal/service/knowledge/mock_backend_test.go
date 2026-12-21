package knowledge_test

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"testing"
)

type backendCall struct {
	ctx   context.Context
	route access.AuthorizedRoute
	query string
	topK  int
}

// fn and its result buffers are fixed before use. The mutex protects call
// capture only, not arbitrary caller mutations of shared result data.
type mockBackend struct {
	mu    sync.Mutex
	calls []backendCall
	fn    func(backendCall) (domain.RetrievalResult, error)
}

func (m *mockBackend) Retrieve(ctx context.Context, r access.AuthorizedRoute, q string, k int) (domain.RetrievalResult, error) {
	c := backendCall{ctx, r, q, k}
	m.mu.Lock()
	m.calls = append(m.calls, c)
	m.mu.Unlock()
	return m.fn(c)
}
func (m *mockBackend) captured() []backendCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]backendCall(nil), m.calls...)
}

type backendFunc func(context.Context, access.AuthorizedRoute, string, int) (domain.RetrievalResult, error)

func (f backendFunc) Retrieve(c context.Context, r access.AuthorizedRoute, q string, k int) (domain.RetrievalResult, error) {
	return f(c, r, q, k)
}

func contentHash(s string) domain.ContentHash {
	h := sha256.Sum256([]byte(s))
	return domain.ContentHash(hex.EncodeToString(h[:]))
}
func candidateFor(source domain.SourceRecord) domain.RetrievalResult {
	score := 0.8
	d := domain.DocumentVersion{Scope: source.Scope, SourceID: source.SourceID, DocumentID: domain.DocumentID(strings.Repeat("1", 64)), VersionID: domain.VersionID(strings.Repeat("2", 64)), Revision: "snapshot-1", ContentHash: contentHash("前合成片段后"), TechnicalApplicability: domain.TechnicalApplicability{Status: domain.ApplicabilityKnown, Versions: []string{"Go 1.24"}}}
	c := domain.Chunk{Scope: source.Scope, DocumentID: d.DocumentID, VersionID: d.VersionID, ChunkID: domain.ChunkID(strings.Repeat("3", 64)), SplitterVersion: "exact-v1", Content: "合成片段", ContentHash: contentHash("合成片段"), Locator: domain.Locator{StartByte: 3, EndByte: 3 + int64(len("合成片段"))}}
	return domain.RetrievalResult{Status: domain.RetrievalMatched, Evidence: []domain.Evidence{{Source: source, Document: d, Chunk: c, EmbeddingModel: "mock-embedding", EmbeddingRevision: "config-1", Metric: domain.MetricCOSINE, Score: &score}}}
}
func fixedBackend(result domain.RetrievalResult, err error) *mockBackend {
	return &mockBackend{fn: func(backendCall) (domain.RetrievalResult, error) { return result, err }}
}
func composed(t *testing.T, b access.RetrievalBackend) *access.Service {
	t.Helper()
	s, e := access.NewService(entries(), sources(), b)
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func query(scope domain.KnowledgeScope) domain.RetrievalRequest {
	return domain.RetrievalRequest{Query: "  合成问题\n", Scope: scope, TopK: 2}
}
