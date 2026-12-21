package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"context"
	"reflect"
	"sync"
)

type revisionKey struct {
	Scope      domain.KnowledgeScope
	DocumentID domain.DocumentID
	Revision   string
}
type versionKey struct {
	Scope     domain.KnowledgeScope
	VersionID domain.VersionID
}
type declarationPin struct {
	Source   domain.SourceRecord
	Document domain.DocumentVersion
}
type memoryGeneration struct {
	state   GenerationState
	request *PublishRequest
	receipt *PublishReceipt
}

// MemoryImportRepository is a bounded in-process reference implementation.
// Its mutex implements actual atomic CAS, not a Load/unconditional Save facade.
// It is not a persistent database or a distributed lock/lease service.
type MemoryImportRepository struct {
	mu              sync.Mutex
	generations     map[string]*memoryGeneration
	tasks           map[string]ImportState
	targets         map[[2]string]string
	revisions       map[revisionKey]declarationPin
	versions        map[versionKey]declarationPin
	active          map[domain.KnowledgeScope]ActiveGeneration
	sequence        uint64
	planBytes       int64
	generationBytes map[string]int64
}

func NewMemoryImportRepository() *MemoryImportRepository {
	return &MemoryImportRepository{generations: map[string]*memoryGeneration{}, tasks: map[string]ImportState{}, targets: map[[2]string]string{}, revisions: map[revisionKey]declarationPin{}, versions: map[versionKey]declarationPin{}, active: map[domain.KnowledgeScope]ActiveGeneration{}, generationBytes: map[string]int64{}}
}

var _ ImportRepository = (*MemoryImportRepository)(nil)

func copyManifest(m GenerationManifest) GenerationManifest {
	m.RequiredDocuments = append([]domain.DocumentID(nil), m.RequiredDocuments...)
	m.Documents = append([]DocumentApproval(nil), m.Documents...)
	for i, a := range m.Documents {
		m.Documents[i] = cloneApproval(a)
	}
	return m
}
func (r *MemoryImportRepository) auditGeneration(id string) (*memoryGeneration, error) {
	g := r.generations[id]
	if g == nil {
		return nil, ErrConfig
	}
	m, err := normalizeManifest(g.state.Manifest)
	if err != nil || !reflect.DeepEqual(m, g.state.Manifest) || digestJSON(m) != g.state.ManifestDigest {
		return nil, ErrPlan
	}
	return g, nil
}
func (r *MemoryImportRepository) auditTask(id string) (ImportState, error) {
	t, ok := r.tasks[id]
	if !ok {
		return ImportState{}, ErrConfig
	}
	g, err := r.auditGeneration(t.GenerationID)
	if err != nil {
		return ImportState{}, err
	}
	a, ok := approvalFor(g.state.Manifest, t.DocumentID)
	if !ok {
		return ImportState{}, ErrPlan
	}
	want, err := ImportID(g.state.Manifest, a)
	if err != nil || want != id {
		return ImportState{}, ErrPlan
	}
	switch t.Status {
	case Pending:
		if t.Plan != nil {
			return ImportState{}, ErrPlan
		}
	case Executing:
		if !t.Running {
			return ImportState{}, ErrPlan
		}
	case RecoveryRequired:
		if t.Plan == nil {
			return ImportState{}, ErrPlan
		}
	case Verified:
		if t.Running {
			return ImportState{}, ErrPlan
		}
	default:
		return ImportState{}, ErrPlan
	}
	if t.Version == 0 || t.Running && (t.Status != Executing || t.Executor == 0) {
		return ImportState{}, ErrPlan
	}
	if t.Executor == 0 && t.AttemptID != "" || t.Executor != 0 && !digestID(t.AttemptID) {
		return ImportState{}, ErrPlan
	}
	if t.Plan != nil {
		if t.PlanDigest != t.Plan.Digest || validatePlan(t.Plan, g.state.Manifest, a) != nil || len(t.Batches) != len(t.Plan.Batches) {
			return ImportState{}, ErrPlan
		}
		for i, b := range t.Batches {
			if b.Start != t.Plan.Batches[i].Start || b.End != t.Plan.Batches[i].End {
				return ImportState{}, ErrPlan
			}
			switch b.Status {
			case JournalPending, WriteIntent, WriteUnknown, SDKAcknowledged, StorageVerified:
			default:
				return ImportState{}, ErrPlan
			}
			if t.Status == Verified && b.Status != StorageVerified {
				return ImportState{}, ErrPlan
			}
		}
	} else if t.PlanDigest != "" || len(t.Batches) != 0 || t.Status == Verified {
		return ImportState{}, ErrPlan
	}
	if t.Running != (g.state.Writer == id) {
		return ImportState{}, ErrPlan
	}
	return t, nil
}
func (r *MemoryImportRepository) view(g *memoryGeneration) GenerationState {
	s := g.state
	s.Manifest = copyManifest(s.Manifest)
	s.Imports = nil
	for _, a := range s.Manifest.Documents {
		id, _ := ImportID(s.Manifest, a)
		t := r.tasks[id]
		s.Imports = append(s.Imports, ImportSummary{id, t.Status, t.Running, t.Version})
	}
	return s
}

