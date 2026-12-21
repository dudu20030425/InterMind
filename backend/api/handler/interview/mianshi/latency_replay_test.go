package mianshi

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/quality"
	"ai-eino-interview-agent/chatApp/chat"
	"ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/internal/config"
	interviewplanDomain "ai-eino-interview-agent/internal/domain/interviewplan"
	projectDomain "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/infrastructure/localembedding"
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
	dbmodel "ai-eino-interview-agent/internal/model"
	"ai-eino-interview-agent/internal/perfdiag"
	projectrepo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"

	"github.com/joho/godotenv"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// TestLatencyIsolatedReportReplay is a gated, read-only diagnostic entry. It
// never creates an interview, commits an assessment, or writes formal scores.
// Output contains only IDs, durations, counts, stable codes and byte lengths.
func TestLatencyIsolatedReportReplay(t *testing.T) {
	if os.Getenv("LATENCY_REPLAY") != "1" {
		t.Skip("set LATENCY_REPLAY=1 to run the isolated read-only replay")
	}
	configPath := strings.TrimSpace(os.Getenv("LATENCY_CONFIG"))
	secretsPath := strings.TrimSpace(os.Getenv("LATENCY_SECRETS"))
	if configPath == "" {
		t.Fatal("replay setup failed: missing config path")
	}
	reportID := uint64(71)
	if raw := strings.TrimSpace(os.Getenv("LATENCY_REPORT_ID")); raw != "" {
		parsed, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || parsed == 0 {
			t.Fatal("replay setup failed: invalid report id")
		}
		reportID = parsed
	}
	phase := strings.ToLower(strings.TrimSpace(os.Getenv("LATENCY_REPLAY_PHASE")))
	if phase == "" {
		phase = "all"
	}

	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		t.Fatal("replay setup failed: config load")
	}
	_ = godotenv.Load(filepath.Join(filepath.Dir(configPath), ".env"))
	cfg.ExpandEnv()
	db, err := gorm.Open(mysql.Open(cfg.Database.DSN), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal("replay setup failed: database open")
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal("replay setup failed: database handle")
	}
	defer sqlDB.Close()
	dbmodel.SetDBGetter(func() *gorm.DB { return db })

	var record struct {
		UserID     uint
		Domain     string
		Difficulty string
	}
	if err := db.Table("interview_record").
		Select("user_id, domain, difficulty").
		Where("id = ?", reportID).
		Take(&record).Error; err != nil || record.UserID == 0 {
		t.Fatal("replay setup failed: interview record")
	}
	var dialogue struct {
		ID       uint64
		Question string
		Answer   string
	}
	if err := db.Table("interview_dialogues").
		Select("id, question, answer").
		Where("report_id = ? AND question_index = 1", reportID).
		Take(&dialogue).Error; err != nil || dialogue.ID == 0 {
		t.Fatal("replay setup failed: first dialogue")
	}
	var session struct {
		SessionID string `gorm:"column:session_id"`
	}
	if err := db.Table("interview_state_sessions").
		Select("session_id").
		Where("report_id = ?", reportID).
		Take(&session).Error; err != nil || strings.TrimSpace(session.SessionID) == "" {
		t.Fatal("replay setup failed: session")
	}

	repository, err := projectrepo.New(db)
	if err != nil {
		t.Fatal("replay setup failed: project repository")
	}
	scope := ip.Scope{
		UserID: uint64(record.UserID), ReportID: reportID, SessionID: session.SessionID,
	}
	basis, err := repository.GetQuestionBasis(context.Background(), scope, 1)
	if err != nil {
		t.Fatal("replay setup failed: question basis")
	}
	input := ie.AssessmentInput{
		QuestionIndex: 1,
		Question:      dialogue.Question,
		Answer:        dialogue.Answer,
		Domain:        record.Domain,
		Difficulty:    record.Difficulty,
		History:       []ie.DialogueTurn{},
	}
	if basis.QuestionText != input.Question {
		t.Fatal("replay setup failed: basis question mismatch")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	scoped := perfdiag.WithScope(ctx, reportID, 1)
	if phase == "quality" || phase == "all" {
		runQualityReplay(t, scoped, reportID, uint(record.UserID), input, basis.ChecklistBasis())
	}
	if phase == "fact" || phase == "all" {
		runFactReplay(t, scoped, *cfg, secretsPath, db, uint(record.UserID), scope, dialogue.ID, basis, input)
	}
}

