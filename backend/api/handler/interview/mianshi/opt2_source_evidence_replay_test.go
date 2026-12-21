package mianshi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	verifier "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	"ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/fact/association"
	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/chat"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	st "ai-eino-interview-agent/chatApp/contract/interviewstate"
	"ai-eino-interview-agent/internal/config"
	interviewplanDomain "ai-eino-interview-agent/internal/domain/interviewplan"
	projectDomain "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/infrastructure/localembedding"
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
	dbmodel "ai-eino-interview-agent/internal/model"
	"ai-eino-interview-agent/internal/perfdiag"
	projectrepo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
	service "ai-eino-interview-agent/internal/service/interviewpersistence"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/joho/godotenv"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const opt2ReplayCorrectAnswer = "ImportText 会直接拒绝空字符串，但不能覆盖仅由空白字符组成的文本。"

type sourceEvidenceReplayHarness struct {
	cfg           *config.Config
	db            *gorm.DB
	sqlDB         *sql.DB
	repository    *projectrepo.MySQL
	snapshot      rag.Snapshot
	hybrid        *rag.HybridRetriever
	scope         p.Scope
	userID        uint
	dialogueID    uint64
	reportID      uint64
	questionIndex int32
	question      string
	wrongAnswer   string
	basis         interviewplanDomain.QuestionBasis
	domain        string
	difficulty    string
	closeIndex    func() error
}

func newSourceEvidenceReplayHarness(t *testing.T) *sourceEvidenceReplayHarness {
	t.Helper()
	if os.Getenv("OPT2_SOURCE_REPLAY") != "1" {
		t.Skip("set OPT2_SOURCE_REPLAY=1 to run the real-model read-only replay")
	}
	reportID := uint64(72)
	if raw := strings.TrimSpace(os.Getenv("LATENCY_REPORT_ID")); raw != "" {
		parsed, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || parsed == 0 {
			t.Fatal("replay setup failed: invalid report id")
		}
		reportID = parsed
	}
	return newSourceEvidenceReplayHarnessForQuestion(t, reportID, 1)
}

