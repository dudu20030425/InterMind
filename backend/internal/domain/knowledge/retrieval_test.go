package knowledge

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func TestRetrievalRequest(t *testing.T) {
	for _, tt := range []struct {
		name  string
		query string
		topK  int
		valid bool
	}{
		{"one", "技术问题", 1, true}, {"twenty", "技术问题", 20, true},
		{"empty", "", 1, false}, {"blank", " \n", 1, false},
		{"utf8", "\xff", 1, false}, {"max_bytes", strings.Repeat("a", 4096), 1, true},
		{"too_long", strings.Repeat("a", 4097), 1, false},
		{"multibyte_bytes", strings.Repeat("中", 1366), 1, false},
		{"top_zero", "q", 0, false}, {"top_negative", "q", -1, false}, {"top_high", "q", 21, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := RetrievalRequest{tt.query, publicScope(), tt.topK}
			before := r
			if err := r.Validate(); (err == nil) != tt.valid {
				t.Fatalf("valid=%v: %v", tt.valid, err)
			}
			if r != before {
				t.Fatal("request mutated")
			}
		})
	}
	if (RetrievalRequest{"q", KnowledgeScope{}, 1}).Validate() == nil {
		t.Fatal("invalid scope accepted")
	}
}

func TestRetrievalResult(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(*RetrievalResult, *RetrievalRequest)
		valid  bool
	}{
		{"matched", func(*RetrievalResult, *RetrievalRequest) {}, true},
		{"no_match_nil", func(r *RetrievalResult, _ *RetrievalRequest) { r.Status = RetrievalNoMatch; r.Evidence = nil }, true},
		{"no_match_empty", func(r *RetrievalResult, _ *RetrievalRequest) { r.Status = RetrievalNoMatch; r.Evidence = []Evidence{} }, true},
		{"matched_empty", func(r *RetrievalResult, _ *RetrievalRequest) { r.Evidence = nil }, false},
		{"no_match_items", func(r *RetrievalResult, _ *RetrievalRequest) { r.Status = RetrievalNoMatch }, false},
		{"unknown", func(r *RetrievalResult, _ *RetrievalRequest) { r.Status = "failed" }, false},
		{"zero", func(r *RetrievalResult, _ *RetrievalRequest) { *r = RetrievalResult{} }, false},
		{"invalid_evidence", func(r *RetrievalResult, _ *RetrievalRequest) { r.Evidence[0].Score = nil }, false},
		{"invalid_request", func(_ *RetrievalResult, q *RetrievalRequest) { q.TopK = 0 }, false},
		{"cross_kb", func(_ *RetrievalResult, q *RetrievalRequest) { q.Scope.KnowledgeBaseID = "other" }, false},
		{"cross_type", func(_ *RetrievalResult, q *RetrievalRequest) { q.Scope = privateScope() }, false},
		{"duplicate", func(r *RetrievalResult, q *RetrievalRequest) { r.Evidence = append(r.Evidence, fixture()); q.TopK = 2 }, false},
		{"too_many", func(r *RetrievalResult, _ *RetrievalRequest) {
			e := fixture()
			e.Chunk.ChunkID = ChunkID(strings.Repeat("b", 64))
			r.Evidence = append(r.Evidence, e)
		}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := RetrievalResult{RetrievalMatched, []Evidence{fixture()}}
			q := RetrievalRequest{"q", publicScope(), 1}
			tt.mutate(&r, &q)
			before, _ := json.Marshal(struct {
				R RetrievalResult
				Q RetrievalRequest
			}{r, q})
			if err := r.ValidateFor(q); (err == nil) != tt.valid {
				t.Fatalf("valid=%v: %v", tt.valid, err)
			}
			after, _ := json.Marshal(struct {
				R RetrievalResult
				Q RetrievalRequest
			}{r, q})
			if string(before) != string(after) {
				t.Fatal("validation mutated input")
			}
		})
	}
}

func TestPrivateResultOwnershipAndDeepImmutability(t *testing.T) {
	e := fixture()
	e.Source.Scope, e.Document.Scope, e.Chunk.Scope = privateScope(), privateScope(), privateScope()
	e.Source.Authority = AuthorityProjectInternal
	e.Document.TechnicalApplicability = TechnicalApplicability{ApplicabilityKnown, []string{"Go 1.24"}}
	r := RetrievalResult{RetrievalMatched, []Evidence{e}}
	q := RetrievalRequest{"private question", privateScope(), 2}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var independent RetrievalResult
	if err := json.Unmarshal(b, &independent); err != nil {
		t.Fatal(err)
	}
	if err := r.ValidateFor(q); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"owner", "project"} {
		other := q
		if field == "owner" {
			other.Scope.OwnerID++
		} else {
			other.Scope.ProjectID = "other"
		}
		if r.ValidateFor(other) == nil {
			t.Fatal("cross ownership result accepted")
		}
	}
	if !reflect.DeepEqual(r, independent) {
		t.Fatal("valid/invalid validation changed nested lists or pointers")
	}
	*r.Evidence[0].Score = 0
	r.Evidence[0].Document.TechnicalApplicability.Versions[0] = "changed"
	if *independent.Evidence[0].Score != 0.75 || independent.Evidence[0].Document.TechnicalApplicability.Versions[0] != "Go 1.24" {
		t.Fatal("test snapshot shares ownership")
	}
}

func TestJSONContractTagsAndRequestSurface(t *testing.T) {
	validTag := regexp.MustCompile(`^[a-z][a-z0-9]*(?:_[a-z0-9]+)*$`)
	for _, v := range []any{KnowledgeScope{}, SourceRecord{}, DocumentVersion{}, TechnicalApplicability{}, Chunk{}, Locator{}, Evidence{}, RetrievalRequest{}, RetrievalResult{}} {
		typ := reflect.TypeOf(v)
		for i := 0; i < typ.NumField(); i++ {
			if !validTag.MatchString(typ.Field(i).Tag.Get("json")) {
				t.Fatalf("%s.%s lacks snake_case JSON tag", typ.Name(), typ.Field(i).Name)
			}
		}
	}
	typ := reflect.TypeOf(RetrievalRequest{})
	if typ.NumField() != 3 {
		t.Fatal("request exposes extra fields")
	}
	for _, field := range []string{"Expr", "Collection", "Database", "Partition", "Filter"} {
		if _, ok := typ.FieldByName(field); ok {
			t.Fatal("request exposes physical/permission filter")
		}
	}
	// encoding/json here only verifies representation. It is NOT a strict wire
	// decoder, nor proof that callers are authorized or unknown keys rejected.
}
