package interviewplan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"

	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
)

const QuestionPlanProfile = "interview-question-plan-v1"

var (
	ErrNoQuestionPlan      = errors.New("question plan is not permitted")
	ErrQuestionPlanInvalid = errors.New("invalid question plan")
	ErrQuestionPlanBinding = errors.New("question plan authority binding mismatch")
)

// QuestionClaimRef retains only the selected assessment claim. It deliberately
// excludes the model-provided correction and is not an authoritative verdict.
type QuestionClaimRef struct {
	FactIndex int                     `json:"fact_index"`
	Quote     string                  `json:"quote"`
	Claim     string                  `json:"claim"`
	ClaimType intervieweval.ClaimType `json:"claim_type"`
	Verdict   intervieweval.Verdict   `json:"verdict"`
	Severity  intervieweval.Severity  `json:"severity"`
	Reason    string                  `json:"reason"`
}

// QuestionGapRef records the existing quality evidence that motivates a
// deepening question. Quality levels remain model assessments, not facts.
type QuestionGapRef struct {
	Dimensions     []string `json:"dimensions,omitempty"`
	Deficiencies   []string `json:"deficiencies,omitempty"`
	FollowUpTopics []string `json:"follow_up_topics,omitempty"`
}

// QuestionPlan is one deterministic in-memory question goal. It does not
// contain a generated question, assessment points, checklists or a new store.
type QuestionPlan struct {
	Profile            string               `json:"profile"`
	Scope              ip.Scope             `json:"scope"`
	TopicPlanHash      p.Hash               `json:"topic_plan_hash"`
	TopicPlanRevision  uint64               `json:"topic_plan_revision"`
	ProjectID          uint64               `json:"project_id"`
	ProjectVersionID   uint64               `json:"project_version_id"`
	SnapshotBuildID    p.Hash               `json:"snapshot_build_id"`
	SnapshotManifest   p.Hash               `json:"snapshot_manifest_hash"`
	Initial            bool                 `json:"initial"`
	Strategy           strategy.Strategy    `json:"strategy,omitempty"`
	SourceIntent       SourceIntent         `json:"source_intent"`
	EntryID            string               `json:"entry_id"`
	TopicID            string               `json:"topic_id,omitempty"`
	TargetID           string               `json:"target_id,omitempty"`
	CoverageKey        string               `json:"coverage_key"`
	Mechanism          string               `json:"mechanism,omitempty"`
	TargetName         string               `json:"target_name"`
	PrimaryCompetency  topic.Competency     `json:"primary_competency,omitempty"`
	QuestionIntent     topic.QuestionIntent `json:"question_intent"`
	CognitiveDepth     topic.CognitiveDepth `json:"cognitive_depth"`
	Objective          string               `json:"objective"`
	RequiredEvidence   []d.EvidenceRole     `json:"required_evidence"`
	Claim              *QuestionClaimRef    `json:"claim,omitempty"`
	QualityGap         *QuestionGapRef      `json:"quality_gap,omitempty"`
	HistoricalErrorID  string               `json:"historical_error_id,omitempty"`
	DecisionReasonCode strategy.ReasonCode  `json:"decision_reason_code,omitempty"`
	Reason             string               `json:"reason"`
}

type QuestionPlanInput struct {
	Plan              TopicPlan
	Snapshot          p.IndexBuild
	Topics            topic.TopicSet
	Selection         Selection
	Decision          strategy.Decision
	Budget            strategy.Budget
	Initial           bool
	Fact              *intervieweval.FactAssessment
	Quality           *intervieweval.QualityAssessment
	HistoricalErrorID string
}

