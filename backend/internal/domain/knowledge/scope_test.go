package knowledge

import (
	"math"
	"testing"
)

func publicScope() KnowledgeScope {
	return KnowledgeScope{Type: PublicTechnical, KnowledgeBaseID: "KB-A"}
}

func privateScope() KnowledgeScope {
	return KnowledgeScope{Type: PrivateProject, KnowledgeBaseID: "KB-A", OwnerID: 7, ProjectID: "Project-A"}
}

func TestKnowledgeScope(t *testing.T) {
	for _, tt := range []struct {
		name string
		s    KnowledgeScope
		ok   bool
	}{
		{"public", publicScope(), true}, {"private", privateScope(), true},
		{"max_owner", KnowledgeScope{PrivateProject, "KB", math.MaxUint64, "P"}, true},
		{"zero", KnowledgeScope{}, false}, {"unknown", KnowledgeScope{Type: "PUBLIC", KnowledgeBaseID: "KB"}, false},
		{"blank_kb", KnowledgeScope{Type: PublicTechnical, KnowledgeBaseID: " \n"}, false},
		{"bad_utf8", KnowledgeScope{Type: PublicTechnical, KnowledgeBaseID: "\xff"}, false},
		{"public_owner", KnowledgeScope{PublicTechnical, "KB", 1, ""}, false},
		{"public_project", KnowledgeScope{PublicTechnical, "KB", 0, " "}, false},
		{"private_owner", KnowledgeScope{PrivateProject, "KB", 0, "P"}, false},
		{"private_project", KnowledgeScope{PrivateProject, "KB", 1, " "}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before := tt.s
			if err := tt.s.Validate(); (err == nil) != tt.ok {
				t.Fatalf("Validate()=%v, want valid=%v", err, tt.ok)
			}
			if tt.s != before {
				t.Fatal("scope mutated")
			}
		})
	}
}

func TestFullScopeEquality(t *testing.T) {
	s := privateScope()
	for _, tt := range []struct {
		name   string
		change func(*KnowledgeScope)
	}{
		{"type", func(v *KnowledgeScope) { v.Type = PublicTechnical }},
		{"kb_case", func(v *KnowledgeScope) { v.KnowledgeBaseID = "kb-a" }},
		{"owner", func(v *KnowledgeScope) { v.OwnerID++ }},
		{"project", func(v *KnowledgeScope) { v.ProjectID = "Project-B" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			other := s
			tt.change(&other)
			if s.Equal(other) || other.Equal(s) {
				t.Fatal("scope field was ignored")
			}
		})
	}
	if !s.Equal(s) {
		t.Fatal("same scope is unequal")
	}
}
