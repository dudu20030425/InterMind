package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	ErrZIP   = errors.New("invalid or unreadable ZIP")
	ErrPath  = errors.New("unsafe or conflicting ZIP path")
	ErrLimit = errors.New("ZIP resource limit exceeded")
	ErrEmpty = errors.New("ZIP has no meaningful included text")
)

type Limits struct {
	MaxZIPBytes, MaxExpandedBytes int64
	MaxEntries, MaxIncludedFiles  int
	MaxFileBytes, MaxSourceBytes  int64
	MaxPathBytes, MaxPathDepth    int
}

func DefaultLimits() Limits {
	return Limits{20 << 20, 100 << 20, 10000, 2000, 512 << 10, 10 << 20, 512, 32}
}
func (l Limits) valid() bool {
	return l.MaxZIPBytes > 0 && l.MaxExpandedBytes > 0 && l.MaxExpandedBytes < 1<<62 && l.MaxEntries > 0 && l.MaxIncludedFiles > 0 && l.MaxFileBytes > 0 && l.MaxFileBytes <= 0xffffff && l.MaxSourceBytes > 0 && l.MaxPathBytes > 0 && l.MaxPathBytes <= 512 && l.MaxPathDepth > 0
}
func (l Limits) profile() string {
	b, _ := json.Marshal(l)
	return FilterVersion + ":" + string(p.HashBytes(b))
}
func canonical(name string, dir bool, l Limits) (string, error) {
	if !utf8.ValidString(name) || name == "" {
		return "", ErrPath
	}
	name = strings.ReplaceAll(name, "\\", "/")
	if len(name) > l.MaxPathBytes || len(strings.Split(strings.TrimSuffix(name, "/"), "/")) > l.MaxPathDepth {
		return "", ErrPath
	}
	if strings.HasPrefix(name, "/") || strings.Contains(name, ":") {
		return "", ErrPath
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", ErrPath
		}
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return "", ErrPath
		}
	}
	clean := path.Clean(name)
	if clean == "." || strings.HasPrefix(clean, "/") || len(clean) > l.MaxPathBytes || len(strings.Split(clean, "/")) > l.MaxPathDepth {
		return "", ErrPath
	}
	// A slash terminator must describe a directory, not a regular file alias.
	if strings.HasSuffix(name, "/") && !dir {
		return "", ErrPath
	}
	return clean, nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(b []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	return r.r.Read(b)
}

// ReadZIP never extracts to disk or executes content. Path/type checks precede
// filtering, including for excluded entries. Unread excluded bodies are unverified.
func ReadZIP(ctx context.Context, at io.ReaderAt, size int64, l Limits) (p.Snapshot, error) {
	if at == nil || !l.valid() || size < 0 {
		return p.Snapshot{}, p.ErrInvalid
	}
	if e := ctx.Err(); e != nil {
		return p.Snapshot{}, e
	}
	if size > l.MaxZIPBytes {
		return p.Snapshot{}, ErrLimit
	}
	zr, e := zip.NewReader(io.NewSectionReader(at, 0, size), size)
	if e != nil {
		return p.Snapshot{}, ErrZIP
	}
	if len(zr.File) > l.MaxEntries {
		return p.Snapshot{}, ErrLimit
	}
	type entry struct {
		f    *zip.File
		name string
		dir  bool
	}
	entries := make([]entry, 0, len(zr.File))
	seen := map[string]bool{}
	files := map[string]bool{}
	for _, f := range zr.File {
		if e := ctx.Err(); e != nil {
			return p.Snapshot{}, e
		}
		if f.Flags&1 != 0 {
			return p.Snapshot{}, ErrZIP
		}
		mode := f.Mode()
		dir := mode.IsDir()
		if !dir && !mode.IsRegular() || mode.Type() & ^fs.ModeDir != 0 {
			return p.Snapshot{}, ErrPath
		}
		name, e := canonical(f.Name, dir, l)
		if e != nil {
			return p.Snapshot{}, e
		}
		if _, exists := seen[name]; exists {
			return p.Snapshot{}, ErrPath
		}
		seen[name] = dir
		if !dir {
			files[name] = true
		}
		entries = append(entries, entry{f, name, dir})
	}
	for name := range seen {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if files[parent] {
				return p.Snapshot{}, ErrPath
			}
		}
	}
	out := make([]p.ProjectFile, 0, len(entries))
	var expanded, source int64
	included := 0
	for _, item := range entries {
		if e := ctx.Err(); e != nil {
			return p.Snapshot{}, e
		}
		if item.dir {
			continue
		}
		f := item.f
		language, reason := classify(item.name)
		v := p.ProjectFile{Path: item.name, PathHash: p.HashBytes([]byte(item.name)), Language: language, ByteSize: f.UncompressedSize64, Disposition: p.Excluded, ParseStatus: p.ParseSkipped}
		if reason == "" && f.UncompressedSize64 > uint64(l.MaxFileBytes) {
			reason = ReasonTooLarge
		}
		if reason == "" {
			reader, e := f.Open()
			if e != nil {
				return p.Snapshot{}, ErrZIP
			}
			cap := l.MaxFileBytes
			if remaining := l.MaxExpandedBytes - expanded; remaining < cap {
				cap = remaining
			}
			raw, e := io.ReadAll(io.LimitReader(contextReader{ctx, reader}, cap+1))
			closeErr := reader.Close()
			expanded += int64(len(raw))
			if ctx.Err() != nil {
				return p.Snapshot{}, ctx.Err()
			}
			if expanded > l.MaxExpandedBytes {
				return p.Snapshot{}, ErrLimit
			}
			if e != nil || closeErr != nil {
				return p.Snapshot{}, ErrZIP
			}
			if int64(len(raw)) > l.MaxFileBytes {
				reason = ReasonTooLarge
			} else {
				v.ByteSize = uint64(len(raw))
				switch {
				case !utf8.Valid(raw):
					reason = ReasonEncoding
				case bytes.IndexByte(raw, 0) >= 0:
					reason = ReasonBinary
				case sensitive(raw):
					reason = ReasonSensitiveContent
				}
				if reason == "" {
					included++
					source += int64(len(raw))
					if included > l.MaxIncludedFiles || source > l.MaxSourceBytes {
						return p.Snapshot{}, ErrLimit
					}
					if raw == nil {
						raw = []byte{}
					}
					h := p.HashBytes(raw)
					v.RawContent = raw
					v.ContentHash = &h
					v.Disposition = p.Included
					v.ParseStatus = p.ParsePending
				}
			}
		}
		if reason != "" {
			r := reason
			v.ExclusionReason = &r
		}
		out = append(out, v)
	}
	snapshot, e := p.SealSnapshot(out, l.profile())
	if e != nil {
		return p.Snapshot{}, ErrEmpty
	}
	return snapshot, nil
}
