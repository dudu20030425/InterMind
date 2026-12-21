package mianshi

import (
	"testing"

	plan "ai-eino-interview-agent/internal/domain/interviewplan"
)

func TestMergeInterviewTargetsPrefersJDAndKeepsFallbackUnique(t *testing.T) {
	primary := plan.CompetencyTargets{Targets: []plan.CompetencyTarget{
		{Name: "Agent", Priority: plan.PriorityHigh},
		{Name: "Go", Priority: plan.PriorityNormal},
	}}
	fallback := plan.CompetencyTargets{Targets: []plan.CompetencyTarget{
		{Name: "Golang", Priority: plan.PriorityHigh},
		{Name: "数据库", Priority: plan.PriorityHigh},
	}}
	merged := mergeInterviewTargets(primary, fallback)
	if len(merged.Targets) != 3 || merged.Targets[0].Name != "Agent" ||
		merged.Targets[1].Name != "Go" || merged.Targets[2].Name != "数据库" {
		t.Fatalf("merged targets=%+v", merged.Targets)
	}
}
