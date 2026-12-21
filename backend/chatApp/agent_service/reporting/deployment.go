package reporting

import (
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	"os"
)

const DeploymentModeEnvironment = "OPTIMIZATION01_REPORT_DEPLOYMENT_MODE"

// Absent configuration preserves the safe mixed/structured baseline. Explicit
// legacy_only attests NEVER structured, independent of the interview switch.
// Empty/unknown values fail before acquiring a DB or creating a model client.
func DeploymentModeFromEnvironment() (repo.ReportDeploymentMode, error) {
	v, ok := os.LookupEnv(DeploymentModeEnvironment)
	if !ok {
		return repo.ReportsMixed, nil
	}
	return repo.ParseReportDeploymentMode(v)
}
