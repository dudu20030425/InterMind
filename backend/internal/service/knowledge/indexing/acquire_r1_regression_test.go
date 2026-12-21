package indexing

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Optional reflection keeps this identical regression source compilable against
// the pre-R1 contract, so the actual failing run precedes production changes.
func r1PutAttempt(c *TaskChange, id string) {
	f := reflect.ValueOf(c).Elem().FieldByName("AttemptID")
	if f.IsValid() {
		f.SetString(id)
	}
}
func r1Attempt(v any) string {
	f := reflect.ValueOf(v).FieldByName("AttemptID")
	if f.IsValid() {
		return f.String()
	}
	return ""
}
func r1Command(s ImportState, kind ChangeKind, id string) TaskChange {
	c := TaskChange{Kind: kind, ImportID: s.ImportID, ExpectedVersion: s.Version}
	r1PutAttempt(&c, id)
	return c
}
func r1SeedRecovery(t *testing.T, h *managedHarness) ImportState {
	t.Helper()
	h.sdk.before = func(context.Context, int, []StoredRecord) error { return errors.New("PRIVATE_MARKER interrupted") }
	out, err := h.svc.Import(context.Background(), h.manifest.GenerationID, h.bundle)
	if err == nil || out.State.Status != RecoveryRequired || out.State.Running {
		t.Fatal("invalid recovery fixture", err)
	}
	h.sdk.before = nil
	h.embedCalls.Store(0)
	h.sdk.upserts.Store(0)
	return out.State
}

func TestR1RepositorySameVersionAcquire(t *testing.T) {
	for _, kind := range []ChangeKind{Acquire, AcquireRecovery} {
		t.Run(string(kind), func(t *testing.T) {
			h := newManagedHarness(t)
			s, err := h.repo.Task(context.Background(), taskID(t, h.manifest))
			if err != nil {
				t.Fatal(err)
			}
			if kind == AcquireRecovery {
				s = r1SeedRecovery(t, h)
			}
			a := r1Command(s, kind, strings.Repeat("a", 64))
			b := r1Command(s, kind, strings.Repeat("b", 64))
			first, ea := h.repo.Change(context.Background(), a)
			second, eb := h.repo.Change(context.Background(), b)
			t.Logf("same-version=%d A attempt=%q executor=%d err=%v; B attempt=%q executor=%d err=%v", s.Version, r1Attempt(first), first.Executor, ea, r1Attempt(second), second.Executor, eb)
			if ea != nil || first.Executor == 0 {
				t.Fatal("first acquire failed", ea)
			}
			if eb == nil {
				t.Errorf("INDEPENDENT ACQUIRE BUG: second request also succeeded, executors A=%d B=%d", first.Executor, second.Executor)
			}
			if eb != nil && !errors.Is(eb, ErrCAS) && !errors.Is(eb, ErrBusy) {
				t.Error("unexpected conflict", eb)
			}
			if r1Attempt(first) != "" && r1Attempt(first) != strings.Repeat("a", 64) {
				t.Error("wrong winning attempt")
			}
			if h.embedCalls.Load() != 0 || h.sdk.upserts.Load() != 0 {
				t.Fatal("repository race should not invoke backends")
			}
		})
	}
}

type r1RequestKey struct{}
type r1Read struct {
	tag   string
	state ImportState
}
type r1CommandEvent struct {
	tag     string
	command TaskChange
	state   ImportState
	err     error
}
type r1Outcome struct {
	tag    string
	result ManagedResult
	err    error
}

// Both initial Task reads are frozen before either acquisition. Both Change
// calls also arrive before A commits. A cannot return to its Service until B's
// underlying Change has happened, preserving LastCommand=Acquire at that point.
type r1BarrierRepository struct {
	ImportRepository
	kind            ChangeKind
	forceBError     bool
	mu              sync.Mutex
	seen            map[string]bool
	reads           chan r1Read
	readGate        chan struct{}
	commands        chan r1CommandEvent
	acquireGate     chan struct{}
	firstCommitted  chan struct{}
	secondAttempted chan struct{}
	raw             chan r1CommandEvent
}

