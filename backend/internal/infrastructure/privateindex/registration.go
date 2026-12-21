package privateindex

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
)

type Registration struct {
	Target               p.IndexTarget
	Embedding            p.EmbeddingSpec
	Database, Collection string
}

var name = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

func (r Registration) Valid() bool {
	return r.Target.Valid() && r.Embedding.Validate() == nil && name.MatchString(r.Database) && name.MatchString(r.Collection) && len(r.Collection) > 13 && r.Collection[:13] == "private_code_"
}

var outputFields = []string{"id", "chunk_id", "owner_id", "project_id", "project_version_id", "build_id", "manifest_hash", "embedding_input_hash", "embedding_profile"}

func filter(b p.IndexBuild) string {
	return fmt.Sprintf(`owner_id == "%s" && project_id == "%s" && project_version_id == "%s" && build_id == "%s"`, strconv.FormatUint(b.Scope.OwnerID, 10), strconv.FormatUint(b.Scope.ProjectID, 10), strconv.FormatUint(b.Scope.VersionID, 10), b.BuildID)
}
func backendError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return d.ErrExecution
}
