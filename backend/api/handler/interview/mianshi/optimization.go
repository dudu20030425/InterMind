package mianshi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/interview"
	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	"ai-eino-interview-agent/chatApp/agent_service/structured"
	"ai-eino-interview-agent/chatApp/chat"
	"ai-eino-interview-agent/chatApp/contract/factverification"
	dbmodel "ai-eino-interview-agent/internal/model"
	"ai-eino-interview-agent/internal/perfdiag"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	service "ai-eino-interview-agent/internal/service/interviewpersistence"
	interviews "ai-eino-interview-agent/internal/service/interviews"
	"github.com/cloudwego/eino/components/model"
)

const (
	latencyModelTimeout    = perfdiag.TurnTimeout
	latencyTerminalTimeout = perfdiag.TerminalTimeout
)

var ErrWriteEvidenceUnavailable = errors.New("Optimization01 requires transport write evidence; the existing body pipe cannot confirm publication")
var ErrUnconfirmedAnswerSaved = errors.New("raw answer saved for an unconfirmed publication; repository reconciliation is required")
var ErrRawAnswerNotSaved = errors.New("accepted raw answer has not been saved; report readiness is blocked")

// Evidence is supplied only by a transport that can attest actual server write
// acceptance. A pipe write, http.Flusher.Flush(), or an idempotent Sending
// receipt cannot produce this proof. Accepted never implies client receipt.
type DeliveryEvidence struct {
	Status    repo.DeliveryStatus
	Reference string
}
type QuestionTransport interface {
	SendQuestion(context.Context, map[string]interface{}) (DeliveryEvidence, error)
}

func availableTransport(t QuestionTransport) bool {
	if t == nil {
		return false
	}
	v := reflect.ValueOf(t)
	switch v.Kind() {
	case reflect.Pointer, reflect.Func, reflect.Map, reflect.Slice, reflect.Interface, reflect.Chan:
		return !v.IsNil()
	}
	return true
}

// Explicit DI is the feature switch. NewInterviewEngine and the existing HTTP
// handler remain disabled by default. Do not enable before real MySQL/transport
// acceptance. Options are copied into the engine; no mutable global flag.
type OptimizationOptions struct {
	Hybrid          *service.HybridOptions
	Enabled         bool
	Repository      repo.Repository
	Pipeline        service.Pipeline
	Observer        service.Observer
	Transport       QuestionTransport
	TotalQuestions  int32
	MaxFollowUps    *int
	ModelTimeout    time.Duration
	TerminalTimeout time.Duration
	// Optional I/O seams preserve the original DAO/generator/MQ defaults.
	// They are fixed per engine, and permit tests without real external services.
	SaveDialogue    func(context.Context, *dbmodel.InterviewDialogue) error
	GenerateInitial func(context.Context, string) (string, error)
	InitialTopic    func(context.Context, repo.OwnerKey, string) (string, error)
	DispatchReports func(context.Context, uint, uint64) error
}

func NewInterviewEngineWithOptimization(sm *SessionManager, records interviews.InterviewManager, writer io.Writer, options OptimizationOptions) *InterviewEngine {
	e := NewInterviewEngine(sm, records, writer)
	if options.MaxFollowUps != nil {
		x := *options.MaxFollowUps
		options.MaxFollowUps = &x
	}
	e.optimization = &options
	if options.SaveDialogue != nil {
		e.save = options.SaveDialogue
	}
	if options.GenerateInitial != nil {
		e.generate = options.GenerateInitial
	}
	if options.DispatchReports != nil {
		e.publish = options.DispatchReports
	}
	return e
}

