package reporting

import (
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	"os"
	"testing"
)

func TestReportDeploymentConfiguration(t *testing.T) {
	for _, tc := range []struct {
		value string
		valid bool
		mode  repo.ReportDeploymentMode
	}{{"mixed", true, repo.ReportsMixed}, {"legacy_only", true, repo.ReportsLegacyOnly}, {"", false, ""}, {"Mixed", false, ""}, {" legacy_only ", false, ""}, {"unknown", false, ""}} {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv(DeploymentModeEnvironment, tc.value)
			m, e := DeploymentModeFromEnvironment()
			if (e == nil) != tc.valid || m != tc.mode {
				t.Fatalf("%q -> %q %v", tc.value, m, e)
			}
		})
	}
	t.Setenv(DeploymentModeEnvironment, "temporary")
	_ = os.Unsetenv(DeploymentModeEnvironment)
	m, e := DeploymentModeFromEnvironment()
	if e != nil || m != repo.ReportsMixed {
		t.Fatal("absent configuration must preserve safe mixed mode")
	}
}
