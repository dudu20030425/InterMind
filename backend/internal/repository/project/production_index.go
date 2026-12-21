package project

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"time"

	p "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
)

// VerifiedLocalIndex is a short-lived, in-process receipt. Only a live
// Milvus client reading back the entire owned build can mint one.
type VerifiedLocalIndex struct {
	index      *privateindex.LocalProduction
	repository *MySQL
	execution  p.IndexExecution
	manifest   p.IndexManifest
	chunkHash  p.Hash
	at         time.Time
}

func verifyLocalReadback(ctx context.Context, i *privateindex.LocalProduction, m p.IndexManifest, entries []p.IndexEntry) error {
	rows, err := i.Inspect(ctx, m.Build)
	if err != nil {
		switch {
		case errors.Is(err, p.ErrIndexIntegrity), errors.Is(err, p.ErrProductionIndexDisabled), errors.Is(err, p.ErrEmbeddingConsent), ctx.Err() != nil:
			return err
		default:
			return errors.Join(p.ErrIndexTemporary, err)
		}
	}
	return p.VerifyIndexRecords(m, entries, rows)
}

func (r *MySQL) VerifyLocalProductionIndex(ctx context.Context, e p.IndexExecution, i *privateindex.LocalProduction) (VerifiedLocalIndex, error) {
	if !i.Target().Valid() {
		return VerifiedLocalIndex{}, p.ErrProductionIndexDisabled
	}
	s, err := r.ReadIndexSnapshot(ctx, e)
	if err != nil {
		return VerifiedLocalIndex{}, err
	}
	if err = i.CheckUse(s.Build.Target, s.Build.Embedding, s.consent); err != nil {
		return VerifiedLocalIndex{}, err
	}
	m, entries, err := p.NewIndexManifest(s.Build, s.Chunks)
	if err != nil {
		return VerifiedLocalIndex{}, err
	}
	if err = verifyLocalReadback(ctx, i, m, entries); err != nil {
		return VerifiedLocalIndex{}, err
	}
	return VerifiedLocalIndex{index: i, repository: r, execution: e, manifest: m, chunkHash: resultHash(s.Chunks), at: time.Now()}, nil
}

func (r *MySQL) PublishLocalProductionIndex(ctx context.Context, e p.IndexExecution, receipt VerifiedLocalIndex) error {
	if receipt.index == nil || receipt.repository != r || receipt.execution != e || receipt.at.IsZero() || time.Since(receipt.at) > 15*time.Second {
		return p.ErrProductionIndexDisabled
	}
	return r.publishVerifiedIndex(ctx, e, receipt.manifest, receipt.chunkHash, receipt.index)
}

// verifyProductionIndexSource runs only after ownership/version verification.
// Milvus has no source authority: reconstruct and hash the actual MySQL bytes.
func (r *MySQL) verifyProductionIndexSource(ctx context.Context, v projectVersionRow, b p.IndexBuild, chunks []p.Chunk, state p.IndexState) error {
	want, err := sourceBuild(b.Scope, v, b.Embedding, b.Target)
	if err != nil {
		return err
	}
	want.BuildID = b.BuildID
	if want != b {
		return ErrIntegrity
	}
	var all map[string]json.RawMessage
	var derived savedDerivation
	if json.Unmarshal(v.Counts, &all) != nil || json.Unmarshal(all["Derivation"], &derived) != nil || derived.Stats.Chunks != len(chunks) {
		return ErrIntegrity
	}
	var fileRows []projectFileRow
	if err := r.db.WithContext(ctx).Where("version_id = ?", v.VersionID).Order("file_id ASC").Find(&fileRows).Error; err != nil {
		return err
	}
	files := make([]p.ProjectFile, 0, len(fileRows))
	byID := make(map[uint64]p.ProjectFile, len(fileRows))
	for _, row := range fileRows {
		f := row.domain()
		files = append(files, f)
		byID[f.FileID] = f
	}
	if err := verifyFrozen(v.domain(), files); err != nil {
		return err
	}
	for _, c := range chunks {
		f := byID[c.FileID]
		_, raw, err := p.LocateChunk(f, c)
		if err != nil || c.VersionID != b.Scope.VersionID || c.SplitterVersion != b.SplitterProfile ||
			c.ChunkID != p.ChunkIdentity(b.Scope, f.Path, c.ByteSpan, c.ContentHash, c.SplitterVersion) || c.Indexable != p.Meaningful(raw) {
			return ErrIntegrity
		}
		if c.Indexable {
			if c.IndexState != state || c.EmbeddingInputHash == nil || *c.EmbeddingInputHash != p.HashBytes(raw) {
				return ErrIntegrity
			}
		} else if c.IndexState != p.IndexSkipped {
			return ErrIntegrity
		}
	}
	return nil
}

