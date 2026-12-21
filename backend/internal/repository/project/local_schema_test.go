package project

import "testing"

func TestIsLocalSchemaName(t *testing.T) {
	for _, name := range []string{"intermind", "interview_opt123_local_test"} {
		if !IsLocalSchemaName(name) {
			t.Fatalf("expected isolated schema %q to be accepted", name)
		}
	}
	for _, name := range []string{"", "interview_agent", "intermind_prod", "INTERMIND"} {
		if IsLocalSchemaName(name) {
			t.Fatalf("expected non-isolated schema %q to be rejected", name)
		}
	}
}
