package factverification

import "testing"

func TestPrivateProjectAvailabilityContract(t *testing.T) {
	valid := PrivateProjectAvailability{
		Status: ProjectAvailable,
		Project: TrustedProjectBinding{
			OwnerID: 1, ProjectID: 2, VersionID: 3, Fixture: true,
			SnapshotBuildID:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			SnapshotManifestHash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		},
	}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		value PrivateProjectAvailability
	}{
		{"bad_status", PrivateProjectAvailability{Status: "unknown"}},
		{"available_without_fixture", PrivateProjectAvailability{Status: ProjectAvailable, Project: valid.Project}},
		{"unbound_with_binding", PrivateProjectAvailability{Status: ProjectUnbound, Project: valid.Project}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := tc.value
			if tc.name == "available_without_fixture" {
				value.Project.Fixture = false
			}
			if err := value.Validate(); err == nil {
				t.Fatal("invalid availability accepted")
			}
		})
	}
}
