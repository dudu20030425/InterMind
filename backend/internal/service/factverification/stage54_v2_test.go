package factverification

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	fact "ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func stage54SemanticFixture(publicRelation, privateRelation, overall string) *fact.ClaimSemanticResultV2 {
	return &fact.ClaimSemanticResultV2{
		OverallRelation: overall, OverallReason: "融合测试",
		DomainResults: []fact.DomainSemanticResultV2{
			{Domain: fv.EvidenceDomainPublic, Relation: publicRelation, Coverage: fv.SemanticCoverageFull,
				Citations: []fact.BoundJointCitationV2{{CitationID: "public_cite", EvidenceID: "public_evidence", Domain: fv.EvidenceDomainPublic, Quote: "公共证据"}}, Reason: "public"},
			{Domain: fv.EvidenceDomainPrivate, Relation: privateRelation, Coverage: fv.SemanticCoverageFull,
				Citations: []fact.BoundJointCitationV2{{CitationID: "private_cite", EvidenceID: "private_evidence", Domain: fv.EvidenceDomainPrivate, Quote: "私有证据"}}, Reason: "private"},
		},
	}
}

func TestStage54FusionMatrix(t *testing.T) {
	route := fact.ClaimVerificationPlanV2{
		RequiredDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic, fv.EvidenceDomainPrivate},
		Risk:            fv.RiskAssessment{EffectiveCriticality: fv.Core},
	}
	claim := fv.AtomicClaim{ClaimText: "Redis cache requires expiration handling.", ClaimType: ie.ClaimTypePrinciple, Criticality: fv.Core}
	for _, tc := range []struct {
		name     string
		semantic *fact.ClaimSemanticResultV2
		want     ie.Verdict
		severity ie.Severity
		corr     string
		business *Stage54BusinessContext
	}{
		{"both_support", stage54SemanticFixture("supports", "supports", "supports"), ie.VerdictCorrect, ie.SeverityNone, "", nil},
		{"local_support_overall_insufficient", stage54SemanticFixture("supports", "supports", "insufficient"), ie.VerdictUnknown, ie.SeverityNone, "", nil},
		{"public_only", stage54SemanticFixture("supports", "insufficient", "insufficient"), ie.VerdictUnknown, ie.SeverityNone, "", nil},
		{"private_only", stage54SemanticFixture("insufficient", "supports", "insufficient"), ie.VerdictUnknown, ie.SeverityNone, "", nil},
		{"local_only_refute", stage54SemanticFixture("refutes", "supports", "refutes"), ie.VerdictUnknown, ie.SeverityNone, "", nil},
		{"whole_refute_overall_insufficient", stage54SemanticFixture("refutes", "refutes", "insufficient"), ie.VerdictUnknown, ie.SeverityNone, "", nil},
		{"whole_refute", stage54SemanticFixture("refutes", "refutes", "refutes"), ie.VerdictUnknown, ie.SeverityNone, "", nil},
		{"whole_refute_without_business", stage54SemanticFixture("refutes", "refutes", "refutes"), ie.VerdictUnknown, ie.SeverityNone, "", nil},
		{"whole_refute_missing_correction", stage54SemanticFixture("refutes", "refutes", "refutes"), ie.VerdictUnknown, ie.SeverityNone, "", nil},
		{"necessary_refute", func() *fact.ClaimSemanticResultV2 {
			result := stage54SemanticFixture("refutes", "insufficient", "insufficient")
			result.NecessaryPremise, result.RefutedProposition, result.NecessityBasis, result.CorrectionText = true, "Redis cache", "direct clause", "纠正"
			return result
		}(), ie.VerdictUnknown, ie.SeverityNone, "", nil},
		{"unclear_necessity", func() *fact.ClaimSemanticResultV2 {
			result := stage54SemanticFixture("refutes", "insufficient", "insufficient")
			result.NecessaryPremise, result.RefutedProposition, result.NecessityBasis, result.CorrectionText = false, "", "", "纠正"
			return result
		}(), ie.VerdictUnknown, ie.SeverityNone, "", nil},
		{"conflict", func() *fact.ClaimSemanticResultV2 {
			result := stage54SemanticFixture("conflict", "insufficient", "conflict")
			return result
		}(), ie.VerdictUnknown, ie.SeverityNone, "", nil},
		{"missing_correction", stage54SemanticFixture("refutes", "insufficient", "refutes"), ie.VerdictUnknown, ie.SeverityNone, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			switch tc.name {
			case "whole_refute", "whole_refute_without_business", "local_only_refute":
				tc.semantic.CorrectionText = "公共证据"
				tc.semantic.CorrectionEvidenceRefs = []string{"public_cite", "private_cite"}
				tc.semantic.CorrectionSupportStatus = fv.CorrectionSupportSupported
			}
			verification := fact.ClaimVerificationV2{
				AtomicClaim: claim, RequiredDomains: route.RequiredDomains,
				FinalVerdict: ie.VerdictUnknown, FinalizationStatus: fv.Finalized, Severity: ie.SeverityNone,
				CitationIDs: []string{}, UncertaintyCodes: []string{}, OperationalErrors: []string{},
			}
			decideStage54Claim(&verification, route, tc.semantic, nil, "", tc.business, false, false)
			if verification.FinalVerdict != tc.want || verification.Severity != tc.severity ||
				verification.Correction != tc.corr {
				t.Fatal("fusion matrix", tc.name, verification, tc.want, tc.severity, tc.corr)
			}
		})
	}
}

