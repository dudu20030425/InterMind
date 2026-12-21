package mianshi

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interview"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	interviewplanDomain "ai-eino-interview-agent/internal/domain/interviewplan"
	projectDomain "ai-eino-interview-agent/internal/domain/project"
	projecttopicDomain "ai-eino-interview-agent/internal/domain/projecttopic"
	"ai-eino-interview-agent/internal/perfdiag"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	projectrepo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
	factverification "ai-eino-interview-agent/internal/service/factverification"
	service "ai-eino-interview-agent/internal/service/interviewpersistence"
	interviewplan "ai-eino-interview-agent/internal/service/interviewplan"
	projecttopic "ai-eino-interview-agent/internal/service/projecttopic"
	"ai-eino-interview-agent/internal/service/questiongeneration"
	"ai-eino-interview-agent/internal/service/questionplan"
	"github.com/cloudwego/eino/components/model"
)

var ErrProjectOptimizationUnavailable = errors.New("project interview execution is unavailable")

type ProjectOptimizationRequest struct {
	UserID         uint
	ReportID       uint64
	SessionID      string
	Type           string
	Domain         string
	Difficulty     string
	JobDescription string
	Binding        *fv.TrustedProjectBinding
	Transport      QuestionTransport
	ResumeID       uint64
}

type ProjectOptimizationFactory interface {
	BuildProjectInterview(context.Context, ProjectOptimizationRequest) (OptimizationOptions, error)
}

var projectOptimizationFactory struct {
	sync.RWMutex
	value ProjectOptimizationFactory
}

func ConfigureProjectOptimizationFactory(factory ProjectOptimizationFactory) {
	projectOptimizationFactory.Lock()
	projectOptimizationFactory.value = factory
	projectOptimizationFactory.Unlock()
}

func CurrentProjectOptimizationFactory() ProjectOptimizationFactory {
	projectOptimizationFactory.RLock()
	defer projectOptimizationFactory.RUnlock()
	return projectOptimizationFactory.value
}

// ProjectOptimizationDependencies are explicit, already-approved runtime
// dependencies. The factory never resolves ActiveVersionID or reads request
// supplied project IDs.
type ProjectOptimizationDependencies struct {
	ProjectRepository *projectrepo.MySQL
	SessionRepository repo.HybridRepository
	Snapshot          rag.Snapshot
	Hybrid            *rag.HybridRetriever
	QuestionRetriever questionplan.Retriever
	TopicModel        model.ToolCallingChatModel
	QuestionModel     questiongeneration.ChatModel
	AtomicModel       model.ToolCallingChatModel
	SemanticModel     model.ToolCallingChatModel
	AssociationModel  model.ToolCallingChatModel
	QualityModel      model.ToolCallingChatModel
	PublicKnowledge   func(context.Context, *fact.VerificationBudgetLedger) (factverification.Stage53PublicExecutor, error)
	PublicSnapshotID  string
	TotalQuestions    int32
	Transport         QuestionTransport
	LoadCampusResume  func(context.Context, uint, uint64) (string, error)
}

type fixedProjectOptimizationFactory struct {
	deps ProjectOptimizationDependencies
}

func NewProjectOptimizationFactory(deps ProjectOptimizationDependencies) (ProjectOptimizationFactory, error) {
	if deps.ProjectRepository == nil || deps.SessionRepository == nil || deps.Hybrid == nil ||
		deps.TopicModel == nil || deps.QuestionModel == nil ||
		deps.AtomicModel == nil || deps.SemanticModel == nil ||
		deps.AssociationModel == nil ||
		deps.QualityModel == nil || !availableTransport(deps.Transport) ||
		!deps.Snapshot.Build().Scope.Valid() {
		return nil, ErrProjectOptimizationUnavailable
	}
	if deps.QuestionRetriever == nil {
		deps.QuestionRetriever = deps.Hybrid
	}
	if deps.LoadCampusResume == nil {
		deps.LoadCampusResume = readCampusResume
	}
	if deps.TotalQuestions == 0 {
		deps.TotalQuestions = 20
	}
	if deps.TotalQuestions < 1 || deps.TotalQuestions > 20 {
		return nil, ErrProjectOptimizationUnavailable
	}
	return &fixedProjectOptimizationFactory{deps: deps}, nil
}

