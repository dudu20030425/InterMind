package reporting

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	agent "ai-eino-interview-agent/chatApp/agent/record_evaluation"
	"ai-eino-interview-agent/chatApp/agent_service/structured"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	rc "ai-eino-interview-agent/chatApp/contract/interviewreport"
	"ai-eino-interview-agent/internal/model"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	"github.com/cloudwego/eino/adk"
	einomodel "github.com/cloudwego/eino/components/model"
)

type Kind string

const (
	Summary Kind = "summary"
	Answers Kind = "answers"
)

type Outcome struct {
	Kind         Kind
	State        string
	ReadyVersion uint64
	Cached       bool
	Error        *p.ErrorDTO
}
type ModelFactory func(context.Context, uint, Kind) (einomodel.ToolCallingChatModel, error)
type Store interface {
	Read(context.Context, uint, uint64) (repo.ReportRead, error)
	SummaryRows(context.Context, uint, uint64) ([]*model.InterviewEvaluation, error)
	AnswerRows(context.Context, uint, uint64) ([]*model.AnswerReport, error)
	PublishSummary(context.Context, rc.Context, *model.InterviewEvaluation) (*model.InterviewEvaluation, error)
	PublishAnswers(context.Context, rc.Context, *model.AnswerReport) (*model.AnswerReport, error)
}
type Service struct {
	store         Store
	factory       ModelFactory
	projectAccess ProjectAccessFunc
}

func New(store Store, factory ModelFactory) (*Service, error) {
	if store == nil || factory == nil {
		return nil, ErrInvalid
	}
	return &Service{store: store, factory: factory}, nil
}

type dimension struct {
	DimensionName string `json:"dimension_name"`
	Evaluation    string `json:"evaluation"`
	Score         int32  `json:"score"`
}
type summaryReply struct {
	ContextHash string      `json:"context_hash"`
	Comment     string      `json:"comment"`
	Dimensions  []dimension `json:"dimensions"`
}
type answerReplyItem struct {
	QuestionIndex int32                     `json:"question_index"`
	Comment       model.AnswerRecordComment `json:"comment"`
}
type answersReply struct {
	ContextHash string            `json:"context_hash"`
	Records     []answerReplyItem `json:"records"`
}

