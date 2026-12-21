package fact

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	verifier "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	domain "ai-eino-interview-agent/internal/domain/knowledge"
)

type ragWaitContext struct {
	context.Context
	entered chan struct{}
	once    sync.Once
}

func (c *ragWaitContext) Deadline() (time.Time, bool) {
	c.once.Do(func() { close(c.entered) })
	return c.Context.Deadline()
}

func domainRequest(e *RAGExecutor, q RAGQuery) domain.RetrievalRequest {
	return domain.RetrievalRequest{Scope: e.scope, Query: q.Text, TopK: e.topK}
}

func TestRAGCitationRejection(t *testing.T) {
	for _, fault := range []string{"citation", "cross", "quote", "claim"} {
		t.Run(fault, func(t *testing.T) {
			h := newRAGHarness(t, false)
			m := &ragModel{fault: fault}
			r := ragReady(t, h, m, 4, "Go 使用 goroutine。", "Redis 键会失效。")
			r.selectAll(t)
			out, e := r.x.ExecuteBatch(context.Background(), "rag-request", r.batches[0].ID)
			if e == nil || out.State != VerificationFailed || len(out.Results) != 0 || m.calls.Load() != 1 {
				t.Fatal("invalid citation published", out, e)
			}
			executorSameBudget(t, r.l, r.reserved, r.rev)
		})
	}
}

func TestRAGGenerationChanges(t *testing.T) {
	for _, where := range []string{"during_select", "between_selects", "before_batch", "during_model", "after_published"} {
		t.Run(where, func(t *testing.T) {
			h := newRAGHarness(t, false)
			m := &ragModel{}
			r := ragReady(t, h, m, 4, "Go 使用 goroutine。", "HTTP 缓存可过期。")
			switch where {
			case "during_select":
				h.sdk.hook = func(context.Context) error { h.publish(t, "stage55-generation-2"); return nil }
				out, e := r.x.ExecuteSelect(context.Background(), "rag-request", r.selects[0].ID)
				if e == nil || out.Payload != nil || out.Reason != "generation_changed" {
					t.Fatal(out, e)
				}
				return
			case "between_selects":
				out, e := r.x.ExecuteSelect(context.Background(), "rag-request", r.selects[0].ID)
				if e != nil {
					t.Fatal(e)
				}
				h.publish(t, "stage55-generation-2")
				later, e := r.x.ExecuteSelect(context.Background(), "rag-request", r.selects[1].ID)
				if !errors.Is(e, ErrRAGGeneration) || later.Payload != nil || out.Payload.Snapshot.ActiveVersion != 1 || h.sdk.searches.Load() != 1 {
					t.Fatal("generation mixed", out, later, e)
				}
				return
			}
			r.selectAll(t)
			switch where {
			case "before_batch":
				h.publish(t, "stage55-generation-2")
			case "during_model":
				m.hook = func(context.Context) error { h.publish(t, "stage55-generation-2"); return nil }
			}
			out, e := r.x.ExecuteBatch(context.Background(), "rag-request", r.batches[0].ID)
			if where == "after_published" {
				if e != nil || len(out.Results) != 2 {
					t.Fatal(out, e)
				}
				snapshot := out.Snapshot
				h.publish(t, "stage55-generation-2")
				if out.Snapshot != snapshot || out.Snapshot.ActiveVersion != 1 || out.Results[0].Citations[0].Citation.Snapshot != snapshot {
					t.Fatal("published result lost identity")
				}
			} else {
				if !errors.Is(e, ErrRAGGeneration) || len(out.Results) != 0 || out.Reason != "generation_changed" {
					t.Fatal("stale result published", out, e)
				}
				want := int32(0)
				if where == "during_model" {
					want = 1
				}
				if m.calls.Load() != want {
					t.Fatal("reselect/retry")
				}
			}
		})
	}
}

