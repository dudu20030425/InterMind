package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	"context"
	"math"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

type KeywordTerm struct {
	Text   string
	Parts  []string
	Han    bool
	Weight float64
}

var technicalWord = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*(?:[./:][A-Za-z0-9_*]+)*|[\p{Han}]+`)
var identifiers = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)
var commonWords = map[string]bool{"how": true, "what": true, "the": true, "is": true, "and": true, "or": true, "to": true, "of": true, "in": true, "a": true, "an": true, "does": true, "with": true, "func": true, "return": true, "var": true, "nil": true, "true": true, "false": true, "如何": true, "什么": true, "哪里": true, "是否": true, "的": true, "与": true, "和": true}

func identifierParts(s string) []string {
	out := []string{}
	for _, word := range identifiers.FindAllString(s, -1) {
		for _, piece := range strings.Split(word, "_") {
			r := []rune(piece)
			start := 0
			for i := 1; i < len(r); i++ {
				boundary := unicode.IsDigit(r[i]) != unicode.IsDigit(r[i-1]) || unicode.IsLower(r[i-1]) && unicode.IsUpper(r[i]) || unicode.IsUpper(r[i-1]) && unicode.IsUpper(r[i]) && i+1 < len(r) && unicode.IsLower(r[i+1])
				if boundary {
					out = append(out, strings.ToLower(string(r[start:i])))
					start = i
				}
			}
			if len(r) > 0 {
				out = append(out, strings.ToLower(string(r[start:])))
			}
		}
	}
	return uniqueStrings(out)
}
func uniqueStrings(s []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, x := range s {
		if x != "" && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}
func keywordTerms(q d.CodeSearchRequest) []KeywordTerm {
	inputs := q.Keywords
	if len(inputs) == 0 {
		inputs = []string{q.SemanticQuery}
	}
	terms := map[string]KeywordTerm{}
	for _, input := range inputs {
		for _, word := range technicalWord.FindAllString(input, -1) {
			root := strings.ToLower(word)
			han := false
			for _, r := range word {
				han = han || unicode.Is(unicode.Han, r)
			}
			weight := 1.0
			if commonWords[root] || !han && len(root) == 1 {
				weight = .1
			}
			parts := identifierParts(word)
			// Keep the richest split; lexical ties make variant order irrelevant.
			if previous, exists := terms[root]; exists {
				if len(previous.Parts) > len(parts) || len(previous.Parts) == len(parts) && strings.Join(previous.Parts, "\x00") <= strings.Join(parts, "\x00") {
					continue
				}
			}
			terms[root] = KeywordTerm{root, parts, han, weight}
		}
	}
	// An explicitly repeated split of a longer identifier is not another vote.
	redundant := map[string]bool{}
	for root, t := range terms {
		for _, part := range t.Parts {
			if part != root {
				redundant[part] = true
			}
		}
	}
	out := []KeywordTerm{}
	meaningful := false
	for root, t := range terms {
		if !redundant[root] {
			out = append(out, t)
			meaningful = meaningful || t.Weight == 1
		}
	}
	if !meaningful {
		return nil
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Text < out[j].Text })
	return out
}
func keywordScore(raw []byte, filePath string, terms []KeywordTerm) (float64, []d.SourceMatch) {
	text := string(raw)
	full := map[string]int{}
	parts := map[string]int{}
	for _, word := range technicalWord.FindAllString(text, -1) {
		full[strings.ToLower(word)]++
	}
	idCounts := map[string]int{}
	for _, id := range identifiers.FindAllString(text, -1) {
		fullKey := strings.ToLower(id)
		idCounts[fullKey]++
		for _, part := range identifierParts(id) {
			if part != fullKey {
				parts[part]++
			}
		}
	}
	for id, count := range idCounts {
		full[id] = max(full[id], count)
	}
	score := 0.0
	matches := []d.SourceMatch{}
	usedParts := map[string]bool{}
	norm := 1 / (1 + float64(len(raw))/4096)
	ordered := append([]KeywordTerm(nil), terms...)
	sort.SliceStable(ordered, func(i, j int) bool { return full[ordered[i].Text] > 0 && full[ordered[j].Text] == 0 })
	for _, t := range ordered {
		frequency := full[t.Text]
		kind := "identifier"
		coverage := 1.0
		if t.Han {
			frequency = strings.Count(text, t.Text)
			kind = "han_phrase"
		}
		value := 0.0
		if frequency > 0 {
			value = 4 * float64(frequency) / float64(frequency+1)
			for _, part := range t.Parts {
				usedParts[part] = true
			}
		} else if !t.Han {
			matched := 0
			frequency = 0
			for _, part := range t.Parts {
				if !usedParts[part] && (parts[part] > 0 || full[part] > 0) {
					matched++
					frequency = max(frequency, max(parts[part], full[part]))
					usedParts[part] = true
				}
			}
			if matched > 0 {
				coverage = float64(matched) / float64(len(t.Parts))
				value = 1.5 * coverage * float64(frequency) / float64(frequency+1)
				kind = "component"
			}
		}
		contribution := t.Weight * value * norm
		if contribution > 0 {
			score += contribution
			matches = append(matches, d.SourceMatch{Kind: kind, Term: t.Text, Frequency: frequency, Contribution: contribution})
		}
		p := strings.ToLower(filePath)
		if p == t.Text || path.Base(p) == t.Text || strings.Contains("/"+p+"/", "/"+t.Text+"/") {
			value = t.Weight * 2
			score += value
			matches = append(matches, d.SourceMatch{Kind: "path", Term: t.Text, Frequency: 1, Contribution: value})
		}
	}
	return score, matches
}

type KeywordRetriever struct{ sourceRetriever }

func NewKeywordRetriever(b *Boundary, timeout time.Duration) (*KeywordRetriever, error) {
	base, e := newSourceRetriever(b, timeout)
	if e != nil {
		return nil, e
	}
	return &KeywordRetriever{base}, nil
}
func (r *KeywordRetriever) Retrieve(ctx context.Context, s Snapshot, q d.CodeSearchRequest) (out SourceResult, err error) {
	start := time.Now()
	out.Metrics = SourceMetrics{LogicalCalls: 1, RepositoryReads: map[string]int{}}
	defer func() { finishSource(&out, err, start) }()
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	s, reads, e := r.prepare(ctx, s, q, &out.Metrics)
	if e != nil {
		err = e
		return
	}
	if q.Budget.KeywordHits == 0 {
		out.Skipped = true
		out.Metrics.Reason = "keyword_disabled"
		return
	}
	out.Terms = keywordTerms(q)
	if len(out.Terms) > 64 {
		err = d.ErrRequest
		return
	}
	if len(out.Terms) == 0 {
		out.Skipped = true
		out.Metrics.Reason = "no_keyword_terms"
		return
	}
	phase := time.Now()
	data, e := loadSource(ctx, s, reads, false)
	out.Metrics.ReadTime = time.Since(phase)
	if e != nil {
		err = e
		return
	}
	type hit struct {
		c       sourceChunk
		score   float64
		matches []d.SourceMatch
	}
	hits := []hit{}
	phase = time.Now()
	for _, c := range data.chunks {
		if err = ctx.Err(); err != nil {
			return
		}
		out.Metrics.ScannedChunks++
		out.Metrics.ScannedBytes += len(c.raw)
		score, matches := keywordScore(c.raw, c.file.Path, out.Terms)
		if math.IsNaN(score) || math.IsInf(score, 0) {
			err = d.ErrIntegrity
			return
		}
		if score > 0 {
			hits = append(hits, hit{c, score, matches})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].c.chunk.ChunkID < hits[j].c.chunk.ChunkID
	})
	out.Metrics.Candidates = len(hits)
	for _, h := range hits[:min(len(hits), q.Budget.KeywordHits)] {
		candidate, e := sourceCandidate(s, h.c, "keyword")
		if e != nil {
			err = e
			return
		}
		value := h.score
		candidate.KeywordScore = &value
		candidate.ChannelRank = len(out.Candidates) + 1
		candidate.Matches = h.matches
		out.Candidates = append(out.Candidates, candidate)
	}
	out.Metrics.ScanTime = time.Since(phase)
	err = s.recheck(ctx)
	return
}
