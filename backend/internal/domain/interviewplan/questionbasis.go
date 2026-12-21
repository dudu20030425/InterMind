package interviewplan

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
)

const (
	QuestionBasisProfile  = "evidence-first-question-basis-v2"
	QuestionBasisDraft    = "draft"
	QuestionInstructionID = "evidence-first-question-instruction-v1"
	QuestionInputPolicy   = "question-plan-and-bounded-evidence-v2"
	assessmentPointScope  = "opt2-assessment-point-v1"
)

var (
	ErrQuestionBasisInvalid  = errors.New("invalid question basis")
	ErrQuestionBasisConflict = errors.New("question basis identity has different content")
)

type AssessmentPointKind string

const (
	ProjectFact AssessmentPointKind = "project_fact"
	PublicFact  AssessmentPointKind = "public_fact"
	Reasoning   AssessmentPointKind = "reasoning"
	OpenDesign  AssessmentPointKind = "open_design"
)

func (v AssessmentPointKind) Valid() bool {
	switch v {
	case ProjectFact, PublicFact, Reasoning, OpenDesign:
		return true
	default:
		return false
	}
}

type AssessmentPointImportance string

const (
	PointRequired  AssessmentPointImportance = "required"
	PointExtension AssessmentPointImportance = "extension"
)

func (v AssessmentPointImportance) Valid() bool {
	return v == PointRequired || v == PointExtension
}

type EvidenceStatus string

const (
	EvidenceFound        EvidenceStatus = "found"
	EvidencePartial      EvidenceStatus = "partial"
	EvidenceNoMatch      EvidenceStatus = "no_match"
	EvidenceNotRequested EvidenceStatus = "not_requested"
)

func (v EvidenceStatus) Valid() bool {
	switch v {
	case EvidenceFound, EvidencePartial, EvidenceNoMatch, EvidenceNotRequested:
		return true
	default:
		return false
	}
}

type AssessmentSourceMode string

const (
	ProjectEvidence        AssessmentSourceMode = "project_evidence"
	ProjectEvidencePartial AssessmentSourceMode = "project_evidence_partial"
	ProjectEvidenceUnused  AssessmentSourceMode = "project_evidence_unused"
	NeutralNoMatch         AssessmentSourceMode = "neutral_no_match"
	GeneralQuestion        AssessmentSourceMode = "general"
)

func (v AssessmentSourceMode) Valid() bool {
	switch v {
	case ProjectEvidence, ProjectEvidencePartial, ProjectEvidenceUnused, NeutralNoMatch, GeneralQuestion:
		return true
	default:
		return false
	}
}

// AssessmentPoint is an internal evaluation basis. EvidenceRefs contains
// authoritative EvidenceIDs, never model-provided short references.
type AssessmentPoint struct {
	PointID                string                    `json:"point_id"`
	Description            string                    `json:"description"`
	Kind                   AssessmentPointKind       `json:"kind"`
	Importance             AssessmentPointImportance `json:"importance"`
	EvidenceRefs           []string                  `json:"evidence_refs"`
	EvaluationCriteria     string                    `json:"evaluation_criteria"`
	AcceptableAlternatives []string                  `json:"acceptable_alternatives"`
}

// EvidenceRef retains the exact source identity needed to interpret a saved
// question later. It never stores the surrounding source text.
type EvidenceRef struct {
	ModelRef    string           `json:"model_ref"`
	EvidenceID  string           `json:"evidence_id"`
	Roles       []d.EvidenceRole `json:"roles,omitempty"`
	ChunkID     string           `json:"chunk_id,omitempty"`
	VersionID   uint64           `json:"version_id"`
	FileID      uint64           `json:"file_id"`
	Path        string           `json:"path"`
	FileHash    p.Hash           `json:"file_hash"`
	ContentHash p.Hash           `json:"content_hash"`
	StartLine   int              `json:"start_line"`
	EndLine     int              `json:"end_line"`
	StartByte   uint64           `json:"start_byte"`
	EndByte     uint64           `json:"end_byte"`
	SourceKind  topic.SourceKind `json:"source_kind"`
}

