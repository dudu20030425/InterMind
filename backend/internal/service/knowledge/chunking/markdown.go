package chunking

import (
	"fmt"
	"strings"
)

type line struct {
	start, end int
	body       string
}
type block struct {
	start, end    int
	section, kind string
	atomic        bool
}
type heading struct {
	level int
	title string
}

func linesOf(text string) ([]line, error) {
	lines := make([]line, 0)
	for start := 0; start < len(text); {
		if len(lines) == MaxLines {
			return nil, ErrResourceLimit
		}
		end := len(text)
		bodyEnd := end
		if n := strings.IndexByte(text[start:], '\n'); n >= 0 {
			bodyEnd = start + n
			end = bodyEnd + 1
		}
		lines = append(lines, line{start, end, text[start:bodyEnd]})
		start = end
	}
	return lines, nil
}

// Only root blocks with zero to three leading ASCII spaces are recognized.
func root(s string) (string, bool) {
	i := 0
	for i < len(s) && s[i] == ' ' {
		i++
	}
	return s[i:], i <= 3
}
func atx(s string) (int, string, bool) {
	s, ok := root(s)
	if !ok {
		return 0, "", false
	}
	n := 0
	for n < len(s) && s[n] == '#' {
		n++
	}
	if n < 1 || n > 6 || n < len(s) && s[n] != ' ' && s[n] != '\t' {
		return 0, "", false
	}
	title := strings.TrimSpace(s[n:])
	end := len(title)
	for end > 0 && title[end-1] == '#' {
		end--
	}
	if end < len(title) && (end == 0 || title[end-1] == ' ' || title[end-1] == '\t') {
		title = strings.TrimSpace(title[:end])
	}
	if title == "" {
		title = strings.TrimSpace(s)
	}
	return n, title, true
}
func fence(s string) (byte, int, bool) {
	s, ok := root(s)
	if !ok || len(s) < 3 || s[0] != '`' && s[0] != '~' {
		return 0, 0, false
	}
	n := 0
	for n < len(s) && s[n] == s[0] {
		n++
	}
	return s[0], n, n >= 3
}
func closesFence(s string, ch byte, n int) bool {
	s, ok := root(s)
	if !ok {
		return false
	}
	i := 0
	for i < len(s) && s[i] == ch {
		i++
	}
	return i >= n && strings.TrimSpace(s[i:]) == ""
}
func mathClose(s string) string {
	s, ok := root(s)
	if !ok {
		return ""
	}
	s = strings.TrimSpace(s)
	if s == "$$" {
		return "$$"
	}
	if s == "\\[" {
		return "\\]"
	}
	return ""
}
func listItem(s string) bool {
	s, ok := root(s)
	if !ok || len(s) < 2 {
		return false
	}
	if (s[0] == '-' || s[0] == '+' || s[0] == '*') && (s[1] == ' ' || s[1] == '\t') {
		return true
	}
	i := 0
	for i < len(s) && i < 9 && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return i > 0 && i+1 < len(s) && (s[i] == '.' || s[i] == ')') && (s[i+1] == ' ' || s[i+1] == '\t')
}
func tableStart(lines []line, i int) bool {
	if i+1 >= len(lines) || !strings.Contains(lines[i].body, "|") {
		return false
	}
	s, ok := root(lines[i+1].body)
	if !ok {
		return false
	}
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "|")
	s = strings.TrimSuffix(s, "|")
	cells := strings.Split(s, "|")
	if len(cells) < 2 {
		return false
	}
	for _, cell := range cells {
		c := strings.TrimSpace(cell)
		c = strings.TrimPrefix(c, ":")
		c = strings.TrimSuffix(c, ":")
		if len(c) < 3 || strings.Trim(c, "-") != "" {
			return false
		}
	}
	return true
}
func special(lines []line, i int) bool {
	s := lines[i].body
	_, _, h := atx(s)
	_, _, f := fence(s)
	return h || f || mathClose(s) != "" || listItem(s) || tableStart(lines, i)
}

