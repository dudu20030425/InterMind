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
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	interviewplanDomain "ai-eino-interview-agent/internal/domain/interviewplan"
	iprepo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	"ai-eino-interview-agent/internal/service/coderag"
	factverification "ai-eino-interview-agent/internal/service/factverification"
	svc "ai-eino-interview-agent/internal/service/interviewpersistence"
	interviewplan "ai-eino-interview-agent/internal/service/interviewplan"
	questiongeneration "ai-eino-interview-agent/internal/service/questiongeneration"
	questionplan "ai-eino-interview-agent/internal/service/questionplan"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type stage55FixAtomicModel struct {
	calls int
	raw   string
}

func (m *stage55FixAtomicModel) Generate(
	_ context.Context,
	messages []*schema.Message,
	_ ...model.Option,
) (*schema.Message, error) {
	m.calls++
	var input ie.AssessmentInput
	raw := messages[1].Content
	start := strings.Index(raw, "{")
	if start < 0 || json.Unmarshal([]byte(raw[start:]), &input) != nil {
		return nil, errors.New("stage55 fix atomic input")
	}
	draft := fact.DraftAssessmentV2{
		CoverageStatus: "declared_complete", CoverageReason: "stage55-fix real service fixture",
		Claims: []fact.DraftClaimV2{{
			Quotes: []fact.DraftQuote{{Quote: input.Answer, Occurrence: "1"}},
			Claim:  input.Answer, ClaimType: "principle",
			Subject: "问题规划", Relation: "使用", Object: "源码快照",
			Negation: "affirmed", ConditionStatus: "not_expressed", ConditionTexts: []string{},
			VersionStatus: "not_expressed", SpeechAct: "assertion",
			VerificationScope: "private", EvidenceDomains: []string{"private_project"},
			ImportanceHint: "secondary", PreliminaryVerdict: "unknown",
			PreliminarySeverity: "none", Reason: "private project claim",
		}},
	}
	data, err := json.Marshal(draft)
	m.raw = string(data)
	return schema.AssistantMessage(string(data), nil), err
}

func (m *stage55FixAtomicModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("unexpected stream")
}

func (m *stage55FixAtomicModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

type stage55FixPrivateSemantic struct {
	calls int
	raw   string
}

func (m *stage55FixPrivateSemantic) Generate(
	ctx context.Context,
	messages []*schema.Message,
	_ ...model.Option,
) (*schema.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.calls++
	var input fv.JointEvidenceInputV2
	found := false
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i] == nil || !json.Valid([]byte(messages[i].Content)) {
			continue
		}
		if json.Unmarshal([]byte(messages[i].Content), &input) == nil && len(input.Claims) > 0 {
			found = true
			break
		}
	}
	if !found {
		return nil, errors.New("stage55 fix semantic input")
	}
	draft := fv.JointSemanticDraftV2{Results: []fv.JointClaimResultDraftV2{}}
	for _, claim := range input.Claims {
		row := fv.JointClaimResultDraftV2{
			ClaimID: claim.ClaimID, OverallRelation: "refutes",
			OverallReason: "project source uses snapshot verification", NecessaryPremise: "none",
			CorrectionText: "", CorrectionRefs: []string{},
			CorrectionStatus: fv.CorrectionSupportUnavailable,
			Unresolved:       []string{},
			DomainResults:    []fv.JointDomainResultDraftV2{},
		}
		for _, domain := range claim.RequiredDomains {
			result := fv.JointDomainResultDraftV2{
				Domain: domain, Relation: "insufficient",
				Coverage: fv.SemanticCoverageNone, Citations: []fv.JointCitationDraftV2{},
				Reason: "no matching evidence",
			}
			for _, evidence := range claim.Evidence {
				if evidence.Domain == domain && strings.Contains(evidence.Content, "Snapshot") {
					quote := evidence.Content
					if len(quote) > 2048 {
						quote = quote[:2048]
					}
					result = fv.JointDomainResultDraftV2{
						Domain: domain, Relation: "refutes",
						Coverage: fv.SemanticCoverageFull,
						Citations: []fv.JointCitationDraftV2{{
							CitationID: evidence.CitationID, Quote: quote,
						}},
						Reason: "source verifies snapshots",
					}
					break
				}
			}
			row.DomainResults = append(row.DomainResults, result)
		}
		if len(row.DomainResults) == len(claim.RequiredDomains) {
			refs := []string{}
			whole := len(claim.RequiredDomains) > 0
			for _, result := range row.DomainResults {
				if result.Relation != "refutes" || result.Coverage != fv.SemanticCoverageFull ||
					len(result.Citations) == 0 {
					whole = false
					break
				}
				for _, citation := range result.Citations {
					refs = append(refs, citation.CitationID)
				}
			}
			if whole {
				row.CorrectionText = "Snapshot"
				row.CorrectionRefs = refs
				row.CorrectionStatus = fv.CorrectionSupportSupported
			}
		}
		draft.Results = append(draft.Results, row)
	}
	data, err := json.Marshal(draft)
	m.raw = string(data)
	return schema.AssistantMessage(string(data), nil), err
}

