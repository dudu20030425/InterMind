package interviewpersistence

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	d "ai-eino-interview-agent/internal/domain/coderag"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	"ai-eino-interview-agent/internal/service/questiongeneration"
	qplan "ai-eino-interview-agent/internal/service/questionplan"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type stage55QuestionChat struct {
	calls           int
	projectEvidence bool
}

func (c *stage55QuestionChat) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	c.calls++
	kind, refs := "reasoning", []string{}
	if c.projectEvidence {
		kind, refs = "project_fact", []string{"E1"}
	}
	raw, _ := json.Marshal(map[string]any{
		"assessment_points": []map[string]any{{
			"description": "说明版本一致性检查失败后的处理",
			"kind":        kind, "importance": "required",
			"evidence_refs": refs, "evaluation_criteria": "说明检查条件与保守处理",
			"acceptable_alternatives": []string{},
		}},
		"question_text": "当版本一致性检查失败时，你会如何保守处理当前问题？",
	})
	return schema.AssistantMessage(string(raw), nil), nil
}

type stage55QuestionStore struct {
	values map[string]plan.QuestionBasis
}

type stage55ConfigRepository struct {
	repo.HybridRepository
}

type stage55ConfigVerifier struct{}

func (*stage55ConfigVerifier) VerifyV2(
	context.Context,
	ie.AssessmentInput,
	fv.InputRef,
	fv.TrustedTopicContext,
) (FactV2Outcome, error) {
	return FactV2Outcome{}, nil
}

type stage55ConfigGenerator struct{}

func (*stage55ConfigGenerator) GenerateVerified(
	context.Context,
	strategy.Request,
	strategy.Decision,
	*fv.VerificationContext,
	[]int,
) (interviewnext.Question, error) {
	return interviewnext.Question{}, nil
}

type stage55ResultRunner struct {
	result questiongeneration.Result
	err    error
}

func (r stage55ResultRunner) Run(
	context.Context,
	questiongeneration.Request,
) (questiongeneration.Result, error) {
	return r.result, r.err
}

func (s *stage55QuestionStore) SaveQuestionBasis(_ context.Context, value plan.QuestionBasis) (plan.QuestionBasis, bool, error) {
	s.values[value.Scope.SessionID] = value
	return value, false, nil
}

func (s *stage55QuestionStore) GetQuestionBasis(_ context.Context, scope ip.Scope, _ int32) (plan.QuestionBasis, error) {
	return s.values[scope.SessionID], nil
}

func TestStage55Stage4QuestionGeneratorUsesExistingServiceAndBasis(t *testing.T) {
	scope := ip.Scope{UserID: 11, ReportID: 12, SessionID: "stage55-stage4-question"}
	questionPlan := plan.QuestionPlan{
		Profile: plan.QuestionPlanProfile, Scope: scope,
		TopicPlanHash: p.HashBytes([]byte("topic-plan")), TopicPlanRevision: 1,
		ProjectID: 21, ProjectVersionID: 22,
		SnapshotBuildID:  p.HashBytes([]byte("snapshot-build")),
		SnapshotManifest: p.HashBytes([]byte("snapshot-manifest")),
		Strategy:         strategy.NewTopic, SourceIntent: plan.General,
		EntryID: string(p.HashBytes([]byte("entry"))), CoverageKey: string(p.HashBytes([]byte("coverage"))),
		TargetName: "版本一致性", QuestionIntent: topic.IntentReliability,
		CognitiveDepth: topic.DepthAnalyze, Objective: "考察版本一致性失败后的保守处理",
		RequiredEvidence: []d.EvidenceRole{d.Definition}, Reason: "stage55 adapter fixture",
	}
	evidence := qplan.Result{Status: qplan.StatusNotRequested, Question: questionPlan}
	evidence.View.Context.Objective = questionPlan.Objective
	chat := &stage55QuestionChat{}
	store := &stage55QuestionStore{values: map[string]plan.QuestionBasis{}}
	service, err := questiongeneration.New(chat, store, questiongeneration.Config{
		MaxInputBytes: 64 * 1024, MaxHistory: 4, ModelProfile: "stage55-adapter-fixture",
	})
	if err != nil {
		t.Fatal(err)
	}
	generator, err := NewStage4QuestionGenerator(
		Stage4QuestionRequestBuilderFunc(func(
			context.Context, strategy.Request, strategy.Decision, *fv.VerificationContext, []int,
		) (questiongeneration.Request, error) {
			return questiongeneration.Request{Evidence: evidence, QuestionIndex: 1}, nil
		}),
		service,
	)
	if err != nil {
		t.Fatal(err)
	}
	verified, err := generator.GenerateVerifiedWithMetrics(
		context.Background(),
		strategy.Request{Input: ie.AssessmentInput{QuestionIndex: 0}},
		strategy.Decision{Strategy: strategy.NewTopic, Status: strategy.Generate, CanGenerate: true},
		nil, nil,
	)
	if err != nil || verified.Question.QuestionText == "" || chat.calls != 1 ||
		verified.InterviewerGenerate != 1 {
		t.Fatalf("question=%+v err=%v calls=%d", verified, err, chat.calls)
	}
	stored := store.values[scope.SessionID]
	if stored.Validate() != nil || stored.QuestionPlan.Strategy != strategy.NewTopic ||
		stored.QuestionIndex != 1 {
		t.Fatalf("stored basis=%+v", stored)
	}
}