func TestStage54FusionPreservesOperationalFailure(t *testing.T) {
	claim := fact.ClaimVerificationV2{
		AtomicClaim:  fv.AtomicClaim{ClaimText: "Redis cache requires expiration handling.", ClaimType: ie.ClaimTypePrinciple},
		FinalVerdict: ie.VerdictUnknown, FinalizationStatus: fv.FinalizationFailed,
	}
	route := fact.ClaimVerificationPlanV2{RequiredDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic}}
	decideStage54Claim(&claim, route, nil, nil, "", nil, true, false)
	if claim.FinalVerdict != ie.VerdictUnknown || claim.FinalizationStatus != fv.FinalizationFailed {
		t.Fatal("operational failure became verdict", claim)
	}
}

func TestStage54PostBatchFinalizationBoundary(t *testing.T) {
	for _, tc := range []struct {
		name        string
		state       fact.VerificationTaskState
		semantic    bool
		publication bool
		modeled     bool
		wantStatus  fv.FinalizationStatus
		wantCode    string
	}{
		{"reserved", fact.VerificationReserved, false, false, false, fv.Pending, "evidence_batch_pending"},
		{"running", fact.VerificationRunning, false, false, false, fv.Pending, "evidence_batch_pending"},
		{"publication_missing", fact.VerificationSucceeded, false, false, false, fv.FinalizationFailed, "semantic_result_missing_after_success"},
		{"modeled_result_missing", fact.VerificationSucceeded, false, true, true, fv.FinalizationFailed, "semantic_result_missing_after_success"},
		{"normal_no_evidence", fact.VerificationSucceeded, false, true, false, "", ""},
		{"published", fact.VerificationSucceeded, true, true, true, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, code := stage54PostBatchStatus(tc.state, tc.semantic, tc.publication, tc.modeled)
			if status != tc.wantStatus || code != tc.wantCode {
				t.Fatal("post-batch status", status, code)
			}
		})
	}
}

