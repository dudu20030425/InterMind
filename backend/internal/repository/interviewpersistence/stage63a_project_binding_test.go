package interviewpersistence

import (
	"errors"
	"testing"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

func stage63ProjectBinding(owner uint64) *fv.TrustedProjectBinding {
	return &fv.TrustedProjectBinding{
		OwnerID:              owner,
		ProjectID:            9007199254740993,
		VersionID:            9007199254740995,
		SnapshotBuildID:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		SnapshotManifestHash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Fixture:              true,
	}
}

func TestStage63AProjectBindingPersistsAndRestoresFixedVersion(t *testing.T) {
	r, _, k := setup(t)
	binding := stage63ProjectBinding(k.UserID)
	_, err := r.CreateOwnedForReport(testContext, k, CreateCommand{
		CommandID:     "stage63a-create",
		TotalLimit:    20,
		FollowUpLimit: 2,
		Project:       binding,
	})
	if err != nil {
		t.Fatal(err)
	}
	loaded := current(t, r, k)
	if loaded.Project == nil || *loaded.Project != *binding {
		t.Fatalf("restored binding = %#v", loaded.Project)
	}
	if _, err = r.CreateOwnedForReport(testContext, k, CreateCommand{
		CommandID: "stage63a-create", TotalLimit: 20, FollowUpLimit: 2, Project: binding,
	}); err != nil {
		t.Fatalf("exact create retry failed: %v", err)
	}
	changed := stage63ProjectBinding(k.UserID)
	changed.VersionID++
	if _, err = r.CreateOwnedForReport(testContext, k, CreateCommand{
		CommandID: "stage63a-create", TotalLimit: 20, FollowUpLimit: 2, Project: changed,
	}); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("changed binding retry got %v", err)
	}
	binding.ProjectID++
	again := current(t, r, k)
	if again.Project == nil || again.Project.ProjectID == binding.ProjectID {
		t.Fatal("persisted binding tracked mutable input")
	}
}

func TestStage63AOrdinarySessionHasNoProjectBinding(t *testing.T) {
	r, _, k := setup(t)
	create(t, r, k, 2)
	if project := current(t, r, k).Project; project != nil {
		t.Fatalf("ordinary session has project %#v", project)
	}
}

func TestStage63AProjectBindingOwnerMismatchIsRejected(t *testing.T) {
	r, _, k := setup(t)
	_, err := r.CreateOwnedForReport(testContext, k, CreateCommand{
		CommandID:     "stage63a-create",
		TotalLimit:    20,
		FollowUpLimit: 2,
		Project:       stage63ProjectBinding(k.UserID + 1),
	})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("got %v", err)
	}
}
