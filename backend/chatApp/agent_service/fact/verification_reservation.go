package fact

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

var (
	ErrVerificationBinding     = errors.New("verification: invalid ledger or request binding")
	ErrVerificationStale       = errors.New("verification: stale proposal")
	ErrVerificationPlan        = errors.New("verification: unauthorized plan")
	ErrVerificationIdempotency = errors.New("verification: idempotency conflict")
	ErrVerificationNoTasks     = errors.New("verification: no reservable tasks")
	ErrVerificationTask        = errors.New("verification: unknown, foreign or already claimed task")
	ErrVerificationBusy        = errors.New("verification: execution slot unavailable")
	ErrVerificationDependency  = errors.New("verification: select dependencies unfinished")
	ErrVerificationPanic       = errors.New("verification: trusted callback panicked")
)

// Only a process-local identity namespace, NOT a budget counter or registry.
var verificationLedgerSequence atomic.Uint64

// VerificationBudgetLedger is single-instance, single-Attempt memory state.
// Use only its constructor and pointer methods; never copy it after creation.
// A trusted orchestrator must reuse one ledger for each actual Attempt.
type VerificationBudgetLedger struct {
	mu             sync.Mutex
	id             uint64
	answer         string
	req            fv.VerificationRouteRequest // Immutable, independently owned source.
	reqV2          *VerificationRouteRequestV2 // Set only for the versioned V2 path.
	parent         context.Context
	deadline       time.Time
	initialZero    bool
	now            func() time.Time // Private test seam; production always time.Now.
	budget         fv.BudgetSnapshot
	budgetV2       *VerificationBudgetV2
	revision       uint64
	reservations   map[string]*verificationReservationRecord
	tasks          map[string]*VerificationTask
	runningSelects int
	runningBatches int
}

// Runtime objects, not persisted DTOs. The seal is not serializable or forgeable
// by external callers. Do not mutate any submitted view concurrently with a call.
type VerificationProposal struct {
	Revision uint64
	Plan     fv.RoutePlan
	seal     *verificationProposalSeal
}

type verificationProposalSeal struct {
	plan     fv.RoutePlan // immutable owned plan for zero-task finalization
	ledger   *VerificationBudgetLedger
	revision uint64
	budget   fv.BudgetSnapshot
}

type VerificationReservation struct {
	ID                         string
	RequestID                  string
	OriginalRevision           uint64
	Revision                   uint64
	InputRef                   fv.InputRef
	ExtractionContentHash      string
	RequirementContentHash     string
	TrustedProjectBuildID      string
	TrustedProjectManifestHash string
	PolicyVersion              string
	PlanID                     string
	Deadline                   time.Time
	Tasks                      []VerificationTask // Immutable commit receipt, not live task state.
}

type verificationReservationRecord struct {
	proposal   VerificationProposal
	v2Proposal *VerificationProposalV2
	receipt    VerificationReservation
}

func NewVerificationBudgetLedger(ctx context.Context, answer string, req fv.VerificationRouteRequest) (*VerificationBudgetLedger, error) {
	return newVerificationBudgetLedger(ctx, answer, req, nil)
}

func newVerificationBudgetLedger(ctx context.Context, answer string, req fv.VerificationRouteRequest, reqV2 *VerificationRouteRequestV2) (*VerificationBudgetLedger, error) {
	if err := verificationContextError(ctx); err != nil {
		return nil, err
	}
	started := time.Now()
	if err := req.Validate(answer); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	deadline := started.Add(time.Duration(req.Context.Budget.RemainingMS) * time.Millisecond)
	if parentDeadline, ok := ctx.Deadline(); ok && parentDeadline.Before(deadline) {
		deadline = parentDeadline
	}
	owned := cloneVerificationRequest(req)
	id := verificationLedgerSequence.Add(1)
	if id == 0 {
		return nil, ErrVerificationBinding
	}
	var budgetV2 *VerificationBudgetV2
	if reqV2 != nil {
		value := verificationBudgetFromSnapshot(req.Context.Budget)
		budgetV2 = &value
	}
	return &VerificationBudgetLedger{id: id, answer: answer, req: owned, reqV2: reqV2, parent: ctx, deadline: deadline,
		initialZero: req.Context.Budget.RemainingMS == 0, now: time.Now, budget: cloneVerificationBudget(req.Context.Budget),
		budgetV2:     budgetV2,
		reservations: map[string]*verificationReservationRecord{}, tasks: map[string]*VerificationTask{}}, nil
}

