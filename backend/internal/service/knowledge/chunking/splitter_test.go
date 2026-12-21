package chunking_test

import (
	c "ai-eino-interview-agent/internal/service/knowledge/chunking"
	"errors"
	"reflect"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func mustSplit(t *testing.T, text string, f c.Format, o c.Options) c.SplitResult {
	t.Helper()
	r, e := c.Split(text, f, o)
	if e != nil {
		t.Fatal(e)
	}
	if e := c.ValidateResult(r, f, o); e != nil {
		t.Fatal(e)
	}
	covered := make([]bool, len(r.NormalizedText))
	last := int64(0)
	for i, s := range r.Segments {
		if s.Index != i || s.StartByte < last || s.EndByte <= s.StartByte || s.EndByte > int64(len(r.NormalizedText)) || s.EndByte-s.StartByte != int64(len(s.Content)) || len(s.Content) > o.MaxBytes || !utf8.ValidString(s.Content) || s.Content != r.NormalizedText[s.StartByte:s.EndByte] {
			t.Fatal("bad segment locator")
		}
		for j := s.StartByte; j < s.EndByte; j++ {
			covered[j] = true
		}
		last = s.EndByte
	}
	for i, rune := range r.NormalizedText {
		if !unicode.IsSpace(rune) {
			for j := 0; j < utf8.RuneLen(rune); j++ {
				if !covered[i+j] {
					t.Fatal("nonblank bytes dropped")
				}
			}
		}
	}
	return r
}
func expectFailure(t *testing.T, text string, f c.Format, o c.Options, want error) {
	t.Helper()
	r, e := c.Split(text, f, o)
	if !errors.Is(e, want) || !reflect.DeepEqual(r, c.SplitResult{}) {
		t.Fatalf("error=%v; expected zero result and %v", e, want)
	}
	if strings.Contains(e.Error(), "PRIVATE_MARKER") {
		t.Fatal("error leaked source content")
	}
}

func TestLengthAndExactPositions(t *testing.T) {
	for _, tt := range []struct {
		name, text string
		opts       c.Options
		count      int
	}{
		{"target_equal", "12345", c.Options{5, 10}, 1},
		{"above_target", "1234567", c.Options{5, 10}, 1},
		{"max_equal", "1234567890", c.Options{5, 10}, 1},
		{"safe_lines", "aaaa\nbbbb\ncccc", c.Options{5, 6}, 3},
		{"chinese_lines", "中文\n文字\n", c.Options{7, 8}, 2},
		{"blank_gaps", "  \nfirst\n\n\nsecond\n \n", c.Options{5, 10}, 2},
		{"real_capacity", strings.Repeat("x", 4096), c.Options{1000, 4096}, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := mustSplit(t, tt.text, c.PlainText, tt.opts)
			if len(r.Segments) != tt.count {
				t.Fatalf("got %d segments", len(r.Segments))
			}
		})
	}
	code := "```\n" + strings.Repeat("x", 24) + "\n```"
	rCode := mustSplit(t, code, c.Markdown, c.Options{20, 32})
	if len(rCode.Segments) != 1 || len(rCode.Segments[0].Content) != 32 {
		t.Fatal("exactly-MaxBytes code block was not retained")
	}
	text := " \n中文\n\nEnglish\n"
	r := mustSplit(t, text, c.PlainText, c.Options{5, 10})
	if r.Segments[0].StartByte != 2 || r.Segments[0].EndByte != 9 || r.Segments[0].Content != "中文\n" {
		t.Fatal("UTF-8 offsets not bytes")
	}
}

func TestOversizedAtomicAndUnsafeProse(t *testing.T) {
	for _, tt := range []struct {
		name, text string
		f          c.Format
	}{
		{"word", strings.Repeat("x", 33), c.PlainText},
		{"multibyte_word", strings.Repeat("中", 11), c.PlainText},
		{"code", "intro\n\n```\n" + strings.Repeat("x", 40) + "\n```\n", c.Markdown},
		{"math", "$$\n" + strings.Repeat("x", 40) + "\n$$", c.Markdown},
		{"table", "| a | b |\n| --- | --- |\n| " + strings.Repeat("x", 40) + " | b |\n", c.Markdown},
		{"list", "- " + strings.Repeat("x", 20) + "\n- " + strings.Repeat("y", 20) + "\n", c.Markdown},
	} {
		t.Run(tt.name, func(t *testing.T) { expectFailure(t, tt.text, tt.f, c.Options{20, 32}, c.ErrTooLong) })
	}
}

func TestOptionsAndResources(t *testing.T) {
	for _, o := range []c.Options{{0, 1}, {-1, 1}, {1, 0}, {11, 10}, {1, 4097}} {
		expectFailure(t, "body", c.Markdown, o, c.ErrOptions)
	}
	expectFailure(t, "body", "unknown", c.Options{1000, 4096}, c.ErrFormat)
	expectFailure(t, strings.Repeat("a", c.MaxDocumentBytes+1), c.PlainText, c.Options{1000, 4096}, c.ErrResourceLimit)
	expectFailure(t, strings.Repeat("\n", c.MaxLines+1)+"body", c.PlainText, c.Options{1000, 4096}, c.ErrResourceLimit)
	expectFailure(t, strings.Repeat("# x\n", c.MaxSegments+1), c.Markdown, c.Options{1000, 4096}, c.ErrResourceLimit)
	expectFailure(t, strings.Repeat("x\n\n", c.MaxBlocks+1), c.PlainText, c.Options{1000, 4096}, c.ErrResourceLimit)
	expectFailure(t, "# "+strings.Repeat("x", c.MaxSectionBytes+1), c.Markdown, c.Options{1000, 4096}, c.ErrResourceLimit)
}

