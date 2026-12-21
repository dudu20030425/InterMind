package mianshi

import (
	"context"
	"sync"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	projectservice "ai-eino-interview-agent/internal/service/project"
)

// ProjectInterviewRuntime is configured only after the Opt2 project runtime
// itself has passed its startup gates. A nil runtime keeps project interviews
// closed while ordinary interviews remain unchanged.
type ProjectInterviewRuntime interface {
	ResolveVersion(context.Context, uint64, uint64, uint64) (*fv.TrustedProjectBinding, error)
	PersistSession(context.Context, uint64, uint64, string, *fv.TrustedProjectBinding) error
}

var projectInterviewRuntime struct {
	sync.RWMutex
	value ProjectInterviewRuntime
}

func ConfigureProjectInterviewRuntime(runtime ProjectInterviewRuntime) {
	projectInterviewRuntime.Lock()
	projectInterviewRuntime.value = runtime
	projectInterviewRuntime.Unlock()
}

func CurrentProjectInterviewRuntime() ProjectInterviewRuntime {
	projectInterviewRuntime.RLock()
	defer projectInterviewRuntime.RUnlock()
	return projectInterviewRuntime.value
}

var _ ProjectInterviewRuntime = (*projectservice.ProjectInterviewRuntime)(nil)
