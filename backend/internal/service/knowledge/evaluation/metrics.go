package evaluation

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/indexing"
	"context"
	"errors"
	"sort"
)

type MeasureConfig struct {
	Scope         domain.KnowledgeScope     `json:"scope"`
	Profile       indexing.EmbeddingProfile `json:"declared_embedding_profile"`
	PolicyVersion string                    `json:"policy_version"`
	Point         Point                     `json:"parameters"`
}

// Outcome is calculation input, not a retrieval/authorization interface.
// Experiment obtains these only by invoking the real EvidenceSelector.Select.
type Outcome struct {
	CaseID    string
	Selection indexing.EvidenceSelectionResult
	Err       error
}
type EvidenceRow struct {
	SourceID     string         `json:"source_id"`
	ChunkID      domain.ChunkID `json:"chunk_id"`
	Section      string         `json:"section"`
	Score        float64        `json:"score"`
	ChunkRank    int            `json:"selected_chunk_rank"`
	DocumentRank int            `json:"deduplicated_document_rank"`
	Relevance    string         `json:"semantic_relevance"`
	AnchorMatch  bool           `json:"section_anchor_match"`
}
type QueryRow struct {
	CaseID          string        `json:"case_id"`
	TopK            int           `json:"top_k"`
	MinScore        float64       `json:"min_score"`
	RawCount        *int          `json:"raw_candidate_count"`
	KeptCount       *int          `json:"kept_evidence_count"`
	Documents       int           `json:"unique_returned_sources"`
	Evidence        []EvidenceRow `json:"evidence"`
	MatchedSources  []string      `json:"matched_labeled_sources"`
	LabeledRelevant int           `json:"labeled_relevant_source_count"`
	FirstRank       int           `json:"first_labeled_relevant_document_rank"`
	FirstAnchorRank int           `json:"first_matching_anchor_chunk_rank"`
	Unjudged        int           `json:"unjudged_returned_sources"`
	CompleteLabels  bool          `json:"semantic_judgments_complete"`
	State           string        `json:"state"`
	ErrorKind       string        `json:"execution_error"`
}
type Exclusion struct {
	Reason string `json:"reason"`
	Cases  int    `json:"cases"`
}
type Metric struct {
	Numerator     float64     `json:"numerator"`
	Denominator   int         `json:"denominator"`
	Value         *float64    `json:"value"`
	EligibleCases int         `json:"eligible_cases"`
	ExcludedCases int         `json:"excluded_cases"`
	Exclusions    []Exclusion `json:"exclusions"`
	Definition    string      `json:"definition"`
}
type Metrics struct {
	HitRate         Metric `json:"hit_rate_at_k_on_labeled_positive_queries"`
	Precision       Metric `json:"precision_at_k_complete_judgments_only"`
	Recall          Metric `json:"macro_recall_at_k_complete_judgments_only"`
	MRR             Metric `json:"mrr_at_k_complete_positive_queries_only"`
	LabeledRecall   Metric `json:"macro_recall_of_labeled_sources_at_k"`
	LabeledMRR      Metric `json:"mrr_of_labeled_sources_at_k"`
	EmptySearch     Metric `json:"empty_search_rate"`
	BelowThreshold  Metric `json:"below_threshold_rate"`
	ExecutionErrors Metric `json:"execution_error_rate"`
	NoEvidence      Metric `json:"no_evidence_returned_rate_including_errors"`
	FalsePositive   Metric `json:"false_positive_query_rate_confirmed_negative_queries_only"`
}
type PointReport struct {
	Config            MeasureConfig `json:"configuration"`
	Rows              []QueryRow    `json:"queries"`
	Metrics           Metrics       `json:"metrics"`
	ExecutionComplete bool          `json:"execution_complete"`
	JudgmentsComplete bool          `json:"semantic_judgments_complete"`
	RankingUnit       string        `json:"ranking_unit"`
	ErrorConvention   string        `json:"execution_error_convention"`
}

func executionKind(err error) string {
	if errors.Is(err, context.Canceled) {
		return "context_canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline_exceeded"
	}
	return "retrieval_error"
}

