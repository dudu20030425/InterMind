package evaluation

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/chunking"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"ai-eino-interview-agent/internal/service/knowledge/indexing"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"testing"
)

func metricFixture(t *testing.T) (MeasureConfig, []document.DocumentBundle) {
	t.Helper()
	scope := domain.KnowledgeScope{Type: domain.PublicTechnical, KnowledgeBaseID: "synthetic-evaluation"}
	profile := indexing.EmbeddingProfile{Model: "synthetic-embedding", ModelRevision: "manual-weights-v1", Dimension: 3, Metric: domain.MetricCOSINE, InputPolicy: indexing.ExactChunkContentV1}
	var bs []document.DocumentBundle
	for _, id := range []string{"A", "B", "C"} {
		text := "# " + id + "\n人工离线段落。\n"
		if id == "A" {
			text += "\n# other A section\n第二个独立人工段落。\n"
		}
		b, err := document.Build(document.BuildInput{Source: domain.SourceRecord{SourceID: id, Scope: scope, Title: "synthetic " + id, URI: "urn:synthetic:evaluation:" + id, Authority: domain.AuthorityCuratedSecondary, ApprovalStatus: domain.ApprovalApproved}, Revision: "manual-doc-v1", TechnicalApplicability: domain.TechnicalApplicability{Status: domain.ApplicabilityUnknown}, Text: text, Format: chunking.Markdown, Options: chunking.Options{TargetBytes: 1024, MaxBytes: 4096}})
		if err != nil {
			t.Fatal(err)
		}
		bs = append(bs, b)
	}
	return MeasureConfig{Scope: scope, Profile: profile, PolicyVersion: "manual-policy-v1", Point: Point{TopK: 3, MinScore: 0}}, bs
}
func ev(cfg MeasureConfig, b document.DocumentBundle, index int, score float64) domain.Evidence {
	return domain.Evidence{Source: b.Source, Document: b.Document, Chunk: b.Chunks[index], EmbeddingModel: cfg.Profile.Model, EmbeddingRevision: cfg.Profile.ModelRevision, Metric: domain.MetricCOSINE, Score: &score}
}
func selected(cfg MeasureConfig, raw int, es ...domain.Evidence) indexing.EvidenceSelectionResult {
	state := domain.RetrievalNoMatch
	reason := indexing.EvidenceEmptySearch
	if len(es) > 0 {
		state = domain.RetrievalMatched
		reason = indexing.EvidenceAccepted
	} else if raw > 0 {
		reason = indexing.EvidenceBelowThreshold
	}
	return indexing.EvidenceSelectionResult{Result: domain.RetrievalResult{Status: state, Evidence: es}, Summary: indexing.EvidenceSelectionSummary{PolicyVersion: cfg.PolicyVersion, MinScore: cfg.Point.MinScore, RawCount: raw, KeptCount: len(es), BelowThresholdCount: raw - len(es), Reason: reason}}
}
func caseAB(id string) Case {
	return Case{CaseID: id, Query: "query " + id, Judgments: map[string]bool{"A": true, "B": true, "C": false}, Complete: true}
}
func requireMetric(t *testing.T, m Metric, n float64, d, eligible int) {
	t.Helper()
	if m.Numerator != n || m.Denominator != d || m.EligibleCases != eligible {
		t.Fatal("metric counts", m, "want", n, d, eligible)
	}
	if d == 0 {
		if m.Value != nil {
			t.Fatal("undefined metric has value", m)
		}
	} else if m.Value == nil || math.Abs(*m.Value-n/float64(d)) > 1e-12 {
		t.Fatal("specific metric value", m)
	}
}

