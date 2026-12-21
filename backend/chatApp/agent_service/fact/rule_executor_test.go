package fact

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

type executorFixture struct {
	answer          string
	req             fv.VerificationRouteRequest
	registry        *rules.Registry
	checks          []rules.ApplicabilityResult
	applicabilityNS int64
}

func executorRefresh(t *testing.T, answer string, req *fv.VerificationRouteRequest) {
	t.Helper()
	for i := range req.Extraction.Entries {
		c := &req.Extraction.Entries[i].Claim
		c.Ordinal = i
		c.InputRef = req.Extraction.InputRef
		id, e := fv.GenerateClaimID(answer, *c)
		if e != nil {
			t.Fatal(e)
		}
		c.ClaimID = id
	}
	h, e := fv.ContentHash(answer, req.Extraction)
	if e != nil {
		t.Fatal(e)
	}
	req.ExtractionContentHash = h
}

func newExecutorFixture(t *testing.T, answer, id string, n int, change func(*fv.VerificationRouteRequest)) executorFixture {
	t.Helper()
	d := neutralRiskDraft(answer)
	d.Claims[0].Claim = answer
	d.Claims[0].ClaimType = "formula"
	req := verificationRiskFixture(t, answer, d)
	verificationRouteKnowledge(&req, fv.KnowledgeAvailable)
	topic := "Attention"
	if strings.HasPrefix(id, "LORA") {
		topic = "LoRA"
	}
	if id == "VEC-COS" {
		topic = "余弦相似度"
	}
	req.Context.Topic.Topic = fv.TrustedText{Status: fv.Confirmed, Text: topic}
	for len(req.Extraction.Entries) < n {
		req.Extraction.Entries = append(req.Extraction.Entries, req.Extraction.Entries[0])
	}
	if change != nil {
		change(&req)
	}
	executorRefresh(t, answer, &req)
	r := rules.NewRegistry()
	checks := []rules.ApplicabilityResult{}
	var elapsed int64
	for _, entry := range req.Extraction.Entries {
		ref := fv.RuleReference{RuleID: id, RuleVersion: "v1"}
		var b rules.BindingRequest
		var e error
		switch {
		case strings.HasPrefix(id, "ATT"):
			b, e = rules.BindAttention(answer, req, entry.Claim.ClaimID, ref)
		case strings.HasPrefix(id, "LORA"):
			b, e = rules.BindLoRA(answer, req, entry.Claim.ClaimID, ref)
		default:
			b, e = rules.BindVector(answer, req, entry.Claim.ClaimID, ref)
		}
		if e != nil {
			t.Fatal(e)
		}
		start := time.Now()
		c, e := r.CheckApplicability(context.Background(), answer, req, b)
		elapsed += time.Since(start).Nanoseconds()
		if e != nil {
			t.Fatal(e)
		}
		checks = append(checks, c)
	}
	cat, e := r.Catalog(answer, req, checks)
	if e != nil {
		t.Fatal(e)
	}
	req.Context.Rules = cat
	return executorFixture{answer, req, r, checks, elapsed}
}

func executorReady(t *testing.T, f executorFixture) (*RuleExecutor, *VerificationBudgetLedger) {
	t.Helper()
	l, e := NewVerificationBudgetLedger(context.Background(), f.answer, f.req)
	if e != nil {
		t.Fatal(e)
	}
	x, e := NewRuleExecutor(f.registry, l, f.checks)
	if e != nil {
		t.Fatal(e)
	}
	return x, l
}
func executorRuleCalls(b fv.BudgetSnapshot) int {
	n := 0
	for _, f := range b.Facts {
		n += f.RuleCalls
	}
	return n
}
func executorSameBudget(t *testing.T, l *VerificationBudgetLedger, want fv.BudgetSnapshot, revision uint64) {
	t.Helper()
	got, rev := l.Snapshot()
	if !verificationSameCharges(want, got) || rev != revision {
		t.Fatal("unexpected charge/revision", want, got, revision, rev)
	}
	verificationLedgerInvariant(t, l)
}
func executorOneTask(t *testing.T, r VerificationReservation) VerificationTask {
	t.Helper()
	tasks := verificationTasksOf(r, VerificationRuleTask)
	if len(tasks) != 1 {
		t.Fatal("rule tasks", r.Tasks)
	}
	return tasks[0]
}

