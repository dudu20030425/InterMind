package knowledge_test

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

func sources() []domain.SourceRecord {
	return []domain.SourceRecord{
		{Scope: public(), SourceID: "doc:one", Title: "Manual", URI: "fixture:one/rev1", Authority: domain.AuthorityOfficial, ApprovalStatus: domain.ApprovalApproved},
		{Scope: private(), SourceID: "doc:one", Title: "PRIVATE_TITLE_MARKER", URI: "fixture:PRIVATE_URI_MARKER", Authority: domain.AuthorityProjectInternal, ApprovalStatus: domain.ApprovalApproved},
	}
}
func sourceRegistry(t *testing.T, r *access.Registry, s []domain.SourceRecord) *access.SourceRegistry {
	t.Helper()
	v, e := access.NewSourceRegistry(r, s)
	if e != nil {
		t.Fatal(e)
	}
	return v
}

func TestSourceRegistration(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func([]domain.SourceRecord) []domain.SourceRecord
	}{
		{"duplicate", func(s []domain.SourceRecord) []domain.SourceRecord { return append(s, s[0]) }},
		{"duplicate_changed_metadata", func(s []domain.SourceRecord) []domain.SourceRecord { v := s[0]; v.Title = "other"; return append(s, v) }},
		{"unknown_kb", func(s []domain.SourceRecord) []domain.SourceRecord { s[0].Scope.KnowledgeBaseID = "other"; return s }},
		{"missing_source", func(s []domain.SourceRecord) []domain.SourceRecord { s[0].SourceID = ""; return s }},
		{"scope", func(s []domain.SourceRecord) []domain.SourceRecord { s[0].Scope.Type = "bad"; return s }},
		{"public_internal", func(s []domain.SourceRecord) []domain.SourceRecord {
			s[0].Authority = domain.AuthorityProjectInternal
			return s
		}},
		{"invalid_approval", func(s []domain.SourceRecord) []domain.SourceRecord { s[0].ApprovalStatus = "bad"; return s }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			v, e := access.NewSourceRegistry(registry(t), tt.mutate(sources()))
			requireError(t, e, access.ErrInvalidConfig)
			if v != nil {
				t.Fatal("partial source snapshot returned")
			}
		})
	}
	r := registry(t)
	s := sourceRegistry(t, r, sources())
	for _, scope := range []domain.KnowledgeScope{public(), private()} {
		v, e := s.Lookup(access.Principal{UserID: 7}, scope, "doc:one")
		if e != nil || v.Scope != scope {
			t.Fatal("same ID not scoped", e)
		}
	}
	e := entries()
	e[1].Enabled = false
	disabled, err := access.NewRegistry(e)
	if err != nil {
		t.Fatal(err)
	}
	s = sourceRegistry(t, disabled, sources())
	v, err := s.Lookup(access.Principal{UserID: 7}, private(), "doc:one")
	requireError(t, err, access.ErrAccessDenied)
	if v != (domain.SourceRecord{}) {
		t.Fatal("disabled data returned")
	}
}

func TestSourceEligibilityUsesTrustedSnapshot(t *testing.T) {
	for _, tt := range []struct {
		name      string
		scope     domain.KnowledgeScope
		authority domain.Authority
		approval  domain.ApprovalStatus
		ok        bool
	}{
		{"official", public(), domain.AuthorityOfficial, domain.ApprovalApproved, true},
		{"curated", public(), domain.AuthorityCuratedSecondary, domain.ApprovalApproved, true},
		{"pending", public(), domain.AuthorityOfficial, domain.ApprovalPending, false},
		{"revoked", public(), domain.AuthorityOfficial, domain.ApprovalRevoked, false},
		{"unknown", public(), domain.AuthorityUnknown, domain.ApprovalApproved, false},
		{"private_internal", private(), domain.AuthorityProjectInternal, domain.ApprovalApproved, true},
		{"private_official", private(), domain.AuthorityOfficial, domain.ApprovalApproved, false},
		{"private_curated", private(), domain.AuthorityCuratedSecondary, domain.ApprovalApproved, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			v := sources()[0]
			v.Scope = tt.scope
			v.Authority = tt.authority
			v.ApprovalStatus = tt.approval
			s := sourceRegistry(t, registry(t), []domain.SourceRecord{v})
			p := access.Principal{UserID: 7}
			found, e := s.Lookup(p, v.Scope, v.SourceID)
			if e != nil || found != v {
				t.Fatal("valid source record unavailable", e)
			}
			eligible, e := s.CheckCandidate(p, v.Scope, v)
			if tt.ok {
				if e != nil || eligible != v {
					t.Fatal(e)
				}
			} else {
				requireError(t, e, access.ErrSourceUnavailable)
				if eligible != (domain.SourceRecord{}) {
					t.Fatal("ineligible record returned as evidence")
				}
			}
		})
	}
}

