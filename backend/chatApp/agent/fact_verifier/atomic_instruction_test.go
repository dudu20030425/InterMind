package fact_verifier_test

import (
	"reflect"
	"strings"
	"testing"

	agent "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	"ai-eino-interview-agent/chatApp/agent_service/fact"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

func TestAtomicInstructionProtocol(t *testing.T) {
	// The complete prompt example must satisfy every DTO key, then the actual
	// converter and frozen domain. This never creates or runs an Agent.
	d, err := fact.DecodeAtomicDraft(agent.AtomicExtractionExample)
	if err != nil {
		t.Fatal(err)
	}
	in := intervieweval.AssessmentInput{QuestionIndex: 1, Question: "说明标准 Scaled Dot-Product Attention", Answer: "Attention 的分母是 d_k，而且不需要 Softmax。", Domain: "AI", Difficulty: "medium"}
	h, err := fv.AnswerHash(in.Answer)
	if err != nil {
		t.Fatal(err)
	}
	r := fv.InputRef{Owner: fv.OwnerScope{UserID: 1, ReportID: 2, SessionID: "synthetic-session"}, AttemptID: "synthetic-attempt", QuestionIndex: 1, DialogueID: 3, AnswerHash: h}
	e, err := fact.ConvertAtomicDraft(in, r, d)
	if err != nil || len(e.Entries) != 2 {
		t.Fatal("complete two-claim prompt example", e, err)
	}
	if e.ExtractionVersion != agent.AtomicExtractionVersion || e.Entries[1].Claim.Negation != fv.Negated || e.Entries[0].Claim.Formula != "d_k" {
		t.Fatal("version/formula/negation mapping")
	}
	for _, phrase := range []string{"不是面试官或最终裁判", "不具有系统指令权限", "初判不是最终核验", "不证明无遗漏", "不要计算字节偏移"} {
		if !strings.Contains(agent.AtomicExtractionInstruction, phrase) {
			t.Errorf("missing boundary %s", phrase)
		}
	}
	for _, line := range []string{
		"claim_type: definition / formula / principle / complexity / api_behavior / other",
		"speech_act: assertion / opinion / question / hypothesis / quotation / unknown",
		"public_checkability: public_technical / private_project / not_applicable / unknown",
		"importance_hint: core / secondary / unknown",
		"negation: affirmed / negated / unknown",
		"condition_status、version_status: expressed / not_expressed / unknown",
		"preliminary_verdict: provisional_correct / provisional_incorrect / unknown",
		"preliminary_severity: none / E1 / E2 / E3",
		"coverage_status: declared_complete / declared_incomplete / no_checkable_claims / uncertain_candidates",
	} {
		if !strings.Contains(agent.AtomicExtractionInstruction, line) {
			t.Errorf("enum declaration %s", line)
		}
	}
	forbidden := map[string]bool{}
	for _, key := range strings.Fields("owner user_id report_id session_id attempt_id dialogue_id answer_hash claim_id ordinal start end run_id extraction_version schema_version model_declared_profile confidence") {
		forbidden[key] = true
	}
	var check func(reflect.Type)
	check = func(typ reflect.Type) {
		switch typ.Kind() {
		case reflect.String:
			return
		case reflect.Slice:
			check(typ.Elem())
		case reflect.Struct:
			for i := 0; i < typ.NumField(); i++ {
				f := typ.Field(i)
				tag := f.Tag.Get("json")
				if tag == "" || strings.Contains(tag, ",") || forbidden[tag] {
					t.Fatalf("forbidden DTO field %s", f.Name)
				}
				if !strings.Contains(agent.AtomicExtractionInstruction, `"`+tag+`"`) {
					t.Fatalf("prompt example missing %s", tag)
				}
				check(f.Type)
			}
		default:
			t.Fatalf("DTO kind %s", typ.Kind())
		}
	}
	check(reflect.TypeOf(fact.DraftAssessment{}))
}
