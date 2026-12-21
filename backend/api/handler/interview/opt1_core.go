package interview

import (
	"context"
	"net/http"
	"os"

	"ai-eino-interview-agent/api/handler/interview/mianshi"
	interviewsapi "ai-eino-interview-agent/api/model/interviews"
	mianshiapi "ai-eino-interview-agent/api/model/mianshi"
	"ai-eino-interview-agent/api/response"
	agent "ai-eino-interview-agent/chatApp/agent_service/interview"
	"ai-eino-interview-agent/internal/repository"
	optrepo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	interviewservice "ai-eino-interview-agent/internal/service/interviews"
	"github.com/cloudwego/hertz/pkg/app"
)

const opt1ModeEnv = "MIANSHI_OPT1_MODE"

type opt1CoreStarter func(context.Context, *app.RequestContext, mianshiapi.MianshiStartInterviewRequest, uint)

func opt1ModeFromEnv() string {
	return os.Getenv(opt1ModeEnv)
}

const opt1LocalWiringValidated = true

func startLocalOpt1Core(ctx context.Context, c *app.RequestContext, req mianshiapi.MianshiStartInterviewRequest, user uint) {
	repo, err := optrepo.NewVerifiedLocalOpt1(ctx, repository.GetDB(), os.Getenv("MIANSHI_OPT1_DB_SERVER_UUID"))
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, response.NewResponse(http.StatusServiceUnavailable, optrepo.ErrOpt1LocalPreflight.Error(), nil))
		return
	}
	if !opt1LocalWiringValidated {
		c.JSON(http.StatusServiceUnavailable, response.NewResponse(http.StatusServiceUnavailable, "Opt1 core runtime is pending isolated acceptance", nil))
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, attach, err := mianshi.PrepareHertzQuestionStream(runCtx, c)
	if err != nil {
		response.InternalServerError(ctx, c, "Native SSE transport unavailable")
		return
	}
	options, err := mianshi.ConfiguredOptimization(runCtx, user, repo, nil, stream)
	if err != nil {
		response.InternalServerError(ctx, c, "Opt1 model configuration unavailable")
		return
	}
	records := interviewservice.NewInterviewService()
	id, err := records.CreateInterviewRecord(ctx, &interviewsapi.InterviewRecordDTO{
		UserID: int32(user), Type: req.Type, Difficulty: req.Difficulty, Domain: req.Domain,
		PositionName: req.PositionName, CompanyName: req.CompanyName, Status: "pending",
	})
	if err != nil {
		response.ErrorFromErr(ctx, c, err)
		return
	}
	var resume int64
	if req.ResumeID != nil {
		resume = *req.ResumeID
	}
	value := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	sm := mianshi.GetGlobalSessionManager()
	session := sm.CreateSessionWithDetails(user, id, resume, resume > 0, "", req.Type, req.Domain, req.Difficulty, value(req.CompanyName), value(req.PositionName), "")
	session.SetCancel(cancel)
	engine := mianshi.NewInterviewEngineWithOptimization(sm, records, stream, options)
	attach()
	_ = mianshi.RunOpt1Native(runCtx, stream, func(loopCtx context.Context) {
		if err := mianshi.SendSSEEvent(stream, map[string]interface{}{
			"type": "session_id", "session_id": session.SessionID, "record_id": id, "start_time": session.StartTime.UnixMilli(),
		}); err != nil {
			engine.Finish(session, err)
			return
		}
		engine.RunInterviewLoop(loopCtx, session)
	})
}

// dispatchOpt1Core runs after authentication but before creating a record or
// opening an SSE response. Only the off mode can reach the legacy stream.
func dispatchOpt1Core(ctx context.Context, c *app.RequestContext, mode string, req mianshiapi.MianshiStartInterviewRequest, userID uint, core opt1CoreStarter) bool {
	switch mode {
	case "", "off":
		return false
	case "core":
		if !agent.SupportsOptimization(req.Type, req.Domain) {
			response.BadRequest(ctx, c, "Opt1 core does not support this interview type and domain")
		} else if core == nil {
			c.JSON(http.StatusServiceUnavailable, response.NewResponse(http.StatusServiceUnavailable, "Opt1 core runtime is not configured", nil))
		} else {
			core(ctx, c, req, userID)
		}
	default:
		c.JSON(http.StatusServiceUnavailable, response.NewResponse(http.StatusServiceUnavailable, "Invalid Opt1 deployment mode", nil))
	}
	return true
}
