package factverification

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	fact "ai-eino-interview-agent/chatApp/agent_service/fact"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	d "ai-eino-interview-agent/internal/domain/coderag"
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	p "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
)

func stage53CodeFixture(t *testing.T, claimScope fv.ClaimScope) stage52Fixture {
	t.Helper()
	fixture := stage52FixtureFor(t, claimScope)
	fixture.basis.err = repo.ErrNotFound
	fixture.rag.retrieve = func(q d.CodeSearchRequest) (rag.EvidenceResult, error) {
		return stage52EvidenceResult(q, fixture.build, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation}), nil
	}
	return fixture
}

func TestStage53DispatcherCodeRAGAndBatchPreparation(t *testing.T) {
	fixture := stage53CodeFixture(t, fv.ClaimScopePrivate)
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), fixture.request.Answer, fixture.request.RouteRequest)
	if err != nil {
		t.Fatal(err)
	}
	result, err := RunStage53V2(context.Background(), ledger, Stage53V2Config{
		RequestID: "stage53-code", Answer: fixture.request.Answer,
		QuestionText: fixture.request.QuestionText, Scope: fixture.request.Scope,
		Code: executor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Metrics.ReservedCodeSelectCalls != 1 || result.Metrics.ActualCodeRAGAttempts != 1 ||
		result.Metrics.ActualCodeLogicalRetrievals != 1 || result.Metrics.ActualEvidenceGenerate != 0 ||
		result.Metrics.EvidenceInputsPrepared != 1 || result.Metrics.FailedTasks != 0 {
		t.Fatal("code/batch metrics", result.Metrics)
	}
	if len(result.Batches) != 1 || result.Batches[0].Status != Stage53BatchReady ||
		!result.Batches[0].Complete || len(result.Batches[0].Claims) != 1 ||
		result.Batches[0].Claims[0].ClaimID != fixture.request.ClaimID ||
		len(result.Batches[0].Claims[0].Signals) != 1 ||
		result.Batches[0].Claims[0].Signals[0].Method != fv.MethodCodeRAG ||
		len(result.Batches[0].Claims[0].Signals[0].Private) != 1 {
		t.Fatal("batch input preparation", result.Batches)
	}
	if len(result.Tasks) != 2 || result.Tasks[0].State != fact.VerificationSucceeded ||
		result.Tasks[1].State != fact.VerificationSucceeded {
		t.Fatal("task terminal states", result.Tasks)
	}
}

func TestStage53DispatcherCodeFailureRetainsChargesAndGap(t *testing.T) {
	fixture := stage53CodeFixture(t, fv.ClaimScopePrivate)
	fixture.rag.retrieve = func(d.CodeSearchRequest) (rag.EvidenceResult, error) {
		return rag.EvidenceResult{
			HybridMetrics: rag.HybridMetrics{LogicalCalls: 1, EmbeddingCalls: 1, SearchCalls: 1},
		}, errors.New("synthetic retrieval failure")
	}
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), fixture.request.Answer, fixture.request.RouteRequest)
	if err != nil {
		t.Fatal(err)
	}
	result, err := RunStage53V2(context.Background(), ledger, Stage53V2Config{
		RequestID: "stage53-code-fail", Answer: fixture.request.Answer,
		QuestionText: fixture.request.QuestionText, Scope: fixture.request.Scope,
		Code: executor,
	})
	if err != nil {
		t.Fatal(err)
	}
	budget, revision := ledger.SnapshotV2()
	if revision != 1 || len(budget.Facts) != 1 || budget.Facts[0].SelectCalls != 1 ||
		budget.ChargedEvidenceBatches != 1 || budget.ChargedLLMCalls != 2 {
		t.Fatal("failure refunded reservation", budget, revision)
	}
	if result.Tasks[0].State != fact.VerificationFailed || result.Tasks[0].Error == "" ||
		result.Metrics.ActualCodeLogicalRetrievals != 1 ||
		result.Metrics.CodeEmbeddingCalls != 1 || result.Metrics.CodeMilvusSearchCalls != 1 ||
		len(result.Batches) != 1 || result.Batches[0].Status != Stage53BatchFailed ||
		!slices.Contains(result.Batches[0].Gaps, fixture.request.ClaimID+":failed") ||
		result.Metrics.ActualEvidenceGenerate != 0 {
		t.Fatal("failed code result was promoted", result)
	}
}

