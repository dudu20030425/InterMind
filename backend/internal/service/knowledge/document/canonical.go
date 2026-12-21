package document

import (
	"fmt"
	"unicode/utf8"
)

// CanonicalEncode implements CanonicalEncode-v1, not Go's JSON escaping rules.
// Nil and empty inputs both encode as []; array order is always significant.
// Resource checks precede allocation and every string must be valid UTF-8.
func CanonicalEncode(fields []string) ([]byte, error) {
	if len(fields) > MaxCanonicalFields {
		return nil, fmt.Errorf("%w: %w", ErrCanonical, ErrResourceLimit)
	}
	size := 2
	for i, s := range fields {
		if len(s) > MaxCanonicalBytes {
			return nil, fmt.Errorf("%w: %w", ErrCanonical, ErrResourceLimit)
		}
		if !utf8.ValidString(s) {
			return nil, ErrCanonical
		}
		size += 2
		if i > 0 {
			size++
		}
		for j := 0; j < len(s); j++ {
			switch {
			case s[j] < 0x20:
				size += 6
			case s[j] == '"' || s[j] == '\\':
				size += 2
			default:
				size++
			}
		}
		if size > MaxCanonicalBytes {
			return nil, fmt.Errorf("%w: %w", ErrCanonical, ErrResourceLimit)
		}
	}
	const hex = "0123456789abcdef"
	out := make([]byte, 0, size)
	out = append(out, '[')
	for i, s := range fields {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, '"')
		for j := 0; j < len(s); j++ {
			c := s[j]
			switch {
			case c < 0x20:
				out = append(out, '\\', 'u', '0', '0', hex[c>>4], hex[c&15])
			case c == '"' || c == '\\':
				out = append(out, '\\', c)
			default:
				out = append(out, c)
			}
		}
		out = append(out, '"')
	}
	return append(out, ']'), nil
}
