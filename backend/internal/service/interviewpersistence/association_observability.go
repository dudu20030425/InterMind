package interviewpersistence

import (
	"fmt"
	"sort"
	"strings"

	a "ai-eino-interview-agent/chatApp/agent_service/fact/association"
)

// associationLogSummary emits only fixed vocabulary and server-generated
// reason codes. Model reasons, claim text, quotes, answers and source content
// are intentionally excluded from operational logs.
func associationLogSummary(plan a.Plan) (string, string) {
	counts := map[string]int{}
	unresolved := map[string]bool{}
	for _, proposal := range plan.Proposals {
		basis := proposal.Basis
		if basis == "" {
			basis = "unknown"
		}
		key := fmt.Sprintf("%s/%s/%s", proposal.Relation, proposal.Status, basis)
		counts[key]++
		if code := associationUnresolvedCode(plan, proposal); code != "" {
			unresolved[code] = true
		}
	}
	conclusions := make([]string, 0, len(counts))
	for key, count := range counts {
		conclusions = append(conclusions, fmt.Sprintf("%s:%d", key, count))
	}
	sort.Strings(conclusions)
	reasons := make([]string, 0, len(unresolved))
	for reason := range unresolved {
		reasons = append(reasons, reason)
	}
	sort.Strings(reasons)
	if len(conclusions) == 0 {
		conclusions = []string{"none"}
	}
	if len(reasons) == 0 {
		reasons = []string{"none"}
	}
	return strings.Join(conclusions, ","), strings.Join(reasons, ",")
}

func associationUnresolvedCode(plan a.Plan, proposal a.Proposal) string {
	switch proposal.Status {
	case "confirmed":
		return ""
	case "failed":
		if plan.ModelErrorCode != "" {
			return plan.ModelErrorCode
		}
		if plan.ModelStatus != "" && plan.ModelStatus != "succeeded" {
			return "association_" + plan.ModelStatus
		}
		return "association_failed"
	}
	switch proposal.Reason {
	case "no_verified_relation", "current_fact_unavailable",
		"multiple_history_candidates", "association_budget_exhausted":
		return proposal.Reason
	}
	if proposal.Relation == a.Unconfirmed {
		return "unconfirmed_relation"
	}
	return "association_unresolved"
}
