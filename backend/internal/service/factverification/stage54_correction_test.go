package factverification

import (
	"strings"
	"testing"

	fact "ai-eino-interview-agent/chatApp/agent_service/fact"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
)

const stage54CorrectionSource = "func ImportText(content string) error {\n\tif content == \"\" {\n\t\treturn errors.New(\"content is empty, nothing to import\")\n\t}\n\treturn SplitMarkdown(content)\n}"

func stage54CorrectionFixture() (fv.JointEvidenceInputV2, map[string]stage54Citation, string) {
	const claimID = "claim-correction"
	input := fv.JointEvidenceInputV2{
		Protocol: fv.JointSemanticProtocolV2,
		Claims: []fv.JointClaimInputV2{{
			ClaimID:         claimID,
			ClaimText:       "ImportText 不在入口拒绝空文本，而是交给 SplitMarkdown。",
			RequiredDomains: []fv.EvidenceDomain{fv.EvidenceDomainPrivate},
			Evidence: []fv.JointEvidenceItem{{
				CitationID: "private-cite", EvidenceID: "private-evidence",
				Domain: fv.EvidenceDomainPrivate, Content: stage54CorrectionSource,
			}},
		}},
	}
	citations := map[string]stage54Citation{
		"private-cite": {
			CitationID: "private-cite", EvidenceID: "private-evidence",
			ClaimID: claimID, Domain: fv.EvidenceDomainPrivate,
			Content:   stage54CorrectionSource,
			ProjectID: 4, BuildID: strings.Repeat("a", 64),
			ManifestHash: strings.Repeat("b", 64), FileID: 528,
			Path: "importer.go", StartLine: 374, EndLine: 444,
			StartByte: 10282, EndByte: 12974,
			FileHash: strings.Repeat("c", 64), ContentHash: strings.Repeat("d", 64),
		},
	}
	return input, citations, claimID
}

func stage54CorrectionDraft(claimID string, relation string, coverage fv.SemanticCoverageV2, status fv.CorrectionSupportStatus, text string, refs []string) fv.JointSemanticDraftV2 {
	return fv.JointSemanticDraftV2{Results: []fv.JointClaimResultDraftV2{{
		ClaimID: claimID,
		DomainResults: []fv.JointDomainResultDraftV2{{
			Domain: fv.EvidenceDomainPrivate, Relation: relation, Coverage: coverage,
			Citations: []fv.JointCitationDraftV2{{
				CitationID: "private-cite",
				Quote:      "if content == \"\" {\n\t\treturn errors.New(\"content is empty, nothing to import\")\n\t}",
			}},
			Reason: "源码在入口直接拒绝空字符串。",
		}},
		OverallRelation: relation, OverallReason: "整命题由同一源码分块直接判定。",
		NecessaryPremise: "none", RefutedProposition: "", NecessityBasis: "",
		CorrectionText: text, CorrectionRefs: refs, CorrectionStatus: status,
		Unresolved: []string{},
	}}}
}

func stage54CorrectionDecision(semantic fact.ClaimSemanticResultV2) fact.ClaimVerificationV2 {
	route := fact.ClaimVerificationPlanV2{
		ClaimID:         semantic.ClaimID,
		RequiredDomains: []fv.EvidenceDomain{fv.EvidenceDomainPrivate},
		Risk:            fv.RiskAssessment{EffectiveCriticality: fv.Core},
	}
	claim := stage54CorrectionClaim(semantic.ClaimID)
	verification := fact.ClaimVerificationV2{
		AtomicClaim: claim, RequiredDomains: route.RequiredDomains,
		FinalVerdict: ie.VerdictUnknown, FinalizationStatus: fv.Finalized,
		Severity: ie.SeverityNone, CitationIDs: []string{}, UncertaintyCodes: []string{}, OperationalErrors: []string{},
	}
	decideStage54Claim(&verification, route, &semantic, nil, "", &Stage54BusinessContext{
		ClaimID: claim.ClaimID, CoreTarget: "ImportText 空文本入口边界",
		EvidenceIDs: []string{"private-evidence"}, TrustedBasisHash: strings.Repeat("e", 64),
	}, false, false)
	return verification
}

func stage54CorrectionClaim(claimID string) fv.AtomicClaim {
	return fv.AtomicClaim{
		ClaimID: claimID, ClaimText: "ImportText 不在入口拒绝空文本，而是交给 SplitMarkdown。",
		ClaimType: ie.ClaimTypeAPIBehavior, Criticality: fv.Core,
	}
}

func TestStage54NaturalLanguageCorrectionIsBoundToRefutingSource(t *testing.T) {
	input, citations, claimID := stage54CorrectionFixture()
	correction := "ImportText 会直接拒绝空字符串，但不会覆盖仅由空白字符组成的文本。"
	draft := stage54CorrectionDraft(
		claimID, "refutes", fv.SemanticCoverageFull,
		fv.CorrectionSupportSupported, correction, []string{"private-cite"},
	)
	bound, err := bindStage54Draft(draft, input, citations)
	if err != nil || len(bound) != 1 {
		t.Fatalf("bind natural-language correction: %v %+v", err, bound)
	}
	if bound[0].CorrectionSupportStatus != fv.CorrectionSupportSupported ||
		bound[0].CorrectionText != correction ||
		len(bound[0].CorrectionEvidenceRefs) != 1 ||
		bound[0].CorrectionEvidenceRefs[0] != "private-cite" {
		t.Fatalf("correction binding lost: %+v", bound[0])
	}
	verification := stage54CorrectionDecision(bound[0])
	if verification.FinalVerdict != ie.VerdictIncorrect || verification.Severity != ie.SeverityE2 ||
		verification.Correction != correction ||
		verification.CorrectionSupportStatus != fv.CorrectionSupportSupported ||
		verification.DecisionBasis != "semantic_refuted" {
		t.Fatalf("natural-language correction verdict: %+v", verification)
	}
}

