package factverification

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	d "ai-eino-interview-agent/internal/domain/coderag"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
	rag "ai-eino-interview-agent/internal/service/coderag"
)

func stage52MultiReuseFixture(t *testing.T) stage52Fixture {
	t.Helper()
	fixture := stage52FixtureFor(t, "private")
	var source strings.Builder
	source.WriteString("package cache\n")
	locs := []p.SourceLocation{}
	for i := 0; i < 9; i++ {
		text := fmt.Sprintf("\nfunc UseRedis%d() string { return \"redis cache %d\" }\n", i, i)
		start := source.Len()
		source.WriteString(text)
		locs = append(locs, p.SourceLocation{
			Locator: p.Locator{
				VersionID: fixture.scope.VersionID, FileID: 41, Path: "cache.go",
				FileHash:    p.HashBytes([]byte(source.String())),
				ByteSpan:    p.ByteSpan{StartByte: uint64(start), EndByte: uint64(source.Len())},
				ContentHash: p.HashBytes([]byte(text)),
			},
		})
	}
	raw := []byte(source.String())
	hash := p.HashBytes(raw)
	file := p.ProjectFile{
		FileID: 41, VersionID: fixture.scope.VersionID, Path: "cache.go", PathHash: p.HashBytes([]byte("cache.go")),
		Language: "go", ByteSize: uint64(len(raw)), ContentHash: &hash, RawContent: raw,
		Disposition: p.Included, ParseStatus: p.ParseParsed,
	}
	if err := file.Validate(); err != nil {
		t.Fatal(err)
	}
	index := p.NewLineIndex(raw)
	for i := range locs {
		span := locs[i].ByteSpan
		loc, _, err := index.LocateVerifiedSpan(file, span)
		if err != nil {
			t.Fatal(err)
		}
		locs[i] = loc
	}
	basis := stage52QuestionBasis(t, fixture.request.Scope, fixture.scope, fixture.build, fixture.request.QuestionText,
		fixture.request.RouteRequest.Extraction.Entries[0].Claim.ClaimText, file, locs[0], []d.EvidenceRole{d.Implementation})
	basis.QuestionPlan.Mechanism = "Redis"
	basis.QuestionPlan.TargetName = "缓存实现"
	basis.EvidenceRefs = []plan.EvidenceRef{}
	basis.AssessmentPoints = []plan.AssessmentPoint{}
	claimText := fixture.request.RouteRequest.Extraction.Entries[0].Claim.ClaimText
	for i, loc := range locs {
		id := d.SourceEvidenceID(fixture.scope, loc)
		basis.EvidenceRefs = append(basis.EvidenceRefs, plan.EvidenceRef{
			ModelRef: fmt.Sprintf("E%d", i+1), EvidenceID: id, Roles: []d.EvidenceRole{d.Implementation},
			VersionID: fixture.scope.VersionID, FileID: file.FileID, Path: file.Path, FileHash: *file.ContentHash,
			ContentHash: loc.ContentHash, StartLine: loc.StartLine, EndLine: loc.EndLine,
			StartByte: loc.StartByte, EndByte: loc.EndByte, SourceKind: topic.SourceFile,
		})
		basis.AssessmentPoints = append(basis.AssessmentPoints, plan.AssessmentPoint{
			Description: claimText, Kind: plan.ProjectFact, Importance: plan.PointRequired,
			EvidenceRefs: []string{id}, EvaluationCriteria: "说明缓存机制", AcceptableAlternatives: []string{},
		})
	}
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
	fixture.file = file
	fixture.source.file = file
	return fixture
}

func TestStage52FixReuseRespectsFinalEvidenceBudget(t *testing.T) {
	fixture := stage52MultiReuseFixture(t)
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Run(context.Background(), fixture.request)
	if err != nil {
		t.Fatal(err)
	}
	if fixture.rag.calls != 0 || len(result.Evidence) > d.DefaultSearchBudget().Final || result.Status != d.Partial ||
		result.Metrics.SourceBytes > d.DefaultSearchBudget().SourceBytes || !strings.Contains(strings.Join(result.Coverage.Gaps, ","), "final_evidence_count") {
		t.Fatalf("reuse budget: evidence=%d status=%s source_bytes=%d gaps=%v rag=%d", len(result.Evidence), result.Status, result.Metrics.SourceBytes, result.Coverage.Gaps, fixture.rag.calls)
	}
	t.Logf("STAGE52_FIX_REUSE_BUDGET status=%s final=%d after_budget=%d filtered=%d source_bytes=%d gaps=%v rag=%d",
		result.Status, len(result.Evidence), result.Metrics.CandidatesAfterDedup, result.Metrics.BudgetFilteredEvidence,
		result.Metrics.SourceBytes, result.Coverage.Gaps, fixture.rag.calls)
}

