package factverification

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	fact "ai-eino-interview-agent/chatApp/agent_service/fact"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	d "ai-eino-interview-agent/internal/domain/coderag"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
	rag "ai-eino-interview-agent/internal/service/coderag"
)

func TestStage52Fix2StrictTokenCountBoundaries(t *testing.T) {
	candidate := stage52BudgetCandidate("a", 10, d.Implementation)
	for _, tc := range []struct {
		name  string
		count func(context.Context, []byte) (int, error)
	}{
		{"zero", func(context.Context, []byte) (int, error) { return 0, nil }},
		{"negative", func(context.Context, []byte) (int, error) { return -1, nil }},
		{"error", func(context.Context, []byte) (int, error) { return 0, errors.New("synthetic tokenizer") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := selectFinalEvidence(context.Background(), []ClaimCodeEvidence{candidate}, []d.EvidenceRole{d.Implementation},
				d.DefaultSearchBudget(), rag.EvidenceOptions{TokenLimit: 10, CountTokens: tc.count})
			if !errors.Is(err, rag.ErrTokenBudget) {
				t.Fatal("invalid count was not rejected", err)
			}
		})
	}
	t.Run("context_canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		_, err := selectFinalEvidence(ctx, []ClaimCodeEvidence{candidate}, []d.EvidenceRole{d.Implementation},
			d.DefaultSearchBudget(), rag.EvidenceOptions{TokenLimit: 10, CountTokens: func(context.Context, []byte) (int, error) {
				cancel()
				return 0, ctx.Err()
			}})
		if !errors.Is(err, context.Canceled) {
			t.Fatal("context cancellation was converted", err)
		}
	})
}

