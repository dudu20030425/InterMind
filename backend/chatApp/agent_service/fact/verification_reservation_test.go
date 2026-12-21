package fact

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

type verificationLedgerClock struct{ nanos atomic.Int64 }

func (c *verificationLedgerClock) now() time.Time          { return time.Unix(0, c.nanos.Load()) }
func (c *verificationLedgerClock) advance(d time.Duration) { c.nanos.Add(int64(d)) }

// Clock injection is private to package tests, before concurrent use. It cannot
// be selected by a production constructor or extend the ledger's fixed deadline.
func verificationTestLedger(t *testing.T, answer string, req fv.VerificationRouteRequest) (*VerificationBudgetLedger, *verificationLedgerClock) {
	t.Helper()
	l, err := NewVerificationBudgetLedger(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	c := &verificationLedgerClock{}
	c.nanos.Store(l.deadline.Add(-time.Duration(req.Context.Budget.RemainingMS) * time.Millisecond).UnixNano())
	l.mu.Lock()
	l.now = c.now
	l.mu.Unlock()
	return l, c
}

func verificationTestProposal(t *testing.T, l *VerificationBudgetLedger) VerificationProposal {
	t.Helper()
	p, err := l.Prepare(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func verificationTestReserve(t *testing.T, l *VerificationBudgetLedger, id string, p VerificationProposal) VerificationReservation {
	t.Helper()
	r, err := l.Reserve(context.Background(), id, p)
	if err != nil {
		t.Fatal(err)
	}
	verificationLedgerInvariant(t, l)
	return r
}

func verificationLedgerAudit(t *testing.T, l *VerificationBudgetLedger) []byte {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	tasks := []VerificationTask{}
	for _, task := range l.tasks {
		tasks = append(tasks, cloneVerificationTask(*task))
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].ID < tasks[j].ID })
	receipts := []VerificationReservation{}
	for _, record := range l.reservations {
		receipts = append(receipts, cloneVerificationReservation(record.receipt))
	}
	sort.Slice(receipts, func(i, j int) bool { return receipts[i].ID < receipts[j].ID })
	return verificationRouteJSON(t, struct {
		Budget           fv.BudgetSnapshot
		Revision         uint64
		Source           fv.VerificationRouteRequest
		Deadline         time.Time
		Tasks            []VerificationTask
		Receipts         []VerificationReservation
		Selects, Batches int
	}{l.snapshotLocked(), l.revision, l.req, l.deadline, tasks, receipts, l.runningSelects, l.runningBatches})
}

func verificationLedgerInvariant(t *testing.T, l *VerificationBudgetLedger) {
	t.Helper()
	s, revision := l.Snapshot()
	if err := s.Validate(l.req.Context.Policy); err != nil {
		t.Fatal("ledger budget invariant", err, s)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	selects, batches := 0, 0
	for _, task := range l.tasks {
		if task.State == VerificationRunning {
			if task.Kind == VerificationSelectTask {
				selects++
			}
			if task.Kind == VerificationEvidenceTask {
				batches++
			}
		}
	}
	if selects != l.runningSelects || batches != l.runningBatches || selects > l.req.Context.Policy.Budget.ConcurrentSelects || batches > l.req.Context.Policy.Budget.ConcurrentEvidenceBatches || revision != uint64(len(l.reservations)) {
		t.Fatal("task/slot/revision invariant", selects, batches, revision)
	}
}

func TestVerificationReservationCrossBatchReproduction(t *testing.T) {
	answer, req := verificationBudgetFixture(t, "rag", "rag", "rag", "rag")
	l, _ := verificationTestLedger(t, answer, req)
	p := verificationTestProposal(t, l)
	p.Plan.EvidenceBatches[1].ClaimIDs = append(p.Plan.EvidenceBatches[1].ClaimIDs, p.Plan.EvidenceBatches[0].ClaimIDs[0])
	frozenErr := p.Plan.Validate(answer, req)
	if frozenErr != nil {
		t.Fatal("fixture did not independently reproduce cross-batch gap", frozenErr)
	}
	before := verificationLedgerAudit(t, l)
	_, err := l.Reserve(context.Background(), "cross-batch", p)
	if !errors.Is(err, ErrVerificationPlan) || !bytes.Equal(before, verificationLedgerAudit(t, l)) {
		t.Fatal("repeated cross-batch fact obtained authority or changed ledger", err)
	}
	t.Logf("RESERVATION_REPRO frozen_Validate=%v new_gate=%v revision=0 unchanged=true batch_sizes=[3,2] only_added_problem=cross_batch_duplicate", frozenErr, err)
}

func TestVerificationReservationStrictGate(t *testing.T) {
	structurallyValid := 0
	for _, name := range []string{"owner", "attempt", "hash", "risk", "priority", "demand", "delete_claim", "reorder_claims", "delete_methods", "downgrade_combo", "llm_only", "followup", "rule_id", "rule_version", "query_key", "context", "delete_batch", "batch_order", "duplicate_batch_id", "foreign_batch_claim", "rule_only_in_batch", "deferred_to_planned"} {
		t.Run(name, func(t *testing.T) {
			answer, req := verificationBudgetFixture(t, "combo", "rag", "rag", "rag", "rule")
			if name == "deferred_to_planned" {
				answer, req = verificationBudgetFixture(t, "rag", "rag", "rag", "rag", "rag")
			}
			l, _ := verificationTestLedger(t, answer, req)
			p := verificationTestProposal(t, l)
			c := &p.Plan.Claims[0]
			switch name {
			case "owner":
				p.Plan.InputRef.Owner.UserID++
			case "attempt":
				p.Plan.InputRef.AttemptID = "foreign-attempt"
			case "hash":
				p.Plan.ExtractionContentHash = "foreign-hash"
			case "risk":
				c.Risk.Flags = []fv.RiskFlag{}
			case "priority":
				c.Priority = 10
			case "demand":
				c.Demand.FactUnits = 0
			case "delete_claim":
				p.Plan.Claims = p.Plan.Claims[:4]
			case "reorder_claims":
				p.Plan.Claims[0], p.Plan.Claims[1] = p.Plan.Claims[1], p.Plan.Claims[0]
			case "delete_methods":
				c.RequiredMethods = []fv.VerificationMethod{}
			case "downgrade_combo":
				c.RequiredMethods, c.Rules, c.RuleCoverage, c.Reason, c.Demand.RuleCalls = []fv.VerificationMethod{fv.MethodRAG}, []fv.RuleReference{}, fv.CoverageNone, fv.ReasonExternalEvidence, 0
			case "llm_only":
				c.RequiredMethods, c.Rules, c.RuleCoverage, c.Reason, c.QueryPlanKey, c.Demand = []fv.VerificationMethod{fv.MethodPreliminary}, []fv.RuleReference{}, fv.CoverageNone, fv.ReasonPreliminaryOnly, "", fv.BudgetDemand{}
				p.Plan.EvidenceBatches[0].ClaimIDs = p.Plan.EvidenceBatches[0].ClaimIDs[1:]
			case "followup":
				p.Plan.Claims[1].Demand.SelectCalls, p.Plan.Claims[1].Demand.FollowupSelects = 2, 1
			case "rule_id":
				c.Rules[0].RuleID = "another-rule"
			case "rule_version":
				c.Rules[0].RuleVersion = "v2"
			case "query_key":
				c.QueryPlanKey = "different_template"
			case "context":
				p.Plan.Context.Budget.RemainingMS++
			case "delete_batch":
				p.Plan.EvidenceBatches = p.Plan.EvidenceBatches[:1]
			case "batch_order":
				p.Plan.EvidenceBatches[0].ClaimIDs[0], p.Plan.EvidenceBatches[0].ClaimIDs[1] = p.Plan.EvidenceBatches[0].ClaimIDs[1], p.Plan.EvidenceBatches[0].ClaimIDs[0]
			case "duplicate_batch_id":
				p.Plan.EvidenceBatches[1].BatchID = p.Plan.EvidenceBatches[0].BatchID
			case "foreign_batch_claim":
				p.Plan.EvidenceBatches[1].ClaimIDs[0] = "claim_" + strings.Repeat("0", 64)
			case "rule_only_in_batch":
				p.Plan.EvidenceBatches[1].ClaimIDs = append(p.Plan.EvidenceBatches[1].ClaimIDs, p.Plan.Claims[4].ClaimID)
			case "deferred_to_planned":
				v := &p.Plan.Claims[4]
				v.Disposition, v.Reason, v.RequiredMethods, v.QueryPlanKey, v.Demand = fv.RoutePlanned, fv.ReasonExternalEvidence, []fv.VerificationMethod{fv.MethodRAG}, verificationQueryPlanKey, fv.BudgetDemand{FactUnits: 1, SelectCalls: 1}
				p.Plan.EvidenceBatches[1].ClaimIDs = append(p.Plan.EvidenceBatches[1].ClaimIDs, v.ClaimID)
			}
			frozenErr := p.Plan.Validate(answer, req)
			if frozenErr == nil {
				structurallyValid++
			}
			before := verificationLedgerAudit(t, l)
			_, err := l.Reserve(context.Background(), "tamper", p)
			if !errors.Is(err, ErrVerificationPlan) || !bytes.Equal(before, verificationLedgerAudit(t, l)) {
				t.Fatal("gate rejection changed ledger", name, err)
			}
			t.Logf("RESERVATION_GATE case=%s frozen_structural_pass=%t reserve_error=%v full_state_unchanged=true", name, frozenErr == nil, err)
		})
	}
	if structurallyValid < 5 {
		t.Fatal("not enough structurally valid unauthorized plans", structurallyValid)
	}
}

func TestVerificationReservationInitializationAndOwnership(t *testing.T) {
	for _, name := range []string{"answer_hash", "extraction_hash", "policy", "budget"} {
		t.Run(name, func(t *testing.T) {
			answer, req := verificationBudgetFixture(t, "rag")
			switch name {
			case "answer_hash":
				req.Extraction.InputRef.AnswerHash = "bad"
			case "extraction_hash":
				req.ExtractionContentHash = "bad"
			case "policy":
				req.Context.Policy.Version = "bad"
			case "budget":
				req.Context.Budget.ChargedLLMCalls = 4
			}
			if l, err := NewVerificationBudgetLedger(context.Background(), answer, req); err == nil || l != nil {
				t.Fatal("invalid initialization accepted", err)
			}
		})
	}
	answer, req := verificationBudgetFixture(t, "combo", "rag", "rag", "rag")
	req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{"trusted premise"}}
	verificationBudgetCharge(&req, 3, 0, 0, 0)
	l, _ := verificationTestLedger(t, answer, req)
	before := verificationLedgerAudit(t, l)
	req.Extraction.Entries[0].Claim.QuoteSpans[0].End++
	req.Extraction.Entries[0].Claim.Conditions.Texts = append(req.Extraction.Entries[0].Claim.Conditions.Texts, "changed")
	req.Context.Topic.Prerequisites.Texts[0] = "changed"
	req.Context.Rules.Checks[0].Rule.RuleID = "changed"
	req.Context.Budget.Facts[0].SelectCalls = 2
	if !bytes.Equal(before, verificationLedgerAudit(t, l)) {
		t.Fatal("constructor retained source aliases")
	}
	p := verificationTestProposal(t, l)
	clean := cloneVerificationRoutePlan(p.Plan)
	p.Plan.Context.Topic.Prerequisites.Texts[0] = "changed"
	p.Plan.Claims[0].Risk.Flags[0] = fv.RiskCoreFormula
	p.Plan.Claims[0].RequiredMethods[0] = fv.MethodPreliminary
	p.Plan.Claims[0].Rules[0].RuleID = "changed"
	p.Plan.EvidenceBatches[0].ClaimIDs[0] = "changed"
	p.Plan.Claims[0].ClaimID = "changed"
	again := verificationTestProposal(t, l)
	if !reflect.DeepEqual(again.Plan, clean) {
		t.Fatal("proposal view aliases ledger")
	}
	r := verificationTestReserve(t, l, "owned", again)
	returned := cloneVerificationReservation(r)
	r.Tasks[0].ID, r.Tasks[0].Rule.RuleID = "changed", "changed"
	for i := range r.Tasks {
		if len(r.Tasks[i].ClaimIDs) > 0 {
			r.Tasks[i].ClaimIDs[0], r.Tasks[i].DependsOn[0] = "changed", "changed"
		}
	}
	view, err := l.Reservation("owned")
	if err != nil || !reflect.DeepEqual(view, returned) {
		t.Fatal("receipt aliases internal task records", err)
	}
	s, _ := l.Snapshot()
	s.Facts[0].RuleCalls = 100
	verificationLedgerInvariant(t, l)
}

func TestVerificationReservationBasicAndHistory(t *testing.T) {
	for _, kind := range []string{"rule", "rag", "combo", "new_rag_after_rule", "new_rule_after_select", "empty", "all_blocked", "zero_time"} {
		t.Run(kind, func(t *testing.T) {
			k := kind
			if kind == "new_rag_after_rule" {
				k = "rag"
			}
			if kind == "new_rule_after_select" {
				k = "rule"
			}
			answer, req := verificationBudgetFixture(t, k)
			if kind == "empty" {
				answer, req = verificationBudgetFixture(t)
			}
			if kind == "all_blocked" {
				answer, req = verificationBudgetFixture(t, "private", "conditions", "excluded")
			}
			if kind == "new_rag_after_rule" {
				verificationBudgetCharge(&req, 0, 1, 0, 0)
			}
			if kind == "new_rule_after_select" {
				verificationBudgetCharge(&req, 0, 0, 1, 0)
			}
			if kind == "zero_time" {
				req.Context.Budget.RemainingMS = 0
			}
			l, _ := verificationTestLedger(t, answer, req)
			before := verificationLedgerAudit(t, l)
			p := verificationTestProposal(t, l)
			if !bytes.Equal(before, verificationLedgerAudit(t, l)) {
				t.Fatal("Prepare consumed state")
			}
			if kind == "empty" || kind == "all_blocked" || kind == "zero_time" {
				for i := 0; i < 3; i++ {
					if r, err := l.Reserve(context.Background(), "no-tasks", p); !errors.Is(err, ErrVerificationNoTasks) || r.ID != "" {
						t.Fatal("zero work created a reservation", r, err)
					}
				}
				if !bytes.Equal(before, verificationLedgerAudit(t, l)) {
					t.Fatal("zero work changed ledger")
				}
				return
			}
			r := verificationTestReserve(t, l, "basic", p)
			snapshot, rev := l.Snapshot()
			if rev != 1 || len(snapshot.Facts) != 1 || snapshot.ChargedExtractionCalls != 1 {
				t.Fatal("fact/extraction/revision", snapshot, rev)
			}
			if (kind == "new_rag_after_rule" || kind == "new_rule_after_select") && p.Plan.Claims[0].Demand.FactUnits != 0 {
				t.Fatal("old fact recounted")
			}
			if len(r.Tasks) != p.Plan.Claims[0].Demand.RuleCalls+p.Plan.Claims[0].Demand.SelectCalls+len(p.Plan.EvidenceBatches) {
				t.Fatal("task count")
			}
			for _, task := range r.Tasks {
				if task.State != VerificationReserved || task.ReservationID != r.ID {
					t.Fatal("task identity", task)
				}
			}
			t.Logf("RESERVATION_BASIC case=%s before=%s after=%s revision=%d tasks=%s", kind, verificationRouteJSON(t, req.Context.Budget), verificationRouteJSON(t, snapshot), rev, verificationRouteJSON(t, r.Tasks))
		})
	}
}

func TestVerificationReservationDefaultTwelveAndIdempotency(t *testing.T) {
	answer, req := verificationBudgetMixedFixture(t)
	l, clock := verificationTestLedger(t, answer, req)
	p := verificationTestProposal(t, l)
	r := verificationTestReserve(t, l, "req-1", p)
	after, rev := l.Snapshot()
	rules, selects, followups := 0, 0, 0
	for _, f := range after.Facts {
		rules += f.RuleCalls
		selects += f.SelectCalls
		followups += f.FollowupSelects
	}
	kinds := map[VerificationTaskKind]int{}
	for _, task := range r.Tasks {
		kinds[task.Kind]++
	}
	if len(after.Facts) != 5 || rules != 1 || selects != 4 || followups != 0 || after.ChargedEvidenceBatches != 2 || after.ChargedLLMCalls != 3 || rev != 1 || len(r.Tasks) != 7 || kinds[VerificationRuleTask] != 1 || kinds[VerificationSelectTask] != 4 || kinds[VerificationEvidenceTask] != 2 {
		t.Fatal("default atomic merge", after, rev, r)
	}
	before := verificationLedgerAudit(t, l)
	replay, err := l.Reserve(context.Background(), "req-1", p)
	if err != nil || !reflect.DeepEqual(r, replay) || !bytes.Equal(before, verificationLedgerAudit(t, l)) {
		t.Fatal("replay double charged", err)
	}
	changed := p
	changed.Plan = cloneVerificationRoutePlan(p.Plan)
	changed.Plan.Claims[0].Priority++
	if _, err = l.Reserve(context.Background(), "req-1", changed); !errors.Is(err, ErrVerificationIdempotency) {
		t.Fatal("same ID different plan", err)
	}
	if _, err = l.Reserve(context.Background(), "different-id", p); !errors.Is(err, ErrVerificationStale) {
		t.Fatal("old plan with new ID", err)
	}
	if !bytes.Equal(before, verificationLedgerAudit(t, l)) {
		t.Fatal("rejected replay changed ledger")
	}
	for _, task := range r.Tasks {
		if task.Kind == VerificationRuleTask {
			if err = l.RunReserved(context.Background(), r.ID, task.ID, func(context.Context) error { return nil }); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	clock.advance(20 * time.Second)
	replay, err = l.Reserve(context.Background(), "req-1", p)
	if err != nil || !reflect.DeepEqual(r, replay) || !replay.Deadline.Equal(r.Deadline) {
		t.Fatal("read-only replay expired or refreshed deadline", err)
	}
	_, rev = l.Snapshot()
	if rev != 1 {
		t.Fatal("execution or replay changed revision")
	}
	t.Logf("RESERVATION_DEFAULT before=%s after=%s revision=%d receipt=%s same_id_replay=true different_id=stale different_plan=idempotency_conflict replay_after_execution_and_expiry=true", verificationRouteJSON(t, req.Context.Budget), verificationRouteJSON(t, after), rev, verificationRouteJSON(t, r))
}

func TestVerificationReservationBindingsIDsAndCancellation(t *testing.T) {
	answer, req := verificationBudgetFixture(t, "rag")
	l, _ := verificationTestLedger(t, answer, req)
	other, _ := verificationTestLedger(t, answer, req)
	p := verificationTestProposal(t, l)
	for _, id := range []string{"", "with space", "with/slash", ".first", "中文", strings.Repeat("a", fv.MaxIdentifierBytes+1)} {
		t.Run("id_"+id, func(t *testing.T) {
			before := verificationLedgerAudit(t, l)
			if _, err := l.Reserve(context.Background(), id, p); !errors.Is(err, ErrVerificationBinding) || !bytes.Equal(before, verificationLedgerAudit(t, l)) {
				t.Fatal("invalid ID changed ledger", err)
			}
		})
	}
	before := verificationLedgerAudit(t, l)
	if _, err := other.Reserve(context.Background(), "foreign", p); !errors.Is(err, ErrVerificationBinding) {
		t.Fatal("cross ledger proposal", err)
	}
	for _, name := range []string{"unsealed", "revision"} {
		t.Run(name, func(t *testing.T) {
			bad := p
			if name == "unsealed" {
				bad.seal = nil
			} else {
				bad.Revision++
			}
			if _, err := l.Reserve(context.Background(), name, bad); !errors.Is(err, ErrVerificationBinding) {
				t.Fatal(err)
			}
		})
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, ctx := range []context.Context{nil, canceled} {
		if _, err := l.Prepare(ctx); err == nil {
			t.Fatal("Prepare accepted invalid context")
		}
		if _, err := l.Reserve(ctx, "ctx", p); err == nil {
			t.Fatal("Reserve accepted invalid context")
		}
	}
	// Count pure Err checks to cancel at the last pre-commit check, without sleep.
	probe := &verificationRouteCancelContext{Context: context.Background(), cancelAt: 10000}
	probeLedger, _ := verificationTestLedger(t, answer, req)
	probeP := verificationTestProposal(t, probeLedger)
	if _, err := probeLedger.Reserve(probe, "probe", probeP); err != nil {
		t.Fatal(err)
	}
	precommit := &verificationRouteCancelContext{Context: context.Background(), cancelAt: probe.calls}
	if _, err := l.Reserve(precommit, "canceled-before-commit", p); !errors.Is(err, context.Canceled) {
		t.Fatal("last check did not cancel", err)
	}
	if !bytes.Equal(before, verificationLedgerAudit(t, l)) {
		t.Fatal("uncommitted cancellation changed state")
	}
	parent, parentCancel := context.WithCancel(context.Background())
	owned, err := NewVerificationBudgetLedger(parent, answer, req)
	if err != nil {
		t.Fatal(err)
	}
	proposal, err := owned.Prepare(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := owned.Reserve(context.Background(), "committed", proposal)
	if err != nil {
		t.Fatal(err)
	}
	parentCancel()
	read, err := owned.Reservation("committed")
	if err != nil || read.ID != receipt.ID {
		t.Fatal("post-commit cancellation hid commit", err)
	}
	if replay, err := owned.Reserve(context.Background(), "committed", proposal); err != nil || replay.ID != receipt.ID {
		t.Fatal("committed replay inaccessible", err)
	}
	if _, err := owned.Prepare(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatal("parent lifecycle ignored", err)
	}
}

func TestVerificationReservationConcurrentCommit(t *testing.T) {
	for _, mode := range []string{"different_ids", "same_id", "different_plans"} {
		t.Run(mode, func(t *testing.T) {
			answer, req := verificationBudgetFixture(t, "combo", "rag")
			l, clock := verificationTestLedger(t, answer, req)
			p := verificationTestProposal(t, l)
			second := p
			if mode == "different_plans" {
				clock.advance(5 * time.Millisecond)
				second = verificationTestProposal(t, l)
				if reflect.DeepEqual(p.Plan, second.Plan) {
					t.Fatal("plans not distinct")
				}
			}
			start := make(chan struct{})
			type result struct {
				r   VerificationReservation
				err error
			}
			out := make(chan result, 8)
			var wg sync.WaitGroup
			for i := 0; i < 8; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					<-start
					id := fmt.Sprintf("concurrent-%d", i)
					if mode == "same_id" {
						id = "same"
					}
					proposal := p
					if mode == "different_plans" && i%2 == 1 {
						proposal = second
					}
					r, e := l.Reserve(context.Background(), id, proposal)
					out <- result{r, e}
				}(i)
			}
			close(start)
			wg.Wait()
			close(out)
			success, stale := 0, 0
			rid := ""
			for item := range out {
				if item.err == nil {
					success++
					if rid != "" && rid != item.r.ID {
						t.Fatal("multiple reservations")
					}
					rid = item.r.ID
				} else if errors.Is(item.err, ErrVerificationStale) {
					stale++
				} else {
					t.Fatal(item.err)
				}
			}
			want := 1
			if mode == "same_id" {
				want = 8
			}
			if success != want || stale != 8-want {
				t.Fatal("concurrent counts", success, stale)
			}
			verificationLedgerInvariant(t, l)
			snapshot, rev := l.Snapshot()
			if rev != 1 || len(snapshot.Facts) != 2 || snapshot.ChargedEvidenceBatches != 1 || snapshot.ChargedLLMCalls != 2 {
				t.Fatal("double spend", snapshot, rev)
			}
			t.Logf("RESERVATION_CONCURRENT mode=%s successful_responses=%d stale=%d actual_commits=%d snapshot=%s", mode, success, stale, rev, verificationRouteJSON(t, snapshot))
		})
	}
}

func TestVerificationReservationConcurrentSnapshot(t *testing.T) {
	answer, req := verificationBudgetFixture(t, "rag", "rag")
	l, _ := verificationTestLedger(t, answer, req)
	p := verificationTestProposal(t, l)
	start := make(chan struct{})
	errs := make(chan error, 9)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < 100; j++ {
				s, r := l.Snapshot()
				if e := s.Validate(req.Context.Policy); e != nil {
					errs <- e
					return
				}
				if !(r == 0 && len(s.Facts) == 0 && s.ChargedLLMCalls == 1 || r == 1 && len(s.Facts) == 2 && s.ChargedLLMCalls == 2) {
					errs <- fmt.Errorf("partial snapshot: revision=%d budget=%+v", r, s)
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		_, err := l.Reserve(context.Background(), "writer", p)
		if err != nil {
			errs <- err
		}
	}()
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	verificationLedgerInvariant(t, l)
}

func TestVerificationReservationJointMergeGuard(t *testing.T) {
	// The public stale/strict gates prevent this mismatch from reaching commit.
	// Separately demonstrate that the final frozen budget validator rejects it.
	answer, req := verificationBudgetFixture(t, "rag", "rag", "rag", "rag")
	p := requireVerificationBudgetPlan(t, answer, req)
	for _, name := range []string{"facts", "rules", "selects", "batches_llm"} {
		t.Run(name, func(t *testing.T) {
			localReq, localPlan := req, p
			if name == "rules" {
				localAnswer, ruleReq := verificationBudgetFixture(t, "rule")
				ruleReq.Context.Policy.Budget.MaxRuleCalls = 1
				localReq, localPlan = ruleReq, requireVerificationBudgetPlan(t, localAnswer, ruleReq)
			}
			base := cloneVerificationBudget(localReq.Context.Budget)
			switch name {
			case "facts":
				for i := 0; i < 6; i++ {
					base.Facts = append(base.Facts, fv.FactBudgetCharge{ClaimID: fmt.Sprintf("claim_%064x", i+1)})
				}
			case "rules":
				base.Facts = []fv.FactBudgetCharge{{ClaimID: fmt.Sprintf("claim_%064x", 1), RuleCalls: 1}}
			case "selects":
				base.Facts = []fv.FactBudgetCharge{{ClaimID: fmt.Sprintf("claim_%064x", 1), SelectCalls: 1}}
			case "batches_llm":
				base.ChargedEvidenceBatches, base.ChargedLLMCalls = 2, 3
			}
			if err := base.Validate(localReq.Context.Policy); err != nil {
				t.Fatal("joint-check sentinel must start within its resource limits", err)
			}
			next := verificationMergeCharges(base, localPlan)
			if next.Validate(localReq.Context.Policy) == nil {
				t.Fatal("inconsistent merge accepted")
			}
		})
	}
}

func TestVerificationReservationTimeView(t *testing.T) {
	answer, req := verificationBudgetFixture(t, "rule")
	l, clock := verificationTestLedger(t, answer, req)
	p := verificationTestProposal(t, l)
	clock.advance(100 * time.Millisecond)
	snapshot, rev := l.Snapshot()
	if rev != 0 || snapshot.RemainingMS != req.Context.Budget.RemainingMS-100 {
		t.Fatal("time changed billing version", snapshot, rev)
	}
	r := verificationTestReserve(t, l, "elapsed", p)
	if !r.Deadline.Equal(l.deadline) {
		t.Fatal("deadline refreshed")
	}
	late, _ := verificationTestLedger(t, answer, req)
	lateP := verificationTestProposal(t, late)
	late.mu.Lock()
	fixed := late.deadline.Add(time.Second)
	late.now = func() time.Time { return fixed }
	late.mu.Unlock()
	before := verificationLedgerAudit(t, late)
	if _, err := late.Reserve(context.Background(), "late", lateP); !errors.Is(err, context.DeadlineExceeded) || !bytes.Equal(before, verificationLedgerAudit(t, late)) {
		t.Fatal("expired proposal committed", err)
	}
	parent, stop := context.WithDeadline(context.Background(), time.Now().Add(time.Second))
	defer stop()
	bounded, err := NewVerificationBudgetLedger(parent, answer, req)
	if err != nil {
		t.Fatal(err)
	}
	d, _ := parent.Deadline()
	if !bounded.deadline.Equal(d) {
		t.Fatal("trusted parent deadline not respected")
	}
	if !slices.Equal(p.Plan.Claims[0].RequiredMethods, []fv.VerificationMethod{fv.MethodRule}) {
		t.Fatal("unexpected fixture")
	}
}

func TestVerificationReservationForeignSource(t *testing.T) {
	for _, scope := range []string{"owner", "attempt"} {
		t.Run(scope, func(t *testing.T) {
			answer, req := verificationBudgetFixture(t, "rag")
			original, _ := verificationTestLedger(t, answer, req)
			foreignReq := cloneVerificationRequest(req)
			ref := foreignReq.Extraction.InputRef
			if scope == "owner" {
				ref.Owner.UserID++
			} else {
				ref.AttemptID = "another-valid-attempt"
			}
			foreignReq.Extraction.InputRef = ref
			for i := range foreignReq.Extraction.Entries {
				c := &foreignReq.Extraction.Entries[i].Claim
				c.InputRef = ref
				id, err := fv.GenerateClaimID(answer, *c)
				if err != nil {
					t.Fatal(err)
				}
				c.ClaimID = id
			}
			h, err := fv.ContentHash(answer, foreignReq.Extraction)
			if err != nil {
				t.Fatal(err)
			}
			foreignReq.ExtractionContentHash = h
			if err = foreignReq.Validate(answer); err != nil {
				t.Fatal("foreign source must be independently valid", err)
			}
			foreign, _ := verificationTestLedger(t, answer, foreignReq)
			p := verificationTestProposal(t, foreign)
			beforeOriginal, beforeForeign := verificationLedgerAudit(t, original), verificationLedgerAudit(t, foreign)
			_, err = original.Reserve(context.Background(), "foreign-source", p)
			if !errors.Is(err, ErrVerificationBinding) || !bytes.Equal(beforeOriginal, verificationLedgerAudit(t, original)) || !bytes.Equal(beforeForeign, verificationLedgerAudit(t, foreign)) {
				t.Fatal("valid foreign source obtained authority", err)
			}
			t.Logf("RESERVATION_BINDING foreign_source=%s source_valid=true proposal_error=%v both_ledgers_unchanged=true", scope, err)
		})
	}
}
