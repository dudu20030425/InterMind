package interviewplan

import (
	"context"
	"fmt"
	"sort"

	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
)

func SelectInitial(ctx context.Context, plan TopicPlan, budget strategy.Budget) (Selection, error) {
	if err := ctx.Err(); err != nil {
		return Selection{}, err
	}
	if plan.Validate() != nil || budget.RemainingQuestions < 0 {
		return Selection{}, ErrInvalid
	}
	return selectNewTarget(plan, budget, ""), nil
}

func SelectNext(ctx context.Context, plan TopicPlan, decision strategy.Decision, budget strategy.Budget, currentEntryID string, currentCoverageKey ...string) (Selection, error) {
	if err := ctx.Err(); err != nil {
		return Selection{}, err
	}
	if plan.Validate() != nil || budget.RemainingQuestions < 0 {
		return Selection{}, ErrInvalid
	}
	if decision.Status == strategy.Stop || !decision.CanGenerate || budget.RemainingQuestions == 0 {
		return Selection{Reason: "上层路由停止或剩余问题预算为零；不选择新的考察目标。"}, nil
	}
	switch decision.Strategy {
	case strategy.NewTopic:
		return selectNewTarget(plan, budget, currentEntryID), nil
	case strategy.Corrective, strategy.Clarification, strategy.Deepening:
		out := Selection{Preserved: true, Reason: fmt.Sprintf("保留路由器已选策略 %s，不覆盖当前目标。", decision.Strategy)}
		if currentEntryID != "" {
			entry, ok := findEntry(plan, currentEntryID)
			if !ok {
				return Selection{}, ErrInvalid
			}
			out.Entry = &entry
			if len(currentCoverageKey) > 0 && currentCoverageKey[0] != "" {
				target, err := selectionTargetForRecord(plan, entry, currentCoverageKey[0])
				if err != nil {
					return Selection{}, err
				}
				out.Target = target
			}
		}
		return out, nil
	default:
		return Selection{}, ErrInvalid
	}
}

func selectionTargetForRecord(plan TopicPlan, entry PlanEntry, key string) (*SelectionTarget, error) {
	for _, record := range plan.Coverage {
		if record.Key != key || record.EntryID != entry.EntryID {
			continue
		}
		target := findTarget(entry, record.TargetID)
		priority := entry.Priority
		if target != nil {
			priority = target.Priority
		}
		return &SelectionTarget{
			EntryID: entry.EntryID, TopicID: entry.TopicID, TargetID: record.TargetID,
			Mechanism: record.Mechanism, CoverageKey: record.Key, TargetPriority: priority,
			Coverage: record.Status, MatchSpecificity: targetSpecificity(entry, record.TargetID),
			EvidenceStrength: targetEvidence(entry, record.TargetID, record.Mechanism),
			Reason:           "保留当前已选考察目标及 Router 动作。",
		}, nil
	}
	return nil, ErrInvalid
}

type coverageCandidate struct {
	entry    PlanEntry
	record   CoverageRecord
	priority Priority
	specific int
	evidence EvidenceStrength
	target   *TargetRef
}

