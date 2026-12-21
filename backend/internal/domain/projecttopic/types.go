// Package projecttopic defines the versioned technical-topic contract. Source
// identity is supplied by Go; model output never owns project or version IDs.
package projecttopic

import (
	"encoding/json"
	"errors"
	"path"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	p "ai-eino-interview-agent/internal/domain/project"
)

var ErrInvalid = errors.New("invalid project topic")

const (
	TopicProtocol          = "project-topic-v1"
	NavigationProtocol     = "project-topic-navigation-v1"
	DefaultInstructionID   = "project-topic-instruction-v1"
	DefaultInputPolicy     = "bounded-source-and-structure-v1"
	MaxTopicsPerGeneration = 24
)

type SourceStatus string

const (
	SourceObserved   SourceStatus = "observed"
	SourceDocumented SourceStatus = "documented"
	SourceCandidate  SourceStatus = "candidate"
)

func (s SourceStatus) Valid() bool {
	switch s {
	case SourceObserved, SourceDocumented, SourceCandidate:
		return true
	default:
		return false
	}
}

func StrongestStatus(values ...SourceStatus) SourceStatus {
	rank := func(s SourceStatus) int {
		switch s {
		case SourceObserved:
			return 3
		case SourceDocumented:
			return 2
		case SourceCandidate:
			return 1
		default:
			return 0
		}
	}
	strongest := SourceCandidate
	for _, value := range values {
		if rank(value) > rank(strongest) {
			strongest = value
		}
	}
	return strongest
}

type SourceKind string

const (
	SourceFile    SourceKind = "source"
	Documentation SourceKind = "documentation"
	Dependency    SourceKind = "dependency"
	Configuration SourceKind = "configuration"
)

func (s SourceKind) Valid() bool {
	switch s {
	case SourceFile, Documentation, Dependency, Configuration:
		return true
	default:
		return false
	}
}

type Competency string

const (
	Knowledge           Competency = "knowledge"
	CompetencyMechanism Competency = "mechanism_application"
	Business            Competency = "business_understanding"
	SystemsEngineering  Competency = "systems_engineering"
	ProblemSolving      Competency = "problem_solving"
	Communication       Competency = "technical_expression"
)

func (c Competency) Valid() bool {
	switch c {
	case Knowledge, CompetencyMechanism, Business, SystemsEngineering, ProblemSolving, Communication:
		return true
	default:
		return false
	}
}

type QuestionIntent string

const (
	IntentMechanism    QuestionIntent = "mechanism"
	IntentTradeoff     QuestionIntent = "selection_tradeoff"
	IntentSystemDesign QuestionIntent = "system_design"
	IntentReliability  QuestionIntent = "reliability_boundary"
	IntentTransfer     QuestionIntent = "scenario_transfer"
	IntentPerformance  QuestionIntent = "performance_validation"
)

func (i QuestionIntent) Valid() bool {
	switch i {
	case IntentMechanism, IntentTradeoff, IntentSystemDesign, IntentReliability, IntentTransfer, IntentPerformance:
		return true
	default:
		return false
	}
}

type CognitiveDepth string

const (
	DepthRemember   CognitiveDepth = "remember"
	DepthUnderstand CognitiveDepth = "understand"
	DepthApply      CognitiveDepth = "apply"
	DepthAnalyze    CognitiveDepth = "analyze"
	DepthEvaluate   CognitiveDepth = "evaluate"
	DepthDesign     CognitiveDepth = "design"
)

func (d CognitiveDepth) Valid() bool {
	switch d {
	case DepthRemember, DepthUnderstand, DepthApply, DepthAnalyze, DepthEvaluate, DepthDesign:
		return true
	default:
		return false
	}
}

type Importance string

const (
	Important Importance = "high"
	Normal    Importance = "normal"
)

func (i Importance) Valid() bool { return i == Important || i == Normal }

type GenerationStatus string

const (
	GenerationReady     GenerationStatus = "ready"
	GenerationReused    GenerationStatus = "reused"
	GenerationFailed    GenerationStatus = "failed"
	GenerationCancelled GenerationStatus = "cancelled"
)

type Profile struct {
	Version            string `json:"version"`
	InstructionVersion string `json:"instruction_version"`
	ModelProfile       string `json:"model_profile"`
	InputPolicy        string `json:"input_policy"`
}

func DefaultProfile(modelProfile string) Profile {
	return Profile{Version: "project-topic-profile-v1", InstructionVersion: DefaultInstructionID, ModelProfile: modelProfile, InputPolicy: DefaultInputPolicy}
}