func TestRuleExecutorT01FiveRealRulesAndCosts(t *testing.T) {
	for _, tc := range []struct{ id, right, wrong string }{
		{"ATT-SDP", "标准Attention的分母为sqrt(d_k)。", "标准Attention的分母为d_k。"},
		{"ATT-SDP-NUM", "标准Attention中，d_k=64，分母为8。", "标准Attention中，d_k=64，分母为64。"},
		{"LORA-SYM", "标准LoRA单层(positive-integers;layout=BA)的A/B总参数量一般为r*(d_in+d_out)。", "标准LoRA单层(positive-integers;layout=BA)的A/B总参数量一般为r*d_in。"},
		{"LORA-NUM", "标准LoRA单层(d_in=4096;d_out=4096;r=8;layout=BA)的A/B总参数量为65536。", "标准LoRA单层(d_in=4096;d_out=4096;r=8;layout=BA)的A/B总参数量为32768。"},
		{"VEC-COS", "向量a=[1,2]，向量b=[2,1]，余弦相似度为0.8。", "向量a=[1,2]，向量b=[2,1]，余弦相似度为4。"},
	} {
		for _, correct := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/correct_%t", tc.id, correct), func(t *testing.T) {
				answer := tc.right
				want := rules.Supports
				if !correct {
					answer, want = tc.wrong, rules.Refutes
				}
				f := newExecutorFixture(t, answer, tc.id, 1, nil)
				x, l := executorReady(t, f)
				before, rev := l.Snapshot()
				start := time.Now()
				p := verificationTestProposal(t, l)
				prepareNS := time.Since(start).Nanoseconds()
				executorSameBudget(t, l, before, rev)
				if !reflect.DeepEqual(p.Plan.Claims[0].RequiredMethods, []fv.VerificationMethod{fv.MethodRule}) {
					t.Fatal(p.Plan)
				}
				start = time.Now()
				r := verificationTestReserve(t, l, "real", p)
				reserveNS := time.Since(start).Nanoseconds()
				task := executorOneTask(t, r)
				reserved, resRev := l.Snapshot()
				if executorRuleCalls(reserved) != executorRuleCalls(before)+1 || resRev != rev+1 {
					t.Fatal("reserve count", reserved, resRev)
				}
				start = time.Now()
				out, e := x.Execute(context.Background(), "real", task.ID)
				executeNS := time.Since(start).Nanoseconds()
				if e != nil || out.State != VerificationSucceeded || out.Result == nil || out.Result.Relation != want || out.Result.ExecutionStatus != rules.Succeeded || out.CheckRef != f.checks[0].Applicability.CheckRef {
					t.Fatal("real integration", e, out)
				}
				if out.ReservationID != r.ID || out.TaskID != task.ID || out.ClaimID != task.ClaimID || out.Rule != task.Rule {
					t.Fatal("result identity", out)
				}
				executorSameBudget(t, l, reserved, resRev)
				verificationTaskState(t, l, r, task, VerificationSucceeded)
				if again, e := x.Execute(context.Background(), "real", task.ID); !errors.Is(e, ErrVerificationTask) || again.Result != nil {
					t.Fatal("repeated execution", again, e)
				}
				replay := verificationTestReserve(t, l, "real", p)
				if replay.ID != r.ID {
					t.Fatal("reserve replay")
				}
				executorSameBudget(t, l, reserved, resRev)
				t.Logf("RULE_EXEC_REAL %s", verificationRouteJSON(t, struct {
					Name, Answer                                     string
					Check                                            rules.ApplicabilityResult
					Plan                                             fv.RoutePlan
					Reservation                                      VerificationReservation
					Output                                           RuleExecutionResult
					Before, Reserved, After                          fv.BudgetSnapshot
					ApplicabilityNS, PrepareNS, ReserveNS, ExecuteNS int64
				}{t.Name(), answer, f.checks[0], p.Plan, r, out, before, reserved, func() fv.BudgetSnapshot { v, _ := l.Snapshot(); return v }(), f.applicabilityNS, prepareNS, reserveNS, executeNS}))
			})
		}
	}
}

