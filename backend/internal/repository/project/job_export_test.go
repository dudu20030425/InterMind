package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"testing"
	"time"
)

type WorkerTestFault struct {
	AdvanceOnSQL  string
	AdvanceBy     time.Duration
	SQL           string
	After         int
	UnknownCommit bool
	BlockSQL      string
}

// Test-only controls for the existing SQL Driver. This is not a production clock
// override or an alternative job repository.
func NewWorkerTestRepository(t *testing.T, tokenHistory ...*[]string) (*MySQL, func(time.Time), func(WorkerTestFault)) {
	r, m := setup(t)
	jobClock(m)
	// Observe only committed token identities, never retain the raw token.
	if len(tokenHistory) > 0 {
		seen := map[string]bool{}
		m.observeCommit = func(tables memoryTables) {
			for _, row := range tables["opt2_import_jobs"] {
				if token, ok := row["lease_token"].(string); ok && token != "" {
					fingerprint := string(p.HashBytes([]byte(token)))
					if !seen[fingerprint] {
						seen[fingerprint] = true
						*tokenHistory[0] = append(*tokenHistory[0], fingerprint)
					}
				}
			}
		}
	}
	return r, func(now time.Time) { m.now = now.UTC().Truncate(time.Millisecond) }, func(f WorkerTestFault) {
		m.failSQL = f.SQL
		m.failAfter = f.After
		m.loseCommit = f.UnknownCommit
		m.blockSQL = f.BlockSQL
		m.advanceOnSQL = f.AdvanceOnSQL
		m.advanceBy = f.AdvanceBy
	}
}
