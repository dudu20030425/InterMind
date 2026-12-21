// Package interviewplan defines deterministic, session-scoped topic planning.
// It performs no model, embedding, retrieval or database work.
package interviewplan

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
)

var (
	ErrInvalid       = errors.New("invalid interview plan")
	ErrConflict      = errors.New("interview plan identity conflict")
	ErrNotPublished  = errors.New("question is not confirmed as published")
	ErrNoPublication = errors.New("question publication does not exist")
	ErrNoCandidates  = errors.New("no interview plan candidates")
)

const (
	PlanProfile        = "interview-topic-plan-v1"
	MaxTargets         = 64
	MaxEntries         = 128
	MaxCoveragePerPlan = 512
	MaxEventsPerPlan   = MaxCoveragePerPlan * 2
)

type Priority string

const (
	PriorityHigh   Priority = "high"
	PriorityNormal Priority = "normal"
)

func (p Priority) Valid() bool { return p == PriorityHigh || p == PriorityNormal }

type SourceIntent string

const (
	ProjectGrounded SourceIntent = "project_grounded"
	General         SourceIntent = "general"
)

func (s SourceIntent) Valid() bool { return s == ProjectGrounded || s == General }

type CoverageStatus string

const (
	CoverageNotAsked   CoverageStatus = "not_asked"
	CoverageAsked      CoverageStatus = "asked"
	CoveragePartial    CoverageStatus = "partial"
	CoverageSufficient CoverageStatus = "sufficient"
	CoverageUncertain  CoverageStatus = "uncertain"
)

func (s CoverageStatus) Valid() bool {
	switch s {
	case CoverageNotAsked, CoverageAsked, CoveragePartial, CoverageSufficient, CoverageUncertain:
		return true
	default:
		return false
	}
}

type AnswerCorrectness string

const (
	CorrectnessNotAssessed AnswerCorrectness = "not_assessed"
	CorrectnessCorrect     AnswerCorrectness = "correct"
	CorrectnessIncorrect   AnswerCorrectness = "incorrect"
)

func (c AnswerCorrectness) Valid() bool {
	return c == CorrectnessNotAssessed || c == CorrectnessCorrect || c == CorrectnessIncorrect
}

type EvidenceStrength string

const (
	EvidenceNone       EvidenceStrength = "none"
	EvidenceCandidate  EvidenceStrength = "candidate"
	EvidenceDocumented EvidenceStrength = "documented"
	EvidenceObserved   EvidenceStrength = "observed"
)

func (s EvidenceStrength) rank() int {
	switch s {
	case EvidenceObserved:
		return 3
	case EvidenceDocumented:
		return 2
	case EvidenceCandidate:
		return 1
	default:
		return 0
	}
}

type TargetKind string

const (
	TargetTechnical TargetKind = "technical"
	TargetGeneric   TargetKind = "generic"
)

func (k TargetKind) normalized() TargetKind {
	if k == "" {
		return TargetTechnical
	}
	return k
}

func (k TargetKind) Valid() bool {
	kind := k.normalized()
	return kind == TargetTechnical || kind == TargetGeneric
}

type CompetencyTarget struct {
	Name         string             `json:"name"`
	Priority     Priority           `json:"priority"`
	Kind         TargetKind         `json:"kind"`
	Competencies []topic.Competency `json:"competencies"`
}

type CompetencyTargets struct {
	Targets []CompetencyTarget `json:"targets"`
}

func (t CompetencyTargets) Validate() error {
	if len(t.Targets) > MaxTargets {
		return invalid("header")
	}
	seen := map[string]bool{}
	for _, target := range t.Targets {
		target.Name = NormalizeDisplay(target.Name)
		if !validText(target.Name, 128) || !target.Priority.Valid() || !target.Kind.Valid() || len(target.Competencies) > 6 || seen[CanonicalTechnology(target.Name)] {
			return ErrInvalid
		}
		seen[CanonicalTechnology(target.Name)] = true
		dimensions := map[topic.Competency]bool{}
		for _, competency := range target.Competencies {
			if !competency.Valid() || dimensions[competency] {
				return ErrInvalid
			}
			dimensions[competency] = true
		}
	}
	return nil
}

type TargetRef struct {
	TargetID     string             `json:"target_id"`
	Name         string             `json:"name"`
	Priority     Priority           `json:"priority"`
	Kind         TargetKind         `json:"kind"`
	Competencies []topic.Competency `json:"competencies"`
	CampusJD     bool               `json:"campus_jd,omitempty"`
}