func TestStage54RuleAndSemanticDomainFusion(t *testing.T) {
	route := fact.ClaimVerificationPlanV2{
		RequiredDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic, fv.EvidenceDomainPrivate},
		Risk:            fv.RiskAssessment{EffectiveCriticality: fv.Core},
	}
	claim := fv.AtomicClaim{ClaimText: "Redis cache requires expiration handling.", ClaimType: ie.ClaimTypePrinciple, Criticality: fv.Core}
	ruleSupport := &rules.RuleResult{
		Method: fv.MethodRule, ExecutionStatus: rules.Succeeded, Relation: rules.Supports,
		Check:      rules.ApplicabilityResult{Input: rules.RuleInput{Coverage: rules.CoverageDescription{Coverage: fv.CoverageFull}}},
		ReasonCode: "rule_support",
	}
	semanticRuleAssist := stage54SemanticFixture("insufficient", "supports", "supports")
	verification := fact.ClaimVerificationV2{
		AtomicClaim: claim, RequiredDomains: route.RequiredDomains,
		FinalVerdict: ie.VerdictUnknown, FinalizationStatus: fv.Finalized, Severity: ie.SeverityNone,
		CitationIDs: []string{}, UncertaintyCodes: []string{}, OperationalErrors: []string{},
	}
	decideStage54Claim(&verification, route, semanticRuleAssist, ruleSupport, "supports", nil, false, false)
	if verification.FinalVerdict != ie.VerdictCorrect || verification.DecisionBasis != "semantic_all_domains_supported" {
		t.Fatal("Rule should supply public domain support", verification)
	}
	conflicting := stage54SemanticFixture("refutes", "supports", "supports")
	verification = fact.ClaimVerificationV2{
		AtomicClaim: claim, RequiredDomains: route.RequiredDomains,
		FinalVerdict: ie.VerdictUnknown, FinalizationStatus: fv.Finalized, Severity: ie.SeverityNone,
		CitationIDs: []string{}, UncertaintyCodes: []string{}, OperationalErrors: []string{},
	}
	decideStage54Claim(&verification, route, conflicting, ruleSupport, "supports", nil, false, false)
	if verification.FinalVerdict != ie.VerdictUnknown || verification.DecisionBasis != "conflict" {
		t.Fatal("Rule/RAG conflict was not preserved", verification)
	}
}

func TestStage54RuleOnlyVerdictAndSeverity(t *testing.T) {
	claim := fv.AtomicClaim{ClaimText: "Attention uses sqrt(d_k).", ClaimType: ie.ClaimTypeFormula, Criticality: fv.Core}
	route := fact.ClaimVerificationPlanV2{
		RequiredDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic},
		RequiredMethods: []fv.VerificationMethod{fv.MethodRule},
		Risk:            fv.RiskAssessment{EffectiveCriticality: fv.Core},
	}
	makeRule := func(relation rules.Relation) *rules.RuleResult {
		return &rules.RuleResult{
			Method: fv.MethodRule, ExecutionStatus: rules.Succeeded, Relation: relation,
			Check:      rules.ApplicabilityResult{Input: rules.RuleInput{Coverage: rules.CoverageDescription{Coverage: fv.CoverageFull}}},
			ReasonCode: "rule_" + string(relation), ExpectedForm: "sqrt(d_k)",
		}
	}
	for _, tc := range []struct {
		name     string
		relation rules.Relation
		critical fv.Criticality
		verdict  ie.Verdict
		severity ie.Severity
	}{
		{"supports", rules.Supports, fv.Core, ie.VerdictCorrect, ie.SeverityNone},
		{"refutes_core", rules.Refutes, fv.Core, ie.VerdictIncorrect, ie.SeverityE2},
		{"refutes_secondary", rules.Refutes, fv.Secondary, ie.VerdictIncorrect, ie.SeverityE2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			currentRoute := route
			currentRoute.Risk.EffectiveCriticality = tc.critical
			verification := fact.ClaimVerificationV2{
				AtomicClaim: claim, RequiredDomains: currentRoute.RequiredDomains,
				FinalVerdict: ie.VerdictUnknown, FinalizationStatus: fv.Finalized, Severity: ie.SeverityNone,
				CitationIDs: []string{}, UncertaintyCodes: []string{}, OperationalErrors: []string{},
			}
			raw := makeRule(tc.relation)
			decideStage54Claim(&verification, currentRoute, nil, raw, string(tc.relation), nil, false, false)
			if verification.FinalVerdict != tc.verdict || verification.Severity != tc.severity {
				t.Fatal("Rule-only verdict", verification)
			}
			if verification.FinalVerdict == ie.VerdictIncorrect && verification.Correction != raw.ExpectedForm {
				t.Fatal("Rule correction changed", verification)
			}
		})
	}
}

