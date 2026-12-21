// Package indexing implements private source indexing. Fixture adapters below
// never contact an external service and have no semantic retrieval capability.
package indexing

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"context"
	"math"
	"sync"
)

type EmbeddingStats struct{ Calls, Inputs, Bytes int }
type FixtureEmbedding struct {
	mu    sync.Mutex
	spec  p.EmbeddingSpec
	fault string
	stats EmbeddingStats
}

func NewFixtureEmbedding(dimension int) *FixtureEmbedding {
	return &FixtureEmbedding{spec: p.EmbeddingSpec{Adapter: "deterministic-fixture-v1", Model: "fixture-sha256", Revision: "1", InputPolicy: "raw-input-v1", Dimension: dimension, MaxInputBytes: 4096, MaxBatchItems: 32, MaxBatchBytes: 32 * 4096, Fixture: true}}
}
func (f *FixtureEmbedding) Spec() p.EmbeddingSpec { return f.spec }
func (f *FixtureEmbedding) SetFault(mode string)  { f.mu.Lock(); defer f.mu.Unlock(); f.fault = mode }
func (f *FixtureEmbedding) Stats() EmbeddingStats { f.mu.Lock(); defer f.mu.Unlock(); return f.stats }
func (f *FixtureEmbedding) Embed(ctx context.Context, in []p.EmbeddingInput) ([]p.EmbeddingOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	size := 0
	for _, x := range in {
		if len(x.Text) > f.spec.MaxInputBytes || p.HashBytes([]byte(x.Text)) != x.InputHash {
			return nil, p.ErrIndexIntegrity
		}
		size += len(x.Text)
	}
	if len(in) > f.spec.MaxBatchItems || size > f.spec.MaxBatchBytes {
		return nil, p.ErrInvalid
	}
	f.stats.Calls++
	f.stats.Inputs += len(in)
	f.stats.Bytes += size
	fault := f.fault
	f.fault = ""
	if fault == "temporary" {
		return nil, p.ErrIndexTemporary
	}
	out := make([]p.EmbeddingOutput, 0, len(in))
	for _, x := range in {
		v := fixtureTextVector(f.spec, x.Text)
		out = append(out, p.EmbeddingOutput{ChunkID: x.ChunkID, InputHash: x.InputHash, Vector: v})
	}
	if len(out) > 0 {
		switch fault {
		case "count":
			out = out[:len(out)-1]
		case "dimension":
			out[0].Vector = append(out[0].Vector, 1)
		case "nonfinite":
			out[0].Vector[0] = float32(math.NaN())
		case "mapping":
			out[0].InputHash = p.HashBytes([]byte("wrong"))
		}
	}
	return out, nil
}

type fixtureVector struct {
	build  p.IndexBuild
	record p.VectorRecord
}
type FixtureIndex struct {
	mu                       sync.Mutex
	target                   p.IndexTarget
	records                  map[string]fixtureVector
	writeFault, inspectFault string
	deleteFailure            bool
	// Deterministic test barrier for already-sent requests. Runs outside the mutex
	// so a newer build can complete while an older request is still in flight.
	BeforeUpsert func(context.Context, p.IndexBuild, []p.VectorRecord) error
}

func NewFixtureIndex(target string) *FixtureIndex {
	return &FixtureIndex{target: p.IndexTarget{Name: target, Fixture: true}, records: map[string]fixtureVector{}}
}
func (f *FixtureIndex) Target() p.IndexTarget { return f.target }
func (f *FixtureIndex) SetFault(write, inspect string, deleteFailure bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writeFault = write
	f.inspectFault = inspect
	f.deleteFailure = deleteFailure
}
func cloneRecord(r p.VectorRecord) p.VectorRecord {
	r.Vector = append([]float32(nil), r.Vector...)
	return r
}
func (f *FixtureIndex) Upsert(ctx context.Context, b p.IndexBuild, records []p.VectorRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.Target != f.target {
		return p.ErrInvalid
	}
	if f.BeforeUpsert != nil {
		if err := f.BeforeUpsert(ctx, b, records); err != nil {
			return err
		}
	}
	// A request may already have been accepted remotely when cancellation arrives.
	// Deliberately do not promise SQL leases/context can recall that request.
	f.mu.Lock()
	defer f.mu.Unlock()
	mode := f.writeFault
	f.writeFault = ""
	limit := len(records)
	if mode == "partial" && limit > 0 {
		limit = 1
	}
	for _, r := range records[:limit] {
		f.records[r.VectorID] = fixtureVector{build: b, record: cloneRecord(r)}
	}
	if mode == "partial" || mode == "lost-response" {
		return p.ErrIndexTemporary
	}
	return nil
}
func (f *FixtureIndex) Inspect(ctx context.Context, b p.IndexBuild) ([]p.VectorRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []p.VectorRecord{}
	for _, stored := range f.records {
		if stored.build.Scope == b.Scope && stored.build.BuildID == b.BuildID && stored.build.Target == b.Target {
			out = append(out, cloneRecord(stored.record))
		}
	}
	if len(out) > 0 {
		switch f.inspectFault {
		case "missing":
			out = out[1:]
		case "extra":
			copy := cloneRecord(out[0])
			copy.VectorID = string(p.HashBytes([]byte(copy.VectorID + "extra")))
			out = append(out, copy)
		case "wrong-id":
			out[0].VectorID = string(p.HashBytes([]byte("wrong-id")))
		case "scope":
			out[0].OwnerID = "999"
		case "version":
			out[0].VersionID = "999"
		case "build":
			out[0].BuildID = p.HashBytes([]byte("wrong-build"))
		case "hash":
			out[0].EmbeddingInputHash = p.HashBytes([]byte("wrong-hash"))
		case "profile":
			out[0].EmbeddingProfile = "wrong"
		case "dimension":
			out[0].Vector = append(out[0].Vector, 1)
		case "nonfinite":
			out[0].Vector[0] = float32(math.Inf(1))
		case "invisible":
			out[0].Visible = false
		}
	}
	return out, nil
}
func (f *FixtureIndex) DeleteProject(ctx context.Context, owner, project uint64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleteFailure {
		return p.ErrIndexTemporary
	}
	for id, v := range f.records {
		if v.build.Scope.OwnerID == owner && v.build.Scope.ProjectID == project {
			delete(f.records, id)
		}
	}
	return nil
}