func TestRAGRuleAndRAGSameLedger(t *testing.T) {
	h := newRAGHarness(t, false)
	f := newExecutorFixture(t, "标准Attention的分母为sqrt(d_k)，且GPU吞吐量为100TFLOPS。", "ATT-SDP", 1, nil)
	rule, l := executorReady(t, f)
	m := &ragModel{relation: "insufficient"}
	r := ragReadyLedger(t, h, m, 4, l)
	tasks := verificationTasksOf(r.r, VerificationRuleTask)
	if len(tasks) != 1 || len(r.selects) != 1 || len(r.batches) != 1 {
		t.Fatal(r.r)
	}
	out, e := rule.Execute(context.Background(), "rag-request", tasks[0].ID)
	if e != nil || out.Result == nil || out.Result.Relation != rules.Supports || out.Result.Check.Input.Coverage.Coverage != fv.CoveragePartial {
		t.Fatal("actual partial rule", out, e)
	}
	r.selectAll(t)
	batch, e := r.x.ExecuteBatch(context.Background(), "rag-request", r.batches[0].ID)
	if e != nil || batch.Results[0].Relation != "insufficient" || m.calls.Load() != 1 {
		t.Fatal(batch, e)
	}
	executorSameBudget(t, l, r.reserved, r.rev)
	t.Logf("COMBO rule_relation=%s coverage=%s rag_relation=%s reserved=%+v", out.Result.Relation, out.Result.Check.Input.Coverage.Coverage, batch.Results[0].Relation, r.reserved)
}

func TestRAGCancellationAndDependency(t *testing.T) {
	for _, stage := range []string{"before_select", "select", "before_dependencies", "model", "timeout"} {
		t.Run(stage, func(t *testing.T) {
			h := newRAGHarness(t, false)
			m := &ragModel{}
			r := ragReady(t, h, m, 4, "Go 使用 goroutine。")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch stage {
			case "before_select":
				cancel()
				out, e := r.x.ExecuteSelect(ctx, "rag-request", r.selects[0].ID)
				if !errors.Is(e, context.Canceled) || out.Payload != nil || h.sdk.searches.Load() != 0 {
					t.Fatal(out, e)
				}
				verificationTaskState(t, r.l, r.r, r.selects[0], VerificationReserved)
				return
			case "before_dependencies":
				out, e := r.x.ExecuteBatch(ctx, "rag-request", r.batches[0].ID)
				if !errors.Is(e, ErrVerificationDependency) || len(out.Results) != 0 || m.calls.Load() != 0 {
					t.Fatal(out, e)
				}
				verificationTaskState(t, r.l, r.r, r.batches[0], VerificationReserved)
				return
			case "select":
				h.sdk.hook = func(context.Context) error { cancel(); return nil }
				out, e := r.x.ExecuteSelect(ctx, "rag-request", r.selects[0].ID)
				if !errors.Is(e, context.Canceled) || out.Payload != nil {
					t.Fatal(out, e)
				}
				verificationTaskState(t, r.l, r.r, r.selects[0], VerificationCanceled)
				return
			}
			r.selectAll(t)
			if stage == "model" {
				m.hook = func(context.Context) error { cancel(); return nil }
			} else {
				m.hook = func(c context.Context) error { <-c.Done(); return c.Err() }
				var release context.CancelFunc
				ctx, release = context.WithTimeout(ctx, 25*time.Millisecond)
				defer release()
			}
			out, e := r.x.ExecuteBatch(ctx, "rag-request", r.batches[0].ID)
			if e == nil || len(out.Results) != 0 || out.State == VerificationSucceeded {
				t.Fatal("canceled provisional result published", out, e)
			}
			if stage == "timeout" && !errors.Is(e, context.DeadlineExceeded) {
				t.Fatal(e)
			}
			executorSameBudget(t, r.l, r.reserved, r.rev)
		})
	}
}

