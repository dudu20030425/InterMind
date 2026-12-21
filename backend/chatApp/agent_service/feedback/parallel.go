package feedback

import (
	"context"
	"errors"
	"fmt"

	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

type ExecutionStatus string

const (
	NotStarted ExecutionStatus = "not_started"
	Succeeded  ExecutionStatus = "succeeded"
	Failed     ExecutionStatus = "failed"
	Canceled   ExecutionStatus = "canceled"
)

// RoleResult contains a value only after successful execution and validation.
// These are in-process execution results, not model output or persisted records.
type RoleResult[T any] struct {
	Status ExecutionStatus
	Value  *T
	Err    error
}

func (r RoleResult[T]) Success() bool {
	return r.Status == Succeeded && r.Value != nil && r.Err == nil
}

var ErrAllAssessmentsFailed = errors.New("both assessment roles failed")

type ParallelAssessment struct {
	QuestionIndex int32
	Quality       RoleResult[intervieweval.QualityAssessment]
	Fact          RoleResult[intervieweval.FactAssessment]
	Checklist     *intervieweval.ChecklistAssessment
	// Degraded marks a server-authorized both-role model/evidence failure.
	// Role errors remain intact and routing may only take the safe new-topic
	// fallback; no missing output is promoted to an evaluation value.
	Degraded bool
	// Err matches the method error: nil for full/partial success; non-nil for
	// preflight failure, both-role failure, or parent cancellation/deadline.
	Err error
}

func (p ParallelAssessment) BothSucceeded() bool {
	return p.Err == nil && p.Quality.Success() && p.Fact.Success()
}

func (p ParallelAssessment) PartialSuccess() bool {
	return p.Err == nil && p.Quality.Success() != p.Fact.Success()
}

// ToAnswerAssessment refuses partial, failed, canceled and zero-value results.
func (p ParallelAssessment) ToAnswerAssessment(input intervieweval.AssessmentInput) (intervieweval.AnswerAssessment, error) {
	var zero intervieweval.AnswerAssessment
	if p.Err != nil {
		return zero, p.Err
	}
	if !p.BothSucceeded() {
		return zero, fmt.Errorf("parallel feedback: complete successful results required")
	}
	result := intervieweval.AnswerAssessment{QuestionIndex: p.QuestionIndex, Quality: *p.Quality.Value, Fact: *p.Fact.Value}
	if err := result.Validate(input); err != nil {
		return zero, fmt.Errorf("parallel feedback aggregate: %w", err)
	}
	return result, nil
}

func roleResult[T any](value T, err error) RoleResult[T] {
	if err != nil {
		return RoleResult[T]{Status: Failed, Err: err}
	}
	return RoleResult[T]{Status: Succeeded, Value: &value}
}

func cloneInput(input intervieweval.AssessmentInput) intervieweval.AssessmentInput {
	// DialogueTurn contains only values/immutable strings; copying the slice is
	// sufficient. Each worker receives a separate backing array as well.
	input.History = append([]intervieweval.DialogueTurn(nil), input.History...)
	return input
}

func cancelRole[T any](r RoleResult[T], cause error) RoleResult[T] {
	if r.Status == NotStarted || (!r.Success() && errors.Is(r.Err, cause)) {
		return RoleResult[T]{Status: Canceled, Err: cause}
	}
	return r
}

// AssessParallel preserves Assess's sequential baseline. A role failure does not
// cancel its sibling. Partial success has nil method error and explicit role Err;
// both failures return ErrAllAssessmentsFailed joined with the role errors.
// Parent cancellation takes precedence and prevents full/partial-success flags.
//
// Callers must not concurrently mutate History while its entry snapshot is being
// copied. No caller-owned slice is retained or written after that copy. Workers
// own separate inputs/results, and each sends once to a channel of capacity one.
// Channels need no close: the receiver counts two messages, never ranges, and
// never closes a channel while a late worker might still send. Injected models
// must honor context; cancellation cannot forcibly stop uncooperative models.
func (s *Service) AssessParallel(ctx context.Context, input intervieweval.AssessmentInput) (ParallelAssessment, error) {
	return s.assessParallel(ctx, input, nil)
}

// AssessParallelWithChecklist keeps the existing parallel Quality/Fact path but
// uses the Opt2 Quality extension for the Quality role.
func (s *Service) AssessParallelWithChecklist(ctx context.Context, input intervieweval.AssessmentInput, basis intervieweval.ChecklistBasis) (ParallelAssessment, error) {
	if err := basis.Validate(); err != nil {
		return ParallelAssessment{}, fmt.Errorf("parallel feedback: authoritative confirmed basis required: %w", err)
	}
	if s == nil || s.quality == nil {
		return ParallelAssessment{}, fmt.Errorf("parallel feedback: uninitialized service")
	}
	if _, ok := s.quality.(ChecklistQualityEvaluator); !ok {
		return ParallelAssessment{}, fmt.Errorf("parallel feedback: checklist evaluator unavailable")
	}
	return s.assessParallel(ctx, input, &basis)
}

type qualityOutcome struct {
	quality   RoleResult[intervieweval.QualityAssessment]
	checklist *intervieweval.ChecklistAssessment
}

func (s *Service) assessParallel(ctx context.Context, input intervieweval.AssessmentInput, basis *intervieweval.ChecklistBasis) (ParallelAssessment, error) {
	snapshot := cloneInput(input)
	out := ParallelAssessment{
		QuestionIndex: snapshot.QuestionIndex,
		Quality:       RoleResult[intervieweval.QualityAssessment]{Status: NotStarted},
		Fact:          RoleResult[intervieweval.FactAssessment]{Status: NotStarted},
	}
	preflight := ctx.Err()
	if preflight == nil && (s == nil || s.quality == nil || s.fact == nil) {
		preflight = fmt.Errorf("parallel feedback: uninitialized service")
	}
	if preflight == nil {
		preflight = snapshot.Validate()
	}
	if preflight != nil {
		out.Err = fmt.Errorf("parallel feedback preflight: %w", preflight)
		out.Quality.Err, out.Fact.Err = out.Err, out.Err
		return out, out.Err
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	qualityInput, factInput := cloneInput(snapshot), cloneInput(snapshot)
	qualityDone := make(chan qualityOutcome, 1)
	factDone := make(chan RoleResult[intervieweval.FactAssessment], 1)
	go func() {
		if basis == nil {
			value, err := s.quality.EvaluateQuality(runCtx, qualityInput)
			qualityDone <- qualityOutcome{quality: roleResult(value, err)}
			return
		}
		value, err := s.quality.(ChecklistQualityEvaluator).EvaluateQualityWithChecklist(runCtx, qualityInput, *basis)
		if err != nil {
			qualityDone <- qualityOutcome{quality: roleResult(intervieweval.QualityAssessment{}, err)}
			return
		}
		checklist := intervieweval.ChecklistAssessment{Items: append([]intervieweval.ChecklistItem(nil), value.Checklist...)}
		qualityDone <- qualityOutcome{
			quality:   roleResult(value.Quality, nil),
			checklist: &checklist,
		}
	}()
	go func() {
		value, err := s.fact.VerifyFacts(runCtx, factInput)
		factDone <- roleResult(value, err)
	}()
	for remaining := 2; remaining > 0; remaining-- {
		select {
		case <-ctx.Done():
			// Preserve already collected values. Uncollected roles are canceled
			// from this call's perspective; late results are not promoted.
			out.Quality = cancelRole(out.Quality, ctx.Err())
			out.Fact = cancelRole(out.Fact, ctx.Err())
			out.Err = ctx.Err()
			return out, out.Err
		case result := <-qualityDone:
			out.Quality = result.quality
			out.Checklist = result.checklist
			qualityDone = nil
		case result := <-factDone:
			out.Fact = result
			factDone = nil
		}
	}
	if err := ctx.Err(); err != nil {
		out.Quality, out.Fact = cancelRole(out.Quality, err), cancelRole(out.Fact, err)
		out.Err = err
		return out, err
	}
	if !out.Quality.Success() && !out.Fact.Success() {
		out.Err = errors.Join(ErrAllAssessmentsFailed, out.Quality.Err, out.Fact.Err)
		return out, out.Err
	}
	if out.BothSucceeded() {
		if _, err := out.ToAnswerAssessment(snapshot); err != nil {
			out.Err = err
			return out, err
		}
	}
	return out, nil
}