func TestStage54PrivateSeverityRequiresBusinessContext(t *testing.T) {
	route := fact.ClaimVerificationPlanV2{
		RequiredDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic, fv.EvidenceDomainPrivate},
		Risk:            fv.RiskAssessment{EffectiveCriticality: fv.Core},
	}
	claim := fv.AtomicClaim{ClaimText: "Redis cache requires expiration handling.", ClaimType: ie.ClaimTypePrinciple, Criticality: fv.Core}
	semantic := stage54SemanticFixture("refutes", "refutes", "refutes")
	semantic.CorrectionText = "公共证据"
	semantic.CorrectionEvidenceRefs = []string{"public_cite", "private_cite"}
	semantic.CorrectionSupportStatus = fv.CorrectionSupportSupported
	verification := fact.ClaimVerificationV2{
		AtomicClaim: claim, RequiredDomains: route.RequiredDomains,
		FinalVerdict: ie.VerdictUnknown, FinalizationStatus: fv.Finalized, Severity: ie.SeverityNone,
		CitationIDs: []string{}, UncertaintyCodes: []string{}, OperationalErrors: []string{},
	}
	decideStage54Claim(&verification, route, semantic, nil, "", nil, false, false)
	if verification.FinalVerdict != ie.VerdictUnknown || verification.Severity != ie.SeverityNone {
		t.Fatal("private E2 without business context", verification)
	}
	verification = fact.ClaimVerificationV2{
		AtomicClaim: claim, RequiredDomains: route.RequiredDomains,
		FinalVerdict: ie.VerdictUnknown, FinalizationStatus: fv.Finalized, Severity: ie.SeverityNone,
		CitationIDs: []string{}, UncertaintyCodes: []string{}, OperationalErrors: []string{},
	}
	decideStage54Claim(&verification, route, semantic, nil, "", &Stage54BusinessContext{
		ClaimID: claim.ClaimID, CoreTarget: "Redis expiration", EngineeringImpact: "availability",
		EvidenceIDs: []string{"private_evidence"},
	}, false, false)
	if verification.FinalVerdict != ie.VerdictUnknown || verification.Severity != ie.SeverityNone {
		t.Fatal("caller-provided business context incorrectly upgraded private E2", verification)
	}
	verification = fact.ClaimVerificationV2{
		AtomicClaim: claim, RequiredDomains: route.RequiredDomains,
		FinalVerdict: ie.VerdictUnknown, FinalizationStatus: fv.Finalized, Severity: ie.SeverityNone,
		CitationIDs: []string{}, UncertaintyCodes: []string{}, OperationalErrors: []string{},
	}
	decideStage54Claim(&verification, route, semantic, nil, "", &Stage54BusinessContext{
		ClaimID: claim.ClaimID, CoreTarget: "Redis expiration", EngineeringImpact: "availability",
		EvidenceIDs: []string{"unbound_business_evidence"},
	}, false, false)
	if verification.FinalVerdict != ie.VerdictUnknown || verification.Severity != ie.SeverityNone {
		t.Fatal("unbound business evidence upgraded severity", verification)
	}
	for _, evidenceID := range []string{"public_evidence", "private_evidence", "foreign-evidence"} {
		if got := stage54SemanticSeverity(claim, route, &Stage54BusinessContext{
			ClaimID: claim.ClaimID, CoreTarget: "caller text", EngineeringImpact: "caller text",
			EvidenceIDs: []string{evidenceID},
		}, semantic); got != ie.SeverityNone {
			t.Fatalf("private E2 was not disabled for caller evidence %s: %s", evidenceID, got)
		}
	}
	trusted := &Stage54BusinessContext{
		ClaimID: claim.ClaimID, CoreTarget: "confirmed project core target",
		EvidenceIDs:      []string{"private_evidence"},
		TrustedBasisHash: strings.Repeat("a", 64),
	}
	if got := stage54SemanticSeverity(claim, route, trusted, semantic); got != ie.SeverityE2 {
		t.Fatalf("trusted project basis did not restore core E2 severity: %s", got)
	}
}

