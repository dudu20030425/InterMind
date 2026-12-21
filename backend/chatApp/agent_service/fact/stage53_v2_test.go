package fact

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

func stage53V2Fixture(t *testing.T, kinds ...string) (string, VerificationRouteRequestV2) {
	t.Helper()
	baseKinds := append([]string(nil), kinds...)
	for i, kind := range baseKinds {
		if kind == "mixed" {
			baseKinds[i] = "private"
		}
	}
	answer, base := verificationBudgetFixture(t, baseKinds...)
	drafts := make([]fv.ClaimRequirementDraft, 0, len(kinds))
	needsProject := false
	for _, kind := range kinds {
		switch kind {
		case "private":
			drafts = append(drafts, fv.ClaimRequirementDraft{
				Scope: fv.ClaimScopePrivate, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPrivate},
			})
			needsProject = true
		case "mixed":
			drafts = append(drafts, fv.ClaimRequirementDraft{
				Scope:           fv.ClaimScopeMixed,
				EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic, fv.EvidenceDomainPrivate},
			})
			needsProject = true
		default:
			drafts = append(drafts, fv.ClaimRequirementDraft{
				Scope: fv.ClaimScopePublic, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic},
			})
		}
	}
	requirements, err := fv.NewVerificationRequirementEnvelope(answer, base.Extraction, drafts)
	if err != nil {
		t.Fatal(err)
	}
	project := fv.PrivateProjectAvailability{Status: fv.ProjectUnbound}
	if needsProject {
		project = fv.PrivateProjectAvailability{
			Status: fv.ProjectAvailable,
			Project: fv.TrustedProjectBinding{
				OwnerID: base.Extraction.InputRef.Owner.UserID, ProjectID: 10, VersionID: 20,
				SnapshotBuildID: strings.Repeat("a", 64), SnapshotManifestHash: strings.Repeat("b", 64),
				Fixture: true,
			},
		}
	}
	req := VerificationRouteRequestV2{
		SchemaVersion: VerificationRouteRequestSchemaV2,
		Extraction:    base.Extraction, Requirements: requirements,
		Context: base.Context, PrivateProject: project,
	}
	if err := req.Validate(answer); err != nil {
		t.Fatal(err)
	}
	return answer, req
}

func stage53PlanClaim(t *testing.T, plan VerificationPlanV2, ordinal int) ClaimVerificationPlanV2 {
	t.Helper()
	for _, claim := range plan.Claims {
		if claim.Ordinal == ordinal {
			return claim
		}
	}
	t.Fatalf("missing ordinal %d", ordinal)
	return ClaimVerificationPlanV2{}
}

