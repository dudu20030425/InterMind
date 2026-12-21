package fact

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

// VerificationBudgetV2 is the ledger-owned V2 charge view. It is not a second
// allocator: it is protected by VerificationBudgetLedger.mu and advances with
// the same Revision, ReservationID and task map as V1.
type VerificationBudgetV2 struct {
	Facts                  []V2FactBudgetCharge `json:"facts"`
	ChargedExtractionCalls int                  `json:"charged_extraction_calls"`
	ChargedEvidenceBatches int                  `json:"charged_evidence_batches"`
	ChargedLLMCalls        int                  `json:"charged_llm_calls"`
	RemainingMS            int                  `json:"remaining_ms"`
}

type V2FactBudgetCharge struct {
	ClaimID         string `json:"claim_id"`
	RuleCalls       int    `json:"rule_calls"`
	SelectCalls     int    `json:"select_calls"`
	FollowupSelects int    `json:"followup_selects"`
}

func verificationBudgetFromSnapshot(s fv.BudgetSnapshot) VerificationBudgetV2 {
	out := VerificationBudgetV2{
		Facts:                  make([]V2FactBudgetCharge, len(s.Facts)),
		ChargedExtractionCalls: s.ChargedExtractionCalls,
		ChargedEvidenceBatches: s.ChargedEvidenceBatches,
		ChargedLLMCalls:        s.ChargedLLMCalls,
		RemainingMS:            s.RemainingMS,
	}
	for i, fact := range s.Facts {
		out.Facts[i] = V2FactBudgetCharge{
			ClaimID: fact.ClaimID, RuleCalls: fact.RuleCalls,
			SelectCalls: fact.SelectCalls, FollowupSelects: fact.FollowupSelects,
		}
	}
	return out
}

func (s VerificationBudgetV2) Validate(policy fv.PolicySnapshot) error {
	if err := policy.Validate(); err != nil {
		return err
	}
	b := policy.Budget
	if s.Facts == nil || len(s.Facts) > b.MaxFurtherFacts || s.ChargedExtractionCalls != 1 ||
		s.ChargedEvidenceBatches < 0 || s.ChargedEvidenceBatches > b.MaxEvidenceBatches ||
		s.ChargedLLMCalls < 1 || s.ChargedLLMCalls > b.MaxLLMCalls ||
		s.ChargedLLMCalls != 1+s.ChargedEvidenceBatches ||
		s.RemainingMS < 0 || s.RemainingMS > b.TotalMS {
		return fmt.Errorf("verification budget v2: invalid snapshot")
	}
	seen := map[string]bool{}
	rules, selects := 0, 0
	for _, fact := range s.Facts {
		if fact.ClaimID == "" || seen[fact.ClaimID] {
			return fmt.Errorf("verification budget v2: duplicate or empty fact")
		}
		seen[fact.ClaimID] = true
		if fact.RuleCalls < 0 || fact.RuleCalls > b.MaxRulesPerClaim ||
			fact.SelectCalls < 0 || fact.SelectCalls > b.MaxSelectsPerClaim ||
			fact.FollowupSelects != 0 ||
			fact.SelectCalls > 0 && fact.SelectCalls != 1 && fact.SelectCalls != 2 {
			return fmt.Errorf("verification budget v2: invalid per-claim charge")
		}
		rules += fact.RuleCalls
		selects += fact.SelectCalls
	}
	if rules > b.MaxRuleCalls || selects > b.MaxSelectCalls {
		return fmt.Errorf("verification budget v2: global charge exceeded")
	}
	return nil
}

type verificationBudgetRemainingV2 struct {
	facts, rules, selects, batches, llm int
}

