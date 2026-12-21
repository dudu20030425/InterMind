package questiongeneration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	d "ai-eino-interview-agent/internal/domain/coderag"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
	qplan "ai-eino-interview-agent/internal/service/questionplan"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type scriptedQuestionChat struct {
	responses []string
	calls     int
	prompts   []string
	users     []string
}

func (m *scriptedQuestionChat) Generate(_ context.Context, messages []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.calls++
	if len(messages) != 2 || messages[0].Role != schema.System || messages[1].Role != schema.User {
		return nil, errors.New("unexpected model messages")
	}
	m.prompts = append(m.prompts, messages[0].Content+"\n"+messages[1].Content)
	m.users = append(m.users, messages[1].Content)
	if m.calls > len(m.responses) {
		return nil, errors.New("missing scripted response")
	}
	return schema.AssistantMessage(m.responses[m.calls-1], nil), nil
}

type fakeBasisStore struct {
	values  map[string]plan.QuestionBasis
	saveErr error
	getErr  error
	saves   int
}

func newFakeBasisStore() *fakeBasisStore {
	return &fakeBasisStore{values: map[string]plan.QuestionBasis{}}
}

func (s *fakeBasisStore) SaveQuestionBasis(_ context.Context, value plan.QuestionBasis) (plan.QuestionBasis, bool, error) {
	s.saves++
	if s.saveErr != nil {
		return plan.QuestionBasis{}, false, s.saveErr
	}
	key := basisKey(value.Scope, value.QuestionIndex)
	if current, ok := s.values[key]; ok {
		if current.BasisHash != value.BasisHash {
			return plan.QuestionBasis{}, false, ErrQuestionBasisConflict
		}
		return cloneBasis(current), true, nil
	}
	s.values[key] = cloneBasis(value)
	return cloneBasis(value), false, nil
}

func (s *fakeBasisStore) GetQuestionBasis(_ context.Context, scope ip.Scope, index int32) (plan.QuestionBasis, error) {
	if s.getErr != nil {
		return plan.QuestionBasis{}, s.getErr
	}
	value, ok := s.values[basisKey(scope, index)]
	if !ok {
		return plan.QuestionBasis{}, errors.New("not found")
	}
	return cloneBasis(value), nil
}

func basisKey(scope ip.Scope, index int32) string {
	return fmt.Sprintf("%d/%d/%s/%d", scope.UserID, scope.ReportID, scope.SessionID, index)
}

func cloneBasis(value plan.QuestionBasis) plan.QuestionBasis {
	data, _ := json.Marshal(value)
	var out plan.QuestionBasis
	_ = json.Unmarshal(data, &out)
	return out
}

func syntheticQuestionPlan(source plan.SourceIntent, strategyValue strategy.Strategy) plan.QuestionPlan {
	scope := ip.Scope{UserID: 11, ReportID: 12, SessionID: "stage44-unit"}
	value := plan.QuestionPlan{
		Profile: plan.QuestionPlanProfile, Scope: scope,
		TopicPlanHash: p.HashBytes([]byte("topic-plan")), TopicPlanRevision: 1,
		ProjectID: 21, ProjectVersionID: 22,
		SnapshotBuildID: p.HashBytes([]byte("snapshot-build")), SnapshotManifest: p.HashBytes([]byte("snapshot-manifest")),
		Initial: strategyValue == "", Strategy: strategyValue, SourceIntent: source,
		EntryID: string(p.HashBytes([]byte("entry"))), TargetID: string(p.HashBytes([]byte("target"))),
		CoverageKey: string(p.HashBytes([]byte("coverage"))), TargetName: "快照一致性",
		QuestionIntent: topic.IntentReliability, CognitiveDepth: topic.DepthAnalyze,
		Objective: "考察项目版本变化时如何保证证据可信", RequiredEvidence: []d.EvidenceRole{d.Implementation, d.Condition},
		Reason: "stage4.4 unit fixture",
	}
	if source == plan.ProjectGrounded {
		value.TopicID = string(p.HashBytes([]byte("topic")))
	}
	if value.Validate() != nil {
		panic("invalid synthetic question plan")
	}
	return value
}