func newSourceEvidenceReplayHarnessForQuestion(
	t *testing.T,
	reportID uint64,
	questionIndex int32,
) *sourceEvidenceReplayHarness {
	t.Helper()
	configPath := strings.TrimSpace(os.Getenv("LATENCY_CONFIG"))
	secretsPath := strings.TrimSpace(os.Getenv("LATENCY_SECRETS"))
	if configPath == "" || secretsPath == "" {
		t.Fatal("replay setup failed: LATENCY_CONFIG and LATENCY_SECRETS are required")
	}
	if reportID == 0 || questionIndex <= 0 {
		t.Fatal("replay setup failed: invalid report or question index")
	}
	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		t.Fatalf("replay setup failed: config load: %v", err)
	}
	_ = godotenv.Load(filepath.Join(filepath.Dir(configPath), ".env"))
	cfg.ExpandEnv()
	db, err := gorm.Open(mysql.Open(cfg.Database.DSN), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("replay setup failed: database open: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("replay setup failed: database handle: %v", err)
	}
	dbmodel.SetDBGetter(func() *gorm.DB { return db })

	var record struct {
		UserID     uint
		Domain     string
		Difficulty string
	}
	if err := db.Table("interview_record").Select("user_id, domain, difficulty").
		Where("id = ?", reportID).Take(&record).Error; err != nil || record.UserID == 0 {
		sqlDB.Close()
		t.Fatal("replay setup failed: interview record")
	}
	var dialogue struct {
		ID       uint64
		Question string
		Answer   string
	}
	if err := db.Table("interview_dialogues").Select("id, question, answer").
		Where("report_id = ? AND question_index = ?", reportID, questionIndex).
		Order("display_order ASC, id ASC").Take(&dialogue).Error; err != nil || dialogue.ID == 0 {
		sqlDB.Close()
		t.Fatalf("replay setup failed: saved report %d Q%d dialogue", reportID, questionIndex)
	}
	var session struct {
		SessionID string `gorm:"column:session_id"`
	}
	if err := db.Table("interview_state_sessions").Select("session_id").
		Where("report_id = ?", reportID).Take(&session).Error; err != nil || strings.TrimSpace(session.SessionID) == "" {
		sqlDB.Close()
		t.Fatal("replay setup failed: session")
	}
	repository, err := projectrepo.New(db)
	if err != nil {
		sqlDB.Close()
		t.Fatalf("replay setup failed: project repository: %v", err)
	}
	scope := p.Scope{UserID: uint64(record.UserID), ReportID: reportID, SessionID: session.SessionID}
	basis, err := repository.GetQuestionBasis(context.Background(), scope, questionIndex)
	if err != nil {
		sqlDB.Close()
		t.Fatalf("replay setup failed: question basis: %v", err)
	}
	if basis.QuestionText != dialogue.Question {
		sqlDB.Close()
		t.Fatal("replay setup failed: saved question and Question Basis differ")
	}
	milvusPassword, err := readLatencyMilvusPassword(secretsPath)
	if err != nil {
		sqlDB.Close()
		t.Fatalf("replay setup failed: secrets: %v", err)
	}
	set := cfg.Optimization02.Local
	if set == nil || !cfg.Optimization02.Enabled {
		sqlDB.Close()
		t.Fatal("replay setup failed: optimization02 disabled")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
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
		sqlDB.Close()
		t.Fatalf("replay setup failed: private index: %v", err)
	}
	embedding, err := localembedding.Open(ctx, set.OllamaAddress, registration.Embedding, perfdiag.OllamaTimeout)
	if err != nil {
		index.Close()
		sqlDB.Close()
		t.Fatalf("replay setup failed: embedding: %v", err)
	}
	boundary, err := rag.NewLocalProductionBoundary(repository, scope.UserID, index)
	if err != nil {
		index.Close()
		sqlDB.Close()
		t.Fatalf("replay setup failed: production boundary: %v", err)
	}
	binding := fv.TrustedProjectBinding{
		OwnerID: scope.UserID, ProjectID: basis.ProjectID, VersionID: basis.ProjectVersionID,
		SnapshotBuildID: string(basis.SnapshotBuildID), SnapshotManifestHash: string(basis.SnapshotManifest),
		Mode: fv.LocalProjectBindingV1,
	}
	snapshot, err := boundary.PrepareProduction(ctx, binding.ProjectID, binding.VersionID)
	if err != nil {
		index.Close()
		sqlDB.Close()
		t.Fatalf("replay setup failed: prepare fixed version: %v", err)
	}
	queryBytes := embedding.Spec().MaxInputBytes
	if queryBytes > 4096 {
		queryBytes = 4096
	}
	queryEmbedding, err := rag.NewLocalQueryEmbedding(boundary, embedding, queryBytes, 0, "", nil)
	if err != nil {
		index.Close()
		sqlDB.Close()
		t.Fatalf("replay setup failed: query embedding: %v", err)
	}
	adapter, err := rag.NewLocalProductionAdapter(boundary, perfdiag.RetrievalTimeout)
	if err != nil {
		index.Close()
		sqlDB.Close()
		t.Fatalf("replay setup failed: production adapter: %v", err)
	}
	vectorRetriever, err := rag.NewVectorRetriever(queryEmbedding, adapter, perfdiag.RetrievalTimeout)
	if err != nil {
		index.Close()
		sqlDB.Close()
		t.Fatalf("replay setup failed: vector retriever: %v", err)
	}
	keywordRetriever, err := rag.NewKeywordRetriever(boundary, perfdiag.RetrievalTimeout)
	if err != nil {
		index.Close()
		sqlDB.Close()
		t.Fatalf("replay setup failed: keyword retriever: %v", err)
	}
	symbolRetriever, err := rag.NewSymbolRetriever(boundary, perfdiag.RetrievalTimeout)
	if err != nil {
		index.Close()
		sqlDB.Close()
		t.Fatalf("replay setup failed: symbol retriever: %v", err)
	}
	hybrid, err := rag.NewHybridRetriever(vectorRetriever, keywordRetriever, symbolRetriever, perfdiag.RetrievalTimeout)
	if err != nil {
		index.Close()
		sqlDB.Close()
		t.Fatalf("replay setup failed: hybrid retriever: %v", err)
	}
	return &sourceEvidenceReplayHarness{
		cfg: cfg, db: db, sqlDB: sqlDB, repository: repository, snapshot: snapshot,
		hybrid: hybrid, scope: scope, userID: record.UserID, dialogueID: dialogue.ID,
		reportID: reportID, question: dialogue.Question, wrongAnswer: dialogue.Answer,
		questionIndex: questionIndex,
		basis:         basis, domain: record.Domain, difficulty: record.Difficulty,
		closeIndex: index.Close,
	}
}

