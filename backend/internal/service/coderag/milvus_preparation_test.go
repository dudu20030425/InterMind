package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"context"
	"errors"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
	"reflect"
	"strings"
	"testing"
)

type indexSDKMock struct {
	registration                 Registration
	writes                       [][]entity.Column
	collection, expr, deleteExpr string
	query                        client.ResultSet
	failAt                       int
	badAck                       bool
	queryFields                  []string
	options                      int
	queryOption                  client.SearchQueryOption
}

func (m *indexSDKMock) DescribeCollection(context.Context, string) (*entity.Collection, error) {
	s, _ := PrivateSchema(m.registration)
	return &entity.Collection{Name: m.registration.Collection, Schema: s}, nil
}
func (m *indexSDKMock) Upsert(_ context.Context, c, part string, columns ...entity.Column) (entity.Column, error) {
	m.collection = c
	m.writes = append(m.writes, columns)
	if part != "" {
		return nil, errors.New("partition")
	}
	if len(m.writes) == m.failAt {
		return nil, errors.New("PRIVATE credentials")
	}
	if m.badAck {
		return entity.NewColumnVarChar("id", []string{"wrong"}), nil
	}
	return columns[0], nil
}
func (m *indexSDKMock) Query(_ context.Context, c string, _ []string, expr string, fields []string, opts ...client.SearchQueryOptionFunc) (client.ResultSet, error) {
	m.collection = c
	m.expr = expr
	m.queryFields = fields
	m.options = len(opts)
	for _, option := range opts {
		option(&m.queryOption)
	}
	return m.query, nil
}
func (m *indexSDKMock) Delete(_ context.Context, c, part, expr string) error {
	m.collection = c
	m.deleteExpr = expr
	return nil
}
func TestPrivateMilvusPreparationActualSDKMapping(t *testing.T) {
	_, b, snap, _, _, _ := setup(t)
	r := b.registration
	sdk := &indexSDKMock{registration: r}
	m, e := NewMilvusPreparation(r, r.Database, sdk, 2)
	if e != nil {
		t.Fatal(e)
	}
	records := []p.VectorRecord{}
	for _, s := range []string{"a", "b", "c"} {
		records = append(records, mathRecord(snap.build, s, []float32{1, 2, 3, 4}))
	}
	progress, e := m.UpsertBuild(context.Background(), snap.build, records)
	if e != nil || progress.BatchesAttempted != 2 || progress.BatchesAcknowledged != 2 || progress.RecordsAcknowledged != 3 || len(sdk.writes) != 2 {
		t.Fatal(progress, e)
	}
	want := append(append([]string(nil), outputFields...), "vector")
	for batch, columns := range sdk.writes {
		if len(columns) != 10 {
			t.Fatal(columns)
		}
		for i, c := range columns {
			if c.Name() != want[i] {
				t.Fatal(c.Name(), want[i])
			}
		}
		ids := columns[0].(*entity.ColumnVarChar).Data()
		if ids[0] != records[batch*2].VectorID || columns[9].(*entity.ColumnFloatVector).Dim() != 4 {
			t.Fatal(ids)
		}
	}
	sdk.query = privateColumns(records, 4, true)
	got, e := m.ReadBuild(context.Background(), snap.build)
	if e != nil || !reflect.DeepEqual(got, records) || sdk.expr != filter(snap.build) || !reflect.DeepEqual(sdk.queryFields, want) || sdk.options != 2 || sdk.queryOption.Limit != 8193 || sdk.queryOption.ConsistencyLevel != entity.ClStrong {
		t.Fatal(got, e, sdk.expr)
	}
	if e = m.DeleteProject(context.Background(), snap.build.Scope.OwnerID, 2); e != nil || sdk.deleteExpr != `owner_id == "18446744073709551615" && project_id == "2"` {
		t.Fatal(e, sdk.deleteExpr)
	}
	if _, ok := any(m).(p.IndexAdapter); ok {
		t.Fatal("preparation must not be publishable through FixtureIndex")
	}
	t.Log("mock private SDK: 2 batches, 3 records; four-condition ReadBuild and two-condition all-build DeleteProject captured")
}
func TestPrivateMilvusPreparationFailures(t *testing.T) {
	for _, mode := range []string{"partial_write", "bad_ack", "foreign_payload", "bad_vector", "profile", "dimension", "query_foreign", "empty", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			_, b, snap, _, _, _ := setup(t)
			sdk := &indexSDKMock{registration: b.registration}
			m, _ := NewMilvusPreparation(b.registration, b.registration.Database, sdk, 1)
			records := []p.VectorRecord{mathRecord(snap.build, "a", []float32{1, 2, 3, 4}), mathRecord(snap.build, "b", []float32{1, 2, 3, 4})}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch mode {
			case "partial_write":
				sdk.failAt = 2
			case "bad_ack":
				sdk.badAck = true
			case "foreign_payload":
				records[0].OwnerID = "1"
			case "bad_vector":
				records[0].Vector = []float32{0, 0, 0, 0}
			case "profile":
				records[0].EmbeddingProfile = "wrong"
			case "dimension":
				records[0].Vector = []float32{1}
			case "cancel":
				cancel()
			}
			if mode == "query_foreign" || mode == "empty" {
				if mode == "query_foreign" {
					records[0].VersionID = "5"
					sdk.query = privateColumns(records, 4, true)
				}
				out, e := m.ReadBuild(ctx, snap.build)
				if mode == "empty" {
					if e != nil || len(out) != 0 {
						t.Fatal(out, e)
					}
				} else if !errors.Is(e, d.ErrIntegrity) {
					t.Fatal(e)
				}
				return
			}
			progress, e := m.UpsertBuild(ctx, snap.build, records)
			if e == nil || strings.Contains(e.Error(), "PRIVATE") {
				t.Fatal(progress, e)
			}
			if mode == "partial_write" && (progress.BatchesAcknowledged != 1 || progress.BatchesAttempted != 2 || !errors.Is(e, p.ErrIndexTemporary)) {
				t.Fatal(progress, e)
			}
		})
	}
}

