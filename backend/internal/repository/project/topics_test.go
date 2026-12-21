package project

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
)

type topicEvidenceFixture struct {
	file     p.ProjectFile
	chunk    p.Chunk
	location p.SourceLocation
	evidence string
}

func topicEvidence(t *testing.T, r *MySQL, scope p.Scope) topicEvidenceFixture {
	t.Helper()
	file := file(t, r, scope, "internal/worker.go")
	contentHash := p.HashBytes(file.RawContent)
	profile := p.DefaultSplitterConfig().Profile()
	chunk := p.Chunk{
		ChunkID:   p.ChunkIdentity(scope, file.Path, p.ByteSpan{StartByte: 0, EndByte: file.ByteSize}, contentHash, profile),
		VersionID: scope.VersionID, FileID: file.FileID,
		ByteSpan:    p.ByteSpan{StartByte: 0, EndByte: file.ByteSize},
		ContentHash: contentHash, SplitterVersion: profile,
		Indexable: true, IndexState: p.IndexPending,
	}
	stored, err := r.SaveChunk(ctx, scope, chunk)
	stored = ok(t, stored, err)
	location, _, err := p.LocateChunk(file, stored)
	if err != nil {
		t.Fatal(err)
	}
	return topicEvidenceFixture{file: file, chunk: stored, location: location, evidence: d.SourceEvidenceID(scope, location)}
}

func topicSetForTest(scope p.Scope, profile topic.Profile, name string, evidence topicEvidenceFixture) topic.TopicSet {
	mechanisms := []topic.Mechanism{{Name: "后台任务重试", SourceStatus: topic.SourceObserved, EvidenceIDs: []string{evidence.evidence}}}
	value := topic.ProjectTopic{
		ProjectID: scope.ProjectID, ProjectVersionID: scope.VersionID, TopicProfile: profile.ID(),
		Name: name, Aliases: []string{}, BusinessScenario: "可靠处理异步任务",
		Mechanisms: mechanisms, TechnicalTags: []string{"Go", "retry"},
		Competencies:    []topic.Competency{topic.CompetencyMechanism, topic.SystemsEngineering},
		QuestionIntents: []topic.QuestionIntent{topic.IntentReliability},
		CognitiveDepths: []topic.CognitiveDepth{topic.DepthAnalyze},
		Importance:      topic.Important, SourceStatus: topic.SourceObserved,
		EvidenceRefs: []topic.SourceRef{{EvidenceID: evidence.evidence, ChunkID: evidence.chunk.ChunkID, Status: topic.SourceObserved, Kind: topic.SourceFile, Location: evidence.location}},
	}
	set := topic.TopicSet{Scope: scope, Profile: profile, Status: topic.GenerationReady, Topics: []topic.ProjectTopic{value}, GeneratedAt: time.Now().UTC(), ModelCalls: 1, Input: topic.InputStats{TokenState: "UNKNOWN"}}
	set.Normalize()
	set.TopicsHash = topic.TopicsHash(set.Topics)
	return set
}

