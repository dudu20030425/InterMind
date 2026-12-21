package reporting

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	rc "ai-eino-interview-agent/chatApp/contract/interviewreport"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

var (
	ErrInvalid       = errors.New("invalid structured report data")
	ErrCacheConflict = errors.New("structured report cache source/version conflict")
	ErrNoReportData  = errors.New("no answered questions available for report analysis")
	ErrStorage       = errors.New("report storage failed")
	ErrModel         = errors.New("report generation failed")
)

// BuildContext accepts the repository's fully recovered Ready read. No attempts
// outside TerminalAssessments are counted, and errors are keyed by stable ID.
func BuildContext(read repo.ReportRead) (rc.Context, error) {
	var zero rc.Context
	if read.Legacy {
		return zero, ErrInvalid
	}
	b := read.Bundle
	l := b.Session
	if l.ReadyVersion == nil || *l.ReadyVersion != b.Version || b.Version != l.Snapshot.Version {
		return zero, ErrInvalid
	}
	state, err := p.Restore(l.Snapshot, l.Events, l.Sources)
	if err != nil || !state.Ended {
		return zero, ErrInvalid
	}
	c := rc.Context{SchemaVersion: rc.SchemaVersion, Scope: l.Snapshot.Scope, ReadyVersion: b.Version, Questions: []rc.Question{}, Errors: []rc.Error{}, Statistics: rc.Statistics{Published: int(state.Published), Unanswered: append([]int32{}, b.Unanswered...)}}
	c.Ended = state.Ended
	for index := int32(1); index <= state.Published; index++ {
		q, ok := state.Questions[index]
		if !ok {
			return zero, ErrInvalid
		}
		item := rc.Question{QuestionIndex: index, TopicID: q.TopicID, PublishedStrategy: q.Strategy, TargetErrorID: q.TargetErrorID, FactSources: []p.FactSource{}}
		for _, d := range l.Sources.Dialogues {
			if d.QuestionIndex == index {
				item.Question, item.Answer, item.Answered = d.Question, d.Answer, true
			}
		}
		if !item.Answered {
			for _, pub := range l.Publications {
				if pub.QuestionIndex == index && pub.QuestionDraft != nil {
					item.Question = *pub.QuestionDraft
				}
			}
		}
		if item.Question == "" {
			return zero, ErrInvalid
		}
		for _, pin := range l.Snapshot.CanonicalRuns {
			if pin.QuestionIndex == index {
				v := pin
				item.Canonical = &v
			}
		}
		for _, a := range b.TerminalAssessments {
			if a.Input.Current.QuestionIndex == index {
				v := a
				item.Assessment = &v
			}
		}
		if item.Answered {
			if item.Assessment == nil {
				return zero, ErrInvalid
			}
			c.Statistics.Answered++
			a := item.Assessment
			switch a.Quality.Status {
			case feedback.Failed:
				c.Statistics.QualityExecutionFailures++
			case feedback.Canceled:
				c.Statistics.QualityCanceled++
			case feedback.NotStarted:
				c.Statistics.QualityNotStarted++
			}
			switch a.Fact.Status {
			case feedback.Failed:
				c.Statistics.FactExecutionFailures++
			case feedback.Canceled:
				c.Statistics.FactCanceled++
			case feedback.NotStarted:
				c.Statistics.FactNotStarted++
			}
			switch a.Status {
			case p.FullSuccess:
				c.Statistics.FullSuccess++
			case p.PartialSuccess:
				c.Statistics.PartialSuccess++
			default:
				c.Statistics.AssessmentFailures++
			}
			if a.Fact.Value != nil {
				if a.Fact.Value.Status == intervieweval.FactStatusNoCheckableClaims {
					c.Statistics.NoCheckableAnswers++
				}
				for i, f := range a.Fact.Value.Claims {
					item.FactSources = append(item.FactSources, p.FactSource{RunID: a.RunID, FactIndex: i})
					if f.Verdict == intervieweval.VerdictUnknown {
						c.Statistics.UnknownClaims++
					}
					if f.Verdict == intervieweval.VerdictCorrect {
						c.Statistics.CorrectClaims++
					}
				}
			}
		}
		c.Questions = append(c.Questions, item)
	}
	for _, record := range l.Snapshot.Errors {
		e := rc.Error{Record: record, Observations: []rc.Observation{}}
		for _, source := range l.Snapshot.ErrorSources {
			if source.ErrorID == record.ID {
				e.Source = source.Source
			}
		}
		if e.Source.RunID == 0 {
			return zero, ErrInvalid
		}
		for _, event := range l.Events {
			if event.TargetErrorID == record.ID {
				o := rc.Observation{Event: event}
				for _, source := range read.EventSources {
					if source.EventID == event.EventID {
						id := source.RunID
						o.ObservationRunID = &id
						o.QuestionRef = source.Question
						o.UnconfirmedReason = string(source.Reason)
						o.AssociationError = source.Error
					}
				}
				if event.Kind == interviewstate.Unconfirmed {
					c.Statistics.UnconfirmedObservations++
					if event.Fact == nil && (o.ObservationRunID == nil || o.QuestionRef == nil) {
						return zero, ErrInvalid
					}
				}
				if event.Kind == interviewstate.VerificationFailed && o.ObservationRunID == nil {
					return zero, ErrInvalid
				}
				if o.UnconfirmedReason == string(repo.AssociationFailed) {
					c.Statistics.AssociationFailures++
				}
				e.Observations = append(e.Observations, o)
			}
		}
		c.Errors = append(c.Errors, e)
		c.Statistics.Errors++
		switch record.Original.Severity {
		case intervieweval.SeverityE1:
			c.Statistics.E1++
		case intervieweval.SeverityE2:
			c.Statistics.E2++
		case intervieweval.SeverityE3:
			c.Statistics.E3++
		}
		switch record.Status {
		case interviewstate.Resolved:
			c.Statistics.Resolved++
		case interviewstate.Partial:
			c.Statistics.Partial++
		case interviewstate.Unresolved:
			c.Statistics.Unresolved++
		case interviewstate.Detected:
			c.Statistics.Detected++
		case interviewstate.Challenged:
			c.Statistics.Challenged++
		}
	}
	sort.Slice(c.Errors, func(i, j int) bool { return c.Errors[i].Record.ID < c.Errors[j].Record.ID })
	// Deep ownership isolation includes optional Fact, Error and source pointers.
	raw, err := json.Marshal(c)
	if err != nil || len(raw) > maxReportBytes {
		return zero, ErrInvalid
	}
	var out rc.Context
	if err = json.Unmarshal(raw, &out); err != nil {
		return zero, ErrInvalid
	}
	return out, nil
}

