package factverification

import (
	"encoding/hex"
	"fmt"
	"strings"
)

// TrustedProjectBinding is assembled only from server-side interview, project
// version, published QuestionBasis and snapshot metadata. The extraction model
// never supplies these fields. Structural validation is not authentication.
const LocalProjectBindingV1 = "local-production-v1"

type TrustedProjectBinding struct {
	OwnerID              uint64 `json:"owner_id"`
	ProjectID            uint64 `json:"project_id"`
	VersionID            uint64 `json:"version_id"`
	SnapshotBuildID      string `json:"snapshot_build_id"`
	SnapshotManifestHash string `json:"snapshot_manifest_hash"`
	Fixture              bool   `json:"fixture"`
	Mode                 string `json:"mode,omitempty"`
}

func (p TrustedProjectBinding) Validate() error {
	if p.OwnerID == 0 || p.ProjectID == 0 || p.VersionID == 0 ||
		!(p.Fixture && p.Mode == "" || !p.Fixture && p.Mode == LocalProjectBindingV1) || !projectHash(p.SnapshotBuildID) ||
		!projectHash(p.SnapshotManifestHash) {
		return fmt.Errorf("project binding: available project binding is incomplete")
	}
	return nil
}

type ProjectAvailabilityStatus string

const (
	ProjectNotChecked      ProjectAvailabilityStatus = "not_checked"
	ProjectAvailable       ProjectAvailabilityStatus = "available"
	ProjectUnbound         ProjectAvailabilityStatus = "unbound"
	ProjectNotReady        ProjectAvailabilityStatus = "not_ready"
	ProjectUnauthorized    ProjectAvailabilityStatus = "unauthorized"
	ProjectVersionMismatch ProjectAvailabilityStatus = "version_mismatch"
	ProjectCheckFailed     ProjectAvailabilityStatus = "check_failed"
)

func (s ProjectAvailabilityStatus) Valid() bool {
	switch s {
	case ProjectNotChecked, ProjectAvailable, ProjectUnbound, ProjectNotReady, ProjectUnauthorized, ProjectVersionMismatch, ProjectCheckFailed:
		return true
	default:
		return false
	}
}

// PrivateProjectAvailability is an input fact, not permission inferred from a
// candidate answer. Fixture=true only identifies an offline engineering check.
type PrivateProjectAvailability struct {
	Status  ProjectAvailabilityStatus `json:"status"`
	Project TrustedProjectBinding     `json:"project"`
}

func (p PrivateProjectAvailability) Validate() error {
	if !p.Status.Valid() {
		return fmt.Errorf("project availability: invalid status")
	}
	if p.Status == ProjectUnbound {
		if p.Project != (TrustedProjectBinding{}) {
			return fmt.Errorf("project availability: unbound binding must be empty")
		}
		return nil
	}
	if p.Status != ProjectAvailable {
		return nil
	}
	if err := p.Project.Validate(); err != nil {
		return fmt.Errorf("project availability: available project binding is incomplete")
	}
	return nil
}

func projectHash(value string) bool {
	b, err := hex.DecodeString(value)
	return err == nil && len(b) == 32 && value == strings.ToLower(value)
}
