package structured

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

const qualityJSON = `{"completeness":"sufficient","depth":"sufficient","reasoning":"sufficient","engineering":"not_applicable","innovation":"not_applicable","strengths":[],"deficiencies":[],"follow_up_topics":[]}`

func TestDecodeQualityObject(t *testing.T) {
	tests := []struct {
		name, text string
		valid      bool
	}{
		{"valid", qualityJSON, true},
		{"whitespace", " \n" + qualityJSON + "\t", true},
		{"empty", "", false},
		{"null", "null", false},
		{"array", "[]", false},
		{"string", `"object"`, false},
		{"zero", "{}", false},
		{"fence", "```json\n" + qualityJSON + "\n```", false},
		{"prefix", "评价如下：" + qualityJSON, false},
		{"suffix", qualityJSON + " explanation", false},
		{"second_object", qualityJSON + "{}", false},
		{"trailing_null", qualityJSON + "null", false},
		{"truncated", qualityJSON[:len(qualityJSON)-1], false},
		{"trailing_comma", qualityJSON[:len(qualityJSON)-1] + ",}", false},
		{"unknown", strings.Replace(qualityJSON, `"depth":`, `"extra":[],"depth":`, 1), false},
		{"duplicate", strings.Replace(qualityJSON, `"depth":`, `"depth":"sufficient","depth":`, 1), false},
		{"escaped_duplicate", strings.Replace(qualityJSON, `"depth":`, `"de\u0070th":"sufficient","depth":`, 1), false},
		{"case_alias", strings.Replace(qualityJSON, `"depth":`, `"Depth":`, 1), false},
		{"case_extra", strings.Replace(qualityJSON, `"depth":`, `"DEPTH":"sufficient","depth":`, 1), false},
		{"string_null", strings.Replace(qualityJSON, `"completeness":"sufficient"`, `"completeness":null`, 1), false},
		{"string_number", strings.Replace(qualityJSON, `"completeness":"sufficient"`, `"completeness":1`, 1), false},
		{"string_bool", strings.Replace(qualityJSON, `"completeness":"sufficient"`, `"completeness":true`, 1), false},
		{"array_null", strings.Replace(qualityJSON, `"strengths":[]`, `"strengths":null`, 1), false},
		{"array_string", strings.Replace(qualityJSON, `"strengths":[]`, `"strengths":"none"`, 1), false},
		{"array_object", strings.Replace(qualityJSON, `"strengths":[]`, `"strengths":{}`, 1), false},
		{"item_null", strings.Replace(qualityJSON, `"strengths":[]`, `"strengths":[null]`, 1), false},
		{"item_number", strings.Replace(qualityJSON, `"strengths":[]`, `"strengths":[1]`, 1), false},
		{"item_object", strings.Replace(qualityJSON, `"strengths":[]`, `"strengths":[{}]`, 1), false},
		{"braces_and_escapes", strings.Replace(qualityJSON, `"strengths":[]`, `"strengths":["含 } { 和 \"引号\"、\\路径"]`, 1), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := DecodeObject[intervieweval.QualityAssessment](tt.text)
			if (err == nil) != tt.valid {
				t.Fatalf("DecodeObject() = %v, want valid=%v", err, tt.valid)
			}
			if err != nil && !reflect.DeepEqual(result, intervieweval.QualityAssessment{}) {
				t.Fatal("decode failure returned partial data")
			}
			if tt.valid && (result.Strengths == nil || result.Deficiencies == nil || result.FollowUpTopics == nil) {
				t.Fatal("JSON empty arrays must remain non-nil slices")
			}
		})
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(qualityJSON), &fields); err != nil {
		t.Fatal(err)
	}
	for field := range fields {
		t.Run("missing/"+field, func(t *testing.T) {
			var copyFields map[string]json.RawMessage
			_ = json.Unmarshal([]byte(qualityJSON), &copyFields)
			delete(copyFields, field)
			data, _ := json.Marshal(copyFields)
			if _, err := DecodeObject[intervieweval.QualityAssessment](string(data)); err == nil {
				t.Fatal("missing required field accepted")
			}
		})
	}
}

func TestDecodeNestedObjects(t *testing.T) {
	type item struct {
		Name string `json:"name"`
	}
	type envelope struct {
		Items []item `json:"items"`
	}
	for _, text := range []string{
		`{"items":[{"name":"a","name":"b"}]}`,
		`{"items":[{"Name":"a"}]}`,
		`{"items":[{"name":"a","extra":"b"}]}`,
		`{"items":[{}]}`,
		`{"items":[null]}`,
	} {
		if _, err := DecodeObject[envelope](text); err == nil {
			t.Fatalf("accepted %s", text)
		}
	}
	if _, err := DecodeObject[envelope](`{"items":[{"name":"a"}]}`); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeObject[string](`"a"`); err == nil {
		t.Fatal("non-object destination accepted")
	}
}