type stage53PublicFake struct {
	ledger     *fact.VerificationBudgetLedger
	published  map[string]fact.SelectExecutionResult
	fail       error
	failClaims map[string]bool
}

func (f *stage53PublicFake) ExecuteSelect(ctx context.Context, requestID, taskID string) (fact.SelectExecutionResult, error) {
	reservation, err := f.ledger.Reservation(requestID)
	if err != nil {
		return fact.SelectExecutionResult{}, err
	}
	task, err := f.ledger.Task(reservation.ID, taskID)
	if err != nil || task.Method != fv.MethodRAG || task.EvidenceDomain != fv.EvidenceDomainPublic {
		return fact.SelectExecutionResult{}, fact.ErrVerificationTask
	}
	out := fact.SelectExecutionResult{
		ReservationID: reservation.ID, TaskID: task.ID, ClaimID: task.ClaimID,
		Reason: "evidence", EmbeddingCalls: 1, SearchCalls: 1, LogicalSelectCalls: 1,
		Payload: &fact.RAGSelectPayload{
			Evidence: []fact.RAGEvidence{{
				CitationID: "public_cite", ClaimID: task.ClaimID,
				Evidence: domain.Evidence{},
			}},
			Reason: "evidence",
		},
	}
	runErr := f.fail
	if f.failClaims[task.ClaimID] {
		runErr = errors.New("synthetic claim failure")
	}
	if err := f.ledger.RunReserved(ctx, reservation.ID, task.ID, func(context.Context) error { return runErr }); err != nil {
		return out, err
	}
	finished, err := f.ledger.Task(reservation.ID, task.ID)
	if err != nil {
		return out, err
	}
	out.State = finished.State
	f.published[task.ID] = out
	return out, nil
}

func (f *stage53PublicFake) PublishedSelect(requestID, taskID string) (fact.SelectExecutionResult, bool, error) {
	reservation, err := f.ledger.Reservation(requestID)
	if err != nil {
		return fact.SelectExecutionResult{}, false, err
	}
	task, err := f.ledger.Task(reservation.ID, taskID)
	if err != nil {
		return fact.SelectExecutionResult{}, false, err
	}
	out, ok := f.published[task.ID]
	return out, ok, nil
}

func runStage53MixedWithFailures(t *testing.T, publicFail, privateFail bool) Stage53V2Result {
	t.Helper()
	fixture := stage53CodeFixture(t, fv.ClaimScopeMixed)
	if privateFail {
		fixture.rag.retrieve = func(d.CodeSearchRequest) (rag.EvidenceResult, error) {
			return rag.EvidenceResult{}, errors.New("synthetic private failure")
		}
	}
	code, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), fixture.request.Answer, fixture.request.RouteRequest)
	if err != nil {
		t.Fatal(err)
	}
	public := &stage53PublicFake{ledger: ledger, published: map[string]fact.SelectExecutionResult{}}
	if publicFail {
		public.fail = errors.New("synthetic public failure")
	}
	result, err := RunStage53V2(context.Background(), ledger, Stage53V2Config{
		RequestID: "stage53-mixed-failure", Answer: fixture.request.Answer,
		QuestionText: fixture.request.QuestionText, Scope: fixture.request.Scope,
		Public: public, Code: code,
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestStage53DispatcherMixedPartialDomainFailures(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		publicFail, codeFail bool
	}{
		{"public_success_private_failure", false, true},
		{"private_success_public_failure", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := runStage53MixedWithFailures(t, tc.publicFail, tc.codeFail)
			if len(result.Batches) != 1 || result.Batches[0].Status != Stage53BatchPartial ||
				result.Batches[0].Complete || len(result.Batches[0].Claims) != 1 ||
				result.Batches[0].Claims[0].Complete {
				t.Fatal("partial mixed batch", result.Batches)
			}
			if result.Metrics.ActualEvidenceGenerate != 0 || result.Metrics.FailedTasks != 1 {
				t.Fatal("partial mixed counters", result.Metrics)
			}
		})
	}
}

