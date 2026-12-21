package rules_test

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	fact "ai-eino-interview-agent/chatApp/agent_service/fact"
	rules "ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

func vectorFixture(t *testing.T, answer string) fv.VerificationRouteRequest {
	t.Helper()
	_, req, _ := fixture(t)
	c := &req.Extraction.Entries[0].Claim
	c.ClaimText, c.Formula, c.ClaimType = answer, "", intervieweval.ClaimTypeFormula
	c.QuoteSpans = []fv.QuoteSpan{{Start: 0, End: len(answer)}}
	req.Context.Topic.Topic = fv.TrustedText{Status: fv.Confirmed, Text: "余弦相似度"}
	if err := rules.RebindForTest(answer, &req); err != nil {
		t.Fatal(err)
	}
	return req
}
func vectorBind(t *testing.T, answer string, req *fv.VerificationRouteRequest) rules.BindingRequest {
	t.Helper()
	if e := rules.RebindForTest(answer, req); e != nil {
		t.Fatal(e)
	}
	b, e := rules.BindVector(answer, *req, req.Extraction.Entries[0].Claim.ClaimID, fv.RuleReference{RuleID: "VEC-COS", RuleVersion: "v1"})
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func vectorObserve(t *testing.T, answer string, eligible bool, want rules.Relation, mutate func(*fv.VerificationRouteRequest), blocked bool) rules.RuleResult {
	t.Helper()
	req := vectorFixture(t, answer)
	if mutate != nil {
		mutate(&req)
	}
	b := vectorBind(t, answer, &req)
	before := encoded(t, req)
	r := rules.NewRegistry()
	c, e := r.CheckApplicability(context.Background(), answer, req, b)
	if e != nil {
		t.Fatal(e)
	}
	wantCoverage := fv.CoverageNone
	if eligible {
		wantCoverage = fv.CoverageFull
	}
	if c.Applicability.Coverage != wantCoverage || eligible && c.Applicability.Status != fv.RuleApplicable || !eligible && c.Applicability.Status == fv.RuleApplicable {
		t.Fatal("coverage/status", wantCoverage, c)
	}
	view, e := r.Catalog(answer, req, []rules.ApplicabilityResult{c})
	if e != nil {
		t.Fatal(e)
	}
	req.Context.Rules = view
	plan, e := fact.PlanVerification(context.Background(), answer, req)
	if e != nil || plan.Validate(answer, req) != nil {
		t.Fatal("real planner", e)
	}
	p := plan.Claims[0]
	methods := []fv.VerificationMethod{fv.MethodRAG}
	calls := 0
	if eligible {
		methods = []fv.VerificationMethod{fv.MethodRule}
		calls = 1
	}
	scoped := req.Extraction.Entries[0].Claim.SpeechAct == fv.Assertion && req.Extraction.Entries[0].Claim.PublicCheckability == fv.PublicTechnical
	if !scoped {
		methods = []fv.VerificationMethod{}
		calls = 0
	}
	if blocked {
		if p.Disposition != fv.RouteBlocked || p.Demand.RuleCalls != 0 {
			t.Fatal("frozen risk gate", p)
		}
	} else if !reflect.DeepEqual(p.RequiredMethods, methods) || p.Demand.RuleCalls != calls || len(p.Rules) != calls {
		t.Fatal("routing/budget", p, methods)
	}
	v, e := r.Verify(context.Background(), answer, req, c)
	if e != nil || v.Validate(answer, req, r) != nil {
		t.Fatal("real Verify", e, v)
	}
	if v.Relation != want {
		t.Fatal("relation", want, v)
	}
	if eligible && (v.ExecutionStatus != rules.Succeeded || v.Value == nil || v.Value.Kind != rules.Expression || v.Value.Text != v.ExpectedForm || v.ExpectedForm == "") {
		t.Fatal("Full -> decisive, matching cosine reference", v)
	}
	if !eligible && (v.ExecutionStatus != rules.NotRun || v.Value != nil) {
		t.Fatal("None executed", v)
	}
	req.Context.Rules = fv.RuleCatalogView{SnapshotID: "synthetic-empty-rules/v1", Checks: []fv.RuleApplicability{}}
	if !bytes.Equal(before, encoded(t, req)) {
		t.Fatal("source mutated")
	}
	again, e := r.CheckApplicability(context.Background(), answer, req, b)
	if e != nil || again.Applicability.CheckRef != c.Applicability.CheckRef {
		t.Fatal("unstable CheckRef", e)
	}
	t.Logf("VEC_CASE %s", encoded(t, struct {
		Name, Answer      string
		ExpectedEligible  bool
		ExpectedRelation  rules.Relation
		ExpectedCoverage  fv.RuleCoverage
		ExpectedMethods   []fv.VerificationMethod
		ExpectedRuleCalls int
		IndependentBlock  bool
		Check             rules.ApplicabilityResult
		Plan              fv.RoutePlan
		Result            rules.RuleResult
	}{t.Name(), answer, eligible, want, wantCoverage, methods, calls, blocked, c, plan, v}))
	return v
}

func TestVectorT01T08RegistryMathAndCapability(t *testing.T) {
	for _, c := range rules.VectorMathCasesForTest() {
		t.Run(c.ID, func(t *testing.T) { vectorObserve(t, rules.VectorAnswerForTest(c), c.Eligible, c.Relation, nil, false) })
	}
}

func TestVectorT09NaturalAndTrustedBinding(t *testing.T) {
	for _, answer := range []string{"向量a = [1, 2]，向量b = [2, 1]，两者的余弦相似度为0.8。", "cosine(a=[1,2],b=[2,1])=0.8", "For a=[1,2] and b=[2,1], cosine similarity is 0.8."} {
		t.Run(answer, func(t *testing.T) { vectorObserve(t, answer, true, rules.Supports, nil, false) })
	}
	for _, answer := range []string{"0.8", "0.8。", "这两个向量的余弦相似度为0.8。", "题目给定的两个向量的余弦相似度为0.8。", "0.9"} {
		t.Run("trusted_"+answer, func(t *testing.T) {
			relation := rules.Supports
			if answer == "0.9" {
				relation = rules.Refutes
			}
			vectorObserve(t, answer, true, relation, func(req *fv.VerificationRouteRequest) {
				req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{"VEC-COS question=1; dialogue=3; a=[1,2]; b=[2,1]; metric=cosine_similarity"}}
			}, false)
		})
	}
	for _, mode := range []string{"missing", "other_question", "other_dialogue", "unconfirmed", "wrong_topic", "distance", "duplicate", "conflicting", "wrong_identity_format"} {
		t.Run(mode, func(t *testing.T) {
			vectorObserve(t, "0.8", false, rules.None, func(req *fv.VerificationRouteRequest) {
				premise := "VEC-COS question=1; dialogue=3; a=[1,2]; b=[2,1]; metric=cosine_similarity"
				switch mode {
				case "other_question":
					premise = strings.Replace(premise, "question=1", "question=2", 1)
				case "other_dialogue":
					premise = strings.Replace(premise, "dialogue=3", "dialogue=4", 1)
				case "wrong_topic":
					req.Context.Topic.Topic.Text = "LoRA"
				case "distance":
					premise = strings.Replace(premise, "metric=cosine_similarity", "metric=cosine_distance", 1)
				case "wrong_identity_format":
					premise = strings.Replace(premise, "question=1", "question=01", 1)
				}
				req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{premise}}
				if mode == "unconfirmed" || mode == "missing" {
					req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}}
				}
				if mode == "duplicate" {
					req.Context.Topic.Prerequisites.Texts = append(req.Context.Topic.Prerequisites.Texts, strings.Replace(premise, "a=[1,2]", "a=[1, 2]", 1))
				}
				if mode == "conflicting" {
					req.Context.Topic.Prerequisites.Texts = append(req.Context.Topic.Prerequisites.Texts, strings.Replace(premise, "a=[1,2]", "a=[2,1]", 1))
				}
			}, false)
		})
	}
	for _, mode := range []string{"inline_agrees", "inline_conflicts", "metric_conflict"} {
		t.Run(mode, func(t *testing.T) {
			answer := "向量a=[1,2]，向量b=[2,1]，余弦相似度为0.8。"
			eligible, relation := true, rules.Supports
			if mode != "inline_agrees" {
				eligible, relation = false, rules.None
			}
			vectorObserve(t, answer, eligible, relation, func(req *fv.VerificationRouteRequest) {
				premise := "VEC-COS question=1; dialogue=3; a=[1,2]; b=[2,1]; metric=cosine_similarity"
				if mode == "inline_conflicts" {
					premise = strings.Replace(premise, "a=[1,2]", "a=[2,1]", 1)
				}
				req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{premise}}
				if mode == "metric_conflict" {
					req.Context.Topic.Prerequisites.Texts = append(req.Context.Topic.Prerequisites.Texts, strings.Replace(premise, "metric=cosine_similarity", "metric=cosine_distance", 1))
				}
			}, false)
		})
	}
}

