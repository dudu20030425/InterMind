package fact

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	agent "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	"github.com/cloudwego/eino/schema"
)

func stage51Input() intervieweval.AssessmentInput {
	return intervieweval.AssessmentInput{
		QuestionIndex: 9,
		Question:      "说明公共机制，并介绍你项目中的相关实现。",
		Answer:        "标准 Scaled Dot-Product Attention uses sqrt(d_k)。我们的 Go 服务缓存命中率是 99%。我们的 Go 服务使用 Redis 实现缓存。我们在订单服务里用 Go channel 做削峰。我们用 Redis 分布式锁保证整个订单事务的原子性。后续可以引入消息队列降低峰值。我主导了缓存模块设计。",
		Domain:        "AI",
		Difficulty:    "advanced",
	}
}

func stage51Quote(quote string) []DraftQuote {
	return []DraftQuote{{Quote: quote, Occurrence: "1"}}
}

func stage51Claim(quote, claim, kind, speech, scope string, domains []string, importance string) DraftClaimV2 {
	return DraftClaimV2{
		Quotes: stage51Quote(quote), Claim: claim, ClaimType: kind,
		Subject: "", Relation: "", Object: "", Quantifier: "",
		Negation: "affirmed", ConditionStatus: "not_expressed", ConditionTexts: []string{},
		VersionStatus: "not_expressed", VersionText: "", ComparisonText: "", FormulaText: "",
		SpeechAct: speech, VerificationScope: scope, EvidenceDomains: append([]string{}, domains...),
		ImportanceHint: importance, PreliminaryVerdict: "unknown", PreliminarySeverity: "none",
		Reason: "条款仅提供候选语义，等待可信证据域路由；不是最终结论。", Correction: "",
	}
}

func stage51Draft() DraftAssessmentV2 {
	public := stage51Claim("标准 Scaled Dot-Product Attention uses sqrt(d_k)", "标准缩放点积 Attention uses sqrt(d_k)", "formula", "assertion", "public", []string{"public_technical"}, "core")
	public.FormulaText = "sqrt(d_k)"
	public.Subject, public.Relation, public.Object = "Scaled Dot-Product Attention", "uses", "sqrt(d_k)"
	public.PreliminaryVerdict = "provisional_correct"
	runtimeMetric := stage51Claim("我们的 Go 服务缓存命中率是 99%", "我们项目的 Go 服务线上缓存命中率为99%", "other", "assertion", "not_applicable", []string{}, "secondary")
	redisPrivate := stage51Claim("我们的 Go 服务使用 Redis 实现缓存", "我们项目的 Go 服务使用 Redis 实现缓存", "principle", "assertion", "private", []string{"private_project"}, "core")
	channelPrivate := stage51Claim("我们在订单服务里用 Go channel 做削峰", "订单服务使用 Go channel 做削峰", "principle", "assertion", "private", []string{"private_project"}, "core")
	redisLockMixed := stage51Claim("我们用 Redis 分布式锁保证整个订单事务的原子性", "项目使用 Redis 分布式锁保证整个订单事务的原子性", "principle", "assertion", "mixed", []string{"public_technical", "private_project"}, "core")
	openDesign := stage51Claim("后续可以引入消息队列降低峰值", "后续可以引入消息队列降低峰值", "other", "hypothesis", "non_assertion", []string{}, "secondary")
	contribution := stage51Claim("我主导了缓存模块设计", "候选人主导了缓存模块设计", "other", "assertion", "not_applicable", []string{}, "secondary")
	return DraftAssessmentV2{
		CoverageStatus: "declared_complete",
		CoverageReason: "当前回答含公共机制、运行时指标、纯私有机制、不可拆分混合、开放建议及个人贡献表达",
		Claims:         []DraftClaimV2{public, runtimeMetric, redisPrivate, channelPrivate, redisLockMixed, openDesign, contribution},
	}
}

