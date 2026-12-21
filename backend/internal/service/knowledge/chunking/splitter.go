package chunking

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Split never returns partial segments on failure. No IDs or hashes are made.
func Split(text string, format Format, options Options) (SplitResult, error) {
	var zero SplitResult
	if !validFormat(format) {
		return zero, ErrFormat
	}
	if err := options.Validate(); err != nil {
		return zero, err
	}
	normalized, err := Normalize(text)
	if err != nil {
		return zero, err
	}
	blocks, err := scan(normalized, format)
	if err != nil {
		return zero, err
	}
	units := make([]block, 0, len(blocks))
	for _, b := range blocks {
		if b.end-b.start <= options.MaxBytes {
			units = append(units, b)
			continue
		}
		if b.atomic {
			return zero, fmt.Errorf("%w: %s at byte %d", ErrTooLong, b.kind, b.start)
		}
		// Oversized prose is divided only at complete existing line boundaries.
		lines, err := linesOf(normalized[b.start:b.end])
		if err != nil {
			return zero, err
		}
		start, end := b.start, b.start
		for _, l := range lines {
			if l.end-l.start > options.MaxBytes {
				return zero, fmt.Errorf("%w: prose line at byte %d", ErrTooLong, b.start+l.start)
			}
			if end > start && (end-start >= options.TargetBytes || b.start+l.end-start > options.MaxBytes) {
				units = append(units, block{start, end, b.section, "prose-lines", false})
				start = b.start + l.start
			}
			end = b.start + l.end
		}
		if end > start {
			units = append(units, block{start, end, b.section, "prose-lines", false})
		}
		if len(units) > MaxBlocks {
			return zero, ErrResourceLimit
		}
	}
	if len(units) > MaxBlocks {
		return zero, ErrResourceLimit
	}
	// Keep a heading with the first following knowledge unit whenever it fits.
	grouped := make([]block, 0, len(units))
	for i := 0; i < len(units); i++ {
		b := units[i]
		if b.kind == "heading" && i+1 < len(units) && units[i+1].section == b.section && units[i+1].kind != "heading" && units[i+1].end-b.start <= options.MaxBytes {
			b.end = units[i+1].end
			i++
		}
		grouped = append(grouped, b)
	}
	result := SplitResult{NormalizedText: normalized, SplitterVersion: version(format, options), Segments: make([]Segment, 0)}
	emit := func(b block) error {
		if len(result.Segments) == MaxSegments {
			return ErrResourceLimit
		}
		result.Segments = append(result.Segments, Segment{Index: len(result.Segments), Content: normalized[b.start:b.end], StartByte: int64(b.start), EndByte: int64(b.end), Section: b.section})
		return nil
	}
	if len(grouped) > 0 {
		current := grouped[0]
		for _, next := range grouped[1:] {
			if next.kind != "heading" && current.section == next.section && current.end-current.start < options.TargetBytes && next.end-current.start <= options.MaxBytes {
				current.end = next.end
				continue
			}
			if err := emit(current); err != nil {
				return zero, err
			}
			current = next
		}
		if err := emit(current); err != nil {
			return zero, err
		}
	}
	if err := ValidateResult(result, format, options); err != nil {
		return zero, err
	}
	return result, nil
}

// ValidateResult independently checks exact slices, normalized text, coverage,
// section ownership and preservation of recognized atomic blocks. It does not
// prove provenance of the input or relevance of its technical assertions.
func ValidateResult(r SplitResult, format Format, options Options) error {
	if !validFormat(format) || options.Validate() != nil {
		return ErrIntegrity
	}
	normalized, err := Normalize(r.NormalizedText)
	if err != nil || normalized != r.NormalizedText || r.SplitterVersion != version(format, options) || len(r.Segments) == 0 || len(r.Segments) > MaxSegments {
		return ErrIntegrity
	}
	end := int64(0)
	for i, s := range r.Segments {
		if s.Index != i || s.StartByte < end || s.StartByte < 0 || s.EndByte <= s.StartByte || s.EndByte > int64(len(normalized)) || s.EndByte-s.StartByte > int64(options.MaxBytes) {
			return ErrIntegrity
		}
		if s.StartByte < int64(len(normalized)) && !utf8.RuneStart(normalized[int(s.StartByte)]) || s.EndByte < int64(len(normalized)) && !utf8.RuneStart(normalized[int(s.EndByte)]) {
			return ErrIntegrity
		}
		if !utf8.ValidString(s.Content) || s.Content != normalized[s.StartByte:s.EndByte] || strings.TrimSpace(s.Content) == "" || !utf8.ValidString(s.Section) || len(s.Section) > MaxSectionBytes {
			return ErrIntegrity
		}
		if strings.TrimSpace(normalized[end:s.StartByte]) != "" {
			return ErrIntegrity
		}
		end = s.EndByte
	}
	if strings.TrimSpace(normalized[end:]) != "" {
		return ErrIntegrity
	}
	blocks, err := scan(normalized, format)
	if err != nil {
		return ErrIntegrity
	}
	// Both lists are ordered; use a moving segment cursor, not quadratic scans.
	segment := 0
	for _, b := range blocks {
		for segment < len(r.Segments) && r.Segments[segment].EndByte <= int64(b.start) {
			segment++
		}
		for j := segment; j < len(r.Segments) && r.Segments[j].StartByte < int64(b.end); j++ {
			s := r.Segments[j]
			if s.Section != b.section {
				return ErrIntegrity
			}
			if b.kind == "heading" && s.StartByte < int64(b.start) && strings.TrimSpace(normalized[s.StartByte:int64(b.start)]) != "" {
				return ErrIntegrity
			}
			if b.atomic && (s.StartByte > int64(b.start) || s.EndByte < int64(b.end)) {
				return ErrIntegrity
			}
		}
	}
	return nil
}