// ConfiguredOptimization uses the existing user model factory three times:
// independent clients/agents avoid assuming adapter concurrency safety. It is
// an explicit construction entry, never called by the default HTTP handler.
func ConfiguredOptimization(ctx context.Context, user uint, repository repo.Repository, observer service.Observer, transport QuestionTransport) (OptimizationOptions, error) {
	if ctx == nil || !availableTransport(transport) || repository == nil {
		return OptimizationOptions{}, ErrWriteEvidenceUnavailable
	}
	models := make([]model.ToolCallingChatModel, 3)
	for i := range models {
		m, err := chat.CreatOpenAiChatModel(ctx, user)
		if err != nil {
			return OptimizationOptions{}, err
		}
		models[i] = m
	}
	w, err := interviewworkflow.NewService(ctx, models[0], models[1], models[2])
	if err != nil {
		return OptimizationOptions{}, err
	}
	return OptimizationOptions{Enabled: true, Repository: repository, Pipeline: w, Observer: observer, Transport: transport}, nil
}

type optimizationRun struct {
	service    *service.Service
	repository repo.Repository
	owner      repo.OwnerKey
	options    OptimizationOptions
	operations map[int32]*service.Operation
	sent       map[int32]bool
	confirmed  map[int32]bool
	unsaved    *acceptedQA
}

type acceptedQA struct {
	index            int32
	question, answer string
}

func (e *InterviewEngine) saveOptimizedAnswer(s *InterviewSession, index int32, question, answer string) error {
	x := s.optimizationRun
	// Retain the received payload in this process on DAO failure. It is NOT a
	// durable job or a promise of restart recovery. Never label it unanswered.
	x.unsaved = &acceptedQA{index: index, question: question, answer: answer}
	if err := e.saveAnswer(s, index, question, answer); err != nil {
		return errors.Join(ErrRawAnswerNotSaved, err)
	}
	x.unsaved = nil
	return nil
}

func saveContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 15*time.Second)
}

// Retries storage only, at most once, with the EXACT same command and version.
// Network calls and Workflow.Start are never inside this helper.
func storageRetry[T any](ctx context.Context, call func() (T, error)) (T, error) {
	v, err := call()
	if ctx.Err() == nil && (errors.Is(err, repo.ErrStorage) || errors.Is(err, repo.ErrCommitUnknown)) {
		return call()
	}
	return v, err
}

func (e *InterviewEngine) initializeOptimization(ctx context.Context, s *InterviewSession) error {
	o := *e.optimization
	if !availableTransport(o.Transport) {
		return ErrWriteEvidenceUnavailable
	}
	if o.TotalQuestions == 0 {
		o.TotalQuestions = 20
	}
	limit := 2
	if o.MaxFollowUps != nil {
		limit = *o.MaxFollowUps
	}
	if o.TotalQuestions < 1 || o.TotalQuestions > 20 || limit < 0 || o.ModelTimeout < 0 || o.TerminalTimeout < 0 {
		return fmt.Errorf("Optimization01: invalid limits")
	}
	if o.ModelTimeout == 0 {
		o.ModelTimeout = latencyModelTimeout
	}
	if o.TerminalTimeout == 0 {
		o.TerminalTimeout = latencyTerminalTimeout
	}
	svc, err := service.NewComposed(o.Repository, o.Pipeline, o.Observer)
	if o.Hybrid != nil {
		svc, err = service.NewHybrid(o.Repository, *o.Hybrid)
	}
	if err != nil {
		return err
	}
	x := &optimizationRun{service: svc, repository: o.Repository, owner: repo.OwnerKey{UserID: uint64(s.UserID), ReportID: s.RecordID, SessionID: s.SessionID}, options: o, operations: map[int32]*service.Operation{}, sent: map[int32]bool{}, confirmed: map[int32]bool{}}
	loaded, loadErr := o.Repository.LoadOwned(ctx, x.owner)
	switch {
	case loadErr == nil:
		if loaded.Snapshot.TotalLimit != o.TotalQuestions || loaded.Snapshot.DefaultFollowUpLimit != limit ||
			!sameProjectBinding(loaded.Project, s.ProjectBinding()) {
			return errors.New("existing optimization session does not match project binding or limits")
		}
	case errors.Is(loadErr, repo.ErrNotFound):
		_, err = storageRetry(ctx, func() (repo.CommitReceipt, error) {
			return svc.CreateSession(ctx, x.owner, repo.CreateCommand{
				CommandID:     "engine:create",
				TotalLimit:    o.TotalQuestions,
				FollowUpLimit: limit,
				Project:       s.ProjectBinding(),
			})
		})
	default:
		err = loadErr
	}
	if err != nil {
		return err
	}
	s.stateMu.Lock()
	s.optimizationRun = x
	s.stateMu.Unlock()
	return nil
}

