// Package coderag provides internal private retrieval infrastructure only.
// There is no handler, query embedding, semantic pipeline or session binding.
package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
	repo "ai-eino-interview-agent/internal/repository/project"
	"context"
	"errors"
	"reflect"
)

// Repository reuses existing read boundaries; it introduces no database operation.
type Repository interface {
	GetReadyVersion(context.Context, p.Scope) (p.ProjectVersion, error)
	ResolveFixtureIndex(context.Context, p.Scope) (p.IndexBuild, error)
	ResolveProductionIndex(context.Context, p.Scope) (p.IndexBuild, error)
	GetChunk(context.Context, p.Scope, string) (p.Chunk, error)
	ReadReadyChunkSource(context.Context, p.Scope, string) (p.SourceLocation, []byte, error)
}

var _ Repository = (*repo.MySQL)(nil)

// Registration is trusted application configuration, never model/client input.
// A dedicated SDK client must already be bound to Database (no UsingDatabase).
type Registration = privateindex.Registration

type Boundary struct {
	repository   Repository
	owner        uint64
	registration Registration
	production   *privateindex.LocalProduction
	resolveLocal func(context.Context, p.Scope) (p.IndexBuild, error)
}

// NewFixtureBoundary must be called by authenticated internal composition code.
// authenticatedOwner comes from verified identity, never a request body or LLM.
// A nonzero uint64/Scope.Valid is structural validation, not authentication.
func NewFixtureBoundary(r Repository, authenticatedOwner uint64, registration Registration) (*Boundary, error) {
	if r == nil || authenticatedOwner == 0 {
		return nil, d.ErrAuthorization
	}
	if !registration.Valid() {
		return nil, d.ErrRequest
	}
	if !registration.Target.Fixture {
		return nil, p.ErrProductionIndexDisabled
	}
	if err := p.CheckEmbeddingUse(registration.Embedding, false); err != nil {
		return nil, err
	}
	return &Boundary{repository: r, owner: authenticatedOwner, registration: registration}, nil
}

func NewLocalProductionBoundary(r *repo.MySQL, authenticatedOwner uint64, index *privateindex.LocalProduction) (*Boundary, error) {
	if r == nil || authenticatedOwner == 0 {
		return nil, d.ErrAuthorization
	}
	registration := index.Registration()
	if err := index.CheckUse(registration.Target, registration.Embedding, true); err != nil {
		return nil, err
	}
	return &Boundary{repository: r, owner: authenticatedOwner, registration: registration, production: index,
		resolveLocal: func(ctx context.Context, scope p.Scope) (p.IndexBuild, error) {
			return r.ResolveLocalProductionIndex(ctx, scope, index)
		}}, nil
}

// Snapshot is immutable and cannot be manufactured with exported fields.
// It binds the fixed version, repository, publication and internal registration.
type Snapshot struct {
	boundary *Boundary
	build    p.IndexBuild
}

func (s Snapshot) Build() p.IndexBuild { return s.build }
func (s Snapshot) Recheck(ctx context.Context) error {
	return s.recheck(ctx)
}
func (b *Boundary) PrepareFixture(ctx context.Context, project, version uint64) (Snapshot, error) {
	if b == nil || b.repository == nil || b.production != nil {
		return Snapshot{}, p.ErrProductionIndexDisabled
	}
	return b.prepare(ctx, project, version, b.repository.ResolveFixtureIndex)
}

func (b *Boundary) prepare(ctx context.Context, project, version uint64, resolve func(context.Context, p.Scope) (p.IndexBuild, error)) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	scope := p.Scope{OwnerID: b.owner, ProjectID: project, VersionID: version}
	build, err := resolve(ctx, scope)
	if err != nil {
		return Snapshot{}, readError(err)
	}
	v, err := b.repository.GetReadyVersion(ctx, scope)
	if err != nil {
		return Snapshot{}, readError(err)
	}
	if build.Scope != scope || !build.BuildID.Valid() || !build.ManifestHash.Valid() || v.ProjectID != project || v.VersionID != version || v.Status != p.Ready || v.DeletedAt != nil || v.ManifestHash == nil || *v.ManifestHash != build.ManifestHash || v.EmbeddingProfile == nil || *v.EmbeddingProfile != build.Embedding.Profile() || build.Target != b.registration.Target || build.Embedding != b.registration.Embedding {
		return Snapshot{}, d.ErrIntegrity
	}
	if b.production == nil {
		err = p.CheckEmbeddingUse(build.Embedding, v.ExternalModelConsent)
	} else {
		err = b.production.CheckUse(build.Target, build.Embedding, v.ExternalModelConsent)
	}
	if err != nil {
		return Snapshot{}, err
	}
	if err = ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	return Snapshot{b, build}, nil
}
func (b *Boundary) PrepareProduction(ctx context.Context, project, version uint64) (Snapshot, error) {
	if b == nil || b.repository == nil {
		return Snapshot{}, p.ErrProductionIndexDisabled
	}
	if b.resolveLocal != nil {
		return b.prepare(ctx, project, version, b.resolveLocal)
	}
	_, err := b.repository.ResolveProductionIndex(ctx, p.Scope{OwnerID: b.owner, ProjectID: project, VersionID: version})
	if err != nil {
		return Snapshot{}, readError(err)
	}
	return Snapshot{}, p.ErrProductionIndexDisabled
}
func (s Snapshot) recheck(ctx context.Context) error {
	if s.boundary == nil {
		return d.ErrAuthorization
	}
	prepare := s.boundary.PrepareFixture
	if s.boundary.production != nil {
		prepare = s.boundary.PrepareProduction
	}
	current, err := prepare(ctx, s.build.Scope.ProjectID, s.build.Scope.VersionID)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current.build, s.build) {
		return d.ErrIntegrity
	}
	return nil
}
func readError(err error) error {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, repo.ErrNotFound), errors.Is(err, repo.ErrNotReady):
		return d.ErrAuthorization
	case errors.Is(err, repo.ErrIntegrity), errors.Is(err, p.ErrIndexIntegrity), errors.Is(err, p.ErrInvalid):
		return d.ErrIntegrity
	case errors.Is(err, p.ErrProductionIndexDisabled), errors.Is(err, p.ErrEmbeddingConsent):
		return err
	default:
		return d.ErrExecution
	}
}
