package feedback

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

const parallelQualityJSON = `{"completeness":"sufficient","depth":"insufficient","reasoning":"sufficient","engineering":"not_applicable","innovation":"not_applicable","strengths":[],"deficiencies":["需要补充推导"],"follow_up_topics":["边界条件"]}`
const parallelFactJSON = `{"status":"completed","claims":[{"quote":"查询是 O(1)","claim":"查询具有常数复杂度","claim_type":"complexity","verdict":"unknown","severity":"none","reason":"缺少数据结构与适用条件","correction":""}]}`

type parallelModel struct {
	generate func(context.Context, []*schema.Message) (*schema.Message, error)
}

func (m *parallelModel) Generate(ctx context.Context, messages []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	return m.generate(ctx, messages)
}
func (m *parallelModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("unexpected stream")
}
func (m *parallelModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return nil, errors.New("unexpected tools")
}

type contextMarker struct{}

type invocation struct {
	role     int
	input    intervieweval.AssessmentInput
	deadline time.Time
	marker   any
	err      error
}

type harness struct {
	service  *Service
	entered  chan invocation
	finished chan int
	canceled chan int
	gates    [2]chan struct{}
}

func newHarness(t *testing.T, roleErrors [2]error) *harness {
	t.Helper()
	h := &harness{entered: make(chan invocation, 2), finished: make(chan int, 2), canceled: make(chan int, 2)}
	var models [2]model.ToolCallingChatModel
	for role := range models {
		h.gates[role] = make(chan struct{})
		models[role] = &parallelModel{generate: func(ctx context.Context, messages []*schema.Message) (*schema.Message, error) {
			call := invocation{role: role, marker: ctx.Value(contextMarker{})}
			call.deadline, _ = ctx.Deadline()
			if len(messages) != 2 || messages[0].Role != schema.System || messages[1].Role != schema.User {
				call.err = errors.New("incorrect model messages")
			} else {
				_, text, _ := strings.Cut(messages[1].Content, "\n")
				call.err = json.Unmarshal([]byte(text), &call.input)
			}
			h.entered <- call
			select {
			case <-ctx.Done():
				h.canceled <- role
				return nil, ctx.Err()
			case <-h.gates[role]:
			}
			h.finished <- role
			if roleErrors[role] != nil {
				return nil, roleErrors[role]
			}
			text := []string{parallelQualityJSON, parallelFactJSON}[role]
			return schema.AssistantMessage(text, nil), nil
		}}
	}
	var err error
	h.service, err = NewService(context.Background(), models[0], models[1])
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func parallelInput() intervieweval.AssessmentInput {
	return intervieweval.AssessmentInput{
		QuestionIndex: 2, Question: "解释查询复杂度", Answer: "查询是 O(1)", Domain: "Python", Difficulty: "medium",
		History: []intervieweval.DialogueTurn{{QuestionIndex: 1, Question: "适用背景？", Answer: "缓存查询。"}},
	}
}

type parallelReturn struct {
	result ParallelAssessment
	err    error
}

func launch(s *Service, ctx context.Context, input intervieweval.AssessmentInput) <-chan parallelReturn {
	done := make(chan parallelReturn, 1)
	go func() {
		result, err := s.AssessParallel(ctx, input)
		done <- parallelReturn{result, err}
	}()
	return done
}

// Timeouts are deadlock watchdogs, never evidence of parallel execution.
func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("synchronization watchdog expired")
		var zero T
		return zero
	}
}

func assertBothEntered(t *testing.T, h *harness, input intervieweval.AssessmentInput) [2]invocation {
	t.Helper()
	var calls [2]invocation
	seen := make(map[int]bool)
	for i := 0; i < 2; i++ {
		call := receive(t, h.entered)
		if call.err != nil || !reflect.DeepEqual(call.input, input) || seen[call.role] {
			t.Fatalf("incorrect or duplicate invocation: %+v", call)
		}
		seen[call.role] = true
		calls[call.role] = call
	}
	t.Log("BARRIER: both distinct models entered Generate while both release gates remained closed")
	return calls
}