func TestStage54PublicSeverityUnchanged(t *testing.T) {
	claim := fv.AtomicClaim{
		ClaimText:   "标准Attention的分母为sqrt(d_k)。",
		ClaimType:   ie.ClaimTypeFormula,
		Criticality: fv.Core,
	}
	route := fact.ClaimVerificationPlanV2{
		RequiredDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic},
		Risk:            fv.RiskAssessment{EffectiveCriticality: fv.Core},
	}
	semantic := &fact.ClaimSemanticResultV2{
		ClaimID: claim.ClaimID, OverallRelation: "refutes", OverallReason: "公共公式错误",
		CorrectionText: "sqrt(d_k)", CorrectionEvidenceRefs: []string{"public_cite"},
		CorrectionSupportStatus: fv.CorrectionSupportSupported,
		DomainResults: []fact.DomainSemanticResultV2{{
			Domain: fv.EvidenceDomainPublic, Relation: "refutes", Coverage: fv.SemanticCoverageFull,
			Citations: []fact.BoundJointCitationV2{{
				CitationID: "public_cite", EvidenceID: "public_evidence",
				ClaimID: claim.ClaimID, Domain: fv.EvidenceDomainPublic, Quote: "预期应为 sqrt(d_k)",
			}},
		}},
	}
	verification := fact.ClaimVerificationV2{
		AtomicClaim: claim, RequiredDomains: route.RequiredDomains,
		FinalVerdict: ie.VerdictUnknown, FinalizationStatus: fv.Finalized, Severity: ie.SeverityNone,
		CitationIDs: []string{}, UncertaintyCodes: []string{}, OperationalErrors: []string{},
	}
	decideStage54Claim(&verification, route, semantic, nil, "", nil, false, false)
	if verification.FinalVerdict != ie.VerdictIncorrect || verification.Severity != ie.SeverityE2 {
		t.Fatal("public E2 behavior changed", verification)
	}
}

