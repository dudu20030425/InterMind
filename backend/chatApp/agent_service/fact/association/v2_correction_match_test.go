package association_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/fact"
	. "ai-eino-interview-agent/chatApp/agent_service/fact/association"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	st "ai-eino-interview-agent/chatApp/contract/interviewstate"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

const (
	negatedImportTextClaim  = "ImportText 对空文本的入口处理不会直接拒绝，而是交给 SplitMarkdown。"
	affirmedImportTextClaim = "ImportText 会在入口直接拒绝空字符串。"
)

func polarityEnvelopes(
	t *testing.T,
	currentVerdict ie.Verdict,
	currentText string,
) (CurrentV2, HistorySnapshot, string) {
	t.Helper()
	project := fv.TrustedProjectBinding{
		OwnerID: 1, ProjectID: 2, VersionID: 3, Fixture: true,
		SnapshotBuildID:      strings.Repeat("a", 64),
		SnapshotManifestHash: strings.Repeat("b", 64),
	}
	topic := stage55Fix2Topic(
		fv.TrustedText{Status: fv.Unconfirmed},
		fv.TrustedText{Status: fv.Unconfirmed},
	)
	domains := []fv.EvidenceDomain{fv.EvidenceDomainPrivate}
	oldEnvelope := stage55Fix2EvidenceEnvelopeWithDraft(
		t, negatedImportTextClaim, 1, fv.ClaimScopePrivate, domains, project, ie.VerdictIncorrect,
		func(draft *fact.DraftAssessmentV2) {
			claim := &draft.Claims[0]
			claim.Claim = negatedImportTextClaim
			claim.Subject = "ImportText 对空文本的入口处理"
			claim.Relation = "不会直接拒绝，而是转交"
			claim.Object = "SplitMarkdown 分块阶段"
			claim.Negation = string(fv.Negated)
		},
		topic,
	)
	current := stage55Fix2EvidenceEnvelopeWithDraft(
		t, currentText, 2, fv.ClaimScopePrivate, domains, project, currentVerdict,
		func(draft *fact.DraftAssessmentV2) {
			claim := &draft.Claims[0]
			claim.Claim = currentText
			claim.Subject = "ImportText"
			claim.Relation = "在入口直接拒绝"
			claim.Object = "空字符串"
			claim.Negation = string(fv.Affirmed)
		},
		topic,
	)
	source := stage55Fix2History(t, oldEnvelope)
	snapshot := stage55Fix2HistorySnapshot(current, source)
	return current, snapshot, source.Record.ID
}

func TestAssociationV2NegatedToAffirmedCorrectionConfirmed(t *testing.T) {
	current, history, errorID := polarityEnvelopes(t, ie.VerdictCorrect, affirmedImportTextClaim)
	model := &associationModel{relation: string(Corrected)}
	plan, err := (Matcher{Model: model}).MatchV2(context.Background(), current, history, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Proposals) != 1 || plan.Proposals[0].Relation != Corrected ||
		plan.Proposals[0].Status != "confirmed" || plan.Proposals[0].ErrorID != errorID ||
		model.calls != 1 || plan.GenerateCalls != 1 ||
		len(model.polarityChanged) != 1 || !model.polarityChanged[0] {
		t.Fatalf("polarity correction not confirmed: plan=%+v calls=%d polarity=%v", plan, model.calls, model.polarityChanged)
	}
}

func TestAssociationV2PolarityAloneCannotResolve(t *testing.T) {
	current, history, errorID := polarityEnvelopes(t, ie.VerdictCorrect, affirmedImportTextClaim)
	for _, tc := range []struct {
		name  string
		model model.ToolCallingChatModel
	}{
		{"unconfirmed", &associationModel{relation: string(Unconfirmed)}},
		{"no_model", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := (Matcher{Model: tc.model}).MatchV2(context.Background(), current, history, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if len(plan.Proposals) != 1 || plan.Proposals[0].Relation == Corrected ||
				plan.Proposals[0].Status == "confirmed" && plan.Proposals[0].Relation != IndependentFact {
				t.Fatalf("polarity alone resolved error %s: %+v", errorID, plan)
			}
		})
	}
}

