package interviewworkflow

import (
	"context"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// Fixed mock delays characterize scheduling only. The barrier test, not these
// timings or any speed threshold, establishes correctness of parallel fan-out.
func TestSimulatedSerialParallelLatency(t *testing.T) {
	const repeats = 3
	delays := [3]time.Duration{80 * time.Millisecond, 120 * time.Millisecond, 40 * time.Millisecond}
	samples := make(map[string][]float64)
	for repeat := 0; repeat < repeats; repeat++ {
		for _, mode := range []string{"serial", "parallel"} {
			for _, phase := range []string{"assessment", "workflow"} {
				var counts [3]atomic.Int32
				var models [3]model.ToolCallingChatModel
				for role := range models {
					models[role] = &mockModel{fn: func(ctx context.Context, _ []*schema.Message) (*schema.Message, error) {
						counts[role].Add(1)
						timer := time.NewTimer(delays[role])
						defer timer.Stop()
						select {
						case <-ctx.Done():
							return nil, ctx.Err()
						case <-timer.C:
						}
						return schema.AssistantMessage([3]string{qJSON, fJSON, questionJSON}[role], nil), nil
					}}
				}
				// Construction/linking is outside the measured interval. Each trial
				// gets fresh agents; both modes use the same fixtures and delays.
				f, err := feedback.NewService(context.Background(), models[0], models[1])
				if err != nil {
					t.Fatal(err)
				}
				s, err := interviewnext.NewService(context.Background(), models[0], models[1], models[2])
				if err != nil {
					t.Fatal(err)
				}
				p, err := NewService(context.Background(), models[0], models[1], models[2])
				if err != nil {
					t.Fatal(err)
				}
				started := time.Now()
				if phase == "assessment" {
					if mode == "serial" {
						_, err = f.Assess(context.Background(), input())
					} else {
						_, err = f.AssessParallel(context.Background(), input())
					}
				} else if mode == "serial" {
					_, err = s.Run(context.Background(), input(), interviewnext.Corrective)
				} else {
					_, err = p.Run(context.Background(), input(), budget())
				}
				elapsed := time.Since(started)
				if err != nil {
					t.Fatal(err)
				}
				wantI := int32(0)
				if phase == "workflow" {
					wantI = 1
				}
				if counts[0].Load() != 1 || counts[1].Load() != 1 || counts[2].Load() != wantI {
					t.Fatal("unexpected performance-trial call counts")
				}
				key := mode + "/" + phase
				samples[key] = append(samples[key], float64(elapsed)/float64(time.Millisecond))
				t.Logf("PERF mode=%s phase=%s repeat=%d duration_ms=%.3f calls=[%d %d %d] fixed_delay_ms=[80 120 40]", mode, phase, repeat+1, float64(elapsed)/float64(time.Millisecond), counts[0].Load(), counts[1].Load(), counts[2].Load())
			}
		}
	}
	for _, key := range []string{"serial/assessment", "parallel/assessment", "serial/workflow", "parallel/workflow"} {
		values := samples[key]
		sort.Float64s(values)
		total := 0.0
		for _, x := range values {
			total += x
		}
		t.Logf("PERF_SUMMARY %s n=%d min_ms=%.3f median_ms=%.3f mean_ms=%.3f max_ms=%.3f", key, len(values), values[0], values[len(values)/2], total/float64(len(values)), values[len(values)-1])
	}
}