func stage51Context() fv.RoutingContext {
	return fv.RoutingContext{
		Policy: fv.DefaultRoutingPolicy(),
		Topic: fv.TrustedTopicContext{
			SnapshotID: "stage51-topic/v1",
			SourceRef:  "stage51-fixture",
			Topic:      fv.TrustedText{Status: fv.Confirmed, Text: "Scaled Dot-Product Attention"},
			Variant:    fv.TrustedText{Status: fv.Unconfirmed, Text: ""},
			Version:    fv.TrustedText{Status: fv.Unconfirmed, Text: ""},
			Prerequisites: fv.TrustedPrerequisites{
				Status: fv.Unconfirmed, Texts: []string{},
			},
		},
		Rules:     fv.RuleCatalogView{SnapshotID: "stage51-rules/v1", Checks: []fv.RuleApplicability{}},
		Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeAvailable, SnapshotRef: "stage51-public-fixture/v1"},
		Budget: fv.BudgetSnapshot{
			Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1, ChargedLLMCalls: 1, RemainingMS: 8000,
		},
		Conflicts: []fv.TrustedConflict{},
	}
}

func stage51Project(status fv.ProjectAvailabilityStatus) fv.PrivateProjectAvailability {
	return fv.PrivateProjectAvailability{
		Status: status,
		Project: fv.TrustedProjectBinding{
			OwnerID: 7, ProjectID: 11, VersionID: 13,
			SnapshotBuildID: strings.Repeat("a", 64), SnapshotManifestHash: strings.Repeat("b", 64), Fixture: true,
		},
	}
}

func stage51RouteRequest(result ClassifiedAtomicExtraction, projectStatus fv.ProjectAvailabilityStatus) VerificationRouteRequestV2 {
	return VerificationRouteRequestV2{
		SchemaVersion: VerificationRouteRequestSchemaV2,
		Extraction:    result.Extraction, Requirements: result.Requirements,
		Context: stage51Context(), PrivateProject: stage51Project(projectStatus),
	}
}