func unbackedTopicSetForTest(scope p.Scope, profile topic.Profile, name string) topic.TopicSet {
	fileHash := p.HashBytes([]byte("func Run() error { return nil }"))
	contentHash := p.HashBytes([]byte("func Run() error { return nil }"))
	location := p.SourceLocation{
		Locator:   p.Locator{VersionID: scope.VersionID, FileID: 9, Path: "internal/worker.go", FileHash: fileHash},
		StartLine: 1, EndLine: 1,
	}
	location.ByteSpan = p.ByteSpan{StartByte: 0, EndByte: 32}
	location.ContentHash = contentHash
	evidenceID := string(p.HashBytes([]byte("evidence")))
	mechanisms := []topic.Mechanism{{Name: "后台任务重试", SourceStatus: topic.SourceObserved, EvidenceIDs: []string{evidenceID}}}
	value := topic.ProjectTopic{
		ProjectID: scope.ProjectID, ProjectVersionID: scope.VersionID, TopicProfile: profile.ID(),
		Name: name, Aliases: []string{}, BusinessScenario: "可靠处理异步任务",
		Mechanisms: mechanisms, TechnicalTags: []string{"Go"},
		Competencies: []topic.Competency{topic.CompetencyMechanism}, QuestionIntents: []topic.QuestionIntent{topic.IntentReliability},
		CognitiveDepths: []topic.CognitiveDepth{topic.DepthAnalyze}, Importance: topic.Important,
		EvidenceRefs: []topic.SourceRef{{EvidenceID: evidenceID, ChunkID: string(p.HashBytes([]byte("missing-chunk"))), Status: topic.SourceObserved, Kind: topic.SourceFile, Location: location}},
	}
	set := topic.TopicSet{Scope: scope, Profile: profile, Status: topic.GenerationReady, Topics: []topic.ProjectTopic{value}, GeneratedAt: time.Now().UTC(), ModelCalls: 1}
	set.Normalize()
	set.TopicsHash = topic.TopicsHash(set.Topics)
	return set
}

func readyFixture(t *testing.T) (*MySQL, *memoryDB, p.Scope, topicEvidenceFixture) {
	t.Helper()
	r, m, scope := fixture(t)
	evidence := topicEvidence(t, r, scope)
	m.tables["opt2_project_versions"][0]["status"] = p.Ready
	m.tables["opt2_project_versions"][0]["counts"] = []byte("{}")
	return r, m, scope, evidence
}

func TestTopicSetSaveReadReuseAndProfileIsolation(t *testing.T) {
	r, m, scope, evidence := readyFixture(t)
	profile := topic.DefaultProfile("fixture-topic-model")
	set := topicSetForTest(scope, profile, "异步任务重试", evidence)
	if err := r.SaveTopicSet(ctx, set); err != nil {
		t.Fatal(err)
	}
	got, err := r.GetTopicSet(ctx, scope, profile.ID())
	if err != nil || got.TopicsHash != set.TopicsHash || got.ModelCalls != 1 || len(got.Topics) != 1 {
		t.Fatal(got, err)
	}
	second := topic.DefaultProfile("fixture-topic-model-v2")
	empty := topic.TopicSet{Scope: scope, Profile: second, Status: topic.GenerationReady, Topics: []topic.ProjectTopic{}, GeneratedAt: time.Now().UTC(), ModelCalls: 1}
	empty.TopicsHash = topic.TopicsHash(empty.Topics)
	if err = r.SaveTopicSet(ctx, empty); err != nil {
		t.Fatal(err)
	}
	got, err = r.GetTopicSet(ctx, scope, second.ID())
	if err != nil || len(got.Topics) != 0 {
		t.Fatal("legal empty collection", got, err)
	}
	if err = r.SaveTopicSet(ctx, set); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate save = %v", err)
	}
	if err = r.SaveTopicSet(ctx, empty); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate empty save = %v", err)
	}
	if len(m.tables["opt2_project_topics"]) != 1 {
		t.Fatal("topic rows changed after duplicate save")
	}
}

func TestTopicSetFailureDoesNotOverwriteAndRequiresReady(t *testing.T) {
	r, m, scope, evidence := readyFixture(t)
	profile := topic.DefaultProfile("fixture-topic-model")
	set := topicSetForTest(scope, profile, "事务边界", evidence)
	m.failSQL = "INSERT INTO `opt2_project_topics`"
	if err := r.SaveTopicSet(ctx, set); err == nil {
		t.Fatal("injected insert failure ignored")
	}
	if _, err := r.GetTopicSet(ctx, scope, profile.ID()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("failed generation became visible: %v", err)
	}
	m.tables["opt2_project_versions"][0]["status"] = p.Processing
	if err := r.SaveTopicSet(ctx, set); !errors.Is(err, ErrNotReady) {
		t.Fatalf("non-ready write = %v", err)
	}
	wrong := scope
	wrong.OwnerID++
	if _, err := r.GetTopicSet(ctx, wrong, profile.ID()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign owner = %v", err)
	}
}