func (h *sourceEvidenceReplayHarness) Close() {
	if h.closeIndex != nil {
		_ = h.closeIndex()
	}
	if h.sqlDB != nil {
		_ = h.sqlDB.Close()
	}
}

func (h *sourceEvidenceReplayHarness) input(answer string) ie.AssessmentInput {
	return ie.AssessmentInput{
		QuestionIndex: h.questionIndex, Question: h.question, Answer: answer,
		Domain: h.domain, Difficulty: h.difficulty, History: []ie.DialogueTurn{},
	}
}

func (h *sourceEvidenceReplayHarness) verify(
	ctx context.Context,
	answer, attemptID string,
) (service.FactV2Outcome, time.Duration, error) {
	started := time.Now()
	ctx = perfdiag.WithScope(ctx, h.reportID, h.questionIndex)
	input := h.input(answer)
	atomicModel, err := chat.CreatOpenAiChatModel(ctx, h.userID)
	if err != nil {
		return service.FactV2Outcome{}, 0, fmt.Errorf("atomic model setup: %w", err)
	}
	semanticModel, err := chat.CreatOpenAiChatModel(ctx, h.userID)
	if err != nil {
		return service.FactV2Outcome{}, 0, fmt.Errorf("semantic model setup: %w", err)
	}
	verifier, err := newProjectStage5FactV2Verifier(ctx, ProjectOptimizationDependencies{
		ProjectRepository: h.repository, Snapshot: h.snapshot, Hybrid: h.hybrid,
		AtomicModel: atomicModel, SemanticModel: semanticModel,
	}, h.scope, fv.TrustedProjectBinding{
		OwnerID: h.scope.UserID, ProjectID: h.basis.ProjectID, VersionID: h.basis.ProjectVersionID,
		SnapshotBuildID: string(h.basis.SnapshotBuildID), SnapshotManifestHash: string(h.basis.SnapshotManifest),
		Mode: fv.LocalProjectBindingV1,
	}, true)
	if err != nil {
		return service.FactV2Outcome{}, 0, fmt.Errorf("fact verifier setup: %w", err)
	}
	answerHash, err := fv.AnswerHash(answer)
	if err != nil {
		return service.FactV2Outcome{}, 0, fmt.Errorf("answer hash: %w", err)
	}
	ref := fv.InputRef{
		Owner: fv.OwnerScope{
			UserID: h.scope.UserID, ReportID: h.scope.ReportID, SessionID: h.scope.SessionID,
		},
		AttemptID: attemptID, QuestionIndex: h.questionIndex, DialogueID: h.dialogueID, AnswerHash: answerHash,
	}
	out, err := verifier.VerifyV2(ctx, input, ref, sourceEvidenceTrustedTopic(h.basis))
	return out, time.Since(started), err
}

func sourceEvidenceTrustedTopic(basis interviewplanDomain.QuestionBasis) fv.TrustedTopicContext {
	variant := fv.TrustedText{Status: fv.Unconfirmed}
	if basis.QuestionPlan.TargetName == "标准Attention" {
		variant = fv.TrustedText{Status: fv.Confirmed, Text: "标准Attention"}
	}
	return fv.TrustedTopicContext{
		SnapshotID: "owned-question-plan/v1", SourceRef: "owned-question-basis",
		Topic:   fv.TrustedText{Status: fv.Confirmed, Text: basis.QuestionPlan.TargetName},
		Variant: variant, Version: fv.TrustedText{Status: fv.Unconfirmed},
		Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}},
	}
}