func BuildQuestionPlan(ctx context.Context, input QuestionPlanInput) (QuestionPlan, error) {
	if ctx == nil {
		return QuestionPlan{}, ErrQuestionPlanInvalid
	}
	if err := ctx.Err(); err != nil {
		return QuestionPlan{}, err
	}
	if input.Plan.Validate() != nil || input.Budget.RemainingQuestions < 0 {
		return QuestionPlan{}, ErrQuestionPlanInvalid
	}
	if input.Budget.RemainingQuestions == 0 || !input.Initial && (input.Decision.Status == strategy.Stop || !input.Decision.CanGenerate) {
		return QuestionPlan{}, ErrNoQuestionPlan
	}
	if !input.Initial && !validQuestionStrategy(input.Decision.Strategy) {
		return QuestionPlan{}, ErrQuestionPlanInvalid
	}
	if err := validateQuestionBinding(input); err != nil {
		return QuestionPlan{}, err
	}
	entry, target, ok := authorizedQuestionTarget(input.Plan, input.Selection)
	if !ok {
		return QuestionPlan{}, fmt.Errorf("%w: selection", ErrQuestionPlanBinding)
	}
	if !input.Initial {
		switch input.Decision.Strategy {
		case strategy.NewTopic:
			if !input.Selection.Selected {
				return QuestionPlan{}, fmt.Errorf("%w: NewTopic selection", ErrQuestionPlanBinding)
			}
		case strategy.Corrective, strategy.Clarification, strategy.Deepening:
			if !input.Selection.Preserved {
				return QuestionPlan{}, fmt.Errorf("%w: preserved selection", ErrQuestionPlanBinding)
			}
		}
	} else if !input.Selection.Selected {
		return QuestionPlan{}, fmt.Errorf("%w: initial selection", ErrQuestionPlanBinding)
	}

	var projectTopic *topic.ProjectTopic
	if entry.SourceIntent == ProjectGrounded {
		for i := range input.Topics.Topics {
			if input.Topics.Topics[i].TopicID == entry.TopicID {
				projectTopic = &input.Topics.Topics[i]
				break
			}
		}
		if projectTopic == nil {
			return QuestionPlan{}, fmt.Errorf("%w: topic unavailable", ErrQuestionPlanBinding)
		}
	}

	claim, gap, err := questionEvidenceRefs(input)
	if err != nil {
		return QuestionPlan{}, err
	}
	competency := questionCompetency(entry, target, projectTopic)
	intent := questionIntent(projectTopic, input.Decision.Strategy, competency, gap)
	depth := questionDepth(projectTopic, input.Plan.Difficulty, input.Decision.Strategy)
	targetName := questionTargetName(entry, target)
	objective := questionObjective(projectTopic, targetName, entry, target, input.Initial, input.Decision.Strategy, claim, gap)
	plan := QuestionPlan{
		Profile:           QuestionPlanProfile,
		Scope:             input.Plan.Scope,
		TopicPlanHash:     input.Plan.PlanHash,
		TopicPlanRevision: input.Plan.Revision,
		ProjectID:         input.Plan.ProjectID,
		ProjectVersionID:  input.Plan.ProjectVersionID,
		SnapshotBuildID:   input.Snapshot.BuildID,
		SnapshotManifest:  input.Snapshot.ManifestHash,
		Initial:           input.Initial,
		SourceIntent:      entry.SourceIntent,
		EntryID:           target.EntryID,
		TopicID:           target.TopicID,
		TargetID:          target.TargetID,
		CoverageKey:       target.CoverageKey,
		Mechanism:         target.Mechanism,
		TargetName:        targetName,
		PrimaryCompetency: competency,
		QuestionIntent:    intent,
		CognitiveDepth:    depth,
		Objective:         objective,
		RequiredEvidence:  evidenceForIntent(intent),
		Claim:             claim,
		QualityGap:        gap,
		HistoricalErrorID: strings.TrimSpace(input.HistoricalErrorID),
		Reason:            questionReason(input, target),
	}
	if !input.Initial {
		plan.Strategy = input.Decision.Strategy
		plan.DecisionReasonCode = input.Decision.ReasonCode
	}
	if err := plan.Validate(); err != nil {
		return QuestionPlan{}, err
	}
	return plan, nil
}

