package project_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ai-eino-interview-agent/api/handler/interview/mianshi"
	agent "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	fact "ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/reporting"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	rc "ai-eino-interview-agent/chatApp/contract/interviewreport"
	st "ai-eino-interview-agent/chatApp/contract/interviewstate"
	interviewplanDomain "ai-eino-interview-agent/internal/domain/interviewplan"
	dbmodel "ai-eino-interview-agent/internal/model"
	iprepo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	factverification "ai-eino-interview-agent/internal/service/factverification"
	svc "ai-eino-interview-agent/internal/service/interviewpersistence"
	interviewplansvc "ai-eino-interview-agent/internal/service/interviewplan"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type stage63CAtomicModel struct {
	calls              atomic.Int32
	mode               string
	projectInstruction atomic.Bool
	projectFocus       atomic.Bool
}

type stage64ReportModel struct{}

func stage65AContainsJSONString(data []byte, want string) bool {
	var value any
	if json.Unmarshal(data, &value) != nil {
		return false
	}
	var visit func(any) bool
	visit = func(current any) bool {
		switch item := current.(type) {
		case string:
			return item == want
		case []any:
			for _, child := range item {
				if visit(child) {
					return true
				}
			}
		case map[string]any:
			for _, child := range item {
				if visit(child) {
					return true
				}
			}
		}
		return false
	}
	return visit(value)
}

type stage64ReportStore struct {
	read    iprepo.ReportRead
	answers []*dbmodel.AnswerReport
}

func (s *stage64ReportStore) Read(context.Context, uint, uint64) (iprepo.ReportRead, error) {
	return s.read, nil
}

func (*stage64ReportStore) SummaryRows(context.Context, uint, uint64) ([]*dbmodel.InterviewEvaluation, error) {
	return nil, nil
}

func (s *stage64ReportStore) AnswerRows(context.Context, uint, uint64) ([]*dbmodel.AnswerReport, error) {
	return s.answers, nil
}

func (*stage64ReportStore) PublishSummary(
	context.Context, rc.Context, *dbmodel.InterviewEvaluation,
) (*dbmodel.InterviewEvaluation, error) {
	return nil, reporting.ErrStorage
}

func (*stage64ReportStore) PublishAnswers(
	context.Context, rc.Context, *dbmodel.AnswerReport,
) (*dbmodel.AnswerReport, error) {
	return nil, reporting.ErrStorage
}

func (*stage64ReportStore) PublishHybridSummary(
	context.Context, reporting.HybridContext, *dbmodel.InterviewEvaluation,
) (*dbmodel.InterviewEvaluation, error) {
	return nil, reporting.ErrStorage
}

func (s *stage64ReportStore) PublishHybridAnswers(
	_ context.Context, _ reporting.HybridContext, report *dbmodel.AnswerReport,
) (*dbmodel.AnswerReport, error) {
	data, err := json.Marshal(report)
	if err != nil {
		return nil, err
	}
	var stored dbmodel.AnswerReport
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, err
	}
	s.answers = []*dbmodel.AnswerReport{&stored}
	return report, nil
}

func (*stage64ReportModel) Generate(
	ctx context.Context,
	messages []*schema.Message,
	_ ...model.Option,
) (*schema.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(messages) != 2 || messages[0] == nil || !strings.Contains(messages[0].Content, "Optimization01") {
		return nil, errors.New("stage64 report instruction")
	}
	const hashPrefix = "固定context_hash="
	hashAt := strings.Index(messages[1].Content, hashPrefix)
	contextAt := strings.Index(messages[1].Content, "report_context=")
	if hashAt < 0 || contextAt < 0 {
		return nil, errors.New("stage64 report prompt")
	}
	hash := strings.SplitN(messages[1].Content[hashAt+len(hashPrefix):], "\n", 2)[0]
	var reportContext reporting.HybridContext
	if err := json.Unmarshal([]byte(messages[1].Content[contextAt+len("report_context="):]), &reportContext); err != nil {
		return nil, err
	}
	records := []map[string]any{}
	for _, question := range reportContext.Base.Questions {
		if !question.Answered {
			continue
		}
		records = append(records, map[string]any{
			"question_index": question.QuestionIndex,
			"comment": dbmodel.AnswerRecordComment{
				Score: 85, KeyPoints: "固定项目源码依据",
				Difficulty: "medium", Strengths: "能够说明实现与边界",
				Weaknesses: "需要复核引用位置", Suggestion: "对照固定版本证据复盘",
				KnowPoints: "项目实现", Thinking: "只解释固定事实，不重新核验",
				Reference: "参考思路不构成外部引用",
			},
		})
	}
	data, err := json.Marshal(map[string]any{
		"context_hash": hash,
		"records":      records,
	})
	return schema.AssistantMessage(string(data), nil), err
}

func (*stage64ReportModel) Stream(
	context.Context,
	[]*schema.Message,
	...model.Option,
) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("stage64 report stream forbidden")
}

