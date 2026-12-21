package interviewpersistence_test

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	svc "ai-eino-interview-agent/internal/service/interviewpersistence"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	goMySQL "github.com/go-sql-driver/mysql"
	gormMySQL "gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type stage58QualityModel struct{}

func (*stage58QualityModel) Generate(
	context.Context,
	[]*schema.Message,
	...model.Option,
) (*schema.Message, error) {
	return schema.AssistantMessage(
		`{"completeness":"sufficient","depth":"sufficient","reasoning":"sufficient","engineering":"not_applicable","innovation":"not_applicable","strengths":[],"deficiencies":[],"follow_up_topics":[]}`,
		nil,
	), nil
}

func (*stage58QualityModel) Stream(
	context.Context,
	[]*schema.Message,
	...model.Option,
) (*schema.StreamReader[*schema.Message], error) {
	return nil, svc.ErrInvalid
}

func (m *stage58QualityModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

type stage58QuestionGenerator struct{}

func (*stage58QuestionGenerator) GenerateVerified(
	context.Context,
	strategy.Request,
	strategy.Decision,
	*fv.VerificationContext,
	[]int,
) (interviewnext.Question, error) {
	return interviewnext.Question{QuestionText: "Synthetic follow-up question"}, nil
}

func openStage58TestDB(t *testing.T) *gorm.DB {
	t.Helper()
	host := os.Getenv("MIANSHI_STAGE58_MYSQL_HOST")
	port := os.Getenv("MIANSHI_STAGE58_MYSQL_PORT")
	user := os.Getenv("MIANSHI_STAGE58_MYSQL_USER")
	pass := os.Getenv("MIANSHI_STAGE58_MYSQL_PASSWORD")
	database := os.Getenv("MIANSHI_STAGE58_MYSQL_DATABASE")
	if host == "" || port == "" || user == "" || database == "" {
		t.Skip("isolated stage58 MySQL test environment is not configured")
	}
	if !strings.HasPrefix(database, "interview_opt123_stage58_verify_") {
		t.Fatalf("refusing to run against non-verification database %q", database)
	}
	cfg := goMySQL.Config{
		User:      user,
		Passwd:    pass,
		Net:       "tcp",
		Addr:      net.JoinHostPort(host, port),
		DBName:    database,
		ParseTime: true,
		Loc:       time.UTC,
		Params:    map[string]string{"charset": "utf8mb4"},
	}
	dsn := cfg.FormatDSN()
	db, err := gorm.Open(gormMySQL.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestStage58IsolatedMySQLHybridCommitAndPublish(t *testing.T) {
	db := openStage58TestDB(t)
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var database string
	if err := sqlDB.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&database); err != nil ||
		!strings.HasPrefix(database, "interview_opt123_stage58_verify_") {
		t.Fatalf("isolated database guard failed: database=%q err=%v", database, err)
	}
	var detailsExists int
	if err := sqlDB.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'interview_verification_details'`,
	).Scan(&detailsExists); err != nil || detailsExists != 1 {
		t.Fatalf("interview_verification_details is not migrated: count=%d err=%v", detailsExists, err)
	}

	ownerID := uint64(880066)
	reportID := uint64(910_000_000_000) + uint64(time.Now().UnixNano()%1_000_000_000)
	sessionID := "stage58-iso-" + time.Now().Format("150405.000000")
	owner := repo.OwnerKey{UserID: ownerID, ReportID: reportID, SessionID: sessionID}

	if _, err := sqlDB.ExecContext(
		ctx,
		`INSERT INTO interview_record
		 (id, user_id, type, difficulty, domain, status, created_at, updated_at)
		 VALUES (?, ?, 'technical', 'advanced', 'Python', 'pending', UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
		reportID, ownerID,
	); err != nil {
		t.Fatal(err)
	}

	repository, err := repo.New(db, 8*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	service, err := svc.NewHybrid(repository, svc.HybridOptions{
		FactV2:              &stage55RuleV2Verifier{},
		QualityModel:        &stage58QualityModel{},
		QuestionGeneratorV2: &stage58QuestionGenerator{},
		Topic: func(context.Context, repo.LoadedSession, ie.AssessmentInput) (fv.TrustedTopicContext, error) {
			return fv.TrustedTopicContext{
				SnapshotID: "stage58-isolated/v1",
				SourceRef:  "synthetic-only",
				Topic:      fv.TrustedText{Status: fv.Confirmed, Text: "Attention"},
				Variant:    fv.TrustedText{Status: fv.Unconfirmed},
				Version:    fv.TrustedText{Status: fv.Unconfirmed},
				Prerequisites: fv.TrustedPrerequisites{
					Status: fv.Unconfirmed,
					Texts:  []string{},
				},
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	created, err := service.CreateSession(ctx, owner, repo.CreateCommand{
		CommandID: "stage58:create", TotalLimit: 2, FollowUpLimit: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	initial, err := service.PrepareInitial(
		ctx,
		owner,
		repo.CommandMeta{ID: "stage58:prepare:initial", ExpectedVersion: created.Version},
		"Synthetic initial question",
		"topic:1",
	)
	if err != nil {
		t.Fatal(err)
	}
	attemptOne := "stage58:q1:send"
	sendingOne, err := service.RecordSending(
		ctx,
		owner,
		repo.CommandMeta{ID: "stage58:q1:sending", ExpectedVersion: initial.Version},
		1,
		attemptOne,
	)
	if err != nil {
		t.Fatal(err)
	}
	deliveryOne, err := service.RecordDeliveryResult(
		ctx,
		owner,
		repo.CommandMeta{ID: "stage58:q1:written", ExpectedVersion: sendingOne.Receipt.Version},
		1,
		attemptOne,
		repo.Written,
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.ConfirmPublication(
		ctx,
		owner,
		repo.CommandMeta{ID: "stage58:q1:confirm", ExpectedVersion: deliveryOne.Receipt.Version},
		repo.ConfirmationCommand{
			QuestionIndex: 1,
			AttemptID:     attemptOne,
			EventID:       "stage58:q1:published",
			Basis:         "server_write_accepted",
			Reference:     "synthetic-only",
			Reason:        "synthetic migration verification",
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	answer := "标准Attention的分母为d_k。"
	if _, err := sqlDB.ExecContext(
		ctx,
		`INSERT INTO interview_dialogues
		 (user_id, topic_id, question, answer, display_order, created_at, report_id, parent_id, question_index)
		 VALUES (?, 0, ?, ?, 0, UTC_TIMESTAMP(3), ?, 0, 1)`,
		ownerID, "Synthetic initial question", answer, reportID,
	); err != nil {
		t.Fatal(err)
	}

	operation, err := service.Start(ctx, svc.Request{
		Owner: owner, QuestionIndex: 1,
		Identity: svc.Identity{
			OperationID:         "stage58:round:1",
			AttemptID:           "stage58:attempt:1",
			EvaluationCommandID: "stage58:evaluate:1",
			PrepareCommandID:    "stage58:prepare:q2",
		},
		Domain: "Python", Difficulty: "advanced", NextTopicID: "topic:2",
	})
	if err != nil {
		t.Fatalf("Start failed after migrated schema: %v", err)
	}
	result, err := service.Resume(ctx, owner, operation)
	if err != nil {
		t.Fatalf("CommitHybridEvaluation/Prepare failed: %v", err)
	}
	if result.EvaluationReceipt == nil || result.EvaluationReceipt.RunID == nil ||
		result.PrepareReceipt == nil || result.Draft == nil ||
		result.Draft.QuestionIndex != 2 || !result.Draft.Prepared {
		t.Fatalf("hybrid evaluation/prepare result incomplete: %+v", result)
	}

	var runCount, detailCount int
	if err := sqlDB.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM interview_assessment_runs WHERE report_id = ? AND complete = 1`,
		reportID,
	).Scan(&runCount); err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.QueryRowContext(
		ctx,
		`SELECT COUNT(*)
		 FROM interview_verification_details d
		 JOIN interview_assessment_runs r ON r.id = d.run_id
		 WHERE r.report_id = ?`,
		reportID,
	).Scan(&detailCount); err != nil {
		t.Fatal(err)
	}
	var payloadBytes, contentHashBytes int
	if err := sqlDB.QueryRowContext(
		ctx,
		`SELECT CHAR_LENGTH(d.payload_json), CHAR_LENGTH(d.content_hash)
		 FROM interview_verification_details d
		 JOIN interview_assessment_runs r ON r.id = d.run_id
		 WHERE r.report_id = ?`,
		reportID,
	).Scan(&payloadBytes, &contentHashBytes); err != nil {
		t.Fatal(err)
	}
	if runCount != 1 || detailCount != 1 || payloadBytes <= 0 || contentHashBytes != 64 {
		t.Fatalf("committed hybrid rows invalid: runs=%d details=%d payload_bytes=%d content_hash_bytes=%d",
			runCount, detailCount, payloadBytes, contentHashBytes)
	}

	attemptTwo := "stage58:q2:send"
	sendingTwo, err := service.RecordSending(
		ctx,
		owner,
		repo.CommandMeta{ID: "stage58:q2:sending", ExpectedVersion: result.PrepareReceipt.Version},
		2,
		attemptTwo,
	)
	if err != nil {
		t.Fatal(err)
	}
	deliveryTwo, err := service.RecordDeliveryResult(
		ctx,
		owner,
		repo.CommandMeta{ID: "stage58:q2:written", ExpectedVersion: sendingTwo.Receipt.Version},
		2,
		attemptTwo,
		repo.Written,
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.ConfirmPublication(
		ctx,
		owner,
		repo.CommandMeta{ID: "stage58:q2:confirm", ExpectedVersion: deliveryTwo.Receipt.Version},
		repo.ConfirmationCommand{
			QuestionIndex: 2,
			AttemptID:     attemptTwo,
			EventID:       "stage58:q2:published",
			Basis:         "server_write_accepted",
			Reference:     "synthetic-only",
			Reason:        "synthetic migration verification",
		},
	); err != nil {
		t.Fatal(err)
	}

	var published int
	if err := sqlDB.QueryRowContext(
		ctx,
		`SELECT published_count FROM interview_state_sessions WHERE report_id = ?`,
		reportID,
	).Scan(&published); err != nil {
		t.Fatal(err)
	}
	var q2Status string
	if err := sqlDB.QueryRowContext(
		ctx,
		`SELECT delivery_status FROM interview_question_publications WHERE report_id = ? AND question_index = 2`,
		reportID,
	).Scan(&q2Status); err != nil {
		t.Fatal(err)
	}
	if published != 2 || q2Status != "confirmed" {
		t.Fatalf("Q2 publish failed: published=%d q2_status=%s", published, q2Status)
	}
	t.Logf("STAGE58_ISOLATED_OK db=%s report_id=%d run_id=%d details=1 q2_status=%s",
		database, reportID, *result.EvaluationReceipt.RunID, q2Status)
}
