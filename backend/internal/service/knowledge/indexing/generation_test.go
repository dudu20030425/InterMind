package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/chunking"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestImportIdentityGoldenAndChanges(t *testing.T) {
	b := artificialBundle(t)
	m := manifestFor(t, "generation-1", "generation_one", b)
	id := taskID(t, m)
	if id != "5ae72c4e4d0f46f2cde35548811497e5c26e531a87d0f1c4390043c7e25a3e36" {
		t.Fatal("fixed independent Python golden mismatch", id)
	}
	for _, tt := range []struct {
		name string
		edit func(*GenerationManifest)
	}{
		{"generation", func(m *GenerationManifest) { m.GenerationID = "generation-2" }},
		{"database", func(m *GenerationManifest) { m.Database = "other_db" }},
		{"collection", func(m *GenerationManifest) { m.Collection = "other_collection" }},
		{"model", func(m *GenerationManifest) { m.Profile.Model = "other" }},
		{"revision", func(m *GenerationManifest) { m.Profile.ModelRevision = "weights-2" }},
		{"dimension", func(m *GenerationManifest) { m.Profile.Dimension = 4 }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			n := copyManifest(m)
			tt.edit(&n)
			if taskID(t, n) == id {
				t.Fatal("identity did not change")
			}
		})
	}
	other := rebuild(t, b, b.Document.Revision, chunking.Options{TargetBytes: 2, MaxBytes: 128})
	n := manifestFor(t, "generation-1", "generation_one", other)
	if taskID(t, n) == id {
		t.Fatal("splitter not bound")
	}
	in := buildInput(b)
	in.Source.Scope = domain.KnowledgeScope{Type: domain.PrivateProject, KnowledgeBaseID: "private", OwnerID: 9, ProjectID: "p"}
	in.Source.Authority = domain.AuthorityProjectInternal
	p, err := document.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if taskID(t, manifestFor(t, "generation-1", "generation_one", p)) == id {
		t.Fatal("full scope not bound via DocumentID")
	}
	t.Log("IMPORT_ID_GOLDEN=" + id)
}

func TestGenerationRegistrationAndRevisionConflicts(t *testing.T) {
	for _, name := range []string{"same_revision_content", "same_version_metadata", "same_import_source", "physical_target", "cross_scope_target", "duplicate_document", "duplicate_chunk", "missing_inventory", "manifest_overwrite"} {
		t.Run(name, func(t *testing.T) {
			h := newManagedHarness(t)
			m := copyManifest(h.manifest)
			m.GenerationID = "generation-2"
			m.Collection = "generation_two"
			switch name {
			case "same_revision_content":
				in := buildInput(h.bundle)
				in.Text += "changed\n"
				b, err := document.Build(in)
				if err != nil {
					t.Fatal(err)
				}
				m = manifestFor(t, m.GenerationID, m.Collection, b)
			case "same_version_metadata":
				m.Documents[0].Document.TechnicalApplicability.Versions = []string{"Go 99"}
			case "same_import_source":
				m.GenerationID = h.manifest.GenerationID
				m.Collection = h.manifest.Collection
				m.Documents[0].Source.Title = "changed"
			case "physical_target":
				m.Collection = h.manifest.Collection
			case "cross_scope_target":
				in := buildInput(h.bundle)
				in.Source.Scope = domain.KnowledgeScope{Type: domain.PrivateProject, KnowledgeBaseID: "private", OwnerID: 7, ProjectID: "p"}
				in.Source.Authority = domain.AuthorityProjectInternal
				b, err := document.Build(in)
				if err != nil {
					t.Fatal(err)
				}
				m = manifestFor(t, m.GenerationID, h.manifest.Collection, b)
			case "duplicate_document":
				m.Documents = append(m.Documents, m.Documents[0])
				m.RequiredDocuments = append(m.RequiredDocuments, m.RequiredDocuments[0])
			case "duplicate_chunk":
				m.Documents[0].ChunkIDs = append(m.Documents[0].ChunkIDs, m.Documents[0].ChunkIDs[0])
			case "missing_inventory":
				m.RequiredDocuments = append(m.RequiredDocuments, domain.DocumentID(strings.Repeat("0", 64)))
			case "manifest_overwrite":
				m.GenerationID = h.manifest.GenerationID
			}
			_, err := h.repo.Register(context.Background(), m)
			if err == nil {
				t.Fatal("conflicting registration accepted")
			}
			if !errors.Is(err, ErrConflict) && !errors.Is(err, ErrConfig) {
				t.Fatal(err)
			}
			if h.sdk.upserts.Load() != 0 || h.embedCalls.Load() != 0 {
				t.Fatal("registration triggered IO")
			}
			g, err := h.repo.Generation(context.Background(), h.manifest.GenerationID)
			if err != nil || !reflect.DeepEqual(g.Manifest, h.manifest) {
				t.Fatal("failed registration modified original")
			}
		})
	}
	h := newManagedHarness(t)
	g1, _ := h.repo.Generation(context.Background(), h.manifest.GenerationID)
	g2, err := h.repo.Register(context.Background(), h.manifest)
	if err != nil || !reflect.DeepEqual(g1, g2) {
		t.Fatal("exact manifest registration not idempotent")
	}
}

func TestManagedIdempotenceCASAndOwnership(t *testing.T) {
	h := newManagedHarness(t)
	before := cloneBundle(h.bundle)
	o := h.importOK(t)
	ec, wc := h.embedCalls.Load(), h.sdk.upserts.Load()
	for i := 0; i < 2; i++ {
		again, err := h.service(t).Import(context.Background(), h.manifest.GenerationID, h.bundle)
		if err != nil || again.State.Version != o.State.Version {
			t.Fatal("completed task retry", err)
		}
	}
	if h.embedCalls.Load() != ec || h.sdk.upserts.Load() != wc || !reflect.DeepEqual(before, h.bundle) {
		t.Fatal("duplicate request performed work or mutated input")
	}
	o.State.Plan.Records[0].Vector[0] = 99
	o.State.Plan.Records[0].Metadata[0] = '!'
	o.State.Batches[0].Status = WriteUnknown
	loaded, err := h.repo.Task(context.Background(), o.State.ImportID)
	if err != nil || loaded.Plan.Records[0].Vector[0] == 99 || loaded.Batches[0].Status != StorageVerified {
		t.Fatal("repository ownership")
	}
	_, err = h.repo.Change(context.Background(), TaskChange{Kind: Acquire, ImportID: loaded.ImportID, ExpectedVersion: 1, AttemptID: strings.Repeat("a", 64)})
	expectError(t, err, ErrCAS)
	h.publishOK(t, h.manifest.GenerationID, ActiveGeneration{})
	g, _ := h.repo.Generation(context.Background(), h.manifest.GenerationID)
	if g.Status != Published {
		t.Fatal("publication state")
	}
	_, err = h.repo.Change(context.Background(), r1Command(loaded, AcquireRecovery, strings.Repeat("b", 64)))
	expectError(t, err, ErrPublished)
	_, err = h.svc.Import(context.Background(), h.manifest.GenerationID, h.bundle)
	if err != nil {
		t.Fatal("published exact task read should remain idempotent", err)
	}
	if h.sdk.upserts.Load() != wc {
		t.Fatal("published collection rewritten")
	}
}