func verificationContextError(ctx context.Context) error {
	if ctx == nil {
		return ErrVerificationBinding
	}
	return ctx.Err()
}

// snapshotLocked reports time as a view; time passage never changes revision.
func (l *VerificationBudgetLedger) snapshotLocked() fv.BudgetSnapshot {
	s := cloneVerificationBudget(l.budget)
	ms := l.deadline.Sub(l.now()).Milliseconds()
	if ms < 0 {
		ms = 0
	}
	if ms > int64(l.req.Context.Budget.RemainingMS) {
		ms = int64(l.req.Context.Budget.RemainingMS)
	}
	s.RemainingMS = int(ms)
	return s
}

func (l *VerificationBudgetLedger) Snapshot() (fv.BudgetSnapshot, uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.snapshotLocked(), l.revision
}

func (l *VerificationBudgetLedger) Prepare(ctx context.Context) (VerificationProposal, error) {
	if l.reqV2 != nil {
		return VerificationProposal{}, ErrVerificationBinding
	}
	if err := verificationContextError(ctx); err != nil {
		return VerificationProposal{}, err
	}
	l.mu.Lock()
	if err := l.parent.Err(); err != nil {
		l.mu.Unlock()
		return VerificationProposal{}, err
	}
	if !l.initialZero && !l.now().Before(l.deadline) {
		l.mu.Unlock()
		return VerificationProposal{}, context.DeadlineExceeded
	}
	snapshot, revision := l.snapshotLocked(), l.revision
	l.mu.Unlock()
	req := l.req // Immutable source; PlanVerification only reads it.
	req.Context.Budget = snapshot
	plan, err := PlanVerification(ctx, l.answer, req)
	if err != nil {
		return VerificationProposal{}, err
	}
	if err := ctx.Err(); err != nil {
		return VerificationProposal{}, err
	}
	l.mu.Lock()
	err = l.parent.Err()
	if err == nil && !l.initialZero && !l.now().Before(l.deadline) {
		err = context.DeadlineExceeded
	}
	l.mu.Unlock()
	if err != nil {
		return VerificationProposal{}, err
	}
	// It may already be stale; Reserve is the only authority that can commit it.
	return VerificationProposal{Revision: revision, Plan: plan, seal: &verificationProposalSeal{plan: cloneVerificationRoutePlan(plan), ledger: l, revision: revision, budget: cloneVerificationBudget(snapshot)}}, nil
}

func (l *VerificationBudgetLedger) replayLocked(requestID string, p VerificationProposal) (VerificationReservation, bool, error) {
	record, exists := l.reservations[requestID]
	if !exists {
		return VerificationReservation{}, false, nil
	}
	if record.v2Proposal != nil {
		return VerificationReservation{}, true, ErrVerificationIdempotency
	}
	if record.proposal.Revision != p.Revision || !reflect.DeepEqual(record.proposal.seal.budget, p.seal.budget) || !reflect.DeepEqual(record.proposal.Plan, p.Plan) {
		return VerificationReservation{}, true, ErrVerificationIdempotency
	}
	return cloneVerificationReservation(record.receipt), true, nil
}

