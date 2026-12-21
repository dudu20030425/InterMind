package questionplan

import (
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"

	d "ai-eino-interview-agent/internal/domain/coderag"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
	rag "ai-eino-interview-agent/internal/service/coderag"
)

type ModelEvidence struct {
	RefID      string           `json:"ref_id"`
	EvidenceID string           `json:"evidence_id"`
	Path       string           `json:"path"`
	StartLine  int              `json:"start_line"`
	EndLine    int              `json:"end_line"`
	StartByte  uint64           `json:"start_byte"`
	EndByte    uint64           `json:"end_byte"`
	Source     string           `json:"source"`
	Roles      []d.EvidenceRole `json:"roles"`
	SourceKind topic.SourceKind `json:"source_kind"`
}

type ModelEvidenceTarget struct {
	QualifiedName  string                      `json:"qualified_name"`
	File           string                      `json:"file,omitempty"`
	SymbolID       uint64                      `json:"symbol_id"`
	State          string                      `json:"state"`
	EvidenceRefIDs []string                    `json:"evidence_ref_ids"`
	ByRoleRefIDs   map[d.EvidenceRole][]string `json:"by_role_ref_ids,omitempty"`
}

// ModelEvidenceContext is the only retrieval-derived content intended for
// Stage4.4. The complete EvidenceResult remains in Result.Retrieval.
type ModelEvidenceContext struct {
	QueryID       string                `json:"query_id"`
	Objective     string                `json:"objective"`
	Evidence      []ModelEvidence       `json:"evidence"`
	RequiredRoles []d.EvidenceRole      `json:"required_roles"`
	MissingRoles  []d.EvidenceRole      `json:"missing_roles"`
	Gaps          []string              `json:"gaps"`
	Targets       []ModelEvidenceTarget `json:"targets,omitempty"`
}

type EvidenceView struct {
	Context               ModelEvidenceContext `json:"context"`
	RetrievedSourceBytes  int                  `json:"retrieved_source_bytes"`
	ModelSourceBytes      int                  `json:"model_source_bytes"`
	FullPayloadBytes      int                  `json:"full_payload_bytes"`
	ModelContextBytes     int                  `json:"model_context_bytes"`
	Tokenizer             d.TokenState         `json:"tokenizer_state"`
	TokenLimit            int                  `json:"token_limit"`
	TokenCount            int                  `json:"token_count"`
	BudgetDroppedEvidence bool                 `json:"budget_dropped_evidence"`
}

func BuildEvidenceView(question plan.QuestionPlan, result rag.EvidenceResult, maxBytes int) (EvidenceView, error) {
	if question.Validate() != nil || maxBytes < 1 {
		return EvidenceView{}, ErrInvalid
	}
	payload, err := json.Marshal(result.EvidencePayload)
	if err != nil {
		return EvidenceView{}, d.ErrExecution
	}
	view := EvidenceView{
		FullPayloadBytes:     len(payload),
		RetrievedSourceBytes: result.Metrics.SourceBytes,
		ModelSourceBytes:     result.Metrics.SourceBytes,
		Tokenizer:            result.Tokens.State,
		TokenLimit:           result.Tokens.Limit,
		TokenCount:           result.Tokens.Count,
		Context: ModelEvidenceContext{
			QueryID: result.QueryID, Objective: question.Objective,
			RequiredRoles: append([]d.EvidenceRole(nil), question.RequiredEvidence...),
			MissingRoles:  append([]d.EvidenceRole(nil), result.Coverage.MissingRoles...),
			Gaps:          append([]string(nil), result.Coverage.Gaps...),
		},
	}
	refs := make(map[string]string, len(result.Evidence))
	for i, evidence := range result.Evidence {
		refID := fmtRefID(i)
		refs[evidence.EvidenceID] = refID
		view.Context.Evidence = append(view.Context.Evidence, ModelEvidence{
			RefID:      refID,
			EvidenceID: evidence.EvidenceID,
			Path:       evidence.Location.Path,
			StartLine:  evidence.Location.StartLine,
			EndLine:    evidence.Location.EndLine,
			StartByte:  evidence.Location.StartByte,
			EndByte:    evidence.Location.EndByte,
			Source:     evidence.Source,
			Roles:      evidenceRoles(evidence.EvidenceID, result.Coverage.ByRole),
			SourceKind: sourceKind(evidence.Location.Path),
		})
	}
	refreshCoverage(&view.Context, result.Coverage, refs, false)
	for len(view.Context.Evidence) >= 0 {
		encoded, marshalErr := json.Marshal(view.Context)
		if marshalErr != nil {
			return EvidenceView{}, d.ErrExecution
		}
		view.ModelContextBytes = len(encoded)
		if len(encoded) <= maxBytes {
			return view, nil
		}
		if len(view.Context.Evidence) == 0 {
			return EvidenceView{}, ErrEvidenceViewBudget
		}
		view.Context.Evidence = view.Context.Evidence[:len(view.Context.Evidence)-1]
		view.BudgetDroppedEvidence = true
		view.ModelSourceBytes = sourceBytes(view.Context.Evidence)
		refreshCoverage(&view.Context, result.Coverage, refs, true)
	}
	return EvidenceView{}, ErrEvidenceViewBudget
}