func (f *fixedProjectOptimizationFactory) BuildProjectInterview(
	ctx context.Context,
	request ProjectOptimizationRequest,
) (OptimizationOptions, error) {
	campus := IsCampusInterview(request.Type, request.Domain)
	if f == nil || ctx == nil || request.UserID == 0 || request.ReportID == 0 ||
		strings.TrimSpace(request.SessionID) == "" || len(request.SessionID) > 128 ||
		request.Binding == nil || request.Binding.Validate() != nil ||
		!interview.SupportsOptimization(request.Type, request.Domain) ||
		(!campus && (request.Type != "专项面试" || request.Domain != "Python")) {
		return OptimizationOptions{}, ErrProjectOptimizationUnavailable
	}
	binding := *request.Binding
	if binding.OwnerID != uint64(request.UserID) ||
		f.deps.Snapshot.Build().Scope != (projectDomain.Scope{
			OwnerID: binding.OwnerID, ProjectID: binding.ProjectID, VersionID: binding.VersionID,
		}) ||
		string(f.deps.Snapshot.Build().BuildID) != binding.SnapshotBuildID ||
		string(f.deps.Snapshot.Build().ManifestHash) != binding.SnapshotManifestHash {
		return OptimizationOptions{}, projectDomain.ErrProductionIndexDisabled
	}
	if err := f.deps.Snapshot.Recheck(ctx); err != nil {
		return OptimizationOptions{}, err
	}
	jdTargets := interviewplanDomain.CompetencyTargets{}
	if !campus {
		jdCtx, jdStage := perfdiag.StartScoped(ctx, "initial_jd_parse", "initial", request.ReportID, 1)
		jdTargets = parseInterviewJD(jdCtx, f.deps.TopicModel, request.JobDescription, request.Domain)
		status := "succeeded"
		if len(jdTargets.Targets) == 0 {
			status = "fallback_no_targets"
		}
		jdStage.Finish(jdCtx, status, "", map[string]any{"targets": len(jdTargets.Targets)})
	}

	scope := repo.OwnerKey{
		UserID: uint64(request.UserID), ReportID: request.ReportID, SessionID: request.SessionID,
	}
	factV2, err := newProjectStage5FactV2Verifier(ctx, f.deps, scope, binding, campus)
	if err != nil {
		return OptimizationOptions{}, err
	}
	planService, err := interviewplan.New(f.deps.ProjectRepository, interviewplan.DefaultServiceConfig())
	if err != nil {
		return OptimizationOptions{}, err
	}
	topicGenerator, err := projecttopic.NewGenerator(
		f.deps.TopicModel,
		projecttopic.DefaultGeneratorConfig("stage63b-project-topic-v1"),
	)
	if err != nil {
		return OptimizationOptions{}, err
	}
	topicService, err := projecttopic.NewService(
		f.deps.ProjectRepository, topicGenerator, projecttopic.DefaultServiceConfig(),
	)
	if err != nil {
		return OptimizationOptions{}, err
	}
	questionPlanService, err := questionplan.New(
		f.deps.ProjectRepository, f.deps.QuestionRetriever, questionplan.DefaultConfig(),
	)
	if err != nil {
		return OptimizationOptions{}, err
	}
	questionService, err := questiongeneration.New(
		f.deps.QuestionModel,
		f.deps.ProjectRepository,
		questiongeneration.Config{
			MaxInputBytes: questiongeneration.DefaultMaxInputBytes,
			MaxHistory:    6,
			ModelProfile:  "stage63b-project-question-v1",
		},
	)
	if err != nil {
		return OptimizationOptions{}, err
	}

	stage4Generator, err := service.NewStage4QuestionGenerator(
		service.Stage4QuestionRequestBuilderFunc(func(
			ctx context.Context,
			request strategy.Request,
			decision strategy.Decision,
			_ *fv.VerificationContext,
			_ []int,
		) (questiongeneration.Request, error) {
			currentBasis, readErr := f.deps.ProjectRepository.GetQuestionBasis(
				ctx, scope, request.Input.QuestionIndex,
			)
			if readErr != nil {
				return questiongeneration.Request{}, readErr
			}
			currentPlan, readErr := f.deps.ProjectRepository.GetInterviewPlan(ctx, scope)
			if readErr != nil {
				return questiongeneration.Request{}, readErr
			}
			selection, selectErr := planService.SelectNext(
				ctx, currentPlan, decision, request.Budget,
				currentBasis.QuestionPlan.EntryID, currentBasis.QuestionPlan.CoverageKey,
			)
			if selectErr != nil {
				return questiongeneration.Request{}, selectErr
			}
			retrievalCtx := perfdiag.WithScope(ctx, scope.ReportID, request.Input.QuestionIndex+1)
			evidence, runErr := questionPlanService.Run(retrievalCtx, questionplan.Request{
				Scope: scope, PlanRevision: currentPlan.Revision, Snapshot: f.deps.Snapshot,
				Selection: selection, Decision: decision, Budget: request.Budget,
				Fact: request.Assessment.Fact.Value, Quality: request.Assessment.Quality.Value,
			})
			if runErr != nil {
				return questiongeneration.Request{}, runErr
			}
			history := make([]questiongeneration.HistoryQuestion, 0, len(request.Input.History))
			for _, turn := range request.Input.History {
				history = append(history, questiongeneration.HistoryQuestion{
					QuestionIndex: turn.QuestionIndex, QuestionText: turn.Question,
					AnswerText: turn.Answer,
				})
			}
			return questiongeneration.Request{
				Evidence: evidence, QuestionIndex: request.Input.QuestionIndex + 1,
				History: history, AllowRewrite: true,
			}, nil
		}),
		questionService,
	)
	if err != nil {
		return OptimizationOptions{}, err
	}

	hybrid := service.HybridOptions{
		FactV2:              factV2,
		QualityModel:        f.deps.QualityModel,
		AssociationModel:    f.deps.AssociationModel,
		QuestionGeneratorV2: stage4Generator,
		EvaluationTimeout:   perfdiag.EvaluationTimeout,
		AssociationBudget:   perfdiag.AssociationTimeout,
		GenerationTimeout:   perfdiag.GenerationTimeout,
		Topic: func(ctx context.Context, _ repo.LoadedSession, input ie.AssessmentInput) (fv.TrustedTopicContext, error) {
			basis, err := f.deps.ProjectRepository.GetQuestionBasis(ctx, scope, input.QuestionIndex)
			if err != nil {
				return fv.TrustedTopicContext{}, err
			}
			variant := fv.TrustedText{Status: fv.Unconfirmed}
			if basis.QuestionPlan.TargetName == "标准Attention" {
				variant = fv.TrustedText{Status: fv.Confirmed, Text: "标准Attention"}
			}
			return fv.TrustedTopicContext{
				SnapshotID: "owned-question-plan/v1",
				SourceRef:  "owned-question-basis",
				Topic: fv.TrustedText{
					Status: fv.Confirmed, Text: basis.QuestionPlan.TargetName,
				},
				Variant: variant,
				Version: fv.TrustedText{Status: fv.Unconfirmed},
				Prerequisites: fv.TrustedPrerequisites{
					Status: fv.Unconfirmed, Texts: []string{},
				},
			}, nil
		},
		PublishQuestionBasis: func(
			ctx context.Context,
			owner repo.OwnerKey,
			index int32,
			eventID string,
		) error {
			basis, err := f.deps.ProjectRepository.BindQuestionBasisPublication(
				ctx, owner, index, eventID,
			)
			if err != nil {
				return err
			}
			occurredAt := time.Now().UTC().Truncate(time.Millisecond)
			if current, readErr := f.deps.ProjectRepository.GetInterviewPlan(ctx, owner); readErr == nil {
				for _, publication := range current.Publications {
					if publication.QuestionID == eventID {
						occurredAt = publication.OccurredAt
						break
					}
				}
			}
			coverage, err := planService.RecordPublication(
				ctx, owner, interviewplanDomain.PublicationEvent{
					SessionID: owner.SessionID, QuestionID: eventID, QuestionIndex: index,
					EntryID:      basis.QuestionPlan.EntryID,
					CoverageKeys: []string{basis.QuestionPlan.CoverageKey},
					Confirmed:    true, OccurredAt: occurredAt,
				},
			)
			if err != nil {
				return err
			}
			if coverage.Status == "not_published" {
				return interviewplanDomain.ErrNotPublished
			}
			return nil
		},
		ChecklistBasis: func(
			ctx context.Context,
			owner repo.OwnerKey,
			input ie.AssessmentInput,
		) (ie.ChecklistBasis, bool, error) {
			if owner != scope {
				return ie.ChecklistBasis{}, true, ErrProjectOptimizationUnavailable
			}
			basis, err := loadOptimizedQuestionBasis(ctx, f.deps.ProjectRepository, scope, binding, input)
			if err != nil {
				return ie.ChecklistBasis{}, true, err
			}
			return basis.ChecklistBasis(), true, nil
		},
		RecordEvaluation: func(
			ctx context.Context,
			owner repo.OwnerKey,
			input ie.AssessmentInput,
			assessment feedback.ParallelAssessment,
			evaluationID string,
		) error {
			if owner != scope {
				return ErrProjectOptimizationUnavailable
			}
			return recordOptimizedCoverage(
				ctx, f.deps.ProjectRepository, planService, scope, binding,
				input, assessment, evaluationID,
			)
		},
	}
	totalQuestions := f.deps.TotalQuestions
	followUps := 2
	return OptimizationOptions{
		Enabled: true, Repository: f.deps.SessionRepository, Hybrid: &hybrid,
		Transport: f.deps.Transport, TotalQuestions: totalQuestions, MaxFollowUps: &followUps,
		GenerateInitial: func(ctx context.Context, _ string) (string, error) {
			planConfig := interviewplan.SessionConfig{
				Scope: scope, ProjectID: binding.ProjectID, ProjectVersionID: binding.VersionID,
				InterviewType: request.Type, Difficulty: request.Difficulty,
			}
			if campus {
				var resume string
				if request.ResumeID != 0 {
					var err error
					resume, err = f.deps.LoadCampusResume(ctx, request.UserID, request.ResumeID)
					if err != nil {
						return "", err
					}
					planConfig.ResumeID = &request.ResumeID
				}
				project, err := f.deps.ProjectRepository.GetProject(ctx, binding.OwnerID, binding.ProjectID)
				if err != nil {
					return "", err
				}
				projectName := strings.TrimSpace(project.Name)
				backgroundCtx, backgroundStage := perfdiag.StartScoped(ctx, "initial_resume_project_extract", "initial", scope.ReportID, 1)
				background, err := campusProjectBackground(backgroundCtx, f.deps.TopicModel, resume, projectName)
				if err != nil {
					backgroundStage.Finish(backgroundCtx, "failed", perfdiag.ErrorCode(backgroundCtx, err, "resume_project_extract_failed"), nil)
					return "", err
				}
				backgroundStage.Finish(backgroundCtx, "succeeded", "", map[string]any{"project_titles": len(background)})
				jdCtx, jdStage := perfdiag.StartScoped(ctx, "initial_jd_parse", "initial", scope.ReportID, 1)
				parsedJD := parseInterviewJD(jdCtx, f.deps.TopicModel, request.JobDescription, request.Domain)
				jdStatus := "succeeded"
				if len(parsedJD.Targets) == 0 {
					jdStatus = "fallback_no_targets"
				}
				jdStage.Finish(jdCtx, jdStatus, "", map[string]any{"targets": len(parsedJD.Targets)})
				planConfig.Campus = &interviewplanDomain.CampusContext{
					ProjectName: projectName, ResumeProjects: background,
					JDTargets: parsedJD,
				}
			}
			topics, err := topicService.Ensure(
				ctx,
				f.deps.Snapshot,
				projecttopic.DefaultGeneratorConfig("stage63b-project-topic-v1").Profile,
			)
			if err != nil {
				return "", fmt.Errorf("project topic planning: %w", err)
			}
			targets := projectInterviewTargets(topics.Set, request.Domain)
			if len(jdTargets.Targets) > 0 {
				targets = mergeInterviewTargets(jdTargets, targets)
			}
			built, err := planService.Ensure(ctx, topics, nil, planConfig, targets)
			if err != nil ||
				(built.Status != interviewplan.BuildReady && built.Status != interviewplan.BuildReused) {
				return "", fmt.Errorf("project interview plan: %w", errors.Join(err, interviewplan.ErrInvalid))
			}
			budget := strategy.Budget{RemainingQuestions: int(totalQuestions)}
			selection, err := planService.SelectInitial(ctx, built.Plan, budget)
			if err != nil || !selection.Selected {
				return "", fmt.Errorf(
					"project initial selection: %w",
					errors.Join(err, interviewplanDomain.ErrNoQuestionPlan),
				)
			}
			initialRetrievalCtx := perfdiag.WithScope(ctx, scope.ReportID, 1)
			evidence, err := questionPlanService.Run(initialRetrievalCtx, questionplan.Request{
				Scope: scope, PlanRevision: built.Plan.Revision, Snapshot: f.deps.Snapshot,
				Selection: selection, Budget: budget, Initial: true,
			})
			if err != nil {
				return "", fmt.Errorf("project evidence plan: %w", err)
			}
			generated, err := questionService.Run(ctx, questiongeneration.Request{
				Evidence: evidence, QuestionIndex: 1, AllowRewrite: true,
			})
			if err != nil || generated.Status != questiongeneration.StatusGenerated ||
				strings.TrimSpace(generated.Candidate.QuestionText) == "" ||
				generated.Basis.ProjectID != binding.ProjectID ||
				generated.Basis.ProjectVersionID != binding.VersionID ||
				string(generated.Basis.SnapshotBuildID) != binding.SnapshotBuildID ||
				string(generated.Basis.SnapshotManifest) != binding.SnapshotManifestHash {
				return "", fmt.Errorf(
					"project question generation: %w",
					errors.Join(err, questiongeneration.ErrPersistence),
				)
			}
			return generated.Candidate.QuestionText, nil
		},
		InitialTopic: func(ctx context.Context, owner repo.OwnerKey, question string) (string, error) {
			if owner != scope {
				return "", ErrProjectOptimizationUnavailable
			}
			basis, err := f.deps.ProjectRepository.GetQuestionBasis(ctx, owner, 1)
			if err != nil {
				return "", err
			}
			if basis.QuestionText != question || basis.ProjectID != binding.ProjectID ||
				basis.ProjectVersionID != binding.VersionID ||
				string(basis.SnapshotBuildID) != binding.SnapshotBuildID ||
				string(basis.SnapshotManifest) != binding.SnapshotManifestHash {
				return "", questiongeneration.ErrPersistence
			}
			switch basis.QuestionPlan.SourceIntent {
			case interviewplanDomain.ProjectGrounded:
				if strings.TrimSpace(basis.QuestionPlan.TopicID) == "" {
					return "", questiongeneration.ErrPersistence
				}
				return basis.QuestionPlan.TopicID, nil
			case interviewplanDomain.General:
				if basis.QuestionPlan.TopicID != "" || strings.TrimSpace(basis.QuestionPlan.EntryID) == "" {
					return "", questiongeneration.ErrPersistence
				}
				// General has no project topic; EntryID remains the stable Opt1 identity.
				return basis.QuestionPlan.EntryID, nil
			default:
				return "", questiongeneration.ErrPersistence
			}
		},
	}, nil
}

