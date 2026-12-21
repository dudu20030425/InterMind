package mianshi

import (
	"context"
	"errors"
	"strings"
	"testing"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	d "ai-eino-interview-agent/internal/domain/coderag"
)

func productionCampusTestRequest(kind, domain string) ProjectOptimizationRequest {
	return ProjectOptimizationRequest{
		UserID: 7, ReportID: 11, SessionID: "campus-production-gate",
		Type: kind, Domain: domain,
		Binding: &fv.TrustedProjectBinding{
			OwnerID: 7, ProjectID: 12, VersionID: 13,
			SnapshotBuildID:      strings.Repeat("a", 64),
			SnapshotManifestHash: strings.Repeat("b", 64),
			Mode:                 fv.LocalProjectBindingV1,
		},
		Transport: &stage63TransportStub{},
	}
}

func TestProductionProjectFactoryAcceptsCampusAndPythonGates(t *testing.T) {
	factory := &productionProjectOptimizationFactory{}
	for _, tc := range []struct {
		name, kind, domain string
		allowed            bool
	}{
		{"campus", "综合面试", "校招简历面试", true},
		{"python specialized", "专项面试", "Python", true},
		{"social remains outside this patch gate", "综合面试", "社招简历面试", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := factory.BuildProjectInterview(
				context.Background(),
				productionCampusTestRequest(tc.kind, tc.domain),
			)
			if tc.allowed {
				if errors.Is(err, ErrProjectOptimizationUnavailable) || !errors.Is(err, d.ErrAuthorization) {
					t.Fatalf("allowed request failed at the factory gate: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrProjectOptimizationUnavailable) {
				t.Fatalf("unexpectedly allowed request: %v", err)
			}
		})
	}
}
