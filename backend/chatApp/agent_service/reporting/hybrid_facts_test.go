package reporting

import (
	"strings"
	"testing"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	rc "ai-eino-interview-agent/chatApp/contract/interviewreport"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
)

func TestHybridFactsKeepsDetectedChallengedAndResolvedErrors(t *testing.T) {
	errorRecord := func(id string, question int32, status interviewstate.Status, claim, reason, correction string) rc.Error {
		return rc.Error{Record: p.ErrorRecordDTO{
			ID: id, FirstQuestion: question, FirstFactIndex: 0, Status: status,
			Original: ie.FactCheckResult{
				Quote: claim, Claim: claim, Verdict: ie.VerdictIncorrect,
				Severity: ie.SeverityE2, Reason: reason, Correction: correction,
			},
		}}
	}
	contextValue := HybridContext{
		Base: rc.Context{
			Questions: []rc.Question{{
				QuestionIndex: 4, Assessment: &p.AssessmentDTO{RunID: 44},
			}},
			Errors: []rc.Error{
				errorRecord("err-detected", 3, interviewstate.Detected,
					"ImportText 不拒绝空字符串", "源码在入口返回错误", "ImportText 直接拒绝空字符串"),
				errorRecord("err-challenged", 4, interviewstate.Challenged,
					"ImportText 不分块", "源码显示调用 SplitMarkdown", "ImportText 先调用 SplitMarkdown"),
				errorRecord("err-resolved", 5, interviewstate.Resolved,
					"旧错误", "源码反驳", "已核验纠正"),
			},
		},
		Verification: []HybridRun{{
			RunID: 44, Status: "hybrid_v2", Claims: []HybridClaim{{
				ClaimID: "claim-4", FactIndex: 1, Verdict: "incorrect", Severity: "E2",
				Claim: "ImportText 不分块", Reason: "源码显示调用 SplitMarkdown",
				Correction: "ImportText 先调用 SplitMarkdown",
				Evidence: []fv.EvidenceLocationV2{{
					CitationID: "citation-4", Domain: fv.EvidenceDomainPrivate,
					Path: "milvus/importer.go", StartLine: 90, EndLine: 96,
					Quote: `if content == ""`,
				}},
			}},
		}},
	}
	got := hybridFacts(contextValue, 0)
	for _, want := range []string{
		"ErrorID=err-detected status=detected",
		"ErrorID=err-challenged status=challenged",
		"ErrorID=err-resolved status=resolved",
		"severity=E2", "original_claim=ImportText 不拒绝空字符串",
		"reason=源码在入口返回错误",
		"source_correction=ImportText 直接拒绝空字符串",
		"Evidence CitationID=citation-4", "Path=milvus/importer.go",
		"Lines=90-96", `Quote=if content == ""`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("report fact context missing %q:\n%s", want, got)
		}
	}
}

func TestHybridFactsDoesNotPromoteUnknownToConfirmedError(t *testing.T) {
	contextValue := HybridContext{
		Base: rc.Context{
			Questions: []rc.Question{{
				QuestionIndex: 1, Assessment: &p.AssessmentDTO{RunID: 1},
			}},
			Errors: []rc.Error{},
		},
		Verification: []HybridRun{{
			RunID: 1, Status: "hybrid_v2", Claims: []HybridClaim{{
				ClaimID: "unknown-1", FactIndex: 0, Verdict: "unknown", Severity: "none",
				Claim: "无法核验的主张", Reason: "证据不足",
			}},
		}},
	}
	got := hybridFacts(contextValue, 0)
	if strings.Contains(got, "\nErrorID=") || !strings.Contains(got, "结论=unknown") {
		t.Fatalf("unknown claim was promoted or omitted:\n%s", got)
	}
}