func syntheticStage43Result(question plan.QuestionPlan, status qplan.Status, evidenceCount int) qplan.Result {
	result := qplan.Result{Status: status, Question: question}
	result.View.Context.QueryID = "query-stage44"
	result.View.Context.Objective = question.Objective
	result.Retrieval.QueryID = "query-stage44"
	result.Retrieval.Purpose = d.Question
	result.Retrieval.Objective = question.Objective
	result.Retrieval.Snapshot = p.IndexBuild{
		Scope:   p.Scope{OwnerID: question.Scope.UserID, ProjectID: question.ProjectID, VersionID: question.ProjectVersionID},
		BuildID: question.SnapshotBuildID, ManifestHash: question.SnapshotManifest,
	}
	switch status {
	case qplan.StatusFound:
		result.Retrieval.Status = d.Found
	case qplan.StatusPartial:
		result.Retrieval.Status = d.Partial
	case qplan.StatusNoMatch:
		result.Retrieval.Status = d.NoMatch
	}
	if status == qplan.StatusNotRequested {
		return result
	}
	for i := 0; i < evidenceCount; i++ {
		ref := fmt.Sprintf("E%d", i+1)
		path := fmt.Sprintf("internal/example/file%d.go", i+1)
		source := fmt.Sprintf("func check%d() { return }", i+1)
		loc := p.SourceLocation{
			Locator: p.Locator{
				VersionID: question.ProjectVersionID, FileID: uint64(i + 1), Path: path,
				FileHash: p.HashBytes([]byte("file-" + ref)), ByteSpan: p.ByteSpan{StartByte: 0, EndByte: uint64(len(source))},
				ContentHash: p.HashBytes([]byte(source)),
			},
			StartLine: 1, EndLine: 1,
		}
		id := d.SourceEvidenceID(p.Scope{OwnerID: question.Scope.UserID, ProjectID: question.ProjectID, VersionID: question.ProjectVersionID}, loc)
		result.View.Context.Evidence = append(result.View.Context.Evidence, qplan.ModelEvidence{
			RefID: ref, EvidenceID: id, Path: path, StartLine: 1, EndLine: 1, StartByte: 0,
			EndByte: uint64(len(source)), Source: source, Roles: []d.EvidenceRole{d.Implementation},
			SourceKind: topic.SourceFile,
		})
		result.Retrieval.Evidence = append(result.Retrieval.Evidence, d.CodeEvidence{
			EvidenceID: id, Location: loc, Source: source, ChunkID: string(p.HashBytes([]byte("chunk-" + ref))),
		})
	}
	result.View.Context.Evidence = append([]qplan.ModelEvidence(nil), result.View.Context.Evidence...)
	return result
}

func projectModelOutput(question, ref, description string) string {
	data, _ := json.Marshal(map[string]any{
		"assessment_points": []map[string]any{{
			"description": description, "kind": "project_fact", "importance": "required",
			"evidence_refs": []string{ref}, "evaluation_criteria": "解释版本与证据绑定条件",
			"acceptable_alternatives": []string{},
		}},
		"question_text": question,
	})
	return string(data)
}

func generalModelOutput(question, description string) string {
	data, _ := json.Marshal(map[string]any{
		"assessment_points": []map[string]any{{
			"description": description, "kind": "public_fact", "importance": "required",
			"evidence_refs": []string{}, "evaluation_criteria": "解释通用技术依据和边界",
			"acceptable_alternatives": []string{},
		}},
		"question_text": question,
	})
	return string(data)
}

