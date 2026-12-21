package fact

import (
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	"context"
	"testing"
)

func TestProjectionPlannedAndEmpty(t *testing.T) {
	for _, mode := range []string{"budget", "conditions", "version", "excluded", "empty", "incomplete"} {
		t.Run(mode, func(t *testing.T) {
			answer, req := ragRequest(t, "Go 使用 goroutine。")
			switch mode {
			case "budget":
				req.Context.Budget.RemainingMS = 0
			case "conditions":
				req.Extraction.Entries[0].Claim.Conditions = fv.Conditions{Status: fv.ContextUnknown, Texts: []string{}}
			case "version":
				req.Extraction.Entries[0].Claim.VersionContext = fv.VersionContext{Status: fv.Expressed, Text: "Go1.20"}
				req.Context.Topic.Topic = fv.TrustedText{Status: fv.Confirmed, Text: "Go"}
				req.Context.Topic.Version = fv.TrustedText{Status: fv.Confirmed, Text: "Go1.24"}
			case "excluded":
				req.Extraction.Entries[0].Claim.SpeechAct = fv.Opinion
				req.Extraction.Entries[0].Preliminary = fv.PreliminaryLLM{Verdict: fv.PreliminaryUnknown, Severity: fv.SeverityNone, Reason: "opinion"}
			case "empty", "incomplete":
				req.Extraction.Entries = []fv.ExtractionEntry{}
				req.Extraction.Coverage = fv.ExtractionCoverage{Status: fv.NoCheckableClaims, Reason: "none"}
				if mode == "incomplete" {
					req.Extraction.Coverage.Status = fv.DeclaredIncomplete
				}
			}
			executorRefresh(t, answer, &req)
			l, err := NewVerificationBudgetLedger(context.Background(), answer, req)
			if err != nil {
				t.Fatal(err)
			}
			p := verificationTestProposal(t, l)
			if verificationHasNewTasks(p.Plan) {
				t.Fatalf("expected unexecuted route: %+v", p.Plan.Claims)
			}
			before, rev := l.Snapshot()
			e, err := Finalize(l, "", nil, nil, p)
			if err != nil {
				t.Fatal(err)
			}
			legacy, err := ProjectLegacy(e, answer)
			if mode == "incomplete" {
				if err == nil || legacy != nil {
					t.Fatal("incomplete empty disguised as no claims")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if mode == "empty" {
				if legacy.Status != ie.FactStatusNoCheckableClaims {
					t.Fatal(legacy)
				}
			} else {
				if legacy.Status != ie.FactStatusCompleted || len(legacy.Claims) != 1 || legacy.Claims[0].Verdict != ie.VerdictUnknown {
					t.Fatal(legacy)
				}
			}
			executorSameBudget(t, l, before, rev)
		})
	}
}

func TestProjectionStableOrderAndFailures(t *testing.T) {
	h := newRAGHarness(t, false)
	m := &ragModel{}
	r := ragReady(t, h, m, 1, "Go 使用 goroutine。", "Redis 键可以过期。", "HTTP 有缓存。")
	r.selectAll(t)
	if _, err := r.x.ExecuteBatch(context.Background(), "rag-request", r.batches[0].ID); err != nil {
		t.Fatal(err)
	}
	e, err := Finalize(r.l, "rag-request", nil, r.x)
	if err != nil {
		t.Fatal(err)
	}
	e.Claims[0], e.Claims[2] = e.Claims[2], e.Claims[0]
	// Finalize emits source order; projection also accepts and sorts owned views.
	legacy, err := ProjectLegacy(e, r.l.answer)
	if err != nil || legacy.Claims[0].Quote != e.Claims[2].AtomicClaim.LegacyQuote {
		t.Fatal("unstable projection", err)
	}
	e.Claims[0], e.Claims[2] = e.Claims[2], e.Claims[0]
	legacy, err = ProjectLegacy(e, r.l.answer)
	if err != nil || legacy.Claims[0].Quote != e.Claims[0].AtomicClaim.LegacyQuote {
		t.Fatal(err)
	}
	for _, status := range []fv.FinalizationStatus{fv.FinalizationFailed, fv.FinalizationCanceled, fv.Pending} {
		e.Claims[2].FinalizationStatus = status
		e.Claims[2].FinalVerdict = ie.VerdictUnknown
		e.Claims[2].Reason = "execution unavailable"
		if legacy, err = ProjectLegacy(e, r.l.answer); err == nil || legacy != nil {
			t.Fatal("role failure hidden")
		}
	}
	e.Claims = e.Claims[:2]
	if legacy, err = ProjectLegacy(e, r.l.answer); err == nil || legacy != nil {
		t.Fatal("omitted claim accepted")
	}
}
