package mianshi

import (
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/fact"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/internal/perfdiag"
)

func TestLatencyExperimentBudgetProfile(t *testing.T) {
	policy := fv.DefaultRoutingPolicy()
	if policy.Version != fv.LatencyRoutingPolicyV2 ||
		policy.Budget.TotalMS != 240000 ||
		policy.Budget.ExtractionMS != 120000 ||
		policy.Budget.SelectMS != 60000 ||
		policy.Budget.EvidenceBatchMS != 90000 {
		t.Fatalf("unexpected routing budget: %+v", policy)
	}
	if fact.DefaultAtomicExtractionTimeout != perfdiag.AtomicExtractionTimeout {
		t.Fatalf("atomic timeout=%s", fact.DefaultAtomicExtractionTimeout)
	}
	if latencyModelTimeout != perfdiag.TurnTimeout || latencyTerminalTimeout != perfdiag.TerminalTimeout {
		t.Fatalf("turn/terminal timeout=%s/%s", latencyModelTimeout, latencyTerminalTimeout)
	}
	if perfdiag.AtomicExtractionTimeout != 2*time.Minute ||
		perfdiag.EvaluationTimeout != 4*time.Minute ||
		perfdiag.TurnTimeout != 6*time.Minute ||
		perfdiag.ResponseHeaderTimeout != 390*time.Second {
		t.Fatalf("turn/http timeout=%s/%s", perfdiag.TurnTimeout, perfdiag.ResponseHeaderTimeout)
	}
}