func TestStage53DispatcherMixedClaimUsesTwoTasksOneBatchSlot(t *testing.T) {
	fixture := stage53CodeFixture(t, fv.ClaimScopeMixed)
	code, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), fixture.request.Answer, fixture.request.RouteRequest)
	if err != nil {
		t.Fatal(err)
	}
	public := &stage53PublicFake{ledger: ledger, published: map[string]fact.SelectExecutionResult{}}
	result, err := RunStage53V2(context.Background(), ledger, Stage53V2Config{
		RequestID: "stage53-mixed", Answer: fixture.request.Answer,
		QuestionText: fixture.request.QuestionText, Scope: fixture.request.Scope,
		Public: public, Code: code,
	})
	if err != nil {
		t.Fatal(err)
	}
	budget, revision := ledger.SnapshotV2()
	if revision != 1 || len(budget.Facts) != 1 || budget.Facts[0].SelectCalls != 2 ||
		budget.Facts[0].RuleCalls != 0 || budget.ChargedEvidenceBatches != 1 {
		t.Fatal("mixed shared reservation", budget, revision)
	}
	if result.Metrics.ChargedFactUnits != 1 || result.Metrics.ReservedSelectCalls != 2 ||
		result.Metrics.ReservedPublicSelectCalls != 1 || result.Metrics.ReservedCodeSelectCalls != 1 ||
		result.Metrics.PublicEmbeddingCalls != 1 || result.Metrics.CodeEmbeddingCalls != 1 ||
		result.Metrics.ActualEvidenceGenerate != 0 {
		t.Fatal("mixed cost separation", result.Metrics)
	}
	if len(result.Batches) != 1 || len(result.Batches[0].Claims) != 1 ||
		len(result.Batches[0].Claims[0].Signals) != 2 ||
		result.Batches[0].Status != Stage53BatchReady {
		t.Fatal("mixed batch cardinality", result.Batches)
	}
	methods := []fv.VerificationMethod{
		result.Batches[0].Claims[0].Signals[0].Method,
		result.Batches[0].Claims[0].Signals[1].Method,
	}
	if !slices.Contains(methods, fv.MethodRAG) || !slices.Contains(methods, fv.MethodCodeRAG) {
		t.Fatal("mixed batch domains", methods)
	}
}