func TestServiceEvidenceFirstSingleCallAndPersistedCandidate(t *testing.T) {
	question := syntheticQuestionPlan(plan.ProjectGrounded, "")
	result := syntheticStage43Result(question, qplan.StatusFound, 2)
	result.View.Tokenizer = d.TokensCounted
	result.View.TokenLimit = 5000
	result.View.TokenCount = 123
	chat := &scriptedQuestionChat{responses: []string{
		projectModelOutput("如果源码快照在检索期间发生变化，你会如何保证问题所依赖的证据仍然可信？", "E1", "说明快照版本与证据定位的共同校验条件"),
	}}
	store := newFakeBasisStore()
	service, err := New(chat, store, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	out, err := service.Run(context.Background(), Request{Evidence: result, QuestionIndex: 1})
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != StatusGenerated || chat.calls != 1 || store.saves != 1 || out.Basis.QuestionHash == "" {
		t.Fatalf("out=%+v calls=%d saves=%d", out, chat.calls, store.saves)
	}
	if len(out.Basis.AssessmentPoints) != 1 || len(out.Basis.EvidenceRefs) != 1 ||
		out.Basis.EvidenceRefs[0].EvidenceID != result.View.Context.Evidence[0].EvidenceID ||
		!reflect.DeepEqual(out.Basis.EvidenceRefs[0].Roles, []d.EvidenceRole{d.Implementation}) ||
		out.Basis.AssessmentPoints[0].EvidenceRefs[0] != result.View.Context.Evidence[0].EvidenceID {
		t.Fatalf("basis=%+v", out.Basis)
	}
	if out.Metrics.EvidenceTokenizer != d.TokensCounted || out.Metrics.EvidenceTokenCount != 123 ||
		out.Metrics.EvidenceTokenLimit != 5000 || out.Metrics.FullInputTokenizer != d.TokensUnknown ||
		out.Metrics.FullInputTokenCount != nil || out.Basis.Generation.EvidenceTokenCount != 123 ||
		out.Basis.Generation.EvidenceTokenLimit != 5000 ||
		out.Basis.Generation.FullInputTokenizer != d.TokensUnknown ||
		out.Basis.Generation.FullInputTokenCount != nil {
		t.Fatalf("token accounting out=%+v generation=%+v", out.Metrics, out.Basis.Generation)
	}
	visible, _ := json.Marshal(out.Candidate)
	if string(visible) != `{"question_text":"如果源码快照在检索期间发生变化，你会如何保证问题所依赖的证据仍然可信？"}` {
		t.Fatalf("visible=%s", visible)
	}
	if strings.Contains(chat.prompts[0], result.View.Context.Evidence[0].Source) == false {
		t.Fatal("model prompt did not contain the bounded evidence source")
	}
	stored, err := store.GetQuestionBasis(context.Background(), question.Scope, 1)
	if err != nil || stored.BasisHash != out.Basis.BasisHash || stored.Candidate() != out.Candidate {
		t.Fatalf("stored=%+v err=%v", stored, err)
	}
}

func TestServiceFailureAndReferenceBoundaries(t *testing.T) {
	question := syntheticQuestionPlan(plan.ProjectGrounded, "")
	tests := []struct {
		name      string
		mutate    func(*qplan.Result)
		output    string
		wantErr   error
		wantCalls int
	}{
		{name: "illegal json", output: `{"assessment_points":`, wantErr: ErrModelOutput, wantCalls: 1},
		{name: "unknown short ref", output: projectModelOutput("问题", "E9", "说明条件"), wantErr: ErrEvidenceReference, wantCalls: 1},
		{name: "budget removed ref", mutate: func(v *qplan.Result) {
			v.View.Context.Evidence = v.View.Context.Evidence[:1]
			v.View.BudgetDroppedEvidence = true
		}, output: projectModelOutput("问题", "E2", "说明条件"), wantErr: ErrEvidenceReference, wantCalls: 1},
		{name: "strict token limit without counter", mutate: func(v *qplan.Result) {
			v.View.TokenLimit = 100
			v.View.Tokenizer = d.TokensUnknown
		}, output: projectModelOutput("问题", "E1", "说明条件"), wantErr: ErrInvalid, wantCalls: 0},
		{name: "no required point", output: `{"assessment_points":[{"description":"说明条件","kind":"reasoning","importance":"extension","evidence_refs":[],"evaluation_criteria":"说明理由","acceptable_alternatives":[]}],"question_text":"问题"}`, wantErr: ErrRequiredPoint, wantCalls: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := syntheticStage43Result(question, qplan.StatusFound, 2)
			if test.mutate != nil {
				test.mutate(&result)
			}
			store := newFakeBasisStore()
			chat := &scriptedQuestionChat{responses: []string{test.output}}
			service, _ := New(chat, store, DefaultConfig())
			_, err := service.Run(context.Background(), Request{Evidence: result, QuestionIndex: 1})
			if !errors.Is(err, test.wantErr) || store.saves != 0 || chat.calls != test.wantCalls {
				t.Fatalf("err=%v want=%v saves=%d calls=%d", err, test.wantErr, store.saves, chat.calls)
			}
		})
	}
}

