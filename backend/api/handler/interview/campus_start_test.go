package interview

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"ai-eino-interview-agent/api/handler/interview/mianshi"
	mianshiapi "ai-eino-interview-agent/api/model/mianshi"
	"ai-eino-interview-agent/chatApp/contract/interviewpersist"
	state "ai-eino-interview-agent/internal/repository/interviewpersistence"
	project "ai-eino-interview-agent/internal/repository/project"
	"ai-eino-interview-agent/internal/service/interviewpersistence"
)

var errCampusFirstPlan = errors.New("first-plan stub reached")

type campusWireConn struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *campusWireConn) Read([]byte) (int, error) { return 0, io.EOF }
func (c *campusWireConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}
func (c *campusWireConn) Close() error                     { return nil }
func (c *campusWireConn) LocalAddr() net.Addr              { return nil }
func (c *campusWireConn) RemoteAddr() net.Addr             { return nil }
func (c *campusWireConn) SetDeadline(time.Time) error      { return nil }
func (c *campusWireConn) SetReadDeadline(time.Time) error  { return nil }
func (c *campusWireConn) SetWriteDeadline(time.Time) error { return nil }
func (c *campusWireConn) Peek(int) ([]byte, error)         { return nil, io.EOF }
func (c *campusWireConn) Skip(int) error                   { return nil }
func (c *campusWireConn) Release() error                   { return nil }
func (c *campusWireConn) Len() int                         { c.mu.Lock(); defer c.mu.Unlock(); return c.buf.Len() }
func (c *campusWireConn) ReadByte() (byte, error)          { return 0, io.EOF }
func (c *campusWireConn) ReadBinary(int) ([]byte, error)   { return nil, io.EOF }
func (c *campusWireConn) Malloc(n int) ([]byte, error)     { return make([]byte, n), nil }
func (c *campusWireConn) WriteBinary(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(b)
}
func (c *campusWireConn) Flush() error                        { return nil }
func (c *campusWireConn) SetReadTimeout(time.Duration) error  { return nil }
func (c *campusWireConn) SetWriteTimeout(time.Duration) error { return nil }
func (c *campusWireConn) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

type campusEntryFactory struct {
	request     mianshi.ProjectOptimizationRequest
	firstPrompt string
}

type campusEntryRepo struct {
	state.Repository
	loaded state.LoadedSession
}

func (r *campusEntryRepo) LoadOwned(context.Context, state.OwnerKey) (state.LoadedSession, error) {
	loaded := r.loaded
	r.loaded = state.LoadedSession{}
	if loaded.Project == nil {
		return loaded, errCampusFirstPlan
	}
	return loaded, nil
}

type campusEntryPipeline struct{ interviewpersistence.Pipeline }
type campusEntryTransport struct{ mianshi.QuestionTransport }

func (f *campusEntryFactory) BuildProjectInterview(_ context.Context, req mianshi.ProjectOptimizationRequest) (mianshi.OptimizationOptions, error) {
	f.request = req
	return mianshi.OptimizationOptions{
		Enabled: true, Pipeline: &campusEntryPipeline{}, Transport: &campusEntryTransport{},
		Repository: &campusEntryRepo{loaded: state.LoadedSession{
			Project:  req.Binding,
			Snapshot: interviewpersist.SnapshotDTO{TotalLimit: 20, DefaultFollowUpLimit: 2},
		}},
		GenerateInitial: func(_ context.Context, prompt string) (string, error) {
			f.firstPrompt = prompt
			return "", errCampusFirstPlan
		},
	}, nil
}

