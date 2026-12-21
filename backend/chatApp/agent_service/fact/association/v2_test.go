package association

import (
	"testing"

	verifier "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	"ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	st "ai-eino-interview-agent/chatApp/contract/interviewstate"
)

func TestAssociationV2PrivateProjectBoundary(t *testing.T) {
	project := fv.TrustedProjectBinding{
		OwnerID: 1, ProjectID: 2, VersionID: 3,
		SnapshotBuildID: "build-a", SnapshotManifestHash: "manifest-a",
	}
	currentClaim := fact.ClaimVerificationV2{
		AtomicClaim: fv.AtomicClaim{
			ClaimID: "current", ClaimText: "项目缓存读取调用 Redis 客户端。",
			LegacyQuote:        "项目缓存读取调用 Redis 客户端。",
			PublicCheckability: fv.PrivateProject,
		},
		RequiredDomains: []fv.EvidenceDomain{fv.EvidenceDomainPrivate},
		MethodResults: []fact.MethodVerificationResultV2{{
			Method: fv.MethodCodeRAG, Domain: fv.EvidenceDomainPrivate,
			ExecutionStatus: "succeeded", Relation: "refutes",
			Coverage: fv.SemanticCoverageFull,
		}},
		FinalVerdict: ie.VerdictIncorrect, FinalizationStatus: fv.Finalized,
	}
	topic := stage55Fix2Topic(
		fv.TrustedText{Status: fv.Unconfirmed},
		fv.TrustedText{Status: fv.Unconfirmed},
	)
	current := CurrentV2{
		Envelope: fact.VerificationEnvelopeV2{
			Request: fact.VerificationRouteRequestV2{
				PrivateProject: fv.PrivateProjectAvailability{Project: project},
			},
			Plan: fact.VerificationPlanV2{
				Context: fv.RoutingContext{Topic: topic},
			},
		},
	}
	oldEnvelope := &fact.VerificationEnvelopeV2{
		Request: fact.VerificationRouteRequestV2{
			PrivateProject: fv.PrivateProjectAvailability{Project: project},
		},
		Plan: fact.VerificationPlanV2{
			Context: fv.RoutingContext{Topic: topic},
		},
		Claims: []fact.ClaimVerificationV2{{
			AtomicClaim: fv.AtomicClaim{
				ClaimID: "old", ClaimText: "项目缓存读取调用 Redis 客户端。",
				LegacyQuote:        "项目缓存读取调用 Redis 客户端。",
				PublicCheckability: fv.PrivateProject,
			},
			RequiredDomains: []fv.EvidenceDomain{fv.EvidenceDomainPrivate},
			MethodResults: []fact.MethodVerificationResultV2{{
				Method: fv.MethodCodeRAG, Domain: fv.EvidenceDomainPrivate,
				ExecutionStatus: "succeeded", Relation: "refutes",
				Coverage: fv.SemanticCoverageFull,
			}},
			FinalVerdict: ie.VerdictIncorrect, FinalizationStatus: fv.Finalized,
		}},
	}
	history := HistoryErrorSource{
		VerificationV2: oldEnvelope,
		Source:         p.FactSource{RunID: 1, FactIndex: 0},
		EvidenceStatus: "independently_verified",
	}
	if !compatibleV2(current, currentClaim, history) {
		t.Fatal("same private project snapshot was rejected")
	}
	if relation, ok := deterministicV2(current, currentClaim, history); !ok || relation != Same {
		t.Fatalf("same project repeat: %s %t", relation, ok)
	}
	correctedClaim := currentClaim
	correctedClaim.FinalVerdict = ie.VerdictCorrect
	correctedClaim.MethodResults = []fact.MethodVerificationResultV2{{
		Method: fv.MethodCodeRAG, Domain: fv.EvidenceDomainPrivate,
		ExecutionStatus: "succeeded", Relation: "supports",
		Coverage: fv.SemanticCoverageFull, CitationIDs: []string{"private-cite"},
	}}
	if relation, ok := deterministicV2(current, correctedClaim, history); !ok || relation != Corrected {
		t.Fatalf("same project correction: %s %t", relation, ok)
	}
	oldEnvelope.Request.PrivateProject.Project.VersionID++
	oldEnvelope.Request.PrivateProject.Project.SnapshotBuildID = "build-b"
	if compatibleV2(current, currentClaim, history) {
		t.Fatal("different private project version/build was accepted")
	}
	oldEnvelope.Request.PrivateProject.Project = project
	oldEnvelope.Request.PrivateProject.Project.ProjectID++
	if compatibleV2(current, currentClaim, history) {
		t.Fatal("different project was accepted")
	}
	history.VerificationV2 = nil
	if compatibleV2(current, currentClaim, history) {
		t.Fatal("private history without trusted source was accepted")
	}
}