func TestAssociationV2IndependentVerifiedFactIsNotNewError(t *testing.T) {
	current, history, _ := polarityEnvelopes(t, ie.VerdictCorrect, affirmedImportTextClaim)
	model := &associationModel{relation: string(Independent)}
	plan, err := (Matcher{Model: model}).MatchV2(context.Background(), current, history, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Proposals) != 1 || plan.Proposals[0].Relation != IndependentFact ||
		plan.Proposals[0].Status != "confirmed" || plan.Proposals[0].ErrorID != "" ||
		len(plan.DiscoverFactIndices) != 0 || len(plan.RepeatedFactIndices) != 0 ||
		len(plan.DeferredFactIndices) != 0 {
		t.Fatalf("independent correct fact became error: %+v", plan)
	}

	currentIncorrect, historyIncorrect, _ := polarityEnvelopes(t, ie.VerdictIncorrect, affirmedImportTextClaim)
	plan, err = (Matcher{Model: &associationModel{relation: string(Independent)}}).MatchV2(
		context.Background(), currentIncorrect, historyIncorrect, time.Second,
	)
	if err != nil || len(plan.Proposals) != 1 || plan.Proposals[0].Relation != Independent ||
		plan.Proposals[0].Status != "confirmed" || len(plan.DiscoverFactIndices) != 1 {
		t.Fatalf("independent incorrect fact not discoverable: %+v %v", plan, err)
	}
}

func TestAssociationV2PartialRepeatedAndUnknownNeverResolve(t *testing.T) {
	current, history, _ := polarityEnvelopes(t, ie.VerdictIncorrect, affirmedImportTextClaim)
	plan, err := (Matcher{Model: &associationModel{relation: string(Partly)}}).MatchV2(
		context.Background(), current, history, time.Second,
	)
	if err != nil || len(plan.Proposals) != 1 || plan.Proposals[0].Relation != Partly ||
		plan.Proposals[0].Status != "confirmed" {
		t.Fatalf("partial correction relation: %+v %v", plan, err)
	}

	current, history, _ = polarityEnvelopes(t, ie.VerdictIncorrect, negatedImportTextClaim)
	model := &associationModel{relation: string(Corrected)}
	plan, err = (Matcher{Model: model}).MatchV2(context.Background(), current, history, time.Second)
	if err != nil || len(plan.Proposals) != 1 ||
		(plan.Proposals[0].Relation != Same && plan.Proposals[0].Relation != Paraphrase) ||
		plan.Proposals[0].Status != "confirmed" || model.calls != 0 {
		t.Fatalf("repeated error relation: %+v calls=%d err=%v", plan, model.calls, err)
	}

	current, history, _ = polarityEnvelopes(t, ie.VerdictUnknown, affirmedImportTextClaim)
	model = &associationModel{relation: string(Corrected)}
	plan, err = (Matcher{Model: model}).MatchV2(context.Background(), current, history, time.Second)
	if err != nil || len(plan.Proposals) != 1 || plan.Proposals[0].Relation != Unconfirmed ||
		plan.Proposals[0].Reason != "current_fact_unavailable" || model.calls != 0 {
		t.Fatalf("unknown fact resolved: %+v calls=%d err=%v", plan, model.calls, err)
	}
}