func (q QuestionPlan) Validate() error {
	if q.Profile != QuestionPlanProfile || !validScope(q.Scope) || !q.TopicPlanHash.Valid() || q.TopicPlanRevision == 0 || q.ProjectID == 0 || q.ProjectVersionID == 0 || !q.SnapshotBuildID.Valid() || !q.SnapshotManifest.Valid() || !q.SourceIntent.Valid() || !validHash(q.EntryID) || !validHash(q.CoverageKey) || !validText(q.TargetName, 255) || !q.QuestionIntent.Valid() || !q.CognitiveDepth.Valid() || !validText(q.Objective, 4096) || len(q.RequiredEvidence) == 0 || len(q.RequiredEvidence) > 7 {
		return ErrQuestionPlanInvalid
	}
	if q.PrimaryCompetency != "" && !q.PrimaryCompetency.Valid() || q.TargetID != "" && !validHash(q.TargetID) || q.Mechanism != "" && !validText(q.Mechanism, 255) {
		return ErrQuestionPlanInvalid
	}
	if q.SourceIntent == ProjectGrounded && (!validHash(q.TopicID) || q.Claim != nil && (q.Strategy != strategy.Corrective && q.Strategy != strategy.Clarification)) || q.SourceIntent == General && q.TopicID != "" {
		return ErrQuestionPlanInvalid
	}
	if q.Initial {
		if q.Strategy != "" {
			return ErrQuestionPlanInvalid
		}
	} else if !validQuestionStrategy(q.Strategy) {
		return ErrQuestionPlanInvalid
	}
	if q.Claim != nil && q.Strategy != strategy.Corrective && q.Strategy != strategy.Clarification || q.QualityGap != nil && q.Strategy != strategy.Deepening {
		return ErrQuestionPlanInvalid
	}
	if q.HistoricalErrorID != "" && !validText(q.HistoricalErrorID, 256) {
		return ErrQuestionPlanInvalid
	}
	seenRoles := map[d.EvidenceRole]bool{}
	for _, role := range q.RequiredEvidence {
		if !validQuestionRole(role) || seenRoles[role] {
			return ErrQuestionPlanInvalid
		}
		seenRoles[role] = true
	}
	return nil
}

func validateQuestionBinding(input QuestionPlanInput) error {
	scope := p.Scope{OwnerID: input.Plan.Scope.UserID, ProjectID: input.Plan.ProjectID, VersionID: input.Plan.ProjectVersionID}
	if input.Snapshot.Scope != scope || !input.Snapshot.BuildID.Valid() || !input.Snapshot.ManifestHash.Valid() {
		return fmt.Errorf("%w: snapshot", ErrQuestionPlanBinding)
	}
	if input.Topics.Validate() != nil || input.Topics.Scope != scope || input.Topics.TopicsHash != input.Plan.TopicsHash || input.Topics.Profile.ID() != input.Plan.TopicProfile {
		return fmt.Errorf("%w: topic set", ErrQuestionPlanBinding)
	}
	return nil
}

func authorizedQuestionTarget(plan TopicPlan, selection Selection) (PlanEntry, *SelectionTarget, bool) {
	if selection.Entry == nil || selection.Target == nil {
		return PlanEntry{}, nil, false
	}
	target := selection.Target
	entry, ok := findEntry(plan, target.EntryID)
	if !ok || !reflect.DeepEqual(entry, *selection.Entry) || target.CoverageKey == "" || target.CoverageKey != CoverageKey(target.EntryID, target.TargetID, target.Mechanism) || entry.TopicID != target.TopicID {
		return PlanEntry{}, nil, false
	}
	for _, record := range plan.Coverage {
		if record.Key == target.CoverageKey {
			return entry, target, record.EntryID == entry.EntryID && record.TargetID == target.TargetID && record.Mechanism == target.Mechanism
		}
	}
	return PlanEntry{}, nil, false
}

