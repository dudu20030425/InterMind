package interviewpersistence

import (
	"ai-eino-interview-agent/chatApp/agent_service/interview"
	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	hv "ai-eino-interview-agent/chatApp/contract/interviewhybrid"
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"time"

	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

func New(repository repo.Repository, workflow Workflow, observer Observer) (*Service, error) {
	if absent(repository) || absent(workflow) {
		return nil, ErrInvalid
	}
	if absent(observer) {
		observer = nil
	}
	return &Service{repository: repository, workflow: workflow, observer: observer}, nil
}
func (s *Service) check(ctx context.Context, k repo.OwnerKey) error {
	if s == nil || absent(s.repository) || ctx == nil || !validOwner(k) {
		return ErrInvalid
	}
	return ctx.Err()
}
func (s *Service) load(ctx context.Context, k repo.OwnerKey) (repo.LoadedSession, error) {
	var zero repo.LoadedSession
	if err := s.check(ctx, k); err != nil {
		return zero, err
	}
	l, err := s.repository.LoadOwned(ctx, k)
	if err != nil {
		return zero, fmt.Errorf("load owned session: %w", err)
	}
	if l.Snapshot.Scope != k {
		return zero, repo.ErrOwnership
	}
	state, err := p.Restore(l.Snapshot, l.Events, l.Sources)
	if err != nil || !reflect.DeepEqual(state, l.State) {
		return zero, fmt.Errorf("restore loaded session: %w", repo.ErrCorruptState)
	}
	for _, q := range l.Publications {
		if q.UserID != k.UserID || q.ReportID != k.ReportID || q.SessionID != k.SessionID {
			return zero, repo.ErrOwnership
		}
	}
	return copyValue(l)
}
func inputFor(l repo.LoadedSession, r Request) (intervieweval.AssessmentInput, p.InputDTO, error) {
	var zero intervieweval.AssessmentInput
	if r.QuestionIndex != l.State.Published || r.QuestionIndex <= 0 || l.State.Ended || l.ReadyVersion != nil {
		return zero, p.InputDTO{}, ErrInvalid
	}
	var current *p.DialogueSource
	history := []p.DialogueSource{}
	for i := range l.Sources.Dialogues {
		d := l.Sources.Dialogues[i]
		if d.QuestionIndex == r.QuestionIndex {
			if current != nil {
				return zero, p.InputDTO{}, ErrInvalid
			}
			x := d
			current = &x
		} else if d.QuestionIndex < r.QuestionIndex {
			history = append(history, d)
		}
	}
	if current == nil {
		return zero, p.InputDTO{}, ErrInvalid
	}
	ref, err := p.Reference(*current)
	if err != nil {
		return zero, p.InputDTO{}, ErrInvalid
	}
	refs := p.InputDTO{SchemaVersion: 1, Domain: r.Domain, Difficulty: r.Difficulty, Current: ref, History: []p.DialogueRef{}}
	sort.Slice(history, func(i, j int) bool { return history[i].QuestionIndex < history[j].QuestionIndex })
	for _, d := range history {
		h, e := p.Reference(d)
		if e != nil {
			return zero, p.InputDTO{}, ErrInvalid
		}
		refs.History = append(refs.History, h)
	}
	in, err := p.ResolveInput(r.Owner, refs, l.Sources)
	if err != nil {
		return zero, p.InputDTO{}, ErrInvalid
	}
	return in, refs, nil
}

// Start performs exactly one workflow call and produces a process-local frozen
// retry plan. Do not call Start again to retry persistence; call Resume instead.
// No repository transaction surrounds Run or Observer.
func (s *Service) Start(ctx context.Context, r Request) (operation *Operation, resultErr error) {
	started := time.Now()
	stage := "validate_input"
	strategyName := ""
	defer func() {
		emitPersistenceDiagnostic(newPersistenceDiagnostic(
			r.Owner.ReportID,
			r.QuestionIndex,
			r.QuestionIndex+1,
			stage,
			strategyName,
			resultErr,
			false,
			false,
			started,
		))
	}()
	if err := s.check(ctx, r.Owner); err != nil {
		return nil, err
	}
	i := r.Identity
	_, supported := interview.OptimizationAgentType(r.Domain)
	if (absent(s.workflow) && absent(s.pipeline) && s.hybrid == nil) || !validID(i.OperationID, 128) || !validID(i.AttemptID, 128) || !validID(i.EvaluationCommandID, 256) || !validID(i.PrepareCommandID, 256) || i.EvaluationCommandID == i.PrepareCommandID || !supported || !validID(r.Difficulty, 128) || (r.NextTopicID != "" && !validID(r.NextTopicID, 256)) {
		return nil, ErrInvalid
	}
	stage = "load_session"
	l, err := s.load(ctx, r.Owner)
	if err != nil {
		return nil, err
	}
	stage = "publication_check"
	if len(l.PendingDialogues) > 0 {
		return nil, repo.ErrPublicationUncertain
	}
	for _, a := range l.Sources.Runs {
		if a.AttemptID == i.AttemptID && a.Input.Current.QuestionIndex == r.QuestionIndex {
			return nil, ErrRecoveryRequired
		}
	}
	found := false
	for _, q := range l.Publications {
		if q.QuestionIndex == r.QuestionIndex {
			found = true
			if q.DeliveryStatus != string(repo.Confirmed) {
				return nil, ErrInvalid
			}
			if q.TerminalRunID != nil {
				return nil, ErrAlreadyAssessed
			}
		}
	}
	if !found {
		return nil, ErrInvalid
	}
	input, refs, err := inputFor(l, r)
	if err != nil {
		return nil, err
	}
	budget, err := l.State.Budget()
	if err != nil {
		return nil, ErrInvalid
	}
	if r.TerminalFailure != nil {
		stage = "terminal_failure"
		return s.startTerminalFailure(ctx, r, l, input, refs, budget)
	}
	// Workflow owns this fresh history slice; the canonical references and loaded
	// data retained below cannot be changed through its arguments.
	stage = "input_copy"
	modelInput, err := copyValue(input)
	if err != nil {
		return nil, err
	}
	var returned interviewworkflow.Result
	var callErr, compositionBlocked error
	observations := Observations{Corrections: []Observation{}, NewFactIndices: []int{}}
	var associationError *p.ErrorDTO
	var hybridDetails *hv.Payload
	var hybridDetailsV2 *hv.PayloadV2
	stage = "compose"
	if s.pipeline != nil || s.hybrid != nil {
		var composed composition
		if s.hybrid != nil {
			composed, err = s.composeHybrid(ctx, r, l, modelInput, refs, budget)
		} else {
			composed, err = s.compose(ctx, r, l, modelInput, refs, budget)
		}
		hybridDetails = composed.details
		hybridDetailsV2 = composed.detailsV2
		if err != nil {
			return nil, fmt.Errorf("compose hybrid: %w", err)
		}
		returned, callErr = composed.result, composed.result.Err
		if composed.result.Decision.Strategy != "" {
			strategyName = string(composed.result.Decision.Strategy)
		}
		observations, associationError, compositionBlocked = composed.observations, composed.associationError, composed.blocked
	} else {
		returned, callErr = s.workflow.Run(ctx, modelInput, budget)
		if returned.Decision.Strategy != "" {
			strategyName = string(returned.Decision.Strategy)
		}
	}
	var eligible [][]int
	if hybridDetails != nil {
		eligible = append(eligible, hybridDetails.Eligible)
	} else if hybridDetailsV2 != nil {
		eligible = append(eligible, hybridDetailsV2.Eligible)
	}
	stage = "adapt"
	a, draft, err := adapt(ctx, input, refs, i.AttemptID, l.Snapshot.Version, budget, returned, callErr, eligible...)
	if err != nil {
		return nil, fmt.Errorf("adapt assessment: %w", err)
	}
	if hybridDetails != nil {
		a.SchemaVersion = p.HybridAssessmentV2
		hybridDetails.ProjectionHash = hv.ProjectionHash(a.Fact)
	} else if hybridDetailsV2 != nil {
		a.SchemaVersion = p.HybridAssessmentV2
		hybridDetailsV2.Fact = a.Fact
		hybridDetailsV2.ProjectionHash = hv.ProjectionHashV2(a.Fact)
	}
	if s.pipeline == nil && s.hybrid == nil && s.observer != nil && ctx.Err() == nil {
		stage = "observer"
		view := ObservationInput{Owner: r.Owner, Question: refs.Current, PublishedTarget: l.State.Questions[r.QuestionIndex].TargetErrorID, Assessment: a}
		view, err = copyValue(view)
		if err != nil {
			return nil, err
		}
		observations, err = s.observer.Observe(ctx, view)
		if err != nil {
			associationError = p.CaptureError(err, p.StageWorkflow)
			observations = Observations{Corrections: []Observation{}, NewFactIndices: []int{}}
		}
	}
	if err = ctx.Err(); err != nil {
		a.WorkflowError = p.CaptureError(err, p.StageWorkflow)
		a.GeneratedQuestionHash = nil
		draft = nil
		if err == context.DeadlineExceeded {
			a.WorkflowStatus = p.WorkflowDeadline
		} else {
			a.WorkflowStatus = p.WorkflowCanceled
		}
	}
	if draft != nil {
		if draft.Strategy == "NEW_TOPIC" {
			draft.TopicID = r.NextTopicID
		} else {
			draft.TopicID = l.State.CurrentTopic
		}
	}
	stage = "events_for"
	command, linkages, blocked, err := eventsFor(r, l, a, observations, associationError, draft)
	if err != nil {
		return nil, errors.Join(errEventsFor, fmt.Errorf("build evaluation events: %w", err))
	}
	blocked = errors.Join(blocked, compositionBlocked)
	op := &Operation{service: s, owner: r.Owner, meta: repo.CommandMeta{ID: i.EvaluationCommandID, ExpectedVersion: l.Snapshot.Version}, command: command, prepareID: i.PrepareCommandID, blocked: blocked}
	if hybridDetails != nil {
		stage = "hybrid_v1_encode"
		op.hybridDetails, err = hv.Encode(*hybridDetails)
		if err != nil {
			return nil, errors.Join(errHybridV1Encode, err)
		}
	} else if hybridDetailsV2 != nil {
		stage = "hybrid_v2_encode"
		op.hybridDetails, err = hv.EncodeV2(*hybridDetailsV2)
		if err != nil {
			return nil, errors.Join(errHybridV2Encode, err)
		}
	}
	op.result = Result{Assessment: command.Assessment, Decision: command.Assessment.Decision, Draft: draft, Linkages: linkages, ExecutionError: command.Assessment.WorkflowError, AssociationError: associationError}
	stage = "operation_ready"
	return op, nil
}
func operationResult(op *Operation) Result {
	out, err := copyValue(op.result)
	if err != nil {
		panic("internal service result contains non-JSON data")
	}
	return out
}

// Resume never invokes models, changes an ExpectedVersion, or replaces a fixed
// terminal/canonical run. Unknown commits can only retry the exact frozen body.
func (s *Service) Resume(ctx context.Context, k repo.OwnerKey, op *Operation) (result Result, resultErr error) {
	if op == nil || op.service != s || op.owner != k {
		return Result{}, ErrInvalid
	}
	op.mu.Lock()
	defer op.mu.Unlock()
	started := time.Now()
	stage := "check"
	commitEntered := false
	commitSucceeded := false
	current := op.command.Assessment.Input.Current.QuestionIndex
	next := current + 1
	defer func() {
		if op.result.Draft != nil {
			next = op.result.Draft.QuestionIndex
		}
		strategyName := ""
		if op.result.Decision != nil {
			strategyName = string(op.result.Decision.Decision.Strategy)
		}
		emitPersistenceDiagnostic(newPersistenceDiagnostic(
			op.owner.ReportID,
			current,
			next,
			stage,
			strategyName,
			resultErr,
			commitEntered,
			commitSucceeded,
			started,
		))
	}()
	finish := func(err error) (Result, error) {
		return operationResult(op), errors.Join(err, restoredError(op.result.ExecutionError), restoredError(op.result.AssociationError), op.blocked)
	}
	if err := s.check(ctx, k); err != nil {
		return finish(err)
	}
	stage = "version_guard"
	if op.versionError != nil {
		return finish(op.versionError)
	}
	if op.result.EvaluationReceipt == nil {
		stage = "copy_command"
		command, err := copyValue(op.command)
		if err != nil {
			return finish(err)
		}
		var receipt repo.CommitReceipt
		if op.hybridDetails != nil {
			data := append([]byte(nil), op.hybridDetails...)
			repository, ok := s.repository.(repo.HybridRepository)
			if !ok {
				return finish(ErrInvalid)
			}
			digest := hv.Digest(data)
			if _, decodeErr := hv.DecodeV2(data); decodeErr == nil {
				digest = hv.DigestV2(data)
			}
			stage = "commit_hybrid"
			commitEntered = true
			receipt, err = repository.CommitHybridEvaluation(ctx, k, op.meta, repo.HybridEvaluationCommand{Evaluation: command, Details: data, Digest: digest})
		} else {
			stage = "commit_evaluation"
			commitEntered = true
			receipt, err = s.repository.CommitEvaluation(ctx, k, op.meta, command)
		}
		if err == nil {
			commitSucceeded = true
		}
		if err != nil {
			if errors.Is(err, repo.ErrVersionConflict) {
				op.versionError = err
				op.result.VersionBlocked = true
			}
			return finish(err)
		}
		stage = "commit_receipt"
		if receipt.CommandID != op.meta.ID || receipt.Version != op.meta.ExpectedVersion+1 || receipt.RunID == nil || *receipt.RunID == 0 {
			return finish(repo.ErrCorruptState)
		}
		stage = "copy_commit_receipt"
		receipt, err = copyValue(receipt)
		if err != nil {
			return finish(err)
		}
		op.result.EvaluationReceipt = &receipt
		stage = "commit_succeeded"
	}
	if op.blocked != nil || op.result.Draft == nil {
		stage = "post_commit"
		return finish(nil)
	}
	if op.prepare == nil {
		stage = "prepare_command"
		d := op.result.Draft
		id := *op.result.EvaluationReceipt.RunID
		op.prepare = &repo.PrepareQuestionCommand{QuestionIndex: d.QuestionIndex, QuestionText: d.QuestionText, TopicID: d.TopicID, Strategy: d.Strategy, TargetErrorID: d.TargetErrorID, SourceRunID: &id, AssociationEventID: d.AssociationEventID}
		op.prepareMeta = &repo.CommandMeta{ID: op.prepareID, ExpectedVersion: op.result.EvaluationReceipt.Version}
	}
	if op.result.PrepareReceipt == nil {
		stage = "prepare_question"
		command, err := copyValue(*op.prepare)
		if err != nil {
			return finish(err)
		}
		receipt, err := s.repository.PrepareQuestion(ctx, k, *op.prepareMeta, command)
		if err != nil {
			if errors.Is(err, repo.ErrVersionConflict) {
				op.versionError = err
				op.result.VersionBlocked = true
			}
			return finish(err)
		}
		stage = "prepare_receipt"
		if receipt.CommandID != op.prepareMeta.ID || receipt.Version != op.prepareMeta.ExpectedVersion+1 {
			return finish(repo.ErrCorruptState)
		}
		receipt, err = copyValue(receipt)
		if err != nil {
			return finish(err)
		}
		op.result.PrepareReceipt = &receipt
		op.result.Draft.Prepared = true
	}
	stage = "resume_ready"
	return finish(nil)
}
