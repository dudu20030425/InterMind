package fact

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	verifier "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	"ai-eino-interview-agent/chatApp/agent_service/structured"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/indexing"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// Trusted initialization only. No default production similarity threshold.
type RAGExecutorConfig struct {
	Selector   indexing.EvidenceSelectorConfig
	Repository indexing.RetrievalRepository
	Search     indexing.BoundSearchClient
	Approval   indexing.ApprovalBackend
	Principal  access.Principal
	TopK       int
	Model      model.ToolCallingChatModel
}
type RAGSelectPayload struct {
	Snapshot RAGGenerationSnapshot             `json:"generation_snapshot"`
	Summary  indexing.EvidenceSelectionSummary `json:"selection_summary"`
	Evidence []RAGEvidence                     `json:"evidence"`
	Reason   string                            `json:"reason"`
}
type SelectExecutionResult struct {
	ReservationID, TaskID, ClaimID string
	State                          VerificationTaskState
	Query                          RAGQuery
	Reason                         string
	Payload                        *RAGSelectPayload
	QueryNS, SelectNS              int64
	EmbeddingCalls, SearchCalls    int
	LogicalSelectCalls             int
}
type BatchExecutionResult struct {
	ReservationID, TaskID, BatchID string
	State                          VerificationTaskState
	Snapshot                       RAGGenerationSnapshot
	Results                        []RAGClaimResult
	Reason                         string
	PackageBytes, GenerateCalls    int
	ExecutionNS                    int64
}
type ragSelectionSlot struct {
	done chan struct{}
	out  SelectExecutionResult
}

type ragBatchModel struct {
	model.ToolCallingChatModel
	calls atomic.Int32
}

func (m *ragBatchModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !m.calls.CompareAndSwap(0, 1) {
		return nil, errors.New("rag: duplicate model generation")
	}
	return m.ToolCallingChatModel.Generate(ctx, in, opts...)
}

// One instance per Attempt, sharing the trusted orchestrator's existing ledger.
// The small container is only for synchronous Select -> Batch handoff, not a
// general cache or alternate task lifecycle. Registry/RuleExecutor are unchanged.
type RAGExecutor struct {
	ledger                     *VerificationBudgetLedger
	selector                   *indexing.EvidenceSelector
	repo                       indexing.RetrievalRepository
	approval                   indexing.ApprovalBackend
	principal                  access.Principal
	scope                      domain.KnowledgeScope
	profile                    indexing.EmbeddingProfile
	queryPolicy, policyVersion string
	minScore                   float64
	topK                       int
	model                      model.ToolCallingChatModel
	mu                         sync.Mutex
	snapshot                   *RAGGenerationSnapshot
	selects                    map[string]*ragSelectionSlot
	usedBytes                  int
	published                  map[string]BatchExecutionResult // final published batches; guarded by mu
	embeddingCalls             atomic.Int32
	searchCalls                atomic.Int32
}