func TestCandidateCannotOverrideRegistry(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(*domain.SourceRecord)
		want   error
	}{
		{"scope", func(v *domain.SourceRecord) { v.Scope.KnowledgeBaseID = "other" }, access.ErrSourceMismatch},
		{"source_id", func(v *domain.SourceRecord) { v.SourceID = "other" }, access.ErrSourceUnavailable},
		{"title", func(v *domain.SourceRecord) { v.Title = "forged" }, access.ErrSourceMismatch},
		{"uri", func(v *domain.SourceRecord) { v.URI = "fixture:forged" }, access.ErrSourceMismatch},
		{"approval", func(v *domain.SourceRecord) { v.ApprovalStatus = domain.ApprovalPending }, access.ErrSourceMismatch},
		{"authority", func(v *domain.SourceRecord) { v.Authority = domain.AuthorityCuratedSecondary }, access.ErrSourceMismatch},
		{"invalid", func(v *domain.SourceRecord) { v.Title = "" }, access.ErrInvalidRequest},
	} {
		t.Run(tt.name, func(t *testing.T) {
			trusted := sources()[0]
			s := sourceRegistry(t, registry(t), []domain.SourceRecord{trusted})
			candidate := trusted
			tt.mutate(&candidate)
			before := candidate
			v, e := s.CheckCandidate(access.Principal{UserID: 7}, public(), candidate)
			requireError(t, e, tt.want)
			if v != (domain.SourceRecord{}) || candidate != before {
				t.Fatal("mismatch returned data or mutated candidate")
			}
			v, e = s.Lookup(access.Principal{UserID: 7}, public(), trusted.SourceID)
			if e != nil || v != trusted {
				t.Fatal("trusted record overwritten")
			}
		})
	}
	for _, kind := range []string{"approved", "official"} {
		t.Run("forge_"+kind, func(t *testing.T) {
			v := sources()[0]
			if kind == "approved" {
				v.ApprovalStatus = domain.ApprovalPending
			} else {
				v.Authority = domain.AuthorityUnknown
			}
			s := sourceRegistry(t, registry(t), []domain.SourceRecord{v})
			forged := v
			forged.ApprovalStatus = domain.ApprovalApproved
			forged.Authority = domain.AuthorityOfficial
			out, e := s.CheckCandidate(access.Principal{UserID: 7}, public(), forged)
			requireError(t, e, access.ErrSourceMismatch)
			if out != (domain.SourceRecord{}) {
				t.Fatal("forged source accepted")
			}
		})
	}
}

