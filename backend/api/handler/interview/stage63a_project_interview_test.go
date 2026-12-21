package interview

import (
	"context"
	"errors"
	"testing"

	"ai-eino-interview-agent/api/handler/interview/mianshi"
	interviewsapi "ai-eino-interview-agent/api/model/interviews"
	mianshiapi "ai-eino-interview-agent/api/model/mianshi"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	p "ai-eino-interview-agent/internal/domain/project"
	interviewpersist "ai-eino-interview-agent/internal/repository/interviewpersistence"
	repository "ai-eino-interview-agent/internal/repository/project"
	interviewservice "ai-eino-interview-agent/internal/service/interviews"
	projectservice "ai-eino-interview-agent/internal/service/project"
)

type stage63RecordStub struct {
	interviewservice.InterviewManager
	calls       int
	updateCalls int
	id          uint64
	err         error
	afterCreate func()
}

func (s *stage63RecordStub) CreateInterviewRecord(_ context.Context, _ *interviewsapi.InterviewRecordDTO) (uint64, error) {
	s.calls++
	if s.afterCreate != nil {
		s.afterCreate()
	}
	return s.id, s.err
}

func (s *stage63RecordStub) UpdateInterviewRecord(_ context.Context, _ *interviewsapi.InterviewRecordDTO) error {
	s.updateCalls++
	return nil
}

type stage63RuntimeStub struct {
	calls        int
	owner        uint64
	pid          uint64
	vid          uint64
	value        *fv.TrustedProjectBinding
	err          error
	persistCalls int
	persistErr   error
}

func (s *stage63RuntimeStub) ResolveVersion(_ context.Context, owner, projectID, versionID uint64) (*fv.TrustedProjectBinding, error) {
	s.calls++
	s.owner, s.pid, s.vid = owner, projectID, versionID
	copy := *s.value
	return &copy, s.err
}

func (s *stage63RuntimeStub) PersistSession(_ context.Context, _ uint64, _ uint64, _ string, _ *fv.TrustedProjectBinding) error {
	s.persistCalls++
	return s.persistErr
}

func stage63String(value string) *string { return &value }

func stage63Request(projectID, versionID *string) mianshiapi.MianshiStartInterviewRequest {
	return mianshiapi.MianshiStartInterviewRequest{
		Type:       "专项面试",
		Domain:     "Python",
		Difficulty: "中等",
		ProjectID:  projectID,
		VersionID:  versionID,
	}
}

func stage63Binding(owner, projectID, versionID uint64) *fv.TrustedProjectBinding {
	return &fv.TrustedProjectBinding{
		OwnerID:              owner,
		ProjectID:            projectID,
		VersionID:            versionID,
		SnapshotBuildID:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		SnapshotManifestHash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Fixture:              true,
	}
}

type stage63BindingRepositoryStub struct {
	snapshot p.VersionJob
	build    p.IndexBuild
}

func (s *stage63BindingRepositoryStub) GetVersionJob(_ context.Context, _ p.Scope) (p.VersionJob, error) {
	return s.snapshot, nil
}

func (s *stage63BindingRepositoryStub) ResolveFixtureIndex(_ context.Context, _ p.Scope) (p.IndexBuild, error) {
	return s.build, nil
}

type stage63SessionStoreStub struct {
	owner   interviewpersist.OwnerKey
	command interviewpersist.CreateCommand
}

func (s *stage63SessionStoreStub) CreateOwnedForReport(
	_ context.Context,
	owner interviewpersist.OwnerKey,
	command interviewpersist.CreateCommand,
) (interviewpersist.CommitReceipt, error) {
	s.owner, s.command = owner, command
	return interviewpersist.CommitReceipt{CommandID: command.CommandID}, nil
}

func TestStage63AOrdinaryInterviewRemainsProjectFree(t *testing.T) {
	records := &stage63RecordStub{id: 101}
	runtime := &stage63RuntimeStub{value: stage63Binding(1, 11, 12)}
	req := stage63Request(nil, nil)
	session, recordID, err := prepareMianshiStart(context.Background(), &req, 1, records, runtime)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mianshi.GetGlobalSessionManager().DeleteSession(session.SessionID) })
	if runtime.calls != 0 || records.calls != 1 || recordID != 101 || session.ProjectBinding() != nil {
		t.Fatalf("ordinary interview changed: runtime=%d records=%d record=%d binding=%#v", runtime.calls, records.calls, recordID, session.ProjectBinding())
	}
}

