package knowledge

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"context"
	"errors"
	"reflect"
)

// Service has one fixed configuration snapshot. Its fields are private to
// prevent callers from composing unrelated router/source snapshots per query.
type Service struct {
	router  *Router
	sources *SourceRegistry
	backend RetrievalBackend
}

// nilValue also catches typed-nil implementations of interface dependencies.
func nilValue(v any) bool {
	if v == nil {
		return true
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return r.IsNil()
	default:
		return false
	}
}

func NewService(registrations []Registration, sources []domain.SourceRecord, backend RetrievalBackend) (*Service, error) {
	if nilValue(backend) {
		return nil, ErrInvalidConfig
	}
	registry, err := NewRegistry(registrations)
	if err != nil {
		return nil, err
	}
	router, err := NewRouter(registry)
	if err != nil {
		return nil, err
	}
	trustedSources, err := NewSourceRegistry(registry, sources)
	if err != nil {
		return nil, err
	}
	return &Service{router: router, sources: trustedSources, backend: backend}, nil
}

func (s *Service) Retrieve(ctx context.Context, principal Principal, request domain.RetrievalRequest) (domain.RetrievalResult, error) {
	var zero domain.RetrievalResult
	if s == nil || s.router == nil || s.sources == nil || nilValue(s.backend) {
		return zero, ErrInvalidConfig
	}
	if nilValue(ctx) {
		return zero, ErrInvalidRequest
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if err := principal.Validate(); err != nil {
		return zero, err
	}
	if request.Validate() != nil {
		return zero, ErrInvalidRequest
	}
	route, err := s.router.Resolve(principal, request.Scope)
	if err != nil {
		return zero, err
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	candidate, err := s.backend.Retrieve(ctx, route, request.Query, request.TopK)
	if contextErr := ctx.Err(); contextErr != nil {
		return zero, contextErr
	}
	if err != nil {
		// Keep only stable context identities; never unwrap or echo a raw
		// backend error which may carry private text or physical connection data.
		switch {
		case errors.Is(err, context.Canceled):
			return zero, context.Canceled
		case errors.Is(err, context.DeadlineExceeded):
			return zero, context.DeadlineExceeded
		default:
			return zero, ErrBackendFailure
		}
	}
	// Bound the collection BEFORE copying any candidate-controlled lists.
	if len(candidate.Evidence) > request.TopK {
		return zero, ErrInvalidBackendResult
	}
	switch candidate.Status {
	case domain.RetrievalMatched:
		if len(candidate.Evidence) == 0 {
			return zero, ErrInvalidBackendResult
		}
	case domain.RetrievalNoMatch:
		if len(candidate.Evidence) != 0 {
			return zero, ErrInvalidBackendResult
		}
	default:
		return zero, ErrInvalidBackendResult
	}
	out := cloneResult(candidate)
	if out.ValidateFor(request) != nil {
		return zero, ErrInvalidBackendResult
	}
	for i := range out.Evidence {
		trusted, err := s.sources.CheckCandidate(principal, request.Scope, out.Evidence[i].Source)
		if err != nil {
			return zero, err
		}
		out.Evidence[i].Source = trusted
	}
	if out.ValidateFor(request) != nil {
		return zero, ErrInvalidBackendResult
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	return out, nil
}
