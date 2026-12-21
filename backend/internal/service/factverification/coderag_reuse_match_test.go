package factverification

import (
	"bytes"
	"context"
	"errors"
	"log"
	"slices"
	"strings"
	"testing"
	"time"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	d "ai-eino-interview-agent/internal/domain/coderag"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	rag "ai-eino-interview-agent/internal/service/coderag"
)

type indexedStage52BasisReader struct {
	values map[int32]plan.QuestionBasis
	calls  int
}

func (r *indexedStage52BasisReader) GetQuestionBasis(_ context.Context, _ ip.Scope, index int32) (plan.QuestionBasis, error) {
	r.calls++
	value, ok := r.values[index]
	if !ok {
		return plan.QuestionBasis{}, errors.New("not found")
	}
	return value, nil
}

func (r *indexedStage52BasisReader) CheckQuestionBasisPublication(context.Context, ip.Scope, int32, plan.PublicationBinding) error {
	return nil
}

func republishStage52Basis(t *testing.T, basis plan.QuestionBasis) plan.QuestionBasis {
	t.Helper()
	basis.Publication = nil
	now := time.Now().UTC()
	if err := basis.Seal(now); err != nil {
		t.Fatal(err)
	}
	if err := basis.BindPublication(now, plan.PublicationBinding{
		PublicationID: 9, EventID: "stage52-published", QuestionIndex: basis.QuestionIndex,
		QuestionHash: basis.QuestionHash, QuestionText: basis.QuestionText,
		CoverageKey: basis.QuestionPlan.CoverageKey,
	}); err != nil {
		t.Fatal(err)
	}
	return basis
}

func TestCodeRAGReusesRelevantBasisWithoutVerbatimProposition(t *testing.T) {
	const (
		claim    = "Go 和 Java 专项面试官的 MaxIterations 上限均为 15。"
		question = "请说明 Go/Java 专项面试官的源码构造。"
	)
	fixture := stage52FixtureForClaim(t, fv.ClaimScopePrivate, claim, question)
	basis := stage52QuestionBasis(
		t, fixture.request.Scope, fixture.scope, fixture.build, question, claim,
		fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation},
	)
	basis.AssessmentPoints[0].Description = "准确说明 Go/Java 专项面试官构造：两者都配置 MaxIterations=15，并按条件挂载简历工具。"
	basis = republishStage52Basis(t, basis)
	fixture.basis.basis = basis

	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Run(context.Background(), fixture.request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != d.Found || len(result.Evidence) != 1 ||
		!slices.Contains(result.Evidence[0].Sources, EvidenceFromQuestionBasis) ||
		result.Metrics.BasisRelevantPoints != 1 ||
		result.Metrics.ReusedEvidenceCount != 1 ||
		result.Metrics.LogicalCodeRAGCalls != 0 || result.Metrics.EmbeddingCalls != 0 ||
		!result.Metrics.BasisReusedWithoutSearch || fixture.rag.calls != 0 {
		t.Fatalf("relevant basis was not reused: result=%+v metrics=%+v rag=%d", result, result.Metrics, fixture.rag.calls)
	}
}

