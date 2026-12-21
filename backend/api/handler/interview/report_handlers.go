package interview

import (
	mianshiapi "ai-eino-interview-agent/api/model/mianshi"
	"ai-eino-interview-agent/api/response"
	"ai-eino-interview-agent/chatApp/agent_service/evaluation"
	"ai-eino-interview-agent/internal/middleware"
	"context"
	"fmt"
	"github.com/cloudwego/hertz/pkg/app"
)

// ReportEndpoints shares the exact Entry used by MQ. Injection changes only
// the composition boundary, not routes, authentication or response protocols.
type ReportEndpoints struct{ Reports evaluation.ReportQueries }

func (h ReportEndpoints) Summary(ctx context.Context, c *app.RequestContext) {
	var req mianshiapi.GetMianshiEvaluationRequest
	if err := c.BindAndValidate(&req); err != nil {
		response.BadRequest(ctx, c, "Invalid request: "+err.Error())
		return
	}
	u := middleware.GetUserID(c)
	if u == 0 {
		response.Unauthorized(ctx, c, "Unauthorized")
		return
	}
	if h.Reports == nil {
		response.ErrorFromErr(ctx, c, fmt.Errorf("missing report entry"))
		return
	}
	v, e := h.Reports.Summary(ctx, u, uint64(req.ReportID))
	if e != nil {
		response.ErrorFromErr(ctx, c, e)
		return
	}
	response.Success(ctx, c, v)
}
func (h ReportEndpoints) Answers(ctx context.Context, c *app.RequestContext) {
	var req mianshiapi.GetMianshiAnswerRecordRequest
	if err := c.BindAndValidate(&req); err != nil {
		response.BadRequest(ctx, c, "Invalid request: "+err.Error())
		return
	}
	u := middleware.GetUserID(c)
	if u == 0 {
		response.Unauthorized(ctx, c, "Unauthorized")
		return
	}
	if h.Reports == nil {
		response.ErrorFromErr(ctx, c, fmt.Errorf("missing report entry"))
		return
	}
	v, e := h.Reports.Answers(ctx, u, uint64(req.ReportID))
	if e != nil {
		response.ErrorFromErr(ctx, c, e)
		return
	}
	response.Success(ctx, c, v)
}
