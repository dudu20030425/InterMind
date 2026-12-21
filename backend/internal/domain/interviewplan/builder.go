package interviewplan

import (
	"regexp"
	"sort"
	"strings"
	"time"

	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
)

type topicMatch struct {
	topic   topic.ProjectTopic
	targets map[string]TargetRef
	reasons []MatchReason
}

func Build(input BuildInput) (TopicPlan, error) {
	if input.Now.IsZero() {
		input.Now = time.Now().UTC()
	}
	jdTargets := map[string]bool{}
	if input.Campus != nil {
		if input.Campus.JDTargets.Validate() != nil || !validText(input.Campus.ProjectName, 255) {
			return TopicPlan{}, ErrInvalid
		}
		targets := append([]CompetencyTarget(nil), input.Campus.JDTargets.Targets...)
		for _, target := range targets {
			jdTargets[TargetID(target.Name)] = true
		}
		for _, target := range input.Targets.Targets {
			if !jdTargets[TargetID(target.Name)] {
				targets = append(targets, target)
			}
		}
		input.Targets = CompetencyTargets{Targets: targets}
	}
	if !validScope(input.Scope) || input.ProjectID == 0 || input.ProjectVersionID == 0 || !validHash(input.TopicProfile) || !input.TopicsHash.Valid() || !validText(input.InterviewType, 255) || !validText(input.Difficulty, 128) || input.ResumeID != nil && *input.ResumeID == 0 || input.Topics.Validate() != nil || input.Targets.Validate() != nil {
		return TopicPlan{}, ErrInvalid
	}
	if input.Topics.Scope.OwnerID != input.Scope.UserID || input.Topics.Scope.ProjectID != input.ProjectID || input.Topics.Scope.VersionID != input.ProjectVersionID || input.Topics.Profile.ID() != input.TopicProfile || TopicsHash(input.Topics.Topics) != input.TopicsHash {
		return TopicPlan{}, ErrInvalid
	}
	if len(input.Topics.Topics) == 0 && len(input.Targets.Targets) == 0 {
		return TopicPlan{}, ErrNoCandidates
	}

	entries := []PlanEntry{}
	coverage := []CoverageRecord{}
	if len(input.Targets.Targets) == 0 {
		for _, item := range input.Topics.Topics {
			mechanisms := mechanismRefs(item)
			keys := []string{}
			for _, mechanism := range mechanisms {
				key := CoverageKey(EntryID(input.Scope, input.ProjectID, input.ProjectVersionID, item.TopicID, nil, ""), "", mechanism.Name)
				keys = append(keys, key)
				coverage = append(coverage, CoverageRecord{Key: key, EntryID: EntryID(input.Scope, input.ProjectID, input.ProjectVersionID, item.TopicID, nil, ""), Mechanism: mechanism.Name, Status: CoverageNotAsked})
			}
			priority := PriorityNormal
			if item.Importance == topic.Important {
				priority = PriorityHigh
			}
			entry := PlanEntry{
				EntryID: EntryID(input.Scope, input.ProjectID, input.ProjectVersionID, item.TopicID, nil, ""),
				TopicID: item.TopicID, SourceIntent: ProjectGrounded,
				Targets: []TargetRef{}, PrimaryCompetency: firstCompetency(item.Competencies),
				Mechanisms: mechanisms, MatchReasons: []MatchReason{},
				Priority: priority, TopicImportance: item.Importance,
				EvidenceStrength: strongestEvidence(mechanisms), CoverageKeys: keys,
			}
			entries = append(entries, entry)
		}
	} else {
		matches := map[string]*topicMatch{}
		for _, target := range input.Targets.Targets {
			matched := false
			ref := targetRef(target)
			ref.CampusJD = jdTargets[ref.TargetID]
			for _, item := range input.Topics.Topics {
				reasons := reasonsForTarget(target, item)
				if len(reasons) == 0 {
					continue
				}
				matched = true
				match := matches[item.TopicID]
				if match == nil {
					match = &topicMatch{topic: item, targets: map[string]TargetRef{}, reasons: []MatchReason{}}
					matches[item.TopicID] = match
				}
				match.targets[ref.TargetID] = ref
				match.reasons = append(match.reasons, reasons...)
			}
			if !matched {
				entry := generalEntry(input, ref)
				entries = append(entries, entry.entry)
				coverage = append(coverage, entry.coverage...)
			}
		}
		for _, match := range matches {
			entry, records := projectEntry(input, *match)
			entries = append(entries, entry)
			coverage = append(coverage, records...)
		}
	}
	if input.Campus != nil {
		for i := range entries {
			if entries[i].SourceIntent == ProjectGrounded {
				entries[i].CampusProjectName = input.Campus.ProjectName
			}
		}
		seen := map[string]bool{}
		for _, target := range input.Targets.Targets {
			seen[TargetID(target.Name)] = true
		}
		for _, name := range input.Campus.ResumeProjects {
			ref := targetRef(campusResumeTarget(name))
			if seen[ref.TargetID] {
				continue
			}
			seen[ref.TargetID] = true
			entry := generalEntry(input, ref)
			entry.entry.MatchReasons[0].Field = "resume_project"
			entries = append(entries, entry.entry)
			coverage = append(coverage, entry.coverage...)
		}
	}
	if len(entries) == 0 {
		return TopicPlan{}, ErrNoCandidates
	}
	plan := TopicPlan{
		Scope: input.Scope, ProjectID: input.ProjectID, ProjectVersionID: input.ProjectVersionID,
		TopicProfile: input.TopicProfile, TopicsHash: input.TopicsHash,
		InterviewType: input.InterviewType, Difficulty: input.Difficulty, ResumeID: input.ResumeID,
		Targets: input.Targets, PlanProfile: PlanProfile, Revision: 1,
		Entries: entries, Coverage: coverage,
		CreatedAt: input.Now, UpdatedAt: input.Now,
		Campus: input.Campus,
	}
	plan.Normalize()
	sortEntries(plan.Entries)
	plan.Normalize()
	if err := plan.Validate(); err != nil {
		return TopicPlan{}, err
	}
	return plan, nil
}

