// Package strategy makes deterministic routing decisions without executing agents.
package strategy

import (
	"context"
	"errors"
	"fmt"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

// Aliases preserve the existing explicit-strategy protocol and assignability.
type Strategy = interviewnext.Strategy

const (
	Corrective    = interviewnext.Corrective
	Clarification = interviewnext.Clarification
	Deepening     = interviewnext.Deepening
	NewTopic      = interviewnext.NewTopic
	// DefaultMaxFollowUps is a caller configuration suggestion, not an implicit
	// fallback: Budget.MaxFollowUps=0 explicitly disables follow-ups.
	DefaultMaxFollowUps = 2
)

type Budget struct {
	FollowUpsUsed      int `json:"follow_ups_used"`
	MaxFollowUps       int `json:"max_follow_ups"`
	RemainingQuestions int `json:"remaining_questions"`
}

type Request struct {
	Input      intervieweval.AssessmentInput
	Assessment feedback.ParallelAssessment
	Budget     Budget
	// FactRouting is populated only by the V2 persistence path. It preserves
	// the V2 finalization state and reason behind each projected legacy Claim
	// so the router can distinguish real ambiguity from unexecuted verification.
	FactRouting []FactRoutingSignal
}

type FactRoutingSignal struct {
	FinalizationStatus string `json:"finalization_status,omitempty"`
	DecisionBasis      string `json:"decision_basis,omitempty"`
	ReasonCode         string `json:"reason_code,omitempty"`
}

type DecisionStatus string
type ReasonCode string

const (
	Generate DecisionStatus = "generate"
	Stop     DecisionStatus = "stop"

	QuestionsExhausted  ReasonCode = "questions_exhausted"
	FollowUpsExhausted  ReasonCode = "follow_ups_exhausted"
	CriticalFactE3      ReasonCode = "critical_fact_e3"
	CoreFactE2          ReasonCode = "core_fact_e2"
	UncertainFact       ReasonCode = "uncertain_fact"
	QualityInsufficient ReasonCode = "quality_insufficient"
	MinorFactOnly       ReasonCode = "minor_fact_only"
	NoPriorityIssue     ReasonCode = "no_priority_issue"
)

type Decision struct {
	Status      DecisionStatus `json:"status"`
	CanGenerate bool           `json:"can_generate"`
	Strategy    Strategy       `json:"strategy"`
	ReasonCode  ReasonCode     `json:"reason_code"`
	Reason      string         `json:"reason"`
	Degraded    bool           `json:"degraded"`
	// FactIndex is zero-based in the original Claims array, nil if no fact is selected.
	FactIndex *int `json:"fact_index"`
}

func validateRole[T any](name string, role feedback.RoleResult[T]) error {
	switch role.Status {
	case feedback.Succeeded:
		if role.Value == nil || role.Err != nil {
			return fmt.Errorf("%s: succeeded requires value and no error", name)
		}
	case feedback.Failed:
		if role.Value != nil || role.Err == nil {
			return fmt.Errorf("%s: failed requires error and no value", name)
		}
	case feedback.NotStarted, feedback.Canceled:
		if role.Err != nil {
			return fmt.Errorf("%s: unfinished/canceled execution: %w", name, role.Err)
		}
		return fmt.Errorf("%s: unfinished/canceled execution", name)
	default:
		return fmt.Errorf("%s: invalid execution status %q", name, role.Status)
	}
	return nil
}

func validate(r Request) error {
	if r.Assessment.Err != nil {
		return fmt.Errorf("strategy assessment: %w", r.Assessment.Err)
	}
	if err := r.Input.Validate(); err != nil {
		return fmt.Errorf("strategy input: %w", err)
	}
	if r.Assessment.QuestionIndex != r.Input.QuestionIndex {
		return fmt.Errorf("strategy: question_index mismatch")
	}
	if err := validateRole("quality", r.Assessment.Quality); err != nil {
		return err
	}
	if err := validateRole("fact", r.Assessment.Fact); err != nil {
		return err
	}
	qOK, fOK := r.Assessment.Quality.Success(), r.Assessment.Fact.Success()
	if !qOK && !fOK && !r.Assessment.Degraded {
		return errors.Join(feedback.ErrAllAssessmentsFailed, r.Assessment.Quality.Err, r.Assessment.Fact.Err)
	}
	if qOK {
		if err := r.Assessment.Quality.Value.Validate(); err != nil {
			return fmt.Errorf("strategy quality: %w", err)
		}
	}
	if fOK {
		if err := r.Assessment.Fact.Value.Validate(r.Input.Answer); err != nil {
			return fmt.Errorf("strategy fact: %w", err)
		}
		if r.FactRouting != nil && len(r.FactRouting) != len(r.Assessment.Fact.Value.Claims) {
			return fmt.Errorf("strategy fact routing: claim signal mismatch")
		}
	} else if len(r.FactRouting) != 0 {
		return fmt.Errorf("strategy fact routing: signals require successful fact assessment")
	}
	b := r.Budget
	if b.FollowUpsUsed < 0 || b.MaxFollowUps < 0 || b.RemainingQuestions < 0 || b.FollowUpsUsed > b.MaxFollowUps {
		return fmt.Errorf("strategy: invalid follow-up budget")
	}
	return nil
}

// Route reads caller-owned data only. It never updates counters, fills a missing
// role, converts partial results to AnswerAssessment, or executes an interviewer.
// Callers must not concurrently mutate the referenced input/result slices.
func Route(ctx context.Context, request Request) (Decision, error) {
	if err := ctx.Err(); err != nil {
		return Decision{}, err
	}
	if err := validate(request); err != nil {
		return Decision{}, err
	}
	decision := decide(request)
	if err := ctx.Err(); err != nil {
		return Decision{}, err
	}
	return decision, nil
}

func decide(r Request) Decision { return decideEligible(r, nil) }

func decideEligible(r Request, eligible map[int]bool) Decision {
	d := Decision{Status: Generate, CanGenerate: true, Degraded: r.Assessment.Degraded || r.Assessment.PartialSuccess()}
	choose := func(s Strategy, code ReasonCode, reason string) Decision {
		d.Strategy, d.ReasonCode, d.Reason = s, code, reason
		return d
	}
	if r.Budget.RemainingQuestions == 0 {
		d.Status, d.CanGenerate = Stop, false
		d.ReasonCode, d.Reason = QuestionsExhausted, "剩余可生成问题数量为零，保留当前评价并正常结束提问。"
		return d
	}
	if r.Budget.FollowUpsUsed == r.Budget.MaxFollowUps {
		return choose(NewTopic, FollowUpsExhausted, "当前主题追问预算已耗尽，切换新主题。")
	}
	minor := false
	factUnverified := false
	if r.Assessment.Fact.Success() {
		claims := r.Assessment.Fact.Value.Claims
		// Separate passes enforce severity priority, then original array order.
		for _, severity := range []intervieweval.Severity{intervieweval.SeverityE3, intervieweval.SeverityE2} {
			for i, claim := range claims {
				if (eligible == nil || eligible[i]) && claim.Verdict == intervieweval.VerdictIncorrect && claim.Severity == severity {
					index := i
					d.FactIndex = &index
					if severity == intervieweval.SeverityE3 {
						return choose(Corrective, CriticalFactE3, "模型初步核验发现 E3 技术疑点，优先澄清依据或重新推导；该判断并非权威事实。")
					}
					return choose(Corrective, CoreFactE2, "模型初步核验发现 E2 技术疑点，优先澄清依据或重新推导；该判断并非权威事实。")
				}
			}
		}
		for i, claim := range claims {
			var signal *FactRoutingSignal
			if r.FactRouting != nil {
				signal = &r.FactRouting[i]
			}
			if claim.Verdict == intervieweval.VerdictUnknown && signal != nil {
				if factSignalRequiresClarification(*signal) {
					if eligible == nil || eligible[i] {
						index := i
						d.FactIndex = &index
						return choose(Clarification, UncertainFact, "事实主张缺少明确条件或版本，需要候选人补充；该项不是确定错误。")
					}
					continue
				}
				if factSignalDegrades(*signal) {
					factUnverified = true
					d.Degraded = true
				}
				continue
			}
			if eligible != nil && !eligible[i] {
				continue
			}
			if claim.Verdict == intervieweval.VerdictUnknown {
				index := i
				d.FactIndex = &index
				return choose(Clarification, UncertainFact, "存在无法确认的事实主张，需要澄清条件或证据；unknown 不等于执行失败或确定错误。")
			}
			minor = minor || claim.Severity == intervieweval.SeverityE1
		}
	}
	if r.Assessment.Quality.Success() {
		q := r.Assessment.Quality.Value
		for _, level := range []intervieweval.QualityLevel{q.Completeness, q.Depth, q.Reasoning, q.Engineering, q.Innovation} {
			if level == intervieweval.QualityInsufficient {
				return choose(Deepening, QualityInsufficient, "适用质量维度存在不足，继续深入考察；不适用维度不计为不足。")
			}
		}
	}
	if minor {
		if factUnverified {
			return choose(NewTopic, MinorFactOnly, "仅有 E1 轻微事实疑点且无更高优先级问题；同时存在未执行核验或证据不足的事实主张，已保持 unknown 并降级，不追加无意义澄清。")
		}
		return choose(NewTopic, MinorFactOnly, "仅有 E1 轻微事实疑点且无更高优先级问题，本轮不强制纠错追问。")
	}
	if factUnverified {
		return choose(NewTopic, NoPriorityIssue, "存在未执行核验或证据不足的事实主张，已保持 unknown 并降级；有效评价中没有更高优先级问题，切换新主题。")
	}
	return choose(NewTopic, NoPriorityIssue, "有效评价中没有更高优先级问题，切换新主题；不推断缺失角色的结论。")
}

func factSignalRequiresClarification(signal FactRoutingSignal) bool {
	return signal.ReasonCode == "conditions_missing" || signal.ReasonCode == "version_ambiguous"
}

func factSignalDegrades(signal FactRoutingSignal) bool {
	// planned_skip is an intentional non-assertion/not-applicable exclusion,
	// not a failed or unavailable verification channel.
	return signal.FinalizationStatus != "planned_skip"
}
