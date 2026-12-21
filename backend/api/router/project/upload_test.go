package project_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/textproto"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	handler "ai-eino-interview-agent/api/handler/project"
	projectapi "ai-eino-interview-agent/api/model/project"
	interviewrouter "ai-eino-interview-agent/api/router/interview"
	"ai-eino-interview-agent/internal/config"
	p "ai-eino-interview-agent/internal/domain/project"
	appmiddleware "ai-eino-interview-agent/internal/middleware"
	repository "ai-eino-interview-agent/internal/repository/project"
	projectservice "ai-eino-interview-agent/internal/service/project"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
	"github.com/golang-jwt/jwt/v5"
)

type uploadPart struct {
	name     string
	value    string
	file     []byte
	filename string
}

type uploaderFake struct {
	calls    int
	request  p.SubmitRequest
	archive  []byte
	size     int64
	result   p.SubmitResult
	err      error
	onSubmit func()
}

func (f *uploaderFake) SubmitZIP(ctx context.Context, request p.SubmitRequest, reader io.ReaderAt, size int64) (p.SubmitResult, error) {
	f.calls++
	f.request = request
	f.size = size
	f.archive = make([]byte, size)
	if size > 0 {
		if _, err := reader.ReadAt(f.archive, 0); err != nil && !errors.Is(err, io.EOF) {
			return p.SubmitResult{}, err
		}
	}
	if f.onSubmit != nil {
		f.onSubmit()
	}
	if err := ctx.Err(); err != nil {
		return p.SubmitResult{}, err
	}
	return f.result, f.err
}