func loadOptimizedQuestionBasis(
	ctx context.Context,
	repository *projectrepo.MySQL,
	scope repo.OwnerKey,
	binding fv.TrustedProjectBinding,
	input ie.AssessmentInput,
) (interviewplanDomain.QuestionBasis, error) {
	basis, err := repository.GetQuestionBasis(ctx, scope, input.QuestionIndex)
	if err != nil {
		return interviewplanDomain.QuestionBasis{}, err
	}
	if basis.Scope != scope || basis.QuestionIndex != input.QuestionIndex ||
		basis.QuestionText != input.Question ||
		basis.ProjectID != binding.ProjectID || basis.ProjectVersionID != binding.VersionID ||
		string(basis.SnapshotBuildID) != binding.SnapshotBuildID ||
		string(basis.SnapshotManifest) != binding.SnapshotManifestHash ||
		basis.Publication == nil || basis.Publication.Validate(basis) != nil {
		return interviewplanDomain.QuestionBasis{}, interviewplanDomain.ErrQuestionBasisInvalid
	}
	return basis, nil
}

func recordOptimizedCoverage(
	ctx context.Context,
	repository *projectrepo.MySQL,
	plans *interviewplan.Service,
	scope repo.OwnerKey,
	binding fv.TrustedProjectBinding,
	input ie.AssessmentInput,
	assessment feedback.ParallelAssessment,
	evaluationID string,
) error {
	if plans == nil || !assessment.Quality.Success() || assessment.Checklist == nil {
		return nil
	}
	basis, err := loadOptimizedQuestionBasis(ctx, repository, scope, binding, input)
	if err != nil {
		return err
	}
	observations, err := interviewplanDomain.CoverageFromChecklist(
		basis, *assessment.Checklist, input.Answer,
	)
	if err != nil {
		return err
	}
	if len(observations) == 0 {
		return nil
	}
	correctness := interviewplanDomain.CorrectnessNotAssessed
	if assessment.Fact.Success() && assessment.Fact.Value != nil {
		correctness = interviewplanDomain.CorrectnessFromFact(*assessment.Fact.Value)
	}
	event := interviewplanDomain.EvaluationEvent{
		EvaluationID: evaluationID,
		QuestionID:   basis.Publication.EventID,
		Observations: observations,
		Correctness:  correctness,
	}
	current, err := repository.GetInterviewPlan(ctx, scope)
	if err != nil {
		return err
	}
	if existing, ok := findOptimizedEvaluation(current, evaluationID); ok {
		return sameOptimizedEvaluation(existing, event)
	}
	occurredAt := time.Now().UTC()
	if occurredAt.Before(current.UpdatedAt) {
		occurredAt = current.UpdatedAt
	}
	event.OccurredAt = occurredAt
	if _, err := plans.RecordEvaluation(ctx, scope, event); err != nil {
		latest, readErr := repository.GetInterviewPlan(ctx, scope)
		if readErr == nil {
			if existing, ok := findOptimizedEvaluation(latest, evaluationID); ok {
				return sameOptimizedEvaluation(existing, event)
			}
		}
		return err
	}
	return nil
}

