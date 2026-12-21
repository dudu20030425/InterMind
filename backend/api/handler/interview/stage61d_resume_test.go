package interview

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
	"testing"

	routermiddleware "ai-eino-interview-agent/api/router/middleware"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	hertzconfig "github.com/cloudwego/hertz/pkg/common/config"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
)

func TestStage61DResumeMultipartCompatibility(t *testing.T) {
	pdf := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n")
	for _, mode := range []struct {
		name    string
		options []hertzconfig.Option
	}{
		{"legacy-default", nil},
		{"project-enabled", []hertzconfig.Option{
			server.WithDisablePreParseMultipartForm(true),
			server.WithMaxRequestBodySize(22 << 20),
		}},
	} {
		t.Run(mode.name, func(t *testing.T) {
			temp := t.TempDir()
			t.Setenv("PWD", temp)
			h := server.New(mode.options...)
			options := h.GetOptions()
			if mode.name == "legacy-default" && (options.MaxRequestBodySize != 4<<20 || options.DisablePreParseMultipartForm) {
				t.Fatalf("legacy Hertz defaults changed: max=%d preparse_disabled=%v", options.MaxRequestBodySize, options.DisablePreParseMultipartForm)
			}
			if mode.name == "project-enabled" {
				if options.MaxRequestBodySize != 22<<20 || !options.DisablePreParseMultipartForm {
					t.Fatalf("project Hertz options: max=%d preparse_disabled=%v", options.MaxRequestBodySize, options.DisablePreParseMultipartForm)
				}
				h.Use(routermiddleware.LegacyBodyLimit(routermiddleware.LegacyNonProjectBodyLimit))
			}
			h.POST("/api/resume/upload", func(ctx context.Context, c *app.RequestContext) {
				path, err := handleResumeUpload(c)
				if err != nil {
					c.String(consts.StatusBadRequest, err.Error())
					return
				}
				c.String(consts.StatusOK, path)
			})

			body, contentType := stage61dResumeForm(t, "resume.pdf", pdf, "Python")
			response := ut.PerformRequest(h.Engine, consts.MethodPost, "/api/resume/upload",
				&ut.Body{Body: bytes.NewReader(body), Len: len(body)},
				ut.Header{Key: "Content-Type", Value: contentType},
			)
			if response.Code != consts.StatusOK {
				t.Fatalf("valid resume status=%d body=%s", response.Code, response.Body.Bytes())
			}
			saved := stage61dSavedResumeFiles(t, temp)
			if len(saved) != 1 {
				t.Fatalf("saved files=%v", saved)
			}
			raw, err := os.ReadFile(saved[0])
			if err != nil || !bytes.Equal(raw, pdf) {
				t.Fatalf("saved resume bytes differ: err=%v", err)
			}
			if !strings.Contains(string(response.Body.Bytes()), filepath.Join(temp, "uploads", "resumes")) {
				t.Fatalf("saved path=%s", response.Body.Bytes())
			}
		})
	}

	t.Run("legacy-invalid-extension", func(t *testing.T) {
		temp := t.TempDir()
		t.Setenv("PWD", temp)
		h := server.New()
		h.POST("/api/resume/upload", func(ctx context.Context, c *app.RequestContext) {
			_, err := handleResumeUpload(c)
			if err != nil {
				c.String(consts.StatusBadRequest, err.Error())
				return
			}
			c.Status(consts.StatusOK)
		})
		body, contentType := stage61dResumeForm(t, "resume.txt", []byte("not a pdf"), "")
		response := ut.PerformRequest(h.Engine, consts.MethodPost, "/api/resume/upload",
			&ut.Body{Body: bytes.NewReader(body), Len: len(body)},
			ut.Header{Key: "Content-Type", Value: contentType},
		)
		if response.Code != consts.StatusBadRequest || !strings.Contains(string(response.Body.Bytes()), "只支持 PDF") {
			t.Fatalf("invalid extension status=%d body=%s", response.Code, response.Body.Bytes())
		}
		if files := stage61dSavedResumeFiles(t, temp); len(files) != 0 {
			t.Fatalf("invalid extension saved files=%v", files)
		}
	})

	t.Run("project-oversized-file", func(t *testing.T) {
		temp := t.TempDir()
		t.Setenv("PWD", temp)
		h := server.New(
			server.WithDisablePreParseMultipartForm(true),
			server.WithMaxRequestBodySize(22<<20),
		)
		h.POST("/api/resume/upload", func(ctx context.Context, c *app.RequestContext) {
			_, err := handleResumeUpload(c)
			if err != nil {
				c.String(consts.StatusBadRequest, err.Error())
				return
			}
			c.Status(consts.StatusOK)
		})
		body, contentType := stage61dResumeForm(t, "resume.pdf", make([]byte, (10<<20)+1), "")
		response := ut.PerformRequest(h.Engine, consts.MethodPost, "/api/resume/upload",
			&ut.Body{Body: bytes.NewReader(body), Len: len(body)},
			ut.Header{Key: "Content-Type", Value: contentType},
		)
		if response.Code != consts.StatusBadRequest || !strings.Contains(string(response.Body.Bytes()), "10MB") {
			t.Fatalf("oversized resume status=%d body=%s", response.Code, response.Body.Bytes())
		}
		if files := stage61dSavedResumeFiles(t, temp); len(files) != 0 {
			t.Fatalf("oversized file saved=%v", files)
		}
	})
}

func stage61dResumeForm(t *testing.T, filename string, content []byte, domain string) ([]byte, string) {
	t.Helper()
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	file, err := writer.CreateFormFile("resume", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.Copy(file, bytes.NewReader(content)); err != nil {
		t.Fatal(err)
	}
	if domain != "" {
		if err = writer.WriteField("domain", domain); err != nil {
			t.Fatal(err)
		}
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes(), writer.FormDataContentType()
}

func stage61dSavedResumeFiles(t *testing.T, root string) []string {
	t.Helper()
	dir := filepath.Join(root, "uploads", "resumes")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			out = append(out, filepath.Join(dir, entry.Name()))
		}
	}
	return out
}