func (m *stage55FixPrivateSemantic) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("unexpected stream")
}

func (m *stage55FixPrivateSemantic) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

type stage55FixQualityModel struct{}

func (*stage55FixQualityModel) Generate(_ context.Context, messages []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	quality := map[string]any{
		"completeness": "sufficient", "depth": "sufficient", "reasoning": "sufficient",
		"engineering": "not_applicable", "innovation": "not_applicable",
		"strengths": []string{}, "deficiencies": []string{}, "follow_up_topics": []string{},
	}
	if len(messages) < 2 || messages[1] == nil {
		data, _ := json.Marshal(quality)
		return schema.AssistantMessage(string(data), nil), nil
	}
	var payload struct {
		Assessment struct {
			Answer string `json:"answer"`
		} `json:"assessment"`
		AssessmentPoints []struct {
			PointID string `json:"point_id"`
		} `json:"assessment_points"`
	}
	start := strings.Index(messages[1].Content, "\n{")
	if start >= 0 {
		if err := json.Unmarshal([]byte(messages[1].Content[start+1:]), &payload); err != nil {
			return nil, err
		}
	} else if strings.HasPrefix(strings.TrimSpace(messages[1].Content), "{") {
		if err := json.Unmarshal([]byte(strings.TrimSpace(messages[1].Content)), &payload); err != nil {
			return nil, err
		}
	}
	if len(payload.AssessmentPoints) == 0 {
		data, _ := json.Marshal(quality)
		return schema.AssistantMessage(string(data), nil), nil
	}
	checklist := make([]map[string]any, 0, len(payload.AssessmentPoints))
	for _, point := range payload.AssessmentPoints {
		checklist = append(checklist, map[string]any{
			"point_id": point.PointID, "coverage_status": "covered",
			"answer_quote": payload.Assessment.Answer, "reason": "fixture covered",
		})
	}
	data, err := json.Marshal(map[string]any{"quality": quality, "checklist": checklist})
	return schema.AssistantMessage(string(data), nil), err
}

func (*stage55FixQualityModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("unexpected stream")
}

func (*stage55FixQualityModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return &stage55FixQualityModel{}, nil
}

