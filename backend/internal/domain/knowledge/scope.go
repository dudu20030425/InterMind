// Package knowledge defines offline knowledge contracts and deterministic
// validation. Resource ownership is not caller authentication or authorization.
package knowledge

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

type KnowledgeBaseType string

const (
	PublicTechnical KnowledgeBaseType = "public_technical"
	PrivateProject  KnowledgeBaseType = "private_project"
)

type KnowledgeScope struct {
	Type            KnowledgeBaseType `json:"type"`
	KnowledgeBaseID string            `json:"knowledge_base_id"`
	OwnerID         uint64            `json:"owner_id"`
	ProjectID       string            `json:"project_id"`
}

func text(field, value string) error {
	if !utf8.ValidString(value) || strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s: requires nonblank UTF-8 text", field)
	}
	return nil
}

func (s KnowledgeScope) Validate() error {
	if err := text("knowledge_base_id", s.KnowledgeBaseID); err != nil {
		return err
	}
	switch s.Type {
	case PublicTechnical:
		if s.OwnerID != 0 || s.ProjectID != "" {
			return fmt.Errorf("scope: public_technical requires zero owner_id and empty project_id")
		}
	case PrivateProject:
		if s.OwnerID == 0 {
			return fmt.Errorf("owner_id: private_project requires a positive owner")
		}
		if err := text("project_id", s.ProjectID); err != nil {
			return err
		}
	default:
		return fmt.Errorf("type: unsupported knowledge base type")
	}
	return nil
}

// Equal compares every ownership field byte-for-byte, without normalization.
// Equality alone does not validate either operand or authorize a caller.
func (s KnowledgeScope) Equal(other KnowledgeScope) bool { return s == other }
