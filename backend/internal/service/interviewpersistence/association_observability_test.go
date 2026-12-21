package interviewpersistence

import (
	"strings"
	"testing"

	a "ai-eino-interview-agent/chatApp/agent_service/fact/association"
	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	st "ai-eino-interview-agent/chatApp/contract/interviewstate"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

func TestAssociationLogSummaryIsContentFree(t *testing.T) {
	plan := a.Plan{
		ModelStatus: "canceled_or_timeout",
		Proposals: []a.Proposal{
			{
				Relation: a.Corrected, Status: "confirmed", Basis: "semantic_proposal",
				Reason: "SECRET_SOURCE_OR_ANSWER",
			},
			{
				Relation: a.Unconfirmed, Status: "failed", Basis: "semantic_proposal",
				Reason: "SECRET_MODEL_REASON",
			},
			{
				Relation: a.IndependentFact, Status: "confirmed", Basis: "scope_comparison",
				Reason: "no_relevant_history",
			},
		},
	}
	conclusions, unresolved := associationLogSummary(plan)
	if !strings.Contains(conclusions, "corrected/confirmed/semantic_proposal:1") ||
		!strings.Contains(conclusions, "independent_fact/confirmed/scope_comparison:1") ||
		unresolved != "association_canceled_or_timeout" {
		t.Fatalf("summary=%q unresolved=%q", conclusions, unresolved)
	}
	if strings.Contains(conclusions, "SECRET") || strings.Contains(unresolved, "SECRET") {
		t.Fatalf("sensitive model reason leaked: %q %q", conclusions, unresolved)
	}
}

func TestAssociationLogSummaryUsesStableModelErrorCode(t *testing.T) {
	plan := a.Plan{
		ModelStatus:    "failed",
		ModelErrorCode: "corrected_coverage_incomplete",
		Proposals: []a.Proposal{{
			Relation: a.Unconfirmed, Status: "failed", Basis: "unverified",
			Reason: "SECRET_MODEL_REASON",
		}},
	}
	conclusions, unresolved := associationLogSummary(plan)
	if !strings.Contains(conclusions, "unconfirmed/failed/unverified:1") ||
		unresolved != "corrected_coverage_incomplete" ||
		strings.Contains(conclusions+unresolved, "SECRET") {
		t.Fatalf("summary=%q unresolved=%q", conclusions, unresolved)
	}
}

func TestStage55HistoryCarriesPublishedCorrectiveTarget(t *testing.T) {
	loaded := repo.LoadedSession{
		Snapshot: p.SnapshotDTO{
			Scope:   p.Scope{UserID: 7, ReportID: 76, SessionID: "report76"},
			Version: 10,
		},
		State: st.State{
			Published:    5,
			CurrentTopic: "RAG与AI Agent编排",
			Questions: map[int32]st.PublishedQuestion{
				5: {
					Index: 5, TopicID: "RAG与AI Agent编排",
					TargetErrorID: "err-report76-q4", Strategy: strategy.Corrective,
				},
			},
		},
	}
	history, err := stage55History(loaded)
	if err != nil {
		t.Fatal(err)
	}
	if history.PublishedTarget != "err-report76-q4" ||
		history.PublishedStrategy != strategy.Corrective ||
		history.Owner.ReportID != 76 {
		t.Fatalf("published corrective binding lost: %+v", history)
	}
}

func TestObservationsV2ConfirmedRepeatTargetsStillIncorrect(t *testing.T) {
	const target = "err-report77-q5"
	index := 0
	plan := a.Plan{Proposals: []a.Proposal{{
		ErrorID: target, FactIndex: index, Relation: a.Paraphrase,
		Status: "confirmed", Basis: "semantic_proposal", Reason: "repeat_confirmed",
	}}}
	assessment := repo.AssessmentPayload{
		AttemptID: "attempt-report77-q6",
		Fact: p.RoleDTO[ie.FactAssessment]{
			Status: feedback.Succeeded,
			Value: &ie.FactAssessment{
				Status: ie.FactStatusCompleted,
				Claims: []ie.FactCheckResult{{Verdict: ie.VerdictIncorrect}},
			},
		},
	}
	observations := observationsV2(
		Request{Identity: Identity{OperationID: "attempt-report77-q6"}},
		plan, assessment, target,
	)
	if len(observations.Corrections) != 1 {
		t.Fatalf("corrections=%+v", observations.Corrections)
	}
	got := observations.Corrections[0]
	if got.TargetErrorID != target || got.Kind != st.StillIncorrect ||
		got.FactIndex == nil || *got.FactIndex != index ||
		got.Reason != "repeat_confirmed" {
		t.Fatalf("confirmed repeat was not mapped to unresolved lifecycle input: %+v", got)
	}
}