type MechanismRef struct {
	Name                 string             `json:"name"`
	SourceStatus         topic.SourceStatus `json:"source_status"`
	SourceKinds          []topic.SourceKind `json:"source_kinds"`
	EvidenceIDs          []string           `json:"evidence_ids"`
	ConfirmationRequired bool               `json:"confirmation_required"`
}

type MatchReason struct {
	TargetID       string           `json:"target_id"`
	Field          string           `json:"field"`
	Value          string           `json:"value"`
	Competency     topic.Competency `json:"competency,omitempty"`
	Mechanisms     []string         `json:"mechanisms"`
	ObservedSource bool             `json:"observed_source"`
}

type PlanEntry struct {
	CampusProjectName string           `json:"campus_project_name,omitempty"`
	EntryID           string           `json:"entry_id"`
	TopicID           string           `json:"topic_id,omitempty"`
	SourceIntent      SourceIntent     `json:"source_intent"`
	Targets           []TargetRef      `json:"targets"`
	PrimaryCompetency topic.Competency `json:"primary_competency,omitempty"`
	Mechanisms        []MechanismRef   `json:"mechanisms"`
	MatchReasons      []MatchReason    `json:"match_reasons"`
	Priority          Priority         `json:"priority"`
	TopicImportance   topic.Importance `json:"topic_importance,omitempty"`
	EvidenceStrength  EvidenceStrength `json:"evidence_strength"`
	CoverageKeys      []string         `json:"coverage_keys"`
}

type CoverageRecord struct {
	Key                   string         `json:"key"`
	EntryID               string         `json:"entry_id"`
	TargetID              string         `json:"target_id"`
	Mechanism             string         `json:"mechanism,omitempty"`
	Status                CoverageStatus `json:"status"`
	LastPublicationID     string         `json:"last_publication_id,omitempty"`
	LastEvaluationID      string         `json:"last_evaluation_id,omitempty"`
	SuccessfulEvaluations int            `json:"successful_evaluations"`
	LastEventAt           time.Time      `json:"last_event_at"`
}

type PublicationRef struct {
	QuestionID    string    `json:"question_id"`
	QuestionIndex int32     `json:"question_index"`
	EntryID       string    `json:"entry_id"`
	CoverageKeys  []string  `json:"coverage_keys"`
	OccurredAt    time.Time `json:"occurred_at"`
}

type CoverageObservation struct {
	Key    string         `json:"key"`
	Status CoverageStatus `json:"status"`
}

type EvaluationRef struct {
	EvaluationID string                `json:"evaluation_id"`
	QuestionID   string                `json:"question_id"`
	Observations []CoverageObservation `json:"observations"`
	Correctness  AnswerCorrectness     `json:"correctness"`
	OccurredAt   time.Time             `json:"occurred_at"`
}

type TopicPlan struct {
	Scope            ip.Scope          `json:"scope"`
	ProjectID        uint64            `json:"project_id"`
	ProjectVersionID uint64            `json:"project_version_id"`
	TopicProfile     string            `json:"topic_profile"`
	TopicsHash       p.Hash            `json:"topics_hash"`
	InterviewType    string            `json:"interview_type"`
	Difficulty       string            `json:"difficulty"`
	ResumeID         *uint64           `json:"resume_id"`
	Targets          CompetencyTargets `json:"targets"`
	PlanProfile      string            `json:"plan_profile"`
	Revision         uint64            `json:"revision"`
	Entries          []PlanEntry       `json:"entries"`
	Coverage         []CoverageRecord  `json:"coverage"`
	Publications     []PublicationRef  `json:"publications"`
	Evaluations      []EvaluationRef   `json:"evaluations"`
	CreatedAt        time.Time         `json:"created_at"`
	UpdatedAt        time.Time         `json:"updated_at"`
	PlanHash         p.Hash            `json:"plan_hash"`
	Campus           *CampusContext    `json:"campus,omitempty"`
}