func TestRuleExecutorT02MultipleTasksAndOwnership(t *testing.T) {
	f := newExecutorFixture(t, "向量a=[1,2]，向量b=[2,1]，余弦相似度为0.8。", "VEC-COS", 2, nil)
	x, l := executorReady(t, f)
	r := verificationTestReserve(t, l, "two", verificationTestProposal(t, l))
	tasks := verificationTasksOf(r, VerificationRuleTask)
	if len(tasks) != 2 || tasks[0].ClaimID == tasks[1].ClaimID {
		t.Fatal(tasks)
	}
	b, rev := l.Snapshot()
	if executorRuleCalls(b) != 2 {
		t.Fatal(b)
	}
	// Original caller-owned source, checks and receipt are not execution authority.
	f.req.Extraction.Entries[0].Claim.ClaimText = "tampered"
	f.checks[0].Input.Bindings[0].Value.Text = "tampered"
	r.Tasks[0].ClaimID = "tampered"
	for _, task := range tasks {
		out, e := x.Execute(context.Background(), "two", task.ID)
		if e != nil || out.Result == nil || out.ClaimID != task.ClaimID || out.Result.Relation != rules.Supports {
			t.Fatal(out, e)
		}
		out.Result.Check.Input.Bindings[0].Value.Text = "tampered returned value"
		out.Result.Derivation[0] = "tampered returned proof"
		if e := x.checks[ruleExecutionKey{task.ClaimID, task.Rule}].Validate(l.answer, l.req, x.registry); e != nil {
			t.Fatal("executor retained data mutated", e)
		}
	}
	executorSameBudget(t, l, b, rev)
}

func TestRuleExecutorT02DifferentRulePlanBinding(t *testing.T) {
	// Controlled routing metadata exercises a multi-rule committed plan. Frozen
	// domain parsers require whole-answer statements and do not jointly parse a
	// mixed-domain answer. This is an authorization-unit test, not fake E2E math;
	// T01 independently executes every real sealed production rule above.
	answer, req := verificationBudgetFixture(t, "rule", "rule")
	for i, id := range []string{"ATT-SDP", "LORA-NUM"} {
		req.Context.Rules.Checks[i].Rule = fv.RuleReference{RuleID: id, RuleVersion: "v1"}
		req.Context.Rules.Checks[i].CheckRef = fmt.Sprintf("controlled-check-%d", i)
	}
	r := rules.NewRegistry()
	req.Context.Rules.SnapshotID = r.SnapshotID()
	l, e := NewVerificationBudgetLedger(context.Background(), answer, req)
	if e != nil {
		t.Fatal(e)
	}
	receipt := verificationTestReserve(t, l, "mixed", verificationTestProposal(t, l))
	tasks := verificationTasksOf(receipt, VerificationRuleTask)
	x := &RuleExecutor{registry: r, ledger: l, checks: map[ruleExecutionKey]rules.ApplicabilityResult{}}
	for _, app := range req.Context.Rules.Checks {
		x.checks[ruleExecutionKey{app.ClaimID, app.Rule}] = rules.ApplicabilityResult{Applicability: app, Input: rules.RuleInput{InputRef: req.Extraction.InputRef, ExtractionContentHash: req.ExtractionContentHash, ClaimID: app.ClaimID, Rule: app.Rule, CatalogSnapshotID: r.SnapshotID()}}
	}
	if len(tasks) != 2 || tasks[0].Rule == tasks[1].Rule {
		t.Fatal(tasks)
	}
	for _, task := range tasks {
		a, e := x.authorize("mixed", task.ID)
		if e != nil || a.check.Applicability.ClaimID != task.ClaimID || a.check.Applicability.Rule != task.Rule || a.check.Applicability.CheckRef == "" {
			t.Fatal(a, e)
		}
	}
	// The public constructor must NOT accept these artificial metadata as seals.
	checks := []rules.ApplicabilityResult{}
	for _, app := range req.Context.Rules.Checks {
		checks = append(checks, rules.ApplicabilityResult{Applicability: app})
	}
	if _, e := NewRuleExecutor(r, l, checks); e == nil {
		t.Fatal("controlled metadata became execution authority")
	}
	t.Log("RULE_EXEC_MIXED_MAPPING actual Prepare/Reserve; two distinct rule/claim/check bindings; no math execution or published evidence from artificial checks")
}