func questionEvidenceRefs(input QuestionPlanInput) (*QuestionClaimRef, *QuestionGapRef, error) {
	switch input.Decision.Strategy {
	case strategy.Corrective, strategy.Clarification:
		if input.Fact == nil || input.Decision.FactIndex == nil || *input.Decision.FactIndex < 0 || *input.Decision.FactIndex >= len(input.Fact.Claims) {
			return nil, nil, fmt.Errorf("%w: selected claim", ErrQuestionPlanInvalid)
		}
		claim := input.Fact.Claims[*input.Decision.FactIndex]
		if input.Decision.Strategy == strategy.Corrective && (claim.Verdict != intervieweval.VerdictIncorrect || claim.Severity != intervieweval.SeverityE2 && claim.Severity != intervieweval.SeverityE3) ||
			input.Decision.Strategy == strategy.Clarification && (claim.Verdict != intervieweval.VerdictUnknown || claim.Severity != intervieweval.SeverityNone) {
			return nil, nil, fmt.Errorf("%w: claim/router mismatch", ErrQuestionPlanBinding)
		}
		return &QuestionClaimRef{
			FactIndex: *input.Decision.FactIndex, Quote: claim.Quote, Claim: claim.Claim,
			ClaimType: claim.ClaimType, Verdict: claim.Verdict, Severity: claim.Severity, Reason: claim.Reason,
		}, nil, nil
	case strategy.Deepening:
		if input.Quality == nil || input.Quality.Validate() != nil {
			return nil, nil, fmt.Errorf("%w: quality", ErrQuestionPlanInvalid)
		}
		gap := &QuestionGapRef{}
		for _, dimension := range []struct {
			name  string
			level intervieweval.QualityLevel
		}{
			{"completeness", input.Quality.Completeness},
			{"depth", input.Quality.Depth},
			{"reasoning", input.Quality.Reasoning},
			{"engineering", input.Quality.Engineering},
			{"innovation", input.Quality.Innovation},
		} {
			if dimension.level == intervieweval.QualityInsufficient {
				gap.Dimensions = append(gap.Dimensions, dimension.name)
			}
		}
		gap.Deficiencies = cleanQuestionTerms(input.Quality.Deficiencies, 6)
		gap.FollowUpTopics = cleanQuestionTerms(input.Quality.FollowUpTopics, 6)
		if len(gap.Dimensions)+len(gap.Deficiencies)+len(gap.FollowUpTopics) == 0 {
			return nil, nil, fmt.Errorf("%w: deepening gap", ErrQuestionPlanInvalid)
		}
		return nil, gap, nil
	default:
		return nil, nil, nil
	}
}

func questionCompetency(entry PlanEntry, target *SelectionTarget, projectTopic *topic.ProjectTopic) topic.Competency {
	if entry.PrimaryCompetency.Valid() {
		return entry.PrimaryCompetency
	}
	for _, candidate := range entry.Targets {
		if candidate.TargetID == target.TargetID {
			for _, competency := range candidate.Competencies {
				if competency.Valid() {
					return competency
				}
			}
		}
	}
	if projectTopic != nil {
		for _, competency := range projectTopic.Competencies {
			if competency.Valid() {
				return competency
			}
		}
	}
	return ""
}

func questionIntent(projectTopic *topic.ProjectTopic, questionStrategy strategy.Strategy, competency topic.Competency, gap *QuestionGapRef) topic.QuestionIntent {
	preferred := []topic.QuestionIntent{}
	switch questionStrategy {
	case strategy.Corrective:
		preferred = []topic.QuestionIntent{topic.IntentReliability, topic.IntentMechanism, topic.IntentSystemDesign}
	case strategy.Clarification:
		preferred = []topic.QuestionIntent{topic.IntentMechanism, topic.IntentReliability}
	case strategy.Deepening:
		text := strings.ToLower(strings.Join(append(append(append([]string{}, gap.Dimensions...), gap.Deficiencies...), gap.FollowUpTopics...), " "))
		switch {
		case strings.Contains(text, "performance") || strings.Contains(text, "性能"):
			preferred = append(preferred, topic.IntentPerformance)
		case strings.Contains(text, "tradeoff") || strings.Contains(text, "选型") || strings.Contains(text, "权衡"):
			preferred = append(preferred, topic.IntentTradeoff)
		case strings.Contains(text, "engineering") || strings.Contains(text, "可靠") || strings.Contains(text, "边界") || strings.Contains(text, "exception"):
			preferred = append(preferred, topic.IntentReliability)
		}
		preferred = append(preferred, topic.IntentMechanism, topic.IntentSystemDesign, topic.IntentReliability)
	default:
		switch competency {
		case topic.SystemsEngineering:
			preferred = []topic.QuestionIntent{topic.IntentSystemDesign, topic.IntentReliability, topic.IntentMechanism}
		case topic.ProblemSolving:
			preferred = []topic.QuestionIntent{topic.IntentTradeoff, topic.IntentMechanism, topic.IntentTransfer}
		case topic.Business:
			preferred = []topic.QuestionIntent{topic.IntentTransfer, topic.IntentMechanism}
		default:
			preferred = []topic.QuestionIntent{topic.IntentMechanism, topic.IntentSystemDesign, topic.IntentTradeoff}
		}
	}
	if projectTopic != nil {
		for _, candidate := range preferred {
			if slices.Contains(projectTopic.QuestionIntents, candidate) {
				return candidate
			}
		}
		if len(projectTopic.QuestionIntents) > 0 {
			values := append([]topic.QuestionIntent(nil), projectTopic.QuestionIntents...)
			sort.Slice(values, func(i, j int) bool { return intentRank(values[i]) < intentRank(values[j]) })
			return values[0]
		}
	}
	return preferred[0]
}

