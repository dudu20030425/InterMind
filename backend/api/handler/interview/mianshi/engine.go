package mianshi

import (
	interviewsapi "ai-eino-interview-agent/api/model/interviews"
	"ai-eino-interview-agent/internal/mq"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/interview"
	"ai-eino-interview-agent/internal/model"
	interviewservice "ai-eino-interview-agent/internal/service/interviews"
)

// InterviewEngine 面试引擎 - 处理核心面试逻辑
type InterviewEngine struct {
	sessionManager *SessionManager
	interviewSvc   interviewservice.InterviewManager
	writer         io.Writer
	generate       func(context.Context, string) (string, error)
	save           func(context.Context, *model.InterviewDialogue) error
	publish        func(context.Context, uint, uint64) error
	answerTimeout  time.Duration
	optimization   *OptimizationOptions
}

// NewInterviewEngine 创建面试引擎
func NewInterviewEngine(sessionManager *SessionManager, interviewSvc interviewservice.InterviewManager, writer io.Writer) *InterviewEngine {
	return &InterviewEngine{
		sessionManager: sessionManager,
		interviewSvc:   interviewSvc,
		writer:         writer,
		save:           model.InterviewDialogueDao.CreateContext,
		publish: func(ctx context.Context, user uint, record uint64) error {
			if err := mq.PublishEvaluationReport(ctx, user, record); err != nil {
				return err
			}
			return mq.PublishTopicEvaluation(ctx, user, record)
		},
	}
}

// RunInterviewLoop 运行面试循环
// 新逻辑：逐个生成问题，每次生成一道，用户回答后再生成下一道
// 保留前5道题的历史作为上下文
func (e *InterviewEngine) RunInterviewLoop(ctx context.Context, session *InterviewSession) {
	if !session.claimExecution(e.optimization != nil && e.optimization.Enabled && interview.SupportsOptimization(session.Type, session.Domain)) {
		return
	}
	err := e.run(ctx, session)
	e.Finish(session, err)
}

