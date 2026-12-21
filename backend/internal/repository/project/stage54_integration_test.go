package project_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	verifier "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	fact "ai-eino-interview-agent/chatApp/agent_service/fact"
	a "ai-eino-interview-agent/chatApp/agent_service/fact/association"
	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	st "ai-eino-interview-agent/chatApp/contract/interviewstate"
	d "ai-eino-interview-agent/internal/domain/coderag"
	factverification "ai-eino-interview-agent/internal/service/factverification"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type stage54JointFixtureModel struct {
	generates       atomic.Int32
	streams         atomic.Int32
	tools           atomic.Int32
	lastInput       fv.JointEvidenceInputV2
	lastRaw         string
	invalidCitation bool
	invalidJSON     bool
	refuteText      string
	afterGenerate   func()
}

type stage54FailingCodeRAG struct{}

func (stage54FailingCodeRAG) Run(context.Context, factverification.CodeRAGVerificationRequest) (factverification.CodeRAGVerificationResult, error) {
	return factverification.CodeRAGVerificationResult{}, errors.New("stage54 forced code rag failure")
}

func (stage54FailingCodeRAG) RecheckCodeRAGPublication(
	context.Context, factverification.CodeRAGVerificationRequest, factverification.CodeRAGVerificationResult,
) (factverification.CodeRAGExecutionMetrics, error) {
	return factverification.CodeRAGExecutionMetrics{}, nil
}

type stage54NoMatchCodeRAG struct {
	inner factverification.Stage53CodeExecutor
}

type stage54RuleFailure struct {
	ledger             *fact.VerificationBudgetLedger
	missingPublication bool
}

type stage54SelectiveFailingPublicRAG struct {
	ledger      *fact.VerificationBudgetLedger
	inner       factverification.Stage53PublicExecutor
	failClaimID string
}

func (e stage54RuleFailure) Execute(ctx context.Context, requestID, taskID string) (fact.RuleExecutionResult, error) {
	var out fact.RuleExecutionResult
	receipt, err := e.ledger.Reservation(requestID)
	if err != nil {
		return out, err
	}
	err = e.ledger.RunReserved(ctx, receipt.ID, taskID, func(context.Context) error {
		if e.missingPublication {
			return nil
		}
		return errors.New("stage54 forced rule failure")
	})
	return out, err
}

func (stage54RuleFailure) Published(string, string) (fact.RuleExecutionResult, bool, error) {
	return fact.RuleExecutionResult{}, false, nil
}

func (e stage54SelectiveFailingPublicRAG) ExecuteSelect(
	ctx context.Context, requestID, taskID string,
) (fact.SelectExecutionResult, error) {
	receipt, err := e.ledger.Reservation(requestID)
	if err != nil {
		return fact.SelectExecutionResult{}, err
	}
	task, err := e.ledger.Task(receipt.ID, taskID)
	if err != nil {
		return fact.SelectExecutionResult{}, err
	}
	if task.ClaimID == e.failClaimID {
		err = e.ledger.RunReserved(ctx, receipt.ID, taskID, func(context.Context) error {
			return errors.New("stage54 forced public rag failure")
		})
		return fact.SelectExecutionResult{}, err
	}
	return e.inner.ExecuteSelect(ctx, requestID, taskID)
}

func (e stage54SelectiveFailingPublicRAG) PublishedSelect(requestID, taskID string) (fact.SelectExecutionResult, bool, error) {
	return e.inner.PublishedSelect(requestID, taskID)
}

func (e stage54SelectiveFailingPublicRAG) RecheckPublishedEvidence(ctx context.Context, requestID string, taskIDs []string) error {
	if checker, ok := e.inner.(interface {
		RecheckPublishedEvidence(context.Context, string, []string) error
	}); ok {
		return checker.RecheckPublishedEvidence(ctx, requestID, taskIDs)
	}
	return nil
}

func (e stage54NoMatchCodeRAG) Run(
	ctx context.Context, request factverification.CodeRAGVerificationRequest,
) (factverification.CodeRAGVerificationResult, error) {
	out, err := e.inner.Run(ctx, request)
	if err != nil {
		return out, err
	}
	out.Status = d.NoMatch
	out.Evidence = []factverification.ClaimCodeEvidence{}
	out.Metrics.FinalEvidenceCount = 0
	out.Metrics.SourceBytes = 0
	out.Metrics.ContextBytes = 0
	return out, nil
}

func (e stage54NoMatchCodeRAG) RecheckCodeRAGPublication(
	ctx context.Context, request factverification.CodeRAGVerificationRequest, result factverification.CodeRAGVerificationResult,
) (factverification.CodeRAGExecutionMetrics, error) {
	if checker, ok := e.inner.(interface {
		RecheckCodeRAGPublication(context.Context, factverification.CodeRAGVerificationRequest, factverification.CodeRAGVerificationResult) (factverification.CodeRAGExecutionMetrics, error)
	}); ok {
		return checker.RecheckCodeRAGPublication(ctx, request, result)
	}
	return factverification.CodeRAGExecutionMetrics{}, nil
}

const (
	stage54RedisPublicText = "Redis 键可以通过 EXPIRE 命令设置过期时间。Redis 将缓存数据保存在内存中，读取缓存通常不需要访问磁盘。"
	stage54RedisSource     = `package cache

import (
	"context"

	"github.com/redis/go-redis/v9"
)

func Load(ctx context.Context, client *redis.Client, key string) (string, error) {
	return client.Get(ctx, key).Result()
}
`
)

func newStage54RedisExecutors(t *testing.T) stage53RealExecutors {
	t.Helper()
	executors := newStage53RealExecutors(t, []byte(stage54RedisSource))
	executors.public = newStage53PublicHarnessWithText(t, stage54RedisPublicText,
		"stage54-public-redis", "Stage54 Redis fixture", "urn:stage54:public:redis")
	return executors
}

func stage54FixtureEvidenceSupports(claimText string, domain fv.EvidenceDomain, content string) bool {
	switch {
	case strings.Contains(claimText, "EXPIRE"):
		return domain == fv.EvidenceDomainPublic && strings.Contains(content, "EXPIRE 命令")
	case strings.Contains(claimText, "Redis 客户端"):
		return domain == fv.EvidenceDomainPrivate &&
			strings.Contains(content, "redis.Client") && strings.Contains(content, ".Get(")
	case strings.Contains(claimText, "内存数据"):
		if domain == fv.EvidenceDomainPublic {
			return strings.Contains(content, "保存在内存中")
		}
		return domain == fv.EvidenceDomainPrivate && strings.Contains(content, ".Get(")
	case strings.Contains(claimText, "sqrt(d_k)"):
		return domain == fv.EvidenceDomainPrivate && strings.Contains(content, "math.Sqrt")
	default:
		return false
	}
}

func (m *stage54JointFixtureModel) Generate(ctx context.Context, messages []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.generates.Add(1)
	if m.invalidJSON {
		m.lastRaw = "{"
		return schema.AssistantMessage("{", nil), nil
	}
	var input fv.JointEvidenceInputV2
	found := false
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i] == nil || !json.Valid([]byte(messages[i].Content)) {
			continue
		}
		if err := json.Unmarshal([]byte(messages[i].Content), &input); err == nil && len(input.Claims) > 0 {
			found = true
			break
		}
	}
	if !found {
		return nil, errors.New("joint fixture: input JSON missing")
	}
	draft := fv.JointSemanticDraftV2{Results: []fv.JointClaimResultDraftV2{}}
	for _, claim := range input.Claims {
		refute := m.refuteText != "" && strings.Contains(claim.ClaimText, m.refuteText)
		row := fv.JointClaimResultDraftV2{
			ClaimID: claim.ClaimID, OverallRelation: "supports",
			OverallReason: "Fixture relations match claim and evidence", NecessaryPremise: "none",
			RefutedProposition: "", NecessityBasis: "",
			CorrectionText: "", CorrectionRefs: []string{},
			CorrectionStatus: fv.CorrectionSupportNotNeeded,
			Unresolved:       []string{}, DomainResults: []fv.JointDomainResultDraftV2{},
		}
		allDecisive := true
		for _, domain := range claim.RequiredDomains {
			domainResult := fv.JointDomainResultDraftV2{
				Domain: domain, Relation: "insufficient", Coverage: fv.SemanticCoverageNone,
				Citations: []fv.JointCitationDraftV2{}, Reason: "fixture gap",
			}
			for _, evidence := range claim.Evidence {
				if evidence.Domain != domain ||
					!stage54FixtureEvidenceSupports(claim.ClaimText, domain, evidence.Content) {
					continue
				}
				quote := evidence.Content
				if len(quote) > 2048 {
					quote = quote[:2048]
				}
				domainResult.Relation = "supports"
				if refute {
					domainResult.Relation = "refutes"
				}
				domainResult.Coverage = fv.SemanticCoverageFull
				domainResult.Citations = []fv.JointCitationDraftV2{{
					CitationID: evidence.CitationID, Quote: quote,
				}}
				if m.invalidCitation {
					domainResult.Citations[0].CitationID = "forged_citation"
					m.invalidCitation = false
				}
				domainResult.Reason = "fixture supports this domain"
				break
			}
			if domainResult.Relation != "supports" && domain == fv.EvidenceDomainPublic {
				for _, rule := range claim.RuleSignals {
					if rule.Coverage == fv.CoverageFull && rule.Relation == "supports" {
						// bindStage54Draft fills this omitted public domain from the
						// trusted Rule signal without requiring a fabricated RAG citation.
						domainResult.Domain = ""
						break
					}
				}
				if domainResult.Domain == "" {
					continue
				}
			}
			if domainResult.Relation != "supports" && domainResult.Relation != "refutes" {
				allDecisive = false
			}
			row.DomainResults = append(row.DomainResults, domainResult)
		}
		if !allDecisive {
			row.OverallRelation = "insufficient"
			row.OverallReason = "Fixture evidence does not cover every required domain"
		} else if refute {
			row.OverallRelation = "refutes"
			row.OverallReason = "Fixture source contradicts the private claim"
			row.CorrectionText = "redis.Client"
			row.CorrectionStatus = fv.CorrectionSupportSupported
			row.CorrectionRefs = []string{}
			for _, domain := range row.DomainResults {
				for _, citation := range domain.Citations {
					row.CorrectionRefs = append(row.CorrectionRefs, citation.CitationID)
				}
			}
		}
		draft.Results = append(draft.Results, row)
	}
	raw, err := json.Marshal(draft)
	if err != nil {
		return nil, err
	}
	m.lastInput, m.lastRaw = input, string(raw)
	if m.afterGenerate != nil {
		m.afterGenerate()
	}
	return schema.AssistantMessage(string(raw), nil), nil
}

