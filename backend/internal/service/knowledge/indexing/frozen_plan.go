package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"hash"
	"math"
	"reflect"
	"strconv"
	"unicode/utf8"
)

func writeNumber(h hash.Hash, n uint64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], n)
	h.Write(b[:])
}
func writeField(h hash.Hash, b []byte) { writeNumber(h, uint64(len(b))); h.Write(b) }

func planSize(p *FrozenPlan) (int64, error) {
	if p == nil || len(p.Records) == 0 || len(p.Records) > 4096 || len(p.Batches) > 4096 || len(p.ImportID) != 64 || len(p.GenerationID) > 128 || len(p.ManifestDigest) != 64 {
		return 0, ErrPlan
	}
	var size, metadataBytes, vectorBytes, textBytes int64
	for _, r := range p.Records {
		if len(r.ChunkID) != 64 || len(r.Content) > 4096 || len(r.Metadata) > MaxMetadataBytes || len(r.Vector) == 0 || len(r.Vector) > MaxDimension {
			return 0, ErrPlan
		}
		size += int64(len(r.ChunkID) + len(r.Content) + len(r.Metadata) + len(r.Vector)*4)
		metadataBytes += int64(len(r.Metadata))
		vectorBytes += int64(len(r.Vector) * 4)
		textBytes += int64(len(r.Content))
		if size > MaxRecordBytes || metadataBytes > MaxAllMetadataBytes || vectorBytes > MaxVectorBytes || textBytes > 1<<20 {
			return 0, ErrResourceLimit
		}
	}
	return size, nil
}

// Plan hash v1 uses length-prefixed byte fields, uint64 little endian counts,
// and exact IEEE754 float32 bits. It is integrity detection, not authentication.
func planDigest(p *FrozenPlan) (string, error) {
	if _, err := planSize(p); err != nil {
		return "", err
	}
	h := sha256.New()
	for _, s := range []string{"frozen-plan-v1", p.ImportID, p.GenerationID, p.ManifestDigest} {
		writeField(h, []byte(s))
	}
	writeNumber(h, uint64(p.SchemaVersion))
	writeNumber(h, uint64(len(p.Records)))
	for _, r := range p.Records {
		writeField(h, []byte(r.ChunkID))
		writeField(h, []byte(r.Content))
		writeField(h, r.Metadata)
		writeNumber(h, uint64(len(r.Vector)))
		for _, x := range r.Vector {
			var b [4]byte
			binary.LittleEndian.PutUint32(b[:], math.Float32bits(x))
			h.Write(b[:])
		}
	}
	writeNumber(h, uint64(len(p.Batches)))
	for _, b := range p.Batches {
		writeNumber(h, uint64(b.Start))
		writeNumber(h, uint64(b.End))
		writeField(h, []byte(b.Status))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func cloneStored(r StoredRecord) StoredRecord {
	r.Metadata = append([]byte(nil), r.Metadata...)
	r.Vector = append([]float32(nil), r.Vector...)
	return r
}
func clonePlan(p *FrozenPlan) *FrozenPlan {
	if p == nil {
		return nil
	}
	q := *p
	q.Records = make([]StoredRecord, len(p.Records))
	for i, r := range p.Records {
		q.Records[i] = cloneStored(r)
	}
	q.Batches = append([]JournalBatch(nil), p.Batches...)
	return &q
}
func cloneTask(s ImportState) ImportState {
	s.Plan = clonePlan(s.Plan)
	s.Batches = append([]JournalBatch(nil), s.Batches...)
	return s
}

func freezeRecords(rs []record, m GenerationManifest, id string) (*FrozenPlan, error) {
	p := &FrozenPlan{SchemaVersion: 1, ImportID: id, GenerationID: m.GenerationID, ManifestDigest: digestJSON(m)}
	for _, r := range rs {
		p.Records = append(p.Records, cloneStored(StoredRecord{r.ChunkID, r.Content, r.Metadata, r.Vector}))
	}
	for start := 0; start < len(rs); start += m.BatchSize {
		p.Batches = append(p.Batches, JournalBatch{start, min(start+m.BatchSize, len(rs)), JournalPending})
	}
	d, err := planDigest(p)
	if err != nil {
		return nil, err
	}
	p.Digest = d
	return p, nil
}

func privateRecords(rs []StoredRecord) []record {
	out := make([]record, len(rs))
	for i, r := range rs {
		out[i] = record{ChunkID: r.ChunkID, Content: r.Content, Metadata: r.Metadata, Vector: r.Vector}
	}
	return out
}

func validatePlan(p *FrozenPlan, m GenerationManifest, a DocumentApproval) error {
	id, err := ImportID(m, a)
	if err != nil {
		return err
	}
	if p == nil || p.SchemaVersion != 1 || p.ImportID != id || p.GenerationID != m.GenerationID || p.ManifestDigest != digestJSON(m) || len(p.Records) != len(a.ChunkIDs) {
		return ErrPlan
	}
	d, err := planDigest(p)
	if err != nil {
		return err
	}
	if d != p.Digest {
		return ErrPlan
	}
	if len(p.Batches) != (len(p.Records)+m.BatchSize-1)/m.BatchSize {
		return ErrPlan
	}
	for i, b := range p.Batches {
		if b.Start != i*m.BatchSize || b.End != min((i+1)*m.BatchSize, len(p.Records)) || b.Status != JournalPending {
			return ErrPlan
		}
	}
	ids := map[domain.ChunkID]bool{}
	for _, id := range a.ChunkIDs {
		ids[id] = true
	}
	for i, r := range p.Records {
		if !ids[r.ChunkID] || !utf8.ValidString(r.Content) {
			return ErrPlan
		}
		delete(ids, r.ChunkID)
		var md recordMetadata
		if json.Unmarshal(r.Metadata, &md) != nil {
			return ErrPlan
		}
		c := domain.Chunk{Scope: m.Scope, DocumentID: a.Document.DocumentID, VersionID: a.Document.VersionID, ChunkID: r.ChunkID, ChunkIndex: int64(i), SplitterVersion: a.SplitterVersion, Content: r.Content, ContentHash: md.Chunk.ContentHash, Locator: md.Chunk.Locator}
		if c.ValidateFor(a.Document) != nil {
			return ErrPlan
		}
		b, err := document.CanonicalEncode([]string{"chunk-v1", string(c.VersionID), c.SplitterVersion, strconv.FormatInt(c.ChunkIndex, 10), string(c.ContentHash)})
		if err != nil || digestBytes(b) != string(c.ChunkID) {
			return ErrPlan
		}
		want := recordMetadata{1, storeScope(m.Scope), sourceMetadata{a.Source.SourceID, a.Source.Title, a.Source.URI, a.Source.Authority, a.Source.ApprovalStatus}, documentMetadata{a.Document.DocumentID, a.Document.VersionID, a.Document.Revision, a.Document.ContentHash, a.Document.TechnicalApplicability}, chunkMetadata{c.ChunkIndex, c.SplitterVersion, c.ContentHash, c.Locator}, m.Profile}
		wb, err := json.Marshal(want)
		if err != nil || !metadataEqual(r.Metadata, wb) {
			return ErrPlan
		}
		v64 := make([]float64, len(r.Vector))
		for j, v := range r.Vector {
			v64[j] = float64(v)
		}
		v, err := vector32(v64, m.Profile.Dimension)
		if err != nil || !reflect.DeepEqual(v, r.Vector) {
			return ErrPlan
		}
	}
	return nil
}
