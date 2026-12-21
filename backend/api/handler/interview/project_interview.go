package interview

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"ai-eino-interview-agent/api/handler/interview/mianshi"
	interviewsapi "ai-eino-interview-agent/api/model/interviews"
	mianshiapi "ai-eino-interview-agent/api/model/mianshi"
	interviewagent "ai-eino-interview-agent/chatApp/agent_service/interview"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	p "ai-eino-interview-agent/internal/domain/project"
	repository "ai-eino-interview-agent/internal/repository/project"
	"ai-eino-interview-agent/internal/service/interviewplan"
	interviewservice "ai-eino-interview-agent/internal/service/interviews"
)

type projectInterviewError struct {
	status  int
	message string
}

func (e *projectInterviewError) Error() string { return e.message }

func parseProjectInterviewBinding(
	ctx context.Context,
	req *mianshiapi.MianshiStartInterviewRequest,
	userID uint,
	runtime mianshi.ProjectInterviewRuntime,
) (*fv.TrustedProjectBinding, error) {
	if req.ProjectID == nil && req.VersionID == nil {
		return nil, nil
	}
	if req.ProjectID == nil || req.VersionID == nil {
		return nil, &projectInterviewError{400, "project_id and version_id must be provided together"}
	}
	projectID, err := parseProjectID(*req.ProjectID, "project_id")
	if err != nil {
		return nil, err
	}
	versionID, err := parseProjectID(*req.VersionID, "version_id")
	if err != nil {
		return nil, err
	}
	if runtime == nil {
		return nil, &projectInterviewError{503, "project interview capability is unavailable"}
	}
	binding, err := runtime.ResolveVersion(ctx, uint64(userID), projectID, versionID)
	if err != nil {
		switch {
		case errors.Is(err, p.ErrInvalid):
			return nil, &projectInterviewError{400, "project and version IDs are invalid"}
		case errors.Is(err, repository.ErrNotFound):
			return nil, &projectInterviewError{404, "project version not found"}
		case errors.Is(err, repository.ErrNotReady):
			return nil, &projectInterviewError{409, "project version is not ready for interview"}
		default:
			return nil, &projectInterviewError{503, "project interview capability is unavailable"}
		}
	}
	if binding == nil || binding.Validate() != nil ||
		binding.OwnerID != uint64(userID) ||
		binding.ProjectID != projectID || binding.VersionID != versionID {
		return nil, &projectInterviewError{503, "project interview binding is unavailable"}
	}
	return binding, nil
}

func validateCampusStartRequest(req *mianshiapi.MianshiStartInterviewRequest) error {
	if req == nil || !mianshi.IsCampusInterview(req.Type, req.Domain) {
		return nil
	}
	hasResume := req.ResumeID != nil && *req.ResumeID > 0
	if req.ResumeID != nil && !hasResume ||
		!hasResume && req.ProjectID == nil && req.VersionID == nil {
		return &projectInterviewError{400, "请选择简历或一个可用的项目版本"}
	}
	if req.JobDescription != nil && len(strings.TrimSpace(*req.JobDescription)) > interviewplan.DefaultMaxJDInput {
		return &projectInterviewError{400, "岗位 JD 超过 8 KiB，请缩短后再试"}
	}
	return nil
}

func parseProjectID(value, field string) (uint64, error) {
	value = strings.TrimSpace(value)
	if value == "" || strings.HasPrefix(value, "+") || strings.HasPrefix(value, "-") {
		return 0, &projectInterviewError{400, field + " must be a positive decimal string"}
	}
	id, err := strconv.ParseUint(value, 10, 64)
	if err != nil || id == 0 {
		return 0, &projectInterviewError{400, field + " must be a positive decimal string"}
	}
	return id, nil
}