func TestIndependentMetricArithmetic(t *testing.T) {
	cfg, bs := metricFixture(t)
	cases := []Case{caseAB("all"), caseAB("partial"), caseAB("miss")}
	out := []Outcome{{CaseID: "all", Selection: selected(cfg, 2, ev(cfg, bs[0], 0, 1), ev(cfg, bs[1], 0, .8))}, {CaseID: "partial", Selection: selected(cfg, 2, ev(cfg, bs[0], 0, 1), ev(cfg, bs[2], 0, .8))}, {CaseID: "miss", Selection: selected(cfg, 1, ev(cfg, bs[2], 0, 1))}}
	r, err := Calculate(cfg, []string{"A", "B", "C"}, cases, out)
	if err != nil {
		t.Fatal(err)
	}
	m := r.Metrics
	requireMetric(t, m.HitRate, 2, 3, 3)
	requireMetric(t, m.Precision, 3, 9, 3)
	requireMetric(t, m.Recall, 1.5, 3, 3)
	requireMetric(t, m.MRR, 2, 3, 3)
	requireMetric(t, m.NoEvidence, 0, 3, 3)
	// Hand calculation: P=(2+1+0)/(3*3)=1/3; R=(1+1/2+0)/3=1/2;
	// MRR=(1+1+0)/3=2/3; hit rate=2/3. Short returns keep denominator K.
	b, _ := json.Marshal(r.Metrics)
	t.Log("HAND_METRICS=" + string(b))
	t.Log("INDEPENDENT: P@3=3/9, macro Recall@3=1.5/3, MRR=2/3, hit=2/3; source-level labels, fixed-K denominator")
}

func TestRanksShortReturnsAndDuplicateSources(t *testing.T) {
	for _, name := range []string{"rank_two", "short", "duplicate_source_distinct_chunks", "same_chunk_duplicate", "wrong_anchor"} {
		t.Run(name, func(t *testing.T) {
			cfg, bs := metricFixture(t)
			c := caseAB("one")
			var es []domain.Evidence
			switch name {
			case "rank_two":
				es = []domain.Evidence{ev(cfg, bs[2], 0, 1), ev(cfg, bs[0], 0, .8)}
			case "short":
				es = []domain.Evidence{ev(cfg, bs[0], 0, 1)}
			case "duplicate_source_distinct_chunks":
				es = []domain.Evidence{ev(cfg, bs[0], 0, 1), ev(cfg, bs[0], 1, .8), ev(cfg, bs[2], 0, .7)}
			case "same_chunk_duplicate":
				es = []domain.Evidence{ev(cfg, bs[0], 0, 1), ev(cfg, bs[0], 0, .8)}
			case "wrong_anchor":
				c.Anchors = map[string][]string{"A": {bs[0].Chunks[0].Locator.Section}}
				es = []domain.Evidence{ev(cfg, bs[0], 1, 1)}
			}
			r, err := Calculate(cfg, []string{"A", "B", "C"}, []Case{c}, []Outcome{{CaseID: c.CaseID, Selection: selected(cfg, len(es), es...)}})
			if err != nil {
				t.Fatal(err)
			}
			if name == "same_chunk_duplicate" {
				requireMetric(t, r.Metrics.ExecutionErrors, 1, 1, 1)
				if r.Rows[0].State != "execution_error" || r.Rows[0].RawCount != nil {
					t.Fatal("duplicate disguised as normal result")
				}
				return
			}
			requireMetric(t, r.Metrics.Precision, 1, 3, 1)
			requireMetric(t, r.Metrics.Recall, .5, 1, 1)
			wantRR := 1.
			if name == "rank_two" {
				wantRR = .5
			}
			requireMetric(t, r.Metrics.MRR, wantRR, 1, 1)
			if name == "duplicate_source_distinct_chunks" && (r.Rows[0].Documents != 2 || r.Rows[0].Evidence[1].DocumentRank != 1) {
				t.Fatal("source counted twice")
			}
			if name == "wrong_anchor" && (r.Rows[0].FirstRank != 1 || r.Rows[0].FirstAnchorRank != 0) {
				t.Fatal("semantic document relevance confused with evidence anchor")
			}
		})
	}
}