func (m *stage64ReportModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func (m *stage63CAtomicModel) Generate(
	ctx context.Context,
	messages []*schema.Message,
	_ ...model.Option,
) (*schema.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.calls.Add(1)
	if len(messages) > 0 && messages[0] != nil &&
		messages[0].Content == agent.ProjectAtomicClassificationInstruction {
		m.projectInstruction.Store(true)
	}
	var input ie.AssessmentInput
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i] == nil {
			continue
		}
		start := strings.Index(messages[i].Content, "{")
		if start >= 0 && json.Unmarshal([]byte(messages[i].Content[start:]), &input) == nil &&
			input.Answer != "" {
			if strings.Contains(messages[i].Content, `"extraction_focus"`) {
				m.projectFocus.Store(true)
			}
			break
		}
	}
	if input.Answer == "" || input.QuestionIndex < 1 {
		return nil, errors.New("stage63c atomic input")
	}
	privateClaim := "项目快照调用 PrepareFixture 并校验 ManifestHash。"
	if strings.Contains(input.Answer, "没有校验") {
		privateClaim = "项目快照没有校验 ManifestHash。"
	}
	privateQuote := privateClaim
	if m.mode == "private-clarify" && input.QuestionIndex == 1 &&
		strings.Contains(input.Answer, "并发更新条件也未知。") {
		privateQuote = "项目快照没有校验 ManifestHash。"
	}
	publicClaim := "标准Attention的分母为sqrt(d_k)。"
	publicObject := "sqrt(d_k)"
	if strings.Contains(input.Answer, "分母为d_k") {
		publicClaim = "标准Attention的分母为d_k。"
		publicObject = "d_k"
	}
	claims := []fact.DraftClaimV2{}
	if m.mode != "public" {
		importance := "secondary"
		if m.mode == "private-core" {
			importance = "core"
		}
		claims = append(claims, fact.DraftClaimV2{
			Quotes: []fact.DraftQuote{{Quote: privateQuote, Occurrence: "1"}},
			Claim:  privateClaim, ClaimType: "principle",
			Subject: "项目快照", Relation: "校验", Object: "ManifestHash",
			Negation: "affirmed", ConditionStatus: "not_expressed", ConditionTexts: []string{},
			VersionStatus: "not_expressed", SpeechAct: "assertion",
			VerificationScope: "private", EvidenceDomains: []string{"private_project"},
			ImportanceHint: importance, PreliminaryVerdict: "unknown", PreliminarySeverity: "none",
			Reason: "private project snapshot claim",
		})
		if m.mode == "private-clarify" && input.QuestionIndex == 1 &&
			strings.Contains(input.Answer, "并发更新条件也未知。") {
			unknown := "并发更新条件也未知"
			claims = append(claims, fact.DraftClaimV2{
				Quotes: []fact.DraftQuote{{Quote: unknown, Occurrence: "1"}},
				Claim:  unknown, ClaimType: "other",
				Subject: "项目快照", Relation: "并发更新", Object: "一致性条件",
				Negation: "affirmed", ConditionStatus: "not_expressed", ConditionTexts: []string{},
				VersionStatus: "not_expressed", SpeechAct: "assertion",
				VerificationScope: "private", EvidenceDomains: []string{"private_project"},
				ImportanceHint: "secondary", PreliminaryVerdict: "unknown", PreliminarySeverity: "none",
				Reason: "private project condition requires clarification",
			})
		}
	}
	if m.mode != "private" && m.mode != "private-clarify" && m.mode != "private-core" {
		claims = append(claims, fact.DraftClaimV2{
			Quotes: []fact.DraftQuote{{Quote: publicClaim, Occurrence: "1"}},
			Claim:  publicClaim, ClaimType: "formula",
			Subject: "Attention", Relation: "denominator", Object: publicObject,
			Negation: "affirmed", ConditionStatus: "not_expressed", ConditionTexts: []string{},
			VersionStatus: "not_expressed", SpeechAct: "assertion",
			VerificationScope: "public", EvidenceDomains: []string{"public_technical"},
			ImportanceHint: "core", PreliminaryVerdict: "unknown", PreliminarySeverity: "none",
			Reason: "public rule and evidence claim",
		})
	}
	draft := fact.DraftAssessmentV2{
		CoverageStatus: "declared_complete", CoverageReason: "stage63c private source fixture",
		Claims: claims,
	}
	data, err := json.Marshal(draft)
	return schema.AssistantMessage(string(data), nil), err
}

func (*stage63CAtomicModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("stage63c atomic stream forbidden")
}

func (m *stage63CAtomicModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

type stage63CSemanticModel struct{ calls atomic.Int32 }

func (m *stage63CSemanticModel) Generate(
	ctx context.Context,
	messages []*schema.Message,
	_ ...model.Option,
) (*schema.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.calls.Add(1)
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
		return nil, errors.New("stage63c semantic input")
	}
	draft := fv.JointSemanticDraftV2{Results: []fv.JointClaimResultDraftV2{}}
	for _, claim := range input.Claims {
		row := fv.JointClaimResultDraftV2{
			ClaimID: claim.ClaimID, OverallRelation: "insufficient",
			OverallReason:    "no matching fixed-version source evidence",
			NecessaryPremise: "none",
			CorrectionText:   "", CorrectionRefs: []string{},
			CorrectionStatus: fv.CorrectionSupportNotNeeded,
			Unresolved:       []string{"fixed-version source evidence unavailable"},
			DomainResults:    []fv.JointDomainResultDraftV2{},
		}
		decisive := true
		for _, domain := range claim.RequiredDomains {
			domainResult := fv.JointDomainResultDraftV2{
				Domain: domain, Relation: "insufficient", Coverage: fv.SemanticCoverageNone,
				Citations: []fv.JointCitationDraftV2{}, Reason: "no matching evidence",
			}
			for _, evidence := range claim.Evidence {
				if evidence.Domain != domain {
					continue
				}
				if domain == fv.EvidenceDomainPrivate && !strings.Contains(evidence.Content, "ManifestHash") {
					continue
				}
				if domain == fv.EvidenceDomainPublic && !strings.Contains(evidence.Content, "sqrt(d_k)") {
					continue
				}
				quote := evidence.Content
				if len(quote) > 2048 {
					quote = quote[:2048]
				}
				relation := "supports"
				if strings.Contains(claim.ClaimText, "没有校验") ||
					strings.Contains(claim.ClaimText, "分母为d_k") {
					relation = "refutes"
				}
				domainResult = fv.JointDomainResultDraftV2{
					Domain: domain, Relation: relation, Coverage: fv.SemanticCoverageFull,
					Citations: []fv.JointCitationDraftV2{{
						CitationID: evidence.CitationID, Quote: quote,
					}},
					Reason: "trusted evidence directly addresses the claim",
				}
				break
			}
			if strings.Contains(claim.ClaimText, "未知") {
				domainResult = fv.JointDomainResultDraftV2{
					Domain: domain, Relation: "insufficient", Coverage: fv.SemanticCoverageNone,
					Citations: []fv.JointCitationDraftV2{},
					Reason:    "condition remains unconfirmed until clarification",
				}
			}
			if domainResult.Relation == "insufficient" {
				decisive = false
			}
			row.DomainResults = append(row.DomainResults, domainResult)
		}
		if decisive {
			row.OverallRelation = "supports"
			row.OverallReason = "all required domains support the claim"
			row.Unresolved = []string{}
			row.CorrectionStatus = fv.CorrectionSupportNotNeeded
			if strings.Contains(claim.ClaimText, "没有校验") ||
				strings.Contains(claim.ClaimText, "分母为d_k") {
				row.OverallRelation = "refutes"
				row.OverallReason = "trusted evidence contradicts the claim"
				row.CorrectionText = "ManifestHash"
				row.CorrectionRefs = []string{}
				for _, domain := range row.DomainResults {
					for _, citation := range domain.Citations {
						row.CorrectionRefs = append(row.CorrectionRefs, citation.CitationID)
					}
				}
				row.CorrectionStatus = fv.CorrectionSupportSupported
			}
		}
		draft.Results = append(draft.Results, row)
	}
	data, err := json.Marshal(draft)
	return schema.AssistantMessage(string(data), nil), err
}

func (*stage63CSemanticModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("stage63c semantic stream forbidden")
}

