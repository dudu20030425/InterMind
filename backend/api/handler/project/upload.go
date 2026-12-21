package project

import (
	"context"
	"errors"
	"io"
	"strconv"

	projectapi "ai-eino-interview-agent/api/model/project"
	"ai-eino-interview-agent/api/response"
	p "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/middleware"
	projectservice "ai-eino-interview-agent/internal/service/project"

	"github.com/cloudwego/hertz/pkg/app"
)

type Uploader interface {
	SubmitZIP(context.Context, p.SubmitRequest, io.ReaderAt, int64) (p.SubmitResult, error)
}

type uploadInputError struct {
	status  int
	message string
}

func (e *uploadInputError) Error() string { return e.message }

func CreateProject(ctx context.Context, c *app.RequestContext) {
	submitProjectUpload(ctx, c, false)
}

func CreateProjectVersion(ctx context.Context, c *app.RequestContext) {
	submitProjectUpload(ctx, c, true)
}

func submitProjectUpload(ctx context.Context, c *app.RequestContext, version bool) {
	ownerID := middleware.GetUserID(c)
	if ownerID == 0 {
		response.Unauthorized(ctx, c, "Authorization token is required")
		return
	}
	uploader := currentUpload()
	if uploader == nil {
		response.Error(ctx, c, 503, "Project submission is not enabled")
		return
	}
	projectID := uint64(0)
	if version {
		var ok bool
		projectID, ok = pathID(ctx, c, "id")
		if !ok {
			return
		}
	}

	request, archive, archiveSize, closeArchive, inputErr := readUpload(c, uint64(ownerID), projectID, version)
	if inputErr != nil {
		response.Error(ctx, c, inputErr.status, inputErr.message)
		return
	}
	if closeArchive != nil {
		defer closeArchive()
	}
	result, err := uploader.SubmitZIP(ctx, request, archive, archiveSize)
	if err != nil {
		writeUploadError(ctx, c, err)
		return
	}
	response.Success(ctx, c, submissionDTO(result))
}

func readUpload(c *app.RequestContext, ownerID, projectID uint64, version bool) (p.SubmitRequest, io.ReaderAt, int64, func() error, *uploadInputError) {
	var zero p.SubmitRequest
	if len(c.Request.Header.Peek("Content-Encoding")) != 0 {
		return zero, nil, 0, nil, &uploadInputError{400, "Content-Encoding is not supported for project uploads"}
	}
	if c.Request.IsBodyStream() {
		return zero, nil, 0, nil, &uploadInputError{400, "Streamed project uploads are not supported"}
	}
	if c.Request.HasMultipartForm() {
		return zero, nil, 0, nil, &uploadInputError{400, "Pre-parsed project uploads are not supported"}
	}
	bodyLimit := projectservice.DefaultMultipartBodyLimit()
	if int64(c.Request.Header.ContentLength()) > bodyLimit {
		return zero, nil, 0, nil, &uploadInputError{413, "Project upload exceeds the request size limit"}
	}
	if !c.Request.IsBodyStream() && int64(len(c.Request.BodyBytes())) > bodyLimit {
		return zero, nil, 0, nil, &uploadInputError{413, "Project upload exceeds the request size limit"}
	}
	form, err := c.Request.MultipartForm()
	if err != nil {
		return zero, nil, 0, nil, &uploadInputError{400, "Invalid multipart project upload"}
	}
	cleanup := func() error {
		c.Request.RemoveMultipartFormFiles()
		return nil
	}

	files := form.File["file"]
	if len(files) != 1 {
		cleanup()
		return zero, nil, 0, nil, &uploadInputError{400, "Exactly one ZIP file is required"}
	}
	header := files[0]
	if header.Size <= 0 {
		cleanup()
		return zero, nil, 0, nil, &uploadInputError{400, "ZIP file is empty"}
	}
	zipLimit := projectservice.DefaultLimits().MaxZIPBytes
	if header.Size > zipLimit {
		cleanup()
		return zero, nil, 0, nil, &uploadInputError{413, "ZIP file exceeds the size limit"}
	}

	name, hasName, inputErr := oneFormValue(form.Value, "name")
	if inputErr != nil {
		cleanup()
		return zero, nil, 0, nil, inputErr
	}
	if version {
		if hasName {
			cleanup()
			return zero, nil, 0, nil, &uploadInputError{400, "Project name is not accepted when adding a version"}
		}
		name = ""
	} else if !hasName {
		cleanup()
		return zero, nil, 0, nil, &uploadInputError{400, "Project name is required"}
	}
	requestKey, hasKey, inputErr := oneFormValue(form.Value, "request_key")
	if inputErr != nil {
		cleanup()
		return zero, nil, 0, nil, inputErr
	}
	consentText, hasConsent, inputErr := oneFormValue(form.Value, "external_model_consent")
	if inputErr != nil {
		cleanup()
		return zero, nil, 0, nil, inputErr
	}
	consent := false
	if hasConsent {
		switch consentText {
		case "true":
			consent = true
		case "false":
			consent = false
		default:
			cleanup()
			return zero, nil, 0, nil, &uploadInputError{400, "Invalid external_model_consent value"}
		}
	}
	var key *string
	if hasKey {
		key = &requestKey
	}
	file, err := header.Open()
	if err != nil {
		cleanup()
		return zero, nil, 0, nil, &uploadInputError{400, "Cannot read ZIP upload"}
	}
	readerAt, ok := file.(io.ReaderAt)
	if !ok {
		file.Close()
		cleanup()
		return zero, nil, 0, nil, &uploadInputError{500, "Project service unavailable"}
	}
	request := p.SubmitRequest{OwnerID: ownerID, ProjectID: projectID, Name: name, RequestKey: key, ExternalModelConsent: consent}
	if err := request.Validate(); err != nil {
		file.Close()
		cleanup()
		return zero, nil, 0, nil, &uploadInputError{400, "Invalid project upload fields"}
	}
	return request, readerAt, header.Size, func() error {
		closeErr := file.Close()
		cleanup()
		return closeErr
	}, nil
}