func (r EvidenceRef) Validate(versionID uint64) error {
	if !validHash(r.EvidenceID) || r.VersionID != versionID || r.FileID == 0 || !validText(r.ModelRef, 16) ||
		!validText(r.Path, 512) || !r.FileHash.Valid() || !r.ContentHash.Valid() ||
		r.StartLine < 1 || r.EndLine < r.StartLine || r.StartByte >= r.EndByte || !r.SourceKind.Valid() {
		return ErrQuestionBasisInvalid
	}
	if r.ChunkID != "" && !validHash(r.ChunkID) {
		return ErrQuestionBasisInvalid
	}
	if len(r.Roles) > 7 {
		return ErrQuestionBasisInvalid
	}
	seenRoles := map[d.EvidenceRole]bool{}
	for _, role := range r.Roles {
		switch role {
		case d.Definition, d.Implementation, d.Call, d.Condition, d.Exception, d.Configuration, d.Test:
		default:
			return ErrQuestionBasisInvalid
		}
		if seenRoles[role] {
			return ErrQuestionBasisInvalid
		}
		seenRoles[role] = true
	}
	return nil
}

// PublicationBinding is written only after the existing Opt1 confirmation
// contract reaches the confirmed state.
type PublicationBinding struct {
	PublicationID uint64 `json:"publication_id"`
	EventID       string `json:"event_id"`
	QuestionIndex int32  `json:"question_index"`
	QuestionHash  p.Hash `json:"question_hash"`
	QuestionText  string `json:"question_text"`
	CoverageKey   string `json:"coverage_key"`
}

func (b PublicationBinding) Validate(question QuestionBasis) error {
	if b.PublicationID == 0 || !validText(b.EventID, 256) || b.QuestionIndex != question.QuestionIndex ||
		b.QuestionHash != question.QuestionHash || b.QuestionText != question.QuestionText ||
		b.CoverageKey != question.QuestionPlan.CoverageKey {
		return ErrQuestionBasisInvalid
	}
	return nil
}

type GenerationProfile struct {
	Version             string       `json:"version"`
	InstructionVersion  string       `json:"instruction_version"`
	InputPolicy         string       `json:"input_policy"`
	ModelProfile        string       `json:"model_profile"`
	MaxInputBytes       int          `json:"max_input_bytes"`
	InputBytes          int          `json:"input_bytes"`
	OutputBytes         int          `json:"output_bytes"`
	EvidenceTokenizer   d.TokenState `json:"evidence_tokenizer_state"`
	EvidenceTokenCount  int          `json:"evidence_token_count"`
	EvidenceTokenLimit  int          `json:"evidence_token_limit"`
	FullInputTokenizer  d.TokenState `json:"full_input_tokenizer_state"`
	FullInputTokenCount *int         `json:"full_input_token_count"`
	ChatCalls           int          `json:"chat_calls"`
}

func (g GenerationProfile) Validate() error {
	if g.Version != QuestionBasisProfile || g.InstructionVersion != QuestionInstructionID || g.InputPolicy != QuestionInputPolicy ||
		!validText(g.ModelProfile, 255) || g.MaxInputBytes < 1 || g.MaxInputBytes > 256*1024 ||
		g.InputBytes < 1 || g.InputBytes > g.MaxInputBytes || g.OutputBytes < 1 ||
		g.EvidenceTokenCount < 0 || g.EvidenceTokenLimit < 0 ||
		g.ChatCalls < 1 || g.ChatCalls > 2 {
		return ErrQuestionBasisInvalid
	}
	switch g.EvidenceTokenizer {
	case d.TokensUnknown, d.TokensCounted, d.TokensRestricted:
	default:
		return ErrQuestionBasisInvalid
	}
	if g.FullInputTokenizer != d.TokensUnknown || g.FullInputTokenCount != nil {
		return ErrQuestionBasisInvalid
	}
	return nil
}

