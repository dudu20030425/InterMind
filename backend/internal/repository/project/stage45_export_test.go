package project

import (
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
)

// Stage45SeedPublicationForTest creates the Opt1 publication row shape used by
// the confirmed-publication binder. It does not grant network permission or
// stand in for delivery transport.
func (r *MySQL) Stage45SeedPublicationForTest(scope ip.Scope, index int32, text, eventID, status string) error {
	hash, err := ip.TextHash(text)
	if err != nil {
		return err
	}
	var event *string
	if eventID != "" {
		event = &eventID
	}
	var attempt, basis, reference *string
	if status == "confirmed" {
		attemptValue, basisValue, referenceValue := "attempt-"+eventID, "server_write_accepted", "offline-confirmation"
		attempt, basis, reference = &attemptValue, &basisValue, &referenceValue
	}
	var existing questionBasisPublicationRow
	err = r.db.Where("session_id = ? AND question_index = ?", scope.SessionID, index).Take(&existing).Error
	if err == nil {
		return r.db.Model(&questionBasisPublicationRow{}).Where("id = ?", existing.ID).Updates(map[string]any{
			"question_hash": hash, "question_draft": text, "delivery_status": status,
			"delivery_attempt_id": attempt, "confirmation_basis": basis, "confirmation_ref": reference,
			"published_event_id": event,
		}).Error
	}
	row := questionBasisPublicationRow{
		UserID: scope.UserID, ReportID: scope.ReportID, SessionID: scope.SessionID, QuestionIndex: index,
		QuestionHash: hash, QuestionDraft: &text, DeliveryStatus: status, DeliveryAttemptID: attempt,
		ConfirmationBasis: basis, ConfirmationRef: reference, PublishedEventID: event,
	}
	return r.db.Create(&row).Error
}