func (r *MemoryImportRepository) Register(ctx context.Context, input GenerationManifest) (GenerationState, error) {
	if err := contextError(ctx); err != nil {
		return GenerationState{}, err
	}
	m, err := normalizeManifest(input)
	if err != nil {
		return GenerationState{}, err
	}
	if r == nil {
		return GenerationState{}, ErrConfig
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := contextError(ctx); err != nil {
		return GenerationState{}, err
	}
	if g := r.generations[m.GenerationID]; g != nil {
		if _, err := r.auditGeneration(m.GenerationID); err != nil {
			return GenerationState{}, err
		}
		if !reflect.DeepEqual(g.state.Manifest, m) {
			return GenerationState{}, ErrConflict
		}
		return r.view(g), nil
	}
	if len(r.generations) >= MaxManagedGenerations {
		return GenerationState{}, ErrResourceLimit
	}
	target := [2]string{m.Database, m.Collection}
	if r.targets[target] != "" {
		return GenerationState{}, ErrConflict
	}
	for _, a := range m.Documents {
		pin := declarationPin{a.Source, a.Document}
		rk := revisionKey{m.Scope, a.Document.DocumentID, a.Document.Revision}
		vk := versionKey{m.Scope, a.Document.VersionID}
		if old, ok := r.revisions[rk]; ok && !reflect.DeepEqual(old, pin) {
			return GenerationState{}, ErrConflict
		}
		if old, ok := r.versions[vk]; ok && !reflect.DeepEqual(old, pin) {
			return GenerationState{}, ErrConflict
		}
		id, err := ImportID(m, a)
		if err != nil || r.tasks[id].ImportID != "" {
			return GenerationState{}, ErrConflict
		}
	}
	g := &memoryGeneration{state: GenerationState{Manifest: m, ManifestDigest: digestJSON(m), Version: 1, Status: Staging}}
	for _, a := range m.Documents {
		id, _ := ImportID(m, a)
		r.tasks[id] = ImportState{ImportID: id, GenerationID: m.GenerationID, DocumentID: a.Document.DocumentID, Version: 1, Status: Pending}
		r.revisions[revisionKey{m.Scope, a.Document.DocumentID, a.Document.Revision}] = declarationPin{a.Source, a.Document}
		r.versions[versionKey{m.Scope, a.Document.VersionID}] = declarationPin{a.Source, a.Document}
	}
	r.generations[m.GenerationID] = g
	r.targets[target] = m.GenerationID
	return r.view(g), nil
}

func (r *MemoryImportRepository) Generation(ctx context.Context, id string) (GenerationState, error) {
	if err := contextError(ctx); err != nil {
		return GenerationState{}, err
	}
	if r == nil {
		return GenerationState{}, ErrConfig
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	g, err := r.auditGeneration(id)
	if err != nil {
		return GenerationState{}, err
	}
	return r.view(g), nil
}
func (r *MemoryImportRepository) Task(ctx context.Context, id string) (ImportState, error) {
	if err := contextError(ctx); err != nil {
		return ImportState{}, err
	}
	if r == nil {
		return ImportState{}, ErrConfig
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s, err := r.auditTask(id)
	if err != nil {
		return ImportState{}, err
	}
	return cloneTask(s), nil
}

func changeID(c TaskChange) string {
	// A plan's exact bytes are independently verified and pinned before acceptance.
	plan := ""
	if c.Plan != nil {
		plan = c.Plan.Digest
	}
	return digestJSON(struct {
		Kind              ChangeKind
		ID                string
		Version, Executor uint64
		Batch             int
		Plan, Proof       string
		AttemptID         string
	}{c.Kind, c.ImportID, c.ExpectedVersion, c.Executor, c.Batch, plan, c.Proof, c.AttemptID})
}

func (r *MemoryImportRepository) Change(ctx context.Context, c TaskChange) (ImportState, error) {
	if err := contextError(ctx); err != nil {
		return ImportState{}, err
	}
	if r == nil {
		return ImportState{}, ErrConfig
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := contextError(ctx); err != nil {
		return ImportState{}, err
	}
	t, err := r.auditTask(c.ImportID)
	if err != nil {
		return ImportState{}, err
	}
	g := r.generations[t.GenerationID]
	acquiring := c.Kind == Acquire || c.Kind == AcquireRecovery
	if !digestID(c.AttemptID) {
		return ImportState{}, ErrAttemptID
	}
	if acquiring {
		if c.Executor != 0 {
			return ImportState{}, ErrConfig
		}
	} else if c.Executor == 0 || c.Executor != t.Executor || c.AttemptID != t.AttemptID {
		return ImportState{}, ErrBusy
	}
	cmd := changeID(c)
	if t.LastCommand == cmd {
		if acquiring && (!t.Running || t.Status != Executing || t.AttemptID != c.AttemptID) {
			return ImportState{}, ErrBusy
		}
		if c.Kind == SavePlan && !reflect.DeepEqual(c.Plan, t.Plan) {
			return ImportState{}, ErrConflict
		}
		return cloneTask(t), nil
	}
	if c.Kind == ReleaseWriter && !t.Running && c.Executor == t.Executor {
		return cloneTask(t), nil
	}
	if t.Version != c.ExpectedVersion || t.Version == ^uint64(0) || g.state.Version == ^uint64(0) {
		return ImportState{}, ErrCAS
	}
	if g.state.Status != Staging {
		return ImportState{}, ErrPublished
	}
	if c.Kind == Acquire || c.Kind == AcquireRecovery {
		if t.Running || g.state.Writer != "" {
			return ImportState{}, ErrBusy
		}
		if c.AttemptID == t.AttemptID {
			return ImportState{}, ErrConflict
		}
		if c.Kind == Acquire && (t.Status != Pending || t.Plan != nil) || c.Kind == AcquireRecovery && (t.Status != RecoveryRequired || t.Plan == nil) {
			return ImportState{}, ErrRecoveryRequired
		}
		if r.sequence == ^uint64(0) {
			return ImportState{}, ErrResourceLimit
		}
		r.sequence++
		t.Executor = r.sequence
		t.AttemptID = c.AttemptID
		t.Running = true
		t.Recovery = c.Kind == AcquireRecovery
		t.Status = Executing
		g.state.Writer = t.ImportID
	} else {
		if !t.Running || t.Executor != c.Executor || g.state.Writer != t.ImportID {
			return ImportState{}, ErrBusy
		}
		switch c.Kind {
		case SavePlan:
			if t.Plan != nil {
				return ImportState{}, ErrConflict
			}
			a, _ := approvalFor(g.state.Manifest, t.DocumentID)
			if validatePlan(c.Plan, g.state.Manifest, a) != nil {
				return ImportState{}, ErrPlan
			}
			size, err := planSize(c.Plan)
			if err != nil {
				return ImportState{}, err
			}
			if r.planBytes+size > MaxRepositoryPlanBytes || r.generationBytes[t.GenerationID]+size > MaxGenerationPlanBytes {
				return ImportState{}, ErrResourceLimit
			}
			t.Plan = clonePlan(c.Plan)
			t.PlanDigest = t.Plan.Digest
			t.Batches = append([]JournalBatch(nil), t.Plan.Batches...)
			r.planBytes += size
			r.generationBytes[t.GenerationID] += size
		case SetIntent, SetUnknown, SetAcknowledged, SetBatchVerified:
			if t.Plan == nil || c.Batch < 0 || c.Batch >= len(t.Batches) {
				return ImportState{}, ErrPlan
			}
			b := &t.Batches[c.Batch]
			switch c.Kind {
			case SetIntent:
				if b.Status == StorageVerified || b.Status != JournalPending && !t.Recovery {
					return ImportState{}, ErrPlan
				}
				b.Status = WriteIntent
			case SetUnknown:
				if b.Status != WriteIntent {
					return ImportState{}, ErrPlan
				}
				b.Status = WriteUnknown
			case SetAcknowledged:
				if b.Status != WriteIntent {
					return ImportState{}, ErrPlan
				}
				b.Status = SDKAcknowledged
			case SetBatchVerified:
				if c.Proof != t.PlanDigest {
					return ImportState{}, ErrPlan
				}
				b.Status = StorageVerified
			}
		case VerifyImport:
			if t.Plan == nil || c.Proof != t.PlanDigest {
				return ImportState{}, ErrPlan
			}
			for i := range t.Batches {
				t.Batches[i].Status = StorageVerified
			}
			t.Status = Verified
			t.Running = false
			t.Recovery = false
			g.state.Writer = ""
		case ReleaseWriter:
			t.Running = false
			t.Recovery = false
			if t.Plan == nil {
				t.Status = Pending
			} else {
				t.Status = RecoveryRequired
			}
			g.state.Writer = ""
		default:
			return ImportState{}, ErrConfig
		}
	}
	t.Version++
	g.state.Version++
	t.LastCommand = cmd
	r.tasks[t.ImportID] = t
	return cloneTask(t), nil
}

func (r *MemoryImportRepository) lockedTasks(g *memoryGeneration) ([]ImportState, error) {
	ts := []ImportState{}
	for _, a := range g.state.Manifest.Documents {
		id, _ := ImportID(g.state.Manifest, a)
		t, err := r.auditTask(id)
		if err != nil {
			return nil, err
		}
		if t.Running || t.Status != Verified {
			return nil, ErrNotReady
		}
		ts = append(ts, t)
	}
	return ts, nil
}

func (r *MemoryImportRepository) Seal(ctx context.Context, id string, version uint64, proof string) (GenerationState, error) {
	if err := contextError(ctx); err != nil {
		return GenerationState{}, err
	}
	if r == nil {
		return GenerationState{}, ErrConfig
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	g, err := r.auditGeneration(id)
	if err != nil {
		return GenerationState{}, err
	}
	if err := contextError(ctx); err != nil {
		return GenerationState{}, err
	}
	if g.state.Writer != "" {
		return GenerationState{}, ErrBusy
	}
	if g.state.Status != Staging {
		if g.state.Proof == proof {
			ts, err := r.lockedTasks(g)
			if err != nil {
				return GenerationState{}, err
			}
			p, err := generationProof(r.view(g), ts)
			if err != nil || p != proof {
				return GenerationState{}, ErrPlan
			}
			return r.view(g), nil
		}
		return GenerationState{}, ErrConflict
	}
	if g.state.Version != version || version == ^uint64(0) {
		return GenerationState{}, ErrCAS
	}
	ts, err := r.lockedTasks(g)
	if err != nil {
		return GenerationState{}, err
	}
	p, err := generationProof(r.view(g), ts)
	if err != nil || p != proof {
		return GenerationState{}, ErrVerification
	}
	g.state.Status = Ready
	g.state.Proof = proof
	g.state.Version++
	return r.view(g), nil
}

func (r *MemoryImportRepository) Publish(ctx context.Context, p PublishRequest) (PublishReceipt, error) {
	if err := contextError(ctx); err != nil {
		return PublishReceipt{}, err
	}
	if r == nil {
		return PublishReceipt{}, ErrConfig
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	g, err := r.auditGeneration(p.GenerationID)
	if err != nil {
		return PublishReceipt{}, err
	}
	if err := contextError(ctx); err != nil {
		return PublishReceipt{}, err
	}
	if g.receipt != nil {
		ts, err := r.lockedTasks(g)
		if err != nil {
			return PublishReceipt{}, err
		}
		proof, err := generationProof(r.view(g), ts)
		if err != nil || proof != g.state.Proof {
			return PublishReceipt{}, ErrPlan
		}
		if reflect.DeepEqual(*g.request, p) {
			return *g.receipt, nil
		}
		return PublishReceipt{}, ErrConflict
	}
	if g.state.Status != Ready {
		return PublishReceipt{}, ErrNotReady
	}
	if g.state.Version != p.ExpectedVersion || g.state.Version == ^uint64(0) || r.active[g.state.Manifest.Scope] != p.ExpectedActive || p.ExpectedActive.Version == ^uint64(0) {
		return PublishReceipt{}, ErrCAS
	}
	ts, err := r.lockedTasks(g)
	if err != nil {
		return PublishReceipt{}, err
	}
	proof, err := generationProof(r.view(g), ts)
	if err != nil || proof != g.state.Proof || p.Proof != proof {
		return PublishReceipt{}, ErrVerification
	}
	active := ActiveGeneration{p.GenerationID, p.ExpectedActive.Version + 1}
	g.state.Version++
	g.state.Status = Published
	r.active[g.state.Manifest.Scope] = active
	receipt := PublishReceipt{p.GenerationID, active, g.state.Version}
	q := p
	g.request = &q
	g.receipt = &receipt
	return receipt, nil
}
func (r *MemoryImportRepository) Active(ctx context.Context, s domain.KnowledgeScope) (ActiveGeneration, error) {
	if err := contextError(ctx); err != nil {
		return ActiveGeneration{}, err
	}
	if r == nil || s.Validate() != nil {
		return ActiveGeneration{}, ErrConfig
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active[s], nil
}
