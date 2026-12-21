package interviewpersistence

import (
	"encoding/json"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

func validateProjectBinding(owner OwnerKey, binding *fv.TrustedProjectBinding) error {
	if binding == nil {
		return nil
	}
	if binding.OwnerID != owner.UserID || binding.Validate() != nil {
		return ErrInvalid
	}
	return nil
}

func projectBindingFromJournal(j commandJournal, owner OwnerKey) (*fv.TrustedProjectBinding, error) {
	var binding *fv.TrustedProjectBinding
	foundCreate := false
	for _, command := range j.Commands {
		if command.Kind != "create" {
			continue
		}
		if foundCreate {
			return nil, ErrCorruptState
		}
		foundCreate = true
		var request struct {
			Body json.RawMessage `json:"body"`
		}
		if json.Unmarshal([]byte(command.Request), &request) != nil || len(request.Body) == 0 {
			return nil, ErrCorruptState
		}
		var created CreateCommand
		if json.Unmarshal(request.Body, &created) != nil {
			return nil, ErrCorruptState
		}
		if created.Project == nil {
			return nil, nil
		}
		if validateProjectBinding(owner, created.Project) != nil {
			return nil, ErrCorruptState
		}
		copy := *created.Project
		binding = &copy
	}
	if !foundCreate {
		return nil, ErrCorruptState
	}
	return binding, nil
}