func TestStage55Stage4QuestionGeneratorUsesPublishedSourceEvidence(t *testing.T) {
	scope := ip.Scope{UserID: 11, ReportID: 12, SessionID: "stage55-stage4-source"}
	questionPlan := plan.QuestionPlan{
		Profile: plan.QuestionPlanProfile, Scope: scope,
		TopicPlanHash: p.HashBytes([]byte("topic-plan")), TopicPlanRevision: 2,
		ProjectID: 21, ProjectVersionID: 22,
		SnapshotBuildID:  p.HashBytes([]byte("snapshot-build")),
		SnapshotManifest: p.HashBytes([]byte("snapshot-manifest")),
		Strategy:         strategy.NewTopic, SourceIntent: plan.ProjectGrounded,
		EntryID: string(p.HashBytes([]byte("entry"))), TopicID: string(p.HashBytes([]byte("topic"))),
		TargetID: string(p.HashBytes([]byte("target"))), CoverageKey: string(p.HashBytes([]byte("coverage"))),
		TargetName: "源码证据生成", QuestionIntent: topic.IntentReliability,
		CognitiveDepth: topic.DepthAnalyze, Objective: "基于已发布源码证据考察版本一致性失败时的处理",
		RequiredEvidence: []d.EvidenceRole{d.Implementation}, Reason: "stage55 source adapter fixture",
	}
	source := "func load(ctx context.Context) error { return checkSnapshot(ctx) }"
	loc := p.SourceLocation{
		Locator: p.Locator{
			VersionID: questionPlan.ProjectVersionID, FileID: 1,
			Path: "internal/cache/load.go", FileHash: p.HashBytes([]byte("load.go")),
			ByteSpan:    p.ByteSpan{StartByte: 0, EndByte: uint64(len(source))},
			ContentHash: p.HashBytes([]byte(source)),
		},
		StartLine: 1, EndLine: 1,
	}
	evidenceID := d.SourceEvidenceID(p.Scope{
		OwnerID: scope.UserID, ProjectID: questionPlan.ProjectID,
		VersionID: questionPlan.ProjectVersionID,
	}, loc)
	evidence := qplan.Result{Status: qplan.StatusFound, Question: questionPlan}
	evidence.View.Context.QueryID = "stage55-source-query"
	evidence.View.Context.Objective = questionPlan.Objective
	evidence.View.Context.RequiredRoles = []d.EvidenceRole{d.Implementation}
	evidence.View.Context.Evidence = []qplan.ModelEvidence{{
		RefID: "E1", EvidenceID: evidenceID, Path: loc.Path,
		StartLine: 1, EndLine: 1, StartByte: 0, EndByte: uint64(len(source)),
		Source: source, Roles: []d.EvidenceRole{d.Implementation}, SourceKind: topic.SourceFile,
	}}
	evidence.Retrieval.QueryID = evidence.View.Context.QueryID
	evidence.Retrieval.Purpose = d.Question
	evidence.Retrieval.Objective = questionPlan.Objective
	evidence.Retrieval.Status = d.Found
	evidence.Retrieval.Snapshot = p.IndexBuild{
		Scope: p.Scope{
			OwnerID: scope.UserID, ProjectID: questionPlan.ProjectID,
			VersionID: questionPlan.ProjectVersionID,
		},
		BuildID: questionPlan.SnapshotBuildID, ManifestHash: questionPlan.SnapshotManifest,
	}
	evidence.Retrieval.Evidence = []d.CodeEvidence{{
		EvidenceID: evidenceID, Location: loc, Source: source,
		ChunkID: string(p.HashBytes([]byte("source-chunk"))),
	}}
	chat := &stage55QuestionChat{projectEvidence: true}
	store := &stage55QuestionStore{values: map[string]plan.QuestionBasis{}}
	service, err := questiongeneration.New(chat, store, questiongeneration.Config{
		MaxInputBytes: 64 * 1024, MaxHistory: 4, ModelProfile: "stage55-source-fixture",
	})
	if err != nil {
		t.Fatal(err)
	}
	generator, err := NewStage4QuestionGenerator(
		Stage4QuestionRequestBuilderFunc(func(
			context.Context, strategy.Request, strategy.Decision, *fv.VerificationContext, []int,
		) (questiongeneration.Request, error) {
			return questiongeneration.Request{Evidence: evidence, QuestionIndex: 1}, nil
		}),
		service,
	)
	if err != nil {
		t.Fatal(err)
	}
	verified, err := generator.GenerateVerifiedWithMetrics(
		context.Background(),
		strategy.Request{Input: ie.AssessmentInput{QuestionIndex: 0}},
		strategy.Decision{Strategy: strategy.NewTopic, Status: strategy.Generate, CanGenerate: true},
		nil, nil,
	)
	if err != nil || verified.InterviewerGenerate != 1 ||
		verified.Question.QuestionText == "" {
		t.Fatalf("source question=%+v err=%v", verified, err)
	}
	basis := store.values[scope.SessionID]
	if basis.Validate() != nil || basis.ProjectID != questionPlan.ProjectID ||
		basis.ProjectVersionID != questionPlan.ProjectVersionID ||
		len(basis.EvidenceRefs) != 1 ||
		basis.EvidenceRefs[0].EvidenceID != evidenceID ||
		basis.EvidenceRefs[0].Path != loc.Path ||
		basis.EvidenceRefs[0].ContentHash != loc.ContentHash {
		t.Fatalf("source evidence basis=%+v", basis)
	}
}