func (m *stage54JointFixtureModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	m.streams.Add(1)
	return nil, errors.New("stream forbidden")
}

func (m *stage54JointFixtureModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	m.tools.Add(1)
	return m, nil
}

func stage54ThreeClaimRequest(t *testing.T, executors stage53RealExecutors) (string, fact.VerificationRouteRequestV2, ip.Scope) {
	t.Helper()
	projectScope := executors.projectScope
	snapshot := executors.snapshot
	scope := ip.Scope{UserID: projectScope.OwnerID, ReportID: 9, SessionID: "stage54-e2e"}
	answer := "Redis 键可以通过 EXPIRE 命令设置过期时间。项目缓存读取调用 Redis 客户端。项目的 Redis 缓存读取访问内存数据。"
	hash, err := fv.AnswerHash(answer)
	if err != nil {
		t.Fatal(err)
	}
	ref := fv.InputRef{
		Owner:     fv.OwnerScope{UserID: scope.UserID, ReportID: scope.ReportID, SessionID: scope.SessionID},
		AttemptID: "stage54-e2e-attempt", QuestionIndex: 1, DialogueID: 1, AnswerHash: hash,
	}
	entries := []fv.ExtractionEntry{
		stage53Claim(t, answer, ref, 0, "Redis 键可以通过 EXPIRE 命令设置过期时间。", ie.ClaimTypePrinciple,
			fv.PublicTechnical, fv.PreliminaryLLM{Verdict: fv.ProvisionalCorrect, Severity: fv.SeverityNone, Reason: "公共事实"}),
		stage53Claim(t, answer, ref, 1, "项目缓存读取调用 Redis 客户端。", ie.ClaimTypePrinciple,
			fv.PrivateProject, fv.PreliminaryLLM{Verdict: fv.PreliminaryUnknown, Severity: fv.SeverityNone, Reason: "项目事实"}),
		stage53Claim(t, answer, ref, 2, "项目的 Redis 缓存读取访问内存数据。", ie.ClaimTypePrinciple,
			fv.PrivateProject, fv.PreliminaryLLM{Verdict: fv.PreliminaryUnknown, Severity: fv.SeverityNone, Reason: "混合事实"}),
	}
	extraction := fv.ExtractionEnvelope{
		SchemaVersion: fv.SchemaV1, InputRef: ref, ExtractionVersion: "atomic-extraction/v2",
		Coverage: fv.ExtractionCoverage{Status: fv.DeclaredComplete, Reason: "stage54 fixture"},
		Entries:  entries,
	}
	requirements, err := fv.NewVerificationRequirementEnvelope(answer, extraction, []fv.ClaimRequirementDraft{
		{Scope: fv.ClaimScopePublic, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic}},
		{Scope: fv.ClaimScopePrivate, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPrivate}},
		{Scope: fv.ClaimScopeMixed, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic, fv.EvidenceDomainPrivate}},
	})
	if err != nil {
		t.Fatal(err)
	}
	build := snapshot.Build()
	req := fact.VerificationRouteRequestV2{
		SchemaVersion: fact.VerificationRouteRequestSchemaV2, Extraction: extraction, Requirements: requirements,
		Context: fv.RoutingContext{
			Policy: fv.DefaultRoutingPolicy(),
			Topic: fv.TrustedTopicContext{
				SnapshotID: "stage54-topic/v1", SourceRef: "stage54",
				Topic:   fv.TrustedText{Status: fv.Confirmed, Text: "Redis"},
				Variant: fv.TrustedText{Status: fv.Unconfirmed}, Version: fv.TrustedText{Status: fv.Unconfirmed},
				Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}},
			},
			Rules:     fv.RuleCatalogView{SnapshotID: "stage54-rules/v1", Checks: []fv.RuleApplicability{}},
			Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeAvailable, SnapshotRef: "stage54-public/v1"},
			Budget: fv.BudgetSnapshot{Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1,
				ChargedLLMCalls: 1, RemainingMS: 8000},
			Conflicts: []fv.TrustedConflict{},
		},
		PrivateProject: fv.PrivateProjectAvailability{Status: fv.ProjectAvailable, Project: fv.TrustedProjectBinding{
			OwnerID: projectScope.OwnerID, ProjectID: projectScope.ProjectID, VersionID: projectScope.VersionID,
			SnapshotBuildID: string(build.BuildID), SnapshotManifestHash: string(build.ManifestHash), Fixture: true,
		}},
	}
	if err := req.Validate(answer); err != nil {
		t.Fatal(err)
	}
	return answer, req, scope
}

func stage54TwoClaimRequest(t *testing.T, executors stage53RealExecutors) (string, fact.VerificationRouteRequestV2, ip.Scope) {
	t.Helper()
	projectScope := executors.projectScope
	snapshot := executors.snapshot
	scope := ip.Scope{UserID: projectScope.OwnerID, ReportID: 11, SessionID: "stage54-two-claim"}
	answer := "Redis 键可以通过 EXPIRE 命令设置过期时间。项目缓存读取调用 Redis 客户端。"
	hash, err := fv.AnswerHash(answer)
	if err != nil {
		t.Fatal(err)
	}
	ref := fv.InputRef{
		Owner:     fv.OwnerScope{UserID: scope.UserID, ReportID: scope.ReportID, SessionID: scope.SessionID},
		AttemptID: "stage54-two-claim-attempt", QuestionIndex: 1, DialogueID: 1, AnswerHash: hash,
	}
	entries := []fv.ExtractionEntry{
		stage53Claim(t, answer, ref, 0, "Redis 键可以通过 EXPIRE 命令设置过期时间。", ie.ClaimTypePrinciple,
			fv.PublicTechnical, fv.PreliminaryLLM{Verdict: fv.ProvisionalCorrect, Severity: fv.SeverityNone, Reason: "公共事实"}),
		stage53Claim(t, answer, ref, 1, "项目缓存读取调用 Redis 客户端。", ie.ClaimTypePrinciple,
			fv.PrivateProject, fv.PreliminaryLLM{Verdict: fv.PreliminaryUnknown, Severity: fv.SeverityNone, Reason: "项目事实"}),
	}
	extraction := fv.ExtractionEnvelope{
		SchemaVersion: fv.SchemaV1, InputRef: ref, ExtractionVersion: "atomic-extraction/v2",
		Coverage: fv.ExtractionCoverage{Status: fv.DeclaredComplete, Reason: "stage54 two claim fixture"},
		Entries:  entries,
	}
	requirements, err := fv.NewVerificationRequirementEnvelope(answer, extraction, []fv.ClaimRequirementDraft{
		{Scope: fv.ClaimScopePublic, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic}},
		{Scope: fv.ClaimScopePrivate, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPrivate}},
	})
	if err != nil {
		t.Fatal(err)
	}
	build := snapshot.Build()
	request := fact.VerificationRouteRequestV2{
		SchemaVersion: fact.VerificationRouteRequestSchemaV2, Extraction: extraction, Requirements: requirements,
		Context: fv.RoutingContext{
			Policy: fv.DefaultRoutingPolicy(),
			Topic: fv.TrustedTopicContext{
				SnapshotID: "stage54-two-topic/v1", SourceRef: "stage54-two",
				Topic:   fv.TrustedText{Status: fv.Confirmed, Text: "Redis"},
				Variant: fv.TrustedText{Status: fv.Unconfirmed}, Version: fv.TrustedText{Status: fv.Unconfirmed},
				Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}},
			},
			Rules:     fv.RuleCatalogView{SnapshotID: "stage54-two-rules/v1", Checks: []fv.RuleApplicability{}},
			Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeAvailable, SnapshotRef: "stage54-two-public/v1"},
			Budget: fv.BudgetSnapshot{Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1,
				ChargedLLMCalls: 1, RemainingMS: 8000},
			Conflicts: []fv.TrustedConflict{},
		},
		PrivateProject: fv.PrivateProjectAvailability{Status: fv.ProjectAvailable, Project: fv.TrustedProjectBinding{
			OwnerID: projectScope.OwnerID, ProjectID: projectScope.ProjectID, VersionID: projectScope.VersionID,
			SnapshotBuildID: string(build.BuildID), SnapshotManifestHash: string(build.ManifestHash), Fixture: true,
		}},
	}
	if err := request.Validate(answer); err != nil {
		t.Fatal(err)
	}
	return answer, request, scope
}

func stage54MixedFailureRequest(t *testing.T, executors stage53RealExecutors) (string, fact.VerificationRouteRequestV2, ip.Scope) {
	t.Helper()
	projectScope := executors.projectScope
	snapshot := executors.snapshot
	scope := ip.Scope{UserID: projectScope.OwnerID, ReportID: 14, SessionID: "stage54-mixed-failure"}
	answer := "Redis 键可以通过 EXPIRE 命令设置过期时间。项目的 Redis 缓存读取访问内存数据。"
	hash, err := fv.AnswerHash(answer)
	if err != nil {
		t.Fatal(err)
	}
	ref := fv.InputRef{
		Owner:     fv.OwnerScope{UserID: scope.UserID, ReportID: scope.ReportID, SessionID: scope.SessionID},
		AttemptID: "stage54-mixed-failure-attempt", QuestionIndex: 1, DialogueID: 1, AnswerHash: hash,
	}
	entries := []fv.ExtractionEntry{
		stage53Claim(t, answer, ref, 0, "Redis 键可以通过 EXPIRE 命令设置过期时间。", ie.ClaimTypePrinciple,
			fv.PublicTechnical, fv.PreliminaryLLM{Verdict: fv.ProvisionalCorrect, Severity: fv.SeverityNone, Reason: "公共事实"}),
		stage53Claim(t, answer, ref, 1, "项目的 Redis 缓存读取访问内存数据。", ie.ClaimTypePrinciple,
			fv.PrivateProject, fv.PreliminaryLLM{Verdict: fv.PreliminaryUnknown, Severity: fv.SeverityNone, Reason: "混合事实"}),
	}
	extraction := fv.ExtractionEnvelope{
		SchemaVersion: fv.SchemaV1, InputRef: ref, ExtractionVersion: "atomic-extraction/v2",
		Coverage: fv.ExtractionCoverage{Status: fv.DeclaredComplete, Reason: "stage54 mixed failure fixture"},
		Entries:  entries,
	}
	requirements, err := fv.NewVerificationRequirementEnvelope(answer, extraction, []fv.ClaimRequirementDraft{
		{Scope: fv.ClaimScopePublic, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic}},
		{Scope: fv.ClaimScopeMixed, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic, fv.EvidenceDomainPrivate}},
	})
	if err != nil {
		t.Fatal(err)
	}
	build := snapshot.Build()
	request := fact.VerificationRouteRequestV2{
		SchemaVersion: fact.VerificationRouteRequestSchemaV2, Extraction: extraction, Requirements: requirements,
		Context: fv.RoutingContext{
			Policy: fv.DefaultRoutingPolicy(),
			Topic: fv.TrustedTopicContext{
				SnapshotID: "stage54-mixed-topic/v1", SourceRef: "stage54-mixed",
				Topic:   fv.TrustedText{Status: fv.Confirmed, Text: "Redis"},
				Variant: fv.TrustedText{Status: fv.Unconfirmed}, Version: fv.TrustedText{Status: fv.Unconfirmed},
				Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}},
			},
			Rules:     fv.RuleCatalogView{SnapshotID: "stage54-mixed-rules/v1", Checks: []fv.RuleApplicability{}},
			Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeAvailable, SnapshotRef: "stage54-mixed-public/v1"},
			Budget: fv.BudgetSnapshot{Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1,
				ChargedLLMCalls: 1, RemainingMS: 8000},
			Conflicts: []fv.TrustedConflict{},
		},
		PrivateProject: fv.PrivateProjectAvailability{Status: fv.ProjectAvailable, Project: fv.TrustedProjectBinding{
			OwnerID: projectScope.OwnerID, ProjectID: projectScope.ProjectID, VersionID: projectScope.VersionID,
			SnapshotBuildID: string(build.BuildID), SnapshotManifestHash: string(build.ManifestHash), Fixture: true,
		}},
	}
	if err := request.Validate(answer); err != nil {
		t.Fatal(err)
	}
	return answer, request, scope
}