// Finish is the sole owner of status, report dispatch and LoopDone. A closed
// LoopDone publishes both the persistence result and the terminal session state.
func (e *InterviewEngine) Finish(session *InterviewSession, loopErr error) {
	session.finishOnce.Do(func() {
		session.stateMu.Lock()
		session.acceptingAnswer = false
		session.stateMu.Unlock()
		if session.optimized {
			finishStarted := time.Now()
			finishErr := e.finishOptimized(session)
			logFinalizeDiagnostic(session.RecordID, finishErr, session.IsEnding(), time.Since(finishStarted))
			loopErr = errors.Join(loopErr, finishErr)
		}
		status := "completed"
		_, count, _, _ := session.Snapshot()
		if loopErr != nil {
			status = "failed"
		} else if count == 0 {
			status = "cancelled"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		duration := int64(time.Since(session.StartTime).Seconds())
		err := e.interviewSvc.UpdateInterviewRecord(ctx, &interviewsapi.InterviewRecordDTO{
			ID: int64(session.RecordID), UserID: int32(session.UserID), Status: status, Duration: &duration,
		})
		resultErr := errors.Join(loopErr, err)
		if resultErr == nil && count > 0 {
			if err := e.publish(ctx, session.UserID, session.RecordID); err != nil {
				resultErr = fmt.Errorf("report dispatch failed: %w", err)
				// The answer data is committed; expose dispatch failure in the record too.
				retryCtx, retryCancel := context.WithTimeout(context.Background(), 5*time.Second)
				updateErr := e.interviewSvc.UpdateInterviewRecord(retryCtx, &interviewsapi.InterviewRecordDTO{ID: int64(session.RecordID), UserID: int32(session.UserID), Status: "failed", Duration: &duration})
				retryCancel()
				resultErr = errors.Join(resultErr, updateErr)
			}
		}
		session.stateMu.Lock()
		if resultErr != nil {
			status = "failed"
		}
		session.Status, session.resultErr, session.LastActivity = status, resultErr, time.Now()
		session.ending = true
		session.stateMu.Unlock()
		if resultErr != nil {
			SendErrorEvent(e.writer, resultErr.Error())
		} else {
			SendCompleteEvent(e.writer)
		}
		close(session.LoopDone)
		e.sessionManager.expire(session)
	})
}

func (e *InterviewEngine) run(ctx context.Context, session *InterviewSession) (runErr error) {
	if session.optimized {
		return e.runOptimized(ctx, session)
	}
	var pendingQuestion string
	var pendingIndex int32
	// A send/heartbeat failure can race with a successful submit. Drain only the
	// current question, and save with a bounded context independent of the stream.
	defer func() {
		if session.IsEnding() && (errors.Is(runErr, context.Canceled) || errors.Is(runErr, io.ErrClosedPipe)) {
			runErr = nil
		}
		answer, received := session.StopAndDrain()
		if received && pendingQuestion != "" {
			runErr = errors.Join(runErr, e.saveAnswer(session, pendingIndex, pendingQuestion, answer))
		}

	}()
	answerTimeout := e.answerTimeout
	if answerTimeout == 0 {
		answerTimeout = 30 * time.Minute
	}
	const heartbeatInterval = 15 * time.Second
	const maxQuestions = 20
	const historyContextSize = 5 // 保留前5道题作为历史上下文

	// 创建智能体服务
	agentSvc := interview.NewInterviewAgentService(session.UserID)

	// 确定智能体类型
	agentType := e.selectAgentType(session)
	generate := e.generate
	if generate == nil && IsCampusInterview(session.Type, session.Domain) && session.JobDescription != "" {
		var err error
		generate, err = campusResumeQuestionGenerator(ctx, session)
		if err != nil {
			return err
		}
	}

	// 用于存储最近的历史记录（前5道题）
	type HistoryItem struct {
		Question string
		Answer   string
	}
	var recentHistory []HistoryItem

	// 逐题生成、保存，最近5题作为上下文
	for questionIndex := 1; questionIndex <= maxQuestions; questionIndex++ {
		select {
		case <-ctx.Done():
			log.Printf("[Interview Engine] Context cancelled, sessionID: %s, questions generated: %d", session.SessionID, questionIndex-1)
			return ctx.Err()
		default:
		}

		// 构建提示词
		var prompt string
		if questionIndex == 1 {
			// 第一道问题：只需要简历ID和难度
			prompt = fmt.Sprintf(`请根据简历ID和难度等级生成一道面试问题。

简历ID: %d
难度等级: %s

要求：
1. 生成一道技术面试问题
2. 返回JSON格式

返回格式：
{
  "question_text": "问题内容"
}`, session.ResumeId, session.Difficulty)
		} else {
			// 后续问题：包含最近5道题的历史上下文
			historyText := ""
			for i, h := range recentHistory {
				historyText += fmt.Sprintf("问题%d：%s\n回答%d：%s\n\n", i+1, h.Question, i+1, h.Answer)
			}

			prompt = fmt.Sprintf(`根据简历ID、难度等级和最近的问答历史，生成下一道面试问题。

简历ID: %d
难度等级: %s

最近的问答历史（前%d道题）：
%s

要求：
1. 根据用户的回答情况，生成更有针对性的下一道问题
2. 避免重复之前问过的问题
3. 逐步深化问题难度
4. 返回JSON格式

返回格式：
{
  "question_text": "问题内容"
}`, session.ResumeId, session.Difficulty, len(recentHistory), historyText)
		}

		var questionText string
		var err error
		if generate != nil {
			questionText, err = generate(ctx, prompt)
		} else {
			err = agentSvc.RunInterviewWithCallback(ctx, agentType, session.HasResume, prompt, func(message string) error {
				var result struct {
					Question string `json:"question_text"`
				}
				if err := json.Unmarshal([]byte(message), &result); err != nil {
					return err
				}
				questionText = result.Question
				return nil
			})
		}
		if err != nil {
			return err
		}
		if questionText == "" {
			return fmt.Errorf("empty question %d", questionIndex)
		}
		pendingQuestion, pendingIndex = questionText, int32(questionIndex)

		// 开放当前题目的答题窗口
		if !session.OpenAnswerWindow(int32(questionIndex)) {
			return context.Canceled
		}

		// 发送问题事件
		err = SendSSEEvent(e.writer, map[string]interface{}{
			"type":  "question",
			"index": questionIndex,
			"total": maxQuestions,
			"data": map[string]interface{}{
				"question_text": questionText,
			},
		})
		if err != nil {
			session.CloseAnswerWindow(int32(questionIndex))
			return err
		}

		// 发送就绪事件
		if err := SendSSEEvent(e.writer, map[string]interface{}{"type": "ready_for_answer", "question_index": questionIndex, "session_id": session.SessionID}); err != nil {
			return err
		}

		// 等待用户回答
		log.Printf("[Interview Engine] Waiting for answer, sessionID: %s, question: %d/%d", session.SessionID, questionIndex, maxQuestions)
		answer, received := WaitForAnswerWithHeartbeat(ctx, e.sessionManager, session.SessionID, answerTimeout, heartbeatInterval, e.writer)
		session.CloseAnswerWindow(int32(questionIndex))
		if !received {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("answer wait ended for question %d (timeout or stream failure)", questionIndex)
		}
		pendingQuestion = ""
		if err := e.saveAnswer(session, int32(questionIndex), questionText, answer); err != nil {
			return err
		}

		// 更新最近的历史记录（保留最近5道题）
		recentHistory = append(recentHistory, HistoryItem{
			Question: questionText,
			Answer:   answer,
		})
		if len(recentHistory) > historyContextSize {
			recentHistory = recentHistory[len(recentHistory)-historyContextSize:]
		}

		// 发送进度事件
		err = SendSSEEvent(e.writer, map[string]interface{}{
			"type":     "answer_received",
			"index":    questionIndex,
			"total":    maxQuestions,
			"progress": float64(questionIndex) / float64(maxQuestions) * 100,
		})
		if err != nil {
			if !session.IsEnding() {
				return err
			}
		}

		log.Printf("[Interview Engine] Question %d answered, sessionID: %s", questionIndex, session.SessionID)
	}
	return nil
}

func (e *InterviewEngine) saveAnswer(session *InterviewSession, index int32, question, answer string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := e.save(ctx, &model.InterviewDialogue{UserID: session.UserID, ReportID: session.RecordID, QuestionIndex: &index, Question: question, Answer: answer, CreatedAt: time.Now()})
	if err != nil {
		return fmt.Errorf("save question %d: %w", index, err)
	}
	session.MarkSaved(index)
	return nil
}

// selectAgentType 根据面试类型和领域选择智能体类型
func (e *InterviewEngine) selectAgentType(session *InterviewSession) interview.InterviewAgentType {
	// 综合面试
	if session.Type == "综合面试" {
		switch session.Domain {
		case "校招简历面试":
			return interview.ComprehensiveSchool
		case "社招简历面试":
			return interview.ComprehensiveSocial
		default:
			// 社招简历面试为默认选项
			return interview.ComprehensiveSocial
		}
	}

	// 专项面试
	switch session.Domain {
	case "Java":
		return interview.SpecializedJava
	case "Python":
		return interview.SpecializedPython
	case "MQ":
		return interview.SpecializedMQ
	case "MySQL":
		return interview.SpecializedMySQL
	case "Redis":
		return interview.SpecializedRedis
	case "Go":
		fallthrough
	default:
		return interview.SpecializedGo
	}
}
