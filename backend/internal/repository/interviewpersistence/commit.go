package interviewpersistence

import (
	hv "ai-eino-interview-agent/chatApp/contract/interviewhybrid"
	"bytes"
	"context"
	"encoding/json"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	"ai-eino-interview-agent/internal/model"
	"gorm.io/gorm"
)

func savePublication(tx *gorm.DB, k OwnerKey, q *model.InterviewQuestionPublication) error {
	result := owned(tx.Model(&model.InterviewQuestionPublication{}), k).Where("id = ?", q.ID).Select("*").Omit("id").Updates(q)
	if result.Error != nil {
		return databaseError(result.Error)
	}
	if result.RowsAffected != 1 {
		return ErrCorruptState
	}
	return nil
}
func resolveRunRef(ref *RunRef, current uint64, l *LoadedSession) (p.AssessmentDTO, error) {
	if ref == nil || (ref.Current && ref.RunID != 0) || (!ref.Current && ref.RunID == 0) {
		return p.AssessmentDTO{}, ErrInvalid
	}
	id := ref.RunID
	if ref.Current {
		id = current
	}
	if id == 0 {
		return p.AssessmentDTO{}, ErrInvalid
	}
	return findRun(l, id)
}
func appendEvents(tx *gorm.DB, w *working, items []EventPayload, current uint64, allowPublish, allowEnd bool) error {
	for _, item := range items {
		if hasObservationMetadata(item) && (item.Kind != interviewstate.Unconfirmed || item.Fact != nil) {
			return ErrInvalid
		}
		switch item.Kind {
		case interviewstate.Discover, interviewstate.Corrected, interviewstate.PartlyCorrected, interviewstate.StillIncorrect, interviewstate.Unconfirmed, interviewstate.VerificationFailed:
			if item.QuestionIndex != w.loaded.State.Published {
				return invalid("late assessment cannot advance a different current question")
			}
		}
		if _, exists := w.loaded.State.Events[item.ID]; exists {
			return ErrIdempotencyConflict
		}
		if item.Kind == interviewstate.QuestionPublished && !allowPublish {
			return ErrInvalid
		}
		if item.Kind == interviewstate.InterviewEnded && !allowEnd {
			return ErrInvalid
		}
		e := interviewstate.Event{ID: item.ID, SessionID: w.loaded.Snapshot.Scope.SessionID, TopicID: item.TopicID, Kind: item.Kind, QuestionIndex: item.QuestionIndex, TargetErrorID: item.TargetErrorID, Strategy: item.Strategy, FactIndex: item.FactIndex, Fact: item.Fact, Reason: item.Reason}
		var source *p.FactSource
		if item.Fact != nil {
			if item.AnswerRef == nil || item.SourceFactIndex == nil || item.FailureRun != nil {
				return ErrInvalid
			}
			a, err := resolveRunRef(item.SourceRun, current, &w.loaded)
			if err != nil || !usable(a) || a.Fact.Value == nil || a.Input.Current != *item.AnswerRef || a.Input.Current.QuestionIndex != item.QuestionIndex {
				return ErrInvalid
			}
			canonical := false
			for _, pin := range w.loaded.Sources.CanonicalRuns {
				if pin.RunID == a.RunID {
					canonical = true
				}
			}
			if !canonical {
				return invalid("fact source is not adopted")
			}
			input, err := p.ResolveInput(a.Scope, a.Input, w.loaded.Sources)
			if err != nil {
				return ErrInvalid
			}
			e.Answer = input.Answer
			source = &p.FactSource{RunID: a.RunID, FactIndex: *item.SourceFactIndex}
		} else {
			if item.AnswerRef != nil || item.SourceRun != nil || item.SourceFactIndex != nil {
				return ErrInvalid
			}
			switch item.Kind {
			case interviewstate.Unconfirmed:
				if err := noFactObservation(item, current, &w.loaded); err != nil {
					return err
				}
			case interviewstate.Corrected, interviewstate.PartlyCorrected, interviewstate.StillIncorrect:
				return invalid("correction observation requires a sourced fact")
			case interviewstate.VerificationFailed:
				a, err := resolveRunRef(item.FailureRun, current, &w.loaded)
				if err != nil || a.Input.Current.QuestionIndex != item.QuestionIndex || a.Fact.Status == feedback.Succeeded {
					return invalid("failure observation requires a failed verification run")
				}
			default:
				if item.FailureRun != nil {
					return ErrInvalid
				}
			}
		}
		dto, err := p.FromEvent(w.loaded.Snapshot.Scope, uint64(len(w.loaded.Events))+1, w.root.Version+1, e, source, w.loaded.Sources)
		if err != nil {
			return ErrInvalid
		}
		state, err := interviewstate.Apply(w.loaded.State, e)
		if err != nil {
			return ErrInvalid
		}
		row, err := eventProjection(dto)
		if err != nil {
			return err
		}
		if err = tx.Create(&row).Error; err != nil {
			return databaseError(err)
		}
		w.loaded.State = state
		w.loaded.Events = append(w.loaded.Events, dto)
		if item.Kind == interviewstate.Discover {
			w.loaded.Snapshot.ErrorSources = append(w.loaded.Snapshot.ErrorSources, p.ErrorSource{ErrorID: interviewstate.ErrorID(e.SessionID, e.QuestionIndex, e.FactIndex), Source: *source})
		}
	}
	return nil
}
func (r *MySQL) CommitEvents(ctx context.Context, k OwnerKey, m CommandMeta, c EventsCommand) (CommitReceipt, error) {
	c, err := freeze(c)
	if err != nil || len(c.Events) == 0 {
		return CommitReceipt{}, ErrInvalid
	}
	return r.mutate(ctx, k, m, "events", c, func(tx *gorm.DB, w *working, _ *CommitReceipt) error {
		return appendEvents(tx, w, c.Events, 0, false, false)
	})
}
func (r *MySQL) CommitEvaluation(ctx context.Context, k OwnerKey, m CommandMeta, c EvaluationCommand) (CommitReceipt, error) {
	return r.commitEvaluation(ctx, k, m, c, nil)
}
func (r *MySQL) CommitHybridEvaluation(ctx context.Context, k OwnerKey, m CommandMeta, c HybridEvaluationCommand) (CommitReceipt, error) {
	c.Details = append([]byte(nil), c.Details...)
	var marker struct{ SchemaVersion string }
	if json.Unmarshal(c.Details, &marker) != nil || c.Evaluation.Assessment.SchemaVersion != p.HybridAssessmentV2 {
		return CommitReceipt{}, wrapPersistenceStage(ErrInvalid, "precondition", "hybrid_detail_invalid")
	}
	switch marker.SchemaVersion {
	case hv.SchemaV1:
		payload, err := hv.Decode(c.Details)
		canonical, encodeErr := hv.Encode(payload)
		if err != nil || encodeErr != nil || !bytes.Equal(canonical, c.Details) || c.Digest != hv.Digest(c.Details) {
			return CommitReceipt{}, wrapPersistenceStage(ErrInvalid, "precondition", "hybrid_detail_invalid")
		}
	case hv.SchemaV2:
		payload, err := hv.DecodeV2(c.Details)
		canonical, encodeErr := hv.EncodeV2(payload)
		if err != nil || encodeErr != nil || !bytes.Equal(canonical, c.Details) || c.Digest != hv.DigestV2(c.Details) {
			return CommitReceipt{}, wrapPersistenceStage(ErrInvalid, "precondition", "hybrid_detail_invalid")
		}
	default:
		return CommitReceipt{}, wrapPersistenceStage(ErrInvalid, "precondition", "hybrid_detail_invalid")
	}
	return r.commitEvaluation(ctx, k, m, c.Evaluation, &c)
}

