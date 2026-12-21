package perfdiag

import "time"

// Latency experiment budget profile. These are finite execution ceilings, not
// optimization targets, and do not alter retry or rewrite counts.
const (
	// Isolation experiment: give Project Atomic 120s and keep the same
	// post-extraction verification window. The outer turn remains finite.
	AtomicExtractionTimeout = 120 * time.Second
	EvaluationTimeout       = 240 * time.Second
	AssociationTimeout      = 30 * time.Second
	GenerationTimeout       = 90 * time.Second
	TurnTimeout             = 360 * time.Second
	ResponseHeaderTimeout   = 390 * time.Second
	JDTimeout               = 90 * time.Second
	ResumeProjectTimeout    = 90 * time.Second
	RetrievalTimeout        = 60 * time.Second
	MilvusOperationTimeout  = 30 * time.Second
	OllamaTimeout           = 30 * time.Second
	TerminalTimeout         = 15 * time.Second
	SSEPublishTimeout       = 5 * time.Second
)
