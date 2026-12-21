package knowledge_test

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"strings"
	"testing"
)

func TestIndependentPrivateScopesWithSameLogicalIDs(t *testing.T) {
	e := entries()
	otherOwner := e[1]
	otherOwner.Scope.OwnerID = 8
	otherOwner.Collection = "owner_eight"
	otherProject := e[1]
	otherProject.Scope.ProjectID = "Project-B"
	otherProject.Collection = "project_b"
	e = append(e, otherOwner, otherProject)
	r, err := access.NewRegistry(e)
	if err != nil {
		t.Fatal(err)
	}
	route := router(t, r)
	var records []domain.SourceRecord
	for _, entry := range e[1:] {
		s := sources()[1]
		s.Scope = entry.Scope
		records = append(records, s)
	}
	s := sourceRegistry(t, r, records)
	for _, entry := range e[1:] {
		p := access.Principal{UserID: entry.Scope.OwnerID}
		v, err := route.Resolve(p, entry.Scope)
		if err != nil || v.Scope != entry.Scope || v.Collection != entry.Collection {
			t.Fatal("logical identity collision", err)
		}
		source, err := s.Lookup(p, entry.Scope, "doc:one")
		if err != nil || source.Scope != entry.Scope {
			t.Fatal("source identity collision", err)
		}
		p.UserID = 9
		v, err = route.Resolve(p, entry.Scope)
		requireError(t, err, access.ErrAccessDenied)
		if v != (access.AuthorizedRoute{}) {
			t.Fatal("cross-owner route exposed")
		}
	}
}

func TestRegistryRejectsAmbiguity(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func([]access.Registration) []access.Registration
	}{
		{"duplicate_scope", func(e []access.Registration) []access.Registration {
			v := e[0]
			v.Collection = "other"
			return append(e, v)
		}},
		{"exact_duplicate", func(e []access.Registration) []access.Registration { return append(e, e[0]) }},
		{"public_private_target", func(e []access.Registration) []access.Registration { e[1].Collection = e[0].Collection; return e }},
		{"private_private_target", func(e []access.Registration) []access.Registration {
			v := e[1]
			v.Scope.ProjectID = "other"
			return append(e, v)
		}},
		{"disabled_target_collision", func(e []access.Registration) []access.Registration {
			e[1].Enabled = false
			e[1].Collection = e[0].Collection
			return e
		}},
		{"invalid_scope", func(e []access.Registration) []access.Registration { e[0].Scope.OwnerID = 1; return e }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, e := access.NewRegistry(tt.mutate(entries()))
			requireError(t, e, access.ErrInvalidConfig)
			if r != nil {
				t.Fatal("partial registry exposed")
			}
		})
	}
}

func TestPhysicalNames(t *testing.T) {
	for _, name := range []string{"", "1bad", "space name", "db.docs", "a/b", "a-b", "a' || true", "集合", "x\x00", "\xff", strings.Repeat("a", 256)} {
		for _, field := range []string{"database", "collection"} {
			t.Run(field+"/"+name, func(t *testing.T) {
				e := entries()
				if field == "database" {
					e[0].Database = name
				} else {
					e[0].Collection = name
				}
				r, err := access.NewRegistry(e)
				requireError(t, err, access.ErrInvalidConfig)
				if r != nil {
					t.Fatal("invalid name registered")
				}
			})
		}
	}
	for _, name := range []string{"default", "_A0", strings.Repeat("a", 255)} {
		e := entries()
		e[0].Database = name
		e[0].Collection = name
		if _, err := access.NewRegistry(e); err != nil {
			t.Fatal("valid ASCII name rejected", err)
		}
	}
	// A physical target is the pair, not a collection name across all databases.
	e := entries()
	e[1].Collection = e[0].Collection
	e[1].Database = "other_db"
	if _, err := access.NewRegistry(e); err != nil {
		t.Fatal("separate database rejected", err)
	}
}

func TestRoutingSnapshotsAndReturnedValues(t *testing.T) {
	e := entries()
	r, err := access.NewRegistry(e)
	if err != nil {
		t.Fatal(err)
	}
	router := router(t, r)
	e[1].Database = "attacker_db"
	e[1].Enabled = false
	e[1].Scope.OwnerID = 8
	p := access.Principal{UserID: 7}
	v, err := router.Resolve(p, private())
	if err != nil {
		t.Fatal(err)
	}
	want := v
	v.Database = "changed"
	v.Collection = "changed"
	v.Scope.OwnerID = 8
	after, err := router.Resolve(p, private())
	if err != nil || after != want {
		t.Fatal("configuration or returned value changed registry")
	}
	// Even replacement of the original registry object cannot affect Router's copy.
	empty, err := access.NewRegistry(nil)
	if err != nil {
		t.Fatal(err)
	}
	*r = *empty
	after, err = router.Resolve(p, private())
	if err != nil || after != want {
		t.Fatal("router retained mutable registry reference")
	}
}