func contextHash(c rc.Context) (string, error) {
	b, err := json.Marshal(c)
	if err != nil || len(b) > maxReportBytes {
		return "", ErrInvalid
	}
	h := sha256.Sum256(append([]byte("interview-report-context/v1\x00"), b...))
	return hex.EncodeToString(h[:]), nil
}

func factsText(c rc.Context, index int32) string {
	text := fmt.Sprintf("\n【Go固定事实记录；LLM初判，非外部权威证据】ReadyVersion=%d；稳定错误=%d(E1=%d,E2=%d,E3=%d)；unknown=%d；无可核验回答=%d；Quality执行失败=%d；Fact执行失败=%d。未发现错误不代表所有知识已验证正确。\n", c.ReadyVersion, c.Statistics.Errors, c.Statistics.E1, c.Statistics.E2, c.Statistics.E3, c.Statistics.UnknownClaims, c.Statistics.NoCheckableAnswers, c.Statistics.QualityExecutionFailures, c.Statistics.FactExecutionFailures)
	for _, q := range c.Questions {
		if index == 0 || index == q.QuestionIndex {
			if !q.Answered {
				text += fmt.Sprintf("题%d：未回答，不冒充评价失败。\n", q.QuestionIndex)
			} else {
				a := q.Assessment
				text += fmt.Sprintf("题%d run=%d；Quality=%s Fact=%s；整体=%s；发布策略=%s\n", q.QuestionIndex, a.RunID, a.Quality.Status, a.Fact.Status, a.Status, q.PublishedStrategy)
				if a.Quality.Value != nil {
					v := a.Quality.Value
					text += fmt.Sprintf("  质量：完整性=%s 深度=%s 论证=%s 工程=%s 创新=%s；not_applicable不表示不足。\n", v.Completeness, v.Depth, v.Reasoning, v.Engineering, v.Innovation)
				}
				if a.Fact.Value != nil {
					for i, f := range a.Fact.Value.Claims {
						text += fmt.Sprintf("  run=%d/fact=%d；%s/%s；原文=%s；主张=%s；理由=%s；参考修正=%s\n", a.RunID, i, f.Verdict, f.Severity, f.Quote, f.Claim, f.Reason, f.Correction)
					}
				}
			}
		}
	}
	for _, e := range c.Errors {
		related := index == 0 || e.Record.FirstQuestion == index
		for _, o := range e.Observations {
			if o.Event.QuestionIndex == index {
				related = true
			}
		}
		if related {
			text += fmt.Sprintf("ErrorID=%s；首次题%d/fact=%d；源run=%d；severity=%s；最终=%s；实际追问=%d；停止=%v；原始主张=%s；参考修正=%s\n", e.Record.ID, e.Record.FirstQuestion, e.Source.FactIndex, e.Source.RunID, e.Record.Original.Severity, e.Record.Status, e.Record.FollowUps, e.Record.StopReasons, e.Record.Original.Claim, e.Record.Original.Correction)
			for _, o := range e.Observations {
				if o.Event.Kind == interviewstate.Corrected || o.Event.Kind == interviewstate.PartlyCorrected || o.Event.Kind == interviewstate.StillIncorrect || o.Event.Kind == interviewstate.Unconfirmed || o.Event.Kind == interviewstate.VerificationFailed {
					run := "无独立观察run，见fact_source"
					if o.ObservationRunID != nil {
						run = fmt.Sprint(*o.ObservationRunID)
					}
					text += fmt.Sprintf("  题%d %s；event=%s；fact_source=%v；observation_run=%s；未关联原因=%s\n", o.Event.QuestionIndex, o.Event.Kind, o.Event.EventID, o.Event.Source, run, o.UnconfirmedReason)
				}
			}
		}
	}
	return text
}