func TestAssociationV2TimeoutAndCancellationNeverResolve(t *testing.T) {
	current, history, _ := polarityEnvelopes(t, ie.VerdictCorrect, affirmedImportTextClaim)
	model := &associationModel{relation: string(Corrected), fault: "timeout"}
	plan, err := (Matcher{Model: model, Budget: 30 * time.Millisecond}).MatchV2(
		context.Background(), current, history, time.Second,
	)
	if err != nil || model.calls != 1 || plan.GenerateCalls != 1 ||
		plan.ModelStatus != "canceled_or_timeout" || len(plan.Proposals) != 1 ||
		plan.ModelErrorCode != "timeout" ||
		plan.Proposals[0].Status != "failed" || plan.Proposals[0].Relation == Corrected {
		t.Fatalf("timeout resolved error: plan=%+v calls=%d err=%v", plan, model.calls, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	blocking := &blockingAssociationModel{started: make(chan struct{})}
	done := make(chan struct{})
	var canceledPlan Plan
	var canceledErr error
	go func() {
		defer close(done)
		canceledPlan, canceledErr = (Matcher{Model: blocking, Budget: time.Second}).MatchV2(
			ctx, current, history, 2*time.Second,
		)
	}()
	select {
	case <-blocking.started:
		cancel()
	case <-time.After(time.Second):
		cancel()
		t.Fatal("association model was not invoked")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("association cancellation did not return")
	}
	if canceledErr != nil || canceledPlan.ModelStatus != "canceled_or_timeout" ||
		canceledPlan.ModelErrorCode != "canceled" ||
		len(canceledPlan.Proposals) != 1 || canceledPlan.Proposals[0].Relation == Corrected ||
		canceledPlan.Proposals[0].Status == "confirmed" {
		t.Fatalf("cancellation resolved error: plan=%+v err=%v", canceledPlan, canceledErr)
	}
}

func TestAssociationV2MultipleHistoryErrorsRequireTargetEvidence(t *testing.T) {
	current, history, errorID := polarityEnvelopes(t, ie.VerdictCorrect, affirmedImportTextClaim)
	target := history.Errors[0]
	target.Record.Status = st.Challenged
	target.Record.LastQuestion = current.Envelope.InputRef.QuestionIndex
	competitor := history.Errors[0]
	competitor.Record.ID = "active-competitor"
	competitor.Record.Status = st.Unresolved
	competitor.Record.LastQuestion = current.Envelope.InputRef.QuestionIndex
	history.Errors = []HistoryErrorSource{target, competitor}
	history.PublishedTarget = target.Record.ID

	model := &associationModel{relation: string(Corrected)}
	plan, err := (Matcher{Model: model}).MatchV2(context.Background(), current, history, time.Second)
	if err != nil || len(plan.Proposals) != 1 || plan.Proposals[0].Relation == Corrected ||
		plan.Proposals[0].Status != "unconfirmed" || plan.Proposals[0].Reason != "multiple_history_candidates" {
		t.Fatalf("active competitor did not prevent resolution: plan=%+v err=%v", plan, err)
	}

	competitor.Record.Status = st.Resolved
	history.Errors = []HistoryErrorSource{target, competitor}
	plan, err = (Matcher{Model: &associationModel{relation: string(Corrected)}}).MatchV2(
		context.Background(), current, history, time.Second,
	)
	if err != nil || len(plan.Proposals) != 1 || plan.Proposals[0].Relation != Corrected ||
		plan.Proposals[0].Status != "confirmed" || plan.Proposals[0].ErrorID != errorID {
		t.Fatalf("published target not selected over resolved competitor: plan=%+v err=%v", plan, err)
	}
}

const (
	report76Q4Claim = "项目中的 MarkdownImporter.ImportText 不对文档分块，而是把整篇 Markdown 或纯文本文档作为一个整体直接向量化并写入 Milvus"
	report76Q5Claim = "MarkdownImporter.ImportText 在向量化前调用 SplitterService.SplitMarkdown 对文档分块，而不是将整篇文档作为一个整体直接向量化"
)

func report76CorrectionFixture(t *testing.T) (CurrentV2, HistorySnapshot, string) {
	t.Helper()
	project := fv.TrustedProjectBinding{
		OwnerID: 1, ProjectID: 4, VersionID: 5, Fixture: true,
		SnapshotBuildID:      "f3489a8ee15c8eda4cccbe8ce6db9a98432bd204ff9c776bd4ebd5312b7d863c",
		SnapshotManifestHash: "24d044cd4f46be163a74d1f707699a882b9d994c49cc540336c8b944e445db8d",
	}
	topic := fv.TrustedTopicContext{
		SnapshotID: "report76-topic-v1", SourceRef: "report76-q4",
		Topic:   fv.TrustedText{Status: fv.Confirmed, Text: "RAG与AI Agent编排"},
		Variant: fv.TrustedText{Status: fv.Unconfirmed}, Version: fv.TrustedText{Status: fv.Unconfirmed},
		Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}},
	}
	domains := []fv.EvidenceDomain{fv.EvidenceDomainPrivate}
	old := stage55Fix2EvidenceEnvelopeWithDraft(
		t, report76Q4Claim, 4, fv.ClaimScopePrivate, domains, project, ie.VerdictIncorrect,
		func(draft *fact.DraftAssessmentV2) {
			claim := &draft.Claims[0]
			claim.Claim = report76Q4Claim
			claim.Subject = "MarkdownImporter.ImportText"
			claim.Relation = "对文档的处理方式为"
			claim.Object = "不分块并将整篇 Markdown 或纯文本文档直接向量化后写入 Milvus"
			claim.Quantifier = "整篇"
			claim.Negation = string(fv.Negated)
		},
		topic,
	)
	current := stage55Fix2EvidenceEnvelopeWithDraft(
		t, report76Q5Claim, 5, fv.ClaimScopePrivate, domains, project, ie.VerdictCorrect,
		func(draft *fact.DraftAssessmentV2) {
			claim := &draft.Claims[0]
			claim.Claim = report76Q5Claim
			claim.Subject = "MarkdownImporter.ImportText"
			claim.Relation = "在向量化前调用"
			claim.Object = "SplitterService.SplitMarkdown 对文档进行分块"
			claim.Quantifier = ""
			claim.ComparisonText = "而非将整篇文档作为一个整体直接向量化"
			claim.Negation = string(fv.Affirmed)
		},
		topic,
	)
	old.TopicID, current.TopicID = "RAG与AI Agent编排", "RAG与AI Agent编排"
	source := stage55Fix2History(t, old)
	source.TopicID = "RAG与AI Agent编排"
	source.Record.TopicID = source.TopicID
	source.Record.Status = st.Challenged
	source.Record.LastQuestion = current.Envelope.InputRef.QuestionIndex
	history := stage55Fix2HistorySnapshot(old, source)
	history.TopicID = source.TopicID
	history.PublishedStrategy = strategy.Corrective
	return current, history, source.Record.ID
}

