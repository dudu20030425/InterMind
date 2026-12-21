package interviewplan

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
)

func topicFixture(t *testing.T, scope p.Scope, profile topic.Profile, name, mechanism string, tags []string, status topic.SourceStatus, kind topic.SourceKind) topic.ProjectTopic {
	t.Helper()
	evidenceID := string(p.HashBytes([]byte(name + mechanism + string(status))))
	fileHash := p.HashBytes([]byte(name + ".go"))
	contentHash := p.HashBytes([]byte(mechanism))
	loc := p.SourceLocation{
		Locator:   p.Locator{VersionID: scope.VersionID, FileID: uint64(len(name) + 1), Path: "internal/" + name + ".go", FileHash: fileHash, ByteSpan: p.ByteSpan{StartByte: 0, EndByte: uint64(len(mechanism))}, ContentHash: contentHash},
		StartLine: 1, EndLine: 1,
	}
	item := topic.ProjectTopic{
		ProjectID: scope.ProjectID, ProjectVersionID: scope.VersionID, TopicProfile: profile.ID(),
		Name: name, Aliases: []string{}, BusinessScenario: "真实工程场景",
		Mechanisms:    []topic.Mechanism{{Name: mechanism, EvidenceIDs: []string{evidenceID}}},
		TechnicalTags: tags, Competencies: []topic.Competency{topic.CompetencyMechanism, topic.SystemsEngineering},
		QuestionIntents: []topic.QuestionIntent{topic.IntentMechanism},
		CognitiveDepths: []topic.CognitiveDepth{topic.DepthAnalyze},
		Importance:      topic.Important,
		EvidenceRefs:    []topic.SourceRef{{EvidenceID: evidenceID, ChunkID: string(p.HashBytes([]byte("chunk" + name + mechanism))), Status: status, Kind: kind, Location: loc}},
	}
	if err := topic.NormalizeProjectTopic(&item, scope, profile); err != nil || item.Validate(scope, profile) != nil {
		t.Fatalf("topic fixture: %v", err)
	}
	return item
}

func fixtureSet(t *testing.T) (topic.TopicSet, BuildInput) {
	t.Helper()
	scope := p.Scope{OwnerID: 7, ProjectID: 9, VersionID: 11}
	profile := topic.DefaultProfile("plan-fixture")
	items := []topic.ProjectTopic{
		topicFixture(t, scope, profile, "代码检索增强", "向量与关键词融合", []string{"Code RAG", "检索"}, topic.SourceObserved, topic.SourceFile),
		topicFixture(t, scope, profile, "Eino Agent", "有界结构化模型执行", []string{"Agent", "Eino"}, topic.SourceDocumented, topic.Documentation),
		topicFixture(t, scope, profile, "Go 并发处理", "Channel 生产者消费者", []string{"Go", "Go 并发"}, topic.SourceObserved, topic.SourceFile),
		topicFixture(t, scope, profile, "MySQL 持久化", "事务持久化", []string{"MySQL"}, topic.SourceCandidate, topic.Dependency),
		topicFixture(t, scope, profile, "会话处理", "Channel 消费", []string{"并发会话"}, topic.SourceObserved, topic.SourceFile),
		topicFixture(t, scope, profile, "会话处理", "数据库事务", []string{"事务会话"}, topic.SourceObserved, topic.SourceFile),
		topicFixture(t, scope, profile, "JavaScript 前端工具", "事件循环", []string{"JavaScript"}, topic.SourceObserved, topic.SourceFile),
	}
	set := topic.TopicSet{Scope: scope, Profile: profile, Status: topic.GenerationReady, Topics: items, GeneratedAt: time.Now().UTC(), ModelCalls: 1}
	set.Normalize()
	set.TopicsHash = topic.TopicsHash(set.Topics)
	normalizeFixtureNames(set)
	input := BuildInput{
		Scope:     ip.Scope{UserID: 7, ReportID: 13, SessionID: "Session-13"},
		ProjectID: scope.ProjectID, ProjectVersionID: scope.VersionID,
		TopicProfile: profile.ID(), TopicsHash: set.TopicsHash,
		InterviewType: "专项面试", Difficulty: "advanced", Topics: set,
		Now: time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC),
	}
	return set, input
}

func TestBuildMatchesExplicitAliasesWithoutFalseSubstring(t *testing.T) {
	_, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{
		{Name: "Retrieval-Augmented Generation", Priority: PriorityHigh, Competencies: []topic.Competency{}},
		{Name: "Golang", Priority: PriorityHigh, Competencies: []topic.Competency{}},
		{Name: "Agent", Priority: PriorityHigh, Competencies: []topic.Competency{}},
		{Name: "Java", Priority: PriorityHigh, Competencies: []topic.Competency{}},
	}}
	plan, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}
	if !hasProjectTopic(plan, "代码检索增强") || !hasProjectTopic(plan, "Go 并发处理") || !hasProjectTopic(plan, "Eino Agent") {
		t.Fatalf("expected alias matches missing: %+v", plan.Entries)
	}
	for _, entry := range plan.Entries {
		switch topicName(plan, entry.TopicID) {
		case "代码检索增强":
			if entry.EvidenceStrength != EvidenceObserved {
				t.Fatalf("RAG evidence=%s", entry.EvidenceStrength)
			}
		case "Eino Agent":
			if entry.EvidenceStrength != EvidenceDocumented || entry.Mechanisms[0].ConfirmationRequired != true {
				t.Fatalf("Agent evidence upgraded=%+v", entry)
			}
		}
	}
	if hasTopicName(plan, "JavaScript 前端工具") {
		t.Fatal("Java and JavaScript were conflated")
	}
	if !hasGeneralTarget(plan, "Java") {
		t.Fatal("unmatched Java did not form general target")
	}
}

