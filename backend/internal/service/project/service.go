package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	repository "ai-eino-interview-agent/internal/repository/project"
	"context"
	"io"
)

const (
	multipartOverheadBytes        int64 = 1 << 20
	multipartTransportMarginBytes int64 = 1 << 20
)

// The application accepts a 20 MiB ZIP plus up to 1 MiB of bounded multipart
// fields and headers. Hertz itself gets a further 1 MiB margin so known
// Content-Length overruns reach the unified handler response instead of the
// server's transport-level rejection path.
func DefaultMultipartBodyLimit() int64 {
	return DefaultLimits().MaxZIPBytes + multipartOverheadBytes
}

func DefaultTransportBodyLimit() int {
	return int(DefaultMultipartBodyLimit() + multipartTransportMarginBytes)
}

type Service struct {
	repository *repository.MySQL
	limits     Limits
}

func New(r *repository.MySQL, limits Limits) (*Service, error) {
	if r == nil || !limits.valid() {
		return nil, p.ErrInvalid
	}
	return &Service{r, limits}, nil
}
func (s *Service) SubmitZIP(ctx context.Context, request p.SubmitRequest, reader io.ReaderAt, size int64) (p.SubmitResult, error) {
	if e := request.Validate(); e != nil {
		return p.SubmitResult{}, e
	}
	snapshot, e := ReadZIP(ctx, reader, size, s.limits)
	if e != nil {
		return p.SubmitResult{}, e
	}
	return s.repository.SubmitSnapshot(ctx, request, snapshot)
}
