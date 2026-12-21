package projecttopic

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type fixtureTopicModel struct {
	content  string
	calls    int
	block    bool
	messages []*schema.Message
}

func (m *fixtureTopicModel) Generate(ctx context.Context, messages []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.calls++
	m.messages = append([]*schema.Message(nil), messages...)
	if m.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return schema.AssistantMessage(m.content, nil), nil
}

func (m *fixtureTopicModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("unexpected streaming call")
}

func (m *fixtureTopicModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func navigationForTests(scope p.Scope, profile topic.Profile) topic.Navigation {
	refs := []topic.NavigationReference{}
	for i, spec := range []struct {
		ref    string
		status topic.SourceStatus
		kind   topic.SourceKind
		path   string
		text   string
	}{
		{"R1", topic.SourceObserved, topic.SourceFile, "internal/service/worker.go", "func Run(ctx context.Context) error { return nil }"},
		{"R2", topic.SourceDocumented, topic.Documentation, "README.md", "Worker retries asynchronous jobs."},
		{"R3", topic.SourceCandidate, topic.Dependency, "go.mod", "require example.com/queue v1.0.0"},
	} {
		fileHash := p.HashBytes([]byte(spec.path))
		contentHash := p.HashBytes([]byte(spec.text))
		loc := p.SourceLocation{Locator: p.Locator{VersionID: scope.VersionID, FileID: uint64(i + 1), Path: spec.path, FileHash: fileHash, ByteSpan: p.ByteSpan{StartByte: 0, EndByte: uint64(len(spec.text))}, ContentHash: contentHash}, StartLine: 1, EndLine: 1}
		refs = append(refs, topic.NavigationReference{RefID: spec.ref, SourceRef: topic.SourceRef{EvidenceID: string(p.HashBytes([]byte(spec.ref + spec.path))), ChunkID: string(p.HashBytes([]byte("chunk" + spec.ref))), Status: spec.status, Kind: spec.kind, Location: loc}, Content: spec.text})
	}
	return topic.Navigation{
		Scope: scope, Original: topic.ProjectStats{Files: 20, Symbols: 80, Occurrences: 120, Chunks: 40, SourceBytes: 100000},
		Candidates: []topic.Candidate{
			{CandidateID: string(p.HashBytes([]byte("candidate-1"))), Kind: topic.CandidateFunction, Module: "internal/service", Path: "internal/service/worker.go", QualifiedName: "Run", ReferenceIDs: []string{"R1"}},
			{CandidateID: string(p.HashBytes([]byte("candidate-2"))), Kind: topic.CandidateDocumentation, Module: ".", Path: "README.md", ReferenceIDs: []string{"R2"}},
			{CandidateID: string(p.HashBytes([]byte("candidate-3"))), Kind: topic.CandidateDependency, Module: ".", Path: "go.mod", Declaration: "example.com/queue", ReferenceIDs: []string{"R3"}},
		},
		References: refs, StructureBytes: 512, ExcludedCandidates: 2,
	}
}

const validTopicJSON = `{"topics":[{"name":"异步任务重试","aliases":["后台重试"],"business_scenario":"异步任务失败后的可靠性处理","mechanisms":[{"name":"后台任务执行","source_refs":["R1"]},{"name":"重试说明","source_refs":["R2"]}],"technical_tags":["Go","异步任务"],"competencies":["mechanism_application","systems_engineering"],"question_intents":["reliability_boundary"],"cognitive_depths":["analyze"],"importance":"high"},{"name":"队列依赖","aliases":[],"business_scenario":"依赖声明中的导航线索","mechanisms":[{"name":"队列库声明","source_refs":["R3"]}],"technical_tags":["消息队列"],"competencies":["knowledge"],"question_intents":["selection_tradeoff"],"cognitive_depths":["evaluate"],"importance":"normal"}]}`

func TestGeneratorMapsModelRefsToTrustedStatuses(t *testing.T) {
	scope := p.Scope{OwnerID: 7, ProjectID: 9, VersionID: 11}
	profile := topic.DefaultProfile("fixture-topic-model")
	mock := &fixtureTopicModel{content: validTopicJSON}
	generator, err := NewGenerator(mock, GeneratorConfig{Profile: profile, MaxMessageBytes: 32 * 1024})
	if err != nil {
		t.Fatal(err)
	}
	result := generator.Generate(context.Background(), navigationForTests(scope, profile))
	if result.Status != topic.GenerationReady || mock.calls != 1 || result.ModelCalls != 1 || len(result.Set.Topics) != 2 {
		t.Fatalf("result=%+v calls=%d", result, mock.calls)
	}
	byName := map[string]topic.ProjectTopic{}
	for _, value := range result.Set.Topics {
		byName[value.Name] = value
	}
	if got := byName["异步任务重试"]; got.SourceStatus != topic.SourceObserved || got.Mechanisms[0].SourceStatus != topic.SourceObserved || got.Mechanisms[1].SourceStatus != topic.SourceDocumented {
		t.Fatalf("mixed source statuses not preserved: %+v", got)
	}
	if got := byName["队列依赖"]; got.SourceStatus != topic.SourceCandidate {
		t.Fatalf("dependency upgraded: %+v", got)
	}
	if result.Set.Input.MessageBytes <= 0 || result.Set.Input.TokenState != "UNKNOWN" || result.Set.Input.ExcludedCandidates != 2 {
		t.Fatalf("input stats: %+v", result.Set.Input)
	}
}

func TestGeneratorStrictOutputAndBudget(t *testing.T) {
	scope := p.Scope{OwnerID: 7, ProjectID: 9, VersionID: 11}
	profile := topic.DefaultProfile("fixture-topic-model")
	for name, content := range map[string]string{
		"unknown_ref":   strings.Replace(validTopicJSON, `"source_refs":["R1"]`, `"source_refs":["R99"]`, 1),
		"unknown_field": strings.Replace(validTopicJSON, `"topics":[`, `"extra":"x","topics":[`, 1),
		"missing_field": strings.Replace(validTopicJSON, `"aliases":[],`, ``, 1),
		"fenced":        "```json\n" + validTopicJSON + "\n```",
	} {
		t.Run(name, func(t *testing.T) {
			mock := &fixtureTopicModel{content: content}
			generator, _ := NewGenerator(mock, GeneratorConfig{Profile: profile, MaxMessageBytes: 32 * 1024})
			result := generator.Generate(context.Background(), navigationForTests(scope, profile))
			if result.Status != topic.GenerationFailed || mock.calls != 1 || len(result.Set.Topics) != 0 {
				t.Fatalf("invalid output accepted: %+v", result)
			}
		})
	}
	mock := &fixtureTopicModel{content: validTopicJSON}
	generator, _ := NewGenerator(mock, GeneratorConfig{Profile: profile, MaxMessageBytes: 1024})
	result := generator.Generate(context.Background(), navigationForTests(scope, profile))
	if result.Status != topic.GenerationFailed || mock.calls != 0 || !strings.Contains(result.Reason, ErrBudget.Error()) {
		t.Fatalf("budget=%+v calls=%d", result, mock.calls)
	}
}

func TestGeneratorCancellationIsNotSuccess(t *testing.T) {
	scope := p.Scope{OwnerID: 7, ProjectID: 9, VersionID: 11}
	profile := topic.DefaultProfile("fixture-topic-model")
	mock := &fixtureTopicModel{block: true}
	generator, _ := NewGenerator(mock, GeneratorConfig{Profile: profile, MaxMessageBytes: 32 * 1024})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	result := generator.Generate(ctx, navigationForTests(scope, profile))
	if result.Status != topic.GenerationCancelled || !errors.Is(ctx.Err(), context.DeadlineExceeded) || mock.calls != 1 {
		t.Fatalf("cancellation=%+v", result)
	}
}

func TestGeneratorKeepsSameNameDifferentMechanismsSeparate(t *testing.T) {
	scope := p.Scope{OwnerID: 7, ProjectID: 9, VersionID: 11}
	profile := topic.DefaultProfile("fixture-topic-model")
	content := `{"topics":[{"name":"会话处理","aliases":[],"business_scenario":"并发会话消费","mechanisms":[{"name":"Channel 消费","source_refs":["R1"]}],"technical_tags":["Go 并发"],"competencies":["mechanism_application"],"question_intents":["mechanism"],"cognitive_depths":["analyze"],"importance":"high"},{"name":"会话处理","aliases":[],"business_scenario":"会话持久化","mechanisms":[{"name":"数据库事务","source_refs":["R2"]}],"technical_tags":["事务"],"competencies":["systems_engineering"],"question_intents":["reliability_boundary"],"cognitive_depths":["evaluate"],"importance":"normal"}]}`
	mock := &fixtureTopicModel{content: content}
	generator, _ := NewGenerator(mock, GeneratorConfig{Profile: profile, MaxMessageBytes: 32 * 1024})
	result := generator.Generate(context.Background(), navigationForTests(scope, profile))
	if result.Status != topic.GenerationReady || len(result.Set.Topics) != 2 || result.Set.Topics[0].TopicID == result.Set.Topics[1].TopicID {
		t.Fatalf("same-name mechanisms collapsed: %+v", result)
	}
}

func TestGeneratorMergesExactDuplicatesAsSets(t *testing.T) {
	scope := p.Scope{OwnerID: 7, ProjectID: 9, VersionID: 11}
	profile := topic.DefaultProfile("fixture-topic-model")
	content := `{"topics":[{"name":"会话处理","aliases":["消费"],"business_scenario":"并发会话消费","mechanisms":[{"name":"Channel 消费","source_refs":["R1"]}],"technical_tags":["Go 并发"],"competencies":["mechanism_application","systems_engineering"],"question_intents":["mechanism"],"cognitive_depths":["analyze"],"importance":"normal"},{"name":" 会话处理 ","aliases":["消费"],"business_scenario":"并发会话消费的可靠性说明","mechanisms":[{"name":"channel   消费","source_refs":["R2"]}],"technical_tags":["go 并发"],"competencies":["systems_engineering","mechanism_application"],"question_intents":["mechanism","reliability_boundary"],"cognitive_depths":["analyze","evaluate"],"importance":"high"}]}`
	mock := &fixtureTopicModel{content: content}
	generator, _ := NewGenerator(mock, GeneratorConfig{Profile: profile, MaxMessageBytes: 32 * 1024})
	result := generator.Generate(context.Background(), navigationForTests(scope, profile))
	if result.Status != topic.GenerationReady || len(result.Set.Topics) != 1 {
		t.Fatalf("exact duplicate merge failed: %+v", result)
	}
	got := result.Set.Topics[0]
	if len(got.Mechanisms) != 1 || len(got.Mechanisms[0].EvidenceIDs) != 2 || len(got.Competencies) != 2 || len(got.QuestionIntents) != 2 || len(got.CognitiveDepths) != 2 || len(got.TechnicalTags) != 1 || len(got.Aliases) != 1 {
		t.Fatalf("merged topic not normalized as sets: %+v", got)
	}
}

func TestGeneratorRejectsStrictTokenBudgetWithoutCounter(t *testing.T) {
	profile := topic.DefaultProfile("fixture-topic-model")
	if _, err := NewGenerator(&fixtureTopicModel{content: validTopicJSON}, GeneratorConfig{Profile: profile, MaxMessageBytes: 32 * 1024, MaxTokenCount: 100}); err == nil {
		t.Fatal("strict token budget without counter was accepted")
	}
}

func TestGeneratorPromptUsesTwentyFourTopicLimit(t *testing.T) {
	scope := p.Scope{OwnerID: 7, ProjectID: 9, VersionID: 11}
	profile := topic.DefaultProfile("fixture-topic-model")
	mock := &fixtureTopicModel{content: validTopicJSON}
	generator, _ := NewGenerator(mock, GeneratorConfig{Profile: profile, MaxMessageBytes: 32 * 1024})
	result := generator.Generate(context.Background(), navigationForTests(scope, profile))
	if result.Status != topic.GenerationReady || len(mock.messages) != 2 {
		t.Fatalf("generation=%+v", result)
	}
	if !strings.Contains(mock.messages[1].Content, "3 至 24 个") {
		t.Fatalf("prompt limit mismatch: %s", mock.messages[1].Content)
	}
	if !strings.Contains(mock.messages[0].Content, "remember") {
		t.Fatalf("cognitive depth prompt missing remember: %s", mock.messages[0].Content)
	}
}
