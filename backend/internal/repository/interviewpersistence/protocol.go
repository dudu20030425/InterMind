package interviewpersistence

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"unicode/utf8"

	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	mysqlerr "github.com/go-sql-driver/mysql"
)

var (
	ErrInvalid              = errors.New("invalid persistence command")
	ErrOwnership            = errors.New("owned interview unavailable")
	ErrNotFound             = errors.New("owned state unavailable")
	ErrVersionConflict      = errors.New("state version conflict")
	ErrIdempotencyConflict  = errors.New("command/event identity conflict")
	ErrCorruptState         = errors.New("corrupt persistence state")
	ErrNotReady             = errors.New("session not ready")
	ErrClosed               = errors.New("session closed")
	ErrPublicationUncertain = errors.New("publication requires reconciliation")
	ErrStorage              = errors.New("database operation failed")
	ErrCommitUnknown        = errors.New("database commit outcome unknown; query with same command identity")
	ErrUnsupportedProtocol  = errors.New("unsupported persistence command protocol")
)

type storageError struct {
	cause   error
	unknown bool
}

func (e storageError) Error() string {
	if e.unknown {
		return ErrCommitUnknown.Error()
	}
	return ErrStorage.Error()
}
func (e storageError) Unwrap() []error {
	if e.unknown {
		return []error{ErrCommitUnknown, ErrStorage, e.cause}
	}
	return []error{ErrStorage, e.cause}
}
func databaseError(err error) error {
	var duplicate *mysqlerr.MySQLError
	if errors.As(err, &duplicate) && duplicate.Number == 1062 {
		return ErrIdempotencyConflict
	}
	return storageError{cause: err}
}

const maxJournalBytes = 4 << 20

// This revision is deliberately incompatible with pre-deployment command v1.
// Snapshot/Assessment/Event DTO schemas remain v1; no SQL/Model changes.
const CommandSchemaVersion uint16 = 2

type commandRecord struct {
	ID   string `json:"command_id"`
	Kind string `json:"kind"`
	// A JSON string retains canonical request bytes through MySQL JSON key
	// normalization. It contains only stable caller input, no allocated metadata.
	Request string        `json:"request"`
	Receipt CommitReceipt `json:"receipt"`
}
type commandJournal struct {
	SchemaVersion uint16          `json:"schema_version"`
	Commands      []commandRecord `json:"commands"`
}

