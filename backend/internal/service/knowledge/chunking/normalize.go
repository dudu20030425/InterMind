package chunking

import (
	"strings"
	"unicode/utf8"
)

// Normalize strips exactly one leading UTF-8 BOM, converts CRLF to LF, and
// otherwise preserves bytes. Embedded BOMs are data. Offsets thereafter refer
// ONLY to this normalized string, not original upload/file coordinates.
func Normalize(text string) (string, error) {
	if len(text) > MaxDocumentBytes {
		return "", ErrResourceLimit
	}
	if !utf8.ValidString(text) {
		return "", ErrEncoding
	}
	text = strings.TrimPrefix(text, "\ufeff")
	if strings.HasPrefix(text, "\ufeff") {
		return "", ErrEncoding
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if strings.ContainsAny(text, "\r\x00") {
		return "", ErrEncoding
	}
	if strings.TrimSpace(text) == "" {
		return "", ErrEmpty
	}
	return text, nil
}