func finishOutcome(out *Outcome, err error) {
	if err == nil {
		return
	}
	out.State = "failed"
	out.Error = p.CaptureError(err, p.StageWorkflow)
	switch {
	case errors.Is(err, repo.ErrNotReady):
		out.State = "not_ready"
	case errors.Is(err, context.Canceled):
		out.State = "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		out.State = "deadline"
	case errors.Is(err, ErrStorage):
		out.State = "storage_failed"
	case errors.Is(err, ErrModel):
		out.State = "model_failed"
	}
}
func (s *Service) source(ctx context.Context, user uint, report uint64) (rc.Context, error) {
	if ctx == nil || s == nil || user == 0 || report == 0 {
		return rc.Context{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return rc.Context{}, err
	}
	read, err := s.store.Read(ctx, user, report)
	if err != nil {
		return rc.Context{}, err
	}
	if read.Legacy {
		return rc.Context{}, ErrInvalid
	}
	c, err := BuildContext(read)
	if err != nil {
		return c, err
	}
	if c.Statistics.Answered == 0 {
		return c, ErrNoReportData
	}
	return c, nil
}
func (s *Service) generate(ctx context.Context, user uint, kind Kind, c rc.Context) (string, error) {
	h, err := contextHash(c)
	if err != nil {
		return "", err
	}
	return s.generateContext(ctx, user, kind, c, h)
}
func (s *Service) generateContext(ctx context.Context, user uint, kind Kind, c any, h string) (string, error) {
	timeout := 120 * time.Second
	if kind == Answers {
		timeout = 300 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	m, err := s.factory(ctx, user, kind)
	if err != nil {
		return "", safeModelError(err)
	}
	_, hybrid := c.(HybridContext)
	var a adk.Agent
	if kind == Summary {
		if hybrid {
			a, err = agent.NewRecordEvaluationAgentWithInstruction(ctx, m, HybridReportInstruction)
		} else {
			a, err = agent.NewRecordEvaluationAgentWithModel(ctx, m, false)
		}
	} else {
		if hybrid {
			a, err = agent.NewAnswerRecordAgentWithInstruction(ctx, m, HybridReportInstruction)
		} else {
			a, err = agent.NewAnswerRecordAgentWithModel(ctx, m, false)
		}
	}
	if err != nil {
		return "", safeModelError(err)
	}
	data, err := json.Marshal(c)
	if err != nil {
		return "", ErrInvalid
	}
	protocol := `{"context_hash":"给定hash原样回显","comment":"综合分析","dimensions":[{"dimension_name":"技术理解与应用","evaluation":"分析","score":85}]}；dimensions必须5至7项。`
	if kind == Answers {
		protocol = `{"context_hash":"给定hash原样回显","records":[{"question_index":1,"comment":{"score":85,"key_points":"关键点","difficulty":"medium","strengths":"优点","weaknesses":"不足","suggestion":"建议","know_points":"知识点","thinking":"分析","reference":"参考思路而非文献"}}]}；只为已回答的问题按question_index返回，不能遗漏/重复；不为未回答题强行给零分。`
	}
	prompt := fmt.Sprintf("本次严格输出协议：%s\n固定context_hash=%s\n仅生成解释性分析，不输出error_count、final_status、source等固定事实字段；禁止覆盖来源或统计，不生成外部引用。\nreport_context=%s", protocol, h, data)
	text, err := structured.RunText(ctx, a, prompt)
	if err != nil {
		return "", safeModelError(err)
	}
	return text, nil
}

func safeModelError(err error) error {
	safe, validation := p.RestoreError(p.CaptureError(err, p.StageWorkflow))
	if validation != nil {
		return ErrModel
	}
	return errors.Join(ErrModel, safe)
}
func validText(s string) bool {
	return strings.TrimSpace(s) != "" && len(s) <= 16<<10 && !strings.Contains(s, "http://") && !strings.Contains(s, "https://") && !strings.Contains(strings.ToLower(s), "doi:")
}
func validComment(c model.AnswerRecordComment) bool {
	if c.Score < 0 || c.Score > 100 || (c.Difficulty != "easy" && c.Difficulty != "medium" && c.Difficulty != "hard") {
		return false
	}
	for _, s := range []string{c.KeyPoints, c.Strengths, c.Weaknesses, c.Suggestion, c.KnowPoints, c.Thinking, c.Reference} {
		if !validText(s) {
			return false
		}
	}
	return true
}

func (s *Service) Summary(ctx context.Context, user uint, report uint64) (doc *model.InterviewEvaluation, out Outcome, err error) {
	if s != nil && s.store != nil && ctx != nil {
		read, e := s.store.Read(ctx, user, report)
		if e != nil {
			out.Kind = Summary
			finishOutcome(&out, e)
			return nil, out, e
		}
		if hasHybrid(read) {
			return s.hybridSummary(ctx, user, report, read)
		}
	}
	out.Kind = Summary
	defer func() {
		finishOutcome(&out, err)
		if err != nil {
			doc = nil
		}
	}()
	c, err := s.source(ctx, user, report)
	if err != nil {
		return
	}
	out.ReadyVersion = c.ReadyVersion
	rows, err := s.store.SummaryRows(ctx, user, report)
	if err != nil {
		return
	}
	doc, err = cachedSummary(rows, c)
	if err != nil {
		return
	}
	if doc != nil {
		out.State = "completed"
		out.Cached = true
		return
	}
	text, err := s.generate(ctx, user, Summary, c)
	if err != nil {
		return
	}
	r, err := decode[summaryReply]([]byte(text))
	if err != nil {
		return
	}
	h, err := contextHash(c)
	if err != nil {
		return
	}
	if r.ContextHash != h || !validText(r.Comment) || len(r.Dimensions) < 5 || len(r.Dimensions) > 7 {
		err = ErrInvalid
		return
	}
	doc = &model.InterviewEvaluation{UserID: user, ReportID: report, Comment: "【报告模型分析；固定事实以Go记录为准】" + r.Comment + factsText(c, 0), Dimensions: []*model.EvaluationDimension{}}
	seen := map[string]bool{}
	for _, d := range r.Dimensions {
		if !validText(d.DimensionName) || !validText(d.Evaluation) || d.Score < 0 || d.Score > 100 || seen[d.DimensionName] {
			err = ErrInvalid
			return
		}
		seen[d.DimensionName] = true
		doc.Dimensions = append(doc.Dimensions, &model.EvaluationDimension{DimensionName: d.DimensionName, Evaluation: d.Evaluation, Score: float64(d.Score)})
		doc.Score += float64(d.Score)
	}
	doc.Score = math.Round(doc.Score/float64(len(doc.Dimensions))*100) / 100
	if len(doc.Comment) > 60000 {
		err = ErrInvalid
		return
	}
	if err = attachSummary(doc, c); err != nil {
		return
	}
	if err = ctx.Err(); err != nil {
		return
	}
	doc, err = s.store.PublishSummary(ctx, c, doc)
	if err == nil && doc == nil {
		err = ErrStorage
	}
	if err == nil {
		out.State = "completed"
	}
	return
}

func (s *Service) Answers(ctx context.Context, user uint, report uint64) (doc *model.AnswerReport, out Outcome, err error) {
	if s != nil && s.store != nil && ctx != nil {
		read, e := s.store.Read(ctx, user, report)
		if e != nil {
			out.Kind = Answers
			finishOutcome(&out, e)
			return nil, out, e
		}
		if hasHybrid(read) {
			return s.hybridAnswers(ctx, user, report, read)
		}
	}
	out.Kind = Answers
	defer func() {
		finishOutcome(&out, err)
		if err != nil {
			doc = nil
		}
	}()
	c, err := s.source(ctx, user, report)
	if err != nil {
		return
	}
	out.ReadyVersion = c.ReadyVersion
	rows, err := s.store.AnswerRows(ctx, user, report)
	if err != nil {
		return
	}
	doc, err = cachedAnswers(rows, c)
	if err != nil {
		return
	}
	if doc != nil {
		out.State = "completed"
		out.Cached = true
		return
	}
	text, err := s.generate(ctx, user, Answers, c)
	if err != nil {
		return
	}
	r, err := decode[answersReply]([]byte(text))
	if err != nil {
		return
	}
	h, err := contextHash(c)
	if err != nil {
		return
	}
	if r.ContextHash != h || len(r.Records) != c.Statistics.Answered {
		err = ErrInvalid
		return
	}
	comments := map[int32]model.AnswerRecordComment{}
	for _, item := range r.Records {
		if _, ok := comments[item.QuestionIndex]; ok || !validComment(item.Comment) {
			err = ErrInvalid
			return
		}
		comments[item.QuestionIndex] = item.Comment
	}
	doc = &model.AnswerReport{UserID: user, ReportID: report, Records: []*model.AnswerRecordItem{}}
	for _, q := range c.Questions {
		item := &model.AnswerRecordItem{Order: q.QuestionIndex, Content: q.Question, Message: []*model.AnswerRecordMsg{{Order: q.QuestionIndex, Question: q.Question, Answer: q.Answer}}}
		if q.Answered {
			comment, ok := comments[q.QuestionIndex]
			if !ok {
				err = ErrInvalid
				return
			}
			comment.Thinking = "【报告模型分析；固定事实以Go记录为准】" + comment.Thinking + factsText(c, q.QuestionIndex)
			item.Comment = &comment
			delete(comments, q.QuestionIndex)
		} else {
			item.Content += "\n【未回答；没有评分，不等于核验失败或事实错误】"
		}
		doc.Records = append(doc.Records, item)
	}
	if len(comments) != 0 {
		err = ErrInvalid
		return
	}
	if err = attachAnswers(doc, c); err != nil {
		return
	}
	if err = ctx.Err(); err != nil {
		return
	}
	doc, err = s.store.PublishAnswers(ctx, c, doc)
	if err == nil && doc == nil {
		err = ErrStorage
	}
	if err == nil {
		out.State = "completed"
	}
	return
}
