package evaluation

import (
	"ai-eino-interview-agent/internal/model"
	"context"
)

// Both HTTP and MQ use these same configured Entry paths. Explicit Entries can
// be injected for isolated acceptance without changing global DB/model state.
type ReportQueries interface {
	Summary(context.Context, uint, uint64) (interface{}, error)
	Answers(context.Context, uint, uint64) (*model.AnswerReport, error)
}
type ConfiguredReports struct{}

func (ConfiguredReports) Summary(c context.Context, u uint, r uint64) (interface{}, error) {
	return GetRecordEvaluation(c, u, r)
}
func (ConfiguredReports) Answers(c context.Context, u uint, r uint64) (*model.AnswerReport, error) {
	return GetAnswerRecordEvaluation(c, u, r)
}
