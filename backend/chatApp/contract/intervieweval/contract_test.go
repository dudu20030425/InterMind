package intervieweval

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func validInput() AssessmentInput {
	return AssessmentInput{
		QuestionIndex: 2, Question: "查询的复杂度是多少？", Answer: "查询复杂度为 O(1)。",
		Domain: "Go", Difficulty: "medium",
		History: []DialogueTurn{{QuestionIndex: 1, Question: "介绍项目", Answer: "实现过缓存。"}},
	}
}

func validAssessment() AnswerAssessment {
	return AnswerAssessment{
		QuestionIndex: 2,
		Quality: QualityAssessment{
			Completeness: QualitySufficient, Depth: QualityInsufficient,
			Reasoning: QualitySufficient, Engineering: QualityNotApplicable,
			Innovation: QualityNotApplicable,
			Strengths:  []string{"表达简洁"}, Deficiencies: []string{"未解释前提"},
			FollowUpTopics: []string{"最坏情况"},
		},
		Fact: FactAssessment{
			Status: FactStatusCompleted,
			Claims: []FactCheckResult{{
				Quote: "O(1)", Claim: "查询具有常数复杂度", ClaimType: ClaimTypeComplexity,
				Verdict: VerdictUnknown, Severity: SeverityNone, Reason: "未说明数据结构与查询条件",
			}},
		},
	}
}

