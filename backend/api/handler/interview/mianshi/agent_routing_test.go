package mianshi

import (
	"ai-eino-interview-agent/chatApp/agent_service/interview"
	"testing"
)

func TestSelectSpecializedAgentType(t *testing.T) {
	engine := &InterviewEngine{}

	tests := []struct {
		domain string
		want   interview.InterviewAgentType
	}{
		{"Python", interview.SpecializedPython},
		{"Go", interview.SpecializedGo},
		{"Java", interview.SpecializedJava},
		{"MySQL", interview.SpecializedMySQL},
		{"Redis", interview.SpecializedRedis},
		{"MQ", interview.SpecializedMQ},
	}

	for _, tt := range tests {
		t.Run(tt.domain, func(t *testing.T) {
			session := &InterviewSession{
				Type:   "专项面试",
				Domain: tt.domain,
			}

			got := engine.selectAgentType(session)

			if got != tt.want {
				t.Errorf(
					"domain=%s: got %s, want %s",
					tt.domain, got, tt.want,
				)
			}
		})
	}
}