func NewRAGExecutor(ctx context.Context, l *VerificationBudgetLedger, c RAGExecutorConfig) (*RAGExecutor, error) {
	if e := verificationContextError(ctx); e != nil {
		return nil, e
	}
	scope := c.Selector.Retrieval.Registration.Scope
	if l == nil || l.id == 0 || c.Principal.Validate() != nil || c.Principal.UserID != l.req.Extraction.InputRef.Owner.UserID || scope.Validate() != nil || scope.Type != domain.PublicTechnical || c.TopK < 1 || c.TopK > 4 || c.Selector.Policy.MinScore == nil {
		return nil, ErrVerificationBinding
	}
	min := *c.Selector.Policy.MinScore
	c.Selector.Policy.MinScore = &min
	executor := &RAGExecutor{ledger: l, repo: c.Repository, approval: c.Approval, principal: c.Principal, scope: scope, profile: c.Selector.Model.Profile,
		queryPolicy: c.Selector.Model.QueryPolicy, policyVersion: c.Selector.Policy.Version, minScore: min, topK: c.TopK, model: c.Model,
		published: map[string]BatchExecutionResult{}, selects: map[string]*ragSelectionSlot{}}
	if c.Selector.Model.Backend != nil {
		c.Selector.Model.Backend = &ragCountedEmbedding{EmbeddingBackend: c.Selector.Model.Backend, calls: &executor.embeddingCalls}
	}
	if c.Search.Client != nil {
		c.Search.Client = &ragCountedSearch{SearchSDKClient: c.Search.Client, calls: &executor.searchCalls}
	}
	s, e := indexing.NewEvidenceSelector(c.Selector, c.Repository, c.Search, c.Approval)
	if e != nil {
		return nil, ragError(ctx, "construction", e)
	}
	if _, e = verifier.NewEvidenceAgent(ctx, c.Model); e != nil {
		return nil, ragError(ctx, "model construction", e)
	}
	executor.selector = s
	return executor, nil
}
func ragError(ctx context.Context, stage string, cause error) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	for _, e := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(cause, e) {
			return e
		}
	}
	if errors.Is(cause, ErrRAGGeneration) || errors.Is(cause, indexing.ErrGenerationChanged) {
		return ErrRAGGeneration
	}
	return fmt.Errorf("rag %s: failed", stage) // no provider/repository error text or unwrap chain
}
func ragReason(err error) string {
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline_exceeded"
	}
	if errors.Is(err, ErrRAGGeneration) {
		return "generation_changed"
	}
	return "execution_failed"
}
func (e *RAGExecutor) authorized(requestID, taskID string, kind VerificationTaskKind) (VerificationReservation, VerificationTask, fv.RoutePlan, error) {
	if e == nil || e.ledger == nil {
		return VerificationReservation{}, VerificationTask{}, fv.RoutePlan{}, ErrVerificationBinding
	}
	r, err := e.ledger.Reservation(requestID)
	if err != nil {
		return r, VerificationTask{}, fv.RoutePlan{}, err
	}
	t, err := e.ledger.Task(r.ID, taskID)
	if err != nil || t.Kind != kind {
		return r, t, fv.RoutePlan{}, ErrVerificationTask
	}
	e.ledger.mu.Lock()
	record := e.ledger.reservations[requestID]
	if record == nil {
		e.ledger.mu.Unlock()
		return r, t, fv.RoutePlan{}, ErrVerificationBinding
	}
	p := record.proposal.Plan
	v2 := record.v2Proposal
	e.ledger.mu.Unlock() // immutable committed source
	if r.InputRef != e.ledger.req.Extraction.InputRef || r.ExtractionContentHash != e.ledger.req.ExtractionContentHash {
		return r, t, p, ErrVerificationBinding
	}
	if v2 != nil {
		if r.RequirementContentHash != v2.Plan.RequirementContentHash ||
			r.TrustedProjectBuildID != v2.Plan.PrivateProject.Project.SnapshotBuildID ||
			r.TrustedProjectManifestHash != v2.Plan.PrivateProject.Project.SnapshotManifestHash {
			return r, t, p, ErrVerificationBinding
		}
		if kind != VerificationSelectTask || t.Method != fv.MethodRAG || t.EvidenceDomain != fv.EvidenceDomainPublic {
			return r, t, p, ErrVerificationTask
		}
		for _, claim := range v2.Plan.Claims {
			if claim.ClaimID == t.ClaimID && claim.Disposition == fv.RoutePlanned &&
				slices.Contains(claim.RequiredMethods, fv.MethodRAG) &&
				slices.Contains(claim.RequiredDomains, fv.EvidenceDomainPublic) &&
				claim.QueryPlanKey == t.QueryPlanKey {
				return r, t, p, nil
			}
		}
		return r, t, p, ErrVerificationBinding
	}
	if p.InputRef != r.InputRef || p.ExtractionContentHash != r.ExtractionContentHash {
		return r, t, p, ErrVerificationBinding
	}
	if kind == VerificationSelectTask {
		for _, c := range p.Claims {
			if c.ClaimID == t.ClaimID && c.Disposition == fv.RoutePlanned && slices.Contains(c.RequiredMethods, fv.MethodRAG) && c.QueryPlanKey == t.QueryPlanKey {
				return r, t, p, nil
			}
		}
	} else if kind == VerificationEvidenceTask {
		for _, b := range p.EvidenceBatches {
			if b.BatchID == t.BatchID && slices.Equal(b.ClaimIDs, t.ClaimIDs) && len(t.ClaimIDs) > 0 && len(t.ClaimIDs) <= 3 && len(t.DependsOn) == len(t.ClaimIDs) {
				return r, t, p, nil
			}
		}
	}
	return r, t, p, ErrVerificationBinding
}
func (e *RAGExecutor) claim(id string) (fv.AtomicClaim, error) {
	for _, entry := range e.ledger.req.Extraction.Entries {
		if entry.Claim.ClaimID == id && entry.Claim.PublicCheckability == fv.PublicTechnical && entry.Claim.SpeechAct == fv.Assertion {
			return entry.Claim, nil
		}
	}
	return fv.AtomicClaim{}, ErrVerificationBinding
}