func TestServiceDuplicateHistoryAndBoundedRewrite(t *testing.T) {
	question := syntheticQuestionPlan(plan.ProjectGrounded, "")
	result := syntheticStage43Result(question, qplan.StatusFound, 1)
	duplicate := "如何保证源码证据版本一致？"
	store := newFakeBasisStore()
	chat := &scriptedQuestionChat{responses: []string{
		projectModelOutput(duplicate, "E1", "说明快照校验"),
		projectModelOutput("换一种方式说明快照变化时如何避免误用证据？", "E1", "说明快照校验"),
	}}
	service, _ := New(chat, store, DefaultConfig())
	history := []HistoryQuestion{{QuestionIndex: 1, QuestionText: "如何保证源码证据版本一致", AnswerText: "历史回答", TargetID: "other"}}
	out, err := service.Run(context.Background(), Request{Evidence: result, QuestionIndex: 2, History: history, AllowRewrite: true})
	if err != nil || chat.calls != 2 || !out.Metrics.Rewritten || store.saves != 1 {
		t.Fatalf("out=%+v calls=%d err=%v", out, chat.calls, err)
	}

	noRewriteChat := &scriptedQuestionChat{responses: []string{projectModelOutput(duplicate, "E1", "说明快照校验")}}
	service, _ = New(noRewriteChat, newFakeBasisStore(), DefaultConfig())
	if _, err = service.Run(context.Background(), Request{Evidence: result, QuestionIndex: 2, History: history}); !errors.Is(err, ErrDuplicateQuestion) || noRewriteChat.calls != 1 {
		t.Fatalf("duplicate err=%v calls=%d", err, noRewriteChat.calls)
	}
}

func TestServiceAllowsSameTargetWithDifferentCoverageKey(t *testing.T) {
	question := syntheticQuestionPlan(plan.ProjectGrounded, strategy.NewTopic)
	result := syntheticStage43Result(question, qplan.StatusFound, 1)
	chat := &scriptedQuestionChat{responses: []string{projectModelOutput("同一目标下另一个机制的问题", "E1", "说明当前机制")}}
	service, _ := New(chat, newFakeBasisStore(), DefaultConfig())
	history := []HistoryQuestion{{
		QuestionIndex: 1, QuestionText: "之前的并发通信问题", AnswerText: "回答",
		TargetID: question.TargetID, CoverageKey: string(p.HashBytes([]byte("different-coverage"))),
		AssessmentPoints: []string{"说明当前机制"},
	}}
	out, err := service.Run(context.Background(), Request{Evidence: result, QuestionIndex: 2, History: history})
	if err != nil || out.Status != StatusGenerated || chat.calls != 1 {
		t.Fatalf("same target/different coverage rejected: out=%+v err=%v calls=%d", out, err, chat.calls)
	}
}