func TestStage52FixSameTechnologyDifferentMechanismSearches(t *testing.T) {
	claimText := "项目使用 Redis 分布式锁并具备自动续期能力。"
	fixture := stage52FixtureForClaim(t, "private", claimText, "请说明 Redis 分布式锁的自动续期实现。")
	basis := stage52QuestionBasis(t, fixture.request.Scope, fixture.scope, fixture.build, fixture.request.QuestionText,
		claimText, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation})
	basis.QuestionPlan.Mechanism = "Redis"
	basis.QuestionPlan.TargetName = "缓存读取"
	basis.AssessmentPoints[0].Description = "Redis 缓存读取实现"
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
	fixture.rag.retrieve = func(q d.CodeSearchRequest) (rag.EvidenceResult, error) {
		result := stage52EvidenceResult(q, fixture.build, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation})
		result.Evidence[0].Source = string(bytes.ReplaceAll([]byte(result.Evidence[0].Source), []byte("cache"), []byte("lock")))
		result.Evidence[0].Location.ContentHash = p.HashBytes([]byte(result.Evidence[0].Source))
		result.Evidence[0].EvidenceID = d.SourceEvidenceID(fixture.scope, result.Evidence[0].Location)
		result.Coverage.ByRole[d.Implementation] = []string{result.Evidence[0].EvidenceID}
		return result, nil
	}
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Run(context.Background(), fixture.request)
	if err != nil {
		t.Fatal(err)
	}
	if fixture.rag.calls != 1 || result.Metrics.LogicalCodeRAGCalls != 1 {
		t.Fatalf("broad Redis match skipped retrieval: rag=%d result=%+v", fixture.rag.calls, result.Metrics)
	}
	t.Logf("STAGE52_FIX_RELATEDNESS status=%s rag=%d embedding=%d search=%d chat=%d",
		result.Status, result.Metrics.LogicalCodeRAGCalls, result.Metrics.EmbeddingCalls,
		result.Metrics.MilvusSearchCalls, result.Metrics.ChatModelCalls)
}

func TestStage52FixPropositionMismatchMatrix(t *testing.T) {
	for _, tc := range []struct {
		name, claim, point string
	}{
		{"same_module_call_relation", "RRF 融合完成后调用 LLM 重排序。", "实现 RRF 融合排序。"},
		{"different_negation", "项目不使用 Redis 缓存。", "项目使用 Redis 缓存。"},
		{"condition_and_exception", "数据库提交失败后会自动重试。", "数据库在正常条件下提交事务。"},
		{"topic_only_same_technology", "Redis 分布式锁具备自动续期能力。", "Redis 缓存读取实现。"},
		{"code_identifier_case", "项目调用 fetchItems 获取订单。", "项目调用 FetchItems 获取订单。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := stage52FixtureForClaim(t, "private", tc.claim, "说明当前项目机制。")
			basis := stage52QuestionBasis(t, fixture.request.Scope, fixture.scope, fixture.build, fixture.request.QuestionText,
				tc.claim, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation})
			basis.AssessmentPoints[0].Description = tc.point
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
			fixture.rag.retrieve = func(q d.CodeSearchRequest) (rag.EvidenceResult, error) {
				return stage52EvidenceResult(q, fixture.build, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation}), nil
			}
			executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
			if err != nil {
				t.Fatal(err)
			}
			result, err := executor.Run(context.Background(), fixture.request)
			if err != nil {
				t.Fatal(err)
			}
			if fixture.rag.calls != 1 || result.Metrics.LogicalCodeRAGCalls != 1 {
				t.Fatalf("mismatched proposition skipped retrieval: result=%+v rag=%d", result, fixture.rag.calls)
			}
		})
	}
}

func stage52BudgetCandidate(id string, sourceBytes int, roles ...d.EvidenceRole) ClaimCodeEvidence {
	return ClaimCodeEvidence{
		Evidence: d.CodeEvidence{EvidenceID: id, Source: strings.Repeat("x", sourceBytes)},
		Sources:  []CodeEvidenceSource{EvidenceFromQuestionBasis},
		Roles:    orderedRoles(roles),
	}
}