func TestStage54FixP1TrimmedEvidenceCannotBeCited(t *testing.T) {
	answer, request := stage53PublicClaimsFixture(t, "Redis cache behavior is documented.")
	plan, err := fact.PlanVerificationV2(context.Background(), answer, request)
	if err != nil {
		t.Fatal(err)
	}
	claimID := request.Extraction.Entries[0].Claim.ClaimID
	quote := strings.Repeat("A", 800)
	publicEvidence := func(id, content string) fact.RAGEvidence {
		return fact.RAGEvidence{
			CitationID: id, ClaimID: claimID,
			Snapshot: fact.RAGGenerationSnapshot{GenerationID: "generation-1"},
			Evidence: domain.Evidence{
				Source:   domain.SourceRecord{SourceID: "source-1"},
				Document: domain.DocumentVersion{DocumentID: "document-1", VersionID: "version-1"},
				Chunk: domain.Chunk{
					DocumentID: "document-1", VersionID: "version-1", ChunkID: domain.ChunkID("chunk-" + id),
					Content: content, ContentHash: domain.ContentHash(strings.Repeat("a", 64)),
					Locator: domain.Locator{StartByte: 1, EndByte: int64(len(content) + 1), Section: "fixture"},
				},
			},
		}
	}
	input := Stage53EvidenceBatchInput{
		BatchID: "evidence_batch_1", ClaimIDs: []string{claimID},
		Claims: []Stage53BatchClaimInput{{
			ClaimID: claimID, RequiredDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic},
			Status: "ready", Complete: true, Gaps: []string{},
			Signals: []Stage53EvidenceSignal{{
				TaskID: "t1", ClaimID: claimID, Method: fv.MethodRAG,
				EvidenceDomain: fv.EvidenceDomainPublic, State: fact.VerificationSucceeded,
				Published: true, Status: "succeeded", Gaps: []string{},
				Public: []fact.RAGEvidence{
					publicEvidence("e1", quote+"1"),
					publicEvidence("e2", quote+"2"),
					publicEvidence("e3", quote+"3"),
				},
			}},
		}},
	}
	full, fullCitations, _, _, _, err := buildStage54JointInput(input, answer, plan, request, fact.MaxRAGEvidenceBytes)
	if err != nil || len(fullCitations) != 3 {
		t.Fatal("full input", err, fullCitations)
	}
	maxBytes := stage54InputBytes(full) - 1
	trimmed, citations, _, filteredClaims, filteredEvidence, err := buildStage54JointInput(input, answer, plan, request, maxBytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(trimmed.Claims) == 0 || filteredClaims != 0 || filteredEvidence == 0 || len(citations) >= 3 {
		t.Fatal("fixture did not trim evidence", trimmed, filteredClaims, filteredEvidence, citations)
	}
	for _, claim := range trimmed.Claims {
		for _, evidence := range claim.Evidence {
			citation := citations[evidence.CitationID]
			if citation.DocumentID == "" || citation.VersionID == "" || citation.ChunkID == "" ||
				citation.SourceID == "" || citation.GenerationID == "" || citation.ContentHash == "" {
				t.Fatal("trimmed citation lost locator", citation)
			}
		}
	}
	removed := ""
	for _, id := range []string{"e1", "e2", "e3"} {
		if _, ok := citations[id]; !ok {
			removed = id
			break
		}
	}
	if removed == "" {
		t.Fatal("no removed citation")
	}
	draft := fv.JointSemanticDraftV2{Results: []fv.JointClaimResultDraftV2{{
		ClaimID: claimID, OverallRelation: "supports", OverallReason: "fixture",
		NecessaryPremise: "none", RefutedProposition: "", NecessityBasis: "",
		CorrectionText: "", CorrectionRefs: []string{}, CorrectionStatus: fv.CorrectionSupportNotNeeded,
		Unresolved: []string{},
		DomainResults: []fv.JointDomainResultDraftV2{{
			Domain: fv.EvidenceDomainPublic, Relation: "supports", Coverage: fv.SemanticCoverageFull,
			Citations: []fv.JointCitationDraftV2{{CitationID: removed, Quote: quote + removed[1:]}},
			Reason:    "trimmed evidence",
		}},
	}}}
	if _, err := bindStage54Draft(draft, trimmed, citations); err == nil {
		t.Fatal("trimmed evidence remained citable")
	}
}

