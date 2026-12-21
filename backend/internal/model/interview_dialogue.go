package model

import (
	"context"
	"fmt"
	"gorm.io/gorm/clause"
	"time"
)

var InterviewDialogueDao _InterviewDialogue

// InterviewDialogue 面试对话记录
// 对应 "回答"、"追问" 这些交错的对话条目
type (
	_InterviewDialogue struct {
	}
	InterviewDialogue struct {
		ID            uint64    `json:"id" gorm:"primaryKey;autoIncrement"`
		UserID        uint      `json:"user_id" gorm:"not null;index:idx_user_id;comment:用户ID"`
		ReportID      uint64    `json:"report_id" gorm:"not null;index:idx_report_id;uniqueIndex:uq_dialogue_question;comment:关联的面试报告ID"`
		QuestionIndex *int32    `json:"question_index" gorm:"uniqueIndex:uq_dialogue_question"`
		Question      string    `json:"question" gorm:"type:text;comment:智能体的提问内容"`
		Answer        string    `json:"answer" gorm:"type:text;comment:用户的回答内容"`
		CreatedAt     time.Time `json:"created_at" gorm:"autoCreateTime:milli"`
	}
)

// TableName 指定表名
func (InterviewDialogue) TableName() string {
	return "interview_dialogues"
}

// Create 创建对话记录
func (dao *_InterviewDialogue) Create(dialogue *InterviewDialogue) error {
	return dao.CreateContext(context.Background(), dialogue)
}

func (dao *_InterviewDialogue) CreateContext(ctx context.Context, dialogue *InterviewDialogue) error {
	db := getDB().WithContext(ctx)
	if dialogue.QuestionIndex == nil {
		return db.Create(dialogue).Error
	}
	// Never overwrite a previously committed answer on retry.
	result := db.Clauses(clause.OnConflict{DoNothing: true}).Create(dialogue)
	if result.Error != nil {
		return result.Error
	}
	var saved InterviewDialogue
	if err := db.Where("report_id = ? AND question_index = ?", dialogue.ReportID, *dialogue.QuestionIndex).First(&saved).Error; err != nil {
		return err
	}
	if saved.UserID != dialogue.UserID || saved.Question != dialogue.Question || saved.Answer != dialogue.Answer {
		return fmt.Errorf("conflicting answer for question %d", *dialogue.QuestionIndex)
	}
	return nil
}

// GetInterviewDialoguesByUserIdAndRecordId 根据用户ID和报告ID获取对话记录列表
func (dao *_InterviewDialogue) GetInterviewDialoguesByUserIdAndRecordId(userId uint, reportId uint64) (*[]InterviewDialogue, error) {
	if getDB == nil {
		panic("getDB function not initialized, please call model.SetDBGetter first")
	}
	var dialogues []InterviewDialogue
	err := getDB().Where("user_id = ? AND report_id = ?", userId, reportId).Order("id ASC").Find(&dialogues).Error
	return &dialogues, err
}