func TestStage54RefutationWithoutTrustedBasisOrCorrectionStaysBoundary(t *testing.T) {
	input, citations, claimID := stage54CorrectionFixture()
	forged := "这是一段没有证据支持的答案。"
	draft := stage54CorrectionDraft(
		claimID, "refutes", fv.SemanticCoverageFull,
		fv.CorrectionSupportSupported, forged, []string{"forged-correction-ref"},
	)
	bound, err := bindStage54Draft(draft, input, citations)
	if err != nil {
		t.Fatalf("forged correction ref must not erase valid refutation: %v", err)
	}
	if bound[0].CorrectionSupportStatus != fv.CorrectionSupportUnavailable ||
		bound[0].CorrectionText != "" || len(bound[0].CorrectionEvidenceRefs) != 0 {
		t.Fatalf("forged correction was accepted: %+v", bound[0])
	}
	verification := stage54CorrectionDecision(bound[0])
	if verification.FinalVerdict != ie.VerdictIncorrect || verification.Severity != ie.SeverityE2 ||
		verification.Correction != "" ||
		verification.CorrectionSupportStatus != fv.CorrectionSupportUnavailable {
		t.Fatalf("unsupported correction verdict: %+v", verification)
	}

	route := fact.ClaimVerificationPlanV2{
		ClaimID: claimID, RequiredDomains: []fv.EvidenceDomain{fv.EvidenceDomainPrivate},
		Risk: fv.RiskAssessment{EffectiveCriticality: fv.Core},
	}
	withoutBasis := fact.ClaimVerificationV2{
		AtomicClaim: stage54CorrectionClaim(claimID), RequiredDomains: route.RequiredDomains,
		FinalVerdict: ie.VerdictUnknown, FinalizationStatus: fv.Finalized,
		Severity: ie.SeverityNone, CitationIDs: []string{}, UncertaintyCodes: []string{}, OperationalErrors: []string{},
	}
	decideStage54Claim(&withoutBasis, route, &bound[0], nil, "", nil, false, false)
	if withoutBasis.FinalVerdict != ie.VerdictUnknown || withoutBasis.Severity != ie.SeverityNone {
		t.Fatalf("private refutation upgraded without trusted basis: %+v", withoutBasis)
	}
}

func TestStage54PartialOrForgedEvidenceNeverBecomesIncorrect(t *testing.T) {
	input, citations, claimID := stage54CorrectionFixture()
	partial := stage54CorrectionDraft(
		claimID, "refutes", fv.SemanticCoveragePartial,
		fv.CorrectionSupportSupported, "不能仅凭部分证据生成的标准答案", []string{"private-cite"},
	)
	bound, err := bindStage54Draft(partial, input, citations)
	if err != nil {
		t.Fatal(err)
	}
	verification := stage54CorrectionDecision(bound[0])
	if verification.FinalVerdict != ie.VerdictUnknown || verification.Severity != ie.SeverityNone ||
		verification.Correction != "" {
		t.Fatalf("partial refutation upgraded: %+v", verification)
	}

	forged := stage54CorrectionDraft(
		claimID, "refutes", fv.SemanticCoverageFull,
		fv.CorrectionSupportUnavailable, "", []string{},
	)
	forged.Results[0].DomainResults[0].Citations[0].CitationID = "forged-domain-citation"
	if _, err := bindStage54Draft(forged, input, citations); err == nil {
		t.Fatal("forged domain citation was accepted")
	}
}

func TestStage54CorrectionFieldsNeverDriveVerdictOrSeverity(t *testing.T) {
	input, citations, claimID := stage54CorrectionFixture()
	for _, relation := range []string{"supports", "conflict"} {
		t.Run(relation, func(t *testing.T) {
			draft := stage54CorrectionDraft(
				claimID, relation, fv.SemanticCoverageFull,
				fv.CorrectionSupportSupported, "不应由纠正字段驱动的标准答案", []string{"private-cite"},
			)
			bound, err := bindStage54Draft(draft, input, citations)
			if err != nil {
				t.Fatal(err)
			}
			verification := stage54CorrectionDecision(bound[0])
			if verification.Severity != ie.SeverityNone || verification.Correction != "" ||
				verification.CorrectionSupportStatus != "" {
				t.Fatalf("correction field leaked into verdict: %+v", verification)
			}
			if relation == "supports" && verification.FinalVerdict != ie.VerdictCorrect {
				t.Fatalf("supporting evidence was not Correct: %+v", verification)
			}
			if relation == "conflict" && verification.FinalVerdict != ie.VerdictUnknown {
				t.Fatalf("conflicting evidence became decisive: %+v", verification)
			}
		})
	}
}