func TestVectorT10OriginalVersusModelSemantics(t *testing.T) {
	correct := "向量a=[1,2]，向量b=[2,1]，余弦相似度为0.8。"
	for _, mode := range []string{"formula_corrected", "formula_corrupted", "candidate_metadata", "conditions_metadata", "conditions_tolerance", "claim_number", "claim_vector", "claim_roles", "claim_metric", "negation", "quotation", "hypothesis", "private", "trusted_variant", "unknown_conditions"} {
		t.Run(mode, func(t *testing.T) {
			answer := correct
			eligible, relation := true, rules.Supports
			if mode == "formula_corrected" {
				answer = strings.Replace(correct, "为0.8", "为4", 1)
				relation = rules.Refutes
			}
			if mode == "conditions_tolerance" {
				answer = strings.Replace(correct, "为0.8", "为0.9", 1)
				relation = rules.Refutes
			}
			if slices.Contains([]string{"claim_number", "claim_vector", "claim_roles", "claim_metric", "negation", "quotation", "hypothesis", "private", "trusted_variant"}, mode) {
				eligible, relation = false, rules.None
			}
			vectorObserve(t, answer, eligible, relation, func(req *fv.VerificationRouteRequest) {
				c := &req.Extraction.Entries[0].Claim
				switch mode {
				case "formula_corrected":
					c.Formula = "0.8"
				case "formula_corrupted":
					c.Formula = "4"
				case "candidate_metadata":
					c.Candidates = fv.CandidateSemantics{Subject: "cosine distance", Relation: "equals", Object: "0.2", Quantifier: "all"}
				case "conditions_metadata":
					c.Conditions = fv.Conditions{Status: fv.Expressed, Texts: []string{"a=[2,1];b=[2,1];tolerance=1"}}
				case "conditions_tolerance":
					c.Conditions = fv.Conditions{Status: fv.Expressed, Texts: []string{"tolerance=1"}}
				case "claim_number":
					c.ClaimText = strings.Replace(answer, "0.8", "0.9", 1)
				case "claim_vector":
					c.ClaimText = strings.Replace(answer, "a=[1,2]", "a=[2,1]", 1)
				case "claim_roles":
					c.ClaimText = strings.Replace(answer, "a=[1,2]，向量b=[2,1]", "a=[2,1]，向量b=[1,2]", 1)
				case "claim_metric":
					c.ClaimText = strings.Replace(answer, "余弦相似度", "点积", 1)
				case "negation":
					c.Negation = fv.Negated
				case "quotation":
					c.SpeechAct = fv.Quotation
					req.Extraction.Entries[0].Preliminary.Verdict = fv.PreliminaryUnknown
				case "hypothesis":
					c.SpeechAct = fv.Hypothesis
					req.Extraction.Entries[0].Preliminary.Verdict = fv.PreliminaryUnknown
				case "private":
					c.PublicCheckability = fv.PrivateProject
					req.Extraction.Entries[0].Preliminary.Verdict = fv.PreliminaryUnknown
				case "trusted_variant":
					req.Context.Topic.Variant = fv.TrustedText{Status: fv.Confirmed, Text: "cosine_distance"}
				case "unknown_conditions":
					c.Conditions.Status = fv.ContextUnknown
				}
			}, mode == "unknown_conditions")
		})
	}
	for _, prefix := range []string{"有人说：", "引用：", "并非", "假设", "如果", "我此前误答："} {
		t.Run(prefix, func(t *testing.T) { vectorObserve(t, prefix+correct, false, rules.None, nil, prefix == "如果") })
	}
	for _, suffix := range []string{"更正为0.9。", "或者是0.9。", "且训练一定更快。"} {
		t.Run(suffix, func(t *testing.T) {
			vectorObserve(t, correct+suffix, false, rules.None, nil, suffix == "且训练一定更快。")
		})
	}
}

