package factverification

// Routing contracts describe supplied plans, never execute or select methods.
// Trusted metadata must come from server components; validation is not proof of
// its provenance. All slices are caller-owned, nonnil and immutable during use.
const (
	RoutingSchemaV1        = "fact-verification-route/v1"
	RoutingPolicyV1        = "fact-verification-routing/v1"
	LatencyRoutingPolicyV1 = "fact-verification-routing/latency-180s-v1"
	LatencyRoutingPolicyV2 = "fact-verification-routing/latency-240s-v1"
	MaxRoutingRuleChecks   = MaxClaims * 2
)

type VerificationMethod string

const (
	MethodPreliminary VerificationMethod = "llm_preliminary" // Retain the existing judgment; zero new model calls.
	MethodRule        VerificationMethod = "rule"
	MethodRAG         VerificationMethod = "rag"
	MethodCodeRAG     VerificationMethod = "code_rag" // V2-only private source candidate; unsupported by V1 planning.
)

type RouteDisposition string

const (
	RoutePlanned  RouteDisposition = "planned"
	RouteExcluded RouteDisposition = "excluded"
	RouteBlocked  RouteDisposition = "blocked"
	RouteDeferred RouteDisposition = "deferred"
)

type RoutingReasonCode string

const (
	ReasonNonAssertion         RoutingReasonCode = "non_assertion"
	ReasonProjectEvidence      RoutingReasonCode = "project_evidence_unavailable"
	ReasonConditionsMissing    RoutingReasonCode = "conditions_missing"
	ReasonVersionAmbiguous     RoutingReasonCode = "version_ambiguous"
	ReasonRuleApplicable       RoutingReasonCode = "rule_applicable"
	ReasonRulePartial          RoutingReasonCode = "rule_partial_coverage"
	ReasonExternalEvidence     RoutingReasonCode = "external_evidence_required"
	ReasonKnowledgeUnavailable RoutingReasonCode = "knowledge_unavailable"
	ReasonKnowledgeNotChecked  RoutingReasonCode = "knowledge_not_checked"
	ReasonPreliminaryOnly      RoutingReasonCode = "low_risk_preliminary_only"
	ReasonConflict             RoutingReasonCode = "conflict"
	ReasonUnsupportedTopic     RoutingReasonCode = "unsupported_topic"
	ReasonBudgetExhausted      RoutingReasonCode = "budget_exhausted"
	ReasonPrivateEvidence      RoutingReasonCode = "private_evidence_required"
	ReasonMixedEvidenceMissing RoutingReasonCode = "mixed_evidence_missing"
	ReasonEvidenceScopeUnknown RoutingReasonCode = "evidence_scope_unknown"
	ReasonNotCheckable         RoutingReasonCode = "not_checkable"
)

type ClarificationCode string

const (
	ClarifyNone            ClarificationCode = "none"
	ClarifyConditions      ClarificationCode = "conditions"
	ClarifyVersion         ClarificationCode = "version"
	ClarifyNegation        ClarificationCode = "negation"
	ClarifyComparison      ClarificationCode = "comparison"
	ClarifyProjectEvidence ClarificationCode = "project_evidence"
	ClarifyTopic           ClarificationCode = "topic"
	ClarifyConflict        ClarificationCode = "conflict"
)

// Risk flags and method sets use the declaration order below, strictly increasing
// within a slice. No automatic detection, sorting, scoring or deduplication occurs.
type RiskFlag string

const (
	RiskCoreDefinition      RiskFlag = "core_definition"
	RiskCoreFormula         RiskFlag = "core_formula"
	RiskKeyPrinciple        RiskFlag = "key_principle"
	RiskComplexity          RiskFlag = "complexity"
	RiskAPIBehavior         RiskFlag = "api_behavior"
	RiskVersionSensitive    RiskFlag = "version_sensitive"
	RiskConditionsAmbiguous RiskFlag = "conditions_ambiguous"
	RiskNegationAmbiguous   RiskFlag = "negation_ambiguous"
	RiskComparisonAmbiguous RiskFlag = "comparison_ambiguous"
	RiskAbsoluteQuantifier  RiskFlag = "absolute_quantifier"
	RiskLLMIncorrect        RiskFlag = "llm_incorrect"
	RiskLLMUnknown          RiskFlag = "llm_unknown"
	RiskCategoryUnknown     RiskFlag = "category_unknown"
	RiskMethodConflict      RiskFlag = "method_conflict"
)

type RiskAssessment struct {
	EffectiveCriticality Criticality `json:"effective_criticality"`
	Flags                []RiskFlag  `json:"flags"`
	UpgradeReason        string      `json:"upgrade_reason"`
	ConflictRef          string      `json:"conflict_ref"`
}
type ConfirmationStatus string

const (
	Unconfirmed ConfirmationStatus = "unconfirmed"
	Confirmed   ConfirmationStatus = "confirmed"
)