func TestAssociationV2ReadsLegacyVerifiedHistory(t *testing.T) {
	claimID := "legacy-claim"
	ruleRef := fv.RuleReference{RuleID: "ATT-SDP", RuleVersion: "v1"}
	oldRule := &rules.RuleResult{
		Method: fv.MethodRule, ExecutionStatus: rules.Succeeded, Relation: rules.Refutes,
		Check: rules.ApplicabilityResult{Input: rules.RuleInput{
			ClaimID: claimID, Rule: ruleRef,
			SemanticSignature: "attention.standard_sdp.symbolic", Form: "symbolic",
			Bindings: []rules.InputBinding{{
				Name: "candidate", Position: "denominator", Unit: "dimensionless",
				Value: rules.Value{Kind: rules.Expression, Text: "d_k"},
			}},
			Coverage: rules.CoverageDescription{Coverage: fv.CoverageFull},
		}},
		ExpectedForm: "sqrt(d_k)",
	}
	oldEnvelope := &fact.VerificationEnvelope{
		SchemaVersion: fv.FusionV1,
		Plan: fv.RoutePlan{
			Context: fv.RoutingContext{Topic: stage55Fix2Topic(
				fv.TrustedText{Status: fv.Unconfirmed},
				fv.TrustedText{Status: fv.Unconfirmed},
			)},
			Claims: []fv.ClaimRoutePlan{{ClaimID: claimID, Rules: []fv.RuleReference{ruleRef}}},
		},
		Claims: []fv.ClaimVerification{{
			AtomicClaim: fv.AtomicClaim{
				ClaimID: claimID, ClaimText: "标准Attention的分母为d_k。",
				LegacyQuote: "标准Attention的分母为d_k。", PublicCheckability: fv.PublicTechnical,
			},
			FinalVerdict: ie.VerdictIncorrect, FinalizationStatus: fv.Finalized,
		}},
		RuleResults: []fact.RuleExecutionResult{{ClaimID: claimID, Result: oldRule}},
	}
	currentClaimID := "current-claim"
	currentEnvelope := fact.VerificationEnvelopeV2{
		Requirements: fv.VerificationRequirementEnvelope{
			Requirements: []fv.ClaimVerificationRequirement{{
				ClaimID: currentClaimID, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic},
			}},
		},
		Plan: fact.VerificationPlanV2{
			Context: fv.RoutingContext{Topic: stage55Fix2Topic(
				fv.TrustedText{Status: fv.Unconfirmed},
				fv.TrustedText{Status: fv.Unconfirmed},
			)},
			Claims: []fact.ClaimVerificationPlanV2{{ClaimID: currentClaimID, Rules: []fv.RuleReference{ruleRef}}},
		},
	}
	currentClaim := fact.ClaimVerificationV2{
		AtomicClaim: fv.AtomicClaim{
			ClaimID: currentClaimID, ClaimText: "标准Attention的分母为sqrt(d_k)。",
			LegacyQuote: "标准Attention的分母为sqrt(d_k)。", PublicCheckability: fv.PublicTechnical,
		},
		FinalVerdict: ie.VerdictCorrect, FinalizationStatus: fv.Finalized,
		MethodResults: []fact.MethodVerificationResultV2{{
			Method: fv.MethodRule, ExecutionStatus: "succeeded",
			Relation: "supports", Coverage: fv.SemanticCoverageFull, ExpectedForm: "sqrt(d_k)",
			SemanticSignature: "attention.standard_sdp.symbolic", Form: "symbolic",
			Bindings: []rules.InputBinding{{
				Name: "candidate", Position: "denominator", Unit: "dimensionless",
				Value: rules.Value{Kind: rules.Expression, Text: "sqrt(d_k)"},
			}},
		}},
	}
	history := HistoryErrorSource{
		Verification: oldEnvelope, Source: p.FactSource{RunID: 1, FactIndex: 0},
		EvidenceStatus: "independently_verified",
	}
	current := CurrentV2{Envelope: currentEnvelope}
	if relation, ok := deterministicV2(current, currentClaim, history); !ok || relation != Corrected {
		t.Fatalf("legacy verified correction: %s %t", relation, ok)
	}
}