func TestRuleExecutorT03ConstructorAuthority(t *testing.T) {
	for _, mode := range []string{"nil_registry", "nil_ledger", "zero_ledger", "other_registry", "json_seal", "claim", "rule", "checkref", "missing_check", "foreign_attempt", "catalog_checkref", "catalog_missing", "oversized_checks"} {
		t.Run(mode, func(t *testing.T) {
			f := newExecutorFixture(t, "标准Attention的分母为sqrt(d_k)。", "ATT-SDP", 1, nil)
			r := f.registry
			checks := f.checks
			if mode == "foreign_attempt" {
				f.req.Extraction.InputRef.AttemptID = "another-attempt"
				executorRefresh(t, f.answer, &f.req)
				f.req.Context.Rules.Checks[0].ClaimID = f.req.Extraction.Entries[0].Claim.ClaimID
			}
			if mode == "catalog_checkref" {
				f.req.Context.Rules.Checks[0].CheckRef = "different_check"
			}
			if mode == "catalog_missing" {
				f.req.Context.Rules.Checks = []fv.RuleApplicability{}
			}
			l, e := NewVerificationBudgetLedger(context.Background(), f.answer, f.req)
			if e != nil {
				t.Fatal(e)
			}
			before, rev := l.Snapshot()
			switch mode {
			case "nil_registry":
				r = nil
			case "nil_ledger":
				l = nil
			case "zero_ledger":
				l = &VerificationBudgetLedger{}
			case "other_registry":
				r = rules.NewRegistry()
			case "json_seal":
				var copied []rules.ApplicabilityResult
				if e := json.Unmarshal(verificationRouteJSON(t, checks), &copied); e != nil {
					t.Fatal(e)
				}
				checks = copied
			case "claim":
				checks[0].Applicability.ClaimID = "claim_" + strings.Repeat("0", 64)
			case "rule":
				checks[0].Applicability.Rule.RuleID = "VEC-COS"
			case "checkref":
				checks[0].Applicability.CheckRef = "forged_check"
			case "missing_check":
				checks = []rules.ApplicabilityResult{}
			case "oversized_checks":
				checks = make([]rules.ApplicabilityResult, fv.MaxRoutingRuleChecks+1)
			}
			if _, e := NewRuleExecutor(r, l, checks); e == nil {
				t.Fatal("untrusted constructor accepted", mode)
			}
			if l != nil && l.id != 0 {
				executorSameBudget(t, l, before, rev)
			}
		})
	}
}

