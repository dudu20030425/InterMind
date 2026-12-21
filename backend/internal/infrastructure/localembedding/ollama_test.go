package localembedding

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	p "ai-eino-interview-agent/internal/domain/project"
)

func TestLocalOllamaPinsIdentityAndRefusesUnconfirmedVectors(t *testing.T) {
	spec := p.EmbeddingSpec{Adapter: Adapter, Model: "local-embed:reviewed", Revision: strings.Repeat("a", 64), InputPolicy: "raw-input-v1", Dimension: 2, MaxInputBytes: 128, MaxBatchItems: 2, MaxBatchBytes: 256, External: true}
	var posts atomic.Int32
	var mode atomic.Int32
	var redirectHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			digest := spec.Revision
			if mode.Load() == 1 || mode.Load() == 2 && posts.Load() >= 3 {
				digest = strings.Repeat("b", 64)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"models": []map[string]any{{"model": spec.Model, "digest": digest, "size": 1, "details": map[string]string{"format": "gguf"}}}})
		case "/api/embed":
			posts.Add(1)
			var req struct {
				Model    string
				Input    []string
				Truncate *bool
			}
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != spec.Model || req.Truncate == nil || *req.Truncate || len(req.Input) != 1 {
				t.Error("invalid embedding request")
				http.Error(w, "", http.StatusBadRequest)
				return
			}
			if mode.Load() == 3 {
				http.Redirect(w, r, "/redirect", http.StatusTemporaryRedirect)
				return
			}
			if mode.Load() == 4 {
				_, _ = w.Write([]byte("{\"model\":\"" + spec.Model + "\",\"embeddings\":[[1]]}"))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"model": spec.Model, "embeddings": [][]float32{{1, 0}}})
		case "/redirect":
			redirectHits.Add(1)
		default:
			t.Error("unexpected request")
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	address := strings.TrimPrefix(server.URL, "http://")
	if _, err := Open(context.Background(), "192.0.2.1:11434", spec, time.Second); !errors.Is(err, p.ErrProductionIndexDisabled) {
		t.Fatalf("nonlocal endpoint: %v", err)
	}
	e, err := Open(context.Background(), address, spec, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	input := []p.EmbeddingInput{{ChunkID: "synthetic-chunk", Text: "synthetic", InputHash: p.HashBytes([]byte("synthetic"))}}
	got, err := e.Embed(context.Background(), input)
	if err != nil || len(got) != 1 || got[0].InputHash != input[0].InputHash || posts.Load() != 2 {
		t.Fatalf("valid result: %v, calls=%d", err, posts.Load())
	}
	mode.Store(1)
	if got, err := e.Embed(context.Background(), input); len(got) != 0 || !errors.Is(err, p.ErrIndexIntegrity) || posts.Load() != 2 {
		t.Fatalf("pre-request drift: %v, calls=%d", err, posts.Load())
	}
	mode.Store(2)
	if got, err := e.Embed(context.Background(), input); len(got) != 0 || !errors.Is(err, p.ErrIndexIntegrity) || posts.Load() != 3 {
		t.Fatalf("post-request drift: %v, calls=%d", err, posts.Load())
	}
	mode.Store(3)
	if got, err := e.Embed(context.Background(), input); len(got) != 0 || !errors.Is(err, p.ErrIndexTemporary) || redirectHits.Load() != 0 {
		t.Fatalf("redirected vector submission: %v, redirects=%d", err, redirectHits.Load())
	}
	mode.Store(4)
	if got, err := e.Embed(context.Background(), input); len(got) != 0 || !errors.Is(err, p.ErrIndexIntegrity) {
		t.Fatalf("wrong dimension accepted: %v", err)
	}
	previous := posts.Load()
	input[0].Text = "altered"
	if got, err := e.Embed(context.Background(), input); len(got) != 0 || !errors.Is(err, p.ErrIndexIntegrity) || posts.Load() != previous {
		t.Fatalf("altered source sent: %v", err)
	}
}