func TestTopicSetMarkerFailureRollsBackRowsAndVersionsAreIsolated(t *testing.T) {
	r, m, scope, evidence := readyFixture(t)
	profile := topic.DefaultProfile("fixture-topic-model")
	failed := topicSetForTest(scope, profile, "集合提交失败", evidence)
	m.failSQL = "UPDATE `opt2_project_versions`"
	if err := r.SaveTopicSet(ctx, failed); err == nil {
		t.Fatal("marker update failure ignored")
	}
	if len(m.tables["opt2_project_topics"]) != 0 {
		t.Fatal("topic rows visible without success marker")
	}
	if _, err := r.GetTopicSet(ctx, scope, profile.ID()); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	first := topicSetForTest(scope, profile, "版本一", evidence)
	if err := r.SaveTopicSet(ctx, first); err != nil {
		t.Fatal(err)
	}
	secondScope := version(t, r, scope.OwnerID, scope.ProjectID, 2)
	secondEvidence := topicEvidence(t, r, secondScope)
	m.tables["opt2_project_versions"][1]["status"] = p.Ready
	m.tables["opt2_project_versions"][1]["counts"] = []byte("{}")
	second := topicSetForTest(secondScope, profile, "版本二", secondEvidence)
	if err := r.SaveTopicSet(ctx, second); err != nil {
		t.Fatal(err)
	}
	v1, err := r.GetTopicSet(ctx, scope, profile.ID())
	if err != nil || len(v1.Topics) != 1 || v1.Topics[0].Name != "版本一" {
		t.Fatalf("v1 changed: %+v %v", v1, err)
	}
	v2, err := r.GetTopicSet(ctx, secondScope, profile.ID())
	if err != nil || len(v2.Topics) != 1 || v2.Topics[0].Name != "版本二" {
		t.Fatalf("v2 changed: %+v %v", v2, err)
	}
}

func TestTopicSetRejectsEvidenceWithoutReadyChunkBeforeFix(t *testing.T) {
	r, _, scope, _ := readyFixture(t)
	profile := topic.DefaultProfile("fixture-topic-model")
	set := unbackedTopicSetForTest(scope, profile, "伪造证据")
	if err := r.SaveTopicSet(ctx, set); err == nil {
		t.Fatal("topic with nonexistent chunk and synthetic evidence was saved")
	}
	if _, err := r.GetTopicSet(ctx, scope, profile.ID()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("invalid set became visible: %v", err)
	}
}

func TestCorruptTopicMarkerIsIntegrityFailure(t *testing.T) {
	profile := topic.DefaultProfile("fixture-topic-model")
	for name, counts := range map[string]struct {
		raw string
		err error
	}{
		"missing_namespace":   {`{}`, ErrNotFound},
		"null_namespace":      {`{"TopicGenerations":null}`, ErrIntegrity},
		"malformed_namespace": {`{"TopicGenerations":"not-json"}`, ErrIntegrity},
		"missing_profile":     {`{"TopicGenerations":{}}`, ErrNotFound},
		"malformed_marker":    {`{"TopicGenerations":{"id":"wrong"}}`, ErrIntegrity},
	} {
		t.Run(name, func(t *testing.T) {
			r, m, scope, _ := readyFixture(t)
			m.tables["opt2_project_versions"][0]["counts"] = []byte(counts.raw)
			if _, err := r.GetTopicSet(ctx, scope, profile.ID()); !errors.Is(err, counts.err) {
				t.Fatalf("marker returned %v, want %v", err, counts.err)
			}
		})
	}
}