func TestAssociationV2TargetedCorrectiveReport76Q4Q5Resolves(t *testing.T) {
	current, history, errorID := report76CorrectionFixture(t)
	model := &associationModel{relation: string(Corrected)}
	plan, err := (Matcher{Model: model}).MatchV2(
		context.Background(), current, history, time.Second,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Proposals) != 1 || plan.Proposals[0].Relation != Corrected ||
		plan.Proposals[0].Status != "confirmed" || plan.Proposals[0].ErrorID != errorID ||
		plan.Proposals[0].ScopeComparison != "targeted_corrective_same_owner_project_version_identity" ||
		model.calls != 1 || plan.GenerateCalls != 1 || len(model.targeted) != 1 ||
		!model.targeted[0] {
		t.Fatalf("targeted correction was not compared by the model: plan=%+v calls=%d targeted=%v",
			plan, model.calls, model.targeted)
	}
	if plan.Target == nil || plan.Target.TargetErrorID != errorID ||
		plan.Target.MatchResult != "corrected/confirmed" ||
		plan.Target.Coverage != "full" ||
		plan.Target.StateTransition != "challenged->resolved" ||
		plan.Target.UnresolvedReason != "" {
		t.Fatalf("target diagnostic mismatch: %+v", plan.Target)
	}
}