func verificationRemainingBudgetV2(b fv.PolicyBudget, snapshot VerificationBudgetV2) (verificationBudgetRemainingV2, map[string]V2FactBudgetCharge) {
	left := verificationBudgetRemainingV2{
		facts: b.MaxFurtherFacts - len(snapshot.Facts), rules: b.MaxRuleCalls,
		selects: b.MaxSelectCalls, batches: b.MaxEvidenceBatches - snapshot.ChargedEvidenceBatches,
		llm: b.MaxLLMCalls - snapshot.ChargedLLMCalls,
	}
	charged := make(map[string]V2FactBudgetCharge, len(snapshot.Facts))
	for _, fact := range snapshot.Facts {
		charged[fact.ClaimID] = fact
		left.rules -= fact.RuleCalls
		left.selects -= fact.SelectCalls
	}
	return left, charged
}

func verificationSameChargesV2(a, b VerificationBudgetV2) bool {
	a.RemainingMS, b.RemainingMS = 0, 0
	return reflect.DeepEqual(a, b)
}

func (l *VerificationBudgetLedger) snapshotV2Locked() VerificationBudgetV2 {
	s := *l.budgetV2
	s.Facts = slices.Clone(l.budgetV2.Facts)
	remaining := l.deadline.Sub(l.now()).Milliseconds()
	if remaining < 0 {
		remaining = 0
	}
	if remaining > int64(l.req.Context.Budget.RemainingMS) {
		remaining = int64(l.req.Context.Budget.RemainingMS)
	}
	s.RemainingMS = int(remaining)
	return s
}

func (l *VerificationBudgetLedger) SnapshotV2() (VerificationBudgetV2, uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.budgetV2 == nil {
		return VerificationBudgetV2{}, l.revision
	}
	return l.snapshotV2Locked(), l.revision
}

// VerificationProposalV2 is a runtime capability. Its seal binds one exact
// ledger, revision, budget view and recomputed server-side V2 plan.
type VerificationProposalV2 struct {
	Revision uint64
	Plan     VerificationPlanV2
	seal     *verificationProposalSealV2
}

type verificationProposalSealV2 struct {
	plan                   VerificationPlanV2
	ledger                 *VerificationBudgetLedger
	revision               uint64
	budget                 VerificationBudgetV2
	requirementContentHash string
	trustedProjectBinding  fv.PrivateProjectAvailability
}

// NewVerificationBudgetLedgerV2 opens the one ledger used by every Rule,
// Public RAG, Code RAG and batch-preparation task in the Attempt.
func NewVerificationBudgetLedgerV2(ctx context.Context, answer string, req VerificationRouteRequestV2) (*VerificationBudgetLedger, error) {
	if err := verificationContextError(ctx); err != nil {
		return nil, err
	}
	if err := req.Validate(answer); err != nil {
		return nil, err
	}
	ownedV2 := cloneVerificationRequestV2(req)
	v1 := fv.VerificationRouteRequest{
		SchemaVersion:         fv.RoutingSchemaV1,
		Extraction:            ownedV2.Extraction,
		ExtractionContentHash: ownedV2.Requirements.ExtractionContentHash,
		Context:               ownedV2.Context,
	}
	return newVerificationBudgetLedger(ctx, answer, v1, &ownedV2)
}

func (l *VerificationBudgetLedger) PrepareV2(ctx context.Context) (VerificationProposalV2, error) {
	if l.reqV2 == nil {
		return VerificationProposalV2{}, ErrVerificationBinding
	}
	if err := verificationContextError(ctx); err != nil {
		return VerificationProposalV2{}, err
	}
	l.mu.Lock()
	if err := l.parent.Err(); err != nil {
		l.mu.Unlock()
		return VerificationProposalV2{}, err
	}
	if !l.initialZero && !l.now().Before(l.deadline) {
		l.mu.Unlock()
		return VerificationProposalV2{}, context.DeadlineExceeded
	}
	snapshot, revision := l.snapshotV2Locked(), l.revision
	l.mu.Unlock()
	req := *l.reqV2
	plan, err := planVerificationV2WithBudget(ctx, l.answer, req, snapshot)
	if err != nil {
		return VerificationProposalV2{}, err
	}
	if err := ctx.Err(); err != nil {
		return VerificationProposalV2{}, err
	}
	l.mu.Lock()
	err = l.parent.Err()
	if err == nil && !l.initialZero && !l.now().Before(l.deadline) {
		err = context.DeadlineExceeded
	}
	l.mu.Unlock()
	if err != nil {
		return VerificationProposalV2{}, err
	}
	return VerificationProposalV2{
		Revision: revision, Plan: cloneVerificationPlanV2(plan),
		seal: &verificationProposalSealV2{
			plan: cloneVerificationPlanV2(plan), ledger: l, revision: revision,
			budget:                 snapshot,
			requirementContentHash: req.Requirements.ContentHash,
			trustedProjectBinding:  req.PrivateProject,
		},
	}, nil
}