func TestStage61BHTTPMultipartContractAndErrors(t *testing.T) {
	const ownerID uint = 7
	config.Global.Security.JWTSecret = "stage61b-test-secret"
	config.Global.Security.JWTExpiration = "1h"
	token := mustToken(t, ownerID, "owner")
	h := testRouter()
	t.Cleanup(func() { handler.ConfigureUpload(nil) })

	t.Run("unconfigured upload does not parse", func(t *testing.T) {
		handler.ConfigureUpload(nil)
		options := h.GetOptions()
		if options.MaxRequestBodySize != 22<<20 || !options.DisablePreParseMultipartForm {
			t.Fatalf("Hertz upload limits: max_body=%d preparse=%v", options.MaxRequestBodySize, !options.DisablePreParseMultipartForm)
		}
		body, contentType := multipartBody(t, []uploadPart{
			{name: "file", filename: "source.zip", file: []byte("not-parsed")},
			{name: "name", value: "demo"},
		})
		status, responseBody := performBody(h, consts.MethodPost, "/api/projects", token, contentType, body)
		requireError(t, status, responseBody, 503)
	})

	fake := &uploaderFake{result: p.SubmitResult{
		ProjectID: 101, VersionID: 202, VersionNo: 1, JobID: 303,
		VersionStatus: p.Pending, JobStatus: p.JobPending,
		SnapshotStats: p.SnapshotStats{IncludedCount: 2, ExcludedCount: 1, IncludedBytes: 123},
	}}
	handler.ConfigureUpload(fake)

	t.Run("create maps trusted fields and SubmitResult", func(t *testing.T) {
		fake.calls = 0
		fake.err = nil
		body, contentType := multipartBody(t, []uploadPart{
			{name: "file", filename: "source.zip", file: []byte("zip-bytes")},
			{name: "name", value: "project name"},
			{name: "request_key", value: "create-key"},
			{name: "external_model_consent", value: "true"},
			{name: "owner_id", value: "999"},
			{name: "project_id", value: "888"},
		})
		status, responseBody := performBody(h, consts.MethodPost, "/api/projects", token, contentType, body)
		requireStatus(t, status, responseBody, 200)
		var result projectapi.SubmissionResultDTO
		decodeData(t, responseBody, &result)
		if result.ProjectID != "101" || result.VersionID != "202" || result.VersionNo != "1" ||
			result.JobID != "303" || result.VersionStatus != "PENDING" || result.JobStatus != "PENDING" ||
			result.Reused || result.Stats == nil || result.Stats.IncludedBytes != "123" {
			t.Fatalf("result=%+v", result)
		}
		if fake.calls != 1 || fake.request.OwnerID != uint64(ownerID) || fake.request.ProjectID != 0 ||
			fake.request.Name != "project name" || fake.request.RequestKey == nil ||
			*fake.request.RequestKey != "create-key" || !fake.request.ExternalModelConsent ||
			string(fake.archive) != "zip-bytes" || fake.size != int64(len("zip-bytes")) {
			t.Fatalf("submit request=%+v calls=%d archive=%q size=%d", fake.request, fake.calls, fake.archive, fake.size)
		}
	})

	t.Run("version uses path project and ignores form identity", func(t *testing.T) {
		fake.calls = 0
		body, contentType := multipartBody(t, []uploadPart{
			{name: "file", filename: "v2.zip", file: []byte("version-zip")},
			{name: "project_id", value: "999"},
			{name: "owner_id", value: "999"},
			{name: "version_id", value: "999"},
			{name: "external_model_consent", value: "false"},
		})
		status, responseBody := performBody(h, consts.MethodPost, "/api/projects/321/versions", token, contentType, body)
		requireStatus(t, status, responseBody, 200)
		if fake.calls != 1 || fake.request.OwnerID != uint64(ownerID) || fake.request.ProjectID != 321 ||
			fake.request.Name != "" || fake.request.RequestKey != nil || fake.request.ExternalModelConsent ||
			string(fake.archive) != "version-zip" {
			t.Fatalf("submit request=%+v calls=%d archive=%q", fake.request, fake.calls, fake.archive)
		}
	})

	t.Run("consent defaults false", func(t *testing.T) {
		fake.calls = 0
		body, contentType := multipartBody(t, []uploadPart{
			{name: "file", filename: "consent.zip", file: []byte("consent-default")},
			{name: "name", value: "consent-default"},
		})
		status, responseBody := performBody(h, consts.MethodPost, "/api/projects", token, contentType, body)
		requireStatus(t, status, responseBody, 200)
		if fake.calls != 1 || fake.request.ExternalModelConsent {
			t.Fatalf("default consent request=%+v calls=%d", fake.request, fake.calls)
		}
	})

	t.Run("invalid forms are rejected before submit", func(t *testing.T) {
		cases := []struct {
			name    string
			path    string
			parts   []uploadPart
			content []byte
		}{
			{"missing file", "/api/projects", []uploadPart{{name: "name", value: "x"}}, nil},
			{"empty file", "/api/projects", []uploadPart{{name: "file", filename: "empty.zip"}, {name: "name", value: "x"}}, nil},
			{"missing name", "/api/projects", []uploadPart{{name: "file", filename: "x.zip", file: []byte("x")}}, nil},
			{"duplicate file", "/api/projects", []uploadPart{{name: "file", filename: "a.zip", file: []byte("a")}, {name: "file", filename: "b.zip", file: []byte("b")}, {name: "name", value: "x"}}, nil},
			{"duplicate name", "/api/projects", []uploadPart{{name: "file", filename: "x.zip", file: []byte("x")}, {name: "name", value: "a"}, {name: "name", value: "b"}}, nil},
			{"duplicate key", "/api/projects", []uploadPart{{name: "file", filename: "x.zip", file: []byte("x")}, {name: "name", value: "x"}, {name: "request_key", value: "a"}, {name: "request_key", value: "b"}}, nil},
			{"duplicate consent", "/api/projects", []uploadPart{{name: "file", filename: "x.zip", file: []byte("x")}, {name: "name", value: "x"}, {name: "external_model_consent", value: "true"}, {name: "external_model_consent", value: "false"}}, nil},
			{"bad consent", "/api/projects", []uploadPart{{name: "file", filename: "x.zip", file: []byte("x")}, {name: "name", value: "x"}, {name: "external_model_consent", value: "yes"}}, nil},
			{"blank name", "/api/projects", []uploadPart{{name: "file", filename: "x.zip", file: []byte("x")}, {name: "name", value: "   "}}, nil},
			{"empty key", "/api/projects", []uploadPart{{name: "file", filename: "x.zip", file: []byte("x")}, {name: "name", value: "x"}, {name: "request_key", value: ""}}, nil},
			{"long key", "/api/projects", []uploadPart{{name: "file", filename: "x.zip", file: []byte("x")}, {name: "name", value: "x"}, {name: "request_key", value: strings.Repeat("k", 129)}}, nil},
			{"version name", "/api/projects/321/versions", []uploadPart{{name: "file", filename: "x.zip", file: []byte("x")}, {name: "name", value: "rename"}}, nil},
			{"invalid path", "/api/projects/nope/versions", []uploadPart{{name: "file", filename: "x.zip", file: []byte("x")}}, nil},
			{"not multipart", "/api/projects", nil, []byte(`{"file":"not-a-multipart-upload"}`)},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fake.calls = 0
				var body []byte
				contentType := "application/json"
				if tc.content == nil {
					body, contentType = multipartBody(t, tc.parts)
				} else {
					body = tc.content
				}
				status, responseBody := performBody(h, consts.MethodPost, tc.path, token, contentType, body)
				requireError(t, status, responseBody, 400)
				if fake.calls != 0 {
					t.Fatalf("uploader called on invalid form: %d", fake.calls)
				}
			})
		}
	})

	t.Run("size limits are enforced", func(t *testing.T) {
		tempDir := t.TempDir()
		t.Setenv("TMP", tempDir)
		t.Setenv("TEMP", tempDir)
		fake.calls = 0
		body, contentType := multipartBody(t, []uploadPart{
			{name: "file", filename: "too-large.zip", file: make([]byte, (20<<20)+1)},
			{name: "name", value: "large"},
		})
		status, responseBody := performBody(h, consts.MethodPost, "/api/projects", token, contentType, body)
		requireError(t, status, responseBody, 413)

		fake.calls = 0
		body, contentType = multipartBody(t, []uploadPart{
			{name: "file", filename: "at-limit.zip", file: make([]byte, 20<<20)},
			{name: "name", value: "limit"},
		})
		status, responseBody = performBody(h, consts.MethodPost, "/api/projects", token, contentType, body)
		requireStatus(t, status, responseBody, 200)
		if fake.calls != 1 || fake.size != 20<<20 {
			t.Fatalf("20MiB boundary calls=%d size=%d", fake.calls, fake.size)
		}
		temporary, err := filepath.Glob(filepath.Join(tempDir, "multipart-*"))
		if err != nil {
			t.Fatal(err)
		}
		if len(temporary) != 0 {
			t.Fatalf("multipart temporary files not removed: %v", temporary)
		}

		fake.calls = 0
		body, contentType = multipartBody(t, []uploadPart{
			{name: "file", filename: "small.zip", file: []byte("x")},
			{name: "name", value: "large-request"},
			{name: "padding", file: make([]byte, (21<<20)+1)},
		})
		status, responseBody = performBody(h, consts.MethodPost, "/api/projects", token, contentType, body)
		requireError(t, status, responseBody, 413)
		if fake.calls != 0 {
			t.Fatalf("uploader called on oversized body: %d", fake.calls)
		}
	})

	t.Run("conflict busy and failure mapping", func(t *testing.T) {
		cases := []struct {
			err    error
			status int
		}{
			{repository.ErrConflict, 409},
			{repository.ErrBusy, 409},
			{repository.ErrNotFound, 404},
			{projectservice.ErrUnavailable, 503},
			{projectservice.ErrLimit, 413},
			{projectservice.ErrZIP, 400},
			{context.Canceled, 500},
			{errors.New("database password and source bytes"), 500},
		}
		for _, tc := range cases {
			t.Run(strconv.Itoa(tc.status)+"_"+strconv.Itoa(int(time.Now().UnixNano())), func(t *testing.T) {
				fake.err = tc.err
				body, contentType := multipartBody(t, []uploadPart{
					{name: "file", filename: "x.zip", file: []byte("x")},
					{name: "name", value: "x"},
				})
				status, responseBody := performBody(h, consts.MethodPost, "/api/projects", token, contentType, body)
				requireError(t, status, responseBody, tc.status)
				if strings.Contains(strings.ToLower(string(responseBody)), "password") || strings.Contains(strings.ToLower(string(responseBody)), "source bytes") {
					t.Fatalf("private error leaked: %s", responseBody)
				}
			})
		}
		fake.err = nil
	})

	t.Run("JWT failures", func(t *testing.T) {
		handler.ConfigureUpload(fake)
		fake.calls = 0
		body, contentType := multipartBody(t, []uploadPart{{name: "file", filename: "x.zip", file: []byte("x")}, {name: "name", value: "x"}})
		status, responseBody := performBody(h, consts.MethodPost, "/api/projects", "", contentType, body)
		requireError(t, status, responseBody, 401)
		wrong := signedToken(t, ownerID, "wrong-secret", time.Now().Add(time.Hour))
		status, responseBody = performBody(h, consts.MethodPost, "/api/projects", wrong, contentType, body)
		requireError(t, status, responseBody, 401)
		expired := signedToken(t, ownerID, "stage61b-test-secret", time.Now().Add(-time.Hour))
		status, responseBody = performBody(h, consts.MethodPost, "/api/projects", expired, contentType, body)
		requireError(t, status, responseBody, 401)
		if fake.calls != 0 {
			t.Fatalf("JWT failure reached uploader: %d", fake.calls)
		}
	})
}

