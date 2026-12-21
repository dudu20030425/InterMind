package fact

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"

	verifier "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/indexing"
)

const MaxRAGEvidenceBytes = 24 << 10

var ErrRAGGeneration = errors.New("rag: knowledge generation changed or unavailable")

type RAGGenerationSnapshot struct {
	GenerationID          string                    `json:"generation_id"`
	ActiveVersion         uint64                    `json:"active_version"`
	ManifestDigest        string                    `json:"manifest_digest"`
	EmbeddingProfile      indexing.EmbeddingProfile `json:"embedding_profile"`
	QueryPolicy           string                    `json:"query_policy"`
	EvidencePolicyVersion string                    `json:"evidence_policy_version"`
	MinScore              float64                   `json:"min_score"`
}
type RAGEvidence struct {
	CitationID string                `json:"citation_id"`
	ClaimID    string                `json:"claim_id"`
	QueryID    string                `json:"query_id"`
	Snapshot   RAGGenerationSnapshot `json:"generation_snapshot"`
	Evidence   domain.Evidence       `json:"evidence"`
}
type RAGCitation struct {
	Citation        RAGEvidence    `json:"citation"`
	Quote           string         `json:"quote"`
	ChunkStartByte  int            `json:"chunk_start_byte"`
	ChunkEndByte    int            `json:"chunk_end_byte"`
	DocumentLocator domain.Locator `json:"document_locator"`
}
type RAGClaimResult struct {
	ClaimID   string                `json:"claim_id"`
	State     VerificationTaskState `json:"state"`
	Relation  string                `json:"relation"`
	Reason    string                `json:"reason"`
	Citations []RAGCitation         `json:"citations"`
	SourceIDs []string              `json:"independent_source_ids"`
}

type ragModelEvidence struct {
	CitationID string                 `json:"citation_id"`
	Source     domain.SourceRecord    `json:"source"`
	Document   domain.DocumentVersion `json:"document"`
	Chunk      domain.Chunk           `json:"chunk"`
}
type ragModelClaim struct {
	ClaimID    string                `json:"claim_id"`
	Text       string                `json:"claim"`
	Quotes     []string              `json:"quotes"`
	Negation   fv.Negation           `json:"negation"`
	Conditions fv.Conditions         `json:"conditions"`
	Version    fv.VersionContext     `json:"version_context"`
	Formula    string                `json:"formula"`
	Candidates fv.CandidateSemantics `json:"candidates"`
	Evidence   []ragModelEvidence    `json:"evidence"`
}
type ragModelInput struct {
	Protocol string                 `json:"protocol"`
	Snapshot RAGGenerationSnapshot  `json:"generation_snapshot"`
	Context  fv.TrustedTopicContext `json:"topic_context"`
	Claims   []ragModelClaim        `json:"claims"`
}

