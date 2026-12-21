package middleware

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
)

const LegacyNonProjectBodyLimit = 4 << 20

// LegacyBodyLimit preserves the old 4 MiB application/transport boundary for
// non-project routes when the project pipeline raises the shared Hertz limit.
// It is not a substitute for the real proxy and network checks in D03.
func LegacyBodyLimit(limit int) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		path := string(c.Path())
		if path == "/api/projects" || strings.HasPrefix(path, "/api/projects/") {
			c.Next(ctx)
			return
		}
		if limit < 1 || c.Request.Header.ContentLength() > limit ||
			!c.Request.IsBodyStream() && len(c.Request.BodyBytes()) > limit ||
			c.Request.IsBodyStream() && c.Request.Header.ContentLength() < 0 {
			c.AbortWithStatus(consts.StatusRequestEntityTooLarge)
			return
		}
		c.Next(ctx)
	}
}
