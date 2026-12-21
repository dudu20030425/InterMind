package interviewpersistence

import (
	"encoding/json"
	"reflect"

	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/internal/model"
)

func assessmentDTO(k OwnerKey, id uint64, a AssessmentPayload) p.AssessmentDTO {
	return p.AssessmentDTO{SchemaVersion: a.SchemaVersion, Scope: k, RunID: id, AttemptID: a.AttemptID, Input: a.Input, Quality: a.Quality, Fact: a.Fact, Status: a.Status, Error: a.Error, WorkflowStatus: a.WorkflowStatus, WorkflowError: a.WorkflowError, Decision: a.Decision, SelectedFactIndex: a.SelectedFactIndex, GeneratedQuestionHash: a.GeneratedQuestionHash}
}
func usable(a p.AssessmentDTO) bool {
	return a.Error == nil && (a.Status == p.FullSuccess || a.Status == p.PartialSuccess || a.Status == p.AssessmentDegraded) &&
		a.WorkflowStatus != p.WorkflowCanceled && a.WorkflowStatus != p.WorkflowDeadline && a.WorkflowStatus != p.WorkflowAssessmentFailed
}
func runProjection(a p.AssessmentDTO) (model.InterviewAssessmentRun, error) {
	var b []byte
	var err error
	if a.SchemaVersion == p.HybridAssessmentV2 {
		b, err = p.MarshalHybrid(a)
	} else {
		b, err = p.Marshal(a)
	}
	if err != nil {
		return model.InterviewAssessmentRun{}, ErrInvalid
	}
	var h string
	if a.SchemaVersion == p.HybridAssessmentV2 {
		h, err = p.HashHybrid(a)
	} else {
		h, err = p.Hash(a)
	}
	if err != nil {
		return model.InterviewAssessmentRun{}, ErrInvalid
	}
	r := model.InterviewAssessmentRun{ID: a.RunID, UserID: a.Scope.UserID, ReportID: a.Scope.ReportID, SessionID: a.Scope.SessionID, QuestionIndex: a.Input.Current.QuestionIndex, DialogueID: a.Input.Current.DialogueID, AttemptID: a.AttemptID, Complete: true, SchemaVersion: a.SchemaVersion, QualityStatus: string(a.Quality.Status), FactStatus: string(a.Fact.Status), AssessmentStatus: string(a.Status), WorkflowStatus: string(a.WorkflowStatus), SelectedFactIndex: a.SelectedFactIndex, GeneratedQuestionHash: a.GeneratedQuestionHash, PayloadJSON: b, ContentHash: &h}
	if a.Decision != nil {
		v := a.Decision.BaseVersion
		r.DecisionBaseVersion = &v
	}
	return r, nil
}
func decodeRun(r model.InterviewAssessmentRun, k OwnerKey, version uint64) (p.AssessmentDTO, error) {
	var zero p.AssessmentDTO
	if !r.Complete || r.AppliedVersion == 0 || r.AppliedVersion > version {
		return zero, ErrCorruptState
	}
	var a p.AssessmentDTO
	var err error
	if r.SchemaVersion == p.HybridAssessmentV2 {
		a, err = p.DecodeHybrid(r.PayloadJSON)
	} else {
		a, err = p.Decode[p.AssessmentDTO](r.PayloadJSON)
	}
	if err != nil || a.Scope != k {
		return zero, ErrCorruptState
	}
	x, err := runProjection(a)
	if err != nil {
		return zero, ErrCorruptState
	}
	if r.ID != x.ID || r.UserID != x.UserID || r.ReportID != x.ReportID || r.SessionID != x.SessionID || r.QuestionIndex != x.QuestionIndex || r.DialogueID != x.DialogueID || r.AttemptID != x.AttemptID || r.SchemaVersion != x.SchemaVersion || r.QualityStatus != x.QualityStatus || r.FactStatus != x.FactStatus || r.AssessmentStatus != x.AssessmentStatus || r.WorkflowStatus != x.WorkflowStatus || !reflect.DeepEqual(r.SelectedFactIndex, x.SelectedFactIndex) || !reflect.DeepEqual(r.DecisionBaseVersion, x.DecisionBaseVersion) || !reflect.DeepEqual(r.GeneratedQuestionHash, x.GeneratedQuestionHash) || !reflect.DeepEqual(r.ContentHash, x.ContentHash) {
		return zero, ErrCorruptState
	}
	if a.Decision != nil && a.Decision.BaseVersion >= r.AppliedVersion {
		return zero, ErrCorruptState
	}
	return a, nil
}
func eventProjection(e p.EventDTO) (model.InterviewStateEvent, error) {
	b, err := p.Marshal(e)
	if err != nil {
		return model.InterviewStateEvent{}, ErrInvalid
	}
	h, err := p.Hash(e)
	if err != nil {
		return model.InterviewStateEvent{}, ErrInvalid
	}
	r := model.InterviewStateEvent{UserID: e.Scope.UserID, ReportID: e.Scope.ReportID, SessionID: e.Scope.SessionID, EventID: e.EventID, EventSeq: e.EventSeq, AppliedVersion: e.AppliedVersion, SchemaVersion: e.SchemaVersion, Kind: string(e.Kind), QuestionIndex: e.QuestionIndex, TopicID: e.TopicID, TargetErrorID: e.TargetErrorID, PayloadJSON: b, ContentHash: h}
	if e.Source != nil {
		run, index := e.Source.RunID, e.Source.FactIndex
		r.SourceRunID = &run
		r.SourceFactIndex = &index
	}
	return r, nil
}
func decodeEvent(r model.InterviewStateEvent, k OwnerKey) (p.EventDTO, error) {
	var zero p.EventDTO
	e, err := p.Decode[p.EventDTO](r.PayloadJSON)
	if err != nil || e.Scope != k {
		return zero, ErrCorruptState
	}
	x, err := eventProjection(e)
	if err != nil {
		return zero, ErrCorruptState
	}
	x.ID = r.ID
	// JSON itself can be reordered by MySQL; compare canonical content instead.
	x.PayloadJSON = nil
	r.PayloadJSON = nil
	if !reflect.DeepEqual(x, r) {
		return zero, ErrCorruptState
	}
	return e, nil
}
func findRun(l *LoadedSession, id uint64) (p.AssessmentDTO, error) {
	for _, a := range l.Sources.Runs {
		if a.RunID == id {
			return a, nil
		}
	}
	return p.AssessmentDTO{}, ErrInvalid
}
func findPublication(l *LoadedSession, index int32) (*model.InterviewQuestionPublication, error) {
	for i := range l.Publications {
		if l.Publications[i].QuestionIndex == index {
			return &l.Publications[i], nil
		}
	}
	return nil, ErrInvalid
}
func pinTuple(id *uint64, attempt, hash *string, l *LoadedSession, index int32) (*p.CanonicalRun, error) {
	if id == nil && attempt == nil && hash == nil {
		return nil, nil
	}
	if id == nil || attempt == nil || hash == nil {
		return nil, ErrCorruptState
	}
	a, err := findRun(l, *id)
	if err != nil || a.Input.Current.QuestionIndex != index {
		return nil, ErrCorruptState
	}
	pin, err := p.Pin(a)
	if err != nil || pin.AttemptID != *attempt || pin.ContentHash != *hash {
		return nil, ErrCorruptState
	}
	return &pin, nil
}
func deliveryError(data []byte) (*p.ErrorDTO, error) {
	if data == nil {
		return nil, nil
	}
	var e p.ErrorDTO
	if len(data) > 64<<10 || json.Unmarshal(data, &e) != nil {
		return nil, ErrCorruptState
	}
	if _, err := p.RestoreError(&e); err != nil {
		return nil, ErrCorruptState
	}
	return &e, nil
}
func sourceDecision(q model.InterviewQuestionPublication, l *LoadedSession, proof *string) (p.AssessmentDTO, error) {
	var zero p.AssessmentDTO
	if q.Initial {
		if q.QuestionIndex != 1 || q.SourceRunID != nil || q.Strategy != string(strategy.NewTopic) || q.TargetErrorID != "" || proof != nil {
			return zero, ErrCorruptState
		}
		return zero, preparationAllowed(q, zero, l)
	}
	if q.SourceRunID == nil {
		return zero, ErrCorruptState
	}
	a, err := findRun(l, *q.SourceRunID)
	if err != nil || !usable(a) || a.WorkflowStatus != p.Generated || a.GeneratedQuestionHash == nil || *a.GeneratedQuestionHash != q.QuestionHash || a.Decision == nil || a.Decision.Decision.Status != strategy.Generate || a.Decision.Decision.Strategy != strategy.Strategy(q.Strategy) || a.Decision.BaseVersion > q.BaseVersion || a.Input.Current.QuestionIndex+1 != q.QuestionIndex {
		return zero, ErrCorruptState
	}
	prior, err := findPublication(l, a.Input.Current.QuestionIndex)
	if err != nil || prior.CanonicalRunID == nil || *prior.CanonicalRunID != a.RunID {
		return zero, ErrCorruptState
	}
	if err = targetProof(q, a, l, proof); err != nil {
		return zero, err
	}
	if err = preparationAllowed(q, a, l); err != nil {
		return zero, err
	}
	return a, nil
}