func stage54PrivateClaimRequest(
	t *testing.T,
	executors stage53RealExecutors,
	answer string,
	reportID uint64,
	sessionID, attemptID string,
	questionIndex int32,
) (fact.VerificationRouteRequestV2, ip.Scope) {
	t.Helper()
	projectScope := executors.projectScope
	snapshot := executors.snapshot
	scope := ip.Scope{UserID: projectScope.OwnerID, ReportID: reportID, SessionID: sessionID}
	hash, err := fv.AnswerHash(answer)
	if err != nil {
		t.Fatal(err)
	}
	ref := fv.InputRef{
		Owner:     fv.OwnerScope{UserID: scope.UserID, ReportID: scope.ReportID, SessionID: scope.SessionID},
		AttemptID: attemptID, QuestionIndex: questionIndex, DialogueID: uint64(questionIndex), AnswerHash: hash,
	}
	entry := stage53Claim(t, answer, ref, 0, answer, ie.ClaimTypePrinciple,
		fv.PrivateProject, fv.PreliminaryLLM{Verdict: fv.PreliminaryUnknown, Severity: fv.SeverityNone, Reason: "项目事实"})
	entry.Claim.Criticality = fv.Secondary
	extraction := fv.ExtractionEnvelope{
		SchemaVersion: fv.SchemaV1, InputRef: ref, ExtractionVersion: "atomic-extraction/v2",
		Coverage: fv.ExtractionCoverage{Status: fv.DeclaredComplete, Reason: "stage54 private fixture"},
		Entries:  []fv.ExtractionEntry{entry},
	}
	requirements, err := fv.NewVerificationRequirementEnvelope(answer, extraction, []fv.ClaimRequirementDraft{{
		Scope: fv.ClaimScopePrivate, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPrivate},
	}})
	if err != nil {
		t.Fatal(err)
	}
	build := snapshot.Build()
	request := fact.VerificationRouteRequestV2{
		SchemaVersion: fact.VerificationRouteRequestSchemaV2, Extraction: extraction, Requirements: requirements,
		Context: fv.RoutingContext{
			Policy: fv.DefaultRoutingPolicy(),
			Topic: fv.TrustedTopicContext{
				SnapshotID: "stage54-private-topic/v1", SourceRef: "stage54-private",
				Topic:   fv.TrustedText{Status: fv.Confirmed, Text: "Redis"},
				Variant: fv.TrustedText{Status: fv.Unconfirmed}, Version: fv.TrustedText{Status: fv.Unconfirmed},
				Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}},
			},
			Rules:     fv.RuleCatalogView{SnapshotID: "stage54-private-rules/v1", Checks: []fv.RuleApplicability{}},
			Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeUnavailable, SnapshotRef: "stage54-private-unused"},
			Budget: fv.BudgetSnapshot{Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1,
				ChargedLLMCalls: 1, RemainingMS: 8000},
			Conflicts: []fv.TrustedConflict{},
		},
		PrivateProject: fv.PrivateProjectAvailability{Status: fv.ProjectAvailable, Project: fv.TrustedProjectBinding{
			OwnerID: projectScope.OwnerID, ProjectID: projectScope.ProjectID, VersionID: projectScope.VersionID,
			SnapshotBuildID: string(build.BuildID), SnapshotManifestHash: string(build.ManifestHash), Fixture: true,
		}},
	}
	if err := request.Validate(answer); err != nil {
		t.Fatal(err)
	}
	return request, scope
}

type stage55PrivateAssociationModel struct {
	model.ToolCallingChatModel
	relation string
	calls    int
}

func (m *stage55PrivateAssociationModel) Generate(
	_ context.Context,
	messages []*schema.Message,
	_ ...model.Option,
) (*schema.Message, error) {
	m.calls++
	var input struct {
		Pairs []struct {
			ClaimID      string `json:"claim_id"`
			ErrorID      string `json:"error_id"`
			OldQuote     string `json:"old_quote"`
			CurrentQuote string `json:"current_quote"`
		} `json:"pairs"`
	}
	if len(messages) == 0 || json.Unmarshal([]byte(messages[len(messages)-1].Content), &input) != nil {
		return nil, errors.New("stage55 association input")
	}
	draft := verifier.AssociationDraft{Results: []verifier.AssociationRow{}}
	for _, pair := range input.Pairs {
		draft.Results = append(draft.Results, verifier.AssociationRow{
			ClaimID: pair.ClaimID, ErrorID: pair.ErrorID, Relation: m.relation,
			OldQuote: pair.OldQuote, CurrentQuote: pair.CurrentQuote,
			Covered: []string{pair.OldQuote}, Missing: []string{},
			Reason: "stage55 private source fixture",
		})
	}
	data, err := json.Marshal(draft)
	return schema.AssistantMessage(string(data), nil), err
}

