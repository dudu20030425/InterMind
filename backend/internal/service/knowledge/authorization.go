package knowledge

import domain "ai-eino-interview-agent/internal/domain/knowledge"

// Authorize is the same policy used by Router and SourceRegistry. Resource
// existence, disabled state and a different owner are deliberately indistinct.
func Authorize(p Principal, scope domain.KnowledgeScope, registry *Registry) error {
	_, err := authorizedRegistration(p, scope, registry)
	return err
}

func authorizedRegistration(p Principal, scope domain.KnowledgeScope, registry *Registry) (Registration, error) {
	if err := p.Validate(); err != nil {
		return Registration{}, err
	}
	if scope.Validate() != nil {
		return Registration{}, ErrInvalidRequest
	}
	if registry == nil || registry.records == nil {
		return Registration{}, ErrInvalidConfig
	}
	e, exists := registry.records[scope]
	if !exists || !e.Enabled || !e.Scope.Equal(scope) {
		return Registration{}, ErrAccessDenied
	}
	if e.Scope.Type == domain.PrivateProject && p.UserID != e.Scope.OwnerID {
		return Registration{}, ErrAccessDenied
	}
	return e, nil
}
