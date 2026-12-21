package knowledge

import "testing"

func TestSourceRecordAndEligibility(t *testing.T) {
	for _, tt := range []struct {
		name     string
		mutate   func(*SourceRecord)
		valid    bool
		eligible bool
	}{
		{"official", func(*SourceRecord) {}, true, true},
		{"curated", func(s *SourceRecord) { s.Authority = AuthorityCuratedSecondary }, true, true},
		{"private_internal", func(s *SourceRecord) { s.Scope = privateScope(); s.Authority = AuthorityProjectInternal }, true, true},
		{"private_unknown", func(s *SourceRecord) { s.Scope = privateScope(); s.Authority = AuthorityUnknown }, true, false},
		{"private_external_record", func(s *SourceRecord) { s.Scope = privateScope() }, true, false},
		{"pending", func(s *SourceRecord) { s.ApprovalStatus = ApprovalPending }, true, false},
		{"revoked", func(s *SourceRecord) { s.ApprovalStatus = ApprovalRevoked }, true, false},
		{"unknown", func(s *SourceRecord) { s.Authority = AuthorityUnknown }, true, false},
		{"public_internal", func(s *SourceRecord) { s.Authority = AuthorityProjectInternal }, false, false},
		{"invalid_scope", func(s *SourceRecord) { s.Scope.OwnerID = 1 }, false, false},
		{"missing_id", func(s *SourceRecord) { s.SourceID = "" }, false, false},
		{"missing_title", func(s *SourceRecord) { s.Title = " \n" }, false, false},
		{"missing_uri", func(s *SourceRecord) { s.URI = "" }, false, false},
		{"uri_utf8", func(s *SourceRecord) { s.URI = "\xff" }, false, false},
		{"authority_enum", func(s *SourceRecord) { s.Authority = "OFFICIAL" }, false, false},
		{"authority_zero", func(s *SourceRecord) { s.Authority = "" }, false, false},
		{"approval_enum", func(s *SourceRecord) { s.ApprovalStatus = "done" }, false, false},
		{"approval_zero", func(s *SourceRecord) { s.ApprovalStatus = "" }, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := fixture().Source
			tt.mutate(&s)
			before := s
			if err := s.Validate(); (err == nil) != tt.valid {
				t.Fatalf("record valid=%v: %v", tt.valid, err)
			}
			if err := s.ValidateForEvidence(); (err == nil) != tt.eligible {
				t.Fatalf("eligible=%v: %v", tt.eligible, err)
			}
			if s != before {
				t.Fatal("source mutated")
			}
		})
	}
}
