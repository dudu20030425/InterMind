package reporting

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/fact"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	rc "ai-eino-interview-agent/chatApp/contract/interviewreport"
	"ai-eino-interview-agent/internal/model"
)

func stage64ReportMetadata(t *testing.T) json.RawMessage {
	t.Helper()
	project := fv.TrustedProjectBinding{
		OwnerID: 7, ProjectID: 11, VersionID: 12,
		SnapshotBuildID:      "build-v1",
		SnapshotManifestHash: "manifest-v1", Fixture: true,
	}
	contextValue := HybridContext{
		SchemaVersion: HybridReportV2,
		Base: rc.Context{
			Questions: []rc.Question{{
				QuestionIndex: 1, Question: "secret system question",
				Answer: "candidate original answer", Answered: true,
				Assessment: &p.AssessmentDTO{RunID: 1},
			}},
			Errors: []rc.Error{{
				Source: p.FactSource{RunID: 1},
				Record: p.ErrorRecordDTO{
					Original: ie.FactCheckResult{
						Quote: "candidate original answer", Claim: "candidate claim",
						Verdict: ie.VerdictIncorrect, Severity: ie.SeverityE1,
						Reason: "secret error reason", Correction: "secret error correction",
					},
					Status: "detected",
				},
			}},
		},
		Verification: []HybridRun{{
			RunID: 1, Status: "hybrid_v2", Project: &project,
			Claims: []HybridClaim{{
				ClaimID: "claim-1",
				Citations: []HybridCitation{{
					CitationID: "private-old", SourceID: "private-source", Quote: "secret citation",
				}},
				Reason:     "reason=secret source",
				Correction: "correction=secret citation",
				Derivation: []string{"derivation=secret source"},
				Preliminary: fv.PreliminaryLLM{
					Reason: "preliminary=secret source", Correction: "preliminary correction=secret citation",
				},
				MethodResultsV2: []fact.MethodVerificationResultV2{
					{Method: fv.MethodCodeRAG, Domain: fv.EvidenceDomainPrivate},
					{Method: fv.MethodRule, Domain: ""},
				},
				Evidence: []fv.EvidenceLocationV2{
					{
						CitationID: "private-v2", EvidenceID: "evidence-private",
						Domain: fv.EvidenceDomainPrivate, Quote: "secret source",
						ProjectID: 11, BuildID: "build-v1", ManifestHash: "manifest-v1",
						Path: "internal/secret.go", StartLine: 10, EndLine: 12,
					},
					{
						CitationID: "public-v2", EvidenceID: "evidence-public",
						Domain: fv.EvidenceDomainPublic, Quote: "public source",
						SourceID: "public-rule", Path: "public.md", StartLine: 1, EndLine: 2,
					},
				},
			}},
		}},
	}
	raw, err := json.Marshal(hybridMetadata{
		SchemaVersion: HybridReportV2, Kind: string(Answers),
		ContextHash: "context", OutputHash: "output", Context: contextValue,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestStage64ReportProjectAccessFiltersPrivateEvidence(t *testing.T) {
	for _, test := range []struct {
		name        string
		access      ProjectAccessFunc
		status      string
		privateKept bool
	}{
		{"allowed", func(context.Context, uint, fv.TrustedProjectBinding) bool { return true }, ProjectSourceAvailable, true},
		{"revoked", func(context.Context, uint, fv.TrustedProjectBinding) bool { return false }, ProjectSourceUnavailable, false},
		{"closed_by_default", nil, ProjectSourceUnavailable, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			report := &model.AnswerReport{Records: []*model.AnswerRecordItem{{
				Order: 1, Content: "secret system question",
				Message: []*model.AnswerRecordMsg{{
					Order: 1, Question: "secret system question", Answer: "candidate original answer",
				}},
				Optimization01: stage64ReportMetadata(t),
				Comment: &model.AnswerRecordComment{
					Thinking: "source=secret source; citation=secret citation",
				},
			}}}
			service := &Service{projectAccess: test.access}
			if err := service.sanitizeAnswers(context.Background(), 7, report); err != nil {
				t.Fatal(err)
			}
			var metadata hybridMetadata
			if err := json.Unmarshal(report.Records[0].Optimization01, &metadata); err != nil {
				t.Fatal(err)
			}
			run := metadata.Context.Verification[0]
			claim := run.Claims[0]
			private := false
			public := false
			for _, evidence := range claim.Evidence {
				private = private || evidence.Domain == fv.EvidenceDomainPrivate
				public = public || evidence.Domain == fv.EvidenceDomainPublic
			}
			if run.ProjectSourceStatus != test.status || private != test.privateKept || !public {
				t.Fatalf("run=%+v claim=%+v", run, claim)
			}
			thinking := report.Records[0].Comment.Thinking
			if test.privateKept != strings.Contains(thinking, "secret source") ||
				test.privateKept != strings.Contains(thinking, "secret citation") {
				t.Fatalf("project source redaction=%q", thinking)
			}
			if !test.privateKept {
				serialized, err := json.Marshal(report)
				if err != nil {
					t.Fatal(err)
				}
				for _, secret := range []string{
					"secret source", "secret citation", "secret system question",
					"secret error reason", "secret error correction",
				} {
					if strings.Contains(string(serialized), secret) {
						t.Fatalf("serialized report leaked %q: %s", secret, serialized)
					}
				}
				if report.Records[0].Message[0].Answer != "candidate original answer" {
					t.Fatalf("candidate answer was altered: %+v", report.Records[0].Message[0])
				}
				errorOriginal := metadata.Context.Base.Errors[0].Record.Original
				if errorOriginal.Correction != projectSourceHiddenText ||
					errorOriginal.Reason != "" || errorOriginal.Quote != "candidate original answer" {
					t.Fatalf("historical error source=%+v", errorOriginal)
				}
				claimText := strings.Join([]string{
					claim.Reason, claim.Correction, claim.Preliminary.Reason,
					claim.Preliminary.Correction, strings.Join(claim.Derivation, " "),
				}, " ")
				if strings.Contains(claimText, "secret source") ||
					strings.Contains(claimText, "secret citation") {
					t.Fatalf("private source retained in claim metadata: %+v", claim)
				}
				for _, method := range claim.MethodResultsV2 {
					if method.Domain == fv.EvidenceDomainPrivate || method.Method == fv.MethodCodeRAG {
						t.Fatalf("private method retained: %+v", method)
					}
				}
				if len(claim.Citations) != 0 {
					t.Fatalf("legacy citations retained: %+v", claim.Citations)
				}
			}
		})
	}
}

func TestStage64SummaryRedactsPrivateSourceWhenRevoked(t *testing.T) {
	document := &model.InterviewEvaluation{
		Comment: "fixed=secret source",
		Dimensions: []*model.EvaluationDimension{{
			DimensionName: "技术理解", Evaluation: "evidence=secret source",
			Score: 80, Optimization01: stage64ReportMetadata(t),
		}},
	}
	service := &Service{projectAccess: func(context.Context, uint, fv.TrustedProjectBinding) bool { return false }}
	if err := service.sanitizeSummary(context.Background(), 7, document); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(document.Comment, "secret source") ||
		strings.Contains(document.Dimensions[0].Evaluation, "secret source") {
		t.Fatalf("summary leaked private source: %+v", document)
	}
	var metadata hybridMetadata
	if err := json.Unmarshal(document.Dimensions[0].Optimization01, &metadata); err != nil {
		t.Fatal(err)
	}
	if metadata.Context.Verification[0].ProjectSourceStatus != ProjectSourceUnavailable ||
		len(metadata.Context.Verification[0].Claims[0].Evidence) != 1 ||
		metadata.Context.Verification[0].Claims[0].Evidence[0].Domain != fv.EvidenceDomainPublic {
		t.Fatalf("summary evidence=%+v", metadata.Context.Verification[0].Claims[0].Evidence)
	}
}

func TestStage65AReportModelInputUsesRevokedSourceView(t *testing.T) {
	var metadata hybridMetadata
	if err := json.Unmarshal(stage64ReportMetadata(t), &metadata); err != nil {
		t.Fatal(err)
	}
	service := &Service{
		projectAccess: func(context.Context, uint, fv.TrustedProjectBinding) bool {
			return false
		},
	}
	filtered, unavailable, err := service.reportModelContext(
		context.Background(), 7, metadata.Context,
	)
	if err != nil || !unavailable {
		t.Fatalf("model context unavailable=%v err=%v", unavailable, err)
	}
	serialized, err := json.Marshal(filtered)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{
		"secret source", "secret citation", "secret system question",
		"secret error reason", "secret error correction",
	} {
		if strings.Contains(string(serialized), secret) {
			t.Fatalf("model input leaked %q: %s", secret, serialized)
		}
	}
	for _, retained := range []string{
		"candidate original answer", "public source", ProjectSourceUnavailable,
	} {
		if !strings.Contains(string(serialized), retained) {
			t.Fatalf("model input lost safe value %q: %s", retained, serialized)
		}
	}
}

// Q1 is verified; Q2 is published but unanswered and has no Assessment.
func TestStage65AFinalFixUnansweredProjectQuestionRevocation(t *testing.T) {
	for _, mode := range []string{"revoked", "closed_by_default"} {
		t.Run(mode, func(t *testing.T) {
			var metadata hybridMetadata
			if err := json.Unmarshal(stage64ReportMetadata(t), &metadata); err != nil {
				t.Fatal(err)
			}
			metadata.Context.Base.Questions = append(metadata.Context.Base.Questions, rc.Question{
				QuestionIndex: 2, Question: "private unanswered Q2 body", Answered: false,
			})
			original, err := json.Marshal(metadata)
			if err != nil {
				t.Fatal(err)
			}
			for _, allowed := range []bool{true, false} {
				service := &Service{projectAccess: func(context.Context, uint, fv.TrustedProjectBinding) bool { return allowed }}
				if mode == "closed_by_default" && !allowed {
					service.projectAccess = nil
				}
				filtered, unavailable, err := service.reportModelContext(context.Background(), 7, metadata.Context)
				if err != nil || unavailable == allowed {
					t.Fatalf("unavailable=%v err=%v", unavailable, err)
				}
				modelInput, err := json.Marshal(filtered)
				if err != nil {
					t.Fatal(err)
				}
				answers := &model.AnswerReport{Records: []*model.AnswerRecordItem{{Optimization01: original}}}
				if err := service.sanitizeAnswers(context.Background(), 7, answers); err != nil {
					t.Fatal(err)
				}
				summary := &model.InterviewEvaluation{Dimensions: []*model.EvaluationDimension{{Optimization01: original}}}
				if err := service.sanitizeSummary(context.Background(), 7, summary); err != nil {
					t.Fatal(err)
				}
				for _, view := range []any{answers, summary, json.RawMessage(modelInput)} {
					serialized, err := json.Marshal(view)
					if err != nil {
						t.Fatal(err)
					}
					if strings.Contains(string(serialized), "private unanswered Q2 body") != allowed {
						t.Fatalf("Q2 redaction allowed=%v: %s", allowed, serialized)
					}
					if !strings.Contains(string(serialized), "candidate original answer") {
						t.Fatal("answer lost")
					}
					if !strings.Contains(string(serialized), "public source") {
						t.Fatal("public evidence lost")
					}
				}
				if filtered.Base.Questions[1].Assessment != nil || filtered.Base.Questions[1].Answered {
					t.Fatal("unanswered semantics changed")
				}
				if filtered.Base.Errors[0].Record.Original.Verdict != ie.VerdictIncorrect {
					t.Fatal("fixed verdict changed")
				}
			}
			after, err := json.Marshal(metadata)
			if err != nil || string(after) != string(original) {
				t.Fatal("original persisted context mutated")
			}
		})
	}
}
