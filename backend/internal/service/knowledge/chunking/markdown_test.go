package chunking_test

import (
	c "ai-eino-interview-agent/internal/service/knowledge/chunking"
	"encoding/json"
	"strings"
	"testing"
)

func wholeBlock(t *testing.T, r c.SplitResult, want string) {
	t.Helper()
	for _, s := range r.Segments {
		if strings.Contains(s.Content, want) {
			return
		}
	}
	t.Fatal("protected block was not preserved")
}

func TestHeadingPathsAndBoundaries(t *testing.T) {
	text := "# A\n\nintro\n\n## B\nbody\n\n### C ###\nlast\n\n## D\nend\n"
	r := mustSplit(t, text, c.Markdown, c.Options{TargetBytes: 1000, MaxBytes: 4096})
	want := []string{"A", "A / B", "A / B / C", "A / D"}
	if len(r.Segments) != len(want) {
		t.Fatal("sections mixed")
	}
	for i, s := range r.Segments {
		if s.Section != want[i] {
			t.Fatal("wrong heading path", s.Section)
		}
	}
	r = mustSplit(t, "# Same\none\n# Same\ntwo\n", c.Markdown, c.Options{1000, 4096})
	if len(r.Segments) != 2 {
		t.Fatal("repeated heading occurrence merged")
	}
	r = mustSplit(t, "# A\n\none\n", c.Markdown, c.Options{4, 64})
	if len(r.Segments) != 1 || r.Segments[0].Content != "# A\n\none\n" {
		t.Fatal("heading detached although it fits")
	}
	r = mustSplit(t, "# A\n\nfirst definition\n\nsecond condition\n", c.Markdown, c.Options{1000, 4096})
	if len(r.Segments) != 1 {
		t.Fatal("small same-section paragraphs not combined")
	}
}

func TestProtectedMarkdown(t *testing.T) {
	for _, tt := range []struct{ name, block string }{
		{"backtick", "```go\n  x := 1  \n\n# fake\n$$\n| a | b |\n```\n"},
		{"tilde", "~~~~python\n# not heading\n~~~\n~~~~~   \n"},
		{"indent", "   ```go\n\tindented\n   ```\n"},
		{"math_dollars", "$$\nx^2 + y^2 = z^2\n# literal formula text\n$$\n"},
		{"math_brackets", "\\[\nT(n) = n + 1\n\\]\n"},
		{"table", "| Term | Value |\n| :--- | ---: |\n| A | B |\n| C | D |\n"},
		{"list", "- first\n  continuation\n- second\n1. ordered\n2) alternative\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := mustSplit(t, "# Scope\n\nintro\n\n"+tt.block+"\nexplanation\n", c.Markdown, c.Options{20, 512})
			wholeBlock(t, r, tt.block)
			for _, s := range r.Segments {
				if s.Section != "Scope" {
					t.Fatal("protected content changed heading path")
				}
			}
		})
	}
}

func TestFormulaAndExplanationTogether(t *testing.T) {
	text := "# Cost\n\nDefinition under a stated condition.\n\n$$\nT(n)=n+1\n$$\n\nHere n denotes the input size.\n"
	r := mustSplit(t, text, c.Markdown, c.Options{1000, 4096})
	if len(r.Segments) != 1 || r.Segments[0].Content != text {
		t.Fatal("small formula and explanation were separated")
	}
}

func TestMarkdownFailuresReturnNoPartialData(t *testing.T) {
	for _, tt := range []struct {
		name, text string
		err        error
	}{
		{"code", "# Intro\nok\n\n```go\nPRIVATE_MARKER\n", c.ErrUnclosed},
		{"wrong_fence_type", "```\nx\n~~~\n", c.ErrUnclosed},
		{"short_closing", "````\nx\n```\n", c.ErrUnclosed},
		{"closing_with_info", "```\nx\n```more\n", c.ErrUnclosed},
		{"math_dollars", "intro\n\n$$\nPRIVATE_MARKER", c.ErrUnclosed},
		{"math_brackets", "\\[\nx\n", c.ErrUnclosed},
		{"nested_list_fence", "- ```go\nx\n```\n", c.ErrUnsupported},
		{"quote_fence", "> ```go\n> x\n> ```\n", c.ErrUnsupported},
		{"indented_fence", "    ```go\nx\n    ```\n", c.ErrUnsupported},
		{"tab_fence", "\t```go\nx\n\t```\n", c.ErrUnsupported},
		{"list_continuation_fence", "- item\n  ```go\n  x\n  ```\n", c.ErrUnsupported},
	} {
		t.Run(tt.name, func(t *testing.T) { expectFailure(t, tt.text, c.Markdown, c.Options{1000, 4096}, tt.err) })
	}
}

func TestSyntaxSubsetAndPlainText(t *testing.T) {
	// Setext headings, inline math and HTML are prose in this finite subset.
	text := "Setext title\n=====\ninline $x$ and $$x$$\n<div>text</div>\n"
	r := mustSplit(t, text, c.Markdown, c.Options{1000, 4096})
	if len(r.Segments) != 1 || r.Segments[0].Section != "" {
		t.Fatal("unsupported syntax guessed")
	}
	r = mustSplit(t, "# literal\n```\nnot closed", c.PlainText, c.Options{1000, 4096})
	if r.Segments[0].Section != "" {
		t.Fatal("plain text interpreted as Markdown")
	}
}

func technicalSample() string {
	return strings.Join([]string{"# 合成技术示例", "", "说明：以下内容仅用于离线排版测试。", "", "## 遍历", "", "假设输入长度为 n；先读取每个元素，再累加结果。", "", "```go", "sum := 0", "for _, x := range values {", "    sum += x", "}", "```", "", "## 公式", "", "固定上述假设，使用以下示意公式。", "", "$$", "T(n) = a*n + b", "$$", "", "n 表示输入长度，a、b 为常量。", "", "| 条件 | 说明 |", "| --- | --- |", "| n >= 0 | 合成边界条件 |", "", "- 保留条件说明", "- 不把样例作为外部权威证据", ""}, "\n")
}

func TestTechnicalMarkdownExample(t *testing.T) {
	r := mustSplit(t, technicalSample(), c.Markdown, c.Options{TargetBytes: 100, MaxBytes: 300})
	if len(r.Segments) < 3 {
		t.Fatal("example did not demonstrate section splitting")
	}
	wholeBlock(t, r, "$$\nT(n) = a*n + b\n$$\n")
	b, e := json.Marshal(r)
	if e != nil {
		t.Fatal(e)
	}
	t.Log("SPLIT_EXAMPLE=" + string(b))
}
