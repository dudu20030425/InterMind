package knowledge_test

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func zeroResult(t *testing.T, r domain.RetrievalResult, e, want error) {
	t.Helper()
	requireError(t, e, want)
	if e == nil || !reflect.DeepEqual(r, domain.RetrievalResult{}) {
		t.Fatal("failure did not return exact zero result")
	}
}

func TestServiceNormalAndNoMatch(t *testing.T) {
	for _, tt := range []struct {
		name   string
		scope  domain.KnowledgeScope
		result domain.RetrievalResult
	}{
		{"public", public(), candidateFor(sources()[0])},
		{"private", private(), candidateFor(sources()[1])},
		{"no_match_nil", public(), domain.RetrievalResult{Status: domain.RetrievalNoMatch}},
		{"no_match_empty", public(), domain.RetrievalResult{Status: domain.RetrievalNoMatch, Evidence: []domain.Evidence{}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := fixedBackend(tt.result, nil)
			s := composed(t, b)
			ctx := context.Background()
			q := query(tt.scope)
			before := q
			out, e := s.Retrieve(ctx, access.Principal{UserID: 7}, q)
			if e != nil || !reflect.DeepEqual(out, tt.result) {
				t.Fatal("normal result changed", e)
			}
			calls := b.captured()
			if len(calls) != 1 {
				t.Fatal("backend call count", len(calls))
			}
			index := 0
			if tt.scope == private() {
				index = 1
			}
			want := access.AuthorizedRoute{Scope: tt.scope, Database: entries()[index].Database, Collection: entries()[index].Collection}
			if calls[0].ctx != ctx || calls[0].route != want || calls[0].query != q.Query || calls[0].topK != q.TopK || q != before {
				t.Fatal("actual backend input mismatch")
			}
			if len(out.Evidence) > 0 && out.Evidence[0].Source != sources()[index] {
				t.Fatal("trusted source changed")
			}
		})
	}
}

func TestServiceRejectsBeforeBackend(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(*access.Principal, *domain.RetrievalRequest, *[]access.Registration)
		want   error
	}{
		{"unauthenticated", func(p *access.Principal, _ *domain.RetrievalRequest, _ *[]access.Registration) { p.UserID = 0 }, access.ErrUnauthenticated},
		{"cross_owner", func(p *access.Principal, _ *domain.RetrievalRequest, _ *[]access.Registration) { p.UserID = 8 }, access.ErrAccessDenied},
		{"cross_project", func(_ *access.Principal, q *domain.RetrievalRequest, _ *[]access.Registration) {
			q.Scope.ProjectID = "other"
		}, access.ErrAccessDenied},
		{"unknown_kb", func(_ *access.Principal, q *domain.RetrievalRequest, _ *[]access.Registration) {
			q.Scope.KnowledgeBaseID = "other"
		}, access.ErrAccessDenied},
		{"disabled", func(_ *access.Principal, _ *domain.RetrievalRequest, r *[]access.Registration) {
			(*r)[1].Enabled = false
		}, access.ErrAccessDenied},
		{"scope", func(_ *access.Principal, q *domain.RetrievalRequest, _ *[]access.Registration) {
			q.Scope.Type = "invalid"
		}, access.ErrInvalidRequest},
		{"query_empty", func(_ *access.Principal, q *domain.RetrievalRequest, _ *[]access.Registration) { q.Query = "" }, access.ErrInvalidRequest},
		{"query_large", func(_ *access.Principal, q *domain.RetrievalRequest, _ *[]access.Registration) {
			q.Query = strings.Repeat("a", 4097)
		}, access.ErrInvalidRequest},
		{"query_utf8", func(_ *access.Principal, q *domain.RetrievalRequest, _ *[]access.Registration) { q.Query = "\xff" }, access.ErrInvalidRequest},
		{"top_zero", func(_ *access.Principal, q *domain.RetrievalRequest, _ *[]access.Registration) { q.TopK = 0 }, access.ErrInvalidRequest},
		{"top_large", func(_ *access.Principal, q *domain.RetrievalRequest, _ *[]access.Registration) { q.TopK = 21 }, access.ErrInvalidRequest},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p, q, r := access.Principal{UserID: 7}, query(private()), entries()
			tt.mutate(&p, &q, &r)
			b := fixedBackend(candidateFor(sources()[1]), nil)
			s, e := access.NewService(r, sources(), b)
			if e != nil {
				t.Fatal(e)
			}
			out, e := s.Retrieve(context.Background(), p, q)
			zeroResult(t, out, e, tt.want)
			if len(b.captured()) != 0 {
				t.Fatal("denial reached backend")
			}
			for _, v := range []string{q.Query, private().ProjectID, entries()[1].Collection, sources()[1].URI} {
				if v != "" && strings.Contains(e.Error(), v) {
					t.Fatal("denial leaked private input")
				}
			}
		})
	}
}