func oneFormValue(values map[string][]string, key string) (string, bool, *uploadInputError) {
	items := values[key]
	if len(items) > 1 {
		return "", false, &uploadInputError{400, "Duplicate multipart field: " + key}
	}
	if len(items) == 0 {
		return "", false, nil
	}
	return items[0], true, nil
}

func writeUploadError(ctx context.Context, c *app.RequestContext, err error) {
	switch {
	case errors.Is(err, projectservice.ErrUnavailable):
		response.Error(ctx, c, 503, "Project submission is not enabled")
	case errors.Is(err, projectservice.ErrLimit):
		response.Error(ctx, c, 413, "Project upload exceeds a resource limit")
	case errors.Is(err, projectservice.ErrConflict), errors.Is(err, projectservice.ErrBusy):
		response.Error(ctx, c, 409, "Project submission conflicts with an existing request or import")
	case errors.Is(err, projectservice.ErrNotFound):
		response.NotFound(ctx, c, "Project not found")
	case errors.Is(err, projectservice.ErrInvalid), errors.Is(err, projectservice.ErrZIP), errors.Is(err, projectservice.ErrPath), errors.Is(err, projectservice.ErrEmpty):
		response.BadRequest(ctx, c, "Invalid project upload")
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		response.InternalServerError(ctx, c, "Project submission was interrupted")
	default:
		response.InternalServerError(ctx, c, "Project service unavailable")
	}
}

func submissionDTO(result p.SubmitResult) projectapi.SubmissionResultDTO {
	out := projectapi.SubmissionResultDTO{
		ProjectID:     strconv.FormatUint(result.ProjectID, 10),
		VersionID:     strconv.FormatUint(result.VersionID, 10),
		VersionNo:     strconv.FormatUint(result.VersionNo, 10),
		JobID:         strconv.FormatUint(result.JobID, 10),
		VersionStatus: string(result.VersionStatus),
		JobStatus:     string(result.JobStatus),
		Reused:        result.Reused,
	}
	if result.IncludedCount != 0 || result.ExcludedCount != 0 || result.IncludedBytes != 0 {
		out.Stats = &projectapi.ProjectImportStatsDTO{
			IncludedCount: strconv.Itoa(result.IncludedCount),
			ExcludedCount: strconv.Itoa(result.ExcludedCount),
			IncludedBytes: strconv.FormatUint(result.IncludedBytes, 10),
		}
	}
	return out
}