func selectNewTarget(plan TopicPlan, budget strategy.Budget, excludeEntryID string) Selection {
	if budget.RemainingQuestions == 0 {
		return Selection{Reason: "剩余问题预算为零；不选择新的考察主题。"}
	}
	candidates := []coverageCandidate{}
	for _, record := range plan.Coverage {
		if record.Status == CoverageSufficient || record.EntryID == excludeEntryID {
			continue
		}
		entry, ok := findEntry(plan, record.EntryID)
		if !ok {
			continue
		}
		target := findTarget(entry, record.TargetID)
		priority := entry.Priority
		if target != nil {
			priority = target.Priority
		}
		candidates = append(candidates, coverageCandidate{
			entry: entry, record: record, priority: priority,
			specific: targetSpecificity(entry, record.TargetID),
			evidence: targetEvidence(entry, record.TargetID, record.Mechanism),
			target:   target,
		})
	}
	if len(candidates) == 0 {
		if excludeEntryID != "" {
			return Selection{Reason: "当前主题因 Router 选择 NewTopic 被排除，且没有其他未充分考察目标；保留统一 Router 结果，不自行改为 Stop 或追问。"}
		}
		return Selection{Reason: "全部计划目标均已达到充分覆盖；不制造重复主题。"}
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		aGroup, bGroup := selectionGroup(a), selectionGroup(b)
		if aGroup != bGroup {
			return aGroup < bGroup
		}
		if a.priority != b.priority {
			return a.priority == PriorityHigh
		}
		if a.specific != b.specific {
			return a.specific > b.specific
		}
		if a.entry.TopicImportance != b.entry.TopicImportance {
			return a.entry.TopicImportance == topic.Important
		}
		if a.evidence.rank() != b.evidence.rank() {
			return a.evidence.rank() > b.evidence.rank()
		}
		ca, cb := selectionCoverageRank(a.record.Status), selectionCoverageRank(b.record.Status)
		if ca != cb {
			return ca < cb
		}
		if a.entry.EntryID != b.entry.EntryID {
			return a.entry.EntryID < b.entry.EntryID
		}
		return a.record.Key < b.record.Key
	})
	selected := candidates[0]
	targetName := "默认项目目标"
	if selected.target != nil {
		targetName = selected.target.Name
	}
	reason := fmt.Sprintf("按选题组=%d（JD匹配项目优先、JD通用其次、其他主题最后）、目标=%s、JD优先级=%s、匹配具体性=%d、项目重要性=%s、相关机制证据=%s、覆盖=%s及稳定CoverageKey选择。", selectionGroup(selected), targetName, selected.priority, selected.specific, selected.entry.TopicImportance, selected.evidence, selected.record.Status)
	entryCopy := selected.entry
	targetSelection := &SelectionTarget{
		EntryID: selected.entry.EntryID, TopicID: selected.entry.TopicID,
		TargetID: selected.record.TargetID, Mechanism: selected.record.Mechanism,
		CoverageKey: selected.record.Key, TargetPriority: selected.priority,
		Coverage: selected.record.Status, MatchSpecificity: selected.specific,
		EvidenceStrength: selected.evidence, Reason: reason,
	}
	return Selection{Selected: true, Entry: &entryCopy, Target: targetSelection, Reason: reason}
}

func selectionGroup(candidate coverageCandidate) int {
	isJD := candidate.target != nil && candidate.target.CampusJD
	switch {
	case isJD && candidate.entry.SourceIntent == ProjectGrounded:
		return 0
	case isJD:
		return 1
	default:
		return 2
	}
}

func findTarget(entry PlanEntry, targetID string) *TargetRef {
	for i := range entry.Targets {
		if entry.Targets[i].TargetID == targetID {
			target := entry.Targets[i]
			return &target
		}
	}
	return nil
}

func targetSpecificity(entry PlanEntry, targetID string) int {
	if targetID == "" {
		if entry.SourceIntent == ProjectGrounded {
			return 2
		}
		return 0
	}
	for _, reason := range entry.MatchReasons {
		if reason.TargetID != targetID {
			continue
		}
		if reason.Field != "competency" && reason.Field != "unmatched" {
			return 3
		}
		if reason.Field == "competency" {
			return 2
		}
	}
	return 0
}

func targetEvidence(entry PlanEntry, targetID, mechanismName string) EvidenceStrength {
	if mechanismName != "" {
		for _, mechanism := range entry.Mechanisms {
			if NormalizeKey(mechanism.Name) == NormalizeKey(mechanismName) {
				return EvidenceStrengthFromRank(evidenceRank(mechanism))
			}
		}
		return EvidenceNone
	}
	relevant := map[string]bool{}
	for _, reason := range entry.MatchReasons {
		if reason.TargetID != targetID {
			continue
		}
		for _, name := range reason.Mechanisms {
			relevant[NormalizeKey(name)] = true
		}
	}
	values := []MechanismRef{}
	for _, mechanism := range entry.Mechanisms {
		if relevant[NormalizeKey(mechanism.Name)] {
			values = append(values, mechanism)
		}
	}
	return strongestEvidence(values)
}

func selectionCoverageRank(status CoverageStatus) int {
	switch status {
	case CoverageNotAsked:
		return 0
	case CoverageAsked:
		return 1
	case CoverageUncertain:
		return 2
	case CoveragePartial:
		return 3
	case CoverageSufficient:
		return 4
	default:
		return 5
	}
}
