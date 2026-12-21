package questiongeneration

import (
	"context"
	"strings"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/structured"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	qplan "ai-eino-interview-agent/internal/service/questionplan"
)

const strictProjectOutputJSON = `{"assessment_points":[{"description":"说明实现边界","kind":"project_fact","importance":"required","evidence_refs":["E1"],"evaluation_criteria":"回答需说明实现和限制","acceptable_alternatives":[]}],"question_text":"请说明项目的实现边界"}`

func decodeQuestionOutput(t *testing.T, text string) modelQuestionOutput {
	t.Helper()
	output, err := structured.DecodeObject[modelQuestionOutput](text)
	if err != nil {
		t.Fatalf("decode output: %v", err)
	}
	return output
}

func validProjectOutput() modelQuestionOutput {
	return modelQuestionOutput{
		AssessmentPoints: []modelAssessmentPoint{{
			Description: "说明实现边界", Kind: plan.ProjectFact, Importance: plan.PointRequired,
			EvidenceRefs: []string{"E1"}, EvaluationCriteria: "回答需说明实现和限制",
			AcceptableAlternatives: []string{},
		}},
		QuestionText: "请说明项目的实现边界",
	}
}

func requireDetailInt(t *testing.T, name string, got *int, want int) {
	t.Helper()
	if got == nil || *got != want {
		t.Fatalf("%s=%v want=%d", name, got, want)
	}
}

func TestQuestionOutputExampleMatchesRealValidator(t *testing.T) {
	for _, requiredText := range []string{
		"project_fact", "public_fact", "reasoning", "open_design",
		"required", "extension", "assessment_points", "question_text",
		questionOutputExample,
	} {
		if !strings.Contains(questionSystemInstruction, requiredText) {
			t.Fatalf("system instruction missing contract text %q", requiredText)
		}
	}

	output := decodeQuestionOutput(t, questionOutputExample)
	projectQuestion := syntheticQuestionPlan(plan.ProjectGrounded, "")
	projectResult := syntheticStage43Result(projectQuestion, qplan.StatusFound, 1)
	if err := validateModelOutput(projectQuestion, qplan.StatusFound, projectResult.View.Context, nil, output); err != nil {
		t.Fatalf("minimal example rejected with project evidence: %v", err)
	}
	generalQuestion := syntheticQuestionPlan(plan.General, "")
	if err := validateModelOutput(generalQuestion, qplan.StatusNotRequested, qplan.ModelEvidenceContext{}, nil, output); err != nil {
		t.Fatalf("minimal example rejected for General: %v", err)
	}
	if len(output.AssessmentPoints) != 1 || len(output.AssessmentPoints[0].EvidenceRefs) != 0 {
		t.Fatal("minimal example must not fabricate evidence references")
	}

	projectOutput := decodeQuestionOutput(t, strictProjectOutputJSON)
	if err := validateModelOutput(projectQuestion, qplan.StatusFound, projectResult.View.Context, nil, projectOutput); err != nil {
		t.Fatalf("project evidence example rejected: %v", err)
	}
	if len(projectOutput.AssessmentPoints[0].EvidenceRefs) != 1 ||
		projectOutput.AssessmentPoints[0].EvidenceRefs[0] != "E1" {
		t.Fatal("project evidence example did not preserve the provided ref id")
	}
}

