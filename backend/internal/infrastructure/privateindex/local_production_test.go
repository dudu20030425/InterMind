package privateindex

import (
	"context"
	"errors"
	"testing"
	"time"

	p "ai-eino-interview-agent/internal/domain/project"
)

func TestLocalProductionRejectsUnverifiedConfiguration(t *testing.T) {
	r := Registration{Target: p.IndexTarget{Name: "local"}, Database: "interviews", Collection: "private_code_local", Embedding: p.EmbeddingSpec{
		Adapter: "loopback-test", Model: "embedding-model", Revision: "v1-pinned", InputPolicy: "raw-input-v1",
		Dimension: 4, MaxInputBytes: 32, MaxBatchItems: 1, MaxBatchBytes: 32, External: true,
	}}
	c := LocalConnection{Address: "127.0.0.1:19530", Username: "dedicated", Password: "test-only", Timeout: time.Second}
	if !validLocalConnection(r, c) {
		t.Fatal("valid isolated configuration was rejected before SDK probing")
	}
	for _, addr := range []string{"0.0.0.0:19530", "192.0.2.1:19530", "localhost:19530", "127.0.0.1:0"} {
		outside := c
		outside.Address = addr
		index, err := OpenLocalProduction(context.Background(), r, outside, 1)
		if index != nil || !errors.Is(err, p.ErrProductionIndexDisabled) {
			t.Fatalf("accepted unsafe address %s: %v", addr, err)
		}
	}
	for _, tweak := range []func(*Registration){
		func(r *Registration) { r.Database = "default" },
		func(r *Registration) { r.Target.Fixture = true },
		func(r *Registration) { r.Embedding.Fixture = true },
		func(r *Registration) { r.Embedding.Revision = "latest" },
	} {
		bad := r
		tweak(&bad)
		index, err := OpenLocalProduction(context.Background(), bad, c, 1)
		if index != nil || !errors.Is(err, p.ErrProductionIndexDisabled) {
			t.Fatalf("unsafe registration was not refused: %v", err)
		}
	}
}