func TestStage53V2PlannerMixedCostsAndBatchIdentity(t *testing.T) {
	answer, req := stage53V2Fixture(t, "rule", "rag", "private", "mixed")
	plan, err := PlanVerificationV2(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	for _, ordinal := range []int{0, 1, 2, 3} {
		claim := stage53PlanClaim(t, plan, ordinal)
		if claim.Disposition != fv.RoutePlanned || !claim.PlanComplete || claim.Demand.FactUnits != 1 {
			t.Fatal("eligible claim not completely planned", claim)
		}
	}
	rule := stage53PlanClaim(t, plan, 0)
	public := stage53PlanClaim(t, plan, 1)
	private := stage53PlanClaim(t, plan, 2)
	mixed := stage53PlanClaim(t, plan, 3)
	if !slices.Equal(rule.RequiredMethods, []fv.VerificationMethod{fv.MethodRule}) ||
		!slices.Equal(public.RequiredMethods, []fv.VerificationMethod{fv.MethodRAG}) ||
		!slices.Equal(private.RequiredMethods, []fv.VerificationMethod{fv.MethodCodeRAG}) ||
		!slices.Equal(mixed.RequiredMethods, []fv.VerificationMethod{fv.MethodRAG, fv.MethodCodeRAG}) ||
		mixed.Demand != (fv.BudgetDemand{FactUnits: 1, SelectCalls: 2}) {
		t.Fatal("mixed/public/private method costs", rule, public, private, mixed)
	}
	if len(plan.EvidenceBatches) != 1 {
		t.Fatal("semantic evidence should share one batch", plan.EvidenceBatches)
	}
	batch := plan.EvidenceBatches[0]
	if len(batch.ClaimIDs) != 3 || !slices.Contains(batch.ClaimIDs, public.ClaimID) ||
		!slices.Contains(batch.ClaimIDs, private.ClaimID) || !slices.Contains(batch.ClaimIDs, mixed.ClaimID) ||
		slices.Contains(batch.ClaimIDs, rule.ClaimID) {
		t.Fatal("batch claim membership", batch)
	}
}

func TestStage53V2SharedLedgerReservesMixedAtomically(t *testing.T) {
	answer, req := stage53V2Fixture(t, "rule", "rag", "private", "mixed")
	ledger, err := NewVerificationBudgetLedgerV2(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	proposal, err := ledger.PrepareV2(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	before, revision := ledger.SnapshotV2()
	if revision != 0 || len(before.Facts) != 0 {
		t.Fatal("Prepare charged shared ledger", before, revision)
	}
	receipt, err := ledger.ReserveV2(context.Background(), "stage53-mixed", proposal)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.RequirementContentHash != req.Requirements.ContentHash ||
		receipt.TrustedProjectBuildID != req.PrivateProject.Project.SnapshotBuildID ||
		receipt.TrustedProjectManifestHash != req.PrivateProject.Project.SnapshotManifestHash {
		t.Fatal("reservation requirement/project binding", receipt)
	}
	after, revision := ledger.SnapshotV2()
	if revision != 1 {
		t.Fatal("unexpected revision", revision)
	}
	if err := after.Validate(req.Context.Policy); err != nil {
		t.Fatal("reservation snapshot", after, revision, err)
	}
	var rules, selects int
	for _, fact := range after.Facts {
		rules += fact.RuleCalls
		selects += fact.SelectCalls
	}
	if len(after.Facts) != 4 || rules != 1 || selects != 4 ||
		after.ChargedEvidenceBatches != 1 || after.ChargedLLMCalls != 2 {
		t.Fatal("shared mixed budget", after)
	}
	mixed := stage53PlanClaim(t, proposal.Plan, 3)
	var mixedTasks []VerificationTask
	for _, task := range receipt.Tasks {
		if task.ClaimID == mixed.ClaimID {
			mixedTasks = append(mixedTasks, task)
		}
	}
	if len(mixedTasks) != 2 || mixedTasks[0].ID == mixedTasks[1].ID ||
		mixedTasks[0].Kind != VerificationSelectTask || mixedTasks[1].Kind != VerificationSelectTask ||
		mixedTasks[0].Method == mixedTasks[1].Method ||
		mixedTasks[0].EvidenceDomain == mixedTasks[1].EvidenceDomain {
		t.Fatal("mixed select task identity", mixedTasks)
	}
	var batchTask VerificationTask
	for _, task := range receipt.Tasks {
		if task.Kind == VerificationEvidenceTask {
			batchTask = task
			break
		}
	}
	for _, task := range mixedTasks {
		if !slices.Contains(batchTask.DependsOn, task.ID) {
			t.Fatal("batch missing mixed dependency", batchTask, task)
		}
	}
	replay, err := ledger.ReserveV2(context.Background(), "stage53-mixed", proposal)
	if err != nil || !reflect.DeepEqual(replay, receipt) {
		t.Fatal("idempotent V2 reservation", err)
	}
	if again, rev := ledger.SnapshotV2(); rev != revision || !reflect.DeepEqual(again, after) {
		t.Fatal("replay double charged", again, rev)
	}
}

func TestStage53V2MixedBudgetCannotPartiallyReserve(t *testing.T) {
	answer, req := stage53V2Fixture(t, "rule", "rag", "private", "mixed")
	req.Context.Policy.Budget.MaxSelectCalls = 2
	plan, err := PlanVerificationV2(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	mixed := stage53PlanClaim(t, plan, 3)
	if mixed.Disposition != fv.RouteDeferred || mixed.PlanComplete ||
		mixed.Reason != fv.ReasonBudgetExhausted ||
		mixed.Demand != (fv.BudgetDemand{FactUnits: 1, SelectCalls: 2}) {
		t.Fatal("mixed claim was silently reduced", mixed)
	}
	var plannedSelects, plannedFacts int
	for _, claim := range plan.Claims {
		if claim.Disposition == fv.RoutePlanned {
			plannedSelects += claim.Demand.SelectCalls
			plannedFacts += claim.Demand.FactUnits
		}
	}
	if plannedSelects > 2 || plannedFacts != 3 {
		t.Fatal("partial mixed allocation leaked", plan)
	}
	for _, batch := range plan.EvidenceBatches {
		if slices.Contains(batch.ClaimIDs, mixed.ClaimID) {
			t.Fatal("deferred mixed claim entered evidence batch")
		}
	}
	ledger, err := NewVerificationBudgetLedgerV2(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	proposal, err := ledger.PrepareV2(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := ledger.ReserveV2(context.Background(), "stage53-short", proposal)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range receipt.Tasks {
		if task.ClaimID == mixed.ClaimID {
			t.Fatal("deferred mixed claim obtained an execution task")
		}
	}
}

func TestStage53V2BatchBudgetDefersSelectClaims(t *testing.T) {
	answer, req := stage53V2Fixture(t, "rule", "rag", "mixed")
	req.Context.Policy.Budget.MaxEvidenceBatches = 0
	req.Context.Policy.Budget.MaxLLMCalls = 1
	req.Context.Policy.Budget.ConcurrentEvidenceBatches = 0
	plan, err := PlanVerificationV2(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Claims[0].Disposition != fv.RoutePlanned ||
		plan.Claims[1].Disposition != fv.RouteDeferred ||
		plan.Claims[2].Disposition != fv.RouteDeferred ||
		len(plan.EvidenceBatches) != 0 {
		t.Fatal("batch shortage did not defer Select claims", plan)
	}
	ledger, err := NewVerificationBudgetLedgerV2(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	proposal, err := ledger.PrepareV2(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := ledger.ReserveV2(context.Background(), "stage53-no-batch", proposal)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range receipt.Tasks {
		if task.Kind == VerificationSelectTask || task.Kind == VerificationEvidenceTask {
			t.Fatal("deferred Select received a task", task)
		}
	}
}

func TestStage53V2RejectsUnboundExecution(t *testing.T) {
	answer, req := stage53V2Fixture(t, "rag")
	ledger, err := NewVerificationBudgetLedgerV2(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	proposal, err := ledger.PrepareV2(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	tampered := proposal
	tampered.Plan = cloneVerificationPlanV2(proposal.Plan)
	tampered.Plan.Claims[0].Demand.FactUnits = 0
	if _, err := ledger.ReserveV2(context.Background(), "tampered", tampered); !errors.Is(err, ErrVerificationPlan) {
		t.Fatal("tampered V2 plan obtained authority", err)
	}
	if _, err := ledger.Reserve(context.Background(), "v1-on-v2", VerificationProposal{}); !errors.Is(err, ErrVerificationBinding) {
		t.Fatal("V1 entry accepted by V2 ledger", err)
	}
	if _, _, err := ledger.V2Source("missing"); !errors.Is(err, ErrVerificationBinding) {
		t.Fatal("missing reservation exposed source", err)
	}
}

func TestStage53V2PublicRAGUsesOriginalExecutor(t *testing.T) {
	answer, req := stage53V2Fixture(t, "mixed")
	ledger, err := NewVerificationBudgetLedgerV2(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	proposal, err := ledger.PrepareV2(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := ledger.ReserveV2(context.Background(), "stage53-public", proposal)
	if err != nil {
		t.Fatal(err)
	}
	harness := newRAGHarness(t, false)
	executor, err := NewRAGExecutor(context.Background(), ledger, harness.config(ledger, &ragModel{}, 1))
	if err != nil {
		t.Fatal(err)
	}
	var task VerificationTask
	for _, item := range receipt.Tasks {
		if item.Method == fv.MethodRAG {
			task = item
			break
		}
	}
	if task.ID == "" || task.EvidenceDomain != fv.EvidenceDomainPublic {
		t.Fatal("missing public RAG task", receipt.Tasks)
	}
	out, err := executor.ExecuteSelect(context.Background(), "stage53-public", task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if out.State != VerificationSucceeded || out.Payload == nil || len(out.Payload.Evidence) == 0 ||
		out.EmbeddingCalls != 1 || out.SearchCalls != 1 {
		t.Fatal("real public RAG select", out)
	}
	published, ok, err := executor.PublishedSelect("stage53-public", task.ID)
	if err != nil || !ok || published.TaskID != task.ID {
		t.Fatal("public publication boundary", published, ok, err)
	}
	codeTask := false
	for _, item := range receipt.Tasks {
		codeTask = codeTask || item.Method == fv.MethodCodeRAG
		if item.Method == fv.MethodCodeRAG {
			out, err := executor.ExecuteSelect(context.Background(), "stage53-public", item.ID)
			if !errors.Is(err, ErrVerificationTask) || out.LogicalSelectCalls != 0 ||
				out.EmbeddingCalls != 0 || out.SearchCalls != 0 {
				t.Fatal("public executor accepted CodeRAG task", err)
			}
		}
	}
	if !codeTask {
		t.Fatal("mixed fixture did not reserve private Select")
	}
}

func TestStage53V2RuleUsesOriginalRuleExecutor(t *testing.T) {
	fixture := newExecutorFixture(t, "标准Attention的分母为sqrt(d_k)。", "ATT-SDP", 1, nil)
	requirements, err := fv.NewVerificationRequirementEnvelope(fixture.answer, fixture.req.Extraction,
		[]fv.ClaimRequirementDraft{{
			Scope: fv.ClaimScopePublic, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic},
		}})
	if err != nil {
		t.Fatal(err)
	}
	req := VerificationRouteRequestV2{
		SchemaVersion: VerificationRouteRequestSchemaV2,
		Extraction:    fixture.req.Extraction, Requirements: requirements,
		Context: fixture.req.Context, PrivateProject: fv.PrivateProjectAvailability{Status: fv.ProjectUnbound},
	}
	ledger, err := NewVerificationBudgetLedgerV2(context.Background(), fixture.answer, req)
	if err != nil {
		t.Fatal(err)
	}
	proposal, err := ledger.PrepareV2(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := ledger.ReserveV2(context.Background(), "stage53-rule", proposal)
	if err != nil {
		t.Fatal(err)
	}
	executor, err := NewRuleExecutor(fixture.registry, ledger, fixture.checks)
	if err != nil {
		t.Fatal(err)
	}
	var task VerificationTask
	for _, item := range receipt.Tasks {
		if item.Kind == VerificationRuleTask {
			task = item
			break
		}
	}
	if task.Method != fv.MethodRule || task.EvidenceDomain != fv.EvidenceDomainPublic {
		t.Fatal("missing V2 rule task", receipt.Tasks)
	}
	out, err := executor.Execute(context.Background(), "stage53-rule", task.ID)
	if err != nil || out.State != VerificationSucceeded || out.Result == nil {
		t.Fatal("real V2 rule execution", out, err)
	}
	published, ok, err := executor.Published("stage53-rule", task.ID)
	if err != nil || !ok || published.Result == nil {
		t.Fatal("rule publication boundary", published, ok, err)
	}
}

func TestStage53FixP1LatestBudgetPreventsDuplicateReservation(t *testing.T) {
	for _, kind := range []string{"rag", "private"} {
		t.Run(kind, func(t *testing.T) {
			answer, req := stage53V2Fixture(t, kind)
			ledger, err := NewVerificationBudgetLedgerV2(context.Background(), answer, req)
			if err != nil {
				t.Fatal(err)
			}
			first, err := ledger.PrepareV2(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := ledger.ReserveV2(context.Background(), "first", first)
			if err != nil {
				t.Fatal(err)
			}
			for _, task := range receipt.Tasks {
				if task.Kind == VerificationSelectTask {
					if err := ledger.RunReserved(context.Background(), receipt.ID, task.ID, func(context.Context) error {
						return errors.New("synthetic failed method")
					}); err == nil {
						t.Fatal("synthetic method failure was not retained")
					}
					break
				}
			}
			snapshot, revision := ledger.SnapshotV2()
			second, err := ledger.PrepareV2(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if second.Revision != revision || !reflect.DeepEqual(second.Plan.Budget, snapshot) {
				t.Fatal("second proposal used stale budget", second.Plan.Budget, snapshot, second.Revision, revision)
			}
			for _, claim := range second.Plan.Claims {
				if claim.Disposition != fv.RouteDeferred || claim.PlanComplete {
					t.Fatal("already authorized claim was planned again", claim)
				}
			}
			if len(second.Plan.EvidenceBatches) != 0 {
				t.Fatal("duplicate batch was planned", second.Plan.EvidenceBatches)
			}
			if _, err := ledger.ReserveV2(context.Background(), "second", second); !errors.Is(err, ErrVerificationNoTasks) {
				t.Fatal("second request obtained a duplicate reservation", err)
			}
		})
	}
}

func TestStage53FixP1HistoricalChargesDriveSnapshotAndBatchID(t *testing.T) {
	answer, req := stage53V2Fixture(t, "rag")
	claimID := req.Extraction.Entries[0].Claim.ClaimID
	req.Context.Budget.Facts = []fv.FactBudgetCharge{{ClaimID: claimID}}
	req.Context.Budget.ChargedEvidenceBatches = 1
	req.Context.Budget.ChargedLLMCalls = 2
	ledger, err := NewVerificationBudgetLedgerV2(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	proposal, err := ledger.PrepareV2(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	plan := proposal.Plan
	if plan.Budget.ChargedEvidenceBatches != 1 ||
		plan.Claims[0].Demand != (fv.BudgetDemand{SelectCalls: 1}) ||
		len(plan.EvidenceBatches) != 1 || plan.EvidenceBatches[0].BatchID != "evidence_batch_2" {
		t.Fatal("historical budget or batch identity", plan)
	}
	receipt, err := ledger.ReserveV2(context.Background(), "history", proposal)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Revision != 1 {
		t.Fatal("unexpected reservation revision", receipt.Revision)
	}
}

func TestStage53FixP1TimeSnapshotFeedsPlanBudget(t *testing.T) {
	answer, req := stage53V2Fixture(t, "rag")
	ledger, err := NewVerificationBudgetLedgerV2(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	clock := &verificationLedgerClock{}
	clock.nanos.Store(ledger.deadline.Add(-time.Duration(req.Context.Budget.RemainingMS) * time.Millisecond).UnixNano())
	ledger.mu.Lock()
	ledger.now = clock.now
	ledger.mu.Unlock()
	clock.advance(time.Duration(req.Context.Budget.RemainingMS-1000) * time.Millisecond)
	proposal, err := ledger.PrepareV2(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if proposal.Plan.Budget.RemainingMS != 1000 ||
		proposal.Plan.Context.Budget.RemainingMS != req.Context.Budget.RemainingMS {
		t.Fatal("dynamic time was not separated from the immutable request", proposal.Plan)
	}
	clock.advance(2 * time.Second)
	if _, err := ledger.PrepareV2(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("expired V2 Prepare survived", err)
	}
}

func TestStage53FixP4V2PublicQueryUsesOnlyPublicConcepts(t *testing.T) {
	answer, req := stage53V2Fixture(t, "mixed")
	const privateSentinel = "AcmePrivateProject:/internal/secret/config"
	req.Context.Topic.Topic = fv.TrustedText{
		Status: fv.Confirmed, Text: privateSentinel + " Redis",
	}
	ledger, err := NewVerificationBudgetLedgerV2(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	proposal, err := ledger.PrepareV2(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := ledger.ReserveV2(context.Background(), "p4-query", proposal)
	if err != nil {
		t.Fatal(err)
	}
	harness := newRAGHarness(t, false)
	executor, err := NewRAGExecutor(context.Background(), ledger, harness.config(ledger, &ragModel{}, 1))
	if err != nil {
		t.Fatal(err)
	}
	var task VerificationTask
	for _, item := range receipt.Tasks {
		if item.Method == fv.MethodRAG {
			task = item
			break
		}
	}
	if task.ID == "" {
		t.Fatal("missing public task")
	}
	out, err := executor.ExecuteSelect(context.Background(), "p4-query", task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Query.Text, "Redis") {
		t.Fatal("allowed public concept missing", out.Query.Text)
	}
	if out.Query.StrategyVersion != RAGQueryV2StrategyVersion {
		t.Fatal("V2 public query used V1 strategy", out.Query.StrategyVersion)
	}
	if strings.Contains(out.Query.Text, "AcmePrivateProject") ||
		strings.Contains(out.Query.Text, "/internal/secret/config") {
		t.Fatal("private topic leaked into public query", out.Query.Text)
	}
	if out.EmbeddingCalls != 1 || out.SearchCalls != 1 {
		t.Fatal("selector query was not the captured public query", out)
	}
}

func TestStage53FixP3PublicSelectorFailureKeepsActualMetrics(t *testing.T) {
	answer, req := stage53V2Fixture(t, "rag")
	ledger, err := NewVerificationBudgetLedgerV2(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	proposal, err := ledger.PrepareV2(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := ledger.ReserveV2(context.Background(), "p3-public-failure", proposal)
	if err != nil {
		t.Fatal(err)
	}
	harness := newRAGHarness(t, false)
	harness.sdk.mode[0] = "error"
	executor, err := NewRAGExecutor(context.Background(), ledger, harness.config(ledger, &ragModel{}, 1))
	if err != nil {
		t.Fatal(err)
	}
	var task VerificationTask
	for _, item := range receipt.Tasks {
		if item.Method == fv.MethodRAG {
			task = item
			break
		}
	}
	if task.ID == "" {
		t.Fatal("missing public Select task")
	}
	out, err := executor.ExecuteSelect(context.Background(), "p3-public-failure", task.ID)
	if err == nil {
		t.Fatal("synthetic Selector failure was ignored")
	}
	if out.State != VerificationFailed || out.LogicalSelectCalls != 1 ||
		out.EmbeddingCalls != 1 || out.SearchCalls != 1 || out.Payload != nil {
		t.Fatal("Selector failure metrics or publication boundary", out, err)
	}
}

func TestStage53FixP4V2PublicQueryFallbackDoesNotExposePrivateText(t *testing.T) {
	answer, req := stage53V2Fixture(t, "mixed")
	claim := req.Extraction.Entries[0].Claim
	const privateOnly = "AcmePrivateProject:/internal/secret/config"
	query, err := buildRAGQueryV2(answer, claim, fv.TrustedTopicContext{
		SnapshotID: "private-only/v1", SourceRef: "private-only",
		Topic:   fv.TrustedText{Status: fv.Confirmed, Text: privateOnly},
		Variant: fv.TrustedText{Status: fv.Unconfirmed}, Version: fv.TrustedText{Status: fv.Unconfirmed},
		Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}},
	}, verificationQueryPlanKey)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(query.Text, "公共技术知识") ||
		strings.Contains(query.Text, "AcmePrivateProject") ||
		strings.Contains(query.Text, "/internal/secret/config") {
		t.Fatal("private-only topic did not use safe fallback", query.Text)
	}
}