func TestLocalOllamaSegmentsContextLimitedInputsWithoutTruncating(t *testing.T) {
	spec := p.EmbeddingSpec{Adapter: Adapter, Model: "local-embed:reviewed", Revision: strings.Repeat("a", 64), InputPolicy: "raw-input-v1", Dimension: 2, MaxInputBytes: 256, MaxBatchItems: 2, MaxBatchBytes: 512, External: true}
	var posts atomic.Int32
	var limit atomic.Int32
	limit.Store(64)
	var mu sync.Mutex
	var accepted []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_ = json.NewEncoder(w).Encode(map[string]any{"models": []map[string]any{{"model": spec.Model, "digest": spec.Revision, "size": 1, "details": map[string]string{"format": "gguf"}}}})
		case "/api/embed":
			posts.Add(1)
			var req struct {
				Model    string
				Input    []string
				Truncate *bool
			}
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != spec.Model || req.Truncate == nil || *req.Truncate {
				t.Error("invalid embedding request")
				http.Error(w, "", http.StatusBadRequest)
				return
			}
			for _, text := range req.Input {
				if len(text) > int(limit.Load()) {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": "the input length exceeds the context length"})
					return
				}
			}
			mu.Lock()
			accepted = append(accepted, req.Input...)
			mu.Unlock()
			vectors := make([][]float32, len(req.Input))
			for i, text := range req.Input {
				vectors[i] = []float32{float32(len(text)), 1}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"model": spec.Model, "embeddings": vectors})
		default:
			t.Error("unexpected request")
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	e, err := Open(context.Background(), strings.TrimPrefix(server.URL, "http://"), spec, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	normal := "normal text"
	long := strings.Repeat("0123456789abcdef\n", 6)
	input := []p.EmbeddingInput{
		{ChunkID: "normal", Text: normal, InputHash: p.HashBytes([]byte(normal))},
		{ChunkID: "long", Text: long, InputHash: p.HashBytes([]byte(long))},
	}
	got, err := e.Embed(context.Background(), input)
	if err != nil || len(got) != 2 || got[1].InputHash != input[1].InputHash || !p.ValidVector(got[1].Vector, spec.Dimension) {
		t.Fatalf("segmented embedding: %v", err)
	}
	if got[1].Vector[0] != 51 || got[1].Vector[1] != 1 {
		t.Fatalf("segmented vector did not preserve complete coverage")
	}
	mu.Lock()
	successful := append([]string(nil), accepted...)
	mu.Unlock()
	var pieces []string
	for _, text := range successful {
		if strings.ContainsAny(text, "0123456789") {
			pieces = append(pieces, text)
		}
	}
	if len(pieces) < 2 || strings.Join(pieces, "") != long {
		t.Fatalf("segmented inputs did not cover source exactly")
	}
	if posts.Load() < 4 {
		t.Fatalf("expected context recovery calls, got %d", posts.Load())
	}
	limit.Store(0)
	unsplittable := "ab"
	if _, err = e.Embed(context.Background(), []p.EmbeddingInput{{ChunkID: "unsplittable", Text: unsplittable, InputHash: p.HashBytes([]byte(unsplittable))}}); !errors.Is(err, p.ErrDerivedLimit) {
		t.Fatalf("exhausted context split: %v", err)
	}
}

func TestLocalOllamaDoesNotSegmentUnrelatedBadRequest(t *testing.T) {
	spec := p.EmbeddingSpec{Adapter: Adapter, Model: "local-embed:reviewed", Revision: strings.Repeat("a", 64), InputPolicy: "raw-input-v1", Dimension: 2, MaxInputBytes: 128, MaxBatchItems: 2, MaxBatchBytes: 256, External: true}
	var posts atomic.Int32
	var reject atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_ = json.NewEncoder(w).Encode(map[string]any{"models": []map[string]any{{"model": spec.Model, "digest": spec.Revision, "size": 1, "details": map[string]string{"format": "gguf"}}}})
		case "/api/embed":
			posts.Add(1)
			if reject.Load() {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid embedding request"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"model": spec.Model, "embeddings": [][]float32{{1, 1}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	e, err := Open(context.Background(), strings.TrimPrefix(server.URL, "http://"), spec, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	posts.Store(0)
	reject.Store(true)
	text := "synthetic"
	if _, err = e.Embed(context.Background(), []p.EmbeddingInput{{ChunkID: "chunk", Text: text, InputHash: p.HashBytes([]byte(text))}}); !errors.Is(err, p.ErrIndexTemporary) {
		t.Fatalf("unrelated bad request: %v", err)
	}
	if posts.Load() != 1 {
		t.Fatalf("unrelated bad request was retried: %d", posts.Load())
	}
}

func TestSplitEmbeddingTextIsLosslessUTF8(t *testing.T) {
	for _, text := range []string{
		"0123456789abcdef\n0123456789abcdef\n0123456789abcdef\n",
		strings.Repeat("代码面试", 10),
		"αβγδεζηθ",
	} {
		left, right, ok := splitEmbeddingText(text)
		if !ok || left == "" || right == "" || left+right != text || !utf8.ValidString(left) || !utf8.ValidString(right) {
			t.Fatalf("lossless UTF-8 split failed")
		}
	}
	if _, _, ok := splitEmbeddingText("x"); ok {
		t.Fatal("single-rune input was split")
	}
}