func (r *r1BarrierRepository) Task(ctx context.Context, id string) (ImportState, error) {
	s, err := r.ImportRepository.Task(ctx, id)
	if err != nil {
		return s, err
	}
	tag, _ := ctx.Value(r1RequestKey{}).(string)
	r.mu.Lock()
	initial := tag != "" && !r.seen[tag]
	if initial {
		r.seen[tag] = true
	}
	r.mu.Unlock()
	if initial {
		r.reads <- r1Read{tag, s}
		select {
		case <-r.readGate:
		case <-ctx.Done():
			return s, ctx.Err()
		}
	}
	return s, nil
}
func (r *r1BarrierRepository) Change(ctx context.Context, c TaskChange) (ImportState, error) {
	if c.Kind != r.kind {
		return r.ImportRepository.Change(ctx, c)
	}
	tag, _ := ctx.Value(r1RequestKey{}).(string)
	r.commands <- r1CommandEvent{tag: tag, command: c}
	select {
	case <-r.acquireGate:
	case <-ctx.Done():
		return ImportState{}, ctx.Err()
	}
	if tag == "B" {
		select {
		case <-r.firstCommitted:
		case <-ctx.Done():
			return ImportState{}, ctx.Err()
		}
		s, err := r.ImportRepository.Change(ctx, c)
		r.raw <- r1CommandEvent{tag, c, s, err}
		close(r.secondAttempted)
		if r.forceBError {
			return ImportState{}, ErrCAS
		}
		return s, err
	}
	s, err := r.ImportRepository.Change(ctx, c)
	r.raw <- r1CommandEvent{tag, c, s, err}
	close(r.firstCommitted)
	select {
	case <-r.secondAttempted:
	case <-ctx.Done():
		return s, ctx.Err()
	}
	return s, err
}

