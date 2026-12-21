package fact

import (
	"strings"
	"testing"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
)

func TestLegacyCorrectionV2MarksUnavailableWithoutLeakingAnswer(t *testing.T) {
	unsupported := "这条纠正说明没有源码证据支持。"
	claim := ClaimVerificationV2{
		FinalVerdict:            ie.VerdictIncorrect,
		Severity:                ie.SeverityE2,
		Correction:              unsupported,
		CorrectionSupportStatus: fv.CorrectionSupportUnavailable,
	}
	got := legacyCorrectionV2(claim)
	if got != CorrectionUnavailableFollowup || strings.Contains(got, unsupported) {
		t.Fatalf("unavailable correction leaked: %q", got)
	}
	claim.Correction = ""
	if got := legacyCorrectionV2(claim); got != CorrectionUnavailableFollowup {
		t.Fatalf("unavailable correction mapping changed: %q", got)
	}
	claim.Correction = "有证据支持的自然语言概括"
	claim.CorrectionSupportStatus = fv.CorrectionSupportSupported
	if got := legacyCorrectionV2(claim); got != claim.Correction {
		t.Fatalf("supported correction lost: %q", got)
	}
}

func TestStage54CorrectionValidationDecouplesVerdictFromAnswer(t *testing.T) {
	semantic := ClaimSemanticResultV2{
		ClaimID: "claim-correction",
		DomainResults: []DomainSemanticResultV2{{
			Domain: fv.EvidenceDomainPrivate, Relation: "refutes",
			Coverage: fv.SemanticCoverageFull,
			Citations: []BoundJointCitationV2{{
				CitationID: "private-cite", EvidenceID: "private-evidence",
				ClaimID: "claim-correction", Domain: fv.EvidenceDomainPrivate,
			}},
		}},
		CorrectionSupportStatus: fv.CorrectionSupportUnavailable,
	}
	claim := ClaimVerificationV2{
		Severity: ie.SeverityE2, DecisionBasis: "semantic_refuted",
		CorrectionSupportStatus: fv.CorrectionSupportUnavailable,
		Semantic:                &semantic,
	}
	if err := validateStage54CorrectionV2(claim); err != nil {
		t.Fatalf("unavailable correction blocked refutation verdict: %v", err)
	}

	claim.Correction = "未经证据支持的答案"
	if err := validateStage54CorrectionV2(claim); err == nil {
		t.Fatal("unavailable correction carried answer text")
	}

	natural := "ImportText 会直接拒绝空字符串，而不是交给 SplitMarkdown。"
	semantic.CorrectionText = natural
	semantic.CorrectionEvidenceRefs = []string{"private-cite"}
	semantic.CorrectionSupportStatus = fv.CorrectionSupportSupported
	claim.Correction = natural
	claim.CorrectionEvidenceRefs = []string{"private-cite"}
	claim.CorrectionSupportStatus = fv.CorrectionSupportSupported
	if err := validateStage54CorrectionV2(claim); err != nil {
		t.Fatalf("bound natural-language correction rejected: %v", err)
	}
	claim.CorrectionEvidenceRefs = []string{"forged-cite"}
	if err := validateStage54CorrectionV2(claim); err == nil {
		t.Fatal("forged correction reference accepted")
	}
}
