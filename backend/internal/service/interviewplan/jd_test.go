package interviewplan

import (
	"context"
	"errors"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type jdFixtureModel struct {
	response string
	err      error
	calls    int
}

func (m *jdFixtureModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	m.calls++
	if m.err != nil {
		return nil, m.err
	}
	return schema.AssistantMessage(m.response, nil), nil
}

func (m *jdFixtureModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("stream is not used")
}

func (m *jdFixtureModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func jdTopic(t *testing.T, scope p.Scope, profile topic.Profile, name, mechanism string, tags []string) topic.ProjectTopic {
	t.Helper()
	evidenceID := string(p.HashBytes([]byte(name + mechanism)))
	fileHash := p.HashBytes([]byte(name + ".go"))
	contentHash := p.HashBytes([]byte(mechanism))
	value := topic.ProjectTopic{
		TopicID: string(p.HashBytes([]byte("topic:" + name))), ProjectID: scope.ProjectID,
		ProjectVersionID: scope.VersionID, TopicProfile: profile.ID(), Name: name,
		Aliases: []string{}, BusinessScenario: "同一真实项目中的工程场景",
		Mechanisms:    []topic.Mechanism{{Name: mechanism, EvidenceIDs: []string{evidenceID}}},
		TechnicalTags: tags, Competencies: []topic.Competency{topic.CompetencyMechanism, topic.SystemsEngineering},
		QuestionIntents: []topic.QuestionIntent{topic.IntentMechanism, topic.IntentReliability},
		CognitiveDepths: []topic.CognitiveDepth{topic.DepthAnalyze, topic.DepthEvaluate},
		Importance:      topic.Important,
		EvidenceRefs: []topic.SourceRef{{
			EvidenceID: evidenceID, ChunkID: string(p.HashBytes([]byte("chunk:" + name + mechanism))),
			Status: topic.SourceObserved, Kind: topic.SourceFile,
			Location: p.SourceLocation{
				Locator: p.Locator{
					VersionID: scope.VersionID, FileID: uint64(len(name) + 1),
					Path: "internal/" + name + ".go", FileHash: fileHash,
					ByteSpan:    p.ByteSpan{StartByte: 0, EndByte: uint64(len(mechanism))},
					ContentHash: contentHash,
				},
				StartLine: 1, EndLine: 1,
			},
		}},
	}
	if err := topic.NormalizeProjectTopic(&value, scope, profile); err != nil || value.Validate(scope, profile) != nil {
		t.Fatalf("topic fixture: %v", err)
	}
	return value
}

func jdPlanFixture(t *testing.T) (topic.TopicSet, plan.BuildInput) {
	t.Helper()
	scope := p.Scope{OwnerID: 7, ProjectID: 9, VersionID: 11}
	profile := topic.DefaultProfile("optimization03-jd")
	set := topic.TopicSet{
		Scope: scope, Profile: profile, Status: topic.GenerationReady,
		Topics: []topic.ProjectTopic{
			jdTopic(t, scope, profile, "代码检索增强", "向量与关键词融合", []string{"RAG", "检索"}),
			jdTopic(t, scope, profile, "Eino Agent", "结构化模型执行与工具调用", []string{"Agent", "Tool Calling"}),
			jdTopic(t, scope, profile, "Go 并发处理", "Channel 生产者消费者", []string{"Go", "并发"}),
			jdTopic(t, scope, profile, "MySQL 持久化", "事务与索引", []string{"MySQL", "数据库"}),
			jdTopic(t, scope, profile, "服务稳定性", "超时重试与可观测性", []string{"服务稳定性", "可观测性"}),
		},
		GeneratedAt: time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC), ModelCalls: 1,
	}
	set.Normalize()
	set.TopicsHash = topic.TopicsHash(set.Topics)
	input := plan.BuildInput{
		Scope:     ip.Scope{UserID: 7, ReportID: 33, SessionID: "opt3-jd"},
		ProjectID: scope.ProjectID, ProjectVersionID: scope.VersionID,
		TopicProfile: profile.ID(), TopicsHash: set.TopicsHash,
		InterviewType: "专项面试", Difficulty: "高级", Topics: set,
		Now: time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC),
	}
	return set, input
}