func prepareMianshiStart(
	ctx context.Context,
	req *mianshiapi.MianshiStartInterviewRequest,
	userID uint,
	records interviewservice.InterviewManager,
	runtime mianshi.ProjectInterviewRuntime,
) (*mianshi.InterviewSession, uint64, error) {
	if req == nil || records == nil || userID == 0 {
		return nil, 0, &projectInterviewError{400, "invalid interview request"}
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, &projectInterviewError{503, "interview request was canceled"}
	}
	if err := validateCampusStartRequest(req); err != nil {
		return nil, 0, err
	}
	hasResume := req.ResumeID != nil && *req.ResumeID > 0
	binding, err := parseProjectInterviewBinding(ctx, req, userID, runtime)
	if err != nil {
		return nil, 0, err
	}
	if binding != nil && !interviewagent.SupportsOptimization(req.Type, req.Domain) {
		return nil, 0, &projectInterviewError{409, "project interview type or domain is not supported"}
	}
	recordDTO := &interviewsapi.InterviewRecordDTO{
		UserID:       int32(userID),
		Type:         req.Type,
		Difficulty:   req.Difficulty,
		Domain:       req.Domain,
		PositionName: req.PositionName,
		CompanyName:  req.CompanyName,
		Status:       "pending",
	}
	recordID, err := records.CreateInterviewRecord(ctx, recordDTO)
	if err != nil {
		return nil, 0, err
	}
	if err := ctx.Err(); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = records.UpdateInterviewRecord(cleanupCtx, &interviewsapi.InterviewRecordDTO{
			ID:     int64(recordID),
			UserID: int32(userID),
			Status: "failed",
		})
		cancel()
		return nil, 0, &projectInterviewError{503, "interview request was canceled"}
	}
	var resumeID int64
	if hasResume {
		resumeID = *req.ResumeID
	}
	var companyName, positionName, jobDescription string
	if req.CompanyName != nil {
		companyName = *req.CompanyName
	}
	if req.PositionName != nil {
		positionName = *req.PositionName
	}
	if req.JobDescription != nil {
		jobDescription = strings.TrimSpace(*req.JobDescription)
	}
	session := mianshi.GetGlobalSessionManager().CreateSessionWithDetails(
		userID,
		recordID,
		resumeID,
		hasResume,
		"",
		req.Type,
		req.Domain,
		req.Difficulty,
		companyName,
		positionName,
		jobDescription,
	)
	session.BindProject(binding)
	if binding != nil {
		if err := runtime.PersistSession(ctx, uint64(userID), recordID, session.SessionID, binding); err != nil {
			mianshi.GetGlobalSessionManager().DeleteSession(session.SessionID)
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = records.UpdateInterviewRecord(cleanupCtx, &interviewsapi.InterviewRecordDTO{
				ID: int64(recordID), UserID: int32(userID), Status: "failed",
			})
			cancel()
			return nil, 0, &projectInterviewError{503, "project session persistence is unavailable"}
		}
	}
	return session, recordID, nil
}

func buildProjectInterviewOptimization(
	ctx context.Context,
	userID uint,
	recordID uint64,
	session *mianshi.InterviewSession,
	factory mianshi.ProjectOptimizationFactory,
	transports ...mianshi.QuestionTransport,
) (mianshi.OptimizationOptions, error) {
	if session == nil || session.ProjectBinding() == nil {
		return mianshi.OptimizationOptions{}, nil
	}
	if factory == nil {
		return mianshi.OptimizationOptions{}, mianshi.ErrProjectOptimizationUnavailable
	}
	var transport mianshi.QuestionTransport
	if len(transports) > 0 {
		transport = transports[0]
	}
	request := mianshi.ProjectOptimizationRequest{
		UserID: userID, ReportID: recordID, SessionID: session.SessionID,
		Type: session.Type, Domain: session.Domain, Difficulty: session.Difficulty,
		JobDescription: session.JobDescription,
		Binding:        session.ProjectBinding(),
		Transport:      transport,
	}
	if mianshi.IsCampusInterview(session.Type, session.Domain) && session.HasResume {
		request.ResumeID = uint64(session.ResumeId)
	}
	return factory.BuildProjectInterview(ctx, request)
}
