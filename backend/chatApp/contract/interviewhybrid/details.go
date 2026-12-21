// Package interviewhybrid is the independent v1 verification detail contract.
// It does not alter any old v1 codec or fabricate an allocated RunID.
package interviewhybrid

import (
	"ai-eino-interview-agent/chatApp/agent_service/fact"
	a "ai-eino-interview-agent/chatApp/agent_service/fact/association"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"unicode/utf8"
)

const SchemaV1 = "interview-verification/v1"
const MaxBytes = 2 << 20

type Calls struct{ Quality, Atomic, Evidence, Association, Interviewer, Rule, Select, EvidenceBatch, Embedding, Search int }
type Payload struct {
	SchemaVersion           string
	StrategyVersion         string
	InputRef                fv.InputRef
	Result                  fact.PipelineResult
	Association             *a.Plan
	Eligible                []int
	Calls                   Calls
	Error, AssociationError *p.ErrorDTO
	ProjectionHash          string
}
type Binding struct {
	RunID   uint64
	Digest  string
	Payload Payload
}

func ProjectionHash(f p.RoleDTO[ie.FactAssessment]) string {
	data, _ := json.Marshal(f)
	return fmt.Sprintf("%x", sha256.Sum256(append([]byte("hybrid-projection/v1\x00"), data...)))
}
func Digest(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(append([]byte("hybrid-verification/v1\x00"), data...)))
}
func Encode(v Payload) ([]byte, error) {
	if v.SchemaVersion != SchemaV1 || v.StrategyVersion != strategy.HybridPolicyV1 || v.Eligible == nil {
		return nil, fmt.Errorf("hybrid details version/eligibility")
	}
	data, err := json.Marshal(v)
	if err != nil || len(data) > MaxBytes {
		return nil, fmt.Errorf("hybrid details encoding/capacity")
	}
	return data, nil
}
func Decode(data []byte) (Payload, error) {
	var v Payload
	if len(data) > MaxBytes || !utf8.Valid(data) {
		return v, fmt.Errorf("hybrid detail capacity/UTF-8")
	}
	check := json.NewDecoder(bytes.NewReader(data))
	check.UseNumber()
	if err := uniqueJSON(check); err != nil {
		return v, err
	}
	if _, err := check.Token(); err != io.EOF {
		return v, fmt.Errorf("hybrid trailing data")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&v); err != nil {
		return v, err
	}
	_, err := Encode(v)
	return v, err
}
func uniqueJSON(d *json.Decoder) error {
	token, err := d.Token()
	if err != nil {
		return err
	}
	if delimiter, ok := token.(json.Delim); ok {
		switch delimiter {
		case '{':
			seen := map[string]bool{}
			for d.More() {
				key, e := d.Token()
				if e != nil {
					return e
				}
				name := key.(string)
				if seen[name] {
					return fmt.Errorf("hybrid duplicate key")
				}
				seen[name] = true
				if e = uniqueJSON(d); e != nil {
					return e
				}
			}
		case '[':
			for d.More() {
				if e := uniqueJSON(d); e != nil {
					return e
				}
			}
		default:
			return fmt.Errorf("hybrid unexpected delimiter")
		}
		_, err = d.Token()
	}
	return err
}
func (v Payload) Validate(k p.Scope, attempt string, in ie.AssessmentInput, dialogue uint64, role p.RoleDTO[ie.FactAssessment]) error {
	ref := v.InputRef
	if ref.Owner.UserID != k.UserID || ref.Owner.ReportID != k.ReportID || ref.Owner.SessionID != k.SessionID || ref.AttemptID != attempt || ref.QuestionIndex != in.QuestionIndex || ref.DialogueID != dialogue || ref.Validate(in.Answer) != nil || v.ProjectionHash != ProjectionHash(role) {
		return fmt.Errorf("hybrid detail source/projection binding")
	}
	if v.Result.Envelope != nil {
		e := v.Result.Envelope
		if e.InputRef != ref {
			return fmt.Errorf("hybrid envelope input mismatch")
		}
		if err := e.Validate(in.Answer); err != nil {
			return err
		}
		legacy, err := fact.ProjectLegacy(*e, in.Answer)
		if role.Value != nil && (err != nil || !reflect.DeepEqual(legacy, role.Value)) {
			return fmt.Errorf("hybrid strict projection mismatch")
		}
	} else if role.Value != nil {
		return fmt.Errorf("successful role lacks envelope")
	}
	if v.Association != nil && v.Association.InputRef != ref {
		return fmt.Errorf("hybrid association input mismatch")
	}
	return nil
}

// Shared only by the new versioned detail/report containers; legacy codecs do
// not call it and keep their exact required-key and enum behavior.
func DecodeJSON[T any](data []byte, limit int) (T, error) {
	var value T
	if len(data) > limit || !utf8.Valid(data) {
		return value, fmt.Errorf("versioned document capacity/UTF-8")
	}
	checker := json.NewDecoder(bytes.NewReader(data))
	checker.UseNumber()
	if err := uniqueJSON(checker); err != nil {
		return value, err
	}
	if _, err := checker.Token(); err != io.EOF {
		return value, fmt.Errorf("trailing versioned document")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(&value)
	return value, err
}
