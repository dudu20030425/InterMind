package knowledge

// Immutable error identities support errors.Is without mutable global state.
// Messages never contain caller input, source data or physical storage names.
type accessError string

func (e accessError) Error() string { return string(e) }

const (
	ErrInvalidRequest    accessError = "knowledge: invalid request"
	ErrUnauthenticated   accessError = "knowledge: unauthenticated"
	ErrAccessDenied      accessError = "knowledge: resource inaccessible"
	ErrInvalidConfig     accessError = "knowledge: invalid registry configuration"
	ErrSourceUnavailable accessError = "knowledge: source unavailable for evidence"
	ErrSourceMismatch    accessError = "knowledge: candidate source differs from registry"
)
