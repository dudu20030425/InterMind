package mianshi

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/fact/association"
	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/chat"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	st "ai-eino-interview-agent/chatApp/contract/interviewstate"
	"ai-eino-interview-agent/internal/perfdiag"
	rag "ai-eino-interview-agent/internal/service/coderag"
	factverification "ai-eino-interview-agent/internal/service/factverification"
	service "ai-eino-interview-agent/internal/service/interviewpersistence"
)

func TestOpt2Report73EvidenceReuseConditionsReplay(t *testing.T) {
	if os.Getenv("OPT2_REPORT73_REPLAY") != "1" {
		t.Skip("set OPT2_REPORT73_REPLAY=1 to run the real-model read-only Report 73 replay")
	}
	runs := 3
	if raw := strings.TrimSpace(os.Getenv("OPT2_REPLAY_RUNS")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 5 {
			t.Fatal("invalid OPT2_REPLAY_RUNS")
		}
		runs = parsed
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
	defer cancel()
	scope := strings.ToLower(strings.TrimSpace(os.Getenv("OPT2_REPORT73_SCOPE")))
	if scope == "" {
		scope = "all"
	}
	switch scope {
	case "all", "q1", "q2", "q4":
	default:
		t.Fatal("OPT2_REPORT73_SCOPE must be all, q1, q2 or q4")
	}

	var q1, q2, q4 *sourceEvidenceReplayHarness
	if scope == "all" || scope == "q1" || scope == "q2" {
		q1 = newSourceEvidenceReplayHarnessForQuestion(t, 73, 1)
		defer q1.Close()
	}
	if scope == "all" || scope == "q2" {
		q2 = newSourceEvidenceReplayHarnessForQuestion(t, 73, 2)
		defer q2.Close()
	}
	if scope == "all" || scope == "q4" {
		q4 = newSourceEvidenceReplayHarnessForQuestion(t, 73, 4)
		defer q4.Close()
	}

	for run := 1; run <= runs; run++ {
		t.Run(fmt.Sprintf("real_model_run_%d", run), func(t *testing.T) {
			replayReport73Run(t, ctx, run, scope, q1, q2, q4)
		})
	}
}

func TestOpt2Report73StoredConditionsRealSemanticReplay(t *testing.T) {
	if os.Getenv("OPT2_REPORT73_STORED_REPLAY") != "1" {
		t.Skip("set OPT2_REPORT73_STORED_REPLAY=1 to replay stored #73 Q1 extraction with the real semantic model")
	}
	runs := 3
	if raw := strings.TrimSpace(os.Getenv("OPT2_REPLAY_RUNS")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 5 {
			t.Fatal("invalid OPT2_REPLAY_RUNS")
		}
		runs = parsed
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	h := newSourceEvidenceReplayHarnessForQuestion(t, 73, 1)
	defer h.Close()
	stored, err := h.storedFactEnvelope()
	if err != nil {
		t.Fatal(err)
	}
	wrongIndex := sourceEvidenceWrongClaimIndex(stored.Claims)
	if wrongIndex < 0 {
		t.Fatal("stored #73 Q1 does not contain the wrong empty-string Claim")
	}
	storedWrong := stored.Claims[wrongIndex]
	t.Logf("R73_STORED_INPUT verdict=%s severity=%s reason=%s negation=%s condition_status=%s conditions=%q router_reason=%s",
		storedWrong.FinalVerdict, storedWrong.Severity, storedWrong.Reason,
		storedWrong.AtomicClaim.Negation, storedWrong.AtomicClaim.Conditions.Status,
		strings.Join(storedWrong.AtomicClaim.Conditions.Texts, "|"), storedWrong.Reason)
	if storedWrong.AtomicClaim.Negation != fv.NegationUnknown && storedWrong.Reason != "conditions_missing" {
		t.Fatal("stored #73 Q1 no longer exercises the historical conditions_missing/negation regression")
	}
	for run := 1; run <= runs; run++ {
		out, elapsed, err := h.verifyStoredExtraction(ctx, stored)
		if err != nil {
			t.Fatalf("stored semantic replay run %d failed: %v", run, err)
		}
		claim := out.Envelope.Claims[wrongIndex]
		decision, err := sourceEvidenceRoute(
			perfdiag.WithScope(ctx, 73, 1), out, h.input(h.wrongAnswer),
		)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("R73_STORED_RESULT run=%d elapsed_ms=%d verdict=%s severity=%s basis=%s reason=%s code_attempts=%d incremental=%d embeddings=%d milvus=%d basis_reused=%d reuse_ratio=%.3f citations=%d invalid=%d router=%s/%s fact_index=%s",
			run, elapsed.Milliseconds(), claim.FinalVerdict, claim.Severity, claim.DecisionBasis, claim.Reason,
			out.Stage53.ActualCodeRAGAttempts, out.Stage53.ActualCodeLogicalRetrievals,
			out.Stage53.CodeEmbeddingCalls, out.Stage53.CodeMilvusSearchCalls,
			out.Stage53.CodeFinalReusedEvidenceCount, reuseRatio(out), len(claim.CitationIDs),
			out.Metrics.InvalidCitations, decision.Strategy, decision.ReasonCode,
			report73FactIndex(decision.FactIndex))
		if claim.FinalVerdict != ie.VerdictIncorrect || claim.Severity != ie.SeverityE2 ||
			decision.Strategy != strategy.Corrective || decision.ReasonCode != strategy.CoreFactE2 ||
			out.Metrics.InvalidCitations != 0 {
			t.Fatalf("stored ambiguity did not resolve to Incorrect/E2 -> CORRECTIVE: claim=%+v decision=%+v", claim, decision)
		}
	}
}

func replayReport73Run(
	t *testing.T,
	ctx context.Context,
	run int,
	scope string,
	q1, q2, q4 *sourceEvidenceReplayHarness,
) {
	t.Helper()
	runCtx := perfdiag.WithScope(ctx, 73, 1)
	if scope == "q4" {
		q4Out, q4Elapsed, err := q4.verify(
			runCtx, q4.wrongAnswer, fmt.Sprintf("report73-run%d-q4-actual", run),
		)
		if err != nil {
			t.Fatalf("Q4 real replay failed: %v", err)
		}
		report73Q4Targets(t, run, q4, q4Out, q4Elapsed)
		return
	}
	wrongOut, wrongElapsed, err := q1.verify(
		runCtx, q1.wrongAnswer, fmt.Sprintf("report73-run%d-q1-wrong", run),
	)
	if err != nil {
		t.Fatalf("Q1 real replay failed: %v", err)
	}
	wrongIndex := sourceEvidenceWrongClaimIndex(wrongOut.Envelope.Claims)
	if wrongIndex < 0 {
		t.Fatal("Q1 replay did not extract the wrong empty-string Claim")
	}
	wrongClaim := wrongOut.Envelope.Claims[wrongIndex]
	decision, err := sourceEvidenceRoute(runCtx, wrongOut, q1.input(q1.wrongAnswer))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("R73_Q1 run=%d elapsed_ms=%d claim_index=%d verdict=%s severity=%s basis=%s negation=%s conditions=%q condition_status=%s router=%s/%s fact_index=%v code_attempts=%d incremental=%d embeddings=%d milvus=%d basis_relevant=%d basis_reused=%d reuse_ratio=%.3f reused_without_search=%d duplicate_suppressed=%d citations=%d invalid=%d",
		run, wrongElapsed.Milliseconds(), wrongIndex, wrongClaim.FinalVerdict, wrongClaim.Severity,
		wrongClaim.DecisionBasis, wrongClaim.AtomicClaim.Negation,
		strings.Join(wrongClaim.AtomicClaim.Conditions.Texts, "|"), wrongClaim.AtomicClaim.Conditions.Status,
		decision.Strategy, decision.ReasonCode, report73FactIndex(decision.FactIndex),
		wrongOut.Stage53.ActualCodeRAGAttempts, wrongOut.Stage53.ActualCodeLogicalRetrievals,
		wrongOut.Stage53.CodeEmbeddingCalls, wrongOut.Stage53.CodeMilvusSearchCalls,
		wrongOut.Stage53.BasisRelevantPoints, wrongOut.Stage53.CodeFinalReusedEvidenceCount,
		reuseRatio(wrongOut), wrongOut.Stage53.BasisReusedWithoutSearchClaims,
		wrongOut.Stage53.DuplicateEvidenceItems, len(wrongClaim.CitationIDs), wrongOut.Metrics.InvalidCitations)
	t.Logf("R73_Q1_CLAIM run=%d subject=%q relation=%q object=%q quantifier=%q comparison=%q version_status=%s version_text=%q claim=%q",
		run, wrongClaim.AtomicClaim.Candidates.Subject, wrongClaim.AtomicClaim.Candidates.Relation,
		wrongClaim.AtomicClaim.Candidates.Object, wrongClaim.AtomicClaim.Candidates.Quantifier,
		wrongClaim.AtomicClaim.Comparison, wrongClaim.AtomicClaim.VersionContext.Status,
		wrongClaim.AtomicClaim.VersionContext.Text, wrongClaim.AtomicClaim.ClaimText)
	if wrongClaim.FinalVerdict != ie.VerdictIncorrect || wrongClaim.Severity != ie.SeverityE2 ||
		wrongClaim.DecisionBasis != "semantic_refuted" || len(wrongClaim.CitationIDs) == 0 ||
		decision.Strategy != strategy.Corrective || decision.ReasonCode != strategy.CoreFactE2 ||
		wrongOut.Metrics.InvalidCitations != 0 {
		t.Fatalf("Q1 was not Incorrect/E2 -> CORRECTIVE: claim=%+v decision=%+v invalid=%d",
			wrongClaim, decision, wrongOut.Metrics.InvalidCitations)
	}
	if scope == "q1" {
		return
	}

	correctOut, correctElapsed, err := q2.verify(
		runCtx, q2.wrongAnswer, fmt.Sprintf("report73-run%d-q2-correct", run),
	)
	if err != nil {
		t.Fatalf("Q2 real replay failed: %v", err)
	}
	correctCount := 0
	for _, claim := range correctOut.Envelope.Claims {
		if claim.FinalVerdict == ie.VerdictCorrect {
			correctCount++
		}
	}
	associationPlan, associationElapsed, associationDiag, err := sourceEvidenceAssociationAcross(
		runCtx, q1, q2, wrongOut, wrongIndex, correctOut, q2.wrongAnswer,
	)
	if err != nil {
		t.Fatalf("Q2 association failed: %v", err)
	}
	errorID := st.ErrorID(q1.scope.SessionID, 1, wrongIndex)
	proposalIndex := -1
	proposal := association.Proposal{}
	for i := range associationPlan.Proposals {
		if associationPlan.Proposals[i].ErrorID == errorID &&
			associationPlan.Proposals[i].Relation == association.Corrected &&
			associationPlan.Proposals[i].Status == "confirmed" {
			proposalIndex = i
			proposal = associationPlan.Proposals[i]
			break
		}
	}
	for index, claim := range correctOut.Envelope.Claims {
		t.Logf("R73_Q2_CLAIM run=%d index=%d verdict=%s severity=%s basis=%s reason=%s negation=%s condition_status=%s conditions=%q version_status=%s version_text=%q quantifier=%q comparison=%q subject=%q relation=%q object=%q claim=%q",
			run, index, claim.FinalVerdict, claim.Severity, claim.DecisionBasis, claim.Reason,
			claim.AtomicClaim.Negation, claim.AtomicClaim.Conditions.Status,
			strings.Join(claim.AtomicClaim.Conditions.Texts, "|"),
			claim.AtomicClaim.VersionContext.Status, claim.AtomicClaim.VersionContext.Text,
			claim.AtomicClaim.Candidates.Quantifier, claim.AtomicClaim.Comparison,
			claim.AtomicClaim.Candidates.Subject, claim.AtomicClaim.Candidates.Relation,
			claim.AtomicClaim.Candidates.Object, claim.AtomicClaim.ClaimText)
	}
	t.Logf("R73_Q2 run=%d elapsed_ms=%d claims=%d correct=%d incorrect=%d unknown=%d code_attempts=%d incremental=%d embeddings=%d milvus=%d basis_relevant=%d basis_reused=%d reuse_ratio=%.3f reused_without_search=%d association_ms=%d candidates=%d pairs=%d calls=%d model_status=%s confirmed=%t fact_index=%d diagnostics=%s",
		run, correctElapsed.Milliseconds(), len(correctOut.Envelope.Claims), correctCount,
		verdictCount(correctOut.Envelope.Claims, ie.VerdictIncorrect),
		verdictCount(correctOut.Envelope.Claims, ie.VerdictUnknown),
		correctOut.Stage53.ActualCodeRAGAttempts, correctOut.Stage53.ActualCodeLogicalRetrievals,
		correctOut.Stage53.CodeEmbeddingCalls, correctOut.Stage53.CodeMilvusSearchCalls,
		correctOut.Stage53.BasisRelevantPoints, correctOut.Stage53.CodeFinalReusedEvidenceCount,
		reuseRatio(correctOut), correctOut.Stage53.BasisReusedWithoutSearchClaims,
		associationElapsed.Milliseconds(), associationPlan.CandidateCount, associationPlan.PairCount,
		associationPlan.GenerateCalls, associationPlan.ModelStatus, proposalIndex >= 0,
		proposal.FactIndex, strings.Join(associationDiag, ";"))
	if correctCount == 0 || proposalIndex < 0 {
		t.Errorf("Q2 did not close Q1 error: correct=%d proposals=%+v", correctCount, associationPlan.Proposals)
	} else if err := assertReport73StateResolved(q1, q2, wrongOut, wrongIndex, correctOut, proposal.FactIndex, errorID); err != nil {
		t.Errorf("Q2 resolved persistence replay failed: %v", err)
	}
	if scope == "q2" {
		return
	}

	q4Out, q4Elapsed, err := q4.verify(
		runCtx, q4.wrongAnswer, fmt.Sprintf("report73-run%d-q4-actual", run),
	)
	if err != nil {
		t.Fatalf("Q4 real replay failed: %v", err)
	}
	report73Q4Targets(t, run, q4, q4Out, q4Elapsed)
}

func (h *sourceEvidenceReplayHarness) storedFactEnvelope() (fact.VerificationEnvelopeV2, error) {
	var row struct {
		Payload []byte `gorm:"column:payload_json"`
	}
	err := h.db.Raw(`
		SELECT v.payload_json
		FROM interview_assessment_runs a
		JOIN interview_verification_details v ON v.run_id = a.id
		WHERE a.report_id = ? AND a.question_index = ?
		LIMIT 1
	`, h.reportID, h.questionIndex).Scan(&row).Error
	if err != nil {
		return fact.VerificationEnvelopeV2{}, err
	}
	var wrapper struct {
		Envelope fact.VerificationEnvelopeV2 `json:"Envelope"`
	}
	if err := json.Unmarshal(row.Payload, &wrapper); err != nil {
		return fact.VerificationEnvelopeV2{}, err
	}
	if wrapper.Envelope.SchemaVersion == "" {
		return fact.VerificationEnvelopeV2{}, fmt.Errorf("stored verification detail has no Fact envelope")
	}
	return wrapper.Envelope, nil
}

func (h *sourceEvidenceReplayHarness) verifyStoredExtraction(
	ctx context.Context,
	stored fact.VerificationEnvelopeV2,
) (service.FactV2Outcome, time.Duration, error) {
	started := time.Now()
	ctx = perfdiag.WithScope(ctx, h.reportID, h.questionIndex)
	classified := fact.ClassifiedAtomicExtraction{
		Extraction:   stored.Request.Extraction,
		Requirements: stored.Request.Requirements,
	}
	stage3, err := factverification.NewStage3VerificationRAG(h.hybrid, h.snapshot)
	if err != nil {
		return service.FactV2Outcome{}, 0, err
	}
	code, err := factverification.NewCodeRAGExecutor(
		h.repository, h.repository, stage3, rag.EvidenceOptions{},
	)
	if err != nil {
		return service.FactV2Outcome{}, 0, err
	}
	semanticModel, err := chat.CreatOpenAiChatModel(ctx, h.userID)
	if err != nil {
		return service.FactV2Outcome{}, 0, err
	}
	binding := fv.TrustedProjectBinding{
		OwnerID: h.scope.UserID, ProjectID: h.basis.ProjectID, VersionID: h.basis.ProjectVersionID,
		SnapshotBuildID: string(h.basis.SnapshotBuildID), SnapshotManifestHash: string(h.basis.SnapshotManifest),
		Mode: fv.LocalProjectBindingV1,
	}
	builder := &projectFactV2Builder{
		repository: h.repository, snapshot: h.snapshot, scope: h.scope,
		binding: binding, registry: rules.NewRegistry(), code: code,
		semanticModel: semanticModel, campus: true,
	}
	input := h.input(h.wrongAnswer)
	ref := stored.InputRef
	topic := sourceEvidenceTrustedTopic(h.basis)
	bundle, err := builder.BuildStage54V2(ctx, input, classified, ref, topic)
	if err != nil {
		return service.FactV2Outcome{}, 0, err
	}
	ledger, err := fact.NewVerificationBudgetLedgerV2(ctx, input.Answer, bundle.Request)
	if err != nil {
		return service.FactV2Outcome{}, 0, err
	}
	var ruleExecutor factverification.Stage53RuleExecutor
	if bundle.Rule != nil {
		ruleExecutor, err = bundle.Rule(ledger)
		if err != nil {
			return service.FactV2Outcome{}, 0, err
		}
	}
	var publicExecutor factverification.Stage53PublicExecutor
	if bundle.Public != nil {
		publicExecutor, err = bundle.Public(ctx, ledger)
		if err != nil {
			return service.FactV2Outcome{}, 0, err
		}
	}
	result, err := factverification.RunStage54V2(ctx, ledger, factverification.Stage54V2Config{
		Stage53V2Config: factverification.Stage53V2Config{
			RequestID: bundle.RequestID, Answer: input.Answer, QuestionText: input.Question,
			Scope: p.Scope{
				UserID: ref.Owner.UserID, ReportID: ref.Owner.ReportID, SessionID: ref.Owner.SessionID,
			},
			Rule: ruleExecutor, Public: publicExecutor, Code: bundle.Code,
		},
		Semantic:         factverification.Stage54SemanticConfig{Model: semanticModel},
		BusinessContexts: bundle.BusinessContexts,
	})
	if err != nil {
		return service.FactV2Outcome{}, 0, err
	}
	return service.FactV2Outcome{
		Envelope: result.Envelope, Metrics: result.Metrics, Stage53: result.Stage53.Metrics,
	}, time.Since(started), nil
}

func assertReport73StateResolved(
	wrongHarness, currentHarness *sourceEvidenceReplayHarness,
	wrongOut service.FactV2Outcome,
	wrongIndex int,
	correctOut service.FactV2Outcome,
	correctIndex int,
	errorID string,
) error {
	legacyWrong, err := fact.ProjectLegacyV2(wrongOut.Envelope, wrongHarness.wrongAnswer)
	if err != nil {
		return err
	}
	legacyCorrect, err := fact.ProjectLegacyV2(correctOut.Envelope, currentHarness.wrongAnswer)
	if err != nil {
		return err
	}
	wrongFact := legacyWrong.Claims[wrongIndex]
	correctFact := legacyCorrect.Claims[correctIndex]
	const topicID = "report73-replay-topic"
	state, err := st.New(currentHarness.scope.SessionID, 8, 2)
	if err != nil {
		return err
	}
	state, err = st.Apply(state, st.Event{
		ID: "r73-q1-publish", SessionID: currentHarness.scope.SessionID, TopicID: topicID,
		Kind: st.QuestionPublished, QuestionIndex: 1, Strategy: strategy.NewTopic,
		Reason: "isolated Q1 publication",
	})
	if err != nil {
		return err
	}
	state, err = st.Apply(state, st.Event{
		ID: "r73-q1-discover", SessionID: currentHarness.scope.SessionID, TopicID: topicID,
		Kind: st.Discover, QuestionIndex: 1, TargetErrorID: errorID, FactIndex: wrongIndex,
		Fact: &wrongFact, Answer: wrongHarness.wrongAnswer, Reason: "verified Incorrect claim",
	})
	if err != nil {
		return err
	}
	state, err = st.Apply(state, st.Event{
		ID: "r73-q2-publish", SessionID: currentHarness.scope.SessionID, TopicID: topicID,
		Kind: st.QuestionPublished, QuestionIndex: 2, TargetErrorID: errorID,
		Strategy: strategy.Corrective, Reason: "CORRECTIVE",
	})
	if err != nil {
		return err
	}
	state, err = st.Apply(state, st.Event{
		ID: "r73-q2-corrected", SessionID: currentHarness.scope.SessionID, TopicID: topicID,
		Kind: st.Corrected, QuestionIndex: 2, TargetErrorID: errorID, FactIndex: correctIndex,
		Fact: &correctFact, Answer: currentHarness.wrongAnswer, Reason: "confirmed corrected",
	})
	if err != nil {
		return err
	}
	serialized, err := json.Marshal(state)
	if err != nil {
		return err
	}
	var restored st.State
	if err := json.Unmarshal(serialized, &restored); err != nil {
		return err
	}
	if err := restored.Validate(); err != nil {
		return err
	}
	record, ok := restored.Errors[errorID]
	if !ok || record.Status != st.Resolved {
		return fmt.Errorf("target error not resolved: %+v", restored.Errors)
	}
	subsequent, err := sourceEvidenceRoute(context.Background(), correctOut, currentHarness.input(currentHarness.wrongAnswer))
	if err != nil {
		return err
	}
	if subsequent.Strategy == strategy.Corrective {
		return fmt.Errorf("resolved error triggered CORRECTIVE again: %+v", subsequent)
	}
	return nil
}

func report73Q4Targets(
	t *testing.T,
	run int,
	h *sourceEvidenceReplayHarness,
	out service.FactV2Outcome,
	elapsed time.Duration,
) {
	t.Helper()
	claimed := 0
	maxCorrect := false
	maxHasConstructionPaths := false
	constructionCorrectWithPaths := false
	constructionReusedPaths := []string{}
	reusedIDSet := map[string]bool{}
	for _, id := range out.Stage53.CodeReusedEvidenceIDs {
		reusedIDSet[id] = true
	}
	for _, ref := range h.basis.EvidenceRefs {
		if !reusedIDSet[ref.EvidenceID] {
			continue
		}
		if strings.HasSuffix(ref.Path, "/go_agent.go") ||
			strings.HasSuffix(ref.Path, "/java_agent.go") ||
			strings.HasSuffix(ref.Path, "/record_evaluation_agent.go") {
			if !containsString(constructionReusedPaths, ref.Path) {
				constructionReusedPaths = append(constructionReusedPaths, ref.Path)
			}
		}
	}
	sort.Strings(constructionReusedPaths)
	for index, claim := range out.Envelope.Claims {
		text := claim.AtomicClaim.ClaimText
		t.Logf("R73_Q4_CLAIM run=%d index=%d verdict=%s severity=%s basis=%s reason=%s claim=%q",
			run, index, claim.FinalVerdict, claim.Severity, claim.DecisionBasis, claim.Reason, text)
		maxIterations := (strings.Contains(text, "MaxIterations") || strings.Contains(text, "迭代上限")) &&
			strings.Contains(text, "15")
		target := maxIterations ||
			strings.Contains(text, "needResumeTool") && strings.Contains(text, "GetResumeInfoTool") ||
			strings.Contains(text, "GetMianshiInfoTool")
		if !target {
			continue
		}
		claimed++
		paths := report73CitationPaths(claim)
		t.Logf("R73_Q4_TARGET run=%d index=%d verdict=%s severity=%s basis=%s reason=%s citations=%d paths=%s claim=%q",
			run, index, claim.FinalVerdict, claim.Severity, claim.DecisionBasis, claim.Reason,
			len(claim.CitationIDs), strings.Join(paths, ","), text)
		if maxIterations && claim.FinalVerdict == ie.VerdictCorrect {
			maxCorrect = true
			for _, path := range paths {
				if strings.HasSuffix(path, "/go_agent.go") || strings.HasSuffix(path, "/java_agent.go") {
					maxHasConstructionPaths = true
				}
			}
		}
		if claim.FinalVerdict == ie.VerdictCorrect {
			for _, path := range paths {
				if strings.HasSuffix(path, "/go_agent.go") || strings.HasSuffix(path, "/java_agent.go") ||
					strings.HasSuffix(path, "/record_evaluation_agent.go") {
					constructionCorrectWithPaths = true
				}
			}
		}
	}
	t.Logf("R73_Q4 run=%d elapsed_ms=%d claims=%d correct=%d incorrect=%d unknown=%d code_attempts=%d incremental=%d embeddings=%d milvus=%d basis_points=%d basis_relevant=%d basis_candidates=%d basis_reused=%d reuse_ratio=%.3f reused_without_search=%d previous_basis_reused=%d duplicate_suppressed=%d invalid_citations=%d target_claims=%d construction_reused_paths=%s construction_correct_with_paths=%t max15_correct=%t max15_paths=%t reused_evidence_ids=%s",
		run, elapsed.Milliseconds(), len(out.Envelope.Claims),
		verdictCount(out.Envelope.Claims, ie.VerdictCorrect),
		verdictCount(out.Envelope.Claims, ie.VerdictIncorrect),
		verdictCount(out.Envelope.Claims, ie.VerdictUnknown),
		out.Stage53.ActualCodeRAGAttempts, out.Stage53.ActualCodeLogicalRetrievals,
		out.Stage53.CodeEmbeddingCalls, out.Stage53.CodeMilvusSearchCalls,
		out.Stage53.BasisAssessmentPoints, out.Stage53.BasisRelevantPoints,
		out.Stage53.BasisEvidenceCandidates, out.Stage53.CodeFinalReusedEvidenceCount,
		reuseRatio(out), out.Stage53.BasisReusedWithoutSearchClaims,
		out.Stage53.PreviousBasisReuseCount, out.Stage53.DuplicateEvidenceItems,
		out.Metrics.InvalidCitations, claimed, strings.Join(constructionReusedPaths, ","),
		constructionCorrectWithPaths, maxCorrect, maxHasConstructionPaths,
		strings.Join(out.Stage53.CodeReusedEvidenceIDs, ","))
	reasons := report73UnknownReasons(out.Envelope.Claims)
	if len(reasons) > 0 {
		t.Logf("R73_Q4_UNRESOLVED run=%d reasons=%s", run, reasons)
	}
	if claimed == 0 || out.Stage53.CodeFinalReusedEvidenceCount == 0 ||
		out.Stage53.BasisRelevantPoints == 0 {
		t.Errorf("Q4 did not reuse relevant Basis evidence: targets=%d reused=%d relevant=%d invalid=%d",
			claimed, out.Stage53.CodeFinalReusedEvidenceCount,
			out.Stage53.BasisRelevantPoints, out.Metrics.InvalidCitations)
	}
	if len(constructionReusedPaths) == 0 {
		t.Errorf("Q4 no Agent construction source file was reused from Question Basis: reused=%v",
			out.Stage53.CodeReusedEvidenceIDs)
	}
}

func report73CitationPaths(claim fact.ClaimVerificationV2) []string {
	paths := []string{}
	if claim.Semantic == nil {
		return paths
	}
	for _, domain := range claim.Semantic.DomainResults {
		for _, citation := range domain.Citations {
			if citation.Path != "" && !containsString(paths, citation.Path) {
				paths = append(paths, citation.Path)
			}
		}
	}
	sort.Strings(paths)
	return paths
}

func report73UnknownReasons(claims []fact.ClaimVerificationV2) string {
	counts := map[string]int{}
	for _, claim := range claims {
		if claim.FinalVerdict != ie.VerdictUnknown {
			continue
		}
		reason := strings.TrimSpace(claim.Reason)
		if reason == "" {
			reason = "unspecified"
		}
		counts[reason]++
	}
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%s:%d", key, counts[key]))
	}
	return strings.Join(parts, ",")
}

func verdictCount(claims []fact.ClaimVerificationV2, verdict ie.Verdict) int {
	count := 0
	for _, claim := range claims {
		if claim.FinalVerdict == verdict {
			count++
		}
	}
	return count
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func report73FactIndex(index *int) string {
	if index == nil {
		return "nil"
	}
	return strconv.Itoa(*index)
}

func reuseRatio(out service.FactV2Outcome) float64 {
	if out.Stage53.FinalEvidenceCount == 0 {
		return 0
	}
	return float64(out.Stage53.ReusedEvidenceCount) / float64(out.Stage53.FinalEvidenceCount)
}