func (plan *TopicPlan) Normalize() {
	if plan == nil {
		return
	}
	plan.Targets.Targets = normalizeTargets(plan.Targets.Targets)
	sort.Slice(plan.Entries, func(i, j int) bool { return plan.Entries[i].EntryID < plan.Entries[j].EntryID })
	for i := range plan.Entries {
		entry := &plan.Entries[i]
		for j := range entry.Targets {
			entry.Targets[j].Kind = entry.Targets[j].Kind.normalized()
		}
		sort.Slice(entry.Targets, func(i, j int) bool { return entry.Targets[i].TargetID < entry.Targets[j].TargetID })
		sort.Slice(entry.Mechanisms, func(i, j int) bool {
			return NormalizeKey(entry.Mechanisms[i].Name) < NormalizeKey(entry.Mechanisms[j].Name)
		})
		for j := range entry.Mechanisms {
			entry.Mechanisms[j].EvidenceIDs = sortedUnique(entry.Mechanisms[j].EvidenceIDs)
			entry.Mechanisms[j].SourceKinds = uniqueKinds(entry.Mechanisms[j].SourceKinds)
		}
		sort.Slice(entry.MatchReasons, func(i, j int) bool {
			a, b := entry.MatchReasons[i], entry.MatchReasons[j]
			if a.TargetID != b.TargetID {
				return a.TargetID < b.TargetID
			}
			if a.Field != b.Field {
				return a.Field < b.Field
			}
			return a.Value < b.Value
		})
		entry.CoverageKeys = sortedUnique(entry.CoverageKeys)
	}
	sort.Slice(plan.Coverage, func(i, j int) bool { return plan.Coverage[i].Key < plan.Coverage[j].Key })
	sort.Slice(plan.Publications, func(i, j int) bool { return plan.Publications[i].QuestionID < plan.Publications[j].QuestionID })
	sort.Slice(plan.Evaluations, func(i, j int) bool { return plan.Evaluations[i].EvaluationID < plan.Evaluations[j].EvaluationID })
	plan.PlanHash = ComputePlanHash(*plan)
}