func TestStage53DispatcherQuestionBasisReuseKeepsReservedSelect(t *testing.T) {
	fixture := stage53CodeFixture(t, fv.ClaimScopePrivate)
	fixture.basis.err = nil
	fixture.basis.basis = stage52QuestionBasis(
		t, fixture.request.Scope, fixture.scope, fixture.build, fixture.request.QuestionText,
		fixture.request.RouteRequest.Extraction.Entries[0].Claim.ClaimText,
		fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation},
	)
	fixture.rag.retrieve = func(d.CodeSearchRequest) (rag.EvidenceResult, error) {
		return rag.EvidenceResult{}, errors.New("reuse unexpectedly searched")
	}
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), fixture.request.Answer, fixture.request.RouteRequest)
	if err != nil {
		t.Fatal(err)
	}
	result, err := RunStage53V2(context.Background(), ledger, Stage53V2Config{
		RequestID: "stage53-reuse", Answer: fixture.request.Answer,
		QuestionText: fixture.request.QuestionText, Scope: fixture.request.Scope, Code: executor,
	})
	if err != nil {
		t.Fatal(err)
	}
	budget, _ := ledger.SnapshotV2()
	if len(budget.Facts) != 1 || budget.Facts[0].SelectCalls != 1 {
		t.Fatal("reuse refunded or omitted reserved Select", budget)
	}
	if result.Metrics.ReservedCodeSelectCalls != 1 || result.Metrics.ActualCodeRAGAttempts != 1 ||
		result.Metrics.ActualCodeLogicalRetrievals != 0 || result.Metrics.CodeEmbeddingCalls != 0 ||
		result.Metrics.CodeMilvusSearchCalls != 0 || result.Metrics.QuestionBasisReadCalls != 1 ||
		result.Metrics.PublicationCheckCalls != 1 || result.Metrics.ReusedEvidenceCount == 0 ||
		result.Metrics.BasisSourceReadbackCalls != 1 || result.Metrics.CodeSourceReadbackCalls != 1 ||
		result.Metrics.CodeReusedEvidenceReadSuccesses != 1 ||
		result.Metrics.CodeFinalReusedEvidenceCount == 0 ||
		fixture.rag.calls != 0 {
		t.Fatal("QuestionBasis reuse cost boundary", result.Metrics, fixture.rag.calls)
	}
}

func TestStage53DispatcherTokensRestrictedNeverEntersBatch(t *testing.T) {
	fixture := stage53CodeFixture(t, fv.ClaimScopePrivate)
	fixture.rag.retrieve = func(q d.CodeSearchRequest) (rag.EvidenceResult, error) {
		return rag.EvidenceResult{CodeEvidenceBundle: d.CodeEvidenceBundle{
			EvidencePayload: d.EvidencePayload{
				QueryID: q.QueryID, Purpose: q.Purpose, Claim: q.Claim, Snapshot: fixture.build,
				Evidence: []d.CodeEvidence{}, Coverage: d.EvidenceCoverage{},
			},
			Status: d.NoMatch, Tokens: d.EvidenceTokens{State: d.TokensUnknown},
		}, HybridMetrics: rag.HybridMetrics{LogicalCalls: 1, EmbeddingCalls: 1, SearchCalls: 1}}, nil
	}
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{
		TokenLimit: 1, CountTokens: func(context.Context, []byte) (int, error) { return 2, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), fixture.request.Answer, fixture.request.RouteRequest)
	if err != nil {
		t.Fatal(err)
	}
	result, err := RunStage53V2(context.Background(), ledger, Stage53V2Config{
		RequestID: "stage53-restricted", Answer: fixture.request.Answer,
		QuestionText: fixture.request.QuestionText, Scope: fixture.request.Scope, Code: executor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Batches) != 1 || result.Batches[0].Status != Stage53BatchPartial ||
		len(result.Batches[0].Claims) != 1 || len(result.Batches[0].Claims[0].Signals) != 1 {
		t.Fatal("restricted batch shape", result.Batches)
	}
	signal := result.Batches[0].Claims[0].Signals[0]
	if signal.Status != "tokens_restricted" || len(signal.Private) != 0 ||
		signal.TokenState != d.TokensRestricted ||
		!slices.Contains(signal.Gaps, "tokens_restricted") ||
		result.Metrics.ActualEvidenceGenerate != 0 {
		t.Fatal("TokensRestricted leaked into model input", signal, result.Metrics)
	}
}

type stage53CancelCode struct {
	cancel context.CancelFunc
}

func (c *stage53CancelCode) Run(context.Context, CodeRAGVerificationRequest) (CodeRAGVerificationResult, error) {
	c.cancel()
	return CodeRAGVerificationResult{}, context.Canceled
}

func TestStage53DispatcherCancellationKeepsReservation(t *testing.T) {
	fixture := stage53CodeFixture(t, fv.ClaimScopePrivate)
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), fixture.request.Answer, fixture.request.RouteRequest)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	result, err := RunStage53V2(ctx, ledger, Stage53V2Config{
		RequestID: "stage53-cancel", Answer: fixture.request.Answer,
		QuestionText: fixture.request.QuestionText, Scope: fixture.request.Scope,
		Code: &stage53CancelCode{cancel: cancel},
	})
	if err != nil {
		t.Fatal(err)
	}
	budget, revision := ledger.SnapshotV2()
	if revision != 1 || len(budget.Facts) != 1 || budget.Facts[0].SelectCalls != 1 ||
		budget.ChargedEvidenceBatches != 1 || budget.ChargedLLMCalls != 2 {
		t.Fatal("cancellation refunded reservation", budget, revision)
	}
	if len(result.Tasks) != 2 || result.Tasks[0].State != fact.VerificationCanceled ||
		result.Tasks[0].Error != "context" || result.Tasks[1].State != fact.VerificationReserved ||
		len(result.Batches) != 0 || result.Metrics.ActualEvidenceGenerate != 0 {
		t.Fatal("canceled task promoted", result)
	}
}