func runStage55PrivateV2(
	t *testing.T,
	executors stage53RealExecutors,
	answer string,
	request fact.VerificationRouteRequestV2,
	scope ip.Scope,
	refute string,
) factverification.Stage54V2Result {
	t.Helper()
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, request)
	if err != nil {
		t.Fatal(err)
	}
	result, err := factverification.RunStage54V2(context.Background(), ledger, factverification.Stage54V2Config{
		Stage53V2Config: factverification.Stage53V2Config{
			RequestID: "stage55-private-" + request.Extraction.InputRef.AttemptID,
			Answer:    answer, QuestionText: "这个项目中的缓存读取是如何实现的？",
			Scope: scope, Code: executors.code,
		},
		Semantic: factverification.Stage54SemanticConfig{
			Model: &stage54JointFixtureModel{refuteText: refute},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestStage55PrivateSourceCrossRoundAssociationBoundary(t *testing.T) {
	executors := newStage54RedisExecutors(t)
	wrong := "项目缓存读取没有调用 Redis 客户端。"
	corrected := "项目缓存读取调用 Redis 客户端。"
	wrongRequest, scope := stage54PrivateClaimRequest(
		t, executors, wrong, 55, "stage55-private-lifecycle", "stage55-private-q1", 1)
	repeatRequest, _ := stage54PrivateClaimRequest(
		t, executors, wrong, 55, "stage55-private-lifecycle", "stage55-private-q2-repeat", 2)
	correctRequest, _ := stage54PrivateClaimRequest(
		t, executors, corrected, 55, "stage55-private-lifecycle", "stage55-private-q2", 2)
	wrongResult := runStage55PrivateV2(t, executors, wrong, wrongRequest, scope, "没有调用")
	repeatResult := runStage55PrivateV2(t, executors, wrong, repeatRequest, scope, "没有调用")
	correctResult := runStage55PrivateV2(t, executors, corrected, correctRequest, scope, "")
	if len(wrongResult.Envelope.Claims) != 1 ||
		wrongResult.Envelope.Claims[0].FinalVerdict != ie.VerdictIncorrect ||
		wrongResult.Envelope.Claims[0].Severity != ie.SeverityE1 ||
		len(wrongResult.Envelope.Claims[0].CitationIDs) == 0 {
		t.Fatalf("private refutation fixture: %+v", wrongResult.Envelope.Claims)
	}
	if len(correctResult.Envelope.Claims) != 1 ||
		correctResult.Envelope.Claims[0].FinalVerdict != ie.VerdictCorrect ||
		len(correctResult.Envelope.Claims[0].CitationIDs) == 0 {
		t.Fatalf("private correction fixture: %+v", correctResult.Envelope.Claims)
	}
	legacyWrong, err := fact.ProjectLegacyV2(wrongResult.Envelope, wrong)
	if err != nil {
		t.Fatal(err)
	}
	errorID := st.ErrorID(scope.SessionID, 1, 0)
	history := a.HistorySnapshot{
		Owner: scope, Version: 10, TopicID: "Topic-Private", PublishedTarget: errorID,
		Errors: []a.HistoryErrorSource{{
			Record: st.ErrorRecord{
				ID: errorID, SessionID: scope.SessionID, TopicID: "Topic-Private",
				FirstQuestion: 1, FirstFactIndex: 0, Original: legacyWrong.Claims[0],
				Status: st.Detected,
			},
			Source:   ip.FactSource{RunID: 1, FactIndex: 0},
			Question: "这个项目中的缓存读取是如何实现的？", Answer: wrong,
			TopicID: "Topic-Private", EvidenceStatus: "independently_verified",
			VerificationV2: &wrongResult.Envelope,
		}},
	}
	repeat, err := (a.Matcher{}).MatchV2(context.Background(),
		a.CurrentV2{Envelope: repeatResult.Envelope, Answer: wrong, TopicID: "Topic-Private"},
		history, time.Second)
	if err != nil || len(repeat.Proposals) != 1 || repeat.Proposals[0].Relation != a.Same {
		t.Fatalf("same private snapshot: %+v %v", repeat, err)
	}
	associationModel := &stage55PrivateAssociationModel{relation: string(a.Corrected)}
	correction, err := (a.Matcher{Model: associationModel}).MatchV2(context.Background(),
		a.CurrentV2{Envelope: correctResult.Envelope, Answer: corrected, TopicID: "Topic-Private"},
		history, time.Second)
	if err != nil || len(correction.Proposals) != 1 ||
		correction.Proposals[0].Relation != a.Corrected ||
		correction.Proposals[0].ErrorID != errorID || associationModel.calls != 1 {
		t.Fatalf("private correction: %+v %v calls=%d", correction, err, associationModel.calls)
	}
	for name, mutate := range map[string]func(*fact.VerificationEnvelopeV2){
		"project": func(e *fact.VerificationEnvelopeV2) { e.Request.PrivateProject.Project.ProjectID++ },
		"version": func(e *fact.VerificationEnvelopeV2) { e.Request.PrivateProject.Project.VersionID++ },
		"build":   func(e *fact.VerificationEnvelopeV2) { e.Request.PrivateProject.Project.SnapshotBuildID += "-drift" },
	} {
		t.Run(name, func(t *testing.T) {
			current := correctResult.Envelope
			mutate(&current)
			proposal, matchErr := (a.Matcher{Model: &stage55PrivateAssociationModel{relation: string(a.Corrected)}}).MatchV2(
				context.Background(),
				a.CurrentV2{Envelope: current, Answer: corrected, TopicID: "Topic-Private"},
				history, time.Second,
			)
			if matchErr == nil && (len(proposal.Proposals) != 1 ||
				proposal.Proposals[0].Relation == a.Same || proposal.Proposals[0].Relation == a.Corrected) {
				t.Fatalf("private %s drift was merged: %+v %v", name, proposal, matchErr)
			}
		})
	}
	history.Errors[0].VerificationV2 = nil
	untrusted, err := (a.Matcher{Model: &stage55PrivateAssociationModel{relation: string(a.Corrected)}}).MatchV2(
		context.Background(),
		a.CurrentV2{Envelope: correctResult.Envelope, Answer: corrected, TopicID: "Topic-Private"},
		history, time.Second,
	)
	if err != nil || len(untrusted.Proposals) != 1 ||
		untrusted.Proposals[0].Relation == a.Corrected {
		t.Fatalf("unsttrusted private history was merged: %+v %v", untrusted, err)
	}
	if evidenceDir := os.Getenv("STAGE55_EVIDENCE_DIR"); evidenceDir != "" {
		if err = os.MkdirAll(evidenceDir, 0o755); err != nil {
			t.Fatal(err)
		}
		data, marshalErr := json.MarshalIndent(map[string]any{
			"kind":         "stage55_private_source_cross_round_association_offline_evidence",
			"wrong_answer": wrong, "corrected_answer": corrected,
			"wrong_envelope": wrongResult.Envelope, "corrected_envelope": correctResult.Envelope,
			"repeat_plan": repeat, "correction_plan": correction,
			"untrusted_history_plan":     untrusted,
			"association_generate_calls": associationModel.calls,
		}, "", "  ")
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		if err = os.WriteFile(filepath.Join(evidenceDir, "stage55-private-association.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func stage54PublicClaimRequest(
	t *testing.T, executors stage53RealExecutors, answer string, reportID uint64, sessionID string,
) (fact.VerificationRouteRequestV2, ip.Scope) {
	t.Helper()
	projectScope := executors.projectScope
	scope := ip.Scope{UserID: projectScope.OwnerID, ReportID: reportID, SessionID: sessionID}
	hash, err := fv.AnswerHash(answer)
	if err != nil {
		t.Fatal(err)
	}
	ref := fv.InputRef{
		Owner:     fv.OwnerScope{UserID: scope.UserID, ReportID: scope.ReportID, SessionID: scope.SessionID},
		AttemptID: sessionID + "-attempt", QuestionIndex: 1, DialogueID: 1, AnswerHash: hash,
	}
	entry := stage53Claim(t, answer, ref, 0, answer, ie.ClaimTypePrinciple,
		fv.PublicTechnical, fv.PreliminaryLLM{Verdict: fv.ProvisionalCorrect, Severity: fv.SeverityNone, Reason: "公共事实"})
	entry.Claim.Candidates = fv.CandidateSemantics{
		Subject: strings.Repeat("R", fv.MaxTextBytes), Relation: strings.Repeat("E", fv.MaxTextBytes),
		Object: strings.Repeat("D", fv.MaxTextBytes),
	}
	entry.Claim.ClaimID, err = fv.GenerateClaimID(answer, entry.Claim)
	if err != nil {
		t.Fatal(err)
	}
	extraction := fv.ExtractionEnvelope{
		SchemaVersion: fv.SchemaV1, InputRef: ref, ExtractionVersion: "atomic-extraction/v2",
		Coverage: fv.ExtractionCoverage{Status: fv.DeclaredComplete, Reason: "stage54 public budget fixture"},
		Entries:  []fv.ExtractionEntry{entry},
	}
	requirements, err := fv.NewVerificationRequirementEnvelope(answer, extraction, []fv.ClaimRequirementDraft{{
		Scope: fv.ClaimScopePublic, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic},
	}})
	if err != nil {
		t.Fatal(err)
	}
	request := fact.VerificationRouteRequestV2{
		SchemaVersion: fact.VerificationRouteRequestSchemaV2, Extraction: extraction, Requirements: requirements,
		Context: fv.RoutingContext{
			Policy: fv.DefaultRoutingPolicy(),
			Topic: fv.TrustedTopicContext{
				SnapshotID: "stage54-budget-topic/v1", SourceRef: "stage54-budget",
				Topic:   fv.TrustedText{Status: fv.Confirmed, Text: "Redis"},
				Variant: fv.TrustedText{Status: fv.Unconfirmed}, Version: fv.TrustedText{Status: fv.Unconfirmed},
				Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}},
			},
			Rules:     fv.RuleCatalogView{SnapshotID: "stage54-budget-rules/v1", Checks: []fv.RuleApplicability{}},
			Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeAvailable, SnapshotRef: "stage54-budget-public/v1"},
			Budget: fv.BudgetSnapshot{Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1,
				ChargedLLMCalls: 1, RemainingMS: 8000},
			Conflicts: []fv.TrustedConflict{},
		},
		PrivateProject: fv.PrivateProjectAvailability{Status: fv.ProjectNotChecked},
	}
	if err := request.Validate(answer); err != nil {
		t.Fatal(err)
	}
	return request, scope
}

func stage54AttentionRuleRequest(
	t *testing.T, executors stage53RealExecutors, answer string, reportID uint64, sessionID string,
) (fact.VerificationRouteRequestV2, ip.Scope, *rules.Registry, []rules.ApplicabilityResult) {
	t.Helper()
	projectScope := executors.projectScope
	snapshot := executors.snapshot
	scope := ip.Scope{UserID: projectScope.OwnerID, ReportID: reportID, SessionID: sessionID}
	hash, err := fv.AnswerHash(answer)
	if err != nil {
		t.Fatal(err)
	}
	ref := fv.InputRef{
		Owner:     fv.OwnerScope{UserID: scope.UserID, ReportID: scope.ReportID, SessionID: scope.SessionID},
		AttemptID: sessionID + "-attempt", QuestionIndex: 1, DialogueID: 1, AnswerHash: hash,
	}
	entry := stage53Claim(t, answer, ref, 0, answer, ie.ClaimTypeFormula,
		fv.PublicTechnical, fv.PreliminaryLLM{Verdict: fv.PreliminaryUnknown, Severity: fv.SeverityNone, Reason: "待确定性规则"})
	formula := "d_k"
	if strings.Contains(answer, "sqrt(d_k)") {
		formula = "sqrt(d_k)"
	}
	entry.Claim.Candidates = fv.CandidateSemantics{Subject: "Attention", Relation: "denominator", Object: formula}
	entry.Claim.Formula = formula
	entry.Claim.ClaimID, err = fv.GenerateClaimID(answer, entry.Claim)
	if err != nil {
		t.Fatal(err)
	}
	extraction := fv.ExtractionEnvelope{
		SchemaVersion: fv.SchemaV1, InputRef: ref, ExtractionVersion: "atomic-extraction/v2",
		Coverage: fv.ExtractionCoverage{Status: fv.DeclaredComplete, Reason: "stage54 pure rule"},
		Entries:  []fv.ExtractionEntry{entry},
	}
	routing := fv.RoutingContext{
		Policy: fv.DefaultRoutingPolicy(),
		Topic: fv.TrustedTopicContext{
			SnapshotID: "stage54-pure-rule-topic/v1", SourceRef: "stage54-pure-rule",
			Topic:   fv.TrustedText{Status: fv.Confirmed, Text: "Attention"},
			Variant: fv.TrustedText{Status: fv.Unconfirmed}, Version: fv.TrustedText{Status: fv.Unconfirmed},
			Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}},
		},
		Rules:     fv.RuleCatalogView{SnapshotID: "stage54-pure-rule-catalog/v1", Checks: []fv.RuleApplicability{}},
		Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeUnavailable, SnapshotRef: "stage54-pure-rule-unused"},
		Budget: fv.BudgetSnapshot{Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1,
			ChargedLLMCalls: 1, RemainingMS: 8000},
		Conflicts: []fv.TrustedConflict{},
	}
	extractionHash, err := fv.ContentHash(answer, extraction)
	if err != nil {
		t.Fatal(err)
	}
	v1Request := fv.VerificationRouteRequest{
		SchemaVersion: fv.RoutingSchemaV1, Extraction: extraction,
		ExtractionContentHash: extractionHash, Context: routing,
	}
	registry := rules.NewRegistry()
	binding, err := rules.BindAttention(answer, v1Request, entry.Claim.ClaimID,
		fv.RuleReference{RuleID: "ATT-SDP", RuleVersion: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	check, err := registry.CheckApplicability(context.Background(), answer, v1Request, binding)
	if err != nil {
		t.Fatal(err)
	}
	checks := []rules.ApplicabilityResult{check}
	routing.Rules, err = registry.Catalog(answer, v1Request, checks)
	if err != nil {
		t.Fatal(err)
	}
	requirements, err := fv.NewVerificationRequirementEnvelope(answer, extraction, []fv.ClaimRequirementDraft{{
		Scope: fv.ClaimScopePublic, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic},
	}})
	if err != nil {
		t.Fatal(err)
	}
	build := snapshot.Build()
	request := fact.VerificationRouteRequestV2{
		SchemaVersion: fact.VerificationRouteRequestSchemaV2,
		Extraction:    extraction, Requirements: requirements, Context: routing,
		PrivateProject: fv.PrivateProjectAvailability{Status: fv.ProjectAvailable, Project: fv.TrustedProjectBinding{
			OwnerID: projectScope.OwnerID, ProjectID: projectScope.ProjectID, VersionID: projectScope.VersionID,
			SnapshotBuildID: string(build.BuildID), SnapshotManifestHash: string(build.ManifestHash), Fixture: true,
		}},
	}
	if err := request.Validate(answer); err != nil {
		t.Fatal(err)
	}
	return request, scope, registry, checks
}

