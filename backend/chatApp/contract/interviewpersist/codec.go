package interviewpersist

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

func documentLimit(v any) (int, error) {
	switch v.(type) {
	case EventDTO:
		return MaxEventBytes, nil
	case AssessmentDTO, InputDTO:
		return MaxAssessmentBytes, nil
	case SnapshotDTO:
		return MaxSnapshotBytes, nil
	default:
		return 0, fmt.Errorf("unsupported persistence document")
	}
}

// Marshal returns an owned canonical representation. Unordered registries are
// sorted on a deep copy. Ordered history, claims, references and events stay put.
func Marshal(v any) ([]byte, error) {
	limit, err := documentLimit(v)
	if err != nil {
		return nil, err
	}
	if err = checkValue(reflect.ValueOf(v), 0); err != nil {
		return nil, err
	}
	if err = validateDocument(v); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("encode persistence document")
	}
	if len(raw) > limit {
		return nil, fmt.Errorf("document capacity exceeded")
	}
	copyValue := reflect.New(reflect.TypeOf(v))
	if err = decodeStrict(raw, copyValue.Elem()); err != nil {
		return nil, err
	}
	if snapshot, ok := copyValue.Interface().(*SnapshotDTO); ok {
		sort.Slice(snapshot.Topics, func(i, j int) bool { return snapshot.Topics[i].ID < snapshot.Topics[j].ID })
		sort.Slice(snapshot.Questions, func(i, j int) bool { return snapshot.Questions[i].Index < snapshot.Questions[j].Index })
		sort.Slice(snapshot.Errors, func(i, j int) bool { return snapshot.Errors[i].ID < snapshot.Errors[j].ID })
		sort.Slice(snapshot.ErrorSources, func(i, j int) bool { return snapshot.ErrorSources[i].ErrorID < snapshot.ErrorSources[j].ErrorID })
		sort.Slice(snapshot.CanonicalRuns, func(i, j int) bool {
			return snapshot.CanonicalRuns[i].QuestionIndex < snapshot.CanonicalRuns[j].QuestionIndex
		})
	}
	return json.Marshal(copyValue.Elem().Interface())
}

// Decode rejects every missing key (including nullable keys), unknown or
// duplicate key, null collection, lossy integer, and unsupported schema.
// Source-dependent checks are additionally performed by ValidateAssessment/Restore.
func Decode[T any](data []byte) (T, error) {
	var zero T
	limit, err := documentLimit(zero)
	if err != nil {
		return zero, err
	}
	if len(data) > limit {
		return zero, fmt.Errorf("document capacity exceeded")
	}
	var out T
	if err = decodeStrict(data, reflect.ValueOf(&out).Elem()); err != nil {
		return zero, err
	}
	if err = checkValue(reflect.ValueOf(out), 0); err != nil {
		return zero, err
	}
	if err = validateDocument(out); err != nil {
		return zero, err
	}
	return out, nil
}

func Hash(v any) (string, error) {
	b, err := Marshal(v)
	if err != nil {
		return "", err
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:]), nil
}

// Equal compares full canonical payloads, not just their SHA-256 digests.
func Equal(a, b any) (bool, error) {
	if reflect.TypeOf(a) != reflect.TypeOf(b) {
		return false, nil
	}
	x, err := Marshal(a)
	if err != nil {
		return false, err
	}
	y, err := Marshal(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(x, y), nil
}

func TextHash(text string) (string, error) {
	if !utf8.ValidString(text) || len(text) > MaxStringBytes {
		return "", fmt.Errorf("invalid or oversized UTF-8 text")
	}
	s := sha256.Sum256(append([]byte("interviewpersist/v1/text\x00"), []byte(text)...))
	return hex.EncodeToString(s[:]), nil
}
func validHash(s string) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == sha256.Size && strings.ToLower(s) == s
}

func checkValue(v reflect.Value, depth int) error {
	if depth > 64 {
		return fmt.Errorf("document nesting limit")
	}
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil
		}
		return checkValue(v.Elem(), depth+1)
	}
	switch v.Kind() {
	case reflect.String:
		if !utf8.ValidString(v.String()) || len(v.String()) > MaxStringBytes {
			return fmt.Errorf("invalid or oversized UTF-8 string")
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			f := v.Type().Field(i)
			value := v.Field(i)
			if f.Name == "SchemaVersion" && value.Uint() != uint64(SchemaV1) {
				return fmt.Errorf("unsupported schema_version")
			}
			if value.Kind() == reflect.String {
				limit := 0
				switch f.Tag.Get("json") {
				case "session_id", "attempt_id":
					limit = 128
				case "event_id", "topic_id", "current_topic", "id", "error_id", "target_error_id":
					limit = 256
				}
				if limit > 0 && len(value.String()) > limit {
					return fmt.Errorf("identifier capacity exceeded")
				}
			}
			if err := checkValue(value, depth+1); err != nil {
				return err
			}
		}
	case reflect.Slice:
		if v.IsNil() {
			return fmt.Errorf("collections require [] rather than null")
		}
		for i := 0; i < v.Len(); i++ {
			if err := checkValue(v.Index(i), depth+1); err != nil {
				return err
			}
		}
	}
	return validateEnum(v)
}