func TestCampusStartHTTPInputsAndFirstPlan(t *testing.T) {
	t.Cleanup(func() {
		mianshi.ConfigureProjectInterviewRuntime(nil)
		mianshi.ConfigureProjectOptimizationFactory(nil)
	})
	for _, tc := range []struct {
		name               string
		resume, jd, source bool
	}{
		{"empty", false, false, false},
		{"JD only", false, true, false},
		{"resume only", true, false, false},
		{"resume and JD", true, true, false},
		{"project only", false, false, true},
		{"project and JD", false, true, true},
		{"resume and project", true, false, true},
		{"all three", true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			const pid, vid = "9007199254740993", "9007199254740995"
			body := map[string]interface{}{"type": "综合面试", "domain": "校招简历面试", "difficulty": "中等"}
			var resumeID uint64
			var jd string
			if tc.resume {
				resumeID = 31
				body["resume_id"] = resumeID
			}
			if tc.jd {
				jd = "Go 开发"
				body["job_description"] = " " + jd + "\n"
			}
			if tc.source {
				body["project_id"], body["version_id"] = pid, vid
			}
			runtime := &stage63RuntimeStub{value: stage63Binding(1, 9007199254740993, 9007199254740995)}
			factory := &campusEntryFactory{}
			mianshi.ConfigureProjectInterviewRuntime(runtime)
			mianshi.ConfigureProjectOptimizationFactory(factory)
			records := &stage63RecordStub{id: 401}
			if !tc.source {
				// Stop accepted ordinary requests at the first DB write. The
				// ordinary engine is tested independently with a stub generator.
				records.err = errCampusFirstPlan
			}
			c := requestContext(t, body)
			var wire *campusWireConn
			if tc.source {
				wire = &campusWireConn{}
				c.SetConn(wire)
			}
			startMianshiStream(ctx, c, records)
			if !tc.source {
				wantStatus, wantRecords := http.StatusBadRequest, 0
				if tc.resume {
					wantStatus, wantRecords = http.StatusInternalServerError, 1
				}
				if c.Response.StatusCode() != wantStatus || records.calls != wantRecords ||
					runtime.calls != 0 || factory.request.Binding != nil {
					t.Fatalf("status=%d record calls=%d project calls=%d", c.Response.StatusCode(), records.calls, runtime.calls)
				}
				return
			}
			if wire == nil {
				t.Fatal("campus project request did not install a Hertz stream")
			}
			req := factory.request
			if c.Response.StatusCode() != http.StatusOK || factory.firstPrompt == "" ||
				runtime.calls != 1 || runtime.persistCalls != 1 || records.calls != 1 ||
				req.Binding == nil || *req.Binding != *runtime.value || req.UserID != 1 ||
				req.ResumeID != resumeID || req.JobDescription != jd || req.Type != "综合面试" {
				t.Fatalf("first-plan request=%+v status=%d", req, c.Response.StatusCode())
			}
			mianshi.GetGlobalSessionManager().DeleteSession(req.SessionID)
		})
	}
}

func TestCampusStartDoesNotDropExplicitProject(t *testing.T) {
	factory := &campusEntryFactory{}
	mianshi.ConfigureProjectOptimizationFactory(factory)
	t.Cleanup(func() {
		mianshi.ConfigureProjectInterviewRuntime(nil)
		mianshi.ConfigureProjectOptimizationFactory(nil)
	})
	for _, test := range []struct {
		err  error
		want int
	}{
		{project.ErrNotFound, 404},
		{project.ErrNotReady, 409},
	} {
		runtime := &stage63RuntimeStub{value: stage63Binding(1, 11, 12), err: test.err}
		mianshi.ConfigureProjectInterviewRuntime(runtime)
		records := &stage63RecordStub{id: 401}
		c := requestContext(t, map[string]interface{}{
			"type": "综合面试", "domain": "校招简历面试", "difficulty": "中等",
			"resume_id": 31, "project_id": "11", "version_id": "12",
		})
		startMianshiStream(context.Background(), c, records)
		if c.Response.StatusCode() != test.want || records.calls != 0 ||
			runtime.calls != 1 || factory.request.Binding != nil {
			t.Fatalf("status=%d records=%d runtime=%d", c.Response.StatusCode(), records.calls, runtime.calls)
		}
	}
}

func TestCampusDispatchPreservesOpt1Core(t *testing.T) {
	jd := "Go 开发"
	for _, tc := range []struct {
		name string
		req  mianshiapi.MianshiStartInterviewRequest
		want bool
	}{
		{
			name: "campus resume only stays on Opt1 Core",
			req:  mianshiapi.MianshiStartInterviewRequest{Type: "综合面试", Domain: "校招简历面试"},
			want: true,
		},
		{
			name: "campus resume and JD uses campus generator",
			req: mianshiapi.MianshiStartInterviewRequest{
				Type: "综合面试", Domain: "校招简历面试", JobDescription: &jd,
			},
			want: false,
		},
		{
			name: "campus project goes to project factory",
			req: mianshiapi.MianshiStartInterviewRequest{
				Type: "综合面试", Domain: "校招简历面试",
				ProjectID: stage63String("11"), VersionID: stage63String("12"), JobDescription: &jd,
			},
			want: false,
		},
		{
			name: "Python specialized stays on Opt1 Core",
			req: mianshiapi.MianshiStartInterviewRequest{
				Type: "专项面试", Domain: "Python", JobDescription: &jd,
			},
			want: true,
		},
		{
			name: "social interview stays on Opt1 Core",
			req: mianshiapi.MianshiStartInterviewRequest{
				Type: "综合面试", Domain: "社招简历面试", JobDescription: &jd,
			},
			want: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldDispatchOpt1Core(tc.req); got != tc.want {
				t.Fatalf("dispatch=%t want %t", got, tc.want)
			}
		})
	}
}
