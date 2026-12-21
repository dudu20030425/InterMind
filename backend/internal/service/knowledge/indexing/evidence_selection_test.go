package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"context"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/milvus-io/milvus-sdk-go/v2/client"
)

// All public-entry tests use the actual RetrievalAdapter and Knowledge Service,
// with the previous stage's human-published fixture and native SDK result types.
func evidenceConfig(h *retrievalHarness, minScore float64) EvidenceSelectorConfig {
	return EvidenceSelectorConfig{
		Retrieval: RetrievalConfig{Registration: h.registration},
		Model:     h.backend.model,
		Sources:   []domain.SourceRecord{h.bundle.Source},
		Policy:    EvidencePolicy{Version: "offline-policy-v1", Profile: h.profile, QueryPolicy: RawQueryV1, MinScore: &minScore},
	}
}

func evidenceSelector(t *testing.T, h *retrievalHarness, c EvidenceSelectorConfig) *EvidenceSelector {
	t.Helper()
	s, err := NewEvidenceSelector(c, h.read, BoundSearchClient{h.registration.Database, h.sdk}, h.backend.approval)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func evidenceScores(h *retrievalHarness, scores []float32) {
	h.sdk.searchFn = func(_ context.Context, c searchCall) ([]client.SearchResult, error) {
		return []client.SearchResult{searchResult(h.sdk.rows[c.collection][:len(scores)], scores)}, nil
	}
}

func zeroSelection(t *testing.T, out EvidenceSelectionResult, err, want error) {
	t.Helper()
	expectError(t, err, want)
	if !reflect.DeepEqual(out, EvidenceSelectionResult{}) {
		t.Fatal("error returned nonzero evidence/summary")
	}
}

func TestEvidencePolicyValidation(t *testing.T) {
	h := newRetrievalHarness(t, false)
	for _, name := range []string{"valid", "explicit_zero", "minus_one", "plus_one", "missing_version", "floating_version", "version_space", "version_utf8", "version_length", "missing_score", "nan", "inf", "minus_inf", "above", "below", "model", "revision", "dimension", "metric", "input_policy", "query_policy", "binding_query", "binding_profile", "missing_backend", "invalid_source"} {
		t.Run(name, func(t *testing.T) {
			c := evidenceConfig(h, .5)
			switch name {
			case "explicit_zero":
				*c.Policy.MinScore = 0
			case "minus_one":
				*c.Policy.MinScore = -1
			case "plus_one":
				*c.Policy.MinScore = 1
			case "missing_version":
				c.Policy.Version = ""
			case "floating_version":
				c.Policy.Version = "latest"
			case "version_space":
				c.Policy.Version = " policy-v1 "
			case "version_utf8":
				c.Policy.Version = string([]byte{0xff})
			case "version_length":
				c.Policy.Version = strings.Repeat("x", 129)
			case "missing_score":
				c.Policy.MinScore = nil
			case "nan":
				*c.Policy.MinScore = math.NaN()
			case "inf":
				*c.Policy.MinScore = math.Inf(1)
			case "minus_inf":
				*c.Policy.MinScore = math.Inf(-1)
			case "above":
				*c.Policy.MinScore = math.Nextafter(1, math.Inf(1))
			case "below":
				*c.Policy.MinScore = math.Nextafter(-1, math.Inf(-1))
			case "model":
				c.Policy.Profile.Model = "other-model"
			case "revision":
				c.Policy.Profile.ModelRevision = "weights-2"
			case "dimension":
				c.Policy.Profile.Dimension++
			case "metric":
				c.Policy.Profile.Metric = "IP"
			case "input_policy":
				c.Policy.Profile.InputPolicy = "trim"
			case "query_policy":
				c.Policy.QueryPolicy = "rewrite-query"
			case "binding_query":
				c.Model.QueryPolicy = "prefix-query"
			case "binding_profile":
				c.Model.Profile.Dimension++
			case "missing_backend":
				c.Model.Backend = nil
			case "invalid_source":
				c.Sources[0].SourceID = ""
			}
			s, err := NewEvidenceSelector(c, h.read, BoundSearchClient{h.registration.Database, h.sdk}, h.backend.approval)
			valid := name == "valid" || name == "explicit_zero" || name == "minus_one" || name == "plus_one"
			if valid {
				if err != nil || s == nil {
					t.Fatal("valid policy rejected", err)
				}
				return
			}
			want := error(ErrEvidencePolicy)
			if name == "missing_backend" || name == "invalid_source" {
				want = ErrConfig
			}
			expectError(t, err, want)
			if s != nil {
				t.Fatal("invalid constructor returned selector")
			}
		})
	}
	if h.embeds.Load() != 0 || h.sdk.searches.Load() != 0 {
		t.Fatal("construction performed retrieval")
	}
}

func TestEvidenceThresholdAndSummary(t *testing.T) {
	lo, hi := math.Nextafter32(.5, float32(math.Inf(-1))), math.Nextafter32(.5, float32(math.Inf(1)))
	for _, tc := range []struct {
		name      string
		threshold float64
		scores    []float32
		kept      int
		reason    EvidenceSelectionReason
	}{
		{"all", .5, []float32{1, .75, .5}, 3, EvidenceAccepted},
		{"partial", .5, []float32{.75, .5, .25}, 2, EvidenceAccepted},
		{"all_below", .75, []float32{.5, .25, 0}, 0, EvidenceBelowThreshold},
		{"empty", .5, []float32{}, 0, EvidenceEmptySearch},
		{"float32_neighbors", .5, []float32{lo, .5, hi}, 2, EvidenceAccepted},
		{"float64_threshold_no_epsilon", math.Nextafter(.5, math.Inf(1)), []float32{.5, hi}, 1, EvidenceAccepted},
		{"exact_075", .75, []float32{.75}, 1, EvidenceAccepted},
		{"zero", 0, []float32{0, -.5, .5}, 2, EvidenceAccepted},
		{"negative", -.5, []float32{-1, -.5, -.25}, 2, EvidenceAccepted},
		{"minus_one", -1, []float32{-1}, 1, EvidenceAccepted},
		{"plus_one", 1, []float32{1}, 1, EvidenceAccepted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newRetrievalHarness(t, true)
			evidenceScores(h, tc.scores)
			s := evidenceSelector(t, h, evidenceConfig(h, tc.threshold))
			out, err := s.Select(context.Background(), h.principal(), h.request())
			if err != nil {
				t.Fatal(err)
			}
			want := EvidenceSelectionSummary{"offline-policy-v1", tc.threshold, len(tc.scores), tc.kept, len(tc.scores) - tc.kept, tc.reason}
			if out.Summary != want || out.Result.ValidateFor(h.request()) != nil {
				t.Fatalf("summary/result: %+v", out)
			}
			status := domain.RetrievalNoMatch
			if tc.kept > 0 {
				status = domain.RetrievalMatched
			}
			if out.Result.Status != status || out.Result.Evidence == nil || len(out.Result.Evidence) != tc.kept {
				t.Fatal("incorrect result shape")
			}
			for _, e := range out.Result.Evidence {
				if *e.Score < tc.threshold {
					t.Fatal("kept below threshold")
				}
				found := false
				for _, score := range tc.scores {
					if *e.Score == float64(score) {
						found = true
					}
				}
				if !found {
					t.Fatal("score changed during widening/filtering")
				}
			}
			if h.embeds.Load() != 1 || h.sdk.searches.Load() != 1 {
				t.Fatal("not exactly one embedding/search")
			}
			t.Logf("threshold=%0.17g raw=%d kept=%d below=%d reason=%s embed=%d search=%d scores=%v", tc.threshold, want.RawCount, want.KeptCount, want.BelowThresholdCount, want.Reason, h.embeds.Load(), h.sdk.searches.Load(), tc.scores)
		})
	}
}