func TestServiceConstructionAndInvalidDependencies(t *testing.T) {
	var typedPointer *mockBackend
	var typedFunction backendFunc
	for _, b := range []access.RetrievalBackend{nil, typedPointer, typedFunction} {
		s, e := access.NewService(entries(), sources(), b)
		requireError(t, e, access.ErrInvalidConfig)
		if s != nil {
			t.Fatal("nil dependency accepted")
		}
	}
	for _, name := range []string{"duplicate_scope", "same_target", "unregistered_source", "duplicate_source", "invalid_name"} {
		t.Run(name, func(t *testing.T) {
			r, v := entries(), sources()
			switch name {
			case "duplicate_scope":
				r = append(r, r[0])
			case "same_target":
				r[1].Collection = r[0].Collection
			case "unregistered_source":
				v[1].Scope.ProjectID = "other"
			case "duplicate_source":
				v = append(v, v[0])
			case "invalid_name":
				r[0].Database = "bad-name"
			}
			b := fixedBackend(domain.RetrievalResult{}, nil)
			s, e := access.NewService(r, v, b)
			requireError(t, e, access.ErrInvalidConfig)
			if s != nil || len(b.captured()) != 0 {
				t.Fatal("partially initialized service")
			}
		})
	}
	for _, s := range []*access.Service{nil, {}} {
		r, e := s.Retrieve(context.Background(), access.Principal{UserID: 7}, query(public()))
		zeroResult(t, r, e, access.ErrInvalidConfig)
	}
	// Configuration ownership is independent of caller-owned slices.
	r, v := entries(), sources()
	b := fixedBackend(candidateFor(v[1]), nil)
	s, e := access.NewService(r, v, b)
	if e != nil {
		t.Fatal(e)
	}
	r[1].Enabled = false
	r[1].Database = "changed"
	v[1].ApprovalStatus = domain.ApprovalRevoked
	v[1].URI = "changed"
	out, e := s.Retrieve(context.Background(), access.Principal{UserID: 7}, query(private()))
	if e != nil || out.Evidence[0].Source != sources()[1] || b.captured()[0].route.Database != entries()[1].Database {
		t.Fatal("input configuration changed service", e)
	}
}

func TestServiceBackendFailuresAreSanitized(t *testing.T) {
	secret := errors.New("PRIVATE_CONTENT query_uri database_collection connection_secret")
	for _, tt := range []struct {
		name      string
		result    domain.RetrievalResult
		err, want error
	}{
		{"error_only", domain.RetrievalResult{}, secret, access.ErrBackendFailure},
		{"result_and_error", candidateFor(sources()[0]), secret, access.ErrBackendFailure},
		{"wrapped_canceled", candidateFor(sources()[0]), fmt.Errorf("PRIVATE_CONTENT: %w", context.Canceled), context.Canceled},
		{"wrapped_deadline", domain.RetrievalResult{}, fmt.Errorf("PRIVATE_CONTENT: %w", context.DeadlineExceeded), context.DeadlineExceeded},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := fixedBackend(tt.result, tt.err)
			r, e := composed(t, b).Retrieve(context.Background(), access.Principal{UserID: 7}, query(public()))
			zeroResult(t, r, e, tt.want)
			if len(b.captured()) != 1 || strings.Contains(e.Error(), "PRIVATE_CONTENT") || errors.Is(e, secret) {
				t.Fatal("unsafe backend error or repeated call")
			}
		})
	}
}

