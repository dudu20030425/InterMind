package fact

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

const RAGQueryStrategyVersion = "claim-query/v1"
const RAGQueryV2StrategyVersion = "claim-query/v2-public-concepts"

var ragQueryConcepts = regexp.MustCompile(`(?i)\b(?:Attention|LoRA|Redis|Python|Go|Java|SQL|TCP|HTTP)\b`)

type RAGQuery struct {
	ID              string `json:"query_id"`
	ClaimID         string `json:"claim_id"`
	QueryPlanKey    string `json:"query_plan_key"`
	StrategyVersion string `json:"strategy_version"`
	Text            string `json:"text"`
}

func ragDigest(prefix string, v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return fmt.Sprintf("%s%x", prefix, h)
}

// Only an executor-authorized claim from the ledger reaches this function.
// No candidate formula, numeric answer, preliminary verdict or correction is
// copied into the neutral query. Original semantics stay in the model input.
func buildRAGQuery(answer string, c fv.AtomicClaim, topic fv.TrustedTopicContext, key string) (RAGQuery, error) {
	if key != verificationQueryPlanKey {
		return RAGQuery{}, ErrVerificationBinding
	}
	concepts := []string{}
	if topic.Topic.Status == fv.Confirmed && strings.TrimSpace(topic.Topic.Text) != "" {
		concepts = append(concepts, topic.Topic.Text)
	}
	raw := ""
	for _, s := range c.QuoteSpans {
		raw += answer[s.Start:s.End] + " "
	}
	seen := map[string]bool{}
	for _, s := range concepts {
		seen[strings.ToLower(s)] = true
	}
	for _, concept := range ragQueryConcepts.FindAllString(raw, -1) {
		if !seen[strings.ToLower(concept)] {
			concepts = append(concepts, concept)
			seen[strings.ToLower(concept)] = true
		}
	}
	if strings.Contains(raw, "向量") && !seen["向量"] {
		concepts = append(concepts, "向量")
	}
	if len(concepts) == 0 {
		concepts = []string{"公共技术知识"}
	}
	q := RAGQuery{ClaimID: c.ClaimID, QueryPlanKey: key, StrategyVersion: RAGQueryStrategyVersion, Text: strings.Join(concepts, " ") + "：技术定义、公式、工作原理、适用条件与版本约束。"}
	q.ID = ragDigest("query_", q)
	return q, nil
}

// V2 public retrieval uses only the existing finite public-concept extractor.
// A trusted project topic is not automatically public-disclosable, so arbitrary
// Topic.Text, model candidates, source paths and full claim text are not copied.
func buildRAGQueryV2(answer string, c fv.AtomicClaim, topic fv.TrustedTopicContext, key string) (RAGQuery, error) {
	if key != verificationQueryPlanKey {
		return RAGQuery{}, ErrVerificationBinding
	}
	raw := ""
	for _, s := range c.QuoteSpans {
		raw += answer[s.Start:s.End] + " "
	}
	publicText := raw
	if topic.Topic.Status == fv.Confirmed {
		publicText += " " + topic.Topic.Text
	}
	concepts := []string{}
	seen := map[string]bool{}
	for _, concept := range ragQueryConcepts.FindAllString(publicText, -1) {
		if !seen[strings.ToLower(concept)] {
			concepts = append(concepts, concept)
			seen[strings.ToLower(concept)] = true
		}
	}
	if strings.Contains(publicText, "向量") && !seen["向量"] {
		concepts = append(concepts, "向量")
	}
	if len(concepts) == 0 {
		concepts = []string{"公共技术知识"}
	}
	q := RAGQuery{
		ClaimID: c.ClaimID, QueryPlanKey: key, StrategyVersion: RAGQueryV2StrategyVersion,
		Text: strings.Join(concepts, " ") + "：技术定义、公式、工作原理、适用条件与版本约束。",
	}
	q.ID = ragDigest("query_", q)
	return q, nil
}
