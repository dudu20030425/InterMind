package chunking

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"sort"
	"time"
	"unicode/utf8"
)

type Timing struct{ AST, Split time.Duration }
type boundarySet struct{ declarations, topStatements, statements []int }

// lexicalEnds repairs normalized raw literal/comment End positions, including CR
// in backtick imports. It measures immutable bytes, never scanner literal length.
func lexicalEnds(raw []byte) []p.ByteSpan {
	fs := token.NewFileSet()
	file := fs.AddFile("snapshot", -1, len(raw))
	var scan scanner.Scanner
	scan.Init(file, raw, nil, scanner.ScanComments)
	out := []p.ByteSpan{}
	for {
		pos, tok, lit := scan.Scan()
		if tok == token.EOF {
			break
		}
		start := file.Offset(pos)
		end := start + len(tok.String())
		if lit != "" {
			end = start + len(lit)
		}
		if tok == token.STRING && start < len(raw) && raw[start] == '`' {
			if close := bytes.IndexByte(raw[start+1:], '`'); close >= 0 {
				end = start + close + 2
			}
		}
		if tok == token.COMMENT {
			if bytes.HasPrefix(raw[start:], []byte("//")) {
				if lf := bytes.IndexByte(raw[start:], '\n'); lf >= 0 {
					end = start + lf
				} else {
					end = len(raw)
				}
			} else if close := bytes.Index(raw[start+2:], []byte("*/")); close >= 0 {
				end = start + close + 4
			}
		}
		if tok == token.SEMICOLON && lit == "\n" {
			continue
		}
		if end > len(raw) {
			end = len(raw)
		}
		out = append(out, p.ByteSpan{StartByte: uint64(start), EndByte: uint64(end)})
	}
	return out
}
func astBoundaries(f p.ProjectFile) (boundarySet, error) {
	fs := token.NewFileSet()
	tree, e := parser.ParseFile(fs, f.Path, f.RawContent, parser.ParseComments|parser.AllErrors)
	if e != nil {
		return boundarySet{}, e
	}
	tf := fs.File(tree.Pos())
	tokens := lexicalEnds(f.RawContent)
	offset := func(pos token.Pos) int { return tf.Offset(pos) }
	end := func(pos token.Pos) int {
		at := offset(pos)
		i := sort.Search(len(tokens), func(i int) bool { return tokens[i].EndByte >= uint64(at) })
		if i < len(tokens) && tokens[i].StartByte < uint64(at) {
			at = int(tokens[i].EndByte)
		}
		return at
	}
	b := boundarySet{declarations: []int{0, len(f.RawContent)}}
	for _, decl := range tree.Decls {
		b.declarations = append(b.declarations, offset(decl.Pos()), end(decl.End()))
		var docs *ast.CommentGroup
		switch d := decl.(type) {
		case *ast.FuncDecl:
			docs = d.Doc
			if d.Body != nil {
				for _, stmt := range d.Body.List {
					b.topStatements = append(b.topStatements, offset(stmt.Pos()), end(stmt.End()))
				}
			}
		case *ast.GenDecl:
			docs = d.Doc
		}
		if docs != nil {
			b.declarations = append(b.declarations, offset(docs.Pos()))
		}
		ast.Inspect(decl, func(node ast.Node) bool {
			if s, ok := node.(ast.Stmt); ok {
				b.statements = append(b.statements, offset(s.Pos()), end(s.End()))
			}
			return true
		})
	}
	b.declarations = sortedUnique(b.declarations)
	b.topStatements = sortedUnique(b.topStatements)
	b.statements = sortedUnique(b.statements)
	return b, nil
}
func sortedUnique(in []int) []int {
	sort.Ints(in)
	out := in[:0]
	for _, x := range in {
		if len(out) == 0 || out[len(out)-1] != x {
			out = append(out, x)
		}
	}
	return out
}
func lastBoundary(points []int, start, limit int) int {
	i := sort.SearchInts(points, limit+1) - 1
	if i >= 0 && points[i] > start {
		return points[i]
	}
	return 0
}
func window(raw []byte, start, end int, b boundarySet, cfg p.SplitterConfig) (int, string) {
	if end-start <= cfg.MaxChunkBytes {
		if len(b.statements) > 0 {
			return end, "statement"
		}
		return end, "line"
	}
	target := start + cfg.TargetMaxBytes
	hard := start + cfg.MaxChunkBytes
	for _, limit := range []int{target, hard} {
		if cut := lastBoundary(b.topStatements, start, limit); cut > 0 {
			return cut, "statement"
		}
		if cut := lastBoundary(b.statements, start, limit); cut > 0 {
			return cut, "statement"
		}
	}
	// Prefer a blank line in the soft window, then any complete natural line.
	slice := raw[start:target]
	if n := bytes.LastIndex(slice, []byte("\n\n")); n >= 0 {
		return start + n + 2, "line"
	}
	if n := bytes.LastIndexByte(slice, '\n'); n >= 0 {
		return start + n + 1, "line"
	}
	if n := bytes.LastIndexByte(raw[start:hard], '\n'); n >= 0 {
		return start + n + 1, "line"
	}
	cut := target
	for cut > start && !utf8.RuneStart(raw[cut]) {
		cut--
	}
	if cut == start {
		_, size := utf8.DecodeRune(raw[start:])
		cut = start + size
	}
	return cut, "utf8"
}
func Split(ctx context.Context, scope p.Scope, files []p.ProjectFile, symbols []p.Symbol, cfg p.SplitterConfig) ([]p.DerivedChunk, Timing, error) {
	var timing Timing
	if !scope.Valid() || cfg.Validate() != nil {
		return nil, timing, p.ErrInvalid
	}
	ordered := append([]p.ProjectFile(nil), files...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Path < ordered[j].Path })
	out := []p.DerivedChunk{}
	indexed := 0
	for _, f := range ordered {
		if e := ctx.Err(); e != nil {
			return nil, timing, e
		}
		if f.VersionID != scope.VersionID || f.Validate() != nil {
			return nil, timing, p.ErrInvalid
		}
		if f.Disposition == p.Excluded || f.ByteSize == 0 {
			continue
		}
		b := boundarySet{}
		isGo := f.ParseStatus == p.ParseParsed
		if isGo {
			started := time.Now()
			var e error
			b, e = astBoundaries(f)
			timing.AST += time.Since(started)
			if e != nil {
				return nil, timing, e
			}
		}
		started := time.Now()
		ordinal := uint64(0)
		emit := func(start, end int, strategy string) error {
			if e := ctx.Err(); e != nil {
				return e
			}
			if start >= end {
				return p.ErrInvalid
			}
			raw := f.RawContent[start:end]
			hash := p.HashBytes(raw)
			span := p.ByteSpan{StartByte: uint64(start), EndByte: uint64(end)}
			c := p.Chunk{ChunkID: p.ChunkIdentity(scope, f.Path, span, hash, cfg.Profile()), VersionID: scope.VersionID, FileID: f.FileID, Ordinal: ordinal, ByteSpan: span, ContentHash: hash, SplitterVersion: cfg.Profile(), Indexable: p.Meaningful(raw), IndexState: p.IndexSkipped}
			if c.Indexable {
				c.IndexState = p.IndexPending
				h := hash
				c.EmbeddingInputHash = &h
				indexed++
			}
			if indexed > cfg.MaxIndexableChunks || len(out) >= cfg.MaxTotalChunks {
				return p.ErrDerivedLimit
			}
			// Only strictly contained chunks receive a parent. Merged declarations and
			// adjacent comments outside a function never pretend to be inside it.
			for _, s := range symbols {
				if s.FileID == f.FileID && (s.Kind == "function" || s.Kind == "method") && s.StartByte <= c.StartByte && s.EndByte >= c.EndByte {
					id := s.SymbolID
					c.ParentSymbolID = &id
					break
				}
			}
			out = append(out, p.DerivedChunk{Chunk: c, Strategy: strategy})
			ordinal++
			return nil
		}
		if !isGo {
			for start := 0; start < len(f.RawContent); {
				end, strategy := window(f.RawContent, start, len(f.RawContent), boundarySet{}, cfg)
				if e := emit(start, end, strategy); e != nil {
					return nil, timing, e
				}
				start = end
			}
		} else {
			pendingStart, pendingEnd := -1, -1
			flush := func() error {
				if pendingStart >= 0 {
					if e := emit(pendingStart, pendingEnd, "declaration"); e != nil {
						return e
					}
					pendingStart, pendingEnd = -1, -1
				}
				return nil
			}
			for i := 0; i < len(b.declarations)-1; i++ {
				start, end := b.declarations[i], b.declarations[i+1]
				length := end - start
				if length == 0 {
					continue
				}
				if length > cfg.MaxChunkBytes {
					if e := flush(); e != nil {
						return nil, timing, e
					}
					for at := start; at < end; {
						cut, strategy := window(f.RawContent, at, end, b, cfg)
						if e := emit(at, cut, strategy); e != nil {
							return nil, timing, e
						}
						at = cut
					}
					continue
				}
				if pendingStart >= 0 && (end-pendingStart > cfg.MaxChunkBytes || end-pendingStart > cfg.TargetMaxBytes && (pendingEnd-pendingStart >= cfg.TargetMinBytes || length >= cfg.TargetMinBytes)) {
					if e := flush(); e != nil {
						return nil, timing, e
					}
				}
				if pendingStart < 0 {
					pendingStart = start
				}
				pendingEnd = end
				if pendingEnd-pendingStart >= cfg.TargetMaxBytes {
					if e := flush(); e != nil {
						return nil, timing, e
					}
				}
			}
			if e := flush(); e != nil {
				return nil, timing, e
			}
		}
		timing.Split += time.Since(started)
	}
	return out, timing, nil
}
