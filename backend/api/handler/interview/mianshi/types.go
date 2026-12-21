package mianshi

import (
	"context"
	"sync"
	"time"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"github.com/google/uuid"
)

// SessionManager 会话管理器
type SessionManager struct {
	sessions map[string]*InterviewSession
	mu       sync.RWMutex
}

func NewSessionManager() *SessionManager {
	return &SessionManager{sessions: make(map[string]*InterviewSession)}
}

// InterviewSession 面试会话
type InterviewSession struct {
	SessionID            string
	UserID               uint
	RecordID             uint64
	ResumeId             int64
	HasResume            bool
	Query                string
	Type                 string //综合面试，专项面试
	Domain               string //go，java，中间件
	Difficulty           string //校招，社招（专项面试没有区分）
	Status               string // 会话状态：active, paused, completed, failed
	CompanyName          string // 公司名称
	PositionName         string // 岗位名称
	JobDescription       string // 本次面试使用的岗位 JD
	AnswerChan           chan string
	CancelFunc           context.CancelFunc // 用于取消面试循环
	LoopDone             chan struct{}      // 持久化及引擎收尾结果已确定
	StartTime            time.Time
	LastActivity         time.Time
	QuestionCount        int32      // 面试问题总数（用于统计）
	stateMu              sync.Mutex // 保护会话结束状态
	ending               bool       // 是否已收到结束请求
	currentQuestionIndex int32      // 当前正在处理的题号
	acceptingAnswer      bool       // 当前是否允许提交答案
	resultErr            error
	finishOnce           sync.Once
	executionClaimed     bool
	optimized            bool
	publicationPending   bool
	optimizationRun      *optimizationRun
	projectBinding       *fv.TrustedProjectBinding
}

// BindProject fixes the server-resolved project version before execution starts.
// No later active-version change can replace it.
func (s *InterviewSession) BindProject(binding *fv.TrustedProjectBinding) bool {
	if s == nil || binding == nil {
		return false
	}
	copy := *binding
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.projectBinding != nil {
		return false
	}
	s.projectBinding = &copy
	return true
}

func (s *InterviewSession) ProjectBinding() *fv.TrustedProjectBinding {
	if s == nil {
		return nil
	}
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.projectBinding == nil {
		return nil
	}
	copy := *s.projectBinding
	return &copy
}

// Execution mode and the sole loop owner are fixed once for this session.
func (s *InterviewSession) claimExecution(optimized bool) bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.executionClaimed {
		return false
	}
	s.executionClaimed, s.optimized = true, optimized
	return true
}

// A fast answer may be buffered during the network/DB confirmation window.
// Only the matching index is accepted; the engine cannot process it until
// ConfirmPublication. If confirmation fails, StopAndDrain still saves raw QA.
func (s *InterviewSession) stagePublication(index int32) bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.ending || s.acceptingAnswer || s.publicationPending {
		return false
	}
	s.currentQuestionIndex, s.acceptingAnswer, s.publicationPending = index, true, true
	return true
}

func (s *InterviewSession) confirmAnswerWindow(index int32) bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.currentQuestionIndex != index || !s.publicationPending {
		return false
	}
	s.publicationPending = false
	return true
}

// BeginEnd 标记会话开始结束，返回是否首次发起结束
func (s *InterviewSession) BeginEnd() bool {
	s.stateMu.Lock()
	if s.ending {
		s.stateMu.Unlock()
		return false
	}
	s.ending = true
	s.acceptingAnswer = false
	cancel := s.CancelFunc
	s.stateMu.Unlock()
	// Cancel is a notification, never proof of persistence. Do not call it locked.
	if cancel != nil {
		cancel()
	}
	return true
}

func (s *InterviewSession) SetCancel(cancel context.CancelFunc) {
	s.stateMu.Lock()
	s.CancelFunc = cancel
	ending := s.ending
	s.stateMu.Unlock()
	if ending {
		cancel()
	}
}

func (s *InterviewSession) Snapshot() (string, int32, time.Time, error) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.Status, s.QuestionCount, s.LastActivity, s.resultErr
}

func (s *InterviewSession) CurrentQuestion() int32 {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.currentQuestionIndex
}

func (s *InterviewSession) TotalQuestions() int32 {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.optimized && s.optimizationRun != nil {
		return s.optimizationRun.options.TotalQuestions
	}
	return 20
}

func (s *InterviewSession) IsEnding() bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.ending
}