// QuestionBasis binds one generated draft question to the exact assessment
// basis, evidence snapshot and TopicPlan revision used to generate it.
type QuestionBasis struct {
	Profile           string               `json:"profile"`
	BasisStatus       string               `json:"basis_status"`
	Scope             ip.Scope             `json:"scope"`
	QuestionIndex     int32                `json:"question_index"`
	QuestionText      string               `json:"question_text"`
	QuestionHash      p.Hash               `json:"question_hash"`
	ProjectID         uint64               `json:"project_id"`
	ProjectVersionID  uint64               `json:"project_version_id"`
	SnapshotBuildID   p.Hash               `json:"snapshot_build_id"`
	SnapshotManifest  p.Hash               `json:"snapshot_manifest_hash"`
	TopicPlanRevision uint64               `json:"topic_plan_revision"`
	TopicPlanHash     p.Hash               `json:"topic_plan_hash"`
	QuestionPlan      QuestionPlan         `json:"question_plan"`
	AssessmentPoints  []AssessmentPoint    `json:"assessment_points"`
	EvidenceRefs      []EvidenceRef        `json:"evidence_refs"`
	Generation        GenerationProfile    `json:"generation"`
	Strategy          strategy.Strategy    `json:"strategy,omitempty"`
	SourceIntent      SourceIntent         `json:"source_intent"`
	SourceStatus      EvidenceStatus       `json:"source_status"`
	SourceMode        AssessmentSourceMode `json:"source_mode"`
	FallbackReason    string               `json:"fallback_reason"`
	FallbackCandidate string               `json:"fallback_candidate"`
	Publication       *PublicationBinding  `json:"publication,omitempty"`
	BasisHash         p.Hash               `json:"basis_hash"`
	CreatedAt         time.Time            `json:"created_at"`
}

// QuestionCandidate is the only Stage4.4 output intended for a candidate.
type QuestionCandidate struct {
	QuestionText string `json:"question_text"`
}

func (b QuestionBasis) Candidate() QuestionCandidate {
	return QuestionCandidate{QuestionText: b.QuestionText}
}

// Seal assigns server-owned point identities and the content hash. Callers may
// not supply PointID, BasisHash or CreatedAt as model output.
func (b *QuestionBasis) Seal(now time.Time) error {
	if b == nil || now.IsZero() {
		return ErrQuestionBasisInvalid
	}
	b.QuestionText = strings.TrimSpace(b.QuestionText)
	if !validText(b.QuestionText, 4096) {
		return ErrQuestionBasisInvalid
	}
	hash, err := ip.TextHash(b.QuestionText)
	if err != nil {
		return ErrQuestionBasisInvalid
	}
	b.QuestionHash = p.Hash(hash)
	if b.CreatedAt.IsZero() {
		b.CreatedAt = now.UTC().Truncate(time.Millisecond)
	}
	for i := range b.AssessmentPoints {
		b.AssessmentPoints[i].PointID = assessmentPointID(b.Scope, b.QuestionIndex, b.QuestionHash, b.AssessmentPoints[i])
	}
	b.BasisHash = b.contentHash()
	return b.Validate()
}