func v2DraftFixture(
	verdict ie.Verdict,
	finalization fv.FinalizationStatus,
	evidenceStatus string,
) (v2Pair, verifier.AssociationRow) {
	claimID, errorID := "current-claim", "stable-error"
	topic := fv.TrustedTopicContext{
		SnapshotID: "topic-v1", SourceRef: "owned-question",
		Topic:   fv.TrustedText{Status: fv.Confirmed, Text: "Attention"},
		Variant: fv.TrustedText{Status: fv.Unconfirmed},
		Version: fv.TrustedText{Status: fv.Unconfirmed},
		Prerequisites: fv.TrustedPrerequisites{
			Status: fv.Unconfirmed, Texts: []string{},
		},
	}
	currentClaim := fv.AtomicClaim{
		ClaimID: claimID, ClaimText: "标准Attention的分母为sqrt(d_k)。",
		LegacyQuote:        "标准Attention的分母为sqrt(d_k)。",
		PublicCheckability: fv.PublicTechnical,
	}
	oldClaim := fv.AtomicClaim{
		ClaimID: "old-claim", ClaimText: "标准Attention的分母为d_k。",
		LegacyQuote:        "标准Attention的分母为d_k。",
		PublicCheckability: fv.PublicTechnical,
	}
	current := CurrentV2{
		Answer: currentClaim.LegacyQuote, TopicID: "Topic-A",
		Envelope: fact.VerificationEnvelopeV2{
			Requirements: fv.VerificationRequirementEnvelope{
				Requirements: []fv.ClaimVerificationRequirement{{
					ClaimID: claimID, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic},
				}},
			},
			Plan: fact.VerificationPlanV2{Context: fv.RoutingContext{Topic: topic}},
		},
	}
	oldEnvelope := &fact.VerificationEnvelopeV2{
		Requirements: fv.VerificationRequirementEnvelope{
			Requirements: []fv.ClaimVerificationRequirement{{
				ClaimID: oldClaim.ClaimID, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic},
			}},
		},
		Plan: fact.VerificationPlanV2{Context: fv.RoutingContext{Topic: topic}},
		Claims: []fact.ClaimVerificationV2{{
			AtomicClaim: oldClaim, FinalVerdict: ie.VerdictIncorrect,
			FinalizationStatus: fv.Finalized,
		}},
	}
	pair := v2Pair{
		Current: current,
		Claim: fact.ClaimVerificationV2{
			AtomicClaim: currentClaim, FinalVerdict: verdict,
			FinalizationStatus: finalization,
			RequiredDomains:    []fv.EvidenceDomain{fv.EvidenceDomainPublic},
			MethodResults: []fact.MethodVerificationResultV2{{
				Method: fv.MethodRule, ExecutionStatus: "succeeded",
				Relation: "supports", Coverage: fv.SemanticCoverageFull,
			}},
		},
		History: HistoryErrorSource{
			Record: st.ErrorRecord{
				ID: errorID, Original: ie.FactCheckResult{
					Quote: oldClaim.LegacyQuote, Claim: oldClaim.ClaimText,
					Verdict: ie.VerdictIncorrect, Severity: ie.SeverityE2,
				},
			},
			EvidenceStatus: evidenceStatus, VerificationV2: oldEnvelope,
		},
	}
	row := verifier.AssociationRow{
		ClaimID: claimID, ErrorID: errorID, Relation: string(Corrected),
		OldQuote: oldClaim.LegacyQuote, CurrentQuote: currentClaim.LegacyQuote,
		Covered: []string{oldClaim.LegacyQuote}, Missing: []string{},
		Reason: "fixture",
	}
	return pair, row
}