func (profile Profile) Validate() error {
	if !bounded(profile.Version, 128) || !bounded(profile.InstructionVersion, 128) || !bounded(profile.ModelProfile, 255) || !bounded(profile.InputPolicy, 128) {
		return ErrInvalid
	}
	return nil
}

func (profile Profile) ID() string {
	if profile.Validate() != nil {
		return ""
	}
	data, _ := json.Marshal(struct {
		Protocol string
		Profile  Profile
	}{TopicProtocol, profile})
	return string(p.HashBytes(data))
}

type SourceRef struct {
	EvidenceID    string           `json:"evidence_id"`
	ChunkID       string           `json:"chunk_id,omitempty"`
	Status        SourceStatus     `json:"status"`
	Kind          SourceKind       `json:"kind"`
	Location      p.SourceLocation `json:"location"`
	SymbolID      uint64           `json:"symbol_id,omitempty"`
	QualifiedName string           `json:"qualified_name,omitempty"`
}

func (r SourceRef) Validate(scope p.Scope) error {
	if !p.Hash(r.EvidenceID).Valid() || !p.Hash(r.ChunkID).Valid() || !r.Status.Valid() || !r.Kind.Valid() || r.Location.VersionID != scope.VersionID || r.Location.FileID == 0 || r.Location.Path == "" || !r.Location.FileHash.Valid() || !r.Location.ContentHash.Valid() || r.Location.ByteSpan.StartByte >= r.Location.ByteSpan.EndByte || r.Location.StartLine < 1 || r.Location.EndLine < r.Location.StartLine {
		return ErrInvalid
	}
	return nil
}

type Mechanism struct {
	Name         string       `json:"name"`
	SourceStatus SourceStatus `json:"source_status"`
	EvidenceIDs  []string     `json:"evidence_ids"`
}

type ProjectTopic struct {
	TopicID          string           `json:"topic_id"`
	ProjectID        uint64           `json:"project_id"`
	ProjectVersionID uint64           `json:"project_version_id"`
	TopicProfile     string           `json:"topic_profile"`
	Name             string           `json:"name"`
	Aliases          []string         `json:"aliases"`
	BusinessScenario string           `json:"business_scenario"`
	Mechanisms       []Mechanism      `json:"mechanisms"`
	TechnicalTags    []string         `json:"technical_tags"`
	Competencies     []Competency     `json:"competencies"`
	QuestionIntents  []QuestionIntent `json:"question_intents"`
	CognitiveDepths  []CognitiveDepth `json:"cognitive_depths"`
	Importance       Importance       `json:"importance"`
	SourceStatus     SourceStatus     `json:"source_status"`
	EvidenceRefs     []SourceRef      `json:"evidence_refs"`
}

func (t ProjectTopic) Validate(scope p.Scope, profile Profile) error {
	if profile.Validate() != nil || !scope.Valid() || t.ProjectID != scope.ProjectID || t.ProjectVersionID != scope.VersionID || t.TopicProfile != profile.ID() || !p.Hash(t.TopicID).Valid() || !bounded(t.Name, 255) || !bounded(t.BusinessScenario, 4096) || !t.Importance.Valid() || !t.SourceStatus.Valid() || len(t.Mechanisms) == 0 || len(t.Mechanisms) > 8 || len(t.Aliases) > 8 || len(t.TechnicalTags) == 0 || len(t.TechnicalTags) > 16 || len(t.Competencies) == 0 || len(t.Competencies) > 6 || len(t.QuestionIntents) == 0 || len(t.QuestionIntents) > 6 || len(t.CognitiveDepths) == 0 || len(t.CognitiveDepths) > 6 || len(t.EvidenceRefs) == 0 || len(t.EvidenceRefs) > 32 {
		return ErrInvalid
	}
	if err := uniqueText(t.Aliases, 8, 255); err != nil {
		return err
	}
	if err := uniqueText(t.TechnicalTags, 16, 64); err != nil {
		return err
	}
	sourceByID := map[string]SourceStatus{}
	for _, ref := range t.EvidenceRefs {
		if err := ref.Validate(scope); err != nil || sourceByID[ref.EvidenceID] != "" {
			return ErrInvalid
		}
		sourceByID[ref.EvidenceID] = ref.Status
	}
	mechanismNames := map[string]bool{}
	allStatuses := []SourceStatus{}
	for _, mechanism := range t.Mechanisms {
		key := NormalizeKey(mechanism.Name)
		if key == "" || mechanismNames[key] || len(mechanism.EvidenceIDs) == 0 {
			return ErrInvalid
		}
		mechanismNames[key] = true
		statuses := []SourceStatus{}
		seen := map[string]bool{}
		for _, id := range mechanism.EvidenceIDs {
			status, ok := sourceByID[id]
			if !ok || seen[id] {
				return ErrInvalid
			}
			seen[id] = true
			statuses = append(statuses, status)
		}
		status := StrongestStatus(statuses...)
		if mechanism.SourceStatus != status {
			return ErrInvalid
		}
		allStatuses = append(allStatuses, status)
	}
	if t.SourceStatus != StrongestStatus(allStatuses...) {
		return ErrInvalid
	}
	seenCompetency := map[Competency]bool{}
	for _, value := range t.Competencies {
		if !value.Valid() || seenCompetency[value] {
			return ErrInvalid
		}
		seenCompetency[value] = true
	}
	seenIntent := map[QuestionIntent]bool{}
	for _, value := range t.QuestionIntents {
		if !value.Valid() || seenIntent[value] {
			return ErrInvalid
		}
		seenIntent[value] = true
	}
	seenDepth := map[CognitiveDepth]bool{}
	for _, value := range t.CognitiveDepths {
		if !value.Valid() || seenDepth[value] {
			return ErrInvalid
		}
		seenDepth[value] = true
	}
	if t.TopicID != TopicID(scope, profile, t.Name, t.Mechanisms) {
		return ErrInvalid
	}
	return nil
}