func TestServiceRewriteFeedbackChangesMessagesAndHonorsBudget(t *testing.T) {
	question := syntheticQuestionPlan(plan.ProjectGrounded, "")
	result := syntheticStage43Result(question, qplan.StatusFound, 1)
	history := []HistoryQuestion{{QuestionIndex: 1, QuestionText: "历史问题", AnswerText: "历史回答", TargetID: "other"}}
	chat := &scriptedQuestionChat{responses: []string{
		projectModelOutput("第一次输出", "E9", "说明当前目标"),
		projectModelOutput("第二次修正后的问题", "E1", "说明当前目标"),
	}}
	store := newFakeBasisStore()
	service, _ := New(chat, store, DefaultConfig())
	out, err := service.Run(context.Background(), Request{Evidence: result, QuestionIndex: 2, History: history, AllowRewrite: true})
	if err != nil || chat.calls != 2 || !out.Metrics.Rewritten || store.saves != 1 {
		t.Fatalf("out=%+v err=%v calls=%d", out, err, chat.calls)
	}
	if len(chat.users) != 2 || chat.users[0] == chat.users[1] || strings.Contains(chat.users[0], "rewrite_feedback") ||
		!strings.Contains(chat.users[1], `"rewrite_feedback"`) || !strings.Contains(chat.users[1], "证据短 ID") ||
		!strings.Contains(chat.users[1], "历史问题") || !strings.Contains(chat.users[1], result.View.Context.Evidence[0].Path) {
		t.Fatalf("rewrite prompts not targeted: first=%s second=%s", chat.users[0], chat.users[1])
	}
	if out.Metrics.RewriteFeedback == "" || out.Metrics.RewriteFeedbackBytes == 0 ||
		out.Metrics.ChatCalls != 2 || out.Metrics.NewCodeRAGCalls != 0 || out.Metrics.NewEmbeddingCalls != 0 {
		t.Fatalf("rewrite metrics=%+v", out.Metrics)
	}
	evidenceDir := t.TempDir()
	if configured := os.Getenv("STAGE44_FIX_EVIDENCE_DIR"); configured != "" {
		evidenceDir = configured
		if !filepath.IsAbs(evidenceDir) {
			evidenceDir = filepath.Join("../../../../", evidenceDir)
		}
	}
	comparison, _ := json.MarshalIndent(map[string]any{
		"first_prompt": chat.users[0], "second_prompt": chat.users[1],
		"first_has_feedback":  strings.Contains(chat.users[0], `"rewrite_feedback"`),
		"second_has_feedback": strings.Contains(chat.users[1], `"rewrite_feedback"`),
		"feedback":            out.Metrics.RewriteFeedback, "feedback_bytes": out.Metrics.RewriteFeedbackBytes,
		"chat_calls": chat.calls, "new_code_rag_calls": out.Metrics.NewCodeRAGCalls,
		"new_embedding_calls": out.Metrics.NewEmbeddingCalls,
	}, "", "  ")
	if err := os.MkdirAll(evidenceDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evidenceDir, "rewrite-prompt-comparison.json"), comparison, 0600); err != nil {
		t.Fatal(err)
	}

	secondFailureChat := &scriptedQuestionChat{responses: []string{
		projectModelOutput("第一次输出", "E9", "说明当前目标"),
		projectModelOutput("第二次仍失败", "E9", "说明当前目标"),
	}}
	secondFailureStore := newFakeBasisStore()
	service, _ = New(secondFailureChat, secondFailureStore, DefaultConfig())
	_, err = service.Run(context.Background(), Request{Evidence: result, QuestionIndex: 2, History: history, AllowRewrite: true})
	if !errors.Is(err, ErrEvidenceReference) || secondFailureChat.calls != 2 || secondFailureStore.saves != 0 {
		t.Fatalf("second failure err=%v calls=%d saves=%d", err, secondFailureChat.calls, secondFailureStore.saves)
	}

	budgetChat := &scriptedQuestionChat{responses: []string{projectModelOutput("第一次输出", "E9", "说明当前目标")}}
	budgetStore := newFakeBasisStore()
	budgetService, _ := New(budgetChat, budgetStore, DefaultConfig())
	_, baseStats, err := budgetService.buildPrompt(question, result.View.Context, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	budgetService.config.MaxInputBytes = baseStats.inputBytes + 5
	_, err = budgetService.Run(context.Background(), Request{Evidence: result, QuestionIndex: 1, AllowRewrite: true})
	if !errors.Is(err, ErrInputBudget) || budgetChat.calls != 1 || budgetStore.saves != 0 {
		t.Fatalf("rewrite budget err=%v calls=%d saves=%d", err, budgetChat.calls, budgetStore.saves)
	}
}