func questionDepth(projectTopic *topic.ProjectTopic, difficulty string, questionStrategy strategy.Strategy) topic.CognitiveDepth {
	preferred := []topic.CognitiveDepth{}
	switch questionStrategy {
	case strategy.Clarification:
		preferred = []topic.CognitiveDepth{topic.DepthUnderstand, topic.DepthApply, topic.DepthAnalyze}
	case strategy.Corrective:
		preferred = []topic.CognitiveDepth{topic.DepthAnalyze, topic.DepthEvaluate, topic.DepthDesign}
	case strategy.Deepening:
		preferred = []topic.CognitiveDepth{topic.DepthEvaluate, topic.DepthDesign, topic.DepthAnalyze}
	default:
		key := strings.ToLower(strings.TrimSpace(difficulty))
		switch {
		case strings.Contains(key, "advanced") || strings.Contains(key, "hard") || strings.Contains(key, "senior") || strings.Contains(key, "高级") || strings.Contains(key, "专家"):
			preferred = []topic.CognitiveDepth{topic.DepthAnalyze, topic.DepthEvaluate, topic.DepthDesign}
		case strings.Contains(key, "intermediate") || strings.Contains(key, "medium") || strings.Contains(key, "中级"):
			preferred = []topic.CognitiveDepth{topic.DepthApply, topic.DepthAnalyze, topic.DepthUnderstand}
		default:
			preferred = []topic.CognitiveDepth{topic.DepthUnderstand, topic.DepthApply, topic.DepthAnalyze}
		}
	}
	if projectTopic != nil {
		for _, candidate := range preferred {
			if slices.Contains(projectTopic.CognitiveDepths, candidate) {
				return candidate
			}
		}
		if len(projectTopic.CognitiveDepths) > 0 {
			values := append([]topic.CognitiveDepth(nil), projectTopic.CognitiveDepths...)
			sort.Slice(values, func(i, j int) bool { return depthRank(values[i]) < depthRank(values[j]) })
			return values[0]
		}
	}
	return preferred[0]
}

func questionObjective(projectTopic *topic.ProjectTopic, targetName string, entry PlanEntry, target *SelectionTarget, initial bool, questionStrategy strategy.Strategy, claim *QuestionClaimRef, gap *QuestionGapRef) string {
	subject := targetName
	if target.Mechanism != "" {
		subject = fmt.Sprintf("%s 中的 %s", targetName, target.Mechanism)
	}
	if projectTopic != nil && strings.TrimSpace(projectTopic.Name) != "" {
		subject = projectTopic.Name
		if target.Mechanism != "" {
			subject += "：" + target.Mechanism
		}
	}
	if entry.CampusProjectName != "" {
		subject = fmt.Sprintf("已绑定项目《%s》中的 %s", entry.CampusProjectName, subject)
	}
	generalScope := ""
	if entry.SourceIntent == General {
		generalScope = "，不引用项目源码。"
	}
	switch questionStrategy {
	case strategy.Corrective:
		return fmt.Sprintf("围绕“%s”考察 %s 的技术依据、适用边界与重新推导，不预设候选人主张正确或错误%s", claim.Claim, subject, generalScope)
	case strategy.Clarification:
		return fmt.Sprintf("围绕“%s”澄清 %s 的版本、配置、条件或依据，unknown 不解释为错误%s", claim.Claim, subject, generalScope)
	case strategy.Deepening:
		return fmt.Sprintf("在“%s”方向继续考察 %s 的原理、应用、工程权衡或可靠性边界%s", strings.Join(questionGapTerms(gap), "、"), subject, generalScope)
	default:
		if entry.SourceIntent == General {
			if len(entry.MatchReasons) == 1 && entry.MatchReasons[0].Field == "resume_project" {
				return fmt.Sprintf("请候选人结合自述说明“%s”中的工作、技术取舍与验证方式，不引用其他项目源码。", targetName)
			}
			return fmt.Sprintf("考察岗位技术目标“%s”的核心原理、应用条件与工程取舍，不引用项目源码。", targetName)
		}
		return fmt.Sprintf("考察项目机制“%s”的实现原理、业务作用、模块协作与工程边界。", subject)
	}
}