func validateHybridDetail(
	k OwnerKey,
	a p.AssessmentDTO,
	input ie.AssessmentInput,
	hybrid *HybridEvaluationCommand,
) (string, string, []int, []strategy.FactRoutingSignal, error) {
	var marker struct{ SchemaVersion string }
	if hybrid == nil || json.Unmarshal(hybrid.Details, &marker) != nil {
		return "", "", nil, nil, ErrInvalid
	}
	switch marker.SchemaVersion {
	case hv.SchemaV1:
		detail, err := hv.Decode(hybrid.Details)
		if err != nil {
			return "", "", nil, nil, err
		}
		if err = detail.Validate(k, a.AttemptID, input, a.Input.Current.DialogueID, a.Fact); err != nil {
			return "", "", nil, nil, err
		}
		return hv.SchemaV1, detail.StrategyVersion, detail.Eligible, nil, nil
	case hv.SchemaV2:
		detail, err := hv.DecodeV2(hybrid.Details)
		if err != nil {
			return "", "", nil, nil, err
		}
		if err = detail.Validate(k, a.AttemptID, input, a.Input.Current.DialogueID, a.Fact); err != nil {
			return "", "", nil, nil, err
		}
		return hv.SchemaV2, detail.StrategyVersion, detail.Eligible, detail.FactRouting, nil
	default:
		return "", "", nil, nil, ErrInvalid
	}
}