func TestIncompleteNegativeAndFactLabels(t *testing.T) {
	for _, name := range []string{"partial_positive", "insufficient_unknown", "explicit_negative", "fact_refuted_still_relevant"} {
		t.Run(name, func(t *testing.T) {
			cfg, bs := metricFixture(t)
			c := Case{CaseID: name, Query: name, Judgments: map[string]bool{}}
			switch name {
			case "partial_positive":
				c.Judgments["A"] = true
			case "insufficient_unknown":
				value := false
				c.SufficientEvidence = &value
				c.FactJudgment = "insufficient_evidence"
			case "explicit_negative":
				c.Judgments = map[string]bool{"A": false, "B": false, "C": false}
				c.Complete = true
			case "fact_refuted_still_relevant":
				c.Judgments["C"] = true
				c.FactJudgment = "refuted"
			}
			r, err := Calculate(cfg, []string{"A", "B", "C"}, []Case{c}, []Outcome{{CaseID: c.CaseID, Selection: selected(cfg, 1, ev(cfg, bs[2], 0, 1))}})
			if err != nil {
				t.Fatal(err)
			}
			if name == "explicit_negative" {
				requireMetric(t, r.Metrics.FalsePositive, 1, 1, 1)
				requireMetric(t, r.Metrics.Precision, 0, 3, 1)
			} else {
				requireMetric(t, r.Metrics.Precision, 0, 0, 0)
				requireMetric(t, r.Metrics.FalsePositive, 0, 0, 0)
			}
			if name == "insufficient_unknown" {
				if r.Rows[0].Evidence[0].Relevance != "unjudged" {
					t.Fatal("lack of sufficient evidence turned into irrelevance")
				}
				requireMetric(t, r.Metrics.LabeledRecall, 0, 0, 0)
			}
			if name == "partial_positive" {
				requireMetric(t, r.Metrics.LabeledRecall, 0, 1, 1)
				if r.Rows[0].Unjudged != 1 {
					t.Fatal("unknown result not reported")
				}
			}
			if name == "fact_refuted_still_relevant" {
				requireMetric(t, r.Metrics.HitRate, 1, 1, 1)
				requireMetric(t, r.Metrics.LabeledRecall, 1, 1, 1)
			}
		})
	}
}

func TestNoMatchAndExecutionErrorsRemainDistinct(t *testing.T) {
	cfg, bs := metricFixture(t)
	cfg.Point.MinScore = .5
	cases := []Case{caseAB("empty"), caseAB("below"), caseAB("failed")}
	out := []Outcome{{CaseID: "empty", Selection: selected(cfg, 0)}, {CaseID: "below", Selection: selected(cfg, 3)}, {CaseID: "failed", Selection: selected(cfg, 1, ev(cfg, bs[0], 0, 1)), Err: errors.New("private password error")}}
	r, err := Calculate(cfg, []string{"A", "B", "C"}, cases, out)
	if err != nil {
		t.Fatal(err)
	}
	m := r.Metrics
	requireMetric(t, m.EmptySearch, 1, 3, 3)
	requireMetric(t, m.BelowThreshold, 1, 3, 3)
	requireMetric(t, m.ExecutionErrors, 1, 3, 3)
	requireMetric(t, m.NoEvidence, 3, 3, 3)
	requireMetric(t, m.MRR, 0, 3, 3)
	requireMetric(t, m.Precision, 0, 9, 3)
	if r.ExecutionComplete || len(r.Rows[2].Evidence) != 0 || r.Rows[2].RawCount != nil || r.Rows[2].State != "execution_error" {
		t.Fatal("execution failure hidden")
	}
	first, _ := json.Marshal(r)
	again, err := Calculate(cfg, []string{"A", "B", "C"}, cases, out)
	if err != nil {
		t.Fatal(err)
	}
	second, _ := json.Marshal(again)
	if !reflect.DeepEqual(first, second) {
		t.Fatal("nondeterministic output")
	}
}