func questionReason(input QuestionPlanInput, target *SelectionTarget) string {
	if input.Initial {
		return "使用 Stage4.2 初始选择的具体目标生成单轮考察计划。"
	}
	switch input.Decision.Strategy {
	case strategy.Corrective:
		return "保留 Opt1 Router 选中的错误 Claim 身份，未修改错误等级或执行新的事实核验。"
	case strategy.Clarification:
		return "保留 Opt1 Router 选中的 unknown Claim，按不确定点规划澄清目标。"
	case strategy.Deepening:
		return "依据已有 Quality deficiency、FollowUpTopics 与不足维度继续当前目标。"
	case strategy.NewTopic:
		return "保留 Opt1 Router 的 NewTopic 决策，使用 Stage4.2 已选的下一具体目标。"
	default:
		return target.Reason
	}
}

func evidenceForIntent(intent topic.QuestionIntent) []d.EvidenceRole {
	switch intent {
	case topic.IntentSystemDesign:
		return []d.EvidenceRole{d.Implementation, d.Call}
	case topic.IntentReliability:
		return []d.EvidenceRole{d.Implementation, d.Condition, d.Exception}
	case topic.IntentPerformance:
		return []d.EvidenceRole{d.Implementation, d.Test}
	case topic.IntentTradeoff, topic.IntentTransfer:
		return []d.EvidenceRole{d.Implementation}
	default:
		return []d.EvidenceRole{d.Definition, d.Implementation}
	}
}

func BuildQuestionSearchRequest(question QuestionPlan, topics topic.TopicSet) (d.CodeSearchRequest, error) {
	if question.Validate() != nil || topics.Validate() != nil || topics.Scope.ProjectID != question.ProjectID || topics.Scope.VersionID != question.ProjectVersionID || question.SourceIntent != ProjectGrounded {
		return d.CodeSearchRequest{}, ErrQuestionPlanBinding
	}
	var projectTopic *topic.ProjectTopic
	for i := range topics.Topics {
		if topics.Topics[i].TopicID == question.TopicID {
			projectTopic = &topics.Topics[i]
			break
		}
	}
	if projectTopic == nil {
		return d.CodeSearchRequest{}, ErrQuestionPlanBinding
	}
	queryID := questionSearchID(question)
	keywords := questionKeywords(question, *projectTopic)
	request := d.CodeSearchRequest{
		QueryID:          queryID,
		Purpose:          d.Question,
		SemanticQuery:    questionSemanticQuery(question, *projectTopic),
		Keywords:         keywords,
		RequiredEvidence: append([]d.EvidenceRole(nil), question.RequiredEvidence...),
		Objective:        question.Objective,
		Budget:           d.DefaultSearchBudget(),
	}
	if question.Claim != nil {
		request.Claim = question.Claim.Claim
	}
	request.Symbols = questionSymbols(question, *projectTopic)
	if err := request.Validate(); err != nil {
		return d.CodeSearchRequest{}, fmt.Errorf("%w: search request", ErrQuestionPlanInvalid)
	}
	return request, nil
}

func questionSearchID(question QuestionPlan) string {
	data, _ := json.Marshal(struct {
		Protocol                                    string
		TopicPlanHash                               p.Hash
		Revision                                    uint64
		EntryID, TargetID, Mechanism, StrategyValue string
	}{"question-search-v1", question.TopicPlanHash, question.TopicPlanRevision, question.EntryID, question.TargetID, NormalizeKey(question.Mechanism), string(question.Strategy)})
	return "q-" + string(p.HashBytes(data))
}