func TestTargetLevelPriorityDoesNotInheritCoveredHighTarget(t *testing.T) {
	_, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{
		{Name: "Go", Priority: PriorityHigh},
		{Name: "Go 并发", Priority: PriorityNormal},
		{Name: "Java", Priority: PriorityHigh},
	}}
	value, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}
	var goEntry *PlanEntry
	for i := range value.Entries {
		if topicName(value, value.Entries[i].TopicID) == "Go 并发处理" {
			goEntry = &value.Entries[i]
			break
		}
	}
	if goEntry == nil {
		t.Fatal("missing Go entry")
	}
	value = coverTarget(t, value, goEntry.EntryID, TargetID("Go"), CoverageSufficient)
	selection := mustSelect(t, value, 3)
	if !selection.Selected || selection.Target == nil || selection.Target.TargetID != TargetID("Java") || selection.Target.TargetPriority != PriorityHigh || selection.Target.CoverageKey == "" {
		t.Fatalf("covered high target still biased entry: %+v", selection)
	}
}

func TestSelectionReturnsSpecificTargetWithoutMutatingPlan(t *testing.T) {
	_, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{{Name: "RAG", Priority: PriorityHigh}, {Name: "Go", Priority: PriorityNormal}}}
	value, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}
	beforeHash, beforeRevision := value.PlanHash, value.Revision
	selection := mustSelect(t, value, 3)
	if selection.Entry == nil || selection.Target == nil || selection.Target.EntryID != selection.Entry.EntryID || selection.Target.CoverageKey == "" || selection.Target.TargetID == "" {
		t.Fatalf("missing target locator: %+v", selection)
	}
	if value.PlanHash != beforeHash || value.Revision != beforeRevision {
		t.Fatal("selection mutated plan")
	}
}

func TestBuildAllowsMultipleTargetsPerTopicAndKeepsSameNameDifferentMechanisms(t *testing.T) {
	_, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{
		{Name: "Go", Priority: PriorityHigh, Competencies: []topic.Competency{}},
		{Name: "Go 并发", Priority: PriorityNormal, Competencies: []topic.Competency{}},
		{Name: "会话处理", Priority: PriorityNormal, Competencies: []topic.Competency{}},
	}}
	plan, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}
	var goEntry *PlanEntry
	sameName := 0
	for i := range plan.Entries {
		entry := &plan.Entries[i]
		if entry.TopicID != "" && strings.Contains(topicName(plan, entry.TopicID), "Go 并发") {
			goEntry = entry
		}
		if entry.TopicID != "" && topicName(plan, entry.TopicID) == "会话处理" {
			sameName++
		}
	}
	if goEntry == nil || len(goEntry.Targets) != 2 {
		t.Fatalf("multi-target topic=%+v", goEntry)
	}
	if len(goEntry.CoverageKeys) != 2 {
		t.Fatalf("target coverage keys=%v", goEntry.CoverageKeys)
	}
	if sameName != 2 {
		t.Fatalf("same-name different mechanisms collapsed: %d", sameName)
	}
	at := input.Now.Add(time.Minute)
	published, _, err := ApplyPublication(plan, PublicationEvent{SessionID: input.Scope.SessionID, QuestionID: "Q-multi", QuestionIndex: 1, EntryID: goEntry.EntryID, CoverageKeys: goEntry.CoverageKeys, Confirmed: true, OccurredAt: at})
	if err != nil {
		t.Fatal(err)
	}
	one, _, err := ApplyEvaluation(published, EvaluationEvent{EvaluationID: "E-multi-1", QuestionID: "Q-multi", Correctness: CorrectnessCorrect, Observations: []CoverageObservation{{Key: goEntry.CoverageKeys[0], Status: CoverageSufficient}}, OccurredAt: at.Add(time.Minute)})
	if err != nil || PlanEntryCoverage(one, *goEntry) != CoverageAsked {
		t.Fatalf("one target coverage affected other target: %s %v", PlanEntryCoverage(one, *goEntry), err)
	}
	two, _, err := ApplyEvaluation(one, EvaluationEvent{EvaluationID: "E-multi-2", QuestionID: "Q-multi", Correctness: CorrectnessIncorrect, Observations: []CoverageObservation{{Key: goEntry.CoverageKeys[1], Status: CoverageUncertain}}, OccurredAt: at.Add(2 * time.Minute)})
	if err != nil || PlanEntryCoverage(two, *goEntry) != CoverageUncertain {
		t.Fatalf("target/mechanism coverage aggregate=%s %v", PlanEntryCoverage(two, *goEntry), err)
	}
}

func TestBuildMatchesOnlyExplicitCompetencyDimension(t *testing.T) {
	_, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{{
		Name: "工程架构", Priority: PriorityHigh, Kind: TargetGeneric,
		Competencies: []topic.Competency{topic.SystemsEngineering},
	}}}
	value, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(value.Entries) != len(input.Topics.Topics) {
		t.Fatalf("competency matches=%d topics=%d", len(value.Entries), len(input.Topics.Topics))
	}
	for _, entry := range value.Entries {
		found := false
		for _, reason := range entry.MatchReasons {
			found = found || reason.Field == "competency" && reason.Competency == topic.SystemsEngineering
		}
		if !found {
			t.Fatalf("missing competency reason: %+v", entry)
		}
	}
}