func TestAnswerAssessmentValidate(t *testing.T) {
	tests := []struct {
		name   string
		change func(*AssessmentInput, *AnswerAssessment)
		want   string
	}{
		{"valid", func(*AssessmentInput, *AnswerAssessment) {}, ""},
		{"zero_input", func(in *AssessmentInput, _ *AnswerAssessment) { *in = AssessmentInput{} }, "input: question_index"},
		{"zero_result", func(_ *AssessmentInput, a *AnswerAssessment) { *a = AnswerAssessment{} }, "question_index"},
		{"negative_index", func(in *AssessmentInput, _ *AnswerAssessment) { in.QuestionIndex = -1 }, "input: question_index"},
		{"blank_question", func(in *AssessmentInput, _ *AnswerAssessment) { in.Question = " \t" }, "input: question"},
		{"blank_answer", func(in *AssessmentInput, _ *AnswerAssessment) { in.Answer = "\n" }, "input: answer"},
		{"blank_domain", func(in *AssessmentInput, _ *AnswerAssessment) { in.Domain = "" }, "input: domain"},
		{"blank_difficulty", func(in *AssessmentInput, _ *AnswerAssessment) { in.Difficulty = " " }, "input: difficulty"},
		{"empty_history", func(in *AssessmentInput, _ *AnswerAssessment) { in.History = nil }, ""},
		{"history_index", func(in *AssessmentInput, _ *AnswerAssessment) { in.History[0].QuestionIndex = 0 }, "history[0]: question_index"},
		{"history_question", func(in *AssessmentInput, _ *AnswerAssessment) { in.History[0].Question = "" }, "history[0]: question"},
		{"history_answer", func(in *AssessmentInput, _ *AnswerAssessment) { in.History[0].Answer = "" }, "history[0]: answer"},
		{"index_mismatch", func(_ *AssessmentInput, a *AnswerAssessment) { a.QuestionIndex = 1 }, "question_index"},
		{"zero_quality", func(_ *AssessmentInput, a *AnswerAssessment) { a.Quality = QualityAssessment{} }, "quality: completeness"},
		{"blank_strength", func(_ *AssessmentInput, a *AnswerAssessment) { a.Quality.Strengths = []string{" "} }, "strengths[0]"},
		{"blank_deficiency", func(_ *AssessmentInput, a *AnswerAssessment) { a.Quality.Deficiencies = []string{""} }, "deficiencies[0]"},
		{"blank_topic", func(_ *AssessmentInput, a *AnswerAssessment) { a.Quality.FollowUpTopics = []string{"\t"} }, "follow_up_topics[0]"},
		{"zero_fact", func(_ *AssessmentInput, a *AnswerAssessment) { a.Fact = FactAssessment{} }, "fact: status"},
		{"invalid_status", func(_ *AssessmentInput, a *AnswerAssessment) { a.Fact.Status = "failed" }, "fact: status"},
		{"completed_nil", func(_ *AssessmentInput, a *AnswerAssessment) { a.Fact.Claims = nil }, "claims: completed"},
		{"completed_empty", func(_ *AssessmentInput, a *AnswerAssessment) { a.Fact.Claims = []FactCheckResult{} }, "claims: completed"},
		{"no_claims_nil", func(_ *AssessmentInput, a *AnswerAssessment) {
			a.Fact = FactAssessment{Status: FactStatusNoCheckableClaims}
		}, ""},
		{"no_claims_empty", func(_ *AssessmentInput, a *AnswerAssessment) {
			a.Fact = FactAssessment{Status: FactStatusNoCheckableClaims, Claims: []FactCheckResult{}}
		}, ""},
		{"no_claims_with_claim", func(_ *AssessmentInput, a *AnswerAssessment) { a.Fact.Status = FactStatusNoCheckableClaims }, "claims: no_checkable_claims"},
		{"zero_claim", func(_ *AssessmentInput, a *AnswerAssessment) { a.Fact.Claims[0] = FactCheckResult{} }, "claims[0]: quote"},
		{"blank_quote", func(_ *AssessmentInput, a *AnswerAssessment) { a.Fact.Claims[0].Quote = " " }, "quote"},
		{"quote_not_in_answer", func(_ *AssessmentInput, a *AnswerAssessment) { a.Fact.Claims[0].Quote = "O(n)" }, "quote"},
		{"quote_only_in_history", func(in *AssessmentInput, a *AnswerAssessment) { a.Fact.Claims[0].Quote = in.History[0].Answer }, "quote"},
		{"quote_not_normalized", func(_ *AssessmentInput, a *AnswerAssessment) { a.Fact.Claims[0].Quote = " O(1) " }, "quote"},
		{"unicode_quote", func(_ *AssessmentInput, a *AnswerAssessment) { a.Fact.Claims[0].Quote = "查询复杂度" }, ""},
		{"blank_claim", func(_ *AssessmentInput, a *AnswerAssessment) { a.Fact.Claims[0].Claim = " " }, "claim"},
		{"empty_claim_type", func(_ *AssessmentInput, a *AnswerAssessment) { a.Fact.Claims[0].ClaimType = "" }, "claim_type"},
		{"invalid_claim_type", func(_ *AssessmentInput, a *AnswerAssessment) { a.Fact.Claims[0].ClaimType = "opinion" }, "claim_type"},
		{"empty_verdict", func(_ *AssessmentInput, a *AnswerAssessment) { a.Fact.Claims[0].Verdict = "" }, "verdict"},
		{"invalid_verdict", func(_ *AssessmentInput, a *AnswerAssessment) { a.Fact.Claims[0].Verdict = "false" }, "verdict"},
		{"unknown_reason", func(_ *AssessmentInput, a *AnswerAssessment) { a.Fact.Claims[0].Reason = " " }, "reason"},
		{"correct_reason", func(_ *AssessmentInput, a *AnswerAssessment) {
			a.Fact.Claims[0].Verdict = VerdictCorrect
			a.Fact.Claims[0].Reason = ""
		}, "reason"},
		{"incorrect_reason", func(_ *AssessmentInput, a *AnswerAssessment) {
			r := &a.Fact.Claims[0]
			r.Verdict, r.Severity, r.Correction, r.Reason = VerdictIncorrect, SeverityE1, "补充条件", ""
		}, "reason"},
		{"incorrect_correction", func(_ *AssessmentInput, a *AnswerAssessment) {
			r := &a.Fact.Claims[0]
			r.Verdict, r.Severity, r.Correction = VerdictIncorrect, SeverityE1, " \n"
		}, "correction"},
		{"later_claim_invalid", func(_ *AssessmentInput, a *AnswerAssessment) {
			a.Fact.Claims = append(a.Fact.Claims, FactCheckResult{})
		}, "claims[1]: quote"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in, a := validInput(), validAssessment()
			tt.change(&in, &a)
			beforeIn, _ := json.Marshal(in)
			beforeA, _ := json.Marshal(a)
			err := a.Validate(in)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want error containing %q", err, tt.want)
			}
			afterIn, _ := json.Marshal(in)
			afterA, _ := json.Marshal(a)
			if string(beforeIn) != string(afterIn) || string(beforeA) != string(afterA) {
				t.Fatal("validation mutated its input")
			}
		})
	}
}