func (l *VerificationBudgetLedger) replayV2Locked(requestID string, p VerificationProposalV2) (VerificationReservation, bool, error) {
	record, exists := l.reservations[requestID]
	if !exists {
		return VerificationReservation{}, false, nil
	}
	if record.v2Proposal == nil || record.v2Proposal.Revision != p.Revision ||
		!reflect.DeepEqual(record.v2Proposal.Plan, p.Plan) ||
		!reflect.DeepEqual(record.v2Proposal.seal.budget, p.seal.budget) ||
		record.v2Proposal.seal.requirementContentHash != p.seal.requirementContentHash ||
		record.v2Proposal.seal.trustedProjectBinding != p.seal.trustedProjectBinding {
		return VerificationReservation{}, true, ErrVerificationIdempotency
	}
	return cloneVerificationReservation(record.receipt), true, nil
}

func (l *VerificationBudgetLedger) ReserveV2(ctx context.Context, requestID string, p VerificationProposalV2) (VerificationReservation, error) {
	if l.reqV2 == nil {
		return VerificationReservation{}, ErrVerificationBinding
	}
	if err := verificationContextError(ctx); err != nil {
		return VerificationReservation{}, err
	}
	if !verificationRuntimeID(requestID) || p.seal == nil || p.seal.ledger != l || p.Revision != p.seal.revision ||
		p.seal.requirementContentHash != l.reqV2.Requirements.ContentHash ||
		p.seal.trustedProjectBinding != l.reqV2.PrivateProject {
		return VerificationReservation{}, ErrVerificationBinding
	}
	p.Plan = cloneVerificationPlanV2(p.Plan)
	l.mu.Lock()
	if receipt, exists, err := l.replayV2Locked(requestID, p); exists {
		l.mu.Unlock()
		return receipt, err
	}
	if p.Revision != l.revision || !verificationSameChargesV2(p.seal.budget, l.snapshotV2Locked()) {
		l.mu.Unlock()
		return VerificationReservation{}, ErrVerificationStale
	}
	l.mu.Unlock()

	req := cloneVerificationRequestV2(*l.reqV2)
	expected, err := planVerificationV2WithBudget(ctx, l.answer, req, p.seal.budget)
	if err != nil {
		return VerificationReservation{}, err
	}
	if !verificationUniqueBatchesV2(expected) || !reflect.DeepEqual(p.Plan, expected) {
		return VerificationReservation{}, ErrVerificationPlan
	}
	encoded, err := json.Marshal(expected)
	if err != nil {
		return VerificationReservation{}, err
	}
	digest := sha256.Sum256(append([]byte("optimization02/verification-reservation-plan/v2\x00"), encoded...))

	l.mu.Lock()
	defer l.mu.Unlock()
	if receipt, exists, err := l.replayV2Locked(requestID, p); exists {
		return receipt, err
	}
	if p.Revision != l.revision || !verificationSameChargesV2(p.seal.budget, l.snapshotV2Locked()) {
		return VerificationReservation{}, ErrVerificationStale
	}
	if err := verificationContextError(ctx); err != nil {
		return VerificationReservation{}, err
	}
	if err := l.parent.Err(); err != nil {
		return VerificationReservation{}, err
	}
	if !verificationHasNewTasksV2(expected) {
		return VerificationReservation{}, ErrVerificationNoTasks
	}
	if !l.now().Before(l.deadline) {
		return VerificationReservation{}, context.DeadlineExceeded
	}
	next := verificationMergeChargesV2(l.snapshotV2Locked(), expected)
	if err := next.Validate(l.req.Context.Policy); err != nil {
		return VerificationReservation{}, err
	}
	if l.revision == ^uint64(0) {
		return VerificationReservation{}, ErrVerificationBinding
	}
	rid := fmt.Sprintf("vl2_%d_r_%d", l.id, l.revision+1)
	receipt := VerificationReservation{
		ID: rid, RequestID: requestID, OriginalRevision: p.Revision, Revision: l.revision + 1,
		InputRef: l.req.Extraction.InputRef, ExtractionContentHash: l.req.ExtractionContentHash,
		RequirementContentHash:     l.reqV2.Requirements.ContentHash,
		TrustedProjectBuildID:      l.reqV2.PrivateProject.Project.SnapshotBuildID,
		TrustedProjectManifestHash: l.reqV2.PrivateProject.Project.SnapshotManifestHash,
		PolicyVersion:              l.req.Context.Policy.Version, PlanID: fmt.Sprintf("%x", digest),
		Deadline: l.deadline, Tasks: verificationTasksV2(rid, expected),
	}
	if err := verificationContextError(ctx); err != nil {
		return VerificationReservation{}, err
	}
	if err := l.parent.Err(); err != nil {
		return VerificationReservation{}, err
	}
	if !l.now().Before(l.deadline) {
		return VerificationReservation{}, context.DeadlineExceeded
	}
	*l.budgetV2, l.revision = next, l.revision+1
	ownedProposal := p
	ownedProposal.Plan = cloneVerificationPlanV2(p.Plan)
	l.reservations[requestID] = &verificationReservationRecord{v2Proposal: &ownedProposal, receipt: receipt}
	for _, task := range receipt.Tasks {
		owned := cloneVerificationTask(task)
		l.tasks[task.ID] = &owned
	}
	return cloneVerificationReservation(receipt), nil
}

