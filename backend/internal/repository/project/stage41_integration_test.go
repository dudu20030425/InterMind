package project_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
	repo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
	index "ai-eino-interview-agent/internal/service/project/indexing"
	projecttopic "ai-eino-interview-agent/internal/service/projecttopic"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type stage41PromptInput struct {
	Evidence []struct {
		RefID   string `json:"ref_id"`
		Path    string `json:"path"`
		Content string `json:"content"`
	} `json:"evidence"`
}

// stage41FixtureModel is a deterministic offline fixture. It reads the actual
// bounded navigation prompt and cites only short IDs supplied in that prompt.
type stage41FixtureModel struct {
	calls         int
	prompt        string
	output        string
	afterGenerate func()
	fixedOutput   string
}

func (m *stage41FixtureModel) Generate(_ context.Context, messages []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.calls++
	if len(messages) != 2 || messages[0].Role != schema.System || messages[1].Role != schema.User {
		return nil, errors.New("unexpected message layout")
	}
	m.prompt = messages[1].Content
	var input stage41PromptInput
	if err := json.Unmarshal([]byte(m.prompt), &input); err != nil {
		return nil, err
	}
	topics := []map[string]any{}
	add := func(name, ref, mechanism, tag, importance string) {
		if ref == "" {
			return
		}
		topics = append(topics, map[string]any{
			"name": name, "aliases": []string{}, "business_scenario": "基于当前项目版本的真实工程场景",
			"mechanisms":       []map[string]any{{"name": mechanism, "source_refs": []string{ref}}},
			"technical_tags":   []string{tag},
			"competencies":     []string{"mechanism_application", "systems_engineering"},
			"question_intents": []string{"mechanism"},
			"cognitive_depths": []string{"analyze"}, "importance": importance,
		})
	}
	var structured, codeRAG, engine, documentation, sourceText, pythonSource, dependency string
	for _, evidence := range input.Evidence {
		base := filepath.ToSlash(evidence.Path)
		switch {
		case strings.HasSuffix(base, "chatApp/agent_service/structured/runner.go") && structured == "":
			structured = evidence.RefID
		case strings.HasSuffix(base, "internal/service/coderag/source.go") && codeRAG == "":
			codeRAG = evidence.RefID
		case strings.HasSuffix(base, "api/handler/interview/mianshi/engine.go") && engine == "":
			engine = evidence.RefID
		case strings.HasSuffix(strings.ToLower(base), "readme.md") && documentation == "":
			documentation = evidence.RefID
		case (strings.HasSuffix(base, "notes.txt") || strings.HasSuffix(base, "docs/implementation.md")) && sourceText == "":
			sourceText = evidence.RefID
		case strings.HasSuffix(base, ".py") && pythonSource == "":
			pythonSource = evidence.RefID
		case strings.HasSuffix(base, "go.mod") && dependency == "":
			dependency = evidence.RefID
		}
	}
	add("有界结构化模型输出", structured, "Eino 结构化执行与严格文本输出", "Eino", "high")
	add("可信 Code RAG 源码快照", codeRAG, "READY 快照、原文与证据身份校验", "Code RAG", "high")
	add("面试会话生命周期", engine, "会话启动、回答与结束流程", "会话管理", "normal")
	add("项目说明中的能力描述", documentation, "README 描述的工程能力", "项目文档", "normal")
	add("普通文本说明", sourceText, "非 README 文本中的工程说明", "文本说明", "normal")
	add("Python 文本回退源码", pythonSource, "未能结构化解析的 Python 源码观察", "Python", "normal")
	add("依赖声明导航", dependency, "声明的框架或库依赖", "依赖管理", "normal")
	if m.fixedOutput != "" {
		m.output = m.fixedOutput
	} else {
		encoded, err := json.Marshal(map[string]any{"topics": topics})
		if err != nil {
			return nil, err
		}
		m.output = string(encoded)
	}
	if m.afterGenerate != nil {
		m.afterGenerate()
	}
	return schema.AssistantMessage(m.output, nil), nil
}

