package fact

import (
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"slices"
)

func cloneRuleExecution(r RuleExecutionResult) RuleExecutionResult {
	if r.Result != nil {
		v := r.Result.Clone()
		r.Result = &v
	}
	return r
}
func cloneBatchExecution(r BatchExecutionResult) BatchExecutionResult {
	r.Results = slices.Clone(r.Results)
	for i := range r.Results {
		r.Results[i] = cloneRAGClaimResult(r.Results[i])
	}
	return r
}

// VerificationEnvelope is an owned read-only round snapshot. Batches retain the
// original validated citations; MethodResults refer to them by CitationID.
// No wire codec or persistence semantics are introduced in this stage.
type VerificationEnvelope struct {
	SchemaVersion                                                  string
	InputRef                                                       fv.InputRef
	ExtractionContentHash, ExtractionVersion, ModelDeclaredProfile string
	ExtractionStatus                                               string
	Coverage                                                       fv.ExtractionCoverage
	Claims                                                         []fv.ClaimVerification
	Plan                                                           fv.RoutePlan
	Budget                                                         fv.BudgetSnapshot
	BudgetRevision                                                 uint64
	Tasks                                                          []VerificationTask
	RuleResults                                                    []RuleExecutionResult
	Batches                                                        []BatchExecutionResult
	GenerationSnapshots                                            []RAGGenerationSnapshot
}
