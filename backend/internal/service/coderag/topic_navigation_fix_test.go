package coderag

import (
	"testing"

	p "ai-eino-interview-agent/internal/domain/project"
)

func TestTopicSourceClassUsesLanguageAndFileCategory(t *testing.T) {
	tests := []struct {
		name   string
		file   p.ProjectFile
		status string
		kind   string
	}{
		{"notes", p.ProjectFile{Path: "notes.txt", Language: "text"}, "documented", "documentation"},
		{"markdown", p.ProjectFile{Path: "docs/implementation.md", Language: "markdown"}, "documented", "documentation"},
		{"rst", p.ProjectFile{Path: "docs/design.rst", Language: "text"}, "documented", "documentation"},
		{"dependency", p.ProjectFile{Path: "go.mod", Language: "go-module"}, "candidate", "dependency"},
		{"go", p.ProjectFile{Path: "internal/service.go", Language: "go", ParseStatus: p.ParseFallback}, "observed", "source"},
		{"python_fallback", p.ProjectFile{Path: "service.py", Language: "python", ParseStatus: p.ParseFallback}, "observed", "source"},
		{"config", p.ProjectFile{Path: "config.yaml", Language: "yaml"}, "observed", "configuration"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, kind := topicSourceClass(tt.file)
			if string(status) != tt.status || string(kind) != tt.kind {
				t.Fatalf("got %s/%s, want %s/%s", status, kind, tt.status, tt.kind)
			}
		})
	}
}
