package reporting

import (
	rc "ai-eino-interview-agent/chatApp/contract/interviewreport"
	"encoding/json"
	"testing"
)

func TestStrictReportJSON(t *testing.T) {
	type value struct {
		ID       uint64   `json:"id"`
		Score    int32    `json:"score"`
		Items    []string `json:"items"`
		Optional *int     `json:"optional"`
	}
	valid := `{"id":18446744073709551615,"score":85,"items":[],"optional":null}`
	v, err := decode[value]([]byte(valid))
	if err != nil || v.ID != ^uint64(0) || v.Items == nil || v.Optional != nil {
		t.Fatal(v, err)
	}
	for _, raw := range []string{`{}`, `{"id":1,"id":2,"score":1,"items":[],"optional":null}`, `{"id":1,"Score":1,"items":[],"optional":null}`, `{"id":1,"score":1,"items":null,"optional":null}`, `{"id":18446744073709551616,"score":1,"items":[],"optional":null}`, `{"id":1,"score":1.5,"items":[],"optional":null}`, `{"id":1,"score":1,"items":[],"optional":null,"extra":0}`, valid + `{}`, "```json\n" + valid + "\n```"} {
		if _, err := decode[value]([]byte(raw)); err == nil {
			t.Fatal("invalid report JSON accepted", raw)
		}
	}
}
func TestContextHashOrderAndSourceIdentity(t *testing.T) {
	c := rc.Context{SchemaVersion: 1, Questions: []rc.Question{{QuestionIndex: 1, Question: "first"}, {QuestionIndex: 2, Question: "second"}}, Errors: []rc.Error{}}
	h, err := contextHash(c)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(c)
	var reordered map[string]json.RawMessage
	if err = json.Unmarshal(b, &reordered); err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(reordered)
	var same rc.Context
	json.Unmarshal(b, &same)
	h2, _ := contextHash(same)
	if h != h2 {
		t.Fatal("JSON key order changed hash")
	}
	c.Questions[0], c.Questions[1] = c.Questions[1], c.Questions[0]
	h2, _ = contextHash(c)
	if h == h2 {
		t.Fatal("question history order ignored")
	}
}
