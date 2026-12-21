package project

import "time"

const (
	JobPhasePending = "PENDING"
	JobPhaseParse   = "PARSE"
	JobPhaseChunk   = "CHUNK"
	JobPhaseIndex   = "INDEX"
)

// JobRunning (RUNNING) is the existing job status; Version uses PROCESSING.
type JobPolicy struct {
	MaxAttempts                                      uint32
	LeaseDuration, FirstRetryDelay, SecondRetryDelay time.Duration
}

func DefaultJobPolicy() JobPolicy {
	return JobPolicy{3, 60 * time.Second, 5 * time.Second, 10 * time.Second}
}
func (p JobPolicy) Validate() error {
	if p.MaxAttempts == 0 || p.LeaseDuration < time.Millisecond || p.FirstRetryDelay < time.Millisecond || p.SecondRetryDelay < time.Millisecond {
		return ErrInvalid
	}
	return nil
}

type JobExecution struct {
	JobID      uint64
	Scope      Scope
	LeaseToken string
}

func (e JobExecution) Valid() bool {
	return e.JobID > 0 && e.Scope.Valid() && len(e.LeaseToken) == 64 && Hash(e.LeaseToken).Valid()
}

type ClaimedJob struct {
	Job       ImportJob
	Execution JobExecution
}
type JobFailure string

const (
	FailureContract      JobFailure = "contract_invalid"
	FailureIntegrity     JobFailure = "snapshot_or_result_integrity"
	FailureCapacity      JobFailure = "capacity_exceeded"
	FailureConfiguration JobFailure = "configuration_conflict"
	FailureTemporary     JobFailure = "temporary_database"
)

func (f JobFailure) Valid() bool {
	switch f {
	case FailureContract, FailureIntegrity, FailureCapacity, FailureConfiguration, FailureTemporary:
		return true
	}
	return false
}