// ResolveLocalProductionIndex is an explicit capability-backed read; the old
// capability-less ResolveProductionIndex remains closed. The repository owns
// the persisted marker and reads vector visibility outside the transaction.
func (r *MySQL) ResolveLocalProductionIndex(ctx context.Context, s p.Scope, i *privateindex.LocalProduction) (p.IndexBuild, error) {
	if r.inTx || !i.Target().Valid() {
		return p.IndexBuild{}, p.ErrProductionIndexDisabled
	}
	var manifest p.IndexManifest
	var entries []p.IndexEntry
	err := r.Transaction(ctx, func(tx *MySQL) error {
		b, err := tx.resolvePublishedIndex(ctx, s)
		if err != nil {
			return err
		}
		v, err := tx.GetReadyVersion(ctx, s)
		if err != nil {
			return err
		}
		if err = i.CheckUse(b.Target, b.Embedding, v.ExternalModelConsent); err != nil {
			return err
		}
		row := encodeProjectVersion(v)
		_, marker, err := readIndexing(row)
		if err != nil || marker.Manifest == nil {
			return ErrIntegrity
		}
		var rows []chunkRow
		if err := tx.db.WithContext(ctx).Where("version_id = ?", s.VersionID).Order("chunk_id ASC").Find(&rows).Error; err != nil {
			return err
		}
		chunks := make([]p.Chunk, 0, len(rows))
		for _, c := range rows {
			chunks = append(chunks, c.domain())
		}
		if err := tx.verifyProductionIndexSource(ctx, row, b, chunks, p.Indexed); err != nil {
			return err
		}
		manifest, entries, err = p.NewIndexManifest(b, chunks)
		if err != nil || !reflect.DeepEqual(manifest, *marker.Manifest) {
			return ErrIntegrity
		}
		return nil
	})
	if err != nil {
		return p.IndexBuild{}, err
	}
	if err = verifyLocalReadback(ctx, i, manifest, entries); err != nil {
		return p.IndexBuild{}, err
	}
	current, err := r.resolvePublishedIndex(ctx, s)
	if err != nil {
		return p.IndexBuild{}, err
	}
	if current != manifest.Build {
		return p.IndexBuild{}, ErrIntegrity
	}
	v, err := r.GetReadyVersion(ctx, s)
	if err != nil {
		return p.IndexBuild{}, err
	}
	if err = i.CheckUse(current.Target, current.Embedding, v.ExternalModelConsent); err != nil {
		return p.IndexBuild{}, err
	}
	return current, nil
}

// CleanupLocalProductionProject runs one tombstone-backed cleanup pass. Never
// treat a server acknowledgement or an unavailable backend as a clean index.
// Repeated calls intentionally rescan the durable marker for late writes.
func (r *MySQL) CleanupLocalProductionProject(ctx context.Context, owner, project uint64, index *privateindex.LocalProduction) error {
	if r == nil || r.inTx {
		return ErrInvalid
	}
	reg := index.Registration()
	if err := index.CheckUse(reg.Target, reg.Embedding, true); err != nil {
		return err
	}
	plan, err := r.ReadCleanupPlan(ctx, owner, project)
	if err != nil {
		return err
	}
	for _, target := range plan.Targets {
		if target != reg.Target {
			return p.ErrProductionIndexDisabled
		}
	}
	if len(plan.Targets) != 0 {
		if err := index.RemoveTombstonedProject(ctx, owner, project); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if saveErr := r.CleanupProjectMySQL(ctx, owner, project, false); saveErr != nil {
				return saveErr
			}
			return err
		}
	}
	return r.CleanupProjectMySQL(ctx, owner, project, true)
}
