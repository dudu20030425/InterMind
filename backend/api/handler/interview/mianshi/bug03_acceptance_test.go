package mianshi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent/interview/specialized"
	"ai-eino-interview-agent/chatApp/agent_service/interview"
	"ai-eino-interview-agent/internal/model"
	"ai-eino-interview-agent/internal/service/common"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestBug03RoutingCompatibility(t *testing.T) {
	for _, tc := range []struct {
		typ, domain string
		want        interview.InterviewAgentType
	}{
		{"综合面试", "校招简历面试", interview.ComprehensiveSchool},
		{"综合面试", "社招简历面试", interview.ComprehensiveSocial},
		{"综合面试", "unknown", interview.ComprehensiveSocial},
		{"专项面试", "unknown", interview.SpecializedGo},
		{"专项面试", "python", interview.SpecializedGo},
		{"专项面试", "PYTHON", interview.SpecializedGo},
	} {
		t.Run(tc.typ+tc.domain, func(t *testing.T) {
			if got := (&InterviewEngine{}).selectAgentType(&InterviewSession{Type: tc.typ, Domain: tc.domain}); got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
		})
	}
	for _, resume := range []bool{false, true} {
		a, err := interview.NewInterviewAgentService(90003).GetInterviewAgent("unknown", resume)
		if a != nil || err == nil || err.Error() != "unknown interview agent type: unknown" {
			t.Fatalf("unknown factory: %v %v", a, err)
		}
	}
}

// Real factory, OpenAI adapter, ADK Agent/Runner and engine parser. Only the
// GORM query callback is substituted; no SQL connection or real key is used.
// Not parallel: SetDBGetter is process-global and restored after this test.
func TestBug03RealPythonAgent(t *testing.T) {
	t.Setenv(common.APIKeySecretEnv, string(make([]byte, 16)))
	key, err := common.EncryptAPIKey("mock-only-bug03-key")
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
	if err = db.Callback().Query().Replace("gorm:query", func(tx *gorm.DB) {
		dest, ok := tx.Statement.Dest.(*model.UserModel)
		if !ok {
			tx.AddError(fmt.Errorf("unexpected database query: %T", tx.Statement.Dest))
			return
		}
		if !strings.Contains(fmt.Sprint(tx.Statement.Clauses["WHERE"]), "90003") {
			tx.AddError(fmt.Errorf("wrong user query"))
			return
		}
		*dest = model.UserModel{UserID: 90003, ModelKey: "bug03-mock", BaseURL: baseURL, APIKeyEncrypted: key}
		tx.RowsAffected = 1
	}); err != nil {
		t.Fatal(err)
	}
	model.SetDBGetter(func() *gorm.DB { return db })
	defer model.SetDBGetter(nil)
	for _, resume := range []bool{false, true} {
		for _, tc := range []struct{ name, content, wantError string }{
			{"valid", `{"question_text":"请解释 Python GIL 的作用。"}`, ""},
			{"empty", `{"question_text":""}`, "empty question 1"},
			{"invalid", `not JSON`, "invalid character"},
		} {
			t.Run(fmt.Sprintf("resume_%v/%s", resume, tc.name), func(t *testing.T) {
				var captured []json.RawMessage
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/chat/completions" {
						t.Errorf("unexpected model path: %s", r.URL.Path)
					}
					raw, e := io.ReadAll(r.Body)
					if e != nil {
						t.Error(e)
					}
					captured = append(captured, json.RawMessage(raw))
					var req struct {
						Model    string                           `json:"model"`
						Messages []struct{ Role, Content string } `json:"messages"`
						Tools    []struct {
							Function struct{ Name string } `json:"function"`
						} `json:"tools"`
					}
					if e = json.Unmarshal(raw, &req); e != nil {
						t.Error(e)
					}
					if req.Model != "bug03-mock" {
						t.Error("user model not used")
					}
					found := false
					for _, m := range req.Messages {
						if m.Role == "system" && m.Content == specialized.PythonSpecializedAgentInstruction {
							found = true
						}
					}
					if !found {
						t.Error("Python instruction absent from actual HTTP request")
					}
					if resume {
						if len(req.Tools) != 1 || req.Tools[0].Function.Name != "get_resume_info" {
							t.Errorf("resume tools: %+v", req.Tools)
						}
					} else if len(req.Tools) != 0 {
						t.Error("unexpected resume tool")
					}
					w.Header().Set("Content-Type", "application/json")
					json.NewEncoder(w).Encode(map[string]interface{}{"id": "bug03", "object": "chat.completion", "model": "bug03-mock", "choices": []interface{}{map[string]interface{}{"index": 0, "finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": tc.content}}}})
				}))
				defer server.Close()
				baseURL = server.URL
				svc := interview.NewInterviewAgentService(90003)
				agent, e := svc.GetInterviewAgent(interview.SpecializedPython, resume)
				if e != nil {
					t.Fatal(e)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if agent.Name(ctx) != "PythonSpecializedAgent" || agent.Description(ctx) != "Python 专项面试官智能体，专注于评估候选人的 Python 专业技能和工程实践能力" {
					t.Fatal("wrong agent metadata")
				}
				sm := &SessionManager{sessions: make(map[string]*InterviewSession)}
				s := sm.CreateSession(90003, 90003, 0, resume, "", "专项面试", "Python", "中等")
				s.SetCancel(cancel)
				engine := NewInterviewEngine(sm, &recordStub{}, io.Discard)
				saved := 0
				engine.save = func(_ context.Context, d *model.InterviewDialogue) error { saved++; return nil }
				engine.writer = eventWriter{write: func(event string) error {
					if strings.Contains(event, "event: question\n") {
						if !strings.Contains(event, "Python GIL") {
							t.Error("question not displayed in SSE")
						}
						if e := sm.SubmitAnswer(s.SessionID, 1, "合成测试回答"); e != nil {
							t.Error(e)
						}
						s.BeginEnd()
					}
					return nil
				}}
				e = engine.run(ctx, s) // generate is nil: real factory, Runner and production JSON parsing.
				if tc.wantError == "" {
					if e != nil || saved != 1 {
						t.Fatalf("valid: err=%v saved=%d", e, saved)
					}
				} else if e == nil || !strings.Contains(e.Error(), tc.wantError) || saved != 0 {
					t.Fatalf("negative: err=%v saved=%d", e, saved)
				}
				if len(captured) != 1 {
					t.Fatalf("model request count=%d", len(captured))
				}
				if dir := os.Getenv("BUG03_EVIDENCE_DIR"); dir != "" {
					raw, _ := json.MarshalIndent(captured, "", "  ")
					if e := os.WriteFile(filepath.Join(dir, fmt.Sprintf("model-resume-%v-%s.json", resume, tc.name)), raw, 0600); e != nil {
						t.Fatal(e)
					}
				}
			})
		}
	}
}
