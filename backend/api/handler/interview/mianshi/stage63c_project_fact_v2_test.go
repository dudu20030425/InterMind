package mianshi

import (
	"context"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
)

func TestStage63CProjectFactV2UsesRealPublicRule(t *testing.T) {
	answer := "标准Attention的分母为d_k。"
	input := ie.AssessmentInput{
		QuestionIndex: 1, Question: "标准Attention的分母是什么？",
		Answer: answer, Domain: "AI", Difficulty: "advanced",
		History: []ie.DialogueTurn{},
	}
	hash, err := fv.AnswerHash(answer)
	if err != nil {
		t.Fatal(err)
	}
	ref := fv.InputRef{
		Owner:     fv.OwnerScope{UserID: 7, ReportID: 9, SessionID: "stage63c-rule"},
		AttemptID: "stage63c-rule-attempt", QuestionIndex: 1, DialogueID: 1, AnswerHash: hash,
	}
	draft := fact.DraftAssessmentV2{
		CoverageStatus: "declared_complete", CoverageReason: "stage63c rule fixture",
		Claims: []fact.DraftClaimV2{{
			Quotes: []fact.DraftQuote{{Quote: answer, Occurrence: "1"}},
			Claim:  answer, ClaimType: "formula",
			Subject: "Attention", Relation: "denominator", Object: "d_k",
			Negation: "affirmed", ConditionStatus: "not_expressed", ConditionTexts: []string{},
			VersionStatus: "not_expressed", SpeechAct: "assertion",
			VerificationScope: "public", EvidenceDomains: []string{"public_technical"},
			ImportanceHint: "core", PreliminaryVerdict: "unknown", PreliminarySeverity: "none",
			Reason: "stage63c real public rule candidate",
		}},
	}
	classified, err := fact.ConvertAtomicDraftV2(input, ref, draft)
	if err != nil {
		t.Fatal(err)
	}
	registry := rules.NewRegistry()
	topic := fv.TrustedTopicContext{
		SnapshotID: "stage63c-rule-topic/v1", SourceRef: "owned-question-basis",
		Topic:   fv.TrustedText{Status: fv.Confirmed, Text: "Attention"},
		Variant: fv.TrustedText{Status: fv.Confirmed, Text: "标准Attention"},
		Version: fv.TrustedText{Status: fv.Unconfirmed},
		Prerequisites: fv.TrustedPrerequisites{
			Status: fv.Unconfirmed, Texts: []string{},
		},
	}
	policy := fv.DefaultRoutingPolicy()
	request := fv.VerificationRouteRequest{
		SchemaVersion: fv.RoutingSchemaV1,
		Extraction:    classified.Extraction,
		Context: fv.RoutingContext{
			Policy: policy, Topic: topic,
			Rules:     fv.RuleCatalogView{SnapshotID: registry.SnapshotID(), Checks: []fv.RuleApplicability{}},
			Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeUnavailable, SnapshotRef: "stage63c/no-public"},
			Budget: fv.BudgetSnapshot{
				Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1,
				ChargedLLMCalls: 1,
				RemainingMS:     policy.Budget.TotalMS - policy.Budget.ExtractionMS,
			},
			Conflicts: []fv.TrustedConflict{},
		},
	}
	request.ExtractionContentHash, err = fv.ContentHash(answer, classified.Extraction)
	if err != nil {
		t.Fatal(err)
	}
	builder := &projectFactV2Builder{registry: registry}
	checks, err := builder.ruleChecks(context.Background(), answer, request)
	if err != nil {
		t.Fatal(err)
	}
	var attention *rules.ApplicabilityResult
	for i := range checks {
		if checks[i].Applicability.Rule == (fv.RuleReference{RuleID: "ATT-SDP", RuleVersion: "v1"}) {
			attention = &checks[i]
			break
		}
	}
	if attention == nil || attention.Applicability.Status != fv.RuleApplicable {
		t.Fatalf("real attention applicability checks=%+v", checks)
	}
	result, err := registry.Verify(context.Background(), answer, request, *attention)
	if err != nil || result.Relation != rules.Refutes {
		t.Fatalf("real public rule result=%+v err=%v", result, err)
	}
}