func TestCodeRAGUsesPreviousSameTopicBasisOnlyWhenCurrentIsInsufficient(t *testing.T) {
	const (
		claim    = "Go 和 Java 专项面试官的 MaxIterations 上限均为 15。"
		question = "继续说明专项面试官构造。"
	)
	fixture := stage52FixtureForClaimAndIndex(t, fv.ClaimScopePrivate, claim, question, 2)
	current := stage52QuestionBasis(
		t, fixture.request.Scope, fixture.scope, fixture.build, question, claim,
		fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation},
	)
	current.QuestionIndex = 2
	current.AssessmentPoints[0].Description = "PostgreSQL 订单事务实现。"
	current = republishStage52Basis(t, current)
	previous := stage52QuestionBasis(
		t, fixture.request.Scope, fixture.scope, fixture.build, "上一题问题", claim,
		fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation},
	)
	previous.AssessmentPoints[0].Description = "Go/Java 专项面试官都配置 MaxIterations=15。"
	previous = republishStage52Basis(t, previous)
	reader := &indexedStage52BasisReader{values: map[int32]plan.QuestionBasis{1: previous, 2: current}}

	executor, err := NewCodeRAGExecutor(reader, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Run(context.Background(), fixture.request)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Evidence) != 1 || result.Metrics.PreviousBasisReuseCount != 1 ||
		result.Metrics.BasisReusedWithoutSearch != true || result.Metrics.LogicalCodeRAGCalls != 0 ||
		fixture.rag.calls != 0 || result.QuestionBasis == nil || result.QuestionBasis.QuestionIndex != 1 ||
		len(result.QuestionBases) != 1 || result.QuestionBases[0].QuestionIndex != 1 ||
		!slices.Equal(result.Evidence[0].BasisQuestionIndexes, []int32{1}) {
		t.Fatalf("same-topic previous basis not reused: result=%+v rag=%d", result, fixture.rag.calls)
	}
	if reader.calls != 2 {
		t.Fatalf("bounded same-topic basis reads=%d", reader.calls)
	}
	metrics, err := executor.RecheckCodeRAGPublication(context.Background(), fixture.request, result)
	if err != nil || metrics.QuestionBasisReadCalls != 2 || metrics.PublicationCheckCalls != 2 {
		t.Fatalf("previous basis recheck failed: metrics=%+v err=%v", metrics, err)
	}
}

func TestCodeRAGRecheckExcludesOnlyInvalidEvidenceAndKeepsIdentityFatal(t *testing.T) {
	const (
		claim    = "Go 和 Java 专项面试官的 MaxIterations 上限均为 15。"
		question = "请说明 Go/Java 专项面试官的源码构造。"
	)
	fixture := stage52FixtureForClaim(t, fv.ClaimScopePrivate, claim, question)
	basis := stage52QuestionBasis(
		t, fixture.request.Scope, fixture.scope, fixture.build, question, claim,
		fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation},
	)
	basis = republishStage52Basis(t, basis)
	fixture.basis.basis = basis
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Run(context.Background(), fixture.request)
	if err != nil || len(result.Evidence) != 1 {
		t.Fatalf("fixture run failed: result=%+v err=%v", result, err)
	}
	badID := strings.Repeat("f", 64)
	bad := result.Evidence[0]
	bad.Sources = []CodeEvidenceSource{EvidenceFromNewCodeRAG}
	bad.BasisQuestionIndexes = nil
	bad.Evidence.EvidenceID = badID
	bad.Evidence.Source += " tampered"
	result.Evidence = append(result.Evidence, bad)
	var diagnostics bytes.Buffer
	oldWriter, oldFlags := log.Writer(), log.Flags()
	log.SetOutput(&diagnostics)
	log.SetFlags(0)
	sanitized, _, rejected, err := executor.RecheckCodeRAGPublicationDetailed(
		context.Background(), fixture.request, result,
	)
	log.SetOutput(oldWriter)
	log.SetFlags(oldFlags)
	if err != nil || len(rejected) != 1 || rejected[0] != badID ||
		len(sanitized.Evidence) != 1 ||
		sanitized.Evidence[0].Evidence.EvidenceID == badID {
		t.Fatalf("single evidence was not isolated: rejected=%v sanitized=%+v err=%v", rejected, sanitized, err)
	}
	text := diagnostics.String()
	if !strings.Contains(text, "[FactSourceRecheck]") ||
		strings.Contains(text, bad.Evidence.Source) ||
		strings.Contains(text, fixture.file.Path) {
		t.Fatalf("source recheck diagnostic leaked content or lacked stage marker: %s", text)
	}
	identity := result
	identity.Scope.VersionID++
	if _, _, _, err = executor.RecheckCodeRAGPublicationDetailed(
		context.Background(), fixture.request, identity,
	); !errors.Is(err, d.ErrIntegrity) {
		t.Fatalf("fixed-version identity anomaly was not fatal: %v", err)
	}
}