func TestServiceRejectsInvalidBackendEvidence(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(*domain.RetrievalResult, *[]domain.SourceRecord)
		want   error
	}{
		{"status", func(r *domain.RetrievalResult, _ *[]domain.SourceRecord) { r.Status = "failed" }, access.ErrInvalidBackendResult},
		{"empty_matched", func(r *domain.RetrievalResult, _ *[]domain.SourceRecord) { r.Evidence = nil }, access.ErrInvalidBackendResult},
		{"no_match_with_items", func(r *domain.RetrievalResult, _ *[]domain.SourceRecord) { r.Status = domain.RetrievalNoMatch }, access.ErrInvalidBackendResult},
		{"over_topk", func(r *domain.RetrievalResult, _ *[]domain.SourceRecord) { r.Evidence = make([]domain.Evidence, 3) }, access.ErrInvalidBackendResult},
		{"duplicate_chunk", func(r *domain.RetrievalResult, _ *[]domain.SourceRecord) {
			r.Evidence = append(r.Evidence, r.Evidence[0])
		}, access.ErrInvalidBackendResult},
		{"cross_kb", func(r *domain.RetrievalResult, _ *[]domain.SourceRecord) {
			e := &r.Evidence[0]
			e.Source.Scope.KnowledgeBaseID = "other"
			e.Document.Scope = e.Source.Scope
			e.Chunk.Scope = e.Source.Scope
		}, access.ErrInvalidBackendResult},
		{"cross_owner", func(r *domain.RetrievalResult, _ *[]domain.SourceRecord) {
			e := &r.Evidence[0]
			e.Source.Scope = private()
			e.Source.Scope.OwnerID = 8
			e.Source.Authority = domain.AuthorityProjectInternal
			e.Document.Scope = e.Source.Scope
			e.Chunk.Scope = e.Source.Scope
		}, access.ErrInvalidBackendResult},
		{"cross_project", func(r *domain.RetrievalResult, _ *[]domain.SourceRecord) {
			e := &r.Evidence[0]
			e.Source.Scope = private()
			e.Source.Scope.ProjectID = "other"
			e.Source.Authority = domain.AuthorityProjectInternal
			e.Document.Scope = e.Source.Scope
			e.Chunk.Scope = e.Source.Scope
		}, access.ErrInvalidBackendResult},
		{"document_binding", func(r *domain.RetrievalResult, _ *[]domain.SourceRecord) {
			r.Evidence[0].Chunk.VersionID = domain.VersionID(strings.Repeat("a", 64))
		}, access.ErrInvalidBackendResult},
		{"hash", func(r *domain.RetrievalResult, _ *[]domain.SourceRecord) {
			r.Evidence[0].Chunk.ContentHash = contentHash("other")
		}, access.ErrInvalidBackendResult},
		{"score_missing", func(r *domain.RetrievalResult, _ *[]domain.SourceRecord) { r.Evidence[0].Score = nil }, access.ErrInvalidBackendResult},
		{"score_nan", func(r *domain.RetrievalResult, _ *[]domain.SourceRecord) { *r.Evidence[0].Score = math.NaN() }, access.ErrInvalidBackendResult},
		{"score_inf", func(r *domain.RetrievalResult, _ *[]domain.SourceRecord) { *r.Evidence[0].Score = math.Inf(1) }, access.ErrInvalidBackendResult},
		{"unknown_source", func(r *domain.RetrievalResult, _ *[]domain.SourceRecord) {
			r.Evidence[0].Source.SourceID = "absent"
			r.Evidence[0].Document.SourceID = "absent"
		}, access.ErrSourceUnavailable},
		{"pending", func(r *domain.RetrievalResult, s *[]domain.SourceRecord) {
			(*s)[0].ApprovalStatus = domain.ApprovalPending
			r.Evidence[0].Source = (*s)[0]
		}, access.ErrInvalidBackendResult},
		{"revoked", func(r *domain.RetrievalResult, s *[]domain.SourceRecord) {
			(*s)[0].ApprovalStatus = domain.ApprovalRevoked
			r.Evidence[0].Source = (*s)[0]
		}, access.ErrInvalidBackendResult},
		{"forged_approved", func(_ *domain.RetrievalResult, s *[]domain.SourceRecord) {
			(*s)[0].ApprovalStatus = domain.ApprovalPending
		}, access.ErrSourceMismatch},
		{"forged_official", func(_ *domain.RetrievalResult, s *[]domain.SourceRecord) { (*s)[0].Authority = domain.AuthorityUnknown }, access.ErrSourceMismatch},
		{"uri", func(r *domain.RetrievalResult, _ *[]domain.SourceRecord) { r.Evidence[0].Source.URI = "fixture:forged" }, access.ErrSourceMismatch},
		{"title", func(r *domain.RetrievalResult, _ *[]domain.SourceRecord) { r.Evidence[0].Source.Title = "forged" }, access.ErrSourceMismatch},
		{"one_bad_among_good", func(r *domain.RetrievalResult, _ *[]domain.SourceRecord) {
			bad := candidateFor(sources()[0]).Evidence[0]
			bad.Chunk.ChunkID = domain.ChunkID(strings.Repeat("a", 64))
			bad.Score = nil
			r.Evidence = append(r.Evidence, bad)
		}, access.ErrInvalidBackendResult},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, sources := candidateFor(sources()[0]), sources()
			tt.mutate(&r, &sources)
			b := fixedBackend(r, nil)
			s, e := access.NewService(entries(), sources, b)
			if e != nil {
				t.Fatal(e)
			}
			request := query(public())
			if tt.name == "cross_owner" || tt.name == "cross_project" {
				request = query(private())
			}
			out, e := s.Retrieve(context.Background(), access.Principal{UserID: 7}, request)
			zeroResult(t, out, e, tt.want)
			if len(b.captured()) != 1 {
				t.Fatal("retried invalid result")
			}
		})
	}
}