func TestBuildJobDifferencesDefaultsAndFallbacks(t *testing.T) {
	_, aiInput := fixtureSet(t)
	aiInput.Targets = CompetencyTargets{Targets: []CompetencyTarget{{Name: "RAG", Priority: PriorityHigh}, {Name: "Agent", Priority: PriorityHigh}, {Name: "Go 并发", Priority: PriorityNormal}}}
	aiPlan, err := Build(aiInput)
	if err != nil {
		t.Fatal(err)
	}
	_, goInput := fixtureSet(t)
	goInput.Targets = CompetencyTargets{Targets: []CompetencyTarget{{Name: "Go", Priority: PriorityHigh}, {Name: "MySQL", Priority: PriorityNormal}}}
	goPlan, err := Build(goInput)
	if err != nil {
		t.Fatal(err)
	}
	if len(aiPlan.Entries) == 0 || len(goPlan.Entries) == 0 || aiPlan.PlanHash == goPlan.PlanHash {
		t.Fatal("different jobs did not produce different plans")
	}
	initial := mustSelect(t, aiPlan, 3)
	if !initial.Selected || initial.Entry == nil || GoTopicName(aiPlan, *initial.Entry) != "代码检索增强" {
		t.Fatalf("initial selection=%+v", initial)
	}

	_, defaults := fixtureSet(t)
	defaultPlan, err := Build(defaults)
	if err != nil || len(defaultPlan.Targets.Targets) != 0 || len(defaultPlan.Entries) == 0 {
		t.Fatalf("defaults=%+v err=%v", defaultPlan, err)
	}

	empty := aiInput
	empty.Topics = topic.TopicSet{Scope: aiInput.Topics.Scope, Profile: aiInput.Topics.Profile, Status: topic.GenerationReady, Topics: []topic.ProjectTopic{}, GeneratedAt: time.Now().UTC()}
	empty.Topics.TopicsHash = topic.TopicsHash(empty.Topics.Topics)
	empty.TopicsHash = empty.Topics.TopicsHash
	general, err := Build(empty)
	if err != nil || len(general.Entries) != 3 {
		t.Fatalf("empty topics with targets=%+v err=%v", general.Entries, err)
	}
	empty.Targets = CompetencyTargets{}
	if _, err = Build(empty); !errors.Is(err, ErrNoCandidates) {
		t.Fatalf("empty/no-target=%v", err)
	}
}

func TestCoveragePublishEvaluateAndSelection(t *testing.T) {
	_, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{{Name: "RAG", Priority: PriorityHigh}, {Name: "Agent", Priority: PriorityHigh}}}
	value, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}
	if _, changed, err := ApplyEvaluation(value, EvaluationEvent{EvaluationID: "E-missing", QuestionID: "Q-missing", Failed: true, Correctness: CorrectnessNotAssessed, OccurredAt: value.UpdatedAt.Add(time.Minute)}); !errors.Is(err, ErrNoPublication) || changed {
		t.Fatalf("failed evaluation without publication=%v changed=%v", err, changed)
	}
	first := mustSelect(t, value, 3)
	entry := *first.Entry
	at := input.Now.Add(time.Minute)
	published, changed, err := ApplyPublication(value, PublicationEvent{
		SessionID: value.Scope.SessionID, QuestionID: "Question-1", QuestionIndex: 1, EntryID: entry.EntryID,
		CoverageKeys: entry.CoverageKeys, Confirmed: true, OccurredAt: at,
	})
	if err != nil || !changed || PlanEntryCoverage(published, entry) != CoverageAsked {
		t.Fatalf("publication=%+v changed=%v err=%v", published.Coverage, changed, err)
	}
	evaluated, changed, err := ApplyEvaluation(published, EvaluationEvent{
		EvaluationID: "Evaluation-1", QuestionID: "Question-1", Correctness: CorrectnessIncorrect,
		Observations: []CoverageObservation{{Key: entry.CoverageKeys[0], Status: CoverageSufficient}},
		OccurredAt:   at.Add(time.Minute),
	})
	if err != nil || !changed || PlanEntryCoverage(evaluated, entry) != CoverageSufficient {
		t.Fatalf("evaluation=%+v changed=%v err=%v", evaluated.Coverage, changed, err)
	}
	if evaluated.Evaluations[0].Correctness != CorrectnessIncorrect {
		t.Fatal("coverage was coupled to correctness")
	}
	if _, changed, err := ApplyEvaluation(evaluated, EvaluationEvent{EvaluationID: "Evaluation-late-failure", QuestionID: "Question-1", Failed: true, Correctness: CorrectnessNotAssessed, OccurredAt: at.Add(2 * time.Minute)}); err != nil || changed || PlanEntryCoverage(evaluated, entry) != CoverageSufficient {
		t.Fatalf("late failure erased sufficient coverage: changed=%v err=%v", changed, err)
	}
	next := mustSelect(t, evaluated, 2)
	if !next.Selected || next.Entry == nil || next.Entry.SourceIntent != ProjectGrounded || topicName(evaluated, next.Entry.TopicID) != "Eino Agent" {
		t.Fatalf("next selection=%+v", next)
	}
	if _, changed, err = ApplyPublication(value, PublicationEvent{SessionID: value.Scope.SessionID, QuestionID: "Question-failed", QuestionIndex: 1, EntryID: entry.EntryID, CoverageKeys: entry.CoverageKeys, Confirmed: false, OccurredAt: at}); !errors.Is(err, ErrNotPublished) || changed {
		t.Fatalf("failed publication=%v changed=%v", err, changed)
	}
	if _, changed, err = ApplyEvaluation(published, EvaluationEvent{EvaluationID: "Evaluation-failed", QuestionID: "Question-1", Failed: true, Correctness: CorrectnessNotAssessed, OccurredAt: at}); err != nil || changed || PlanEntryCoverage(published, entry) != CoverageAsked {
		t.Fatalf("failed evaluation err=%v changed=%v coverage=%s", err, changed, PlanEntryCoverage(published, entry))
	}
}

