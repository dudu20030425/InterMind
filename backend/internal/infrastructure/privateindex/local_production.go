package privateindex

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// LocalConnection is trusted process configuration. This constructor accepts
// neither an injected SDK nor a remote endpoint. It never provisions a target.
type LocalConnection struct {
	Address, Username, Password string
	Timeout                     time.Duration
}

// LocalProduction is issued only by OpenLocalProduction after a real SDK
// connection and capability checks; a zero value cannot authorize a claim.
type LocalProduction struct {
	prepared *MilvusPreparation
	sdk      client.Client
	timeout  time.Duration
	closed   atomic.Bool
}

var _ p.IndexAdapter = (*LocalProduction)(nil)

func validLocalConnection(r Registration, c LocalConnection) bool {
	host, port, err := net.SplitHostPort(c.Address)
	n, parseErr := strconv.Atoi(port)
	ip := net.ParseIP(host)
	return err == nil && parseErr == nil && ip != nil && ip.IsLoopback() && n > 0 && n <= 65535 &&
		c.Timeout > 0 && c.Timeout <= 30*time.Second && c.Username != "" && c.Password != "" && !strings.EqualFold(c.Username, "root") &&
		r.Valid() && !strings.EqualFold(r.Database, "default") && !r.Target.Fixture && !r.Embedding.Fixture && r.Embedding.External
}

func OpenLocalProduction(ctx context.Context, r Registration, c LocalConnection, batch int) (*LocalProduction, error) {
	if ctx == nil || !validLocalConnection(r, c) || batch < 1 || batch > 64 {
		return nil, p.ErrProductionIndexDisabled
	}
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	sdk, err := client.NewClient(ctx, client.Config{Address: c.Address, DBName: r.Database, Username: c.Username, Password: c.Password})
	if err != nil {
		return nil, errors.Join(p.ErrProductionIndexDisabled, backendError(ctx, err))
	}
	prep, err := NewMilvusPreparation(r, r.Database, sdk, batch)
	if err != nil {
		_ = sdk.Close()
		return nil, err
	}
	pvt := &LocalProduction{prepared: prep, sdk: sdk, timeout: c.Timeout}
	if err = pvt.checkVisible(ctx); err == nil {
		// Read only: prove that a strong, scoped client Query is accepted.
		var cols client.ResultSet
		cols, err = sdk.Query(ctx, r.Collection, nil, `id == ""`, []string{"id"}, client.WithLimit(1), client.WithSearchQueryConsistencyLevel(entity.ClStrong))
		if err == nil {
			for _, col := range cols {
				if col == nil || col.Name() != "id" || col.Type() != entity.FieldTypeVarChar || col.Len() != 0 {
					err = p.ErrIndexIntegrity
					break
				}
			}
		}
	}
	if err == nil {
		err = requireAnonymousDenied(ctx, r, c.Address)
	}
	if err != nil || ctx.Err() != nil {
		_ = pvt.Close()
		if errors.Is(err, p.ErrIndexIntegrity) {
			return nil, err
		}
		return nil, errors.Join(p.ErrProductionIndexDisabled, backendError(ctx, err))
	}
	return pvt, nil
}

// A working connection with credentials alone is not proof that Milvus
// enforces authentication. Require an explicit denial of the same read
// without credentials; timeouts and unclassified SDK errors are not proof.
func requireAnonymousDenied(ctx context.Context, r Registration, address string) error {
	anonymous, err := client.NewClient(ctx, client.Config{Address: address, DBName: r.Database})
	if err == nil {
		defer anonymous.Close()
		_, err = anonymous.Query(ctx, r.Collection, nil, "id == \"\"", []string{"id"}, client.WithLimit(1), client.WithSearchQueryConsistencyLevel(entity.ClStrong))
	}
	if code := status.Code(err); ctx.Err() == nil && (code == codes.Unauthenticated || code == codes.PermissionDenied) {
		return nil
	}
	return p.ErrProductionIndexDisabled
}

func (i *LocalProduction) checkVisible(ctx context.Context) error {
	r := i.prepared.registration
	want, _ := PrivateSchema(r)
	got, err := i.sdk.DescribeCollection(ctx, r.Collection)
	if err != nil {
		return backendError(ctx, err)
	}
	if !CompatibleSchema(got, want) {
		return p.ErrIndexIntegrity
	}
	indexes, err := i.sdk.DescribeIndex(ctx, r.Collection, "vector")
	if err != nil {
		return backendError(ctx, err)
	}
	if len(indexes) != 1 || indexes[0] == nil || indexes[0].IndexType() != entity.HNSW || indexes[0].Params()["metric_type"] != "COSINE" {
		return p.ErrIndexIntegrity
	}
	state, err := i.sdk.GetLoadState(ctx, r.Collection, nil)
	if err != nil {
		return backendError(ctx, err)
	}
	if state != entity.LoadStateLoaded {
		return p.ErrIndexTemporary
	}
	return ctx.Err()
}

