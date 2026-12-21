// Package knowledge provides offline, read-only access policy and routing.
// It performs no user authentication, network IO or vector retrieval.
package knowledge

// Principal is supplied ONLY by an upstream trusted authentication boundary.
// Constructing or decoding this ordinary Go value does not authenticate a user.
// Scope.OwnerID, query text and document metadata must never supply this ID.
// There is no admin role, anonymous mode or fallback identity.
type Principal struct {
	UserID uint64
}

func (p Principal) Validate() error {
	if p.UserID == 0 {
		return ErrUnauthenticated
	}
	return nil
}
