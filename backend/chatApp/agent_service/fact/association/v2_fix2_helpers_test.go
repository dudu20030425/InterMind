package association_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	verifier "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	"ai-eino-interview-agent/chatApp/agent_service/fact"
	. "ai-eino-interview-agent/chatApp/agent_service/fact/association"
	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	st "ai-eino-interview-agent/chatApp/contract/interviewstate"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type modelPair struct {
	ClaimID         string          `json:"claim_id"`
	ErrorID         string          `json:"error_id"`
	CurrentQuote    string          `json:"current_quote"`
	OldQuote        string          `json:"old_quote"`
	CurrentVerdict  ie.Verdict      `json:"current_verdict"`
	EvidenceStatus  string          `json:"evidence_status"`
	PolarityChanged bool            `json:"polarity_changed"`
	Targeted        bool            `json:"targeted"`
	CurrentClaim    fv.AtomicClaim  `json:"current_claim"`
	OldClaim        *fv.AtomicClaim `json:"old_claim,omitempty"`
}

type associationModel struct {
	model.ToolCallingChatModel
	calls           int
	relation, fault string
	polarityChanged []bool
	targeted        []bool
}

func (m *associationModel) Generate(ctx context.Context, msgs []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.calls++
	if m.fault == "timeout" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if m.fault == "error" {
		return nil, fmt.Errorf("synthetic model failure")
	}
	var in struct {
		Pairs []modelPair `json:"pairs"`
	}
	if len(msgs) != 2 || msgs[0].Content != verifier.AssociationInstruction {
		return nil, fmt.Errorf("instruction mismatch")
	}
	if err := json.Unmarshal([]byte(msgs[1].Content), &in); err != nil {
		return nil, err
	}
	results := verifier.AssociationDraft{Results: []verifier.AssociationRow{}}
	for _, pair := range in.Pairs {
		m.polarityChanged = append(m.polarityChanged, pair.PolarityChanged)
		m.targeted = append(m.targeted, pair.Targeted)
		row := verifier.AssociationRow{
			ClaimID: pair.ClaimID, ErrorID: pair.ErrorID, Relation: m.relation,
			OldQuote: pair.OldQuote, CurrentQuote: pair.CurrentQuote,
			Covered: []string{pair.OldQuote}, Missing: []string{},
			Reason: "synthetic semantic proposal",
		}
		if m.relation == string(Partly) {
			parts := strings.SplitN(pair.OldQuote, "的", 2)
			row.Covered = []string{parts[0]}
			if len(parts) == 2 {
				row.Missing = []string{parts[1]}
			}
		}
		if m.fault == "id" {
			row.ErrorID = "foreign"
		}
		if m.fault == "quote" {
			row.CurrentQuote = "not in answer"
		}
		results.Results = append(results.Results, row)
	}
	data, err := json.Marshal(results)
	if err != nil {
		return nil, err
	}
	return schema.AssistantMessage(string(data), nil), nil
}

func (m *associationModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, fmt.Errorf("stream forbidden")
}