func TestCoverageIdempotencyAndRouterBoundaries(t *testing.T) {
	_, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{{Name: "RAG", Priority: PriorityHigh}, {Name: "Agent", Priority: PriorityHigh}}}
	value, _ := Build(input)
	entry := mustSelect(t, value, 2).Entry
	pub := PublicationEvent{SessionID: value.Scope.SessionID, QuestionID: "Q1", QuestionIndex: 1, EntryID: entry.EntryID, CoverageKeys: entry.CoverageKeys, Confirmed: true, OccurredAt: input.Now.Add(time.Minute)}
	withPub, _, err := ApplyPublication(value, pub)
	if err != nil {
		t.Fatal(err)
	}
	if _, changed, err := ApplyPublication(withPub, pub); err != nil || changed {
		t.Fatalf("duplicate publication changed=%v err=%v", changed, err)
	}
	eval := EvaluationEvent{EvaluationID: "E1", QuestionID: "Q1", Correctness: CorrectnessCorrect, Observations: []CoverageObservation{{Key: entry.CoverageKeys[0], Status: CoveragePartial}}, OccurredAt: input.Now.Add(2 * time.Minute)}
	withEval, _, err := ApplyEvaluation(withPub, eval)
	if err != nil {
		t.Fatal(err)
	}
	if _, changed, err := ApplyEvaluation(withEval, eval); err != nil || changed {
		t.Fatalf("duplicate evaluation changed=%v err=%v", changed, err)
	}
	for _, decision := range []strategy.Decision{
		{Status: strategy.Stop, CanGenerate: false, Strategy: strategy.NewTopic},
		{Status: strategy.Generate, CanGenerate: true, Strategy: strategy.NewTopic},
	} {
		budget := strategy.Budget{RemainingQuestions: 2}
		if decision.Status == strategy.Stop {
			selection, err := SelectNext(context.Background(), value, decision, budget, "")
			if err != nil || selection.Selected {
				t.Fatalf("stop selected: %+v %v", selection, err)
			}
		}
	}
	for _, action := range []strategy.Strategy{strategy.Corrective, strategy.Clarification, strategy.Deepening} {
		selection, err := SelectNext(context.Background(), value, strategy.Decision{Status: strategy.Generate, CanGenerate: true, Strategy: action}, strategy.Budget{RemainingQuestions: 2}, entry.EntryID, entry.CoverageKeys[0])
		if err != nil || !selection.Preserved || selection.Entry == nil || selection.Entry.EntryID != entry.EntryID || selection.Target == nil || selection.Target.CoverageKey != entry.CoverageKeys[0] {
			t.Fatalf("%s preserved=%+v err=%v", action, selection, err)
		}
	}
	if selection, err := SelectInitial(context.Background(), value, strategy.Budget{RemainingQuestions: 0}); err != nil || selection.Selected {
		t.Fatalf("zero budget selected: %+v %v", selection, err)
	}
	newTopic, err := SelectNext(context.Background(), value, strategy.Decision{Status: strategy.Generate, CanGenerate: true, Strategy: strategy.NewTopic}, strategy.Budget{RemainingQuestions: 2}, "")
	if err != nil || !newTopic.Selected {
		t.Fatalf("new topic selection=%+v err=%v", newTopic, err)
	}
	covered := fullyCoveredPlan(t, value)
	if exhausted, err := SelectInitial(context.Background(), covered, strategy.Budget{RemainingQuestions: 2}); err != nil || exhausted.Selected {
		t.Fatalf("all-covered plan selected=%+v err=%v", exhausted, err)
	}
}

func TestNewTopicFromRealOpt1RouterExcludesCurrentEntry(t *testing.T) {
	_, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{
		{Name: "RAG", Priority: PriorityHigh},
		{Name: "Agent", Priority: PriorityHigh},
	}}
	value, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}
	current := mustSelect(t, value, 3)
	if current.Entry == nil {
		t.Fatal("missing initial target")
	}
	value = coverTarget(t, value, current.Entry.EntryID, current.Target.TargetID, CoveragePartial)
	request := routerRequestWithoutIssues()
	request.Budget.FollowUpsUsed = request.Budget.MaxFollowUps
	decision, err := strategy.Route(context.Background(), request)
	if err != nil || decision.Strategy != strategy.NewTopic || decision.ReasonCode != strategy.FollowUpsExhausted {
		t.Fatalf("router decision=%+v err=%v", decision, err)
	}
	beforeHash, beforeRevision := value.PlanHash, value.Revision
	next, err := SelectNext(context.Background(), value, decision, request.Budget, current.Entry.EntryID)
	if err != nil || !next.Selected || next.Entry == nil || next.Entry.EntryID == current.Entry.EntryID || next.Target == nil || next.Target.CoverageKey == "" {
		t.Fatalf("NewTopic reselected current/outside target: %+v err=%v", next, err)
	}
	if value.PlanHash != beforeHash || value.Revision != beforeRevision || request.Budget.FollowUpsUsed != request.Budget.MaxFollowUps {
		t.Fatal("selection changed plan or budget")
	}
}

func TestNewTopicWithOnlyCurrentEntryReturnsNoCandidate(t *testing.T) {
	_, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{{Name: "RAG", Priority: PriorityHigh}}}
	value, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}
	current := mustSelect(t, value, 2)
	value = coverTarget(t, value, current.Entry.EntryID, current.Target.TargetID, CoveragePartial)
	decision := strategy.Decision{Status: strategy.Generate, CanGenerate: true, Strategy: strategy.NewTopic, ReasonCode: strategy.FollowUpsExhausted}
	next, err := SelectNext(context.Background(), value, decision, strategy.Budget{RemainingQuestions: 2, FollowUpsUsed: 2, MaxFollowUps: 2}, current.Entry.EntryID)
	if err != nil || next.Selected || next.Reason == "" {
		t.Fatalf("only-current NewTopic=%+v err=%v", next, err)
	}
}

func TestTargetAliasIdentityAndGenericMatchingBoundary(t *testing.T) {
	if TargetID("Go") != TargetID("Golang") || CanonicalTechnology("RAG") != CanonicalTechnology("Retrieval-Augmented Generation") || CanonicalTechnology("Agent") == CanonicalTechnology("RAG") || CanonicalTechnology("Java") == CanonicalTechnology("JavaScript") {
		t.Fatal("technology alias boundary mismatch")
	}
	duplicates := CompetencyTargets{Targets: []CompetencyTarget{{Name: "Go", Priority: PriorityHigh}, {Name: "Golang", Priority: PriorityNormal}}}
	if duplicates.Validate() == nil {
		t.Fatal("equivalent alias targets were accepted")
	}

	_, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{{
		Name: "模型微调", Priority: PriorityHigh,
		Competencies: []topic.Competency{topic.SystemsEngineering},
	}}}
	technical, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(technical.Entries) != 1 || technical.Entries[0].SourceIntent != General || topicName(technical, technical.Entries[0].TopicID) != "" {
		t.Fatalf("competency-only match swallowed concrete target: %+v", technical.Entries)
	}
	input.Targets.Targets[0].Kind = TargetGeneric
	generic, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(generic.Entries) != len(input.Topics.Topics) {
		t.Fatalf("explicit generic target did not navigate by competency: %+v", generic.Entries)
	}
}