func TestServiceRewriteFeedbackIsCategorySpecific(t *testing.T) {
	question := syntheticQuestionPlan(plan.ProjectGrounded, "")
	result := syntheticStage43Result(question, qplan.StatusFound, 1)
	tests := []struct {
		name    string
		first   string
		history []HistoryQuestion
		want    string
	}{
		{name: "json", first: `{"assessment_points":`, want: "JSON 结构或字段不合法"},
		{name: "required", first: `{"assessment_points":[{"description":"说明条件","kind":"reasoning","importance":"extension","evidence_refs":[],"evaluation_criteria":"说明理由","acceptable_alternatives":[]}],"question_text":"问题"}`, want: "缺少 importance=required"},
		{name: "reference", first: projectModelOutput("问题", "E9", "说明条件"), want: "证据短 ID"},
		{name: "duplicate", first: projectModelOutput("如何保证源码证据版本一致？", "E1", "说明条件"), history: []HistoryQuestion{{QuestionIndex: 1, QuestionText: "如何保证源码证据版本一致", AnswerText: "回答"}}, want: "可信历史内容重复"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			chat := &scriptedQuestionChat{responses: []string{test.first, projectModelOutput("修正后的问题", "E1", "新的说明")}}
			store := newFakeBasisStore()
			service, _ := New(chat, store, DefaultConfig())
			_, err := service.Run(context.Background(), Request{Evidence: result, QuestionIndex: 2, History: test.history, AllowRewrite: true})
			if err != nil || chat.calls != 2 || len(chat.users) != 2 || !strings.Contains(chat.users[1], test.want) {
				t.Fatalf("err=%v calls=%d second=%s", err, chat.calls, func() string {
					if len(chat.users) > 1 {
						return chat.users[1]
					}
					return ""
				}())
			}
		})
	}
}

func TestServiceRejectsAuthoritativeEvidenceMismatch(t *testing.T) {
	question := syntheticQuestionPlan(plan.ProjectGrounded, "")
	tests := []struct {
		name   string
		mutate func(*qplan.Result)
	}{
		{name: "view path", mutate: func(v *qplan.Result) { v.View.Context.Evidence[0].Path = "wrong.go" }},
		{name: "view bytes", mutate: func(v *qplan.Result) { v.View.Context.Evidence[0].EndByte++ }},
		{name: "view lines", mutate: func(v *qplan.Result) { v.View.Context.Evidence[0].EndLine++ }},
		{name: "view source", mutate: func(v *qplan.Result) { v.View.Context.Evidence[0].Source += "\nmodified" }},
		{name: "view source kind", mutate: func(v *qplan.Result) { v.View.Context.Evidence[0].SourceKind = topic.Documentation }},
		{name: "view evidence id", mutate: func(v *qplan.Result) {
			v.View.Context.Evidence[0].EvidenceID = string(p.HashBytes([]byte("missing")))
		}},
		{name: "missing full evidence", mutate: func(v *qplan.Result) { v.Retrieval.Evidence = nil }},
		{name: "authoritative source mutation", mutate: func(v *qplan.Result) { v.Retrieval.Evidence[0].Source += "\nmodified" }},
		{name: "authoritative hash", mutate: func(v *qplan.Result) {
			v.Retrieval.Evidence[0].Location.ContentHash = p.HashBytes([]byte("wrong"))
		}},
		{name: "duplicate evidence id", mutate: func(v *qplan.Result) {
			v.Retrieval.Evidence = append(v.Retrieval.Evidence, v.Retrieval.Evidence[0])
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := syntheticStage43Result(question, qplan.StatusFound, 1)
			test.mutate(&result)
			chat := &scriptedQuestionChat{responses: []string{projectModelOutput("问题", "E1", "说明条件")}}
			store := newFakeBasisStore()
			service, _ := New(chat, store, DefaultConfig())
			_, err := service.Run(context.Background(), Request{Evidence: result, QuestionIndex: 1})
			if !errors.Is(err, ErrEvidenceReference) || chat.calls != 0 || store.saves != 0 {
				t.Fatalf("err=%v calls=%d saves=%d", err, chat.calls, store.saves)
			}
		})
	}
}