func (plan TopicPlan) Validate() error {
	if !validScope(plan.Scope) || plan.ProjectID == 0 || plan.ProjectVersionID == 0 || !validHash(plan.TopicProfile) || !plan.TopicsHash.Valid() || !validText(plan.InterviewType, 255) || !validText(plan.Difficulty, 128) || plan.PlanProfile != PlanProfile || plan.Revision == 0 || len(plan.Entries) == 0 || len(plan.Entries) > MaxEntries || len(plan.Coverage) > MaxCoveragePerPlan || len(plan.Publications)+len(plan.Evaluations) > MaxEventsPerPlan || plan.CreatedAt.IsZero() || plan.UpdatedAt.IsZero() {
		return invalid("header")
	}
	if plan.Targets.Validate() != nil {
		return ErrInvalid
	}
	targetIDs := map[string]bool{}
	for _, target := range plan.Targets.Targets {
		targetIDs[TargetID(target.Name)] = true
	}
	if plan.Campus != nil {
		if plan.Campus.JDTargets.Validate() != nil || !validText(plan.Campus.ProjectName, 255) || len(plan.Campus.ResumeProjects) > 8 {
			return ErrInvalid
		}
		for _, name := range plan.Campus.ResumeProjects {
			target := campusResumeTarget(name)
			if !validText(name, 108) || !validText(target.Name, 128) {
				return ErrInvalid
			}
			targetIDs[TargetID(target.Name)] = true
		}
	}
	entryIDs := map[string]bool{}
	coverageKeys := map[string]bool{}
	entryCoverage := map[string]map[string]bool{}
	for _, entry := range plan.Entries {
		if !validHash(entry.EntryID) || entryIDs[entry.EntryID] || !entry.SourceIntent.Valid() || !entry.Priority.Valid() || !entry.EvidenceStrength.rankValid() || len(entry.CoverageKeys) == 0 || len(plan.Targets.Targets) > 0 && len(entry.Targets) == 0 {
			return fmt.Errorf("%w: entry header", ErrInvalid)
		}
		if entry.SourceIntent == ProjectGrounded && !validHash(entry.TopicID) || entry.SourceIntent == General && entry.TopicID != "" || entry.SourceIntent == ProjectGrounded && len(entry.Mechanisms) == 0 {
			return fmt.Errorf("%w: source intent", ErrInvalid)
		}
		entryIDs[entry.EntryID] = true
		keys := map[string]bool{}
		for _, key := range entry.CoverageKeys {
			if !validHash(key) || keys[key] || coverageKeys[key] {
				return fmt.Errorf("%w: coverage key", ErrInvalid)
			}
			keys[key], coverageKeys[key] = true, true
		}
		entryCoverage[entry.EntryID] = keys
		for _, target := range entry.Targets {
			if !targetIDs[target.TargetID] || target.TargetID != TargetID(target.Name) || !target.Priority.Valid() || !target.Kind.Valid() || len(target.Competencies) > 6 {
				return fmt.Errorf("%w: entry target", ErrInvalid)
			}
		}
		for _, mechanism := range entry.Mechanisms {
			if !validText(mechanism.Name, 255) || !mechanism.SourceStatus.Valid() || len(mechanism.SourceKinds) == 0 || len(mechanism.EvidenceIDs) == 0 {
				return fmt.Errorf("%w: mechanism", ErrInvalid)
			}
		}
	}
	entryTargets := map[string]map[string]bool{}
	for _, entry := range plan.Entries {
		entryTargets[entry.EntryID] = map[string]bool{}
		for _, target := range entry.Targets {
			entryTargets[entry.EntryID][target.TargetID] = true
		}
	}
	actualCoverageKeys := map[string]bool{}
	for _, record := range plan.Coverage {
		if !validHash(record.Key) || !coverageKeys[record.Key] || !entryCoverage[record.EntryID][record.Key] || len(plan.Targets.Targets) > 0 && !entryTargets[record.EntryID][record.TargetID] || record.Key != CoverageKey(record.EntryID, record.TargetID, record.Mechanism) || !record.Status.Valid() || record.SuccessfulEvaluations < 0 {
			return fmt.Errorf("%w: coverage record", ErrInvalid)
		}
		if actualCoverageKeys[record.Key] {
			return fmt.Errorf("%w: duplicate coverage record", ErrInvalid)
		}
		actualCoverageKeys[record.Key] = true
	}
	if len(actualCoverageKeys) != len(coverageKeys) {
		return fmt.Errorf("%w: coverage cardinality", ErrInvalid)
	}
	for key := range coverageKeys {
		if !actualCoverageKeys[key] {
			return fmt.Errorf("%w: missing coverage record", ErrInvalid)
		}
	}
	publicationIDs := map[string]bool{}
	publicationKeys := map[string]map[string]bool{}
	publicationIndexes := map[int32]bool{}
	for _, publication := range plan.Publications {
		if !validText(publication.QuestionID, 256) || publicationIDs[publication.QuestionID] || publicationIndexes[publication.QuestionIndex] || publication.QuestionIndex <= 0 || !entryIDs[publication.EntryID] || publication.OccurredAt.IsZero() || len(publication.CoverageKeys) == 0 {
			return fmt.Errorf("%w: publication", ErrInvalid)
		}
		publicationIDs[publication.QuestionID] = true
		publicationIndexes[publication.QuestionIndex] = true
		keys := map[string]bool{}
		for _, key := range publication.CoverageKeys {
			if !entryCoverage[publication.EntryID][key] || keys[key] {
				return fmt.Errorf("%w: publication key", ErrInvalid)
			}
			keys[key] = true
		}
		publicationKeys[publication.QuestionID] = keys
	}
	evaluationIDs := map[string]bool{}
	for _, evaluation := range plan.Evaluations {
		if !validText(evaluation.EvaluationID, 256) || evaluationIDs[evaluation.EvaluationID] || !publicationIDs[evaluation.QuestionID] || evaluation.OccurredAt.IsZero() || len(evaluation.Observations) == 0 || !evaluation.Correctness.Valid() {
			return fmt.Errorf("%w: evaluation", ErrInvalid)
		}
		evaluationIDs[evaluation.EvaluationID] = true
		publication, _ := findPublication(plan, evaluation.QuestionID)
		if evaluation.OccurredAt.Before(publication.OccurredAt) {
			return fmt.Errorf("%w: evaluation order", ErrInvalid)
		}
		seen := map[string]bool{}
		for _, observation := range evaluation.Observations {
			if !publicationKeys[evaluation.QuestionID][observation.Key] || seen[observation.Key] || !evaluationStatus(observation.Status) {
				return fmt.Errorf("%w: evaluation observation", ErrInvalid)
			}
			seen[observation.Key] = true
		}
	}
	if err := validateCoverageTimeline(plan); err != nil {
		return err
	}
	if plan.PlanHash != ComputePlanHash(plan) {
		return fmt.Errorf("%w: plan hash", ErrInvalid)
	}
	return nil
}