type InputStats struct {
	OriginalFiles        int    `json:"original_files"`
	OriginalSymbols      int    `json:"original_symbols"`
	OriginalOccurrences  int    `json:"original_occurrences"`
	OriginalChunks       int    `json:"original_chunks"`
	OriginalSourceBytes  uint64 `json:"original_source_bytes"`
	CandidateFiles       int    `json:"candidate_files"`
	CandidateModules     int    `json:"candidate_modules"`
	CandidateSymbols     int    `json:"candidate_symbols"`
	RelationCandidates   int    `json:"relation_candidates"`
	DependencyCandidates int    `json:"dependency_candidates"`
	RepresentativeRefs   int    `json:"representative_refs"`
	ExcludedCandidates   int    `json:"excluded_candidates"`
	StructureBytes       int    `json:"structure_bytes"`
	SourceBytes          int    `json:"source_bytes"`
	MessageBytes         int    `json:"message_bytes"`
	TokenState           string `json:"token_state"`
	TokenCount           int    `json:"token_count"`
}

type TopicSet struct {
	Scope       p.Scope          `json:"scope"`
	Profile     Profile          `json:"profile"`
	Status      GenerationStatus `json:"status"`
	Topics      []ProjectTopic   `json:"topics"`
	TopicsHash  p.Hash           `json:"topics_hash"`
	GeneratedAt time.Time        `json:"generated_at"`
	ModelCalls  int              `json:"model_calls"`
	Input       InputStats       `json:"input"`
}

func (s *TopicSet) Normalize() {
	if s == nil {
		return
	}
	for i := range s.Topics {
		_ = NormalizeProjectTopic(&s.Topics[i], s.Scope, s.Profile)
	}
	sort.Slice(s.Topics, func(i, j int) bool { return s.Topics[i].TopicID < s.Topics[j].TopicID })
}

func (s *TopicSet) Validate() error {
	if s == nil || !s.Scope.Valid() || s.Profile.Validate() != nil || s.Status != GenerationReady || len(s.Topics) > MaxTopicsPerGeneration || s.ModelCalls < 0 || s.TopicsHash != TopicsHash(s.Topics) {
		return ErrInvalid
	}
	for _, topic := range s.Topics {
		if topic.Validate(s.Scope, s.Profile) != nil {
			return ErrInvalid
		}
	}
	return nil
}

func TopicID(scope p.Scope, profile Profile, name string, mechanisms []Mechanism) string {
	names := make([]string, 0, len(mechanisms))
	for _, mechanism := range mechanisms {
		if value := NormalizeKey(mechanism.Name); value != "" {
			names = append(names, value)
		}
	}
	sort.Strings(names)
	data, _ := json.Marshal(struct {
		Protocol   string
		Scope      p.Scope
		Profile    string
		Name       string
		Mechanisms []string
	}{TopicProtocol, scope, profile.ID(), NormalizeKey(name), names})
	return string(p.HashBytes(data))
}

