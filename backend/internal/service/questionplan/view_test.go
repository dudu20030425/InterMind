package questionplan

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	d "ai-eino-interview-agent/internal/domain/coderag"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
	rag "ai-eino-interview-agent/internal/service/coderag"
)

func viewQuestionFixture() plan.QuestionPlan {
	return plan.QuestionPlan{
		Profile: plan.QuestionPlanProfile, Scope: ip.Scope{UserID: 7, ReportID: 13, SessionID: "stage43-view"}, TopicPlanHash: p.HashBytes([]byte("plan")),
		TopicPlanRevision: 2, ProjectID: 9, ProjectVersionID: 11,
		SnapshotBuildID: p.HashBytes([]byte("build")), SnapshotManifest: p.HashBytes([]byte("manifest")),
		Initial: true, SourceIntent: plan.ProjectGrounded, EntryID: string(p.HashBytes([]byte("entry"))),
		TopicID: string(p.HashBytes([]byte("topic"))), CoverageKey: string(p.HashBytes([]byte("coverage"))),
		TargetName: "Code RAG", QuestionIntent: topic.IntentReliability, CognitiveDepth: topic.DepthAnalyze,
		Objective: "考察检索失败与原文完整性边界。", RequiredEvidence: []d.EvidenceRole{d.Implementation, d.Exception},
		Reason: "fixture",
	}
}

func viewResultFixture(question plan.QuestionPlan) rag.EvidenceResult {
	build := p.IndexBuild{Scope: p.Scope{OwnerID: 7, ProjectID: 9, VersionID: 11}, BuildID: question.SnapshotBuildID, ManifestHash: question.SnapshotManifest}
	firstSource := "func Read() { return nil }"
	secondSource := "func Fail() error { return err }"
	result := rag.EvidenceResult{
		CodeEvidenceBundle: d.CodeEvidenceBundle{
			EvidencePayload: d.EvidencePayload{
				QueryID: "q-stage43", Purpose: d.Question, Objective: question.Objective, Snapshot: build,
				Evidence: []d.CodeEvidence{
					{EvidenceID: string(p.HashBytes([]byte("real-1"))), Source: firstSource, Location: p.SourceLocation{Locator: p.Locator{VersionID: 11, Path: "internal/rag/source.go", ByteSpan: p.ByteSpan{StartByte: 0, EndByte: uint64(len(firstSource))}}, StartLine: 1, EndLine: 1}, Roles: []d.EvidenceRoleAnchor{{Role: d.Implementation}}},
					{EvidenceID: string(p.HashBytes([]byte("real-2"))), Source: secondSource, Location: p.SourceLocation{Locator: p.Locator{VersionID: 11, Path: "internal/rag/fail.go", ByteSpan: p.ByteSpan{StartByte: 0, EndByte: uint64(len(secondSource))}}, StartLine: 1, EndLine: 1}, Roles: []d.EvidenceRoleAnchor{{Role: d.Exception}}},
				},
				Coverage: d.EvidenceCoverage{RequiredRoles: []d.EvidenceRole{d.Implementation, d.Exception}, FoundRoles: []d.EvidenceRole{d.Implementation, d.Exception}},
			},
			Status: d.Found,
			Tokens: d.EvidenceTokens{State: d.TokensUnknown},
		},
		Metrics: rag.EvidenceMetrics{SourceBytes: len(firstSource) + len(secondSource)},
	}
	result.Coverage.ByRole = map[d.EvidenceRole][]string{
		d.Implementation: {result.Evidence[0].EvidenceID},
		d.Exception:      {result.Evidence[1].EvidenceID},
	}
	return result
}

func TestEvidenceViewUsesStableShortIDsAndOmitsTrace(t *testing.T) {
	question := viewQuestionFixture()
	// QuestionPlan carries interview scope separately from the project scope.
	question.Scope.UserID, question.Scope.ReportID, question.Scope.SessionID = 7, 13, "stage43-view"
	result := viewResultFixture(question)
	view, err := BuildEvidenceView(question, result, DefaultMaxEvidenceViewBytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Context.Evidence) != 2 || view.Context.Evidence[0].RefID != "E1" || view.Context.Evidence[1].RefID != "E2" {
		t.Fatalf("refs=%+v", view.Context.Evidence)
	}
	if view.Context.Evidence[0].EvidenceID != result.Evidence[0].EvidenceID || view.Context.Evidence[1].EvidenceID != result.Evidence[1].EvidenceID {
		t.Fatal("short IDs lost real evidence mapping")
	}
	if view.Context.Evidence[0].SourceKind != topic.SourceFile || view.RetrievedSourceBytes != len(result.Evidence[0].Source)+len(result.Evidence[1].Source) || view.Tokenizer != d.TokensUnknown {
		t.Fatalf("view=%+v", view)
	}
	raw, _ := json.Marshal(view.Context)
	if strings.Contains(string(raw), "RRF") || strings.Contains(string(raw), "HybridMetrics") || strings.Contains(string(raw), "Trace") {
		t.Fatalf("internal trace leaked: %s", raw)
	}
}

