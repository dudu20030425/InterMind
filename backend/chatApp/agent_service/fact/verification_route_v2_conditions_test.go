package fact

import (
	"testing"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

func TestPrivateFixedProjectExplicitNegationCanUseCodeRAG(t *testing.T) {
	entry := fv.ExtractionEntry{Claim: fv.AtomicClaim{
		ClaimID:    "claim_explicit_negation",
		Ordinal:    2,
		ClaimText:  "ImportText 入口不会直接拒绝空字符串，而是将其继续交给 SplitMarkdown。",
		Candidates: fv.CandidateSemantics{Subject: "ImportText", Relation: "不会直接拒绝", Object: "空字符串"},
		Negation:   fv.NegationUnknown,
		Conditions: fv.Conditions{Status: fv.Expressed, Texts: []string{"空字符串"}},
	}}
	requirement := fv.ClaimVerificationRequirement{
		Scope: fv.ClaimScopePrivate, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPrivate},
	}
	risk := fv.RiskAssessment{
		EffectiveCriticality: fv.Core,
		Flags:                []fv.RiskFlag{fv.RiskVersionSensitive, fv.RiskNegationAmbiguous},
	}
	candidate := chooseVerificationCandidateV2(
		entry.Claim.ClaimText, entry, requirement, risk, stage51Context(), stage51Project(fv.ProjectAvailable),
	)
	if candidate.Disposition != VerificationCandidateEligible ||
		candidate.Reason != fv.ReasonPrivateEvidence ||
		len(candidate.RequiredMethods) != 1 || candidate.RequiredMethods[0] != fv.MethodCodeRAG {
		t.Fatalf("explicit private negation was blocked before source verification: %+v", candidate)
	}
}

func TestPrivateFixedProjectExplicitConditionCanUseCodeRAG(t *testing.T) {
	entry := fv.ExtractionEntry{Claim: fv.AtomicClaim{
		ClaimID: "claim_explicit_condition", Ordinal: 1,
		ClaimText:  "当 content == \"\" 时，ImportText 直接返回错误。",
		Candidates: fv.CandidateSemantics{Subject: "ImportText", Relation: "直接返回", Object: "错误"},
		Negation:   fv.Affirmed,
		Conditions: fv.Conditions{Status: fv.Expressed, Texts: []string{"content == \"\""}},
	}}
	requirement := fv.ClaimVerificationRequirement{
		Scope: fv.ClaimScopePrivate, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPrivate},
	}
	risk := fv.RiskAssessment{
		EffectiveCriticality: fv.Core,
		Flags:                []fv.RiskFlag{fv.RiskConditionsAmbiguous},
	}
	candidate := chooseVerificationCandidateV2(
		entry.Claim.ClaimText, entry, requirement, risk, stage51Context(), stage51Project(fv.ProjectAvailable),
	)
	if candidate.Disposition != VerificationCandidateEligible {
		t.Fatalf("explicit private condition was blocked before source verification: %+v", candidate)
	}
}