func TestStage63AHandlerResolvesLargeStringIDsAndFixesSelectedVersion(t *testing.T) {
	const projectID = uint64(9007199254740993)
	const versionID = uint64(9007199254740995)
	records := &stage63RecordStub{id: 102}
	binding := stage63Binding(1, projectID, versionID)
	runtime := &stage63RuntimeStub{value: binding}
	req := stage63Request(stage63String("9007199254740993"), stage63String("9007199254740995"))
	session, _, err := prepareMianshiStart(context.Background(), &req, 1, records, runtime)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mianshi.GetGlobalSessionManager().DeleteSession(session.SessionID) })
	if runtime.owner != 1 || runtime.pid != projectID || runtime.vid != versionID || runtime.calls != 1 {
		t.Fatalf("resolver input changed: %#v", runtime)
	}
	if runtime.persistCalls != 1 {
		t.Fatalf("project session persistence calls=%d", runtime.persistCalls)
	}
	bound := session.ProjectBinding()
	if bound == nil || bound.ProjectID != projectID || bound.VersionID != versionID {
		t.Fatalf("session binding = %#v", bound)
	}
	binding.VersionID++
	if session.ProjectBinding().VersionID != versionID {
		t.Fatal("session binding changed after resolver value mutation")
	}
	if session.BindProject(stage63Binding(1, projectID, versionID+2)) {
		t.Fatal("project binding was replaced")
	}
	if session.ProjectBinding().VersionID != versionID {
		t.Fatal("selected V1 was replaced by a later version")
	}
}

func TestStage63AHTTPRequestBindingPreservesLargeProjectIDs(t *testing.T) {
	c := requestContext(t, map[string]interface{}{
		"type":       "专项面试",
		"domain":     "Python",
		"difficulty": "中等",
		"project_id": "9007199254740993",
		"version_id": "9007199254740995",
	})
	var req mianshiapi.MianshiStartInterviewRequest
	if err := c.BindAndValidate(&req); err != nil {
		t.Fatal(err)
	}
	if req.ProjectID == nil || *req.ProjectID != "9007199254740993" ||
		req.VersionID == nil || *req.VersionID != "9007199254740995" {
		t.Fatalf("bound request = %#v", req)
	}
	records := &stage63RecordStub{id: 104}
	runtime := &stage63RuntimeStub{value: stage63Binding(1, 9007199254740993, 9007199254740995)}
	session, _, err := prepareMianshiStart(context.Background(), &req, 1, records, runtime)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mianshi.GetGlobalSessionManager().DeleteSession(session.SessionID) })
	if runtime.pid != 9007199254740993 || runtime.vid != 9007199254740995 {
		t.Fatalf("parsed IDs lost precision: %d/%d", runtime.pid, runtime.vid)
	}
}

func TestStage63ARealEntryPersistsBindingThroughProjectRuntime(t *testing.T) {
	scope := p.Scope{OwnerID: 1, ProjectID: 9007199254740993, VersionID: 9007199254740995}
	buildID := p.HashBytes([]byte("stage63a-fix-build"))
	manifest := p.HashBytes([]byte("stage63a-fix-manifest"))
	versions := &stage63BindingRepositoryStub{
		snapshot: p.VersionJob{
			Version: p.ProjectVersion{ProjectID: scope.ProjectID, VersionID: scope.VersionID, Status: p.Ready},
			Job:     p.ImportJob{OwnerID: scope.OwnerID, ProjectID: scope.ProjectID, VersionID: scope.VersionID, Status: p.JobSucceeded},
		},
		build: p.IndexBuild{
			Scope: scope, BuildID: buildID, ManifestHash: manifest,
			Target: p.IndexTarget{Name: "fixture", Fixture: true},
		},
	}
	resolver, err := projectservice.NewInterviewBindingResolver(versions)
	if err != nil {
		t.Fatal(err)
	}
	store := &stage63SessionStoreStub{}
	runtime, err := projectservice.NewProjectInterviewRuntime(resolver, store)
	if err != nil {
		t.Fatal(err)
	}
	records := &stage63RecordStub{id: 108}
	req := stage63Request(stage63String("9007199254740993"), stage63String("9007199254740995"))
	session, recordID, err := prepareMianshiStart(context.Background(), &req, 1, records, runtime)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mianshi.GetGlobalSessionManager().DeleteSession(session.SessionID) })
	if session.ProjectBinding() == nil || store.command.Project == nil ||
		store.command.CommandID != "engine:create" || store.owner.ReportID != recordID ||
		store.owner.SessionID != session.SessionID || *store.command.Project != *session.ProjectBinding() {
		t.Fatalf("entry persistence wiring owner=%#v command=%#v session=%#v", store.owner, store.command, session.ProjectBinding())
	}
}

func TestStage63AStartHandlerRejectsInvalidOrClosedProjectBeforeStreaming(t *testing.T) {
	mianshi.ConfigureProjectInterviewRuntime(nil)
	t.Cleanup(func() { mianshi.ConfigureProjectInterviewRuntime(nil) })
	tests := []struct {
		name string
		body map[string]interface{}
		want int
	}{
		{
			name: "partial project IDs",
			body: map[string]interface{}{
				"type": "专项面试", "domain": "Python", "difficulty": "中等",
				"project_id": "11",
			},
			want: 400,
		},
		{
			name: "project runtime closed",
			body: map[string]interface{}{
				"type": "专项面试", "domain": "Python", "difficulty": "中等",
				"project_id": "11", "version_id": "12",
			},
			want: 503,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := requestContext(t, test.body)
			StartMianshiStream(context.Background(), c)
			if c.Response.StatusCode() != test.want {
				t.Fatalf("got %d body=%s", c.Response.StatusCode(), c.Response.Body())
			}
		})
	}
}

