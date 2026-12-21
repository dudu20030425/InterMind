package fact

import (
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestRAGNeutralQueryAndOriginalData(t *testing.T) {
	for _, s := range []string{"Attention 的分母不等于 d_k。", "LoRA 参数量是 123456。", "Redis 永不失效。", "HTTP 缓存永不过期。", "algorithm"} {
		t.Run(s, func(t *testing.T) {
			answer, req := ragRequest(t, s)
			c := req.Extraction.Entries[0].Claim
			before, _ := json.Marshal(c)
			q, e := buildRAGQuery(answer, c, req.Context.Topic, verificationQueryPlanKey)
			if e != nil || q.ID == "" || q.StrategyVersion != RAGQueryStrategyVersion || q.QueryPlanKey != verificationQueryPlanKey {
				t.Fatal(q, e)
			}
			for _, leak := range []string{"d_k", "123456", "永不", "provisional", "Correction"} {
				if strings.Contains(q.Text, leak) {
					t.Fatal("candidate conclusion in query", q)
				}
			}
			if s == "algorithm" && strings.Contains(q.Text, "Go") {
				t.Fatal("substring topic")
			}
			in := modelRAGClaim(answer, c, nil)
			if in.Text != s || len(in.Quotes) != 1 || in.Quotes[0] != s || !reflect.DeepEqual(in.Negation, c.Negation) || !reflect.DeepEqual(in.Conditions, c.Conditions) || !reflect.DeepEqual(in.Version, c.VersionContext) {
				t.Fatal("lost original semantics")
			}
			after, _ := json.Marshal(c)
			if string(before) != string(after) {
				t.Fatal("mutated claim")
			}
			if _, e := buildRAGQuery(answer, c, req.Context.Topic, "caller-rewrite"); e == nil {
				t.Fatal("unknown plan key")
			}
			q2, _ := buildRAGQuery(answer, c, req.Context.Topic, verificationQueryPlanKey)
			if q != q2 {
				t.Fatal("unstable query")
			}
			t.Logf("NEUTRAL claim=%q query=%q id=%s", s, q.Text, q.ID)
		})
	}
}
func TestRAGPreservesNegationConditionVersion(t *testing.T) {
	answer, req := ragRequest(t, "HTTP 在特定版本和条件下不缓存。")
	c := req.Extraction.Entries[0].Claim
	c.Negation = fv.Negated
	c.Conditions = fv.Conditions{Status: fv.Expressed, Texts: []string{"响应带有 no-store"}}
	c.VersionContext = fv.VersionContext{Status: fv.Expressed, Text: "HTTP/1.1"}
	before, _ := json.Marshal(c)
	in := modelRAGClaim(answer, c, nil)
	b, _ := json.Marshal(in)
	if !strings.Contains(string(b), `"negation":"negated"`) || !reflect.DeepEqual(in.Conditions, c.Conditions) || in.Version != c.VersionContext {
		t.Fatal(in)
	}
	after, _ := json.Marshal(c)
	if string(before) != string(after) {
		t.Fatal("mutation")
	}
}