func (b QuestionBasis) Validate() error {
	if b.Profile != QuestionBasisProfile || b.BasisStatus != QuestionBasisDraft || !validScope(b.Scope) ||
		b.QuestionIndex < 1 || !validText(b.QuestionText, 4096) || !b.QuestionHash.Valid() ||
		b.ProjectID == 0 || b.ProjectVersionID == 0 || !b.SnapshotBuildID.Valid() || !b.SnapshotManifest.Valid() ||
		b.TopicPlanRevision == 0 || !b.TopicPlanHash.Valid() || !b.SourceIntent.Valid() ||
		!b.SourceStatus.Valid() || !b.SourceMode.Valid() || !validText(b.FallbackReason, 256) && b.FallbackReason != "" ||
		!validText(b.FallbackCandidate, 256) && b.FallbackCandidate != "" || !b.BasisHash.Valid() || b.CreatedAt.IsZero() {
		return ErrQuestionBasisInvalid
	}
	hash, err := ip.TextHash(b.QuestionText)
	if err != nil || p.Hash(hash) != b.QuestionHash {
		return ErrQuestionBasisInvalid
	}
	if b.QuestionPlan.Validate() != nil || b.QuestionPlan.Scope != b.Scope || b.QuestionPlan.ProjectID != b.ProjectID ||
		b.QuestionPlan.ProjectVersionID != b.ProjectVersionID || b.QuestionPlan.SnapshotBuildID != b.SnapshotBuildID ||
		b.QuestionPlan.SnapshotManifest != b.SnapshotManifest || b.QuestionPlan.TopicPlanRevision != b.TopicPlanRevision ||
		b.QuestionPlan.TopicPlanHash != b.TopicPlanHash || b.QuestionPlan.SourceIntent != b.SourceIntent ||
		b.QuestionPlan.Strategy != b.Strategy || b.Generation.Validate() != nil {
		return ErrQuestionBasisInvalid
	}
	if b.SourceIntent == General && (b.SourceStatus != EvidenceNotRequested || b.SourceMode != GeneralQuestion) ||
		b.SourceIntent == ProjectGrounded && (b.SourceMode == GeneralQuestion || b.SourceStatus == EvidenceNotRequested) {
		return ErrQuestionBasisInvalid
	}
	if b.Publication != nil && b.Publication.Validate(b) != nil {
		return ErrQuestionBasisInvalid
	}
	if b.SourceStatus == EvidenceNoMatch && b.SourceMode != NeutralNoMatch ||
		b.SourceStatus == EvidencePartial && b.SourceMode != ProjectEvidencePartial ||
		b.SourceStatus == EvidenceFound && b.SourceMode != ProjectEvidence && b.SourceMode != ProjectEvidenceUnused ||
		b.SourceMode == ProjectEvidenceUnused && (b.SourceStatus != EvidenceFound || len(b.EvidenceRefs) != 0) ||
		b.SourceStatus == EvidenceFound && len(b.EvidenceRefs) == 0 && b.SourceMode == ProjectEvidence ||
		b.SourceMode == NeutralNoMatch && b.SourceStatus != EvidenceNoMatch ||
		(b.SourceStatus == EvidenceNoMatch || b.SourceStatus == EvidenceNotRequested) && len(b.EvidenceRefs) != 0 {
		return ErrQuestionBasisInvalid
	}
	if len(b.AssessmentPoints) == 0 || len(b.AssessmentPoints) > 12 || b.EvidenceRefs == nil || len(b.EvidenceRefs) > 64 {
		return ErrQuestionBasisInvalid
	}

	evidence := make(map[string]EvidenceRef, len(b.EvidenceRefs))
	modelRefs := map[string]bool{}
	for _, ref := range b.EvidenceRefs {
		if ref.Validate(b.ProjectVersionID) != nil || evidence[ref.EvidenceID].EvidenceID != "" || modelRefs[ref.ModelRef] {
			return ErrQuestionBasisInvalid
		}
		evidence[ref.EvidenceID] = ref
		modelRefs[ref.ModelRef] = true
	}
	pointIDs := map[string]bool{}
	required := 0
	referenced := map[string]bool{}
	for _, point := range b.AssessmentPoints {
		if !validHash(point.PointID) || pointIDs[point.PointID] || !validText(point.Description, 1024) ||
			!point.Kind.Valid() || !point.Importance.Valid() || !validText(point.EvaluationCriteria, 2048) ||
			point.EvidenceRefs == nil || point.AcceptableAlternatives == nil ||
			len(point.AcceptableAlternatives) > 6 || len(point.EvidenceRefs) > len(b.EvidenceRefs) {
			return ErrQuestionBasisInvalid
		}
		if point.PointID != assessmentPointID(b.Scope, b.QuestionIndex, b.QuestionHash, point) {
			return ErrQuestionBasisInvalid
		}
		if point.Importance == PointRequired {
			required++
		}
		seen := map[string]bool{}
		for _, id := range point.EvidenceRefs {
			if evidence[id].EvidenceID == "" || seen[id] {
				return ErrQuestionBasisInvalid
			}
			seen[id] = true
			referenced[id] = true
		}
		if point.Kind == ProjectFact && len(point.EvidenceRefs) == 0 ||
			point.Kind == PublicFact && len(point.EvidenceRefs) != 0 ||
			b.SourceIntent == General && len(point.EvidenceRefs) != 0 {
			return ErrQuestionBasisInvalid
		}
		alts := map[string]bool{}
		for _, value := range point.AcceptableAlternatives {
			key := NormalizeKey(value)
			if !validText(value, 512) || alts[key] {
				return ErrQuestionBasisInvalid
			}
			alts[key] = true
		}
		pointIDs[point.PointID] = true
	}
	if required == 0 {
		return ErrQuestionBasisInvalid
	}
	for id := range evidence {
		if !referenced[id] {
			return ErrQuestionBasisInvalid
		}
	}
	if b.contentHash() != b.BasisHash {
		return ErrQuestionBasisInvalid
	}
	return nil
}