// Reject common container/indented protected delimiters instead of treating
// their contents as splittable prose. Full nested CommonMark is not supported.
func nestedProtected(s string) bool {
	t := strings.TrimLeft(s, " \t")
	_, _, f := fence(t)
	if (f || mathClose(t) != "") && t != s {
		trimmed, ok := root(s)
		if !ok || trimmed != t {
			return true
		}
	}
	if strings.HasPrefix(t, ">") {
		rest := strings.TrimSpace(strings.TrimLeft(t, "> "))
		_, _, f = fence(rest)
		return f || mathClose(rest) != ""
	}
	if listItem(s) {
		// The text after a list marker can itself open a nested fence/formula.
		i := strings.IndexAny(t, " \t")
		if i >= 0 {
			rest := strings.TrimSpace(t[i:])
			_, _, f = fence(rest)
			return f || mathClose(rest) != ""
		}
	}
	return false
}

func scan(text string, format Format) ([]block, error) {
	lines, err := linesOf(text)
	if err != nil {
		return nil, err
	}
	blocks := make([]block, 0)
	path := make([]heading, 0, 6)
	section := ""
	for i := 0; i < len(lines); {
		if strings.TrimSpace(lines[i].body) == "" {
			i++
			continue
		}
		if len(blocks) == MaxBlocks {
			return nil, ErrResourceLimit
		}
		start := i
		kind := "paragraph"
		atomic := false
		if format == Markdown {
			if nestedProtected(lines[i].body) {
				return nil, ErrUnsupported
			}
			if level, title, ok := atx(lines[i].body); ok {
				for len(path) > 0 && path[len(path)-1].level >= level {
					path = path[:len(path)-1]
				}
				path = append(path, heading{level, title})
				titles := make([]string, len(path))
				for j, h := range path {
					titles[j] = h.title
				}
				section = strings.Join(titles, " / ")
				if len(section) > MaxSectionBytes {
					return nil, ErrResourceLimit
				}
				kind = "heading"
				atomic = true
				i++
			} else if ch, n, ok := fence(lines[i].body); ok {
				kind = "code"
				atomic = true
				i++
				for i < len(lines) && !closesFence(lines[i].body, ch, n) {
					i++
				}
				if i == len(lines) {
					return nil, fmt.Errorf("%w: code at byte %d", ErrUnclosed, lines[start].start)
				}
				i++
			} else if close := mathClose(lines[i].body); close != "" {
				kind = "math"
				atomic = true
				i++
				for i < len(lines) && strings.TrimSpace(lines[i].body) != close {
					i++
				}
				if i == len(lines) {
					return nil, fmt.Errorf("%w: math at byte %d", ErrUnclosed, lines[start].start)
				}
				i++
			} else if tableStart(lines, i) {
				kind = "table"
				atomic = true
				i += 2
				for i < len(lines) && strings.TrimSpace(lines[i].body) != "" && strings.Contains(lines[i].body, "|") {
					_, _, h := atx(lines[i].body)
					_, _, f := fence(lines[i].body)
					if h || f || mathClose(lines[i].body) != "" {
						break
					}
					i++
				}
			} else if listItem(lines[i].body) {
				kind = "list"
				atomic = true
				i++
				for i < len(lines) && strings.TrimSpace(lines[i].body) != "" {
					if nestedProtected(lines[i].body) {
						return nil, ErrUnsupported
					}
					trimmed := strings.TrimLeft(lines[i].body, " \t")
					_, _, nestedFence := fence(trimmed)
					if trimmed != lines[i].body && (nestedFence || mathClose(trimmed) != "") {
						return nil, ErrUnsupported
					}
					_, _, h := atx(lines[i].body)
					_, _, f := fence(lines[i].body)
					if h || f || mathClose(lines[i].body) != "" || tableStart(lines, i) {
						break
					}
					i++
				}
			} else {
				i++
				for i < len(lines) && strings.TrimSpace(lines[i].body) != "" && !special(lines, i) {
					if nestedProtected(lines[i].body) {
						return nil, ErrUnsupported
					}
					i++
				}
			}
		} else {
			i++
			for i < len(lines) && strings.TrimSpace(lines[i].body) != "" {
				i++
			}
		}
		blocks = append(blocks, block{lines[start].start, lines[i-1].end, section, kind, atomic})
	}
	return blocks, nil
}