func TestAssociationV2TargetedCorrectiveRejectsUnsafeCorrections(t *testing.T) {
	tests := []struct {
		name   string
		edit   func(*testing.T, *CurrentV2, *HistorySnapshot)
		model  model.ToolCallingChatModel
		reason string
	}{
		{
			name: "unrelated_function",
			edit: func(_ *testing.T, _ *CurrentV2, history *HistorySnapshot) {
				claim := &history.Errors[0].VerificationV2.Claims[0].AtomicClaim
				claim.ClaimText = "FileExporter.Export 直接输出原始字节"
				claim.Candidates.Subject = "FileExporter.Export"
				claim.Candidates.Object = "原始字节"
			},
			model: &associationModel{relation: string(Corrected)},
		},
		{
			name: "wrong_fixed_project_version",
			edit: func(_ *testing.T, _ *CurrentV2, history *HistorySnapshot) {
				history.Errors[0].VerificationV2.Request.PrivateProject.Project.VersionID = 6
			},
			model: &associationModel{relation: string(Corrected)},
		},
		{
			name: "wrong_owner_or_session",
			edit: func(_ *testing.T, _ *CurrentV2, history *HistorySnapshot) {
				history.Errors[0].VerificationV2.InputRef.Owner.SessionID = "foreign-session"
			},
			model: &associationModel{relation: string(Corrected)},
		},
		{
			name: "different_conditions",
			edit: func(_ *testing.T, _ *CurrentV2, history *HistorySnapshot) {
				history.Errors[0].VerificationV2.Claims[0].AtomicClaim.Conditions = fv.Conditions{
					Status: fv.Expressed, Texts: []string{"仅在纯空白文档时"},
				}
			},
			model: &associationModel{relation: string(Corrected)},
		},
		{
			name: "different_comparison_scope",
			edit: func(_ *testing.T, _ *CurrentV2, history *HistorySnapshot) {
				history.Errors[0].VerificationV2.Claims[0].AtomicClaim.Comparison =
					"相较于旧版内存导入器"
			},
			model: &associationModel{relation: string(Corrected)},
		},
		{
			name:  "partial_correction",
			edit:  func(*testing.T, *CurrentV2, *HistorySnapshot) {},
			model: &associationModel{relation: string(Partly)},
		},
		{
			name:  "model_unconfirmed",
			edit:  func(*testing.T, *CurrentV2, *HistorySnapshot) {},
			model: &associationModel{relation: string(Unconfirmed)},
		},
		{
			name:  "independent_fact",
			edit:  func(*testing.T, *CurrentV2, *HistorySnapshot) {},
			model: &associationModel{relation: string(IndependentFact)},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			current, history, errorID := report76CorrectionFixture(t)
			tc.edit(t, &current, &history)
			plan, err := (Matcher{Model: tc.model}).MatchV2(
				context.Background(), current, history, time.Second,
			)
			if err != nil {
				t.Fatal(err)
			}
			for _, proposal := range plan.Proposals {
				if proposal.Relation == Corrected && proposal.Status == "confirmed" &&
					proposal.ErrorID == errorID {
					t.Fatalf("unsafe correction resolved target: %+v", plan)
				}
			}
			if plan.Target == nil || plan.Target.TargetErrorID != errorID ||
				plan.Target.StateTransition == "challenged->resolved" ||
				plan.Target.UnresolvedReason == "" {
				t.Fatalf("unsafe correction lacked unresolved diagnostic: %+v", plan.Target)
			}
		})
	}
}

func TestAssociationV2TargetedCorrectiveUnknownDoesNotResolve(t *testing.T) {
	_, history, errorID := report76CorrectionFixture(t)
	old := history.Errors[0].VerificationV2
	current := stage55Fix2EvidenceEnvelopeWithDraft(
		t, report76Q5Claim, 5, fv.ClaimScopePrivate,
		[]fv.EvidenceDomain{fv.EvidenceDomainPrivate},
		old.Request.PrivateProject.Project, ie.VerdictUnknown,
		func(draft *fact.DraftAssessmentV2) {
			claim := &draft.Claims[0]
			claim.Claim = report76Q5Claim
			claim.Subject = "MarkdownImporter.ImportText"
			claim.Relation = "在向量化前调用"
			claim.Object = "SplitterService.SplitMarkdown 对文档进行分块"
			claim.Quantifier = ""
			claim.ComparisonText = "而非将整篇文档作为一个整体直接向量化"
			claim.Negation = string(fv.Affirmed)
		},
		old.Plan.Context.Topic,
	)
	current.TopicID = history.TopicID
	model := &associationModel{relation: string(Corrected)}
	plan, err := (Matcher{Model: model}).MatchV2(
		context.Background(), current, history, time.Second,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Proposals) != 1 ||
		plan.Proposals[0].Relation == Corrected ||
		plan.Proposals[0].Reason != "current_fact_unavailable" ||
		model.calls != 0 || plan.Target == nil ||
		plan.Target.TargetErrorID != errorID ||
		plan.Target.StateTransition != "challenged->challenged" ||
		plan.Target.UnresolvedReason != "current_fact_unavailable" {
		t.Fatalf("unknown fact resolved target: plan=%+v calls=%d", plan, model.calls)
	}
}