func TestStage54RealJointSemanticPipeline(t *testing.T) {
	executors := newStage54RedisExecutors(t)
	answer, request, scope := stage54ThreeClaimRequest(t, executors)
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, request)
	if err != nil {
		t.Fatal(err)
	}
	publicExecutor, err := fact.NewRAGExecutor(context.Background(), ledger, executors.public.config(scope.UserID))
	if err != nil {
		t.Fatal(err)
	}
	model := &stage54JointFixtureModel{}
	result, err := factverification.RunStage54V2(context.Background(), ledger, factverification.Stage54V2Config{
		Stage53V2Config: factverification.Stage53V2Config{
			RequestID: "stage54-real", Answer: answer, QuestionText: "请联合核验 Redis 公共与项目事实。",
			Scope: scope, Public: publicExecutor, Code: executors.code,
		},
		Semantic: factverification.Stage54SemanticConfig{Model: model},
	})
	if err != nil {
		t.Fatal(err)
	}
	if model.generates.Load() != 1 || model.streams.Load() != 0 || model.tools.Load() != 0 {
		t.Fatal("model counters", model.generates.Load(), model.streams.Load(), model.tools.Load())
	}
	if result.Metrics.ActualEvidenceGenerate != 1 || result.Metrics.BatchInputsPrepared != 1 ||
		len(result.Envelope.BatchResults) != 1 || result.Envelope.BatchResults[0].GenerateCalls != 1 ||
		len(result.Envelope.Claims) != 3 || result.Metrics.CorrectClaims != 3 ||
		result.Metrics.IncorrectClaims != 0 || result.Metrics.UnknownClaims != 0 {
		t.Fatalf("stage54 result: metrics=%+v claims=%+v batches=%+v", result.Metrics, result.Envelope.Claims, result.Envelope.BatchResults)
	}
	for _, claim := range result.Envelope.Claims {
		if claim.FinalVerdict != ie.VerdictCorrect || claim.FinalizationStatus != fv.Finalized ||
			len(claim.CitationIDs) == 0 {
			t.Fatal("claim final result", claim)
		}
	}
	if _, err := fact.ProjectLegacyV2(result.Envelope, answer); err != nil {
		t.Fatal("legacy v2 projection", err)
	}
	t.Logf("STAGE54_REAL metrics=%+v batchClaims=%d", result.Metrics, len(model.lastInput.Claims))
	inputJSON, _ := json.Marshal(model.lastInput)
	t.Logf("STAGE54_MODEL_INPUT=%s", inputJSON)
	t.Logf("STAGE54_MODEL_OUTPUT=%s", model.lastRaw)
}

func TestStage54PartialBatchFailurePreservesIndependentClaim(t *testing.T) {
	executors := newStage54RedisExecutors(t)
	answer, request, scope := stage54TwoClaimRequest(t, executors)
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, request)
	if err != nil {
		t.Fatal(err)
	}
	publicExecutor, err := fact.NewRAGExecutor(context.Background(), ledger, executors.public.config(scope.UserID))
	if err != nil {
		t.Fatal(err)
	}
	model := &stage54JointFixtureModel{}
	result, err := factverification.RunStage54V2(context.Background(), ledger, factverification.Stage54V2Config{
		Stage53V2Config: factverification.Stage53V2Config{
			RequestID: "stage54-partial-failure", Answer: answer, QuestionText: "请核验 Redis 公共与项目事实。",
			Scope: scope, Public: publicExecutor, Code: stage54FailingCodeRAG{},
		},
		Semantic: factverification.Stage54SemanticConfig{Model: model},
	})
	if err != nil {
		t.Fatal(err)
	}
	if model.generates.Load() != 1 || result.Metrics.ActualEvidenceGenerate != 1 ||
		len(result.Envelope.BatchResults) != 1 ||
		len(result.Envelope.BatchResults[0].Input.Claims) != 1 {
		t.Fatalf("partial failure generation/batch: %+v %+v", result.Metrics, result.Envelope.BatchResults)
	}
	var publicClaim, privateClaim *fact.ClaimVerificationV2
	for i := range result.Envelope.Claims {
		switch result.Envelope.Claims[i].AtomicClaim.ClaimText {
		case "Redis 键可以通过 EXPIRE 命令设置过期时间。":
			publicClaim = &result.Envelope.Claims[i]
		case "项目缓存读取调用 Redis 客户端。":
			privateClaim = &result.Envelope.Claims[i]
		}
	}
	if publicClaim == nil || privateClaim == nil ||
		publicClaim.FinalVerdict != ie.VerdictCorrect || publicClaim.FinalizationStatus != fv.Finalized ||
		len(publicClaim.CitationIDs) == 0 ||
		privateClaim.FinalVerdict != ie.VerdictUnknown || privateClaim.FinalizationStatus != fv.FinalizationFailed ||
		len(privateClaim.CitationIDs) != 0 || privateClaim.Semantic != nil {
		t.Fatalf("partial claim results: public=%+v private=%+v", publicClaim, privateClaim)
	}
	taskStates := map[string]fact.VerificationTaskState{}
	for _, task := range result.Envelope.Tasks {
		taskStates[task.ID] = task.State
	}
	var codeTask, batchTask fact.VerificationTask
	for _, task := range result.Envelope.Tasks {
		if task.Method == fv.MethodCodeRAG {
			codeTask = task
		}
		if task.Kind == fact.VerificationEvidenceTask {
			batchTask = task
		}
	}
	if codeTask.State != fact.VerificationFailed || batchTask.State != fact.VerificationSucceeded ||
		taskStates[batchTask.ID] != fact.VerificationSucceeded {
		t.Fatalf("partial task states: code=%+v batch=%+v", codeTask, batchTask)
	}
	if err := result.Envelope.Validate(answer); err != nil {
		t.Fatal("partial envelope rejected", err)
	}
	_, projectionErr := fact.ProjectLegacyV2(result.Envelope, answer)
	if projectionErr == nil {
		t.Fatal("partial failure projected as legacy success")
	}
	raw, _ := json.Marshal(result.Envelope)
	t.Logf("STAGE54_PARTIAL_ENVELOPE=%s", raw)
	t.Logf("STAGE54_PARTIAL_PROJECTION_ERROR=%v", projectionErr)
}

func TestStage54MixedClaimInternalFailureIsFilteredBeforeModel(t *testing.T) {
	for _, tc := range []struct {
		name       string
		failPublic bool
	}{
		{name: "public_success_code_failure"},
		{name: "public_failure_code_success", failPublic: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			executors := newStage54RedisExecutors(t)
			answer, request, scope := stage54MixedFailureRequest(t, executors)
			ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, request)
			if err != nil {
				t.Fatal(err)
			}
			publicExecutor, err := fact.NewRAGExecutor(context.Background(), ledger, executors.public.config(scope.UserID))
			if err != nil {
				t.Fatal(err)
			}
			public := factverification.Stage53PublicExecutor(publicExecutor)
			code := factverification.Stage53CodeExecutor(executors.code)
			if tc.failPublic {
				public = stage54SelectiveFailingPublicRAG{
					ledger: ledger, inner: publicExecutor,
					failClaimID: request.Extraction.Entries[1].Claim.ClaimID,
				}
			} else {
				code = stage54FailingCodeRAG{}
			}
			model := &stage54JointFixtureModel{}
			result, err := factverification.RunStage54V2(context.Background(), ledger, factverification.Stage54V2Config{
				Stage53V2Config: factverification.Stage53V2Config{
					RequestID: "stage54-mixed-" + tc.name, Answer: answer,
					QuestionText: "请核验 Redis 公共与项目缓存事实。", Scope: scope,
					Public: public, Code: code,
				},
				Semantic: factverification.Stage54SemanticConfig{Model: model},
			})
			if err != nil {
				t.Fatal(err)
			}
			if model.generates.Load() != 1 || result.Metrics.ActualEvidenceGenerate != 1 ||
				result.Metrics.FilteredClaims != 1 || len(result.Envelope.BatchResults) != 1 ||
				len(result.Envelope.BatchResults[0].Input.Claims) != 1 ||
				result.Envelope.BatchResults[0].Input.Claims[0].ClaimID != request.Extraction.Entries[0].Claim.ClaimID ||
				len(result.Stage53.Batches) != 1 || len(result.Stage53.Batches[0].Claims) != 2 {
				t.Fatalf("mixed failure filtering: %+v batches=%+v", result.Metrics, result.Stage53.Batches)
			}
			if !slices.Contains(result.Envelope.BatchResults[0].Gaps, "claim_required_method_failed_filtered") ||
				slices.Contains(result.Envelope.BatchResults[0].Gaps, "claim_budget_filtered") {
				t.Fatalf("mixed failure gaps misclassified: %+v", result.Envelope.BatchResults[0].Gaps)
			}
			if result.Stage53.Metrics.ActualPublicSelectAttempts != 2 ||
				result.Stage53.Metrics.ActualCodeRAGAttempts != 1 {
				t.Fatalf("mixed failure cost lost: %+v", result.Stage53.Metrics)
			}
			var publicClaim, mixedClaim *fact.ClaimVerificationV2
			for i := range result.Envelope.Claims {
				switch result.Envelope.Claims[i].AtomicClaim.ClaimText {
				case "Redis 键可以通过 EXPIRE 命令设置过期时间。":
					publicClaim = &result.Envelope.Claims[i]
				case "项目的 Redis 缓存读取访问内存数据。":
					mixedClaim = &result.Envelope.Claims[i]
				}
			}
			if publicClaim == nil || mixedClaim == nil ||
				publicClaim.FinalVerdict != ie.VerdictCorrect || publicClaim.FinalizationStatus != fv.Finalized ||
				len(publicClaim.CitationIDs) == 0 || publicClaim.Semantic == nil ||
				mixedClaim.FinalVerdict != ie.VerdictUnknown || mixedClaim.FinalizationStatus != fv.FinalizationFailed ||
				mixedClaim.Semantic != nil || len(mixedClaim.CitationIDs) != 0 {
				t.Fatalf("mixed failure claims: public=%+v mixed=%+v", publicClaim, mixedClaim)
			}
			for _, method := range mixedClaim.MethodResults {
				if tc.failPublic && method.Method == fv.MethodRAG {
					if method.ExecutionStatus != "failed" || method.Relation != "" {
						t.Fatalf("failed public MethodResult: %+v", method)
					}
					continue
				}
				if !tc.failPublic && method.Method == fv.MethodCodeRAG {
					if method.ExecutionStatus != "failed" || method.Relation != "" {
						t.Fatalf("failed code MethodResult: %+v", method)
					}
					continue
				}
				if method.ExecutionStatus != "succeeded" || method.Relation != "" ||
					method.Coverage != "" || method.Reason != "not_evaluated_required_method_failed" {
					t.Fatalf("successful side was fabricated: %+v", method)
				}
			}
			if err := result.Envelope.Validate(answer); err != nil {
				t.Fatal("mixed failure envelope rejected", err)
			}
			if _, err := fact.ProjectLegacyV2(result.Envelope, answer); err == nil {
				t.Fatal("mixed failure projected as legacy success")
			}
			raw, _ := json.Marshal(result.Envelope)
			t.Logf("STAGE54_MIXED_%s=%s", tc.name, raw)
		})
	}
}

