package mianshi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-eino-interview-agent/chatApp/agent/interview/comprehensive"
	"ai-eino-interview-agent/chatApp/agent/interview/specialized"
	"ai-eino-interview-agent/internal/model"
	"ai-eino-interview-agent/internal/service/common"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// Exercise initialQuestion through the existing production factory and ADK;
// only user-model lookup and the HTTP model boundary are substituted.
func TestOptimizationInitialAgents(t *testing.T) {
	t.Setenv(common.APIKeySecretEnv, "compat-test-key1")
	key, err := common.EncryptAPIKey("offline-only")
	if err != nil {
		t.Fatal(err)
	}
	db, err := gorm.Open(mysql.New(mysql.Config{DSN: "unused:unused@tcp(127.0.0.1:1)/unused", SkipInitializeWithVersion: true}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	var baseURL string
	err = db.Callback().Query().Replace("gorm:query", func(tx *gorm.DB) {
		if resume, ok := tx.Statement.Dest.(*model.Resume); ok {
			*resume = model.Resume{ID: 123, UserID: 90003, Content: "离线简历项目示例"}
			tx.RowsAffected = 1
			return
		}
		dest, ok := tx.Statement.Dest.(*model.UserModel)
		if !ok {
			t.Error("unexpected query")
			return
		}
		*dest = model.UserModel{UserID: 90003, ModelKey: "offline", BaseURL: baseURL, APIKeyEncrypted: key}
		tx.RowsAffected = 1
	})
	if err != nil {
		t.Fatal(err)
	}
	model.SetDBGetter(func() *gorm.DB { return db })
	defer model.SetDBGetter(nil)
	for _, tc := range []struct{ kind, domain, instruction string }{
		{"专项面试", "Python", specialized.PythonSpecializedAgentInstruction},
		{"综合面试", "校招简历面试", comprehensive.SchoolComprehensiveAgentInstruction},
		{"综合面试", "社招简历面试", comprehensive.SocialComprehensiveAgentInstruction},
	} {
		for _, resume := range []bool{false, true} {
			t.Run(tc.domain+map[bool]string{false: "/no_resume", true: "/resume"}[resume], func(t *testing.T) {
				calls := 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls++
					var req struct {
						Messages []struct{ Role, Content string }
						Tools    []struct{ Function struct{ Name string } }
					}
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
					}
					if len(req.Messages) != 2 || req.Messages[0].Content != tc.instruction {
						t.Error("wrong system instruction")
					}
					for _, token := range []string{tc.domain, tc.kind, "123", "中等"} {
						if !strings.Contains(req.Messages[1].Content, token) {
							t.Error("missing initial context", token)
						}
					}
					if resume {
						if len(req.Tools) != 1 || req.Tools[0].Function.Name != "get_resume_info" {
							t.Error("missing resume tool")
						}
					} else if len(req.Tools) != 0 {
						t.Error("unexpected tool")
					}
					w.Header().Set("Content-Type", "application/json")
					json.NewEncoder(w).Encode(map[string]interface{}{"id": "offline", "object": "chat.completion", "choices": []interface{}{map[string]interface{}{"index": 0, "finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": `{"question_text":"项目依据是什么？"}`}}}})
				}))
				defer server.Close()
				baseURL = server.URL
				s := &InterviewSession{UserID: 90003, ResumeId: 123, HasResume: resume, Type: tc.kind, Domain: tc.domain, Difficulty: "中等"}
				engine := NewInterviewEngine(nil, nil, io.Discard)
				q, err := engine.initialQuestion(context.Background(), s)
				if err != nil || q != "项目依据是什么？" || calls != 1 {
					t.Fatal(q, err, calls)
				}
			})
		}
	}
	t.Run("校招简历与JD沿用校招智能体", func(t *testing.T) {
		jdCalls, questionCalls := 0, 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Messages []struct{ Content string }
				Tools    []json.RawMessage
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) != 2 {
				t.Error("invalid request to stub model")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			content := `{"question_text":"请解释容器调度的边界。"}`
			if strings.Contains(req.Messages[0].Content, "岗位 JD 结构解析器") {
				jdCalls++
				content = `{"targets":[
					{"name":"低优先级","priority":"normal","kind":"technical","competencies":["knowledge"]},
					{"name":"高优先级","priority":"high","kind":"technical","competencies":["knowledge"]}
				]}`
			} else {
				questionCalls++
				prompt := req.Messages[1].Content
				high, low := strings.Index(prompt, "高优先级"), strings.Index(prompt, "低优先级")
				if req.Messages[0].Content != comprehensive.SchoolComprehensiveAgentInstruction ||
					high < 0 || low < high || !strings.Contains(prompt, "离线简历项目示例") || len(req.Tools) != 0 {
					t.Errorf("invalid legacy campus prompt: %s", prompt)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "offline", "object": "chat.completion", "choices": []any{map[string]any{
					"index": 0, "finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": content},
				}},
			})
		}))
		defer server.Close()
		baseURL = server.URL
		ctx := context.Background()
		session := &InterviewSession{UserID: 90003, ResumeId: 123, HasResume: true, Domain: "校招简历面试", JobDescription: "岗位要求"}
		generate, err := campusResumeQuestionGenerator(ctx, session)
		if err != nil {
			t.Fatal(err)
		}
		for _, prompt := range []string{"首题", "下一题"} {
			if q, err := generate(ctx, prompt); err != nil || q == "" {
				t.Fatalf("question=%q err=%v", q, err)
			}
		}
		if jdCalls != 1 || questionCalls != 2 {
			t.Fatalf("JD calls=%d question calls=%d", jdCalls, questionCalls)
		}
	})
}