func (l *VerificationBudgetLedger) Reserve(ctx context.Context, requestID string, p VerificationProposal) (VerificationReservation, error) {
	if l.reqV2 != nil {
		return VerificationReservation{}, ErrVerificationBinding
	}
	if err := verificationContextError(ctx); err != nil {
		return VerificationReservation{}, err
	}
	if !verificationRuntimeID(requestID) || p.seal == nil || p.seal.ledger != l || p.Revision != p.seal.revision {
		return VerificationReservation{}, ErrVerificationBinding
	}
	p.Plan = cloneVerificationRoutePlan(p.Plan)
	l.mu.Lock()
	if receipt, exists, err := l.replayLocked(requestID, p); exists {
		l.mu.Unlock()
		return receipt, err // Replay before stale/lifecycle checks; never re-arms tasks.
	}
	if p.Revision != l.revision || !verificationSameCharges(p.seal.budget, l.budget) {
		l.mu.Unlock()
		return VerificationReservation{}, ErrVerificationStale
	}
	l.mu.Unlock()
	req := l.req
	req.Context.Budget = cloneVerificationBudget(p.seal.budget)
	expected, err := PlanVerification(ctx, l.answer, req) // Outside shared lock.
	if err != nil {
		return VerificationReservation{}, err
	}
	if !verificationUniqueBatches(p.Plan) || !reflect.DeepEqual(p.Plan, expected) {
		return VerificationReservation{}, ErrVerificationPlan
	}
	encoded, err := json.Marshal(expected) // Fixed structs, no map-based identity.
	if err != nil {
		return VerificationReservation{}, err
	}
	digest := sha256.Sum256(append([]byte("optimization01/verification-reservation-plan/v1\x00"), encoded...))
	l.mu.Lock()
	defer l.mu.Unlock()
	if receipt, exists, err := l.replayLocked(requestID, p); exists {
		return receipt, err
	}
	if p.Revision != l.revision || !verificationSameCharges(p.seal.budget, l.budget) {
		return VerificationReservation{}, ErrVerificationStale
	}
	if err := verificationContextError(ctx); err != nil {
		return VerificationReservation{}, err
	}
	if err := l.parent.Err(); err != nil {
		return VerificationReservation{}, err
	}
	if !verificationHasNewTasks(expected) {
		return VerificationReservation{}, ErrVerificationNoTasks
	}
	if !l.now().Before(l.deadline) {
		return VerificationReservation{}, context.DeadlineExceeded
	}
	next := verificationMergeCharges(l.snapshotLocked(), expected)
	if err := next.Validate(l.req.Context.Policy); err != nil {
		return VerificationReservation{}, err
	}
	if l.revision == ^uint64(0) {
		return VerificationReservation{}, ErrVerificationBinding
	}
	rid := fmt.Sprintf("vl_%d_r_%d", l.id, l.revision+1)
	receipt := VerificationReservation{ID: rid, RequestID: requestID, OriginalRevision: p.Revision, Revision: l.revision + 1,
		InputRef: l.req.Extraction.InputRef, ExtractionContentHash: l.req.ExtractionContentHash, PolicyVersion: l.req.Context.Policy.Version,
		PlanID: fmt.Sprintf("%x", digest), Deadline: l.deadline, Tasks: verificationTasks(rid, expected)}
	if err := verificationContextError(ctx); err != nil { // Last check BEFORE commit.
		return VerificationReservation{}, err
	}
	if err := l.parent.Err(); err != nil {
		return VerificationReservation{}, err
	}
	if !l.now().Before(l.deadline) {
		return VerificationReservation{}, context.DeadlineExceeded
	}
	// One linearization point, with no callbacks/services inside the critical section.
	l.budget, l.revision = next, l.revision+1
	l.reservations[requestID] = &verificationReservationRecord{proposal: p, receipt: receipt}
	for _, task := range receipt.Tasks {
		owned := cloneVerificationTask(task)
		l.tasks[task.ID] = &owned
	}
	// No post-commit cancellation error: the successful receipt remains queryable.
	return cloneVerificationReservation(receipt), nil
}

// Reservation reads the immutable commit receipt even after expiration/cancel.
func (l *VerificationBudgetLedger) Reservation(requestID string) (VerificationReservation, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r, ok := l.reservations[requestID]; ok {
		return cloneVerificationReservation(r.receipt), nil
	}
	return VerificationReservation{}, ErrVerificationBinding
}