func sameProjectBinding(left, right *factverification.TrustedProjectBinding) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func (e *InterviewEngine) initialQuestion(ctx context.Context, s *InterviewSession) (string, error) {
	prompt := fmt.Sprintf("请根据简历ID和难度等级生成一道面试问题。\n简历ID: %d\n难度等级: %s\n要求：生成一道技术面试问题，返回JSON格式 {\"question_text\":\"问题内容\"}", s.ResumeId, s.Difficulty) + fmt.Sprintf("\n面试类型: %s\n面试领域: %s", s.Type, s.Domain)
	if e.generate != nil {
		return e.generate(ctx, prompt)
	}
	agent, err := interview.NewInterviewAgentService(s.UserID).GetInterviewAgent(e.selectAgentType(s), s.HasResume)
	if err != nil {
		return "", err
	}
	// Keep the original agent construction/resume tools, but decode only its
	// final assistant message. Resume tool JSON must not be parsed as a question.
	text, err := structured.RunText(ctx, agent, prompt)
	if err != nil {
		return "", err
	}
	return decodeInitialQuestion(text)
}

func (e *InterviewEngine) assessOptimized(ctx context.Context, s *InterviewSession, index int32) (service.Result, error) {
	x := s.optimizationRun
	op := x.operations[index]
	request := service.Request{Owner: x.owner, QuestionIndex: index, Identity: service.Identity{OperationID: fmt.Sprintf("engine:round:%d", index), AttemptID: fmt.Sprintf("engine:attempt:%d", index), EvaluationCommandID: fmt.Sprintf("engine:evaluate:%d", index), PrepareCommandID: fmt.Sprintf("engine:prepare:%d", index)}, Domain: s.Domain, Difficulty: s.Difficulty, NextTopicID: fmt.Sprintf("topic:%d", index+1)}
	if op == nil {
		started := time.Now()
		terminalAttempted := false
		modelCtx, cancel := context.WithTimeout(ctx, x.options.ModelTimeout)
		var err error
		op, err = x.service.Start(modelCtx, request)
		parentErr := modelCtx.Err()
		cancel()
		// Start's caller-cancellation errors without an Operation originate in
		// pre-model check/load. Hybrid project interviews close with an explicit
		// terminal failure record only, without invoking models or generation.
		if op == nil && err != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			terminal, terminalCancel := context.WithTimeout(context.Background(), x.options.TerminalTimeout)
			if x.options.Hybrid != nil {
				terminalAttempted = true
				code := ""
				if errors.Is(parentErr, context.DeadlineExceeded) {
					code = "overall_timeout"
				} else if errors.Is(parentErr, context.Canceled) {
					code = "request_canceled"
				} else if errors.Is(err, context.Canceled) {
					code = "request_canceled"
				}
				if code != "" {
					logBudgetDiagnostic(x.owner.ReportID, "preflight", code, time.Since(started))
				}
				terminalRequest := request
				terminalRequest.TerminalFailure = err
				terminalOp, terminalErr := x.service.Start(terminal, terminalRequest)
				terminalCancel()
				if terminalErr == nil {
					op, err = terminalOp, nil
				} else if errors.Is(terminalErr, service.ErrAlreadyAssessed) {
					// A previous process-local attempt was already committed. Keep
					// the original cancellation and let bounded Finalize close it.
					return service.Result{}, err
				} else {
					err = errors.Join(err, terminalErr)
				}
			} else {
				// Preserve the established Opt1/Python retry contract for the
				// non-hybrid pipeline. Hybrid project interviews use the
				// model-free terminal record above.
				op, err = x.service.Start(terminal, request)
				terminalCancel()
			}
		}
		if op == nil && err != nil && x.options.Hybrid != nil && !terminalAttempted {
			if recoveryErr := e.recoverTerminalAssessment(x, request, err); recoveryErr != nil {
				err = errors.Join(err, recoveryErr)
			}
		}
		if err != nil {
			return service.Result{}, err
		}
		x.operations[index] = op
	}
	// Accepted QA and terminal errors survive cancellation of the SSE request.
	persistCtx, cancel := saveContext()
	defer cancel()
	result, err := storageRetry(persistCtx, func() (service.Result, error) { return x.service.Resume(persistCtx, x.owner, op) })
	if err != nil && result.EvaluationReceipt == nil && x.options.Hybrid != nil {
		recoveryErr := e.recoverTerminalAssessment(x, request, err)
		if recoveryErr != nil {
			return result, errors.Join(err, recoveryErr)
		}
	}
	return result, err
}

