package interviewplan

import (
	"fmt"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
)

func checklistBasisFixture(t *testing.T, points int, mode AssessmentSourceMode, source SourceIntent) QuestionBasis {
	t.Helper()
	scope := ip.Scope{UserID: 1, ReportID: 2, SessionID: "s"}
	question := QuestionPlan{
		Profile: QuestionPlanProfile, Scope: scope, TopicPlanHash: p.HashBytes([]byte("plan")),
		TopicPlanRevision: 1, ProjectID: 3, ProjectVersionID: 4,
		SnapshotBuildID: p.HashBytes([]byte("build")), SnapshotManifest: p.HashBytes([]byte("manifest")),
		Initial: true, SourceIntent: source, EntryID: string(p.HashBytes([]byte("entry"))),
		TargetID:    string(p.HashBytes([]byte("target"))),
		CoverageKey: string(p.HashBytes([]byte("coverage"))), TargetName: "目标机制",
		QuestionIntent: topic.IntentMechanism, CognitiveDepth: topic.DepthAnalyze, Objective: "说明机制",
		RequiredEvidence: []d.EvidenceRole{d.Implementation}, Reason: "test",
	}
	if source == ProjectGrounded {
		question.TopicID = string(p.HashBytes([]byte("topic")))
	}
	basis := QuestionBasis{
		Profile: QuestionBasisProfile, BasisStatus: QuestionBasisDraft, Scope: scope, QuestionIndex: 1,
		QuestionText: "说明机制", ProjectID: 3, ProjectVersionID: 4,
		SnapshotBuildID: question.SnapshotBuildID, SnapshotManifest: question.SnapshotManifest,
		TopicPlanRevision: 1, TopicPlanHash: question.TopicPlanHash, QuestionPlan: question,
		SourceIntent: source, SourceStatus: EvidenceFound, SourceMode: mode,
		AssessmentPoints: make([]AssessmentPoint, 0, points), EvidenceRefs: []EvidenceRef{},
		Generation: GenerationProfile{
			Version: QuestionBasisProfile, InstructionVersion: QuestionInstructionID, InputPolicy: QuestionInputPolicy,
			ModelProfile: "test", MaxInputBytes: 100, InputBytes: 50, OutputBytes: 10,
			EvidenceTokenizer: d.TokensUnknown, FullInputTokenizer: d.TokensUnknown, ChatCalls: 1,
		},
	}
	kind := OpenDesign
	if source == General {
		kind = PublicFact
		basis.SourceStatus, basis.SourceMode = EvidenceNotRequested, GeneralQuestion
	} else if mode == ProjectEvidencePartial {
		basis.SourceStatus = EvidencePartial
	}
	if mode == ProjectEvidence {
		evidenceID := string(p.HashBytes([]byte("evidence")))
		basis.EvidenceRefs = []EvidenceRef{{
			ModelRef: "E1", EvidenceID: evidenceID, VersionID: 4, FileID: 1, Path: "main.go",
			FileHash: p.HashBytes([]byte("file")), ContentHash: p.HashBytes([]byte("source")),
			StartLine: 1, EndLine: 1, StartByte: 0, EndByte: 1, SourceKind: topic.SourceFile,
		}}
		for i := 0; i < points; i++ {
			basis.AssessmentPoints = append(basis.AssessmentPoints, AssessmentPoint{
				Description: fmt.Sprintf("考察点%d", i+1), Kind: kind, Importance: PointRequired,
				EvidenceRefs: []string{evidenceID}, EvaluationCriteria: "说明边界", AcceptableAlternatives: []string{},
			})
		}
	} else {
		for i := 0; i < points; i++ {
			basis.AssessmentPoints = append(basis.AssessmentPoints, AssessmentPoint{
				Description: fmt.Sprintf("考察点%d", i+1), Kind: kind, Importance: PointRequired,
				EvidenceRefs: []string{}, EvaluationCriteria: "说明边界", AcceptableAlternatives: []string{},
			})
		}
	}
	if err := basis.Seal(time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := basis.BindPublication(time.Now().UTC(), PublicationBinding{
		PublicationID: 9, EventID: "published", QuestionIndex: 1, QuestionHash: basis.QuestionHash,
		QuestionText: basis.QuestionText, CoverageKey: basis.QuestionPlan.CoverageKey,
	}); err != nil {
		t.Fatal(err)
	}
	return basis
}

func TestCoverageFromChecklistIsConservativeAndIgnoresDegradedQuestions(t *testing.T) {
	basis := checklistBasisFixture(t, 2, ProjectEvidence, ProjectGrounded)
	items := []intervieweval.ChecklistItem{
		{PointID: basis.AssessmentPoints[0].PointID, CoverageStatus: intervieweval.ChecklistCovered, AnswerQuote: "回答", Reason: "覆盖"},
		{PointID: basis.AssessmentPoints[1].PointID, CoverageStatus: intervieweval.ChecklistCovered, AnswerQuote: "回答", Reason: "覆盖"},
	}
	observations, err := CoverageFromChecklist(basis, intervieweval.ChecklistAssessment{Items: items}, "回答")
	if err != nil || len(observations) != 1 || observations[0].Status != CoveragePartial {
		t.Fatalf("observations=%+v err=%v", observations, err)
	}
	fact := intervieweval.FactAssessment{Status: intervieweval.FactStatusCompleted, Claims: []intervieweval.FactCheckResult{{
		Quote: "回答", Claim: "错误但不影响覆盖", ClaimType: intervieweval.ClaimTypeOther,
		Verdict: intervieweval.VerdictIncorrect, Severity: intervieweval.SeverityE2,
		Reason: "错误", Correction: "修正",
	}}}
	if CorrectnessFromFact(fact) != CorrectnessIncorrect {
		t.Fatal("coverage and fact correctness were conflated")
	}
	degraded := checklistBasisFixture(t, 1, ProjectEvidenceUnused, ProjectGrounded)
	items = []intervieweval.ChecklistItem{{
		PointID: degraded.AssessmentPoints[0].PointID, CoverageStatus: intervieweval.ChecklistCovered,
		AnswerQuote: "回答", Reason: "覆盖",
	}}
	observations, err = CoverageFromChecklist(degraded, intervieweval.ChecklistAssessment{Items: items}, "回答")
	if err != nil || len(observations) != 0 {
		t.Fatalf("degraded question changed project coverage: %+v err=%v", observations, err)
	}
	general := checklistBasisFixture(t, 1, GeneralQuestion, General)
	items = []intervieweval.ChecklistItem{{
		PointID: general.AssessmentPoints[0].PointID, CoverageStatus: intervieweval.ChecklistCovered,
		AnswerQuote: "回答", Reason: "覆盖",
	}}
	observations, err = CoverageFromChecklist(general, intervieweval.ChecklistAssessment{Items: items}, "回答")
	if err != nil || len(observations) != 1 || observations[0].Status != CoverageSufficient ||
		observations[0].Key != general.QuestionPlan.CoverageKey {
		t.Fatalf("general coverage=%+v err=%v", observations, err)
	}
	partial := checklistBasisFixture(t, 2, ProjectEvidencePartial, ProjectGrounded)
	items = []intervieweval.ChecklistItem{
		{PointID: partial.AssessmentPoints[0].PointID, CoverageStatus: intervieweval.ChecklistCovered, AnswerQuote: "回答", Reason: "覆盖"},
		{PointID: partial.AssessmentPoints[1].PointID, CoverageStatus: intervieweval.ChecklistCovered, AnswerQuote: "回答", Reason: "覆盖"},
	}
	observations, err = CoverageFromChecklist(partial, intervieweval.ChecklistAssessment{Items: items}, "回答")
	if err != nil || len(observations) != 1 || observations[0].Status != CoveragePartial {
		t.Fatalf("partial evidence was overstated: %+v err=%v", observations, err)
	}
}
