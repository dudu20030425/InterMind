package interview

import (
	"context"
	"errors"
	"testing"

	"ai-eino-interview-agent/api/handler/interview/mianshi"
)

type stage63BFactoryStub struct {
	calls    int
	request  mianshi.ProjectOptimizationRequest
	buildErr error
}

func (s *stage63BFactoryStub) BuildProjectInterview(
	_ context.Context,
	request mianshi.ProjectOptimizationRequest,
) (mianshi.OptimizationOptions, error) {
	s.calls++
	s.request = request
	return mianshi.OptimizationOptions{}, s.buildErr
}

func TestStage63BProjectEntryRequiresExecutionFactoryBeforeRecordCreation(t *testing.T) {
	mianshi.ConfigureProjectOptimizationFactory(nil)
	t.Cleanup(func() {
		mianshi.ConfigureProjectInterviewRuntime(nil)
		mianshi.ConfigureProjectOptimizationFactory(nil)
	})
	tests := []struct {
		name, projectID, versionID string
		want                       int
	}{
		{"execution unavailable", "11", "12", 503},
		{"invalid project id", "-1", "12", 400},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runtime := &stage63RuntimeStub{value: stage63Binding(1, 11, 12)}
			mianshi.ConfigureProjectInterviewRuntime(runtime)
			c := requestContext(t, map[string]interface{}{
				"type": "专项面试", "domain": "Python", "difficulty": "中等",
				"project_id": test.projectID, "version_id": test.versionID,
			})
			StartMianshiStream(context.Background(), c)
			if c.Response.StatusCode() != test.want || runtime.calls != 0 {
				t.Fatalf("status=%d resolver=%d body=%s",
					c.Response.StatusCode(), runtime.calls, c.Response.Body())
			}
		})
	}
}

func TestStage63BProjectEntryInvokesFactoryForFixedBinding(t *testing.T) {
	const projectID = uint64(9007199254740993)
	const versionID = uint64(9007199254740995)
	runtime := &stage63RuntimeStub{value: stage63Binding(1, projectID, versionID)}
	factory := &stage63BFactoryStub{buildErr: errors.New("fixture execution unavailable")}
	mianshi.ConfigureProjectInterviewRuntime(runtime)
	mianshi.ConfigureProjectOptimizationFactory(factory)
	t.Cleanup(func() {
		mianshi.ConfigureProjectInterviewRuntime(nil)
		mianshi.ConfigureProjectOptimizationFactory(nil)
	})
	sm := mianshi.NewSessionManager()
	session := sm.CreateSession(1, 401, 0, false, "", "专项面试", "Python", "中等")
	t.Cleanup(func() { sm.DeleteSession(session.SessionID) })
	session.BindProject(stage63Binding(1, projectID, versionID))
	_, err := buildProjectInterviewOptimization(context.Background(), 1, 401, session, factory)
	if !errors.Is(err, factory.buildErr) || factory.calls != 1 ||
		factory.request.Binding == nil ||
		factory.request.Binding.ProjectID != projectID ||
		factory.request.Binding.VersionID != versionID ||
		factory.request.SessionID == "" || factory.request.ReportID == 0 {
		t.Fatalf("factory wiring err=%v request=%+v", err, factory.request)
	}
}