func validateCoverageTimeline(plan TopicPlan) error {
	if plan.Revision != uint64(1+len(plan.Publications)+len(plan.Evaluations)) {
		return fmt.Errorf("%w: revision/event count", ErrInvalid)
	}
	if plan.Revision == 1 {
		if len(plan.Publications) != 0 || len(plan.Evaluations) != 0 || !plan.UpdatedAt.Equal(plan.CreatedAt) {
			return fmt.Errorf("%w: initial event/coverage state", ErrInvalid)
		}
		for _, record := range plan.Coverage {
			if record.Status != CoverageNotAsked || record.SuccessfulEvaluations != 0 || record.LastPublicationID != "" || record.LastEvaluationID != "" || !record.LastEventAt.IsZero() {
				return fmt.Errorf("%w: initial coverage", ErrInvalid)
			}
		}
		return nil
	}
	expected, latest := deriveCoverageRecords(plan)
	byKey := map[string]CoverageRecord{}
	for _, record := range expected {
		byKey[record.Key] = record
	}
	for _, actual := range plan.Coverage {
		want := byKey[actual.Key]
		if actual.Status != want.Status || actual.SuccessfulEvaluations != want.SuccessfulEvaluations || actual.LastPublicationID != want.LastPublicationID || actual.LastEvaluationID != want.LastEvaluationID || !actual.LastEventAt.Equal(want.LastEventAt) {
			return fmt.Errorf("%w: coverage history", ErrInvalid)
		}
	}
	if !plan.UpdatedAt.Equal(latest) {
		return fmt.Errorf("%w: updated-at event order", ErrInvalid)
	}
	return nil
}

func deriveCoverageRecords(plan TopicPlan) ([]CoverageRecord, time.Time) {
	records := make([]CoverageRecord, 0, len(plan.Coverage))
	byKey := map[string]CoverageRecord{}
	for _, record := range plan.Coverage {
		record.Status = CoverageNotAsked
		record.SuccessfulEvaluations = 0
		record.LastPublicationID, record.LastEvaluationID = "", ""
		record.LastEventAt = time.Time{}
		byKey[record.Key] = record
	}
	type timelineEvent struct {
		at   time.Time
		kind int
		id   string
		pub  *PublicationRef
		eval *EvaluationRef
	}
	events := make([]timelineEvent, 0, len(plan.Publications)+len(plan.Evaluations))
	for i := range plan.Publications {
		events = append(events, timelineEvent{at: plan.Publications[i].OccurredAt, kind: 0, id: plan.Publications[i].QuestionID, pub: &plan.Publications[i]})
	}
	for i := range plan.Evaluations {
		events = append(events, timelineEvent{at: plan.Evaluations[i].OccurredAt, kind: 1, id: plan.Evaluations[i].EvaluationID, eval: &plan.Evaluations[i]})
	}
	sort.Slice(events, func(i, j int) bool {
		if !events[i].at.Equal(events[j].at) {
			return events[i].at.Before(events[j].at)
		}
		if events[i].kind != events[j].kind {
			return events[i].kind < events[j].kind
		}
		return events[i].id < events[j].id
	})
	var latest time.Time
	for _, event := range events {
		latest = event.at
		if event.pub != nil {
			for _, key := range event.pub.CoverageKeys {
				record := byKey[key]
				if coverageRank(record.Status) < coverageRank(CoverageAsked) {
					record.Status = CoverageAsked
				}
				record.LastPublicationID = event.pub.QuestionID
				record.LastEventAt = event.at
				byKey[key] = record
			}
		} else {
			for _, observation := range event.eval.Observations {
				record := byKey[observation.Key]
				if coverageRank(record.Status) < coverageRank(observation.Status) {
					record.Status = observation.Status
				}
				record.LastEvaluationID = event.eval.EvaluationID
				record.LastEventAt = event.at
				record.SuccessfulEvaluations++
				byKey[observation.Key] = record
			}
		}
	}
	for _, record := range byKey {
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Key < records[j].Key })
	return records, latest
}

func invalid(field string) error { return fmt.Errorf("%w: %s", ErrInvalid, field) }

func ComputePlanHash(plan TopicPlan) p.Hash {
	plan.PlanHash = ""
	data, _ := json.Marshal(plan)
	return p.HashBytes(data)
}

// PlanDefinitionHash identifies the immutable binding and initial plan shape.
// Coverage progress, publication/evaluation audit records, revision and
// timestamps may change without changing this identity.
func PlanDefinitionHash(plan TopicPlan) p.Hash {
	data, _ := json.Marshal(struct {
		Scope            ip.Scope
		ProjectID        uint64
		ProjectVersionID uint64
		TopicProfile     string
		TopicsHash       p.Hash
		InterviewType    string
		Difficulty       string
		ResumeID         *uint64
		Targets          CompetencyTargets
		PlanProfile      string
		Entries          []PlanEntry
		Campus           *CampusContext `json:"campus,omitempty"`
	}{plan.Scope, plan.ProjectID, plan.ProjectVersionID, plan.TopicProfile, plan.TopicsHash, plan.InterviewType, plan.Difficulty, plan.ResumeID, plan.Targets, plan.PlanProfile, plan.Entries, plan.Campus})
	return p.HashBytes(data)
}

