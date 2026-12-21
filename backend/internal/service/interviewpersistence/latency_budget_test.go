package interviewpersistence

import (
	"testing"

	"ai-eino-interview-agent/internal/perfdiag"
)

func TestLatencyExperimentStageBudgets(t *testing.T) {
	service := &Service{hybrid: &HybridOptions{
		EvaluationTimeout: perfdiag.EvaluationTimeout,
		AssociationBudget: perfdiag.AssociationTimeout,
		GenerationTimeout: perfdiag.GenerationTimeout,
	}}
	if service.evaluationBudget() != perfdiag.EvaluationTimeout ||
		service.associationBudget() != perfdiag.AssociationTimeout ||
		service.generationBudget() != perfdiag.GenerationTimeout {
		t.Fatalf("stage budgets=%s/%s/%s", service.evaluationBudget(), service.associationBudget(), service.generationBudget())
	}
	if (&Service{}).generationBudget() != perfdiag.GenerationTimeout ||
		(&Service{}).associationBudget() != perfdiag.AssociationTimeout {
		t.Fatalf("default stage budgets=%s/%s", (&Service{}).associationBudget(), (&Service{}).generationBudget())
	}
	if perfdiag.AssociationTimeout > perfdiag.EvaluationTimeout ||
		perfdiag.AssociationTimeout > perfdiag.TurnTimeout {
		t.Fatalf("association budget exceeds hard ceiling: %s", perfdiag.AssociationTimeout)
	}
}