func TestAssessParallelFanOutAndCompletionOrders(t *testing.T) {
	for _, first := range []int{0, 1} {
		t.Run([]string{"quality_first", "fact_first"}[first], func(t *testing.T) {
			parent := context.WithValue(context.Background(), contextMarker{}, "caller")
			ctx, cancel := context.WithTimeout(parent, 5*time.Second)
			defer cancel()
			h := newHarness(t, [2]error{})
			input := parallelInput()
			expected := cloneInput(input)
			done := launch(h.service, ctx, input)
			calls := assertBothEntered(t, h, expected)
			deadline, _ := ctx.Deadline()
			for _, call := range calls {
				if call.marker != "caller" || !call.deadline.Equal(deadline) {
					t.Fatal("parent context value or deadline lost")
				}
			}
			// Both model inputs have been serialized; only the method-owned entry
			// snapshot may now be used for final aggregate validation.
			input.History[0].Question = ""
			close(h.gates[first])
			if receive(t, h.finished) != first {
				t.Fatal("incorrect first model completion")
			}
			close(h.gates[1-first])
			if receive(t, h.finished) != 1-first {
				t.Fatal("incorrect second model completion")
			}
			out := receive(t, done)
			if out.err != nil || !out.result.BothSucceeded() || out.result.PartialSuccess() {
				t.Fatalf("got (%+v, %v)", out.result, out.err)
			}
			aggregate, err := out.result.ToAnswerAssessment(expected)
			if err != nil || aggregate.QuestionIndex != expected.QuestionIndex ||
				aggregate.Quality.Depth != intervieweval.QualityInsufficient || aggregate.Fact.Claims[0].Verdict != intervieweval.VerdictUnknown {
				t.Fatalf("role placement or conversion failed: %+v / %v", aggregate, err)
			}
			t.Logf("ORDER: %d -> %d; role placement and complete aggregate validation passed", first, 1-first)
		})
	}
}

func TestAssessParallelPartialAndBothFailures(t *testing.T) {
	qualityErr, factErr := errors.New("quality unavailable"), errors.New("fact unavailable")
	tests := []struct {
		name string
		errs [2]error
	}{
		{"quality_failure", [2]error{qualityErr, nil}},
		{"fact_failure", [2]error{nil, factErr}},
		{"role_timeout_is_execution_failure", [2]error{nil, context.DeadlineExceeded}},
		{"both_failure", [2]error{qualityErr, factErr}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			h := newHarness(t, tt.errs)
			done := launch(h.service, ctx, parallelInput())
			assertBothEntered(t, h, parallelInput())
			first := 0
			if tt.errs[0] == nil {
				first = 1
			}
			close(h.gates[first])
			receive(t, h.finished)
			close(h.gates[1-first])
			receive(t, h.finished)
			out := receive(t, done)
			bothFailed := tt.errs[0] != nil && tt.errs[1] != nil
			if (out.err != nil) != bothFailed || out.result.PartialSuccess() == bothFailed || out.result.BothSucceeded() {
				t.Fatalf("incorrect failure semantics: %+v / %v", out.result, out.err)
			}
			if out.result.Quality.Success() != (tt.errs[0] == nil) || out.result.Fact.Success() != (tt.errs[1] == nil) {
				t.Fatal("sibling failure canceled or fabricated the other role")
			}
			if tt.errs[0] != nil && (out.result.Quality.Value != nil || out.result.Quality.Status != Failed || !errors.Is(out.result.Quality.Err, tt.errs[0])) {
				t.Fatal("quality failure lost or converted into a value")
			}
			if tt.errs[1] != nil && (out.result.Fact.Value != nil || out.result.Fact.Status != Failed || !errors.Is(out.result.Fact.Err, tt.errs[1])) {
				t.Fatal("fact failure lost or converted into unknown/correct")
			}
			if bothFailed && (!errors.Is(out.err, ErrAllAssessmentsFailed) || !errors.Is(out.err, qualityErr) || !errors.Is(out.err, factErr)) {
				t.Fatal("aggregate failure must retain both causes")
			}
			if _, err := out.result.ToAnswerAssessment(parallelInput()); err == nil {
				t.Fatal("partial/failed result converted into complete assessment")
			}
			t.Logf("RESULT: quality=%s fact=%s partial=%v aggregate_error=%v", out.result.Quality.Status, out.result.Fact.Status, out.result.PartialSuccess(), out.err)
		})
	}
}

