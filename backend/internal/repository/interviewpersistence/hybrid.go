package interviewpersistence

import (
	hv "ai-eino-interview-agent/chatApp/contract/interviewhybrid"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/internal/model"
	"context"
	"fmt"
	"gorm.io/gorm"
)

// Read only when the journal explicitly requires Hybrid records. A missing row
// for a v3 command is corruption, never an ordinary legacy-unavailable record.
func loadHybrid(tx *gorm.DB, k OwnerKey, j commandJournal, l *LoadedSession) error {
	required := map[uint64]hybridRequest{}
	for _, command := range j.Commands {
		if command.Kind != "evaluation_hybrid" {
			continue
		}
		request, err := readBody[storedRequest]([]byte(command.Request))
		if err != nil || request.SchemaVersion != 3 || command.Receipt.RunID == nil {
			return fmt.Errorf("%w: hybrid command journal", ErrCorruptState)
		}
		body, err := readBody[hybridRequest](request.Body)
		if err != nil || !validID(body.Digest, 64) {
			return fmt.Errorf("%w: hybrid command body", ErrCorruptState)
		}
		required[*command.Receipt.RunID] = body
	}
	if len(required) == 0 {
		for _, run := range l.Sources.Runs {
			if run.SchemaVersion == p.HybridAssessmentV2 {
				return fmt.Errorf("%w: missing hybrid command", ErrCorruptState)
			}
		}
		return nil
	}
	var rows []model.InterviewVerificationDetail
	if err := owned(tx, k).Order("run_id ASC").Find(&rows).Error; err != nil {
		return databaseError(err)
	}
	if len(rows) != len(required) {
		return fmt.Errorf("%w: hybrid detail count", ErrCorruptState)
	}
	for _, row := range rows {
		command, ok := required[row.RunID]
		if !ok || row.ContentHash != command.Digest {
			return fmt.Errorf("%w: hybrid row binding", ErrCorruptState)
		}
		run, err := findRun(l, row.RunID)
		if err != nil || run.SchemaVersion != p.HybridAssessmentV2 || row.AttemptID != run.AttemptID {
			return fmt.Errorf("%w: hybrid run binding", ErrCorruptState)
		}
		input, err := p.ResolveInput(k, run.Input, l.Sources)
		if err != nil {
			return fmt.Errorf("%w: hybrid input", ErrCorruptState)
		}
		switch row.SchemaVersion {
		case hv.SchemaV1:
			payload, err := hv.Decode(row.PayloadJSON)
			if err != nil {
				return fmt.Errorf("%w: hybrid v1 decode", ErrCorruptState)
			}
			encoded, err := hv.Encode(payload)
			if err != nil || hv.Digest(encoded) != row.ContentHash ||
				payload.Validate(k, run.AttemptID, input, run.Input.Current.DialogueID, run.Fact) != nil {
				return fmt.Errorf("%w: hybrid v1 validation", ErrCorruptState)
			}
			l.Verifications = append(l.Verifications, hv.Binding{RunID: row.RunID, Digest: row.ContentHash, Payload: payload})
			l.Sources.HybridPolicies = append(l.Sources.HybridPolicies, p.HybridPolicyBinding{RunID: row.RunID, Version: payload.StrategyVersion, Digest: row.ContentHash, Eligible: payload.Eligible})
		case hv.SchemaV2:
			payload, err := hv.DecodeV2(row.PayloadJSON)
			if err != nil {
				return fmt.Errorf("%w: hybrid v2 decode", ErrCorruptState)
			}
			encoded, err := hv.EncodeV2(payload)
			if err != nil || hv.DigestV2(encoded) != row.ContentHash ||
				payload.Validate(k, run.AttemptID, input, run.Input.Current.DialogueID, run.Fact) != nil {
				return fmt.Errorf("%w: hybrid v2 validation", ErrCorruptState)
			}
			l.V2Verifications = append(l.V2Verifications, hv.BindingV2{RunID: row.RunID, Digest: row.ContentHash, Payload: payload})
			l.Sources.HybridPolicies = append(l.Sources.HybridPolicies, p.HybridPolicyBinding{RunID: row.RunID, Version: payload.StrategyVersion, Digest: row.ContentHash, Eligible: payload.Eligible, FactRouting: payload.FactRouting})
		default:
			return fmt.Errorf("%w: hybrid detail schema", ErrCorruptState)
		}
	}
	return nil
}
func (r *MySQL) LoadVerification(ctx context.Context, k OwnerKey, source p.FactSource) (*hv.Payload, error) {
	l, err := r.LoadOwned(ctx, k)
	if err != nil {
		return nil, err
	}
	run, err := findRun(&l, source.RunID)
	if err != nil || source.FactIndex < 0 || run.Fact.Value == nil || source.FactIndex >= len(run.Fact.Value.Claims) {
		return nil, ErrInvalid
	}
	for _, binding := range l.Verifications {
		if binding.RunID == source.RunID {
			return &binding.Payload, nil
		}
	}
	if run.SchemaVersion == p.HybridAssessmentV2 {
		return nil, ErrCorruptState
	}
	return nil, nil
}

func (r *MySQL) LoadVerificationV2(ctx context.Context, k OwnerKey, source p.FactSource) (*hv.PayloadV2, error) {
	l, err := r.LoadOwned(ctx, k)
	if err != nil {
		return nil, err
	}
	run, err := findRun(&l, source.RunID)
	if err != nil || source.FactIndex < 0 || run.Fact.Value == nil ||
		source.FactIndex >= len(run.Fact.Value.Claims) {
		return nil, ErrInvalid
	}
	for _, binding := range l.V2Verifications {
		if binding.RunID == source.RunID {
			return &binding.Payload, nil
		}
	}
	if run.SchemaVersion == p.HybridAssessmentV2 {
		return nil, ErrCorruptState
	}
	return nil, nil
}

type hybridRequest struct {
	Evaluation EvaluationCommand `json:"evaluation"`
	Digest     string            `json:"digest"`
}