func TestExplicitMechanismMatchTakesPrecedenceOverUnrelatedObserved(t *testing.T) {
	scope := p.Scope{OwnerID: 7, ProjectID: 9, VersionID: 11}
	profile := topic.DefaultProfile("multi-mechanism")
	evidenceA := string(p.HashBytes([]byte("mechanism-a")))
	evidenceB := string(p.HashBytes([]byte("mechanism-b")))
	locA := p.SourceLocation{Locator: p.Locator{VersionID: scope.VersionID, FileID: 1, Path: "docs/a.md", FileHash: p.HashBytes([]byte("a")), ByteSpan: p.ByteSpan{StartByte: 0, EndByte: 3}, ContentHash: p.HashBytes([]byte("aaa"))}, StartLine: 1, EndLine: 1}
	locB := p.SourceLocation{Locator: p.Locator{VersionID: scope.VersionID, FileID: 2, Path: "b.go", FileHash: p.HashBytes([]byte("b")), ByteSpan: p.ByteSpan{StartByte: 0, EndByte: 3}, ContentHash: p.HashBytes([]byte("bbb"))}, StartLine: 1, EndLine: 1}
	item := topic.ProjectTopic{
		ProjectID: 9, ProjectVersionID: 11, TopicProfile: profile.ID(),
		Name: "混合机制主题", Aliases: []string{}, BusinessScenario: "场景",
		Mechanisms: []topic.Mechanism{
			{Name: "机制A", EvidenceIDs: []string{evidenceA}},
			{Name: "机制B", EvidenceIDs: []string{evidenceB}},
		},
		TechnicalTags:   []string{"机制A", "机制C"},
		Competencies:    []topic.Competency{topic.CompetencyMechanism},
		QuestionIntents: []topic.QuestionIntent{topic.IntentMechanism},
		CognitiveDepths: []topic.CognitiveDepth{topic.DepthAnalyze}, Importance: topic.Important,
		EvidenceRefs: []topic.SourceRef{
			{EvidenceID: evidenceA, ChunkID: string(p.HashBytes([]byte("chunk-a"))), Status: topic.SourceDocumented, Kind: topic.Documentation, Location: locA},
			{EvidenceID: evidenceB, ChunkID: string(p.HashBytes([]byte("chunk-b"))), Status: topic.SourceObserved, Kind: topic.SourceFile, Location: locB},
		},
	}
	if err := topic.NormalizeProjectTopic(&item, scope, profile); err != nil || item.Validate(scope, profile) != nil {
		t.Fatal(err)
	}
	set := topic.TopicSet{Scope: scope, Profile: profile, Status: topic.GenerationReady, Topics: []topic.ProjectTopic{item}, GeneratedAt: time.Now().UTC(), ModelCalls: 1}
	set.Normalize()
	set.TopicsHash = topic.TopicsHash(set.Topics)
	value, err := Build(BuildInput{Scope: ip.Scope{UserID: 7, ReportID: 1, SessionID: "multi"}, ProjectID: 9, ProjectVersionID: 11, TopicProfile: profile.ID(), TopicsHash: set.TopicsHash, InterviewType: "专项面试", Difficulty: "advanced", Targets: CompetencyTargets{Targets: []CompetencyTarget{{Name: "机制A", Priority: PriorityHigh}}}, Topics: set, Now: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	selection := mustSelect(t, value, 2)
	if selection.Target == nil || selection.Target.Mechanism != "机制A" || selection.Target.EvidenceStrength != EvidenceDocumented {
		t.Fatalf("unrelated Observed mechanism displaced explicit match: %+v", selection)
	}
	entry := *selection.Entry
	for _, key := range entry.CoverageKeys {
		if coverageFor(value, key).Mechanism == "机制B" {
			t.Fatalf("explicit mechanism match retained unrelated mechanism: %+v", entry.CoverageKeys)
		}
	}

	topicLevel, err := Build(BuildInput{
		Scope: ip.Scope{UserID: 7, ReportID: 2, SessionID: "topic-level"}, ProjectID: 9, ProjectVersionID: 11,
		TopicProfile: profile.ID(), TopicsHash: set.TopicsHash, InterviewType: "专项面试", Difficulty: "advanced",
		Targets: CompetencyTargets{Targets: []CompetencyTarget{{Name: "混合机制主题", Priority: PriorityHigh}}},
		Topics:  set, Now: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	topicSelection := mustSelect(t, topicLevel, 2)
	if topicSelection.Target == nil || topicSelection.Target.Mechanism == "" || len(topicSelection.Entry.CoverageKeys) != len(item.Mechanisms) {
		t.Fatalf("topic-level navigation candidates=%+v", topicSelection)
	}
	statuses := map[string]topic.SourceStatus{}
	for _, mechanism := range topicSelection.Entry.Mechanisms {
		statuses[mechanism.Name] = mechanism.SourceStatus
	}
	if len(topicSelection.Entry.Mechanisms) != 2 || statuses["机制A"] != topic.SourceDocumented || statuses["机制B"] != topic.SourceObserved {
		t.Fatalf("topic-level navigation changed source status: %+v", topicSelection.Entry.Mechanisms)
	}
}

func TestInitialCoverageAndHistoryCannotBeForged(t *testing.T) {
	_, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{{Name: "RAG", Priority: PriorityHigh}, {Name: "Agent", Priority: PriorityHigh}}}
	value, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}
	fake := clonePlan(value)
	fake.Coverage[0].Status = CoverageSufficient
	fake.Normalize()
	if fake.Validate() == nil {
		t.Fatal("initial sufficient coverage without events accepted")
	}

	duplicate := clonePlan(value)
	duplicate.Coverage[1].Key = duplicate.Coverage[0].Key
	duplicate.Normalize()
	if duplicate.Validate() == nil {
		t.Fatal("duplicate coverage key with missing record accepted")
	}

	entry := value.Entries[0]
	published, _, err := ApplyPublication(value, PublicationEvent{SessionID: value.Scope.SessionID, QuestionID: "Q-history", QuestionIndex: 1, EntryID: entry.EntryID, CoverageKeys: []string{entry.CoverageKeys[0]}, Confirmed: true, OccurredAt: value.UpdatedAt.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	evaluated, _, err := ApplyEvaluation(published, EvaluationEvent{EvaluationID: "E-history", QuestionID: "Q-history", Correctness: CorrectnessCorrect, Observations: []CoverageObservation{{Key: entry.CoverageKeys[0], Status: CoveragePartial}}, OccurredAt: published.UpdatedAt.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	deleted := clonePlan(evaluated)
	deleted.Publications = nil
	deleted.Revision = 2
	deleted.Normalize()
	if ValidateTransition(evaluated, deleted) == nil {
		t.Fatal("historical publication deletion accepted")
	}
	modified := clonePlan(evaluated)
	modified.Evaluations[0].Observations[0].Status = CoverageSufficient
	modified.Normalize()
	if modified.Validate() == nil || ValidateTransition(evaluated, modified) == nil {
		t.Fatal("historical evaluation mutation accepted")
	}
	direct := clonePlan(evaluated)
	for i := range direct.Coverage {
		direct.Coverage[i].Status = CoverageSufficient
	}
	direct.Normalize()
	if direct.Validate() == nil {
		t.Fatal("direct coverage mutation accepted")
	}
}

func TestCoverageRecordFullDuplicateIsRejected(t *testing.T) {
	_, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{{Name: "RAG", Priority: PriorityHigh}, {Name: "Agent", Priority: PriorityHigh}}}
	value, err := Build(input)
	if err != nil || len(value.Coverage) < 2 {
		t.Fatalf("fixture=%+v err=%v", value.Coverage, err)
	}
	forged := clonePlan(value)
	forged.Coverage[1] = forged.Coverage[0]
	forged.Normalize()
	if forged.Validate() == nil {
		t.Fatal("full duplicated CoverageRecord with missing key accepted")
	}
	missing := clonePlan(value)
	missing.Coverage = missing.Coverage[1:]
	missing.Normalize()
	if missing.Validate() == nil {
		t.Fatal("missing CoverageRecord accepted")
	}
}

func TestPersistedPublicationRequiresCoverageKeys(t *testing.T) {
	_, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{{Name: "RAG", Priority: PriorityHigh}}}
	value, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}
	entry := value.Entries[0]
	forged := clonePlan(value)
	forged.Publications = []PublicationRef{{QuestionID: "Q-empty", QuestionIndex: 1, EntryID: entry.EntryID, CoverageKeys: []string{}, OccurredAt: value.UpdatedAt.Add(time.Minute)}}
	forged.Revision = 2
	forged.UpdatedAt = value.UpdatedAt.Add(time.Minute)
	forged.Normalize()
	if forged.Validate() == nil {
		t.Fatal("publication with no coverage keys accepted")
	}
}

func TestCrossRevisionDuplicateEventsRemainIdempotent(t *testing.T) {
	_, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{{Name: "RAG", Priority: PriorityHigh}}}
	value, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}
	entry := value.Entries[0]
	key := entry.CoverageKeys[0]
	t1 := value.UpdatedAt.Add(time.Minute)
	pub := PublicationEvent{SessionID: value.Scope.SessionID, QuestionID: "Q1", QuestionIndex: 1, EntryID: entry.EntryID, CoverageKeys: []string{key}, Confirmed: true, OccurredAt: t1}
	withPub, _, err := ApplyPublication(value, pub)
	if err != nil {
		t.Fatal(err)
	}
	eval := EvaluationEvent{EvaluationID: "E1", QuestionID: "Q1", Correctness: CorrectnessCorrect, Observations: []CoverageObservation{{Key: key, Status: CoveragePartial}}, OccurredAt: t1.Add(time.Minute)}
	withEval, _, err := ApplyEvaluation(withPub, eval)
	if err != nil {
		t.Fatal(err)
	}
	if _, changed, err := ApplyPublication(withEval, pub); err != nil || changed {
		t.Fatalf("old publication replay=%v changed=%v", err, changed)
	}
	replayed, changed, err := ApplyPublication(withEval, pub)
	if err != nil || changed || replayed.PlanHash != withEval.PlanHash || replayed.Revision != withEval.Revision || len(replayed.Evaluations) != len(withEval.Evaluations) || coverageFor(replayed, key).SuccessfulEvaluations != coverageFor(withEval, key).SuccessfulEvaluations {
		t.Fatalf("old publication polluted plan=%+v changed=%v err=%v", replayed, changed, err)
	}
	laterPub := PublicationEvent{SessionID: value.Scope.SessionID, QuestionID: "Q2", QuestionIndex: 2, EntryID: entry.EntryID, CoverageKeys: []string{key}, Confirmed: true, OccurredAt: t1.Add(2 * time.Minute)}
	withLater, _, err := ApplyPublication(withEval, laterPub)
	if err != nil {
		t.Fatal(err)
	}
	replayed, changed, err = ApplyEvaluation(withLater, eval)
	if err != nil || changed || replayed.PlanHash != withLater.PlanHash || replayed.Revision != withLater.Revision || len(replayed.Publications) != len(withLater.Publications) || coverageFor(replayed, key).SuccessfulEvaluations != coverageFor(withLater, key).SuccessfulEvaluations {
		t.Fatalf("old evaluation polluted plan=%+v changed=%v err=%v", replayed, changed, err)
	}
	if _, _, err := ApplyPublication(withEval, PublicationEvent{SessionID: value.Scope.SessionID, QuestionID: "Q1", QuestionIndex: 1, EntryID: entry.EntryID, CoverageKeys: []string{key}, Confirmed: true, OccurredAt: t1.Add(3 * time.Minute)}); !errors.Is(err, ErrConflict) {
		t.Fatalf("same publication ID different time=%v", err)
	}
	if _, _, err := ApplyPublication(withEval, PublicationEvent{SessionID: value.Scope.SessionID, QuestionID: "Q1", QuestionIndex: 2, EntryID: entry.EntryID, CoverageKeys: []string{key}, Confirmed: true, OccurredAt: t1}); !errors.Is(err, ErrConflict) {
		t.Fatalf("same publication ID different content=%v", err)
	}
	if _, _, err := ApplyPublication(withEval, PublicationEvent{SessionID: value.Scope.SessionID, QuestionID: "Q1-later", QuestionIndex: 1, EntryID: entry.EntryID, CoverageKeys: []string{key}, Confirmed: true, OccurredAt: t1.Add(3 * time.Minute)}); !errors.Is(err, ErrConflict) {
		t.Fatalf("different publication ID reused index=%v", err)
	}
	if _, _, err := ApplyEvaluation(withEval, EvaluationEvent{EvaluationID: "E1", QuestionID: "Q1", Correctness: CorrectnessIncorrect, Observations: []CoverageObservation{{Key: key, Status: CoverageSufficient}}, OccurredAt: eval.OccurredAt}); !errors.Is(err, ErrConflict) {
		t.Fatalf("same evaluation ID different content=%v", err)
	}
	if _, _, err := ApplyEvaluation(withEval, EvaluationEvent{EvaluationID: "E1", QuestionID: "Q1", Correctness: CorrectnessCorrect, Observations: eval.Observations, OccurredAt: eval.OccurredAt.Add(time.Minute)}); !errors.Is(err, ErrConflict) {
		t.Fatalf("same evaluation ID different time=%v", err)
	}
	if _, _, err := ApplyEvaluation(withEval, EvaluationEvent{EvaluationID: "E1", QuestionID: "Q1", Failed: true, Correctness: CorrectnessNotAssessed, OccurredAt: t1.Add(3 * time.Minute)}); !errors.Is(err, ErrConflict) {
		t.Fatalf("failed evaluation reused successful ID=%v", err)
	}
	failed := EvaluationEvent{EvaluationID: "E-failed-new", QuestionID: "Q1", Failed: true, Correctness: CorrectnessNotAssessed, OccurredAt: t1.Add(time.Minute)}
	afterFailure, changed, err := ApplyEvaluation(withEval, failed)
	if err != nil || changed || afterFailure.PlanHash != withEval.PlanHash || afterFailure.Revision != withEval.Revision || len(afterFailure.Evaluations) != len(withEval.Evaluations) {
		t.Fatalf("valid new failed evaluation polluted plan=%+v changed=%v err=%v", afterFailure, changed, err)
	}
	if _, _, err := ApplyEvaluation(withEval, EvaluationEvent{EvaluationID: "E-failed-shape", QuestionID: "Q1", Failed: true, Correctness: CorrectnessCorrect, OccurredAt: t1.Add(time.Minute)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("malformed failed evaluation=%v", err)
	}
	if _, _, err := ApplyPublication(withEval, PublicationEvent{SessionID: value.Scope.SessionID, QuestionID: "Q-old", QuestionIndex: 3, EntryID: entry.EntryID, CoverageKeys: []string{key}, Confirmed: true, OccurredAt: t1}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("new publication before effective time=%v", err)
	}
	if _, _, err := ApplyEvaluation(withEval, EvaluationEvent{EvaluationID: "E-old", QuestionID: "Q1", Correctness: CorrectnessCorrect, Observations: eval.Observations, OccurredAt: t1}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("new evaluation before effective time=%v", err)
	}
}

func TestSameTimeEventsUseDeterministicIdentityOrder(t *testing.T) {
	_, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{{Name: "RAG", Priority: PriorityHigh}}}
	value, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}
	entry := value.Entries[0]
	key := entry.CoverageKeys[0]
	at := value.UpdatedAt.Add(time.Minute)
	second := PublicationEvent{SessionID: value.Scope.SessionID, QuestionID: "A", QuestionIndex: 2, EntryID: entry.EntryID, CoverageKeys: []string{key}, Confirmed: true, OccurredAt: at}
	first := PublicationEvent{SessionID: value.Scope.SessionID, QuestionID: "Z", QuestionIndex: 1, EntryID: entry.EntryID, CoverageKeys: []string{key}, Confirmed: true, OccurredAt: at}
	value, _, err = ApplyPublication(value, first)
	if err != nil {
		t.Fatal(err)
	}
	value, _, err = ApplyPublication(value, second)
	if err != nil || value.Validate() != nil {
		t.Fatalf("same-time second publication: %v validate=%v", err, value.Validate())
	}
	if got := coverageFor(value, key).LastPublicationID; got != "Z" {
		t.Fatalf("same-time publication LastPublicationID=%s, want sorted-history Z", got)
	}
	evalZ := EvaluationEvent{EvaluationID: "Z", QuestionID: "A", Correctness: CorrectnessCorrect, Observations: []CoverageObservation{{Key: key, Status: CoveragePartial}}, OccurredAt: at.Add(time.Minute)}
	evalA := EvaluationEvent{EvaluationID: "A", QuestionID: "A", Correctness: CorrectnessCorrect, Observations: []CoverageObservation{{Key: key, Status: CoverageSufficient}}, OccurredAt: at.Add(time.Minute)}
	value, _, err = ApplyEvaluation(value, evalZ)
	if err != nil {
		t.Fatal(err)
	}
	value, _, err = ApplyEvaluation(value, evalA)
	if err != nil || value.Validate() != nil {
		t.Fatalf("same-time second evaluation: %v validate=%v", err, value.Validate())
	}
	if got := coverageFor(value, key).LastEvaluationID; got != "Z" {
		t.Fatalf("same-time evaluation LastEvaluationID=%s, want sorted-history Z", got)
	}
}