func campusResumeTarget(name string) CompetencyTarget {
	return CompetencyTarget{Name: "简历项目《" + name + "》", Priority: PriorityNormal}
}

func TopicsHash(values []topic.ProjectTopic) p.Hash {
	return topic.TopicsHash(values)
}

func targetRef(target CompetencyTarget) TargetRef {
	return TargetRef{TargetID: TargetID(target.Name), Name: NormalizeDisplay(target.Name), Priority: target.Priority, Kind: target.Kind.normalized(), Competencies: sortedCompetencies(target.Competencies)}
}

func reasonsForTarget(target CompetencyTarget, item topic.ProjectTopic) []MatchReason {
	targetTerms := technologyTerms(target.Name)
	reasons := []MatchReason{}
	add := func(field, value string, mechanisms []MechanismRef, observed bool) {
		names := []string{}
		for _, mechanism := range mechanisms {
			names = append(names, mechanism.Name)
		}
		reasons = append(reasons, MatchReason{TargetID: TargetID(target.Name), Field: field, Value: value, Mechanisms: sortedUnique(names), ObservedSource: observed})
	}
	if target.Kind.normalized() == TargetTechnical {
		if technologyTermsOverlap(targetTerms, technologyTerms(item.Name)) {
			add("topic_name", item.Name, mechanismRefs(item), false)
		}
		for _, alias := range item.Aliases {
			if technologyTermsOverlap(targetTerms, technologyTerms(alias)) {
				add("topic_alias", alias, mechanismRefs(item), false)
			}
		}
		for _, tag := range item.TechnicalTags {
			if technologyTermsOverlap(targetTerms, technologyTerms(tag)) {
				add("technical_tag", tag, mechanismRefs(item), false)
			}
		}
		for _, mechanism := range item.Mechanisms {
			if technologyTermsOverlap(targetTerms, technologyTerms(mechanism.Name)) {
				ref := makeMechanismRef(mechanism, item)
				add("mechanism_name", mechanism.Name, []MechanismRef{ref}, evidenceRank(ref) == 3)
			}
		}
		return reasons
	}
	dimensions := map[topic.Competency]bool{}
	for _, competency := range item.Competencies {
		dimensions[competency] = true
	}
	for _, competency := range target.Competencies {
		if dimensions[competency] {
			add("competency", string(competency), mechanismRefs(item), false)
			reasons[len(reasons)-1].Competency = competency
		}
	}
	return reasons
}