func TestServiceRejectsEvidenceInNoMatchAndGeneral(t *testing.T) {
	projectQuestion := syntheticQuestionPlan(plan.ProjectGrounded, "")
	noMatch := syntheticStage43Result(projectQuestion, qplan.StatusNoMatch, 1)
	chat := &scriptedQuestionChat{}
	store := newFakeBasisStore()
	service, _ := New(chat, store, DefaultConfig())
	if _, err := service.Run(context.Background(), Request{Evidence: noMatch, QuestionIndex: 1}); !errors.Is(err, ErrInvalid) || chat.calls != 0 || store.saves != 0 {
		t.Fatalf("anomalous no_match err=%v calls=%d", err, chat.calls)
	}

	generalQuestion := syntheticQuestionPlan(plan.General, "")
	general := syntheticStage43Result(generalQuestion, qplan.StatusNotRequested, 0)
	source := syntheticStage43Result(projectQuestion, qplan.StatusFound, 1)
	general.View.Context.Evidence = source.View.Context.Evidence
	general.Retrieval.Evidence = source.Retrieval.Evidence
	chat = &scriptedQuestionChat{}
	store = newFakeBasisStore()
	service, _ = New(chat, store, DefaultConfig())
	if _, err := service.Run(context.Background(), Request{Evidence: general, QuestionIndex: 1}); !errors.Is(err, ErrInvalid) || chat.calls != 0 || store.saves != 0 {
		t.Fatalf("anomalous general err=%v calls=%d", err, chat.calls)
	}

	cleanNoMatch := syntheticStage43Result(projectQuestion, qplan.StatusNoMatch, 0)
	chat = &scriptedQuestionChat{responses: []string{projectModelOutput("中性问题", "E1", "说明条件")}}
	store = newFakeBasisStore()
	service, _ = New(chat, store, DefaultConfig())
	if _, err := service.Run(context.Background(), Request{Evidence: cleanNoMatch, QuestionIndex: 1}); !errors.Is(err, ErrEvidenceReference) || chat.calls != 1 || store.saves != 0 {
		t.Fatalf("no_match model ref err=%v calls=%d", err, chat.calls)
	}
}

func TestNoMatchBasisCannotCarryEvidenceRefs(t *testing.T) {
	question := syntheticQuestionPlan(plan.ProjectGrounded, "")
	result := syntheticStage43Result(question, qplan.StatusFound, 1)
	chat := &scriptedQuestionChat{responses: []string{projectModelOutput("问题", "E1", "说明条件")}}
	store := newFakeBasisStore()
	service, _ := New(chat, store, DefaultConfig())
	out, err := service.Run(context.Background(), Request{Evidence: result, QuestionIndex: 1})
	if err != nil {
		t.Fatal(err)
	}
	invalid := out.Basis
	invalid.SourceStatus = plan.EvidenceNoMatch
	invalid.SourceMode = plan.NeutralNoMatch
	if err := invalid.Seal(time.Now().UTC()); !errors.Is(err, plan.ErrQuestionBasisInvalid) {
		t.Fatalf("no_match basis with refs accepted: %v", err)
	}
}

func TestServiceSourceModesAndStrategies(t *testing.T) {
	tests := []struct {
		name     string
		source   plan.SourceIntent
		strategy strategy.Strategy
		status   qplan.Status
		evidence int
		output   string
	}{
		{name: "general", source: plan.General, status: qplan.StatusNotRequested, output: generalModelOutput("解释版本控制的通用边界", "说明通用版本控制原理")},
		{name: "partial", source: plan.ProjectGrounded, status: qplan.StatusPartial, evidence: 1, output: projectModelOutput("在当前不完整证据下，快照校验的关键条件是什么？", "E1", "仅基于现有证据说明条件")},
		{name: "no match", source: plan.ProjectGrounded, status: qplan.StatusNoMatch, output: generalModelOutput("哪些条件会影响快照证据的可信性？", "说明通用条件")},
		{name: "corrective", source: plan.ProjectGrounded, strategy: strategy.Corrective, status: qplan.StatusFound, evidence: 1, output: projectModelOutput("请重新推导版本变化时证据失效的条件", "E1", "说明版本校验")},
		{name: "clarification", source: plan.ProjectGrounded, strategy: strategy.Clarification, status: qplan.StatusFound, evidence: 1, output: projectModelOutput("你提到的版本一致具体依赖哪些配置？", "E1", "说明条件")},
		{name: "deepening", source: plan.ProjectGrounded, strategy: strategy.Deepening, status: qplan.StatusFound, evidence: 1, output: projectModelOutput("如何进一步处理并发更新下的一致性？", "E1", "分析并发边界")},
		{name: "new topic", source: plan.ProjectGrounded, strategy: strategy.NewTopic, status: qplan.StatusFound, evidence: 1, output: projectModelOutput("切换主题后，如何验证快照证据仍然对应当前问题？", "E1", "说明目标与证据绑定")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			question := syntheticQuestionPlan(test.source, test.strategy)
			result := syntheticStage43Result(question, test.status, test.evidence)
			chat := &scriptedQuestionChat{responses: []string{test.output}}
			store := newFakeBasisStore()
			service, _ := New(chat, store, DefaultConfig())
			out, err := service.Run(context.Background(), Request{Evidence: result, QuestionIndex: 1})
			if err != nil || chat.calls != 1 || out.Status != StatusGenerated {
				t.Fatalf("out=%+v err=%v calls=%d", out, err, chat.calls)
			}
			if out.Basis.SourceStatus == "" {
				t.Fatal("missing source status")
			}
		})
	}
}

