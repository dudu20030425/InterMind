package mianshi

import "errors"

var (
	// ErrSessionNotFound 会话未找到
	ErrSessionNotFound = errors.New("session not found")
	// ErrInvalidSessionID 无效的会话ID
	ErrInvalidSessionID = errors.New("invalid session id")
	// ErrUnauthorized 未授权
	ErrUnauthorized = errors.New("unauthorized")
	// ErrAnswerQueueFull 答案通道已满
	ErrAnswerQueueFull = errors.New("answer channel is full")
	// ErrSessionEnding 面试正在结束
	ErrSessionEnding = errors.New("interview session is ending")
	// ErrAnswerNotReady 当前不接受答案
	ErrAnswerNotReady = errors.New("not accepting answers")
	// ErrQuestionMismatch 提交的题号与当前题号不一致
	ErrQuestionMismatch = errors.New("question index mismatch")
)
