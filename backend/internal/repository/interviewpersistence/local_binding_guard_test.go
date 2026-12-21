package interviewpersistence

import (
	"errors"
	"strings"
	"testing"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

func TestLocalProjectBindingModeAuthorizesValidatedJournalWrite(t *testing.T) {
	b := &fv.TrustedProjectBinding{OwnerID: 9, ProjectID: 12, VersionID: 13, SnapshotBuildID: strings.Repeat("a", 64), SnapshotManifestHash: strings.Repeat("b", 64), Mode: fv.LocalProjectBindingV1}
	owner := OwnerKey{UserID: 9, ReportID: 2, SessionID: "synthetic"}
	if err := b.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := validateProjectBinding(owner, b); err != nil {
		t.Fatalf("validated production binding rejected: %v", err)
	}
	b.Fixture = true
	if b.Validate() == nil {
		t.Fatal("ambiguous production/fixture binding accepted")
	}
	if err := validateProjectBinding(owner, b); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ambiguous production/fixture binding accepted: %v", err)
	}
	b.Mode = ""
	if err := validateProjectBinding(owner, b); err != nil {
		t.Fatalf("historic fixture rejected: %v", err)
	}
}
