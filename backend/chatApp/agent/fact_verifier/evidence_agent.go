package fact_verifier

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"unicode/utf8"

	"ai-eino-interview-agent/chatApp/agent_service/structured"
	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
)

type EvidenceCitationDraft struct {
	CitationID string `json:"citation_id"`
	Quote      string `json:"quote"`
}
type EvidenceClaimDraft struct {
	ClaimID   string                  `json:"claim_id"`
	Relation  string                  `json:"relation"`
	Citations []EvidenceCitationDraft `json:"citations"`
	Reason    string                  `json:"reason"`
}
type EvidenceBatchDraft struct {
	Results []EvidenceClaimDraft `json:"results"`
}

func DecodeEvidenceBatch(raw string) (EvidenceBatchDraft, error) {
	var zero EvidenceBatchDraft
	if len(raw) > 32768 || !utf8.ValidString(raw) {
		return zero, fmt.Errorf("evidence output: capacity or UTF-8")
	}
	d, e := structured.DecodeObject[EvidenceBatchDraft](raw)
	if e != nil {
		return zero, e
	}
	if len(d.Results) < 1 || len(d.Results) > 3 {
		return zero, fmt.Errorf("evidence output: result count")
	}
	seen := map[string]bool{}
	for _, r := range d.Results {
		if len(r.ClaimID) == 0 || len(r.ClaimID) > 128 || seen[r.ClaimID] || strings.TrimSpace(r.Reason) == "" || len(r.Reason) > 1024 || len(r.Citations) > 4 {
			return zero, fmt.Errorf("evidence output: identity/reason/citations")
		}
		seen[r.ClaimID] = true
		switch r.Relation {
		case "supports", "refutes":
			if len(r.Citations) == 0 {
				return zero, fmt.Errorf("evidence output: decisive result needs citation")
			}
		case "insufficient":
		case "conflict":
			if len(r.Citations) < 2 {
				return zero, fmt.Errorf("evidence output: conflict needs quotations")
			}
		default:
			return zero, fmt.Errorf("evidence output: relation")
		}
		quotes := map[string]bool{}
		pairs := map[string]bool{}
		for _, c := range r.Citations {
			key := c.CitationID + "\x00" + c.Quote
			if len(c.CitationID) == 0 || len(c.CitationID) > 128 || strings.TrimSpace(c.Quote) == "" || len(c.Quote) > 2048 || pairs[key] {
				return zero, fmt.Errorf("evidence output: invalid citation")
			}
			pairs[key] = true
			quotes[c.Quote] = true
		}
		if r.Relation == "conflict" && len(quotes) < 2 {
			return zero, fmt.Errorf("evidence output: distinct conflicting quotations required")
		}
	}
	return d, nil
}

// Independent Agent, no change to NewAgent/NewAtomicAgent and no tools installed.
func NewEvidenceAgent(ctx context.Context, chatModel model.ToolCallingChatModel) (adk.Agent, error) {
	if ctx == nil {
		return nil, fmt.Errorf("evidence agent: context required")
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if chatModel == nil {
		return nil, fmt.Errorf("evidence agent: model required")
	}
	v := reflect.ValueOf(chatModel)
	if (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) && v.IsNil() {
		return nil, fmt.Errorf("evidence agent: model required")
	}
	a, e := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{Name: EvidenceAgentName, Description: "仅根据授权证据核验公共技术命题", Instruction: EvidenceVerificationInstruction, Model: chatModel, MaxIterations: 1})
	if e != nil {
		return nil, fmt.Errorf("evidence agent: construction failed")
	}
	return a, nil
}