func fmtRefID(index int) string {
	return fmt.Sprintf("E%d", index+1)
}

func evidenceRoles(evidenceID string, byRole map[d.EvidenceRole][]string) []d.EvidenceRole {
	roles := []d.EvidenceRole{}
	for _, role := range roleOrder() {
		if slices.Contains(byRole[role], evidenceID) {
			roles = append(roles, role)
		}
	}
	return roles
}

func missingRoles(required []d.EvidenceRole, byRole map[d.EvidenceRole][]string, kept map[string]bool) []d.EvidenceRole {
	missing := []d.EvidenceRole{}
	for _, role := range required {
		if !slices.ContainsFunc(byRole[role], func(id string) bool { return kept[id] }) {
			missing = append(missing, role)
		}
	}
	return missing
}

func refreshCoverage(context *ModelEvidenceContext, coverage d.EvidenceCoverage, refs map[string]string, dropped bool) {
	kept := make(map[string]bool, len(context.Evidence))
	for _, evidence := range context.Evidence {
		kept[evidence.EvidenceID] = true
	}
	context.MissingRoles = missingRoles(context.RequiredRoles, coverage.ByRole, kept)
	context.Targets = evidenceTargets(coverage.Targets, refs, kept, dropped)

	gaps := []string{}
	for _, gap := range coverage.Gaps {
		if gap != "required_roles" && gap != "explicit_targets" && gap != "model_evidence_budget" {
			gaps = append(gaps, gap)
		}
	}
	if len(context.MissingRoles) > 0 {
		gaps = append(gaps, "required_roles")
	}
	if slices.ContainsFunc(context.Targets, func(target ModelEvidenceTarget) bool {
		return target.State != "covered"
	}) {
		gaps = append(gaps, "explicit_targets")
	}
	if dropped {
		gaps = append(gaps, "model_evidence_budget")
	}
	context.Gaps = gaps
}

func evidenceTargets(values []d.EvidenceTarget, refs map[string]string, kept map[string]bool, dropped bool) []ModelEvidenceTarget {
	out := []ModelEvidenceTarget{}
	for _, target := range values {
		name := target.Hint.QualifiedName
		if name == "" {
			name = target.Hint.ShortName
		}
		refSet := map[string]bool{}
		potential := len(target.EvidenceIDs) > 0
		for _, evidenceID := range target.EvidenceIDs {
			if ref := refs[evidenceID]; ref != "" {
				potential = true
				if kept[evidenceID] {
					refSet[ref] = true
				}
			}
		}
		byRole := map[d.EvidenceRole][]string{}
		for _, role := range roleOrder() {
			for _, evidenceID := range target.ByRole[role] {
				ref := refs[evidenceID]
				if ref == "" {
					continue
				}
				potential = true
				if kept[evidenceID] {
					refSet[ref] = true
					byRole[role] = append(byRole[role], ref)
				}
			}
			if len(byRole[role]) > 0 {
				sort.Strings(byRole[role])
			}
		}
		refIDs := make([]string, 0, len(refSet))
		for ref := range refSet {
			refIDs = append(refIDs, ref)
		}
		sort.Strings(refIDs)
		state := target.State
		if len(refIDs) == 0 {
			switch {
			case dropped && potential:
				state = "missing_after_budget"
			case state == "" || state == "covered":
				state = "uncovered"
			}
		}
		out = append(out, ModelEvidenceTarget{
			QualifiedName: name, File: target.Hint.File, SymbolID: target.SymbolID,
			State: state, EvidenceRefIDs: refIDs, ByRoleRefIDs: byRole,
		})
	}
	return out
}

func roleOrder() []d.EvidenceRole {
	return []d.EvidenceRole{d.Definition, d.Implementation, d.Call, d.Condition, d.Exception, d.Configuration, d.Test}
}

func sourceBytes(evidence []ModelEvidence) int {
	total := 0
	for _, item := range evidence {
		total += len(item.Source)
	}
	return total
}

// sourceKind reuses the projecttopic classifier. Language is inferred only to
// let that existing classifier recognize configuration extensions.
func sourceKind(filePath string) topic.SourceKind {
	_, kind := topic.ClassifySource(p.ProjectFile{Path: filePath, Language: languageForPath(filePath)})
	return kind
}

// ClassifySourceKind exposes the exact classifier used to build ModelEvidence.
func ClassifySourceKind(filePath string) topic.SourceKind {
	return sourceKind(filePath)
}

func languageForPath(value string) string {
	switch strings.ToLower(path.Ext(value)) {
	case ".yaml", ".yml":
		return "yaml"
	case ".toml":
		return "toml"
	case ".json":
		return "json"
	case ".xml":
		return "xml"
	case ".ini":
		return "ini"
	case ".conf":
		return "config"
	case ".properties":
		return "properties"
	case ".go":
		return "go"
	default:
		return ""
	}
}