func TestSourceAccessPrecedesLookup(t *testing.T) {
	s := sourceRegistry(t, registry(t), sources())
	for _, scope := range []domain.KnowledgeScope{private(), {Type: domain.PrivateProject, KnowledgeBaseID: "KB-A", OwnerID: 7, ProjectID: "missing"}} {
		for _, id := range []string{"doc:one", "absent", "", "\xff"} {
			v, e := s.Lookup(access.Principal{UserID: 8}, scope, id)
			requireError(t, e, access.ErrAccessDenied)
			if v != (domain.SourceRecord{}) {
				t.Fatal("source disclosed before authorization")
			}
			if e.Error() != access.ErrAccessDenied.Error() {
				t.Fatal("existence detail disclosed")
			}
			candidate := sources()[1]
			candidate.SourceID = id
			v, e = s.CheckCandidate(access.Principal{UserID: 8}, scope, candidate)
			requireError(t, e, access.ErrAccessDenied)
			if v != (domain.SourceRecord{}) {
				t.Fatal("candidate disclosed source")
			}
		}
	}
	for _, tt := range []struct {
		id   string
		want error
	}{{"absent", access.ErrSourceUnavailable}, {"", access.ErrInvalidRequest}, {"\xff", access.ErrInvalidRequest}} {
		_, e := s.Lookup(access.Principal{UserID: 7}, public(), tt.id)
		requireError(t, e, tt.want)
	}
	var nilRegistry *access.SourceRegistry
	_, e := nilRegistry.Lookup(access.Principal{}, private(), "doc:one")
	requireError(t, e, access.ErrUnauthenticated)
	_, e = nilRegistry.CheckCandidate(access.Principal{UserID: 7}, public(), sources()[0])
	requireError(t, e, access.ErrInvalidConfig)
	_, e = s.Lookup(access.Principal{}, public(), "doc:one")
	requireError(t, e, access.ErrUnauthenticated)
}

func TestSourceSnapshotOwnership(t *testing.T) {
	r := registry(t)
	original := sources()
	s := sourceRegistry(t, r, original)
	want := original[1]
	original[1].URI = "fixture:changed"
	original[1].ApprovalStatus = domain.ApprovalRevoked
	p := access.Principal{UserID: 7}
	v, e := s.CheckCandidate(p, private(), want)
	if e != nil || v != want {
		t.Fatal("input slice changed snapshot", e)
	}
	v.Title = "changed"
	v.Scope.OwnerID = 8
	empty, e := access.NewRegistry(nil)
	if e != nil {
		t.Fatal(e)
	}
	*r = *empty
	after, e := s.CheckCandidate(p, private(), want)
	if e != nil || after != want {
		t.Fatal("returned record or registry reference changed snapshot", e)
	}
}

func TestConcurrentPublicAndPrivateReads(t *testing.T) {
	r := registry(t)
	router := router(t, r)
	s := sourceRegistry(t, r, sources())
	const n = 48
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			for j := 0; j < 8; j++ {
				scope := public()
				p := access.Principal{UserID: 8}
				sourceIndex := 0
				if i%2 == 0 {
					scope = private()
					p.UserID = 7
					sourceIndex = 1
				}
				v, e := router.Resolve(p, scope)
				if e != nil || v.Scope != scope {
					errs[i] = fmt.Errorf("route failed")
					return
				}
				source, e := s.CheckCandidate(p, scope, sources()[sourceIndex])
				if e != nil || source.Scope != scope {
					errs[i] = fmt.Errorf("source failed")
					return
				}
				v.Collection = "local-change"
				source.Title = "local-change"
			}
		}(i)
	}
	close(start)
	wg.Wait()
	for _, e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
}

func TestErrorsAreClassifiableAndDoNotEchoInputs(t *testing.T) {
	for _, err := range []error{access.ErrInvalidRequest, access.ErrUnauthenticated, access.ErrAccessDenied, access.ErrInvalidConfig, access.ErrSourceUnavailable, access.ErrSourceMismatch} {
		if !errors.Is(fmt.Errorf("boundary: %w", err), err) {
			t.Fatal("error identity lost")
		}
		for _, marker := range []string{"PRIVATE_PROJECT_MARKER", "PRIVATE_COLLECTION_MARKER", "PRIVATE_TITLE_MARKER", "PRIVATE_URI_MARKER"} {
			if strings.Contains(err.Error(), marker) {
				t.Fatal("error leaked sensitive marker")
			}
		}
	}
	bad := entries()
	bad[0].Collection = "PRIVATE_STORAGE_MARKER!"
	_, e := access.NewRegistry(bad)
	if e == nil || strings.Contains(e.Error(), "PRIVATE_STORAGE_MARKER") {
		t.Fatal("config error echoed storage name")
	}
}