func TestPreparedRealSpecManifestWithoutPublication(t *testing.T) {
	_, boundary, snap, _, _, _ := setup(t)
	registration := boundary.registration
	registration.Target.Fixture = false
	registration.Embedding.Fixture = false
	registration.Embedding.External = true
	build := snap.build
	build.Target = registration.Target
	build.Embedding = registration.Embedding
	sdk := &indexSDKMock{registration: registration}
	preparation, e := NewMilvusPreparation(registration, registration.Database, sdk, 2)
	if e != nil {
		t.Fatal(e)
	}
	record := mathRecord(build, "synthetic-public-input", []float32{1, 2, 3, 4})
	if _, e = preparation.UpsertBuild(context.Background(), build, []p.VectorRecord{record}); e != nil {
		t.Fatal(e)
	}
	sdk.query = privateColumns([]p.VectorRecord{record}, 4, true)
	records, e := preparation.ReadBuild(context.Background(), build)
	if e != nil {
		t.Fatal(e)
	}
	inputHash := record.EmbeddingInputHash
	manifest, entries, e := p.NewIndexManifest(build, []p.Chunk{{ChunkID: record.ChunkID, VersionID: build.Scope.VersionID, ContentHash: inputHash, EmbeddingInputHash: &inputHash, Indexable: true}})
	if e != nil {
		t.Fatal(e)
	}
	if e = p.VerifyIndexRecords(manifest, entries, records); e != nil {
		t.Fatal(e)
	}
	if _, ok := any(preparation).(p.IndexAdapter); ok {
		t.Fatal("real preparation cannot enter fixture publisher")
	}
	if e = p.CheckEmbeddingUse(build.Embedding, true); !errors.Is(e, p.ErrProductionIndexDisabled) {
		t.Fatal(e)
	}
}
