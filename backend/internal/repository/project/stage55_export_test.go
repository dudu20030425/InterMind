package project

import (
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/internal/model"
	"gorm.io/gorm"
	"sync"
)

var stage55MemoryRegistry sync.Map

func (r *MySQL) Stage55DBForTest() *gorm.DB { return r.db }

func stage55RegisterMemory(r *MySQL, m *memoryDB) { stage55MemoryRegistry.Store(r, m) }

func (r *MySQL) Stage55EnsureInterviewCountersForTest() {
	value, ok := stage55MemoryRegistry.Load(r)
	if !ok {
		return
	}
	m := value.(*memoryDB)
	for _, table := range []string{
		"interview_state_sessions", "interview_question_publications",
		"interview_assessment_runs", "interview_state_events",
		"interview_verification_details", "interview_dialogues",
	} {
		if m.next[table] < 100 {
			m.next[table] = 100
		}
	}
}

func (r *MySQL) Stage55SeedDialogueForTest(scope ip.Scope, index int32, question, answer string) error {
	row := model.InterviewDialogue{
		ID: uint64(index), UserID: uint(scope.UserID), ReportID: scope.ReportID,
		QuestionIndex: &index, Question: question, Answer: answer,
	}
	return r.db.Create(&row).Error
}

func (r *MySQL) Stage55DeleteSessionForTest(scope ip.Scope) error {
	return r.db.Where("user_id = ? AND report_id = ? AND session_id = ?",
		scope.UserID, scope.ReportID, scope.SessionID).
		Delete(&model.InterviewStateSession{}).Error
}

func (r *MySQL) Stage55EnsureInterviewRecordForTest(scope ip.Scope) error {
	var count int64
	if err := r.db.Model(&model.InterviewRecord{}).
		Where("id = ?", scope.ReportID).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return nil
	}
	return r.db.Create(&model.InterviewRecord{
		ID: scope.ReportID, UserID: uint(scope.UserID),
		Type: "专项面试", Difficulty: "advanced", Domain: "AI",
		Status: "pending",
	}).Error
}

func (r *MySQL) Stage55PublicationForTest(scope ip.Scope, index int32) (model.InterviewQuestionPublication, error) {
	var out model.InterviewQuestionPublication
	err := r.db.Where("user_id = ? AND report_id = ? AND session_id = ? AND question_index = ?",
		scope.UserID, scope.ReportID, scope.SessionID, index).Take(&out).Error
	return out, err
}

func (r *MySQL) Stage55DialoguesForTest(scope ip.Scope) ([]model.InterviewDialogue, error) {
	var out []model.InterviewDialogue
	err := r.db.Where("user_id = ? AND report_id = ?", scope.UserID, scope.ReportID).
		Order("question_index ASC").Find(&out).Error
	return out, err
}