func TestStage54CitationBindingBoundaries(t *testing.T) {
	input := fv.JointEvidenceInputV2{
		Protocol: fv.JointSemanticProtocolV2,
		Claims: []fv.JointClaimInputV2{
			{
				ClaimID: "claim-a", RequiredDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic},
				Evidence: []fv.JointEvidenceItem{{
					CitationID: "cite-a", EvidenceID: "shared-evidence",
					Domain: fv.EvidenceDomainPublic, Content: "shared public evidence",
				}},
			},
			{
				ClaimID: "claim-b", RequiredDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic},
				Evidence: []fv.JointEvidenceItem{{
					CitationID: "cite-b", EvidenceID: "shared-evidence",
					Domain: fv.EvidenceDomainPublic, Content: "shared public evidence",
				}},
			},
			{
				ClaimID: "claim-mixed", RequiredDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic, fv.EvidenceDomainPrivate},
				Evidence: []fv.JointEvidenceItem{
					{CitationID: "cite-public", EvidenceID: "public", Domain: fv.EvidenceDomainPublic, Content: "public evidence"},
					{CitationID: "cite-private", EvidenceID: "private", Domain: fv.EvidenceDomainPrivate, Content: "private evidence"},
				},
			},
		},
	}
	citations := map[string]stage54Citation{
		"cite-a": {
			CitationID: "cite-a", EvidenceID: "shared-evidence", ClaimID: "claim-a",
			Domain: fv.EvidenceDomainPublic, Content: "shared public evidence", DocumentID: "doc-a",
		},
		"cite-b": {
			CitationID: "cite-b", EvidenceID: "shared-evidence", ClaimID: "claim-b",
			Domain: fv.EvidenceDomainPublic, Content: "shared public evidence", DocumentID: "doc-b",
		},
		"cite-public": {
			CitationID: "cite-public", EvidenceID: "public", ClaimID: "claim-mixed",
			Domain: fv.EvidenceDomainPublic, Content: "public evidence", DocumentID: "doc-public",
		},
		"cite-private": {
			CitationID: "cite-private", EvidenceID: "private", ClaimID: "claim-mixed",
			Domain: fv.EvidenceDomainPrivate, Content: "private evidence", Path: "private.go",
		},
	}
	cited := func(claimID string, rows ...fv.JointDomainResultDraftV2) fv.JointClaimResultDraftV2 {
		return fv.JointClaimResultDraftV2{
			ClaimID: claimID, OverallRelation: "supports", OverallReason: "fixture",
			NecessaryPremise: "none", RefutedProposition: "", NecessityBasis: "",
			CorrectionText: "", CorrectionRefs: []string{}, CorrectionStatus: fv.CorrectionSupportNotNeeded,
			Unresolved: []string{}, DomainResults: rows,
		}
	}
	public := func(citationID, quote string) fv.JointDomainResultDraftV2 {
		return fv.JointDomainResultDraftV2{
			Domain: fv.EvidenceDomainPublic, Relation: "supports", Coverage: fv.SemanticCoverageFull,
			Citations: []fv.JointCitationDraftV2{{CitationID: citationID, Quote: quote}}, Reason: "fixture",
		}
	}
	legal := fv.JointSemanticDraftV2{Results: []fv.JointClaimResultDraftV2{
		cited("claim-a", public("cite-a", "shared")),
		cited("claim-b", public("cite-b", "shared")),
		cited("claim-mixed",
			public("cite-public", "public"),
			fv.JointDomainResultDraftV2{
				Domain: fv.EvidenceDomainPrivate, Relation: "supports", Coverage: fv.SemanticCoverageFull,
				Citations: []fv.JointCitationDraftV2{{CitationID: "cite-private", Quote: "private"}}, Reason: "fixture",
			}),
	}}
	bound, err := bindStage54Draft(legal, input, citations)
	if err != nil {
		t.Fatal("legal cross-claim reuse rejected", err)
	}
	if bound[0].DomainResults[0].Citations[0].DocumentID != "doc-a" ||
		bound[1].DomainResults[0].Citations[0].DocumentID != "doc-b" {
		t.Fatal("cross-claim citation identity mixed", bound)
	}

	crossClaim := legal
	crossClaim.Results = slices.Clone(legal.Results)
	crossClaim.Results[0] = cited("claim-a", public("cite-b", "shared"))
	if _, err := bindStage54Draft(crossClaim, input, citations); err == nil {
		t.Fatal("cross-claim citation accepted")
	}

	crossDomain := legal
	crossDomain.Results = slices.Clone(legal.Results)
	crossDomain.Results[2] = cited("claim-mixed",
		public("cite-public", "public"),
		fv.JointDomainResultDraftV2{
			Domain: fv.EvidenceDomainPrivate, Relation: "supports", Coverage: fv.SemanticCoverageFull,
			Citations: []fv.JointCitationDraftV2{{CitationID: "cite-public", Quote: "public"}}, Reason: "fixture",
		})
	if _, err := bindStage54Draft(crossDomain, input, citations); err == nil {
		t.Fatal("cross-domain citation accepted")
	}
}

