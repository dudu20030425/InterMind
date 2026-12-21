package evaluation

import (
	api "ai-eino-interview-agent/api/model/mianshi"
	"ai-eino-interview-agent/chatApp/agent_service/reporting"
	"ai-eino-interview-agent/chatApp/chat"
	"ai-eino-interview-agent/internal/model"
	"ai-eino-interview-agent/internal/repository"
	"context"
	"errors"
	einomodel "github.com/cloudwego/eino/components/model"
	"time"
)

// Entry is the common persistent mode/ready/cache gate for MQ and HTTP.
type Entry struct {
	store         reporting.Store
	reports       *reporting.Service
	legacySummary func(context.Context, uint, uint64) (*api.GetMianshiEvaluationResponse, error)
	legacyAnswers func(context.Context, uint, uint64) (*model.AnswerReport, error)
}

func NewEntry(store reporting.Store, factory reporting.ModelFactory, summary func(context.Context, uint, uint64) (*api.GetMianshiEvaluationResponse, error), answers func(context.Context, uint, uint64) (*model.AnswerReport, error)) (*Entry, error) {
	s, err := reporting.New(store, factory)
	if err != nil || summary == nil || answers == nil {
		return nil, reporting.ErrInvalid
	}
	return &Entry{store: store, reports: s, legacySummary: summary, legacyAnswers: answers}, nil
}
func defaultEntry() (*Entry, error) {
	mode, err := reporting.DeploymentModeFromEnvironment()
	if err != nil {
		return nil, err
	}
	store, err := reporting.NewGormStoreWithMode(repository.GetDB(), mode)
	if err != nil {
		return nil, err
	}
	entry, err := NewEntry(store, func(ctx context.Context, u uint, _ reporting.Kind) (einomodel.ToolCallingChatModel, error) {
		return chat.CreatOpenAiChatModel(ctx, u)
	}, generateLegacyRecordEvaluation, generateLegacyAnswerRecordEvaluation)
	if err != nil {
		return nil, err
	}
	entry.reports.SetProjectAccess(currentProjectReportAccess())
	return entry, nil
}
func (e *Entry) legacy(ctx context.Context, u uint, r uint64) (bool, error) {
	if ctx == nil || u == 0 || r == 0 {
		return false, reporting.ErrInvalid
	}
	read, err := e.store.Read(ctx, u, r)
	if err != nil {
		return false, err
	}
	if !read.Legacy {
		return false, nil
	}
	s, err := e.store.SummaryRows(ctx, u, r)
	if err != nil {
		return false, err
	}
	a, err := e.store.AnswerRows(ctx, u, r)
	if err != nil {
		return false, err
	}
	for _, row := range s {
		if reporting.SummaryTagged(row) {
			return false, reporting.ErrCacheConflict
		}
	}
	for _, row := range a {
		if reporting.AnswersTagged(row) {
			return false, reporting.ErrCacheConflict
		}
	}
	return true, nil
}
func (e *Entry) Summary(ctx context.Context, u uint, r uint64) (interface{}, error) {
	legacy, err := e.legacy(ctx, u, r)
	if err != nil {
		return nil, err
	}
	if !legacy {
		doc, _, err := e.reports.Summary(ctx, u, r)
		return doc, err
	}
	rows, err := e.store.SummaryRows(ctx, u, r)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row != nil && row.Comment != "" && len(row.Dimensions) > 0 && legacyDimensionsPresent(row) {
			return row, nil
		}
	}
	return e.legacySummary(ctx, u, r)
}
func (e *Entry) Answers(ctx context.Context, u uint, r uint64) (*model.AnswerReport, error) {
	legacy, err := e.legacy(ctx, u, r)
	if err != nil {
		return nil, err
	}
	if !legacy {
		doc, _, err := e.reports.Answers(ctx, u, r)
		return doc, err
	}
	rows, err := e.store.AnswerRows(ctx, u, r)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if validLegacyAnswers(row) {
			return row, nil
		}
	}
	return e.legacyAnswers(ctx, u, r)
}

func legacyDimensionsPresent(row *model.InterviewEvaluation) bool {
	for _, d := range row.Dimensions {
		if d == nil || d.DimensionName == "" || d.Score < 0 || d.Score > 100 {
			return false
		}
	}
	return true
}
func GetRecordEvaluation(ctx context.Context, u uint, r uint64) (interface{}, error) {
	if ctx == nil {
		return nil, reporting.ErrInvalid
	}
	bounded, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	e, err := defaultEntry()
	if err != nil {
		return nil, err
	}
	return e.Summary(bounded, u, r)
}
func GetAnswerRecordEvaluation(ctx context.Context, u uint, r uint64) (*model.AnswerReport, error) {
	if ctx == nil {
		return nil, reporting.ErrInvalid
	}
	bounded, cancel := context.WithTimeout(ctx, 300*time.Second)
	defer cancel()
	e, err := defaultEntry()
	if err != nil {
		return nil, err
	}
	return e.Answers(bounded, u, r)
}

// Preserve the original public generation signatures for existing MQ users.
func GenerateRecordEvaluation(ctx context.Context, u uint, r uint64) (*api.GetMianshiEvaluationResponse, error) {
	v, err := GetRecordEvaluation(ctx, u, r)
	if err != nil {
		return nil, err
	}
	switch d := v.(type) {
	case *api.GetMianshiEvaluationResponse:
		return d, nil
	case *model.InterviewEvaluation:
		out := &api.GetMianshiEvaluationResponse{Comment: d.Comment, Dimensions: []*api.MianshiEvaluationDimension{}}
		for _, v := range d.Dimensions {
			out.Dimensions = append(out.Dimensions, &api.MianshiEvaluationDimension{DimensionName: v.DimensionName, Evaluation: v.Evaluation, Score: int32(v.Score)})
		}
		return out, nil
	default:
		return nil, errors.New("invalid report response type")
	}
}
func GenerateAnswerRecordEvaluation(ctx context.Context, u uint, r uint64) (*model.AnswerReport, error) {
	return GetAnswerRecordEvaluation(ctx, u, r)
}
