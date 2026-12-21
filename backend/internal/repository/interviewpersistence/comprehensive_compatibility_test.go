package interviewpersistence_test

import (
	"context"
	"strings"
	"testing"

	"ai-eino-interview-agent/chatApp/agent/interview/comprehensive"
	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	"github.com/cloudwego/eino/schema"
)

// Real Engine -> composed/hybrid service -> real ADK evaluators/interviewer ->
// repository/restore/report readiness. Only external I/O uses existing fixtures.
func TestComprehensiveCompatibilityFullChains(t *testing.T) {
	for _, domain := range []string{"校招简历面试", "社招简历面试"} {
		for _, hybrid := range []bool{false, true} {
			name := domain + "/composed"
			if hybrid {
				name = domain + "/hybrid"
			}
			t.Run(name, func(t *testing.T) {
				h := newHybridHarness(t, []string{"项目使用了未被知识库覆盖的技术。", "我知道了"})
				x := h.x
				x.s.Type, x.s.Domain = "综合面试", domain
				initial := x.options.GenerateInitial
				x.options.GenerateInitial = func(ctx context.Context, prompt string) (string, error) {
					if !strings.Contains(prompt, domain) || !strings.Contains(prompt, "综合面试") {
						t.Error("initial context missing", prompt)
					}
					return initial(ctx, prompt)
				}
				want := comprehensive.SchoolComprehensiveAgentInstruction
				if domain == "社招简历面试" {
					want = comprehensive.SocialComprehensiveAgentInstruction
				}
				next := h.interviewer.reply
				h.interviewer.reply = func(ctx context.Context, msg []*schema.Message) (string, error) {
					if msg[0].Content != want || !strings.Contains(msg[1].Content, domain) {
						t.Error("wrong interviewer/context")
					}
					return next(ctx, msg)
				}
				quality := h.q.reply
				h.q.reply = func(ctx context.Context, msg []*schema.Message) (string, error) {
					if !strings.Contains(msg[1].Content, domain) {
						t.Error("quality domain lost")
					}
					return quality(ctx, msg)
				}
				if !hybrid {
					f := &hybridModel{reply: func(_ context.Context, msg []*schema.Message) (string, error) {
						if !strings.Contains(msg[1].Content, domain) {
							t.Error("fact domain lost")
						}
						return `{"status":"no_checkable_claims","claims":[]}`, nil
					}}
					svc, err := interviewworkflow.NewService(context.Background(), h.q, f, h.interviewer)
					if err != nil {
						t.Fatal(err)
					}
					x.options.Hybrid, x.options.Pipeline = nil, svc
				}
				x.run(t)
				status, count, _, err := x.s.Snapshot()
				if err != nil || status != "completed" || count != 2 || x.first != 1 || x.saves != 2 || x.sends != 2 || x.reports != 1 {
					t.Fatal(status, count, err, x.first, x.saves, x.sends, x.reports)
				}
				if h.q.calls.Load() != 2 || h.interviewer.calls.Load() != 1 {
					t.Fatal("model calls", h.q.calls.Load(), h.interviewer.calls.Load())
				}
				l := x.load(t)
				if !l.State.Ended || len(l.Sources.Runs) != 2 {
					t.Fatal("unfinished state")
				}
				for _, run := range l.Sources.Runs {
					if run.Input.Domain != domain {
						t.Fatal("persisted domain lost")
					}
					for _, claim := range run.Fact.Value.Claims {
						if claim.Verdict == ie.VerdictIncorrect {
							t.Fatal("uncovered claim marked incorrect")
						}
					}
				}
				reopened := repo.ReopenOfflineRepository(t, x.r)
				restored, err := reopened.LoadOwned(context.Background(), x.key)
				if err != nil || !restored.State.Ended || restored.Sources.Runs[0].Input.Domain != domain {
					t.Fatal("restore", err)
				}
			})
		}
	}
}
