// Stage6.1A/B project routes. These are maintained manually because hz v0.9.7
// is unavailable locally; they are not represented as generator output.
package project

import (
	handler "ai-eino-interview-agent/api/handler/project"

	"github.com/cloudwego/hertz/pkg/app/server"
)

func Register(r *server.Hertz) {
	projects := r.Group("/api/projects")
	projects.POST("", handler.CreateProject)
	projects.GET("", handler.ListProjects)
	projects.GET("/:id/versions/:vid", handler.GetProjectVersion)
	projects.GET("/:id/versions", handler.ListProjectVersions)
	projects.POST("/:id/versions", handler.CreateProjectVersion)
	projects.GET("/:id", handler.GetProject)
}