func (b *QuestionBasis) BindPublication(now time.Time, binding PublicationBinding) error {
	if b == nil || b.BasisStatus != QuestionBasisDraft {
		return ErrQuestionBasisInvalid
	}
	if b.Publication != nil {
		if *b.Publication != binding {
			return ErrQuestionBasisConflict
		}
		return nil
	}
	b.Publication = &binding
	return b.Seal(now)
}

func (b QuestionBasis) ChecklistBasis() ie.ChecklistBasis {
	out := ie.ChecklistBasis{
		UserID: b.Scope.UserID, ReportID: b.Scope.ReportID, SessionID: b.Scope.SessionID,
		QuestionIndex: b.QuestionIndex, QuestionText: b.QuestionText,
		QuestionHash: string(b.QuestionHash), CoverageKey: b.QuestionPlan.CoverageKey,
		Points: make([]ie.ChecklistPoint, 0, len(b.AssessmentPoints)),
	}
	if b.Publication != nil {
		out.PublicationID = b.Publication.PublicationID
		out.PublicationEventID = b.Publication.EventID
	}
	for _, point := range b.AssessmentPoints {
		out.Points = append(out.Points, ie.ChecklistPoint{
			PointID: point.PointID, Description: point.Description, Kind: string(point.Kind),
			Importance: string(point.Importance), EvaluationCriteria: point.EvaluationCriteria,
			AcceptableAlternatives: append([]string{}, point.AcceptableAlternatives...),
		})
	}
	return out
}

func (b QuestionBasis) contentHash() p.Hash {
	copy := b
	copy.BasisHash = ""
	copy.CreatedAt = time.Time{}
	data, _ := json.Marshal(copy)
	return p.HashBytes(data)
}

func assessmentPointID(scope ip.Scope, index int32, questionHash p.Hash, point AssessmentPoint) string {
	data, _ := json.Marshal(struct {
		Protocol               string
		Scope                  ip.Scope
		QuestionIndex          int32
		QuestionHash           p.Hash
		Description            string
		Kind                   AssessmentPointKind
		Importance             AssessmentPointImportance
		EvidenceRefs           []string
		EvaluationCriteria     string
		AcceptableAlternatives []string
	}{
		assessmentPointScope, scope, index, questionHash, point.Description, point.Kind, point.Importance,
		point.EvidenceRefs, point.EvaluationCriteria, point.AcceptableAlternatives,
	})
	return string(p.HashBytes(data))
}