func TestStage54AllEvidenceBudgetFilteredLeavesNoCitation(t *testing.T) {
	answer, request := stage53PublicClaimsFixture(t, "Redis cache behavior is documented.")
	plan, err := fact.PlanVerificationV2(context.Background(), answer, request)
	if err != nil {
		t.Fatal(err)
	}
	claimID := request.Extraction.Entries[0].Claim.ClaimID
	content := strings.Repeat("oversized evidence ", 2048)
	input := Stage53EvidenceBatchInput{
		BatchID: "evidence_batch_1", ClaimIDs: []string{claimID},
		Claims: []Stage53BatchClaimInput{{
			ClaimID: claimID, RequiredDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic},
			Status: "ready", Complete: true, Gaps: []string{},
			Signals: []Stage53EvidenceSignal{{
				TaskID: "t1", ClaimID: claimID, Method: fv.MethodRAG,
				EvidenceDomain: fv.EvidenceDomainPublic, State: fact.VerificationSucceeded,
				Published: true, Status: "succeeded", Gaps: []string{},
				Public: []fact.RAGEvidence{{
					CitationID: "oversized", ClaimID: claimID,
					Evidence: domain.Evidence{Chunk: domain.Chunk{Content: content}},
				}},
			}},
		}},
	}
	joint, citations, _, filteredClaims, _, err := buildStage54JointInput(input, answer, plan, request, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if len(joint.Claims) != 0 || len(citations) != 0 || filteredClaims != 1 {
		t.Fatalf("all-evidence budget filtering: claims=%d citations=%d filtered=%d", len(joint.Claims), len(citations), filteredClaims)
	}
	if status, code := stage54PostBatchStatus(fact.VerificationSucceeded, false, true, false); status != "" || code != "" {
		t.Fatal("normal all-filtered result was not finalized Unknown", status, code)
	}
}

func TestStage54ZeroTaskFinalizationUsesSealedProposal(t *testing.T) {
	answer, request := stage53PublicClaimsFixture(t, "Redis 键可配置过期时间。")
	request.Context.Budget.RemainingMS = 0
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, request)
	if err != nil {
		t.Fatal(err)
	}
	model := &stage54FixtureNoCallModel{}
	result, err := RunStage54V2(context.Background(), ledger, Stage54V2Config{
		Stage53V2Config: Stage53V2Config{
			RequestID: "stage54-zero", Answer: answer, QuestionText: "请核验 Redis 技术事实。",
			Scope: ip.Scope{UserID: request.Extraction.InputRef.Owner.UserID,
				ReportID:  request.Extraction.InputRef.Owner.ReportID,
				SessionID: request.Extraction.InputRef.Owner.SessionID},
		},
		Semantic: Stage54SemanticConfig{Model: model},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Envelope.Reservation.ID != "" || len(result.Envelope.Tasks) != 0 ||
		len(result.Envelope.BatchResults) != 0 || result.Metrics.ActualEvidenceGenerate != 0 ||
		len(result.Envelope.Claims) != 1 || result.Envelope.Claims[0].FinalizationStatus != fv.DeferredBudget {
		t.Fatal("zero-task Seal", result)
	}
	if _, err := fact.ProjectLegacyV2(result.Envelope, answer); err != nil {
		t.Fatal("zero-task strict projection", err)
	}
}

type stage54FixtureNoCallModel struct{}

func (*stage54FixtureNoCallModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return nil, errors.New("zero-task model call")
}

func (*stage54FixtureNoCallModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("zero-task model call")
}

func (*stage54FixtureNoCallModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return nil, errors.New("zero-task model call")
}