func (e *RAGExecutor) claimForTask(task VerificationTask) (fv.AtomicClaim, error) {
	if e == nil || e.ledger == nil || e.ledger.reqV2 == nil {
		return e.claim(task.ClaimID)
	}
	if task.Method != fv.MethodRAG || task.EvidenceDomain != fv.EvidenceDomainPublic {
		return fv.AtomicClaim{}, ErrVerificationBinding
	}
	for i, entry := range e.ledger.reqV2.Extraction.Entries {
		if entry.Claim.ClaimID != task.ClaimID || entry.Claim.SpeechAct != fv.Assertion {
			continue
		}
		requirement := e.ledger.reqV2.Requirements.Requirements[i]
		if requirement.Scope == fv.ClaimScopePublic || requirement.Scope == fv.ClaimScopeMixed {
			return entry.Claim, nil
		}
	}
	return fv.AtomicClaim{}, ErrVerificationBinding
}
func (e *RAGExecutor) BuildQuery(requestID, taskID string) (RAGQuery, error) {
	_, t, _, err := e.authorized(requestID, taskID, VerificationSelectTask)
	if err != nil {
		return RAGQuery{}, err
	}
	c, err := e.claimForTask(t)
	if err != nil {
		return RAGQuery{}, err
	}
	if e.ledger.reqV2 != nil {
		return buildRAGQueryV2(e.ledger.answer, c, e.ledger.req.Context.Topic, t.QueryPlanKey)
	}
	return buildRAGQuery(e.ledger.answer, c, e.ledger.req.Context.Topic, t.QueryPlanKey)
}
func cloneSelectExecution(r SelectExecutionResult) SelectExecutionResult {
	if r.Payload != nil {
		p := *r.Payload
		p.Evidence = cloneRAGEvidence(p.Evidence)
		r.Payload = &p
	}
	return r
}

func (e *RAGExecutor) ExecuteSelect(ctx context.Context, requestID, taskID string) (SelectExecutionResult, error) {
	if err := verificationContextError(ctx); err != nil {
		return SelectExecutionResult{}, err
	}
	r, t, _, err := e.authorized(requestID, taskID, VerificationSelectTask)
	if err != nil {
		return SelectExecutionResult{}, err
	}
	out := SelectExecutionResult{ReservationID: r.ID, TaskID: t.ID, ClaimID: t.ClaimID}
	embeddingBefore, searchBefore := e.embeddingCalls.Load(), e.searchCalls.Load()
	var slot *ragSelectionSlot
	var provisional *RAGSelectPayload
	selectAttempted := false
	err = e.ledger.RunReserved(ctx, r.ID, t.ID, func(runCtx context.Context) error {
		// Install the handoff BEFORE any IO; only this callback won permission.
		slot = &ragSelectionSlot{done: make(chan struct{})}
		e.mu.Lock()
		e.selects[t.ID] = slot
		e.mu.Unlock()
		start := time.Now()
		q, err := e.BuildQuery(requestID, t.ID)
		out.QueryNS = time.Since(start).Nanoseconds()
		if err != nil {
			return err
		}
		out.Query = q
		s, m, err := e.readSnapshot(runCtx)
		if err != nil {
			return err
		}
		if err = e.pinSnapshot(s); err != nil {
			return err
		}
		start = time.Now()
		selectAttempted = true
		selection, err := e.selector.Select(runCtx, e.principal, domain.RetrievalRequest{Query: q.Text, Scope: e.scope, TopK: e.topK})
		out.SelectNS = time.Since(start).Nanoseconds()
		// Stage4 sanitizes downstream errors. Independently check the pinned
		// epoch even on error so a switch remains an explicit diagnostic.
		if _, snapshotErr := e.currentSnapshot(runCtx, s); snapshotErr != nil {
			return snapshotErr
		}
		if err != nil {
			return ragError(runCtx, "select", err)
		}
		items, err := bindRAGEvidence(s, m, q, selection)
		if err != nil {
			return err
		}
		reason := "evidence"
		switch selection.Summary.Reason {
		case indexing.EvidenceEmptySearch:
			reason = "no_match"
		case indexing.EvidenceBelowThreshold:
			reason = "low_relevance"
		}
		provisional = &RAGSelectPayload{s, selection.Summary, items, reason}
		return nil
	})
	finished, taskErr := e.ledger.Task(r.ID, t.ID)
	if taskErr != nil {
		return out, taskErr
	}
	out.State = finished.State
	out.EmbeddingCalls = int(e.embeddingCalls.Load() - embeddingBefore)
	out.SearchCalls = int(e.searchCalls.Load() - searchBefore)
	if selectAttempted {
		out.LogicalSelectCalls = 1
	}
	if err == nil && out.State == VerificationSucceeded && provisional != nil {
		out.Payload = provisional
		out.Reason = provisional.Reason
	} else {
		if err == nil {
			err = ErrVerificationBinding
		}
		out.Reason = ragReason(err)
	}
	if slot != nil {
		e.mu.Lock()
		slot.out = cloneSelectExecution(out)
		close(slot.done)
		e.mu.Unlock()
	}
	return cloneSelectExecution(out), err
}