func findOptimizedEvaluation(
	plan interviewplanDomain.TopicPlan,
	evaluationID string,
) (interviewplanDomain.EvaluationRef, bool) {
	for _, evaluation := range plan.Evaluations {
		if evaluation.EvaluationID == evaluationID {
			return evaluation, true
		}
	}
	return interviewplanDomain.EvaluationRef{}, false
}

func sameOptimizedEvaluation(
	existing interviewplanDomain.EvaluationRef,
	event interviewplanDomain.EvaluationEvent,
) error {
	want := append([]interviewplanDomain.CoverageObservation(nil), event.Observations...)
	got := append([]interviewplanDomain.CoverageObservation(nil), existing.Observations...)
	sort.Slice(want, func(i, j int) bool { return want[i].Key < want[j].Key })
	sort.Slice(got, func(i, j int) bool { return got[i].Key < got[j].Key })
	if existing.QuestionID != event.QuestionID || existing.Correctness != event.Correctness ||
		len(got) != len(want) {
		return interviewplanDomain.ErrConflict
	}
	for i := range want {
		if got[i] != want[i] {
			return interviewplanDomain.ErrConflict
		}
	}
	return nil
}

func projectInterviewTargets(
	set projecttopicDomain.TopicSet,
	domain string,
) interviewplanDomain.CompetencyTargets {
	type candidate struct {
		name, canonical string
		domainMatch     bool
		important       bool
	}
	candidates := make([]candidate, 0, len(set.Topics))
	domainKey := interviewplanDomain.CanonicalTechnology(domain)
	for _, item := range set.Topics {
		match := interviewplanDomain.CanonicalTechnology(item.Name) == domainKey
		for _, tag := range item.TechnicalTags {
			match = match || interviewplanDomain.CanonicalTechnology(tag) == domainKey
		}
		candidates = append(candidates, candidate{
			name: item.Name, canonical: interviewplanDomain.CanonicalTechnology(item.Name),
			domainMatch: match, important: item.Importance == projecttopicDomain.Important,
		})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].domainMatch != candidates[j].domainMatch {
			return candidates[i].domainMatch
		}
		if candidates[i].important != candidates[j].important {
			return candidates[i].important
		}
		return candidates[i].canonical < candidates[j].canonical
	})
	seen := map[string]bool{}
	targets := make([]interviewplanDomain.CompetencyTarget, 0, 3)
	for _, item := range candidates {
		if seen[item.canonical] {
			continue
		}
		seen[item.canonical] = true
		priority := interviewplanDomain.PriorityNormal
		if item.domainMatch || item.important {
			priority = interviewplanDomain.PriorityHigh
		}
		targets = append(targets, interviewplanDomain.CompetencyTarget{
			Name: item.name, Priority: priority, Kind: interviewplanDomain.TargetTechnical,
		})
		if len(targets) == 3 {
			break
		}
	}
	if len(targets) == 0 {
		targets = append(targets, interviewplanDomain.CompetencyTarget{
			Name: domain, Priority: interviewplanDomain.PriorityHigh,
			Kind: interviewplanDomain.TargetTechnical,
		})
	}
	return interviewplanDomain.CompetencyTargets{Targets: targets}
}

func mergeInterviewTargets(
	primary interviewplanDomain.CompetencyTargets,
	fallback interviewplanDomain.CompetencyTargets,
) interviewplanDomain.CompetencyTargets {
	const maxTargets = interviewplan.DefaultMaxJDTargets
	targets := make([]interviewplanDomain.CompetencyTarget, 0, maxTargets)
	seen := map[string]bool{}
	for _, group := range [][]interviewplanDomain.CompetencyTarget{primary.Targets, fallback.Targets} {
		for _, target := range group {
			key := interviewplanDomain.CanonicalTechnology(target.Name)
			if key == "" || seen[key] || len(targets) == maxTargets {
				continue
			}
			seen[key] = true
			targets = append(targets, target)
		}
	}
	return interviewplanDomain.CompetencyTargets{Targets: targets}
}