func TestRAGPublicationReadiness(t *testing.T) {
	h := newRAGHarness(t, false)
	m := &ragModel{}
	r := ragReady(t, h, m, 4, "Go 使用 goroutine。")
	task := r.selects[0]
	// Run the REAL task callback and REAL Select. The explicit channel holds the
	// handoff after RunReserved has made the dependency terminal.
	slot := &ragSelectionSlot{done: make(chan struct{})}
	r.x.mu.Lock()
	r.x.selects[task.ID] = slot
	r.x.mu.Unlock()
	var payload *RAGSelectPayload
	err := r.l.RunReserved(context.Background(), r.r.ID, task.ID, func(ctx context.Context) error {
		q, e := r.x.BuildQuery("rag-request", task.ID)
		if e != nil {
			return e
		}
		snap, manifest, e := r.x.readSnapshot(ctx)
		if e != nil {
			return e
		}
		if e = r.x.pinSnapshot(snap); e != nil {
			return e
		}
		selected, e := r.x.selector.Select(ctx, h.config(r.l, m, 4).Principal, domainRequest(r.x, q))
		if e != nil {
			return e
		}
		items, e := bindRAGEvidence(snap, manifest, q, selected)
		payload = &RAGSelectPayload{Snapshot: snap, Summary: selected.Summary, Evidence: items, Reason: "evidence"}
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	verificationTaskState(t, r.l, r.r, task, VerificationSucceeded)
	ctx, cancel := context.WithCancel(context.Background())
	watch := &ragWaitContext{Context: ctx, entered: make(chan struct{})}
	done := make(chan error, 1)
	go func() { _, e := r.x.ExecuteBatch(watch, "rag-request", r.batches[0].ID); done <- e }()
	<-watch.entered
	select {
	case e := <-done:
		t.Fatal("terminal task bypassed unpublished slot", e)
	default:
	}
	cancel()
	if e := <-done; !errors.Is(e, context.Canceled) {
		t.Fatal("unpublished payload used", e)
	}
	if m.calls.Load() != 0 {
		t.Fatal("generated before publication")
	}
	verificationTaskState(t, r.l, r.r, r.batches[0], VerificationReserved)
	r.x.mu.Lock()
	slot.out = SelectExecutionResult{State: VerificationSucceeded, ClaimID: task.ClaimID, Payload: payload, Reason: "evidence"}
	close(slot.done)
	r.x.mu.Unlock()
	out, e := r.x.ExecuteBatch(context.Background(), "rag-request", r.batches[0].ID)
	if e != nil || out.Results[0].Relation != "supports" || m.calls.Load() != 1 {
		t.Fatal(out, e)
	}
}

func TestRAGCapacityApprovalAndOwnership(t *testing.T) {
	t.Run("capacity", func(t *testing.T) {
		h := newRAGHarness(t, true)
		m := &ragModel{relation: "insufficient"}
		r := ragReady(t, h, m, 4, "Redis 键可过期。", "Redis 数据可以删除。", "Redis 支持字符串。", "Redis 支持集合。")
		r.selectAll(t)
		out, e := r.x.ExecuteBatch(context.Background(), "rag-request", r.batches[0].ID)
		if e != nil {
			t.Fatal(e)
		}
		rejected := 0
		for _, c := range out.Results {
			if c.Reason == "evidence_capacity" {
				rejected++
			}
		}
		if rejected == 0 || m.calls.Load() != 1 || out.PackageBytes > MaxRAGEvidenceBytes || r.x.usedBytes != out.PackageBytes {
			t.Fatal("capacity not enforced", out)
		}
		if len(r.batches) != 2 {
			t.Fatal("expected two batches")
		}
		second, e := r.x.ExecuteBatch(context.Background(), "rag-request", r.batches[1].ID)
		if e != nil || second.PackageBytes != 0 || second.Results[0].Reason != "evidence_capacity" || m.calls.Load() != 1 || r.x.usedBytes != out.PackageBytes {
			t.Fatal("Attempt capacity reset between batches", second, e)
		}
		for _, c := range m.inputs[0].Claims {
			sel := r.x.selects[r.selects[0].ID].out
			for _, e := range c.Evidence {
				found := false
				for _, actual := range sel.Payload.Evidence {
					if actual.Evidence.Chunk.ChunkID == e.Chunk.ChunkID && actual.Evidence.Chunk.Content == e.Chunk.Content {
						found = true
					}
				}
				if !found {
					t.Fatal("chunk truncated")
				}
			}
		}
		t.Logf("CAPACITY bytes=%d admitted=%d rejected=%d", out.PackageBytes, len(m.inputs[0].Claims), rejected)
	})
	t.Run("approval_changed", func(t *testing.T) {
		h := newRAGHarness(t, false)
		m := &ragModel{}
		r := ragReady(t, h, m, 4, "Go 使用 goroutine。")
		r.selectAll(t)
		h.approval.mu.Lock()
		h.approval.revoked = true
		h.approval.mu.Unlock()
		out, e := r.x.ExecuteBatch(context.Background(), "rag-request", r.batches[0].ID)
		if e != nil || m.calls.Load() != 0 || out.Results[0].State != VerificationFailed || out.Results[0].Relation != "" || out.Results[0].Reason != "approval_changed" {
			t.Fatal(out, e)
		}
	})
	t.Run("owned_result", func(t *testing.T) {
		h := newRAGHarness(t, false)
		m := &ragModel{}
		r := ragReady(t, h, m, 4, "Go 使用 goroutine。")
		out, e := r.x.ExecuteSelect(context.Background(), "rag-request", r.selects[0].ID)
		if e != nil {
			t.Fatal(e)
		}
		out.Payload.Evidence[0].Evidence.Chunk.Content = "caller mutation"
		out.Payload.Evidence[0].Evidence.Document.TechnicalApplicability.Versions[0] = "bad"
		*out.Payload.Evidence[0].Evidence.Score = -1
		batch, e := r.x.ExecuteBatch(context.Background(), "rag-request", r.batches[0].ID)
		if e != nil || strings.Contains(batch.Results[0].Citations[0].Quote, "mutation") {
			t.Fatal(batch, e)
		}
		b, _ := json.Marshal(m.inputs[0])
		if strings.Contains(string(b), `"Score"`) || strings.Contains(string(b), `"score"`) {
			t.Fatal("similarity leaked as confidence")
		}
	})
	t.Run("configuration", func(t *testing.T) {
		h := newRAGHarness(t, false)
		m := &ragModel{}
		r := ragReady(t, h, m, 4, "Go 使用 goroutine。")
		for _, kind := range []string{"principal", "scope", "threshold", "topk"} {
			cfg := h.config(r.l, m, 4)
			switch kind {
			case "principal":
				cfg.Principal.UserID++
			case "scope":
				cfg.Selector.Retrieval.Registration.Scope.Type = "private_project"
			case "threshold":
				cfg.Selector.Policy.MinScore = nil
			case "topk":
				cfg.TopK = 5
			}
			if x, e := NewRAGExecutor(context.Background(), r.l, cfg); e == nil || x != nil {
				t.Fatal("invalid config", kind)
			}
		}
		if _, e := r.x.BuildQuery("unknown", r.selects[0].ID); e == nil {
			t.Fatal("foreign reservation")
		}
		if _, e := r.x.ExecuteSelect(context.Background(), "rag-request", r.batches[0].ID); e == nil {
			t.Fatal("wrong task kind")
		}
	})
}

func TestRAGSourceDedupAndConcurrentSelect(t *testing.T) {
	t.Run("source_dedup", func(t *testing.T) {
		h := newRAGHarness(t, false)
		m := &ragModel{}
		r := ragReady(t, h, m, 4, "Go 使用 goroutine。")
		sel, e := r.x.ExecuteSelect(context.Background(), "rag-request", r.selects[0].ID)
		if e != nil {
			t.Fatal(e)
		}
		item := sel.Payload.Evidence[0]
		parts := strings.Split(item.Evidence.Chunk.Content, "；")
		if len(parts) != 2 {
			t.Fatal("fixture two quotations")
		}
		d := verifier.EvidenceBatchDraft{Results: []verifier.EvidenceClaimDraft{{ClaimID: sel.ClaimID, Relation: "supports", Reason: "仅验证来源去重", Citations: []verifier.EvidenceCitationDraft{{CitationID: item.CitationID, Quote: parts[0]}, {CitationID: item.CitationID, Quote: parts[1]}}}}}
		input := ragModelInput{Claims: []ragModelClaim{{ClaimID: sel.ClaimID}}}
		out, e := resolveRAGDraft(d, input, map[string][]RAGEvidence{sel.ClaimID: sel.Payload.Evidence})
		if e != nil || len(out[sel.ClaimID].Citations) != 2 || len(out[sel.ClaimID].SourceIDs) != 1 {
			t.Fatal(out, e)
		}
	})
	t.Run("concurrent_duplicate", func(t *testing.T) {
		h := newRAGHarness(t, false)
		m := &ragModel{}
		r := ragReady(t, h, m, 4, "Go 使用 goroutine。")
		entered := make(chan struct{})
		release := make(chan struct{})
		h.sdk.hook = func(ctx context.Context) error {
			close(entered)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		done := make(chan error, 1)
		go func() { _, e := r.x.ExecuteSelect(context.Background(), "rag-request", r.selects[0].ID); done <- e }()
		<-entered
		duplicate, e := r.x.ExecuteSelect(context.Background(), "rag-request", r.selects[0].ID)
		if !errors.Is(e, ErrVerificationTask) || duplicate.Payload != nil {
			t.Fatal(duplicate, e)
		}
		close(release)
		if e := <-done; e != nil {
			t.Fatal(e)
		}
		out, e := r.x.ExecuteBatch(context.Background(), "rag-request", r.batches[0].ID)
		if e != nil || len(out.Results) != 1 || h.sdk.searches.Load() != 1 || m.calls.Load() != 1 {
			t.Fatal("loser overwrote winner handoff", out, e)
		}
		replay := verificationTestReserve(t, r.l, "rag-request", r.l.reservations["rag-request"].proposal)
		if replay.ID != r.r.ID {
			t.Fatal("reservation replay")
		}
		if _, e := r.x.ExecuteSelect(context.Background(), "rag-request", r.selects[0].ID); e == nil || h.sdk.searches.Load() != 1 {
			t.Fatal("rearmed task")
		}
		executorSameBudget(t, r.l, r.reserved, r.rev)
	})
}