func TestStage52Fix2EmptyPayloadOverLimitIsRestricted(t *testing.T) {
	selected, err := selectFinalEvidence(context.Background(), []ClaimCodeEvidence{
		stage52BudgetCandidate("a", 10, d.Implementation),
	}, []d.EvidenceRole{d.Implementation}, d.DefaultSearchBudget(), rag.EvidenceOptions{
		TokenLimit: 1,
		CountTokens: func(context.Context, []byte) (int, error) {
			return 2, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(selected.Evidence) != 0 || selected.Tokens.State != d.TokensRestricted ||
		selected.Tokens.Limit != 1 || selected.Tokens.Count != 2 ||
		!slices.Contains(selected.Coverage.Gaps, "token_budget") || selected.BudgetFiltered != 1 {
		t.Fatal("empty over-limit payload was not restricted", selected)
	}
}

func TestStage52Fix2ExecutorKeepsRestrictedEmptyPayloadPartial(t *testing.T) {
	fixture := stage52FixtureFor(t, "private")
	fixture.basis.basis = stage52QuestionBasis(t, fixture.request.Scope, fixture.scope, fixture.build, fixture.request.QuestionText,
		fixture.request.RouteRequest.Extraction.Entries[0].Claim.ClaimText, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation})
	fixture.rag.retrieve = func(q d.CodeSearchRequest) (rag.EvidenceResult, error) {
		return rag.EvidenceResult{CodeEvidenceBundle: d.CodeEvidenceBundle{
			EvidencePayload: d.EvidencePayload{QueryID: q.QueryID, Purpose: q.Purpose, Claim: q.Claim, Snapshot: fixture.build,
				Evidence: []d.CodeEvidence{}, Coverage: d.EvidenceCoverage{}},
			Status: d.NoMatch, Tokens: d.EvidenceTokens{State: d.TokensUnknown},
		}, HybridMetrics: rag.HybridMetrics{LogicalCalls: 1}}, nil
	}
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{
		TokenLimit: 1,
		CountTokens: func(context.Context, []byte) (int, error) {
			return 2, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Run(context.Background(), fixture.request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != d.Partial || len(result.Evidence) != 0 || result.Metrics.Tokenizer != d.TokensRestricted ||
		result.Metrics.TokenCount != 2 || result.Metrics.TokenLimit != 1 ||
		!slices.Contains(result.Coverage.Gaps, "token_budget") || result.Metrics.ChatModelCalls != 0 {
		t.Fatal("restricted empty result was not retained as partial", result)
	}
}

func TestStage52Fix2RolePriorityAvoidsDuplicateCoverage(t *testing.T) {
	budget := d.DefaultSearchBudget()
	budget.Final = 2
	selected, err := selectFinalEvidence(context.Background(), []ClaimCodeEvidence{
		stage52BudgetCandidate("a-impl-condition", 10, d.Implementation, d.Condition),
		stage52BudgetCandidate("b-condition", 10, d.Condition),
		stage52BudgetCandidate("c-call", 10, d.Call),
	}, []d.EvidenceRole{d.Implementation, d.Condition, d.Call}, budget, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(selected.Evidence) != 2 ||
		selected.Evidence[0].Evidence.EvidenceID != "a-impl-condition" ||
		selected.Evidence[1].Evidence.EvidenceID != "c-call" ||
		!slices.Equal(selected.Coverage.FoundRoles, []d.EvidenceRole{d.Implementation, d.Condition, d.Call}) ||
		len(selected.Coverage.MissingRoles) != 0 {
		t.Fatal("multi-role selection wasted a slot", selected)
	}
}

func TestStage52Fix2RoleSearchContinuesAfterBudgetFailure(t *testing.T) {
	budget := d.DefaultSearchBudget()
	budget.Final = 1
	budget.SourceBytes = 6
	selected, err := selectFinalEvidence(context.Background(), []ClaimCodeEvidence{
		stage52BudgetCandidate("oversized", 10, d.Implementation),
		stage52BudgetCandidate("fits", 5, d.Implementation),
	}, []d.EvidenceRole{d.Implementation}, budget, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(selected.Evidence) != 1 || selected.Evidence[0].Evidence.EvidenceID != "fits" ||
		!slices.Contains(selected.Coverage.FoundRoles, d.Implementation) ||
		len(selected.Coverage.MissingRoles) != 0 {
		t.Fatal("later feasible role candidate was not considered", selected)
	}
}

func stage52Fix2ExecutorFixture(t *testing.T, claimText string, roles [][]d.EvidenceRole, final int) (stage52Fixture, []p.SourceLocation) {
	t.Helper()
	fixture := stage52FixtureForClaim(t, "private", claimText, "说明当前项目机制。")
	claim := fixture.request.RouteRequest.Extraction.Entries[0].Claim
	claim.ClaimType = intervieweval.ClaimTypeAPIBehavior
	claim.Conditions = fv.Conditions{Status: fv.Expressed, Texts: []string{"配置开启"}}
	claim.VersionContext = fv.VersionContext{Status: fv.Expressed, Text: "项目固定版本"}
	claim.ClaimID, _ = fv.GenerateClaimID(claimText, claim)
	fixture.request.ClaimID = claim.ClaimID
	fixture.request.RouteRequest.Extraction.Entries[0].Claim = claim
	requirements, err := fv.NewVerificationRequirementEnvelope(claimText, fixture.request.RouteRequest.Extraction, []fv.ClaimRequirementDraft{{
		Scope: fv.ClaimScopePrivate, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPrivate},
	}})
	if err != nil {
		t.Fatal(err)
	}
	fixture.request.RouteRequest.Requirements = requirements
	fixture.request.Routes, err = fact.SelectVerificationRoutesV2(context.Background(), claimText, fixture.request.RouteRequest)
	if err != nil {
		t.Fatal(err)
	}
	fixture.request.Budget = d.DefaultSearchBudget()
	fixture.request.Budget.Final = final

	raw := []byte(stage52Source)
	file := fixture.file
	index := p.NewLineIndex(raw)
	spans := []p.ByteSpan{
		{StartByte: 0, EndByte: uint64(bytes.Index(raw, []byte("\n")) + 1)},
		{StartByte: uint64(bytes.Index(raw, []byte("func UseRedis"))), EndByte: uint64(bytes.Index(raw, []byte("return")) - 1)},
		{StartByte: uint64(bytes.Index(raw, []byte("return"))), EndByte: uint64(len(raw))},
	}
	locs := make([]p.SourceLocation, 0, len(spans))
	for _, span := range spans {
		loc, _, err := index.LocateVerifiedSpan(file, span)
		if err != nil {
			t.Fatal(err)
		}
		locs = append(locs, loc)
	}
	basis := stage52QuestionBasis(t, fixture.request.Scope, fixture.scope, fixture.build, fixture.request.QuestionText,
		claimText, file, locs[0], roles[0])
	basis.EvidenceRefs = []plan.EvidenceRef{}
	basis.AssessmentPoints = []plan.AssessmentPoint{}
	for i, roleSet := range roles {
		id := d.SourceEvidenceID(fixture.scope, locs[i])
		basis.EvidenceRefs = append(basis.EvidenceRefs, plan.EvidenceRef{
			ModelRef: "E" + string(rune('1'+i)), EvidenceID: id, Roles: append([]d.EvidenceRole(nil), roleSet...),
			VersionID: fixture.scope.VersionID, FileID: file.FileID, Path: file.Path, FileHash: *file.ContentHash,
			ContentHash: locs[i].ContentHash, StartLine: locs[i].StartLine, EndLine: locs[i].EndLine,
			StartByte: locs[i].StartByte, EndByte: locs[i].EndByte, SourceKind: topic.SourceFile,
		})
		basis.AssessmentPoints = append(basis.AssessmentPoints, plan.AssessmentPoint{
			Description: claimText, Kind: plan.ProjectFact, Importance: plan.PointRequired,
			EvidenceRefs: []string{id}, EvaluationCriteria: "说明机制", AcceptableAlternatives: []string{},
		})
	}
	basis.QuestionPlan.RequiredEvidence = []d.EvidenceRole{d.Implementation, d.Condition, d.Call}
	basis.Publication = nil
	if err := basis.Seal(time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := basis.BindPublication(time.Now().UTC(), plan.PublicationBinding{
		PublicationID: 9, EventID: "stage52-published", QuestionIndex: 1,
		QuestionHash: basis.QuestionHash, QuestionText: basis.QuestionText,
		CoverageKey: basis.QuestionPlan.CoverageKey,
	}); err != nil {
		t.Fatal(err)
	}
	fixture.basis.basis = basis
	return fixture, locs
}

func TestStage52Fix2ReuseFastPathUsesMultiRoleEvidenceWithoutSearch(t *testing.T) {
	fixture, _ := stage52Fix2ExecutorFixture(t, "项目使用 Redis 缓存，并在配置开启时调用回调。", [][]d.EvidenceRole{
		{d.Implementation, d.Condition},
		{d.Condition},
		{d.Call},
	}, 2)
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Run(context.Background(), fixture.request)
	if err != nil {
		t.Fatal(err)
	}
	if fixture.rag.calls != 0 || result.Metrics.LogicalCodeRAGCalls != 0 || result.Status != d.Partial ||
		len(result.Evidence) != 2 || !slices.Equal(result.Coverage.FoundRoles, []d.EvidenceRole{d.Implementation, d.Condition, d.Call}) {
		t.Fatal("multi-role reuse triggered search or missed roles", result, fixture.rag.calls)
	}
}

func TestStage52Fix2MergedPathRecomputesRolesAfterSearch(t *testing.T) {
	fixture, locs := stage52Fix2ExecutorFixture(t, "项目使用 Redis 缓存，并在配置开启时调用回调。", [][]d.EvidenceRole{
		{d.Implementation, d.Condition},
		{d.Condition},
	}, 2)
	fixture.rag.retrieve = func(q d.CodeSearchRequest) (rag.EvidenceResult, error) {
		return stage52EvidenceResult(q, fixture.build, fixture.file, locs[2], []d.EvidenceRole{d.Call}), nil
	}
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Run(context.Background(), fixture.request)
	if err != nil {
		t.Fatal(err)
	}
	if fixture.rag.calls != 1 || result.Status != d.Partial || len(result.Evidence) != 2 ||
		!slices.Equal(result.Coverage.FoundRoles, []d.EvidenceRole{d.Implementation, d.Condition, d.Call}) {
		t.Fatal("merged path did not recompute complete role coverage", result, fixture.rag.calls)
	}
}
