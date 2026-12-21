package main

import (
	"testing"

	projectservice "ai-eino-interview-agent/internal/service/project"
	"github.com/cloudwego/hertz/pkg/app/server"
)

func TestStage61CHertzOptionsFollowActualProjectCapability(t *testing.T) {
	closed := server.New(hertzServerOptions("127.0.0.1", 0, false)...)
	options := closed.GetOptions()
	if options.MaxRequestBodySize != 4<<20 || options.DisablePreParseMultipartForm {
		t.Fatalf("closed project mode changed Hertz defaults: max_body=%d preparse_disabled=%v", options.MaxRequestBodySize, options.DisablePreParseMultipartForm)
	}

	enabled := server.New(hertzServerOptions("127.0.0.1", 0, true)...)
	options = enabled.GetOptions()
	if options.MaxRequestBodySize != projectservice.DefaultTransportBodyLimit() || !options.DisablePreParseMultipartForm {
		t.Fatalf("enabled project mode missing upload options: max_body=%d preparse_disabled=%v", options.MaxRequestBodySize, options.DisablePreParseMultipartForm)
	}
}