func TestStage55HybridConfigurationDispatchIsExplicit(t *testing.T) {
	repository := &stage55ConfigRepository{}
	quality := &semanticModel{}
	interviewer := &semanticModel{}
	question := &stage55ConfigGenerator{}
	v1 := &fact.Pipeline{}
	v2 := &stage55ConfigVerifier{}
	for _, tc := range []struct {
		name    string
		options HybridOptions
		valid   bool
	}{
		{
			name: "v1_valid",
			options: HybridOptions{
				Fact: v1, QualityModel: quality, InterviewerModel: interviewer,
			},
			valid: true,
		},
		{
			name: "v2_valid",
			options: HybridOptions{
				FactV2: v2, QualityModel: quality, QuestionGeneratorV2: question,
			},
			valid: true,
		},
		{
			name: "v1_missing_interviewer",
			options: HybridOptions{
				Fact: v1, QualityModel: quality, QuestionGeneratorV2: question,
			},
			valid: false,
		},
		{
			name: "v2_missing_question_generator",
			options: HybridOptions{
				FactV2: v2, QualityModel: quality, InterviewerModel: interviewer,
			},
			valid: false,
		},
		{
			name: "mixed_v1_v2",
			options: HybridOptions{
				Fact: v1, FactV2: v2, QualityModel: quality,
				InterviewerModel: interviewer, QuestionGeneratorV2: question,
			},
			valid: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, err := NewHybrid(repository, tc.options)
			if tc.valid && (err != nil || service == nil) {
				t.Fatalf("valid config rejected: %v", err)
			}
			if !tc.valid && (err == nil || service != nil) {
				t.Fatal("invalid config accepted")
			}
		})
	}
}

func TestStage55QuestionAdapterUsesPerCallMetrics(t *testing.T) {
	decision := strategy.Decision{
		Strategy: strategy.NewTopic, Status: strategy.Generate, CanGenerate: true,
	}
	request := strategy.Request{Input: ie.AssessmentInput{QuestionIndex: 0}}
	builderErr := errors.New("builder failed")
	builderFailure, err := NewStage4QuestionGenerator(
		Stage4QuestionRequestBuilderFunc(func(
			context.Context, strategy.Request, strategy.Decision, *fv.VerificationContext, []int,
		) (questiongeneration.Request, error) {
			return questiongeneration.Request{}, builderErr
		}),
		stage55ResultRunner{},
	)
	if err != nil {
		t.Fatal(err)
	}
	verified, err := builderFailure.GenerateVerifiedWithMetrics(
		context.Background(), request, decision, nil, nil)
	if !errors.Is(err, builderErr) || verified.InterviewerGenerate != 0 {
		t.Fatalf("builder failure metrics: %+v %v", verified, err)
	}

	modelErr := errors.New("generation failed after model call")
	runnerFailure, err := NewStage4QuestionGenerator(
		Stage4QuestionRequestBuilderFunc(func(
			context.Context, strategy.Request, strategy.Decision, *fv.VerificationContext, []int,
		) (questiongeneration.Request, error) {
			return questiongeneration.Request{
				Evidence:      qplan.Result{Status: qplan.StatusNotRequested},
				QuestionIndex: 1,
			}, nil
		}),
		stage55ResultRunner{
			result: questiongeneration.Result{
				Status:  questiongeneration.StatusFailed,
				Metrics: questiongeneration.Metrics{ChatCalls: 1},
			},
			err: modelErr,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	verified, err = runnerFailure.GenerateVerifiedWithMetrics(
		context.Background(), request, decision, nil, nil)
	if !errors.Is(err, modelErr) || verified.InterviewerGenerate != 1 {
		t.Fatalf("model failure metrics: %+v %v", verified, err)
	}
}
