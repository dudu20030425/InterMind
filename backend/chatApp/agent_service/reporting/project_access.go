package reporting

import (
	"context"
	"encoding/json"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/internal/model"
)

const (
	ProjectSourceAvailable   = "available"
	ProjectSourceUnavailable = "unavailable"
	projectSourceHiddenText  = "项目源码当前不可访问；系统生成的项目问题、纠正和分析已隐藏。"
)

// ProjectAccessFunc answers only the current owner/project-version/build
// authorization question. A false result applies the conservative source
// redaction view; fixed facts and public evidence remain readable.
type ProjectAccessFunc func(context.Context, uint, fv.TrustedProjectBinding) bool

func (s *Service) SetProjectAccess(access ProjectAccessFunc) {
	if s != nil {
		s.projectAccess = access
	}
}

func (s *Service) sanitizeSummary(ctx context.Context, user uint, doc *model.InterviewEvaluation) error {
	if s == nil || doc == nil || len(doc.Dimensions) == 0 || doc.Dimensions[0] == nil ||
		len(doc.Dimensions[0].Optimization01) == 0 {
		return nil
	}
	raw, changed, unavailable, err := s.sanitizeMetadata(ctx, user, doc.Dimensions[0].Optimization01)
	if err != nil {
		return err
	}
	if changed {
		doc.Dimensions[0].Optimization01 = raw
	}
	if unavailable {
		doc.Comment = projectSourceHiddenText
		for _, dimension := range doc.Dimensions {
			if dimension != nil {
				dimension.Evaluation = projectSourceHiddenText
			}
		}
	}
	return nil
}

func (s *Service) sanitizeAnswers(ctx context.Context, user uint, doc *model.AnswerReport) error {
	if s == nil || doc == nil || len(doc.Records) == 0 || doc.Records[0] == nil ||
		len(doc.Records[0].Optimization01) == 0 {
		return nil
	}
	raw, changed, unavailable, err := s.sanitizeMetadata(ctx, user, doc.Records[0].Optimization01)
	if err != nil {
		return err
	}
	if changed {
		doc.Records[0].Optimization01 = raw
	}
	if unavailable {
		for _, record := range doc.Records {
			if record == nil {
				continue
			}
			record.Content = projectSourceHiddenText
			for _, message := range record.Message {
				if message != nil {
					message.Question = projectSourceHiddenText
				}
			}
			if record.Comment != nil {
				record.Comment.KeyPoints = projectSourceHiddenText
				record.Comment.Strengths = projectSourceHiddenText
				record.Comment.Weaknesses = projectSourceHiddenText
				record.Comment.Suggestion = projectSourceHiddenText
				record.Comment.KnowPoints = projectSourceHiddenText
				record.Comment.Thinking = projectSourceHiddenText
				record.Comment.Reference = projectSourceHiddenText
			}
		}
	}
	return nil
}

func (s *Service) sanitizeMetadata(
	ctx context.Context,
	user uint,
	raw json.RawMessage,
) (json.RawMessage, bool, bool, error) {
	var metadata hybridMetadata
	if err := json.Unmarshal(raw, &metadata); err != nil {
		return nil, false, false, ErrInvalid
	}
	changed, unavailable, err := s.sanitizeHybridContext(ctx, user, &metadata.Context)
	if err != nil {
		return nil, false, false, err
	}
	if !changed {
		return raw, false, unavailable, nil
	}
	data, err := json.Marshal(metadata)
	if err != nil {
		return nil, false, false, ErrInvalid
	}
	return data, true, unavailable, nil
}

func (s *Service) sanitizeHybridContext(
	ctx context.Context,
	user uint,
	hybrid *HybridContext,
) (bool, bool, error) {
	if hybrid == nil {
		return false, false, ErrInvalid
	}
	changed := false
	unavailable := false
	deniedRuns := map[uint64]bool{}
	for i := range hybrid.Verification {
		run := &hybrid.Verification[i]
		if run.Project == nil {
			continue
		}
		changed = true
		allowed := s.projectAccess != nil && s.projectAccess(ctx, user, *run.Project)
		if allowed {
			run.ProjectSourceStatus = ProjectSourceAvailable
			run.ProjectSourceReason = ""
			continue
		}
		unavailable = true
		deniedRuns[run.RunID] = true
		run.ProjectSourceStatus = ProjectSourceUnavailable
		run.ProjectSourceReason = projectSourceHiddenText
		run.FactError = nil
		run.AssociationError = nil
		for j := range run.Claims {
			claim := &run.Claims[j]
			claim.Citations = nil
			filteredMethods := claim.MethodResultsV2[:0]
			for _, method := range claim.MethodResultsV2 {
				if method.Domain != "private_project" && method.Method != "code_rag" {
					filteredMethods = append(filteredMethods, method)
				}
			}
			claim.MethodResultsV2 = filteredMethods
			filteredEvidence := claim.Evidence[:0]
			for _, evidence := range claim.Evidence {
				if evidence.Domain != "private_project" {
					filteredEvidence = append(filteredEvidence, evidence)
				}
			}
			claim.Evidence = filteredEvidence
			claim.Basis = ""
			claim.Reason = ""
			claim.Correction = ""
			claim.Derivation = nil
			claim.UncertaintyCodes = nil
			claim.OperationalErrors = nil
			claim.Preliminary = fv.PreliminaryLLM{}
		}
	}
	if !unavailable {
		return changed, unavailable, nil
	}
	for i := range hybrid.Base.Questions {
		question := &hybrid.Base.Questions[i]
		// The trusted project verification binding covers every system question
		// in this fixed project Session, including published unanswered questions.
		question.Question = projectSourceHiddenText
		question.FactSources = nil
		if question.Assessment == nil {
			continue
		}
		question.Assessment.Quality.Value = nil
		question.Assessment.Quality.Error = nil
		question.Assessment.Fact.Value = nil
		question.Assessment.Fact.Error = nil
		question.Assessment.Error = nil
		question.Assessment.WorkflowError = nil
		question.Assessment.Decision = nil
	}
	for i := range hybrid.Base.Errors {
		item := &hybrid.Base.Errors[i]
		if !deniedRuns[item.Source.RunID] {
			continue
		}
		item.Record.Original.Reason = ""
		item.Record.Original.Correction = projectSourceHiddenText
		for j := range item.Record.History {
			item.Record.History[j].Reason = projectSourceHiddenText
		}
		if item.Record.Latest != nil {
			item.Record.Latest.Reason = projectSourceHiddenText
			item.Record.Latest.Fact = nil
		}
		for j := range item.Observations {
			observation := &item.Observations[j]
			observation.UnconfirmedReason = projectSourceHiddenText
			observation.AssociationError = nil
			observation.Event.Reason = projectSourceHiddenText
			observation.Event.Fact = nil
		}
	}
	return changed, unavailable, nil
}

func (s *Service) reportModelContext(
	ctx context.Context,
	user uint,
	contextValue HybridContext,
) (HybridContext, bool, error) {
	data, err := json.Marshal(contextValue)
	if err != nil {
		return HybridContext{}, false, ErrInvalid
	}
	var filtered HybridContext
	if err := json.Unmarshal(data, &filtered); err != nil {
		return HybridContext{}, false, ErrInvalid
	}
	_, unavailable, err := s.sanitizeHybridContext(ctx, user, &filtered)
	return filtered, unavailable, err
}
