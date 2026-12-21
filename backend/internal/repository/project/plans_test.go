package project

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
)

func planFixture(t *testing.T) (*MySQL, *memoryDB, plan.TopicPlan, ip.Scope) {
	t.Helper()
	r, m, scope, evidence := readyFixture(t)
	profile := topic.DefaultProfile("fixture-plan")
	topics := topicSetForTest(scope, profile, "后台任务重试", evidence)
	if err := r.SaveTopicSet(ctx, topics); err != nil {
		t.Fatal(err)
	}
	session := ip.Scope{UserID: scope.OwnerID, ReportID: 91, SessionID: "Plan-Session"}
	m.tables["interview_state_sessions"] = []memoryRow{{"user_id": int64(scope.OwnerID), "report_id": int64(session.ReportID), "session_id": session.SessionID}}
	input := plan.BuildInput{
		Scope: session, ProjectID: scope.ProjectID, ProjectVersionID: scope.VersionID,
		TopicProfile: profile.ID(), TopicsHash: topics.TopicsHash,
		InterviewType: "专项面试", Difficulty: "advanced", Topics: topics,
		Targets: plan.CompetencyTargets{Targets: []plan.CompetencyTarget{{Name: "Go", Priority: plan.PriorityHigh}}},
		Now:     time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC),
	}
	value, err := plan.Build(input)
	if err != nil {
		t.Fatal(err)
	}
	return r, m, value, session
}

func TestInterviewPlanCreateReadReuseAndBinding(t *testing.T) {
	r, m, value, session := planFixture(t)
	saved, reused, err := r.CreateInterviewPlan(ctx, value)
	if err != nil || reused || saved.PlanHash != value.PlanHash {
		t.Fatalf("create=%+v reused=%v err=%v", saved, reused, err)
	}
	read, err := r.GetInterviewPlan(ctx, session)
	if err != nil || read.PlanHash != value.PlanHash {
		t.Fatalf("read=%+v err=%v", read, err)
	}
	again, reused, err := r.CreateInterviewPlan(ctx, value)
	if err != nil || !reused || again.PlanHash != value.PlanHash {
		t.Fatalf("reuse=%+v reused=%v err=%v", again, reused, err)
	}
	if len(m.tables["opt2_interview_plans"]) != 1 {
		t.Fatal("duplicate plan row")
	}
	for _, bad := range []ip.Scope{
		{UserID: session.UserID + 1, ReportID: session.ReportID, SessionID: session.SessionID},
		{UserID: session.UserID, ReportID: session.ReportID + 1, SessionID: session.SessionID},
		{UserID: session.UserID, ReportID: session.ReportID, SessionID: session.SessionID + "-other"},
	} {
		if _, err := r.GetInterviewPlan(ctx, bad); !errors.Is(err, ErrNotFound) {
			t.Fatalf("foreign scope %+v = %v", bad, err)
		}
	}
}