func TestPrivateFixedProjectAmbiguityNegativesStayBlocked(t *testing.T) {
	tests := []struct {
		name       string
		claim      fv.AtomicClaim
		riskFlags  []fv.RiskFlag
		topic      fv.TrustedTopicContext
		project    fv.ProjectAvailabilityStatus
		wantReason fv.RoutingReasonCode
	}{
		{
			name: "unknown_condition",
			claim: fv.AtomicClaim{
				ClaimID: "claim_unknown_condition", ClaimText: "如果配置启用，ImportText 会拒绝空字符串。",
				Candidates: fv.CandidateSemantics{Subject: "ImportText", Object: "空字符串"},
				Negation:   fv.Affirmed, Conditions: fv.Conditions{Status: fv.ContextUnknown, Texts: []string{}},
			},
			riskFlags: []fv.RiskFlag{fv.RiskConditionsAmbiguous},
			topic:     stage51Context().Topic, project: fv.ProjectAvailable,
			wantReason: fv.ReasonConditionsMissing,
		},
		{
			name: "comparison_missing",
			claim: fv.AtomicClaim{
				ClaimID: "claim_comparison_missing", ClaimText: "Go 实现比 Java 实现更快。",
				Candidates: fv.CandidateSemantics{Subject: "Go 实现", Object: "Java 实现"},
				Negation:   fv.Affirmed, Conditions: fv.Conditions{Status: fv.NotExpressed, Texts: []string{}},
				Comparison: "",
			},
			riskFlags: []fv.RiskFlag{fv.RiskConditionsAmbiguous, fv.RiskComparisonAmbiguous},
			topic:     stage51Context().Topic, project: fv.ProjectAvailable,
			wantReason: fv.ReasonConditionsMissing,
		},
		{
			name: "public_claim",
			claim: fv.AtomicClaim{
				ClaimID: "claim_public", ClaimText: "ImportText 不会拒绝空字符串。",
				Candidates: fv.CandidateSemantics{Subject: "ImportText", Object: "空字符串"},
				Negation:   fv.NegationUnknown, Conditions: fv.Conditions{Status: fv.NotExpressed, Texts: []string{}},
			},
			riskFlags: []fv.RiskFlag{fv.RiskNegationAmbiguous},
			topic:     stage51Context().Topic, project: fv.ProjectAvailable,
			wantReason: fv.ReasonConditionsMissing,
		},
		{
			name: "project_unavailable",
			claim: fv.AtomicClaim{
				ClaimID: "claim_no_project", ClaimText: "ImportText 不会拒绝空字符串。",
				Candidates: fv.CandidateSemantics{Subject: "ImportText", Object: "空字符串"},
				Negation:   fv.NegationUnknown, Conditions: fv.Conditions{Status: fv.NotExpressed, Texts: []string{}},
			},
			riskFlags: []fv.RiskFlag{fv.RiskNegationAmbiguous},
			topic:     stage51Context().Topic, project: fv.ProjectUnbound,
			wantReason: fv.ReasonConditionsMissing,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			scope := fv.ClaimScopePrivate
			if tc.name == "public_claim" {
				scope = fv.ClaimScopePublic
			}
			entry := fv.ExtractionEntry{Claim: tc.claim}
			requirement := fv.ClaimVerificationRequirement{Scope: scope, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPrivate}}
			if scope == fv.ClaimScopePublic {
				requirement.EvidenceDomains = []fv.EvidenceDomain{fv.EvidenceDomainPublic}
			}
			risk := fv.RiskAssessment{EffectiveCriticality: fv.Core, Flags: tc.riskFlags}
			routing := stage51Context()
			routing.Topic = tc.topic
			candidate := chooseVerificationCandidateV2(
				tc.claim.ClaimText, entry, requirement, risk, routing, stage51Project(tc.project),
			)
			if candidate.Disposition == VerificationCandidateEligible || candidate.Reason != tc.wantReason {
				t.Fatalf("ambiguity was relaxed: %+v", candidate)
			}
		})
	}
}

func TestTrustedNoPrerequisiteTopicResolvesPrivateConditionLabel(t *testing.T) {
	entry := fv.ExtractionEntry{Claim: fv.AtomicClaim{
		ClaimID: "claim_trusted_no_prerequisite", ClaimText: "ImportText 会拒绝空字符串。",
		Candidates: fv.CandidateSemantics{Subject: "ImportText", Object: "空字符串"},
		Negation:   fv.Affirmed, Conditions: fv.Conditions{Status: fv.ContextUnknown, Texts: []string{}},
	}}
	requirement := fv.ClaimVerificationRequirement{
		Scope: fv.ClaimScopePrivate, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPrivate},
	}
	topic := stage51Context().Topic
	topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{}}
	routing := stage51Context()
	routing.Topic = topic
	candidate := chooseVerificationCandidateV2(
		entry.Claim.ClaimText, entry, requirement,
		fv.RiskAssessment{EffectiveCriticality: fv.Core, Flags: []fv.RiskFlag{fv.RiskConditionsAmbiguous}},
		routing, stage51Project(fv.ProjectAvailable),
	)
	if candidate.Disposition != VerificationCandidateEligible {
		t.Fatalf("trusted no-prerequisite topic did not reach fixed source: %+v", candidate)
	}
}