func TestQualityLevels(t *testing.T) {
	for _, field := range []string{"Completeness", "Depth", "Reasoning", "Engineering", "Innovation"} {
		for _, level := range []QualityLevel{QualitySufficient, QualityInsufficient, QualityNotApplicable, "", "excellent"} {
			t.Run(field+"/"+string(level), func(t *testing.T) {
				q := validAssessment().Quality
				q.Strengths, q.Deficiencies, q.FollowUpTopics = nil, nil, nil
				reflect.ValueOf(&q).Elem().FieldByName(field).SetString(string(level))
				wantValid := level == "sufficient" || level == "insufficient" || level == "not_applicable"
				if err := q.Validate(); (err == nil) != wantValid {
					t.Fatalf("Validate() = %v, want valid=%v", err, wantValid)
				}
			})
		}
	}
}

func TestFactEnums(t *testing.T) {
	for _, claimType := range []ClaimType{ClaimTypeDefinition, ClaimTypeFormula, ClaimTypePrinciple, ClaimTypeComplexity, ClaimTypeAPIBehavior, ClaimTypeOther} {
		t.Run(string(claimType), func(t *testing.T) {
			r := validAssessment().Fact.Claims[0]
			r.ClaimType = claimType
			if err := r.Validate(validInput().Answer); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, verdict := range []Verdict{VerdictCorrect, VerdictIncorrect, VerdictUnknown} {
		for _, severity := range []Severity{SeverityNone, SeverityE1, SeverityE2, SeverityE3, "", "E4"} {
			t.Run(string(verdict)+"/"+string(severity), func(t *testing.T) {
				r := validAssessment().Fact.Claims[0]
				r.Verdict, r.Severity, r.Correction = verdict, severity, "按适用条件修正"
				wantValid := severity == "none" && verdict != VerdictIncorrect ||
					verdict == VerdictIncorrect && (severity == "E1" || severity == "E2" || severity == "E3")
				if err := r.Validate(validInput().Answer); (err == nil) != wantValid {
					t.Fatalf("Validate() = %v, want valid=%v", err, wantValid)
				}
			})
		}
	}
}

func TestJSONContract(t *testing.T) {
	// Golden payloads fix the public JSON names and enum wire values. Strict JSON
	// decoding (unknown/missing keys, null, duplicate keys) is a later concern.
	inputJSON := `{"question_index":2,"question":"查询的复杂度是多少？","answer":"查询复杂度为 O(1)。","domain":"Go","difficulty":"medium","history":[{"question_index":1,"question":"介绍项目","answer":"实现过缓存。"}]}`
	assessmentJSON := `{"question_index":2,"quality":{"completeness":"sufficient","depth":"insufficient","reasoning":"sufficient","engineering":"not_applicable","innovation":"not_applicable","strengths":["表达简洁"],"deficiencies":["未解释前提"],"follow_up_topics":["最坏情况"]},"fact":{"status":"completed","claims":[{"quote":"O(1)","claim":"查询具有常数复杂度","claim_type":"complexity","verdict":"unknown","severity":"none","reason":"未说明数据结构与查询条件","correction":""}]}}`
	tests := []struct {
		name  string
		value any
		out   any
		want  string
	}{
		{"input", validInput(), &AssessmentInput{}, inputJSON},
		{"assessment", validAssessment(), &AnswerAssessment{}, assessmentJSON},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := json.Marshal(tt.value)
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != tt.want {
				t.Fatalf("got %s, want %s", data, tt.want)
			}
			if err := json.Unmarshal(data, tt.out); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(tt.value, reflect.ValueOf(tt.out).Elem().Interface()) {
				t.Fatal("JSON round trip changed the contract")
			}
		})
	}
}