func (e *RAGExecutor) readSnapshot(ctx context.Context) (RAGGenerationSnapshot, indexing.GenerationManifest, error) {
	var zero RAGGenerationSnapshot
	var empty indexing.GenerationManifest
	if err := ctx.Err(); err != nil {
		return zero, empty, err
	}
	a, err := e.repo.Active(ctx, e.scope)
	if err != nil {
		return zero, empty, ragError(ctx, "snapshot", err)
	}
	if a.GenerationID == "" || a.Version == 0 {
		return zero, empty, ErrRAGGeneration
	}
	g, err := e.repo.Generation(ctx, a.GenerationID)
	if err != nil {
		return zero, empty, ragError(ctx, "snapshot", err)
	}
	p, err := e.repo.Publication(ctx, a.GenerationID)
	if err != nil {
		return zero, empty, ragError(ctx, "snapshot", err)
	}
	if g.Status != indexing.Published || g.Manifest.Scope != e.scope || g.Manifest.Profile != e.profile || g.Manifest.GenerationID != a.GenerationID ||
		g.ManifestDigest != ragDigest("", g.Manifest) || p.Receipt.Active != a || p.Receipt.GenerationVersion != g.Version || p.ManifestDigest != g.ManifestDigest || p.Proof != g.Proof || p.Scope != e.scope {
		return zero, empty, ErrRAGGeneration
	}
	latest, err := e.repo.Active(ctx, e.scope)
	if err != nil {
		return zero, empty, ragError(ctx, "snapshot", err)
	}
	if latest != a {
		return zero, empty, ErrRAGGeneration
	}
	if err = ctx.Err(); err != nil {
		return zero, empty, err
	}
	return RAGGenerationSnapshot{a.GenerationID, a.Version, g.ManifestDigest, g.Manifest.Profile, e.queryPolicy, e.policyVersion, e.minScore}, g.Manifest, nil
}
func (e *RAGExecutor) pinSnapshot(s RAGGenerationSnapshot) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.snapshot == nil {
		copy := s
		e.snapshot = &copy
		return nil
	}
	if *e.snapshot != s {
		return ErrRAGGeneration
	}
	return nil
}
func (e *RAGExecutor) currentSnapshot(ctx context.Context, want RAGGenerationSnapshot) (indexing.GenerationManifest, error) {
	s, m, err := e.readSnapshot(ctx)
	if err != nil {
		return m, err
	}
	if s != want {
		return m, ErrRAGGeneration
	}
	return m, nil
}

func bindRAGEvidence(s RAGGenerationSnapshot, m indexing.GenerationManifest, q RAGQuery, selected indexing.EvidenceSelectionResult) ([]RAGEvidence, error) {
	out := []RAGEvidence{}
	if len(selected.Result.Evidence) > 4 {
		return nil, ErrVerificationBinding
	}
	for _, item := range selected.Result.Evidence {
		found := false
		for _, a := range m.Documents {
			if reflect.DeepEqual(a.Document, item.Document) && a.Source == item.Source && slices.Contains(a.ChunkIDs, item.Chunk.ChunkID) {
				found = true
				break
			}
		}
		if !found || item.Validate() != nil || item.Source.Scope.Type != domain.PublicTechnical || len(item.Chunk.Content) > 4096 {
			return nil, ErrRAGGeneration
		}
		id := ragDigest("cite_", []string{q.ClaimID, q.ID, string(item.Chunk.ChunkID), string(item.Chunk.ContentHash), s.ManifestDigest})
		out = append(out, RAGEvidence{id, q.ClaimID, q.ID, s, item})
	}
	return out, nil
}
func cloneRAGEvidence(items []RAGEvidence) []RAGEvidence {
	copy := slices.Clone(items)
	for i := range copy {
		ev := &copy[i].Evidence
		ev.Document.TechnicalApplicability.Versions = slices.Clone(ev.Document.TechnicalApplicability.Versions)
		if ev.Score != nil {
			score := *ev.Score
			ev.Score = &score
		}
	}
	return copy
}
func cloneRAGClaimResult(r RAGClaimResult) RAGClaimResult {
	r.SourceIDs = slices.Clone(r.SourceIDs)
	r.Citations = slices.Clone(r.Citations)
	for i := range r.Citations {
		r.Citations[i].Citation = cloneRAGEvidence([]RAGEvidence{r.Citations[i].Citation})[0]
	}
	return r
}
func modelRAGClaim(answer string, c fv.AtomicClaim, items []RAGEvidence) ragModelClaim {
	quotes := []string{}
	for _, span := range c.QuoteSpans {
		quotes = append(quotes, answer[span.Start:span.End])
	}
	r := ragModelClaim{c.ClaimID, c.ClaimText, quotes, c.Negation, c.Conditions, c.VersionContext, c.Formula, c.Candidates, []ragModelEvidence{}}
	for _, item := range items {
		r.Evidence = append(r.Evidence, ragModelEvidence{item.CitationID, item.Evidence.Source, item.Evidence.Document, item.Evidence.Chunk})
	}
	return r
}
func resolveRAGDraft(d verifier.EvidenceBatchDraft, input ragModelInput, byClaim map[string][]RAGEvidence) (map[string]RAGClaimResult, error) {
	if len(d.Results) != len(input.Claims) {
		return nil, ErrVerificationBinding
	}
	expected := map[string]bool{}
	for _, c := range input.Claims {
		expected[c.ClaimID] = true
	}
	out := map[string]RAGClaimResult{}
	for _, row := range d.Results {
		if !expected[row.ClaimID] || out[row.ClaimID].ClaimID != "" {
			return nil, ErrVerificationBinding
		}
		r := RAGClaimResult{ClaimID: row.ClaimID, State: VerificationSucceeded, Relation: row.Relation, Reason: row.Reason, Citations: []RAGCitation{}, SourceIDs: []string{}}
		sources := map[string]bool{}
		for _, cite := range row.Citations {
			found := false
			for _, item := range byClaim[row.ClaimID] {
				if item.CitationID != cite.CitationID {
					continue
				}
				start := strings.Index(item.Evidence.Chunk.Content, cite.Quote)
				if start < 0 {
					return nil, ErrVerificationBinding
				}
				locator := item.Evidence.Chunk.Locator
				locator.StartByte += int64(start)
				locator.EndByte = locator.StartByte + int64(len(cite.Quote))
				r.Citations = append(r.Citations, RAGCitation{item, cite.Quote, start, start + len(cite.Quote), locator})
				sources[item.Evidence.Source.SourceID] = true
				found = true
				break
			}
			if !found {
				return nil, ErrVerificationBinding
			}
		}
		for id := range sources {
			r.SourceIDs = append(r.SourceIDs, id)
		}
		slices.Sort(r.SourceIDs)
		out[row.ClaimID] = r
	}
	return out, nil
}

