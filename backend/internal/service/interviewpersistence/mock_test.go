package interviewpersistence

// These mocks record service calls and use the existing pure FSM/Codec for
// fixtures. They do not emulate SQL, locks, network or production durability.
import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	"ai-eino-interview-agent/internal/model"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

func must[T any](t *testing.T, v T, err error) T {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func cloned[T any](v T) T {
	x, err := copyValue(v)
	if err != nil {
		panic(err)
	}
	return x
}

type mockWorkflow struct {
	calls   int
	inputs  []intervieweval.AssessmentInput
	budgets []strategy.Budget
	run     func(context.Context, intervieweval.AssessmentInput, strategy.Budget) (interviewworkflow.Result, error)
	trace   *[]string
}

func (w *mockWorkflow) Run(ctx context.Context, in intervieweval.AssessmentInput, b strategy.Budget) (interviewworkflow.Result, error) {
	w.calls++
	w.inputs = append(w.inputs, cloned(in))
	w.budgets = append(w.budgets, b)
	if w.trace != nil {
		*w.trace = append(*w.trace, "workflow")
	}
	return w.run(ctx, in, b)
}

type observerFunc func(context.Context, ObservationInput) (Observations, error)

func (f observerFunc) Observe(ctx context.Context, v ObservationInput) (Observations, error) {
	return f(ctx, v)
}

type injectedFailure struct {
	err   error
	after bool
}
type mockCommit struct {
	body    string
	receipt repo.CommitReceipt
}
type mockRepository struct {
	key          repo.OwnerKey
	loaded       repo.LoadedSession
	trace        []string
	evaluations  []repo.EvaluationCommand
	evalMetas    []repo.CommandMeta
	prepares     []repo.PrepareQuestionCommand
	prepareMetas []repo.CommandMeta
	commands     map[string]mockCommit
	next         uint64
	failures     map[string][]injectedFailure
	loadHook     func(*repo.LoadedSession)
}

var _ repo.Repository = (*mockRepository)(nil)

func newMock(k repo.OwnerKey) *mockRepository {
	return &mockRepository{key: k, commands: map[string]mockCommit{}, failures: map[string][]injectedFailure{}, next: 100}
}
func (m *mockRepository) gate(ctx context.Context, k repo.OwnerKey, name string) error {
	m.trace = append(m.trace, name)
	if err := ctx.Err(); err != nil {
		return err
	}
	if k != m.key {
		return repo.ErrOwnership
	}
	return nil
}
func (m *mockRepository) refresh(version uint64) error {
	s, err := p.FromState(m.key, version, m.loaded.State, m.loaded.Events, m.loaded.Snapshot.ErrorSources, m.loaded.Sources)
	if err != nil {
		return err
	}
	m.loaded.Snapshot = s
	return nil
}
func (m *mockRepository) pop(name string) injectedFailure {
	if len(m.failures[name]) == 0 {
		return injectedFailure{}
	}
	f := m.failures[name][0]
	m.failures[name] = m.failures[name][1:]
	return f
}
func (m *mockRepository) identity(k repo.OwnerKey, meta repo.CommandMeta, body any) (string, *repo.CommitReceipt, error) {
	data, _ := json.Marshal(struct {
		Key  repo.OwnerKey
		Meta repo.CommandMeta
		Body any
	}{k, meta, body})
	request := string(data)
	if old, ok := m.commands[meta.ID]; ok {
		if old.body != request {
			return request, nil, repo.ErrIdempotencyConflict
		}
		receipt := cloned(old.receipt)
		return request, &receipt, nil
	}
	if meta.ExpectedVersion != m.loaded.Snapshot.Version {
		return request, nil, repo.ErrVersionConflict
	}
	return request, nil, nil
}
func (m *mockRepository) finish(meta repo.CommandMeta, body string, run *uint64, before int) (repo.CommitReceipt, error) {
	r := repo.CommitReceipt{CommandID: meta.ID, Version: meta.ExpectedVersion + 1, RunID: run}
	if len(m.loaded.Events) > before {
		first, last := uint64(before+1), uint64(len(m.loaded.Events))
		r.FirstEventSeq = &first
		r.LastEventSeq = &last
	}
	if err := m.refresh(r.Version); err != nil {
		return repo.CommitReceipt{}, err
	}
	m.commands[meta.ID] = mockCommit{body: body, receipt: cloned(r)}
	return r, nil
}
func (m *mockRepository) CreateOwnedForReport(ctx context.Context, k repo.OwnerKey, c repo.CreateCommand) (repo.CommitReceipt, error) {
	if err := m.gate(ctx, k, "create"); err != nil {
		return repo.CommitReceipt{}, err
	}
	s, err := interviewstate.New(k.SessionID, c.TotalLimit, c.FollowUpLimit)
	if err != nil {
		return repo.CommitReceipt{}, err
	}
	m.loaded = repo.LoadedSession{State: s, Events: []p.EventDTO{}, Sources: p.SourceData{Dialogues: []p.DialogueSource{}, Runs: []p.AssessmentDTO{}, CanonicalRuns: []p.CanonicalRun{}}, Publications: []model.InterviewQuestionPublication{}}
	if err = m.refresh(0); err != nil {
		return repo.CommitReceipt{}, err
	}
	return repo.CommitReceipt{CommandID: c.CommandID}, nil
}
func (m *mockRepository) LoadOwned(ctx context.Context, k repo.OwnerKey) (repo.LoadedSession, error) {
	if err := m.gate(ctx, k, "load"); err != nil {
		return repo.LoadedSession{}, err
	}
	l := cloned(m.loaded)
	if m.loadHook != nil {
		m.loadHook(&l)
	}
	return l, nil
}
func (m *mockRepository) PrepareQuestion(ctx context.Context, k repo.OwnerKey, meta repo.CommandMeta, c repo.PrepareQuestionCommand) (repo.CommitReceipt, error) {
	if err := m.gate(ctx, k, "prepare"); err != nil {
		return repo.CommitReceipt{}, err
	}
	m.prepares = append(m.prepares, cloned(c))
	m.prepareMetas = append(m.prepareMetas, meta)
	body, old, err := m.identity(k, meta, c)
	if err != nil {
		return repo.CommitReceipt{}, err
	}
	if old != nil {
		return *old, nil
	}
	f := m.pop("prepare")
	if f.err != nil && !f.after {
		return repo.CommitReceipt{}, f.err
	}
	if !c.Initial {
		found := false
		for _, a := range m.loaded.Sources.Runs {
			if c.SourceRunID != nil && a.RunID == *c.SourceRunID {
				h, _ := p.TextHash(c.QuestionText)
				found = a.GeneratedQuestionHash != nil && *a.GeneratedQuestionHash == h && a.Decision != nil && a.Decision.Decision.Strategy == c.Strategy
			}
		}
		if !found {
			return repo.CommitReceipt{}, repo.ErrInvalid
		}
	}
	text := c.QuestionText
	m.loaded.Publications = append(m.loaded.Publications, model.InterviewQuestionPublication{ID: uint64(len(m.loaded.Publications) + 1), UserID: k.UserID, ReportID: k.ReportID, SessionID: k.SessionID, SchemaVersion: 1, QuestionIndex: c.QuestionIndex, QuestionDraft: &text, TopicID: c.TopicID, Strategy: string(c.Strategy), TargetErrorID: c.TargetErrorID, Initial: c.Initial, SourceRunID: c.SourceRunID, DeliveryStatus: string(repo.Prepared)})
	r, err := m.finish(meta, body, nil, len(m.loaded.Events))
	if err == nil && f.err != nil {
		return repo.CommitReceipt{}, f.err
	}
	return r, err
}
func (m *mockRepository) pub(index int32) *model.InterviewQuestionPublication {
	for i := range m.loaded.Publications {
		if m.loaded.Publications[i].QuestionIndex == index {
			return &m.loaded.Publications[i]
		}
	}
	return nil
}
func (m *mockRepository) RecordDelivery(ctx context.Context, k repo.OwnerKey, meta repo.CommandMeta, c repo.DeliveryCommand) (repo.CommitReceipt, error) {
	if err := m.gate(ctx, k, "delivery"); err != nil {
		return repo.CommitReceipt{}, err
	}
	body, old, err := m.identity(k, meta, c)
	if err != nil {
		return repo.CommitReceipt{}, err
	}
	if old != nil {
		return *old, nil
	}
	q := m.pub(c.QuestionIndex)
	if q == nil {
		return repo.CommitReceipt{}, repo.ErrInvalid
	}
	if q.DeliveryStatus == string(repo.Uncertain) {
		return repo.CommitReceipt{}, repo.ErrPublicationUncertain
	}
	q.DeliveryStatus = string(c.Status)
	id := c.AttemptID
	q.DeliveryAttemptID = &id
	return m.finish(meta, body, nil, len(m.loaded.Events))
}
func (m *mockRepository) apply(e interviewstate.Event, source *p.FactSource, version uint64) error {
	dto, err := p.FromEvent(m.key, uint64(len(m.loaded.Events))+1, version, e, source, m.loaded.Sources)
	if err != nil {
		return err
	}
	s, err := interviewstate.Apply(m.loaded.State, e)
	if err != nil {
		return err
	}
	m.loaded.State = s
	m.loaded.Events = append(m.loaded.Events, dto)
	if e.Kind == interviewstate.Discover {
		m.loaded.Snapshot.ErrorSources = append(m.loaded.Snapshot.ErrorSources, p.ErrorSource{ErrorID: interviewstate.ErrorID(m.key.SessionID, e.QuestionIndex, e.FactIndex), Source: *source})
	}
	return nil
}
func (m *mockRepository) ConfirmPublication(ctx context.Context, k repo.OwnerKey, meta repo.CommandMeta, c repo.ConfirmationCommand) (repo.CommitReceipt, error) {
	if err := m.gate(ctx, k, "confirm"); err != nil {
		return repo.CommitReceipt{}, err
	}
	body, old, err := m.identity(k, meta, c)
	if err != nil {
		return repo.CommitReceipt{}, err
	}
	if old != nil {
		return *old, nil
	}
	q := m.pub(c.QuestionIndex)
	if q == nil {
		return repo.CommitReceipt{}, repo.ErrInvalid
	}
	if q.DeliveryStatus == string(repo.Uncertain) {
		return repo.CommitReceipt{}, repo.ErrPublicationUncertain
	}
	if q.DeliveryStatus != string(repo.Written) {
		return repo.CommitReceipt{}, repo.ErrInvalid
	}
	before := len(m.loaded.Events)
	e := interviewstate.Event{ID: c.EventID, SessionID: k.SessionID, TopicID: q.TopicID, Kind: interviewstate.QuestionPublished, QuestionIndex: q.QuestionIndex, TargetErrorID: q.TargetErrorID, Strategy: strategy.Strategy(q.Strategy), Reason: c.Reason}
	if err = m.apply(e, nil, meta.ExpectedVersion+1); err != nil {
		return repo.CommitReceipt{}, err
	}
	q.DeliveryStatus = string(repo.Confirmed)
	return m.finish(meta, body, nil, before)
}
func (m *mockRepository) CommitEvaluation(ctx context.Context, k repo.OwnerKey, meta repo.CommandMeta, c repo.EvaluationCommand) (repo.CommitReceipt, error) {
	if err := m.gate(ctx, k, "evaluate"); err != nil {
		return repo.CommitReceipt{}, err
	}
	m.evaluations = append(m.evaluations, cloned(c))
	m.evalMetas = append(m.evalMetas, meta)
	body, old, err := m.identity(k, meta, c)
	if err != nil {
		return repo.CommitReceipt{}, err
	}
	if old != nil {
		return *old, nil
	}
	f := m.pop("evaluate")
	if f.err != nil && !f.after {
		return repo.CommitReceipt{}, f.err
	}
	before := cloned(m.loaded)
	next := m.next
	m.next++
	raw, _ := json.Marshal(c.Assessment)
	var a p.AssessmentDTO
	_ = json.Unmarshal(raw, &a)
	a.Scope = k
	a.RunID = next
	if err = p.ValidateAssessment(a, m.loaded.Sources); err != nil {
		return repo.CommitReceipt{}, err
	}
	q := m.pub(a.Input.Current.QuestionIndex)
	if q == nil || q.TerminalRunID != nil {
		return repo.CommitReceipt{}, repo.ErrInvalid
	}
	m.loaded.Sources.Runs = append(m.loaded.Sources.Runs, a)
	if c.UseForReport {
		q.TerminalRunID = &next
		id := a.Input.Current.DialogueID
		q.DialogueID = &id
		q.QuestionDraft = nil
	}
	if c.Adopt {
		pin, err := p.Pin(a)
		if err != nil {
			return repo.CommitReceipt{}, err
		}
		m.loaded.Sources.CanonicalRuns = append(m.loaded.Sources.CanonicalRuns, pin)
		q.CanonicalRunID = &next
	}
	oldEvents := len(m.loaded.Events)
	for _, item := range c.Events {
		e := interviewstate.Event{ID: item.ID, SessionID: k.SessionID, TopicID: item.TopicID, Kind: item.Kind, QuestionIndex: item.QuestionIndex, TargetErrorID: item.TargetErrorID, Strategy: item.Strategy, FactIndex: item.FactIndex, Fact: item.Fact, Reason: item.Reason}
		var source *p.FactSource
		if item.Fact != nil {
			input, err := p.ResolveInput(k, a.Input, m.loaded.Sources)
			if err != nil {
				return repo.CommitReceipt{}, err
			}
			e.Answer = input.Answer
			id := next
			if !item.SourceRun.Current {
				id = item.SourceRun.RunID
			}
			source = &p.FactSource{RunID: id, FactIndex: *item.SourceFactIndex}
		}
		if err = m.apply(e, source, meta.ExpectedVersion+1); err != nil {
			m.loaded = before
			return repo.CommitReceipt{}, err
		}
	}
	r, err := m.finish(meta, body, &next, oldEvents)
	if err == nil && f.err != nil {
		return repo.CommitReceipt{}, f.err
	}
	return r, err
}
func (m *mockRepository) CommitEvents(context.Context, repo.OwnerKey, repo.CommandMeta, repo.EventsCommand) (repo.CommitReceipt, error) {
	return repo.CommitReceipt{}, errors.New("unused service mock entry")
}
func (m *mockRepository) Finalize(ctx context.Context, k repo.OwnerKey, meta repo.CommandMeta, c repo.FinalizeCommand) (repo.CommitReceipt, error) {
	if err := m.gate(ctx, k, "finalize"); err != nil {
		return repo.CommitReceipt{}, err
	}
	body, old, err := m.identity(k, meta, c)
	if err != nil {
		return repo.CommitReceipt{}, err
	}
	if old != nil {
		return *old, nil
	}
	for _, q := range m.loaded.Publications {
		if q.DeliveryStatus == string(repo.Uncertain) || q.DeliveryStatus == string(repo.Sending) || q.DeliveryStatus == string(repo.Written) {
			return repo.CommitReceipt{}, repo.ErrPublicationUncertain
		}
	}
	unanswered := []int32{}
	for index := int32(1); index <= m.loaded.State.Published; index++ {
		hasAnswer := false
		for _, d := range m.loaded.Sources.Dialogues {
			if d.QuestionIndex == index {
				hasAnswer = true
			}
		}
		if hasAnswer && m.pub(index).TerminalRunID == nil {
			return repo.CommitReceipt{}, repo.ErrNotReady
		}
		if !hasAnswer {
			unanswered = append(unanswered, index)
		}
	}
	if !reflect.DeepEqual(unanswered, c.Unanswered) {
		return repo.CommitReceipt{}, repo.ErrInvalid
	}
	before := len(m.loaded.Events)
	e := interviewstate.Event{ID: c.EndEventID, SessionID: k.SessionID, TopicID: m.loaded.State.CurrentTopic, Kind: interviewstate.InterviewEnded, QuestionIndex: m.loaded.State.Published, Reason: c.Reason}
	if err = m.apply(e, nil, meta.ExpectedVersion+1); err != nil {
		return repo.CommitReceipt{}, err
	}
	r, err := m.finish(meta, body, nil, before)
	m.loaded.ReadyVersion = &r.Version
	return r, err
}
func (m *mockRepository) LoadReadyBundle(ctx context.Context, k repo.OwnerKey) (repo.ReadyBundle, error) {
	if err := m.gate(ctx, k, "ready"); err != nil {
		return repo.ReadyBundle{}, err
	}
	if m.loaded.ReadyVersion == nil {
		return repo.ReadyBundle{}, repo.ErrNotReady
	}
	return cloned(repo.ReadyBundle{Session: m.loaded, Version: *m.loaded.ReadyVersion, TerminalAssessments: m.loaded.Sources.Runs, Unanswered: []int32{}}), nil
}