func runQualityReplay(
	t *testing.T,
	ctx context.Context,
	reportID uint64,
	userID uint,
	input ie.AssessmentInput,
	basis ie.ChecklistBasis,
) {
	started := time.Now()
	model, err := chat.CreatOpenAiChatModel(ctx, userID)
	if err != nil {
		t.Logf("QUALITY_REPLAY report_id=%d status=setup_failed code=quality_model_setup elapsed_ms=%d", reportID, time.Since(started).Milliseconds())
		return
	}
	service, err := quality.NewService(ctx, model)
	if err != nil {
		t.Logf("QUALITY_REPLAY report_id=%d status=setup_failed code=quality_service_setup elapsed_ms=%d", reportID, time.Since(started).Milliseconds())
		return
	}
	result, err := service.EvaluateQualityWithChecklist(ctx, input, basis)
	code := perfdiag.ErrorCode(ctx, err, "quality_replay_failed")
	status := "succeeded"
	if err != nil {
		status = "failed"
	}
	t.Logf("QUALITY_REPLAY report_id=%d status=%s code=%s elapsed_ms=%d checklist_items=%d expected_points=%d",
		reportID, status, code, time.Since(started).Milliseconds(), len(result.Checklist), len(basis.Points))
}

func runFactReplay(
	t *testing.T,
	ctx context.Context,
	cfg config.Config,
	secretsPath string,
	db *gorm.DB,
	userID uint,
	scope ip.Scope,
	dialogueID uint64,
	basis interviewplanDomain.QuestionBasis,
	input ie.AssessmentInput,
) {
	started := time.Now()
	if strings.TrimSpace(secretsPath) == "" {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=setup_failed code=missing_secrets_path elapsed_ms=%d", scope.ReportID, time.Since(started).Milliseconds())
		return
	}
	set := cfg.Optimization02.Local
	if set == nil || !cfg.Optimization02.Enabled {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=setup_failed code=optimization02_disabled elapsed_ms=%d", scope.ReportID, time.Since(started).Milliseconds())
		return
	}
	milvusPassword, err := readLatencyMilvusPassword(secretsPath)
	if err != nil {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=setup_failed code=secrets_load_failed elapsed_ms=%d", scope.ReportID, time.Since(started).Milliseconds())
		return
	}
	if db == nil {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=setup_failed code=database_not_set elapsed_ms=%d", scope.ReportID, time.Since(started).Milliseconds())
		return
	}
	repository, err := projectrepo.New(db)
	if err != nil {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=setup_failed code=project_repository_failed elapsed_ms=%d", scope.ReportID, time.Since(started).Milliseconds())
		return
	}
	registration := privateindex.Registration{
		Target: projectDomain.IndexTarget{Name: set.Target},
		Embedding: projectDomain.EmbeddingSpec{
			Adapter: localembedding.Adapter, Model: set.Model, Revision: set.Digest,
			InputPolicy: "raw-input-v1", Dimension: set.Dimension, MaxInputBytes: set.MaxInputBytes,
			MaxBatchItems: set.BatchSize, MaxBatchBytes: set.MaxBatchBytes, External: true,
		},
		Database: set.MilvusDB, Collection: set.Collection,
	}
	index, err := privateindex.OpenLocalProduction(ctx, registration, privateindex.LocalConnection{
		Address: set.MilvusAddress, Username: set.MilvusUser,
		Password: milvusPassword, Timeout: perfdiag.MilvusOperationTimeout,
	}, set.BatchSize)
	if err != nil {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=setup_failed code=private_index_open_failed elapsed_ms=%d", scope.ReportID, time.Since(started).Milliseconds())
		return
	}
	defer index.Close()
	embedding, err := localembedding.Open(ctx, set.OllamaAddress, registration.Embedding, perfdiag.OllamaTimeout)
	if err != nil {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=setup_failed code=local_embedding_open_failed elapsed_ms=%d", scope.ReportID, time.Since(started).Milliseconds())
		return
	}
	boundary, err := rag.NewLocalProductionBoundary(repository, scope.UserID, index)
	if err != nil {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=setup_failed code=production_boundary_failed elapsed_ms=%d", scope.ReportID, time.Since(started).Milliseconds())
		return
	}
	binding := factverification.TrustedProjectBinding{
		OwnerID: scope.UserID, ProjectID: basis.ProjectID, VersionID: basis.ProjectVersionID,
		SnapshotBuildID: string(basis.SnapshotBuildID), SnapshotManifestHash: string(basis.SnapshotManifest),
		Mode: factverification.LocalProjectBindingV1,
	}
	snapshot, err := boundary.PrepareProduction(ctx, binding.ProjectID, binding.VersionID)
	if err != nil {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=setup_failed code=fixed_version_prepare_failed elapsed_ms=%d", scope.ReportID, time.Since(started).Milliseconds())
		return
	}
	queryBytes := embedding.Spec().MaxInputBytes
	if queryBytes > 4096 {
		queryBytes = 4096
	}
	queryEmbedding, err := rag.NewLocalQueryEmbedding(boundary, embedding, queryBytes, 0, "", nil)
	if err != nil {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=setup_failed code=query_embedding_failed elapsed_ms=%d", scope.ReportID, time.Since(started).Milliseconds())
		return
	}
	adapter, err := rag.NewLocalProductionAdapter(boundary, perfdiag.RetrievalTimeout)
	if err != nil {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=setup_failed code=vector_adapter_failed elapsed_ms=%d", scope.ReportID, time.Since(started).Milliseconds())
		return
	}
	vectorRetriever, err := rag.NewVectorRetriever(queryEmbedding, adapter, perfdiag.RetrievalTimeout)
	if err != nil {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=setup_failed code=vector_retriever_failed elapsed_ms=%d", scope.ReportID, time.Since(started).Milliseconds())
		return
	}
	keywordRetriever, err := rag.NewKeywordRetriever(boundary, perfdiag.RetrievalTimeout)
	if err != nil {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=setup_failed code=keyword_retriever_failed elapsed_ms=%d", scope.ReportID, time.Since(started).Milliseconds())
		return
	}
	symbolRetriever, err := rag.NewSymbolRetriever(boundary, perfdiag.RetrievalTimeout)
	if err != nil {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=setup_failed code=symbol_retriever_failed elapsed_ms=%d", scope.ReportID, time.Since(started).Milliseconds())
		return
	}
	hybrid, err := rag.NewHybridRetriever(vectorRetriever, keywordRetriever, symbolRetriever, perfdiag.RetrievalTimeout)
	if err != nil {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=setup_failed code=hybrid_retriever_failed elapsed_ms=%d", scope.ReportID, time.Since(started).Milliseconds())
		return
	}

	atomicModel, err := chat.CreatOpenAiChatModel(ctx, userID)
	if err != nil {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=setup_failed code=atomic_model_setup elapsed_ms=%d", scope.ReportID, time.Since(started).Milliseconds())
		return
	}
	semanticModel, err := chat.CreatOpenAiChatModel(ctx, userID)
	if err != nil {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=setup_failed code=semantic_model_setup elapsed_ms=%d", scope.ReportID, time.Since(started).Milliseconds())
		return
	}
	verifier, err := newProjectStage5FactV2Verifier(ctx, ProjectOptimizationDependencies{
		ProjectRepository: repository,
		Snapshot:          snapshot,
		Hybrid:            hybrid,
		AtomicModel:       atomicModel,
		SemanticModel:     semanticModel,
	}, scope, binding, true)
	if err != nil {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=setup_failed code=fact_verifier_setup elapsed_ms=%d", scope.ReportID, time.Since(started).Milliseconds())
		return
	}
	answerHash, err := factverification.AnswerHash(input.Answer)
	if err != nil {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=setup_failed code=answer_hash_failed elapsed_ms=%d", scope.ReportID, time.Since(started).Milliseconds())
		return
	}
	ref := factverification.InputRef{
		Owner: factverification.OwnerScope{
			UserID: scope.UserID, ReportID: scope.ReportID, SessionID: scope.SessionID,
		},
		AttemptID: "latency-replay-readonly", QuestionIndex: 1, DialogueID: dialogueID, AnswerHash: answerHash,
	}
	variant := factverification.TrustedText{Status: factverification.Unconfirmed}
	if basis.QuestionPlan.TargetName == "标准Attention" {
		variant = factverification.TrustedText{Status: factverification.Confirmed, Text: "标准Attention"}
	}
	topic := factverification.TrustedTopicContext{
		SnapshotID: "owned-question-plan/v1", SourceRef: "owned-question-basis",
		Topic:   factverification.TrustedText{Status: factverification.Confirmed, Text: basis.QuestionPlan.TargetName},
		Variant: variant, Version: factverification.TrustedText{Status: factverification.Unconfirmed},
		Prerequisites: factverification.TrustedPrerequisites{Status: factverification.Unconfirmed, Texts: []string{}},
	}
	out, err := verifier.VerifyV2(ctx, input, ref, topic)
	code := perfdiag.ErrorCode(ctx, err, "fact_verify_replay_failed")
	if err != nil {
		t.Logf("FACT_VERIFY_REPLAY report_id=%d status=failed code=%s elapsed_ms=%d claims=%d valid_citations=%d invalid_citations=%d code_rag_calls=%d",
			scope.ReportID, code, time.Since(started).Milliseconds(), len(out.Envelope.Claims),
			out.Metrics.ValidCitations, out.Metrics.InvalidCitations, out.Stage53.ActualCodeRAGAttempts)
		return
	}
	verdicts := map[ie.Verdict]int{}
	finalizations := map[factverification.FinalizationStatus]int{}
	scopes := map[factverification.ClaimScope]int{}
	citedClaims := 0
	totalCitations := 0
	for i := range out.Envelope.Claims {
		claim := out.Envelope.Claims[i]
		verdicts[claim.FinalVerdict]++
		finalizations[claim.FinalizationStatus]++
		scopeName := "unknown"
		if i < len(out.Envelope.Requirements.Requirements) {
			scopeName = string(out.Envelope.Requirements.Requirements[i].Scope)
		}
		methodSummary := make([]string, 0, len(claim.MethodResults))
		for _, method := range claim.MethodResults {
			methodSummary = append(methodSummary, fmt.Sprintf("%s/%s/%s/%s/%s/c%d",
				method.Method, method.Domain, method.ExecutionStatus, method.Relation,
				method.Coverage, len(method.CitationIDs)))
		}
		semanticSummary := "none"
		if claim.Semantic != nil {
			domainSummary := make([]string, 0, len(claim.Semantic.DomainResults))
			for _, domain := range claim.Semantic.DomainResults {
				domainSummary = append(domainSummary, fmt.Sprintf("%s/%s/%s/c%d",
					domain.Domain, domain.Relation, domain.Coverage, len(domain.Citations)))
			}
			semanticSummary = fmt.Sprintf("%s[%s]", claim.Semantic.OverallRelation, strings.Join(domainSummary, ";"))
		}
		routeDisposition, routeReason, routeClarification, riskFlags := "", "", "", ""
		if i < len(out.Envelope.Plan.Claims) {
			route := out.Envelope.Plan.Claims[i]
			routeDisposition = string(route.Disposition)
			routeReason = string(route.Reason)
			routeClarification = string(route.Clarification)
			for _, flag := range route.Risk.Flags {
				if riskFlags != "" {
					riskFlags += ","
				}
				riskFlags += string(flag)
			}
		}
		t.Logf("FACT_CLAIM_REPLAY report_id=%d index=%d scope=%s verdict=%s finalization=%s route=%s/%s/%s risk_flags=%s decision_basis=%s methods=[%s] semantic=%s citations=%d operational_errors=%s",
			scope.ReportID, i, scopeName, claim.FinalVerdict, claim.FinalizationStatus,
			routeDisposition, routeReason, routeClarification, riskFlags,
			claim.DecisionBasis, strings.Join(methodSummary, ";"), semanticSummary,
			len(claim.CitationIDs), strings.Join(claim.OperationalErrors, ","))
		if len(claim.CitationIDs) > 0 {
			citedClaims++
			totalCitations += len(claim.CitationIDs)
		}
	}
	for i := range out.Envelope.Requirements.Requirements {
		scopes[out.Envelope.Requirements.Requirements[i].Scope]++
	}
	t.Logf("FACT_VERIFY_REPLAY report_id=%d status=succeeded elapsed_ms=%d claims=%d verdict_correct=%d verdict_incorrect=%d verdict_unknown=%d cited_claims=%d citations=%d scope_public=%d scope_private=%d scope_mixed=%d scope_non_assertion=%d scope_not_applicable=%d scope_unknown=%d finalized=%d deferred=%d planned_skip=%d failed=%d rule_calls=%d code_rag_calls=%d code_logical_retrievals=%d basis_reads=%d publication_checks=%d code_source_readbacks=%d code_embedding_calls=%d code_search_calls=%d evidence_generate_calls=%d valid_citations=%d invalid_citations=%d",
		scope.ReportID, time.Since(started).Milliseconds(), len(out.Envelope.Claims),
		verdicts[ie.VerdictCorrect], verdicts[ie.VerdictIncorrect], verdicts[ie.VerdictUnknown],
		citedClaims, totalCitations,
		scopes[factverification.ClaimScopePublic], scopes[factverification.ClaimScopePrivate],
		scopes[factverification.ClaimScopeMixed], scopes[factverification.ClaimScopeNonAssertion],
		scopes[factverification.ClaimScopeNotApplicable], scopes[factverification.ClaimScopeUnknown],
		finalizations[factverification.Finalized], finalizations[factverification.DeferredBudget],
		finalizations[factverification.PlannedSkip], finalizations[factverification.FinalizationFailed],
		out.Stage53.ActualRuleAttempts, out.Stage53.ActualCodeRAGAttempts,
		out.Stage53.ActualCodeLogicalRetrievals, out.Stage53.QuestionBasisReadCalls,
		out.Stage53.PublicationCheckCalls, out.Stage53.CodeSourceReadbackCalls,
		out.Stage53.CodeEmbeddingCalls, out.Stage53.CodeMilvusSearchCalls,
		out.Metrics.ActualEvidenceGenerate, out.Metrics.ValidCitations, out.Metrics.InvalidCitations)
}

func readLatencyMilvusPassword(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var secrets struct {
		MilvusAppPassword string `json:"milvus_app_password"`
	}
	if err := json.Unmarshal(raw, &secrets); err != nil {
		return "", err
	}
	return secrets.MilvusAppPassword, nil
}
