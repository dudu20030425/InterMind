package project_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"ai-eino-interview-agent/api/handler/interview/mianshi"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	state "ai-eino-interview-agent/internal/repository/interviewpersistence"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type campusTopicModel struct {
	*stage43TopicModel
	jdCalls, resumeCalls int
	sourcePriority       plan.Priority
	projects             []string
}

func (m *campusTopicModel) Generate(ctx context.Context, messages []*schema.Message, options ...model.Option) (*schema.Message, error) {
	switch {
	case strings.Contains(messages[0].Content, "岗位 JD 结构解析器"):
		m.jdCalls++
		return schema.AssistantMessage(`{"targets":[
			{"name":"Kubernetes","priority":"high","kind":"technical","competencies":["knowledge"]},
			{"name":"Code RAG","priority":"`+string(m.sourcePriority)+`","kind":"technical","competencies":["knowledge"]}
		]}`, nil), nil
	case strings.Contains(messages[0].Content, "摘录实际列出的项目标题"):
		m.resumeCalls++
		payload, err := json.Marshal(map[string][]string{"projects": m.projects})
		return schema.AssistantMessage(string(payload), nil), err
	default:
		return m.stage43TopicModel.Generate(ctx, messages, options...)
	}
}

func TestCampusProjectFactoryFirstQuestion(t *testing.T) {
	for _, tc := range []struct {
		name       string
		jdPriority plan.Priority
		want       plan.SourceIntent
	}{
		{"project only", "", plan.ProjectGrounded},
		{"matched project beats higher-priority general JD", plan.PriorityNormal, plan.ProjectGrounded},
		{"matched project wins an equal JD priority", plan.PriorityHigh, plan.ProjectGrounded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			fixture := stage43Ready(t)
			scope := state.OwnerKey{UserID: fixture.session.UserID, ReportID: fixture.session.ReportID + 51000, SessionID: "campus-fixture"}
			if err := fixture.repo.Stage55EnsureInterviewRecordForTest(scope); err != nil {
				t.Fatal(err)
			}
			sessionRepo, err := state.New(fixture.repo.Stage55DBForTest(), 8*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			build := fixture.snapshot.Build()
			binding := &fv.TrustedProjectBinding{
				OwnerID: build.Scope.OwnerID, ProjectID: build.Scope.ProjectID, VersionID: build.Scope.VersionID,
				SnapshotBuildID: string(build.BuildID), SnapshotManifestHash: string(build.ManifestHash), Fixture: true,
			}
			if _, err := sessionRepo.CreateOwnedForReport(ctx, scope, state.CreateCommand{
				CommandID: "engine:create", TotalLimit: 20, FollowUpLimit: 2, Project: binding,
			}); err != nil {
				t.Fatal(err)
			}
			project, err := fixture.repo.GetProject(ctx, binding.OwnerID, binding.ProjectID)
			if err != nil {
				t.Fatal(err)
			}
			const otherProject = "简历中的另一项工程"
			modelStub := &campusTopicModel{
				stage43TopicModel: fixture.topicModel, sourcePriority: tc.jdPriority,
				projects: []string{project.Name, otherProject},
			}
			resumeCalls := 0
			factory, err := mianshi.NewProjectOptimizationFactory(mianshi.ProjectOptimizationDependencies{
				ProjectRepository: fixture.repo, SessionRepository: sessionRepo, Snapshot: fixture.snapshot,
				Hybrid: fixture.hybrid, QuestionRetriever: fixture.retriever,
				TopicModel: modelStub, QuestionModel: &optimization03QuestionModel{},
				AtomicModel: &stage63BNoCallModel{}, SemanticModel: &stage63BNoCallModel{},
				AssociationModel: &stage63BNoCallModel{}, QualityModel: &stage55FixQualityModel{},
				Transport: &stage63BTransport{},
				LoadCampusResume: func(_ context.Context, owner uint, resume uint64) (string, error) {
					resumeCalls++
					if owner != uint(scope.UserID) || resume != 700 {
						t.Fatalf("unexpected resume request owner=%d resume=%d", owner, resume)
					}
					return project.Name + "\n" + otherProject, nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			req := mianshi.ProjectOptimizationRequest{
				UserID: uint(scope.UserID), ReportID: scope.ReportID, SessionID: scope.SessionID,
				Type: "综合面试", Domain: "校招简历面试", Difficulty: "中等", Binding: binding,
			}
			wantResumeCalls := 0
			if tc.jdPriority != "" {
				req.JobDescription = "要求 Kubernetes 和 Code RAG"
				req.ResumeID = 700
				wantResumeCalls = 1
			}
			options, err := factory.BuildProjectInterview(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := options.GenerateInitial(ctx, ""); err != nil {
				t.Fatal(err)
			}
			basis, err := fixture.repo.GetQuestionBasis(ctx, scope, 1)
			if err != nil || basis.SourceIntent != tc.want || basis.ProjectVersionID != binding.VersionID ||
				resumeCalls != wantResumeCalls || modelStub.resumeCalls != wantResumeCalls || modelStub.jdCalls != wantResumeCalls {
				t.Fatalf("basis=%+v err=%v resume=%d/%d JD=%d", basis, err, resumeCalls, modelStub.resumeCalls, modelStub.jdCalls)
			}
			if tc.want == plan.General {
				if basis.QuestionPlan.TargetName != "Kubernetes" || fixture.retriever.calls != 0 || len(basis.EvidenceRefs) != 0 {
					t.Fatalf("general JD question used code: %+v", basis)
				}
			} else if fixture.retriever.calls == 0 {
				t.Fatal("bound question did not use the fixed-version retrieval path")
			}
			if wantResumeCalls != 0 {
				current, err := fixture.repo.GetInterviewPlan(ctx, scope)
				if err != nil || current.Campus == nil || current.Campus.ProjectName != project.Name ||
					len(current.Campus.ResumeProjects) != 1 || current.Campus.ResumeProjects[0] != otherProject {
					t.Fatalf("resume mapping was not retained: %+v err=%v", current.Campus, err)
				}
				for _, entry := range current.Entries {
					for _, target := range entry.Targets {
						if strings.Contains(target.Name, otherProject) && (entry.SourceIntent != plan.General || entry.TopicID != "") {
							t.Fatalf("unbound resume project acquired source: %+v", entry)
						}
					}
				}
			}
		})
	}
}