func TestAssociationV2NonCorrectiveDoesNotUseTargetedQuantifierBypass(t *testing.T) {
	current, history, _ := report76CorrectionFixture(t)
	history.PublishedStrategy = strategy.Deepening
	model := &associationModel{relation: string(Corrected)}
	plan, err := (Matcher{Model: model}).MatchV2(
		context.Background(), current, history, time.Second,
	)
	if err != nil {
		t.Fatal(err)
	}
	if model.calls != 0 || plan.GenerateCalls != 0 || plan.Target != nil ||
		len(plan.Proposals) != 1 || plan.Proposals[0].Relation != IndependentFact ||
		plan.Proposals[0].Status != "confirmed" {
		t.Fatalf("ordinary Association changed: plan=%+v calls=%d", plan, model.calls)
	}
}

const (
	report77Q5Claim = "GenerateRecordEvaluation 只有在保存成功后才会返回评估结果，数据库写入失败会返回错误而不返回未持久化的报告。"
	report77Q6Claim = "GenerateRecordEvaluation 在 saveEvaluationToDatabase 返回错误时记录日志后执行 return nil, err，仅保存成功时执行 return records, nil，因此数据库写入失败不会返回 records 与 nil 错误"
)

func report77RepeatFixture(t *testing.T) (CurrentV2, HistorySnapshot, string) {
	t.Helper()
	project := fv.TrustedProjectBinding{
		OwnerID: 1, ProjectID: 4, VersionID: 5, Fixture: true,
		SnapshotBuildID:      "f3489a8ee15c8eda4cccbe8ce6db9a98432bd204ff9c776bd4ebd5312b7d863c",
		SnapshotManifestHash: "24d044cd4f46be163a74d1f707699a882b9d994c49cc540336c8b944e445db8d",
	}
	topic := fv.TrustedTopicContext{
		SnapshotID: "report77-evaluation-topic-v1", SourceRef: "report77-q5",
		Topic:   fv.TrustedText{Status: fv.Confirmed, Text: "答题记录评估"},
		Variant: fv.TrustedText{Status: fv.Unconfirmed}, Version: fv.TrustedText{Status: fv.Unconfirmed},
		Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}},
	}
	domains := []fv.EvidenceDomain{fv.EvidenceDomainPrivate}
	old := stage55Fix2EvidenceEnvelopeWithDraft(
		t, report77Q5Claim, 5, fv.ClaimScopePrivate, domains, project, ie.VerdictIncorrect,
		func(draft *fact.DraftAssessmentV2) {
			claim := &draft.Claims[0]
			claim.Claim = report77Q5Claim
			claim.Subject = "GenerateRecordEvaluation 评估结果保存失败处理"
			claim.Relation = "会返回错误并阻断成功返回"
			claim.Object = "请求返回评估结果"
			claim.Quantifier = "只有保存成功后"
			claim.Negation = string(fv.Affirmed)
			claim.ConditionStatus = string(fv.Expressed)
			claim.ConditionTexts = []string{"数据库写入失败时"}
			claim.ComparisonText = "数据库写入失败返回错误，而不是把未持久化的报告当成成功"
		},
		topic,
	)
	current := stage55Fix2EvidenceEnvelopeWithDraft(
		t, report77Q6Claim, 6, fv.ClaimScopePrivate, domains, project, ie.VerdictIncorrect,
		func(draft *fact.DraftAssessmentV2) {
			claim := &draft.Claims[0]
			claim.Claim = report77Q6Claim
			claim.Subject = "GenerateRecordEvaluation"
			claim.Relation = "在 saveEvaluationToDatabase 返回错误时记录日志并返回错误，仅保存成功时返回 records 与 nil"
			claim.Object = "saveEvaluationToDatabase 失败后的返回控制流"
			claim.Quantifier = ""
			claim.Negation = string(fv.Affirmed)
			claim.ConditionStatus = string(fv.Expressed)
			claim.ConditionTexts = []string{"如果 saveEvaluationToDatabase 返回错误"}
			claim.ComparisonText = "保存失败分支与保存成功分支的返回行为对比"
		},
		topic,
	)
	old.TopicID, current.TopicID = "答题记录评估", "答题记录评估"
	source := stage55Fix2History(t, old)
	source.TopicID = "答题记录评估"
	source.Record.TopicID = source.TopicID
	source.Record.Status = st.Challenged
	source.Record.LastQuestion = current.Envelope.InputRef.QuestionIndex
	history := stage55Fix2HistorySnapshot(old, source)
	history.TopicID = source.TopicID
	history.PublishedStrategy = strategy.Corrective
	return current, history, source.Record.ID
}

