package quality

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"ai-eino-interview-agent/chatApp/agent/quality_evaluator"
	"ai-eino-interview-agent/chatApp/agent_service/structured"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	"ai-eino-interview-agent/internal/perfdiag"
	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
)

type Service struct {
	agent adk.Agent
	model model.ToolCallingChatModel
}

func NewService(ctx context.Context, chatModel model.ToolCallingChatModel) (*Service, error) {
	agent, err := quality_evaluator.NewAgent(ctx, chatModel)
	if err != nil {
		return nil, fmt.Errorf("quality service: %w", err)
	}
	return &Service{agent: agent, model: chatModel}, nil
}

type opt2Point struct {
	PointID                string   `json:"point_id"`
	Description            string   `json:"description"`
	Kind                   string   `json:"kind"`
	Importance             string   `json:"importance"`
	EvaluationCriteria     string   `json:"evaluation_criteria"`
	AcceptableAlternatives []string `json:"acceptable_alternatives"`
}

type opt2Input struct {
	Assessment       intervieweval.AssessmentInput `json:"assessment"`
	AssessmentPoints []opt2Point                   `json:"assessment_points"`
}

func (s *Service) EvaluateQuality(ctx context.Context, input intervieweval.AssessmentInput) (out intervieweval.QualityAssessment, err error) {
	ctx, stage := perfdiag.Start(ctx, "quality", "quality_fact")
	defer func() {
		status, code := "succeeded", ""
		if err != nil {
			status, code = "failed", perfdiag.ErrorCode(ctx, err, "quality_failed")
		}
		insufficient := []string{}
		if err == nil {
			for name, value := range map[string]intervieweval.QualityLevel{
				"completeness": out.Completeness, "depth": out.Depth, "reasoning": out.Reasoning,
				"engineering": out.Engineering, "innovation": out.Innovation,
			} {
				if value == intervieweval.QualityInsufficient {
					insufficient = append(insufficient, name)
				}
			}
		}
		stage.Finish(ctx, status, code, map[string]any{
			"insufficient_dimension_count": len(insufficient),
			"insufficient_dimensions":      insufficient,
		})
	}()
	var zero intervieweval.QualityAssessment
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if s == nil || s.agent == nil {
		return zero, fmt.Errorf("quality service: uninitialized service")
	}
	if err := input.Validate(); err != nil {
		return zero, fmt.Errorf("quality input: %w", err)
	}
	if input.History == nil {
		input.History = []intervieweval.DialogueTurn{}
	}
	data, err := json.Marshal(input)
	if err != nil {
		return zero, fmt.Errorf("quality input JSON: %w", err)
	}
	text, err := structured.RunText(ctx, s.agent, "仅评价以下 JSON 数据中的当前回答：\n"+string(data))
	if err != nil {
		return zero, fmt.Errorf("quality execution: %w", err)
	}
	result, err := structured.DecodeObject[intervieweval.QualityAssessment](text)
	if err != nil {
		return zero, fmt.Errorf("quality decode: %w", err)
	}
	if err := result.Validate(); err != nil {
		return zero, fmt.Errorf("quality validation: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	return result, nil
}

// EvaluateQualityWithChecklist performs one model call and returns both the
// original Quality fields and the Opt2 Checklist extension.
func (s *Service) EvaluateQualityWithChecklist(ctx context.Context, input intervieweval.AssessmentInput, basis intervieweval.ChecklistBasis) (out intervieweval.Opt2QualityAssessment, err error) {
	ctx, stage := perfdiag.Start(ctx, "quality_checklist", "quality_fact")
	expectedPoints := 0
	checklistCount := 0
	decodedChecklistCount := 0
	checklistPartial := false
	checklistRejected := 0
	notEvaluatedAdded := 0
	deficienciesAdded := 0
	followUpsAdded := 0
	defer func() {
		status, code := "succeeded", ""
		if err != nil {
			status, code = "failed", perfdiag.ErrorCode(ctx, err, "quality_failed")
		}
		stage.Finish(ctx, status, code, map[string]any{
			"checklist_returned":      err == nil,
			"expected_points":         expectedPoints,
			"checklist_count":         checklistCount,
			"decoded_checklist_count": decodedChecklistCount,
			"checklist_partial":       checklistPartial,
			"checklist_rejected":      checklistRejected,
			"not_evaluated_added":     notEvaluatedAdded,
			"deficiencies_added":      deficienciesAdded,
			"followup_topics_added":   followUpsAdded,
		})
	}()
	var zero intervieweval.Opt2QualityAssessment
	if err := ctx.Err(); err != nil {
		return zero, perfdiag.WithCode(fmt.Errorf("opt2 quality context: %w", err), contextQualityCode("quality_context", err))
	}
	if s == nil || s.model == nil {
		return zero, perfdiag.WithCode(fmt.Errorf("opt2 quality: uninitialized service"), "quality_config_uninitialized")
	}
	if err := basis.Validate(); err != nil {
		return zero, perfdiag.WithCode(fmt.Errorf("opt2 quality: unbound basis"), "quality_basis_invalid")
	}
	if input.QuestionIndex != basis.QuestionIndex || input.Question != basis.QuestionText {
		return zero, perfdiag.WithCode(fmt.Errorf("opt2 quality: question does not match confirmed basis"), "quality_basis_question_mismatch")
	}
	expectedPoints = len(basis.Points)
	if input.History == nil {
		input.History = []intervieweval.DialogueTurn{}
	}
	points := make([]opt2Point, 0, len(basis.Points))
	pointIDs := make([]string, 0, len(basis.Points))
	for _, point := range basis.Points {
		points = append(points, opt2Point{
			PointID: point.PointID, Description: point.Description, Kind: point.Kind,
			Importance: point.Importance, EvaluationCriteria: point.EvaluationCriteria,
			AcceptableAlternatives: append([]string(nil), point.AcceptableAlternatives...),
		})
		pointIDs = append(pointIDs, point.PointID)
	}
	payload, err := json.Marshal(opt2Input{Assessment: input, AssessmentPoints: points})
	if err != nil {
		return zero, perfdiag.WithCode(fmt.Errorf("opt2 quality input JSON"), "quality_input_encode_failed")
	}
	agent, err := quality_evaluator.NewOpt2Agent(ctx, s.model)
	if err != nil {
		code := "quality_agent_construction_failed"
		if ctx.Err() != nil {
			code = contextQualityCode("quality_agent", ctx.Err())
		}
		return zero, perfdiag.WithCode(fmt.Errorf("opt2 quality agent: %s", code), code)
	}

	collectCtx, collectStage := perfdiag.Start(ctx, "quality_checklist_collect", "quality_fact")
	text, runErr := structured.RunText(collectCtx, agent, "仅评价以下 JSON 中的当前回答，并严格按 Instruction 返回 quality 与 checklist：\n"+string(payload))
	if runErr != nil {
		info := structured.ClassifyRunError(runErr)
		code := qualityRunErrorCode(info.Code)
		collectStage.Finish(collectCtx, "failed", code, map[string]any{
			"runner_code":     info.Code,
			"candidate_count": info.Candidates,
			"response_bytes":  len(text),
		})
		var cause error
		if ctxErr := ctx.Err(); ctxErr != nil {
			cause = ctxErr
		}
		return zero, perfdiag.WithCode(cause, code)
	}
	collectStage.Finish(collectCtx, "succeeded", "", map[string]any{
		"runner_code":     "ok",
		"candidate_count": 1,
		"response_bytes":  len(text),
	})

	decodeCtx, decodeStage := perfdiag.Start(ctx, "quality_checklist_decode", "quality_fact")
	result, decodeErr := structured.DecodeObject[intervieweval.Opt2QualityAssessment](text)
	if decodeErr != nil {
		code, path := classifyQualityDecodeError(decodeErr)
		extra := map[string]any{"response_bytes": len(text)}
		if path != "" {
			extra["field_path"] = path
		}
		decodeStage.Finish(decodeCtx, "failed", code, extra)
		return zero, perfdiag.WithCode(nil, code)
	}
	decodedChecklistCount = len(result.Checklist)
	checklistCount = decodedChecklistCount
	decodeStage.Finish(decodeCtx, "succeeded", "", map[string]any{
		"response_bytes":  len(text),
		"checklist_count": checklistCount,
	})

	validateCtx, validateStage := perfdiag.Start(ctx, "quality_checklist_validate", "quality_fact")
	if validateErr := result.Validate(input.Answer, pointIDs); validateErr != nil {
		if qualityErr := result.Quality.Validate(); qualityErr != nil {
			code, path, extra := classifyQualityValidationError(validateErr, checklistCount, expectedPoints)
			if path != "" {
				extra["field_path"] = path
			}
			validateStage.Finish(validateCtx, "failed", code, extra)
			return zero, perfdiag.WithCode(nil, code)
		}
		retained, stats := retainValidChecklistItems(input.Answer, result.Checklist, basis.Points)
		result.Checklist = retained
		checklistCount = len(retained)
		checklistPartial = stats.NotEvaluated > 0 || stats.Rejected > 0
		checklistRejected = stats.Rejected
		notEvaluatedAdded = stats.NotEvaluated
		if err := (intervieweval.ChecklistAssessment{Items: retained}).Validate(input.Answer, pointIDs); err != nil {
			validateStage.Finish(validateCtx, "failed", "checklist_partial_validation_failed", map[string]any{
				"checklist_count": len(retained),
				"expected_points": expectedPoints,
			})
			return zero, perfdiag.WithCode(nil, "checklist_partial_validation_failed")
		}
		validateStage.Finish(validateCtx, "succeeded", "", map[string]any{
			"checklist_count":         len(retained),
			"decoded_checklist_count": decodedChecklistCount,
			"expected_points":         expectedPoints,
			"checklist_partial":       true,
			"checklist_rejected":      stats.Rejected,
			"not_evaluated_added":     stats.NotEvaluated,
		})
	} else {
		validateStage.Finish(validateCtx, "succeeded", "", map[string]any{
			"checklist_count":         checklistCount,
			"decoded_checklist_count": decodedChecklistCount,
			"expected_points":         expectedPoints,
			"checklist_partial":       false,
			"checklist_rejected":      0,
			"not_evaluated_added":     0,
		})
	}

	mergeCtx, mergeStage := perfdiag.Start(ctx, "quality_checklist_merge", "quality_fact")
	beforeDeficiencies := len(result.Quality.Deficiencies)
	beforeFollowUps := len(result.Quality.FollowUpTopics)
	result.Quality = mergeChecklistQuality(result.Quality, result.Checklist, basis.Points)
	deficienciesAdded = len(result.Quality.Deficiencies) - beforeDeficiencies
	followUpsAdded = len(result.Quality.FollowUpTopics) - beforeFollowUps
	if validateErr := result.Quality.Validate(); validateErr != nil {
		mergeStage.Finish(mergeCtx, "failed", "quality_merge_invalid", map[string]any{
			"checklist_count": checklistCount,
		})
		return zero, perfdiag.WithCode(nil, "quality_merge_invalid")
	}
	mergeStage.Finish(mergeCtx, "succeeded", "", map[string]any{
		"checklist_count":       checklistCount,
		"deficiencies_added":    deficienciesAdded,
		"followup_topics_added": followUpsAdded,
	})
	if err := ctx.Err(); err != nil {
		code := contextQualityCode("quality_postcheck", err)
		return zero, perfdiag.WithCode(fmt.Errorf("opt2 quality postcheck: %w", err), code)
	}
	return result, nil
}

func contextQualityCode(stage string, err error) string {
	switch err {
	case context.DeadlineExceeded:
		return stage + "_deadline_exceeded"
	case context.Canceled:
		return stage + "_canceled"
	default:
		return stage + "_failed"
	}
}

func qualityRunErrorCode(code string) string {
	switch code {
	case "deadline_exceeded":
		return "quality_collect_deadline_exceeded"
	case "canceled":
		return "quality_collect_canceled"
	case "no_final_assistant_text":
		return "quality_collect_no_final_text"
	case "multiple_final_assistant_texts":
		return "quality_collect_multiple_final_texts"
	case "model_finish_non_stop":
		return "quality_collect_non_final_finish"
	case "model_execution_failed":
		return "quality_collect_model_execution_failed"
	case "runner_streaming_unsupported":
		return "quality_collect_streaming_unsupported"
	case "runner_control_action":
		return "quality_collect_control_action"
	case "last_assistant_not_final":
		return "quality_collect_last_assistant_not_final"
	case "runner_configuration_invalid":
		return "quality_collect_configuration_invalid"
	default:
		return "quality_collect_runner_failed"
	}
}

func classifyQualityDecodeError(err error) (string, string) {
	text := err.Error()
	path := strictJSONPath(text)
	switch {
	case strings.Contains(text, "expected end of input after object"):
		return "quality_json_trailing_data", "$"
	case strings.Contains(text, "null is forbidden"):
		return "quality_json_null", path
	case strings.Contains(text, "missing field"):
		return "quality_json_missing_field", path
	case strings.Contains(text, "unknown field"):
		return "quality_json_unknown_field", path
	case strings.Contains(text, "duplicate field"):
		return "quality_json_duplicate_field", path
	case strings.Contains(text, "expected object"):
		return "quality_json_type_object", path
	case strings.Contains(text, "expected array"):
		return "quality_json_type_array", path
	case strings.Contains(text, "expected string"):
		return "quality_json_type_string", path
	case strings.Contains(text, "invalid character") || strings.Contains(text, "unexpected end") ||
		strings.Contains(text, "unexpected EOF") || strings.Contains(text, ": EOF"):
		return "quality_json_malformed", path
	default:
		return "quality_json_decode_other", path
	}
}

func strictJSONPath(text string) string {
	const marker = "strict JSON "
	start := strings.Index(text, marker)
	if start < 0 {
		return ""
	}
	rest := text[start+len(marker):]
	end := strings.Index(rest, ": ")
	if end < 0 {
		return ""
	}
	path := strings.TrimSpace(rest[:end])
	if !validDiagnosticJSONPath(path) {
		return ""
	}
	return path
}

func validDiagnosticJSONPath(path string) bool {
	if !strings.HasPrefix(path, "$") || len(path) > 256 {
		return false
	}
	for _, ch := range path {
		switch {
		case ch >= 'a' && ch <= 'z', ch >= '0' && ch <= '9', ch == '_', ch == '.', ch == '[', ch == ']', ch == '$':
		default:
			return false
		}
	}
	return true
}

func classifyQualityValidationError(err error, checklistCount, expectedPoints int) (string, string, map[string]any) {
	text := err.Error()
	extra := map[string]any{
		"checklist_count": checklistCount,
		"expected_points": expectedPoints,
	}
	if strings.HasPrefix(text, "checklist: must be an array") {
		return "checklist_array_missing", "checklist", extra
	}
	var got, want int
	if n, _ := fmt.Sscanf(text, "checklist: got %d items, want %d", &got, &want); n == 2 {
		extra["got_count"] = got
		extra["want_count"] = want
		return "checklist_point_mapping_count", "checklist", extra
	}
	var index int
	if n, _ := fmt.Sscanf(text, "checklist[%d]:", &index); n == 1 {
		extra["checklist_index"] = index
		switch {
		case strings.Contains(text, "unknown point_id"):
			return "checklist_point_mapping_unknown", fmt.Sprintf("checklist[%d].point_id", index), extra
		case strings.Contains(text, "duplicate point_id"):
			return "checklist_point_mapping_duplicate", fmt.Sprintf("checklist[%d].point_id", index), extra
		case strings.Contains(text, "invalid coverage_status"):
			return "checklist_coverage_status_enum", fmt.Sprintf("checklist[%d].coverage_status", index), extra
		case strings.Contains(text, "reason is required and bounded"):
			return "checklist_reason_invalid", fmt.Sprintf("checklist[%d].reason", index), extra
		case strings.Contains(text, "missing requires an empty answer_quote"):
			return "checklist_missing_quote_present", fmt.Sprintf("checklist[%d].answer_quote", index), extra
		case strings.Contains(text, "answer_quote must occur verbatim"):
			return "checklist_answer_quote_invalid", fmt.Sprintf("checklist[%d].answer_quote", index), extra
		default:
			return "checklist_validation_other", fmt.Sprintf("checklist[%d]", index), extra
		}
	}
	if strings.HasPrefix(text, "quality: ") {
		rest := strings.TrimPrefix(text, "quality: ")
		if strings.Contains(rest, ": invalid quality level") {
			field := strings.SplitN(rest, ":", 2)[0]
			if validQualityDimension(field) {
				return "quality_dimension_enum", "quality." + field, extra
			}
			return "quality_dimension_enum", "quality", extra
		}
		const blankSuffix = ": must not be blank"
		if strings.HasSuffix(rest, blankSuffix) {
			path := strings.TrimSuffix(rest, blankSuffix)
			if validQualityListPath(path) {
				return "quality_list_item_blank", "quality." + path, extra
			}
			return "quality_list_item_blank", "quality", extra
		}
	}
	return "quality_validation_other", "quality", extra
}

func validQualityDimension(value string) bool {
	switch value {
	case "completeness", "depth", "reasoning", "engineering", "innovation":
		return true
	default:
		return false
	}
}

func validQualityListPath(value string) bool {
	for _, name := range []string{"strengths", "deficiencies", "follow_up_topics"} {
		if value == name {
			return true
		}
		const prefix = "["
		if strings.HasPrefix(value, name+prefix) && strings.HasSuffix(value, "]") {
			index := strings.TrimSuffix(strings.TrimPrefix(value, name+prefix), "]")
			if index == "" {
				return false
			}
			for _, ch := range index {
				if ch < '0' || ch > '9' {
					return false
				}
			}
			return true
		}
	}
	return false
}

func mergeChecklistQuality(original intervieweval.QualityAssessment, checklist []intervieweval.ChecklistItem, points []intervieweval.ChecklistPoint) intervieweval.QualityAssessment {
	byID := map[string]intervieweval.ChecklistItem{}
	for _, item := range checklist {
		byID[item.PointID] = item
	}
	for _, point := range points {
		item := byID[point.PointID]
		if point.Importance != "required" {
			continue
		}
		switch item.CoverageStatus {
		case intervieweval.ChecklistMissing, intervieweval.ChecklistPartial:
			original.Completeness = intervieweval.QualityInsufficient
			original.Deficiencies = appendUnique(original.Deficiencies, item.Reason)
			original.FollowUpTopics = appendUnique(original.FollowUpTopics, point.Description)
		case intervieweval.ChecklistUncertain:
			original.FollowUpTopics = appendUnique(original.FollowUpTopics, point.Description)
		}
	}
	return original
}

type checklistRetentionStats struct {
	Kept         int
	Rejected     int
	NotEvaluated int
}

// retainValidChecklistItems keeps only individually valid model items. Missing,
// duplicate, unknown or provenance-invalid entries never dilute Quality or
// become another coverage status: their expected points are marked explicitly
// not_evaluated and remain outside mergeChecklistQuality's score mutation.
func retainValidChecklistItems(
	answer string,
	items []intervieweval.ChecklistItem,
	points []intervieweval.ChecklistPoint,
) ([]intervieweval.ChecklistItem, checklistRetentionStats) {
	expected := map[string]bool{}
	for _, point := range points {
		expected[point.PointID] = true
	}
	byID := map[string][]intervieweval.ChecklistItem{}
	var stats checklistRetentionStats
	for _, item := range items {
		if !expected[item.PointID] {
			stats.Rejected++
			continue
		}
		byID[item.PointID] = append(byID[item.PointID], item)
	}
	out := make([]intervieweval.ChecklistItem, 0, len(points))
	for _, point := range points {
		candidates := byID[point.PointID]
		kept := false
		for _, candidate := range candidates {
			if kept {
				stats.Rejected++
				continue
			}
			if err := (intervieweval.ChecklistAssessment{
				Items: []intervieweval.ChecklistItem{candidate},
			}).Validate(answer, []string{point.PointID}); err == nil {
				out = append(out, candidate)
				stats.Kept++
				kept = true
				continue
			}
			stats.Rejected++
		}
		if kept {
			continue
		}
		reason := "not evaluated: checklist item missing"
		if len(candidates) > 0 {
			reason = "not evaluated: checklist item invalid"
		}
		out = append(out, intervieweval.ChecklistItem{
			PointID: point.PointID, CoverageStatus: intervieweval.ChecklistNotEvaluated,
			AnswerQuote: "", Reason: reason,
		})
		stats.NotEvaluated++
	}
	return out, stats
}

func appendUnique(values []string, value string) []string {
	if value == "" {
		return values
	}
	for _, current := range values {
		if current == value {
			return values
		}
	}
	return append(values, value)
}
