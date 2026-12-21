package factverification

const (
	JointSemanticProtocolV2 = "fact-joint-semantic/v2"
	FusionV2                = "fact-fusion/v2"
)

type CorrectionSupportStatus string

const (
	CorrectionSupportNotNeeded   CorrectionSupportStatus = "not_needed"
	CorrectionSupportSupported   CorrectionSupportStatus = "supported"
	CorrectionSupportUnavailable CorrectionSupportStatus = "unavailable"
)

type JointEvidenceInputV2 struct {
	Protocol string              `json:"protocol"`
	Claims   []JointClaimInputV2 `json:"claims"`
}

// JointClaimInputV2 is model data. The server owns all identities and keeps
// raw authorized evidence separately for citation binding.
type JointClaimInputV2 struct {
	ClaimID         string              `json:"claim_id"`
	ClaimText       string              `json:"claim_text"`
	Quotes          []string            `json:"quotes"`
	Negation        Negation            `json:"negation"`
	Conditions      Conditions          `json:"conditions"`
	VersionContext  VersionContext      `json:"version_context"`
	Quantifier      string              `json:"quantifier"`
	Formula         string              `json:"formula"`
	Comparison      string              `json:"comparison"`
	Candidates      CandidateSemantics  `json:"candidates"`
	RequiredDomains []EvidenceDomain    `json:"required_domains"`
	RuleSignals     []JointRuleInputV2  `json:"rule_signals"`
	Evidence        []JointEvidenceItem `json:"evidence"`
	Gaps            []string            `json:"gaps"`
}

type JointRuleInputV2 struct {
	Rule         RuleReference `json:"rule"`
	Relation     string        `json:"relation"`
	Coverage     RuleCoverage  `json:"coverage"`
	ExpectedForm string        `json:"expected_form"`
	Reason       string        `json:"reason"`
}

type JointEvidenceItem struct {
	CitationID string         `json:"citation_id"`
	EvidenceID string         `json:"evidence_id"`
	Domain     EvidenceDomain `json:"evidence_domain"`
	Content    string         `json:"content"`
	Roles      []string       `json:"evidence_roles"`
}

type SemanticCoverageV2 string

const (
	SemanticCoverageFull    SemanticCoverageV2 = "full"
	SemanticCoveragePartial SemanticCoverageV2 = "partial"
	SemanticCoverageNone    SemanticCoverageV2 = "none"
)

type JointSemanticDraftV2 struct {
	Results []JointClaimResultDraftV2 `json:"results"`
}

type JointClaimResultDraftV2 struct {
	ClaimID            string                     `json:"claim_id"`
	DomainResults      []JointDomainResultDraftV2 `json:"domain_results"`
	OverallRelation    string                     `json:"overall_relation"`
	OverallReason      string                     `json:"overall_reason"`
	NecessaryPremise   string                     `json:"necessary_premise"`
	RefutedProposition string                     `json:"refuted_proposition"`
	NecessityBasis     string                     `json:"necessity_basis"`
	CorrectionText     string                     `json:"correction_text"`
	CorrectionRefs     []string                   `json:"correction_evidence_refs"`
	CorrectionStatus   CorrectionSupportStatus    `json:"correction_support_status"`
	Unresolved         []string                   `json:"unresolved"`
}

type JointDomainResultDraftV2 struct {
	Domain    EvidenceDomain         `json:"evidence_domain"`
	Relation  string                 `json:"relation"`
	Coverage  SemanticCoverageV2     `json:"coverage"`
	Citations []JointCitationDraftV2 `json:"citations"`
	Reason    string                 `json:"reason"`
}

type JointCitationDraftV2 struct {
	CitationID string `json:"citation_id"`
	Quote      string `json:"quote"`
}