func TestAssociationV2RejectsInvalidModelRelations(t *testing.T) {
	tests := []struct {
		name string
		edit func(*v2Pair, *verifier.AssociationRow, *verifier.AssociationDraft)
	}{
		{"corrected_current_incorrect", func(_ *v2Pair, _ *verifier.AssociationRow, _ *verifier.AssociationDraft) {}},
		{"same_current_correct", func(pair *v2Pair, row *verifier.AssociationRow, _ *verifier.AssociationDraft) {
			pair.Claim.FinalVerdict = ie.VerdictCorrect
			row.Relation = string(Same)
		}},
		{"corrected_missing_obligation", func(_ *v2Pair, row *verifier.AssociationRow, _ *verifier.AssociationDraft) {
			row.Missing = []string{"d_k"}
		}},
		{"corrected_empty_coverage", func(_ *v2Pair, row *verifier.AssociationRow, _ *verifier.AssociationDraft) {
			row.Covered = []string{}
		}},
		{"omitted_pair", func(_ *v2Pair, _ *verifier.AssociationRow, draft *verifier.AssociationDraft) {
			draft.Results = []verifier.AssociationRow{}
		}},
		{"unknown_pair", func(_ *v2Pair, row *verifier.AssociationRow, _ *verifier.AssociationDraft) {
			row.ErrorID = "foreign"
		}},
		{"duplicate_pair", func(_ *v2Pair, row *verifier.AssociationRow, draft *verifier.AssociationDraft) {
			draft.Results = append(draft.Results, *row)
		}},
		{"invalid_quote", func(_ *v2Pair, row *verifier.AssociationRow, _ *verifier.AssociationDraft) {
			row.CurrentQuote = "not in answer"
		}},
		{"obligation_outside_original", func(_ *v2Pair, row *verifier.AssociationRow, _ *verifier.AssociationDraft) {
			row.Covered = []string{"Softmax维度"}
		}},
	}
	tests[0].edit = func(pair *v2Pair, _ *verifier.AssociationRow, _ *verifier.AssociationDraft) {
		pair.Claim.FinalVerdict = ie.VerdictIncorrect
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pair, row := v2DraftFixture(ie.VerdictCorrect, fv.Finalized, "independently_verified")
			draft := verifier.AssociationDraft{Results: []verifier.AssociationRow{row}}
			tc.edit(&pair, &row, &draft)
			if len(draft.Results) > 0 {
				draft.Results[0] = row
			}
			if _, err := validateDraftV2(draft, []v2Pair{pair}); err == nil {
				t.Fatal("invalid model relation accepted")
			}
		})
	}

	pair, row := v2DraftFixture(ie.VerdictCorrect, fv.Finalized, "independently_verified")
	if _, err := validateDraftV2(
		verifier.AssociationDraft{Results: []verifier.AssociationRow{row}},
		[]v2Pair{pair},
	); err != nil {
		t.Fatalf("valid corrected relation rejected: %v", err)
	}
}

func TestAssociationV2ConflictingRelationsBecomeUnconfirmed(t *testing.T) {
	proposals := []Proposal{
		{FactIndex: 0, ErrorID: "same-error", Relation: Paraphrase, Status: "confirmed"},
		{FactIndex: 1, ErrorID: "same-error", Relation: Corrected, Status: "confirmed"},
		{FactIndex: 2, ErrorID: "other-error", Relation: Independent, Status: "confirmed"},
	}
	resolveV2AssociationConflicts(proposals)
	if proposals[0].Relation != Unconfirmed || proposals[1].Relation != Unconfirmed ||
		proposals[0].Reason != "conflicting_current_associations" ||
		proposals[1].Reason != "conflicting_current_associations" ||
		proposals[2].Relation != Independent {
		t.Fatalf("conflict resolution: %+v", proposals)
	}
}

func TestAssociationV2PrivateRequirementCannotBeDowngraded(t *testing.T) {
	pair, _ := v2DraftFixture(ie.VerdictCorrect, fv.Finalized, "independently_verified")
	pair.Current.Envelope.Requirements.Requirements[0].EvidenceDomains = []fv.EvidenceDomain{fv.EvidenceDomainPrivate}
	pair.Claim.RequiredDomains = []fv.EvidenceDomain{fv.EvidenceDomainPrivate}
	pair.Claim.MethodResults = []fact.MethodVerificationResultV2{{
		Method: fv.MethodCodeRAG, Domain: fv.EvidenceDomainPrivate,
		ExecutionStatus: "succeeded", Relation: "supports",
		Coverage: fv.SemanticCoverageFull,
	}}
	pair.Current.Envelope.Request.PrivateProject.Project = fv.TrustedProjectBinding{
		OwnerID: 1, ProjectID: 2, VersionID: 3,
		SnapshotBuildID: "build-a", SnapshotManifestHash: "manifest-a",
	}
	pair.History.VerificationV2.Requirements.Requirements[0].EvidenceDomains = []fv.EvidenceDomain{fv.EvidenceDomainPrivate}
	pair.History.VerificationV2.Request.PrivateProject.Project = pair.Current.Envelope.Request.PrivateProject.Project
	pair.History.VerificationV2.Claims[0].RequiredDomains = []fv.EvidenceDomain{fv.EvidenceDomainPrivate}
	pair.History.VerificationV2.Claims[0].MethodResults = []fact.MethodVerificationResultV2{{
		Method: fv.MethodCodeRAG, Domain: fv.EvidenceDomainPrivate,
		ExecutionStatus: "succeeded", Relation: "refutes",
		Coverage: fv.SemanticCoverageFull,
	}}
	pair.Claim.AtomicClaim.PublicCheckability = fv.PublicTechnical
	if !compatibleV2(pair.Current, pair.Claim, pair.History) {
		t.Fatal("trusted private requirement with completed private evidence was rejected")
	}
	pair.Claim.MethodResults = nil
	if compatibleV2(pair.Current, pair.Claim, pair.History) {
		t.Fatal("model-declared public checkability bypassed completed private evidence")
	}
}

