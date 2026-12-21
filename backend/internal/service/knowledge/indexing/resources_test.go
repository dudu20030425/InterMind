package indexing

import (
	"ai-eino-interview-agent/internal/service/knowledge/chunking"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestDocumentVectorAndMetadataBudgets(t *testing.T) {
	for _, kind := range []string{"vector_total", "serialized_metadata", "aggregate_metadata", "record_total"} {
		t.Run(kind, func(t *testing.T) {
			in := buildInput(artificialBundle(t))
			switch kind {
			case "vector_total", "aggregate_metadata":
				in.Text = strings.Repeat("x\n\n", 4096)
				in.Options = chunking.Options{TargetBytes: 1, MaxBytes: 128}
			case "serialized_metadata":
				in.Source.Title = strings.Repeat("\x01", document.MaxMetadataBytes)
				in.Source.URI = strings.Repeat("\x02", document.MaxMetadataBytes)
			case "record_total":
				in.Text = strings.Repeat(strings.Repeat("x", 510)+"\n\n", 2048)
				in.Options = chunking.Options{TargetBytes: 1, MaxBytes: 512}
				in.Source.Title = strings.Repeat("t", 3300)
				in.Source.URI = strings.Repeat("u", 3300)
			}
			if kind == "aggregate_metadata" {
				in.Source.Title = strings.Repeat("x", document.MaxMetadataBytes)
			}
			b, err := document.Build(in)
			if err != nil {
				t.Fatal(err)
			}
			cfg := configFor(b)
			if kind == "vector_total" || kind == "record_total" {
				cfg.Profile.Dimension = MaxDimension
			}
			m := sdkFor(t, cfg)
			calls := 0
			s := newTestService(t, cfg, embedFunc(func(context.Context, []string) ([][]float64, error) { calls++; return nil, nil }), m)
			r, err := s.Index(context.Background(), b)
			expectError(t, err, ErrResourceLimit)
			if calls != 0 || m.writes.Load() != 0 || !reflect.DeepEqual(r, Result{}) {
				t.Fatal("oversized preparation performed vector/write IO")
			}
		})
	}
}

func TestDuplicateRecordsAndSDKReceiptSemantics(t *testing.T) {
	b := artificialBundle(t)
	cfg := configFor(b)
	b.Chunks[1] = b.Chunks[0]
	r, err := prepareRecords(b, cfg)
	if r != nil {
		t.Fatal("duplicate plan returned")
	}
	expectError(t, err, ErrDocument)
	for _, r := range []Result{{}, {TotalRecords: 1}, {TotalRecords: 1, Batches: []BatchResult{{0, 1, Uncertain}}}, {TotalRecords: 2, Batches: []BatchResult{{0, 1, Confirmed}}}, {TotalRecords: 2, Batches: []BatchResult{{0, 1, Confirmed}, {0, 2, Confirmed}}}} {
		if r.AllConfirmed() {
			t.Fatal("incomplete/malformed receipt accepted")
		}
	}
}
