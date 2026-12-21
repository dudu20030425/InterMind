package chunking_test

import (
	c "ai-eino-interview-agent/internal/service/knowledge/chunking"
	"errors"
	"strings"
	"testing"
)

func TestNormalization(t *testing.T) {
	for _, tt := range []struct {
		name, text, want string
		err              error
	}{
		{"lf", "  中文\n\ttext  \n", "  中文\n\ttext  \n", nil},
		{"crlf", "  中文\r\n\ttext  \r\n", "  中文\n\ttext  \n", nil},
		{"bom", "\ufeff# 标题\r\n", "# 标题\n", nil},
		{"embedded_bom", "a\ufeffb", "a\ufeffb", nil},
		{"repeated_bom", "\ufeff\ufeffbody", "", c.ErrEncoding},
		{"invalid_utf8", "\xff", "", c.ErrEncoding},
		{"nul", "a\x00b", "", c.ErrEncoding},
		{"single_cr", "a\rb", "", c.ErrEncoding},
		{"empty", "", "", c.ErrEmpty},
		{"blank", " \t\n\u3000", "", c.ErrEmpty},
		{"bom_blank", "\ufeff \n", "", c.ErrEmpty},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, e := c.Normalize(tt.text)
			if !errors.Is(e, tt.err) || got != tt.want {
				t.Fatalf("normalization mismatch: %v", e)
			}
			if e == nil {
				again, e := c.Normalize(got)
				if e != nil || again != got {
					t.Fatal("normalization is not idempotent")
				}
			}
		})
	}
	if _, e := c.Normalize(strings.Repeat("x", c.MaxDocumentBytes)); e != nil {
		t.Fatal(e)
	}
	if _, e := c.Normalize(strings.Repeat("x", c.MaxDocumentBytes+1)); !errors.Is(e, c.ErrResourceLimit) {
		t.Fatal(e)
	}
}