func TestCodeRAGDoesNotReusePreviousBasisAfterTopicSwitch(t *testing.T) {
	const (
		claim    = "Go 和 Java 专项面试官的 MaxIterations 上限均为 15。"
		question = "切换到新主题说明构造。"
	)
	fixture := stage52FixtureForClaimAndIndex(t, fv.ClaimScopePrivate, claim, question, 2)
	current := stage52QuestionBasis(
		t, fixture.request.Scope, fixture.scope, fixture.build, question, claim,
		fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation},
	)
	current.QuestionIndex = 2
	current.AssessmentPoints[0].Description = "PostgreSQL 订单事务实现。"
	current = republishStage52Basis(t, current)
	previous := stage52QuestionBasis(
		t, fixture.request.Scope, fixture.scope, fixture.build, "旧主题问题", claim,
		fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation},
	)
	previous.QuestionPlan.TopicID = strings.Repeat("d", 64)
	previous.AssessmentPoints[0].Description = "Go/Java 专项面试官都配置 MaxIterations=15。"
	previous = republishStage52Basis(t, previous)
	reader := &indexedStage52BasisReader{values: map[int32]plan.QuestionBasis{1: previous, 2: current}}
	fixture.rag.retrieve = func(q d.CodeSearchRequest) (rag.EvidenceResult, error) {
		return stage52EvidenceResult(q, fixture.build, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation}), nil
	}

	executor, err := NewCodeRAGExecutor(reader, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Run(context.Background(), fixture.request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Metrics.ReusedEvidenceCount != 0 || result.Metrics.PreviousBasisReuseCount != 0 ||
		result.Metrics.LogicalCodeRAGCalls != 1 || fixture.rag.calls != 1 ||
		len(result.Evidence) != 1 || !slices.Contains(result.Evidence[0].Sources, EvidenceFromNewCodeRAG) ||
		len(result.QuestionBases) != 0 {
		t.Fatalf("old-topic evidence leaked after switch: result=%+v rag=%d", result, fixture.rag.calls)
	}
}

func TestReport73Q4ConstructionClaimSelectsGoJavaBasisPoint(t *testing.T) {
	basis := plan.QuestionBasis{AssessmentPoints: []plan.AssessmentPoint{
		{
			Description:  "准确说明记录评估智能体的构造链路：NewRecordEvaluationAgent 接收 userId，先调用 chat.CreatOpenAiChatModel(ctx, userId) 创建模型，再用 adk.NewChatModelAgent 配置 Name、Description、Instruction、ToolsConfig（挂载 GetMianshiInfoTool）和 MaxIterations=15；模型创建失败时包装返回错误。",
			EvidenceRefs: []string{"record"},
		},
		{
			Description:  "准确说明 Go/Java 专项面试官构造的共同模式：NewGoSpecializedAgent 与 NewJavaSpecializedAgent 都接收 userId 和 needResumeTool，仅在 needResumeTool 为真时把 GetResumeInfoTool 放入 ToolsConfig；随后创建模型，并用 adk.NewChatModelAgent 配置各自 Instruction 与 MaxIterations=15。",
			EvidenceRefs: []string{"go", "java"},
		},
	}}
	tests := []struct {
		name  string
		claim string
	}{
		{"tool_binding", "Go 和 Java 专项面试官根据 needResumeTool 决定是否挂载 GetResumeInfoTool。"},
		{"max_iterations", "Go 和 Java 专项面试官的 MaxIterations 上限均为 15。"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			claim := fv.AtomicClaim{
				ClaimText: tc.claim,
				Candidates: fv.CandidateSemantics{
					Subject: "Go 和 Java 专项面试官", Relation: "构造", Object: "工具与 MaxIterations",
				},
			}
			matches := relevantBasisPoints(claim, basis)
			if !slices.Equal(matches, []int{1}) {
				t.Fatalf("matches=%v, want only Go/Java construction point", matches)
			}
		})
	}
}
