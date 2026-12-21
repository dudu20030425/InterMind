package knowledge_test

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
)

func public() domain.KnowledgeScope {
	return domain.KnowledgeScope{Type: domain.PublicTechnical, KnowledgeBaseID: "KB-A"}
}
func private() domain.KnowledgeScope {
	return domain.KnowledgeScope{Type: domain.PrivateProject, KnowledgeBaseID: "KB-A", OwnerID: 7, ProjectID: "PRIVATE_PROJECT_MARKER"}
}
func entries() []access.Registration {
	return []access.Registration{
		{Scope: public(), Enabled: true, Database: "storage_db", Collection: "public_docs"},
		{Scope: private(), Enabled: true, Database: "storage_db", Collection: "PRIVATE_COLLECTION_MARKER"},
	}
}
func registry(t *testing.T) *access.Registry {
	t.Helper()
	r, err := access.NewRegistry(entries())
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func router(t *testing.T, r *access.Registry) *access.Router {
	t.Helper()
	v, err := access.NewRouter(r)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func requireError(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("error=%v, want %v", err, want)
	}
}

func TestAuthorizeAndRoute(t *testing.T) {
	for _, tt := range []struct {
		name   string
		user   uint64
		mutate func(*domain.KnowledgeScope, *[]access.Registration)
		err    error
	}{
		{"owner", 7, func(*domain.KnowledgeScope, *[]access.Registration) {}, nil},
		{"public_other_user", math.MaxUint64, func(s *domain.KnowledgeScope, _ *[]access.Registration) { *s = public() }, nil},
		{"public_anonymous", 0, func(s *domain.KnowledgeScope, _ *[]access.Registration) { *s = public() }, access.ErrUnauthenticated},
		{"private_anonymous", 0, func(*domain.KnowledgeScope, *[]access.Registration) {}, access.ErrUnauthenticated},
		{"cross_owner", 8, func(*domain.KnowledgeScope, *[]access.Registration) {}, access.ErrAccessDenied},
		{"unregistered_owner_same_kb", 8, func(s *domain.KnowledgeScope, _ *[]access.Registration) { s.OwnerID = 8 }, access.ErrAccessDenied},
		{"unregistered_project_same_owner_kb", 7, func(s *domain.KnowledgeScope, _ *[]access.Registration) { s.ProjectID = "other" }, access.ErrAccessDenied},
		{"disabled", 7, func(_ *domain.KnowledgeScope, e *[]access.Registration) { (*e)[1].Enabled = false }, access.ErrAccessDenied},
		{"unknown_kb", 7, func(s *domain.KnowledgeScope, _ *[]access.Registration) { s.KnowledgeBaseID = "other" }, access.ErrAccessDenied},
		{"case_sensitive_kb", 7, func(s *domain.KnowledgeScope, _ *[]access.Registration) { s.KnowledgeBaseID = "kb-a" }, access.ErrAccessDenied},
		{"invalid_type", 7, func(s *domain.KnowledgeScope, _ *[]access.Registration) { s.Type = "unknown" }, access.ErrInvalidRequest},
		{"invalid_scope", 7, func(s *domain.KnowledgeScope, _ *[]access.Registration) { s.OwnerID = 0 }, access.ErrInvalidRequest},
		{"no_type_fallback", 7, func(s *domain.KnowledgeScope, _ *[]access.Registration) { s.Type = domain.PublicTechnical }, access.ErrInvalidRequest},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, e := private(), entries()
			tt.mutate(&s, &e)
			r, err := access.NewRegistry(e)
			if err != nil {
				t.Fatal(err)
			}
			before := s
			p := access.Principal{UserID: tt.user}
			requireError(t, access.Authorize(p, s, r), tt.err)
			v, err := router(t, r).Resolve(p, s)
			requireError(t, err, tt.err)
			if s != before {
				t.Fatal("scope mutated")
			}
			if tt.err != nil {
				if v != (access.AuthorizedRoute{}) {
					t.Fatal("denial returned a usable route")
				}
				for _, secret := range []string{private().ProjectID, entries()[1].Collection, e[1].Database} {
					if strings.Contains(err.Error(), secret) {
						t.Fatal("denial leaked registry data")
					}
				}
			} else {
				index := 1
				if s == public() {
					index = 0
				}
				want := access.AuthorizedRoute{Scope: s, Database: e[index].Database, Collection: e[index].Collection}
				if v != want {
					t.Fatalf("route mismatch: %v", v)
				}
			}
		})
	}
}

func TestDenyDoesNotRevealExistence(t *testing.T) {
	r := router(t, registry(t))
	p := access.Principal{UserID: 8}
	missing := private()
	missing.ProjectID = "not_registered"
	_, existingErr := r.Resolve(p, private())
	_, missingErr := r.Resolve(p, missing)
	if existingErr != missingErr || existingErr.Error() != missingErr.Error() {
		t.Fatal("existence oracle")
	}
	if !errors.Is(existingErr, access.ErrAccessDenied) {
		t.Fatal(existingErr)
	}
}

func TestInvalidDependenciesAndEmptyRegistry(t *testing.T) {
	for _, r := range []*access.Registry{nil, {}} {
		requireError(t, access.Authorize(access.Principal{UserID: 7}, public(), r), access.ErrInvalidConfig)
		v, e := access.NewRouter(r)
		requireError(t, e, access.ErrInvalidConfig)
		if v != nil {
			t.Fatal("invalid router returned")
		}
		_, e = access.NewSourceRegistry(r, nil)
		requireError(t, e, access.ErrInvalidConfig)
	}
	var nilRouter *access.Router
	v, e := nilRouter.Resolve(access.Principal{UserID: 7}, public())
	requireError(t, e, access.ErrInvalidConfig)
	if v != (access.AuthorizedRoute{}) {
		t.Fatal("nil router returned target")
	}
	r, e := access.NewRegistry(nil)
	if e != nil {
		t.Fatal(e)
	}
	requireError(t, access.Authorize(access.Principal{UserID: 7}, public(), r), access.ErrAccessDenied)
	requireError(t, (access.Principal{}).Validate(), access.ErrUnauthenticated)
	requireError(t, (access.Principal{UserID: math.MaxUint64}).Validate(), nil)
	if reflect.TypeOf(access.Principal{}).NumField() != 1 {
		t.Fatal("unexpected privilege fields")
	}
}