type nilTestContext struct{ context.Context }

func TestServiceContextBeforeCall(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	var typedNil *nilTestContext
	for _, tt := range []struct {
		name string
		ctx  context.Context
		want error
	}{{"nil", nil, access.ErrInvalidRequest}, {"typed_nil", typedNil, access.ErrInvalidRequest}, {"canceled", canceled, context.Canceled}, {"expired", expired, context.DeadlineExceeded}} {
		t.Run(tt.name, func(t *testing.T) {
			b := fixedBackend(candidateFor(sources()[0]), nil)
			r, e := composed(t, b).Retrieve(tt.ctx, access.Principal{UserID: 7}, query(public()))
			zeroResult(t, r, e, tt.want)
			if len(b.captured()) != 0 {
				t.Fatal("canceled input reached backend")
			}
		})
	}
}

func TestServiceContextDuringCall(t *testing.T) {
	for _, mode := range []string{"cancel", "deadline", "ignores_cancel_then_returns_success"} {
		t.Run(mode, func(t *testing.T) {
			type key struct{}
			base := context.WithValue(context.Background(), key{}, "context-marker")
			var ctx context.Context
			var cancel context.CancelFunc
			if mode == "deadline" {
				ctx, cancel = context.WithTimeout(base, time.Second)
			} else {
				ctx, cancel = context.WithCancel(base)
			}
			defer cancel()
			entered, release := make(chan struct{}), make(chan struct{})
			b := &mockBackend{fn: func(c backendCall) (domain.RetrievalResult, error) {
				if c.ctx != ctx || c.ctx.Value(key{}) != "context-marker" {
					return domain.RetrievalResult{}, errors.New("wrong context")
				}
				d, ok := c.ctx.Deadline()
				want, has := ctx.Deadline()
				if ok != has || !d.Equal(want) {
					return domain.RetrievalResult{}, errors.New("wrong deadline")
				}
				close(entered)
				if mode == "ignores_cancel_then_returns_success" {
					<-release
					return candidateFor(sources()[0]), nil
				}
				<-c.ctx.Done()
				return domain.RetrievalResult{}, c.ctx.Err()
			}}
			s := composed(t, b)
			type outcome struct {
				r domain.RetrievalResult
				e error
			}
			done := make(chan outcome, 1)
			go func() { r, e := s.Retrieve(ctx, access.Principal{UserID: 7}, query(public())); done <- outcome{r, e} }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("backend did not enter")
			}
			if mode != "deadline" {
				cancel()
			}
			if mode == "ignores_cancel_then_returns_success" {
				close(release)
			}
			select {
			case v := <-done:
				want := context.Canceled
				if mode == "deadline" {
					want = context.DeadlineExceeded
				}
				zeroResult(t, v.r, v.e, want)
			case <-time.After(5 * time.Second):
				t.Fatal("cooperative backend did not return")
			}
			if len(b.captured()) != 1 {
				t.Fatal("unexpected context retry")
			}
		})
	}
}