func parseAndBuildJDPlan(t *testing.T, input plan.BuildInput, response string) plan.TopicPlan {
	t.Helper()
	chatModel := &jdFixtureModel{response: response}
	planner, err := NewJDPlanner(chatModel)
	if err != nil {
		t.Fatal(err)
	}
	targets, err := planner.Parse(context.Background(), "岗位职责与技术要求", "Python")
	if err != nil || chatModel.calls != 1 {
		t.Fatalf("parse=%+v calls=%d err=%v", targets, chatModel.calls, err)
	}
	input.Targets = targets
	value, err := plan.Build(input)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestJDDrivenPlanningPrioritizesDifferentRoles(t *testing.T) {
	_, input := jdPlanFixture(t)
	set := input.Topics
	agentPlan := parseAndBuildJDPlan(t, input, `{"targets":[{"name":"Agent","priority":"high","kind":"technical","competencies":["mechanism_application"]},{"name":"RAG","priority":"high","kind":"technical","competencies":["knowledge"]},{"name":"Tool Calling","priority":"high","kind":"technical","competencies":["systems_engineering"]}]}`)
	goPlan := parseAndBuildJDPlan(t, input, `{"targets":[{"name":"Go 并发","priority":"high","kind":"technical","competencies":["systems_engineering"]},{"name":"数据库","priority":"high","kind":"technical","competencies":["mechanism_application"]},{"name":"服务稳定性","priority":"high","kind":"technical","competencies":["systems_engineering"]}]}`)

	if agentPlan.PlanHash == goPlan.PlanHash {
		t.Fatal("same project and different JDs produced the same TopicPlan")
	}
	for _, target := range []string{"Agent", "RAG", "Tool Calling"} {
		if !planHasTarget(agentPlan, target) {
			t.Fatalf("Agent JD target %q missing from plan", target)
		}
	}
	for _, target := range []string{"Go 并发", "数据库", "服务稳定性"} {
		if !planHasTarget(goPlan, target) {
			t.Fatalf("Go JD target %q missing from plan", target)
		}
	}
	agentSelection, err := plan.SelectInitial(context.Background(), agentPlan, strategy.Budget{RemainingQuestions: 8})
	if err != nil || !agentSelection.Selected || agentSelection.Entry == nil || agentSelection.Target == nil || !containsTarget(agentSelection.Target.TargetID, "Agent", "RAG", "Tool Calling") {
		t.Fatalf("Agent initial selection=%+v err=%v", agentSelection, err)
	}
	goSelection, err := plan.SelectInitial(context.Background(), goPlan, strategy.Budget{RemainingQuestions: 8})
	if err != nil || !goSelection.Selected || goSelection.Entry == nil || goSelection.Target == nil || !containsTarget(goSelection.Target.TargetID, "Go 并发", "数据库", "服务稳定性") {
		t.Fatalf("Go initial selection=%+v err=%v", goSelection, err)
	}
	if planHasTarget(agentPlan, "Go 并发") || planHasTarget(agentPlan, "服务稳定性") {
		t.Fatal("Agent JD admitted non-requested Go-first topics")
	}
	if planHasTarget(goPlan, "Agent") || planHasTarget(goPlan, "RAG") {
		t.Fatal("Go JD admitted non-requested Agent topics")
	}
	if topicName(set, *agentSelection.Entry) == "" || topicName(set, *goSelection.Entry) == "" {
		t.Fatal("selected entry did not remain bound to a project topic")
	}
}

func TestJDRequirementWithoutProjectEvidenceStaysGeneral(t *testing.T) {
	_, input := jdPlanFixture(t)
	value := parseAndBuildJDPlan(t, input, `{"targets":[{"name":"Kubernetes","priority":"high","kind":"technical","competencies":["systems_engineering"]}]}`)
	for _, entry := range value.Entries {
		if entry.Targets[0].Name != "Kubernetes" {
			continue
		}
		if entry.SourceIntent != plan.General || entry.TopicID != "" || entry.EvidenceStrength != plan.EvidenceNone {
			t.Fatalf("unmatched JD requirement fabricated project evidence: %+v", entry)
		}
		return
	}
	t.Fatal("unmatched JD requirement did not receive a general knowledge entry")
}

func TestJDParseFailureFallsBackWithoutCallingModelAgain(t *testing.T) {
	_, input := jdPlanFixture(t)
	chatModel := &jdFixtureModel{response: `{"targets":`}
	planner, _ := NewJDPlanner(chatModel)
	targets, err := planner.Parse(context.Background(), "JD", "Python")
	if err == nil || len(targets.Targets) != 0 || chatModel.calls != 1 {
		t.Fatalf("invalid result targets=%+v calls=%d err=%v", targets, chatModel.calls, err)
	}
	emptyModel := &jdFixtureModel{}
	emptyPlanner, _ := NewJDPlanner(emptyModel)
	if _, err := emptyPlanner.Parse(context.Background(), " \n ", "Python"); !errors.Is(err, ErrInvalidJDInput) || emptyModel.calls != 0 {
		t.Fatalf("empty JD call count=%d err=%v", emptyModel.calls, err)
	}
	input.Targets = plan.CompetencyTargets{}
	fallback, err := plan.Build(input)
	if err != nil || len(fallback.Entries) == 0 || len(fallback.Targets.Targets) != 0 {
		t.Fatalf("original planning fallback=%+v err=%v", fallback, err)
	}
}

func planHasTarget(value plan.TopicPlan, name string) bool {
	id := plan.TargetID(name)
	for _, entry := range value.Entries {
		for _, target := range entry.Targets {
			if target.TargetID == id {
				return true
			}
		}
	}
	return false
}

func containsTarget(targetID string, names ...string) bool {
	for _, name := range names {
		if targetID == plan.TargetID(name) {
			return true
		}
	}
	return false
}

func topicName(set topic.TopicSet, entry plan.PlanEntry) string {
	for _, item := range set.Topics {
		if item.TopicID == entry.TopicID {
			return item.Name
		}
	}
	return ""
}
