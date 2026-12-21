package strategy

import (
	"context"
	"testing"

	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

func TestV2BlockedUnknownDegradesWithoutClarification(t *testing.T) {
	for _, reason := range []string{
		"knowledge_unavailable",
		"project_evidence_unavailable",
		"budget_exhausted",
	} {
		t.Run(reason, func(t *testing.T) {
			r := fixture()
			facts(&r, claim(intervieweval.VerdictUnknown, intervieweval.SeverityNone, "甲"))
			r.FactRouting = []FactRoutingSignal{{
				FinalizationStatus: "risk_blocked",
				DecisionBasis:      "unverified",
				ReasonCode:         reason,
			}}
			decision, err := Route(context.Background(), r)
			if err != nil {
				t.Fatal(err)
			}
			if decision.Strategy != NewTopic || decision.ReasonCode != NoPriorityIssue ||
				!decision.Degraded || decision.FactIndex != nil {
				t.Fatalf("blocked unknown consumed clarification: %+v", decision)
			}
		})
	}
}

func TestV2PlannedSkipIsNotTreatedAsVerificationDegradation(t *testing.T) {
	r := fixture()
	facts(&r, claim(intervieweval.VerdictUnknown, intervieweval.SeverityNone, "甲"))
	r.FactRouting = []FactRoutingSignal{{
		FinalizationStatus: "planned_skip",
		DecisionBasis:      "unverified",
		ReasonCode:         "non_assertion",
	}}
	decision, err := Route(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if decision.Strategy != NewTopic || decision.ReasonCode != NoPriorityIssue ||
		decision.Degraded || decision.FactIndex != nil {
		t.Fatalf("planned skip decision=%+v", decision)
	}
}

func TestV2GenuineAmbiguityStillTriggersClarification(t *testing.T) {
	for _, reason := range []string{"conditions_missing", "version_ambiguous"} {
		t.Run(reason, func(t *testing.T) {
			r := fixture()
			facts(&r, claim(intervieweval.VerdictUnknown, intervieweval.SeverityNone, "甲"))
			r.FactRouting = []FactRoutingSignal{{
				FinalizationStatus: "risk_blocked",
				DecisionBasis:      "unverified",
				ReasonCode:         reason,
			}}
			decision, err := Route(context.Background(), r)
			if err != nil {
				t.Fatal(err)
			}
			if decision.Strategy != Clarification || decision.ReasonCode != UncertainFact ||
				decision.FactIndex == nil || *decision.FactIndex != 0 {
				t.Fatalf("genuine ambiguity=%+v", decision)
			}
		})
	}
}

func TestV2UnverifiedUnknownDefersToQuality(t *testing.T) {
	r := fixture()
	soft(&r)
	facts(&r, claim(intervieweval.VerdictUnknown, intervieweval.SeverityNone, "甲"))
	r.FactRouting = []FactRoutingSignal{{
		FinalizationStatus: "risk_blocked",
		DecisionBasis:      "unverified",
		ReasonCode:         "knowledge_unavailable",
	}}
	decision, err := Route(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if decision.Strategy != Deepening || decision.ReasonCode != QualityInsufficient ||
		!decision.Degraded || decision.FactIndex != nil {
		t.Fatalf("quality was not consulted after blocked unknown: %+v", decision)
	}
}

func TestV2VerifiedCorrectiveOutranksBlockedUnknown(t *testing.T) {
	r := fixture()
	wrong := claim(intervieweval.VerdictIncorrect, intervieweval.SeverityE2, "甲")
	unknown := claim(intervieweval.VerdictUnknown, intervieweval.SeverityNone, "乙")
	facts(&r, unknown, wrong)
	r.FactRouting = []FactRoutingSignal{
		{FinalizationStatus: "risk_blocked", DecisionBasis: "unverified", ReasonCode: "knowledge_unavailable"},
		{FinalizationStatus: "finalized", DecisionBasis: "code_verified", ReasonCode: "code_refuted"},
	}
	decision, err := Route(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if decision.Strategy != Corrective || decision.ReasonCode != CoreFactE2 ||
		decision.FactIndex == nil || *decision.FactIndex != 1 {
		t.Fatalf("verified corrective did not win: %+v", decision)
	}
}

func TestCorrectButShallowProjectAnswerStillDeepens(t *testing.T) {
	r := fixture()
	soft(&r)
	facts(&r, claim(intervieweval.VerdictCorrect, intervieweval.SeverityNone, "甲"))
	r.FactRouting = []FactRoutingSignal{{
		FinalizationStatus: "finalized",
		DecisionBasis:      "semantic_all_domains_supported",
		ReasonCode:         "source_verified",
	}}
	decision, err := Route(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if decision.Strategy != Deepening || decision.ReasonCode != QualityInsufficient ||
		decision.Degraded || decision.FactIndex != nil {
		t.Fatalf("correct shallow answer=%+v", decision)
	}
}