func TopicsHash(topics []ProjectTopic) p.Hash {
	data, _ := json.Marshal(topics)
	return p.HashBytes(data)
}

type CandidateKind string

const (
	CandidateModule        CandidateKind = "module"
	CandidateFile          CandidateKind = "file"
	CandidateEntryPoint    CandidateKind = "entry_point"
	CandidateType          CandidateKind = "type"
	CandidateFunction      CandidateKind = "function"
	CandidateInterface     CandidateKind = "interface"
	CandidateDependency    CandidateKind = "dependency"
	CandidateDocumentation CandidateKind = "documentation"
	CandidateException     CandidateKind = "exception"
	CandidateRelation      CandidateKind = "relation"
)

type Candidate struct {
	CandidateID   string        `json:"candidate_id"`
	Kind          CandidateKind `json:"kind"`
	Module        string        `json:"module"`
	Path          string        `json:"path,omitempty"`
	QualifiedName string        `json:"qualified_name,omitempty"`
	Signature     string        `json:"signature,omitempty"`
	Declaration   string        `json:"declaration,omitempty"`
	Relation      string        `json:"relation,omitempty"`
	ReferenceIDs  []string      `json:"reference_ids"`
}

type NavigationReference struct {
	RefID string `json:"ref_id"`
	SourceRef
	Content string `json:"content"`
}

type ProjectStats struct {
	Files, Symbols, Occurrences, Chunks int
	SourceBytes                         uint64
}

type Navigation struct {
	Scope              p.Scope
	Build              p.IndexBuild
	Original           ProjectStats
	Candidates         []Candidate
	References         []NavigationReference
	StructureBytes     int
	ExcludedCandidates int
}

func (n Navigation) InputStats() InputStats {
	out := InputStats{OriginalFiles: n.Original.Files, OriginalSymbols: n.Original.Symbols, OriginalOccurrences: n.Original.Occurrences, OriginalChunks: n.Original.Chunks, OriginalSourceBytes: n.Original.SourceBytes, ExcludedCandidates: n.ExcludedCandidates, StructureBytes: n.StructureBytes, RepresentativeRefs: len(n.References), TokenState: "UNKNOWN"}
	modules := map[string]bool{}
	for _, candidate := range n.Candidates {
		if candidate.Module != "" {
			modules[candidate.Module] = true
		}
		switch candidate.Kind {
		case CandidateFile:
			out.CandidateFiles++
		case CandidateDependency:
			out.DependencyCandidates++
		case CandidateRelation:
			out.RelationCandidates++
		case CandidateEntryPoint, CandidateType, CandidateFunction, CandidateInterface, CandidateException:
			out.CandidateSymbols++
		}
	}
	out.CandidateModules = len(modules)
	for _, ref := range n.References {
		out.SourceBytes += len(ref.Content)
	}
	return out
}

