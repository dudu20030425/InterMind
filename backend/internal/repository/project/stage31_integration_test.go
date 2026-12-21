package project_test

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
	index "ai-eino-interview-agent/internal/service/project/indexing"
	"context"
	"errors"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
	"strconv"
	"testing"
	"time"
)

type stage31SDK struct {
	registration rag.Registration
	record       p.VectorRecord
	expr         string
}

func (s *stage31SDK) DescribeCollection(context.Context, string) (*entity.Collection, error) {
	schema, _ := rag.PrivateSchema(s.registration)
	return &entity.Collection{Name: s.registration.Collection, Schema: schema}, nil
}
func (s *stage31SDK) DescribeIndex(context.Context, string, string, ...client.IndexOption) ([]entity.Index, error) {
	i, _ := entity.NewIndexHNSW(entity.COSINE, 8, 64)
	return []entity.Index{i}, nil
}
func (s *stage31SDK) Search(_ context.Context, c string, _ []string, expr string, fields []string, _ []entity.Vector, _ string, _ entity.MetricType, k int, _ entity.SearchParam, _ ...client.SearchQueryOptionFunc) ([]client.SearchResult, error) {
	s.expr = expr
	r := s.record
	values := []string{r.VectorID, r.ChunkID, r.OwnerID, r.ProjectID, r.VersionID, string(r.BuildID), string(r.ManifestHash), string(r.EmbeddingInputHash), r.EmbeddingProfile}
	columns := client.ResultSet{}
	for i, f := range fields {
		columns = append(columns, entity.NewColumnVarChar(f, []string{values[i]}))
	}
	return []client.SearchResult{{ResultCount: 1, IDs: entity.NewColumnVarChar("id", []string{r.VectorID}), Fields: columns, Scores: []float32{1}}}, nil
}
func stage31Ready(t *testing.T) (*repo.MySQL, p.Scope, *index.FixtureEmbedding, *index.FixtureIndex, p.SubmitRequest, []byte) {
	t.Helper()
	r, s, _, _, request, archive := indexFixture(t)
	embedding := index.NewFixtureEmbedding(4)
	i := index.NewFixtureIndex("stage31")
	w := newIndexWorker(t, r, embedding, i)
	if _, e := w.RunOnce(jobContext); e != nil {
		t.Fatal(e)
	}
	return r, s, embedding, i, request, archive
}
func stage31Boundary(t *testing.T, r *repo.MySQL, s p.Scope, e *index.FixtureEmbedding, i *index.FixtureIndex) *rag.Boundary {
	t.Helper()
	b, err := rag.NewFixtureBoundary(r, s.OwnerID, rag.Registration{Target: i.Target(), Embedding: e.Spec(), Database: "private_test", Collection: "private_code_stage31"})
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func TestStage31FixedPublicationAndReadback(t *testing.T) {
	r, s, e, i, request, archive := stage31Ready(t)
	b := stage31Boundary(t, r, s, e, i)
	snap, err := b.PrepareFixture(jobContext, s.ProjectID, s.VersionID)
	if err != nil {
		t.Fatal(err)
	}
	records, err := i.Inspect(jobContext, snap.Build())
	if err != nil || len(records) == 0 {
		t.Fatal(err)
	}
	registration := rag.Registration{Target: i.Target(), Embedding: e.Spec(), Database: "private_test", Collection: "private_code_stage31"}
	sdk := &stage31SDK{registration: registration, record: records[0]}
	a, err := rag.NewFixtureAdapter(b, rag.BoundClient{Database: registration.Database, Client: sdk}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	key := "stage31-v2"
	request.ProjectID = s.ProjectID
	request.Name = ""
	request.RequestKey = &key
	s2 := submitNext(t, r, request, archive)
	runParseWorker(t, r)
	if _, err = newIndexWorker(t, r, e, i).RunOnce(jobContext); err != nil {
		t.Fatal(err)
	}
	project, err := r.GetProject(jobContext, s.OwnerID, s.ProjectID)
	if err != nil || project.ActiveVersionID == nil || *project.ActiveVersionID != s2.VersionID {
		t.Fatal(project, err)
	}
	out, err := a.SearchVector(jobContext, snap, records[0].Vector, 12)
	if err != nil || out.Status != d.Found || out.Hits[0].ChunkID != records[0].ChunkID || snap.Build().Scope.VersionID != s.VersionID {
		t.Fatal(out, err)
	}
	_, source, err := r.ReadReadyChunkSource(jobContext, s, records[0].ChunkID)
	if err != nil || string(source) != string(out.Hits[0].Source) {
		t.Fatal("authority mismatch", err)
	}
	for _, bad := range []p.Scope{{OwnerID: s.OwnerID + 1, ProjectID: s.ProjectID, VersionID: s.VersionID}, {OwnerID: s.OwnerID, ProjectID: s.ProjectID + 1, VersionID: s.VersionID}, {OwnerID: s.OwnerID, ProjectID: s.ProjectID, VersionID: s.VersionID + 99}} {
		boundary := stage31Boundary(t, r, bad, e, i)
		if _, err = boundary.PrepareFixture(jobContext, bad.ProjectID, bad.VersionID); !errors.Is(err, d.ErrAuthorization) {
			t.Fatal(bad, err)
		}
	}
	if _, err = b.PrepareProduction(jobContext, s.ProjectID, s.VersionID); !errors.Is(err, p.ErrProductionIndexDisabled) {
		t.Fatal(err)
	}
	t.Log("Active switched to", s2.VersionID, "fixed version", strconv.FormatUint(s.VersionID, 10), "SDK expr", sdk.expr)
	if err = r.DeleteProject(jobContext, s.OwnerID, s.ProjectID); err != nil {
		t.Fatal(err)
	}
	if _, err = a.SearchVector(jobContext, snap, records[0].Vector, 12); !errors.Is(err, d.ErrAuthorization) {
		t.Fatal("deleted project accepted", err)
	}
}
func TestStage31RejectCorruptPublication(t *testing.T) {
	for _, mode := range []string{"unpublished", "wrong_build", "manifest_build", "manifest_hash", "profile", "target", "not_ready", "deleted", "job"} {
		t.Run(mode, func(t *testing.T) {
			r, s, e, i, _, _ := stage31Ready(t)
			b := stage31Boundary(t, r, s, e, i)
			repo.Stage31CorruptForTest(t, r, s, mode)
			_, err := b.PrepareFixture(jobContext, s.ProjectID, s.VersionID)
			if err == nil || (!errors.Is(err, d.ErrIntegrity) && !errors.Is(err, d.ErrAuthorization)) {
				t.Fatal("bad publication accepted", err)
			}
		})
	}
}