type BuildInput struct {
	Campus           *CampusContext
	Scope            ip.Scope
	ProjectID        uint64
	ProjectVersionID uint64
	TopicProfile     string
	TopicsHash       p.Hash
	InterviewType    string
	Difficulty       string
	ResumeID         *uint64
	Targets          CompetencyTargets
	Topics           topic.TopicSet
	Now              time.Time
}

// CampusContext adds job requirements and resume background to the plan for
// one already-authorized source project.
type CampusContext struct {
	JDTargets      CompetencyTargets `json:"jd_targets"`
	ProjectName    string            `json:"project_name"`
	ResumeProjects []string          `json:"resume_projects,omitempty"`
}

type PublicationEvent struct {
	SessionID     string
	QuestionID    string
	QuestionIndex int32
	EntryID       string
	CoverageKeys  []string
	Confirmed     bool
	OccurredAt    time.Time
}

type EvaluationEvent struct {
	EvaluationID string
	QuestionID   string
	Observations []CoverageObservation
	Correctness  AnswerCorrectness
	Failed       bool
	OccurredAt   time.Time
}

type Selection struct {
	Selected  bool             `json:"selected"`
	Preserved bool             `json:"preserved"`
	Entry     *PlanEntry       `json:"entry,omitempty"`
	Target    *SelectionTarget `json:"target,omitempty"`
	Reason    string           `json:"reason"`
}

type SelectionTarget struct {
	EntryID          string           `json:"entry_id"`
	TopicID          string           `json:"topic_id,omitempty"`
	TargetID         string           `json:"target_id,omitempty"`
	Mechanism        string           `json:"mechanism,omitempty"`
	CoverageKey      string           `json:"coverage_key"`
	TargetPriority   Priority         `json:"target_priority"`
	Coverage         CoverageStatus   `json:"coverage"`
	MatchSpecificity int              `json:"match_specificity"`
	EvidenceStrength EvidenceStrength `json:"evidence_strength"`
	Reason           string           `json:"reason"`
}

func PlanEntryCoverage(plan TopicPlan, entry PlanEntry) CoverageStatus {
	byKey := map[string]CoverageRecord{}
	for _, record := range plan.Coverage {
		byKey[record.Key] = record
	}
	worst := CoverageSufficient
	for _, key := range entry.CoverageKeys {
		status := CoverageNotAsked
		if record, ok := byKey[key]; ok {
			status = record.Status
		}
		if coverageRank(status) < coverageRank(worst) {
			worst = status
		}
	}
	return worst
}

func ApplyPublication(plan TopicPlan, event PublicationEvent) (TopicPlan, bool, error) {
	if plan.Validate() != nil || event.SessionID != plan.Scope.SessionID || !validText(event.QuestionID, 256) || event.QuestionIndex <= 0 || !validHash(event.EntryID) || event.OccurredAt.IsZero() {
		return TopicPlan{}, false, ErrInvalid
	}
	if !event.Confirmed {
		return plan, false, ErrNotPublished
	}
	entry, ok := findEntry(plan, event.EntryID)
	if !ok || len(event.CoverageKeys) == 0 {
		return TopicPlan{}, false, ErrInvalid
	}
	keys := map[string]bool{}
	for _, key := range event.CoverageKeys {
		if !contains(entry.CoverageKeys, key) || keys[key] {
			return TopicPlan{}, false, ErrInvalid
		}
		keys[key] = true
	}
	for _, old := range plan.Publications {
		if old.QuestionID == event.QuestionID {
			same := old.QuestionIndex == event.QuestionIndex && old.EntryID == event.EntryID && sameStrings(old.CoverageKeys, sortedUnique(event.CoverageKeys)) && old.OccurredAt.Equal(event.OccurredAt)
			if !same {
				return TopicPlan{}, false, ErrConflict
			}
			return plan, false, nil
		}
		if old.QuestionIndex == event.QuestionIndex {
			return TopicPlan{}, false, ErrConflict
		}
	}
	if event.OccurredAt.Before(plan.UpdatedAt) {
		return TopicPlan{}, false, ErrInvalid
	}
	updated := clonePlan(plan)
	updated.Publications = append(updated.Publications, PublicationRef{QuestionID: event.QuestionID, QuestionIndex: event.QuestionIndex, EntryID: event.EntryID, CoverageKeys: sortedUnique(event.CoverageKeys), OccurredAt: event.OccurredAt})
	updated.Coverage, updated.UpdatedAt = deriveCoverageRecords(updated)
	updated.Revision++
	updated.Normalize()
	if updated.Validate() != nil {
		return TopicPlan{}, false, ErrInvalid
	}
	return updated, true, nil
}