func coverageFor(value TopicPlan, key string) CoverageRecord {
	for _, record := range value.Coverage {
		if record.Key == key {
			return record
		}
	}
	return CoverageRecord{}
}

func TestCoverageLastIdentitiesUseLatestEventsNotArrayOrder(t *testing.T) {
	_, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{{Name: "RAG", Priority: PriorityHigh}}}
	value, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}
	selection := mustSelect(t, value, 4)
	entry := *selection.Entry
	key := entry.CoverageKeys[0]
	at := value.UpdatedAt
	for _, step := range []struct {
		question, evaluation string
		index                int32
		status               CoverageStatus
	}{
		{"Z-first", "E-first", 1, CoveragePartial},
		{"A-second", "E-second", 2, CoverageSufficient},
	} {
		at = at.Add(time.Minute)
		value, _, err = ApplyPublication(value, PublicationEvent{SessionID: value.Scope.SessionID, QuestionID: step.question, QuestionIndex: step.index, EntryID: entry.EntryID, CoverageKeys: []string{key}, Confirmed: true, OccurredAt: at})
		if err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Minute)
		value, _, err = ApplyEvaluation(value, EvaluationEvent{EvaluationID: step.evaluation, QuestionID: step.question, Correctness: CorrectnessCorrect, Observations: []CoverageObservation{{Key: key, Status: step.status}}, OccurredAt: at})
		if err != nil {
			t.Fatal(err)
		}
	}
	var record CoverageRecord
	for _, candidate := range value.Coverage {
		if candidate.Key == key {
			record = candidate
		}
	}
	if record.LastPublicationID != "A-second" || record.LastEvaluationID != "E-second" || !record.LastEventAt.Equal(at) || !value.UpdatedAt.Equal(at) || record.SuccessfulEvaluations != 2 {
		t.Fatalf("last identities=%+v updated=%s", record, value.UpdatedAt)
	}
}