// StopAndDrain closes acceptance atomically with the last queue check: an
// accepted answer always wins over cancellation, timeout or stream failure.
func (s *InterviewSession) StopAndDrain() (string, bool) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.acceptingAnswer = false
	select {
	case a := <-s.AnswerChan:
		return a, true
	default:
		return "", false
	}
}

func (s *InterviewSession) MarkSaved(index int32) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.QuestionCount = index
	s.LastActivity = time.Now()
}

// 全局会话管理器单例
var (
	globalSessionManager *SessionManager
	sessionManagerOnce   sync.Once
)

// OpenAnswerWindow 开放当前题目的答案提交
func (s *InterviewSession) OpenAnswerWindow(questionIndex int32) bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()

	if s.ending || s.acceptingAnswer {
		return false
	}

	s.currentQuestionIndex = questionIndex
	s.acceptingAnswer = true
	return true
}

// CloseAnswerWindow 关闭指定题目的答题窗口
func (s *InterviewSession) CloseAnswerWindow(questionIndex int32) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()

	if s.currentQuestionIndex == questionIndex {
		s.acceptingAnswer = false
	}
}

// GetGlobalSessionManager 获取全局会话管理器
func GetGlobalSessionManager() *SessionManager {
	sessionManagerOnce.Do(func() {
		globalSessionManager = &SessionManager{
			sessions: make(map[string]*InterviewSession),
		}
	})
	return globalSessionManager
}

// CreateSession 创建会话
func (sm *SessionManager) CreateSession(userID uint, recordID uint64, resumeID int64, hasResume bool, query string, interviewType string, domain string, difficulty string) *InterviewSession {
	return sm.CreateSessionWithDetails(userID, recordID, resumeID, hasResume, query, interviewType, domain, difficulty, "", "", "")
}

// CreateSessionWithDetails 创建会话（包含公司、岗位和 JD 信息）
func (sm *SessionManager) CreateSessionWithDetails(userID uint, recordID uint64, resumeID int64, hasResume bool, query string, interviewType string, domain string, difficulty string, companyName string, positionName string, jobDescription string) *InterviewSession {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	sessionID := generateSessionID()
	session := &InterviewSession{
		SessionID:      sessionID,
		UserID:         userID,
		RecordID:       recordID,
		ResumeId:       resumeID,
		HasResume:      hasResume,
		Query:          query,
		Type:           interviewType,
		Domain:         domain,
		Difficulty:     difficulty,
		Status:         "active",
		CompanyName:    companyName,
		PositionName:   positionName,
		JobDescription: jobDescription,
		AnswerChan:     make(chan string, 1),
		LoopDone:       make(chan struct{}),
		StartTime:      time.Now(),
		LastActivity:   time.Now(),
	}
	sm.sessions[sessionID] = session
	return session
}

// GetSession 获取会话
func (sm *SessionManager) GetSession(sessionID string) *InterviewSession {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.sessions[sessionID]
}

// SubmitAnswer 提交答案
func (sm *SessionManager) SubmitAnswer(sessionID string, questionIndex int32, answer string) error {
	sm.mu.RLock()
	session := sm.sessions[sessionID]
	sm.mu.RUnlock()

	if session == nil {
		return ErrSessionNotFound
	}

	session.stateMu.Lock()
	defer session.stateMu.Unlock()

	if session.ending {
		return ErrSessionEnding
	}

	if !session.acceptingAnswer {
		return ErrAnswerNotReady
	}

	if session.currentQuestionIndex != questionIndex {
		return ErrQuestionMismatch
	}

	select {
	case session.AnswerChan <- answer:
		session.acceptingAnswer = false
		session.LastActivity = time.Now()
		return nil
	default:
		return ErrAnswerQueueFull
	}
}

// DeleteSession 删除会话
func (sm *SessionManager) DeleteSession(sessionID string) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	delete(sm.sessions, sessionID)
}

// generateSessionID 生成会话ID
func generateSessionID() string { return "session_" + uuid.NewString() }

// Keep terminal results briefly so concurrent/retried end requests reuse them.
func (sm *SessionManager) expire(session *InterviewSession) {
	time.AfterFunc(15*time.Minute, func() {
		sm.mu.Lock()
		defer sm.mu.Unlock()
		if sm.sessions[session.SessionID] == session {
			delete(sm.sessions, session.SessionID)
		}
	})
}