func TestR1ServiceSameVersionCompetition(t *testing.T) {
	for _, kind := range []ChangeKind{Acquire, AcquireRecovery} {
		for _, forceError := range []bool{false, true} {
			name := string(kind) + "/direct"
			if forceError {
				name = string(kind) + "/error_reread"
			}
			t.Run(name, func(t *testing.T) {
				h := newManagedHarness(t)
				if kind == AcquireRecovery {
					r1SeedRecovery(t, h)
				}
				r := &r1BarrierRepository{ImportRepository: h.repo, kind: kind, forceBError: forceError, seen: map[string]bool{}, reads: make(chan r1Read, 2), readGate: make(chan struct{}), commands: make(chan r1CommandEvent, 2), acquireGate: make(chan struct{}), firstCommitted: make(chan struct{}), secondAttempted: make(chan struct{}), raw: make(chan r1CommandEvent, 2)}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				workGate := make(chan struct{})
				phases := make(chan string, 2)
				outcomes := make(chan r1Outcome, 2)
				var mu sync.Mutex
				entered := map[string]bool{}
				var embeds, writes [2]atomic.Int32
				index := func(tag string) int {
					if tag == "A" {
						return 0
					}
					return 1
				}
				enter := func(c context.Context) error {
					tag, _ := c.Value(r1RequestKey{}).(string)
					mu.Lock()
					first := !entered[tag]
					entered[tag] = true
					mu.Unlock()
					if first {
						phases <- tag + ":entered"
						select {
						case <-workGate:
						case <-c.Done():
							return c.Err()
						}
					}
					return nil
				}
				h.sdk.before = func(c context.Context, _ int, _ []StoredRecord) error {
					tag, _ := c.Value(r1RequestKey{}).(string)
					writes[index(tag)].Add(1)
					return nil
				}
				for _, tag := range []string{"A", "B"} {
					tag := tag
					e := embedFunc(func(c context.Context, ts []string) ([][]float64, error) {
						embeds[index(tag)].Add(1)
						if err := enter(c); err != nil {
							return nil, err
						}
						return validVectors(len(ts)), nil
					})
					v := VerificationBackend(h.sdk)
					if kind == AcquireRecovery {
						v = verifyFunc(func(c context.Context, target VerificationTarget) (StorageSnapshot, error) {
							if err := enter(c); err != nil {
								return StorageSnapshot{}, err
							}
							return h.sdk.Snapshot(c, target)
						})
					}
					s, err := NewManagedService(r, e, BoundUpsertClient{h.manifest.Database, h.sdk}, v, approvalFunc(func(context.Context, DocumentApproval) error { return nil }))
					if err != nil {
						t.Fatal(err)
					}
					go func() {
						c := context.WithValue(ctx, r1RequestKey{}, tag)
						var out ManagedResult
						var err error
						if kind == Acquire {
							out, err = s.Import(c, h.manifest.GenerationID, h.bundle)
						} else {
							out, err = s.Recover(c, taskID(t, h.manifest), true)
						}
						mu.Lock()
						didEnter := entered[tag]
						mu.Unlock()
						if !didEnter {
							phases <- tag + ":returned"
						}
						outcomes <- r1Outcome{tag, out, err}
					}()
				}
				waitRead := func() r1Read {
					select {
					case x := <-r.reads:
						return x
					case <-time.After(10 * time.Second):
						t.Fatal("initial read barrier timed out")
						return r1Read{}
					}
				}
				one, two := waitRead(), waitRead()
				if one.state.Version != two.state.Version || one.state.Running || two.state.Running {
					t.Fatal("did not freeze identical pre-acquire versions")
				}
				close(r.readGate)
				cmds := []r1CommandEvent{}
				for i := 0; i < 2; i++ {
					select {
					case c := <-r.commands:
						cmds = append(cmds, c)
					case <-time.After(10 * time.Second):
						t.Fatal("acquire arrival barrier timed out")
					}
				}
				if cmds[0].command.ExpectedVersion != cmds[1].command.ExpectedVersion {
					t.Fatal("different observed versions")
				}
				close(r.acquireGate)
				raws := map[string]r1CommandEvent{}
				for i := 0; i < 2; i++ {
					select {
					case e := <-r.raw:
						raws[e.tag] = e
					case <-time.After(10 * time.Second):
						t.Fatal("raw acquisition timed out")
					}
				}
				phaseLog := []string{}
				count := 0
				for i := 0; i < 2; i++ {
					select {
					case p := <-phases:
						phaseLog = append(phaseLog, p)
						if strings.HasSuffix(p, ":entered") {
							count++
						}
					case <-time.After(10 * time.Second):
						t.Fatal("execution phase barrier timed out")
					}
				}
				t.Logf("kind=%s forced-error=%v same-version=%d raw A executor=%d err=%v; B executor=%d err=%v phases=%v", kind, forceError, one.state.Version, raws["A"].state.Executor, raws["A"].err, raws["B"].state.Executor, raws["B"].err, phaseLog)
				if count != 1 {
					t.Errorf("SAME-VERSION SERVICE BUG: %d independent requests entered execution", count)
				}
				active, activeErr := h.repo.Task(context.Background(), taskID(t, h.manifest))
				if activeErr != nil || !active.Running || active.Executor != raws["A"].state.Executor {
					t.Error("loser released the paused winner", activeErr)
				}
				close(workGate)
				results := map[string]r1Outcome{}
				for i := 0; i < 2; i++ {
					select {
					case o := <-outcomes:
						results[o.tag] = o
					case <-time.After(10 * time.Second):
						t.Fatal("calls did not finish")
					}
				}
				for _, tag := range []string{"A", "B"} {
					o := results[tag]
					t.Logf("result %s own-attempt=%q own-executor=%d state-attempt=%q state-executor=%d err=%v embeds=%d upserts=%d", tag, r1Attempt(o.result), o.result.ExecutionToken, r1Attempt(o.result.State), o.result.State.Executor, o.err, embeds[index(tag)].Load(), writes[index(tag)].Load())
				}
				if r1Attempt(results["A"].result) != "" {
					a, b := results["A"].result, results["B"].result
					if !digestID(r1Attempt(a)) || !digestID(r1Attempt(b)) || r1Attempt(a) == r1Attempt(b) || r1Attempt(a) != r1Attempt(raws["A"].command) || r1Attempt(b) != r1Attempt(raws["B"].command) || r1Attempt(a.State) != r1Attempt(a) || r1Attempt(b.State) != r1Attempt(a) {
						t.Error("attempt ownership/result bindings inconsistent")
					}
				}
				if results["A"].err != nil || results["A"].result.State.Status != Verified {
					t.Error("winner failed", results["A"].err)
				}
				if results["B"].err == nil || results["B"].result.ExecutionToken != 0 || embeds[1].Load() != 0 || writes[1].Load() != 0 {
					t.Error("loser entered backends or claimed ownership")
				}
				if kind == Acquire && embeds[0].Load() != 3 || kind == AcquireRecovery && embeds[0].Load() != 0 || writes[0].Load() != 3 {
					t.Error("winner backend counts incorrect")
				}
				if r1Attempt(cmds[0].command) != "" && r1Attempt(cmds[0].command) == r1Attempt(cmds[1].command) {
					t.Error("independent calls reused AttemptID")
				}
				final, err := h.repo.Task(context.Background(), taskID(t, h.manifest))
				if err != nil || final.Running || final.Status != Verified || final.Executor != raws["A"].state.Executor {
					t.Error("loser released or corrupted winning journal", err)
				}
				if r1Attempt(final) != "" && r1Attempt(final) != r1Attempt(results["A"].result) {
					t.Error("final journal bound to the losing attempt")
				}
			})
		}
	}
}
