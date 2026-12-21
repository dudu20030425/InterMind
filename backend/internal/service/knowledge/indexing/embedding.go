package indexing

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"unicode/utf8"
)

func nilValue(v any) bool {
	if v == nil {
		return true
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return r.IsNil()
	}
	return false
}

func contextError(ctx context.Context) error {
	if nilValue(ctx) {
		return ErrConfig
	}
	return ctx.Err()
}

// Backend errors may contain private text or credentials: retain only stable
// context semantics and our category, never their messages or arbitrary causes.
func safeError(kind error, raw error, ctx context.Context) error {
	if err := contextError(ctx); err != nil {
		return errors.Join(kind, err)
	}
	if errors.Is(raw, context.Canceled) {
		return errors.Join(kind, context.Canceled)
	}
	if errors.Is(raw, context.DeadlineExceeded) {
		return errors.Join(kind, context.DeadlineExceeded)
	}
	return kind
}

func fixedRevision(s string) bool {
	if !validText(s, 256) || s != strings.TrimSpace(s) {
		return false
	}
	switch strings.ToLower(s) {
	case "latest", "current", "head", "main", "master", "stable", "nightly", "default", "trunk":
		return false
	}
	return !strings.HasPrefix(strings.ToLower(s), "refs/heads/")
}

func validText(s string, limit int) bool {
	return len(s) <= limit && utf8.ValidString(s) && strings.TrimSpace(s) != ""
}

func (p EmbeddingProfile) Validate() error {
	if !validText(p.Model, 256) || !fixedRevision(p.ModelRevision) || p.Dimension <= 0 ||
		p.Dimension > MaxDimension || p.Metric != "COSINE" || p.InputPolicy != ExactChunkContentV1 {
		return ErrConfig
	}
	return nil
}

func vector32(v []float64, dimension int) ([]float32, error) {
	if len(v) != dimension || dimension <= 0 || dimension > MaxDimension {
		return nil, ErrVector
	}
	out := make([]float32, dimension)
	nonzero := false
	for i, x := range v {
		f := float32(x)
		if math.IsNaN(x) || math.IsInf(x, 0) || math.IsInf(float64(f), 0) {
			return nil, ErrVector
		}
		out[i] = f
		nonzero = nonzero || f != 0
	}
	if !nonzero {
		return nil, ErrVector
	}
	return out, nil // no padding, truncation, normalization or filtering
}

func embedRecords(ctx context.Context, backend EmbeddingBackend, records []record, cfg ImportConfig) error {
	for start := 0; start < len(records); start += cfg.BatchSize {
		if err := contextError(ctx); err != nil {
			return err
		}
		end := min(start+cfg.BatchSize, len(records))
		texts := make([]string, end-start)
		for i := range texts {
			texts[i] = records[start+i].Content
		}
		vectors, err := backend.Embed(ctx, texts)
		if err != nil {
			return safeError(ErrEmbedding, err, ctx)
		}
		if err := contextError(ctx); err != nil {
			return err
		}
		if len(vectors) != end-start {
			return ErrVector
		}
		for i, v := range vectors {
			vec, err := vector32(v, cfg.Profile.Dimension)
			if err != nil {
				return fmt.Errorf("%w: record %d", ErrVector, start+i)
			}
			records[start+i].Vector = vec
		}
	}
	return contextError(ctx)
}
