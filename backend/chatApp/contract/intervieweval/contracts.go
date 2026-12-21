// Package intervieweval defines shared interview assessment contracts and pure
// business validation. It does not decode JSON or execute agents. Fact verdicts
// represent LLM assessments, not authoritative evidence or external citations.
package intervieweval

// DialogueTurn is a historical question and candidate answer.
type DialogueTurn struct {
	QuestionIndex int32  `json:"question_index"`
	Question      string `json:"question"`
	Answer        string `json:"answer"`
}

// AssessmentInput is the common input to quality and fact assessment.
type AssessmentInput struct {
	QuestionIndex int32          `json:"question_index"`
	Question      string         `json:"question"`
	Answer        string         `json:"answer"`
	Domain        string         `json:"domain"`
	Difficulty    string         `json:"difficulty"`
	History       []DialogueTurn `json:"history"`
}

// QualityLevel is categorical: NotApplicable is not a low-quality rating.
type QualityLevel string

const (
	QualitySufficient    QualityLevel = "sufficient"
	QualityInsufficient  QualityLevel = "insufficient"
	QualityNotApplicable QualityLevel = "not_applicable"
)

type QualityAssessment struct {
	Completeness   QualityLevel `json:"completeness"`
	Depth          QualityLevel `json:"depth"`
	Reasoning      QualityLevel `json:"reasoning"`
	Engineering    QualityLevel `json:"engineering"`
	Innovation     QualityLevel `json:"innovation"`
	Strengths      []string     `json:"strengths"`
	Deficiencies   []string     `json:"deficiencies"`
	FollowUpTopics []string     `json:"follow_up_topics"`
}

type ClaimType string

const (
	ClaimTypeDefinition  ClaimType = "definition"
	ClaimTypeFormula     ClaimType = "formula"
	ClaimTypePrinciple   ClaimType = "principle"
	ClaimTypeComplexity  ClaimType = "complexity"
	ClaimTypeAPIBehavior ClaimType = "api_behavior"
	ClaimTypeOther       ClaimType = "other"
)

type Verdict string

const (
	VerdictCorrect   Verdict = "correct"
	VerdictIncorrect Verdict = "incorrect"
	VerdictUnknown   Verdict = "unknown"
)

// Severity records a supplied classification; routing thresholds and the
// detailed meanings of E1/E2/E3 belong to a later policy stage.
type Severity string

const (
	SeverityNone Severity = "none"
	SeverityE1   Severity = "E1"
	SeverityE2   Severity = "E2"
	SeverityE3   Severity = "E3"
)

type FactCheckResult struct {
	Quote      string    `json:"quote"`
	Claim      string    `json:"claim"`
	ClaimType  ClaimType `json:"claim_type"`
	Verdict    Verdict   `json:"verdict"`
	Severity   Severity  `json:"severity"`
	Reason     string    `json:"reason"`
	Correction string    `json:"correction"`
}

type FactStatus string

const (
	FactStatusCompleted         FactStatus = "completed"
	FactStatusNoCheckableClaims FactStatus = "no_checkable_claims"
)

type FactAssessment struct {
	Status FactStatus        `json:"status"`
	Claims []FactCheckResult `json:"claims"`
}

// AnswerAssessment contains successful results from both assessment roles.
// Execution errors and partial failures are intentionally not represented here.
type AnswerAssessment struct {
	QuestionIndex int32             `json:"question_index"`
	Quality       QualityAssessment `json:"quality"`
	Fact          FactAssessment    `json:"fact"`
}
