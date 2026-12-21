package coderag

import "testing"

func TestIntentAndBudget(t *testing.T) {
	r := CodeSearchRequest{QueryID: "q1", Purpose: Question, Objective: "inspect cancellation", SemanticQuery: "context", Budget: DefaultSearchBudget(), RequiredEvidence: []EvidenceRole{Implementation, Condition, Test}}
	if r.Validate() != nil {
		t.Fatal("valid question")
	}
	r.Purpose = Verification
	r.Claim = "cancellation stops pending work"
	if r.Validate() != nil {
		t.Fatal("valid claim")
	}
	for _, mutate := range []func(*CodeSearchRequest){func(r *CodeSearchRequest) { r.Budget.VectorHits = 13 }, func(r *CodeSearchRequest) { r.Budget.SourceBytes = 16385 }, func(r *CodeSearchRequest) { r.Claim = "" }, func(r *CodeSearchRequest) { r.RequiredEvidence = []EvidenceRole{"unknown"} }, func(r *CodeSearchRequest) { r.Symbols = []SymbolHint{{File: "a.go"}} }} {
		bad := r
		mutate(&bad)
		if bad.Validate() == nil {
			t.Fatal("accepted invalid intent")
		}
	}
}
