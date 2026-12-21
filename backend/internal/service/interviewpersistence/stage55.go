package interviewpersistence

import (
	"context"
	"reflect"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/fact"
	a "ai-eino-interview-agent/chatApp/agent_service/fact/association"
	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	"ai-eino-interview-agent/chatApp/agent_service/quality"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	hv "ai-eino-interview-agent/chatApp/contract/interviewhybrid"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	st "ai-eino-interview-agent/chatApp/contract/interviewstate"
	"ai-eino-interview-agent/internal/perfdiag"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

// composeHybridV2 is the explicit opt-in path. V1 remains the default branch.
func (s *Service) composeHybridV2(
	ctx context.Context,
	r Request,
	l repo.LoadedSession,
	input ie.AssessmentInput,
	refs p.InputDTO,
	budget strategy.Budget,
) (out composition, fatal error) {
	evaluationStarted := time.Now()
	ctx = perfdiag.WithScope(ctx, r.Owner.ReportID, input.QuestionIndex)
	evaluationCtx, cancelEvaluation := context.WithTimeout(ctx, s.evaluationBudget())
	defer cancelEvaluation()
	hash, _ := fv.AnswerHash(input.Answer)
	ref := fv.InputRef{
		Owner: fv.OwnerScope{
			UserID: r.Owner.UserID, ReportID: r.Owner.ReportID, SessionID: r.Owner.SessionID,
		},
		AttemptID: r.Identity.AttemptID, QuestionIndex: input.QuestionIndex,
		DialogueID: refs.Current.DialogueID, AnswerHash: hash,
	}
	details := &hv.PayloadV2{
		SchemaVersion: hv.SchemaV2, StrategyVersion: strategy.HybridPolicyV1,
		InputRef: ref, Eligible: []int{}, FactIndexToClaimID: []string{},
	}
	out.detailsV2 = details
	out.observations = Observations{Corrections: []Observation{}, NewFactIndices: []int{}}
	topic := unconfirmedTopicV2()
	if s.hybrid.Topic != nil {
		var err error
		topic, err = s.hybrid.Topic(evaluationCtx, l, input)
		if err != nil {
			noteBudgetFailure(r.Owner.ReportID, "evaluation", ctx, evaluationCtx, evaluationStarted, err)
			return out, err
		}
	}
	qualityModel := &fact.CountedModel{ToolCallingChatModel: s.hybrid.QualityModel}
	qualityService, err := quality.NewService(evaluationCtx, qualityModel)
	if err != nil {
		noteBudgetFailure(r.Owner.ReportID, "evaluation", ctx, evaluationCtx, evaluationStarted, err)
		return out, err
	}
	factDone := make(chan FactV2Outcome, 1)
	verifier := factCall(func(callCtx context.Context, in ie.AssessmentInput) (ie.FactAssessment, error) {
		verified, verifyErr := s.hybrid.FactV2.VerifyV2(callCtx, in, ref, topic)
		if verifyErr != nil {
			select {
			case factDone <- verified:
			default:
			}
			return ie.FactAssessment{}, verifyErr
		}
		legacy, projectionErr := fact.ProjectLegacyV2(verified.Envelope, in.Answer)
		select {
		case factDone <- verified:
		default:
		}
		if projectionErr != nil {
			return ie.FactAssessment{}, projectionErr
		}
		return *legacy, nil
	})
	evaluator, err := feedback.NewWithEvaluators(qualityService, verifier)
	if err != nil {
		return out, err
	}
	var checklistBasis *ie.ChecklistBasis
	if s.hybrid.ChecklistBasis != nil {
		basis, enabled, basisErr := s.hybrid.ChecklistBasis(evaluationCtx, r.Owner, input)
		if basisErr != nil {
			out.result.Err = basisErr
			return out, basisErr
		}
		if enabled {
			checklistBasis = &basis
		}
	}
	var parallel feedback.ParallelAssessment
	if checklistBasis != nil {
		parallel, err = evaluator.AssessParallelWithChecklist(evaluationCtx, input, *checklistBasis)
	} else {
		parallel, err = evaluator.AssessParallel(evaluationCtx, input)
	}
	var degradedAssessmentErr error
	if degradableBothAssessmentFailure(parallel, err) {
		degradedAssessmentErr = err
		parallel.Err = nil
		parallel.Degraded = true
		err = nil
	}
	out.result.Assessment, out.result.Err = parallel, err
	var outcome FactV2Outcome
	received := false
	select {
	case outcome = <-factDone:
		received = true
	default:
	}
	if degradedAssessmentErr != nil {
		// No trustworthy Fact envelope reached the semantic association stage.
		// Role errors remain persisted; routing may only take the safe new-topic
		// fallback and must not emit a fact correction from this round.
		received = false
		outcome = FactV2Outcome{}
	}
	details.Envelope = outcome.Envelope
	if parallel.Fact.Success() {
		out.result.FactRouting = factRoutingSignalsV2(outcome.Envelope)
		details.FactRouting = out.result.FactRouting
	}
	details.Project = outcome.Envelope.Request.PrivateProject.Project
	details.FactIndexToClaimID = factIndexMappingV2(outcome.Envelope)
	details.Calls = stage55Calls(qualityModel.Calls.Load(), outcome)
	if parallel.Fact.Err != nil {
		details.Error = p.CaptureError(parallel.Fact.Err, p.StageFact)
	}
	if degradedAssessmentErr != nil {
		details.Error = p.CaptureError(degradedAssessmentErr, p.StageAssessment)
	}
	preview, previewErr := assessmentPayload(input, refs, r.Identity.AttemptID, parallel, err)
	if previewErr != nil {
		return out, previewErr
	}
	details.Fact = preview.Fact
	if err != nil {
		if details.Error == nil {
			details.Error = p.CaptureError(err, p.StageAssessment)
		}
		noteBudgetFailure(r.Owner.ReportID, "evaluation", ctx, evaluationCtx, evaluationStarted, err)
		return out, nil
	}
	if parallel.Fact.Success() && (!received || outcome.Envelope.SchemaVersion != fv.FusionV2) {
		return out, ErrInvalid
	}
	if s.hybrid.RecordEvaluation != nil && parallel.Quality.Success() && parallel.Checklist != nil {
		if coverageErr := s.hybrid.RecordEvaluation(
			evaluationCtx, r.Owner, input, parallel, r.Identity.EvaluationCommandID,
		); coverageErr != nil {
			out.result.Err = coverageErr
			return out, coverageErr
		}
	}
	if received && outcome.Envelope.SchemaVersion == fv.FusionV2 {
		history, historyErr := stage55History(l)
		if historyErr != nil {
			return out, historyErr
		}
		remaining := time.Duration(0)
		if deadline, ok := evaluationCtx.Deadline(); ok {
			remaining = time.Until(deadline)
		}
		associationCtx, associationStage := perfdiag.Start(evaluationCtx, "association", "evaluation_sequential")
		plan, associationErr := (a.Matcher{Model: s.hybrid.AssociationModel, Budget: s.associationBudget()}).MatchV2(associationCtx,
			a.CurrentV2{Envelope: outcome.Envelope, Answer: input.Answer, TopicID: l.State.CurrentTopic},
			history, remaining)
		associationStatus, associationCode := "succeeded", ""
		if associationErr != nil {
			associationStatus = "failed"
			associationCode = perfdiag.ErrorCode(associationCtx, associationErr, "association_failed")
		}
		conclusions, unresolvedReasons := associationLogSummary(plan)
		targetErrorID, targetMatch := "", "not_applicable"
		targetCoverage, targetTransition, targetUnresolved := "not_applicable", "not_applicable", "not_applicable"
		if plan.Target != nil {
			targetErrorID = plan.Target.TargetErrorID
			targetMatch = plan.Target.MatchResult
			targetCoverage = plan.Target.Coverage
			targetTransition = plan.Target.StateTransition
			if plan.Target.UnresolvedReason == "" {
				targetUnresolved = "none"
			} else {
				targetUnresolved = plan.Target.UnresolvedReason
			}
		}
		associationStage.Finish(associationCtx, associationStatus, associationCode, map[string]any{
			"candidate_count":    plan.CandidateCount,
			"pair_count":         plan.PairCount,
			"generate_calls":     plan.GenerateCalls,
			"model_status":       plan.ModelStatus,
			"model_error_code":   plan.ModelErrorCode,
			"conclusions":        conclusions,
			"unresolved_reasons": unresolvedReasons,
			"target_error_id":    targetErrorID,
			"target_match":       targetMatch,
			"target_coverage":    targetCoverage,
			"target_transition":  targetTransition,
			"target_unresolved":  targetUnresolved,
		})
		if associationErr != nil {
			out.associationError = p.CaptureError(associationErr, p.StageWorkflow)
			noteBudgetFailure(r.Owner.ReportID, "evaluation", ctx, evaluationCtx, evaluationStarted, associationErr)
		} else {
			details.Association = &plan
			details.Calls.AssociationGenerate = plan.GenerateCalls
			out.observations = observationsV2(r, plan, preview, l.State.Questions[input.QuestionIndex].TargetErrorID)
		}
	} else if parallel.Fact.Status != feedback.Succeeded &&
		l.State.Questions[input.QuestionIndex].TargetErrorID != "" {
		out.observations.Corrections = []Observation{{
			EventID:       eventID(r, "stage55-verification-failed", 0),
			TargetErrorID: l.State.Questions[input.QuestionIndex].TargetErrorID,
			Question:      refs.Current, Kind: st.VerificationFailed, Reason: "verification_failed",
		}}
	}
	details.AssociationError = out.associationError

	request := strategy.Request{
		Input: input, Assessment: parallel, Budget: budget,
		FactRouting: out.result.FactRouting,
	}
	if parallel.Fact.Success() {
		for i, claim := range parallel.Fact.Value.Claims {
			eligible := containsIndex(out.observations.Discovery, i) || correctionFactIndex(out.observations, i)
			if claim.Verdict == ie.VerdictUnknown &&
				l.State.Questions[input.QuestionIndex].TargetErrorID == "" {
				eligible = true
			}
			if eligible {
				details.Eligible = append(details.Eligible, i)
			}
		}
	}
	routerCtx, routerStage := perfdiag.Start(evaluationCtx, "router", "evaluation_sequential")
	decision, err := strategy.RouteHybrid(routerCtx, request, details.Eligible)
	routerStatus, routerCode := "succeeded", ""
	if err != nil {
		routerStatus = "failed"
		routerCode = perfdiag.ErrorCode(routerCtx, err, "router_failed")
	}
	factIndex := -1
	if decision.FactIndex != nil {
		factIndex = *decision.FactIndex
	}
	routerStage.Finish(routerCtx, routerStatus, routerCode, map[string]any{
		"strategy":            string(decision.Strategy),
		"reason_code":         string(decision.ReasonCode),
		"degraded":            decision.Degraded,
		"fact_index":          factIndex,
		"follow_ups_used":     budget.FollowUpsUsed,
		"max_follow_ups":      budget.MaxFollowUps,
		"remaining_questions": budget.RemainingQuestions,
	})
	out.result.Decision, out.result.Err = decision, err
	if err != nil {
		noteBudgetFailure(r.Owner.ReportID, "evaluation", ctx, evaluationCtx, evaluationStarted, err)
		return out, nil
	}
	cancelEvaluation()
	preview.Decision = &p.DecisionDTO{
		BaseVersion: l.Snapshot.Version, Budget: budget, Decision: decision,
	}
	preview.SelectedFactIndex = decision.FactIndex
	var draft *Draft
	if decision.Status == strategy.Generate {
		draft = &Draft{
			QuestionIndex: input.QuestionIndex + 1,
			Strategy:      decision.Strategy, TopicID: l.State.CurrentTopic,
		}
		if decision.Strategy == strategy.NewTopic {
			draft.TopicID = r.NextTopicID
		}
	}
	_, _, blocked, err := eventsFor(r, l, preview, out.observations, out.associationError, draft)
	if err != nil {
		return out, err
	}
	if blocked != nil {
		out.blocked, out.result.Err = blocked, blocked
		return out, nil
	}
	if decision.Status == strategy.Stop {
		return out, nil
	}
	var focus *fv.VerificationContext
	if details.Association != nil {
		focus, err = a.BuildContextV2(
			a.CurrentV2{Envelope: outcome.Envelope, Answer: input.Answer, TopicID: l.State.CurrentTopic},
			*details.Association, decision)
		if err != nil {
			return out, err
		}
	}
	generationStarted := time.Now()
	generationCtx, cancelGeneration := context.WithTimeout(ctx, s.generationBudget())
	defer cancelGeneration()
	if s.hybrid.QuestionGeneratorV2 != nil {
		if generator, ok := s.hybrid.QuestionGeneratorV2.(QuestionGeneratorV2WithMetrics); ok {
			verified, generateErr := generator.GenerateVerifiedWithMetrics(
				generationCtx, request, decision, focus, details.Eligible)
			details.Calls.InterviewerGenerate = verified.InterviewerGenerate
			out.result.Err = generateErr
			noteBudgetFailure(r.Owner.ReportID, "generation", ctx, generationCtx, generationStarted, generateErr)
			if generateErr == nil {
				out.result.Question = &verified.Question
			}
			return out, nil
		}
		question, generateErr := s.hybrid.QuestionGeneratorV2.GenerateVerified(
			generationCtx, request, decision, focus, details.Eligible)
		if counter, ok := s.hybrid.QuestionGeneratorV2.(QuestionGeneratorCallCounter); ok {
			details.Calls.InterviewerGenerate = counter.GenerateCalls()
		}
		out.result.Err = generateErr
		noteBudgetFailure(r.Owner.ReportID, "generation", ctx, generationCtx, generationStarted, generateErr)
		if generateErr == nil {
			out.result.Question = &question
		}
		return out, nil
	}
	model := &fact.CountedModel{ToolCallingChatModel: s.hybrid.InterviewerModel}
	interviewer, err := interviewworkflow.NewPythonInterviewer(generationCtx, model)
	if err != nil {
		noteBudgetFailure(r.Owner.ReportID, "generation", ctx, generationCtx, generationStarted, err)
		return out, err
	}
	question, err := interviewer.GenerateHybrid(generationCtx, request, decision, focus, details.Eligible)
	details.Calls.InterviewerGenerate = int(model.Calls.Load())
	out.result.Err = err
	noteBudgetFailure(r.Owner.ReportID, "generation", ctx, generationCtx, generationStarted, err)
	if err == nil {
		out.result.Question = &question
	}
	return out, nil
}

func unconfirmedTopicV2() fv.TrustedTopicContext {
	return fv.TrustedTopicContext{
		SnapshotID: "owned-question/v1", SourceRef: "owned-question",
		Topic:   fv.TrustedText{Status: fv.Unconfirmed},
		Variant: fv.TrustedText{Status: fv.Unconfirmed},
		Version: fv.TrustedText{Status: fv.Unconfirmed},
		Prerequisites: fv.TrustedPrerequisites{
			Status: fv.Unconfirmed, Texts: []string{},
		},
	}
}

func factIndexMappingV2(e fact.VerificationEnvelopeV2) []string {
	out := make([]string, len(e.Claims))
	for i := range e.Claims {
		out[i] = e.Claims[i].AtomicClaim.ClaimID
	}
	return out
}

func factRoutingSignalsV2(e fact.VerificationEnvelopeV2) []strategy.FactRoutingSignal {
	if e.SchemaVersion != fv.FusionV2 || len(e.Claims) == 0 {
		return nil
	}
	out := make([]strategy.FactRoutingSignal, len(e.Claims))
	for i, claim := range e.Claims {
		out[i] = strategy.FactRoutingSignal{
			FinalizationStatus: string(claim.FinalizationStatus),
			DecisionBasis:      claim.DecisionBasis,
			ReasonCode:         claim.Reason,
		}
	}
	return out
}

func stage55Calls(qualityCalls int32, outcome FactV2Outcome) hv.CallsV2 {
	metrics := outcome.Metrics
	return hv.CallsV2{
		QualityGenerate:          int(qualityCalls),
		AtomicExtractionGenerate: outcome.AtomicExtractionGenerate,
		RuleCalls:                outcome.Stage53.ActualRuleAttempts,
		PublicSelectCalls:        outcome.Stage53.ActualPublicSelectAttempts,
		CodeSelectCalls:          outcome.Stage53.ActualCodeRAGAttempts,
		PublicEmbeddingCalls:     outcome.Stage53.PublicEmbeddingCalls,
		PublicSearchCalls:        outcome.Stage53.PublicMilvusSearchCalls,
		CodeEmbeddingCalls:       outcome.Stage53.CodeEmbeddingCalls,
		CodeSearchCalls:          outcome.Stage53.CodeMilvusSearchCalls,
		EvidenceGenerate:         metrics.ActualEvidenceGenerate,
		ReservedEvidenceBatch:    outcome.Stage53.ReservedEvidenceBatches,
		ReservedEvidenceLLM:      metrics.ReservedEvidenceLLMCalls,
		Execution:                metrics,
	}
}

func observationsV2(request Request, plan a.Plan, assessment repo.AssessmentPayload, target string) Observations {
	out := Observations{Corrections: []Observation{}, NewFactIndices: []int{}}
	if assessment.Fact.Status == feedback.Succeeded && assessment.Fact.Value != nil {
		out.Discovery = &DiscoverySelection{
			Allowed: plan.DiscoverFactIndices, Repeated: plan.RepeatedFactIndices,
			Deferred: plan.DeferredFactIndices,
		}
		out.NewFactIndices = append([]int(nil), plan.DiscoverFactIndices...)
	}
	if target == "" {
		return out
	}
	request.Identity.OperationID = assessment.AttemptID
	observation := Observation{
		EventID: eventID(request, "stage55-observation", 0), TargetErrorID: target,
		Question: assessment.Input.Current, Kind: st.Unconfirmed, Reason: "no_verified_association",
	}
	if assessment.Fact.Status != feedback.Succeeded {
		observation.Kind, observation.Reason = st.VerificationFailed, "verification_failed"
		out.Corrections = append(out.Corrections, observation)
		return out
	}
	for _, proposal := range plan.Proposals {
		if proposal.ErrorID != target {
			continue
		}
		if proposal.Status == "failed" {
			observation.NoFactReason = repo.AssociationFailed
		}
		switch proposal.Relation {
		case a.Same, a.Paraphrase:
			observation.Kind = st.StillIncorrect
		case a.Corrected:
			observation.Kind = st.Corrected
		case a.Partly:
			observation.Kind = st.PartlyCorrected
		default:
			continue
		}
		if proposal.Status == "confirmed" {
			index := proposal.FactIndex
			observation.FactIndex = &index
			observation.Reason = proposal.Reason
			break
		}
	}
	if observation.FactIndex == nil && assessment.Fact.Value != nil {
		for _, proposal := range plan.Proposals {
			if proposal.ErrorID == target && proposal.FactIndex >= 0 &&
				proposal.FactIndex < len(assessment.Fact.Value.Claims) &&
				assessment.Fact.Value.Claims[proposal.FactIndex].Verdict == ie.VerdictUnknown {
				index := proposal.FactIndex
				observation.FactIndex = &index
			}
		}
	}
	out.Corrections = append(out.Corrections, observation)
	return out
}

func stage55History(l repo.LoadedSession) (a.HistorySnapshot, error) {
	h := a.HistorySnapshot{
		Owner: l.Snapshot.Scope, Version: l.Snapshot.Version,
		TopicID:           l.State.CurrentTopic,
		PublishedTarget:   l.State.Questions[l.State.Published].TargetErrorID,
		PublishedStrategy: l.State.Questions[l.State.Published].Strategy,
		Errors:            []a.HistoryErrorSource{},
	}
	v2 := map[uint64]hv.BindingV2{}
	for _, binding := range l.V2Verifications {
		v2[binding.RunID] = binding
	}
	v1 := map[uint64]hv.Binding{}
	for _, binding := range l.Verifications {
		v1[binding.RunID] = binding
	}
	for _, binding := range l.Snapshot.ErrorSources {
		record, ok := l.State.Errors[binding.ErrorID]
		if !ok {
			return h, repo.ErrCorruptState
		}
		var run *p.AssessmentDTO
		for i := range l.Sources.Runs {
			if l.Sources.Runs[i].RunID == binding.Source.RunID {
				run = &l.Sources.Runs[i]
			}
		}
		if run == nil || run.Fact.Value == nil || binding.Source.FactIndex < 0 ||
			binding.Source.FactIndex >= len(run.Fact.Value.Claims) ||
			!reflect.DeepEqual(run.Fact.Value.Claims[binding.Source.FactIndex], record.Original) {
			return h, repo.ErrCorruptState
		}
		input, err := p.ResolveInput(l.Snapshot.Scope, run.Input, l.Sources)
		if err != nil {
			return h, repo.ErrCorruptState
		}
		pin, err := p.Pin(*run)
		if err != nil {
			return h, repo.ErrCorruptState
		}
		item := a.HistoryErrorSource{
			Record: record, Source: binding.Source, CanonicalRun: pin,
			Question: input.Question, Answer: input.Answer, TopicID: record.TopicID,
			EvidenceStatus: "legacy_unavailable",
		}
		if detail, ok := v2[run.RunID]; ok {
			item.EvidenceStatus, item.VerificationV2 = "independently_verified", &detail.Payload.Envelope
		} else if detail, ok := v1[run.RunID]; ok {
			item.EvidenceStatus, item.Verification = "independently_verified", detail.Payload.Result.Envelope
		}
		h.Errors = append(h.Errors, item)
	}
	return h, nil
}

func containsIndex(selection *DiscoverySelection, index int) bool {
	if selection == nil {
		return false
	}
	for _, value := range selection.Allowed {
		if value == index {
			return true
		}
	}
	return false
}

func correctionFactIndex(observations Observations, index int) bool {
	for _, observation := range observations.Corrections {
		if observation.FactIndex != nil && *observation.FactIndex == index {
			return true
		}
	}
	return false
}