func TestStage52FixFinalEvidenceBudgetMatrix(t *testing.T) {
	baseBudget := d.DefaultSearchBudget()
	t.Run("final_count", func(t *testing.T) {
		budget := baseBudget
		budget.Final = 2
		selected, err := selectFinalEvidence(context.Background(), []ClaimCodeEvidence{
			stage52BudgetCandidate("a", 10, d.Implementation),
			stage52BudgetCandidate("b", 10, d.Implementation),
			stage52BudgetCandidate("c", 10, d.Implementation),
		}, []d.EvidenceRole{d.Implementation}, budget, rag.EvidenceOptions{})
		if err != nil || len(selected.Evidence) != 2 || selected.BudgetFiltered != 1 ||
			!slices.Contains(selected.Coverage.Gaps, "final_evidence_count") {
			t.Fatal(selected, err)
		}
	})
	t.Run("source_bytes", func(t *testing.T) {
		budget := baseBudget
		budget.SourceBytes = 15
		selected, err := selectFinalEvidence(context.Background(), []ClaimCodeEvidence{
			stage52BudgetCandidate("a", 10, d.Implementation),
			stage52BudgetCandidate("b", 10, d.Implementation),
		}, []d.EvidenceRole{d.Implementation}, budget, rag.EvidenceOptions{})
		if err != nil || len(selected.Evidence) != 1 || selected.BudgetFiltered != 1 ||
			!slices.Contains(selected.Coverage.Gaps, "source_bytes") {
			t.Fatal(selected, err)
		}
	})
	t.Run("role_gap_after_budget", func(t *testing.T) {
		budget := baseBudget
		budget.Final = 1
		selected, err := selectFinalEvidence(context.Background(), []ClaimCodeEvidence{
			stage52BudgetCandidate("impl", 10, d.Implementation),
			stage52BudgetCandidate("condition", 10, d.Condition),
		}, []d.EvidenceRole{d.Implementation, d.Condition}, budget, rag.EvidenceOptions{})
		if err != nil || len(selected.Evidence) != 1 ||
			!slices.Equal(selected.Coverage.MissingRoles, []d.EvidenceRole{d.Condition}) {
			t.Fatal(selected, err)
		}
	})
	t.Run("dedup_before_budget", func(t *testing.T) {
		first := stage52BudgetCandidate("same", 10, d.Implementation)
		second := first
		second.Sources = []CodeEvidenceSource{EvidenceFromNewCodeRAG}
		merged, before, err := mergeEvidenceLists([]ClaimCodeEvidence{first}, []ClaimCodeEvidence{second})
		budget := baseBudget
		budget.Final = 1
		selected, selectErr := selectFinalEvidence(context.Background(), merged, []d.EvidenceRole{d.Implementation}, budget, rag.EvidenceOptions{})
		if err != nil || selectErr != nil || before != 2 || len(merged) != 1 || len(selected.Evidence) != 1 ||
			selected.BudgetFiltered != 0 {
			t.Fatal(before, len(merged), selected, err, selectErr)
		}
	})
	t.Run("merged_sources_overlimit", func(t *testing.T) {
		merged, before, err := mergeEvidenceLists(
			[]ClaimCodeEvidence{stage52BudgetCandidate("reuse", 10, d.Implementation)},
			[]ClaimCodeEvidence{
				stage52BudgetCandidate("new-a", 10, d.Implementation),
				stage52BudgetCandidate("new-b", 10, d.Implementation),
			},
		)
		budget := baseBudget
		budget.Final = 2
		selected, selectErr := selectFinalEvidence(context.Background(), merged, []d.EvidenceRole{d.Implementation}, budget, rag.EvidenceOptions{})
		if err != nil || selectErr != nil || before != 3 || len(merged) != 3 || len(selected.Evidence) != 2 ||
			selected.BudgetFiltered != 1 || !slices.Contains(selected.Coverage.Gaps, "final_evidence_count") {
			t.Fatal(before, len(merged), selected, err, selectErr)
		}
	})
	t.Run("unknown_byte_fallback", func(t *testing.T) {
		budget := baseBudget
		budget.SourceBytes = 10
		selected, err := selectFinalEvidence(context.Background(), []ClaimCodeEvidence{
			stage52BudgetCandidate("a", 7, d.Implementation),
			stage52BudgetCandidate("b", 7, d.Implementation),
		}, []d.EvidenceRole{d.Implementation}, budget, rag.EvidenceOptions{})
		if err != nil || len(selected.Evidence) != 1 || selected.Tokens.State != d.TokensUnknown ||
			selected.Tokens.Limit != 0 || selected.Tokens.Count != 0 {
			t.Fatal(selected, err)
		}
	})
	t.Run("stage3_unknown_limit", func(t *testing.T) {
		selected, err := selectFinalEvidence(context.Background(), []ClaimCodeEvidence{
			stage52BudgetCandidate("oversized", rag.UnknownTokenSourceLimit()+1, d.Implementation),
		}, []d.EvidenceRole{d.Implementation}, baseBudget, rag.EvidenceOptions{})
		if err != nil || len(selected.Evidence) != 0 || selected.BudgetFiltered != 1 ||
			!slices.Contains(selected.Coverage.Gaps, "source_bytes") {
			t.Fatal(selected, err)
		}
	})
	t.Run("strict_token_limit", func(t *testing.T) {
		countCalls := 0
		selected, err := selectFinalEvidence(context.Background(), []ClaimCodeEvidence{
			stage52BudgetCandidate("a", 10, d.Implementation),
			stage52BudgetCandidate("b", 10, d.Implementation),
		}, []d.EvidenceRole{d.Implementation}, baseBudget, rag.EvidenceOptions{
			TokenLimit: 150,
			CountTokens: func(_ context.Context, raw []byte) (int, error) {
				countCalls++
				return strings.Count(string(raw), `"EvidenceID"`) * 100, nil
			},
		})
		if err != nil || len(selected.Evidence) != 1 || selected.Tokens.State != d.TokensCounted ||
			selected.Tokens.Count != 100 || selected.Tokens.Limit != 150 || countCalls < 2 ||
			!slices.Contains(selected.Coverage.Gaps, "token_budget") {
			t.Fatal(selected, err, countCalls)
		}
	})
	t.Run("strict_token_failure", func(t *testing.T) {
		_, err := selectFinalEvidence(context.Background(), []ClaimCodeEvidence{
			stage52BudgetCandidate("a", 10, d.Implementation),
		}, []d.EvidenceRole{d.Implementation}, baseBudget, rag.EvidenceOptions{
			TokenLimit: 100,
			CountTokens: func(context.Context, []byte) (int, error) {
				return 0, errors.New("synthetic tokenizer failure")
			},
		})
		if !errors.Is(err, rag.ErrTokenBudget) {
			t.Fatal("strict token failure was converted", err)
		}
	})
}

