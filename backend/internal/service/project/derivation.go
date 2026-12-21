package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	repository "ai-eino-interview-agent/internal/repository/project"
	"ai-eino-interview-agent/internal/service/project/chunking"
	"ai-eino-interview-agent/internal/service/project/parsing"
	"context"
	"encoding/json"
	"time"
)

type DerivationTimings struct{ ParseVerify, Read, Occurrence, AST, Split, RepoMap, Save time.Duration }
type DerivedOutput struct {
	Result  p.DerivedResult
	Receipt p.DerivedReceipt
	Timings DerivationTimings
}
type DerivationService struct {
	repository *repository.MySQL
	config     p.SplitterConfig
}

func NewDerivation(r *repository.MySQL, c p.SplitterConfig) (*DerivationService, error) {
	if r == nil || c.Validate() != nil {
		return nil, p.ErrInvalid
	}
	return &DerivationService{r, c}, nil
}
func (s *DerivationService) BuildDerivedKnowledge(ctx context.Context, scope p.Scope) (DerivedOutput, error) {
	var timing DerivationTimings
	started := time.Now()
	version, files, e := s.repository.ReadFrozenSnapshot(ctx, scope)
	timing.Read = time.Since(started)
	if e != nil {
		return DerivedOutput{}, e
	}
	if version.ParserProfile == nil {
		return DerivedOutput{}, repository.ErrIntegrity
	}
	parser, _ := parsing.New(s.repository)
	started = time.Now()
	parsed, e := parser.ParseVersion(ctx, scope)
	timing.ParseVerify = time.Since(started)
	if e != nil {
		return DerivedOutput{}, e
	}
	if !parsed.Receipt.Reused {
		return DerivedOutput{}, repository.ErrIntegrity
	}
	symbols := make([]p.Symbol, 0, len(parsed.Result.Symbols))
	for _, ps := range parsed.Result.Symbols {
		v := ps.Symbol
		v.SymbolID = parsed.Receipt.SymbolIDs[ps.Key]
		if ps.ParentKey != "" {
			id := parsed.Receipt.SymbolIDs[ps.ParentKey]
			v.ParentSymbolID = &id
		}
		symbols = append(symbols, v)
	}
	started = time.Now()
	occurrences, e := p.MapOccurrences(scope, parsed.Result, parsed.Receipt)
	timing.Occurrence = time.Since(started)
	if e != nil {
		return DerivedOutput{}, e
	}
	chunks, splitTiming, e := chunking.Split(ctx, scope, files, symbols, s.config)
	timing.AST = splitTiming.AST
	timing.Split = splitTiming.Split
	if e != nil {
		return DerivedOutput{}, e
	}
	stats, e := p.MeasureDerived(scope, files, symbols, occurrences, chunks, s.config)
	if e != nil {
		return DerivedOutput{}, e
	}
	started = time.Now()
	repoMap, e := p.BuildRepoMap(scope, *version.ManifestHash, parsed.Result.Profile, s.config.Profile(), files, symbols, occurrences, chunks, stats)
	timing.RepoMap = time.Since(started)
	if e != nil {
		return DerivedOutput{}, e
	}
	encoded, _ := json.Marshal(parsed.Result)
	result := p.DerivedResult{ManifestHash: *version.ManifestHash, ParseHash: p.HashBytes(encoded), ParserProfile: parsed.Result.Profile, Config: s.config, SplitterProfile: s.config.Profile(), Occurrences: occurrences, Chunks: chunks, Stats: stats, RepoMap: repoMap}
	started = time.Now()
	receipt, e := s.repository.SaveDerivedResult(ctx, scope, parsed.Result, parsed.Receipt, result)
	timing.Save = time.Since(started)
	if e != nil {
		return DerivedOutput{}, e
	}
	return DerivedOutput{result, receipt, timing}, nil
}