func TestStage54AllMixedFailureClaimsSkipModel(t *testing.T) {
	executors := newStage54RedisExecutors(t)
	answer, request, scope := stage54MixedFailureRequest(t, executors)
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, request)
	if err != nil {
		t.Fatal(err)
	}
	publicExecutor, err := fact.NewRAGExecutor(context.Background(), ledger, executors.public.config(scope.UserID))
	if err != nil {
		t.Fatal(err)
	}
	model := &stage54JointFixtureModel{}
	result, err := factverification.RunStage54V2(context.Background(), ledger, factverification.Stage54V2Config{
		Stage53V2Config: factverification.Stage53V2Config{
			RequestID: "stage54-all-mixed-failed", Answer: answer,
			QuestionText: "请核验 Redis 公共与项目缓存事实。", Scope: scope,
			Public: stage54SelectiveFailingPublicRAG{
				ledger: ledger, inner: publicExecutor,
				failClaimID: request.Extraction.Entries[0].Claim.ClaimID,
			},
			Code: stage54FailingCodeRAG{},
		},
		Semantic: factverification.Stage54SemanticConfig{Model: model},
	})
	if err != nil {
		t.Fatal(err)
	}
	if model.generates.Load() != 0 || result.Metrics.ActualEvidenceGenerate != 0 ||
		result.Metrics.FilteredClaims != 2 || len(result.Envelope.BatchResults) != 1 ||
		result.Envelope.BatchResults[0].GenerateCalls != 0 ||
		len(result.Envelope.BatchResults[0].Input.Claims) != 0 {
		t.Fatalf("all failed claims called model: %+v %+v", result.Metrics, result.Envelope.BatchResults)
	}
	if !slices.Contains(result.Envelope.BatchResults[0].Gaps, "claim_required_method_failed_filtered") ||
		slices.Contains(result.Envelope.BatchResults[0].Gaps, "claim_budget_filtered") {
		t.Fatalf("all-failed gaps misclassified: %+v", result.Envelope.BatchResults[0].Gaps)
	}
	for _, claim := range result.Envelope.Claims {
		if claim.FinalVerdict != ie.VerdictUnknown || claim.FinalizationStatus != fv.FinalizationFailed ||
			claim.Semantic != nil || len(claim.CitationIDs) != 0 {
			t.Fatalf("failed claim was published: %+v", claim)
		}
	}
	if err := result.Envelope.Validate(answer); err != nil {
		t.Fatal("all-failed envelope rejected", err)
	}
	if _, err := fact.ProjectLegacyV2(result.Envelope, answer); err == nil {
		t.Fatal("all-failed claims projected as legacy success")
	}
	raw, _ := json.Marshal(result.Envelope)
	t.Logf("STAGE54_ALL_MIXED_FAILED=%s", raw)
}

func TestStage54NoMatchProducesFinalizedUnknown(t *testing.T) {
	executors := newStage54RedisExecutors(t)
	answer, request, scope := stage54TwoClaimRequest(t, executors)
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, request)
	if err != nil {
		t.Fatal(err)
	}
	publicExecutor, err := fact.NewRAGExecutor(context.Background(), ledger, executors.public.config(scope.UserID))
	if err != nil {
		t.Fatal(err)
	}
	model := &stage54JointFixtureModel{}
	result, err := factverification.RunStage54V2(context.Background(), ledger, factverification.Stage54V2Config{
		Stage53V2Config: factverification.Stage53V2Config{
			RequestID: "stage54-no-match", Answer: answer, QuestionText: "请核验 Redis 公共与项目事实。",
			Scope: scope, Public: publicExecutor,
			Code: stage54NoMatchCodeRAG{inner: executors.code},
		},
		Semantic: factverification.Stage54SemanticConfig{Model: model},
	})
	if err != nil {
		t.Fatal(err)
	}
	if model.generates.Load() != 1 || result.Metrics.ActualEvidenceGenerate != 1 ||
		len(result.Envelope.BatchResults) != 1 ||
		len(result.Envelope.BatchResults[0].Input.Claims) != 1 {
		t.Fatalf("no-match generation/batch: %+v %+v", result.Metrics, result.Envelope.BatchResults)
	}
	var privateClaim *fact.ClaimVerificationV2
	for i := range result.Envelope.Claims {
		if result.Envelope.Claims[i].AtomicClaim.ClaimText == "项目缓存读取调用 Redis 客户端。" {
			privateClaim = &result.Envelope.Claims[i]
		}
	}
	if privateClaim == nil || privateClaim.FinalVerdict != ie.VerdictUnknown ||
		privateClaim.FinalizationStatus != fv.Finalized || privateClaim.Semantic != nil ||
		len(privateClaim.MethodResults) != 1 ||
		privateClaim.MethodResults[0].ExecutionStatus != "succeeded" ||
		privateClaim.MethodResults[0].Relation != "insufficient" ||
		privateClaim.MethodResults[0].Coverage != fv.SemanticCoverageNone ||
		privateClaim.MethodResults[0].Reason != "no_model_evidence" {
		t.Fatalf("no-match claim: %+v", privateClaim)
	}
	if err := result.Envelope.Validate(answer); err != nil {
		t.Fatal("no-match envelope rejected", err)
	}
	if _, err := fact.ProjectLegacyV2(result.Envelope, answer); err != nil {
		t.Fatal("normal no-match legacy projection rejected", err)
	}
	raw, _ := json.Marshal(result.Envelope)
	t.Logf("STAGE54_NO_MATCH_ENVELOPE=%s", raw)
}

func TestStage54SharedBudgetTrimProducesFinalizedUnknown(t *testing.T) {
	answer := "Redis 缓存机制包含内存访问和过期控制。"
	documentText := answer + "\n" + strings.Repeat("Redis 缓存机制说明。\n", 6000)
	executors := newStage53RealExecutors(t, []byte("package unrelated\n"))
	executors.public = newStage53PublicHarnessWithText(t, documentText,
		"stage54-public-budget", "Stage54 budget fixture", "urn:stage54:public:budget")
	request, scope := stage54PublicClaimRequest(t, executors, answer, 13, "stage54-budget")
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, request)
	if err != nil {
		t.Fatal(err)
	}
	publicConfig := executors.public.config(scope.UserID)
	publicConfig.TopK = 4
	publicExecutor, err := fact.NewRAGExecutor(context.Background(), ledger, publicConfig)
	if err != nil {
		t.Fatal(err)
	}
	model := &stage54JointFixtureModel{}
	result, err := factverification.RunStage54V2(context.Background(), ledger, factverification.Stage54V2Config{
		Stage53V2Config: factverification.Stage53V2Config{
			RequestID: "stage54-budget-filtered", Answer: answer,
			QuestionText: "请核验 Redis 缓存机制。", Scope: scope, Public: publicExecutor,
		},
		Semantic: factverification.Stage54SemanticConfig{Model: model},
	})
	if err != nil {
		t.Fatal(err)
	}
	if model.generates.Load() != 1 || result.Metrics.ActualEvidenceGenerate != 1 ||
		result.Metrics.FilteredEvidence == 0 || len(result.Envelope.BatchResults) != 1 ||
		result.Envelope.BatchResults[0].GenerateCalls != 1 ||
		len(result.Envelope.BatchResults[0].Input.Claims) != 1 {
		t.Fatalf("budget-trimmed call chain: %+v %+v", result.Metrics, result.Envelope.BatchResults)
	}
	claim := result.Envelope.Claims[0]
	if claim.FinalVerdict != ie.VerdictUnknown || claim.FinalizationStatus != fv.Finalized ||
		claim.Semantic == nil ||
		len(claim.MethodResults) != 1 ||
		claim.MethodResults[0].Relation != "insufficient" ||
		claim.MethodResults[0].Coverage != fv.SemanticCoverageNone {
		t.Fatalf("budget-trimmed claim: %+v", claim)
	}
	if err := result.Envelope.Validate(answer); err != nil {
		t.Fatal("budget-filtered envelope rejected", err)
	}
	if _, err := fact.ProjectLegacyV2(result.Envelope, answer); err != nil {
		t.Fatal("normal budget-filtered Unknown projection rejected", err)
	}
	raw, _ := json.Marshal(result.Envelope)
	t.Logf("STAGE54_BUDGET_ENVELOPE=%s", raw)
}

func TestStage54FixtureUsesClaimSpecificRelations(t *testing.T) {
	for _, tc := range []struct {
		name      string
		claim     string
		domain    fv.EvidenceDomain
		content   string
		supported bool
	}{
		{
			name: "aligned_expire", claim: "Redis 键可以通过 EXPIRE 命令设置过期时间。",
			domain: fv.EvidenceDomainPublic, content: stage54RedisPublicText, supported: true,
		},
		{
			name: "cosine_is_not_expire", claim: "Redis 键可以通过 EXPIRE 命令设置过期时间。",
			domain:  fv.EvidenceDomainPublic,
			content: "Cosine similarity is the dot product divided by the product of vector norms.",
		},
		{
			name: "actual_client_call", claim: "项目缓存读取调用 Redis 客户端。",
			domain: fv.EvidenceDomainPrivate, content: stage54RedisSource, supported: true,
		},
		{
			name: "string_literal_is_not_client_use", claim: "项目缓存读取调用 Redis 客户端。",
			domain:  fv.EvidenceDomainPrivate,
			content: "package cache\n\nfunc UseRedis() string {\n\treturn \"redis cache lookup\"\n}\n",
		},
		{
			name: "actual_attention_formula", claim: "标准Attention的分母为sqrt(d_k)。",
			domain:    fv.EvidenceDomainPrivate,
			content:   "func ScaledDotProduct(dot float64, dk int) float64 { return dot / math.Sqrt(float64(dk)) }",
			supported: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := stage54FixtureEvidenceSupports(tc.claim, tc.domain, tc.content); got != tc.supported {
				t.Fatal("fixture relation", got, tc.supported)
			}
		})
	}
}