func stage55FixPrivateAdapter(
	t *testing.T,
	fixture stage43Fixture,
) (*svc.Stage54FactV2Verifier, *stage55FixAtomicModel, *stage55FixPrivateSemantic) {
	t.Helper()
	stage3RAG, err := factverification.NewStage3VerificationRAG(fixture.hybrid, fixture.snapshot)
	if err != nil {
		t.Fatal(err)
	}
	codeExecutor, err := factverification.NewCodeRAGExecutor(
		fixture.repo, fixture.repo, stage3RAG, coderag.EvidenceOptions{},
	)
	if err != nil {
		t.Fatal(err)
	}
	atomicModel := &stage55FixAtomicModel{}
	atomic, err := fact.NewAtomicService(context.Background(), atomicModel)
	if err != nil {
		t.Fatal(err)
	}
	semantic := &stage55FixPrivateSemantic{}
	adapter, err := svc.NewStage54FactV2Verifier(atomic,
		svc.Stage54FactV2BuilderFunc(func(
			ctx context.Context,
			in ie.AssessmentInput,
			classified fact.ClassifiedAtomicExtraction,
			ref fv.InputRef,
			topic fv.TrustedTopicContext,
		) (svc.Stage54FactV2Bundle, error) {
			build := fixture.snapshot.Build()
			request := fact.VerificationRouteRequestV2{
				SchemaVersion: fact.VerificationRouteRequestSchemaV2,
				Extraction:    classified.Extraction,
				Requirements:  classified.Requirements,
				Context: fv.RoutingContext{
					Policy: fv.DefaultRoutingPolicy(), Topic: topic,
					Rules:     fv.RuleCatalogView{SnapshotID: "stage55-fix/v1", Checks: []fv.RuleApplicability{}},
					Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeUnavailable, SnapshotRef: "stage55-fix/no-public"},
					Budget: fv.BudgetSnapshot{
						Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1,
						ChargedLLMCalls: 1, RemainingMS: 8000,
					},
					Conflicts: []fv.TrustedConflict{},
				},
				PrivateProject: fv.PrivateProjectAvailability{
					Status: fv.ProjectAvailable,
					Project: fv.TrustedProjectBinding{
						OwnerID:              fixture.projectScope.OwnerID,
						ProjectID:            fixture.projectScope.ProjectID,
						VersionID:            fixture.projectScope.VersionID,
						SnapshotBuildID:      string(build.BuildID),
						SnapshotManifestHash: string(build.ManifestHash), Fixture: true,
					},
				},
			}
			if err := request.Validate(in.Answer); err != nil {
				return svc.Stage54FactV2Bundle{}, err
			}
			return svc.Stage54FactV2Bundle{
				Request: request, RequestID: "stage55-fix-private",
				Code: codeExecutor, SemanticModel: semantic,
			}, nil
		}), func() int { return atomicModel.calls })
	if err != nil {
		t.Fatal(err)
	}
	return adapter, atomicModel, semantic
}

