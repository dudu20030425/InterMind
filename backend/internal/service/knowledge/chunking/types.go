// Package chunking splits bounded text into exact slices of normalized text.
// It does not produce domain.Chunk identities, fetch documents or call models.
package chunking

import "fmt"

type Format string

const (
	Markdown         Format = "markdown"
	PlainText        Format = "plain_text"
	MaxDocumentBytes        = 1 << 20
	MaxLines                = 65536
	MaxBlocks               = 16384
	MaxSegments             = 4096
	MaxSectionBytes         = 1024
)

type splitError string

func (e splitError) Error() string { return string(e) }

const (
	ErrFormat        splitError = "chunking: unsupported format"
	ErrEncoding      splitError = "chunking: invalid text encoding or control character"
	ErrOptions       splitError = "chunking: invalid options"
	ErrEmpty         splitError = "chunking: empty document"
	ErrUnclosed      splitError = "chunking: unclosed protected structure"
	ErrTooLong       splitError = "chunking: no safe split within maximum bytes"
	ErrIntegrity     splitError = "chunking: invalid split result"
	ErrResourceLimit splitError = "chunking: resource limit exceeded"
	ErrUnsupported   splitError = "chunking: unsupported nested protected structure"
)

type Options struct {
	TargetBytes int `json:"target_bytes"`
	MaxBytes    int `json:"max_bytes"`
}

func (o Options) Validate() error {
	if o.TargetBytes <= 0 || o.MaxBytes < o.TargetBytes || o.MaxBytes > 4096 {
		return ErrOptions
	}
	return nil
}

type Segment struct {
	Index     int    `json:"index"`
	Content   string `json:"content"`
	StartByte int64  `json:"start_byte"`
	EndByte   int64  `json:"end_byte"`
	Section   string `json:"section"`
}
type SplitResult struct {
	NormalizedText  string    `json:"normalized_text"`
	SplitterVersion string    `json:"splitter_version"`
	Segments        []Segment `json:"segments"`
}

func validFormat(f Format) bool { return f == Markdown || f == PlainText }

func version(f Format, o Options) string {
	return fmt.Sprintf("structure-aware-v1;norm=lf-strip-leading-bom-v1;format=%s;target=%d;max=%d;doc=%d;lines=%d;blocks=%d;segments=%d;section=%d", f, o.TargetBytes, o.MaxBytes, MaxDocumentBytes, MaxLines, MaxBlocks, MaxSegments, MaxSectionBytes)
}