func stage53PublicClaimsFixture(t *testing.T, texts ...string) (string, fact.VerificationRouteRequestV2) {
	t.Helper()
	answer := strings.Join(texts, "")
	scope := ip.Scope{UserID: 1, ReportID: 2, SessionID: "stage53-multi"}
	hash, err := fv.AnswerHash(answer)
	if err != nil {
		t.Fatal(err)
	}
	ref := fv.InputRef{
		Owner:     fv.OwnerScope{UserID: scope.UserID, ReportID: scope.ReportID, SessionID: scope.SessionID},
		AttemptID: "stage53-multi-attempt", QuestionIndex: 1, DialogueID: 1, AnswerHash: hash,
	}
	entries := make([]fv.ExtractionEntry, 0, len(texts))
	offset := 0
	for i, text := range texts {
		claim := fv.AtomicClaim{
			Ordinal: i, InputRef: ref,
			QuoteSpans:  []fv.QuoteSpan{{Start: offset, End: offset + len(text)}},
			LegacyQuote: text, ClaimText: text, ClaimType: ie.ClaimTypePrinciple,
			Candidates: fv.CandidateSemantics{Subject: "Redis", Relation: "behavior", Object: "cache"},
			Negation:   fv.Affirmed, Conditions: fv.Conditions{Status: fv.NotExpressed, Texts: []string{}},
			VersionContext: fv.VersionContext{Status: fv.NotExpressed, Text: ""},
			SpeechAct:      fv.Assertion, PublicCheckability: fv.PublicTechnical,
			Criticality: fv.Core, ExtractionVersion: "atomic-extraction/v2",
		}
		claim.ClaimID, err = fv.GenerateClaimID(answer, claim)
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, fv.ExtractionEntry{
			Claim: claim,
			Preliminary: fv.PreliminaryLLM{
				Verdict: fv.ProvisionalCorrect, Severity: fv.SeverityNone, Reason: "公共技术事实",
			},
		})
		offset += len(text)
	}
	extraction := fv.ExtractionEnvelope{
		SchemaVersion: fv.SchemaV1, InputRef: ref, ExtractionVersion: "atomic-extraction/v2",
		Coverage: fv.ExtractionCoverage{Status: fv.DeclaredComplete, Reason: "multi claim"},
		Entries:  entries,
	}
	drafts := make([]fv.ClaimRequirementDraft, len(entries))
	for i := range drafts {
		drafts[i] = fv.ClaimRequirementDraft{
			Scope: fv.ClaimScopePublic, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic},
		}
	}
	requirements, err := fv.NewVerificationRequirementEnvelope(answer, extraction, drafts)
	if err != nil {
		t.Fatal(err)
	}
	req := fact.VerificationRouteRequestV2{
		SchemaVersion: fact.VerificationRouteRequestSchemaV2,
		Extraction:    extraction, Requirements: requirements,
		Context: fv.RoutingContext{
			Policy: fv.DefaultRoutingPolicy(),
			Topic: fv.TrustedTopicContext{
				SnapshotID: "stage53-multi-topic/v1", SourceRef: "stage53-multi",
				Topic:   fv.TrustedText{Status: fv.Confirmed, Text: "Redis"},
				Variant: fv.TrustedText{Status: fv.Unconfirmed}, Version: fv.TrustedText{Status: fv.Unconfirmed},
				Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}},
			},
			Rules:     fv.RuleCatalogView{SnapshotID: "stage53-multi-rules/v1", Checks: []fv.RuleApplicability{}},
			Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeAvailable, SnapshotRef: "stage53-public/v1"},
			Budget: fv.BudgetSnapshot{
				Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1, ChargedLLMCalls: 1, RemainingMS: 8000,
			},
			Conflicts: []fv.TrustedConflict{},
		},
		PrivateProject: fv.PrivateProjectAvailability{Status: fv.ProjectUnbound},
	}
	if err := req.Validate(answer); err != nil {
		t.Fatal(err)
	}
	return answer, req
}

