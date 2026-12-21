package factverification

import ie "ai-eino-interview-agent/chatApp/contract/intervieweval"

const FusionV1 = "fact-fusion/v1"

type FinalizationStatus string

const (
	Finalized            FinalizationStatus = "finalized"
	DeferredBudget       FinalizationStatus = "deferred_budget"
	PlannedSkip          FinalizationStatus = "planned_skip"
	RiskBlocked          FinalizationStatus = "risk_blocked"
	FinalizationFailed   FinalizationStatus = "failed"
	FinalizationCanceled FinalizationStatus = "canceled"
	Pending              FinalizationStatus = "pending"
)

// MethodResult is diagnostic data produced from authorized, published results.
// It is not an evidence admission API. Raw rule/citation payloads remain in the
// service envelope, using existing contracts rather than another evidence store.
type MethodResult struct {
	Method                                         VerificationMethod
	ExecutionStatus                                string
	Applicability                                  RuleApplicabilityStatus
	Relation                                       string
	Coverage                                       RuleCoverage
	ReservationID, TaskID, CheckRef, PolicyVersion string
	Rule                                           RuleReference
	Reason, ExpectedForm                           string
	CitationIDs                                    []string
}

type ClaimVerification struct {
	AtomicClaim                                      AtomicClaim
	PreliminaryLLM                                   PreliminaryLLM
	MethodResults                                    []MethodResult
	FinalVerdict                                     ie.Verdict
	FinalizationStatus                               FinalizationStatus
	DecisionBasis                                    string
	Severity                                         ie.Severity
	Reason, Correction                               string
	CitationIDs, UncertaintyCodes, OperationalErrors []string
}