func fullyCoveredPlan(t *testing.T, value TopicPlan) TopicPlan {
	t.Helper()
	current := value
	at := value.UpdatedAt
	index := int32(1)
	for _, record := range value.Coverage {
		at = at.Add(time.Minute)
		questionID := "Q-full-" + record.Key
		var err error
		current, _, err = ApplyPublication(current, PublicationEvent{SessionID: value.Scope.SessionID, QuestionID: questionID, QuestionIndex: index, EntryID: record.EntryID, CoverageKeys: []string{record.Key}, Confirmed: true, OccurredAt: at})
		if err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Minute)
		current, _, err = ApplyEvaluation(current, EvaluationEvent{EvaluationID: "E-full-" + record.Key, QuestionID: questionID, Correctness: CorrectnessCorrect, Observations: []CoverageObservation{{Key: record.Key, Status: CoverageSufficient}}, OccurredAt: at})
		if err != nil {
			t.Fatal(err)
		}
		index++
	}
	return current
}

func mustSelect(t *testing.T, plan TopicPlan, budget int) Selection {
	t.Helper()
	out, err := SelectInitial(context.Background(), plan, strategy.Budget{RemainingQuestions: budget})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func coverTarget(t *testing.T, value TopicPlan, entryID, targetID string, status CoverageStatus) TopicPlan {
	t.Helper()
	current := value
	at := value.UpdatedAt
	index := int32(len(value.Publications) + 1)
	for _, record := range value.Coverage {
		if record.EntryID != entryID || record.TargetID != targetID || record.Status == status {
			continue
		}
		at = at.Add(time.Minute)
		questionID := "Q-" + record.Key
		publication, _, err := ApplyPublication(current, PublicationEvent{SessionID: value.Scope.SessionID, QuestionID: questionID, QuestionIndex: index, EntryID: entryID, CoverageKeys: []string{record.Key}, Confirmed: true, OccurredAt: at})
		if err != nil {
			t.Fatal(err)
		}
		current = publication
		at = at.Add(time.Minute)
		current, _, err = ApplyEvaluation(current, EvaluationEvent{EvaluationID: "E-" + record.Key, QuestionID: questionID, Correctness: CorrectnessNotAssessed, Observations: []CoverageObservation{{Key: record.Key, Status: status}}, OccurredAt: at})
		if err != nil {
			t.Fatal(err)
		}
		index++
	}
	return current
}

func routerRequestWithoutIssues() strategy.Request {
	quality := intervieweval.QualityAssessment{
		Completeness: intervieweval.QualitySufficient, Depth: intervieweval.QualitySufficient,
		Reasoning: intervieweval.QualitySufficient, Engineering: intervieweval.QualityNotApplicable,
		Innovation: intervieweval.QualityNotApplicable,
		Strengths:  []string{}, Deficiencies: []string{}, FollowUpTopics: []string{},
	}
	fact := intervieweval.FactAssessment{Status: intervieweval.FactStatusNoCheckableClaims, Claims: []intervieweval.FactCheckResult{}}
	return strategy.Request{
		Input: intervieweval.AssessmentInput{
			QuestionIndex: 2, Question: "解释项目技术条件", Answer: "候选人回答",
			Domain: "Go", Difficulty: "medium",
			History: []intervieweval.DialogueTurn{{QuestionIndex: 1, Question: "背景？", Answer: "历史回答"}},
		},
		Assessment: feedback.ParallelAssessment{
			QuestionIndex: 2,
			Quality:       feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.Succeeded, Value: &quality},
			Fact:          feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Succeeded, Value: &fact},
		},
		Budget: strategy.Budget{MaxFollowUps: 2, RemainingQuestions: 4},
	}
}

func hasProjectTopic(plan TopicPlan, name string) bool { return hasTopicName(plan, name) }

func hasTopicName(plan TopicPlan, name string) bool {
	for _, entry := range plan.Entries {
		if topicName(plan, entry.TopicID) == name {
			return true
		}
	}
	return false
}

func GoTopicName(plan TopicPlan, entry PlanEntry) string { return topicName(plan, entry.TopicID) }

func topicName(plan TopicPlan, topicID string) string {
	_ = plan
	if topicID == "" {
		return ""
	}
	// IDs are unique; the test maps through the original fixture names below.
	return fixtureNames[topicID]
}

var fixtureNames = map[string]string{}

func hasGeneralTarget(plan TopicPlan, name string) bool {
	for _, entry := range plan.Entries {
		if entry.SourceIntent == General {
			for _, target := range entry.Targets {
				if strings.EqualFold(target.Name, name) {
					return true
				}
			}
		}
	}
	return false
}

func normalizeFixtureNames(set topic.TopicSet) {
	for _, item := range set.Topics {
		fixtureNames[item.TopicID] = item.Name
	}
}