func runStage53PublicClaims(t *testing.T, texts ...string) Stage53V2Result {
	t.Helper()
	answer, req := stage53PublicClaimsFixture(t, texts...)
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	public := &stage53PublicFake{
		ledger: ledger, published: map[string]fact.SelectExecutionResult{},
		failClaims: map[string]bool{},
	}
	result, err := RunStage53V2(context.Background(), ledger, Stage53V2Config{
		RequestID: "stage53-multi-public", Answer: answer,
		QuestionText: "请核验 Redis 技术事实。", Scope: ip.Scope{
			UserID: req.Extraction.InputRef.Owner.UserID, ReportID: req.Extraction.InputRef.Owner.ReportID,
			SessionID: req.Extraction.InputRef.Owner.SessionID,
		},
		Public: public,
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestStage53FixP2MultiClaimBatchPreparation(t *testing.T) {
	result := runStage53PublicClaims(t,
		"Redis 键可配置过期时间。",
		"Redis 使用缓存提高读取效率。",
	)
	if len(result.Batches) != 1 || result.Batches[0].Status != Stage53BatchReady ||
		len(result.Batches[0].Claims) != 2 || len(result.Batches[0].TaskIDs) != 2 ||
		!result.Batches[0].Complete {
		t.Fatal("two-claim batch was not prepared", result.Batches)
	}
	for _, claim := range result.Batches[0].Claims {
		if len(claim.Signals) != 1 || claim.Signals[0].ClaimID != claim.ClaimID {
			t.Fatal("cross-claim dependency leaked", claim)
		}
	}
}

func TestStage53FixP2ReadyAndFailedClaimsRemainPartial(t *testing.T) {
	answer, req := stage53PublicClaimsFixture(t,
		"Redis 键可配置过期时间。",
		"Redis 使用缓存提高读取效率。",
	)
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	failedClaim := req.Extraction.Entries[1].Claim.ClaimID
	public := &stage53PublicFake{
		ledger: ledger, published: map[string]fact.SelectExecutionResult{},
		failClaims: map[string]bool{failedClaim: true},
	}
	result, err := RunStage53V2(context.Background(), ledger, Stage53V2Config{
		RequestID: "stage53-ready-failed", Answer: answer, QuestionText: "请核验 Redis 技术事实。",
		Scope: ip.Scope{UserID: 1, ReportID: 2, SessionID: "stage53-multi"}, Public: public,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Batches) != 1 || result.Batches[0].Status != Stage53BatchPartial ||
		result.Batches[0].Complete || len(result.Batches[0].Claims) != 2 {
		t.Fatal("ready+failed batch status", result.Batches)
	}
	ready, failed := 0, 0
	for _, claim := range result.Batches[0].Claims {
		switch claim.Status {
		case "ready":
			ready++
			if len(claim.Signals) != 1 || !claim.Signals[0].Published || len(claim.Signals[0].Public) == 0 {
				t.Fatal("ready claim evidence was dropped", claim)
			}
		case "failed":
			failed++
		default:
			t.Fatal("unexpected claim status", claim.Status)
		}
	}
	if ready != 1 || failed != 1 {
		t.Fatal("mixed ready/failed preservation", ready, failed)
	}
}

func TestStage53FixP2BatchDependencyValidation(t *testing.T) {
	answer, req := stage53PublicClaimsFixture(t,
		"Redis 键可配置过期时间。",
		"Redis 使用缓存提高读取效率。",
	)
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	public := &stage53PublicFake{
		ledger: ledger, published: map[string]fact.SelectExecutionResult{},
		failClaims: map[string]bool{},
	}
	result, err := RunStage53V2(context.Background(), ledger, Stage53V2Config{
		RequestID: "stage53-dependency", Answer: answer, QuestionText: "请核验 Redis 技术事实。",
		Scope: ip.Scope{UserID: 1, ReportID: 2, SessionID: "stage53-multi"}, Public: public,
	})
	if err != nil {
		t.Fatal(err)
	}
	var batchTask fact.VerificationTask
	for _, task := range result.Reservation.Tasks {
		if task.Kind == fact.VerificationEvidenceTask {
			batchTask = task
			break
		}
	}
	config := Stage53V2Config{Public: public}
	if _, err := buildStage53BatchInput(context.Background(), ledger, result.Reservation, batchTask, config, result.Plan, nil); err != nil {
		t.Fatal("valid multi-claim dependencies rejected", err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*fact.VerificationTask)
		want   error
	}{
		{"missing", func(task *fact.VerificationTask) {
			task.DependsOn = task.DependsOn[:len(task.DependsOn)-1]
		}, fact.ErrVerificationDependency},
		{"duplicate", func(task *fact.VerificationTask) {
			task.DependsOn = append(task.DependsOn, task.DependsOn[0])
		}, fact.ErrVerificationBinding},
		{"foreign", func(task *fact.VerificationTask) {
			task.DependsOn[0] = "foreign-task"
		}, fact.ErrVerificationBinding},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := batchTask
			task.DependsOn = slices.Clone(batchTask.DependsOn)
			tc.mutate(&task)
			if _, err := buildStage53BatchInput(context.Background(), ledger, result.Reservation, task, config, result.Plan, nil); !errors.Is(err, tc.want) {
				t.Fatalf("dependency %s error: %v", tc.name, err)
			}
		})
	}
}

func TestStage53FixP3PublicFailureRetainsLogicalRetrieval(t *testing.T) {
	answer, req := stage53PublicClaimsFixture(t, "Redis 键可配置过期时间。")
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	public := &stage53PublicFake{
		ledger: ledger, published: map[string]fact.SelectExecutionResult{},
		fail:       errors.New("synthetic selector failure"),
		failClaims: map[string]bool{},
	}
	result, err := RunStage53V2(context.Background(), ledger, Stage53V2Config{
		RequestID: "stage53-public-failure", Answer: answer, QuestionText: "请核验 Redis 技术事实。",
		Scope: ip.Scope{UserID: 1, ReportID: 2, SessionID: "stage53-multi"}, Public: public,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Metrics.ActualPublicSelectAttempts != 1 ||
		result.Metrics.ActualPublicLogicalRetrievals != 1 ||
		result.Metrics.PublicEmbeddingCalls != 1 || result.Metrics.PublicMilvusSearchCalls != 1 {
		t.Fatal("failed public Selector attempt was not counted", result.Metrics)
	}
}

type stage53CorruptCode struct {
	inner Stage53CodeExecutor
}

func (c *stage53CorruptCode) Run(ctx context.Context, req CodeRAGVerificationRequest) (CodeRAGVerificationResult, error) {
	out, err := c.inner.Run(ctx, req)
	out.ClaimID = "claim_" + strings.Repeat("0", 64)
	out.Snapshot = p.IndexBuild{}
	return out, err
}

func TestStage53FixP3CodeBindingFailureMarksTaskFailed(t *testing.T) {
	fixture := stage53CodeFixture(t, fv.ClaimScopePrivate)
	inner, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), fixture.request.Answer, fixture.request.RouteRequest)
	if err != nil {
		t.Fatal(err)
	}
	result, err := RunStage53V2(context.Background(), ledger, Stage53V2Config{
		RequestID: "stage53-corrupt", Answer: fixture.request.Answer,
		QuestionText: fixture.request.QuestionText, Scope: fixture.request.Scope,
		Code: &stage53CorruptCode{inner: inner},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Tasks) == 0 || result.Tasks[0].State != fact.VerificationFailed ||
		result.Tasks[0].Published || result.Metrics.PublishedPrivateEvidence != 0 ||
		result.Metrics.FinalEvidenceCount != 0 {
		t.Fatal("invalid Code result was published", result)
	}
}

type stage53LateCancelCode struct {
	cancel context.CancelFunc
}

func (c *stage53LateCancelCode) Run(_ context.Context, req CodeRAGVerificationRequest) (CodeRAGVerificationResult, error) {
	c.cancel()
	project := req.RouteRequest.PrivateProject.Project
	return CodeRAGVerificationResult{
		Protocol: CodeRAGVerificationProtocol, ClaimID: req.ClaimID, Method: fv.MethodCodeRAG,
		InputRef:               req.RouteRequest.Extraction.InputRef,
		ExtractionContentHash:  req.RouteRequest.Requirements.ExtractionContentHash,
		RequirementContentHash: req.RouteRequest.Requirements.ContentHash,
		Scope:                  p.Scope{OwnerID: project.OwnerID, ProjectID: project.ProjectID, VersionID: project.VersionID},
		Snapshot: p.IndexBuild{
			Scope:   p.Scope{OwnerID: project.OwnerID, ProjectID: project.ProjectID, VersionID: project.VersionID},
			BuildID: p.Hash(project.SnapshotBuildID), ManifestHash: p.Hash(project.SnapshotManifestHash),
			Target: p.IndexTarget{Name: "stage53-late", Fixture: true},
		},
		Status: d.Found,
		Evidence: []ClaimCodeEvidence{{
			Evidence: d.CodeEvidence{EvidenceID: "late-evidence", Source: "temporary"},
		}},
		Metrics: CodeRAGExecutionMetrics{
			LogicalCodeRAGCalls: 1, EmbeddingCalls: 1, MilvusSearchCalls: 1,
			FinalEvidenceCount: 1, SourceBytes: 9, ContextBytes: 20, Tokenizer: d.TokensUnknown,
		},
	}, nil
}

func TestStage53FixP3LateCancellationKeepsCostsWithoutPublishing(t *testing.T) {
	fixture := stage53CodeFixture(t, fv.ClaimScopePrivate)
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), fixture.request.Answer, fixture.request.RouteRequest)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	result, err := RunStage53V2(ctx, ledger, Stage53V2Config{
		RequestID: "stage53-late-cancel", Answer: fixture.request.Answer,
		QuestionText: fixture.request.QuestionText, Scope: fixture.request.Scope,
		Code: &stage53LateCancelCode{cancel: cancel},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Tasks) == 0 || result.Tasks[0].State != fact.VerificationCanceled ||
		result.Metrics.ActualCodeLogicalRetrievals != 1 || result.Metrics.CodeEmbeddingCalls != 1 ||
		result.Metrics.CodeMilvusSearchCalls != 1 || result.Metrics.PublishedPrivateEvidence != 0 ||
		result.Metrics.FinalEvidenceCount != 0 || result.Metrics.SourceBytes != 0 ||
		result.Metrics.ContextBytes != 0 || len(result.Batches) != 0 {
		t.Fatal("late canceled result was published or costs were lost", result)
	}
}