// V2Source returns an owned server-bound source package after reservation.
func (l *VerificationBudgetLedger) V2Source(requestID string) (VerificationRouteRequestV2, VerificationPlanV2, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	record, exists := l.reservations[requestID]
	if !exists || record.v2Proposal == nil || l.reqV2 == nil {
		return VerificationRouteRequestV2{}, VerificationPlanV2{}, ErrVerificationBinding
	}
	req := cloneVerificationRequestV2(*l.reqV2)
	return req, cloneVerificationPlanV2(record.v2Proposal.Plan), nil
}

// SourceV2 returns the ledger-owned source before or after reservation. It is
// used only to validate trusted composition inputs before reserving resources.
func (l *VerificationBudgetLedger) SourceV2() (VerificationRouteRequestV2, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.reqV2 == nil {
		return VerificationRouteRequestV2{}, ErrVerificationBinding
	}
	return cloneVerificationRequestV2(*l.reqV2), nil
}

func verificationTasksV2(rid string, p VerificationPlanV2) []VerificationTask {
	tasks := []VerificationTask{}
	tasksByClaim := map[string][]string{}
	add := func(task VerificationTask) string {
		task.ID, task.ReservationID, task.State = fmt.Sprintf("%s_t_%d", rid, len(tasks)+1), rid, VerificationReserved
		tasks = append(tasks, task)
		return task.ID
	}
	for _, claim := range p.Claims {
		if claim.Disposition != fv.RoutePlanned {
			continue
		}
		for _, method := range claim.RequiredMethods {
			task := VerificationTask{
				ClaimID: claim.ClaimID, ClaimIDs: []string{}, DependsOn: []string{},
				Method: method,
			}
			switch method {
			case fv.MethodRule:
				task.Kind, task.EvidenceDomain, task.Rule = VerificationRuleTask, fv.EvidenceDomainPublic, claim.Rules[0]
			case fv.MethodRAG:
				task.Kind, task.EvidenceDomain, task.QueryPlanKey = VerificationSelectTask, fv.EvidenceDomainPublic, claim.QueryPlanKey
			case fv.MethodCodeRAG:
				task.Kind, task.EvidenceDomain = VerificationSelectTask, fv.EvidenceDomainPrivate
			default:
				continue
			}
			tasksByClaim[claim.ClaimID] = append(tasksByClaim[claim.ClaimID], add(task))
		}
	}
	for _, batch := range p.EvidenceBatches {
		task := VerificationTask{
			Kind: VerificationEvidenceTask, BatchID: batch.BatchID,
			ClaimIDs: slices.Clone(batch.ClaimIDs), DependsOn: []string{},
		}
		for _, claimID := range batch.ClaimIDs {
			task.DependsOn = append(task.DependsOn, tasksByClaim[claimID]...)
		}
		add(task)
	}
	return tasks
}