func projectEntry(input BuildInput, match topicMatch) (PlanEntry, []CoverageRecord) {
	targets := make([]TargetRef, 0, len(match.targets))
	for _, target := range match.targets {
		targets = append(targets, target)
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].TargetID < targets[j].TargetID })
	mechanisms := mechanismRefs(match.topic)
	priority := PriorityNormal
	primary := firstCompetency(match.topic.Competencies)
	for _, target := range targets {
		if target.Priority == PriorityHigh {
			priority = PriorityHigh
		}
		if primary == "" && len(target.Competencies) > 0 {
			primary = target.Competencies[0]
		}
	}
	entryID := EntryID(input.Scope, input.ProjectID, input.ProjectVersionID, match.topic.TopicID, targets, "")
	keys := []string{}
	coverage := []CoverageRecord{}
	for _, target := range targets {
		relevant := relevantMechanisms(target, match.reasons, mechanisms)
		if len(relevant) == 0 {
			key := CoverageKey(entryID, target.TargetID, "")
			keys = append(keys, key)
			coverage = append(coverage, CoverageRecord{Key: key, EntryID: entryID, TargetID: target.TargetID, Status: CoverageNotAsked})
			continue
		}
		for _, mechanism := range relevant {
			key := CoverageKey(entryID, target.TargetID, mechanism.Name)
			keys = append(keys, key)
			coverage = append(coverage, CoverageRecord{Key: key, EntryID: entryID, TargetID: target.TargetID, Mechanism: mechanism.Name, Status: CoverageNotAsked})
		}
	}
	return PlanEntry{
		EntryID: entryID, TopicID: match.topic.TopicID, SourceIntent: ProjectGrounded,
		Targets: targets, PrimaryCompetency: primary, Mechanisms: mechanisms,
		MatchReasons: match.reasons, Priority: priority, TopicImportance: match.topic.Importance,
		EvidenceStrength: strongestEvidence(mechanisms), CoverageKeys: keys,
	}, coverage
}

func generalEntry(input BuildInput, target TargetRef) planBuildEntry {
	entryID := EntryID(input.Scope, input.ProjectID, input.ProjectVersionID, "", []TargetRef{target}, target.TargetID)
	key := CoverageKey(entryID, target.TargetID, "")
	entry := PlanEntry{
		EntryID: entryID, SourceIntent: General, Targets: []TargetRef{target},
		PrimaryCompetency: firstCompetency(target.Competencies),
		Mechanisms:        []MechanismRef{}, MatchReasons: []MatchReason{{TargetID: target.TargetID, Field: "unmatched", Value: target.Name}},
		Priority: target.Priority, EvidenceStrength: EvidenceNone, CoverageKeys: []string{key},
	}
	return planBuildEntry{entry: entry, coverage: []CoverageRecord{{Key: key, EntryID: entryID, TargetID: target.TargetID, Status: CoverageNotAsked}}}
}

type planBuildEntry struct {
	entry    PlanEntry
	coverage []CoverageRecord
}

func mechanismRefs(item topic.ProjectTopic) []MechanismRef {
	out := make([]MechanismRef, 0, len(item.Mechanisms))
	for _, mechanism := range item.Mechanisms {
		out = append(out, makeMechanismRef(mechanism, item))
	}
	sort.Slice(out, func(i, j int) bool { return NormalizeKey(out[i].Name) < NormalizeKey(out[j].Name) })
	return out
}

func makeMechanismRef(mechanism topic.Mechanism, item topic.ProjectTopic) MechanismRef {
	kinds := []topic.SourceKind{}
	byID := map[string]topic.SourceRef{}
	for _, ref := range item.EvidenceRefs {
		byID[ref.EvidenceID] = ref
	}
	for _, id := range mechanism.EvidenceIDs {
		if ref, ok := byID[id]; ok {
			kinds = append(kinds, ref.Kind)
		}
	}
	kinds = uniqueKinds(kinds)
	confirmation := mechanism.SourceStatus != topic.SourceObserved || !containsKind(kinds, topic.SourceFile)
	return MechanismRef{Name: mechanism.Name, SourceStatus: mechanism.SourceStatus, SourceKinds: kinds, EvidenceIDs: sortedUnique(append([]string(nil), mechanism.EvidenceIDs...)), ConfirmationRequired: confirmation}
}

func strongestEvidence(values []MechanismRef) EvidenceStrength {
	best := EvidenceNone
	for _, mechanism := range values {
		if evidenceRank(mechanism) > best.rank() {
			best = EvidenceStrengthFromRank(evidenceRank(mechanism))
		}
	}
	return best
}

func evidenceRank(mechanism MechanismRef) int {
	if mechanism.SourceStatus == topic.SourceObserved && containsKind(mechanism.SourceKinds, topic.SourceFile) {
		return 3
	}
	if mechanism.SourceStatus == topic.SourceDocumented {
		return 2
	}
	if mechanism.SourceStatus == topic.SourceCandidate || containsKind(mechanism.SourceKinds, topic.Configuration) {
		return 1
	}
	return 0
}

func EvidenceStrengthFromRank(rank int) EvidenceStrength {
	switch rank {
	case 3:
		return EvidenceObserved
	case 2:
		return EvidenceDocumented
	case 1:
		return EvidenceCandidate
	default:
		return EvidenceNone
	}
}