func TestServiceDeepOwnershipAndNilSemantics(t *testing.T) {
	for _, versions := range [][]string{nil, {}, {"Go 1.24"}} {
		t.Run(fmt.Sprintf("versions_nil_%v_len_%d", versions == nil, len(versions)), func(t *testing.T) {
			stored := candidateFor(sources()[0])
			stored.Evidence[0].Document.TechnicalApplicability.Versions = versions
			if len(versions) == 0 {
				stored.Evidence[0].Document.TechnicalApplicability.Status = domain.ApplicabilityUnknown
			}
			*stored.Evidence[0].Score = 0
			b := fixedBackend(stored, nil)
			s := composed(t, b)
			first, e := s.Retrieve(context.Background(), access.Principal{UserID: 7}, query(public()))
			if e != nil {
				t.Fatal(e)
			}
			second, e := s.Retrieve(context.Background(), access.Principal{UserID: 7}, query(public()))
			if e != nil {
				t.Fatal(e)
			}
			if !reflect.DeepEqual(first, stored) || !reflect.DeepEqual(second, stored) {
				t.Fatal("values/nil semantics changed")
			}
			if first.Evidence[0].Score == second.Evidence[0].Score || first.Evidence[0].Score == stored.Evidence[0].Score {
				t.Fatal("score alias")
			}
			*first.Evidence[0].Score = -0.5
			first.Evidence[0].Source.Title = "changed"
			if len(versions) > 0 {
				first.Evidence[0].Document.TechnicalApplicability.Versions[0] = "changed"
			}
			first.Evidence = append(first.Evidence, domain.Evidence{})
			if !reflect.DeepEqual(second, stored) {
				t.Fatal("one result changed backend/other result")
			}
			stored.Evidence[0].Source.Title = "backend later mutation"
			*stored.Evidence[0].Score = 0.1
			if len(versions) > 0 {
				stored.Evidence[0].Document.TechnicalApplicability.Versions[0] = "backend change"
			}
			if second.Evidence[0].Source.Title != sources()[0].Title || *second.Evidence[0].Score != 0 || len(second.Evidence) != 1 {
				t.Fatal("backend shares returned fields")
			}
			if len(versions) > 0 && second.Evidence[0].Document.TechnicalApplicability.Versions[0] != "Go 1.24" {
				t.Fatal("versions alias")
			}
		})
	}
}

func TestServiceConcurrentRoutesAndEvidence(t *testing.T) {
	publicResult, privateResult := candidateFor(sources()[0]), candidateFor(sources()[1])
	b := &mockBackend{fn: func(c backendCall) (domain.RetrievalResult, error) {
		if c.route.Scope == private() {
			return privateResult, nil
		}
		return publicResult, nil
	}}
	s := composed(t, b)
	const n = 32
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			scope := public()
			if i%2 == 0 {
				scope = private()
			}
			r, e := s.Retrieve(context.Background(), access.Principal{UserID: 7}, query(scope))
			if e != nil || len(r.Evidence) != 1 || r.Evidence[0].Source.Scope != scope {
				errs[i] = fmt.Errorf("query failed")
				return
			}
			*r.Evidence[0].Score = 0
			r.Evidence[0].Document.TechnicalApplicability.Versions[0] = "local"
			r.Evidence[0].Source.Title = "local"
		}(i)
	}
	close(start)
	wg.Wait()
	for _, e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	if len(b.captured()) != n || *publicResult.Evidence[0].Score != 0.8 || *privateResult.Evidence[0].Score != 0.8 || publicResult.Evidence[0].Document.TechnicalApplicability.Versions[0] != "Go 1.24" || privateResult.Evidence[0].Document.TechnicalApplicability.Versions[0] != "Go 1.24" {
		t.Fatal("concurrent data pollution")
	}
	for _, c := range b.captured() {
		index := 0
		if c.route.Scope == private() {
			index = 1
		}
		if c.route.Collection != entries()[index].Collection || c.route.Database != entries()[index].Database || c.query != query(c.route.Scope).Query || c.topK != 2 {
			t.Fatal("concurrent route mixed")
		}
	}
}