func TestServiceSkipsStopAndHardErrorBeforeGeneration(t *testing.T) {
	for _, status := range []qplan.Status{qplan.StatusSkipped, qplan.StatusError} {
		chat := &scriptedQuestionChat{}
		store := newFakeBasisStore()
		service, _ := New(chat, store, DefaultConfig())
		out, err := service.Run(context.Background(), Request{Evidence: qplan.Result{Status: status}, QuestionIndex: 1})
		if status == qplan.StatusSkipped {
			if err != nil || out.Status != StatusSkipped || chat.calls != 0 || store.saves != 0 {
				t.Fatalf("skipped out=%+v err=%v calls=%d", out, err, chat.calls)
			}
		} else if !errors.Is(err, ErrEvidenceUnavailable) || chat.calls != 0 || store.saves != 0 {
			t.Fatalf("error out=%+v err=%v calls=%d", out, err, chat.calls)
		}
	}
}

func TestServiceInputBudgetAndSaveFailureReturnNoCandidate(t *testing.T) {
	question := syntheticQuestionPlan(plan.ProjectGrounded, "")
	result := syntheticStage43Result(question, qplan.StatusFound, 1)
	chat := &scriptedQuestionChat{responses: []string{projectModelOutput("问题", "E1", "说明条件")}}
	service, _ := New(chat, newFakeBasisStore(), Config{MaxInputBytes: 128, MaxHistory: 2, ModelProfile: "mock"})
	_, err := service.Run(context.Background(), Request{Evidence: result, QuestionIndex: 1})
	if !errors.Is(err, ErrInputBudget) || chat.calls != 0 {
		t.Fatalf("budget err=%v calls=%d", err, chat.calls)
	}

	store := newFakeBasisStore()
	store.saveErr = errors.New("injected save failure")
	chat = &scriptedQuestionChat{responses: []string{projectModelOutput("问题", "E1", "说明条件")}}
	service, _ = New(chat, store, DefaultConfig())
	out, err := service.Run(context.Background(), Request{Evidence: result, QuestionIndex: 1})
	if !errors.Is(err, ErrPersistence) || out.Candidate.QuestionText != "" {
		t.Fatalf("save out=%+v err=%v", out, err)
	}
}

func TestServiceDropsHistoryBeforeFailingFullInputBudget(t *testing.T) {
	question := syntheticQuestionPlan(plan.ProjectGrounded, strategy.NewTopic)
	result := syntheticStage43Result(question, qplan.StatusFound, 1)
	history := make([]HistoryQuestion, 0, 6)
	for i := 1; i <= 6; i++ {
		history = append(history, HistoryQuestion{
			QuestionIndex: int32(i), QuestionText: fmt.Sprintf("历史问题 %d", i),
			AnswerText: strings.Repeat("有界历史回答", 1000), TargetID: fmt.Sprintf("target-%d", i),
		})
	}
	chat := &scriptedQuestionChat{responses: []string{projectModelOutput("预算内保留关键历史后生成的问题", "E1", "说明当前目标")}}
	service, _ := New(chat, newFakeBasisStore(), DefaultConfig())
	out, err := service.Run(context.Background(), Request{Evidence: result, QuestionIndex: 7, History: history})
	if err != nil || chat.calls != 1 || out.Metrics.HistoryDropped == 0 {
		t.Fatalf("out=%+v err=%v calls=%d", out, err, chat.calls)
	}
}