func queryRow(cfg MeasureConfig, catalog map[string]bool, c Case, o Outcome) QueryRow {
	r := QueryRow{CaseID: c.CaseID, TopK: cfg.Point.TopK, MinScore: cfg.Point.MinScore, Evidence: []EvidenceRow{}, MatchedSources: []string{}, CompleteLabels: c.Complete}
	for _, positive := range c.Judgments {
		if positive {
			r.LabeledRelevant++
		}
	}
	fail := func(kind string) QueryRow { r.State = "execution_error"; r.ErrorKind = kind; return r }
	if o.Err != nil {
		return fail(executionKind(o.Err))
	}
	req := domain.RetrievalRequest{Query: c.Query, Scope: cfg.Scope, TopK: cfg.Point.TopK}
	s := o.Selection.Summary
	result := o.Selection.Result
	if result.ValidateFor(req) != nil || s.PolicyVersion != cfg.PolicyVersion || s.MinScore != cfg.Point.MinScore || s.RawCount < 0 || s.RawCount > cfg.Point.TopK || s.KeptCount != len(result.Evidence) || s.KeptCount > s.RawCount || s.BelowThresholdCount != s.RawCount-s.KeptCount {
		return fail("invalid_result")
	}
	if s.KeptCount > 0 {
		if s.Reason != indexing.EvidenceAccepted {
			return fail("invalid_result")
		}
	} else if s.RawCount == 0 {
		if s.Reason != indexing.EvidenceEmptySearch {
			return fail("invalid_result")
		}
	} else if s.Reason != indexing.EvidenceBelowThreshold {
		return fail("invalid_result")
	}
	docRanks := map[string]int{}
	hits := map[string]bool{}
	// Validate the entire selection before producing any successful trace.
	for i, e := range result.Evidence {
		if !catalog[e.Source.SourceID] || e.EmbeddingModel != cfg.Profile.Model || e.EmbeddingRevision != cfg.Profile.ModelRevision || e.Metric != cfg.Profile.Metric || *e.Score < cfg.Point.MinScore {
			return fail("invalid_result")
		}
		if i > 0 {
			prev := result.Evidence[i-1]
			if *prev.Score < *e.Score || *prev.Score == *e.Score && prev.Chunk.ChunkID > e.Chunk.ChunkID {
				return fail("invalid_result")
			}
		}
	}
	for i, e := range result.Evidence {
		id := e.Source.SourceID
		rank, seen := docRanks[id]
		if !seen {
			rank = len(docRanks) + 1
			docRanks[id] = rank
			if _, judged := c.Judgments[id]; !judged {
				r.Unjudged++
			}
		}
		relevance := "unjudged"
		if positive, ok := c.Judgments[id]; ok {
			relevance = "non_relevant"
			if positive {
				relevance = "relevant"
				hits[id] = true
				if r.FirstRank == 0 {
					r.FirstRank = rank
				}
			}
		}
		anchor := false
		for _, section := range c.Anchors[id] {
			if sectionMatch(e.Chunk.Locator.Section, section) {
				anchor = true
				break
			}
		}
		if anchor && r.FirstAnchorRank == 0 {
			r.FirstAnchorRank = i + 1
		}
		r.Evidence = append(r.Evidence, EvidenceRow{id, e.Chunk.ChunkID, e.Chunk.Locator.Section, *e.Score, i + 1, rank, relevance, anchor})
	}
	for id := range hits {
		r.MatchedSources = append(r.MatchedSources, id)
	}
	sort.Strings(r.MatchedSources)
	r.Documents = len(docRanks)
	raw, kept := s.RawCount, s.KeptCount
	r.RawCount = &raw
	r.KeptCount = &kept
	r.State = string(s.Reason)
	return r
}

func metric(n float64, d, eligible, total int, reasons map[string]int, definition string) Metric {
	m := Metric{Numerator: n, Denominator: d, EligibleCases: eligible, ExcludedCases: total - eligible, Exclusions: []Exclusion{}, Definition: definition}
	if d > 0 {
		v := n / float64(d)
		m.Value = &v
	}
	var keys []string
	for key := range reasons {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		m.Exclusions = append(m.Exclusions, Exclusion{key, reasons[key]})
	}
	return m
}

