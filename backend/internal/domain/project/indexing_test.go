package project

import (
	"math"
	"strconv"
	"testing"
)

func TestPrivateIndexIdentityAndEmptySet(t *testing.T) {
	scope := Scope{OwnerID: math.MaxUint64, ProjectID: math.MaxUint64 - 1, VersionID: math.MaxUint64 - 2}
	token := string(HashBytes([]byte("fixture-token")))
	e := JobExecution{JobID: 1, Scope: scope, LeaseToken: token}
	build := NewBuildID(e)
	if build == Hash(token) || !build.Valid() || VectorIdentity(build, "chunk") == VectorIdentity(HashBytes([]byte("new-build")), "chunk") {
		t.Fatal("domain separated identities")
	}
	b := IndexBuild{Scope: scope, BuildID: build, ManifestHash: HashBytes([]byte("manifest")), Embedding: EmbeddingSpec{Dimension: 2}}
	h := HashBytes([]byte("input"))
	c := Chunk{ChunkID: string(HashBytes([]byte("chunk"))), VersionID: scope.VersionID, ContentHash: h, EmbeddingInputHash: &h, Indexable: true}
	manifest, entries, err := NewIndexManifest(b, []Chunk{c})
	if err != nil {
		t.Fatal(err)
	}
	record := VectorRecord{VectorID: entries[0].VectorID, ChunkID: c.ChunkID, OwnerID: strconv.FormatUint(scope.OwnerID, 10), ProjectID: strconv.FormatUint(scope.ProjectID, 10), VersionID: strconv.FormatUint(scope.VersionID, 10), BuildID: build, ManifestHash: b.ManifestHash, EmbeddingInputHash: h, EmbeddingProfile: b.Embedding.Profile(), Vector: []float32{1, 2}, Visible: true}
	if err = VerifyIndexRecords(manifest, entries, []VectorRecord{record}); err != nil {
		t.Fatal("uint64 identity narrowed", err)
	}
	if _, _, err = NewIndexManifest(b, []Chunk{{Indexable: false}}); err != ErrEmptyIndex {
		t.Fatal("empty index fabricated", err)
	}
	if ValidVector([]float32{0, 0}, 2) {
		t.Fatal("zero norm vector accepted")
	}
}