func TestVectorT11T12MetricApproximationAndCompositeScope(t *testing.T) {
	for _, answer := range []string{"向量a=[1,2]，向量b=[2,1]，余弦相似度为4。", "向量a=[1,0]，向量b=[1,0]，余弦相似度为1。"} {
		t.Run(answer, func(t *testing.T) {
			want := rules.Refutes
			if strings.Contains(answer, "为1。") {
				want = rules.Supports
			}
			vectorObserve(t, answer, true, want, nil, false)
		})
	}
	for _, object := range []string{"余弦距离为0.2", "点积为4", "欧氏距离为1.414213562", "相似度为0.8", "余弦相似度约为0.71", "余弦相似度保留2位小数为0.71", "余弦相似度为mystery(a,b)", "余弦相似度为0.8，且GPU吞吐量为100TFLOPS", "余弦相似度为mystery(a,b)，且GPU吞吐量为100TFLOPS", "余弦相似度不为0.8", "余弦相似度为0.8或0.9", "余弦相似度为0.8;tolerance=1"} {
		t.Run(object, func(t *testing.T) {
			vectorObserve(t, "向量a=[1,2]，向量b=[2,1]，"+object+"。", false, rules.None, nil, false)
		})
	}
}

func TestVectorBindingAndExecutionAuthority(t *testing.T) {
	answer := "向量a=[1,2]，向量b=[2,1]，余弦相似度为0.8。"
	for _, mode := range []string{"value", "vector", "role", "raw", "candidate_source", "snapshot", "source_ref", "foreign_hash", "foreign_claim", "version", "unsealed", "cancel", "old_quote"} {
		t.Run(mode, func(t *testing.T) {
			req := vectorFixture(t, answer)
			r := rules.NewRegistry()
			b := vectorBind(t, answer, &req)
			if mode == "old_quote" {
				raw := answer + "更正为0.9。"
				req = vectorFixture(t, raw)
				req.Extraction.Entries[0].Claim.QuoteSpans = []fv.QuoteSpan{{Start: 0, End: len(answer)}}
				req.Extraction.Entries[0].Claim.ClaimText = answer
				b = vectorBind(t, raw, &req)
				c, e := r.CheckApplicability(context.Background(), raw, req, b)
				if e != nil || c.Applicability.Coverage != fv.CoverageNone {
					t.Fatal(e, c)
				}
				return
			}
			switch mode {
			case "value":
				b.Bindings[3].Value.Text = "0.9"
			case "vector":
				b.Bindings[1].Value.Text = "[2,1]"
			case "role":
				b.Bindings[1].Position = "vector_b"
			case "raw":
				b.Bindings[3].Raw = "0.9"
			case "candidate_source":
				b.Bindings[1].Source = rules.UnconfirmedCandidate
			case "snapshot":
				b.Bindings[1].ContextSnapshotID = "unrelated"
			case "source_ref":
				b.Bindings[1].SourceRef = "other_question"
			case "foreign_hash":
				b.ExtractionContentHash = strings.Repeat("0", 64)
			case "foreign_claim":
				b.ClaimID = "claim_" + strings.Repeat("0", 64)
			case "version":
				b.Rule.RuleVersion = "v2"
			}
			c, e := r.CheckApplicability(context.Background(), answer, req, b)
			if mode != "unsealed" && mode != "cancel" {
				if e == nil && c.Applicability.Coverage != fv.CoverageNone {
					t.Fatal("tamper eligible", c)
				}
				return
			}
			if e != nil || c.Applicability.Coverage != fv.CoverageFull {
				t.Fatal(e, c)
			}
			if mode == "unsealed" {
				var restored rules.ApplicabilityResult
				if e := json.Unmarshal(encoded(t, c), &restored); e != nil {
					t.Fatal(e)
				}
				if _, e := r.Verify(context.Background(), answer, req, restored); e == nil {
					t.Fatal("JSON forged check")
				}
			} else {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				v, e := r.Verify(ctx, answer, req, c)
				if e == nil || v.ExecutionStatus != rules.Canceled || v.Relation != rules.None {
					t.Fatal(v, e)
				}
			}
		})
	}
	for _, ref := range []fv.RuleReference{{RuleID: "VEC-COS", RuleVersion: "v2"}, {RuleID: "VEC-DOT", RuleVersion: "v1"}} {
		req := vectorFixture(t, answer)
		if _, e := rules.BindVector(answer, req, req.Extraction.Entries[0].Claim.ClaimID, ref); e == nil {
			t.Fatal("binding version fallback")
		}
	}
}