// Unconfirmed values are absent here. LLM candidates stay in AtomicClaim and
// must not be silently promoted into these trusted fields.
type TrustedText struct {
	Status ConfirmationStatus `json:"status"`
	Text   string             `json:"text"`
}
type TrustedPrerequisites struct {
	Status ConfirmationStatus `json:"status"`
	Texts  []string           `json:"texts"` // Confirmed [] explicitly means no prerequisites needed.
}
type TrustedTopicContext struct {
	SnapshotID    string               `json:"snapshot_id"`
	SourceRef     string               `json:"source_ref"`
	Topic         TrustedText          `json:"topic"`
	Variant       TrustedText          `json:"variant"`
	Version       TrustedText          `json:"version"`
	Prerequisites TrustedPrerequisites `json:"prerequisites"`
}
type RuleApplicabilityStatus string

const (
	RuleNotChecked    RuleApplicabilityStatus = "not_checked"
	RuleApplicable    RuleApplicabilityStatus = "applicable"
	RuleNotApplicable RuleApplicabilityStatus = "not_applicable"
	RuleAmbiguous     RuleApplicabilityStatus = "ambiguous"
)

type RuleCoverage string

const (
	CoverageNone    RuleCoverage = "none"
	CoveragePartial RuleCoverage = "partial"
	CoverageFull    RuleCoverage = "full"
)

type PrerequisiteStatus string

const (
	PrerequisitesNotChecked   PrerequisiteStatus = "not_checked"
	PrerequisitesSatisfied    PrerequisiteStatus = "satisfied"
	PrerequisitesNotSatisfied PrerequisiteStatus = "not_satisfied"
	PrerequisitesAmbiguous    PrerequisiteStatus = "ambiguous"
)

type RuleCheckError string

const (
	RuleCheckOK     RuleCheckError = "none"
	RuleCheckFailed RuleCheckError = "check_failed"
)

type RuleReference struct {
	RuleID      string `json:"rule_id"`
	RuleVersion string `json:"rule_version"`
}

// Applicability is supplied by a trusted checker, not by the extraction model.
// CheckError is separate: failed checks use not_checked, never not_applicable.
type RuleApplicability struct {
	Rule          RuleReference           `json:"rule"`
	ClaimID       string                  `json:"claim_id"`
	Status        RuleApplicabilityStatus `json:"status"`
	Prerequisites PrerequisiteStatus      `json:"prerequisites"`
	Coverage      RuleCoverage            `json:"coverage"`
	CheckError    RuleCheckError          `json:"check_error"`
	CheckRef      string                  `json:"check_ref"`
}
type RuleCatalogView struct {
	SnapshotID string              `json:"snapshot_id"`
	Checks     []RuleApplicability `json:"checks"`
}
type KnowledgeAvailabilityStatus string

const (
	KnowledgeNotChecked  KnowledgeAvailabilityStatus = "not_checked"
	KnowledgeAvailable   KnowledgeAvailabilityStatus = "available"
	KnowledgeUnavailable KnowledgeAvailabilityStatus = "unavailable"
	KnowledgeCheckFailed KnowledgeAvailabilityStatus = "check_failed"
)

// SnapshotRef is an opaque trusted availability-check reference, not a fabricated
// GenerationID, evidence citation, physical collection, query or retrieval policy.
type PublicKnowledgeAvailability struct {
	Status      KnowledgeAvailabilityStatus `json:"status"`
	SnapshotRef string                      `json:"snapshot_ref"`
}
type TrustedConflict struct {
	ClaimID   string `json:"claim_id"`
	SourceRef string `json:"source_ref"` // Supplied by a future trusted recheck, not by LLM confidence.
}

// All durations are integer milliseconds, including their JSON representation.
// V1 permits tightening these conservative ceilings; raising them needs a new
// policy version. Candidate capacity is the existing MaxClaims, not a new limit.
type PolicyBudget struct {
	MaxFurtherFacts           int `json:"max_further_facts"`
	MaxRuleCalls              int `json:"max_rule_calls"`
	MaxRulesPerClaim          int `json:"max_rules_per_claim"`
	MaxSelectCalls            int `json:"max_select_calls"`
	MaxFollowupSelects        int `json:"max_followup_selects"`
	MaxSelectsPerClaim        int `json:"max_selects_per_claim"`
	MaxLLMCalls               int `json:"max_llm_calls"`
	MaxExtractionCalls        int `json:"max_extraction_calls"`
	MaxEvidenceBatches        int `json:"max_evidence_batches"`
	MaxClaimsPerBatch         int `json:"max_claims_per_batch"`
	TotalMS                   int `json:"total_ms"`
	ExtractionMS              int `json:"extraction_ms"`
	SelectMS                  int `json:"select_ms"`
	EvidenceBatchMS           int `json:"evidence_batch_ms"`
	ConcurrentSelects         int `json:"concurrent_selects"`
	ConcurrentEvidenceBatches int `json:"concurrent_evidence_batches"`
}
type PolicySnapshot struct {
	Version string       `json:"version"`
	Budget  PolicyBudget `json:"budget"` // Full config is part of snapshot equality, not Version alone.
}