// Calculate uses document-level relevance from the archive. Distinct chunks
// of one source are counted once at their first occurrence, within the fetched
// TopK chunk budget. Fixed-K precision never changes its denominator to the
// number returned. Anchors are a separate evidence-location observation.
func Calculate(cfg MeasureConfig, catalog []string, cases []Case, outcomes []Outcome) (PointReport, error) {
	if cfg.Point.validate(cfg.Scope) != nil || cfg.Profile.Validate() != nil || !text(cfg.PolicyVersion, 128) || len(cases) == 0 || len(cases) > 128 || len(outcomes) != len(cases) {
		return PointReport{}, ErrParameters
	}
	known, err := catalogSet(catalog)
	if err != nil {
		return PointReport{}, err
	}
	seen := map[string]bool{}
	for _, c := range cases {
		if validateCase(c, known) != nil || seen[c.CaseID] {
			return PointReport{}, ErrDataset
		}
		seen[c.CaseID] = true
	}
	r := PointReport{Config: cfg, Rows: []QueryRow{}, ExecutionComplete: true, JudgmentsComplete: true, RankingUnit: "unique SourceID by first selected occurrence inside TopK fetched chunks; no extra retrieval to fill document slots", ErrorConvention: "execution failures remain errors; contribute zero to positive-query end-to-end hit/recall/MRR and complete-label precision; negative-query false-positive rate excludes errors explicitly"}
	for i, c := range cases {
		if outcomes[i].CaseID != c.CaseID {
			return PointReport{}, ErrDataset
		}
		row := queryRow(cfg, known, c, outcomes[i])
		r.Rows = append(r.Rows, row)
		r.ExecutionComplete = r.ExecutionComplete && row.ErrorKind == ""
		r.JudgmentsComplete = r.JudgmentsComplete && c.Complete
	}
	total := len(r.Rows)
	positive, completePos, completeAll, negatives := 0, 0, 0, 0
	hits, precisionHits, recallSum, rrSum, knownRecall, knownRR := 0., 0., 0., 0., 0., 0.
	empty, below, failed, noEvidence, falsePositive := 0., 0., 0., 0., 0.
	positiveReasons, completeReasons, recallReasons, negativeReasons := map[string]int{}, map[string]int{}, map[string]int{}, map[string]int{}
	for _, row := range r.Rows {
		if row.ErrorKind != "" {
			failed++
		}
		if len(row.Evidence) == 0 {
			noEvidence++
		}
		if row.State == string(indexing.EvidenceEmptySearch) {
			empty++
		}
		if row.State == string(indexing.EvidenceBelowThreshold) {
			below++
		}
		hit := float64(len(row.MatchedSources))
		rr := 0.
		if row.FirstRank > 0 {
			rr = 1 / float64(row.FirstRank)
		}
		if row.LabeledRelevant > 0 {
			positive++
			if hit > 0 {
				hits++
			}
			knownRecall += hit / float64(row.LabeledRelevant)
			knownRR += rr
		} else {
			positiveReasons["no_labeled_positive_sources_not_proof_of_no_relevance"]++
		}
		if row.CompleteLabels {
			completeAll++
			precisionHits += hit
		} else {
			completeReasons["semantic_relevance_judgments_incomplete"]++
		}
		if row.CompleteLabels && row.LabeledRelevant > 0 {
			completePos++
			recallSum += hit / float64(row.LabeledRelevant)
			rrSum += rr
		} else if !row.CompleteLabels {
			recallReasons["semantic_relevance_judgments_incomplete"]++
		} else {
			recallReasons["no_relevant_sources_for_recall_denominator"]++
		}
		if !row.CompleteLabels {
			negativeReasons["absence_of_relevant_sources_not_established"]++
		} else if row.LabeledRelevant > 0 {
			negativeReasons["query_has_relevant_sources"]++
		} else if row.ErrorKind != "" {
			negativeReasons["execution_error_cannot_assess_false_recall"]++
		} else {
			negatives++
			if len(row.Evidence) > 0 {
				falsePositive++
			}
		}
	}
	m := Metrics{}
	m.HitRate = metric(hits, positive, positive, total, positiveReasons, "queries hitting at least one explicitly relevant source / queries with labeled positive sources; errors contribute zero")
	m.Precision = metric(precisionHits, cfg.Point.TopK*completeAll, completeAll, total, completeReasons, "sum of unique relevant sources / (fixed K * completely judged queries), including short returns and error-as-zero")
	m.Recall = metric(recallSum, completePos, completePos, total, recallReasons, "macro mean of per-query matched/total relevant sources; only exhaustive positive judgments")
	m.MRR = metric(rrSum, completePos, completePos, total, recallReasons, "mean reciprocal first relevant distinct-source rank over completely judged positive queries; miss/error=0")
	m.LabeledRecall = metric(knownRecall, positive, positive, total, positiveReasons, "macro recall relative to explicitly labeled positive sources; not standard recall when judgments are partial")
	m.LabeledMRR = metric(knownRR, positive, positive, total, positiveReasons, "MRR relative to labeled positive sources; unjudged earlier sources may be relevant, so this is a limited estimate")
	m.EmptySearch = metric(empty, total, total, total, nil, "empty_search / all scheduled queries; errors are not no_match")
	m.BelowThreshold = metric(below, total, total, total, nil, "below_threshold / all scheduled queries")
	m.ExecutionErrors = metric(failed, total, total, total, nil, "execution errors / all scheduled queries; none silently omitted")
	m.NoEvidence = metric(noEvidence, total, total, total, nil, "queries returning no evidence including execution failures / all scheduled queries")
	m.FalsePositive = metric(falsePositive, negatives, negatives, total, negativeReasons, "successful fully judged zero-relevance queries returning evidence / successful fully judged zero-relevance queries; errors excluded explicitly")
	r.Metrics = m
	return r, nil
}