func (e *InterviewEngine) recoverTerminalAssessment(
	x *optimizationRun,
	request service.Request,
	cause error,
) error {
	terminalCtx, cancel := context.WithTimeout(context.Background(), x.options.TerminalTimeout)
	request.TerminalFailure = cause
	op, err := x.service.Start(terminalCtx, request)
	cancel()
	if err != nil {
		if errors.Is(err, service.ErrAlreadyAssessed) || errors.Is(err, service.ErrRecoveryRequired) {
			return nil
		}
		return err
	}
	persistCtx, persistCancel := saveContext()
	defer persistCancel()
	result, resumeErr := storageRetry(persistCtx, func() (service.Result, error) {
		return x.service.Resume(persistCtx, x.owner, op)
	})
	if result.EvaluationReceipt == nil {
		return errors.Join(resumeErr, errors.New("terminal assessment recovery did not commit"))
	}
	return nil
}

func (e *InterviewEngine) runOptimized(ctx context.Context, s *InterviewSession) (runErr error) {
	if err := e.initializeOptimization(ctx, s); err != nil {
		return err
	}
	x := s.optimizationRun
	var pending *service.Draft
	defer func() {
		if s.IsEnding() && onlyRequestCancellation(runErr) {
			runErr = nil
		}
		answer, ok := s.StopAndDrain()
		if ok && pending != nil {
			if err := e.saveOptimizedAnswer(s, pending.QuestionIndex, pending.QuestionText, answer); err != nil {
				runErr = errors.Join(runErr, err)
			} else if x.confirmed[pending.QuestionIndex] {
				terminal, cancel := context.WithTimeout(context.Background(), x.options.TerminalTimeout)
				_, err := e.assessOptimized(terminal, s, pending.QuestionIndex)
				cancel()
				runErr = errors.Join(runErr, err)
			} else {
				// Existing Repository rejects Dialogue beyond confirmed Published.
				// Preserve raw QA and explicitly block, never discard it to make
				// Load/Finalize pass or pretend the publication was confirmed.
				runErr = errors.Join(runErr, ErrUnconfirmedAnswerSaved)
			}
		}
	}()
	modelCtx, cancel := context.WithTimeout(ctx, x.options.ModelTimeout)
	question, err := e.initialQuestion(modelCtx, s)
	cancel()
	if err != nil {
		return err
	}
	if strings.TrimSpace(question) == "" {
		return fmt.Errorf("empty initial question")
	}
	topicID := "topic:1"
	if x.options.InitialTopic != nil {
		topicID, err = x.options.InitialTopic(ctx, x.owner, question)
		if err != nil {
			return err
		}
	}
	l, err := x.repository.LoadOwned(ctx, x.owner)
	if err != nil {
		return err
	}
	_, err = storageRetry(ctx, func() (repo.CommitReceipt, error) {
		return x.service.PrepareInitial(ctx, x.owner, repo.CommandMeta{ID: "engine:prepare:initial", ExpectedVersion: l.Snapshot.Version}, question, topicID)
	})
	if err != nil {
		return err
	}
	pending = &service.Draft{QuestionIndex: 1, QuestionText: question, TopicID: topicID, Prepared: true}
	for pending != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := e.publishOptimized(ctx, s, pending); err != nil {
			return err
		}
		if err := SendSSEEvent(e.writer, map[string]interface{}{"type": "ready_for_answer", "question_index": pending.QuestionIndex, "session_id": s.SessionID}); err != nil {
			return err
		}
		timeout := e.answerTimeout
		if timeout == 0 {
			timeout = 30 * time.Minute
		}
		answer, received := WaitForAnswerWithHeartbeat(ctx, e.sessionManager, s.SessionID, timeout, 15*time.Second, e.writer)
		s.CloseAnswerWindow(pending.QuestionIndex)
		if !received {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("answer wait ended for question %d", pending.QuestionIndex)
		}
		d := pending
		pending = nil
		if err := e.saveOptimizedAnswer(s, d.QuestionIndex, d.QuestionText, answer); err != nil {
			return err
		}
		assessmentCtx := ctx
		var terminalCancel context.CancelFunc
		if ctx.Err() != nil {
			assessmentCtx, terminalCancel = context.WithTimeout(context.Background(), x.options.TerminalTimeout)
		}
		result, err := e.assessOptimized(assessmentCtx, s, d.QuestionIndex)
		if terminalCancel != nil {
			terminalCancel()
		}
		if err != nil {
			return err
		}
		if err := SendSSEEvent(e.writer, map[string]interface{}{"type": "answer_received", "index": d.QuestionIndex, "total": x.options.TotalQuestions, "progress": float64(d.QuestionIndex) / float64(x.options.TotalQuestions) * 100}); err != nil && !s.IsEnding() {
			return err
		}
		pending = result.Draft
	}
	return nil
}