func TestDeterminismVersionsAndOwnership(t *testing.T) {
	o := c.Options{1000, 4096}
	text := "# 一\n\n中文  \n\n```go\n\tx := 1  \n```\n"
	a := mustSplit(t, text, c.Markdown, o)
	for i := 0; i < 8; i++ {
		b := mustSplit(t, text, c.Markdown, o)
		if !reflect.DeepEqual(a, b) {
			t.Fatal("nondeterministic split")
		}
	}
	crlf := mustSplit(t, strings.ReplaceAll(text, "\n", "\r\n"), c.Markdown, o)
	if !reflect.DeepEqual(a, crlf) {
		t.Fatal("CRLF/LF inequivalent")
	}
	for _, v := range []struct {
		format c.Format
		opts   c.Options
	}{{c.PlainText, o}, {c.Markdown, c.Options{999, 4096}}, {c.Markdown, c.Options{1000, 4095}}} {
		b := mustSplit(t, text, v.format, v.opts)
		if b.SplitterVersion == a.SplitterVersion {
			t.Fatal("configuration version collision")
		}
	}
	b := mustSplit(t, text, c.Markdown, o)
	b.Segments[0].Content = "changed"
	b.Segments[0].Section = "changed"
	b.Segments = append(b.Segments, c.Segment{})
	again := mustSplit(t, text, c.Markdown, o)
	if !reflect.DeepEqual(a, again) {
		t.Fatal("shared output slice")
	}
}

func TestIndependentIntegrityValidation(t *testing.T) {
	o := c.Options{8, 32}
	base := mustSplit(t, "# A\none\n# B\ntwo\n", c.Markdown, o)
	for _, tt := range []struct {
		name   string
		mutate func(*c.SplitResult)
	}{
		{"index", func(r *c.SplitResult) { r.Segments[0].Index = 1 }},
		{"empty", func(r *c.SplitResult) { r.Segments = nil }},
		{"content", func(r *c.SplitResult) { r.Segments[0].Content = "forged" }},
		{"negative", func(r *c.SplitResult) { r.Segments[0].StartByte = -1 }},
		{"range", func(r *c.SplitResult) { r.Segments[0].EndByte = 999 }},
		{"overlap", func(r *c.SplitResult) { r.Segments[1].StartByte = 0 }},
		{"order", func(r *c.SplitResult) { r.Segments[0], r.Segments[1] = r.Segments[1], r.Segments[0] }},
		{"missing_nonblank", func(r *c.SplitResult) { r.Segments = r.Segments[:1] }},
		{"section", func(r *c.SplitResult) { r.Segments[0].Section = "wrong" }},
		{"version", func(r *c.SplitResult) { r.SplitterVersion = "unknown" }},
		{"unnormalized", func(r *c.SplitResult) { r.NormalizedText = strings.ReplaceAll(r.NormalizedText, "\n", "\r\n") }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := base
			r.Segments = append([]c.Segment(nil), base.Segments...)
			tt.mutate(&r)
			if !errors.Is(c.ValidateResult(r, c.Markdown, o), c.ErrIntegrity) {
				t.Fatal("corruption accepted")
			}
		})
	}
	r := mustSplit(t, "```\nabcdef\n```\n", c.Markdown, c.Options{20, 32})
	r.Segments = []c.Segment{{Index: 0, Content: r.NormalizedText[:4], EndByte: 4}, {Index: 1, Content: r.NormalizedText[4:], StartByte: 4, EndByte: int64(len(r.NormalizedText))}}
	if !errors.Is(c.ValidateResult(r, c.Markdown, c.Options{20, 32}), c.ErrIntegrity) {
		t.Fatal("split protected code accepted")
	}
	r = mustSplit(t, "中文", c.PlainText, c.Options{6, 8})
	r.Segments[0].StartByte = 1
	r.Segments[0].Content = r.NormalizedText[1:]
	if !errors.Is(c.ValidateResult(r, c.PlainText, c.Options{6, 8}), c.ErrIntegrity) {
		t.Fatal("non-UTF8 boundary accepted")
	}
	r = mustSplit(t, "# A\none\n# A\ntwo\n", c.Markdown, c.Options{20, 32})
	r.Segments = []c.Segment{{Index: 0, Content: r.NormalizedText, EndByte: int64(len(r.NormalizedText)), Section: "A"}}
	if !errors.Is(c.ValidateResult(r, c.Markdown, c.Options{20, 32}), c.ErrIntegrity) {
		t.Fatal("distinct heading occurrences with identical paths were merged")
	}
}