func TestInterviewPlanCoverageUpdateAndVersionConflict(t *testing.T) {
	r, m, value, session := planFixture(t)
	if _, _, err := r.CreateInterviewPlan(ctx, value); err != nil {
		t.Fatal(err)
	}
	entry := value.Entries[0]
	at := value.CreatedAt.Add(time.Minute)
	published, changed, err := plan.ApplyPublication(value, plan.PublicationEvent{SessionID: session.SessionID, QuestionID: "Q1", QuestionIndex: 1, EntryID: entry.EntryID, CoverageKeys: entry.CoverageKeys, Confirmed: true, OccurredAt: at})
	if err != nil || !changed {
		t.Fatal(published, changed, err)
	}
	if err := r.UpdateInterviewPlan(ctx, published, value.Revision); err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateInterviewPlan(ctx, published, value.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale update = %v", err)
	}
	read, err := r.GetInterviewPlan(ctx, session)
	if err != nil || read.Revision != 2 || len(read.Publications) != 1 {
		t.Fatal(read, err)
	}
	attacked := clonePlanForTest(t, read)
	attacked.Coverage[0].Status = plan.CoverageSufficient
	attacked.Revision = read.Revision + 1
	attacked.UpdatedAt = read.UpdatedAt.Add(time.Minute)
	attacked.Normalize()
	if err := r.UpdateInterviewPlan(ctx, attacked, read.Revision); !errors.Is(err, ErrConflict) && !errors.Is(err, ErrInvalid) {
		t.Fatalf("direct coverage mutation=%v", err)
	}
	if current, err := r.GetInterviewPlan(ctx, session); err != nil || current.Revision != read.Revision || current.PlanHash != read.PlanHash {
		t.Fatal("coverage mutation polluted plan", current, err)
	}
	m.failSQL = "UPDATE `opt2_interview_plans`"
	evaluated, _, err := plan.ApplyEvaluation(read, plan.EvaluationEvent{EvaluationID: "E1", QuestionID: "Q1", Correctness: plan.CorrectnessIncorrect, Observations: []plan.CoverageObservation{{Key: entry.CoverageKeys[0], Status: plan.CoverageSufficient}}, OccurredAt: at.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateInterviewPlan(ctx, evaluated, read.Revision); err == nil {
		t.Fatal("injected update failure ignored")
	}
	unchanged, err := r.GetInterviewPlan(ctx, session)
	if err != nil || unchanged.Revision != 2 || len(unchanged.Evaluations) != 0 {
		t.Fatal("failed update polluted plan", unchanged, err)
	}
}

func TestInterviewPlanInsertFailureAndProjectDeletion(t *testing.T) {
	r, m, value, session := planFixture(t)
	m.failSQL = "INSERT INTO `opt2_interview_plans`"
	if _, _, err := r.CreateInterviewPlan(ctx, value); err == nil {
		t.Fatal("injected plan insert failure ignored")
	}
	if len(m.tables["opt2_interview_plans"]) != 0 {
		t.Fatal("failed insert wrote row")
	}
	if _, _, err := r.CreateInterviewPlan(ctx, value); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteProject(ctx, uint64(session.UserID), value.ProjectID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.GetInterviewPlan(ctx, session); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted project plan read=%v", err)
	}
	if len(m.tables["opt2_interview_plans"]) != 1 {
		t.Fatal("test double unexpectedly physically cleaned plan")
	}
}

func TestInterviewPlanDefinitionConflict(t *testing.T) {
	r, m, value, session := planFixture(t)
	if _, _, err := r.CreateInterviewPlan(ctx, value); err != nil {
		t.Fatal(err)
	}
	set, err := r.GetTopicSet(ctx, p.Scope{OwnerID: uint64(session.UserID), ProjectID: value.ProjectID, VersionID: value.ProjectVersionID}, value.TopicProfile)
	if err != nil {
		t.Fatal(err)
	}
	targets := value.Targets
	targets.Targets = append(append([]plan.CompetencyTarget(nil), targets.Targets...), plan.CompetencyTarget{Name: "RAG", Priority: plan.PriorityNormal})
	changed, err := plan.Build(plan.BuildInput{
		Scope: session, ProjectID: value.ProjectID, ProjectVersionID: value.ProjectVersionID,
		TopicProfile: value.TopicProfile, TopicsHash: value.TopicsHash,
		InterviewType: value.InterviewType, Difficulty: value.Difficulty, Targets: targets,
		Topics: set, Now: value.CreatedAt.Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.CreateInterviewPlan(ctx, changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed targets = %v", err)
	}
	secondScope := version(t, r, uint64(session.UserID), value.ProjectID, 2)
	secondEvidence := topicEvidence(t, r, secondScope)
	m.tables["opt2_project_versions"][1]["status"] = p.Ready
	m.tables["opt2_project_versions"][1]["counts"] = []byte("{}")
	profile := topic.DefaultProfile("fixture-plan")
	topics2 := topicSetForTest(secondScope, profile, "后台任务重试", secondEvidence)
	if err := r.SaveTopicSet(ctx, topics2); err != nil {
		t.Fatal(err)
	}
	input := plan.BuildInput{
		Scope: session, ProjectID: value.ProjectID, ProjectVersionID: secondScope.VersionID,
		TopicProfile: profile.ID(), TopicsHash: topics2.TopicsHash,
		InterviewType: value.InterviewType, Difficulty: value.Difficulty, Targets: value.Targets, Topics: topics2,
		Now: value.CreatedAt.Add(time.Minute),
	}
	v2Plan, err := plan.Build(input)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.CreateInterviewPlan(ctx, v2Plan); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed version accepted: %v", err)
	}
	read, err := r.GetInterviewPlan(ctx, session)
	if err != nil || read.ProjectVersionID != value.ProjectVersionID {
		t.Fatal("old plan overwritten", read, err)
	}
}

func TestInterviewPlanRejectsUnknownSession(t *testing.T) {
	r, m, value, _ := planFixture(t)
	m.tables["interview_state_sessions"] = nil
	if _, _, err := r.CreateInterviewPlan(ctx, value); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown session = %v", err)
	}
}

func TestInterviewPlanUpdateCannotChangeDefinition(t *testing.T) {
	r, _, value, _ := planFixture(t)
	if _, _, err := r.CreateInterviewPlan(ctx, value); err != nil {
		t.Fatal(err)
	}
	changed := clonePlanForTest(t, value)
	changed.Entries[0].Priority = plan.PriorityNormal
	if changed.Entries[0].Priority == value.Entries[0].Priority {
		changed.Entries[0].Priority = plan.PriorityHigh
	}
	changed.Revision = 2
	changed.UpdatedAt = value.UpdatedAt.Add(time.Minute)
	changed.Normalize()
	if err := r.UpdateInterviewPlan(ctx, changed, 1); !errors.Is(err, ErrConflict) && !errors.Is(err, ErrInvalid) {
		t.Fatalf("definition-changing update=%v", err)
	}
	read, err := r.GetInterviewPlan(ctx, planScope(value))
	if err != nil || read.Revision != 1 || read.PlanHash != value.PlanHash {
		t.Fatal("definition-changing update polluted stored plan", read, err)
	}
}

func TestInterviewPlanMigrationBindsSessionProjectAndScope(t *testing.T) {
	data, err := os.ReadFile("../../../deploy/migrations/optimization02_interview_plans_v1.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(data)
	for _, required := range []string{
		"UNIQUE KEY uq_interview_plan_scope (user_id, session_id, report_id)",
		"REFERENCES interview_state_sessions (user_id, session_id, report_id)",
		"FOREIGN KEY (project_id, project_version_id)",
		"plan_json JSON NOT NULL",
	} {
		if !strings.Contains(sql, required) {
			t.Fatalf("migration missing %q", required)
		}
	}
	if !strings.Contains(sql, "AutoMigrate must not run it") {
		t.Fatal("migration does not document explicit-only execution")
	}
}

func TestInterviewPlanRejectsForgedDefinition(t *testing.T) {
	tests := map[string]func(*plan.TopicPlan){
		"topic_id": func(value *plan.TopicPlan) {
			value.Entries[0].TopicID = string(p.HashBytes([]byte("forged-topic")))
		},
		"mechanism": func(value *plan.TopicPlan) {
			value.Entries[0].Mechanisms[0].Name = "伪造机制"
		},
		"evidence_id": func(value *plan.TopicPlan) {
			fake := string(p.HashBytes([]byte("forged-evidence")))
			value.Entries[0].Mechanisms[0].EvidenceIDs[0] = fake
		},
		"match_reason": func(value *plan.TopicPlan) {
			value.Entries[0].MatchReasons[0].Value = "伪造匹配依据"
		},
		"duplicate_coverage": func(value *plan.TopicPlan) {
			value.Coverage = append(value.Coverage, value.Coverage[0])
		},
		"publication_without_coverage": func(value *plan.TopicPlan) {
			value.Publications = []plan.PublicationRef{{
				QuestionID: "Q-empty", QuestionIndex: 1, EntryID: value.Entries[0].EntryID,
				OccurredAt: value.UpdatedAt.Add(time.Minute),
			}}
			value.Revision = 2
			value.UpdatedAt = value.UpdatedAt.Add(time.Minute)
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			r, m, value, _ := planFixture(t)
			forged := clonePlanForTest(t, value)
			mutate(&forged)
			forged.Normalize()
			if _, _, err := r.CreateInterviewPlan(ctx, forged); err == nil {
				t.Fatal("forged plan definition accepted")
			}
			if len(m.tables["opt2_interview_plans"]) != 0 {
				t.Fatal("forged plan wrote row")
			}
		})
	}
}

func TestInterviewPlanGetRejectsForgedPersistedDefinition(t *testing.T) {
	tests := map[string]func(*plan.TopicPlan){
		"mechanism": func(value *plan.TopicPlan) {
			value.Entries[0].Mechanisms[0].Name = "伪造持久机制"
		},
		"duplicate_coverage": func(value *plan.TopicPlan) {
			value.Coverage = append(value.Coverage, value.Coverage[0])
		},
		"publication_without_coverage": func(value *plan.TopicPlan) {
			value.Publications = []plan.PublicationRef{{
				QuestionID: "Q-empty", QuestionIndex: 1, EntryID: value.Entries[0].EntryID,
				OccurredAt: value.UpdatedAt.Add(time.Minute),
			}}
			value.Revision = 2
			value.UpdatedAt = value.UpdatedAt.Add(time.Minute)
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			r, m, value, session := planFixture(t)
			if _, _, err := r.CreateInterviewPlan(ctx, value); err != nil {
				t.Fatal(err)
			}
			forged := clonePlanForTest(t, value)
			mutate(&forged)
			forged.Normalize()
			data, err := json.Marshal(forged)
			if err != nil {
				t.Fatal(err)
			}
			row := m.tables["opt2_interview_plans"][0]
			row["plan_json"] = data
			row["plan_hash"] = rawHash(forged.PlanHash)
			if _, err := r.GetInterviewPlan(ctx, session); !errors.Is(err, ErrIntegrity) {
				t.Fatalf("forged persisted plan read=%v", err)
			}
		})
	}
}

func clonePlanForTest(t *testing.T, value plan.TopicPlan) plan.TopicPlan {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var out plan.TopicPlan
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func planScope(value plan.TopicPlan) ip.Scope { return value.Scope }
