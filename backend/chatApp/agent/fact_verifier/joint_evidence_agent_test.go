package fact_verifier

import (
	"context"
	"strings"
	"testing"
)

const validJointDraft = `{"results":[{"claim_id":"claim_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","domain_results":[{"evidence_domain":"public_technical","relation":"supports","coverage":"full","citations":[{"citation_id":"cite_1","quote":"Redis 支持过期"}],"reason":"公共证据支持原因"},{"evidence_domain":"private_project","relation":"supports","coverage":"full","citations":[{"citation_id":"private_1","quote":"项目读取 Redis"}],"reason":"源码支持实现"}],"overall_relation":"supports","overall_reason":"两域证据支持整体命题","necessary_premise":"none","refuted_proposition":"","necessity_basis":"","correction_text":"","correction_evidence_refs":[],"correction_support_status":"not_needed","unresolved":[]}]}`

func TestDecodeJointSemanticV2Strict(t *testing.T) {
	draft, err := DecodeJointSemanticV2(validJointDraft)
	if err != nil || len(draft.Results) != 1 || len(draft.Results[0].DomainResults) != 2 {
		t.Fatal("valid joint draft", draft, err)
	}
	cases := []struct {
		name string
		raw  string
	}{
		{"unknown_field", strings.Replace(validJointDraft, `"unresolved":[]`, `"unresolved":[],"final_verdict":"correct"`, 1)},
		{"null", strings.Replace(validJointDraft, `"unresolved":[]`, `"unresolved":null`, 1)},
		{"duplicate_domain", strings.Replace(validJointDraft, `"evidence_domain":"private_project"`, `"evidence_domain":"public_technical"`, 1)},
		{"bad_relation", strings.Replace(validJointDraft, `"relation":"supports"`, `"relation":"winner"`, 1)},
		{"missing_support_citation", strings.Replace(validJointDraft, `"citations":[{"citation_id":"cite_1","quote":"Redis 支持过期"}]`, `"citations":[]`, 1)},
		{"bad_necessary", strings.Replace(validJointDraft, `"necessary_premise":"none"`, `"necessary_premise":"direct_clause"`, 1)},
		{"unexpected_correction", strings.Replace(validJointDraft, `"correction_text":""`, `"correction_text":"公共知识声称的错误答案"`, 1)},
		{"missing_correction_refs", strings.Replace(validJointDraft, `"correction_evidence_refs":[]`, `"correction_evidence_refs":"cite_1"`, 1)},
		{"duplicate_correction_ref", strings.Replace(validJointDraft, `"correction_evidence_refs":[]`, `"correction_evidence_refs":["cite_1","cite_1"]`, 1)},
		{"bad_correction_status", strings.Replace(validJointDraft, `"correction_support_status":"not_needed"`, `"correction_support_status":"confirmed"`, 1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DecodeJointSemanticV2(tc.raw); err == nil {
				t.Fatal("invalid draft accepted")
			}
		})
	}
}

func TestNewJointEvidenceAgentV2RejectsNilModel(t *testing.T) {
	if _, err := NewJointEvidenceAgentV2(context.Background(), nil); err == nil {
		t.Fatal("nil model accepted")
	}
}

func TestDecodeJointSemanticV2AcceptsBoundNaturalLanguageCorrection(t *testing.T) {
	const raw = `{"results":[{"claim_id":"claim_refute","domain_results":[{"evidence_domain":"private_project","relation":"refutes","coverage":"full","citations":[{"citation_id":"private_1","quote":"if content == \"\" { return nil, err }"}],"reason":"源码直接拒绝空内容"}],"overall_relation":"refutes","overall_reason":"原命题与入口行为相反","necessary_premise":"none","refuted_proposition":"","necessity_basis":"","correction_text":"ImportText 会直接拒绝空字符串，但不会覆盖仅由空白字符组成的文本。","correction_evidence_refs":["private_1"],"correction_support_status":"supported","unresolved":[]}]}`
	draft, err := DecodeJointSemanticV2(raw)
	if err != nil || len(draft.Results) != 1 ||
		draft.Results[0].CorrectionStatus != "supported" ||
		draft.Results[0].CorrectionText == "" ||
		len(draft.Results[0].CorrectionRefs) != 1 {
		t.Fatalf("natural-language correction draft rejected: %+v %v", draft, err)
	}
}

func TestDecodeJointSemanticV2PartialIsolatesMalformedRow(t *testing.T) {
	row := strings.TrimSuffix(strings.TrimPrefix(validJointDraft, `{"results":[`), `]}`)
	raw := `{"results":[` + row + `,{"claim_id":"claim_bad","unexpected":true}]}`
	if _, err := DecodeJointSemanticV2(raw); err == nil {
		t.Fatal("strict decoder accepted malformed sibling row")
	}
	draft, invalidRows, err := DecodeJointSemanticV2Partial(raw)
	if err != nil || invalidRows != 1 || len(draft.Results) != 1 ||
		draft.Results[0].ClaimID != "claim_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("partial decode failed: draft=%+v invalid=%d err=%v", draft, invalidRows, err)
	}
}