func TestStage54InvalidCitationIsIsolatedFromValidSiblingClaims(t *testing.T) {
	executors := newStage54RedisExecutors(t)
	answer, request, scope := stage54ThreeClaimRequest(t, executors)
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, request)
	if err != nil {
		t.Fatal(err)
	}
	publicExecutor, err := fact.NewRAGExecutor(context.Background(), ledger, executors.public.config(scope.UserID))
	if err != nil {
		t.Fatal(err)
	}
	model := &stage54JointFixtureModel{invalidCitation: true}
	result, err := factverification.RunStage54V2(context.Background(), ledger, factverification.Stage54V2Config{
		Stage53V2Config: factverification.Stage53V2Config{
			RequestID: "stage54-invalid-citation", Answer: answer, QuestionText: "请核验 Redis 公共与项目事实。",
			Scope: scope, Public: publicExecutor, Code: executors.code,
		},
		Semantic: factverification.Stage54SemanticConfig{Model: model},
	})
	if err != nil {
		t.Fatal(err)
	}
	if model.generates.Load() != 1 || result.Metrics.ActualEvidenceGenerate != 1 ||
		result.Metrics.InvalidCitations == 0 || len(result.Envelope.BatchResults) != 1 {
		t.Fatal("invalid citation distinction was not recorded", result.Metrics, result.Envelope.BatchResults)
	}
	rejected, validSiblings := 0, 0
	for _, claim := range result.Envelope.Claims {
		if claim.Reason == "semantic_result_rejected" {
			rejected++
			if claim.FinalVerdict != ie.VerdictUnknown || claim.FinalizationStatus != fv.Finalized ||
				len(claim.CitationIDs) != 0 || claim.Semantic == nil ||
				claim.Semantic.OverallRelation != "insufficient" {
				t.Fatalf("invalid citation claim was not safely degraded: %+v", claim)
			}
			continue
		}
		if claim.FinalizationStatus == fv.Finalized && claim.Semantic != nil {
			validSiblings++
		}
	}
	if rejected != 1 || validSiblings != 2 {
		t.Fatalf("claim isolation mismatch: rejected=%d valid_siblings=%d claims=%+v", rejected, validSiblings, result.Envelope.Claims)
	}
	if _, err := fact.ProjectLegacyV2(result.Envelope, answer); err != nil {
		t.Fatalf("valid sibling claims were polluted by one invalid citation: %v", err)
	}
}

func TestStage54StrictTokenBoundaryDoesNotSendOverLimitInput(t *testing.T) {
	executors := newStage54RedisExecutors(t)
	answer, request, scope := stage54ThreeClaimRequest(t, executors)
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, request)
	if err != nil {
		t.Fatal(err)
	}
	publicExecutor, err := fact.NewRAGExecutor(context.Background(), ledger, executors.public.config(scope.UserID))
	if err != nil {
		t.Fatal(err)
	}
	model := &stage54JointFixtureModel{}
	result, err := factverification.RunStage54V2(context.Background(), ledger, factverification.Stage54V2Config{
		Stage53V2Config: factverification.Stage53V2Config{
			RequestID: "stage54-token", Answer: answer, QuestionText: "请核验 Redis 公共与项目事实。",
			Scope: scope, Public: publicExecutor, Code: executors.code,
		},
		Semantic: factverification.Stage54SemanticConfig{
			Model: model, TokenLimit: 1, CountTokens: func(context.Context, []byte) (int, error) { return 2, nil },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if model.generates.Load() != 0 || result.Metrics.ActualEvidenceGenerate != 0 ||
		result.Metrics.TokenLimit != 1 {
		t.Fatal("over-limit model was sent", result.Metrics, model.generates.Load())
	}
}

func TestStage54TokenCounterUsesActualMessages(t *testing.T) {
	executors := newStage54RedisExecutors(t)
	answer, request, scope := stage54ThreeClaimRequest(t, executors)
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, request)
	if err != nil {
		t.Fatal(err)
	}
	publicExecutor, err := fact.NewRAGExecutor(context.Background(), ledger, executors.public.config(scope.UserID))
	if err != nil {
		t.Fatal(err)
	}
	model := &stage54JointFixtureModel{}
	observed := ""
	result, err := factverification.RunStage54V2(context.Background(), ledger, factverification.Stage54V2Config{
		Stage53V2Config: factverification.Stage53V2Config{
			RequestID: "stage54-token-messages", Answer: answer, QuestionText: "请核验 Redis 公共与项目事实。",
			Scope: scope, Public: publicExecutor, Code: executors.code,
		},
		Semantic: factverification.Stage54SemanticConfig{
			Model: model, TokenLimit: 100,
			CountTokens: func(_ context.Context, content []byte) (int, error) {
				observed = string(content)
				return 100, nil
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if model.generates.Load() != 1 || len(result.Envelope.BatchResults) != 1 ||
		string(result.Envelope.BatchResults[0].Tokenizer) != "COUNTED" ||
		result.Envelope.BatchResults[0].TokenCount != 100 ||
		!strings.Contains(observed, `"protocol":"fact-joint-semantic/v2"`) ||
		!strings.Contains(observed, result.Envelope.Claims[0].AtomicClaim.ClaimID) {
		t.Fatalf("token counter did not receive actual messages: observed=%q result=%+v", observed, result.Metrics)
	}
}

func TestStage54InvalidModelJSONDoesNotRetryOrPublish(t *testing.T) {
	executors := newStage54RedisExecutors(t)
	answer, request, scope := stage54ThreeClaimRequest(t, executors)
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, request)
	if err != nil {
		t.Fatal(err)
	}
	publicExecutor, err := fact.NewRAGExecutor(context.Background(), ledger, executors.public.config(scope.UserID))
	if err != nil {
		t.Fatal(err)
	}
	model := &stage54JointFixtureModel{invalidJSON: true}
	result, err := factverification.RunStage54V2(context.Background(), ledger, factverification.Stage54V2Config{
		Stage53V2Config: factverification.Stage53V2Config{
			RequestID: "stage54-invalid-json", Answer: answer, QuestionText: "请核验 Redis 公共与项目事实。",
			Scope: scope, Public: publicExecutor, Code: executors.code,
		},
		Semantic: factverification.Stage54SemanticConfig{Model: model},
	})
	if err != nil {
		t.Fatal(err)
	}
	if model.generates.Load() != 1 || result.Metrics.ActualEvidenceGenerate != 1 ||
		len(result.Envelope.BatchResults) != 0 {
		t.Fatal("invalid JSON was retried or published", result.Metrics, result.Envelope.BatchResults)
	}
	for _, claim := range result.Envelope.Claims {
		if claim.FinalizationStatus != fv.FinalizationFailed {
			t.Fatal("invalid JSON claim state", claim)
		}
	}
}

func TestStage54RulePlusCodeRAGFusion(t *testing.T) {
	source := []byte("package attention\n\nimport \"math\"\n\nfunc ScaledDotProduct(dot float64, dk int) float64 {\n\treturn dot / math.Sqrt(float64(dk))\n}\n")
	executors := newStage53RealExecutors(t, source)
	projectScope := executors.projectScope
	snapshot := executors.snapshot
	scope := ip.Scope{UserID: projectScope.OwnerID, ReportID: 10, SessionID: "stage54-rule-code"}
	answer := "标准Attention的分母为sqrt(d_k)。"
	hash, err := fv.AnswerHash(answer)
	if err != nil {
		t.Fatal(err)
	}
	ref := fv.InputRef{
		Owner:     fv.OwnerScope{UserID: scope.UserID, ReportID: scope.ReportID, SessionID: scope.SessionID},
		AttemptID: "stage54-rule-code-attempt", QuestionIndex: 1, DialogueID: 1, AnswerHash: hash,
	}
	entry := stage53Claim(t, answer, ref, 0, answer, ie.ClaimTypeFormula,
		fv.PublicTechnical, fv.PreliminaryLLM{Verdict: fv.PreliminaryUnknown, Severity: fv.SeverityNone, Reason: "待联合证据"})
	entry.Claim.Candidates = fv.CandidateSemantics{Subject: "Attention", Relation: "denominator", Object: "sqrt(d_k)"}
	entry.Claim.Formula = "sqrt(d_k)"
	entry.Claim.ClaimID, err = fv.GenerateClaimID(answer, entry.Claim)
	if err != nil {
		t.Fatal(err)
	}
	extraction := fv.ExtractionEnvelope{
		SchemaVersion: fv.SchemaV1, InputRef: ref, ExtractionVersion: "atomic-extraction/v2",
		Coverage: fv.ExtractionCoverage{Status: fv.DeclaredComplete, Reason: "stage54 rule code"},
		Entries:  []fv.ExtractionEntry{entry},
	}
	routing := fv.RoutingContext{
		Policy: fv.DefaultRoutingPolicy(),
		Topic: fv.TrustedTopicContext{
			SnapshotID: "stage54-rule-topic/v1", SourceRef: "stage54-rule",
			Topic:   fv.TrustedText{Status: fv.Confirmed, Text: "Attention"},
			Variant: fv.TrustedText{Status: fv.Unconfirmed}, Version: fv.TrustedText{Status: fv.Unconfirmed},
			Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}},
		},
		Rules:     fv.RuleCatalogView{SnapshotID: "stage54-rule-catalog/v1", Checks: []fv.RuleApplicability{}},
		Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeAvailable, SnapshotRef: "stage54-rule-public/v1"},
		Budget: fv.BudgetSnapshot{Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1,
			ChargedLLMCalls: 1, RemainingMS: 8000},
		Conflicts: []fv.TrustedConflict{},
	}
	extractionHash, err := fv.ContentHash(answer, extraction)
	if err != nil {
		t.Fatal(err)
	}
	v1Request := fv.VerificationRouteRequest{
		SchemaVersion: fv.RoutingSchemaV1, Extraction: extraction,
		ExtractionContentHash: extractionHash, Context: routing,
	}
	registry := rules.NewRegistry()
	ruleRef := fv.RuleReference{RuleID: "ATT-SDP", RuleVersion: "v1"}
	binding, err := rules.BindAttention(answer, v1Request, entry.Claim.ClaimID, ruleRef)
	if err != nil {
		t.Fatal(err)
	}
	check, err := registry.CheckApplicability(context.Background(), answer, v1Request, binding)
	if err != nil {
		t.Fatal(err)
	}
	checks := []rules.ApplicabilityResult{check}
	routing.Rules, err = registry.Catalog(answer, v1Request, checks)
	if err != nil {
		t.Fatal(err)
	}
	requirements, err := fv.NewVerificationRequirementEnvelope(answer, extraction, []fv.ClaimRequirementDraft{
		{Scope: fv.ClaimScopeMixed, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic, fv.EvidenceDomainPrivate}},
	})
	if err != nil {
		t.Fatal(err)
	}
	build := snapshot.Build()
	request := fact.VerificationRouteRequestV2{
		SchemaVersion: fact.VerificationRouteRequestSchemaV2,
		Extraction:    extraction, Requirements: requirements, Context: routing,
		PrivateProject: fv.PrivateProjectAvailability{Status: fv.ProjectAvailable, Project: fv.TrustedProjectBinding{
			OwnerID: projectScope.OwnerID, ProjectID: projectScope.ProjectID, VersionID: projectScope.VersionID,
			SnapshotBuildID: string(build.BuildID), SnapshotManifestHash: string(build.ManifestHash), Fixture: true,
		}},
	}
	candidates, err := fact.SelectVerificationRoutesV2(context.Background(), answer, request)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates.Candidates) != 1 ||
		!slices.Equal(candidates.Candidates[0].RequiredMethods, []fv.VerificationMethod{fv.MethodRule, fv.MethodCodeRAG}) {
		t.Fatalf("Rule+Code route: %+v", candidates.Candidates)
	}
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, request)
	if err != nil {
		t.Fatal(err)
	}
	ruleExecutor, err := fact.NewRuleExecutor(registry, ledger, checks)
	if err != nil {
		t.Fatal(err)
	}
	model := &stage54JointFixtureModel{}
	result, err := factverification.RunStage54V2(context.Background(), ledger, factverification.Stage54V2Config{
		Stage53V2Config: factverification.Stage53V2Config{
			RequestID: "stage54-rule-code", Answer: answer, QuestionText: "请核验标准 Attention 分母及项目实现。",
			Scope: scope, Rule: ruleExecutor, Code: executors.code,
		},
		Semantic: factverification.Stage54SemanticConfig{Model: model},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Metrics.ActualEvidenceGenerate != 1 || result.Metrics.CorrectClaims != 1 ||
		result.Stage53.Metrics.ReservedPublicSelectCalls != 0 ||
		result.Stage53.Metrics.ReservedCodeSelectCalls != 1 ||
		len(result.Envelope.Claims[0].MethodResults) != 2 {
		t.Fatalf("Rule+Code fusion: %+v", result)
	}
}

func TestStage54PureRuleFullEntry(t *testing.T) {
	executors := newStage53RealExecutors(t, []byte("package unrelated\n"))
	for _, tc := range []struct {
		name               string
		answer             string
		ruleFailure        bool
		missingPublication bool
		verdict            ie.Verdict
		status             fv.FinalizationStatus
		severity           ie.Severity
		legacyOK           bool
	}{
		{
			name: "supports", answer: "标准Attention的分母为sqrt(d_k)。",
			verdict: ie.VerdictCorrect, status: fv.Finalized, severity: ie.SeverityNone, legacyOK: true,
		},
		{
			name: "refutes", answer: "标准Attention的分母为d_k。",
			verdict: ie.VerdictIncorrect, status: fv.Finalized, severity: ie.SeverityE2, legacyOK: true,
		},
		{
			name: "execute_failed", answer: "标准Attention的分母为sqrt(d_k)。",
			ruleFailure: true, verdict: ie.VerdictUnknown, status: fv.FinalizationFailed, severity: ie.SeverityNone,
		},
		{
			name: "publication_missing", answer: "标准Attention的分母为sqrt(d_k)。",
			missingPublication: true, verdict: ie.VerdictUnknown, status: fv.FinalizationFailed, severity: ie.SeverityNone,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request, scope, registry, checks := stage54AttentionRuleRequest(
				t, executors, tc.answer, 20+uint64(len(tc.name)), "stage54-pure-rule-"+tc.name,
			)
			ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), tc.answer, request)
			if err != nil {
				t.Fatal(err)
			}
			var ruleExecutor factverification.Stage53RuleExecutor
			if tc.ruleFailure || tc.missingPublication {
				ruleExecutor = stage54RuleFailure{ledger: ledger, missingPublication: tc.missingPublication}
			} else {
				ruleExecutor, err = fact.NewRuleExecutor(registry, ledger, checks)
				if err != nil {
					t.Fatal(err)
				}
			}
			model := &stage54JointFixtureModel{}
			result, err := factverification.RunStage54V2(context.Background(), ledger, factverification.Stage54V2Config{
				Stage53V2Config: factverification.Stage53V2Config{
					RequestID: "stage54-pure-rule-" + tc.name, Answer: tc.answer,
					QuestionText: "请核验标准 Attention 分母。", Scope: scope, Rule: ruleExecutor,
				},
				Semantic: factverification.Stage54SemanticConfig{Model: model},
			})
			if err != nil {
				t.Fatal(err)
			}
			if model.generates.Load() != 0 || result.Metrics.ActualEvidenceGenerate != 0 ||
				result.Stage53.Metrics.ReservedEvidenceBatches != 0 ||
				result.Stage53.Metrics.ReservedEvidenceLLMCalls != 0 ||
				result.Stage53.Metrics.ReservedPublicSelectCalls != 0 ||
				result.Stage53.Metrics.ReservedCodeSelectCalls != 0 ||
				len(result.Envelope.BatchResults) != 0 {
				t.Fatalf("pure Rule used evidence batch/model: %+v %+v", result.Metrics, result.Stage53.Metrics)
			}
			claim := result.Envelope.Claims[0]
			if claim.FinalVerdict != tc.verdict || claim.FinalizationStatus != tc.status || claim.Severity != tc.severity {
				t.Fatalf("pure Rule result: %+v", claim)
			}
			if err := result.Envelope.Validate(tc.answer); err != nil {
				t.Fatal("pure Rule envelope rejected", err)
			}
			_, projectionErr := fact.ProjectLegacyV2(result.Envelope, tc.answer)
			if (projectionErr == nil) != tc.legacyOK {
				t.Fatalf("pure Rule legacy projection: %v", projectionErr)
			}
			raw, _ := json.Marshal(result.Envelope)
			t.Logf("STAGE54_PURE_RULE_%s=%s", tc.name, raw)
		})
	}
}

