package fact

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

type VerificationTaskKind string
type VerificationTaskState string

const (
	VerificationRuleTask     VerificationTaskKind  = "rule"
	VerificationSelectTask   VerificationTaskKind  = "select"
	VerificationEvidenceTask VerificationTaskKind  = "evidence_batch"
	VerificationReserved     VerificationTaskState = "reserved"
	VerificationRunning      VerificationTaskState = "running"
	VerificationSucceeded    VerificationTaskState = "succeeded"
	VerificationFailed       VerificationTaskState = "failed"
	VerificationCanceled     VerificationTaskState = "canceled"
)

// Runtime work description from the authorized plan, not caller-chosen routing.
type VerificationTask struct {
	ID, ReservationID string
	Kind              VerificationTaskKind
	State             VerificationTaskState
	ClaimID, BatchID  string
	ClaimIDs          []string
	DependsOn         []string
	Method            fv.VerificationMethod
	EvidenceDomain    fv.EvidenceDomain
	Rule              fv.RuleReference
	QueryPlanKey      string
}

func verificationTasks(rid string, p fv.RoutePlan) []VerificationTask {
	tasks := []VerificationTask{}
	selects := map[string]string{}
	add := func(task VerificationTask) {
		task.ID, task.ReservationID, task.State = fmt.Sprintf("%s_t_%d", rid, len(tasks)+1), rid, VerificationReserved
		tasks = append(tasks, task)
	}
	for _, c := range p.Claims {
		if c.Disposition != fv.RoutePlanned {
			continue
		}
		for _, method := range c.RequiredMethods {
			task := VerificationTask{ClaimID: c.ClaimID, ClaimIDs: []string{}, DependsOn: []string{}}
			if method == fv.MethodRule {
				task.Kind, task.Rule = VerificationRuleTask, c.Rules[0]
			} else {
				task.Kind, task.QueryPlanKey = VerificationSelectTask, c.QueryPlanKey
			}
			add(task)
			if task.Kind == VerificationSelectTask {
				selects[c.ClaimID] = tasks[len(tasks)-1].ID
			}
		}
	}
	for _, batch := range p.EvidenceBatches {
		task := VerificationTask{Kind: VerificationEvidenceTask, BatchID: batch.BatchID, ClaimIDs: slices.Clone(batch.ClaimIDs), DependsOn: []string{}}
		for _, id := range batch.ClaimIDs {
			task.DependsOn = append(task.DependsOn, selects[id])
		}
		add(task)
	}
	return tasks
}

func cloneVerificationTask(t VerificationTask) VerificationTask {
	t.ClaimIDs, t.DependsOn = slices.Clone(t.ClaimIDs), slices.Clone(t.DependsOn)
	return t
}

func cloneVerificationReservation(r VerificationReservation) VerificationReservation {
	r.Tasks = slices.Clone(r.Tasks)
	for i := range r.Tasks {
		r.Tasks[i] = cloneVerificationTask(r.Tasks[i])
	}
	return r
}

// Task is a live state query; receipt.Tasks remains the immutable commit view.
func (l *VerificationBudgetLedger) Task(reservationID, taskID string) (VerificationTask, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t, ok := l.tasks[taskID]; ok && t.ReservationID == reservationID {
		return cloneVerificationTask(*t), nil
	}
	return VerificationTask{}, ErrVerificationTask
}

// RunReserved is for trusted executors only, never a frontend code-execution API.
// The callback runs synchronously outside the mutex. Cancellation does not free
// a slot until that callback actually exits. Panics become ErrVerificationPanic.
func (l *VerificationBudgetLedger) RunReserved(ctx context.Context, reservationID, taskID string, run func(context.Context) error) (err error) {
	if err := verificationContextError(ctx); err != nil {
		return err
	}
	if run == nil {
		return ErrVerificationBinding
	}
	l.mu.Lock()
	task, exists := l.tasks[taskID]
	if !exists || task.ReservationID != reservationID || task.State != VerificationReserved {
		l.mu.Unlock()
		return ErrVerificationTask
	}
	if err := l.parent.Err(); err != nil {
		l.mu.Unlock()
		return err
	}
	now := l.now()
	if !now.Before(l.deadline) {
		l.mu.Unlock()
		return context.DeadlineExceeded
	}
	for _, id := range task.DependsOn {
		dependency := l.tasks[id]
		if dependency == nil || dependency.State == VerificationReserved || dependency.State == VerificationRunning {
			l.mu.Unlock()
			return ErrVerificationDependency
		}
	}
	b := l.req.Context.Policy.Budget
	if task.Kind == VerificationSelectTask && l.runningSelects >= b.ConcurrentSelects || task.Kind == VerificationEvidenceTask && l.runningBatches >= b.ConcurrentEvidenceBatches {
		l.mu.Unlock()
		return ErrVerificationBusy
	}
	deadline := l.deadline
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	stageMS := 0
	if task.Kind == VerificationSelectTask {
		stageMS = b.SelectMS
	} else if task.Kind == VerificationEvidenceTask {
		stageMS = b.EvidenceBatchMS
	}
	if stageMS > 0 && now.Add(time.Duration(stageMS)*time.Millisecond).Before(deadline) {
		deadline = now.Add(time.Duration(stageMS) * time.Millisecond)
	}
	execCtx, cancel := context.WithDeadline(ctx, deadline)
	stopParent := context.AfterFunc(l.parent, cancel)
	if err := execCtx.Err(); err != nil {
		stopParent()
		cancel()
		l.mu.Unlock()
		return err
	}
	if err := l.parent.Err(); err != nil {
		stopParent()
		cancel()
		l.mu.Unlock()
		return err
	}
	task.State = VerificationRunning
	if task.Kind == VerificationSelectTask {
		l.runningSelects++
	} else if task.Kind == VerificationEvidenceTask {
		l.runningBatches++
	}
	l.mu.Unlock()
	err = ErrVerificationPanic // Also leaves a terminal task if a callback Goexits.
	defer func() {
		l.mu.Lock()
		// A callback's late nil result never becomes a successful task result.
		if ctxErr := execCtx.Err(); ctxErr != nil {
			err = ctxErr
		} else if parentErr := l.parent.Err(); parentErr != nil {
			err = parentErr
		} else if !l.now().Before(deadline) {
			err = context.DeadlineExceeded
		}
		task.State = VerificationSucceeded
		if err == context.Canceled || err == context.DeadlineExceeded {
			task.State = VerificationCanceled
		} else if err != nil {
			task.State = VerificationFailed
		}
		if task.Kind == VerificationSelectTask {
			l.runningSelects--
		} else if task.Kind == VerificationEvidenceTask {
			l.runningBatches--
		}
		l.mu.Unlock()
		stopParent()
		cancel()
	}()
	err = invokeVerificationCallback(execCtx, run)
	return err // No accounting mutation, refunds, retry or permission re-arming.
}

func invokeVerificationCallback(ctx context.Context, run func(context.Context) error) (err error) {
	defer func() {
		if recover() != nil {
			err = ErrVerificationPanic
		}
	}()
	err = run(ctx)
	// Error.Is can itself call caller code. Normalize outside the mutex and
	// inside the panic boundary, never while updating shared task state.
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return err
}
