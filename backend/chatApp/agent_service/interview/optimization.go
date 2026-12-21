package interview

import "strings"

// OptimizationAgentType is the bounded Opt1 domain allowlist. Domain comes from
// server session metadata, never from candidate answer/model output.
func OptimizationAgentType(domain string) (InterviewAgentType, bool) {
	switch domain {
	case "校招简历面试":
		return ComprehensiveSchool, true
	case "社招简历面试":
		return ComprehensiveSocial, true
	}
	if strings.EqualFold(strings.TrimSpace(domain), "Python") {
		return SpecializedPython, true
	}
	return "", false
}

func SupportsOptimization(kind, domain string) bool {
	agent, ok := OptimizationAgentType(domain)
	return ok && ((kind == "专项面试" && domain == "Python" && agent == SpecializedPython) ||
		(kind == "综合面试" && (agent == ComprehensiveSchool || agent == ComprehensiveSocial)))
}