func sourceEvidenceClaimIndex(claims []fact.ClaimVerificationV2, contains ...string) int {
	for i := range claims {
		text := claims[i].AtomicClaim.ClaimText
		matched := true
		for _, term := range contains {
			if !strings.Contains(text, term) {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

func sourceEvidenceWrongClaimIndex(claims []fact.ClaimVerificationV2) int {
	for i := range claims {
		text := claims[i].AtomicClaim.ClaimText
		if strings.Contains(text, "ImportText") && strings.Contains(text, "空") &&
			strings.Contains(text, "不") && strings.Contains(text, "拒绝") {
			return i
		}
	}
	return -1
}

func sourceEvidenceCorrectClaimIndex(claims []fact.ClaimVerificationV2) int {
	for i := range claims {
		text := claims[i].AtomicClaim.ClaimText
		if strings.Contains(text, "ImportText") && strings.Contains(text, "空") &&
			strings.Contains(text, "拒绝") &&
			!strings.Contains(text, "不拒绝") &&
			!strings.Contains(text, "不在入口拒绝") &&
			!strings.Contains(text, "不会在入口拒绝") {
			return i
		}
	}
	return sourceEvidenceClaimIndex(claims, "ImportText", "空")
}

func sourceEvidenceRoute(
	ctx context.Context,
	out service.FactV2Outcome,
	input ie.AssessmentInput,
) (strategy.Decision, error) {
	legacy, err := fact.ProjectLegacyV2(out.Envelope, input.Answer)
	if err != nil {
		return strategy.Decision{}, err
	}
	quality := &ie.QualityAssessment{
		Completeness: ie.QualitySufficient, Depth: ie.QualitySufficient,
		Reasoning: ie.QualitySufficient, Engineering: ie.QualitySufficient,
		Innovation: ie.QualitySufficient, Strengths: []string{},
		Deficiencies: []string{}, FollowUpTopics: []string{},
	}
	signals := make([]strategy.FactRoutingSignal, len(out.Envelope.Claims))
	for i, claim := range out.Envelope.Claims {
		signals[i] = strategy.FactRoutingSignal{
			FinalizationStatus: string(claim.FinalizationStatus),
			DecisionBasis:      claim.DecisionBasis, ReasonCode: claim.Reason,
		}
	}
	return strategy.Route(ctx, strategy.Request{
		Input: input,
		Assessment: feedback.ParallelAssessment{
			QuestionIndex: input.QuestionIndex,
			Quality:       feedback.RoleResult[ie.QualityAssessment]{Status: feedback.Succeeded, Value: quality},
			Fact:          feedback.RoleResult[ie.FactAssessment]{Status: feedback.Succeeded, Value: legacy},
		},
		Budget:      strategy.Budget{RemainingQuestions: 19, MaxFollowUps: 2},
		FactRouting: signals,
	})
}

type replayAssociationModel struct {
	model.ToolCallingChatModel
	summary *[]string
}

func (m *replayAssociationModel) Generate(
	ctx context.Context,
	messages []*schema.Message,
	opts ...model.Option,
) (*schema.Message, error) {
	response, err := m.ToolCallingChatModel.Generate(ctx, messages, opts...)
	if err != nil {
		*m.summary = append(*m.summary, "model_error")
		return response, err
	}
	var input struct {
		Pairs []struct {
			ClaimID  string `json:"claim_id"`
			ErrorID  string `json:"error_id"`
			OldQuote string `json:"old_quote"`
		} `json:"pairs"`
	}
	if len(messages) < 2 || json.Unmarshal([]byte(messages[1].Content), &input) != nil {
		*m.summary = append(*m.summary, "input_decode_error")
		return response, err
	}
	draft, decodeErr := verifier.DecodeAssociation(response.Content)
	if decodeErr != nil {
		*m.summary = append(*m.summary, "output_decode_error")
		return response, err
	}
	for _, row := range draft.Results {
		oldQuote := ""
		for _, pair := range input.Pairs {
			if pair.ClaimID == row.ClaimID && pair.ErrorID == row.ErrorID {
				oldQuote = pair.OldQuote
				break
			}
		}
		coveredFull := false
		for _, covered := range row.Covered {
			if oldQuote != "" && covered == oldQuote {
				coveredFull = true
				break
			}
		}
		*m.summary = append(*m.summary, fmt.Sprintf(
			"relation=%s covered=%d missing=%d old_quote_full=%t covered_old_full=%t",
			row.Relation, len(row.Covered), len(row.Missing),
			oldQuote != "" && row.OldQuote == oldQuote, coveredFull,
		))
	}
	return response, nil
}

func (m *replayAssociationModel) WithTools(tools []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	inner, err := m.ToolCallingChatModel.WithTools(tools)
	if err != nil {
		return nil, err
	}
	return &replayAssociationModel{ToolCallingChatModel: inner, summary: m.summary}, nil
}

func sourceEvidenceAssociation(
	ctx context.Context,
	h *sourceEvidenceReplayHarness,
	wrong service.FactV2Outcome,
	wrongIndex int,
	correct service.FactV2Outcome,
	correctAnswer string,
) (association.Plan, time.Duration, []string, error) {
	return sourceEvidenceAssociationAcross(ctx, h, h, wrong, wrongIndex, correct, correctAnswer)
}

func sourceEvidenceAssociationAcross(
	ctx context.Context,
	wrongHarness *sourceEvidenceReplayHarness,
	currentHarness *sourceEvidenceReplayHarness,
	wrong service.FactV2Outcome,
	wrongIndex int,
	correct service.FactV2Outcome,
	correctAnswer string,
) (association.Plan, time.Duration, []string, error) {
	started := time.Now()
	legacyWrong, err := fact.ProjectLegacyV2(wrong.Envelope, wrongHarness.wrongAnswer)
	if err != nil {
		return association.Plan{}, 0, nil, err
	}
	associationModel, err := chat.CreatOpenAiChatModel(ctx, wrongHarness.userID)
	if err != nil {
		return association.Plan{}, 0, nil, err
	}
	const topicID = "opt2-source-evidence-replay-topic"
	errorID := st.ErrorID(wrongHarness.scope.SessionID, wrongHarness.questionIndex, wrongIndex)
	firstQuestion := wrongHarness.questionIndex
	if currentHarness.questionIndex <= firstQuestion {
		// Existing #72 replay verifies both turns against the same saved Q1
		// basis. Zero is a test-only ordering index; ErrorID still uses Q1.
		firstQuestion = 0
	}
	history := association.HistoryErrorSource{
		Record: st.ErrorRecord{
			ID: errorID, SessionID: wrongHarness.scope.SessionID, TopicID: topicID,
			FirstQuestion: firstQuestion, FirstFactIndex: wrongIndex,
			Original: legacyWrong.Claims[wrongIndex], LastQuestion: wrongHarness.questionIndex,
			Status: st.Challenged,
		},
		Source:   p.FactSource{RunID: 1, FactIndex: wrongIndex},
		Question: wrongHarness.question, Answer: wrongHarness.wrongAnswer, TopicID: topicID,
		EvidenceStatus: "independently_verified", VerificationV2: &wrong.Envelope,
	}
	snapshot := association.HistorySnapshot{
		Owner: p.Scope{
			UserID: currentHarness.scope.UserID, ReportID: currentHarness.scope.ReportID,
			SessionID: currentHarness.scope.SessionID,
		},
		Version: 0, PublishedTarget: errorID, TopicID: topicID,
		Errors: []association.HistoryErrorSource{history},
	}
	evaluationCtx, cancel := context.WithTimeout(ctx, perfdiag.EvaluationTimeout)
	defer cancel()
	remaining := perfdiag.EvaluationTimeout
	if deadline, ok := evaluationCtx.Deadline(); ok {
		remaining = time.Until(deadline)
	}
	summary := []string{}
	plan, err := (association.Matcher{
		Model:  &replayAssociationModel{ToolCallingChatModel: associationModel, summary: &summary},
		Budget: perfdiag.AssociationTimeout,
	}).MatchV2(
		evaluationCtx,
		association.CurrentV2{Envelope: correct.Envelope, Answer: correctAnswer, TopicID: topicID},
		snapshot,
		remaining,
	)
	return plan, time.Since(started), summary, err
}

func TestOpt2SourceEvidenceReadOnlyReplay(t *testing.T) {
	h := newSourceEvidenceReplayHarness(t)
	defer h.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	ctx = perfdiag.WithScope(ctx, h.reportID, 1)

	wrongOut, wrongElapsed, err := h.verify(ctx, h.wrongAnswer, "opt2-source-replay-wrong")
	if err != nil {
		t.Fatalf("wrong-answer real replay failed: %v", err)
	}
	wrongIndex := sourceEvidenceWrongClaimIndex(wrongOut.Envelope.Claims)
	if wrongIndex < 0 {
		for i, claim := range wrongOut.Envelope.Claims {
			t.Logf("WRONG_REPLAY_CLAIM index=%d text=%q verdict=%s", i, claim.AtomicClaim.ClaimText, claim.FinalVerdict)
		}
		t.Fatal("wrong replay did not extract the expected empty-text Claim")
	}
	wrongClaim := wrongOut.Envelope.Claims[wrongIndex]
	project := wrongOut.Envelope.Request.PrivateProject.Project
	var citation *fact.BoundJointCitationV2
	if wrongClaim.Semantic != nil {
		for i := range wrongClaim.Semantic.DomainResults {
			if len(wrongClaim.Semantic.DomainResults[i].Citations) > 0 {
				citation = &wrongClaim.Semantic.DomainResults[i].Citations[0]
				break
			}
		}
	}
	t.Logf("OPT2_REPLAY_WRONG elapsed_ms=%d claim_id=%s verdict=%s severity=%s basis=%s negation=%s condition_status=%s conditions=%q correction_status=%s correction_refs=%d code_rag_calls=%d incremental_retrievals=%d code_milvus_calls=%d basis_reused=%d valid_citations=%d invalid_citations=%d",
		wrongElapsed.Milliseconds(), wrongClaim.AtomicClaim.ClaimID, wrongClaim.FinalVerdict,
		wrongClaim.Severity, wrongClaim.DecisionBasis,
		wrongClaim.AtomicClaim.Negation, wrongClaim.AtomicClaim.Conditions.Status,
		strings.Join(wrongClaim.AtomicClaim.Conditions.Texts, "|"), wrongClaim.CorrectionSupportStatus,
		len(wrongClaim.CorrectionEvidenceRefs), wrongOut.Stage53.ActualCodeRAGAttempts,
		wrongOut.Stage53.ActualCodeLogicalRetrievals, wrongOut.Stage53.CodeMilvusSearchCalls,
		wrongOut.Stage53.CodeFinalReusedEvidenceCount, wrongOut.Metrics.ValidCitations,
		wrongOut.Metrics.InvalidCitations)
	if citation != nil {
		t.Logf("OPT2_REPLAY_CITATION claim_id=%s citation_id=%s evidence_id=%s project_id=%d version_id=%d build_id=%s manifest_hash=%s path=%s lines=%d-%d quote=%q",
			wrongClaim.AtomicClaim.ClaimID, citation.CitationID, citation.EvidenceID,
			project.ProjectID, project.VersionID, project.SnapshotBuildID, project.SnapshotManifestHash,
			citation.Path, citation.StartLine, citation.EndLine, citation.Quote)
	}
	if wrongClaim.FinalVerdict != ie.VerdictIncorrect || wrongClaim.Severity != ie.SeverityE2 ||
		wrongClaim.DecisionBasis != "semantic_refuted" {
		t.Fatalf("wrong-answer replay verdict mismatch: %+v", wrongClaim)
	}
	if wrongOut.Stage53.ActualCodeRAGAttempts < 1 ||
		wrongOut.Stage53.CodeMilvusSearchCalls < 1 && wrongOut.Stage53.CodeFinalReusedEvidenceCount < 1 ||
		len(wrongClaim.CitationIDs) == 0 || wrongOut.Metrics.InvalidCitations != 0 {
		t.Fatalf("wrong-answer CodeRAG/citation acceptance failed: code_rag=%d milvus=%d reused=%d citations=%d invalid=%d",
			wrongOut.Stage53.ActualCodeRAGAttempts, wrongOut.Stage53.CodeMilvusSearchCalls,
			wrongOut.Stage53.CodeFinalReusedEvidenceCount, len(wrongClaim.CitationIDs), wrongOut.Metrics.InvalidCitations)
	}
	if citation == nil || citation.ProjectID != project.ProjectID || citation.BuildID != project.SnapshotBuildID ||
		citation.ManifestHash != project.SnapshotManifestHash || project.VersionID != 5 {
		t.Fatalf("wrong-answer citation version binding mismatch: project=%+v citation=%+v", project, citation)
	}
	decision, err := sourceEvidenceRoute(ctx, wrongOut, h.input(h.wrongAnswer))
	if err != nil {
		t.Fatalf("router replay failed: %v", err)
	}
	t.Logf("OPT2_REPLAY_ROUTER strategy=%s reason_code=%s fact_index=%s", decision.Strategy, decision.ReasonCode,
		func() string {
			if decision.FactIndex == nil {
				return "nil"
			}
			return strconv.Itoa(*decision.FactIndex)
		}())
	if decision.Strategy != strategy.Corrective || decision.ReasonCode != strategy.CoreFactE2 ||
		decision.FactIndex == nil || *decision.FactIndex != wrongIndex {
		t.Fatalf("router did not select CORRECTIVE for verified E2: %+v", decision)
	}

	correctAnswer := strings.TrimSpace(os.Getenv("OPT2_CORRECT_ANSWER"))
	if correctAnswer == "" {
		correctAnswer = opt2ReplayCorrectAnswer
	}
	correctOut, correctElapsed, err := h.verify(ctx, correctAnswer, "opt2-source-replay-correct")
	if err != nil {
		t.Fatalf("correct-answer real replay failed: %v", err)
	}
	correctIndex := sourceEvidenceCorrectClaimIndex(correctOut.Envelope.Claims)
	if correctIndex < 0 {
		for i, claim := range correctOut.Envelope.Claims {
			t.Logf("CORRECT_REPLAY_CLAIM index=%d text=%q verdict=%s", i, claim.AtomicClaim.ClaimText, claim.FinalVerdict)
		}
		t.Fatal("correct replay did not extract the expected empty-text Claim")
	}
	correctClaim := correctOut.Envelope.Claims[correctIndex]
	t.Logf("OPT2_REPLAY_CORRECT elapsed_ms=%d claim_id=%s verdict=%s severity=%s basis=%s negation=%s condition_status=%s conditions=%q citations=%d code_rag_calls=%d code_milvus_calls=%d valid_citations=%d invalid_citations=%d",
		correctElapsed.Milliseconds(), correctClaim.AtomicClaim.ClaimID, correctClaim.FinalVerdict,
		correctClaim.Severity, correctClaim.DecisionBasis,
		correctClaim.AtomicClaim.Negation, correctClaim.AtomicClaim.Conditions.Status,
		strings.Join(correctClaim.AtomicClaim.Conditions.Texts, "|"), len(correctClaim.CitationIDs),
		correctOut.Stage53.ActualCodeRAGAttempts, correctOut.Stage53.CodeMilvusSearchCalls,
		correctOut.Metrics.ValidCitations, correctOut.Metrics.InvalidCitations)
	if correctClaim.FinalVerdict != ie.VerdictCorrect || correctClaim.Severity != ie.SeverityNone ||
		correctClaim.DecisionBasis != "semantic_all_domains_supported" ||
		len(correctClaim.CitationIDs) == 0 || correctOut.Metrics.InvalidCitations != 0 {
		t.Fatalf("correct-answer replay mismatch: %+v", correctClaim)
	}

	associationPlan, associationElapsed, associationDiagnostics, err := sourceEvidenceAssociation(
		ctx, h, wrongOut, wrongIndex, correctOut, correctAnswer,
	)
	if err != nil {
		t.Fatalf("association replay failed: %v", err)
	}
	errorID := st.ErrorID(h.scope.SessionID, 1, wrongIndex)
	confirmed := false
	relations := make([]string, 0, len(associationPlan.Proposals))
	for _, proposal := range associationPlan.Proposals {
		if proposal.ErrorID != "" {
			relations = append(relations, fmt.Sprintf("%s:%s:%s", proposal.Relation, proposal.Status, proposal.ErrorID))
		}
		if proposal.ErrorID == errorID &&
			proposal.Relation == association.Corrected && proposal.Status == "confirmed" {
			confirmed = true
		}
	}
	sort.Strings(relations)
	t.Logf("OPT2_REPLAY_ASSOCIATION elapsed_ms=%d model_status=%s model_error_code=%s candidate_count=%d pair_count=%d generate_calls=%d confirmed_resolved=%t proposals=%s",
		associationElapsed.Milliseconds(), associationPlan.ModelStatus,
		associationPlan.ModelErrorCode,
		associationPlan.CandidateCount, associationPlan.PairCount, associationPlan.GenerateCalls,
		confirmed, strings.Join(relations, ","))
	t.Logf("OPT2_REPLAY_ASSOCIATION_DIAGNOSTICS %s", strings.Join(associationDiagnostics, ";"))
	if !confirmed {
		t.Fatalf("association did not resolve verified correction: %+v", associationPlan.Proposals)
	}

	legacyWrong, err := fact.ProjectLegacyV2(wrongOut.Envelope, h.wrongAnswer)
	if err != nil {
		t.Fatal(err)
	}
	legacyCorrect, err := fact.ProjectLegacyV2(correctOut.Envelope, correctAnswer)
	if err != nil {
		t.Fatal(err)
	}
	wrongFact := legacyWrong.Claims[wrongIndex]
	correctFact := legacyCorrect.Claims[correctIndex]
	const stateTopicID = "opt2-source-evidence-replay-state-topic"
	state, err := st.New(h.scope.SessionID, 8, 2)
	if err != nil {
		t.Fatal(err)
	}
	state, err = st.Apply(state, st.Event{
		ID: "opt2-replay-q1-publish", SessionID: h.scope.SessionID, TopicID: stateTopicID,
		Kind: st.QuestionPublished, QuestionIndex: 1, Strategy: strategy.NewTopic,
		Reason: "isolated replay Q1 publication",
	})
	if err != nil {
		t.Fatal(err)
	}
	state, err = st.Apply(state, st.Event{
		ID: "opt2-replay-q1-discover", SessionID: h.scope.SessionID, TopicID: stateTopicID,
		Kind: st.Discover, QuestionIndex: 1, TargetErrorID: errorID, FactIndex: wrongIndex,
		Fact: &wrongFact, Answer: h.wrongAnswer, Reason: "real-model verified Incorrect claim",
	})
	if err != nil {
		t.Fatal(err)
	}
	state, err = st.Apply(state, st.Event{
		ID: "opt2-replay-q2-publish", SessionID: h.scope.SessionID, TopicID: stateTopicID,
		Kind: st.QuestionPublished, QuestionIndex: 2, TargetErrorID: errorID,
		Strategy: strategy.Corrective, Reason: "real Router selected CORRECTIVE",
	})
	if err != nil {
		t.Fatal(err)
	}
	state, err = st.Apply(state, st.Event{
		ID: "opt2-replay-q2-corrected", SessionID: h.scope.SessionID, TopicID: stateTopicID,
		Kind: st.Corrected, QuestionIndex: 2, TargetErrorID: errorID, FactIndex: 0,
		Fact: &correctFact, Answer: correctAnswer, Reason: "real-model confirmed corrected",
	})
	if err != nil {
		t.Fatal(err)
	}
	serialized, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var restored st.State
	if err := json.Unmarshal(serialized, &restored); err != nil {
		t.Fatal(err)
	}
	if err := restored.Validate(); err != nil {
		t.Fatalf("isolated persisted state invalid: %v", err)
	}
	record, ok := restored.Errors[errorID]
	if !ok || record.Status != st.Resolved || record.FirstFactIndex != wrongIndex ||
		record.Original.Verdict != ie.VerdictIncorrect {
		t.Fatalf("isolated persisted state did not resolve target: %+v", restored.Errors)
	}
	subsequent, err := sourceEvidenceRoute(ctx, correctOut, h.input(correctAnswer))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("OPT2_REPLAY_PERSISTENCE error_id=%s status=%s persisted_bytes=%d reload=ok subsequent_router=%s/%s",
		errorID, record.Status, len(serialized), subsequent.Strategy, subsequent.ReasonCode)
	if subsequent.Strategy == strategy.Corrective || subsequent.ReasonCode == strategy.CoreFactE2 {
		t.Fatalf("resolved error was selected for repeated correction: %+v", subsequent)
	}
}