func (r *MySQL) commitEvaluation(ctx context.Context, k OwnerKey, m CommandMeta, c EvaluationCommand, hybrid *HybridEvaluationCommand) (CommitReceipt, error) {
	c, err := freeze(c)
	if err != nil || (hybrid == nil && c.Assessment.SchemaVersion != 1) || (hybrid != nil && c.Assessment.SchemaVersion != p.HybridAssessmentV2) || !validID(c.Assessment.AttemptID, 128) || (c.Adopt && !c.UseForReport) {
		return CommitReceipt{}, wrapPersistenceStage(ErrInvalid, "precondition", "command_invalid")
	}
	if _, err = p.Marshal(c.Assessment.Input); err != nil {
		return CommitReceipt{}, wrapPersistenceStage(ErrInvalid, "precondition", "input_invalid")
	}
	kind := "evaluation"
	var body any = c
	if hybrid != nil {
		hybrid.Evaluation = c
		kind, body = "evaluation_hybrid", *hybrid
	}
	return r.mutate(ctx, k, m, kind, body, func(tx *gorm.DB, w *working, receipt *CommitReceipt) error {
		for _, a := range w.loaded.Sources.Runs {
			if a.AttemptID == c.Assessment.AttemptID && a.Input.Current.QuestionIndex == c.Assessment.Input.Current.QuestionIndex {
				return wrapPersistenceStage(ErrIdempotencyConflict, "transaction", "duplicate_command")
			}
		}
		if c.Assessment.Decision != nil {
			budget, err := w.loaded.State.Budget()
			if err != nil || c.Assessment.Decision.BaseVersion != w.root.Version || c.Assessment.Decision.Budget != budget {
				return wrapPersistenceStage(invalid("decision base or historical budget mismatch"), "transaction", "decision_budget_mismatch")
			}
		}
		q, err := findPublication(&w.loaded, c.Assessment.Input.Current.QuestionIndex)
		if err != nil || q.DeliveryStatus != string(Confirmed) {
			return wrapPersistenceStage(invalid("answer is not linked to a published question"), "transaction", "publication_not_confirmed")
		}
		input, err := p.ResolveInput(k, c.Assessment.Input, w.loaded.Sources)
		if err != nil {
			return wrapPersistenceStage(ErrInvalid, "transaction", "input_resolve_failed")
		}
		questionHash, err := p.TextHash(input.Question)
		if err != nil || questionHash != q.QuestionHash {
			return wrapPersistenceStage(ErrInvalid, "transaction", "question_hash_mismatch")
		}
		if (c.UseForReport || len(c.Events) > 0) && input.QuestionIndex != w.loaded.State.Published {
			return wrapPersistenceStage(invalid("only current answer can advance state"), "transaction", "question_not_current")
		}
		if c.UseForReport && q.TerminalRunID != nil {
			return wrapPersistenceStage(invalid("terminal answer attempt already fixed"), "transaction", "terminal_already_fixed")
		}
		// Allocate the real AUTO_INCREMENT ID inside this transaction. NULL payload
		// and Complete=false never escape a successful repository transaction.
		row := model.InterviewAssessmentRun{UserID: k.UserID, SessionID: k.SessionID, ReportID: k.ReportID, QuestionIndex: input.QuestionIndex, DialogueID: c.Assessment.Input.Current.DialogueID, AttemptID: c.Assessment.AttemptID, SchemaVersion: c.Assessment.SchemaVersion, AppliedVersion: w.root.Version + 1, RecordedAt: time.Now().UTC()}
		if err = tx.Create(&row).Error; err != nil {
			return databaseError(err)
		}
		if row.ID == 0 {
			return wrapPersistenceStage(invalid("assessment run id missing"), "transaction", "run_id_missing")
		}
		a := assessmentDTO(k, row.ID, c.Assessment)
		if hybrid != nil {
			schemaVersion, strategyVersion, eligible, factRouting, e := validateHybridDetail(k, a, input, hybrid)
			if e != nil {
				return wrapPersistenceStage(e, "transaction", "hybrid_detail_validation")
			}
			w.loaded.Sources.HybridPolicies = append(w.loaded.Sources.HybridPolicies, p.HybridPolicyBinding{RunID: a.RunID, Version: strategyVersion, Digest: hybrid.Digest, Eligible: eligible, FactRouting: factRouting})
			detailRow := model.InterviewVerificationDetail{RunID: a.RunID, UserID: k.UserID, ReportID: k.ReportID, SessionID: k.SessionID, AttemptID: a.AttemptID, SchemaVersion: schemaVersion, PayloadJSON: hybrid.Details, ContentHash: hybrid.Digest}
			if e = tx.Create(&detailRow).Error; e != nil {
				return databaseError(e)
			}
		}
		if err = p.ValidateAssessment(a, w.loaded.Sources); err != nil {
			return wrapPersistenceStage(err, "transaction", "assessment_validation")
		}
		if c.Adopt && !usable(a) {
			return wrapPersistenceStage(invalid("failed/canceled assessment cannot be adopted"), "transaction", "invalid_adoption")
		}
		full, err := runProjection(a)
		if err != nil {
			return wrapPersistenceStage(err, "transaction", "run_projection_failed")
		}
		full.AppliedVersion = row.AppliedVersion
		full.RecordedAt = row.RecordedAt
		result := owned(tx.Model(&model.InterviewAssessmentRun{}), k).Where("id = ? AND complete = ?", row.ID, false).Select("*").Omit("id").Updates(&full)
		if result.Error != nil {
			return databaseError(result.Error)
		}
		if result.RowsAffected != 1 {
			return wrapPersistenceStage(invalid("assessment run projection row missing"), "transaction", "run_projection_missing")
		}
		w.loaded.Sources.Runs = append(w.loaded.Sources.Runs, a)
		pin, err := p.Pin(a)
		if err != nil {
			return wrapPersistenceStage(ErrInvalid, "transaction", "run_pin_failed")
		}
		if c.UseForReport {
			q.TerminalRunID = &pin.RunID
			q.TerminalAttemptID = &pin.AttemptID
			q.TerminalContentHash = &pin.ContentHash
			id := a.Input.Current.DialogueID
			if q.DialogueID != nil && *q.DialogueID != id {
				return wrapPersistenceStage(invalid("publication dialogue mismatch"), "transaction", "dialogue_mismatch")
			}
			q.DialogueID = &id
			q.QuestionDraft = nil
			if c.Adopt {
				if q.CanonicalRunID != nil {
					return wrapPersistenceStage(invalid("canonical source already fixed"), "transaction", "canonical_already_fixed")
				}
				q.CanonicalRunID = &pin.RunID
				q.CanonicalAttemptID = &pin.AttemptID
				q.CanonicalContentHash = &pin.ContentHash
				w.loaded.Sources.CanonicalRuns = append(w.loaded.Sources.CanonicalRuns, pin)
			}
			if err = savePublication(tx, k, q); err != nil {
				return wrapPersistenceStage(err, "transaction", "publication_save_failed")
			}
		}
		if err = appendEvents(tx, w, c.Events, a.RunID, false, false); err != nil {
			return wrapPersistenceStage(err, "transaction", "event_application_failed")
		}
		id := a.RunID
		receipt.RunID = &id
		return nil
	})
}