func TestStage54PostModelRecheckFailureDoesNotPublish(t *testing.T) {
	executors := newStage54RedisExecutors(t)
	answer, request, scope := stage54ThreeClaimRequest(t, executors)
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, request)
	if err != nil {
		t.Fatal(err)
	}
	publicExecutor, err := fact.NewRAGExecutor(context.Background(), ledger, executors.public.config(scope.UserID))
	if err != nil {
		t.Fatal(err)
	}
	model := &stage54JointFixtureModel{afterGenerate: func() {
		executors.public.approval.revoked = true
	}}
	result, err := factverification.RunStage54V2(context.Background(), ledger, factverification.Stage54V2Config{
		Stage53V2Config: factverification.Stage53V2Config{
			RequestID: "stage54-post-recheck", Answer: answer, QuestionText: "请核验 Redis 公共与项目事实。",
			Scope: scope, Public: publicExecutor, Code: executors.code,
		},
		Semantic: factverification.Stage54SemanticConfig{Model: model},
	})
	if err != nil {
		t.Fatal(err)
	}
	if model.generates.Load() != 1 || result.Metrics.ActualEvidenceGenerate != 1 ||
		len(result.Envelope.BatchResults) != 0 {
		t.Fatal("post-model recheck failure published result", result.Metrics, result.Envelope.BatchResults)
	}
	for _, claim := range result.Envelope.Claims {
		if claim.FinalizationStatus != fv.FinalizationFailed || claim.FinalVerdict != ie.VerdictUnknown {
			t.Fatal("post-model recheck did not fail claim", claim)
		}
	}
}

func TestStage54EnvelopeTamperRejected(t *testing.T) {
	executors := newStage54RedisExecutors(t)
	answer, request, scope := stage54ThreeClaimRequest(t, executors)
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, request)
	if err != nil {
		t.Fatal(err)
	}
	publicExecutor, err := fact.NewRAGExecutor(context.Background(), ledger, executors.public.config(scope.UserID))
	if err != nil {
		t.Fatal(err)
	}
	result, err := factverification.RunStage54V2(context.Background(), ledger, factverification.Stage54V2Config{
		Stage53V2Config: factverification.Stage53V2Config{
			RequestID: "stage54-tamper", Answer: answer, QuestionText: "请核验 Redis 公共与项目事实。",
			Scope: scope, Public: publicExecutor, Code: executors.code,
		},
		Semantic: factverification.Stage54SemanticConfig{Model: &stage54JointFixtureModel{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := result.Envelope.Validate(answer); err != nil {
		t.Fatal("valid envelope rejected", err)
	}
	clone := func() fact.VerificationEnvelopeV2 {
		encoded, err := json.Marshal(result.Envelope)
		if err != nil {
			t.Fatal(err)
		}
		var out fact.VerificationEnvelopeV2
		if err := json.Unmarshal(encoded, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, tc := range []struct {
		name   string
		mutate func(*fact.VerificationEnvelopeV2)
	}{
		{"plan_domains", func(e *fact.VerificationEnvelopeV2) {
			e.Claims[0].RequiredDomains = append(e.Claims[0].RequiredDomains, fv.EvidenceDomain("forged"))
		}},
		{"method_status", func(e *fact.VerificationEnvelopeV2) {
			e.Claims[0].MethodResults[0].ExecutionStatus = "failed"
		}},
		{"citation_index", func(e *fact.VerificationEnvelopeV2) {
			e.Claims[0].CitationIDs = []string{"forged"}
		}},
		{"public_locator", func(e *fact.VerificationEnvelopeV2) {
			e.Claims[2].Semantic.DomainResults[0].Citations[0].GenerationID = ""
		}},
		{"private_locator", func(e *fact.VerificationEnvelopeV2) {
			e.Claims[0].Semantic.DomainResults[0].Citations[0].ContentHash = ""
		}},
		{"task_state", func(e *fact.VerificationEnvelopeV2) {
			e.Tasks[len(e.Tasks)-1].State = fact.VerificationFailed
		}},
		{"second_generate", func(e *fact.VerificationEnvelopeV2) {
			e.BatchResults[0].GenerateCalls = 2
		}},
		{"semantic_publication", func(e *fact.VerificationEnvelopeV2) {
			e.BatchResults[0].Results[0].OverallReason = "forged publication"
		}},
		{"unknown_with_severity", func(e *fact.VerificationEnvelopeV2) {
			e.Claims[0].FinalVerdict = ie.VerdictUnknown
			e.Claims[0].Severity = ie.SeverityE1
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			envelope := clone()
			tc.mutate(&envelope)
			if err := envelope.Validate(answer); err == nil {
				t.Fatal("tampered envelope accepted")
			}
		})
	}
}