func ApplyEvaluation(plan TopicPlan, event EvaluationEvent) (TopicPlan, bool, error) {
	if plan.Validate() != nil || !validText(event.EvaluationID, 256) || event.OccurredAt.IsZero() || !event.Correctness.Valid() {
		return TopicPlan{}, false, ErrInvalid
	}
	publication, ok := findPublication(plan, event.QuestionID)
	if !ok {
		return TopicPlan{}, false, ErrNoPublication
	}
	for _, old := range plan.Evaluations {
		if old.EvaluationID != event.EvaluationID {
			continue
		}
		same := !event.Failed && old.QuestionID == event.QuestionID && old.Correctness == event.Correctness && sameObservations(old.Observations, event.Observations) && old.OccurredAt.Equal(event.OccurredAt)
		if same {
			return plan, false, nil
		}
		return TopicPlan{}, false, ErrConflict
	}
	if event.Failed {
		if len(event.Observations) != 0 || event.Correctness != CorrectnessNotAssessed {
			return TopicPlan{}, false, ErrInvalid
		}
		return plan, false, nil
	}
	if len(event.Observations) == 0 {
		return TopicPlan{}, false, ErrInvalid
	}
	seen := map[string]bool{}
	for _, observation := range event.Observations {
		if seen[observation.Key] || !contains(publication.CoverageKeys, observation.Key) || !evaluationStatus(observation.Status) {
			return TopicPlan{}, false, ErrInvalid
		}
		seen[observation.Key] = true
	}
	if event.OccurredAt.Before(plan.UpdatedAt) {
		return TopicPlan{}, false, ErrInvalid
	}
	updated := clonePlan(plan)
	updated.Evaluations = append(updated.Evaluations, EvaluationRef{EvaluationID: event.EvaluationID, QuestionID: event.QuestionID, Observations: sortedObservations(event.Observations), Correctness: event.Correctness, OccurredAt: event.OccurredAt})
	updated.Coverage, updated.UpdatedAt = deriveCoverageRecords(updated)
	updated.Revision++
	updated.Normalize()
	if updated.Validate() != nil {
		return TopicPlan{}, false, ErrInvalid
	}
	return updated, true, nil
}

// ValidateTransition proves that next is exactly one valid publication or
// successful evaluation appended to current. Historical events are immutable.
func ValidateTransition(current, next TopicPlan) error {
	if current.Validate() != nil || next.Validate() != nil || PlanDefinitionHash(current) != PlanDefinitionHash(next) || next.Revision != current.Revision+1 || !next.CreatedAt.Equal(current.CreatedAt) {
		return ErrConflict
	}
	if len(next.Publications) < len(current.Publications) || len(next.Evaluations) < len(current.Evaluations) {
		return ErrConflict
	}
	for _, old := range current.Publications {
		found := false
		for _, candidate := range next.Publications {
			found = found || reflect.DeepEqual(old, candidate)
		}
		if !found {
			return ErrConflict
		}
	}
	for _, old := range current.Evaluations {
		found := false
		for _, candidate := range next.Evaluations {
			found = found || reflect.DeepEqual(old, candidate)
		}
		if !found {
			return ErrConflict
		}
	}
	publicationDelta := len(next.Publications) - len(current.Publications)
	evaluationDelta := len(next.Evaluations) - len(current.Evaluations)
	if publicationDelta+evaluationDelta != 1 || publicationDelta < 0 || evaluationDelta < 0 {
		return ErrConflict
	}
	var expected TopicPlan
	var changed bool
	var err error
	if publicationDelta == 1 {
		var event PublicationEvent
		for _, candidate := range next.Publications {
			if !hasPublication(current, candidate.QuestionID) {
				event = PublicationEvent{SessionID: next.Scope.SessionID, QuestionID: candidate.QuestionID, QuestionIndex: candidate.QuestionIndex, EntryID: candidate.EntryID, CoverageKeys: append([]string(nil), candidate.CoverageKeys...), Confirmed: true, OccurredAt: candidate.OccurredAt}
				break
			}
		}
		expected, changed, err = ApplyPublication(current, event)
	} else {
		var event EvaluationEvent
		for _, candidate := range next.Evaluations {
			if !hasEvaluation(current, candidate.EvaluationID) {
				event = EvaluationEvent{EvaluationID: candidate.EvaluationID, QuestionID: candidate.QuestionID, Observations: append([]CoverageObservation(nil), candidate.Observations...), Correctness: candidate.Correctness, OccurredAt: candidate.OccurredAt}
				break
			}
		}
		expected, changed, err = ApplyEvaluation(current, event)
	}
	if err != nil || !changed || expected.PlanHash != next.PlanHash {
		return ErrConflict
	}
	return nil
}