func TestStage61BFixRejectsEncodedProjectUploads(t *testing.T) {
	const ownerID uint = 7
	config.Global.Security.JWTSecret = "stage61b-fix-test-secret"
	config.Global.Security.JWTExpiration = "1h"
	token := mustToken(t, ownerID, "owner")
	fake := &uploaderFake{result: p.SubmitResult{
		ProjectID: 1, VersionID: 2, VersionNo: 1, JobID: 3,
		VersionStatus: p.Pending, JobStatus: p.JobPending,
	}}
	handler.ConfigureUpload(fake)
	handler.ConfigureManagement(nil)
	t.Cleanup(func() { handler.ConfigureUpload(nil) })
	h := testRouter()

	for _, tc := range []struct {
		name  string
		path  string
		parts []uploadPart
	}{
		{
			"create",
			"/api/projects",
			[]uploadPart{
				{name: "file", filename: "small.zip", file: []byte("not-reached")},
				{name: "name", value: "encoded"},
				{name: "padding", value: strings.Repeat("A", 21<<20)},
			},
		},
		{
			"version",
			"/api/projects/321/versions",
			[]uploadPart{
				{name: "file", filename: "small.zip", file: []byte("not-reached")},
				{name: "padding", value: strings.Repeat("A", 21<<20)},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plain, contentType := multipartBody(t, tc.parts)
			compressed := gzipBytes(t, plain)
			if len(plain) <= 21<<20 {
				t.Fatalf("fixture body=%d does not exceed application limit", len(plain))
			}
			if len(compressed) >= 21<<20 {
				t.Fatalf("compressed fixture=%d does not bypass compressed length check", len(compressed))
			}
			fake.calls = 0
			status, body := performEncodedBody(h, consts.MethodPost, tc.path, token, contentType, "gzip", compressed)
			requireError(t, status, body, 400)
			if fake.calls != 0 {
				t.Fatalf("encoded request reached SubmitZIP: calls=%d status=%d body=%s", fake.calls, status, body)
			}
		})
	}

	plain, contentType := multipartBody(t, []uploadPart{
		{name: "file", filename: "small.zip", file: []byte("not-reached")},
		{name: "name", value: "encoded"},
	})
	for _, encoding := range []struct {
		name  string
		value string
	}{
		{"br", "br"},
		{"identity", "identity"},
		{"combined", "gzip, br"},
		{"blank", " "},
	} {
		t.Run("encoding_"+encoding.name, func(t *testing.T) {
			fake.calls = 0
			status, body := performEncodedBody(h, consts.MethodPost, "/api/projects", token, contentType, encoding.value, plain)
			requireError(t, status, body, 400)
			if fake.calls != 0 {
				t.Fatalf("content encoding %q reached SubmitZIP", encoding.value)
			}
		})
	}

	t.Run("streamed_body", func(t *testing.T) {
		fake.calls = 0
		status, body := performStreamBody(h, consts.MethodPost, "/api/projects", token, contentType, plain)
		requireError(t, status, body, 400)
		if fake.calls != 0 {
			t.Fatal("streamed body reached SubmitZIP")
		}
	})
}