func verificationHasNewTasksV2(p VerificationPlanV2) bool {
	for _, claim := range p.Claims {
		if claim.Disposition == fv.RoutePlanned && claim.Demand.RuleCalls+claim.Demand.SelectCalls > 0 {
			return true
		}
	}
	return false
}

func verificationMergeChargesV2(base VerificationBudgetV2, p VerificationPlanV2) VerificationBudgetV2 {
	next := base
	next.Facts = slices.Clone(base.Facts)
	indices := map[string]int{}
	for i, fact := range next.Facts {
		indices[fact.ClaimID] = i
	}
	for _, claim := range p.Claims {
		if claim.Disposition != fv.RoutePlanned {
			continue
		}
		i, exists := indices[claim.ClaimID]
		if !exists {
			i = len(next.Facts)
			indices[claim.ClaimID] = i
			next.Facts = append(next.Facts, V2FactBudgetCharge{ClaimID: claim.ClaimID})
		}
		next.Facts[i].RuleCalls += claim.Demand.RuleCalls
		next.Facts[i].SelectCalls += claim.Demand.SelectCalls
		next.Facts[i].FollowupSelects += claim.Demand.FollowupSelects
	}
	next.ChargedEvidenceBatches += len(p.EvidenceBatches)
	next.ChargedLLMCalls += len(p.EvidenceBatches)
	return next
}

func verificationUniqueBatchesV2(p VerificationPlanV2) bool {
	selectClaims, batches := map[string]bool{}, map[string]bool{}
	for _, claim := range p.Claims {
		if claim.Disposition == fv.RoutePlanned &&
			(claim.requiredMethodsContains(fv.MethodRAG) || claim.requiredMethodsContains(fv.MethodCodeRAG)) {
			selectClaims[claim.ClaimID] = false
		}
	}
	for _, batch := range p.EvidenceBatches {
		if batches[batch.BatchID] || len(batch.ClaimIDs) == 0 {
			return false
		}
		batches[batch.BatchID] = true
		for _, claimID := range batch.ClaimIDs {
			seen, exists := selectClaims[claimID]
			if !exists || seen {
				return false
			}
			selectClaims[claimID] = true
		}
	}
	for _, seen := range selectClaims {
		if !seen {
			return false
		}
	}
	return true
}

func cloneVerificationRequestV2(r VerificationRouteRequestV2) VerificationRouteRequestV2 {
	out := r
	out.Context = cloneVerificationRoutingContext(r.Context)
	out.Extraction.Entries = slices.Clone(r.Extraction.Entries)
	for i := range out.Extraction.Entries {
		claim := &out.Extraction.Entries[i].Claim
		claim.QuoteSpans = slices.Clone(claim.QuoteSpans)
		claim.Conditions.Texts = slices.Clone(claim.Conditions.Texts)
	}
	out.Requirements.Requirements = slices.Clone(r.Requirements.Requirements)
	for i := range out.Requirements.Requirements {
		out.Requirements.Requirements[i].EvidenceDomains =
			slices.Clone(out.Requirements.Requirements[i].EvidenceDomains)
	}
	return out
}