func digest(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
func validID(s string, max int) bool {
	return strings.TrimSpace(s) != "" && utf8.ValidString(s) && len(s) <= max
}
func validateOwner(k OwnerKey) error {
	if k.UserID == 0 || k.ReportID == 0 || !validID(k.SessionID, 128) {
		return ErrInvalid
	}
	return nil
}

func checkCommandValue(v reflect.Value, depth int) error {
	if depth > 64 {
		return ErrInvalid
	}
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil
		}
		return checkCommandValue(v.Elem(), depth+1)
	}
	switch v.Kind() {
	case reflect.String:
		if !utf8.ValidString(v.String()) || len(v.String()) > 64<<10 {
			return ErrInvalid
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if err := checkCommandValue(v.Field(i), depth+1); err != nil {
				return err
			}
		}
	case reflect.Slice:
		if v.IsNil() {
			return ErrInvalid
		}
		for i := 0; i < v.Len(); i++ {
			if err := checkCommandValue(v.Index(i), depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

// Typed cloning never routes uint64 through interface{} / float64.
func freeze[T any](v T) (T, error) {
	var zero T
	if err := checkCommandValue(reflect.ValueOf(v), 0); err != nil {
		return zero, err
	}
	b, err := json.Marshal(v)
	if err != nil || len(b) > 1<<20 {
		return zero, ErrInvalid
	}
	var out T
	if err = json.Unmarshal(b, &out); err != nil {
		return zero, ErrInvalid
	}
	return out, nil
}
func requestJSON(k OwnerKey, m CommandMeta, kind string, body any) (string, error) {
	if validateOwner(k) != nil || !validID(m.ID, 256) {
		return "", ErrInvalid
	}
	if kind == "evaluation_hybrid" {
		v, ok := body.(HybridEvaluationCommand)
		if !ok {
			return "", ErrInvalid
		}
		body = hybridRequest{v.Evaluation, v.Digest}
	}
	if kind == "prepare" {
		q, ok := body.(PrepareQuestionCommand)
		if !ok {
			return "", ErrInvalid
		}
		h, err := p.TextHash(q.QuestionText)
		if err != nil {
			return "", ErrInvalid
		}
		// Keep only the question reference in the permanent command journal.
		// Exact retries additionally compare full text against the live draft or
		// its canonical dialogue, so a hash never substitutes for content equality.
		body = prepareRequest{q.QuestionIndex, h, q.TopicID, string(q.Strategy), q.TargetErrorID, q.Initial, q.SourceRunID, q.AssociationEventID}
	}
	b, err := json.Marshal(struct {
		SchemaVersion   uint16   `json:"schema_version"`
		Scope           OwnerKey `json:"scope"`
		ExpectedVersion uint64   `json:"expected_version"`
		Kind            string   `json:"kind"`
		Body            any      `json:"body"`
	}{requestVersion(kind), k, m.ExpectedVersion, kind, body})
	if err != nil || len(b) > 1<<20 {
		return "", ErrInvalid
	}
	return string(b), nil
}
func encodeJournal(j commandJournal) ([]byte, string, error) {
	b, err := json.Marshal(j)
	if err != nil || len(b) > maxJournalBytes {
		return nil, "", ErrInvalid
	}
	return b, digest(b), nil
}
func decodeJournal(b []byte, hash string, version uint64) (commandJournal, error) {
	var j commandJournal
	if len(b) > maxJournalBytes {
		return j, ErrCorruptState
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&j); err != nil {
		return j, ErrCorruptState
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return j, ErrCorruptState
	}
	if j.SchemaVersion == 0 {
		return j, ErrCorruptState
	}
	if j.SchemaVersion != CommandSchemaVersion && j.SchemaVersion != 3 {
		return j, ErrUnsupportedProtocol
	}
	if j.Commands == nil {
		return j, ErrCorruptState
	}
	canonical, h, err := encodeJournal(j)
	if err != nil || h != hash || len(canonical) == 0 {
		return j, ErrCorruptState
	}
	ids := map[string]bool{}
	hasHybrid := false
	for i, c := range j.Commands {
		if !validID(c.ID, 256) || ids[c.ID] || c.Receipt.CommandID != c.ID || c.Receipt.Version != uint64(i) || c.Request == "" {
			return j, ErrCorruptState
		}
		ids[c.ID] = true
		if c.Kind == "evaluation_hybrid" {
			hasHybrid = true
		}
		if j.SchemaVersion == CommandSchemaVersion && c.Kind == "evaluation_hybrid" {
			return j, ErrUnsupportedProtocol
		}
	}
	if j.SchemaVersion == 3 && !hasHybrid {
		return j, ErrUnsupportedProtocol
	}
	if uint64(len(j.Commands)) != version+1 {
		return j, ErrCorruptState
	}
	return j, nil
}
func duplicate(j commandJournal, id, kind, request string) (CommitReceipt, bool, error) {
	for _, c := range j.Commands {
		if c.ID == id {
			if c.Kind != kind || c.Request != request {
				return CommitReceipt{}, true, ErrIdempotencyConflict
			}
			return c.Receipt, true, nil
		}
	}
	return CommitReceipt{}, false, nil
}
func invalid(what string) error { return fmt.Errorf("%s: %w", what, ErrInvalid) }

func requestVersion(kind string) uint16 {
	if kind == "evaluation_hybrid" {
		return 3
	}
	return CommandSchemaVersion
}
