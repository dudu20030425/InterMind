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
)

func stage51FixInput(answer string) intervieweval.AssessmentInput {
	return intervieweval.AssessmentInput{
		QuestionIndex: 9, Question: "说明你实际使用的机制及其证据边界。",
		Answer: answer, Domain: "AI", Difficulty: "advanced",
	}
}

func stage51FixClaim(_ string, quote, claim, kind, scope string, domains []string, importance string) DraftClaimV2 {
	return stage51Claim(quote, claim, kind, "assertion", scope, domains, importance)
}

func TestStage51FixRuntimeAndMixedClassificationFixtures(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answer  string
		claims  func() []DraftClaimV2
		scopes  []fv.ClaimScope
		methods [][]fv.VerificationMethod
	}{
		{
			name: "private_mechanism", answer: "我们使用 Redis 实现缓存",
			claims: func() []DraftClaimV2 {
				return []DraftClaimV2{stage51FixClaim("我们使用 Redis 实现缓存", "我们使用 Redis 实现缓存", "项目使用 Redis 实现缓存", "principle", "private", []string{"private_project"}, "core")}
			},
			scopes: []fv.ClaimScope{fv.ClaimScopePrivate}, methods: [][]fv.VerificationMethod{{fv.MethodCodeRAG}},
		},
		{
			name: "configured_ttl", answer: "我们配置缓存 TTL 为 300 秒",
			claims: func() []DraftClaimV2 {
				return []DraftClaimV2{stage51FixClaim("我们配置缓存 TTL 为 300 秒", "我们配置缓存 TTL 为 300 秒", "项目缓存 TTL 配置为300秒", "other", "private", []string{"private_project"}, "secondary")}
			},
			scopes: []fv.ClaimScope{fv.ClaimScopePrivate}, methods: [][]fv.VerificationMethod{{fv.MethodCodeRAG}},
		},
		{
			name: "runtime_hit_rate", answer: "我们线上缓存命中率达到 99%",
			claims: func() []DraftClaimV2 {
				return []DraftClaimV2{stage51FixClaim("我们线上缓存命中率达到 99%", "我们线上缓存命中率达到 99%", "项目线上缓存命中率达到99%", "other", "not_applicable", []string{}, "secondary")}
			},
			scopes: []fv.ClaimScope{fv.ClaimScopeNotApplicable}, methods: [][]fv.VerificationMethod{{}},
		},
		{
			name: "runtime_qps", answer: "我们线上峰值 QPS 达到 10000",
			claims: func() []DraftClaimV2 {
				return []DraftClaimV2{stage51FixClaim("我们线上峰值 QPS 达到 10000", "我们线上峰值 QPS 达到 10000", "项目线上峰值QPS达到10000", "other", "not_applicable", []string{}, "secondary")}
			},
			scopes: []fv.ClaimScope{fv.ClaimScopeNotApplicable}, methods: [][]fv.VerificationMethod{{}},
		},
		{
			name: "mechanism_and_metric_split", answer: "我们通过 Redis 缓存降低数据库访问次数，实测命中率为 99%",
			claims: func() []DraftClaimV2 {
				return []DraftClaimV2{
					stage51FixClaim("我们通过 Redis 缓存降低数据库访问次数，实测命中率为 99%", "我们通过 Redis 缓存降低数据库访问次数", "项目通过 Redis 缓存降低数据库访问次数", "principle", "private", []string{"private_project"}, "core"),
					stage51FixClaim("我们通过 Redis 缓存降低数据库访问次数，实测命中率为 99%", "实测命中率为 99%", "项目实测命中率为99%", "other", "not_applicable", []string{}, "secondary"),
				}
			},
			scopes: []fv.ClaimScope{fv.ClaimScopePrivate, fv.ClaimScopeNotApplicable}, methods: [][]fv.VerificationMethod{{fv.MethodCodeRAG}, {}},
		},
		{
			name: "personal_contribution", answer: "我主导了缓存模块开发",
			claims: func() []DraftClaimV2 {
				return []DraftClaimV2{stage51FixClaim("我主导了缓存模块开发", "我主导了缓存模块开发", "候选人主导了缓存模块开发", "other", "not_applicable", []string{}, "secondary")}
			},
			scopes: []fv.ClaimScope{fv.ClaimScopeNotApplicable}, methods: [][]fv.VerificationMethod{{}},
		},
		{
			name: "milvus_implementation", answer: "我们使用 Milvus 实现向量检索",
			claims: func() []DraftClaimV2 {
				return []DraftClaimV2{stage51FixClaim("我们使用 Milvus 实现向量检索", "我们使用 Milvus 实现向量检索", "项目使用 Milvus 实现向量检索", "principle", "private", []string{"private_project"}, "core")}
			},
			scopes: []fv.ClaimScope{fv.ClaimScopePrivate}, methods: [][]fv.VerificationMethod{{fv.MethodCodeRAG}},
		},
		{
			name: "hnsw_public", answer: "HNSW 是一种近似最近邻搜索算法",
			claims: func() []DraftClaimV2 {
				return []DraftClaimV2{stage51FixClaim("HNSW 是一种近似最近邻搜索算法", "HNSW 是一种近似最近邻搜索算法", "HNSW 是一种近似最近邻搜索算法", "definition", "public", []string{"public_technical"}, "core")}
			},
			scopes: []fv.ClaimScope{fv.ClaimScopePublic}, methods: [][]fv.VerificationMethod{{fv.MethodRAG}},
		},
		{
			name: "channel_is_private_implementation", answer: "我们在订单服务中使用 Go channel 作为削峰机制",
			claims: func() []DraftClaimV2 {
				return []DraftClaimV2{stage51FixClaim("我们在订单服务中使用 Go channel 作为削峰机制", "我们在订单服务中使用 Go channel 作为削峰机制", "订单服务使用 Go channel 作为削峰机制", "principle", "private", []string{"private_project"}, "core")}
			},
			scopes: []fv.ClaimScope{fv.ClaimScopePrivate}, methods: [][]fv.VerificationMethod{{fv.MethodCodeRAG}},
		},
		{
			name: "unsplittable_transaction_atomicity", answer: "我们使用 Redis 分布式锁保证整个订单事务的原子性",
			claims: func() []DraftClaimV2 {
				return []DraftClaimV2{stage51FixClaim("我们使用 Redis 分布式锁保证整个订单事务的原子性", "我们使用 Redis 分布式锁保证整个订单事务的原子性", "项目使用 Redis 分布式锁保证整个订单事务的原子性", "principle", "mixed", []string{"public_technical", "private_project"}, "core")}
			},
			scopes: []fv.ClaimScope{fv.ClaimScopeMixed}, methods: [][]fv.VerificationMethod{{fv.MethodRAG, fv.MethodCodeRAG}},
		},
		{
			name: "lock_and_public_semantics_split", answer: "我们使用 Redis 实现分布式锁，Redis 的 SET NX 可以用于互斥控制",
			claims: func() []DraftClaimV2 {
				return []DraftClaimV2{
					stage51FixClaim("我们使用 Redis 实现分布式锁，Redis 的 SET NX 可以用于互斥控制", "我们使用 Redis 实现分布式锁", "项目使用 Redis 实现分布式锁", "principle", "private", []string{"private_project"}, "core"),
					stage51FixClaim("我们使用 Redis 实现分布式锁，Redis 的 SET NX 可以用于互斥控制", "Redis 的 SET NX 可以用于互斥控制", "Redis SET NX 可以用于互斥控制", "principle", "public", []string{"public_technical"}, "core"),
				}
			},
			scopes: []fv.ClaimScope{fv.ClaimScopePrivate, fv.ClaimScopePublic}, methods: [][]fv.VerificationMethod{{fv.MethodCodeRAG}, {fv.MethodRAG}},
		},
		{
			name: "function_name_not_checked", answer: "缓存函数名叫 getCacheValue",
			claims: func() []DraftClaimV2 {
				return []DraftClaimV2{stage51FixClaim("缓存函数名叫 getCacheValue", "缓存函数名叫 getCacheValue", "缓存函数名为 getCacheValue", "other", "not_applicable", []string{}, "secondary")}
			},
			scopes: []fv.ClaimScope{fv.ClaimScopeNotApplicable}, methods: [][]fv.VerificationMethod{{}},
		},
		{
			name: "file_path_not_checked", answer: "代码文件位于 service/cache.go",
			claims: func() []DraftClaimV2 {
				return []DraftClaimV2{stage51FixClaim("代码文件位于 service/cache.go", "代码文件位于 service/cache.go", "缓存代码文件路径为 service/cache.go", "other", "not_applicable", []string{}, "secondary")}
			},
			scopes: []fv.ClaimScope{fv.ClaimScopeNotApplicable}, methods: [][]fv.VerificationMethod{{}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := stage51FixInput(tc.answer)
			draft := DraftAssessmentV2{CoverageStatus: "declared_complete", CoverageReason: "固定语义分类 fixture", Claims: tc.claims()}
			result, err := ConvertAtomicDraftV2(in, atomicTestRef(t, in.Answer), draft)
			if err != nil {
				t.Fatal(err)
			}
			req := stage51RouteRequest(result, fv.ProjectAvailable)
			routes, err := SelectVerificationRoutesV2(context.Background(), in.Answer, req)
			if err != nil {
				t.Fatal(err)
			}
			var scopes []fv.ClaimScope
			for i, requirement := range result.Requirements.Requirements {
				scopes = append(scopes, requirement.Scope)
				candidate := routes.Candidates[i]
				if requirement.Scope == fv.ClaimScopeNotApplicable {
					if candidate.Disposition != VerificationCandidateExcluded || candidate.Reason != fv.ReasonNotCheckable {
						t.Fatal("not_applicable fixture routed", candidate)
					}
				} else if candidate.Disposition != VerificationCandidateEligible ||
					!reflect.DeepEqual(candidate.RequiredMethods, tc.methods[i]) {
					t.Fatal("evidence route mismatch", i, candidate, tc.methods[i])
				}
			}
			if !reflect.DeepEqual(scopes, tc.scopes) {
				t.Fatal("fixture scope mismatch", scopes, tc.scopes)
			}
			t.Logf("FIX_CLASSIFICATION name=%s scopes=%v methods=%v", tc.name, scopes, methodsOf(routes))
		})
	}
}