func verificationRuntimeID(s string) bool {
	if len(s) == 0 || len(s) > fv.MaxIdentifierBytes {
		return false
	}
	for i, c := range []byte(s) {
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !alnum && (i == 0 || c != '_' && c != '-' && c != '.') {
			return false
		}
	}
	return true
}

func verificationSameCharges(a, b fv.BudgetSnapshot) bool {
	a.RemainingMS, b.RemainingMS = 0, 0
	return reflect.DeepEqual(a, b)
}

func verificationHasNewTasks(p fv.RoutePlan) bool {
	for _, c := range p.Claims {
		if c.Disposition == fv.RoutePlanned && c.Demand.RuleCalls+c.Demand.SelectCalls > 0 {
			return true
		}
	}
	return false
}

func verificationMergeCharges(base fv.BudgetSnapshot, p fv.RoutePlan) fv.BudgetSnapshot {
	next := cloneVerificationBudget(base)
	indices := map[string]int{}
	for i, f := range next.Facts {
		indices[f.ClaimID] = i
	}
	for _, c := range p.Claims {
		if c.Disposition != fv.RoutePlanned {
			continue
		}
		i, exists := indices[c.ClaimID]
		if !exists {
			i = len(next.Facts)
			indices[c.ClaimID] = i
			next.Facts = append(next.Facts, fv.FactBudgetCharge{ClaimID: c.ClaimID})
		}
		next.Facts[i].RuleCalls += c.Demand.RuleCalls
		next.Facts[i].SelectCalls += c.Demand.SelectCalls
		next.Facts[i].FollowupSelects += c.Demand.FollowupSelects
	}
	next.ChargedEvidenceBatches += len(p.EvidenceBatches)
	next.ChargedLLMCalls += len(p.EvidenceBatches)
	return next
}

func verificationUniqueBatches(p fv.RoutePlan) bool {
	rag, batches := map[string]bool{}, map[string]bool{}
	for _, c := range p.Claims {
		if c.Disposition == fv.RoutePlanned && slices.Contains(c.RequiredMethods, fv.MethodRAG) {
			rag[c.ClaimID] = false
		}
	}
	for _, batch := range p.EvidenceBatches {
		if batches[batch.BatchID] || len(batch.ClaimIDs) == 0 {
			return false
		}
		batches[batch.BatchID] = true
		for _, id := range batch.ClaimIDs {
			seen, exists := rag[id]
			if !exists || seen {
				return false
			}
			rag[id] = true
		}
	}
	for _, seen := range rag {
		if !seen {
			return false
		}
	}
	return true
}

func cloneVerificationBudget(b fv.BudgetSnapshot) fv.BudgetSnapshot {
	b.Facts = slices.Clone(b.Facts)
	return b
}

func cloneVerificationRequest(r fv.VerificationRouteRequest) fv.VerificationRouteRequest {
	r.Context = cloneVerificationRoutingContext(r.Context)
	r.Extraction.Entries = slices.Clone(r.Extraction.Entries)
	for i := range r.Extraction.Entries {
		c := &r.Extraction.Entries[i].Claim
		c.QuoteSpans, c.Conditions.Texts = slices.Clone(c.QuoteSpans), slices.Clone(c.Conditions.Texts)
	}
	return r
}

func cloneVerificationRoutePlan(p fv.RoutePlan) fv.RoutePlan {
	p.Context = cloneVerificationRoutingContext(p.Context)
	p.Claims = slices.Clone(p.Claims)
	for i := range p.Claims {
		c := &p.Claims[i]
		c.Risk.Flags = slices.Clone(c.Risk.Flags)
		c.RequiredMethods, c.OptionalMethods, c.Rules = slices.Clone(c.RequiredMethods), slices.Clone(c.OptionalMethods), slices.Clone(c.Rules)
	}
	p.EvidenceBatches = slices.Clone(p.EvidenceBatches)
	for i := range p.EvidenceBatches {
		p.EvidenceBatches[i].ClaimIDs = slices.Clone(p.EvidenceBatches[i].ClaimIDs)
	}
	return p
}
