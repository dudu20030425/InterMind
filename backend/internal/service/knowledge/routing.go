package knowledge

import domain "ai-eino-interview-agent/internal/domain/knowledge"

// AuthorizedRoute is an ordinary decision value, NOT an unforgeable credential.
// A future adapter must obtain it from the trusted authorization boundary.
// It must not accept a client-decoded route as evidence of authorization.
type AuthorizedRoute struct {
	Scope      domain.KnowledgeScope
	Database   string
	Collection string
}

type Router struct{ registry Registry }

func NewRouter(registry *Registry) (*Router, error) {
	r, err := snapshot(registry)
	if err != nil {
		return nil, err
	}
	return &Router{registry: r}, nil
}

// Resolve authorizes before returning any physical name. No separate public
// lookup permits callers to select a database/collection ahead of this check.
func (r *Router) Resolve(p Principal, scope domain.KnowledgeScope) (AuthorizedRoute, error) {
	var registry *Registry
	if r != nil {
		registry = &r.registry
	}
	e, err := authorizedRegistration(p, scope, registry)
	if err != nil {
		return AuthorizedRoute{}, err
	}
	return AuthorizedRoute{Scope: e.Scope, Database: e.Database, Collection: e.Collection}, nil
}
