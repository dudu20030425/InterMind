package stage56

import (
	"context"
	"errors"
	"testing"
)

type fixtureRAGJudge struct{}

func (fixtureRAGJudge) Judge(_ context.Context, input DirectRAGInput) ([]ClaimPrediction, error) {
	if len(input.SourceContexts) == 0 {
		return nil, errors.New("evidence required")
	}
	return []ClaimPrediction{{
		Quote: "claim", ClaimText: "claim", Domains: []string{"private_project"},
		Verdict: VerdictCorrect,
		Citations: []CitationPrediction{{
			EvidenceKey: input.SourceContexts[0].EvidenceKey, SemanticSupport: true,
		}},
	}}, nil
}

func TestStage56PlainRAGProtocolBindsContextWithoutV2Workflow(t *testing.T) {
	runner := PlainRAGRunner{
		Retrieve: func(context.Context, string, ClaimScope) ([]SourceContext, error) {
			return []SourceContext{{
				EvidenceKey: "source-1", Path: "cache.go", Locator: "Load", Content: "Redis GET",
				SourceHash: "hash-1", ReadbackVerified: true,
			}}, nil
		},
		Judge: fixtureRAGJudge{},
	}
	out := runner.Run(context.Background(), EvaluationCase{CaseID: "B-1", Question: "Q", CandidateAnswer: "A"})
	if out.Execution != "ok" || len(out.Claims) != 1 || len(out.Claims[0].Citations) != 1 ||
		out.Claims[0].Citations[0].Path != "cache.go" || !out.Claims[0].Citations[0].ReadbackVerified ||
		out.FollowUpStatus != "" || out.FollowUpCapability != FollowUpUnsupported ||
		out.Claims[0].Citations[0].SemanticSupportVerified {
		t.Fatalf("plain rag output=%+v", out)
	}
}

func TestStage56PlainRAGProtocolPreservesExecutionStates(t *testing.T) {
	runner := PlainRAGRunner{}
	if out := runner.Run(context.Background(), EvaluationCase{CaseID: "failed"}); out.Execution != "failed" {
		t.Fatalf("failed=%+v", out)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	runner.Retrieve = func(context.Context, string, ClaimScope) ([]SourceContext, error) { return nil, nil }
	runner.Judge = fixtureRAGJudge{}
	if out := runner.Run(ctx, EvaluationCase{CaseID: "canceled"}); out.Execution != "canceled" {
		t.Fatalf("canceled=%+v", out)
	}
}
