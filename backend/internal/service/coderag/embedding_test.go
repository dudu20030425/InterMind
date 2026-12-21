package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	public "ai-eino-interview-agent/internal/service/knowledge/indexing"
	"context"
	"errors"
	"github.com/cloudwego/eino/components/embedding"
	"math"
	"reflect"
	"strings"
	"testing"
)

type embedFunc func(context.Context, []string) ([][]float64, error)

func (f embedFunc) Embed(ctx context.Context, s []string) ([][]float64, error) { return f(ctx, s) }

type injectedEino struct{ fn embedFunc }

func (m injectedEino) EmbedStrings(ctx context.Context, s []string, _ ...embedding.Option) ([][]float64, error) {
	return m.fn(ctx, s)
}
func binding(t *testing.T, spec p.EmbeddingSpec, fn embedFunc) *EmbeddingBinding {
	t.Helper()
	backend, e := public.NewEinoAdapter(injectedEino{fn})
	if e != nil {
		t.Fatal(e)
	}
	b, e := NewEmbeddingBinding(spec, 4096, 0, "", nil, backend)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func TestInjectedQueryAndDocumentMapping(t *testing.T) {
	_, _, snap, _, _, _ := setup(t)
	calls := 0
	texts := []string{}
	b := binding(t, snap.build.Embedding, func(_ context.Context, s []string) ([][]float64, error) {
		calls++
		texts = append([]string(nil), s...)
		out := make([][]float64, len(s))
		for i := range s {
			out[i] = []float64{float64(i + 1), 2, 3, 4}
		}
		return out, nil
	})
	query := "  中文 Query context\r\n"
	v, e := b.EmbedQuery(context.Background(), snap, query)
	if e != nil || !reflect.DeepEqual(texts, []string{query}) || calls != 1 || !p.ValidVector(v, 4) {
		t.Fatal(v, e, calls)
	}
	in := []p.EmbeddingInput{}
	for _, s := range []string{"package a\r\n", "func B() {}"} {
		in = append(in, p.EmbeddingInput{ChunkID: string(p.HashBytes([]byte(s))), InputHash: p.HashBytes([]byte(s)), Text: s})
	}
	doc := b.DocumentEmbedder(false)
	if doc.Spec() != snap.build.Embedding {
		t.Fatal("document profile")
	}
	out, e := doc.Embed(context.Background(), in)
	if e != nil || len(out) != 2 || out[0].ChunkID != in[0].ChunkID || out[1].InputHash != in[1].InputHash || out[0].Vector[0] != 1 || out[1].Vector[0] != 2 || !reflect.DeepEqual(texts, []string{in[0].Text, in[1].Text}) {
		t.Fatal(out, e)
	}
	if b.Spec().DocumentProfile != snap.build.Embedding.Profile() || b.Spec().InputPolicy != RawQueryV1 || b.Spec().MaxTokens != 0 {
		t.Fatal("binding metadata")
	}
}
func TestQueryInputOutputAndContext(t *testing.T) {
	for _, mode := range []string{"empty", "utf8", "bytes", "count", "dimension", "zero", "nan", "inf", "overflow", "underflow", "backend_failure", "backend_cancel", "context_cancel", "tokens"} {
		t.Run(mode, func(t *testing.T) {
			_, _, snap, _, _, _ := setup(t)
			calls := 0
			query := "query"
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			b := binding(t, snap.build.Embedding, func(context.Context, []string) ([][]float64, error) {
				calls++
				switch mode {
				case "count":
					return nil, nil
				case "backend_failure":
					return nil, errors.New("PRIVATE_QUERY secret")
				case "backend_cancel":
					return nil, context.Canceled
				}
				v := []float64{1, 2, 3, 4}
				switch mode {
				case "dimension":
					v = v[:3]
				case "zero":
					v = []float64{0, 0, 0, 0}
				case "nan":
					v[0] = math.NaN()
				case "inf":
					v[0] = math.Inf(1)
				case "overflow":
					v[0] = math.MaxFloat64
				case "underflow":
					v = []float64{1e-100, 0, 0, 0}
				}
				return [][]float64{v}, nil
			})
			switch mode {
			case "empty":
				query = " "
			case "utf8":
				query = string([]byte{0xff})
			case "bytes":
				query = strings.Repeat("a", 4097)
			case "context_cancel":
				cancel()
			case "tokens":
				b.spec.MaxTokens = 1
				b.spec.Tokenizer = "test-tokenizer-v1"
				b.count = func(context.Context, string) (int, error) { return 2, nil }
			}
			v, e := b.EmbedQuery(ctx, snap, query)
			if e == nil || v != nil || strings.Contains(e.Error(), "PRIVATE_QUERY") {
				t.Fatal(v, e)
			}
			if mode == "backend_cancel" && !errors.Is(e, context.Canceled) {
				t.Fatal(e)
			}
			if mode == "empty" || mode == "utf8" || mode == "bytes" || mode == "tokens" || mode == "context_cancel" {
				if calls != 0 {
					t.Fatal("invalid query called provider")
				}
			}
		})
	}
}
func TestEmbeddingCompatibilityAndProductionGates(t *testing.T) {
	_, _, snap, _, _, _ := setup(t)
	calls := 0
	fn := embedFunc(func(context.Context, []string) ([][]float64, error) { calls++; return [][]float64{{1, 2, 3, 4}}, nil })
	for _, field := range []string{"model", "revision", "provider"} {
		spec := snap.build.Embedding
		switch field {
		case "model":
			spec.Model = "other"
		case "revision":
			spec.Revision = "2"
		case "provider":
			spec.Adapter = "other"
		}
		b := binding(t, spec, fn)
		if _, e := b.EmbedQuery(context.Background(), snap, "query"); !errors.Is(e, d.ErrIntegrity) {
			t.Fatal(field, e)
		}
	}
	real := snap.build.Embedding
	real.Fixture = false
	real.External = true
	b := binding(t, real, fn)
	for _, consent := range []bool{false, true} {
		_, e := b.EmbedDocuments(context.Background(), nil, consent)
		want := p.ErrEmbeddingConsent
		if consent {
			want = p.ErrProductionIndexDisabled
		}
		if !errors.Is(e, want) {
			t.Fatal(e)
		}
	}
	if calls != 0 {
		t.Fatal("gates reached backend")
	}
	// Offline mapping of a real-provider spec is tested without issuing capability.
	text := "synthetic public sample"
	in := []p.EmbeddingInput{{ChunkID: string(p.HashBytes([]byte(text))), InputHash: p.HashBytes([]byte(text)), Text: text}}
	if _, e := b.mapDocuments(context.Background(), in); e != nil || calls != 1 {
		t.Fatal(e, calls)
	}
	if _, e := NewEmbeddingBinding(real, 4096, 10, "known", nil, fn); !errors.Is(e, d.ErrRequest) {
		t.Fatal("token limit without tokenizer")
	}
}