func TestEvidenceViewBudgetDropsWholeEvidenceAndRecordsGap(t *testing.T) {
	question := viewQuestionFixture()
	question.Scope.UserID, question.Scope.ReportID, question.Scope.SessionID = 7, 13, "stage43-budget"
	result := viewResultFixture(question)
	full, err := BuildEvidenceView(question, result, DefaultMaxEvidenceViewBytes)
	if err != nil {
		t.Fatal(err)
	}
	view, err := BuildEvidenceView(question, result, full.ModelContextBytes-1)
	if err != nil {
		t.Fatal(err)
	}
	if !view.BudgetDroppedEvidence || len(view.Context.Evidence) >= 2 || !strings.Contains(strings.Join(view.Context.Gaps, ","), "model_evidence_budget") {
		t.Fatalf("view=%+v", view)
	}
	for _, evidence := range view.Context.Evidence {
		if evidence.Source != result.Evidence[0].Source && evidence.Source != result.Evidence[1].Source {
			t.Fatal("budget changed source text")
		}
	}
	if view.RetrievedSourceBytes != len(result.Evidence[0].Source)+len(result.Evidence[1].Source) || view.ModelSourceBytes >= view.RetrievedSourceBytes {
		t.Fatalf("byte metrics=%+v", view)
	}
}

func TestEvidenceViewReusesSourceClassification(t *testing.T) {
	cases := map[string]topic.SourceKind{
		"internal/service/coderag/snapshot.go": topic.SourceFile,
		"README.md":                            topic.Documentation,
		"go.mod":                               topic.Dependency,
		"deploy/config.yaml":                   topic.Configuration,
	}
	for filePath, wanted := range cases {
		if got := sourceKind(filePath); got != wanted {
			t.Fatalf("%s: got %s, want %s", filePath, got, wanted)
		}
	}
}

func TestEvidenceViewUsesEffectiveRolesAndTargets(t *testing.T) {
	question := viewQuestionFixture()
	result := viewResultFixture(question)
	firstID := result.Evidence[0].EvidenceID
	secondID := result.Evidence[1].EvidenceID
	result.Evidence[0].Roles = []d.EvidenceRoleAnchor{{Role: d.Implementation}, {Role: d.Exception}}
	result.Evidence[1].Roles = nil
	result.Evidence[1].Source = strings.Repeat("x", 4096)
	result.Coverage.ByRole = map[d.EvidenceRole][]string{
		d.Implementation: {firstID},
		d.Exception:      {secondID},
	}
	result.Coverage.Targets = []d.EvidenceTarget{{
		Hint:        d.SymbolHint{QualifiedName: "example.Target", ShortName: "Target"},
		SymbolID:    42,
		EvidenceIDs: []string{secondID},
		State:       "covered",
		ByRole:      map[d.EvidenceRole][]string{d.Exception: {secondID}},
	}}

	full, err := BuildEvidenceView(question, result, DefaultMaxEvidenceViewBytes)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(full.Context.Evidence[0].Roles, []d.EvidenceRole{d.Implementation}) ||
		!slices.Equal(full.Context.Evidence[1].Roles, []d.EvidenceRole{d.Exception}) {
		t.Fatalf("raw roles leaked into effective view: %+v", full.Context.Evidence)
	}
	var fullRaw struct {
		Targets []struct {
			EvidenceRefIDs []string `json:"evidence_ref_ids"`
		} `json:"targets"`
	}
	raw, _ := json.Marshal(full.Context)
	if json.Unmarshal(raw, &fullRaw) != nil || len(fullRaw.Targets) != 1 || !slices.Equal(fullRaw.Targets[0].EvidenceRefIDs, []string{"E2"}) {
		t.Fatalf("target relation=%s", raw)
	}
	t.Logf("full evidence=%+v targets=%s", full.Context.Evidence, raw)

	budgeted, err := BuildEvidenceView(question, result, 2048)
	if err != nil {
		t.Fatal(err)
	}
	if len(budgeted.Context.Evidence) != 1 || budgeted.Context.Evidence[0].EvidenceID != firstID {
		t.Fatalf("budgeted evidence=%+v", budgeted.Context.Evidence)
	}
	var budgetedRaw struct {
		Targets []struct {
			EvidenceRefIDs []string `json:"evidence_ref_ids"`
			State          string   `json:"state"`
		} `json:"targets"`
	}
	raw, _ = json.Marshal(budgeted.Context)
	if json.Unmarshal(raw, &budgetedRaw) != nil ||
		!slices.Contains(budgeted.Context.MissingRoles, d.Exception) ||
		!slices.Contains(budgeted.Context.Gaps, "explicit_targets") ||
		len(budgetedRaw.Targets) != 1 ||
		budgetedRaw.Targets[0].State != "missing_after_budget" ||
		len(budgetedRaw.Targets[0].EvidenceRefIDs) != 0 {
		t.Fatalf("budgeted coverage=%+v targets=%s", budgeted.Context, raw)
	}
	t.Logf("budgeted evidence=%+v targets=%s", budgeted.Context.Evidence, raw)
}

func TestQuestionPlanServiceRejectsUncertifiableTokenLimit(t *testing.T) {
	config := DefaultConfig()
	config.Evidence.TokenLimit = 10
	if config.validate() == nil {
		t.Fatal("strict token limit without counter was accepted")
	}
}
