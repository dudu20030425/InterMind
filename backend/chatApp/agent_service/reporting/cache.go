package reporting

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	rc "ai-eino-interview-agent/chatApp/contract/interviewreport"
	"ai-eino-interview-agent/internal/model"
)

func SummaryTagged(d *model.InterviewEvaluation) bool {
	if d == nil {
		return false
	}
	for _, v := range d.Dimensions {
		if v != nil && len(v.Optimization01) > 0 {
			return true
		}
	}
	return false
}
func AnswersTagged(d *model.AnswerReport) bool {
	if d == nil {
		return false
	}
	for _, v := range d.Records {
		if v != nil && len(v.Optimization01) > 0 {
			return true
		}
	}
	return false
}

func outputHash(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil || len(b) > maxReportBytes {
		return "", ErrInvalid
	}
	h := sha256.Sum256(append([]byte("interview-report-output/v1\x00"), b...))
	return hex.EncodeToString(h[:]), nil
}
func summaryHash(d *model.InterviewEvaluation) (string, error) {
	dimensions := []model.EvaluationDimension{}
	for _, v := range d.Dimensions {
		if v == nil {
			return "", ErrInvalid
		}
		copy := *v
		copy.Optimization01 = nil
		dimensions = append(dimensions, copy)
	}
	return outputHash(struct {
		UserID     uint                        `json:"user_id"`
		ReportID   uint64                      `json:"report_id"`
		Comment    string                      `json:"comment"`
		Score      float64                     `json:"score"`
		Dimensions []model.EvaluationDimension `json:"dimensions"`
	}{d.UserID, d.ReportID, d.Comment, d.Score, dimensions})
}
func answersHash(d *model.AnswerReport) (string, error) {
	records := []model.AnswerRecordItem{}
	for _, v := range d.Records {
		if v == nil {
			return "", ErrInvalid
		}
		copy := *v
		copy.Optimization01 = nil
		records = append(records, copy)
	}
	return outputHash(struct {
		UserID   uint                     `json:"user_id"`
		ReportID uint64                   `json:"report_id"`
		Records  []model.AnswerRecordItem `json:"records"`
	}{d.UserID, d.ReportID, records})
}
func metadata(c rc.Context, kind Kind, hash string) (json.RawMessage, error) {
	h, err := contextHash(c)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(rc.Metadata{SchemaVersion: rc.SchemaVersion, Kind: string(kind), GenerationState: "completed", ContextHash: h, OutputHash: hash, Context: c})
	if err != nil || len(b) > maxReportBytes {
		return nil, ErrInvalid
	}
	return b, nil
}
func attachSummary(d *model.InterviewEvaluation, c rc.Context) error {
	if len(d.Dimensions) == 0 {
		return ErrInvalid
	}
	h, err := summaryHash(d)
	if err != nil {
		return err
	}
	d.Dimensions[0].Optimization01, err = metadata(c, Summary, h)
	return err
}
func attachAnswers(d *model.AnswerReport, c rc.Context) error {
	if len(d.Records) == 0 {
		return ErrInvalid
	}
	h, err := answersHash(d)
	if err != nil {
		return err
	}
	d.Records[0].Optimization01, err = metadata(c, Answers, h)
	return err
}
func checkMetadata(raw []byte, c rc.Context, kind Kind, output string) error {
	m, err := decode[rc.Metadata](raw)
	if err != nil {
		return ErrCacheConflict
	}
	h, err := contextHash(c)
	if err != nil {
		return err
	}
	x, _ := json.Marshal(c)
	y, _ := json.Marshal(m.Context)
	if m.SchemaVersion != rc.SchemaVersion || m.Kind != string(kind) || m.GenerationState != "completed" || m.ContextHash != h || m.OutputHash != output || !bytes.Equal(x, y) {
		return ErrCacheConflict
	}
	return nil
}
func cachedSummary(rows []*model.InterviewEvaluation, c rc.Context) (*model.InterviewEvaluation, error) {
	var found *model.InterviewEvaluation
	for _, d := range rows {
		if !SummaryTagged(d) {
			continue
		}
		if found != nil || d.UserID != uint(c.Scope.UserID) || d.ReportID != c.Scope.ReportID || len(d.Dimensions) == 0 || d.Dimensions[0] == nil {
			return nil, ErrCacheConflict
		}
		for _, dim := range d.Dimensions[1:] {
			if dim == nil || len(dim.Optimization01) > 0 {
				return nil, ErrCacheConflict
			}
		}
		h, err := summaryHash(d)
		if err != nil {
			return nil, err
		}
		if err = checkMetadata(d.Dimensions[0].Optimization01, c, Summary, h); err != nil {
			return nil, err
		}
		found = d
	}
	return found, nil
}
func cachedAnswers(rows []*model.AnswerReport, c rc.Context) (*model.AnswerReport, error) {
	var found *model.AnswerReport
	for _, d := range rows {
		if !AnswersTagged(d) {
			continue
		}
		if found != nil || d.UserID != uint(c.Scope.UserID) || d.ReportID != c.Scope.ReportID || len(d.Records) == 0 || d.Records[0] == nil {
			return nil, ErrCacheConflict
		}
		for _, item := range d.Records[1:] {
			if item == nil || len(item.Optimization01) > 0 {
				return nil, ErrCacheConflict
			}
		}
		h, err := answersHash(d)
		if err != nil {
			return nil, err
		}
		if err = checkMetadata(d.Records[0].Optimization01, c, Answers, h); err != nil {
			return nil, err
		}
		found = d
	}
	return found, nil
}