func TestEvidenceDeterminismAndOwnership(t *testing.T) {
	h := newRetrievalHarness(t, false)
	evidenceScores(h, []float32{.5, .75, .5})
	c := evidenceConfig(h, .5)
	s := evidenceSelector(t, h, c)
	// Mutating caller initialization data cannot alter the frozen selector.
	*c.Policy.MinScore = 1
	c.Policy.Profile.Model = "mutated"
	c.Sources[0].Title = "mutated"
	raw, err := h.service.Retrieve(context.Background(), h.principal(), h.request())
	if err != nil {
		t.Fatal(err)
	}
	original := domain.RetrievalResult{Status: raw.Status, Evidence: make([]domain.Evidence, len(raw.Evidence))}
	for i, e := range raw.Evidence {
		original.Evidence[i] = copySelectedEvidence(e)
	}
	first, err := selectValidatedEvidence(context.Background(), raw, h.request(), s.policy)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(raw, original) {
		t.Fatal("filter mutated upstream result")
	}
	for _, order := range [][]int{{2, 0, 1}, {1, 2, 0}, {0, 1, 2}} {
		permuted := domain.RetrievalResult{Status: raw.Status, Evidence: []domain.Evidence{raw.Evidence[order[0]], raw.Evidence[order[1]], raw.Evidence[order[2]]}}
		out, err := selectValidatedEvidence(context.Background(), permuted, h.request(), s.policy)
		if err != nil || !reflect.DeepEqual(first, out) {
			t.Fatal("order-dependent selection", err)
		}
	}
	for i, e := range first.Result.Evidence {
		if i > 0 {
			prev := first.Result.Evidence[i-1]
			if *prev.Score < *e.Score || (*prev.Score == *e.Score && prev.Chunk.ChunkID > e.Chunk.ChunkID) {
				t.Fatal("incorrect deterministic order")
			}
		}
		for j, r := range raw.Evidence {
			if r.Chunk.ChunkID == e.Chunk.ChunkID {
				if e.Score == r.Score || &e.Document.TechnicalApplicability.Versions[0] == &r.Document.TechnicalApplicability.Versions[0] {
					t.Fatal("aliased mutable evidence")
				}
				*first.Result.Evidence[i].Score = -1
				first.Result.Evidence[i].Document.TechnicalApplicability.Versions[0] = "caller"
				if !reflect.DeepEqual(raw.Evidence[j], original.Evidence[j]) {
					t.Fatal("output mutation reached upstream")
				}
			}
		}
		// Restore score for the next ordering assertion.
		*first.Result.Evidence[i].Score = *original.Evidence[i].Score
	}
	public, err := s.Select(context.Background(), h.principal(), h.request())
	if err != nil || len(public.Result.Evidence) != 3 || public.Summary.MinScore != .5 || public.Result.Evidence[0].Source.Title == "mutated" {
		t.Fatal("configuration was not snapshotted", err)
	}
	*raw.Evidence[0].Score = -1
	raw.Evidence[0].Document.TechnicalApplicability.Versions[0] = "upstream"
	if public.Result.Evidence[0].Document.TechnicalApplicability.Versions[0] == "upstream" {
		t.Fatal("upstream mutation reached public result")
	}
}

func TestEvidenceUnknownApplicabilityPreserved(t *testing.T) {
	for _, versions := range [][]string{nil, {}} {
		in := buildInput(artificialBundle(t))
		in.TechnicalApplicability = domain.TechnicalApplicability{Status: domain.ApplicabilityUnknown, Versions: versions}
		// Same previous-stage artificial publication path, never a full import.
		b, err := document.Build(in)
		if err != nil {
			t.Fatal(err)
		}
		h := retrievalHarnessForBundle(t, b)
		s := evidenceSelector(t, h, evidenceConfig(h, .5))
		out, err := s.Select(context.Background(), h.principal(), h.request())
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range out.Result.Evidence {
			if !reflect.DeepEqual(e.Document.TechnicalApplicability, in.TechnicalApplicability) {
				t.Fatal("unknown/nil/empty applicability changed")
			}
		}
	}
}