func TestAssociationV2RuleReferenceAloneIsNotAnObligation(t *testing.T) {
	pair, _ := v2DraftFixture(ie.VerdictCorrect, fv.Finalized, "independently_verified")
	ruleRef := fv.RuleReference{RuleID: "ATT-SDP", RuleVersion: "v1"}
	pair.Current.Envelope.Plan.Claims = []fact.ClaimVerificationPlanV2{{
		ClaimID: pair.Claim.AtomicClaim.ClaimID, Rules: []fv.RuleReference{ruleRef},
	}}
	pair.History.VerificationV2.Plan.Claims = []fact.ClaimVerificationPlanV2{{
		ClaimID: pair.History.VerificationV2.Claims[0].AtomicClaim.ClaimID,
		Rules:   []fv.RuleReference{ruleRef},
	}}
	pair.History.VerificationV2.Claims[0].MethodResults = []fact.MethodVerificationResultV2{{
		Method: fv.MethodRule, ExecutionStatus: "succeeded",
		Relation: "refutes", Coverage: fv.SemanticCoverageFull,
		ExpectedForm:      "sqrt(d_k)",
		SemanticSignature: "attention.standard_sdp.symbolic", Form: "symbolic",
		Bindings: []rules.InputBinding{{
			Name: "candidate", Position: "denominator", Unit: "dimensionless",
			Value: rules.Value{Kind: rules.Expression, Text: "d_k"},
		}},
	}}
	pair.Claim.MethodResults = []fact.MethodVerificationResultV2{{
		Method: fv.MethodRule, ExecutionStatus: "succeeded",
		Relation: "supports", Coverage: fv.SemanticCoverageFull,
		ExpectedForm:      "sqrt(d_k)",
		SemanticSignature: "attention.standard_sdp.symbolic", Form: "symbolic",
		Bindings: []rules.InputBinding{{
			Name: "candidate", Position: "softmax_axis", Unit: "dimensionless",
			Value: rules.Value{Kind: rules.Expression, Text: "sqrt(d_k)"},
		}},
	}}
	if relation, ok := deterministicV2(pair.Current, pair.Claim, pair.History); !ok || relation != Independent {
		t.Fatalf("different ATT-SDP obligations not independent: %s %t", relation, ok)
	}
	pair.Claim.MethodResults[0].Bindings[0].Position = "denominator"
	if relation, ok := deterministicV2(pair.Current, pair.Claim, pair.History); !ok || relation != Corrected {
		t.Fatalf("same rule obligation rejected: %s %t", relation, ok)
	}
}

func TestAssociationV2SelectionHonorsTargetAndTruncation(t *testing.T) {
	base := Proposal{
		FactIndex: 0, ClaimID: "claim", Relation: Unconfirmed,
		Status: "unconfirmed", Reason: "no_verified_relation",
	}
	match := Proposal{
		FactIndex: 0, ClaimID: "claim", ErrorID: "error",
		Relation: Corrected, Status: "confirmed",
	}
	if got := selectV2AssociationResult(base, Proposal{}, false, []Proposal{match}, false, 0, 2, 1, "succeeded", ie.VerdictIncorrect); got.Relation != Corrected {
		t.Fatalf("single match lost: %+v", got)
	}
	omitted := selectV2AssociationResult(base, Proposal{}, false, []Proposal{match}, true, 0, 2, 1, "succeeded", ie.VerdictIncorrect)
	if omitted.Relation == Corrected || omitted.Relation == Independent ||
		omitted.Reason != "association_budget_exhausted" {
		t.Fatalf("omitted candidate promoted: %+v", omitted)
	}
	incompatible := selectV2AssociationResult(base, Proposal{}, false, nil, true, 2, 2, 0, "not_required", ie.VerdictIncorrect)
	if incompatible.Relation != Unconfirmed ||
		incompatible.Reason != "association_budget_exhausted" {
		t.Fatalf("truncation became independent: %+v", incompatible)
	}
	target := match
	target.ErrorID = "published-target"
	if got := selectV2AssociationResult(base, target, true, []Proposal{match}, true, 0, 8, 1, "succeeded", ie.VerdictIncorrect); got.ErrorID != "published-target" || got.Relation != Corrected {
		t.Fatalf("published target lost: %+v", got)
	}
}