// NormalizeKey is the shared case-and-whitespace identity rule for topic names,
// mechanisms, aliases and technical tags.
func NormalizeKey(value string) string {
	value = strings.TrimSpace(strings.ToLower(value))
	var b strings.Builder
	space := false
	for _, r := range value {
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

func NormalizeProjectTopic(value *ProjectTopic, scope p.Scope, profile Profile) error {
	if value == nil || profile.Validate() != nil || !scope.Valid() {
		return ErrInvalid
	}
	value.Name = normalizeDisplay(value.Name)
	value.BusinessScenario = strings.TrimSpace(value.BusinessScenario)
	value.Aliases = uniqueDisplayValues(value.Aliases)
	value.TechnicalTags = uniqueDisplayValues(value.TechnicalTags)
	value.Competencies = uniqueCompetencies(value.Competencies)
	value.QuestionIntents = uniqueIntents(value.QuestionIntents)
	value.CognitiveDepths = uniqueDepths(value.CognitiveDepths)

	refs := map[string]SourceRef{}
	for _, ref := range value.EvidenceRefs {
		if existing, ok := refs[ref.EvidenceID]; ok {
			if existing.Status != ref.Status || existing.Kind != ref.Kind || existing.ChunkID != ref.ChunkID || existing.Location != ref.Location {
				return ErrInvalid
			}
			continue
		}
		refs[ref.EvidenceID] = ref
	}
	value.EvidenceRefs = value.EvidenceRefs[:0]
	for _, ref := range refs {
		value.EvidenceRefs = append(value.EvidenceRefs, ref)
	}
	sort.Slice(value.EvidenceRefs, func(i, j int) bool { return value.EvidenceRefs[i].EvidenceID < value.EvidenceRefs[j].EvidenceID })

	merged := []Mechanism{}
	byKey := map[string]int{}
	for _, mechanism := range value.Mechanisms {
		mechanism.Name = normalizeDisplay(mechanism.Name)
		key := NormalizeKey(mechanism.Name)
		if key == "" {
			continue
		}
		if i, ok := byKey[key]; ok {
			merged[i].EvidenceIDs = append(merged[i].EvidenceIDs, mechanism.EvidenceIDs...)
			continue
		}
		byKey[key] = len(merged)
		merged = append(merged, mechanism)
	}
	for i := range merged {
		merged[i].EvidenceIDs = sortedUnique(merged[i].EvidenceIDs)
		statuses := make([]SourceStatus, 0, len(merged[i].EvidenceIDs))
		for _, id := range merged[i].EvidenceIDs {
			if ref, ok := refs[id]; ok {
				statuses = append(statuses, ref.Status)
			}
		}
		merged[i].SourceStatus = StrongestStatus(statuses...)
	}
	sort.Slice(merged, func(i, j int) bool { return NormalizeKey(merged[i].Name) < NormalizeKey(merged[j].Name) })
	value.Mechanisms = merged
	statuses := make([]SourceStatus, 0, len(merged))
	for _, mechanism := range merged {
		statuses = append(statuses, mechanism.SourceStatus)
	}
	value.SourceStatus = StrongestStatus(statuses...)
	value.TopicID = TopicID(scope, profile, value.Name, value.Mechanisms)
	return nil
}

// ClassifySource is the single trusted source-kind/status classifier used by
// navigation and save-time validation.
func ClassifySource(file p.ProjectFile) (SourceStatus, SourceKind) {
	base := strings.ToLower(path.Base(file.Path))
	switch base {
	case "go.mod", "go.sum", "package.json", "package-lock.json", "requirements.txt", "pom.xml", "cargo.toml", "cargo.lock":
		return SourceCandidate, Dependency
	}
	if base == "readme" || strings.HasPrefix(base, "readme.") {
		return SourceDocumented, Documentation
	}
	ext := strings.ToLower(path.Ext(file.Path))
	switch ext {
	case ".md", ".markdown", ".rst", ".txt", ".adoc":
		return SourceDocumented, Documentation
	}
	switch strings.ToLower(file.Language) {
	case "yaml", "toml", "json", "xml", "ini", "config", "conf", "properties":
		return SourceObserved, Configuration
	case "go", "python", "java", "javascript", "typescript", "c", "cpp", "csharp", "rust", "ruby", "php", "kotlin", "swift", "sql", "shell", "powershell", "batch", "protobuf", "vue", "svelte", "html", "css", "scss":
		return SourceObserved, SourceFile
	case "markdown":
		return SourceDocumented, Documentation
	case "text":
		return SourceDocumented, Documentation
	default:
		return SourceCandidate, SourceFile
	}
}

func normalizeDisplay(value string) string {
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

func bounded(value string, max int) bool {
	return utf8.ValidString(value) && strings.TrimSpace(value) != "" && len(value) <= max
}

func uniqueText(values []string, maxItems, maxBytes int) error {
	if len(values) > maxItems {
		return ErrInvalid
	}
	seen := map[string]bool{}
	for _, value := range values {
		key := NormalizeKey(value)
		if key == "" || len(value) > maxBytes || seen[key] {
			return ErrInvalid
		}
		seen[key] = true
	}
	return nil
}

func sortedUnique(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		key := NormalizeKey(value)
		if value == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func uniqueDisplayValues(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = normalizeDisplay(value)
		key := NormalizeKey(value)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, value)
	}
	sort.Slice(out, func(i, j int) bool { return NormalizeKey(out[i]) < NormalizeKey(out[j]) })
	return out
}

func uniqueCompetencies(values []Competency) []Competency {
	seen := map[Competency]bool{}
	out := make([]Competency, 0, len(values))
	for _, value := range values {
		if value != "" && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func uniqueIntents(values []QuestionIntent) []QuestionIntent {
	seen := map[QuestionIntent]bool{}
	out := make([]QuestionIntent, 0, len(values))
	for _, value := range values {
		if value != "" && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func uniqueDepths(values []CognitiveDepth) []CognitiveDepth {
	seen := map[CognitiveDepth]bool{}
	out := make([]CognitiveDepth, 0, len(values))
	for _, value := range values {
		if value != "" && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