func TestValidateModelOutputFieldErrorCodes(t *testing.T) {
	question := syntheticQuestionPlan(plan.ProjectGrounded, "")
	result := syntheticStage43Result(question, qplan.StatusFound, 1)
	for _, test := range []struct {
		name   string
		mutate func(*modelQuestionOutput)
		code   string
		field  string
		point  int
		count  *int
		length *int
		limit  *int
	}{
		{
			name:   "question_text_empty",
			mutate: func(v *modelQuestionOutput) { v.QuestionText = "" },
			code:   "question_text_invalid", field: "question_text",
			length: intRef(0), limit: intRef(4096),
		},
		{
			name:   "question_text_too_long",
			mutate: func(v *modelQuestionOutput) { v.QuestionText = strings.Repeat("x", 4097) },
			code:   "question_text_invalid", field: "question_text",
			length: intRef(4097), limit: intRef(4096),
		},
		{
			name:   "assessment_points_empty",
			mutate: func(v *modelQuestionOutput) { v.AssessmentPoints = nil },
			code:   "assessment_points_count_invalid", field: "assessment_points",
			count: intRef(0), limit: intRef(12),
		},
		{
			name: "assessment_points_too_many",
			mutate: func(v *modelQuestionOutput) {
				point := v.AssessmentPoints[0]
				v.AssessmentPoints = make([]modelAssessmentPoint, 13)
				for i := range v.AssessmentPoints {
					v.AssessmentPoints[i] = point
				}
			},
			code: "assessment_points_count_invalid", field: "assessment_points",
			count: intRef(13), limit: intRef(12),
		},
		{
			name:   "description_empty",
			mutate: func(v *modelQuestionOutput) { v.AssessmentPoints[0].Description = "" },
			code:   "point_description_invalid", field: "assessment_points[1].description", point: 1,
			length: intRef(0), limit: intRef(1024),
		},
		{
			name:   "description_too_long",
			mutate: func(v *modelQuestionOutput) { v.AssessmentPoints[0].Description = strings.Repeat("x", 1025) },
			code:   "point_description_invalid", field: "assessment_points[1].description", point: 1,
			length: intRef(1025), limit: intRef(1024),
		},
		{
			name:   "kind_invalid",
			mutate: func(v *modelQuestionOutput) { v.AssessmentPoints[0].Kind = "conceptual" },
			code:   "point_kind_invalid", field: "assessment_points[1].kind", point: 1,
		},
		{
			name:   "importance_invalid",
			mutate: func(v *modelQuestionOutput) { v.AssessmentPoints[0].Importance = "high" },
			code:   "point_importance_invalid", field: "assessment_points[1].importance", point: 1,
		},
		{
			name:   "evaluation_criteria_empty",
			mutate: func(v *modelQuestionOutput) { v.AssessmentPoints[0].EvaluationCriteria = "" },
			code:   "point_evaluation_criteria_invalid", field: "assessment_points[1].evaluation_criteria", point: 1,
			length: intRef(0), limit: intRef(2048),
		},
		{
			name: "alternatives_too_many",
			mutate: func(v *modelQuestionOutput) {
				v.AssessmentPoints[0].AcceptableAlternatives = []string{"a", "b", "c", "d", "e", "f", "g"}
			},
			code: "point_alternatives_count_invalid", field: "assessment_points[1].acceptable_alternatives", point: 1,
			count: intRef(7), limit: intRef(6),
		},
		{
			name: "alternative_empty",
			mutate: func(v *modelQuestionOutput) {
				v.AssessmentPoints[0].AcceptableAlternatives = []string{""}
			},
			code: "point_alternative_invalid", field: "assessment_points[1].acceptable_alternatives[1]", point: 1,
			length: intRef(0), limit: intRef(512),
		},
		{
			name:   "project_fact_without_refs",
			mutate: func(v *modelQuestionOutput) { v.AssessmentPoints[0].EvidenceRefs = []string{} },
			code:   "evidence_refs_missing_for_project_fact", field: "assessment_points[1].evidence_refs", point: 1,
			count: intRef(0),
		},
		{
			name:   "public_fact_with_refs",
			mutate: func(v *modelQuestionOutput) { v.AssessmentPoints[0].Kind = plan.PublicFact },
			code:   "evidence_refs_not_allowed_for_public_fact", field: "assessment_points[1].evidence_refs", point: 1,
			count: intRef(1),
		},
		{
			name:   "duplicate_ref",
			mutate: func(v *modelQuestionOutput) { v.AssessmentPoints[0].EvidenceRefs = []string{"E1", "E1"} },
			code:   "evidence_ref_duplicate", field: "assessment_points[1].evidence_refs", point: 1,
			count: intRef(2),
		},
		{
			name:   "unavailable_ref",
			mutate: func(v *modelQuestionOutput) { v.AssessmentPoints[0].EvidenceRefs = []string{"E9"} },
			code:   "evidence_ref_unavailable", field: "assessment_points[1].evidence_refs", point: 1,
			count: intRef(1),
		},
		{
			name:   "required_point_missing",
			mutate: func(v *modelQuestionOutput) { v.AssessmentPoints[0].Importance = plan.PointExtension },
			code:   "required_point_missing", field: "assessment_points",
			count: intRef(1),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			output := validProjectOutput()
			test.mutate(&output)
			err := validateModelOutput(question, qplan.StatusFound, result.View.Context, nil, output)
			if err == nil {
				t.Fatal("invalid output was accepted")
			}
			code, detail := errorDiagnostic(err)
			if code != test.code || detail.Field != test.field {
				t.Fatalf("code=%s field=%s want=%s/%s", code, detail.Field, test.code, test.field)
			}
			if test.point > 0 {
				if detail.PointIndex == nil || *detail.PointIndex != test.point {
					t.Fatalf("point_index=%v want=%d", detail.PointIndex, test.point)
				}
			}
			if test.count != nil {
				requireDetailInt(t, "count", detail.Count, *test.count)
			}
			if test.length != nil {
				requireDetailInt(t, "length", detail.Length, *test.length)
			}
			if test.limit != nil {
				requireDetailInt(t, "limit", detail.Limit, *test.limit)
			}
		})
	}
}

