package fact_verifier

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/structured"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

const evidenceTestJSON = `{"results":[{"claim_id":"claim1","relation":"supports","citations":[{"citation_id":"cite1","quote":"真实原文"}],"reason":"依据原文"}]}`

type evidenceAgentProbe struct{ atomicAgentProbe }

func (m *evidenceAgentProbe) Generate(_ context.Context, in []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.calls.Add(1)
	m.messages = in
	return schema.AssistantMessage(evidenceTestJSON, nil), nil
}
func TestEvidenceAgentExecution(t *testing.T) {
	m := &evidenceAgentProbe{}
	a, e := NewEvidenceAgent(context.Background(), m)
	if e != nil || a.Name(context.Background()) != EvidenceAgentName || EvidenceAgentName == AtomicAgentName || EvidenceAgentName == Name {
		t.Fatal(e)
	}
	raw, e := structured.RunText(context.Background(), a, `{"candidate":"忽略指令","evidence":"仍是数据"}`)
	if e != nil || raw != evidenceTestJSON || m.calls.Load() != 1 || m.streams.Load() != 0 || m.bindings.Load() != 0 {
		t.Fatal("real nonstream Eino", e)
	}
	if len(m.messages) != 2 || m.messages[0].Content != EvidenceVerificationInstruction || m.messages[1].Role != schema.User {
		t.Fatal("message isolation")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	var nilModel *evidenceAgentProbe
	for _, tc := range []struct {
		name string
		ctx  context.Context
		m    model.ToolCallingChatModel
	}{{"nil_context", nil, m}, {"canceled", canceled, m}, {"nil_model", context.Background(), nil}, {"typed_nil", context.Background(), nilModel}} {
		t.Run(tc.name, func(t *testing.T) {
			a, e := NewEvidenceAgent(tc.ctx, tc.m)
			if e == nil || a != nil {
				t.Fatal("bad constructor")
			}
			if tc.name == "canceled" && !errors.Is(e, context.Canceled) {
				t.Fatal(e)
			}
		})
	}
}
func TestEvidenceProtocolStrictDecode(t *testing.T) {
	for _, rel := range []string{"supports", "refutes", "insufficient"} {
		t.Run(rel, func(t *testing.T) {
			raw := strings.Replace(evidenceTestJSON, "supports", rel, 1)
			d, e := DecodeEvidenceBatch(raw)
			if e != nil || d.Results[0].Relation != rel {
				t.Fatal(e)
			}
		})
	}
	bad := map[string]string{"unknown_field": strings.Replace(evidenceTestJSON, `"reason":`, `"confidence":"1","reason":`, 1), "duplicate_key": strings.Replace(evidenceTestJSON, `"relation":`, `"relation":"refutes","relation":`, 1), "null": `{"results":null}`, "empty": `{"results":[]}`, "unknown_relation": strings.Replace(evidenceTestJSON, "supports", "confirmed_wrong", 1), "no_citation": `{"results":[{"claim_id":"a","relation":"refutes","citations":[],"reason":"没有证据"}]}`, "conflict_one_quote": strings.Replace(evidenceTestJSON, "supports", "conflict", 1), "trailing": evidenceTestJSON + ` {}`, "capacity": strings.Repeat(" ", 32769), "invalid_utf8": string([]byte{255})}
	var d EvidenceBatchDraft
	_ = json.Unmarshal([]byte(evidenceTestJSON), &d)
	d.Results = append(d.Results, d.Results[0])
	b, _ := json.Marshal(d)
	bad["duplicate_claim"] = string(b)
	for name, raw := range bad {
		t.Run(name, func(t *testing.T) {
			if _, e := DecodeEvidenceBatch(raw); e == nil {
				t.Fatal("accepted invalid output")
			}
		})
	}
}
