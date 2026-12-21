package interviewpersistence

import (
	"encoding/json"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	"ai-eino-interview-agent/internal/model"
)

func TestAssociationProofRequiresHistoricalSourceAndOrder(t *testing.T) {
	r, m, k := setup(t)
	create(t, r, k, 3)
	v, err := r.PrepareQuestion(testContext, k, meta(t, r, k, "initial"), PrepareQuestionCommand{QuestionIndex: 1, QuestionText: "first question", TopicID: "Topic-A", Strategy: strategy.NewTopic, Initial: true})
	requireOK(t, v, err)
	issue(t, r, k, 1)
	answer(m, k, 1, "first question", "claim")
	c := evaluation(t, current(t, r, k), k, intervieweval.VerdictIncorrect, "second question")
	discover(&c, "discover")
	first, err := r.CommitEvaluation(testContext, k, meta(t, r, k, "first-evaluation"), c)
	first = requireOK(t, first, err)
	id := interviewstate.ErrorID(k.SessionID, 1, 0)
	v, err = r.PrepareQuestion(testContext, k, meta(t, r, k, "second"), PrepareQuestionCommand{QuestionIndex: 2, QuestionText: "second question", TopicID: "Topic-A", Strategy: strategy.Corrective, TargetErrorID: id, SourceRunID: first.RunID})
	requireOK(t, v, err)
	issue(t, r, k, 2)
	answer(m, k, 2, "second question", "claim")
	c = evaluation(t, current(t, r, k), k, intervieweval.VerdictIncorrect, "third question")
	c.Assessment.AttemptID = "second-attempt"
	f, ref, index := c.Assessment.Fact.Value.Claims[0], c.Assessment.Input.Current, 0
	c.Events = []EventPayload{{ID: "associated", TopicID: "Topic-A", Kind: interviewstate.StillIncorrect, QuestionIndex: 2, TargetErrorID: id, Fact: &f, AnswerRef: &ref, SourceRun: &RunRef{Current: true}, SourceFactIndex: &index, Reason: "explicit linked observation"}}
	second, err := r.CommitEvaluation(testContext, k, meta(t, r, k, "second-evaluation"), c)
	second = requireOK(t, second, err)
	loaded := current(t, r, k)
	h, err := p.TextHash("third question")
	h = requireOK(t, h, err)
	q := model.InterviewQuestionPublication{UserID: k.UserID, ReportID: k.ReportID, SessionID: k.SessionID, QuestionIndex: 3, TopicID: "Topic-A", Strategy: string(strategy.Corrective), TargetErrorID: id, SourceRunID: second.RunID, BaseVersion: loaded.Snapshot.Version, QuestionHash: h}
	proof := "associated"
	if _, err = sourceDecision(q, &loaded, &proof); err != nil {
		t.Fatal("valid proof rejected", err)
	}
	for _, name := range []string{"future_version", "zero_version", "wrong_scope", "wrong_question", "wrong_topic", "wrong_index", "wrong_run", "wrong_kind", "wrong_verdict", "not_published_target", "wrong_answer"} {
		t.Run(name, func(t *testing.T) {
			b, err := json.Marshal(loaded)
			b = requireOK(t, b, err)
			var l LoadedSession
			if err = json.Unmarshal(b, &l); err != nil {
				t.Fatal(err)
			}
			for i := range l.Events {
				e := &l.Events[i]
				if e.EventID != proof {
					continue
				}
				switch name {
				case "future_version":
					e.AppliedVersion = q.BaseVersion + 1
				case "zero_version":
					e.AppliedVersion = 0
				case "wrong_scope":
					e.Scope.ReportID++
				case "wrong_question":
					e.QuestionIndex = 1
				case "wrong_topic":
					e.TopicID = "other"
				case "wrong_index":
					e.Source.FactIndex++
				case "wrong_run":
					e.Source.RunID = *first.RunID
				case "wrong_kind":
					e.Kind = interviewstate.Discover
				case "wrong_verdict":
					e.Fact.Verdict = intervieweval.VerdictUnknown
				case "not_published_target":
					p := l.State.Questions[2]
					p.TargetErrorID = ""
					l.State.Questions[2] = p
				case "wrong_answer":
					e.AnswerRef.AnswerHash = "changed"
				}
			}
			if _, err = sourceDecision(q, &l, &proof); err == nil {
				t.Fatal("invalid association proof accepted")
			}
		})
	}
}