func TestAssociationV2TargetedRepeatReport77Q5Q6MarksUnresolved(t *testing.T) {
	current, history, errorID := report77RepeatFixture(t)
	model := &associationModel{relation: string(Paraphrase)}
	plan, err := (Matcher{Model: model}).MatchV2(
		context.Background(), current, history, time.Second,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Proposals) != 1 ||
		plan.Proposals[0].Relation != Paraphrase ||
		plan.Proposals[0].Status != "confirmed" ||
		plan.Proposals[0].ErrorID != errorID ||
		plan.Proposals[0].ScopeComparison != "targeted_corrective_same_owner_project_version_identity" ||
		model.calls != 1 || len(model.targeted) != 1 || !model.targeted[0] {
		t.Fatalf("Q6 repeated error was not linked to bound target: plan=%+v calls=%d targeted=%v",
			plan, model.calls, model.targeted)
	}
	if plan.Target == nil || plan.Target.TargetErrorID != errorID ||
		plan.Target.MatchResult != "paraphrase_same_error/confirmed" ||
		plan.Target.StateTransition != "challenged->unresolved" ||
		plan.Target.UnresolvedReason != "repeat_error_not_corrected" {
		t.Fatalf("repeated target diagnostic mismatch: %+v", plan.Target)
	}
}

func TestAssociationV2TargetedRepeatRejectsUnsafeLinks(t *testing.T) {
	tests := []struct {
		name  string
		edit  func(*CurrentV2, *HistorySnapshot)
		model model.ToolCallingChatModel
	}{
		{
			name: "different_function",
			edit: func(_ *CurrentV2, history *HistorySnapshot) {
				old := &history.Errors[0].VerificationV2.Claims[0].AtomicClaim
				old.Candidates.Subject = "DifferentService.Flush"
				old.Candidates.Object = "缓存淘汰"
				old.ClaimText = "DifferentService.Flush 直接淘汰缓存"
			},
			model: &associationModel{relation: string(Paraphrase)},
		},
		{
			name: "wrong_fixed_project_version",
			edit: func(_ *CurrentV2, history *HistorySnapshot) {
				history.Errors[0].VerificationV2.Request.PrivateProject.Project.VersionID = 6
			},
			model: &associationModel{relation: string(Paraphrase)},
		},
		{
			name: "different_condition_scope",
			edit: func(_ *CurrentV2, history *HistorySnapshot) {
				history.Errors[0].VerificationV2.Claims[0].AtomicClaim.Conditions = fv.Conditions{
					Status: fv.Expressed, Texts: []string{"仅在纯空白文档时"},
				}
			},
			model: &associationModel{relation: string(Paraphrase)},
		},
		{
			name:  "model_unconfirmed",
			edit:  func(*CurrentV2, *HistorySnapshot) {},
			model: &associationModel{relation: string(Unconfirmed)},
		},
		{
			name:  "model_independent",
			edit:  func(*CurrentV2, *HistorySnapshot) {},
			model: &associationModel{relation: string(Independent)},
		},
		{
			name:  "model_claims_corrected_while_incorrect",
			edit:  func(*CurrentV2, *HistorySnapshot) {},
			model: &associationModel{relation: string(Corrected)},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			current, history, errorID := report77RepeatFixture(t)
			tc.edit(&current, &history)
			plan, err := (Matcher{Model: tc.model}).MatchV2(
				context.Background(), current, history, time.Second,
			)
			if err != nil {
				t.Fatal(err)
			}
			for _, proposal := range plan.Proposals {
				if proposal.Status == "confirmed" &&
					(proposal.Relation == Paraphrase || proposal.Relation == Same) &&
					proposal.ErrorID == errorID {
					t.Fatalf("unsafe repeat linked bound target: %+v", plan)
				}
			}
			if plan.Target == nil || plan.Target.TargetErrorID != errorID ||
				plan.Target.StateTransition == "challenged->unresolved" {
				t.Fatalf("unsafe repeat updated target transition: %+v", plan.Target)
			}
		})
	}
}

type blockingAssociationModel struct {
	started chan struct{}
}

func (m *blockingAssociationModel) Generate(ctx context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	close(m.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

func (*blockingAssociationModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("stream forbidden")
}

func (m *blockingAssociationModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}
