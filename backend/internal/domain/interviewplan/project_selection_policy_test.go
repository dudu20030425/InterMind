package interviewplan

import (
	"context"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
)

func TestCompoundTechnologyTargetMatchesExactProjectTerms(t *testing.T) {
	tests := []struct {
		name          string
		target        string
		wantProject   bool
		wantTopic     string
		wantInitialJD bool
	}{
		{name: "simple_rag", target: "RAG", wantProject: true, wantTopic: "代码检索增强", wantInitialJD: true},
		{name: "compound_llm_rag_agent", target: "大模型应用（LLM/RAG/Agent）", wantProject: true, wantTopic: "代码检索增强", wantInitialJD: true},
		{name: "no_matching_evidence", target: "Kubernetes", wantProject: false, wantInitialJD: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, input := fixtureSet(t)
			targets := CompetencyTargets{Targets: []CompetencyTarget{{
				Name: tc.target, Priority: PriorityHigh, Kind: TargetTechnical,
			}}}
			input.Targets = CompetencyTargets{}
			input.Campus = &CampusContext{JDTargets: targets, ProjectName: "测试项目"}
			plan, err := Build(input)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantProject {
				if !hasProjectTopic(plan, tc.wantTopic) {
					t.Fatalf("compound target %q did not bind project topic %q", tc.target, tc.wantTopic)
				}
				entry := projectEntryForTarget(t, plan, TargetID(tc.target))
				if entry.SourceIntent != ProjectGrounded || entry.EvidenceStrength == EvidenceNone {
					t.Fatalf("matched project entry=%+v", entry)
				}
			} else {
				if !hasGeneralTarget(plan, tc.target) {
					t.Fatalf("unmatched target %q did not remain General", tc.target)
				}
				for _, entry := range plan.Entries {
					for _, target := range entry.Targets {
						if target.Name == tc.target && entry.SourceIntent != General {
							t.Fatalf("unmatched target fabricated project evidence: %+v", entry)
						}
					}
				}
			}
			selection := mustSelect(t, plan, 8)
			if !selection.Selected || selection.Entry == nil || selection.Target == nil {
				t.Fatalf("initial selection=%+v", selection)
			}
			if tc.wantInitialJD && selection.Target.TargetID != TargetID(tc.target) {
				t.Fatalf("initial target=%s want=%s", selection.Target.TargetID, TargetID(tc.target))
			}
		})
	}
}

func TestSelectionGroupsPutJDMatchedProjectBeforeGeneralAndUnrelatedProject(t *testing.T) {
	_, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{{
		Name: "Agent", Priority: PriorityHigh, Kind: TargetTechnical,
	}}}
	input.Campus = &CampusContext{
		JDTargets: CompetencyTargets{Targets: []CompetencyTarget{
			{
				Name: "跨团队协作", Priority: PriorityNormal, Kind: TargetGeneric,
				Competencies: []topic.Competency{topic.SystemsEngineering},
			},
			{Name: "Kubernetes", Priority: PriorityHigh, Kind: TargetTechnical},
		}},
		ProjectName: "测试项目",
	}
	plan, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}

	first := mustSelect(t, plan, 8)
	if !first.Selected || first.Entry == nil || first.Target == nil {
		t.Fatalf("initial selection=%+v", first)
	}
	target := findTarget(*first.Entry, first.Target.TargetID)
	if first.Entry.SourceIntent != ProjectGrounded || target == nil || !target.CampusJD || first.Target.TargetPriority != PriorityNormal {
		t.Fatalf("JD-matched project did not win group 1: selection=%+v target=%+v", first, target)
	}

	covered := plan
	for _, entry := range plan.Entries {
		if entry.SourceIntent != ProjectGrounded {
			continue
		}
		for _, targetRef := range entry.Targets {
			if !targetRef.CampusJD {
				continue
			}
			covered = coverTarget(t, covered, entry.EntryID, targetRef.TargetID, CoverageSufficient)
		}
	}
	second := mustSelect(t, covered, 7)
	if !second.Selected || second.Target == nil {
		t.Fatalf("second selection=%+v", second)
	}
	if second.Target.TargetID != TargetID("Kubernetes") || second.Entry.SourceIntent != General {
		t.Fatalf("JD General did not outrank unrelated project: entry=%+v target=%+v", second.Entry, second.Target)
	}
}

func projectEntryForTarget(t *testing.T, plan TopicPlan, targetID string) PlanEntry {
	t.Helper()
	for _, entry := range plan.Entries {
		if entry.SourceIntent != ProjectGrounded {
			continue
		}
		for _, target := range entry.Targets {
			if target.TargetID == targetID {
				return entry
			}
		}
	}
	t.Fatalf("project entry for target %s not found", targetID)
	return PlanEntry{}
}

func TestClarificationPreservesCurrentEntryAfterGroupPolicy(t *testing.T) {
	_, input := fixtureSet(t)
	input.Targets = CompetencyTargets{}
	input.Campus = &CampusContext{
		JDTargets: CompetencyTargets{Targets: []CompetencyTarget{
			{Name: "RAG", Priority: PriorityHigh, Kind: TargetTechnical},
			{Name: "Kubernetes", Priority: PriorityHigh, Kind: TargetTechnical},
		}},
		ProjectName: "测试项目",
	}
	plan, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}
	initial := mustSelect(t, plan, 8)
	next, err := SelectNext(
		context.Background(), plan,
		strategy.Decision{Status: strategy.Generate, CanGenerate: true, Strategy: strategy.Clarification},
		strategy.Budget{RemainingQuestions: 7, FollowUpsUsed: 0, MaxFollowUps: 2},
		initial.Entry.EntryID, initial.Target.CoverageKey,
	)
	if err != nil {
		t.Fatal(err)
	}
	if !next.Preserved || next.Entry == nil || next.Target == nil ||
		next.Entry.EntryID != initial.Entry.EntryID ||
		next.Target.CoverageKey != initial.Target.CoverageKey {
		t.Fatalf("clarification did not preserve JD-matched project: initial=%+v next=%+v", initial, next)
	}
}