func onlyRequestCancellation(err error) bool {
	if err == nil {
		return false
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, child := range joined.Unwrap() {
			if child != nil && !onlyRequestCancellation(child) {
				return false
			}
		}
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, io.ErrClosedPipe)
}

func (e *InterviewEngine) finishOptimized(s *InterviewSession) error {
	x := s.optimizationRun
	if x == nil {
		return fmt.Errorf("Optimization01 initialization incomplete; legacy record may remain")
	}
	if x.unsaved != nil {
		return ErrRawAnswerNotSaved
	}
	ctx, cancel := saveContext()
	defer cancel()
	l, err := x.repository.LoadOwned(ctx, x.owner)
	if err != nil {
		return err
	}
	unanswered := []int32{}
	for i := int32(1); i <= l.State.Published; i++ {
		found := false
		for _, d := range l.Sources.Dialogues {
			if d.QuestionIndex == i {
				found = true
			}
		}
		if !found {
			unanswered = append(unanswered, i)
		}
	}
	_, err = storageRetry(ctx, func() (service.FinishResult, error) {
		return x.service.Finalize(ctx, x.owner, repo.CommandMeta{ID: "engine:finalize", ExpectedVersion: l.Snapshot.Version}, repo.FinalizeCommand{EndEventID: "engine:ended", Reason: "engine loop completed or stopped; retain all unresolved errors", Unanswered: unanswered, AbandonPrepared: true})
	})
	return err
}

// Ready data is a separate future Stage 3.4 input; old report agents/MQ payloads
// are not changed to pretend that they consume structured fact assessments.
func (e *InterviewEngine) LoadOptimizationReady(ctx context.Context, s *InterviewSession) (repo.ReadyBundle, error) {
	s.stateMu.Lock()
	x := s.optimizationRun
	s.stateMu.Unlock()
	if x == nil {
		return repo.ReadyBundle{}, repo.ErrNotReady
	}
	return x.service.LoadReadyBundle(ctx, x.owner)
}

func decodeInitialQuestion(text string) (string, error) {
	q, err := structured.DecodeObject[interviewnext.Question](text)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(q.QuestionText) == "" {
		return "", fmt.Errorf("empty question_text")
	}
	return q.QuestionText, nil
}
