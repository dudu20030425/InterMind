package knowledge

import "fmt"

type Authority string
type ApprovalStatus string

const (
	AuthorityOfficial         Authority      = "official"
	AuthorityCuratedSecondary Authority      = "curated_secondary"
	AuthorityProjectInternal  Authority      = "project_internal"
	AuthorityUnknown          Authority      = "unknown"
	ApprovalPending           ApprovalStatus = "pending"
	ApprovalApproved          ApprovalStatus = "approved"
	ApprovalRevoked           ApprovalStatus = "revoked"
)

// SourceID identifies one logical document, not an entire publisher: the v1
// DocumentID protocol derives identity from Scope and SourceID alone.
// URI is a declared locator; validation never resolves or fetches it.
type SourceRecord struct {
	SourceID       string         `json:"source_id"`
	Scope          KnowledgeScope `json:"scope"`
	Title          string         `json:"title"`
	URI            string         `json:"uri"`
	Authority      Authority      `json:"authority"`
	ApprovalStatus ApprovalStatus `json:"approval_status"`
}

func (s SourceRecord) Validate() error {
	if err := s.Scope.Validate(); err != nil {
		return fmt.Errorf("scope: %w", err)
	}
	for _, f := range []struct{ name, value string }{
		{"source_id", s.SourceID}, {"title", s.Title}, {"uri", s.URI},
	} {
		if err := text(f.name, f.value); err != nil {
			return err
		}
	}
	switch s.Authority {
	case AuthorityOfficial, AuthorityCuratedSecondary, AuthorityUnknown:
	case AuthorityProjectInternal:
		if s.Scope.Type == PublicTechnical {
			return fmt.Errorf("authority: project_internal cannot belong to public_technical")
		}
	default:
		return fmt.Errorf("authority: unsupported source authority")
	}
	switch s.ApprovalStatus {
	case ApprovalPending, ApprovalApproved, ApprovalRevoked:
	default:
		return fmt.Errorf("approval_status: unsupported approval status")
	}
	return nil
}

// ValidateForEvidence checks declared eligibility, not real approval authority.
// Public evidence permits official/curated sources; private evidence requires
// project_internal. Other well-formed private records may be registered but
// are not eligible evidence under this v1 policy.
func (s SourceRecord) ValidateForEvidence() error {
	if err := s.Validate(); err != nil {
		return err
	}
	if s.ApprovalStatus != ApprovalApproved {
		return fmt.Errorf("approval_status: evidence requires approved")
	}
	if s.Scope.Type == PublicTechnical && (s.Authority == AuthorityOfficial || s.Authority == AuthorityCuratedSecondary) ||
		s.Scope.Type == PrivateProject && s.Authority == AuthorityProjectInternal {
		return nil
	}
	return fmt.Errorf("authority: source is not eligible for evidence in this scope")
}