func TestStage51OfflineEinoScaffoldOneGenerate(t *testing.T) {
	in := stage51Input()
	draft := stage51Draft()
	raw, err := json.Marshal(draft)
	if err != nil {
		t.Fatal(err)
	}
	m := &atomicExecutionModel{seen: make(chan []*schema.Message, 1), generate: func(context.Context, []*schema.Message) (*schema.Message, error) {
		return schema.AssistantMessage(string(raw), nil), nil
	}}
	service := newAtomicExecutionService(t, m)
	ref := atomicTestRef(t, in.Answer)
	got, err := service.ExtractAndClassify(context.Background(), in, ref)
	if err != nil {
		t.Fatal(err)
	}
	want, err := ConvertAtomicDraftV2(in, ref, draft)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) ||
		got.Extraction.ExtractionVersion != agent.AtomicExtractionVersionV2 ||
		len(got.Extraction.Entries) != 7 || len(got.Requirements.Requirements) != 7 {
		t.Fatal("service and direct V2 conversion diverged", got, want)
	}
	if err = got.Requirements.Validate(in.Answer, got.Extraction); err != nil {
		t.Fatal(err)
	}
	scopeOrder := []fv.ClaimScope{}
	domainJSON := []string{}
	for _, requirement := range got.Requirements.Requirements {
		scopeOrder = append(scopeOrder, requirement.Scope)
		b, _ := json.Marshal(requirement.EvidenceDomains)
		domainJSON = append(domainJSON, string(b))
	}
	wantScopes := []fv.ClaimScope{
		fv.ClaimScopePublic, fv.ClaimScopeNotApplicable, fv.ClaimScopePrivate,
		fv.ClaimScopePrivate, fv.ClaimScopeMixed, fv.ClaimScopeNonAssertion,
		fv.ClaimScopeNotApplicable,
	}
	if !reflect.DeepEqual(scopeOrder, wantScopes) ||
		!reflect.DeepEqual(domainJSON, []string{`["public_technical"]`, `[]`, `["private_project"]`, `["private_project"]`, `["public_technical","private_project"]`, `[]`, `[]`}) {
		t.Fatal("classification/domain order", scopeOrder, domainJSON)
	}
	for i, entry := range got.Extraction.Entries {
		if entry.Claim.ClaimID != got.Requirements.Requirements[i].ClaimID ||
			entry.Claim.InputRef != ref || entry.Claim.Ordinal != i {
			t.Fatal("claim/input/classification binding", i, entry)
		}
		for _, span := range entry.Claim.QuoteSpans {
			if span.Start < 0 || span.End > len(in.Answer) || span.Start >= span.End {
				t.Fatal("quote location", i, span)
			}
		}
	}
	assertAtomicCalls(t, m, 1)
	messages := <-m.seen
	payload, err := BuildAtomicExtractionInput(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 || messages[0].Content != agent.AtomicClassificationInstruction ||
		messages[1].Content != string(payload) ||
		!reflect.DeepEqual(messages[0], schema.SystemMessage(agent.AtomicClassificationInstruction)) ||
		!reflect.DeepEqual(messages[1], schema.UserMessage(string(payload))) {
		t.Fatal("actual Eino Agent/Runner messages")
	}
	for _, key := range []string{`"owner"`, `"claim_id"`, `"project_id"`, `"version_id"`, `"answer_hash"`} {
		if strings.Contains(messages[1].Content, key) {
			t.Fatal("trusted identity sent to model", key)
		}
	}
	t.Logf("STAGE51_E2E_EXTRACTION=%s", mustJSON(t, got.Extraction))
	t.Logf("STAGE51_E2E_REQUIREMENTS=%s", mustJSON(t, got.Requirements))
	t.Logf("STAGE51_E2E_CALLS generate=1 stream=0 tools=0 claims=7 scopes=%v domains=%v", scopeOrder, domainJSON)
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestStage51PublicPrivateMixedRoutingAndV1Isolation(t *testing.T) {
	in := stage51Input()
	result, err := ConvertAtomicDraftV2(in, atomicTestRef(t, in.Answer), stage51Draft())
	if err != nil {
		t.Fatal(err)
	}
	req := stage51RouteRequest(result, fv.ProjectAvailable)
	got, err := SelectVerificationRoutesV2(context.Background(), in.Answer, req)
	if err != nil {
		t.Fatal(err)
	}
	if err = got.Validate(in.Answer, req); err != nil {
		t.Fatal(err)
	}
	if len(got.Candidates) != 7 {
		t.Fatal("candidate count", len(got.Candidates))
	}
	public, runtimeMetric := got.Candidates[0], got.Candidates[1]
	privateRedis, privateChannel, mixed := got.Candidates[2], got.Candidates[3], got.Candidates[4]
	suggestion, contribution := got.Candidates[5], got.Candidates[6]
	if public.Disposition != VerificationCandidateEligible || !reflect.DeepEqual(public.RequiredMethods, []fv.VerificationMethod{fv.MethodRAG}) {
		t.Fatal("public route does not reuse public RAG", public)
	}
	if runtimeMetric.Disposition != VerificationCandidateExcluded || runtimeMetric.Reason != fv.ReasonNotCheckable {
		t.Fatal("runtime measurement was not excluded", runtimeMetric)
	}
	for _, private := range []ClaimVerificationCandidateV2{privateRedis, privateChannel} {
		if private.Disposition != VerificationCandidateEligible || !reflect.DeepEqual(private.RequiredMethods, []fv.VerificationMethod{fv.MethodCodeRAG}) ||
			private.Reason != fv.ReasonPrivateEvidence {
			t.Fatal("ready private route", private)
		}
	}
	if mixed.Disposition != VerificationCandidateEligible ||
		!reflect.DeepEqual(mixed.RequiredDomains, []fv.EvidenceDomain{fv.EvidenceDomainPublic, fv.EvidenceDomainPrivate}) ||
		!reflect.DeepEqual(mixed.RequiredMethods, []fv.VerificationMethod{fv.MethodRAG, fv.MethodCodeRAG}) ||
		!mixed.PlanComplete {
		t.Fatal("mixed route did not retain both domains", mixed)
	}
	if suggestion.Disposition != VerificationCandidateExcluded || suggestion.Reason != fv.ReasonNonAssertion ||
		contribution.Disposition != VerificationCandidateExcluded || contribution.Reason != fv.ReasonNotCheckable {
		t.Fatal("nonassertion/not-applicable exclusion", suggestion, contribution)
	}
	if public.Priority == privateRedis.Priority || public.Priority == privateChannel.Priority ||
		public.Priority == mixed.Priority || privateRedis.Priority == privateChannel.Priority ||
		privateRedis.Priority == mixed.Priority || privateChannel.Priority == mixed.Priority {
		t.Fatal("eligible priorities not distinct", public.Priority, privateRedis.Priority, privateChannel.Priority, mixed.Priority)
	}
	for i, candidate := range got.Candidates {
		if candidate.Ordinal != i || candidate.ClaimID != result.Extraction.Entries[i].Claim.ClaimID {
			t.Fatal("candidate source order/identity changed", i, candidate)
		}
	}
	oldReq := fv.VerificationRouteRequest{
		SchemaVersion: fv.RoutingSchemaV1, Extraction: result.Extraction,
		ExtractionContentHash: result.Requirements.ExtractionContentHash, Context: req.Context,
	}
	old, err := selectVerificationRoutes(context.Background(), in.Answer, oldReq)
	if err != nil {
		t.Fatal(err)
	}
	if old[2].Eligible || old[2].Reason != fv.ReasonProjectEvidence || len(old[2].RequiredMethods) != 0 {
		t.Fatal("legacy private block changed", old[2])
	}
	oldPublic := old[0]
	if !reflect.DeepEqual(public.RequiredMethods, oldPublic.RequiredMethods) ||
		!reflect.DeepEqual(public.Rules, oldPublic.Rules) ||
		public.RuleCoverage != oldPublic.RuleCoverage ||
		public.QueryPlanKey != oldPublic.QueryPlanKey ||
		public.Reason != oldPublic.Reason {
		t.Fatal("public V1 parity changed", public, oldPublic)
	}
	t.Logf("STAGE51_ROUTE_READY=%s", mustJSON(t, got))
}

func TestStage51PublicRuleParityAndAmbiguityPrecedence(t *testing.T) {
	in := stage51Input()
	result, err := ConvertAtomicDraftV2(in, atomicTestRef(t, in.Answer), stage51Draft())
	if err != nil {
		t.Fatal(err)
	}
	req := stage51RouteRequest(result, fv.ProjectAvailable)
	ref := fv.RuleReference{RuleID: "stage51-attention", RuleVersion: "v1"}
	req.Context.Rules.Checks = []fv.RuleApplicability{{
		Rule: ref, ClaimID: result.Extraction.Entries[0].Claim.ClaimID,
		Status: fv.RuleApplicable, Prerequisites: fv.PrerequisitesSatisfied,
		Coverage: fv.CoverageFull, CheckError: fv.RuleCheckOK, CheckRef: "stage51-rule-check/v1",
	}}
	got, err := SelectVerificationRoutesV2(context.Background(), in.Answer, req)
	if err != nil {
		t.Fatal(err)
	}
	oldReq := fv.VerificationRouteRequest{
		SchemaVersion: fv.RoutingSchemaV1, Extraction: result.Extraction,
		ExtractionContentHash: result.Requirements.ExtractionContentHash, Context: req.Context,
	}
	old, err := selectVerificationRoutes(context.Background(), in.Answer, oldReq)
	if err != nil {
		t.Fatal(err)
	}
	public := got.Candidates[0]
	if !reflect.DeepEqual(public.RequiredMethods, []fv.VerificationMethod{fv.MethodRule}) ||
		!reflect.DeepEqual(public.Rules, []fv.RuleReference{ref}) ||
		public.RuleCoverage != fv.CoverageFull ||
		public.RequiredMethods[0] != old[0].RequiredMethods[0] ||
		public.Reason != old[0].Reason {
		t.Fatal("public Rule route differs from V1", public, old[0])
	}

	draft := stage51Draft()
	draft.Claims[2].ConditionStatus = "unknown"
	draft.Claims[2].ConditionTexts = []string{}
	ambiguous, err := ConvertAtomicDraftV2(in, atomicTestRef(t, in.Answer), draft)
	if err != nil {
		t.Fatal(err)
	}
	ambiguousReq := stage51RouteRequest(ambiguous, fv.ProjectAvailable)
	routes, err := SelectVerificationRoutesV2(context.Background(), in.Answer, ambiguousReq)
	if err != nil {
		t.Fatal(err)
	}
	private := routes.Candidates[2]
	if private.Disposition != VerificationCandidateClarification ||
		private.Reason != fv.ReasonConditionsMissing ||
		private.Clarification != fv.ClarifyConditions ||
		private.PlanComplete || containsMethod(private.RequiredMethods, fv.MethodCodeRAG) {
		t.Fatal("important ambiguity did not precede CodeRAG", private)
	}
}

func TestStage51CodeRAGStaysOutsideV1BudgetPlanner(t *testing.T) {
	candidate := verificationRouteCandidate{
		ClaimID: "claim_" + strings.Repeat("a", 64), Ordinal: 0,
		Eligible: true, RequiredMethods: []fv.VerificationMethod{fv.MethodCodeRAG},
	}
	if demand, ok, err := verificationNewMethodDemand(candidate, fv.FactBudgetCharge{}, false, fv.DefaultRoutingPolicy().Budget); err == nil || ok ||
		!reflect.DeepEqual(demand, fv.BudgetDemand{}) {
		t.Fatal("V1 budget planner accepted CodeRAG", demand, ok, err)
	}
}

func TestStage51PrivateImportanceDoesNotBecomeAutomaticallyCritical(t *testing.T) {
	in := stage51Input()
	draft := stage51Draft()
	draft.Claims[2].ImportanceHint = "secondary"
	result, err := ConvertAtomicDraftV2(in, atomicTestRef(t, in.Answer), draft)
	if err != nil {
		t.Fatal(err)
	}
	req := stage51RouteRequest(result, fv.ProjectAvailable)
	got, err := SelectVerificationRoutesV2(context.Background(), in.Answer, req)
	if err != nil {
		t.Fatal(err)
	}
	private := got.Candidates[2]
	if private.Risk.EffectiveCriticality != fv.Secondary ||
		private.Disposition != VerificationCandidateEligible ||
		!reflect.DeepEqual(private.RequiredMethods, []fv.VerificationMethod{fv.MethodCodeRAG}) {
		t.Fatal("private importance was fabricated or risk was auto-escalated", private)
	}
}

func TestStage51PrivateProjectApiBehaviorUsesFixedSnapshot(t *testing.T) {
	in := stage51Input()
	privateDraft := DraftAssessmentV2{
		CoverageStatus: "declared_complete",
		CoverageReason: "项目固定快照中的 API 行为断言",
		Claims: []DraftClaimV2{stage51Claim(
			"我们在订单服务里用 Go channel 做削峰",
			"订单服务使用 Go channel 做削峰",
			"api_behavior", "assertion", "private", []string{"private_project"}, "core",
		)},
	}
	privateResult, err := ConvertAtomicDraftV2(in, atomicTestRef(t, in.Answer), privateDraft)
	if err != nil {
		t.Fatal(err)
	}
	available, err := SelectVerificationRoutesV2(
		context.Background(), in.Answer, stage51RouteRequest(privateResult, fv.ProjectAvailable),
	)
	if err != nil {
		t.Fatal(err)
	}
	candidate := available.Candidates[0]
	if candidate.Disposition != VerificationCandidateEligible ||
		candidate.Reason != fv.ReasonPrivateEvidence ||
		!reflect.DeepEqual(candidate.RequiredMethods, []fv.VerificationMethod{fv.MethodCodeRAG}) {
		t.Fatalf("fixed private project version did not route to CodeRAG: %+v", candidate)
	}
	unboundRequest := stage51RouteRequest(privateResult, fv.ProjectAvailable)
	unboundRequest.PrivateProject = fv.PrivateProjectAvailability{Status: fv.ProjectUnbound}
	unavailable, err := SelectVerificationRoutesV2(context.Background(), in.Answer, unboundRequest)
	if err != nil {
		t.Fatal(err)
	}
	if unavailable.Candidates[0].Disposition != VerificationCandidateClarification ||
		unavailable.Candidates[0].Reason != fv.ReasonVersionAmbiguous {
		t.Fatalf("unbound project lost version clarification: %+v", unavailable.Candidates[0])
	}

	publicDraft := DraftAssessmentV2{
		CoverageStatus: "declared_complete",
		CoverageReason: "公共 API 行为断言",
		Claims: []DraftClaimV2{stage51Claim(
			"我们在订单服务里用 Go channel 做削峰",
			"Go channel 关闭后接收不会阻塞",
			"api_behavior", "assertion", "public", []string{"public_technical"}, "core",
		)},
	}
	publicResult, err := ConvertAtomicDraftV2(in, atomicTestRef(t, in.Answer), publicDraft)
	if err != nil {
		t.Fatal(err)
	}
	publicRoutes, err := SelectVerificationRoutesV2(
		context.Background(), in.Answer, stage51RouteRequest(publicResult, fv.ProjectAvailable),
	)
	if err != nil {
		t.Fatal(err)
	}
	if publicRoutes.Candidates[0].Disposition != VerificationCandidateClarification ||
		publicRoutes.Candidates[0].Reason != fv.ReasonVersionAmbiguous {
		t.Fatalf("public version-sensitive claim lost clarification: %+v", publicRoutes.Candidates[0])
	}
}

func TestStage51ProjectUnavailableAndMixedMissingDomain(t *testing.T) {
	in := stage51Input()
	result, err := ConvertAtomicDraftV2(in, atomicTestRef(t, in.Answer), stage51Draft())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name           string
		project        fv.ProjectAvailabilityStatus
		knowledge      fv.KnowledgeAvailabilityStatus
		privateMissing bool
		publicMissing  bool
	}{
		{"private_not_ready", fv.ProjectNotReady, fv.KnowledgeAvailable, true, false},
		{"mixed_private_unauthorized", fv.ProjectUnauthorized, fv.KnowledgeAvailable, true, false},
		{"mixed_public_missing", fv.ProjectAvailable, fv.KnowledgeUnavailable, false, true},
		{"mixed_both_missing", fv.ProjectUnauthorized, fv.KnowledgeUnavailable, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := stage51RouteRequest(result, tc.project)
			req.Context.Knowledge = fv.PublicKnowledgeAvailability{Status: tc.knowledge}
			if tc.knowledge != fv.KnowledgeNotChecked {
				req.Context.Knowledge.SnapshotRef = "stage51-public-fixture/v1"
			}
			got, err := SelectVerificationRoutesV2(context.Background(), in.Answer, req)
			if err != nil {
				t.Fatal(err)
			}
			privates, mixed := got.Candidates[2:4], got.Candidates[4]
			if tc.project != fv.ProjectAvailable {
				for _, private := range privates {
					if private.Disposition == VerificationCandidateEligible || containsMethod(private.RequiredMethods, fv.MethodCodeRAG) {
						t.Fatal("unavailable private project remained executable", private)
					}
				}
			}
			if mixed.Disposition != VerificationCandidateBlocked || mixed.PlanComplete {
				t.Fatal("incomplete mixed claim marked complete", mixed)
			}
			if tc.privateMissing != containsDomain(mixed.MissingDomains, fv.EvidenceDomainPrivate) ||
				tc.publicMissing != containsDomain(mixed.MissingDomains, fv.EvidenceDomainPublic) {
				t.Fatal("missing domains", mixed)
			}
			if tc.privateMissing && containsMethod(mixed.RequiredMethods, fv.MethodCodeRAG) {
				t.Fatal("CodeRAG retained without available project")
			}
			if tc.publicMissing && containsMethod(mixed.RequiredMethods, fv.MethodRAG) {
				t.Fatal("public RAG retained without public evidence")
			}
		})
	}
}

func containsMethod(methods []fv.VerificationMethod, want fv.VerificationMethod) bool {
	for _, method := range methods {
		if method == want {
			return true
		}
	}
	return false
}

func containsDomain(domains []fv.EvidenceDomain, want fv.EvidenceDomain) bool {
	for _, domain := range domains {
		if domain == want {
			return true
		}
	}
	return false
}