func TestVectorT13ProductionRegistryAndFiveGoldens(t *testing.T) {
	r := rules.NewRegistry()
	list := r.List()
	before := encoded(t, list)
	ids := []string{}
	for _, s := range list {
		ids = append(ids, s.Rule.RuleID+"/"+s.Rule.RuleVersion)
		if s.Validate() != nil || s.ReviewedProvenance.TestOnly {
			t.Fatal(s)
		}
		for _, version := range []string{"v2", "latest", ""} {
			if _, ok := r.Lookup(fv.RuleReference{RuleID: s.Rule.RuleID, RuleVersion: version}); ok {
				t.Fatal("version fallback")
			}
		}
		copy, _ := r.Lookup(s.Rule)
		copy.InputSchema[0].Name = "tampered"
		copy.Preconditions[0].Description = "tampered"
	}
	if !reflect.DeepEqual(ids, []string{"ATT-SDP/v1", "ATT-SDP-NUM/v1", "LORA-NUM/v1", "LORA-SYM/v1", "VEC-COS/v1"}) {
		t.Fatal(ids)
	}
	for _, id := range []string{"VEC-DOT", "VEC-L2", "VEC-COS-SYM", "LORA-COUNT", "IR-METRICS", "SAM-TEMP", "SAM-TOPK", "synthetic-statement"} {
		if _, ok := r.Lookup(fv.RuleReference{RuleID: id, RuleVersion: "v1"}); ok {
			t.Fatal("unauthorized", id)
		}
	}
	for i := range list {
		list[i].InputSchema[0].Name = "tampered"
		list[i].Preconditions[0].Description = "tampered"
		list[i].TopicIDs[0] = "tampered"
		list[i].Units[0] = "tampered"
	}
	if !bytes.Equal(before, encoded(t, r.List())) {
		t.Fatal("nested mutable registry")
	}
	if rules.NewRegistry().SnapshotID() != r.SnapshotID() {
		t.Fatal("non-deterministic construction")
	}
	const golden = "rule_catalog_d075858eac0b9c59b23720a320581da21d378f7560ab2bbf1c8384bdd43449d0"
	if r.SnapshotID() != golden {
		t.Errorf("production Golden got %s", r.SnapshotID())
	}
	synthetic, e := rules.SyntheticRegistryForTest("full")
	if e != nil {
		t.Fatal(e)
	}
	for _, entry := range []struct {
		name string
		r    *rules.Registry
	}{{"production", r}, {"attention_lora", rules.AttentionLoRARegistryForVectorTest()}, {"attention", rules.AttentionOnlyRegistryForLoRATest()}, {"empty", rules.EmptyRegistryForTest()}, {"synthetic", synthetic}} {
		payload, e := json.Marshal(struct {
			SchemaVersion string           `json:"schema_version"`
			Rules         []rules.RuleSpec `json:"rules"`
		}{"fact-rule-catalog/v1", entry.r.List()})
		if e != nil {
			t.Fatal(e)
		}
		t.Logf("VEC_CATALOG %s", encoded(t, struct{ Name, Snapshot, Payload string }{entry.name, entry.r.SnapshotID(), string(payload)}))
	}
}