func TestStage52FixAllReuseEvidenceBudgetFilteredSearchesAndStaysPartial(t *testing.T) {
	fixture := stage52FixtureFor(t, "private")
	fixture.basis.basis = stage52QuestionBasis(t, fixture.request.Scope, fixture.scope, fixture.build, fixture.request.QuestionText,
		fixture.request.RouteRequest.Extraction.Entries[0].Claim.ClaimText, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation})
	budget := d.DefaultSearchBudget()
	budget.SourceBytes = 1
	fixture.request.Budget = budget
	fixture.rag.retrieve = func(q d.CodeSearchRequest) (rag.EvidenceResult, error) {
		return rag.EvidenceResult{CodeEvidenceBundle: d.CodeEvidenceBundle{
			EvidencePayload: d.EvidencePayload{QueryID: q.QueryID, Purpose: q.Purpose, Claim: q.Claim, Snapshot: fixture.build,
				Evidence: []d.CodeEvidence{}, Coverage: d.EvidenceCoverage{}},
			Status: d.NoMatch, Tokens: d.EvidenceTokens{State: d.TokensUnknown},
		}, HybridMetrics: rag.HybridMetrics{LogicalCalls: 1}}, nil
	}
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Run(context.Background(), fixture.request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != d.Partial || len(result.Evidence) != 0 || fixture.rag.calls != 1 ||
		result.Metrics.BudgetFilteredEvidence == 0 || !slices.Contains(result.Coverage.Gaps, "source_bytes") {
		t.Fatalf("all budget filtered: result=%+v rag=%d", result, fixture.rag.calls)
	}
}
