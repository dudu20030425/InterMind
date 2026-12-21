package stage46

type Ratio struct {
	Numerator   int      `json:"numerator"`
	Denominator int      `json:"denominator"`
	Percent     *float64 `json:"percent"`
	Status      string   `json:"status"`
}

func NewRatio(numerator, denominator int) Ratio {
	if denominator == 0 {
		return Ratio{Numerator: numerator, Denominator: 0, Status: "N/A"}
	}
	value := float64(numerator) * 100 / float64(denominator)
	return Ratio{Numerator: numerator, Denominator: denominator, Percent: &value, Status: "measured"}
}

type CohortStats struct {
	GroupID                    string `json:"group_id"`
	NormalOpportunities        int    `json:"normal_opportunities"`
	ValidGenerated             int    `json:"valid_generated"`
	ValidPublished             int    `json:"valid_published"`
	GenerationFailures         int    `json:"generation_failures"`
	Rewrites                   int    `json:"rewrites"`
	Degraded                   int    `json:"degraded"`
	ProjectOpportunities       int    `json:"project_opportunities"`
	GenericProjectQuestions    int    `json:"generic_project_questions"`
	TrivialCodeMemoryQuestions int    `json:"trivial_code_memory_questions"`
	ProjectEvidenceUsed        int    `json:"project_evidence_used"`
	ProjectEvidenceUnused      int    `json:"project_evidence_unused"`
	InvalidDuplicate           int    `json:"invalid_duplicate"`
}

type CohortMetrics struct {
	GroupID               string `json:"group_id"`
	ValidGenerationRate   Ratio  `json:"valid_generation_rate"`
	ValidPublicationRate  Ratio  `json:"valid_publication_rate"`
	GenerationFailureRate Ratio  `json:"generation_failure_rate"`
	RewriteRate           Ratio  `json:"rewrite_rate"`
	DegradationRate       Ratio  `json:"degradation_rate"`
	TDR                   Ratio  `json:"TDR"`
	GQR                   Ratio  `json:"GQR"`
}

func Calculate(stats CohortStats) CohortMetrics {
	return CohortMetrics{
		GroupID:               stats.GroupID,
		ValidGenerationRate:   NewRatio(stats.ValidGenerated, stats.NormalOpportunities),
		ValidPublicationRate:  NewRatio(stats.ValidPublished, stats.NormalOpportunities),
		GenerationFailureRate: NewRatio(stats.GenerationFailures, stats.NormalOpportunities),
		RewriteRate:           NewRatio(stats.Rewrites, stats.NormalOpportunities),
		DegradationRate:       NewRatio(stats.Degraded, stats.NormalOpportunities),
		TDR:                   NewRatio(stats.TrivialCodeMemoryQuestions, stats.ValidPublished),
		GQR:                   NewRatio(stats.GenericProjectQuestions, stats.ProjectOpportunities),
	}
}
