package interviewworkflow

import (
	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"context"
)

// Explicit opt-in; generate still independently reruns the original Router.
// The context must come from the trusted verification/association builder.
func (p *PythonInterviewer) GenerateVerified(ctx context.Context, r strategy.Request, d strategy.Decision, v *fv.VerificationContext) (interviewnext.Question, error) {
	return p.generate(ctx, r, d, nil, v)
}

// Hybrid routing is independently versioned and replayed against persisted eligibility.
func (p *PythonInterviewer) GenerateHybrid(ctx context.Context, r strategy.Request, d strategy.Decision, v *fv.VerificationContext, eligible []int) (interviewnext.Question, error) {
	return p.generatePolicy(ctx, r, d, nil, v, eligible, true)
}
