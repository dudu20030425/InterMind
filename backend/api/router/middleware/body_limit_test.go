package middleware

import (
	"bytes"
	"context"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
)

func TestStage61CLegacyRoutesKeepFourMiBBoundary(t *testing.T) {
	h := server.New()
	h.Use(LegacyBodyLimit(LegacyNonProjectBodyLimit))
	h.POST("/api/resume/upload", func(context.Context, *app.RequestContext) {})
	h.POST("/api/projects", func(context.Context, *app.RequestContext) {})

	response := ut.PerformRequest(h.Engine, consts.MethodPost, "/api/resume/upload",
		&ut.Body{Body: bytes.NewReader(make([]byte, LegacyNonProjectBodyLimit+1)), Len: LegacyNonProjectBodyLimit + 1})
	if response.Code != consts.StatusRequestEntityTooLarge {
		t.Fatalf("legacy route status=%d", response.Code)
	}

	response = ut.PerformRequest(h.Engine, consts.MethodPost, "/api/projects",
		&ut.Body{Body: bytes.NewReader(make([]byte, LegacyNonProjectBodyLimit+1)), Len: LegacyNonProjectBodyLimit + 1})
	if response.Code != consts.StatusOK {
		t.Fatalf("project route status=%d", response.Code)
	}
}
