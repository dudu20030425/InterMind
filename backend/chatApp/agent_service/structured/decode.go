package structured

import (
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
)

// DecodeObject decodes one complete object. Every exported field must have an
// exact JSON tag and be present. Null, unknown/duplicate keys and case aliases
// are rejected recursively. Supported contract shapes are structs, strings
// (including named strings), and slices of these shapes. Business validation
// stays with the caller. No extraction, coercion or repair is performed.
func DecodeObject[T any](text string) (T, error) {
	var zero T
	value := reflect.New(reflect.TypeOf((*T)(nil)).Elem()).Elem()
	if value.Kind() != reflect.Struct {
		return zero, fmt.Errorf("strict JSON: destination must be a struct")
	}
	dec := json.NewDecoder(strings.NewReader(text))
	if err := decodeValue(dec, value, "$"); err != nil {
		return zero, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return zero, fmt.Errorf("strict JSON: expected end of input after object")
	}
	return value.Interface().(T), nil
}

func decodeValue(dec *json.Decoder, value reflect.Value, path string) error {
	token, err := dec.Token()
	if err != nil {
		return fmt.Errorf("strict JSON %s: %w", path, err)
	}
	if token == nil {
		return fmt.Errorf("strict JSON %s: null is forbidden", path)
	}
	switch value.Kind() {
	case reflect.Struct:
		if token != json.Delim('{') {
			return fmt.Errorf("strict JSON %s: expected object", path)
		}
		fields := make(map[string]int)
		for i := 0; i < value.NumField(); i++ {
			field := value.Type().Field(i)
			name := field.Tag.Get("json")
			if field.PkgPath != "" || name == "" || name == "-" || strings.Contains(name, ",") {
				return fmt.Errorf("strict JSON %s: unsupported contract field %s", path, field.Name)
			}
			if _, exists := fields[name]; exists {
				return fmt.Errorf("strict JSON %s: duplicate contract tag %q", path, name)
			}
			fields[name] = i
		}
		seen := make(map[string]bool)
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return fmt.Errorf("strict JSON %s: %w", path, err)
			}
			name, ok := key.(string)
			if !ok {
				return fmt.Errorf("strict JSON %s: expected field name", path)
			}
			if seen[name] {
				return fmt.Errorf("strict JSON %s: duplicate field %q", path, name)
			}
			index, exists := fields[name]
			if !exists {
				return fmt.Errorf("strict JSON %s: unknown field %q", path, name)
			}
			seen[name] = true
			if err := decodeValue(dec, value.Field(index), path+"."+name); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return fmt.Errorf("strict JSON %s: %w", path, err)
		}
		for i := 0; i < value.NumField(); i++ {
			name := value.Type().Field(i).Tag.Get("json")
			if !seen[name] {
				return fmt.Errorf("strict JSON %s: missing field %q", path, name)
			}
		}
	case reflect.Slice:
		if token != json.Delim('[') {
			return fmt.Errorf("strict JSON %s: expected array", path)
		}
		value.Set(reflect.MakeSlice(value.Type(), 0, 0))
		for i := 0; dec.More(); i++ {
			item := reflect.New(value.Type().Elem()).Elem()
			if err := decodeValue(dec, item, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
			value.Set(reflect.Append(value, item))
		}
		if _, err := dec.Token(); err != nil {
			return fmt.Errorf("strict JSON %s: %w", path, err)
		}
	case reflect.String:
		text, ok := token.(string)
		if !ok {
			return fmt.Errorf("strict JSON %s: expected string", path)
		}
		value.SetString(text)
	default:
		return fmt.Errorf("strict JSON %s: unsupported contract kind %s", path, value.Kind())
	}
	return nil
}