func relevantMechanisms(target TargetRef, reasons []MatchReason, mechanisms []MechanismRef) []MechanismRef {
	names := map[string]bool{}
	for _, reason := range reasons {
		if reason.TargetID != target.TargetID || reason.Field != "mechanism_name" {
			continue
		}
		for _, name := range reason.Mechanisms {
			names[NormalizeKey(name)] = true
		}
	}
	if len(names) > 0 {
		out := []MechanismRef{}
		for _, mechanism := range mechanisms {
			if names[NormalizeKey(mechanism.Name)] {
				out = append(out, mechanism)
			}
		}
		return out
	}
	for _, reason := range reasons {
		if reason.TargetID != target.TargetID {
			continue
		}
		for _, name := range reason.Mechanisms {
			names[NormalizeKey(name)] = true
		}
	}
	if len(names) == 0 {
		return mechanisms
	}
	out := []MechanismRef{}
	for _, mechanism := range mechanisms {
		if names[NormalizeKey(mechanism.Name)] {
			out = append(out, mechanism)
		}
	}
	return out
}

func CanonicalTechnology(value string) string {
	key := NormalizeKey(value)
	key = strings.ReplaceAll(key, "-", " ")
	switch key {
	case "golang":
		return "go"
	case "retrieval augmented generation", "retrieval augmented":
		return "rag"
	case "code rag", "code retrieval augmented generation":
		return "rag"
	case "ai agent", "llm agent":
		return "agent"
	default:
		return key
	}
}

var asciiTechnologyTerm = regexp.MustCompile(`[a-z][a-z0-9+.#_-]{1,31}`)

var technologyTermAliases = map[string]string{
	"large language model":  "llm",
	"large language models": "llm",
	"大语言模型":                 "llm",
	"大模型":                   "llm",
	"检索增强生成":                "rag",
	"智能体":                   "agent",
}

var technologyStopTerms = map[string]bool{
	"ai": true, "and": true, "or": true, "of": true, "for": true, "to": true,
	"in": true, "on": true, "with": true, "the": true, "system": true,
	"application": true, "app": true, "platform": true,
}

// technologyTerms normalizes explicit compound target names without substring
// inference. A whole value is canonicalized first; separators such as brackets,
// slashes and punctuation expose bounded exact tokens. Each token must equal a
// normalized project term exactly to participate in a match.
func technologyTerms(value string) map[string]bool {
	out := map[string]bool{}
	key := NormalizeKey(value)
	if key == "" {
		return out
	}
	add := func(term string) {
		term = strings.TrimSpace(term)
		if term == "" || technologyStopTerms[term] {
			return
		}
		out[term] = true
	}
	add(canonicalTechnologyTerm(key))

	replacer := strings.NewReplacer(
		"（", " ", "）", " ", "(", " ", ")", " ",
		"[", " ", "]", " ", "{", " ", "}", " ",
		"【", " ", "】", " ", "<", " ", ">", " ",
		"/", " ", "\\", " ", "|", " ", ",", " ", "，", " ",
		"、", " ", ";", " ", "；", " ", ":", " ", "：", " ",
		"·", " ", "—", " ", "–", " ",
	)
	segments := strings.Fields(replacer.Replace(key))
	for _, segment := range segments {
		add(canonicalTechnologyTerm(segment))
	}
	for _, token := range asciiTechnologyTerm.FindAllString(key, -1) {
		add(canonicalTechnologyTerm(token))
	}
	return out
}

func canonicalTechnologyTerm(value string) string {
	key := strings.TrimSpace(NormalizeKey(value))
	if alias, ok := technologyTermAliases[key]; ok {
		return alias
	}
	return CanonicalTechnology(key)
}

func technologyTermsOverlap(left, right map[string]bool) bool {
	if len(left) == 0 || len(right) == 0 {
		return false
	}
	if len(left) > len(right) {
		left, right = right, left
	}
	for term := range left {
		if right[term] {
			return true
		}
	}
	return false
}

func firstCompetency(values []topic.Competency) topic.Competency {
	if len(values) == 0 {
		return ""
	}
	return sortedCompetencies(values)[0]
}

func containsKind(values []topic.SourceKind, want topic.SourceKind) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func sortEntries(entries []PlanEntry) {
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		sa, sb := entrySpecificity(a), entrySpecificity(b)
		if a.Priority != b.Priority {
			return a.Priority == PriorityHigh
		}
		if sa != sb {
			return sa > sb
		}
		if a.TopicImportance != b.TopicImportance {
			return a.TopicImportance == topic.Important
		}
		if a.EvidenceStrength.rank() != b.EvidenceStrength.rank() {
			return a.EvidenceStrength.rank() > b.EvidenceStrength.rank()
		}
		return a.EntryID < b.EntryID
	})
}

func entrySpecificity(entry PlanEntry) int {
	if entry.SourceIntent == General {
		return 0
	}
	for _, reason := range entry.MatchReasons {
		if reason.Field == "technical_tag" || reason.Field == "topic_name" || reason.Field == "topic_alias" || reason.Field == "mechanism_name" {
			return 3
		}
	}
	return 2
}