func TestAssessParallelParentCancellationAndDeadline(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		t.Run(map[bool]string{false: "cancel", true: "deadline"}[deadline], func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			if deadline {
				cancel()
				ctx, cancel = context.WithTimeout(context.Background(), time.Second)
			}
			defer cancel()
			h := newHarness(t, [2]error{})
			done := launch(h.service, ctx, parallelInput())
			assertBothEntered(t, h, parallelInput())
			if !deadline {
				cancel()
			}
			out := receive(t, done)
			if !errors.Is(out.err, ctx.Err()) || out.err == nil || out.result.Err == nil || out.result.BothSucceeded() || out.result.PartialSuccess() {
				t.Fatalf("incorrect cancellation result: %+v / %v", out.result, out.err)
			}
			seen := map[int]bool{receive(t, h.canceled): true}
			seen[receive(t, h.canceled)] = true
			if len(seen) != 2 || out.result.Quality.Status != Canceled || out.result.Fact.Status != Canceled {
				t.Fatalf("parent cancellation not propagated to both roles: %+v", out.result)
			}
			if _, err := out.result.ToAnswerAssessment(parallelInput()); !errors.Is(err, ctx.Err()) {
				t.Fatalf("canceled conversion: %v", err)
			}
			t.Logf("CANCEL: both model contexts observed %v; no complete/partial success", out.err)
		})
	}
}

func TestParallelResultAndInputOwnership(t *testing.T) {
	input := parallelInput()
	snapshot := cloneInput(input)
	qInput, fInput := cloneInput(snapshot), cloneInput(snapshot)
	qInput.History[0].Answer = "worker mutation"
	input.History[0].Question = "caller mutation"
	if snapshot.History[0].Answer != "缓存查询。" || fInput.History[0].Answer != "缓存查询。" || snapshot.History[0].Question != "适用背景？" {
		t.Fatal("history backing arrays are shared")
	}
	if (ParallelAssessment{}).BothSucceeded() || (ParallelAssessment{}).PartialSuccess() {
		t.Fatal("zero result is successful")
	}
	if _, err := (ParallelAssessment{}).ToAnswerAssessment(parallelInput()); err == nil {
		t.Fatal("zero result converted into complete assessment")
	}
	var q intervieweval.QualityAssessment
	var f intervieweval.FactAssessment
	_ = json.Unmarshal([]byte(parallelQualityJSON), &q)
	_ = json.Unmarshal([]byte(parallelFactJSON), &f)
	p := ParallelAssessment{QuestionIndex: 99, Quality: roleResult(q, nil), Fact: roleResult(f, nil)}
	if _, err := p.ToAnswerAssessment(parallelInput()); err == nil {
		t.Fatal("mismatched question index accepted")
	}
	p.QuestionIndex, p.Quality.Value = 2, &intervieweval.QualityAssessment{}
	if _, err := p.ToAnswerAssessment(parallelInput()); err == nil {
		t.Fatal("invalid quality accepted during conversion")
	}
}

func TestAssessParallelPreflight(t *testing.T) {
	h := newHarness(t, [2]error{})
	if out, err := h.service.AssessParallel(context.Background(), intervieweval.AssessmentInput{}); err == nil || out.Err == nil || out.Quality.Status != NotStarted || out.Fact.Status != NotStarted {
		t.Fatalf("invalid input preflight: %+v / %v", out, err)
	}
	if _, err := (&Service{}).AssessParallel(context.Background(), parallelInput()); err == nil {
		t.Fatal("zero service accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.service.AssessParallel(ctx, parallelInput()); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled preflight: %v", err)
	}
	select {
	case <-h.entered:
		t.Fatal("preflight failures invoked a model")
	default:
	}
}

func TestAssessParallelDoesNotForceStopModels(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered, returned := make(chan int, 2), make(chan int, 2)
	release := make(chan struct{})
	// Always release deliberately uncooperative test models, including on failure.
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	var models [2]model.ToolCallingChatModel
	for role := range models {
		models[role] = &parallelModel{generate: func(context.Context, []*schema.Message) (*schema.Message, error) {
			entered <- role
			<-release // Deliberately ignores context; cancellation cannot force this.
			returned <- role
			return schema.AssistantMessage([]string{parallelQualityJSON, parallelFactJSON}[role], nil), nil
		}}
	}
	s, err := NewService(context.Background(), models[0], models[1])
	if err != nil {
		t.Fatal(err)
	}
	done := launch(s, ctx, parallelInput())
	receive(t, entered)
	receive(t, entered)
	cancel()
	out := receive(t, done)
	if !errors.Is(out.err, context.Canceled) || out.result.BothSucceeded() || out.result.PartialSuccess() {
		t.Fatalf("unexpected result: %+v / %v", out.result, out.err)
	}
	select {
	case <-returned:
		t.Fatal("a blocked model returned before its release gate opened")
	default:
	}
	close(release)
	receive(t, returned)
	receive(t, returned)
	t.Log("LIFECYCLE: caller returned on cancellation while models stayed blocked; explicit release let both models return")
}