func methodsOf(routes VerificationRouteCandidatesV2) [][]fv.VerificationMethod {
	out := make([][]fv.VerificationMethod, 0, len(routes.Candidates))
	for _, candidate := range routes.Candidates {
		out = append(out, candidate.RequiredMethods)
	}
	return out
}

func TestStage51FixInstructionStatesRuntimeMeasurementBoundary(t *testing.T) {
	for _, text := range []string{"实际命中率", "QPS", "P99 延迟", "性能提升比例", "静态源码不能确认", "不可核验运行指标", "拆成独立 Claim"} {
		if !strings.Contains(agent.AtomicClassificationInstruction, text) {
			t.Fatalf("runtime classification instruction missing %q", text)
		}
	}
}

func TestStage51FixMixedPublicRuleBoundary(t *testing.T) {
	in := stage51Input()
	result, err := ConvertAtomicDraftV2(in, atomicTestRef(t, in.Answer), stage51Draft())
	if err != nil {
		t.Fatal(err)
	}
	mixedIndex := 4
	mixedID := result.Extraction.Entries[mixedIndex].Claim.ClaimID
	makeRequest := func(project fv.ProjectAvailabilityStatus, status fv.RuleApplicabilityStatus, prerequisite fv.PrerequisiteStatus, coverage fv.RuleCoverage) VerificationRouteRequestV2 {
		req := stage51RouteRequest(result, project)
		req.Context.Rules.Checks = []fv.RuleApplicability{{
			Rule: fv.RuleReference{RuleID: "stage51-mixed-public", RuleVersion: "v1"}, ClaimID: mixedID,
			Status: status, Prerequisites: prerequisite, Coverage: coverage,
			CheckError: fv.RuleCheckOK, CheckRef: "stage51-mixed-rule-check/v1",
		}}
		return req
	}

	beforeResult := mustJSON(t, result)
	beforeRequest := mustJSON(t, result.Requirements)
	fullRuleProjectMissing := makeRequest(fv.ProjectNotReady, fv.RuleApplicable, fv.PrerequisitesSatisfied, fv.CoverageFull)
	route, err := SelectVerificationRoutesV2(context.Background(), in.Answer, fullRuleProjectMissing)
	if err != nil {
		t.Fatal(err)
	}
	mixed := route.Candidates[mixedIndex]
	if mixed.Disposition != VerificationCandidateBlocked || mixed.PlanComplete ||
		mixed.RuleCoverage != fv.CoverageFull ||
		!reflect.DeepEqual(mixed.RequiredDomains, []fv.EvidenceDomain{fv.EvidenceDomainPublic, fv.EvidenceDomainPrivate}) ||
		!containsDomain(mixed.MissingDomains, fv.EvidenceDomainPrivate) ||
		!reflect.DeepEqual(mixed.RequiredMethods, []fv.VerificationMethod{fv.MethodRule}) {
		t.Fatal("public rule covered private implementation or bypassed missing project", mixed)
	}
	fullRuleProjectReady := makeRequest(fv.ProjectAvailable, fv.RuleApplicable, fv.PrerequisitesSatisfied, fv.CoverageFull)
	route, err = SelectVerificationRoutesV2(context.Background(), in.Answer, fullRuleProjectReady)
	if err != nil {
		t.Fatal(err)
	}
	mixed = route.Candidates[mixedIndex]
	if mixed.Disposition != VerificationCandidateEligible || !mixed.PlanComplete ||
		mixed.RuleCoverage != fv.CoverageFull ||
		!reflect.DeepEqual(mixed.RequiredDomains, []fv.EvidenceDomain{fv.EvidenceDomainPublic, fv.EvidenceDomainPrivate}) ||
		!reflect.DeepEqual(mixed.RequiredMethods, []fv.VerificationMethod{fv.MethodRule, fv.MethodCodeRAG}) {
		t.Fatal("mixed method completeness lost public/private separation", mixed)
	}

	notApplicableRule := makeRequest(fv.ProjectAvailable, fv.RuleNotApplicable, fv.PrerequisitesNotSatisfied, fv.CoverageNone)
	route, err = SelectVerificationRoutesV2(context.Background(), in.Answer, notApplicableRule)
	if err != nil {
		t.Fatal(err)
	}
	mixed = route.Candidates[mixedIndex]
	if len(mixed.Rules) != 0 || containsMethod(mixed.RequiredMethods, fv.MethodRule) ||
		!reflect.DeepEqual(mixed.RequiredMethods, []fv.VerificationMethod{fv.MethodRAG, fv.MethodCodeRAG}) {
		t.Fatal("inapplicable rule was bypassed or selected", mixed)
	}
	if mustJSON(t, result) != beforeResult || mustJSON(t, result.Requirements) != beforeRequest {
		t.Fatal("temporary mixed public routing mutated extraction or requirements")
	}
}