func hasPublication(plan TopicPlan, id string) bool {
	_, ok := findPublication(plan, id)
	return ok
}

func hasEvaluation(plan TopicPlan, id string) bool {
	for _, evaluation := range plan.Evaluations {
		if evaluation.EvaluationID == id {
			return true
		}
	}
	return false
}

func TargetID(name string) string {
	data, _ := json.Marshal([]any{"interview-target-v1", CanonicalTechnology(name)})
	return string(p.HashBytes(data))
}

func EntryID(scope ip.Scope, project, version uint64, topicID string, targets []TargetRef, generalTarget string) string {
	ids := make([]string, 0, len(targets))
	for _, target := range targets {
		ids = append(ids, target.TargetID)
	}
	sort.Strings(ids)
	data, _ := json.Marshal(struct {
		Protocol         string
		Scope            ip.Scope
		Project, Version uint64
		TopicID          string
		TargetIDs        []string
		General          string
	}{"interview-plan-entry-v1", scope, project, version, topicID, ids, NormalizeKey(generalTarget)})
	return string(p.HashBytes(data))
}

func CoverageKey(entryID, targetID, mechanism string) string {
	data, _ := json.Marshal([]any{"interview-coverage-v1", entryID, targetID, NormalizeKey(mechanism)})
	return string(p.HashBytes(data))
}

func NormalizeKey(value string) string { return topic.NormalizeKey(value) }

func NormalizeDisplay(value string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.TrimSpace(value) {
		if unicode.IsControl(r) {
			return ""
		}
		if unicode.IsSpace(r) {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

func validScope(scope ip.Scope) bool {
	return scope.UserID > 0 && scope.ReportID > 0 && validText(scope.SessionID, 128)
}

func validHash(value string) bool { return p.Hash(value).Valid() }

func validText(value string, max int) bool {
	return utf8.ValidString(value) && strings.TrimSpace(value) != "" && len(value) <= max
}

func (s EvidenceStrength) rankValid() bool {
	switch s {
	case EvidenceNone, EvidenceCandidate, EvidenceDocumented, EvidenceObserved:
		return true
	default:
		return false
	}
}

func evaluationStatus(status CoverageStatus) bool {
	return status == CoveragePartial || status == CoverageSufficient || status == CoverageUncertain
}

func coverageRank(status CoverageStatus) int {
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
		return -1
	}
}

func normalizeTargets(values []CompetencyTarget) []CompetencyTarget {
	out := append([]CompetencyTarget(nil), values...)
	for i := range out {
		out[i].Name = NormalizeDisplay(out[i].Name)
		out[i].Kind = out[i].Kind.normalized()
		out[i].Competencies = sortedCompetencies(out[i].Competencies)
	}
	sort.Slice(out, func(i, j int) bool { return NormalizeKey(out[i].Name) < NormalizeKey(out[j].Name) })
	return out
}

func sortedCompetencies(values []topic.Competency) []topic.Competency {
	seen := map[topic.Competency]bool{}
	out := make([]topic.Competency, 0, len(values))
	for _, value := range values {
		if value != "" && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func uniqueKinds(values []topic.SourceKind) []topic.SourceKind {
	seen := map[topic.SourceKind]bool{}
	out := make([]topic.SourceKind, 0, len(values))
	for _, value := range values {
		if value.Valid() && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func sortedUnique(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	sort.Strings(out)
	return out
}

func sortedObservations(values []CoverageObservation) []CoverageObservation {
	out := append([]CoverageObservation(nil), values...)
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sameObservations(a, b []CoverageObservation) bool {
	a = sortedObservations(a)
	b = sortedObservations(b)
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func findEntry(plan TopicPlan, id string) (PlanEntry, bool) {
	for _, entry := range plan.Entries {
		if entry.EntryID == id {
			return entry, true
		}
	}
	return PlanEntry{}, false
}

func findPublication(plan TopicPlan, id string) (PublicationRef, bool) {
	for _, publication := range plan.Publications {
		if publication.QuestionID == id {
			return publication, true
		}
	}
	return PublicationRef{}, false
}

func clonePlan(plan TopicPlan) TopicPlan {
	data, _ := json.Marshal(plan)
	var out TopicPlan
	_ = json.Unmarshal(data, &out)
	return out
}