func (i *LocalProduction) CheckUse(target p.IndexTarget, spec p.EmbeddingSpec, consent bool) error {
	if i == nil || i.prepared == nil || i.sdk == nil || i.closed.Load() {
		return p.ErrProductionIndexDisabled
	}
	if !consent {
		return p.ErrEmbeddingConsent
	}
	if target != i.Target() || spec != i.prepared.registration.Embedding {
		return p.ErrIndexIntegrity
	}
	return nil
}

func (i *LocalProduction) Target() p.IndexTarget {
	if i == nil || i.prepared == nil {
		return p.IndexTarget{}
	}
	return i.prepared.registration.Target
}

func (i *LocalProduction) Registration() Registration {
	if i == nil || i.prepared == nil {
		return Registration{}
	}
	return i.prepared.registration
}

// SearchBuild only exposes a fixed, strong-consistency search, not the SDK.
// The caller must have resolved and authorized this published build and must
// validate each result against authoritative project content before use.
func (i *LocalProduction) SearchBuild(ctx context.Context, b p.IndexBuild, vector []float32, topK int) ([]client.SearchResult, error) {
	if err := i.CheckUse(b.Target, b.Embedding, true); err != nil {
		return nil, err
	}
	if !b.Scope.Valid() || !b.BuildID.Valid() || !b.ManifestHash.Valid() ||
		!p.ValidVector(vector, b.Embedding.Dimension) || topK < 1 || topK > d.DefaultSearchBudget().VectorHits {
		return nil, d.ErrRequest
	}
	ctx, cancel := context.WithTimeout(ctx, i.timeout)
	defer cancel()
	if err := i.checkVisible(ctx); err != nil {
		return nil, err
	}
	param, err := entity.NewIndexHNSWSearchParam(64)
	if err != nil {
		return nil, d.ErrRequest
	}
	return i.sdk.Search(ctx, i.Registration().Collection, nil, filter(b), append([]string(nil), outputFields...),
		[]entity.Vector{entity.FloatVector(append([]float32(nil), vector...))}, "vector", entity.COSINE, topK, param,
		client.WithSearchQueryConsistencyLevel(entity.ClStrong))
}

func (i *LocalProduction) Upsert(ctx context.Context, b p.IndexBuild, records []p.VectorRecord) error {
	if err := i.CheckUse(b.Target, b.Embedding, true); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, i.timeout)
	defer cancel()
	_, err := i.prepared.UpsertBuild(ctx, b, records)
	return err
}

func (i *LocalProduction) Inspect(ctx context.Context, b p.IndexBuild) ([]p.VectorRecord, error) {
	if err := i.CheckUse(b.Target, b.Embedding, true); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, i.timeout)
	defer cancel()
	if err := i.checkVisible(ctx); err != nil {
		return nil, err
	}
	rows, err := i.prepared.ReadBuild(ctx, b)
	if errors.Is(err, d.ErrIntegrity) {
		return nil, p.ErrIndexIntegrity
	}
	return rows, err
}

// RemoveTombstonedProject is for the repository cleanup path, which must
// check a durable tombstone and the exact registered target first. This is a
// logical deletion pass. Later passes are required for late writes already
// in flight and this is not a claim of permanent storage erasure.
func (i *LocalProduction) RemoveTombstonedProject(ctx context.Context, owner, project uint64) error {
	reg := i.Registration()
	if err := i.CheckUse(reg.Target, reg.Embedding, true); err != nil {
		return err
	}
	if owner == 0 || project == 0 {
		return d.ErrRequest
	}
	ctx, cancel := context.WithTimeout(ctx, i.timeout)
	defer cancel()
	if err := i.checkVisible(ctx); err != nil {
		return err
	}
	if err := i.prepared.DeleteProject(ctx, owner, project); err != nil {
		return err
	}
	expr := fmt.Sprintf("owner_id == %q && project_id == %q", strconv.FormatUint(owner, 10), strconv.FormatUint(project, 10))
	rows, err := i.sdk.Query(ctx, reg.Collection, nil, expr, []string{"id"}, client.WithLimit(1), client.WithSearchQueryConsistencyLevel(entity.ClStrong))
	if err != nil {
		return errors.Join(p.ErrIndexTemporary, backendError(ctx, err))
	}
	if len(rows) > 1 {
		return p.ErrIndexIntegrity
	}
	for _, row := range rows {
		if row == nil || row.Name() != "id" || row.Type() != entity.FieldTypeVarChar {
			return p.ErrIndexIntegrity
		}
		if row.Len() != 0 {
			return p.ErrIndexTemporary
		}
	}
	return ctx.Err()
}

func (*LocalProduction) DeleteProject(context.Context, uint64, uint64) error {
	// No production writes are enabled in the runtime while the existing
	// durable project deletion / rescans are still fixture-only.
	return p.ErrProductionIndexDisabled
}

func (i *LocalProduction) Close() error {
	if i == nil || i.sdk == nil || i.closed.Swap(true) {
		return nil
	}
	return i.sdk.Close()
}