func TestRuleExecutorT03TaskAuthority(t *testing.T) {
	for _, mode := range []string{"unreserved", "foreign_request", "foreign_task", "select_task", "evidence_task", "wrong_claim", "wrong_rule", "wrong_selected_check"} {
		t.Run(mode, func(t *testing.T) {
			f := newExecutorFixture(t, "标准Attention的分母为sqrt(d_k)，且GPU吞吐量为100TFLOPS。", "ATT-SDP", 1, nil)
			x, l := executorReady(t, f)
			if mode == "unreserved" {
				before, rev := l.Snapshot()
				if v, e := x.Execute(context.Background(), "none", "no_task"); e == nil || v.Result != nil {
					t.Fatal(v, e)
				}
				executorSameBudget(t, l, before, rev)
				return
			}
			r := verificationTestReserve(t, l, "auth", verificationTestProposal(t, l))
			task := executorOneTask(t, r)
			requestID, taskID := "auth", task.ID
			switch mode {
			case "foreign_request":
				requestID = "other_request"
			case "foreign_task":
				_, other := executorReady(t, f)
				rr := verificationTestReserve(t, other, "auth", verificationTestProposal(t, other))
				taskID = executorOneTask(t, rr).ID
			case "select_task":
				taskID = verificationTasksOf(r, VerificationSelectTask)[0].ID
			case "evidence_task":
				taskID = verificationTasksOf(r, VerificationEvidenceTask)[0].ID
			case "wrong_claim":
				l.mu.Lock()
				l.tasks[task.ID].ClaimID = "claim_" + strings.Repeat("0", 64)
				l.mu.Unlock()
			case "wrong_rule":
				l.mu.Lock()
				l.tasks[task.ID].Rule = fv.RuleReference{RuleID: "VEC-COS", RuleVersion: "v1"}
				l.mu.Unlock()
			case "wrong_selected_check":
				l.mu.Lock()
				l.reservations["auth"].proposal.Plan.Context.Rules.Checks[0].CheckRef = "other_check"
				l.mu.Unlock()
			}
			before, rev := l.Snapshot()
			if v, e := x.Execute(context.Background(), requestID, taskID); e == nil || v.Result != nil {
				t.Fatal("bad identity executed", v, e)
			}
			for _, item := range r.Tasks {
				verificationTaskState(t, l, r, item, VerificationReserved)
			}
			executorSameBudget(t, l, before, rev)
		})
	}
}

