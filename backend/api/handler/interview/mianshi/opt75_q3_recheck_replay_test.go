package mianshi

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestOpt75Report75Q3StoredRecheckDiagnostic(t *testing.T) {
	if os.Getenv("OPT75_Q3_RECHECK_REPLAY") != "1" {
		t.Skip("set OPT75_Q3_RECHECK_REPLAY=1 to replay Report 75 Q3 stored extraction")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	h := newSourceEvidenceReplayHarnessForQuestion(t, 75, 3)
	defer h.Close()
	stored, err := h.storedFactEnvelope()
	if err != nil {
		t.Fatal(err)
	}
	out, elapsed, err := h.verifyStoredExtraction(ctx, stored)
	if err != nil {
		t.Fatalf("Report 75 Q3 stored verification failed: %v", err)
	}
	correct, incorrect, unknown := 0, 0, 0
	finalized := 0
	for _, claim := range out.Envelope.Claims {
		switch claim.FinalVerdict {
		case "correct":
			correct++
		case "incorrect":
			incorrect++
		default:
			unknown++
		}
		if claim.FinalizationStatus == "finalized" {
			finalized++
		}
	}
	t.Logf("OPT75_Q3_RECHECK elapsed_ms=%d claims=%d finalized=%d correct=%d incorrect=%d unknown=%d model_calls=%d source_rechecks=%d",
		elapsed.Milliseconds(), len(out.Envelope.Claims), finalized, correct, incorrect, unknown,
		out.Metrics.ActualEvidenceGenerate, out.Metrics.SourceRechecks)
}
