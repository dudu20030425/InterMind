package association_test

import (
	"context"
	"errors"
	"sort"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/fact"
	. "ai-eino-interview-agent/chatApp/agent_service/fact/association"
	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	st "ai-eino-interview-agent/chatApp/contract/interviewstate"
	factverification "ai-eino-interview-agent/internal/service/factverification"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type stage55Fix2NoCallModel struct{}

func (*stage55Fix2NoCallModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return nil, errors.New("stage55 fix2 rule-only Generate forbidden")
}

func (*stage55Fix2NoCallModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("stage55 fix2 rule-only Stream forbidden")
}

func (*stage55Fix2NoCallModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return nil, errors.New("stage55 fix2 rule-only WithTools forbidden")
}

func stage55Fix2Topic(version, variant fv.TrustedText) fv.TrustedTopicContext {
	return fv.TrustedTopicContext{
		SnapshotID: "stage55-fix2-topic/v1",
		SourceRef:  "stage55-fix2-question",
		Topic:      fv.TrustedText{Status: fv.Confirmed, Text: "Attention"},
		Version:    version,
		Variant:    variant,
		Prerequisites: fv.TrustedPrerequisites{
			Status: fv.Unconfirmed,
			Texts:  []string{},
		},
	}
}

func stage55Fix2RuleEnvelope(
	t *testing.T,
	answer string,
	questionIndex int32,
	topic fv.TrustedTopicContext,
) CurrentV2 {
	t.Helper()
	ctx := context.Background()
	in := ie.AssessmentInput{
		QuestionIndex: questionIndex,
		Question:      "Explain Attention",
		Answer:        answer,
		Domain:        "Python",
		Difficulty:    "advanced",
		History:       []ie.DialogueTurn{},
	}
	hash, err := fv.AnswerHash(answer)
	if err != nil {
		t.Fatal(err)
	}
	ref := fv.InputRef{
		Owner:         fv.OwnerScope{UserID: 1, ReportID: 2, SessionID: "stage55-fix2"},
		AttemptID:     "stage55-fix2-attempt",
		QuestionIndex: questionIndex,
		DialogueID:    uint64(questionIndex),
		AnswerHash:    hash,
	}
	draft := fact.DraftAssessment{
		CoverageStatus: "declared_complete",
		CoverageReason: "stage55 fix2 rule fixture",
		Claims: []fact.DraftClaim{{
			Quotes: []fact.DraftQuote{{Quote: answer, Occurrence: "1"}},
			Claim:  answer, ClaimType: "formula", Negation: "affirmed",
			ConditionStatus: "not_expressed", ConditionTexts: []string{},
			VersionStatus: "not_expressed", SpeechAct: "assertion",
			PublicCheckability: string(fv.PublicTechnical), ImportanceHint: "core",
			PreliminaryVerdict: "unknown", PreliminarySeverity: "none",
			Reason: "stage55 fix2 pending verification",
		}},
	}
	extraction, err := fact.ConvertAtomicDraft(in, ref, draft)
	if err != nil {
		t.Fatal(err)
	}
	requirements, err := fv.NewVerificationRequirementEnvelope(
		answer,
		extraction,
		[]fv.ClaimRequirementDraft{{
			Scope: fv.ClaimScopePublic, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic},
		}},
	)
	if err != nil {
		t.Fatal(err)
	}
	routing := fv.RoutingContext{
		Policy: fv.DefaultRoutingPolicy(),
		Topic:  topic,
		Rules:  fv.RuleCatalogView{SnapshotID: "stage55-fix2-rules/v1", Checks: []fv.RuleApplicability{}},
		Knowledge: fv.PublicKnowledgeAvailability{
			Status: fv.KnowledgeAvailable, SnapshotRef: "stage55-fix2-public-fixture/v1",
		},
		Budget: fv.BudgetSnapshot{
			Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1,
			ChargedLLMCalls: 1, RemainingMS: 8000,
		},
		Conflicts: []fv.TrustedConflict{},
	}
	hash, err = fv.ContentHash(answer, extraction)
	if err != nil {
		t.Fatal(err)
	}
	v1Request := fv.VerificationRouteRequest{
		SchemaVersion: fv.RoutingSchemaV1, Extraction: extraction,
		ExtractionContentHash: hash, Context: routing,
	}
	registry := rules.NewRegistry()
	binding, err := rules.BindAttention(
		answer,
		v1Request,
		extraction.Entries[0].Claim.ClaimID,
		fv.RuleReference{RuleID: "ATT-SDP", RuleVersion: "v1"},
	)
	if err != nil {
		t.Fatal(err)
	}
	check, err := registry.CheckApplicability(ctx, answer, v1Request, binding)
	if err != nil {
		t.Fatal(err)
	}
	checks := []rules.ApplicabilityResult{check}
	routing.Rules, err = registry.Catalog(answer, v1Request, checks)
	if err != nil {
		t.Fatal(err)
	}
	request := fact.VerificationRouteRequestV2{
		SchemaVersion: fact.VerificationRouteRequestSchemaV2,
		Extraction:    extraction, Requirements: requirements, Context: routing,
		PrivateProject: fv.PrivateProjectAvailability{Status: fv.ProjectNotChecked},
	}
	if err := request.Validate(answer); err != nil {
		t.Fatal(err)
	}
	ledger, err := fact.NewVerificationBudgetLedgerV2(ctx, answer, request)
	if err != nil {
		t.Fatal(err)
	}
	executor, err := fact.NewRuleExecutor(registry, ledger, checks)
	if err != nil {
		t.Fatal(err)
	}
	result, err := factverification.RunStage54V2(
		ctx,
		ledger,
		factverification.Stage54V2Config{
			Stage53V2Config: factverification.Stage53V2Config{
				RequestID:    "stage55-fix2-rule",
				Answer:       answer,
				QuestionText: in.Question,
				Scope: p.Scope{
					UserID: ref.Owner.UserID, ReportID: ref.Owner.ReportID,
					SessionID: ref.Owner.SessionID,
				},
				Rule: executor,
			},
			Semantic: factverification.Stage54SemanticConfig{
				Model: &stage55Fix2NoCallModel{},
			},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := result.Envelope.Validate(answer); err != nil {
		t.Fatalf("valid rule envelope: %v", err)
	}
	return CurrentV2{Envelope: result.Envelope, Answer: answer, TopicID: "Topic-A"}
}

func stage55Fix2EvidenceEnvelope(
	t *testing.T,
	answer string,
	questionIndex int32,
	scope fv.ClaimScope,
	domains []fv.EvidenceDomain,
	project fv.TrustedProjectBinding,
	verdict ie.Verdict,
	topicOverride ...fv.TrustedTopicContext,
) CurrentV2 {
	return stage55Fix2EvidenceEnvelopeWithDraft(
		t, answer, questionIndex, scope, domains, project, verdict, nil, topicOverride...,
	)
}

func stage55Fix2EvidenceEnvelopeWithDraft(
	t *testing.T,
	answer string,
	questionIndex int32,
	scope fv.ClaimScope,
	domains []fv.EvidenceDomain,
	project fv.TrustedProjectBinding,
	verdict ie.Verdict,
	customize func(*fact.DraftAssessmentV2),
	topicOverride ...fv.TrustedTopicContext,
) CurrentV2 {
	t.Helper()
	ctx := context.Background()
	in := ie.AssessmentInput{
		QuestionIndex: questionIndex,
		Question:      "Explain the project implementation",
		Answer:        answer,
		Domain:        "Python",
		Difficulty:    "advanced",
		History:       []ie.DialogueTurn{},
	}
	hash, err := fv.AnswerHash(answer)
	if err != nil {
		t.Fatal(err)
	}
	ref := fv.InputRef{
		Owner:         fv.OwnerScope{UserID: 1, ReportID: 2, SessionID: "stage55-fix2"},
		AttemptID:     "stage55-fix2-attempt",
		QuestionIndex: questionIndex,
		DialogueID:    uint64(questionIndex),
		AnswerHash:    hash,
	}
	domainStrings := make([]string, len(domains))
	for i, domain := range domains {
		domainStrings[i] = string(domain)
	}
	draft := fact.DraftAssessmentV2{
		CoverageStatus: "declared_complete",
		CoverageReason: "stage55 fix2 evidence fixture",
		Claims: []fact.DraftClaimV2{{
			Quotes: []fact.DraftQuote{{Quote: answer, Occurrence: "1"}},
			Claim:  answer, ClaimType: "principle",
			Subject: "project", Relation: "implements", Object: "cache",
			Negation: "affirmed", ConditionStatus: "not_expressed",
			ConditionTexts: []string{}, VersionStatus: "not_expressed",
			SpeechAct: "assertion", VerificationScope: string(scope),
			EvidenceDomains: domainStrings, ImportanceHint: "secondary",
			PreliminaryVerdict: "unknown", PreliminarySeverity: "none",
			Reason: "stage55 fix2 evidence pending",
		}},
	}
	if customize != nil {
		customize(&draft)
	}
	classified, err := fact.ConvertAtomicDraftV2(in, ref, draft)
	if err != nil {
		t.Fatal(err)
	}
	topic := stage55Fix2Topic(
		fv.TrustedText{Status: fv.Unconfirmed},
		fv.TrustedText{Status: fv.Unconfirmed},
	)
	if len(topicOverride) != 0 {
		topic = topicOverride[0]
	}
	routing := fv.RoutingContext{
		Policy: fv.DefaultRoutingPolicy(),
		Topic:  topic,
		Rules:  fv.RuleCatalogView{SnapshotID: "stage55-fix2-empty-rules/v1", Checks: []fv.RuleApplicability{}},
		Knowledge: fv.PublicKnowledgeAvailability{
			Status: fv.KnowledgeAvailable, SnapshotRef: "stage55-fix2-public-fixture/v1",
		},
		Budget: fv.BudgetSnapshot{
			Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1,
			ChargedLLMCalls: 1, RemainingMS: 8000,
		},
		Conflicts: []fv.TrustedConflict{},
	}
	request := fact.VerificationRouteRequestV2{
		SchemaVersion: fact.VerificationRouteRequestSchemaV2,
		Extraction:    classified.Extraction, Requirements: classified.Requirements,
		Context: routing,
		PrivateProject: fv.PrivateProjectAvailability{
			Status: fv.ProjectAvailable, Project: project,
		},
	}
	if err := request.Validate(answer); err != nil {
		t.Fatal(err)
	}
	ledger, err := fact.NewVerificationBudgetLedgerV2(ctx, answer, request)
	if err != nil {
		t.Fatal(err)
	}
	proposal, err := ledger.PrepareV2(ctx)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := ledger.ReserveV2(ctx, "stage55-fix2-evidence", proposal)
	if err != nil {
		t.Fatal(err)
	}
	tasks := append([]fact.VerificationTask(nil), receipt.Tasks...)
	for i := range tasks {
		tasks[i].State = fact.VerificationSucceeded
	}
	claimID := classified.Extraction.Entries[0].Claim.ClaimID
	claim := fact.ClaimVerificationV2{
		AtomicClaim:        classified.Extraction.Entries[0].Claim,
		PreliminaryLLM:     classified.Extraction.Entries[0].Preliminary,
		RequiredDomains:    append([]fv.EvidenceDomain(nil), classified.Requirements.Requirements[0].EvidenceDomains...),
		MethodResults:      []fact.MethodVerificationResultV2{},
		FinalVerdict:       verdict,
		FinalizationStatus: fv.Finalized,
		DecisionBasis:      "semantic_all_domains_supported",
		Severity:           ie.SeverityNone,
		Reason:             "stage55 fix2 semantic fixture",
		CitationIDs:        []string{},
		UncertaintyCodes:   []string{},
		OperationalErrors:  []string{},
	}
	if verdict == ie.VerdictIncorrect {
		claim.DecisionBasis = "semantic_refuted"
		claim.Severity = ie.SeverityE2
		claim.Correction = "historical project source applies Redis caching"
	}
	semantic := &fact.ClaimSemanticResultV2{
		ClaimID: claimID, DomainResults: []fact.DomainSemanticResultV2{},
		OverallRelation: "supports", OverallReason: "stage55 fix2 evidence supports claim",
		Unresolved: []string{},
	}
	if verdict == ie.VerdictIncorrect {
		semantic.OverallRelation = "refutes"
	}
	var batchTask *fact.VerificationTask
	batchTasks := []string{}
	for i := range tasks {
		task := &tasks[i]
		if task.Kind == fact.VerificationEvidenceTask {
			batchTask = task
			batchTasks = append(batchTasks, task.DependsOn...)
			continue
		}
		if task.Kind != fact.VerificationSelectTask || task.ClaimID != claimID {
			continue
		}
		citationID := "public-stage55-fix2"
		citation := fact.BoundJointCitationV2{
			CitationID: citationID, EvidenceID: "evidence-public-stage55-fix2",
			ClaimID: claimID, Domain: fv.EvidenceDomainPublic,
			Quote: "public technical evidence", GenerationID: "generation-1",
			DocumentID: "document-1", VersionID: "version-1",
			ChunkID: "chunk-1", SourceID: "source-1",
		}
		if task.EvidenceDomain == fv.EvidenceDomainPrivate {
			citationID = "private-stage55-fix2"
			citation = fact.BoundJointCitationV2{
				CitationID: citationID, EvidenceID: "evidence-private-stage55-fix2",
				ClaimID: claimID, Domain: fv.EvidenceDomainPrivate,
				Quote: "project cache uses Redis", ProjectID: project.ProjectID,
				BuildID: project.SnapshotBuildID, ManifestHash: project.SnapshotManifestHash,
				FileID: 9, Path: "cache.go", StartLine: 1, EndLine: 4,
				StartByte: 0, EndByte: 32,
				FileHash:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				ContentHash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			}
		}
		relation := "supports"
		if verdict == ie.VerdictIncorrect {
			relation = "refutes"
		}
		domainResult := fact.DomainSemanticResultV2{
			Domain: task.EvidenceDomain, Relation: relation,
			Coverage:  fv.SemanticCoverageFull,
			Citations: []fact.BoundJointCitationV2{citation},
			Reason:    "stage55 fix2 evidence domain result", Source: "model",
		}
		semantic.DomainResults = append(semantic.DomainResults, domainResult)
		claim.MethodResults = append(claim.MethodResults, fact.MethodVerificationResultV2{
			Method: task.Method, Domain: task.EvidenceDomain,
			ReservationID: receipt.ID, TaskID: task.ID,
			ExecutionStatus: string(fact.VerificationSucceeded),
			Relation:        relation, Coverage: fv.SemanticCoverageFull,
			Reason: domainResult.Reason, CitationIDs: []string{citationID},
		})
		claim.CitationIDs = append(claim.CitationIDs, citationID)
	}
	sort.Strings(claim.CitationIDs)
	claim.Semantic = semantic
	if batchTask == nil {
		t.Fatal("stage55 fix2 evidence batch missing")
	}
	batchInput := fv.JointEvidenceInputV2{
		Protocol: fv.JointSemanticProtocolV2,
		Claims: []fv.JointClaimInputV2{{
			ClaimID: claimID, ClaimText: claim.AtomicClaim.ClaimText,
			Quotes:   []string{answer},
			Evidence: []fv.JointEvidenceItem{},
		}},
	}
	for _, domain := range semantic.DomainResults {
		for _, citation := range domain.Citations {
			batchInput.Claims[0].Evidence = append(batchInput.Claims[0].Evidence, fv.JointEvidenceItem{
				CitationID: citation.CitationID, EvidenceID: citation.EvidenceID,
				Domain: citation.Domain, Content: citation.Quote,
			})
		}
	}
	envelope := fact.VerificationEnvelopeV2{
		SchemaVersion: fv.FusionV2,
		InputRef:      ref, ExtractionContentHash: request.Requirements.ExtractionContentHash,
		RequirementContentHash: request.Requirements.ContentHash,
		Request:                request, Requirements: request.Requirements,
		Plan: proposal.Plan, Budget: proposal.Plan.Budget, BudgetRevision: 1,
		Reservation: receipt, Tasks: tasks,
		Claims: []fact.ClaimVerificationV2{claim},
		BatchResults: []fact.JointBatchResultV2{{
			Protocol: fv.JointSemanticProtocolV2, ReservationID: receipt.ID,
			TaskID: batchTask.ID, BatchID: batchTask.BatchID,
			ClaimIDs: append([]string(nil), batchTask.ClaimIDs...),
			TaskIDs:  append([]string(nil), batchTasks...),
			Input:    batchInput, EvidenceCount: len(batchInput.Claims[0].Evidence),
			GenerateCalls: 1, Results: []fact.ClaimSemanticResultV2{*semantic},
		}},
	}
	if err := envelope.Validate(answer); err != nil {
		t.Fatalf("valid evidence envelope: %v", err)
	}
	return CurrentV2{Envelope: envelope, Answer: answer, TopicID: "Topic-A"}
}

func stage55Fix2History(t *testing.T, old CurrentV2) HistoryErrorSource {
	t.Helper()
	legacy, err := fact.ProjectLegacyV2(old.Envelope, old.Answer)
	if err != nil || legacy == nil || len(legacy.Claims) != 1 {
		t.Fatalf("project history: %v %+v", err, legacy)
	}
	ref := old.Envelope.InputRef
	record := st.ErrorRecord{
		ID: "err-stage55-fix2", SessionID: ref.Owner.SessionID,
		TopicID: old.TopicID, FirstQuestion: ref.QuestionIndex,
		FirstFactIndex: 0, LastQuestion: ref.QuestionIndex,
		Original: legacy.Claims[0], Status: st.Detected,
	}
	return HistoryErrorSource{
		Record: record, Source: p.FactSource{RunID: uint64(ref.QuestionIndex), FactIndex: 0},
		Question: "Explain Attention", Answer: old.Answer, TopicID: old.TopicID,
		EvidenceStatus: "independently_verified", VerificationV2: &old.Envelope,
	}
}

func stage55Fix2HistorySnapshot(old CurrentV2, source HistoryErrorSource) HistorySnapshot {
	return HistorySnapshot{
		Owner: p.Scope{
			UserID:    old.Envelope.InputRef.Owner.UserID,
			ReportID:  old.Envelope.InputRef.Owner.ReportID,
			SessionID: old.Envelope.InputRef.Owner.SessionID,
		},
		Version: 10, TopicID: old.TopicID,
		PublishedTarget: source.Record.ID,
		Errors:          []HistoryErrorSource{source},
	}
}

func stage55Fix3LegacyHistory(
	t *testing.T,
	old Current,
	current CurrentV2,
) (HistoryErrorSource, HistorySnapshot) {
	t.Helper()
	legacy, err := fact.ProjectLegacy(old.Envelope, old.Answer)
	if err != nil || legacy == nil || len(legacy.Claims) != 1 {
		t.Fatalf("legacy history: %v %+v", err, legacy)
	}
	record := st.ErrorRecord{
		ID: "err-stage55-fix3-legacy", SessionID: current.Envelope.InputRef.Owner.SessionID,
		TopicID: current.TopicID, FirstQuestion: old.Envelope.InputRef.QuestionIndex,
		FirstFactIndex: 0, LastQuestion: old.Envelope.InputRef.QuestionIndex,
		Original: legacy.Claims[0], Status: st.Detected,
	}
	source := HistoryErrorSource{
		Record:   record,
		Source:   p.FactSource{RunID: uint64(old.Envelope.InputRef.QuestionIndex), FactIndex: 0},
		Question: old.Envelope.Plan.Context.Topic.SourceRef, Answer: old.Answer,
		TopicID: current.TopicID, EvidenceStatus: "independently_verified",
		Verification: &old.Envelope,
	}
	history := HistorySnapshot{
		Owner: p.Scope{
			UserID: current.Envelope.InputRef.Owner.UserID, ReportID: current.Envelope.InputRef.Owner.ReportID,
			SessionID: current.Envelope.InputRef.Owner.SessionID,
		},
		Version: 10, TopicID: current.TopicID,
		PublishedTarget: record.ID, Errors: []HistoryErrorSource{source},
	}
	return source, history
}

func TestAssociationV2ExplicitDifferentRuleObligationsStayIndependent(t *testing.T) {
	topic := stage55Fix2Topic(
		fv.TrustedText{Status: fv.Unconfirmed},
		fv.TrustedText{Status: fv.Unconfirmed},
	)
	for _, tc := range []struct {
		name, oldAnswer, currentAnswer string
		want                           Relation
		legacy                         bool
	}{
		{
			name:          "denominator_to_softmax_axis",
			oldAnswer:     "标准Attention的分母为d_k。",
			currentAnswer: "标准Attention(Q:nq×dk;K:nk×dk;V:nk×dv;positive;mask=none)的Softmax方向为key。",
			want:          IndependentFact,
		},
		{
			name:          "softmax_axis_to_denominator",
			oldAnswer:     "标准Attention(Q:nq×dk;K:nk×dk;V:nk×dv;positive;mask=none)的Softmax方向为query。",
			currentAnswer: "标准Attention的分母为sqrt(d_k)。",
			want:          IndependentFact,
		},
		{
			name:          "same_denominator_corrected",
			oldAnswer:     "标准Attention的分母为d_k。",
			currentAnswer: "标准Attention的分母为sqrt(d_k)。",
			want:          Corrected,
		},
		{
			name:          "same_scale_equivalent_corrected",
			oldAnswer:     "标准Attention的乘法缩放因子为sqrt(d_k)。",
			currentAnswer: "标准Attention的乘法缩放因子为d_k^(-1/2)。",
			want:          Corrected,
		},
		{
			name:          "legacy_v1_to_v2_denominator_to_softmax_axis",
			oldAnswer:     "标准Attention的分母为d_k。",
			currentAnswer: "标准Attention(Q:nq×dk;K:nk×dk;V:nk×dv;positive;mask=none)的Softmax方向为key。",
			want:          IndependentFact,
			legacy:        true,
		},
		{
			name:          "legacy_v1_to_v2_softmax_axis_to_denominator",
			oldAnswer:     "标准Attention(Q:nq×dk;K:nk×dk;V:nk×dv;positive;mask=none)的Softmax方向为query。",
			currentAnswer: "标准Attention的分母为sqrt(d_k)。",
			want:          IndependentFact,
			legacy:        true,
		},
		{
			name:          "legacy_v1_to_v2_same_denominator_corrected",
			oldAnswer:     "标准Attention的分母为d_k。",
			currentAnswer: "标准Attention的分母为sqrt(d_k)。",
			want:          Corrected,
			legacy:        true,
		},
		{
			name:          "legacy_v1_to_v2_same_scale_equivalent_corrected",
			oldAnswer:     "标准Attention的乘法缩放因子为sqrt(d_k)。",
			currentAnswer: "标准Attention的乘法缩放因子为d_k^(-1/2)。",
			want:          Corrected,
			legacy:        true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var current CurrentV2
			var history HistorySnapshot
			if tc.legacy {
				oldV1 := currentFixture(t, tc.oldAnswer, 1)
				current = stage55Fix2RuleEnvelope(
					t, tc.currentAnswer, 2, oldV1.Envelope.Plan.Context.Topic,
				)
				current.TopicID = "Topic-A"
				_, history = stage55Fix3LegacyHistory(t, oldV1, current)
			} else {
				old := stage55Fix2RuleEnvelope(t, tc.oldAnswer, 1, topic)
				current = stage55Fix2RuleEnvelope(t, tc.currentAnswer, 2, topic)
				source := stage55Fix2History(t, old)
				history = stage55Fix2HistorySnapshot(old, source)
			}
			model := &associationModel{relation: string(Corrected)}
			plan, err := (Matcher{Model: model}).MatchV2(
				context.Background(), current, history, time.Second,
			)
			if err != nil {
				t.Fatal(err)
			}
			if len(plan.Proposals) != 1 || plan.Proposals[0].Relation != tc.want ||
				plan.Proposals[0].Status != "confirmed" {
				t.Fatalf("relation=%+v", plan.Proposals)
			}
			if tc.want == IndependentFact && (model.calls != 0 || plan.GenerateCalls != 0) {
				t.Fatalf("disjoint obligations reached model: calls=%d generate=%d", model.calls, plan.GenerateCalls)
			}
			if tc.want == Corrected && plan.GenerateCalls != 0 {
				t.Fatalf("deterministic correction called model: %d", plan.GenerateCalls)
			}
			t.Logf("FIX2_RULE name=%s relation=%s pairs=%d generate=%d model_calls=%d",
				tc.name, plan.Proposals[0].Relation, plan.PairCount, plan.GenerateCalls, model.calls)
		})
	}
}

func TestAssociationV2LegacyHistoryTrustedVersionAndVariant(t *testing.T) {
	for _, tc := range []struct {
		name    string
		old     fv.TrustedText
		current fv.TrustedText
	}{
		{
			name:    "version",
			old:     fv.TrustedText{Status: fv.Confirmed, Text: "v1"},
			current: fv.TrustedText{Status: fv.Confirmed, Text: "v2"},
		},
		{
			name:    "variant",
			old:     fv.TrustedText{Status: fv.Confirmed, Text: "multi-head"},
			current: fv.TrustedText{Status: fv.Confirmed, Text: "single-head"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			oldV1 := currentFixture(t, "标准Attention的分母为d_k。", 1)
			oldV1.Envelope.Plan.Context.Topic.SnapshotID = "stage55-fix2-topic/v1"
			topic := stage55Fix2Topic(
				fv.TrustedText{Status: fv.Unconfirmed},
				fv.TrustedText{Status: fv.Unconfirmed},
			)
			current := stage55Fix2RuleEnvelope(t, "标准缩放点积注意力的分母为d_k。", 2, topic)
			if tc.name == "version" {
				oldV1.Envelope.Plan.Context.Topic.Version = tc.old
				current.Envelope.Request.Context.Topic.Version = tc.current
				current.Envelope.Plan.Context.Topic.Version = tc.current
			} else {
				oldV1.Envelope.Plan.Context.Topic.Variant = tc.old
				current.Envelope.Request.Context.Topic.Variant = tc.current
				current.Envelope.Plan.Context.Topic.Variant = tc.current
			}
			if err := current.Envelope.Validate(current.Answer); err != nil {
				t.Fatal(err)
			}
			h := historyFixture(t)
			current.TopicID = h.TopicID
			h.Owner.SessionID = current.Envelope.InputRef.Owner.SessionID
			h.Errors[0].Record.SessionID = h.Owner.SessionID
			h.Errors[0].Verification = &oldV1.Envelope
			model := &associationModel{relation: string(Paraphrase)}
			plan, err := (Matcher{Model: model}).MatchV2(
				context.Background(), current, h, time.Second,
			)
			if err != nil {
				t.Fatal(err)
			}
			if plan.Proposals[0].Relation == Same || plan.Proposals[0].Relation == Paraphrase ||
				plan.Proposals[0].Relation == Corrected ||
				model.calls != 0 || plan.GenerateCalls != 0 {
				t.Fatalf("trusted %s mismatch reached model: plan=%+v calls=%d", tc.name, plan, model.calls)
			}
			t.Logf("FIX2_LEGACY_TOPIC name=%s relation=%s pairs=%d generate=%d model_calls=%d",
				tc.name, plan.Proposals[0].Relation, plan.PairCount, plan.GenerateCalls, model.calls)
		})
	}
}

func TestAssociationV2DomainCoverageAtMatchBoundary(t *testing.T) {
	project := fv.TrustedProjectBinding{
		OwnerID: 1, ProjectID: 2, VersionID: 3, Fixture: true,
		SnapshotBuildID:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		SnapshotManifestHash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	}
	topic := stage55Fix2Topic(
		fv.TrustedText{Status: fv.Unconfirmed},
		fv.TrustedText{Status: fv.Unconfirmed},
	)
	oldPrivateIncorrect := stage55Fix2EvidenceEnvelope(
		t, "我们项目的缓存读取没有调用 Redis 客户端。", 1,
		fv.ClaimScopePrivate,
		[]fv.EvidenceDomain{fv.EvidenceDomainPrivate},
		project, ie.VerdictIncorrect,
	)
	currentPublicCorrect := stage55Fix2RuleEnvelope(
		t, "标准Attention的分母为sqrt(d_k)。", 2, topic,
	)
	currentPublicCorrect.Envelope.Request.PrivateProject = fv.PrivateProjectAvailability{
		Status: fv.ProjectAvailable, Project: project,
	}
	currentPublicCorrect.Envelope.Plan.PrivateProject = currentPublicCorrect.Envelope.Request.PrivateProject
	if err := currentPublicCorrect.Envelope.Validate(currentPublicCorrect.Answer); err != nil {
		t.Fatal(err)
	}
	publicHistory := stage55Fix2History(t, oldPrivateIncorrect)
	publicHistory.Record.TopicID = currentPublicCorrect.TopicID
	publicModel := &associationModel{relation: string(Corrected)}
	plan, err := (Matcher{Model: publicModel}).MatchV2(
		context.Background(), currentPublicCorrect,
		stage55Fix2HistorySnapshot(currentPublicCorrect, publicHistory), time.Second,
	)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Proposals[0].Relation == Corrected || publicModel.calls != 0 || plan.GenerateCalls != 0 {
		t.Fatalf("public result covered private history: plan=%+v calls=%d", plan, publicModel.calls)
	}
	t.Logf("FIX2_DOMAIN case=private_history_public_current relation=%s pairs=%d generate=%d model_calls=%d",
		plan.Proposals[0].Relation, plan.PairCount, plan.GenerateCalls, publicModel.calls)

	oldMixedIncorrect := stage55Fix2EvidenceEnvelope(
		t, "我们项目用 Redis 缓存保证标准Attention矩阵乘法的语义一致。", 3,
		fv.ClaimScopeMixed,
		[]fv.EvidenceDomain{fv.EvidenceDomainPublic, fv.EvidenceDomainPrivate},
		project, ie.VerdictIncorrect,
	)
	currentPrivateCorrect := stage55Fix2EvidenceEnvelope(
		t, "项目缓存读取调用 Redis 客户端。", 4,
		fv.ClaimScopePrivate,
		[]fv.EvidenceDomain{fv.EvidenceDomainPrivate},
		project, ie.VerdictCorrect,
	)
	privateHistory := stage55Fix2History(t, oldMixedIncorrect)
	privateHistory.Record.TopicID = currentPrivateCorrect.TopicID
	privateModel := &associationModel{relation: string(Corrected)}
	plan, err = (Matcher{Model: privateModel}).MatchV2(
		context.Background(), currentPrivateCorrect,
		stage55Fix2HistorySnapshot(currentPrivateCorrect, privateHistory), time.Second,
	)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Proposals[0].Relation == Corrected || privateModel.calls != 0 || plan.GenerateCalls != 0 {
		t.Fatalf("private-only result fully corrected mixed history: plan=%+v calls=%d", plan, privateModel.calls)
	}
	t.Logf("FIX2_DOMAIN case=mixed_history_private_current relation=%s pairs=%d generate=%d model_calls=%d",
		plan.Proposals[0].Relation, plan.PairCount, plan.GenerateCalls, privateModel.calls)

	oldPrivateCorrected := stage55Fix2EvidenceEnvelope(
		t, "项目缓存读取没有调用 Redis 客户端。", 5,
		fv.ClaimScopePrivate,
		[]fv.EvidenceDomain{fv.EvidenceDomainPrivate},
		project, ie.VerdictIncorrect,
	)
	currentPrivateCorrected := stage55Fix2EvidenceEnvelope(
		t, "项目缓存读取调用 Redis 客户端。", 6,
		fv.ClaimScopePrivate,
		[]fv.EvidenceDomain{fv.EvidenceDomainPrivate},
		project, ie.VerdictCorrect,
	)
	correctHistory := stage55Fix2History(t, oldPrivateCorrected)
	correctModel := &associationModel{relation: string(Corrected)}
	plan, err = (Matcher{Model: correctModel}).MatchV2(
		context.Background(), currentPrivateCorrected,
		stage55Fix2HistorySnapshot(currentPrivateCorrected, correctHistory), time.Second,
	)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Proposals[0].Relation != Corrected || plan.Proposals[0].Status != "confirmed" {
		t.Fatalf("covered private correction rejected: %+v", plan.Proposals)
	}
	if plan.GenerateCalls > 1 || correctModel.calls != plan.GenerateCalls {
		t.Fatalf("private correction call accounting: plan=%d model=%d", plan.GenerateCalls, correctModel.calls)
	}
	t.Logf("FIX2_DOMAIN case=covered_private_correction relation=%s pairs=%d generate=%d model_calls=%d",
		plan.Proposals[0].Relation, plan.PairCount, plan.GenerateCalls, correctModel.calls)

	oldPublic := stage55Fix2RuleEnvelope(t, "标准Attention的分母为d_k。", 7, topic)
	currentPublic := stage55Fix2RuleEnvelope(t, "标准Attention的分母为sqrt(d_k)。", 8, topic)
	currentPublic.Envelope.Request.PrivateProject = fv.PrivateProjectAvailability{
		Status: fv.ProjectAvailable,
		Project: fv.TrustedProjectBinding{
			OwnerID: 1, ProjectID: 9, VersionID: 10, Fixture: true,
			SnapshotBuildID:      "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
			SnapshotManifestHash: "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd",
		},
	}
	currentPublic.Envelope.Plan.PrivateProject = currentPublic.Envelope.Request.PrivateProject
	if err := currentPublic.Envelope.Validate(currentPublic.Answer); err != nil {
		t.Fatal(err)
	}
	publicRuleHistory := stage55Fix2History(t, oldPublic)
	plan, err = (Matcher{}).MatchV2(
		context.Background(), currentPublic,
		stage55Fix2HistorySnapshot(currentPublic, publicRuleHistory), time.Second,
	)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Proposals[0].Relation != Corrected {
		t.Fatalf("unrelated current private snapshot broke public correction: %+v", plan.Proposals)
	}
	t.Logf("FIX2_DOMAIN case=public_history_unrelated_private_snapshot relation=%s pairs=%d generate=%d model_calls=0",
		plan.Proposals[0].Relation, plan.PairCount, plan.GenerateCalls)
}

func TestAssociationV2PrivateTrustedTopicMismatchRejected(t *testing.T) {
	project := fv.TrustedProjectBinding{
		OwnerID: 1, ProjectID: 2, VersionID: 3, Fixture: true,
		SnapshotBuildID:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		SnapshotManifestHash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	}
	old := stage55Fix2EvidenceEnvelope(
		t, "项目缓存读取没有调用 Redis 客户端。", 1,
		fv.ClaimScopePrivate,
		[]fv.EvidenceDomain{fv.EvidenceDomainPrivate},
		project, ie.VerdictIncorrect,
		stage55Fix2Topic(
			fv.TrustedText{Status: fv.Confirmed, Text: "v1"},
			fv.TrustedText{Status: fv.Unconfirmed},
		),
	)
	current := stage55Fix2EvidenceEnvelope(
		t, "项目缓存读取调用 Redis 客户端。", 2,
		fv.ClaimScopePrivate,
		[]fv.EvidenceDomain{fv.EvidenceDomainPrivate},
		project, ie.VerdictCorrect,
		stage55Fix2Topic(
			fv.TrustedText{Status: fv.Confirmed, Text: "v2"},
			fv.TrustedText{Status: fv.Unconfirmed},
		),
	)
	if err := old.Envelope.Validate(old.Answer); err != nil {
		t.Fatal(err)
	}
	if err := current.Envelope.Validate(current.Answer); err != nil {
		t.Fatal(err)
	}
	history := stage55Fix2History(t, old)
	model := &associationModel{relation: string(Corrected)}
	plan, err := (Matcher{Model: model}).MatchV2(
		context.Background(), current,
		stage55Fix2HistorySnapshot(current, history), time.Second,
	)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Proposals[0].Relation == Corrected || model.calls != 0 || plan.GenerateCalls != 0 {
		t.Fatalf("private trusted topic mismatch reached model: %+v calls=%d", plan, model.calls)
	}
	t.Logf("FIX2_PRIVATE_TOPIC relation=%s pairs=%d generate=%d model_calls=%d",
		plan.Proposals[0].Relation, plan.PairCount, plan.GenerateCalls, model.calls)
}

func TestAssociationV2MissingTrustedHistoryCannotConfirmCorrection(t *testing.T) {
	topic := stage55Fix2Topic(
		fv.TrustedText{Status: fv.Unconfirmed},
		fv.TrustedText{Status: fv.Unconfirmed},
	)
	current := stage55Fix2RuleEnvelope(
		t, "标准Attention的分母为sqrt(d_k)。", 2, topic,
	)
	history := HistoryErrorSource{
		Record: st.ErrorRecord{
			ID: "err-missing-history", SessionID: current.Envelope.InputRef.Owner.SessionID,
			TopicID: current.TopicID, FirstQuestion: 1, FirstFactIndex: 0,
			LastQuestion: 1,
			Original: ie.FactCheckResult{
				Quote:     "标准Attention的分母为d_k。",
				Claim:     "标准Attention的分母为d_k。",
				ClaimType: ie.ClaimTypeFormula, Verdict: ie.VerdictIncorrect,
				Severity: ie.SeverityE2, Reason: "historical rule refutation",
				Correction: "sqrt(d_k)",
			},
			Status: st.Detected,
		},
		Source:   p.FactSource{RunID: 1, FactIndex: 0},
		Question: "Explain Attention", Answer: "标准Attention的分母为d_k。",
		TopicID: current.TopicID, EvidenceStatus: "independently_verified",
	}
	model := &associationModel{relation: string(Corrected)}
	plan, err := (Matcher{Model: model}).MatchV2(
		context.Background(), current,
		stage55Fix2HistorySnapshot(current, history), time.Second,
	)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Proposals[0].Relation == Corrected || plan.Proposals[0].Status == "confirmed" {
		t.Fatalf("missing trusted history confirmed correction: %+v", plan)
	}
	t.Logf("FIX2_MISSING_HISTORY relation=%s status=%s pairs=%d generate=%d model_calls=%d",
		plan.Proposals[0].Relation, plan.Proposals[0].Status,
		plan.PairCount, plan.GenerateCalls, model.calls)
}