func TestStage61BFixRejectsPreparsedProjectUpload(t *testing.T) {
	const ownerID uint = 7
	config.Global.Security.JWTSecret = "stage61b-fix-preparsed-secret"
	config.Global.Security.JWTExpiration = "1h"
	fake := &uploaderFake{result: p.SubmitResult{ProjectID: 1, VersionID: 2, VersionNo: 1, JobID: 3, VersionStatus: p.Pending, JobStatus: p.JobPending}}
	handler.ConfigureUpload(fake)
	t.Cleanup(func() { handler.ConfigureUpload(nil) })
	h := server.New(
		server.WithDisablePreParseMultipartForm(true),
		server.WithMaxRequestBodySize(projectservice.DefaultTransportBodyLimit()),
	)
	h.Use(appmiddleware.JWTMiddlewareWithSkipper(interviewrouter.AuthSkipper()))
	h.POST("/api/projects", func(ctx context.Context, c *app.RequestContext) {
		if _, err := c.Request.MultipartForm(); err != nil {
			c.AbortWithStatus(consts.StatusBadRequest)
			return
		}
		c.Next(ctx)
	}, handler.CreateProject)
	token := mustToken(t, ownerID, "owner")
	body, contentType := multipartBody(t, []uploadPart{
		{name: "file", filename: "small.zip", file: []byte("not-reached")},
		{name: "name", value: "pre-parsed"},
	})
	status, responseBody := performBody(h, consts.MethodPost, "/api/projects", token, contentType, body)
	requireError(t, status, responseBody, 400)
	if fake.calls != 0 {
		t.Fatal("pre-parsed upload reached SubmitZIP")
	}
}