// Admit whole claims/chunks in plan order. Serialize the actual user JSON,
// including metadata, and atomically account its cumulative Attempt size.
func (e *RAGExecutor) buildBatchInput(claims []fv.AtomicClaim, selected map[string]SelectExecutionResult, s RAGGenerationSnapshot) (ragModelInput, map[string]RAGClaimResult, map[string][]RAGEvidence, int, error) {
	input := ragModelInput{verifier.EvidenceProtocolVersion, s, e.ledger.req.Context.Topic, []ragModelClaim{}}
	results := map[string]RAGClaimResult{}
	byClaim := map[string][]RAGEvidence{}
	e.mu.Lock()
	defer e.mu.Unlock()
	remaining := MaxRAGEvidenceBytes - e.usedBytes
	for _, c := range claims {
		out := selected[c.ClaimID]
		r := RAGClaimResult{ClaimID: c.ClaimID, State: out.State, Reason: out.Reason, Citations: []RAGCitation{}, SourceIDs: []string{}}
		if out.State != VerificationSucceeded {
			results[c.ClaimID] = r
			continue
		}
		if out.Payload == nil {
			return input, nil, nil, 0, ErrVerificationBinding
		}
		if len(out.Payload.Evidence) == 0 {
			r.Relation = "insufficient"
			r.Reason = out.Payload.Reason
			results[c.ClaimID] = r
			continue
		}
		candidate := modelRAGClaim(e.ledger.answer, c, out.Payload.Evidence)
		input.Claims = append(input.Claims, candidate)
		bytes, err := json.Marshal(input)
		if err != nil {
			return input, nil, nil, 0, ErrVerificationBinding
		}
		if len(bytes) > remaining {
			input.Claims = input.Claims[:len(input.Claims)-1]
			r.Relation, r.Reason = "insufficient", "evidence_capacity"
			results[c.ClaimID] = r
			continue
		}
		byClaim[c.ClaimID] = out.Payload.Evidence
	}
	if len(input.Claims) == 0 {
		return input, results, byClaim, 0, nil
	}
	bytes, err := json.Marshal(input)
	if err != nil {
		return input, nil, nil, 0, ErrVerificationBinding
	}
	e.usedBytes += len(bytes)
	return input, results, byClaim, len(bytes), nil
}
