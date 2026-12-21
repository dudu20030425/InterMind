package factverification

import (
	"errors"
	"testing"

	fact "ai-eino-interview-agent/chatApp/agent_service/fact"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

func partialSemanticFixture() (fv.JointEvidenceInputV2, fv.JointSemanticDraftV2, map[string]stage54Citation) {
	input := fv.JointEvidenceInputV2{
		Protocol: fv.JointSemanticProtocolV2,
		Claims: []fv.JointClaimInputV2{
			{
				ClaimID: "claim_a", ClaimText: "Good claim",
				RequiredDomains: []fv.EvidenceDomain{fv.EvidenceDomainPrivate},
				Evidence: []fv.JointEvidenceItem{{
					CitationID: "cite_a", EvidenceID: "ev_a", Domain: fv.EvidenceDomainPrivate,
					Content: "good source text", Roles: []string{"implementation"},
				}},
			},
			{
				ClaimID: "claim_b", ClaimText: "Bad citation claim",
				RequiredDomains: []fv.EvidenceDomain{fv.EvidenceDomainPrivate},
				Evidence: []fv.JointEvidenceItem{{
					CitationID: "cite_b", EvidenceID: "ev_b", Domain: fv.EvidenceDomainPrivate,
					Content: "actual source text", Roles: []string{"implementation"},
				}},
			},
		},
	}
	draft := fv.JointSemanticDraftV2{Results: []fv.JointClaimResultDraftV2{
		{
			ClaimID: "claim_a", OverallRelation: "supports", OverallReason: "matched",
			NecessaryPremise: "none", CorrectionStatus: fv.CorrectionSupportNotNeeded,
			CorrectionRefs: []string{}, Unresolved: []string{},
			DomainResults: []fv.JointDomainResultDraftV2{{
				Domain: fv.EvidenceDomainPrivate, Relation: "supports", Coverage: fv.SemanticCoverageFull,
				Reason: "full source support",
				Citations: []fv.JointCitationDraftV2{{
					CitationID: "cite_a", Quote: "good source text",
				}},
			}},
		},
		{
			ClaimID: "claim_b", OverallRelation: "supports", OverallReason: "forged quote",
			NecessaryPremise: "none", CorrectionStatus: fv.CorrectionSupportNotNeeded,
			CorrectionRefs: []string{}, Unresolved: []string{},
			DomainResults: []fv.JointDomainResultDraftV2{{
				Domain: fv.EvidenceDomainPrivate, Relation: "supports", Coverage: fv.SemanticCoverageFull,
				Reason: "forged",
				Citations: []fv.JointCitationDraftV2{{
					CitationID: "cite_b", Quote: "not in source",
				}},
			}},
		},
	}}
	citations := map[string]stage54Citation{
		"cite_a": {CitationID: "cite_a", EvidenceID: "ev_a", ClaimID: "claim_a", Domain: fv.EvidenceDomainPrivate, Content: "good source text"},
		"cite_b": {CitationID: "cite_b", EvidenceID: "ev_b", ClaimID: "claim_b", Domain: fv.EvidenceDomainPrivate, Content: "actual source text"},
	}
	return input, draft, citations
}

func TestStage54PartialBinderIsolatesInvalidCitationToUnknownClaim(t *testing.T) {
	input, draft, citations := partialSemanticFixture()
	results, rejected, invalid, err := bindStage54DraftPartial(draft, input, citations)
	if err != nil || rejected != 1 || invalid != 1 || len(results) != 2 {
		t.Fatalf("results=%d rejected=%d invalid=%d err=%v", len(results), rejected, invalid, err)
	}
	if results[0].ClaimID != "claim_a" || results[0].OverallRelation != "supports" ||
		len(results[0].DomainResults) != 1 || results[0].DomainResults[0].Coverage != fv.SemanticCoverageFull {
		t.Fatalf("valid sibling claim was polluted: %+v", results[0])
	}
	if results[1].ClaimID != "claim_b" || results[1].OverallRelation != "insufficient" ||
		len(results[1].DomainResults) != 1 || results[1].DomainResults[0].Relation != "insufficient" ||
		results[1].DomainResults[0].Coverage != fv.SemanticCoverageNone {
		t.Fatalf("invalid claim was not safely degraded: %+v", results[1])
	}
	if _, err := bindStage54Draft(draft, input, citations); !errors.Is(err, fact.ErrVerificationBinding) {
		t.Fatalf("strict binder accepted invalid citation: %v", err)
	}
}

func TestStage54PartialBinderKeepsIdentityFailureFatal(t *testing.T) {
	input, draft, citations := partialSemanticFixture()
	draft.Results[1].ClaimID = "unknown_claim"
	if _, _, _, err := bindStage54DraftPartial(draft, input, citations); !errors.Is(err, fact.ErrVerificationBinding) {
		t.Fatalf("unknown claim identity did not fail the response: %v", err)
	}
}