func TestStage51FixV2VersionAndHashesStayAligned(t *testing.T) {
	in := stage51Input()
	result, err := ConvertAtomicDraftV2(in, atomicTestRef(t, in.Answer), stage51Draft())
	if err != nil {
		t.Fatal(err)
	}
	if result.Extraction.ExtractionVersion != agent.AtomicExtractionVersionV2 ||
		result.Requirements.ExtractionContentHash == "" || result.Requirements.ContentHash == "" {
		t.Fatal("v2 version or content hash missing")
	}
	for _, entry := range result.Extraction.Entries {
		if entry.Claim.ExtractionVersion != result.Extraction.ExtractionVersion {
			t.Fatal("claim/envelope version mismatch")
		}
		id, err := fv.GenerateClaimID(in.Answer, entry.Claim)
		if err != nil || id != entry.Claim.ClaimID {
			t.Fatal("v2 version changed claim identity", id, entry.Claim.ClaimID, err)
		}
		changed := entry.Claim
		changed.ExtractionVersion = "synthetic-other-version"
		changedID, err := fv.GenerateClaimID(in.Answer, changed)
		if err != nil || changedID != id {
			t.Fatal("version entered claim identity", changedID, id, err)
		}
	}
	if err := result.Requirements.Validate(in.Answer, result.Extraction); err != nil {
		t.Fatal(err)
	}
	tampered := result.Extraction
	tampered.ExtractionVersion = "synthetic-tampered-version"
	for i := range tampered.Entries {
		tampered.Entries[i].Claim.ExtractionVersion = tampered.ExtractionVersion
	}
	if err := tampered.Validate(in.Answer); err != nil {
		t.Fatal("valid alternate version rejected by v1 shape", err)
	}
	if err := result.Requirements.Validate(in.Answer, tampered); err == nil {
		t.Fatal("v2 requirement accepted changed extraction hash")
	}
	encoded, err := json.Marshal(result.Requirements)
	if err != nil || !strings.Contains(string(encoded), `"extraction_schema":"fact-extraction/v1"`) {
		t.Fatal("v2 outer contract did not retain v1 extraction schema", err, string(encoded))
	}
}