func decodeStrict(data []byte, out reflect.Value) error {
	if err := validateJSONStrings(data); err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := readValue(d, out, 0); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return fmt.Errorf("trailing JSON or text")
	}
	return nil
}
func readValue(d *json.Decoder, v reflect.Value, depth int) error {
	if depth > 64 {
		return fmt.Errorf("document nesting limit")
	}
	t, err := d.Token()
	if err != nil {
		return fmt.Errorf("invalid JSON token")
	}
	return assignToken(d, v, t, depth)
}
func assignToken(d *json.Decoder, v reflect.Value, t any, depth int) error {
	if v.Kind() == reflect.Pointer {
		if t == nil {
			v.SetZero()
			return nil
		}
		v.Set(reflect.New(v.Type().Elem()))
		return assignToken(d, v.Elem(), t, depth+1)
	}
	if t == nil {
		return fmt.Errorf("null forbidden for non-optional field")
	}
	switch v.Kind() {
	case reflect.Struct:
		if t != json.Delim('{') {
			return fmt.Errorf("expected object")
		}
		fields := map[string]int{}
		for i := 0; i < v.NumField(); i++ {
			tag := v.Type().Field(i).Tag.Get("json")
			if tag == "" || strings.Contains(tag, ",") {
				return fmt.Errorf("unsupported DTO field")
			}
			fields[tag] = i
		}
		seen := map[string]bool{}
		for d.More() {
			key, e := d.Token()
			if e != nil {
				return fmt.Errorf("invalid object key")
			}
			name, ok := key.(string)
			if !ok {
				return fmt.Errorf("invalid object key")
			}
			i, ok := fields[name]
			if !ok || seen[name] {
				return fmt.Errorf("unknown or duplicate field")
			}
			seen[name] = true
			if e = readValue(d, v.Field(i), depth+1); e != nil {
				return e
			}
		}
		if len(seen) != len(fields) {
			return fmt.Errorf("missing required field")
		}
		end, e := d.Token()
		if e != nil || end != json.Delim('}') {
			return fmt.Errorf("incomplete object")
		}
	case reflect.Slice:
		if t != json.Delim('[') {
			return fmt.Errorf("expected array")
		}
		v.Set(reflect.MakeSlice(v.Type(), 0, 0))
		for d.More() {
			item := reflect.New(v.Type().Elem()).Elem()
			if e := readValue(d, item, depth+1); e != nil {
				return e
			}
			v.Set(reflect.Append(v, item))
		}
		end, e := d.Token()
		if e != nil || end != json.Delim(']') {
			return fmt.Errorf("incomplete array")
		}
	case reflect.String:
		s, ok := t.(string)
		if !ok {
			return fmt.Errorf("expected string")
		}
		v.SetString(s)
	case reflect.Bool:
		b, ok := t.(bool)
		if !ok {
			return fmt.Errorf("expected boolean")
		}
		v.SetBool(b)
	case reflect.Uint16, reflect.Uint64:
		n, ok := t.(json.Number)
		if !ok {
			return fmt.Errorf("expected integer")
		}
		u, e := strconv.ParseUint(string(n), 10, v.Type().Bits())
		if e != nil {
			return fmt.Errorf("unsigned integer out of range or non-integral")
		}
		v.SetUint(u)
	case reflect.Int, reflect.Int32:
		n, ok := t.(json.Number)
		if !ok {
			return fmt.Errorf("expected integer")
		}
		i, e := strconv.ParseInt(string(n), 10, v.Type().Bits())
		if e != nil {
			return fmt.Errorf("integer out of range or non-integral")
		}
		v.SetInt(i)
	default:
		return fmt.Errorf("unsupported DTO kind")
	}
	return nil
}

// encoding/json replaces malformed UTF-8/unpaired UTF-16 escapes. Persistence
// rejects both instead of changing the bytes being hashed or an opaque ID.
func validateJSONStrings(b []byte) error {
	if !utf8.Valid(b) {
		return fmt.Errorf("invalid UTF-8 JSON")
	}
	in := false
	for i := 0; i < len(b); i++ {
		if b[i] == '"' {
			in = !in
			continue
		}
		if !in || b[i] != '\\' {
			continue
		}
		i++
		if i >= len(b) {
			return fmt.Errorf("incomplete escape")
		}
		if b[i] != 'u' {
			continue
		}
		if i+4 >= len(b) {
			return fmt.Errorf("incomplete unicode escape")
		}
		x, e := strconv.ParseUint(string(b[i+1:i+5]), 16, 16)
		if e != nil {
			return fmt.Errorf("invalid unicode escape")
		}
		i += 4
		if x >= 0xDC00 && x <= 0xDFFF {
			return fmt.Errorf("unpaired unicode surrogate")
		}
		if x >= 0xD800 && x <= 0xDBFF {
			if i+6 >= len(b) || b[i+1] != '\\' || b[i+2] != 'u' {
				return fmt.Errorf("unpaired unicode surrogate")
			}
			y, e := strconv.ParseUint(string(b[i+3:i+7]), 16, 16)
			if e != nil || y < 0xDC00 || y > 0xDFFF {
				return fmt.Errorf("unpaired unicode surrogate")
			}
			i += 6
		}
	}
	return nil
}