func TestStage63AHandlerRejectsProjectIntentBeforeRecordCreation(t *testing.T) {
	tests := []struct {
		name       string
		projectID  *string
		versionID  *string
		runtime    *stage63RuntimeStub
		closed     bool
		cancel     bool
		wantStatus int
	}{
		{"partial ids", stage63String("11"), nil, &stage63RuntimeStub{value: stage63Binding(1, 11, 12)}, false, false, 400},
		{"foreign project", stage63String("11"), stage63String("12"), &stage63RuntimeStub{value: stage63Binding(1, 11, 12), err: repository.ErrNotFound}, false, false, 404},
		{"version not ready", stage63String("11"), stage63String("12"), &stage63RuntimeStub{value: stage63Binding(1, 11, 12), err: repository.ErrNotReady}, false, false, 409},
		{"runtime closed", stage63String("11"), stage63String("12"), &stage63RuntimeStub{value: stage63Binding(1, 11, 12)}, true, false, 503},
		{"request canceled", stage63String("11"), stage63String("12"), &stage63RuntimeStub{value: stage63Binding(1, 11, 12)}, false, true, 503},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			records := &stage63RecordStub{id: 103}
			ctx, cancel := context.WithCancel(context.Background())
			if test.cancel {
				cancel()
			}
			req := stage63Request(test.projectID, test.versionID)
			var runtime mianshi.ProjectInterviewRuntime = test.runtime
			if test.closed {
				runtime = nil
			}
			session, _, err := prepareMianshiStart(ctx, &req, 1, records, runtime)
			cancel()
			var requestErr *projectInterviewError
			if !errors.As(err, &requestErr) || requestErr.status != test.wantStatus {
				t.Fatalf("got %v want status %d", err, test.wantStatus)
			}
			if records.calls != 0 || session != nil {
				t.Fatalf("rejected request created record/session: calls=%d session=%#v", records.calls, session)
			}
			if test.runtime != nil && test.cancel && test.runtime.calls != 0 {
				t.Fatal("canceled request reached resolver")
			}
		})
	}
}

func TestStage63ARecordFailureDoesNotCreateProjectSession(t *testing.T) {
	records := &stage63RecordStub{err: errors.New("record unavailable")}
	runtime := &stage63RuntimeStub{value: stage63Binding(1, 11, 12)}
	req := stage63Request(stage63String("11"), stage63String("12"))
	session, _, err := prepareMianshiStart(context.Background(), &req, 1, records, runtime)
	if err == nil || session != nil || records.calls != 1 || runtime.calls != 1 {
		t.Fatalf("record failure state: err=%v session=%#v records=%d runtime=%d", err, session, records.calls, runtime.calls)
	}
}

func TestStage63APersistenceFailureRejectsProjectInterview(t *testing.T) {
	records := &stage63RecordStub{id: 106}
	runtime := &stage63RuntimeStub{
		value:      stage63Binding(1, 11, 12),
		persistErr: errors.New("state repository unavailable"),
	}
	req := stage63Request(stage63String("11"), stage63String("12"))
	session, _, err := prepareMianshiStart(context.Background(), &req, 1, records, runtime)
	var requestErr *projectInterviewError
	if !errors.As(err, &requestErr) || requestErr.status != 503 ||
		session != nil || runtime.persistCalls != 1 || records.updateCalls != 1 {
		t.Fatalf("persistence failure state: err=%v session=%#v persist=%d update=%d", err, session, runtime.persistCalls, records.updateCalls)
	}
}

func TestStage63AUnsupportedTypeOrDomainIsRejectedBeforeRecordCreation(t *testing.T) {
	records := &stage63RecordStub{id: 107}
	runtime := &stage63RuntimeStub{value: stage63Binding(1, 11, 12)}
	req := stage63Request(stage63String("11"), stage63String("12"))
	req.Domain = "Go"
	session, _, err := prepareMianshiStart(context.Background(), &req, 1, records, runtime)
	var requestErr *projectInterviewError
	if !errors.As(err, &requestErr) || requestErr.status != 409 ||
		session != nil || records.calls != 0 || runtime.persistCalls != 0 {
		t.Fatalf("unsupported project type state: err=%v session=%#v records=%d persist=%d", err, session, records.calls, runtime.persistCalls)
	}
}

func TestStage63ACancellationDuringRecordCreationDoesNotCreateSession(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	records := &stage63RecordStub{id: 105, afterCreate: cancel}
	runtime := &stage63RuntimeStub{value: stage63Binding(1, 11, 12)}
	req := stage63Request(stage63String("11"), stage63String("12"))
	session, _, err := prepareMianshiStart(ctx, &req, 1, records, runtime)
	var requestErr *projectInterviewError
	if !errors.As(err, &requestErr) || requestErr.status != 503 ||
		session != nil || records.calls != 1 || records.updateCalls != 1 {
		t.Fatalf("canceled record state: err=%v session=%#v create=%d update=%d", err, session, records.calls, records.updateCalls)
	}
}