func DefaultRoutingPolicy() PolicySnapshot {
	return PolicySnapshot{Version: LatencyRoutingPolicyV2, Budget: PolicyBudget{
		MaxFurtherFacts: 6, MaxRuleCalls: 6, MaxRulesPerClaim: 1, MaxSelectCalls: 4, MaxFollowupSelects: 2, MaxSelectsPerClaim: 2,
		MaxLLMCalls: 3, MaxExtractionCalls: 1, MaxEvidenceBatches: 2, MaxClaimsPerBatch: 3,
		TotalMS: 240000, ExtractionMS: 120000, SelectMS: 60000, EvidenceBatchMS: 90000, ConcurrentSelects: 2, ConcurrentEvidenceBatches: 1,
	}}
}

// Charged means the union of spent attempts (including failed ones) and active
// reservations, counted once. This is caller-supplied snapshot DATA, not a ledger,
// counter, reservation token or atomic allocator implemented by this package.
type FactBudgetCharge struct {
	ClaimID         string `json:"claim_id"`
	RuleCalls       int    `json:"rule_calls"`
	SelectCalls     int    `json:"select_calls"`
	FollowupSelects int    `json:"followup_selects"`
}
type BudgetSnapshot struct {
	Facts                  []FactBudgetCharge `json:"facts"` // Distinct charged ClaimIDs; one fact even if Rule AND RAG.
	ChargedExtractionCalls int                `json:"charged_extraction_calls"`
	ChargedEvidenceBatches int                `json:"charged_evidence_batches"`
	ChargedLLMCalls        int                `json:"charged_llm_calls"`
	RemainingMS            int                `json:"remaining_ms"`
}

// FactUnits is 1 only for a previously uncharged externally checked fact.
// All counts are pending logical attempts, not committed/spent reservations.
// SelectCalls already includes FollowupSelects. Preliminary retention costs 0.
type BudgetDemand struct {
	FactUnits       int `json:"fact_units"`
	RuleCalls       int `json:"rule_calls"`
	SelectCalls     int `json:"select_calls"`
	FollowupSelects int `json:"followup_selects"`
}
type EvidenceBatchDemand struct {
	BatchID  string   `json:"batch_id"`
	ClaimIDs []string `json:"claim_ids"` // One logical LLM call per batch, not per listed fact.
}
type RoutingContext struct {
	Policy    PolicySnapshot              `json:"policy"`
	Topic     TrustedTopicContext         `json:"topic"`
	Rules     RuleCatalogView             `json:"rules"`
	Knowledge PublicKnowledgeAvailability `json:"knowledge"`
	Budget    BudgetSnapshot              `json:"budget"`
	Conflicts []TrustedConflict           `json:"conflicts"`
}

// The complete Extraction retains AtomicClaim AND PreliminaryLLM. ContentHash
// must be recomputed using a trusted raw answer, including for empty extraction.
type VerificationRouteRequest struct {
	SchemaVersion         string             `json:"schema_version"`
	Extraction            ExtractionEnvelope `json:"extraction"`
	ExtractionContentHash string             `json:"extraction_content_hash"`
	Context               RoutingContext     `json:"context"`
}
type ClaimRoutePlan struct {
	ClaimID         string               `json:"claim_id"`
	Ordinal         int                  `json:"ordinal"`
	Priority        int                  `json:"priority"` // Independent of Ordinal; ties may later use Ordinal, without reordering source.
	Risk            RiskAssessment       `json:"risk"`
	Disposition     RouteDisposition     `json:"disposition"`
	Reason          RoutingReasonCode    `json:"reason"`
	RequiredMethods []VerificationMethod `json:"required_methods"`
	OptionalMethods []VerificationMethod `json:"optional_methods"`
	Rules           []RuleReference      `json:"rules"`
	RuleCoverage    RuleCoverage         `json:"rule_coverage"`
	QueryPlanKey    string               `json:"query_plan_key"` // Opaque template KEY; not executable query text.
	Clarification   ClarificationCode    `json:"clarification"`
	Demand          BudgetDemand         `json:"demand"`
}

// No final verdict, method result or "all facts verified" flag exists here.
// The source coverage declaration is retained byte-for-byte, including incomplete.
type RoutePlan struct {
	SchemaVersion         string                `json:"schema_version"`
	InputRef              InputRef              `json:"input_ref"`
	ExtractionContentHash string                `json:"extraction_content_hash"`
	ExtractionCoverage    ExtractionCoverage    `json:"extraction_coverage"`
	Context               RoutingContext        `json:"context"`
	Claims                []ClaimRoutePlan      `json:"claims"` // Exactly source order, including blocked/excluded/deferred.
	EvidenceBatches       []EvidenceBatchDemand `json:"evidence_batches"`
}