// PublishedSelect exposes only a payload already committed to the ledger and
// retained by this exact executor. It never re-runs or re-publishes Select work.
func (e *RAGExecutor) PublishedSelect(requestID, taskID string) (SelectExecutionResult, bool, error) {
	r, task, _, err := e.authorized(requestID, taskID, VerificationSelectTask)
	if err != nil {
		return SelectExecutionResult{}, false, err
	}
	finished, err := e.ledger.Task(r.ID, task.ID)
	if err != nil {
		return SelectExecutionResult{}, false, err
	}
	if finished.State != VerificationSucceeded {
		return SelectExecutionResult{}, false, nil
	}
	e.mu.Lock()
	slot := e.selects[task.ID]
	if slot == nil {
		e.mu.Unlock()
		return SelectExecutionResult{}, false, ErrVerificationBinding
	}
	select {
	case <-slot.done:
		out := cloneSelectExecution(slot.out)
		e.mu.Unlock()
		if out.ReservationID != r.ID || out.TaskID != task.ID || out.ClaimID != task.ClaimID || out.Payload == nil {
			return SelectExecutionResult{}, false, ErrVerificationBinding
		}
		return out, true, nil
	default:
		e.mu.Unlock()
		return SelectExecutionResult{}, false, nil
	}
}

// RecheckPublishedEvidence verifies the pinned public generation and approval
// state again at a downstream semantic-model boundary.
func (e *RAGExecutor) RecheckPublishedEvidence(ctx context.Context, requestID string, taskIDs []string) error {
	if len(taskIDs) == 0 {
		return nil
	}
	e.mu.Lock()
	snapshot := RAGGenerationSnapshot{}
	if e.snapshot != nil {
		snapshot = *e.snapshot
	}
	e.mu.Unlock()
	if snapshot.GenerationID == "" {
		return ErrVerificationBinding
	}
	manifest, err := e.currentSnapshot(ctx, snapshot)
	if err != nil {
		return err
	}
	checkedDocuments := map[domain.VersionID]bool{}
	for _, taskID := range taskIDs {
		selected, published, err := e.PublishedSelect(requestID, taskID)
		if err != nil {
			return err
		}
		if !published {
			return ErrVerificationBinding
		}
		if selected.Payload == nil {
			return ErrVerificationBinding
		}
		for _, evidence := range selected.Payload.Evidence {
			if evidence.ClaimID != selected.ClaimID || evidence.Snapshot != snapshot {
				return ErrVerificationBinding
			}
			var declaration indexing.DocumentApproval
			found := false
			for _, candidate := range manifest.Documents {
				if candidate.Document.VersionID == evidence.Evidence.Document.VersionID {
					declaration, found = candidate, true
					break
				}
			}
			if !found {
				return ErrRAGGeneration
			}
			if !checkedDocuments[declaration.Document.VersionID] {
				if err := e.approval.Check(ctx, declaration); err != nil {
					return ragError(ctx, "approval", err)
				}
				checkedDocuments[declaration.Document.VersionID] = true
			}
		}
	}
	return nil
}

// A terminal ledger task may precede payload publication by a few instructions.
// Wait for the actual owned slot, not an assumed successful dependency result.
func (e *RAGExecutor) awaitSelections(ctx context.Context, r VerificationReservation, t VerificationTask) (map[string]SelectExecutionResult, error) {
	waitCtx, cancel := context.WithDeadline(ctx, e.ledger.deadline)
	defer cancel()
	stop := context.AfterFunc(e.ledger.parent, cancel)
	defer stop()
	out := map[string]SelectExecutionResult{}
	for _, id := range t.DependsOn {
		dep, err := e.ledger.Task(r.ID, id)
		if err != nil || dep.Kind != VerificationSelectTask || !slices.Contains(t.ClaimIDs, dep.ClaimID) {
			return nil, ErrVerificationBinding
		}
		if dep.State == VerificationReserved || dep.State == VerificationRunning {
			return nil, ErrVerificationDependency
		}
		e.mu.Lock()
		slot := e.selects[id]
		e.mu.Unlock()
		if slot == nil {
			return nil, ErrVerificationDependency
		}
		select {
		case <-waitCtx.Done():
			return nil, waitCtx.Err()
		case <-slot.done:
		}
		e.mu.Lock()
		selected := cloneSelectExecution(slot.out)
		e.mu.Unlock()
		out[dep.ClaimID] = selected
	}
	return out, nil
}

