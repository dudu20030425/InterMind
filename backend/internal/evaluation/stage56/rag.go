package stage56

import (
	"context"
	"errors"
)

// SourceContext is the only evidence shape returned by the evaluation-only
// plain RAG retriever. It contains no gold verdict or expected evidence label.
type SourceContext struct {
	EvidenceKey      string
	Path             string
	Locator          string
	Content          string
	SourceHash       string
	ReadbackVerified bool
}

type DirectRAGInput struct {
	Question       string
	Answer         string
	SourceContexts []SourceContext
}

// DirectRAGJudge is intentionally smaller than the production V2 pipeline:
// it receives only the question, answer and retrieved source context.
type DirectRAGJudge interface {
	Judge(context.Context, DirectRAGInput) ([]ClaimPrediction, error)
}

type RetrieveFunc func(context.Context, string, ClaimScope) ([]SourceContext, error)

// PlainRAGRunner is an evaluation-only Group B adapter. It does not perform
// domain scheduling, shared-ledger reservation, joint fusion, association,
// FSM transitions or question generation.
type PlainRAGRunner struct {
	Retrieve RetrieveFunc
	Judge    DirectRAGJudge
}

func (r PlainRAGRunner) Run(ctx context.Context, item EvaluationCase) Prediction {
	out := Prediction{
		CaseID: item.CaseID, Claims: []ClaimPrediction{},
		FollowUpStatus: "", FollowUpCapability: FollowUpUnsupported,
		Execution: ExecutionOK,
	}
	if ctx == nil || r.Retrieve == nil || r.Judge == nil {
		out.Execution = ExecutionFailed
		return out
	}
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.Canceled) {
			out.Execution = ExecutionCanceled
		} else {
			out.Execution = ExecutionFailed
		}
		return out
	}
	contexts, err := r.Retrieve(ctx, item.Question+"\n"+item.CandidateAnswer, "")
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			out.Execution = ExecutionCanceled
		} else {
			out.Execution = ExecutionFailed
		}
		return out
	}
	claims, err := r.Judge.Judge(ctx, DirectRAGInput{
		Question: item.Question, Answer: item.CandidateAnswer,
		SourceContexts: contexts,
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			out.Execution = ExecutionCanceled
		} else {
			out.Execution = ExecutionFailed
		}
		return out
	}
	byKey := map[string]SourceContext{}
	for _, source := range contexts {
		byKey[source.EvidenceKey] = source
	}
	for _, claim := range claims {
		for i := range claim.Citations {
			if source, ok := byKey[claim.Citations[i].EvidenceKey]; ok {
				claim.Citations[i].Path = source.Path
				claim.Citations[i].Locator = source.Locator
				claim.Citations[i].SourceHash = source.SourceHash
				claim.Citations[i].ReadbackVerified = source.ReadbackVerified
				claim.Citations[i].BindingStatus = "verified_from_source_context"
			} else {
				claim.Citations[i].Path = ""
				claim.Citations[i].Locator = ""
				claim.Citations[i].SourceHash = ""
				claim.Citations[i].ReadbackVerified = false
				claim.Citations[i].BindingStatus = "unbound"
			}
			claim.Citations[i].SemanticSupportVerified = false
		}
		out.Claims = append(out.Claims, claim)
	}
	return out
}