func (m *stage63CSemanticModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

type stage63CTopicModel struct{}

func (*stage63CTopicModel) Generate(
	_ context.Context,
	messages []*schema.Message,
	_ ...model.Option,
) (*schema.Message, error) {
	if len(messages) < 2 {
		return nil, errors.New("stage63c topic prompt")
	}
	var input struct {
		Evidence []struct {
			RefID string `json:"ref_id"`
		} `json:"evidence"`
	}
	if err := json.Unmarshal([]byte(messages[1].Content), &input); err != nil || len(input.Evidence) == 0 {
		return nil, errors.New("stage63c topic evidence")
	}
	topics := []map[string]any{{
		"name": "标准Attention", "aliases": []string{"Attention"},
		"business_scenario": "固定项目版本的证据与标准数学规则联合核验",
		"mechanisms": []map[string]any{{
			"name": "ManifestHash 校验", "source_refs": []string{input.Evidence[0].RefID},
		}},
		"technical_tags":   []string{"Attention", "ManifestHash"},
		"competencies":     []string{"mechanism_application", "systems_engineering"},
		"question_intents": []string{"mechanism", "reliability_boundary"},
		"cognitive_depths": []string{"analyze", "evaluate"},
		"importance":       "high",
	}}
	output, err := json.Marshal(map[string]any{"topics": topics})
	if err != nil {
		return nil, err
	}
	return schema.AssistantMessage(string(output), nil), nil
}

func (*stage63CTopicModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("stage63c topic stream forbidden")
}

func (*stage63CTopicModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return &stage63CTopicModel{}, nil
}

type stage63CTransport struct {
	questions chan map[string]interface{}
}

type stage63CObservingFactV2 struct {
	inner svc.FactV2Verifier
	err   atomic.Value
}

func (v *stage63CObservingFactV2) VerifyV2(
	ctx context.Context,
	in ie.AssessmentInput,
	ref fv.InputRef,
	topic fv.TrustedTopicContext,
) (svc.FactV2Outcome, error) {
	out, err := v.inner.VerifyV2(ctx, in, ref, topic)
	if err != nil {
		v.err.Store(err.Error())
	}
	return out, err
}

func (t *stage63CTransport) SendQuestion(
	ctx context.Context,
	payload map[string]interface{},
) (mianshi.DeliveryEvidence, error) {
	select {
	case <-ctx.Done():
		return mianshi.DeliveryEvidence{Status: iprepo.SendFailed}, ctx.Err()
	case t.questions <- payload:
	}
	return mianshi.DeliveryEvidence{
		Status: iprepo.Written, Reference: "stage63c-fixture-server-write",
	}, nil
}

func stage63CWaitQuestion(
	t *testing.T,
	questions <-chan map[string]interface{},
	wantIndex int,
	session *mianshi.InterviewSession,
	output *bytes.Buffer,
) map[string]interface{} {
	t.Helper()
	select {
	case payload := <-questions:
		if payload["type"] != "question" || int(payload["index"].(int)) != wantIndex {
			t.Fatalf("question payload=%+v want index=%d", payload, wantIndex)
		}
		return payload
	case <-session.LoopDone:
		return nil
	case <-time.After(20 * time.Second):
		_, _, _, loopErr := session.Snapshot()
		t.Fatalf("timed out waiting for question %d: %v\n%s", wantIndex, loopErr, output.String())
	}
	return nil
}

func stage63CWriteEvidence(t *testing.T, name string, value any) {
	t.Helper()
	dir := os.Getenv("STAGE63C_EVIDENCE_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStage63CAnswerDrivenProjectCorrectionAndAssociation(t *testing.T) {
	fixture := stage43Ready(t)
	v2 := stage63BCreateV2AndActivate(t, fixture)
	if v2.VersionID == fixture.projectScope.VersionID {
		t.Fatal("V2 did not become active")
	}

	bindingBuild := fixture.snapshot.Build()
	binding := &fv.TrustedProjectBinding{
		OwnerID:   bindingBuild.Scope.OwnerID,
		ProjectID: bindingBuild.Scope.ProjectID, VersionID: bindingBuild.Scope.VersionID,
		SnapshotBuildID:      string(bindingBuild.BuildID),
		SnapshotManifestHash: string(bindingBuild.ManifestHash), Fixture: true,
	}
	sm := mianshi.NewSessionManager()
	session := sm.CreateSession(
		uint(fixture.session.UserID), fixture.session.ReportID+40000,
		0, false, "", "专项面试", "Python", "advanced",
	)
	scope := iprepo.OwnerKey{
		UserID: uint64(session.UserID), ReportID: session.RecordID, SessionID: session.SessionID,
	}
	if err := fixture.repo.Stage55EnsureInterviewRecordForTest(scope); err != nil {
		t.Fatal(err)
	}
	fixture.repo.Stage55EnsureInterviewCountersForTest()
	sessionRepository, err := iprepo.New(fixture.repo.Stage55DBForTest(), 8*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sessionRepository.CreateOwnedForReport(
		context.Background(), scope,
		iprepo.CreateCommand{
			CommandID: "engine:create", TotalLimit: 2, FollowUpLimit: 2, Project: binding,
		},
	); err != nil {
		t.Fatal(err)
	}

	atomicModel := &stage63CAtomicModel{mode: "public"}
	semanticModel := &stage63CSemanticModel{}
	associationModel := &stage55PrivateAssociationModel{relation: "corrected"}
	questionModel := &stage45QuestionModel{}
	publicHarness := newStage53PublicHarnessWithText(t,
		"标准Attention的分母为sqrt(d_k)。",
		"stage63c-public-attention",
		"Stage6.3C attention fixture",
		"urn:stage63c:public:attention",
	)
	questions := make(chan map[string]interface{}, 8)
	transport := &stage63CTransport{questions: questions}
	factory, err := mianshi.NewProjectOptimizationFactory(mianshi.ProjectOptimizationDependencies{
		ProjectRepository: fixture.repo,
		SessionRepository: sessionRepository,
		Snapshot:          fixture.snapshot,
		Hybrid:            fixture.hybrid,
		TopicModel:        &stage63CTopicModel{},
		QuestionModel:     questionModel,
		AtomicModel:       atomicModel,
		SemanticModel:     semanticModel,
		AssociationModel:  associationModel,
		QualityModel:      &stage45QualityModel{},
		PublicSnapshotID:  "stage63c-public-attention/v1",
		PublicKnowledge: func(ctx context.Context, ledger *fact.VerificationBudgetLedger) (factverification.Stage53PublicExecutor, error) {
			return fact.NewRAGExecutor(ctx, ledger, publicHarness.config(scope.UserID))
		},
		TotalQuestions: 2,
		Transport:      transport,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	options, err := factory.BuildProjectInterview(ctx, mianshi.ProjectOptimizationRequest{
		UserID: session.UserID, ReportID: session.RecordID, SessionID: session.SessionID,
		Type: "专项面试", Domain: "Python", Difficulty: "advanced", Binding: binding,
	})
	if err != nil {
		t.Fatal(err)
	}
	observedFact := &stage63CObservingFactV2{inner: options.Hybrid.FactV2}
	options.Hybrid.FactV2 = observedFact
	options.DispatchReports = func(context.Context, uint, uint64) error { return nil }
	options.SaveDialogue = func(_ context.Context, dialogue *dbmodel.InterviewDialogue) error {
		if dialogue == nil || dialogue.QuestionIndex == nil {
			return errors.New("stage63c dialogue identity missing")
		}
		return fixture.repo.Stage55SeedDialogueForTest(
			scope, *dialogue.QuestionIndex, dialogue.Question, dialogue.Answer,
		)
	}
	session.SetCancel(cancel)
	if !session.BindProject(binding) {
		t.Fatal("project binding rejected")
	}
	var output bytes.Buffer
	engine := mianshi.NewInterviewEngineWithOptimization(sm, &stage63BRecords{}, &output, options)
	go engine.RunInterviewLoop(ctx, session)

	if stage63CWaitQuestion(t, questions, 1, session, &output) == nil {
		_, _, _, loopErr := session.Snapshot()
		t.Fatalf("engine ended before Q1: %v\n%s", loopErr, output.String())
	}
	if err := sm.SubmitAnswer(
		session.SessionID, 1,
		"标准Attention的分母为d_k。",
	); err != nil {
		t.Fatalf("submit wrong answer: %v", err)
	}
	if stage63CWaitQuestion(t, questions, 2, session, &output) == nil {
		_, _, _, loopErr := session.Snapshot()
		loaded, loadErr := sessionRepository.LoadOwned(context.Background(), scope)
		t.Fatalf("engine ended before Q2: %v fact=%v load=%v errors=%+v atomic=%d semantic=%d\n%s",
			loopErr, observedFact.err.Load(), loadErr, loaded.State.Errors,
			atomicModel.calls.Load(), semanticModel.calls.Load(), output.String())
	}
	if err := sm.SubmitAnswer(
		session.SessionID, 2,
		"标准Attention的分母为sqrt(d_k)。",
	); err != nil {
		t.Fatalf("submit corrected answer: %v", err)
	}

	select {
	case <-questions:
		cancel()
	case <-session.LoopDone:
	case <-time.After(20 * time.Second):
		cancel()
		t.Fatal("engine did not reach a post-correction terminal boundary")
	}
	select {
	case <-session.LoopDone:
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("engine did not terminate after observation")
	}

	loaded, err := sessionRepository.LoadOwned(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	for i, verification := range loaded.V2Verifications {
		claims := verification.Payload.Envelope.Claims
		t.Logf("verification %d claims=%d rule_checks=%+v", i+1, len(claims),
			verification.Payload.Envelope.Request.Context.Rules.Checks)
		for j := range claims {
			t.Logf("  claim %d text=%q verdict=%s severity=%s basis=%s",
				j, claims[j].AtomicClaim.ClaimText, claims[j].FinalVerdict,
				claims[j].Severity, claims[j].DecisionBasis)
			t.Logf("    methods=%+v", claims[j].MethodResults)
		}
	}
	if len(loaded.V2Verifications) != 2 {
		t.Fatalf("public verifications=%d", len(loaded.V2Verifications))
	}
	firstClaims := loaded.V2Verifications[0].Payload.Envelope.Claims
	secondClaims := loaded.V2Verifications[1].Payload.Envelope.Claims
	if len(firstClaims) != 1 || len(secondClaims) != 1 ||
		firstClaims[0].FinalVerdict != ie.VerdictIncorrect ||
		firstClaims[0].Severity != ie.SeverityE2 ||
		secondClaims[0].FinalVerdict != ie.VerdictCorrect {
		t.Fatalf("public rule outcomes first=%+v second=%+v", firstClaims, secondClaims)
	}
	firstHasRule := false
	for _, method := range firstClaims[0].MethodResults {
		firstHasRule = firstHasRule || method.Method == fv.MethodRule
	}
	if !firstHasRule {
		t.Fatalf("public refutation methods=%+v", firstClaims[0].MethodResults)
	}
	for index := int32(1); index <= 2; index++ {
		basis, basisErr := fixture.repo.GetQuestionBasis(context.Background(), scope, index)
		if basisErr == nil {
			t.Logf("Q%d target=%q topic=%q", index, basis.QuestionPlan.TargetName, basis.QuestionPlan.TopicID)
		}
	}
	if len(loaded.State.Errors) != 1 {
		t.Fatalf("history errors=%+v", loaded.State.Errors)
	}
	for _, record := range loaded.State.Errors {
		if record.Status != st.Resolved {
			t.Fatalf("history error remained %s: record=%+v verifications=%+v events=%+v association=%d",
				record.Status, record, loaded.V2Verifications, loaded.Events, associationModel.calls)
		}
	}
	if len(loaded.V2Verifications) != 2 || len(loaded.Publications) < 2 {
		t.Fatalf("V2=%d publications=%d", len(loaded.V2Verifications), len(loaded.Publications))
	}
	for index := int32(1); index <= 2; index++ {
		basis, err := fixture.repo.GetQuestionBasis(context.Background(), scope, index)
		if err == nil {
			t.Logf("Q%d target=%q topic=%q", index, basis.QuestionPlan.TargetName, basis.QuestionPlan.TopicID)
		}
		if err != nil || basis.Publication == nil ||
			basis.ProjectVersionID != fixture.projectScope.VersionID ||
			string(basis.SnapshotBuildID) != binding.SnapshotBuildID ||
			basis.SourceIntent != "project_grounded" {
			t.Fatalf("Q%d basis=%+v err=%v", index, basis, err)
		}
	}
	plan, err := fixture.repo.GetInterviewPlan(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	q2Basis, err := fixture.repo.GetQuestionBasis(context.Background(), scope, 2)
	if err != nil || q2Basis.Publication == nil {
		t.Fatalf("Q2 basis for coverage=%+v err=%v", q2Basis, err)
	}
	if len(plan.Evaluations) != 1 ||
		plan.Evaluations[0].QuestionID != q2Basis.Publication.EventID ||
		plan.Evaluations[0].Correctness != interviewplanDomain.CorrectnessCorrect ||
		len(plan.Evaluations[0].Observations) != 1 ||
		plan.Evaluations[0].Observations[0].Status != interviewplanDomain.CoveragePartial ||
		plan.Revision != 1+uint64(len(plan.Publications))+uint64(len(plan.Evaluations)) {
		t.Fatalf("optimized coverage evaluation=%+v revision=%d publications=%d", plan.Evaluations, plan.Revision, len(plan.Publications))
	}
	coverageFound := false
	for _, record := range plan.Coverage {
		if record.Key == q2Basis.QuestionPlan.CoverageKey {
			coverageFound = record.Status == interviewplanDomain.CoveragePartial &&
				record.SuccessfulEvaluations == 1 &&
				record.LastEvaluationID == plan.Evaluations[0].EvaluationID
		}
	}
	if !coverageFound {
		t.Fatalf("optimized coverage record not updated: %+v", plan.Coverage)
	}
	planService, err := interviewplansvc.New(fixture.repo, interviewplansvc.DefaultServiceConfig())
	if err != nil {
		t.Fatal(err)
	}
	existingEvaluation := plan.Evaluations[0]
	replayed, err := planService.RecordEvaluation(context.Background(), scope, interviewplanDomain.EvaluationEvent{
		EvaluationID: existingEvaluation.EvaluationID,
		QuestionID:   existingEvaluation.QuestionID,
		Observations: append([]interviewplanDomain.CoverageObservation(nil), existingEvaluation.Observations...),
		Correctness:  existingEvaluation.Correctness,
		OccurredAt:   existingEvaluation.OccurredAt,
	})
	if err != nil || replayed.Changed || replayed.Plan.Revision != plan.Revision ||
		len(replayed.Plan.Evaluations) != 1 {
		t.Fatalf("duplicate coverage evaluation was not idempotent: changed=%v revision=%d err=%v",
			replayed.Changed, replayed.Plan.Revision, err)
	}
	if atomicModel.calls.Load() != 2 || questionModel.calls < 2 {
		t.Fatalf("calls atomic=%d semantic=%d association=%d question=%d",
			atomicModel.calls.Load(), semanticModel.calls.Load(),
			associationModel.calls, questionModel.calls)
	}
	if loaded.State.TotalLimit != 2 || loaded.State.Published != 2 ||
		questionModel.calls != 2 {
		t.Fatalf("STOP budget state total=%d published=%d question_calls=%d",
			loaded.State.TotalLimit, loaded.State.Published, questionModel.calls)
	}
	if output.Len() == 0 {
		t.Fatal("engine emitted no SSE evidence")
	}
	readyBundle, err := sessionRepository.LoadReadyBundle(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	reportContext, err := reporting.BuildHybridContext(iprepo.ReportRead{Bundle: readyBundle})
	if err != nil {
		t.Fatal(err)
	}
	if len(reportContext.Verification) != 2 ||
		len(reportContext.Base.Errors) != 1 ||
		reportContext.Base.Errors[0].Record.Status != st.Resolved {
		t.Fatalf("report context verification=%d errors=%+v",
			len(reportContext.Verification), reportContext.Base.Errors)
	}
	for _, run := range reportContext.Verification {
		if run.Project == nil || run.Project.ProjectID != binding.ProjectID ||
			run.Project.VersionID != binding.VersionID ||
			run.Project.SnapshotBuildID != binding.SnapshotBuildID {
			t.Fatalf("report project binding=%+v", run.Project)
		}
	}
	reportStore := &stage64ReportStore{
		read: iprepo.ReportRead{Bundle: readyBundle},
	}
	reportService, err := reporting.New(reportStore, func(
		context.Context, uint, reporting.Kind,
	) (model.ToolCallingChatModel, error) {
		return &stage64ReportModel{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	projectAccess := true
	reportService.SetProjectAccess(func(
		_ context.Context, ownerID uint, expected fv.TrustedProjectBinding,
	) bool {
		return projectAccess && uint64(ownerID) == binding.OwnerID &&
			expected.ProjectID == binding.ProjectID &&
			expected.VersionID == binding.VersionID &&
			expected.SnapshotBuildID == binding.SnapshotBuildID &&
			expected.SnapshotManifestHash == binding.SnapshotManifestHash &&
			expected.Fixture == binding.Fixture
	})
	answerReport, answerOutcome, err := reportService.Answers(
		context.Background(), uint(scope.UserID), scope.ReportID,
	)
	if err != nil || answerOutcome.State != "completed" || answerReport == nil ||
		len(answerReport.Records) != 2 || len(answerReport.Records[0].Optimization01) == 0 {
		t.Fatalf("stage64 actual report service outcome=%+v err=%v report=%+v",
			answerOutcome, err, answerReport)
	}
	var persistedReport struct {
		SchemaVersion uint16
		Kind          string
		Context       reporting.HybridContext
	}
	if err := json.Unmarshal(answerReport.Records[0].Optimization01, &persistedReport); err != nil {
		t.Fatal(err)
	}
	if persistedReport.SchemaVersion != reporting.HybridReportV2 ||
		persistedReport.Kind != string(reporting.Answers) ||
		len(persistedReport.Context.Verification) != 2 ||
		len(persistedReport.Context.Base.Errors) != 1 ||
		persistedReport.Context.Base.Errors[0].Record.Status != st.Resolved {
		t.Fatalf("stage64 persisted report context=%+v", persistedReport)
	}
	for _, run := range persistedReport.Context.Verification {
		if run.Project == nil || run.Project.VersionID != binding.VersionID ||
			run.ProjectSourceStatus != reporting.ProjectSourceAvailable {
			t.Fatalf("stage64 persisted project run=%+v", run)
		}
	}
	projectAccess = false
	revokedReport, revokedOutcome, err := reportService.Answers(
		context.Background(), uint(scope.UserID), scope.ReportID,
	)
	if err != nil || revokedOutcome.State != "completed" || !revokedOutcome.Cached ||
		revokedReport == nil || len(revokedReport.Records[0].Optimization01) == 0 {
		t.Fatalf("stage64 revoked report outcome=%+v err=%v report=%+v",
			revokedOutcome, err, revokedReport)
	}
	var revokedContext struct {
		Context reporting.HybridContext
	}
	if err := json.Unmarshal(revokedReport.Records[0].Optimization01, &revokedContext); err != nil {
		t.Fatal(err)
	}
	for _, run := range revokedContext.Context.Verification {
		if run.ProjectSourceStatus != reporting.ProjectSourceUnavailable {
			t.Fatalf("stage64 revoked project status=%q", run.ProjectSourceStatus)
		}
	}
	stage63CWriteEvidence(t, "stage63c-public-rule-correction.json", map[string]any{
		"kind": "answer_driven_public_rule_correction",
		"binding": map[string]any{
			"project_id": binding.ProjectID, "version_id": binding.VersionID,
			"build_id": binding.SnapshotBuildID, "manifest_hash": binding.SnapshotManifestHash,
		},
		"active_version_id": v2.VersionID,
		"errors":            loaded.State.Errors,
		"verifications":     loaded.V2Verifications,
		"calls": map[string]int{
			"atomic": int(atomicModel.calls.Load()), "semantic": int(semanticModel.calls.Load()),
			"association": associationModel.calls, "question": questionModel.calls,
		},
		"published": loaded.State.Published, "total_limit": loaded.State.TotalLimit,
		"report_context": map[string]any{
			"ready_version": reportContext.Base.ReadyVersion,
			"verification":  reportContext.Verification,
			"errors":        reportContext.Base.Errors,
		},
		"report_service": map[string]any{
			"outcome":           answerOutcome,
			"revoked_outcome":   revokedOutcome,
			"persisted_context": persistedReport.Context,
			"revoked_context":   revokedContext.Context,
		},
	})
}

func TestStage63CProjectPrivateFactV2UsesFixedVersionCodeRAG(t *testing.T) {
	fixture := stage43Ready(t)
	v2 := stage63BCreateV2AndActivate(t, fixture)
	bindingBuild := fixture.snapshot.Build()
	binding := &fv.TrustedProjectBinding{
		OwnerID:   bindingBuild.Scope.OwnerID,
		ProjectID: bindingBuild.Scope.ProjectID, VersionID: bindingBuild.Scope.VersionID,
		SnapshotBuildID:      string(bindingBuild.BuildID),
		SnapshotManifestHash: string(bindingBuild.ManifestHash), Fixture: true,
	}
	sm := mianshi.NewSessionManager()
	session := sm.CreateSession(
		uint(fixture.session.UserID), fixture.session.ReportID+41000,
		0, false, "", "专项面试", "Python", "advanced",
	)
	scope := iprepo.OwnerKey{
		UserID: uint64(session.UserID), ReportID: session.RecordID, SessionID: session.SessionID,
	}
	if err := fixture.repo.Stage55EnsureInterviewRecordForTest(scope); err != nil {
		t.Fatal(err)
	}
	fixture.repo.Stage55EnsureInterviewCountersForTest()
	sessionRepository, err := iprepo.New(fixture.repo.Stage55DBForTest(), 8*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sessionRepository.CreateOwnedForReport(
		context.Background(), scope,
		iprepo.CreateCommand{
			CommandID: "engine:create", TotalLimit: 2, FollowUpLimit: 2, Project: binding,
		},
	); err != nil {
		t.Fatal(err)
	}

	atomicModel := &stage63CAtomicModel{mode: "private-clarify"}
	semanticModel := &stage63CSemanticModel{}
	associationModel := &stage55PrivateAssociationModel{relation: "corrected"}
	questions := make(chan map[string]interface{}, 4)
	factory, err := mianshi.NewProjectOptimizationFactory(mianshi.ProjectOptimizationDependencies{
		ProjectRepository: fixture.repo,
		SessionRepository: sessionRepository,
		Snapshot:          fixture.snapshot,
		Hybrid:            fixture.hybrid,
		TopicModel:        &stage63CTopicModel{},
		QuestionModel:     &stage45QuestionModel{},
		AtomicModel:       atomicModel,
		SemanticModel:     semanticModel,
		AssociationModel:  associationModel,
		QualityModel:      &stage45QualityModel{},
		TotalQuestions:    2,
		Transport:         &stage63CTransport{questions: questions},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	options, err := factory.BuildProjectInterview(ctx, mianshi.ProjectOptimizationRequest{
		UserID: session.UserID, ReportID: session.RecordID, SessionID: session.SessionID,
		Type: "专项面试", Domain: "Python", Difficulty: "advanced", Binding: binding,
	})
	if err != nil {
		t.Fatal(err)
	}
	options.DispatchReports = func(context.Context, uint, uint64) error { return nil }
	options.SaveDialogue = func(_ context.Context, dialogue *dbmodel.InterviewDialogue) error {
		if dialogue == nil || dialogue.QuestionIndex == nil {
			return errors.New("stage63c private dialogue identity missing")
		}
		return fixture.repo.Stage55SeedDialogueForTest(
			scope, *dialogue.QuestionIndex, dialogue.Question, dialogue.Answer,
		)
	}
	session.SetCancel(cancel)
	if !session.BindProject(binding) {
		t.Fatal("private project binding rejected")
	}
	var output bytes.Buffer
	engine := mianshi.NewInterviewEngineWithOptimization(sm, &stage63BRecords{}, &output, options)
	go engine.RunInterviewLoop(ctx, session)

	if stage63CWaitQuestion(t, questions, 1, session, &output) == nil {
		_, _, _, loopErr := session.Snapshot()
		t.Fatalf("private engine ended before Q1: %v\n%s", loopErr, output.String())
	}
	if err := sm.SubmitAnswer(
		session.SessionID, 1,
		"项目快照没有校验 ManifestHash。并发更新条件也未知。",
	); err != nil {
		t.Fatalf("submit private wrong answer: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		loaded, loadErr := sessionRepository.LoadOwned(context.Background(), scope)
		if loadErr == nil && len(loaded.V2Verifications) == 1 {
			break
		}
		if time.Now().After(deadline) {
			_, _, _, loopErr := session.Snapshot()
			t.Fatalf("private V2 verification did not persist: %v\n%s", loopErr, output.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if stage63CWaitQuestion(t, questions, 2, session, &output) == nil {
		_, _, _, loopErr := session.Snapshot()
		loaded, loadErr := sessionRepository.LoadOwned(context.Background(), scope)
		t.Fatalf("private engine ended before Q2: %v load=%v errors=%+v runs=%+v quality_err=%+v v2=%+v association=%d\n%s",
			loopErr, loadErr, loaded.State.Errors, loaded.Sources.Runs,
			loaded.Sources.Runs[0].Quality.Error, loaded.V2Verifications,
			associationModel.calls, output.String())
	}
	beforeCorrection, err := sessionRepository.LoadOwned(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("private Q2 target=%v errors=%+v association=%d",
		beforeCorrection.State.CurrentTopic, beforeCorrection.State.Errors, associationModel.calls)
	if err := sm.SubmitAnswer(
		session.SessionID, 2,
		"项目快照调用 PrepareFixture 并校验 ManifestHash。",
	); err != nil {
		t.Fatalf("submit private corrected answer: %v", err)
	}
	select {
	case <-session.LoopDone:
	case <-time.After(20 * time.Second):
		t.Fatal("private engine did not terminate")
	}

	loaded, err := sessionRepository.LoadOwned(context.Background(), scope)
	if err != nil || len(loaded.V2Verifications) != 2 {
		t.Fatalf("private loaded=%d err=%v", len(loaded.V2Verifications), err)
	}
	claims := loaded.V2Verifications[0].Payload.Envelope.Claims
	if len(claims) != 2 {
		t.Fatalf("private claims=%+v", claims)
	}
	claim := claims[0]
	unconfirmed := claims[1]
	hasCodeRAG := false
	for _, method := range claim.MethodResults {
		hasCodeRAG = hasCodeRAG || method.Method == fv.MethodCodeRAG
	}
	if claim.FinalVerdict != ie.VerdictIncorrect ||
		claim.Severity != ie.SeverityE1 ||
		claim.AtomicClaim.PublicCheckability != fv.PrivateProject ||
		!hasCodeRAG || len(claim.CitationIDs) == 0 ||
		loaded.V2Verifications[0].Payload.Envelope.Request.PrivateProject.Project.VersionID != fixture.projectScope.VersionID ||
		string(loaded.V2Verifications[0].Payload.Envelope.Request.PrivateProject.Project.SnapshotBuildID) != binding.SnapshotBuildID ||
		atomicModel.calls.Load() != 2 || semanticModel.calls.Load() != 2 ||
		!atomicModel.projectInstruction.Load() || !atomicModel.projectFocus.Load() {
		t.Fatalf("private Fact V2 claim=%+v atomic=%d semantic=%d",
			claim, atomicModel.calls.Load(), semanticModel.calls.Load())
	}
	if unconfirmed.FinalVerdict != ie.VerdictUnknown ||
		unconfirmed.Severity != ie.SeverityNone || unconfirmed.DecisionBasis != "unverified" {
		t.Fatalf("private clarification claim=%+v", unconfirmed)
	}
	if len(loaded.V2Verifications[1].Payload.Envelope.Claims) != 1 ||
		loaded.V2Verifications[1].Payload.Envelope.Claims[0].FinalVerdict != ie.VerdictCorrect {
		t.Fatalf("private Q2 verification=%+v payload=%+v state=%+v",
			loaded.V2Verifications[1].Payload.Envelope.Claims,
			loaded.V2Verifications[1].Payload, loaded.State)
	}
	if len(beforeCorrection.State.Errors) != 1 {
		t.Fatalf("private pre-correction errors=%+v", beforeCorrection.State.Errors)
	}
	var originalErrorID string
	for id, record := range beforeCorrection.State.Errors {
		originalErrorID = id
		if record.Status == st.Resolved {
			t.Fatalf("private E1 incorrectly resolved before Q2: %+v", record)
		}
	}
	originalError, ok := loaded.State.Errors[originalErrorID]
	if !ok || originalError.Status == st.Resolved || associationModel.calls != 1 {
		t.Fatalf("private E1 lifecycle status=%+v association=%d",
			originalError, associationModel.calls)
	}
	if !loaded.State.Ended || loaded.State.Published != 2 ||
		loaded.State.TotalLimit != 2 {
		t.Fatalf("private terminal state ended=%v published=%d total=%d",
			loaded.State.Ended, loaded.State.Published, loaded.State.TotalLimit)
	}
	basis, err := fixture.repo.GetQuestionBasis(context.Background(), scope, 1)
	if err != nil || basis.Publication == nil ||
		basis.ProjectVersionID != fixture.projectScope.VersionID ||
		basis.SnapshotBuildID != bindingBuild.BuildID {
		t.Fatalf("private Q1 basis=%+v err=%v", basis, err)
	}
	basis2, err := fixture.repo.GetQuestionBasis(context.Background(), scope, 2)
	if err != nil || basis2.Publication == nil ||
		basis2.ProjectVersionID != fixture.projectScope.VersionID ||
		basis2.SnapshotBuildID != bindingBuild.BuildID {
		t.Fatalf("private Q2 basis=%+v err=%v", basis2, err)
	}
	readyBundle, err := sessionRepository.LoadReadyBundle(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	reportContext, err := reporting.BuildHybridContext(iprepo.ReportRead{Bundle: readyBundle})
	if err != nil {
		t.Fatal(err)
	}
	var privatePath, privateQuote string
	for _, run := range reportContext.Verification {
		for _, claim := range run.Claims {
			for _, evidence := range claim.Evidence {
				if evidence.Domain == fv.EvidenceDomainPrivate && privatePath == "" {
					privatePath, privateQuote = evidence.Path, evidence.Quote
				}
			}
		}
	}
	if privatePath == "" || privateQuote == "" {
		t.Fatal("private report context contains no source citation")
	}
	reportStore := &stage64ReportStore{read: iprepo.ReportRead{Bundle: readyBundle}}
	reportService, err := reporting.New(reportStore, func(
		context.Context, uint, reporting.Kind,
	) (model.ToolCallingChatModel, error) {
		return &stage64ReportModel{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	projectAccess := true
	reportService.SetProjectAccess(func(
		_ context.Context, ownerID uint, expected fv.TrustedProjectBinding,
	) bool {
		return projectAccess && uint64(ownerID) == binding.OwnerID &&
			expected.ProjectID == binding.ProjectID &&
			expected.VersionID == binding.VersionID &&
			expected.SnapshotBuildID == binding.SnapshotBuildID &&
			expected.SnapshotManifestHash == binding.SnapshotManifestHash &&
			expected.Fixture == binding.Fixture
	})
	privateReport, privateOutcome, err := reportService.Answers(
		context.Background(), uint(scope.UserID), scope.ReportID,
	)
	if err != nil || privateOutcome.State != "completed" || privateReport == nil {
		t.Fatalf("private report outcome=%+v err=%v report=%+v",
			privateOutcome, err, privateReport)
	}
	authorizedReport, err := json.Marshal(privateReport)
	if err != nil {
		t.Fatal(err)
	}
	if !stage65AContainsJSONString(authorizedReport, privatePath) ||
		!stage65AContainsJSONString(authorizedReport, privateQuote) {
		t.Fatal("authorized private report lost its fixed source citation")
	}
	projectAccess = false
	revokedReport, revokedOutcome, err := reportService.Answers(
		context.Background(), uint(scope.UserID), scope.ReportID,
	)
	if err != nil || revokedOutcome.State != "completed" || !revokedOutcome.Cached {
		t.Fatalf("private revoked report outcome=%+v err=%v",
			revokedOutcome, err)
	}
	revokedJSON, err := json.Marshal(revokedReport)
	if err != nil {
		t.Fatal(err)
	}
	if stage65AContainsJSONString(revokedJSON, privatePath) ||
		stage65AContainsJSONString(revokedJSON, privateQuote) ||
		strings.Contains(string(revokedJSON), "code_rag") {
		t.Fatalf("private revoked report leaked source: %s", revokedJSON)
	}
	if !strings.Contains(string(revokedJSON), "项目快照调用 PrepareFixture") ||
		!strings.Contains(string(revokedJSON), "项目快照没有校验 ManifestHash") {
		t.Fatalf("private revoked report changed candidate answers: %s", revokedJSON)
	}
	stage63CWriteEvidence(t, "stage63c-private-fact-v2.json", map[string]any{
		"kind": "fixed_version_private_code_rag",
		"binding": map[string]any{
			"project_id": binding.ProjectID, "version_id": binding.VersionID,
			"build_id": binding.SnapshotBuildID, "manifest_hash": binding.SnapshotManifestHash,
		},
		"active_version_id": v2.VersionID,
		"claims":            loaded.V2Verifications[0].Payload.Envelope.Claims,
		"basis":             basis,
		"q2": map[string]any{
			"basis": basis2, "claims": loaded.V2Verifications[1].Payload.Envelope.Claims,
			"strategy": loaded.State.Questions[int32(len(loaded.State.Questions)-1)].Strategy,
		},
		"lifecycle": map[string]any{
			"error": originalError, "association_calls": associationModel.calls,
		},
		"report": map[string]any{
			"authorized_outcome": privateOutcome,
			"revoked_outcome":    revokedOutcome,
			"private_path":       privatePath,
			"private_quote":      privateQuote,
			"revoked_json":       json.RawMessage(revokedJSON),
		},
		"calls": map[string]int{
			"atomic": int(atomicModel.calls.Load()), "semantic": int(semanticModel.calls.Load()),
		},
	})
}

func TestStage63CPrivateCoreCodeRAGRefutationCorrectiveAndResolved(t *testing.T) {
	fixture := stage43Ready(t)
	_ = stage63BCreateV2AndActivate(t, fixture)
	bindingBuild := fixture.snapshot.Build()
	binding := &fv.TrustedProjectBinding{
		OwnerID: bindingBuild.Scope.OwnerID, ProjectID: bindingBuild.Scope.ProjectID,
		VersionID: bindingBuild.Scope.VersionID, SnapshotBuildID: string(bindingBuild.BuildID),
		SnapshotManifestHash: string(bindingBuild.ManifestHash), Fixture: true,
	}
	sm := mianshi.NewSessionManager()
	session := sm.CreateSession(
		uint(fixture.session.UserID), fixture.session.ReportID+42000,
		0, false, "", "专项面试", "Python", "advanced",
	)
	scope := iprepo.OwnerKey{UserID: uint64(session.UserID), ReportID: session.RecordID, SessionID: session.SessionID}
	if err := fixture.repo.Stage55EnsureInterviewRecordForTest(scope); err != nil {
		t.Fatal(err)
	}
	fixture.repo.Stage55EnsureInterviewCountersForTest()
	sessionRepository, err := iprepo.New(fixture.repo.Stage55DBForTest(), 8*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sessionRepository.CreateOwnedForReport(context.Background(), scope, iprepo.CreateCommand{
		CommandID: "engine:create", TotalLimit: 2, FollowUpLimit: 2, Project: binding,
	}); err != nil {
		t.Fatal(err)
	}
	atomicModel := &stage63CAtomicModel{mode: "private-core"}
	associationModel := &stage55PrivateAssociationModel{relation: "corrected"}
	questions := make(chan map[string]interface{}, 4)
	factory, err := mianshi.NewProjectOptimizationFactory(mianshi.ProjectOptimizationDependencies{
		ProjectRepository: fixture.repo, SessionRepository: sessionRepository,
		Snapshot: fixture.snapshot, Hybrid: fixture.hybrid,
		TopicModel: &stage63CTopicModel{}, QuestionModel: &stage45QuestionModel{},
		AtomicModel: atomicModel, SemanticModel: &stage63CSemanticModel{},
		AssociationModel: associationModel, QualityModel: &stage45QualityModel{},
		TotalQuestions: 2, Transport: &stage63CTransport{questions: questions},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	options, err := factory.BuildProjectInterview(ctx, mianshi.ProjectOptimizationRequest{
		UserID: session.UserID, ReportID: session.RecordID, SessionID: session.SessionID,
		Type: "专项面试", Domain: "Python", Difficulty: "advanced", Binding: binding,
	})
	if err != nil {
		t.Fatal(err)
	}
	options.DispatchReports = func(context.Context, uint, uint64) error { return nil }
	options.SaveDialogue = func(_ context.Context, dialogue *dbmodel.InterviewDialogue) error {
		if dialogue == nil || dialogue.QuestionIndex == nil {
			return errors.New("private-core dialogue identity missing")
		}
		return fixture.repo.Stage55SeedDialogueForTest(
			scope, *dialogue.QuestionIndex, dialogue.Question, dialogue.Answer,
		)
	}
	session.SetCancel(cancel)
	if !session.BindProject(binding) {
		t.Fatal("private-core binding rejected")
	}
	var output bytes.Buffer
	engine := mianshi.NewInterviewEngineWithOptimization(sm, &stage63BRecords{}, &output, options)
	go engine.RunInterviewLoop(ctx, session)

	if stage63CWaitQuestion(t, questions, 1, session, &output) == nil {
		t.Fatalf("private-core engine ended before Q1: %s", output.String())
	}
	if err := sm.SubmitAnswer(session.SessionID, 1, "项目快照没有校验 ManifestHash。"); err != nil {
		t.Fatalf("submit private-core incorrect answer: %v", err)
	}
	if stage63CWaitQuestion(t, questions, 2, session, &output) == nil {
		loaded, _ := sessionRepository.LoadOwned(context.Background(), scope)
		t.Fatalf("private-core engine ended before Q2: errors=%+v output=%s", loaded.State.Errors, output.String())
	}
	beforeCorrection, err := sessionRepository.LoadOwned(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	if len(beforeCorrection.V2Verifications) != 1 {
		t.Fatalf("private-core V2 runs=%d", len(beforeCorrection.V2Verifications))
	}
	first := beforeCorrection.V2Verifications[0].Payload.Envelope.Claims
	if len(first) != 1 || first[0].FinalVerdict != ie.VerdictIncorrect ||
		first[0].Severity != ie.SeverityE2 || first[0].DecisionBasis != "semantic_refuted" ||
		len(first[0].CitationIDs) == 0 {
		t.Fatalf("private-core refutation=%+v", first)
	}
	if beforeCorrection.Sources.Runs[0].Decision == nil ||
		beforeCorrection.Sources.Runs[0].Decision.Decision.Strategy != strategy.Corrective {
		t.Fatalf("private-core router did not select CORRECTIVE: %+v", beforeCorrection.Sources.Runs[0].Decision)
	}
	if len(beforeCorrection.State.Errors) != 1 {
		t.Fatalf("private-core error state=%+v", beforeCorrection.State.Errors)
	}

	if err := sm.SubmitAnswer(session.SessionID, 2, "项目快照调用 PrepareFixture 并校验 ManifestHash。"); err != nil {
		t.Fatalf("submit private-core correction: %v", err)
	}
	select {
	case <-session.LoopDone:
	case <-time.After(20 * time.Second):
		t.Fatal("private-core engine did not terminate")
	}
	loaded, err := sessionRepository.LoadOwned(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.V2Verifications) != 2 ||
		loaded.V2Verifications[1].Payload.Envelope.Claims[0].FinalVerdict != ie.VerdictCorrect ||
		associationModel.calls == 0 {
		t.Fatalf("private-core correction runs=%d association=%d", len(loaded.V2Verifications), associationModel.calls)
	}
	resolved := false
	for _, record := range loaded.State.Errors {
		resolved = resolved || record.Status == st.Resolved
	}
	if !resolved {
		t.Fatalf("private-core correction did not resolve original error: %+v", loaded.State.Errors)
	}
}