type stage41CountingStore struct {
	getCalls, saveCalls int
	saved               topic.TopicSet
}

func (s *stage41CountingStore) GetTopicSet(context.Context, p.Scope, string) (topic.TopicSet, error) {
	s.getCalls++
	if s.saved.TopicsHash == "" {
		return topic.TopicSet{}, repo.ErrNotFound
	}
	return s.saved, nil
}

func (s *stage41CountingStore) SaveTopicSet(_ context.Context, value topic.TopicSet) error {
	s.saveCalls++
	s.saved = value
	return nil
}

func (m *stage41FixtureModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("unexpected streaming call")
}

func (m *stage41FixtureModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func stage41Ready(t *testing.T, files map[string][]byte) (*repo.MySQL, p.Scope, *index.FixtureEmbedding, *index.FixtureIndex) {
	t.Helper()
	r := repo.NewOfflineRepositoryForTest(t)
	scope, _, _ := zipUpload(t, r, files)
	runParseWorker(t, r)
	embedding := index.NewFixtureEmbedding(8)
	store := index.NewFixtureIndex("stage41")
	if _, err := newIndexWorker(t, r, embedding, store).RunOnce(jobContext); err != nil {
		t.Fatal(err)
	}
	return r, scope, embedding, store
}

func readRealSourceFile(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("../../..", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestStage41RealSourceZIPToTopicReuse(t *testing.T) {
	files := map[string][]byte{}
	for _, name := range []string{
		"chatApp/agent_service/structured/runner.go",
		"internal/service/coderag/source.go",
		"api/handler/interview/mianshi/engine.go",
		"internal/service/interviewpersistence/service.go",
	} {
		files[name] = readRealSourceFile(t, name)
	}
	files["go.mod"] = readRealSourceFile(t, "go.mod")
	readme, err := os.ReadFile("../../../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	files["README.md"] = readme

	r, scope, embedding, store := stage41Ready(t, files)
	boundary, err := rag.NewFixtureBoundary(r, scope.OwnerID, rag.Registration{
		Target: store.Target(), Embedding: embedding.Spec(),
		Database: "private_test", Collection: "private_code_stage41",
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := boundary.PrepareFixture(jobContext, scope.ProjectID, scope.VersionID)
	if err != nil {
		t.Fatal(err)
	}
	modelImpl := &stage41FixtureModel{}
	profile := topic.DefaultProfile("fixture-stage41-v1")
	generator, err := projecttopic.NewGenerator(modelImpl, projecttopic.GeneratorConfig{Profile: profile, MaxMessageBytes: 96 * 1024})
	if err != nil {
		t.Fatal(err)
	}
	service, err := projecttopic.NewService(r, generator, projecttopic.DefaultServiceConfig())
	if err != nil {
		t.Fatal(err)
	}
	first, err := service.Ensure(jobContext, snapshot, profile)
	if err != nil || first.Status != topic.GenerationReady || first.Reused || first.ModelCalls != 1 || modelImpl.calls != 1 {
		t.Fatalf("first=%+v err=%v calls=%d", first, err, modelImpl.calls)
	}
	if len(first.Set.Topics) < 4 || first.Input.StructureBytes <= 0 || first.Input.SourceBytes <= 0 || first.Input.MessageBytes <= 0 || first.Input.TokenState != "UNKNOWN" {
		t.Fatalf("bounded input/topic stats: topics=%d input=%+v", len(first.Set.Topics), first.Input)
	}
	statuses := map[topic.SourceStatus]int{}
	readRefs := 0
	for _, value := range first.Set.Topics {
		statuses[value.SourceStatus]++
		refLocations := make([]string, 0, len(value.EvidenceRefs))
		for _, ref := range value.EvidenceRefs {
			if ref.ChunkID == "" || ref.Location.VersionID != scope.VersionID {
				t.Fatal("invalid evidence binding", ref)
			}
			location, raw, err := r.ReadReadyChunkSource(jobContext, scope, ref.ChunkID)
			if err != nil || !reflect.DeepEqual(location, ref.Location) || d.SourceEvidenceID(scope, location) != ref.EvidenceID || p.HashBytes(raw) != location.ContentHash {
				t.Fatalf("authoritative readback: %v", err)
			}
			readRefs++
			refLocations = append(refLocations, ref.Location.Path+":"+ref.EvidenceID)
		}
		mechanisms := make([]string, 0, len(value.Mechanisms))
		for _, mechanism := range value.Mechanisms {
			mechanisms = append(mechanisms, mechanism.Name+"["+string(mechanism.SourceStatus)+"]")
		}
		t.Logf("topic=%q status=%s tags=%v mechanisms=%v evidence=%v", value.Name, value.SourceStatus, value.TechnicalTags, mechanisms, refLocations)
	}
	if statuses[topic.SourceObserved] == 0 || statuses[topic.SourceDocumented] == 0 || statuses[topic.SourceCandidate] == 0 || readRefs == 0 {
		t.Fatalf("source distribution=%v refs=%d", statuses, readRefs)
	}
	evidenceDir := evidenceOutputDir(t, "STAGE41_FIX_EVIDENCE_DIR")
	savedJSON, _ := json.MarshalIndent(first.Set, "", "  ")
	writeEvidenceBytes(t, evidenceDir, "e2e-model-input.json", []byte(modelImpl.prompt))
	writeEvidenceBytes(t, evidenceDir, "e2e-model-output.json", []byte(modelImpl.output))
	writeEvidenceBytes(t, evidenceDir, "e2e-saved-topic-set.json", savedJSON)
	second, err := service.Ensure(jobContext, snapshot, profile)
	if err != nil || second.Status != topic.GenerationReused || !second.Reused || second.ModelCalls != 0 || modelImpl.calls != 1 || second.Set.TopicsHash != first.Set.TopicsHash {
		t.Fatalf("reuse=%+v err=%v calls=%d", second, err, modelImpl.calls)
	}
	t.Logf("scope=%+v original=%+v candidates=%d modules=%d refs=%d excluded=%d structure_bytes=%d source_bytes=%d prompt_bytes=%d topics=%d statuses=%v readback_refs=%d nav_ms=%.3f generation_ms=%.3f save_ms=%.3f readback_ms=%.3f",
		scope, first.Input, first.Input.CandidateFiles+first.Input.CandidateSymbols, first.Input.CandidateModules, first.Input.RepresentativeRefs, first.Input.ExcludedCandidates, first.Input.StructureBytes, first.Input.SourceBytes, first.Input.MessageBytes, len(first.Set.Topics), statuses, readRefs,
		float64(first.Navigation.Microseconds())/1000, float64(first.Generation.Microseconds())/1000, float64(first.Save.Microseconds())/1000, float64(first.Readback.Microseconds())/1000)
}

func TestStage41TextFallbackStaysDocumented(t *testing.T) {
	files := map[string][]byte{
		"README.md":              []byte("# 文本项目\n\n项目说明只描述异步任务处理，没有可用的 AST 源码。\n"),
		"notes.txt":              []byte("Asynchronous answer handling is described here but no implementation is present.\n"),
		"docs/implementation.md": []byte("# Implementation notes\n\nThe worker is described in prose only.\n"),
		"service.py":             []byte("def handle_answer(value):\n    return value.strip()\n"),
	}
	r, scope, embedding, store := stage41Ready(t, files)
	boundary, err := rag.NewFixtureBoundary(r, scope.OwnerID, rag.Registration{
		Target: store.Target(), Embedding: embedding.Spec(),
		Database: "private_test", Collection: "private_code_stage41_text",
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := boundary.PrepareFixture(jobContext, scope.ProjectID, scope.VersionID)
	if err != nil {
		t.Fatal(err)
	}
	modelImpl := &stage41FixtureModel{}
	profile := topic.DefaultProfile("fixture-stage41-text-v1")
	generator, _ := projecttopic.NewGenerator(modelImpl, projecttopic.GeneratorConfig{Profile: profile, MaxMessageBytes: 96 * 1024})
	service, _ := projecttopic.NewService(r, generator, projecttopic.DefaultServiceConfig())
	result, err := service.Ensure(jobContext, snapshot, profile)
	if err != nil || result.Status != topic.GenerationReady {
		t.Fatal(result, err)
	}
	statuses := map[string]topic.SourceStatus{}
	for _, value := range result.Set.Topics {
		statuses[value.Name] = value.SourceStatus
		t.Logf("text-fallback topic=%q status=%s", value.Name, value.SourceStatus)
	}
	if statuses["普通文本说明"] != topic.SourceDocumented || statuses["Python 文本回退源码"] != topic.SourceObserved || len(result.Set.Topics) == 0 {
		t.Fatalf("text/source classification=%v", statuses)
	}
}

func TestStage41FixProfileMismatchHasNoSideEffects(t *testing.T) {
	files := map[string][]byte{
		"chatApp/agent_service/structured/runner.go": readRealSourceFile(t, "chatApp/agent_service/structured/runner.go"),
		"README.md": []byte("# project\n\nStructured output is described here.\n"),
	}
	r, scope, embedding, store := stage41Ready(t, files)
	boundary, err := rag.NewFixtureBoundary(r, scope.OwnerID, rag.Registration{
		Target: store.Target(), Embedding: embedding.Spec(),
		Database: "private_test", Collection: "private_code_stage41_mismatch",
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := boundary.PrepareFixture(jobContext, scope.ProjectID, scope.VersionID)
	if err != nil {
		t.Fatal(err)
	}
	modelImpl := &stage41FixtureModel{}
	generatorProfile := topic.DefaultProfile("fixture-stage41-generator-b")
	requestProfile := topic.DefaultProfile("fixture-stage41-request-a")
	generator, _ := projecttopic.NewGenerator(modelImpl, projecttopic.GeneratorConfig{Profile: generatorProfile, MaxMessageBytes: 96 * 1024})
	service, _ := projecttopic.NewService(r, generator, projecttopic.DefaultServiceConfig())
	_, err = service.Ensure(jobContext, snapshot, requestProfile)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "profile") {
		t.Fatalf("mismatch error=%v", err)
	}
	if modelImpl.calls != 0 {
		t.Fatalf("mismatch called model %d times", modelImpl.calls)
	}
	if _, err = r.GetTopicSet(jobContext, scope, generatorProfile.ID()); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("mismatch wrote generator profile: %v", err)
	}
}

func TestStage41FixCandidateFileBudgetAppliesToPriorityFiles(t *testing.T) {
	files := map[string][]byte{
		"README.md":              []byte("# project\n\nREADME navigation.\n"),
		"docs/implementation.md": []byte("# implementation\n\nDesign notes only.\n"),
		"docs/operations.md":     []byte("# operations\n\nOperational notes only.\n"),
		"notes.txt":              []byte("Plain text design notes.\n"),
		"go.mod":                 []byte("module example.test/project\n\ngo 1.24\n"),
	}
	r, scope, embedding, store := stage41Ready(t, files)
	boundary, err := rag.NewFixtureBoundary(r, scope.OwnerID, rag.Registration{
		Target: store.Target(), Embedding: embedding.Spec(),
		Database: "private_test", Collection: "private_code_stage41_budget",
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := boundary.PrepareFixture(jobContext, scope.ProjectID, scope.VersionID)
	if err != nil {
		t.Fatal(err)
	}
	opts := rag.DefaultTopicNavigationOptions()
	opts.MaxCandidateFiles = 1
	navigation, err := snapshot.NavigateTopics(jobContext, opts)
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]bool{}
	for _, ref := range navigation.References {
		paths[ref.Location.Path] = true
	}
	if len(paths) > opts.MaxCandidateFiles {
		t.Fatalf("references escaped bounded file set: %v", paths)
	}
}

func TestStage41FixSnapshotInvalidationAfterGenerationIsNotSaved(t *testing.T) {
	files := map[string][]byte{
		"chatApp/agent_service/structured/runner.go": readRealSourceFile(t, "chatApp/agent_service/structured/runner.go"),
		"README.md": []byte("# project\n\nStructured output is described here.\n"),
	}
	r, scope, embedding, indexStore := stage41Ready(t, files)
	boundary, err := rag.NewFixtureBoundary(r, scope.OwnerID, rag.Registration{
		Target: indexStore.Target(), Embedding: embedding.Spec(),
		Database: "private_test", Collection: "private_code_stage41_stale",
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := boundary.PrepareFixture(jobContext, scope.ProjectID, scope.VersionID)
	if err != nil {
		t.Fatal(err)
	}
	modelImpl := &stage41FixtureModel{}
	modelImpl.afterGenerate = func() {
		if err := r.DeleteProject(jobContext, scope.OwnerID, scope.ProjectID); err != nil {
			t.Fatal(err)
		}
	}
	profile := topic.DefaultProfile("fixture-stage41-stale")
	generator, _ := projecttopic.NewGenerator(modelImpl, projecttopic.GeneratorConfig{Profile: profile, MaxMessageBytes: 96 * 1024})
	store := &stage41CountingStore{}
	service, _ := projecttopic.NewService(store, generator, projecttopic.DefaultServiceConfig())
	result, err := service.Ensure(jobContext, snapshot, profile)
	if err == nil || result.Status == topic.GenerationReady {
		t.Fatalf("stale snapshot returned success: %+v", result)
	}
	if store.saveCalls != 0 {
		t.Fatalf("stale snapshot reached save %d times", store.saveCalls)
	}
}

func TestStage41FixLegalEmptySetReuseDoesNotCallModel(t *testing.T) {
	files := map[string][]byte{
		"chatApp/agent_service/structured/runner.go": readRealSourceFile(t, "chatApp/agent_service/structured/runner.go"),
		"README.md": []byte("# project\n\nStructured output is described here.\n"),
	}
	r, scope, embedding, indexStore := stage41Ready(t, files)
	boundary, err := rag.NewFixtureBoundary(r, scope.OwnerID, rag.Registration{
		Target: indexStore.Target(), Embedding: embedding.Spec(),
		Database: "private_test", Collection: "private_code_stage41_empty",
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := boundary.PrepareFixture(jobContext, scope.ProjectID, scope.VersionID)
	if err != nil {
		t.Fatal(err)
	}
	modelImpl := &stage41FixtureModel{fixedOutput: `{"topics":[]}`}
	profile := topic.DefaultProfile("fixture-stage41-empty")
	generator, _ := projecttopic.NewGenerator(modelImpl, projecttopic.GeneratorConfig{Profile: profile, MaxMessageBytes: 96 * 1024})
	service, _ := projecttopic.NewService(r, generator, projecttopic.DefaultServiceConfig())
	first, err := service.Ensure(jobContext, snapshot, profile)
	if err != nil || first.Status != topic.GenerationReady || len(first.Set.Topics) != 0 || modelImpl.calls != 1 {
		t.Fatalf("first empty=%+v err=%v calls=%d", first, err, modelImpl.calls)
	}
	second, err := service.Ensure(jobContext, snapshot, profile)
	if err != nil || second.Status != topic.GenerationReused || len(second.Set.Topics) != 0 || modelImpl.calls != 1 {
		t.Fatalf("reused empty=%+v err=%v calls=%d", second, err, modelImpl.calls)
	}
}

func TestStage41FixDeletedSnapshotCannotBeReused(t *testing.T) {
	files := map[string][]byte{
		"chatApp/agent_service/structured/runner.go": readRealSourceFile(t, "chatApp/agent_service/structured/runner.go"),
		"README.md": []byte("# project\n\nStructured output is described here.\n"),
	}
	r, scope, embedding, indexStore := stage41Ready(t, files)
	boundary, err := rag.NewFixtureBoundary(r, scope.OwnerID, rag.Registration{
		Target: indexStore.Target(), Embedding: embedding.Spec(),
		Database: "private_test", Collection: "private_code_stage41_deleted",
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := boundary.PrepareFixture(jobContext, scope.ProjectID, scope.VersionID)
	if err != nil {
		t.Fatal(err)
	}
	modelImpl := &stage41FixtureModel{fixedOutput: `{"topics":[]}`}
	profile := topic.DefaultProfile("fixture-stage41-deleted")
	generator, _ := projecttopic.NewGenerator(modelImpl, projecttopic.GeneratorConfig{Profile: profile, MaxMessageBytes: 96 * 1024})
	service, _ := projecttopic.NewService(r, generator, projecttopic.DefaultServiceConfig())
	if first, err := service.Ensure(jobContext, snapshot, profile); err != nil || first.Status != topic.GenerationReady || modelImpl.calls != 1 {
		t.Fatalf("initial=%+v err=%v calls=%d", first, err, modelImpl.calls)
	}
	if err := r.DeleteProject(jobContext, scope.OwnerID, scope.ProjectID); err != nil {
		t.Fatal(err)
	}
	second, err := service.Ensure(jobContext, snapshot, profile)
	if err == nil || second.Reused || modelImpl.calls != 1 {
		t.Fatalf("deleted snapshot reuse=%+v err=%v calls=%d", second, err, modelImpl.calls)
	}
}

func TestStage41FixCorruptMarkerDoesNotGenerate(t *testing.T) {
	files := map[string][]byte{
		"chatApp/agent_service/structured/runner.go": readRealSourceFile(t, "chatApp/agent_service/structured/runner.go"),
		"README.md": []byte("# project\n\nStructured output is described here.\n"),
	}
	r, scope, embedding, indexStore := stage41Ready(t, files)
	version, err := r.GetVersion(jobContext, scope)
	if err != nil {
		t.Fatal(err)
	}
	counts := string(version.Counts)
	if counts == "" || counts == "null" {
		counts = "{}"
	}
	counts = strings.TrimSuffix(counts, "}") + `,"TopicGenerations":"corrupt"}`
	if err := r.Stage41SetVersionCountsForTest(scope, []byte(counts)); err != nil {
		t.Fatal(err)
	}
	boundary, err := rag.NewFixtureBoundary(r, scope.OwnerID, rag.Registration{
		Target: indexStore.Target(), Embedding: embedding.Spec(),
		Database: "private_test", Collection: "private_code_stage41_corrupt",
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := boundary.PrepareFixture(jobContext, scope.ProjectID, scope.VersionID)
	if err != nil {
		t.Fatal(err)
	}
	modelImpl := &stage41FixtureModel{fixedOutput: `{"topics":[]}`}
	profile := topic.DefaultProfile("fixture-stage41-corrupt")
	generator, _ := projecttopic.NewGenerator(modelImpl, projecttopic.GeneratorConfig{Profile: profile, MaxMessageBytes: 96 * 1024})
	service, _ := projecttopic.NewService(r, generator, projecttopic.DefaultServiceConfig())
	result, err := service.Ensure(jobContext, snapshot, profile)
	if !errors.Is(err, repo.ErrIntegrity) || modelImpl.calls != 0 || result.Status == topic.GenerationReady {
		t.Fatalf("corrupt marker result=%+v err=%v calls=%d", result, err, modelImpl.calls)
	}
}
