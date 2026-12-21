package interviewworkflow

import (
	"ai-eino-interview-agent/chatApp/agent/interview/comprehensive"
	"ai-eino-interview-agent/chatApp/agent/interview/specialized"
	"context"
	"strings"
	"testing"
)

func TestSupportedInterviewerGenerateNext(t *testing.T) {
	for _, tc := range []struct{ domain, instruction string }{
		{"Python", specialized.PythonSpecializedAgentInstruction},
		{"校招简历面试", comprehensive.SchoolComprehensiveAgentInstruction},
		{"社招简历面试", comprehensive.SocialComprehensiveAgentInstruction},
	} {
		t.Run(tc.domain, func(t *testing.T) {
			h := setup(t, [3]string{qJSON, fJSON, questionJSON}, [3]error{}, false)
			in := input()
			in.Domain = tc.domain
			out, err := h.svc.Run(context.Background(), in, budget())
			if err != nil || !out.Generated() {
				t.Fatal(out, err)
			}
			for i := 0; i < 3; i++ {
				c := recv(t, h.captures)
				if !strings.Contains(c.messages[1].Content, tc.domain) {
					t.Error("domain lost")
				}
				if c.role == 2 && c.messages[0].Content != tc.instruction {
					t.Error("wrong next agent")
				}
			}
		})
	}
}
