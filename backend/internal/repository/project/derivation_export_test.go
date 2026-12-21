package project

import "testing"

// Test-only SQL telemetry for cross-layer experiments; no production API.
func NewDerivedTestRepository(t *testing.T) (*MySQL, func() []string) {
	r, m := setup(t)
	return r, func() []string { return append([]string(nil), m.queries...) }
}