func gzipBytes(t *testing.T, plain []byte) []byte {
	t.Helper()
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return compressed.Bytes()
}

func multipartBody(t *testing.T, parts []uploadPart) ([]byte, string) {
	t.Helper()
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	for _, part := range parts {
		if part.filename != "" || part.file != nil {
			header := make(textproto.MIMEHeader)
			header.Set("Content-Disposition", `form-data; name="`+part.name+`"; filename="`+part.filename+`"`)
			header.Set("Content-Type", "application/octet-stream")
			section, err := writer.CreatePart(header)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := section.Write(part.file); err != nil {
				t.Fatal(err)
			}
		} else if err := writer.WriteField(part.name, part.value); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes(), writer.FormDataContentType()
}

func performBody(h *server.Hertz, method, path, token, contentType string, body []byte) (int, []byte) {
	return performEncodedBody(h, method, path, token, contentType, "", body)
}

func performEncodedBody(h *server.Hertz, method, path, token, contentType, contentEncoding string, body []byte) (int, []byte) {
	headers := []ut.Header{{Key: "Content-Type", Value: contentType}}
	if token != "" {
		headers = append(headers, ut.Header{Key: "Authorization", Value: "Bearer " + token})
	}
	if contentEncoding != "" {
		headers = append(headers, ut.Header{Key: "Content-Encoding", Value: contentEncoding})
	}
	response := ut.PerformRequest(h.Engine, method, path, &ut.Body{Body: bytes.NewReader(body), Len: len(body)}, headers...)
	return response.Code, append([]byte(nil), response.Body.Bytes()...)
}

func performStreamBody(h *server.Hertz, method, path, token, contentType string, body []byte) (int, []byte) {
	headers := []ut.Header{
		{Key: "Content-Type", Value: contentType},
		{Key: "Authorization", Value: "Bearer " + token},
	}
	response := ut.PerformRequest(h.Engine, method, path, &ut.Body{Body: bytes.NewReader(body), Len: -1}, headers...)
	return response.Code, append([]byte(nil), response.Body.Bytes()...)
}

func signedToken(t *testing.T, owner uint, secret string, expires time.Time) string {
	t.Helper()
	claims := appmiddleware.JWTClaims{
		UserID: owner,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(expires),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			NotBefore: jwt.NewNumericDate(time.Now().Add(-time.Minute)),
			Issuer:    "interview-agent",
		},
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func decodeUploadEnvelope(t *testing.T, body []byte) responseEnvelope {
	t.Helper()
	var envelope responseEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope
}
