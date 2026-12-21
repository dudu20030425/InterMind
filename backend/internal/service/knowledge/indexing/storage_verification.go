package indexing

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"reflect"
	"unicode/utf8"
)

// Parse structured JSON with exact numbers, duplicate-key rejection and bounded
// recursion. Comparison with typed protocol JSON rejects unknown/missing fields,
// wrong names/case/types and preserves legal null versus empty-list semantics.
func metadataTree(b []byte) (any, error) {
	if len(b) > MaxMetadataBytes || !utf8.Valid(b) {
		return nil, ErrVerification
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	nodes := 0
	var read func(int) (any, error)
	read = func(depth int) (any, error) {
		nodes++
		if depth > 16 || nodes > 4096 {
			return nil, ErrVerification
		}
		tok, err := d.Token()
		if err != nil {
			return nil, ErrVerification
		}
		if delim, ok := tok.(json.Delim); ok {
			switch delim {
			case '{':
				obj := map[string]any{}
				for d.More() {
					k, err := d.Token()
					s, ok := k.(string)
					if err != nil || !ok {
						return nil, ErrVerification
					}
					if _, ok := obj[s]; ok {
						return nil, ErrVerification
					}
					v, err := read(depth + 1)
					if err != nil {
						return nil, err
					}
					obj[s] = v
				}
				end, err := d.Token()
				if err != nil || end != json.Delim('}') {
					return nil, ErrVerification
				}
				return obj, nil
			case '[':
				arr := []any{}
				for d.More() {
					v, err := read(depth + 1)
					if err != nil {
						return nil, err
					}
					arr = append(arr, v)
				}
				end, err := d.Token()
				if err != nil || end != json.Delim(']') {
					return nil, ErrVerification
				}
				return arr, nil
			default:
				return nil, ErrVerification
			}
		}
		return tok, nil
	}
	v, err := read(0)
	if err != nil {
		return nil, err
	}
	if _, ok := v.(map[string]any); !ok {
		return nil, ErrVerification
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, ErrVerification
	}
	return v, nil
}
func metadataEqual(a, b []byte) bool {
	av, ae := metadataTree(a)
	bv, be := metadataTree(b)
	return ae == nil && be == nil && reflect.DeepEqual(av, bv)
}
func recordEqual(a, b StoredRecord) bool {
	if a.ChunkID != b.ChunkID || a.Content != b.Content || !metadataEqual(a.Metadata, b.Metadata) || len(a.Vector) != len(b.Vector) {
		return false
	}
	for i, v := range a.Vector {
		if math.Float32bits(v) != math.Float32bits(b.Vector[i]) {
			return false
		}
	}
	return true
}

// Unknown rows and mismatching rows always fail. Missing rows are returned only
// for explicit recovery; full generation publication requires none missing.
func compareStorage(s StorageSnapshot, g GenerationState, tasks []ImportState, full bool) (map[string]bool, error) {
	if !s.Complete || s.Database != g.Manifest.Database || s.Collection != g.Manifest.Collection || len(s.Records) > MaxGenerationChunks {
		return nil, ErrVerification
	}
	expected := map[string]StoredRecord{}
	for _, t := range tasks {
		a, ok := approvalFor(g.Manifest, t.DocumentID)
		if !ok {
			return nil, ErrPlan
		}
		if t.Plan != nil {
			if validatePlan(t.Plan, g.Manifest, a) != nil || t.PlanDigest != t.Plan.Digest {
				return nil, ErrPlan
			}
			for _, r := range t.Plan.Records {
				expected[string(r.ChunkID)] = r
			}
		} else if full {
			return nil, ErrNotReady
		}
	}
	seen := map[string]bool{}
	for _, r := range s.Records {
		if len(r.Content) > 4096 || len(r.Metadata) > MaxMetadataBytes || len(r.Vector) > MaxDimension {
			return nil, ErrVerification
		}
		id := string(r.ChunkID)
		want, ok := expected[id]
		if !ok || seen[id] || !recordEqual(r, want) {
			return nil, ErrVerification
		}
		seen[id] = true
	}
	missing := map[string]bool{}
	for id := range expected {
		if !seen[id] {
			missing[id] = true
		}
	}
	if full && (len(missing) != 0 || len(expected) != expectedChunkCount(g.Manifest)) {
		return nil, ErrVerification
	}
	return missing, nil
}
func expectedChunkCount(m GenerationManifest) int {
	n := 0
	for _, a := range m.Documents {
		n += len(a.ChunkIDs)
	}
	return n
}
func generationProof(g GenerationState, tasks []ImportState) (string, error) {
	items := []string{"generation-proof-v1", g.ManifestDigest}
	for _, summary := range g.Imports {
		found := false
		for _, t := range tasks {
			if t.ImportID == summary.ImportID && t.Status == Verified && t.Plan != nil && t.PlanDigest == t.Plan.Digest {
				items = append(items, t.ImportID, t.PlanDigest)
				found = true
				break
			}
		}
		if !found {
			return "", ErrNotReady
		}
	}
	return digestJSON(items), nil
}