func TestStrictJSONFieldErrorClassification(t *testing.T) {
	missingKind := strings.Replace(strictProjectOutputJSON, `"kind":"project_fact",`, "", 1)
	unknownField := strings.Replace(strictProjectOutputJSON, `"description":"说明实现边界",`, `"description":"说明实现边界","extra":"x",`, 1)
	nullField := strings.Replace(strictProjectOutputJSON, `"description":"说明实现边界"`, `"description":null`, 1)
	for _, test := range []struct {
		name, text, code, field string
		point                   int
	}{
		{"missing_kind", missingKind, "missing_field", "assessment_points[0].kind", 1},
		{"unknown_field", unknownField, "unknown_field", "assessment_points[0].extra", 1},
		{"null_field", nullField, "null_forbidden", "assessment_points[0].description", 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := structured.DecodeObject[modelQuestionOutput](test.text)
			if err == nil {
				t.Fatal("strict decoder accepted invalid JSON")
			}
			failure := strictJSONOutputError(err)
			if failure.code != test.code || failure.detail.Field != test.field {
				t.Fatalf("code=%s field=%s want=%s/%s", failure.code, failure.detail.Field, test.code, test.field)
			}
			if failure.detail.PointIndex == nil || *failure.detail.PointIndex != test.point {
				t.Fatalf("point_index=%v want=%d", failure.detail.PointIndex, test.point)
			}
		})
	}
}

func TestFieldSpecificRewriteFeedback(t *testing.T) {
	_, result := diagnosticCampusQuestion()
	for _, test := range []struct {
		name, first string
		code        string
		field       string
		want        []string
	}{
		{
			name:  "kind",
			first: strings.Replace(strictProjectOutputJSON, `"kind":"project_fact"`, `"kind":"conceptual"`, 1),
			code:  "point_kind_invalid", field: "assessment_points[1].kind",
			want: []string{"project_fact", "public_fact", "reasoning", "open_design"},
		},
		{
			name:  "importance",
			first: strings.Replace(strictProjectOutputJSON, `"importance":"required"`, `"importance":"high"`, 1),
			code:  "point_importance_invalid", field: "assessment_points[1].importance",
			want: []string{"required", "extension"},
		},
		{
			name:  "missing_kind",
			first: strings.Replace(strictProjectOutputJSON, `"kind":"project_fact",`, "", 1),
			code:  "missing_field", field: "assessment_points[0].kind",
			want: []string{"JSON 结构或字段不合法", "project_fact", "public_fact"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			captured := captureQuestionGenerationDiagnostics(t)
			chat := &scriptedQuestionChat{responses: []string{
				test.first,
				projectModelOutput("rewritten valid question", "E1", "valid evidence reference"),
			}}
			store := newFakeBasisStore()
			service, err := New(chat, store, DefaultConfig())
			if err != nil {
				t.Fatal(err)
			}
			out, err := service.Run(context.Background(), Request{Evidence: result, QuestionIndex: 1, AllowRewrite: true})
			if err != nil || out.Status != StatusGenerated || chat.calls != 2 || store.saves != 1 {
				t.Fatalf("field rewrite err=%v status=%s calls=%d saves=%d", err, out.Status, chat.calls, store.saves)
			}
			for _, want := range test.want {
				if !strings.Contains(chat.users[1], want) {
					t.Fatalf("rewrite feedback missing %q", want)
				}
			}
			if len(*captured) != 1 {
				t.Fatalf("diagnostic lines=%d", len(*captured))
			}
			got := (*captured)[0]
			if got.FirstAttemptCode != test.code || got.RewriteTriggerCode != test.code ||
				got.FirstAttemptDetail == nil || got.FirstAttemptDetail.Field != test.field ||
				got.RewriteAttemptCode != "ok" || got.FinalErrorCode != "ok" {
				t.Fatalf("unexpected field diagnostic: %+v detail=%+v", got, got.FirstAttemptDetail)
			}
		})
	}
}
