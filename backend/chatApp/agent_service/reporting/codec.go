package reporting

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxReportBytes = 8 << 20

// Scoped report decoder: exact required keys, duplicates/unknowns/trailing data
// rejected; numeric IDs/scores are parsed directly into their integer type.
// Existing model-output and persistence codecs are intentionally unchanged.
func decode[T any](b []byte) (T, error) {
	var out T
	if len(b) > maxReportBytes || !utf8.Valid(b) {
		return out, ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := decodeValue(d, reflect.ValueOf(&out).Elem(), 0); err != nil {
		return out, err
	}
	if _, err := d.Token(); err != io.EOF {
		return out, ErrInvalid
	}
	return out, nil
}
func decodeValue(d *json.Decoder, v reflect.Value, depth int) error {
	if depth > 64 {
		return ErrInvalid
	}
	t, err := d.Token()
	if err != nil {
		return ErrInvalid
	}
	if v.Kind() == reflect.Pointer {
		if t == nil {
			return nil
		}
		v.Set(reflect.New(v.Type().Elem()))
		return tokenValue(d, v.Elem(), t, depth+1)
	}
	if t == nil {
		return ErrInvalid
	}
	return tokenValue(d, v, t, depth)
}
func tokenValue(d *json.Decoder, v reflect.Value, t json.Token, depth int) error {
	if depth > 64 {
		return ErrInvalid
	}
	switch v.Kind() {
	case reflect.Struct:
		if t != json.Delim('{') {
			return ErrInvalid
		}
		fields := map[string]int{}
		seen := map[string]bool{}
		for i := 0; i < v.NumField(); i++ {
			f := v.Type().Field(i)
			name := f.Tag.Get("json")
			if f.PkgPath != "" || name == "" || strings.Contains(name, ",") || name == "-" {
				return ErrInvalid
			}
			fields[name] = i
		}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return ErrInvalid
			}
			s, ok := key.(string)
			i, found := fields[s]
			if !ok || !found || seen[s] {
				return ErrInvalid
			}
			seen[s] = true
			if err = decodeValue(d, v.Field(i), depth+1); err != nil {
				return err
			}
		}
		if _, err := d.Token(); err != nil || len(seen) != len(fields) {
			return ErrInvalid
		}
	case reflect.Slice:
		if t != json.Delim('[') {
			return ErrInvalid
		}
		v.Set(reflect.MakeSlice(v.Type(), 0, 0))
		for d.More() {
			x := reflect.New(v.Type().Elem()).Elem()
			if err := decodeValue(d, x, depth+1); err != nil {
				return err
			}
			v.Set(reflect.Append(v, x))
		}
		if _, err := d.Token(); err != nil {
			return ErrInvalid
		}
	case reflect.String:
		s, ok := t.(string)
		if !ok || len(s) > 64<<10 {
			return ErrInvalid
		}
		v.SetString(s)
	case reflect.Bool:
		b, ok := t.(bool)
		if !ok {
			return ErrInvalid
		}
		v.SetBool(b)
	case reflect.Int, reflect.Int32, reflect.Int64:
		n, ok := t.(json.Number)
		if !ok {
			return ErrInvalid
		}
		x, err := strconv.ParseInt(string(n), 10, v.Type().Bits())
		if err != nil {
			return ErrInvalid
		}
		v.SetInt(x)
	case reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uint:
		n, ok := t.(json.Number)
		if !ok {
			return ErrInvalid
		}
		x, err := strconv.ParseUint(string(n), 10, v.Type().Bits())
		if err != nil {
			return ErrInvalid
		}
		v.SetUint(x)
	default:
		return ErrInvalid
	}
	return nil
}