func TestTopicDownMigrationClearsOnlyTopicGenerations(t *testing.T) {
	raw, err := os.ReadFile("../../../deploy/migrations/optimization02_project_topics_v1.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)
	remove := strings.Index(sql, "JSON_REMOVE")
	drop := strings.Index(sql, "DROP TABLE opt2_project_topics")
	if remove < 0 || drop < 0 || remove > drop || !strings.Contains(sql, "'$.TopicGenerations'") {
		t.Fatalf("down migration does not clear topic marker before drop:\n%s", sql)
	}
}

func TestTopicSetRejectsMismatchedAuthoritativeEvidence(t *testing.T) {
	tests := map[string]func(*topic.TopicSet){
		"evidence_id": func(set *topic.TopicSet) {
			fake := string(p.HashBytes([]byte("forged-evidence")))
			set.Topics[0].EvidenceRefs[0].EvidenceID = fake
			set.Topics[0].Mechanisms[0].EvidenceIDs[0] = fake
		},
		"location": func(set *topic.TopicSet) {
			set.Topics[0].EvidenceRefs[0].Location.EndByte--
		},
		"chunk_id": func(set *topic.TopicSet) {
			set.Topics[0].EvidenceRefs[0].ChunkID = string(p.HashBytes([]byte("missing-chunk")))
		},
		"status": func(set *topic.TopicSet) {
			set.Topics[0].EvidenceRefs[0].Status = topic.SourceCandidate
		},
		"kind": func(set *topic.TopicSet) {
			set.Topics[0].EvidenceRefs[0].Kind = topic.Documentation
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			r, m, scope, evidence := readyFixture(t)
			profile := topic.DefaultProfile("fixture-topic-model")
			set := topicSetForTest(scope, profile, "权威证据校验", evidence)
			mutate(&set)
			set.Normalize()
			set.TopicsHash = topic.TopicsHash(set.Topics)
			if err := r.SaveTopicSet(ctx, set); !errors.Is(err, ErrIntegrity) && !errors.Is(err, ErrInvalid) {
				t.Fatalf("mismatched evidence saved: %v", err)
			}
			if len(m.tables["opt2_project_topics"]) != 0 {
				t.Fatal("mismatched evidence wrote topic rows")
			}
			if _, err := r.GetTopicSet(ctx, scope, profile.ID()); !errors.Is(err, ErrNotFound) {
				t.Fatalf("mismatched evidence wrote marker: %v", err)
			}
		})
	}
}

func TestTopicSetRejectsCrossVersionEvidence(t *testing.T) {
	r, m, scope, evidence := readyFixture(t)
	profile := topic.DefaultProfile("fixture-topic-model")
	set := topicSetForTest(scope, profile, "跨版本证据", evidence)
	second := version(t, r, scope.OwnerID, scope.ProjectID, 2)
	m.tables["opt2_project_versions"][1]["status"] = p.Ready
	m.tables["opt2_project_versions"][1]["counts"] = []byte("{}")
	set.Scope = second
	set.Topics[0].ProjectID = second.ProjectID
	set.Topics[0].ProjectVersionID = second.VersionID
	set.Normalize()
	set.TopicsHash = topic.TopicsHash(set.Topics)
	if err := r.SaveTopicSet(ctx, set); !errors.Is(err, ErrIntegrity) && !errors.Is(err, ErrInvalid) {
		t.Fatalf("cross-version evidence saved: %v", err)
	}
	if len(m.tables["opt2_project_topics"]) != 0 {
		t.Fatal("cross-version evidence wrote topic rows")
	}
	if _, err := r.GetTopicSet(ctx, second, profile.ID()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-version evidence wrote marker: %v", err)
	}
}

func TestDeletedProjectCannotReadTopicsButRowsRemainForStage6Cleanup(t *testing.T) {
	r, m, scope, evidence := readyFixture(t)
	profile := topic.DefaultProfile("fixture-topic-model")
	set := topicSetForTest(scope, profile, "删除生命周期", evidence)
	if err := r.SaveTopicSet(ctx, set); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteProject(ctx, scope.OwnerID, scope.ProjectID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.GetTopicSet(ctx, scope, profile.ID()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted project topic read=%v", err)
	}
	if len(m.tables["opt2_project_topics"]) != 1 {
		t.Fatal("test double unexpectedly performed physical topic cleanup")
	}
}