func TestStage55FixRealPrivateFactV2Adapter(t *testing.T) {
	fixture := stage43Ready(t)
	stage3RAG, err := factverification.NewStage3VerificationRAG(fixture.hybrid, fixture.snapshot)
	if err != nil {
		t.Fatal(err)
	}
	codeExecutor, err := factverification.NewCodeRAGExecutor(
		fixture.repo, fixture.repo, stage3RAG, coderag.EvidenceOptions{},
	)
	if err != nil {
		t.Fatal(err)
	}
	atomicModel := &stage55FixAtomicModel{}
	atomic, err := fact.NewAtomicService(context.Background(), atomicModel)
	if err != nil {
		t.Fatal(err)
	}
	semantic := &stage55FixPrivateSemantic{}
	adapter, err := svc.NewStage54FactV2Verifier(atomic,
		svc.Stage54FactV2BuilderFunc(func(
			ctx context.Context,
			in ie.AssessmentInput,
			classified fact.ClassifiedAtomicExtraction,
			ref fv.InputRef,
			topic fv.TrustedTopicContext,
		) (svc.Stage54FactV2Bundle, error) {
			build := fixture.snapshot.Build()
			request := fact.VerificationRouteRequestV2{
				SchemaVersion: fact.VerificationRouteRequestSchemaV2,
				Extraction:    classified.Extraction,
				Requirements:  classified.Requirements,
				Context: fv.RoutingContext{
					Policy: fv.DefaultRoutingPolicy(), Topic: topic,
					Rules: fv.RuleCatalogView{SnapshotID: "stage55-fix/v1", Checks: []fv.RuleApplicability{}},
					Knowledge: fv.PublicKnowledgeAvailability{
						Status: fv.KnowledgeUnavailable, SnapshotRef: "stage55-fix/no-public",
					},
					Budget: fv.BudgetSnapshot{
						Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1,
						ChargedLLMCalls: 1, RemainingMS: 8000,
					},
					Conflicts: []fv.TrustedConflict{},
				},
				PrivateProject: fv.PrivateProjectAvailability{
					Status: fv.ProjectAvailable,
					Project: fv.TrustedProjectBinding{
						OwnerID:              fixture.projectScope.OwnerID,
						ProjectID:            fixture.projectScope.ProjectID,
						VersionID:            fixture.projectScope.VersionID,
						SnapshotBuildID:      string(build.BuildID),
						SnapshotManifestHash: string(build.ManifestHash), Fixture: true,
					},
				},
			}
			if err := classified.Requirements.Validate(in.Answer, classified.Extraction); err != nil {
				return svc.Stage54FactV2Bundle{}, errors.New("requirements: " + err.Error())
			}
			v1 := fv.VerificationRouteRequest{
				SchemaVersion: fv.RoutingSchemaV1, Extraction: classified.Extraction,
				ExtractionContentHash: classified.Requirements.ExtractionContentHash,
				Context:               request.Context,
			}
			if err := request.Context.Topic.Validate(); err != nil {
				return svc.Stage54FactV2Bundle{}, errors.New("topic: " + err.Error())
			}
			if err := request.Context.Rules.Validate(); err != nil {
				return svc.Stage54FactV2Bundle{}, errors.New("rules: " + err.Error())
			}
			if err := request.Context.Knowledge.Validate(); err != nil {
				return svc.Stage54FactV2Bundle{}, errors.New("knowledge: " + err.Error())
			}
			if err := request.Context.Budget.Validate(request.Context.Policy); err != nil {
				return svc.Stage54FactV2Bundle{}, errors.New("budget: " + err.Error())
			}
			if err := v1.Validate(in.Answer); err != nil {
				return svc.Stage54FactV2Bundle{}, errors.New("v1 routing: " + err.Error())
			}
			if err := request.PrivateProject.Validate(); err != nil {
				return svc.Stage54FactV2Bundle{}, errors.New("project: " + err.Error())
			}
			if err := request.Validate(in.Answer); err != nil {
				return svc.Stage54FactV2Bundle{}, errors.New("v2 routing: " + err.Error())
			}
			return svc.Stage54FactV2Bundle{
				Request: request, RequestID: "stage55-fix-private",
				Code: codeExecutor, SemanticModel: semantic,
			}, nil
		}), func() int { return atomicModel.calls })
	if err != nil {
		t.Fatal(err)
	}
	answer := "项目问题规划没有校验源码快照。"
	hash, _ := fv.AnswerHash(answer)
	in := ie.AssessmentInput{
		QuestionIndex: 1, Question: "项目问题规划如何保证源码快照可信？",
		Answer: answer, Domain: "AI", Difficulty: "advanced", History: []ie.DialogueTurn{},
	}
	ref := fv.InputRef{
		Owner:     fv.OwnerScope{UserID: fixture.session.UserID, ReportID: fixture.session.ReportID, SessionID: fixture.session.SessionID},
		AttemptID: "stage55-fix-private-attempt", QuestionIndex: 1, DialogueID: 1, AnswerHash: hash,
	}
	outcome, err := adapter.VerifyV2(context.Background(), in, ref, fv.TrustedTopicContext{
		SnapshotID: "stage55-fix-topic", SourceRef: "owned-question",
		Topic:         fv.TrustedText{Status: fv.Confirmed, Text: "Code RAG"},
		Variant:       fv.TrustedText{Status: fv.Unconfirmed},
		Version:       fv.TrustedText{Status: fv.Unconfirmed},
		Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if atomicModel.calls != 1 || semantic.calls != 1 ||
		outcome.AtomicExtractionGenerate != 1 ||
		outcome.Metrics.ActualEvidenceGenerate != 1 ||
		len(outcome.Envelope.Claims) != 1 ||
		outcome.Envelope.Claims[0].FinalVerdict != ie.VerdictIncorrect ||
		outcome.Envelope.Claims[0].Severity != ie.SeverityE1 ||
		len(outcome.Envelope.Claims[0].CitationIDs) == 0 {
		t.Fatalf("private V2 outcome=%+v atomic=%d semantic=%d", outcome, atomicModel.calls, semantic.calls)
	}
	if outcome.Envelope.Request.PrivateProject.Project.ProjectID != fixture.projectScope.ProjectID ||
		outcome.Envelope.Request.PrivateProject.Project.VersionID != fixture.projectScope.VersionID {
		t.Fatal("private project binding lost")
	}
}

func TestStage55FixRealAdapterBuilderFailureAfterExtraction(t *testing.T) {
	atomicModel := &stage55FixAtomicModel{}
	atomic, err := fact.NewAtomicService(context.Background(), atomicModel)
	if err != nil {
		t.Fatal(err)
	}
	builderErr := errors.New("trusted planner initialization failed")
	builderCalls := 0
	adapter, err := svc.NewStage54FactV2Verifier(atomic,
		svc.Stage54FactV2BuilderFunc(func(
			context.Context,
			ie.AssessmentInput,
			fact.ClassifiedAtomicExtraction,
			fv.InputRef,
			fv.TrustedTopicContext,
		) (svc.Stage54FactV2Bundle, error) {
			builderCalls++
			return svc.Stage54FactV2Bundle{}, builderErr
		}), func() int { return atomicModel.calls })
	if err != nil {
		t.Fatal(err)
	}
	answer := "项目问题规划没有校验源码快照。"
	hash, _ := fv.AnswerHash(answer)
	ref := fv.InputRef{
		Owner:     fv.OwnerScope{UserID: 1, ReportID: 2, SessionID: "session"},
		AttemptID: "attempt", QuestionIndex: 1, DialogueID: 1, AnswerHash: hash,
	}
	outcome, err := adapter.VerifyV2(context.Background(), ie.AssessmentInput{
		QuestionIndex: 1, Question: "项目问题规划如何保证源码快照可信？",
		Answer: answer, Domain: "AI", Difficulty: "advanced", History: []ie.DialogueTurn{},
	}, ref, fv.TrustedTopicContext{
		SnapshotID: "topic", SourceRef: "owned-question",
		Topic:         fv.TrustedText{Status: fv.Confirmed, Text: "Code RAG"},
		Variant:       fv.TrustedText{Status: fv.Unconfirmed},
		Version:       fv.TrustedText{Status: fv.Unconfirmed},
		Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}},
	})
	if !errors.Is(err, builderErr) || builderCalls != 1 || atomicModel.calls != 1 ||
		outcome.AtomicExtractionGenerate != 1 || outcome.Envelope.SchemaVersion != "" {
		t.Fatalf("builder failure outcome=%+v calls=%d/%d err=%v",
			outcome, atomicModel.calls, builderCalls, err)
	}
}

