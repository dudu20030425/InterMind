package parsing

import (
	p "ai-eino-interview-agent/internal/domain/project"
	repository "ai-eino-interview-agent/internal/repository/project"
	"context"
	"time"
)

type Service struct{ repository *repository.MySQL }
type Output struct {
	Result  p.ParseResult
	Receipt p.ParseReceipt
	Timings Timings
}

func New(r *repository.MySQL) (*Service, error) {
	if r == nil {
		return nil, p.ErrInvalid
	}
	return &Service{r}, nil
}
func (s *Service) ParseVersion(ctx context.Context, scope p.Scope) (Output, error) {
	started := time.Now()
	version, files, e := s.repository.ReadFrozenSnapshot(ctx, scope)
	read := time.Since(started)
	if e != nil {
		return Output{}, e
	}
	result, timing, e := Analyze(ctx, scope.VersionID, *version.ManifestHash, files)
	timing.Read = read
	if e != nil {
		return Output{}, e
	}
	started = time.Now()
	receipt, e := s.repository.SaveParseResult(ctx, scope, result)
	timing.Persist = time.Since(started)
	if e != nil {
		return Output{}, e
	}
	return Output{result, receipt, timing}, nil
}