func (e *RAGExecutor) ExecuteBatch(ctx context.Context, requestID, taskID string) (BatchExecutionResult, error) {
	if err := verificationContextError(ctx); err != nil {
		return BatchExecutionResult{}, err
	}
	r, t, _, err := e.authorized(requestID, taskID, VerificationEvidenceTask)
	if err != nil {
		return BatchExecutionResult{}, err
	}
	out := BatchExecutionResult{ReservationID: r.ID, TaskID: t.ID, BatchID: t.BatchID, Results: []RAGClaimResult{}}
	selected, err := e.awaitSelections(ctx, r, t)
	if err != nil {
		return out, err
	}
	claims := []fv.AtomicClaim{}
	for _, id := range t.ClaimIDs {
		c, err := e.claim(id)
		if err != nil {
			return out, err
		}
		claims = append(claims, c)
	}
	slices.SortFunc(claims, func(a, b fv.AtomicClaim) int { return a.Ordinal - b.Ordinal })
	var provisional []RAGClaimResult
	counted := &ragBatchModel{ToolCallingChatModel: e.model}
	start := time.Now()
	err = e.ledger.RunReserved(ctx, r.ID, t.ID, func(runCtx context.Context) error {
		e.mu.Lock()
		s := RAGGenerationSnapshot{}
		if e.snapshot != nil {
			s = *e.snapshot
		}
		e.mu.Unlock()
		out.Snapshot = s
		if s.GenerationID != "" {
			m, err := e.currentSnapshot(runCtx, s)
			if err != nil {
				return err
			}
			// Approval can change without switching Active. Recheck only used docs.
			for id, sel := range selected {
				if sel.Payload == nil {
					continue
				}
				for _, item := range sel.Payload.Evidence {
					for _, decl := range m.Documents {
						if decl.Document.VersionID == item.Evidence.Document.VersionID {
							if err := e.approval.Check(runCtx, decl); err != nil {
								sel.State = VerificationFailed
								sel.Reason = "approval_changed"
								sel.Payload = nil
								selected[id] = sel
							}
							break
						}
					}
				}
			}
		}
		input, results, evidence, n, err := e.buildBatchInput(claims, selected, s)
		if err != nil {
			return err
		}
		out.PackageBytes = n
		if len(input.Claims) > 0 {
			payload, err := json.Marshal(input)
			if err != nil {
				return ErrVerificationBinding
			}
			a, err := verifier.NewEvidenceAgent(runCtx, counted)
			if err != nil {
				return ragError(runCtx, "model", err)
			}
			raw, err := structured.RunText(runCtx, a, string(payload))
			if err != nil {
				return ragError(runCtx, "model", err)
			}
			draft, err := verifier.DecodeEvidenceBatch(raw)
			if err != nil {
				return ragError(runCtx, "decode", err)
			}
			resolved, err := resolveRAGDraft(draft, input, evidence)
			if err != nil {
				return ragError(runCtx, "citation", err)
			}
			for id, result := range resolved {
				results[id] = result
			}
		}
		if s.GenerationID != "" {
			if _, err := e.currentSnapshot(runCtx, s); err != nil {
				return err
			}
		}
		provisional = []RAGClaimResult{}
		for _, c := range claims {
			provisional = append(provisional, results[c.ClaimID])
		}
		return nil
	})
	out.GenerateCalls = int(counted.calls.Load())
	out.ExecutionNS = time.Since(start).Nanoseconds()
	finished, taskErr := e.ledger.Task(r.ID, t.ID)
	if taskErr != nil {
		return out, taskErr
	}
	out.State = finished.State
	defer func() {
		e.mu.Lock()
		if _, exists := e.published[out.TaskID]; !exists && (out.State == VerificationFailed || out.State == VerificationCanceled) {
			e.published[out.TaskID] = cloneBatchExecution(out)
		}
		e.mu.Unlock()
	}()
	if err != nil || out.State != VerificationSucceeded || provisional == nil {
		if err == nil {
			err = ErrVerificationBinding
		}
		out.Reason = ragReason(err)
		return out, err
	}
	for _, result := range provisional {
		out.Results = append(out.Results, cloneRAGClaimResult(result))
	}
	out.Reason = "completed"
	e.mu.Lock()
	e.published[out.TaskID] = cloneBatchExecution(out)
	e.mu.Unlock()
	return out, nil
}