func questionSemanticQuery(question QuestionPlan, projectTopic topic.ProjectTopic) string {
	parts := []string{"项目技术主题：" + projectTopic.Name}
	if question.Mechanism != "" {
		parts = append(parts, "具体机制："+question.Mechanism)
	}
	if question.TargetName != "" {
		parts = append(parts, "岗位技术目标："+question.TargetName)
	}
	if scenario := truncateRunes(strings.TrimSpace(projectTopic.BusinessScenario), 320); scenario != "" {
		parts = append(parts, "业务场景："+scenario)
	}
	parts = append(parts, "考察目的："+question.Objective)
	if question.Claim != nil {
		parts = append(parts, "待澄清主张："+truncateRunes(question.Claim.Claim, 320))
	}
	if question.QualityGap != nil {
		parts = append(parts, "已有评价缺口："+truncateRunes(strings.Join(questionGapTerms(question.QualityGap), "、"), 320))
	}
	query := strings.Join(parts, "；")
	if !strings.HasSuffix(query, "。") {
		query += "。"
	}
	return truncateRunes(query, 4096)
}

func questionKeywords(question QuestionPlan, projectTopic topic.ProjectTopic) []string {
	values := []string{projectTopic.Name, question.TargetName, question.Mechanism}
	values = append(values, projectTopic.Aliases...)
	values = append(values, projectTopic.TechnicalTags...)
	return cleanQuestionTerms(values, 32)
}

func questionSymbols(question QuestionPlan, projectTopic topic.ProjectTopic) []d.SymbolHint {
	if question.Mechanism == "" {
		return nil
	}
	ids := map[string]bool{}
	for _, mechanism := range projectTopic.Mechanisms {
		if NormalizeKey(mechanism.Name) == NormalizeKey(question.Mechanism) {
			for _, id := range mechanism.EvidenceIDs {
				ids[id] = true
			}
		}
	}
	out := []d.SymbolHint{}
	seen := map[string]bool{}
	for _, ref := range projectTopic.EvidenceRefs {
		if !ids[ref.EvidenceID] || strings.TrimSpace(ref.QualifiedName) == "" || seen[ref.QualifiedName] {
			continue
		}
		seen[ref.QualifiedName] = true
		out = append(out, d.SymbolHint{QualifiedName: ref.QualifiedName, File: ref.Location.Path})
		if len(out) == 16 {
			break
		}
	}
	return out
}

func cleanQuestionTerms(values []string, limit int) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, value := range values {
		value = NormalizeDisplay(value)
		key := NormalizeKey(value)
		if key == "" || seen[key] || len(value) > 256 {
			continue
		}
		seen[key] = true
		out = append(out, value)
		if len(out) == limit {
			break
		}
	}
	return out
}

func questionGapTerms(gap *QuestionGapRef) []string {
	if gap == nil {
		return []string{"已有评价缺口"}
	}
	values := append([]string{}, gap.Dimensions...)
	values = append(values, gap.Deficiencies...)
	values = append(values, gap.FollowUpTopics...)
	return cleanQuestionTerms(values, 8)
}

func questionTargetName(entry PlanEntry, target *SelectionTarget) string {
	for _, candidate := range entry.Targets {
		if candidate.TargetID == target.TargetID {
			return candidate.Name
		}
	}
	return "默认项目目标"
}

func validQuestionStrategy(value strategy.Strategy) bool {
	return value == strategy.NewTopic || value == strategy.Corrective || value == strategy.Clarification || value == strategy.Deepening
}

func validQuestionRole(value d.EvidenceRole) bool {
	switch value {
	case d.Definition, d.Implementation, d.Call, d.Condition, d.Exception, d.Configuration, d.Test:
		return true
	default:
		return false
	}
}

func truncateRunes(value string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return strings.TrimSpace(string(runes[:limit]))
}

func intentRank(value topic.QuestionIntent) int {
	order := []topic.QuestionIntent{topic.IntentMechanism, topic.IntentSystemDesign, topic.IntentReliability, topic.IntentTradeoff, topic.IntentPerformance, topic.IntentTransfer}
	for i, candidate := range order {
		if candidate == value {
			return i
		}
	}
	return len(order)
}

func depthRank(value topic.CognitiveDepth) int {
	order := []topic.CognitiveDepth{topic.DepthUnderstand, topic.DepthApply, topic.DepthAnalyze, topic.DepthEvaluate, topic.DepthDesign, topic.DepthRemember}
	for i, candidate := range order {
		if candidate == value {
			return i
		}
	}
	return len(order)
}