func (m *associationModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func currentFixture(t *testing.T, text string, q int32) Current {
	t.Helper()
	in := ie.AssessmentInput{
		QuestionIndex: q, Question: "Explain Attention", Answer: text,
		Domain: "Python", Difficulty: "advanced", History: []ie.DialogueTurn{},
	}
	hash, _ := fv.AnswerHash(text)
	ref := fv.InputRef{
		Owner:     fv.OwnerScope{UserID: 1, ReportID: 2, SessionID: "semantic-session"},
		AttemptID: fmt.Sprintf("attempt-%d", q), QuestionIndex: q, DialogueID: uint64(q), AnswerHash: hash,
	}
	return Current{Envelope: verifiedFixture(t, in, ref), Answer: text, TopicID: "Attention"}
}

func historyFixture(t *testing.T) HistorySnapshot {
	t.Helper()
	old := currentFixture(t, "标准Attention的分母为d_k。", 1)
	legacy, err := fact.ProjectLegacy(old.Envelope, old.Answer)
	if err != nil {
		t.Fatal(err)
	}
	record := st.ErrorRecord{
		ID: st.ErrorID("semantic-session", 1, 0), SessionID: "semantic-session",
		TopicID: "Attention", FirstQuestion: 1, FirstFactIndex: 0,
		Original: legacy.Claims[0], Status: st.Detected,
	}
	return HistorySnapshot{
		Owner:   p.Scope{UserID: 1, ReportID: 2, SessionID: "semantic-session"},
		Version: 10, TopicID: "Attention", PublishedTarget: record.ID,
		Errors: []HistoryErrorSource{{
			Record: record, Source: p.FactSource{RunID: 100, FactIndex: 0},
			Question: "Explain Attention", Answer: old.Answer, TopicID: "Attention",
			EvidenceStatus: "independently_verified", Verification: &old.Envelope,
		}},
	}
}

func verifiedFixture(t *testing.T, in ie.AssessmentInput, ref fv.InputRef, claimCount ...int) fact.VerificationEnvelope {
	t.Helper()
	ctx := context.Background()
	draft := fact.DraftAssessment{
		CoverageStatus: "declared_complete", CoverageReason: "test source",
		Claims: []fact.DraftClaim{{
			Quotes: []fact.DraftQuote{{Quote: in.Answer, Occurrence: "1"}}, Claim: in.Answer,
			ClaimType: "formula", Negation: "affirmed", ConditionStatus: "not_expressed",
			ConditionTexts: []string{}, VersionStatus: "not_expressed",
			SpeechAct: "assertion", PublicCheckability: "public_technical",
			ImportanceHint: "core", PreliminaryVerdict: "unknown",
			PreliminarySeverity: "none", Reason: "pending verification",
		}},
	}
	if len(claimCount) > 0 {
		for len(draft.Claims) < claimCount[0] {
			draft.Claims = append(draft.Claims, draft.Claims[0])
		}
	}
	extraction, err := fact.ConvertAtomicDraft(in, ref, draft)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := fv.ContentHash(in.Answer, extraction)
	if err != nil {
		t.Fatal(err)
	}
	req := fv.VerificationRouteRequest{
		SchemaVersion: fv.RoutingSchemaV1, Extraction: extraction, ExtractionContentHash: hash,
		Context: fv.RoutingContext{
			Policy: fv.DefaultRoutingPolicy(),
			Topic: fv.TrustedTopicContext{
				SnapshotID: "fixture-topic-v1", SourceRef: "fixture-question",
				Topic:         fv.TrustedText{Status: fv.Confirmed, Text: "Attention"},
				Variant:       fv.TrustedText{Status: fv.Unconfirmed},
				Version:       fv.TrustedText{Status: fv.Unconfirmed},
				Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}},
			},
			Rules:     fv.RuleCatalogView{SnapshotID: "fixture-empty", Checks: []fv.RuleApplicability{}},
			Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeNotChecked},
			Budget: fv.BudgetSnapshot{
				Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1,
				ChargedLLMCalls: 1, RemainingMS: 8000,
			},
			Conflicts: []fv.TrustedConflict{},
		},
	}
	registry := rules.NewRegistry()
	checks := []rules.ApplicabilityResult{}
	for _, entry := range extraction.Entries {
		binding, err := rules.BindAttention(
			in.Answer, req, entry.Claim.ClaimID,
			fv.RuleReference{RuleID: "ATT-SDP", RuleVersion: "v1"},
		)
		if err != nil {
			t.Fatal(err)
		}
		check, err := registry.CheckApplicability(ctx, in.Answer, req, binding)
		if err != nil {
			t.Fatal(err)
		}
		checks = append(checks, check)
	}
	req.Context.Rules, err = registry.Catalog(in.Answer, req, checks)
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := fact.NewVerificationBudgetLedger(ctx, in.Answer, req)
	if err != nil {
		t.Fatal(err)
	}
	proposal, err := ledger.Prepare(ctx)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := ledger.Reserve(ctx, "fixture-request", proposal)
	if err != nil {
		t.Fatal(err)
	}
	executor, err := fact.NewRuleExecutor(registry, ledger, checks)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range receipt.Tasks {
		if task.Kind != fact.VerificationRuleTask {
			t.Fatal("unexpected non-rule task")
		}
		if _, err = executor.Execute(ctx, "fixture-request", task.ID); err != nil {
			t.Fatal(err)
		}
	}
	result, err := fact.Finalize(ledger, "fixture-request", executor, nil)
	if err != nil {
		t.Fatal(err)
	}
	return result
}