func TestRuleExecutorT04ConcurrentOnce(t *testing.T) {
	f := newExecutorFixture(t, "向量a=[1,2]，向量b=[2,1]，余弦相似度为0.8。", "VEC-COS", 1, nil)
	x, l := executorReady(t, f)
	r := verificationTestReserve(t, l, "concurrent", verificationTestProposal(t, l))
	task := executorOneTask(t, r)
	budget, revision := l.Snapshot()
	const n = 32
	start := make(chan struct{})
	ready := sync.WaitGroup{}
	ready.Add(n)
	done := sync.WaitGroup{}
	done.Add(n)
	type observed struct {
		out RuleExecutionResult
		err error
	}
	results := make(chan observed, n)
	for i := 0; i < n; i++ {
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			out, e := x.Execute(context.Background(), "concurrent", task.ID)
			results <- observed{out, e}
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()
	close(results)
	success, rejected := 0, 0
	for r := range results {
		if r.err == nil {
			success++
			if r.out.Result == nil || r.out.Result.Relation != rules.Supports {
				t.Fatal(r)
			}
		} else {
			rejected++
			if !errors.Is(r.err, ErrVerificationTask) || r.out.Result != nil {
				t.Fatal(r)
			}
		}
	}
	if success != 1 || rejected != n-1 {
		t.Fatal(success, rejected)
	}
	verificationTaskState(t, l, r, task, VerificationSucceeded)
	executorSameBudget(t, l, budget, revision)
	t.Logf("RULE_EXEC_CONCURRENT contenders=%d authorized_verify_and_published=%d rejected=%d RuleCalls=1 no_sleep=true", n, success, rejected)
}

func TestRuleExecutorT05PreExecutionCancellation(t *testing.T) {
	for _, mode := range []string{"cancel", "deadline", "nil_context"} {
		t.Run(mode, func(t *testing.T) {
			f := newExecutorFixture(t, "标准Attention的分母为sqrt(d_k)。", "ATT-SDP", 1, nil)
			x, l := executorReady(t, f)
			r := verificationTestReserve(t, l, "cancel", verificationTestProposal(t, l))
			task := executorOneTask(t, r)
			before, rev := l.Snapshot()
			var ctx context.Context
			var cancel context.CancelFunc
			if mode == "cancel" {
				ctx, cancel = context.WithCancel(context.Background())
				cancel()
			} else if mode == "deadline" {
				ctx, cancel = context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
				defer cancel()
			}
			if v, e := x.Execute(ctx, "cancel", task.ID); e == nil || v.Result != nil {
				t.Fatal(v, e)
			}
			verificationTaskState(t, l, r, task, VerificationReserved)
			executorSameBudget(t, l, before, rev)
		})
	}
}

func TestRuleExecutorT05ControlledFailuresAndPublication(t *testing.T) {
	// No production callback injection seam. These controlled callbacks use the
	// real ledger and Registry and the executor's actual validation/publication
	// helpers to exercise outcomes the five deterministic rules cannot synthesize.
	for _, mode := range []string{"error", "panic", "invalid_result", "late_cancel", "late_deadline", "insufficient", "missing_payload"} {
		t.Run(mode, func(t *testing.T) {
			f := newExecutorFixture(t, "标准Attention的分母为sqrt(d_k)。", "ATT-SDP", 1, nil)
			l, clock := verificationTestLedger(t, f.answer, f.req)
			x, e := NewRuleExecutor(f.registry, l, f.checks)
			if e != nil {
				t.Fatal(e)
			}
			r := verificationTestReserve(t, l, "controlled", verificationTestProposal(t, l))
			task := executorOneTask(t, r)
			a, e := x.authorize("controlled", task.ID)
			if e != nil {
				t.Fatal(e)
			}
			before, rev := l.Snapshot()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var provisional *rules.RuleResult
			failure := errors.New("controlled verifier failure")
			err := l.RunReserved(ctx, r.ID, task.ID, func(runCtx context.Context) error {
				v, e := x.registry.Verify(runCtx, l.answer, l.req, a.check)
				if e != nil {
					return e
				}
				provisional = &v
				switch mode {
				case "error":
					return failure
				case "panic":
					panic("controlled verifier panic")
				case "invalid_result":
					v.Value = nil
					return x.validateResult(v, a.check)
				case "late_cancel":
					cancel()
				case "late_deadline":
					clock.advance(l.deadline.Sub(clock.now()) + time.Millisecond)
				case "insufficient":
					v.Relation = rules.Insufficient
					v.ExpectedForm = ""
					v.Value = nil
					v.Derivation = []string{}
				case "missing_payload":
					provisional = nil
				}
				return x.validateResult(v, a.check)
			})
			out, publishErr := x.publish(a, provisional, err)
			wantState := VerificationFailed
			if mode == "late_cancel" || mode == "late_deadline" {
				wantState = VerificationCanceled
			}
			if mode == "insufficient" || mode == "missing_payload" {
				wantState = VerificationSucceeded
			}
			if out.State != wantState {
				t.Fatal(mode, out, err, publishErr)
			}
			if mode == "insufficient" {
				if publishErr != nil || out.Result == nil || out.Result.Relation != rules.Insufficient || out.Result.Value != nil {
					t.Fatal(out, publishErr)
				}
			} else if publishErr == nil || out.Result != nil {
				t.Fatal("failed/late payload published", out, err, publishErr)
			}
			if mode == "error" && !errors.Is(publishErr, failure) || mode == "panic" && !errors.Is(publishErr, ErrVerificationPanic) || mode == "late_cancel" && !errors.Is(publishErr, context.Canceled) || mode == "late_deadline" && !errors.Is(publishErr, context.DeadlineExceeded) {
				t.Fatal("error propagation", mode, publishErr)
			}
			if _, e := x.Execute(context.Background(), "controlled", task.ID); e == nil {
				t.Fatal("terminal task retried")
			}
			executorSameBudget(t, l, before, rev)
			t.Logf("RULE_EXEC_CONTROLLED case=%s state=%s provisional_math=%t published=%t error=%v", mode, out.State, provisional != nil, out.Result != nil, publishErr)
		})
	}
}

func TestRuleExecutorT05InFlightCancellationBarrier(t *testing.T) {
	f := newExecutorFixture(t, "标准Attention的分母为sqrt(d_k)。", "ATT-SDP", 1, nil)
	x, l := executorReady(t, f)
	r := verificationTestReserve(t, l, "inflight", verificationTestProposal(t, l))
	task := executorOneTask(t, r)
	a, e := x.authorize("inflight", task.ID)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	verified, release := make(chan struct{}), make(chan struct{})
	done := make(chan struct {
		out RuleExecutionResult
		err error
	}, 1)
	go func() {
		var payload *rules.RuleResult
		err := l.RunReserved(ctx, r.ID, task.ID, func(runCtx context.Context) error {
			v, e := x.registry.Verify(runCtx, l.answer, l.req, a.check)
			if e != nil {
				return e
			}
			payload = &v
			close(verified)
			<-release
			return x.validateResult(v, a.check)
		})
		out, e := x.publish(a, payload, err)
		done <- struct {
			out RuleExecutionResult
			err error
		}{out, e}
	}()
	verificationAwaitSignal(t, verified)
	verificationTaskState(t, l, r, task, VerificationRunning)
	cancel()
	close(release)
	select {
	case got := <-done:
		if !errors.Is(got.err, context.Canceled) || got.out.State != VerificationCanceled || got.out.Result != nil {
			t.Fatal(got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("barrier completion")
	}
	t.Log("RULE_EXEC_LATE_VERIFIED cancellation occurred after real Verify; ledger canceled; no math result published; channel barriers, no sleep")
}

func TestRuleExecutorT06FrozenRoutes(t *testing.T) {
	for _, mode := range []string{"full", "partial", "partial_refutes", "none", "risk", "budget"} {
		t.Run(mode, func(t *testing.T) {
			answer := "标准Attention的分母为sqrt(d_k)。"
			if mode == "partial" {
				answer = "标准Attention的分母为sqrt(d_k)，且GPU吞吐量为100TFLOPS。"
			}
			if mode == "partial_refutes" {
				answer = "标准Attention的分母为d_k，且GPU吞吐量为100TFLOPS。"
			}
			if mode == "none" {
				answer = "标准Attention的分母为mystery(d_k)。"
			}
			f := newExecutorFixture(t, answer, "ATT-SDP", 1, func(req *fv.VerificationRouteRequest) {
				if mode == "risk" {
					req.Extraction.Entries[0].Claim.Conditions.Status = fv.ContextUnknown
				}
				if mode == "budget" {
					req.Context.Policy.Budget.MaxRuleCalls = 0
				}
			})
			x, l := executorReady(t, f)
			before, rev := l.Snapshot()
			p := verificationTestProposal(t, l)
			r, e := l.Reserve(context.Background(), "routes", p)
			if mode == "risk" || mode == "budget" {
				if !errors.Is(e, ErrVerificationNoTasks) {
					t.Fatal("blocked/deferred reserved", e, r)
				}
				if v, e := x.Execute(context.Background(), "routes", "invented"); e == nil || v.Result != nil {
					t.Fatal(v, e)
				}
				executorSameBudget(t, l, before, rev)
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			tasks := verificationTasksOf(r, VerificationRuleTask)
			if mode == "none" {
				if len(tasks) != 0 || executorRuleCalls(func() fv.BudgetSnapshot { v, _ := l.Snapshot(); return v }()) != 0 {
					t.Fatal(r)
				}
				for _, task := range r.Tasks {
					if v, e := x.Execute(context.Background(), "routes", task.ID); e == nil || v.Result != nil {
						t.Fatal(v, e)
					}
					verificationTaskState(t, l, r, task, VerificationReserved)
				}
				return
			}
			task := executorOneTask(t, r)
			out, e := x.Execute(context.Background(), "routes", task.ID)
			if e != nil || out.Result == nil {
				t.Fatal(e, out)
			}
			if mode == "partial" || mode == "partial_refutes" {
				want := rules.Supports
				if mode == "partial_refutes" {
					want = rules.Refutes
				}
				if out.Result.Relation != want || out.Result.Check.Input.Coverage.Coverage != fv.CoveragePartial || len(out.Result.Check.Input.Coverage.Uncovered) == 0 {
					t.Fatal("partial scope", out)
				}
				for _, item := range r.Tasks {
					if item.Kind != VerificationRuleTask {
						verificationTaskState(t, l, r, item, VerificationReserved)
					}
				}
			}
			t.Logf("RULE_EXEC_ROUTE case=%s coverage=%s required=%v rule_calls=%d result=%s rag_executed=false", mode, p.Plan.Claims[0].RuleCoverage, p.Plan.Claims[0].RequiredMethods, p.Plan.Claims[0].Demand.RuleCalls, out.Result.Relation)
		})
	}
}

func TestRuleExecutorT07BatchedCosts(t *testing.T) {
	// Windows can quantize a short individual interval to zero. Aggregate a
	// fixed small sample instead of asserting an unjustified timing threshold.
	const n = 64
	for _, tc := range []struct{ id, answer string }{
		{"ATT-SDP-NUM", "标准Attention中，d_k=64，分母为8。"},
		{"LORA-NUM", "标准LoRA单层(d_in=4096;d_out=4096;r=8;layout=BA)的A/B总参数量为65536。"},
		{"VEC-COS", "向量a=[1,2]，向量b=[2,1]，余弦相似度为0.8。"},
	} {
		fixtures := make([]executorFixture, n)
		executors := make([]*RuleExecutor, n)
		ledgers := make([]*VerificationBudgetLedger, n)
		bindings := make([]rules.BindingRequest, n)
		proposals := make([]VerificationProposal, n)
		receipts := make([]VerificationReservation, n)
		for i := 0; i < n; i++ {
			fixtures[i] = newExecutorFixture(t, tc.answer, tc.id, 1, func(req *fv.VerificationRouteRequest) {
				req.Extraction.InputRef.AttemptID = fmt.Sprintf("cost-%s-%d", tc.id, i)
			})
			executors[i], ledgers[i] = executorReady(t, fixtures[i])
			f := fixtures[i]
			ref := fv.RuleReference{RuleID: tc.id, RuleVersion: "v1"}
			var e error
			switch tc.id {
			case "ATT-SDP-NUM":
				bindings[i], e = rules.BindAttention(f.answer, f.req, f.req.Extraction.Entries[0].Claim.ClaimID, ref)
			case "LORA-NUM":
				bindings[i], e = rules.BindLoRA(f.answer, f.req, f.req.Extraction.Entries[0].Claim.ClaimID, ref)
			default:
				bindings[i], e = rules.BindVector(f.answer, f.req, f.req.Extraction.Entries[0].Claim.ClaimID, ref)
			}
			if e != nil {
				t.Fatal(e)
			}
		}
		start := time.Now()
		for i, f := range fixtures {
			if _, e := f.registry.CheckApplicability(context.Background(), f.answer, f.req, bindings[i]); e != nil {
				t.Fatal(e)
			}
		}
		app := time.Since(start).Nanoseconds()
		start = time.Now()
		for i, l := range ledgers {
			p, e := l.Prepare(context.Background())
			if e != nil {
				t.Fatal(e)
			}
			proposals[i] = p
			b, rev := l.Snapshot()
			if executorRuleCalls(b) != 0 || rev != 0 {
				t.Fatal("prepare charged")
			}
		}
		prepare := time.Since(start).Nanoseconds()
		start = time.Now()
		for i, l := range ledgers {
			r, e := l.Reserve(context.Background(), "cost", proposals[i])
			if e != nil {
				t.Fatal(e)
			}
			receipts[i] = r
		}
		reserve := time.Since(start).Nanoseconds()
		start = time.Now()
		for i, x := range executors {
			out, e := x.Execute(context.Background(), "cost", executorOneTask(t, receipts[i]).ID)
			if e != nil || out.Result == nil || out.Result.Relation != rules.Supports {
				t.Fatal(out, e)
			}
		}
		execute := time.Since(start).Nanoseconds()
		for _, l := range ledgers {
			b, rev := l.Snapshot()
			if executorRuleCalls(b) != 1 || rev != 1 {
				t.Fatal("execute charged", b, rev)
			}
		}
		t.Logf("RULE_EXEC_COST_BATCH rule=%s samples=%d independent_attempts=true applicability_total_ns=%d prepare_total_ns=%d reserve_total_ns=%d execute_total_ns=%d per_sample_ns=[%d,%d,%d,%d] formal_rule_calls_per_attempt=[0,0,1,1] preflight_math_not_formal_evidence=true", tc.id, n, app, prepare, reserve, execute, app/n, prepare/n, reserve/n, execute/n)
	}
}