func TestStage55FixPrivateStage4PublicationAndPersistenceClosure(t *testing.T) {
	fixture := stage43Ready(t)
	adapter, atomicModel, semantic := stage55FixPrivateAdapter(t, fixture)
	questionModel := &stage45QuestionModel{}
	questionService, err := questiongeneration.New(questionModel, fixture.repo, questiongeneration.Config{
		MaxInputBytes: 64 * 1024, MaxHistory: 6, ModelProfile: "stage55-fix-question",
	})
	if err != nil {
		t.Fatal(err)
	}
	initialStage43, err := fixture.service.Run(jobContext, questionplan.Request{
		Scope: fixture.session, PlanRevision: fixture.plan.Plan.Revision, Snapshot: fixture.snapshot,
		Selection: fixture.selection, Budget: strategy.Budget{RemainingQuestions: 4}, Initial: true,
	})
	if err != nil {
		t.Fatalf("initial Stage4.3: %v", err)
	}
	initialQuestion, err := questionService.Run(jobContext, questiongeneration.Request{
		Evidence: initialStage43, QuestionIndex: 1,
	})
	if err != nil || initialQuestion.Basis.Publication != nil {
		t.Fatalf("initial Stage4.4: %+v %v", initialQuestion, err)
	}
	planService, err := interviewplan.New(fixture.repo, interviewplan.DefaultServiceConfig())
	if err != nil {
		t.Fatal(err)
	}
	stage4Builder := svc.Stage4QuestionRequestBuilderFunc(func(
		ctx context.Context,
		request strategy.Request,
		decision strategy.Decision,
		_ *fv.VerificationContext,
		_ []int,
	) (questiongeneration.Request, error) {
		currentBasis, err := fixture.repo.GetQuestionBasis(ctx, fixture.session, request.Input.QuestionIndex)
		if err != nil {
			return questiongeneration.Request{}, err
		}
		currentPlan, err := fixture.repo.GetInterviewPlan(ctx, fixture.session)
		if err != nil {
			return questiongeneration.Request{}, err
		}
		selection, err := planService.SelectNext(
			ctx, currentPlan, decision, request.Budget,
			currentBasis.QuestionPlan.EntryID, currentBasis.QuestionPlan.CoverageKey,
		)
		if err != nil {
			return questiongeneration.Request{}, err
		}
		evidence, err := fixture.service.Run(ctx, questionplan.Request{
			Scope: fixture.session, PlanRevision: currentPlan.Revision, Snapshot: fixture.snapshot,
			Selection: selection, Decision: decision, Budget: request.Budget,
			Fact: request.Assessment.Fact.Value, Quality: request.Assessment.Quality.Value,
		})
		if err != nil {
			return questiongeneration.Request{}, err
		}
		history := []questiongeneration.HistoryQuestion{}
		for _, turn := range request.Input.History {
			history = append(history, questiongeneration.HistoryQuestion{
				QuestionIndex: turn.QuestionIndex, QuestionText: turn.Question,
				AnswerText: turn.Answer,
			})
		}
		return questiongeneration.Request{
			Evidence: evidence, QuestionIndex: request.Input.QuestionIndex + 1,
			History: history,
		}, nil
	})
	stage4Generator, err := svc.NewStage4QuestionGenerator(stage4Builder, questionService)
	if err != nil {
		t.Fatal(err)
	}
	if err = fixture.repo.Stage55DeleteSessionForTest(fixture.session); err != nil {
		t.Fatal(err)
	}
	if err = fixture.repo.Stage55EnsureInterviewRecordForTest(fixture.session); err != nil {
		t.Fatal(err)
	}
	fixture.repo.Stage55EnsureInterviewCountersForTest()
	ipRepository, err := iprepo.New(fixture.repo.Stage55DBForTest(), 8*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	publicationBindings := []int32{}
	hybrid, err := svc.NewHybrid(ipRepository, svc.HybridOptions{
		FactV2: adapter, QualityModel: &stage55FixQualityModel{},
		QuestionGeneratorV2: stage4Generator,
		Topic: func(context.Context, iprepo.LoadedSession, ie.AssessmentInput) (fv.TrustedTopicContext, error) {
			return fv.TrustedTopicContext{
				SnapshotID: "stage55-fix-topic/v1", SourceRef: "owned-question",
				Topic:         fv.TrustedText{Status: fv.Confirmed, Text: "Code RAG"},
				Variant:       fv.TrustedText{Status: fv.Unconfirmed},
				Version:       fv.TrustedText{Status: fv.Unconfirmed},
				Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}},
			}, nil
		},
		PublishQuestionBasis: func(ctx context.Context, scope iprepo.OwnerKey, index int32, eventID string) error {
			basis, err := fixture.repo.BindQuestionBasisPublication(ctx, scope, index, eventID)
			if err != nil {
				return err
			}
			occurredAt := time.Now().UTC().Truncate(time.Millisecond)
			if current, readErr := fixture.repo.GetInterviewPlan(ctx, scope); readErr == nil {
				for _, publication := range current.Publications {
					if publication.QuestionID == eventID {
						occurredAt = publication.OccurredAt
						break
					}
				}
			}
			coverage, err := planService.RecordPublication(ctx, scope, interviewplanDomain.PublicationEvent{
				SessionID: scope.SessionID, QuestionID: eventID, QuestionIndex: index,
				EntryID:      basis.QuestionPlan.EntryID,
				CoverageKeys: []string{basis.QuestionPlan.CoverageKey},
				Confirmed:    true, OccurredAt: occurredAt,
			})
			if err == nil && coverage.Changed {
				publicationBindings = append(publicationBindings, index)
			}
			return err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err = hybrid.CreateSession(ctx, fixture.session, iprepo.CreateCommand{
		CommandID: "stage55-fix-create", TotalLimit: 3, FollowUpLimit: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = hybrid.PrepareInitial(ctx, fixture.session,
		iprepo.CommandMeta{ID: "stage55-fix-prepare-q1", ExpectedVersion: 0},
		initialQuestion.Candidate.QuestionText, initialQuestion.Basis.QuestionPlan.TopicID); err != nil {
		t.Fatal(err)
	}
	publish := func(index int32, text, attempt string) {
		t.Helper()
		base, err := ipRepository.LoadOwned(ctx, fixture.session)
		if err != nil {
			t.Fatal(err)
		}
		send, err := hybrid.RecordSending(ctx, fixture.session,
			iprepo.CommandMeta{ID: attempt, ExpectedVersion: base.Snapshot.Version}, index, attempt)
		if err != nil {
			t.Fatal(err)
		}
		written, err := hybrid.RecordDeliveryResult(ctx, fixture.session,
			iprepo.CommandMeta{ID: attempt + "-written", ExpectedVersion: send.Receipt.Version},
			index, attempt, iprepo.Written, nil)
		if err != nil {
			t.Fatal(err)
		}
		confirmationMeta := iprepo.CommandMeta{
			ID: attempt + "-confirm", ExpectedVersion: written.Receipt.Version,
		}
		confirmation := iprepo.ConfirmationCommand{
			QuestionIndex: index, AttemptID: attempt, EventID: attempt + "-published",
			Basis: "server_write_accepted", Reference: "offline-confirmation",
			Reason: "stage55-fix publication",
		}
		firstReceipt, err := hybrid.ConfirmPublication(
			ctx, fixture.session, confirmationMeta, confirmation)
		if err != nil {
			t.Fatal(err)
		}
		replayReceipt, err := hybrid.ConfirmPublication(
			ctx, fixture.session, confirmationMeta, confirmation)
		if err != nil || !reflect.DeepEqual(replayReceipt, firstReceipt) {
			t.Fatalf("publication replay changed receipt: %+v %+v %v",
				firstReceipt, replayReceipt, err)
		}
		_ = text
	}
	publish(1, initialQuestion.Candidate.QuestionText, "stage55-fix-q1")
	if loadedAfterPublish, loadErr := ipRepository.LoadOwned(ctx, fixture.session); loadErr != nil ||
		len(loadedAfterPublish.Publications) != 1 ||
		loadedAfterPublish.Publications[0].DeliveryStatus != string(iprepo.Confirmed) ||
		loadedAfterPublish.Publications[0].QuestionDraft == nil ||
		loadedAfterPublish.Publications[0].DialogueID != nil {
		t.Fatalf("post-publication load: %v publications=%+v",
			loadErr, loadedAfterPublish.Publications)
	}
	q1Basis, err := fixture.repo.GetQuestionBasis(ctx, fixture.session, 1)
	if err != nil || q1Basis.Publication == nil ||
		q1Basis.Publication.EventID != "stage55-fix-q1-published" {
		t.Fatalf("Q1 basis publication: %+v %v", q1Basis, err)
	}
	if err = fixture.repo.Stage55SeedDialogueForTest(fixture.session, 1,
		initialQuestion.Candidate.QuestionText, "项目问题规划没有校验源码快照。"); err != nil {
		t.Fatal(err)
	}
	beforeStart, err := ipRepository.LoadOwned(ctx, fixture.session)
	if err != nil || len(beforeStart.Publications) != 1 ||
		beforeStart.Publications[0].DeliveryStatus != string(iprepo.Confirmed) ||
		len(beforeStart.Sources.Dialogues) != 1 {
		publication, _ := fixture.repo.Stage55PublicationForTest(fixture.session, 1)
		dialogues, _ := fixture.repo.Stage55DialoguesForTest(fixture.session)
		t.Fatalf("pre-start state: %v publications=%+v dialogues=%+v",
			err, publication, dialogues)
	}
	firstOp, err := hybrid.Start(ctx, svc.Request{
		Owner: fixture.session, QuestionIndex: 1,
		Identity: svc.Identity{
			OperationID: "stage55-fix-op1", AttemptID: "stage55-fix-attempt1",
			EvaluationCommandID: "stage55-fix-eval1", PrepareCommandID: "stage55-fix-prepare-q2",
		},
		Domain: "Python", Difficulty: "advanced", NextTopicID: "stage55-fix-next-topic",
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := hybrid.Resume(ctx, fixture.session, firstOp)
	if err != nil || first.Draft == nil ||
		first.Decision == nil || first.Decision.Decision.Strategy != strategy.NewTopic {
		t.Fatalf("first private round: %+v %v", first, err)
	}
	publish(2, first.Draft.QuestionText, "stage55-fix-q2")
	q2Basis, err := fixture.repo.GetQuestionBasis(ctx, fixture.session, 2)
	if err != nil || q2Basis.Publication == nil ||
		q2Basis.Publication.EventID != "stage55-fix-q2-published" ||
		q2Basis.QuestionText != first.Draft.QuestionText ||
		q2Basis.ProjectID != fixture.projectScope.ProjectID ||
		q2Basis.ProjectVersionID != fixture.projectScope.VersionID ||
		q2Basis.SourceIntent != interviewplanDomain.ProjectGrounded ||
		len(q2Basis.EvidenceRefs) == 0 {
		t.Fatalf("Q2 generated/bound basis: %+v %v", q2Basis, err)
	}
	if !reflect.DeepEqual(publicationBindings, []int32{1, 2}) {
		t.Fatalf("publication bindings=%v", publicationBindings)
	}
	reopened, err := iprepo.New(fixture.repo.Stage55DBForTest(), 8*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := reopened.LoadOwned(ctx, fixture.session)
	if err != nil || len(loaded.V2Verifications) != 1 || len(loaded.State.Errors) != 1 {
		t.Fatalf("reopen private lifecycle: %v details=%d errors=%+v", err, len(loaded.V2Verifications), loaded.State.Errors)
	}
	for _, record := range loaded.State.Errors {
		if record.Original.Severity != ie.SeverityE1 ||
			loaded.V2Verifications[0].Payload.Envelope.Request.PrivateProject.Project.ProjectID != fixture.projectScope.ProjectID {
			t.Fatalf("private E1 provenance: %+v", record)
		}
	}
	if err = fixture.repo.Stage55SeedDialogueForTest(fixture.session, 2,
		first.Draft.QuestionText, "项目问题规划没有校验源码快照。"); err != nil {
		t.Fatal(err)
	}
	hybrid, err = svc.NewHybrid(reopened, svc.HybridOptions{
		FactV2: adapter, QualityModel: &stage55FixQualityModel{},
		QuestionGeneratorV2:  stage4Generator,
		PublishQuestionBasis: func(context.Context, iprepo.OwnerKey, int32, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	secondOp, err := hybrid.Start(ctx, svc.Request{
		Owner: fixture.session, QuestionIndex: 2,
		Identity: svc.Identity{
			OperationID: "stage55-fix-op2", AttemptID: "stage55-fix-attempt2",
			EvaluationCommandID: "stage55-fix-eval2", PrepareCommandID: "stage55-fix-prepare-q3",
		},
		Domain: "Python", Difficulty: "advanced", NextTopicID: "stage55-fix-next-topic-2",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = hybrid.Resume(ctx, fixture.session, secondOp); err != nil {
		t.Fatalf("next-round V2 basis read: %v", err)
	}
	reloaded, err := reopened.LoadOwned(ctx, fixture.session)
	if err != nil || len(reloaded.V2Verifications) != 2 {
		t.Fatalf("next-round persistence: %v details=%d", err, len(reloaded.V2Verifications))
	}
	if atomicModel.calls != 2 || semantic.calls != 2 {
		t.Fatalf("actual calls atomic=%d semantic=%d question=%d",
			atomicModel.calls, semantic.calls, questionModel.calls)
	}
	if dir := os.Getenv("STAGE55_EVIDENCE_DIR"); dir != "" {
		if err = os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		evidence := map[string]any{
			"kind":                  "stage55_fix_private_stage4_persistence_closure",
			"atomic_model_output":   atomicModel.raw,
			"semantic_model_output": semantic.raw,
			"initial_stage43":       initialStage43,
			"initial_question":      initialQuestion,
			"q1_basis":              q1Basis,
			"q2_basis":              q2Basis,
			"first_round":           first,
			"first_loaded": map[string]any{
				"state": loaded.State, "events": loaded.Events,
				"verifications": loaded.V2Verifications,
			},
			"second_loaded": map[string]any{
				"state": reloaded.State, "events": reloaded.Events,
				"verifications": reloaded.V2Verifications,
			},
			"publication_bindings": publicationBindings,
			"calls": map[string]int{
				"atomic": atomicModel.calls, "semantic": semantic.calls,
				"question_generation": questionModel.calls,
			},
		}
		data, marshalErr := json.MarshalIndent(evidence, "", "  ")
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		if err = os.WriteFile(filepath.Join(dir, "stage55-fix-private-stage4-closure.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
