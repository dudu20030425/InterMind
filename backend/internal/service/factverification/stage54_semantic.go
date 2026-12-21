package factverification

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	verifier "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	fact "ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/structured"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type Stage54SemanticConfig struct {
	Model       model.ToolCallingChatModel
	TokenLimit  int
	CountTokens func(context.Context, []byte) (int, error)
}

type stage54Citation struct {
	CitationID   string
	EvidenceID   string
	ClaimID      string
	Domain       fv.EvidenceDomain
	Content      string
	GenerationID string
	DocumentID   string
	VersionID    string
	ChunkID      string
	SourceID     string
	ProjectID    uint64
	BuildID      string
	ManifestHash string
	FileID       uint64
	Path         string
	StartLine    int
	EndLine      int
	StartByte    int64
	EndByte      int64
	FileHash     string
	ContentHash  string
}

type stage54BatchProvisional struct {
	TaskID      string
	Batch       fact.JointBatchResultV2
	Semantic    []fact.ClaimSemanticResultV2
	Metrics     fact.Stage54ExecutionMetrics
	InputClaims []fv.JointClaimInputV2
}

type stage54EvidenceRunner struct {
	model           model.ToolCallingChatModel
	tokenLimit      int
	countTokens     func(context.Context, []byte) (int, error)
	usedInputBytes  int
	remainingTokens int
	metrics         fact.Stage54ExecutionMetrics
	published       map[string]stage54BatchProvisional
}

func newStage54EvidenceRunner(config Stage54SemanticConfig) (*stage54EvidenceRunner, error) {
	if config.Model == nil || config.TokenLimit < 0 || config.TokenLimit > 0 && config.CountTokens == nil {
		return nil, fact.ErrVerificationBinding
	}
	return &stage54EvidenceRunner{
		model: config.Model, tokenLimit: config.TokenLimit, countTokens: config.CountTokens,
		remainingTokens: config.TokenLimit, published: map[string]stage54BatchProvisional{},
		metrics: fact.Stage54ExecutionMetrics{TokenizerState: d.TokensUnknown, TokenLimit: config.TokenLimit},
	}, nil
}

func (r *stage54EvidenceRunner) Published(taskID string) (stage54BatchProvisional, bool) {
	value, exists := r.published[taskID]
	return value, exists
}

func (r *stage54EvidenceRunner) Metrics() fact.Stage54ExecutionMetrics {
	return r.metrics
}

func executeStage54Batch(
	ctx context.Context,
	ledger *fact.VerificationBudgetLedger,
	reservation fact.VerificationReservation,
	task fact.VerificationTask,
	config Stage53V2Config,
	plan fact.VerificationPlanV2,
	codePublications map[string]stage53CodePublication,
	metrics *Stage53Metrics,
	runner *stage54EvidenceRunner,
) (Stage53TaskResult, *Stage53EvidenceBatchInput) {
	result := Stage53TaskResult{TaskID: task.ID, BatchID: task.BatchID, Kind: task.Kind}
	var stage53Input *Stage53EvidenceBatchInput
	var provisional *stage54BatchProvisional
	started := time.Now()
	err := ledger.RunReserved(ctx, reservation.ID, task.ID, func(runCtx context.Context) error {
		input, buildErr := buildStage53BatchInput(runCtx, ledger, reservation, task, config, plan, codePublications)
		if buildErr != nil {
			return buildErr
		}
		stage53Input = &input
		request, _, sourceErr := ledger.V2Source(config.RequestID)
		if sourceErr != nil {
			return sourceErr
		}
		rechecks, rejectedClaims, recheckErr := recheckStage54Sources(
			runCtx, ledger, config, request, reservation, task, codePublications,
		)
		runner.metrics.SourceRechecks += rechecks
		if recheckErr != nil {
			return recheckErr
		}
		if len(rejectedClaims) > 0 {
			// Rebuild the model input after the pre-model source recheck so an
			// individually rejected evidence item never reaches the semantic agent.
			input, buildErr = buildStage53BatchInput(runCtx, ledger, reservation, task, config, plan, codePublications)
			if buildErr != nil {
				return buildErr
			}
			stage53Input = &input
		}
		candidate, citations, rawEvidence, filteredClaims, filteredEvidence, joinErr :=
			buildStage54JointInput(input, config.Answer, plan, request, fact.MaxRAGEvidenceBytes-runner.usedInputBytes)
		if joinErr != nil {
			return joinErr
		}
		inputBytes := 0
		if len(candidate.Claims) > 0 {
			payload, marshalErr := json.Marshal(candidate)
			if marshalErr != nil {
				return fact.ErrVerificationBinding
			}
			inputBytes = len(payload)
			messagePayload := []byte(verifier.JointEvidenceInstructionV2 + "\n" + string(payload))
			tokenCount := 0
			tokenState := d.TokensUnknown
			counter := &stage54CounterModel{
				ToolCallingChatModel: runner.model, runner: runner,
				tokenState: &tokenState, tokenCount: &tokenCount,
			}
			agent, agentErr := verifier.NewJointEvidenceAgentV2(runCtx, counter)
			if agentErr != nil {
				return agentErr
			}
			runner.usedInputBytes += inputBytes
			raw, runErr := structured.RunText(runCtx, agent, string(payload))
			if runErr != nil {
				provisional = &stage54BatchProvisional{
					TaskID: task.ID,
					Metrics: fact.Stage54ExecutionMetrics{
						ActualEvidenceGenerate: int(counter.generates.Load()),
						StreamCalls:            int(counter.streams.Load()),
						ToolCalls:              int(counter.tools.Load()),
						RawEvidenceCount:       rawEvidence,
						ModelEvidenceCount:     stage54EvidenceCount(candidate),
						JointInputJSONBytes:    inputBytes,
						MessageBytes:           len(messagePayload),
						FilteredClaims:         filteredClaims,
						FilteredEvidence:       filteredEvidence,
						TokenizerState:         tokenState,
						TokenCount:             tokenCount,
						TokenLimit:             runner.tokenLimit,
					},
				}
				return runErr
			}
			provisional = &stage54BatchProvisional{
				TaskID: task.ID,
				Metrics: fact.Stage54ExecutionMetrics{
					ActualEvidenceGenerate: int(counter.generates.Load()),
					StreamCalls:            int(counter.streams.Load()),
					ToolCalls:              int(counter.tools.Load()),
					RawEvidenceCount:       rawEvidence,
					ModelEvidenceCount:     stage54EvidenceCount(candidate),
					JointInputJSONBytes:    inputBytes,
					MessageBytes:           len(messagePayload),
					FilteredClaims:         filteredClaims,
					FilteredEvidence:       filteredEvidence,
					TokenizerState:         tokenState,
					TokenCount:             tokenCount,
					TokenLimit:             runner.tokenLimit,
				},
			}
			draft, invalidSemanticRows, decodeErr := verifier.DecodeJointSemanticV2Partial(raw)
			if decodeErr != nil {
				provisional = &stage54BatchProvisional{
					TaskID: task.ID,
					Metrics: fact.Stage54ExecutionMetrics{
						ActualEvidenceGenerate: int(counter.generates.Load()),
						StreamCalls:            int(counter.streams.Load()),
						ToolCalls:              int(counter.tools.Load()),
						RawEvidenceCount:       rawEvidence,
						ModelEvidenceCount:     stage54EvidenceCount(candidate),
						JointInputJSONBytes:    inputBytes,
						MessageBytes:           len(messagePayload),
						FilteredClaims:         filteredClaims,
						FilteredEvidence:       filteredEvidence,
						TokenizerState:         tokenState,
						TokenCount:             tokenCount,
						TokenLimit:             runner.tokenLimit,
					},
				}
				return decodeErr
			}
			if len(draft.Results) == 0 {
				provisional = &stage54BatchProvisional{
					TaskID: task.ID,
					Metrics: fact.Stage54ExecutionMetrics{
						ActualEvidenceGenerate: int(counter.generates.Load()),
						StreamCalls:            int(counter.streams.Load()),
						ToolCalls:              int(counter.tools.Load()),
						RawEvidenceCount:       rawEvidence,
						ModelEvidenceCount:     stage54EvidenceCount(candidate),
						JointInputJSONBytes:    inputBytes,
						MessageBytes:           len(messagePayload),
						FilteredClaims:         filteredClaims,
						FilteredEvidence:       filteredEvidence,
						TokenizerState:         tokenState,
						TokenCount:             tokenCount,
						TokenLimit:             runner.tokenLimit,
					},
				}
				return errors.New("joint semantic: all result rows invalid")
			}
			bound, rejectedClaims, invalidCitations, bindErr := bindStage54DraftPartial(draft, candidate, citations)
			if bindErr != nil {
				provisional = &stage54BatchProvisional{
					TaskID: task.ID,
					Metrics: fact.Stage54ExecutionMetrics{
						ActualEvidenceGenerate: int(counter.generates.Load()),
						StreamCalls:            int(counter.streams.Load()),
						ToolCalls:              int(counter.tools.Load()),
						RawEvidenceCount:       rawEvidence,
						ModelEvidenceCount:     stage54EvidenceCount(candidate),
						JointInputJSONBytes:    inputBytes,
						MessageBytes:           len(messagePayload),
						FilteredClaims:         filteredClaims,
						FilteredEvidence:       filteredEvidence,
						TokenizerState:         tokenState,
						TokenCount:             tokenCount,
						TokenLimit:             runner.tokenLimit,
						InvalidCitations:       invalidCitations,
					},
				}
				return bindErr
			}
			rejectedClaims += invalidSemanticRows
			rechecks, postRejectedClaims, recheckErr := recheckStage54Sources(
				runCtx, ledger, config, request, reservation, task, codePublications,
			)
			runner.metrics.SourceRechecks += rechecks
			if recheckErr != nil {
				return recheckErr
			}
			acceptedSemantic := bound
			acceptedInputClaims := candidate.Claims
			if len(postRejectedClaims) > 0 {
				acceptedSemantic = make([]fact.ClaimSemanticResultV2, 0, len(bound))
				for _, semantic := range bound {
					if !postRejectedClaims[semantic.ClaimID] {
						acceptedSemantic = append(acceptedSemantic, semantic)
					}
				}
				acceptedInputClaims = make([]fv.JointClaimInputV2, 0, len(candidate.Claims))
				for _, inputClaim := range candidate.Claims {
					if !postRejectedClaims[inputClaim.ClaimID] {
						acceptedInputClaims = append(acceptedInputClaims, inputClaim)
					}
				}
			}
			if counter.generates.Load() != 1 {
				return errors.New("joint semantic generation count")
			}
			batch := fact.JointBatchResultV2{
				Protocol: fv.JointSemanticProtocolV2, ReservationID: reservation.ID, TaskID: task.ID,
				BatchID: task.BatchID, ClaimIDs: slices.Clone(task.ClaimIDs), TaskIDs: slices.Clone(task.DependsOn),
				Input: candidate, InputBytes: inputBytes, MessageBytes: len(messagePayload),
				EvidenceCount: stage54EvidenceCount(candidate), FilteredClaims: filteredClaims, FilteredEvidence: filteredEvidence,
				Tokenizer: tokenState, TokenCount: tokenCount, TokenLimit: runner.tokenLimit,
				GenerateCalls: int(counter.generates.Load()), StreamCalls: int(counter.streams.Load()),
				ToolCalls: int(counter.tools.Load()), Results: acceptedSemantic,
				Gaps: stage54BatchGaps(input, filteredClaims, filteredEvidence), ExecutionTime: time.Since(started),
			}
			if len(postRejectedClaims) > 0 {
				batch.Gaps = append(batch.Gaps, "source_recheck_excluded")
				batch.Gaps = sortedUnique(batch.Gaps)
			}
			if rejectedClaims > 0 {
				batch.Gaps = append(batch.Gaps, "claim_semantic_result_rejected")
				batch.Gaps = sortedUnique(batch.Gaps)
			}
			provisionalMetrics := stage54BatchMetrics(batch, rawEvidence)
			provisionalMetrics.InvalidCitations = invalidCitations
			provisional = &stage54BatchProvisional{
				TaskID: task.ID, Batch: batch, Semantic: acceptedSemantic,
				InputClaims: acceptedInputClaims,
				Metrics:     provisionalMetrics,
			}
			return nil
		}
		batch := fact.JointBatchResultV2{
			Protocol: fv.JointSemanticProtocolV2, ReservationID: reservation.ID, TaskID: task.ID,
			BatchID: task.BatchID, ClaimIDs: slices.Clone(task.ClaimIDs), TaskIDs: slices.Clone(task.DependsOn),
			Input: candidate, FilteredClaims: filteredClaims, FilteredEvidence: filteredEvidence,
			Tokenizer: d.TokensUnknown, TokenLimit: runner.tokenLimit, Results: []fact.ClaimSemanticResultV2{},
			Gaps: stage54BatchGaps(input, filteredClaims, filteredEvidence), ExecutionTime: time.Since(started),
		}
		provisional = &stage54BatchProvisional{
			TaskID: task.ID, Batch: batch, Metrics: fact.Stage54ExecutionMetrics{TokenizerState: d.TokensUnknown,
				RawEvidenceCount: rawEvidence, FilteredClaims: filteredClaims,
				FilteredEvidence: filteredEvidence, TokenLimit: runner.tokenLimit},
		}
		return nil
	})
	if state, stateErr := ledger.Task(reservation.ID, task.ID); stateErr == nil {
		result.State = state.State
		countStage53State(metrics, state.State)
	}
	if err != nil {
		result.Error = stage53ErrorClass(ctx, err)
		if provisional != nil {
			mergeStage54Metrics(&runner.metrics, provisional.Metrics)
		}
		return result, stage53Input
	}
	if result.State != fact.VerificationSucceeded || provisional == nil {
		return result, stage53Input
	}
	runner.published[task.ID] = *provisional
	mergeStage54Metrics(&runner.metrics, provisional.Metrics)
	runner.metrics.BatchInputsPrepared++
	runner.metrics.ModelClaims += len(provisional.InputClaims)
	countStage54SemanticMetrics(&runner.metrics, provisional.Semantic)
	result.Published = true
	return result, stage53Input
}

func buildStage54JointInput(
	input Stage53EvidenceBatchInput,
	answer string,
	plan fact.VerificationPlanV2,
	request fact.VerificationRouteRequestV2,
	maxBytes int,
) (fv.JointEvidenceInputV2, map[string]stage54Citation, int, int, int, error) {
	claimsByID := map[string]fact.ClaimVerificationPlanV2{}
	for _, claim := range plan.Claims {
		claimsByID[claim.ClaimID] = claim
	}
	claims := []fv.JointClaimInputV2{}
	citations := map[string]stage54Citation{}
	rawEvidence := 0
	for _, batchClaim := range input.Claims {
		route := claimsByID[batchClaim.ClaimID]
		for _, signal := range batchClaim.Signals {
			rawEvidence += len(signal.Public) + len(signal.Private)
		}
		if stage54ClaimHasTerminalFailure(batchClaim) {
			continue
		}
		claimInput, claimErr := stage54ClaimInputFromBatch(answer, batchClaim, route, request)
		if claimErr != nil {
			return fv.JointEvidenceInputV2{}, nil, 0, 0, 0, claimErr
		}
		for _, signal := range batchClaim.Signals {
			if signal.Published && signal.Rule != nil && signal.Rule.Result != nil {
				claimInput.RuleSignals = append(claimInput.RuleSignals, fv.JointRuleInputV2{
					Rule:         signal.Rule.Rule,
					Relation:     fact.TrustedNumericBusinessRelationV2(*signal.Rule.Result, request.Context.Topic),
					Coverage:     signal.Rule.Result.Check.Input.Coverage.Coverage,
					ExpectedForm: signal.Rule.Result.ExpectedForm, Reason: signal.Rule.Result.ReasonCode,
				})
			}
			if !signal.Published {
				claimInput.Gaps = append(claimInput.Gaps, signal.Gaps...)
				continue
			}
			for _, item := range signal.Public {
				if item.ClaimID != batchClaim.ClaimID || item.Evidence.Chunk.Content == "" {
					return fv.JointEvidenceInputV2{}, nil, 0, 0, 0, fact.ErrVerificationBinding
				}
				if _, exists := citations[item.CitationID]; exists {
					continue
				}
				citations[item.CitationID] = stage54Citation{
					CitationID: item.CitationID, EvidenceID: item.CitationID,
					ClaimID: batchClaim.ClaimID, Domain: fv.EvidenceDomainPublic,
					Content: item.Evidence.Chunk.Content, GenerationID: item.Snapshot.GenerationID,
					DocumentID:  string(item.Evidence.Document.DocumentID),
					VersionID:   string(item.Evidence.Document.VersionID),
					ChunkID:     string(item.Evidence.Chunk.ChunkID),
					SourceID:    item.Evidence.Source.SourceID,
					StartByte:   item.Evidence.Chunk.Locator.StartByte,
					EndByte:     item.Evidence.Chunk.Locator.EndByte,
					ContentHash: string(item.Evidence.Chunk.ContentHash),
				}
				claimInput.Evidence = append(claimInput.Evidence, fv.JointEvidenceItem{
					CitationID: item.CitationID, EvidenceID: item.CitationID,
					Domain: fv.EvidenceDomainPublic, Content: item.Evidence.Chunk.Content,
					Roles: []string{"public_evidence"},
				})
			}
			for _, item := range signal.Private {
				id := "private_" + string(p.HashBytes([]byte(batchClaim.ClaimID+"\x00"+item.Evidence.EvidenceID)))
				if item.Evidence.Source == "" {
					return fv.JointEvidenceInputV2{}, nil, 0, 0, 0, fact.ErrVerificationBinding
				}
				if _, exists := citations[id]; exists {
					continue
				}
				roles := make([]string, 0, len(item.Roles))
				for _, role := range item.Roles {
					roles = append(roles, string(role))
				}
				citations[id] = stage54Citation{
					CitationID: id, EvidenceID: item.Evidence.EvidenceID,
					ClaimID: batchClaim.ClaimID, Domain: fv.EvidenceDomainPrivate,
					Content:      item.Evidence.Source,
					ProjectID:    request.PrivateProject.Project.ProjectID,
					BuildID:      request.PrivateProject.Project.SnapshotBuildID,
					ManifestHash: request.PrivateProject.Project.SnapshotManifestHash,
					FileID:       item.Evidence.Location.FileID, Path: item.Evidence.Location.Path,
					StartLine: item.Evidence.Location.StartLine, EndLine: item.Evidence.Location.EndLine,
					StartByte: int64(item.Evidence.Location.StartByte), EndByte: int64(item.Evidence.Location.EndByte),
					FileHash:    string(item.Evidence.Location.FileHash),
					ContentHash: string(item.Evidence.Location.ContentHash),
				}
				claimInput.Evidence = append(claimInput.Evidence, fv.JointEvidenceItem{
					CitationID: id, EvidenceID: item.Evidence.EvidenceID,
					Domain: fv.EvidenceDomainPrivate, Content: item.Evidence.Source, Roles: roles,
				})
			}
		}
		if len(claimInput.Evidence) == 0 {
			continue
		}
		claimInput.Gaps = sortedUnique(claimInput.Gaps)
		claims = append(claims, claimInput)
	}
	filteredClaims := len(input.Claims) - len(claims)
	joint := fv.JointEvidenceInputV2{Protocol: fv.JointSemanticProtocolV2, Claims: claims}
	filteredEvidence := 0
	for stage54InputBytes(joint) > maxBytes {
		removed := false
		for i := len(joint.Claims) - 1; i >= 0; i-- {
			for j := len(joint.Claims[i].Evidence) - 1; j >= 0; j-- {
				domain := joint.Claims[i].Evidence[j].Domain
				count := 0
				for _, evidence := range joint.Claims[i].Evidence {
					if evidence.Domain == domain {
						count++
					}
				}
				if count <= 1 {
					continue
				}
				joint.Claims[i].Evidence = append(joint.Claims[i].Evidence[:j], joint.Claims[i].Evidence[j+1:]...)
				joint.Claims[i].Gaps = append(joint.Claims[i].Gaps, "evidence_budget_filtered")
				joint.Claims[i].Gaps = sortedUnique(joint.Claims[i].Gaps)
				filteredEvidence++
				removed = true
				break
			}
			if removed {
				break
			}
		}
		if !removed {
			if len(joint.Claims) == 0 {
				break
			}
			joint.Claims = joint.Claims[:len(joint.Claims)-1]
			filteredClaims++
		}
	}
	if len(joint.Claims) == 0 {
		joint.Claims = []fv.JointClaimInputV2{}
	}
	finalCitations, citationErr := rebuildStage54Citations(joint, citations)
	if citationErr != nil {
		return fv.JointEvidenceInputV2{}, nil, 0, 0, 0, citationErr
	}
	return joint, finalCitations, rawEvidence, filteredClaims, filteredEvidence, nil
}

func stage54ClaimHasTerminalFailure(claim Stage53BatchClaimInput) bool {
	for _, signal := range claim.Signals {
		if signal.State == fact.VerificationFailed || signal.State == fact.VerificationCanceled {
			return true
		}
	}
	return false
}

// Citations become admissible only after all claim/evidence budget filtering.
// The map is rebuilt from the exact final model input, never from the larger
// pre-filter candidate set.
func rebuildStage54Citations(input fv.JointEvidenceInputV2, candidates map[string]stage54Citation) (map[string]stage54Citation, error) {
	out := map[string]stage54Citation{}
	for _, claim := range input.Claims {
		for _, evidence := range claim.Evidence {
			if evidence.CitationID == "" || evidence.EvidenceID == "" || evidence.Content == "" ||
				!slices.Contains(claim.RequiredDomains, evidence.Domain) {
				return nil, fact.ErrVerificationBinding
			}
			if _, exists := out[evidence.CitationID]; exists {
				return nil, fact.ErrVerificationBinding
			}
			candidate, exists := candidates[evidence.CitationID]
			if !exists || candidate.EvidenceID != evidence.EvidenceID ||
				candidate.Domain != evidence.Domain || candidate.Content != evidence.Content {
				return nil, fact.ErrVerificationBinding
			}
			candidate.CitationID = evidence.CitationID
			candidate.ClaimID = claim.ClaimID
			out[evidence.CitationID] = candidate
		}
	}
	return out, nil
}

func stage54ClaimInputFromBatch(
	answer string,
	batchClaim Stage53BatchClaimInput,
	route fact.ClaimVerificationPlanV2,
	request fact.VerificationRouteRequestV2,
) (fv.JointClaimInputV2, error) {
	var entry fv.ExtractionEntry
	found := false
	for _, candidate := range request.Extraction.Entries {
		if candidate.Claim.ClaimID == batchClaim.ClaimID {
			entry, found = candidate, true
			break
		}
	}
	if !found || route.ClaimID != batchClaim.ClaimID {
		return fv.JointClaimInputV2{}, fact.ErrVerificationBinding
	}
	quotes := make([]string, 0, len(entry.Claim.QuoteSpans))
	for _, span := range entry.Claim.QuoteSpans {
		quotes = append(quotes, answer[span.Start:span.End])
	}
	return fv.JointClaimInputV2{
		ClaimID: entry.Claim.ClaimID, ClaimText: entry.Claim.ClaimText, Quotes: quotes,
		Negation: entry.Claim.Negation, Conditions: entry.Claim.Conditions,
		VersionContext: entry.Claim.VersionContext, Quantifier: entry.Claim.Candidates.Quantifier,
		Formula: entry.Claim.Formula, Comparison: entry.Claim.Comparison,
		Candidates:      entry.Claim.Candidates,
		RequiredDomains: slices.Clone(batchClaim.RequiredDomains),
		RuleSignals:     []fv.JointRuleInputV2{}, Evidence: []fv.JointEvidenceItem{},
		Gaps: append([]string(nil), batchClaim.Gaps...),
	}, nil
}

func stage54InputBytes(input fv.JointEvidenceInputV2) int {
	data, _ := json.Marshal(input)
	return len(data)
}

func bindStage54Draft(
	draft fv.JointSemanticDraftV2,
	input fv.JointEvidenceInputV2,
	citations map[string]stage54Citation,
) ([]fact.ClaimSemanticResultV2, error) {
	out, rejected, _, err := bindStage54DraftPartial(draft, input, citations)
	if err != nil {
		return nil, err
	}
	if rejected != 0 {
		return nil, fact.ErrVerificationBinding
	}
	return out, nil
}

var errStage54InvalidCitation = errors.New("joint semantic citation invalid")

// bindStage54DraftPartial keeps response-level identity errors fatal while
// isolating a bad individual claim. A missing row or an invalid citation turns
// only that Claim into an insufficient Unknown placeholder; other independently
// valid Claims in the same response keep their verified semantic results.
func bindStage54DraftPartial(
	draft fv.JointSemanticDraftV2,
	input fv.JointEvidenceInputV2,
	citations map[string]stage54Citation,
) ([]fact.ClaimSemanticResultV2, int, int, error) {
	claims := map[string]fv.JointClaimInputV2{}
	order := make([]string, 0, len(input.Claims))
	for _, claim := range input.Claims {
		if claim.ClaimID == "" {
			return nil, 0, 0, fact.ErrVerificationBinding
		}
		if _, exists := claims[claim.ClaimID]; exists {
			return nil, 0, 0, fact.ErrVerificationBinding
		}
		claims[claim.ClaimID] = claim
		order = append(order, claim.ClaimID)
	}
	seen := map[string]bool{}
	rows := map[string]fv.JointClaimResultDraftV2{}
	for _, row := range draft.Results {
		if _, exists := claims[row.ClaimID]; !exists || seen[row.ClaimID] {
			return nil, 0, 0, fact.ErrVerificationBinding
		}
		seen[row.ClaimID] = true
		rows[row.ClaimID] = row
	}
	out := make([]fact.ClaimSemanticResultV2, 0, len(order))
	rejected, invalidCitations := 0, 0
	for _, claimID := range order {
		claim := claims[claimID]
		row, exists := rows[claimID]
		if !exists {
			rejected++
			out = append(out, stage54RejectedSemantic(claim, "semantic_result_missing"))
			continue
		}
		result, invalidCitation, err := bindStage54DraftRow(row, claim, citations)
		if err != nil {
			rejected++
			if invalidCitation {
				invalidCitations++
			}
			out = append(out, stage54RejectedSemantic(claim, "semantic_result_rejected"))
			continue
		}
		out = append(out, result)
	}
	return out, rejected, invalidCitations, nil
}

func bindStage54DraftRow(
	row fv.JointClaimResultDraftV2,
	claim fv.JointClaimInputV2,
	citations map[string]stage54Citation,
) (fact.ClaimSemanticResultV2, bool, error) {
	if len(row.DomainResults) > len(claim.RequiredDomains) {
		return fact.ClaimSemanticResultV2{}, false, fact.ErrVerificationBinding
	}
	if row.NecessaryPremise == "direct_clause" && !strings.Contains(claim.ClaimText, row.RefutedProposition) {
		return fact.ClaimSemanticResultV2{}, false, fact.ErrVerificationBinding
	}
	domainRows := map[fv.EvidenceDomain]fv.JointDomainResultDraftV2{}
	for _, domainRow := range row.DomainResults {
		if domainRows[domainRow.Domain].Domain != "" {
			return fact.ClaimSemanticResultV2{}, false, fact.ErrVerificationBinding
		}
		domainRows[domainRow.Domain] = domainRow
	}
	result := fact.ClaimSemanticResultV2{
		ClaimID: row.ClaimID, OverallRelation: row.OverallRelation,
		OverallReason: row.OverallReason, NecessaryPremise: row.NecessaryPremise == "direct_clause",
		RefutedProposition: row.RefutedProposition, NecessityBasis: row.NecessityBasis,
		CorrectionText: row.CorrectionText, CorrectionEvidenceRefs: slices.Clone(row.CorrectionRefs),
		CorrectionSupportStatus: row.CorrectionStatus, Unresolved: slices.Clone(row.Unresolved),
		DomainResults: []fact.DomainSemanticResultV2{},
	}
	for _, domain := range claim.RequiredDomains {
		domainRow, ok := domainRows[domain]
		if !ok {
			if domain == fv.EvidenceDomainPublic {
				for _, rule := range claim.RuleSignals {
					if rule.Coverage == fv.CoverageFull {
						result.DomainResults = append(result.DomainResults, fact.DomainSemanticResultV2{
							Domain: domain, Relation: rule.Relation, Coverage: fv.SemanticCoverageFull,
							Citations: []fact.BoundJointCitationV2{}, Reason: "trusted_rule", Source: "rule",
						})
						ok = true
						break
					}
				}
			}
			if !ok {
				return fact.ClaimSemanticResultV2{}, false, fact.ErrVerificationBinding
			}
			continue
		}
		bound := fact.DomainSemanticResultV2{
			Domain: domain, Relation: domainRow.Relation, Coverage: domainRow.Coverage,
			Reason: domainRow.Reason, Citations: []fact.BoundJointCitationV2{}, Source: "model",
		}
		for _, citation := range domainRow.Citations {
			candidate, exists := citations[citation.CitationID]
			if !exists || candidate.ClaimID != claim.ClaimID || candidate.Domain != domain ||
				!strings.Contains(candidate.Content, citation.Quote) {
				return fact.ClaimSemanticResultV2{}, true, errStage54InvalidCitation
			}
			bound.Citations = append(bound.Citations, fact.BoundJointCitationV2{
				CitationID: candidate.CitationID, EvidenceID: candidate.EvidenceID,
				ClaimID: candidate.ClaimID, Domain: candidate.Domain, Quote: citation.Quote,
				GenerationID: candidate.GenerationID, DocumentID: candidate.DocumentID,
				VersionID: candidate.VersionID, ChunkID: candidate.ChunkID, SourceID: candidate.SourceID,
				ProjectID: candidate.ProjectID, BuildID: candidate.BuildID, ManifestHash: candidate.ManifestHash,
				FileID: candidate.FileID, Path: candidate.Path, StartLine: candidate.StartLine,
				EndLine: candidate.EndLine, StartByte: candidate.StartByte, EndByte: candidate.EndByte,
				FileHash: candidate.FileHash, ContentHash: candidate.ContentHash,
			})
		}
		result.DomainResults = append(result.DomainResults, bound)
	}
	bindStage54Correction(&result, claim)
	return result, false, nil
}

func stage54RejectedSemantic(claim fv.JointClaimInputV2, reason string) fact.ClaimSemanticResultV2 {
	result := fact.ClaimSemanticResultV2{
		ClaimID: claim.ClaimID, OverallRelation: "insufficient", OverallReason: reason,
		NecessaryPremise: false, RefutedProposition: "", NecessityBasis: "",
		CorrectionText: "", CorrectionEvidenceRefs: []string{},
		CorrectionSupportStatus: fv.CorrectionSupportNotNeeded, Unresolved: []string{reason},
		DomainResults: []fact.DomainSemanticResultV2{},
	}
	for _, domain := range claim.RequiredDomains {
		result.DomainResults = append(result.DomainResults, fact.DomainSemanticResultV2{
			Domain: domain, Relation: "insufficient", Coverage: fv.SemanticCoverageNone,
			Citations: []fact.BoundJointCitationV2{}, Reason: reason, Source: "model",
		})
	}
	return result
}

// bindStage54Correction decouples fact refutation from correction wording.
// Model-declared correction status is only a candidate. The server accepts a
// correction solely when the draft itself contains a full refutation and every
// correction reference resolves to a bound citation in a full-refutes domain.
// A bad correction reference degrades only the correction; it does not erase an
// otherwise valid fact judgment.
func bindStage54Correction(result *fact.ClaimSemanticResultV2, claim fv.JointClaimInputV2) {
	if result == nil {
		return
	}
	candidateText := result.CorrectionText
	candidateRefs := slices.Clone(result.CorrectionEvidenceRefs)
	candidateStatus := result.CorrectionSupportStatus
	result.CorrectionText = ""
	result.CorrectionEvidenceRefs = []string{}
	if result.OverallRelation != "refutes" || len(claim.RequiredDomains) == 0 {
		result.CorrectionSupportStatus = fv.CorrectionSupportNotNeeded
		return
	}
	allowed := map[string]bool{}
	wholeRefuted := true
	for _, required := range claim.RequiredDomains {
		found := false
		for _, domain := range result.DomainResults {
			if domain.Domain != required {
				continue
			}
			found = true
			if domain.Relation != "refutes" || domain.Coverage != fv.SemanticCoverageFull ||
				len(domain.Citations) == 0 {
				wholeRefuted = false
				break
			}
			for _, citation := range domain.Citations {
				if citation.CitationID != "" {
					allowed[citation.CitationID] = true
				}
			}
		}
		if !found {
			wholeRefuted = false
		}
		if !wholeRefuted {
			break
		}
	}
	if !wholeRefuted {
		result.CorrectionSupportStatus = fv.CorrectionSupportUnavailable
		return
	}
	if candidateStatus != fv.CorrectionSupportSupported ||
		strings.TrimSpace(candidateText) == "" ||
		len(candidateText) > 2048 || len(candidateRefs) == 0 ||
		len(result.Unresolved) != 0 {
		result.CorrectionSupportStatus = fv.CorrectionSupportUnavailable
		return
	}
	seen := map[string]bool{}
	refs := make([]string, 0, len(candidateRefs))
	for _, ref := range candidateRefs {
		if ref == "" || seen[ref] || !allowed[ref] {
			result.CorrectionSupportStatus = fv.CorrectionSupportUnavailable
			return
		}
		seen[ref] = true
		refs = append(refs, ref)
	}
	result.CorrectionText = candidateText
	result.CorrectionEvidenceRefs = refs
	result.CorrectionSupportStatus = fv.CorrectionSupportSupported
}

func recheckStage54Sources(
	ctx context.Context,
	ledger *fact.VerificationBudgetLedger,
	config Stage53V2Config,
	request fact.VerificationRouteRequestV2,
	reservation fact.VerificationReservation,
	task fact.VerificationTask,
	codePublications map[string]stage53CodePublication,
) (int, map[string]bool, error) {
	tasksByID := map[string]fact.VerificationTask{}
	for _, candidate := range reservation.Tasks {
		tasksByID[candidate.ID] = candidate
	}
	publicTasks := []string{}
	codeTasks := []string{}
	for _, taskID := range task.DependsOn {
		candidate, ok := tasksByID[taskID]
		if !ok {
			return 0, nil, fact.ErrVerificationBinding
		}
		switch {
		case candidate.Kind == fact.VerificationSelectTask && candidate.Method == fv.MethodRAG:
			if state, stateErr := ledger.Task(reservation.ID, taskID); stateErr == nil && state.State == fact.VerificationSucceeded {
				publicTasks = append(publicTasks, taskID)
			}
		case candidate.Kind == fact.VerificationSelectTask && candidate.Method == fv.MethodCodeRAG:
			codeTasks = append(codeTasks, taskID)
		}
	}
	if public, ok := config.Public.(interface {
		RecheckPublishedEvidence(context.Context, string, []string) error
	}); ok {
		if len(publicTasks) > 0 {
			if err := public.RecheckPublishedEvidence(ctx, config.RequestID, publicTasks); err != nil {
				return 0, nil, err
			}
		}
	}
	rechecks := 0
	rejectedClaims := map[string]bool{}
	if code, ok := config.Code.(detailedCodeRAGPublicationRechecker); ok {
		routes, routeErr := fact.SelectVerificationRoutesV2(ctx, config.Answer, request)
		if routeErr != nil {
			return rechecks, rejectedClaims, routeErr
		}
		for _, taskID := range codeTasks {
			publication, exists := codePublications[taskID]
			if !exists || !publication.published {
				continue
			}
			codeRequest := CodeRAGVerificationRequest{
				Scope: config.Scope, QuestionText: config.QuestionText,
				ClaimID: publication.result.ClaimID, Answer: config.Answer,
				RouteRequest: request, Routes: routes, Budget: config.CodeBudget,
			}
			sanitized, _, rejectedIDs, recheckErr := code.RecheckCodeRAGPublicationDetailed(
				ctx, codeRequest, publication.result,
			)
			if recheckErr != nil {
				return rechecks, rejectedClaims, recheckErr
			}
			rechecks++
			if len(rejectedIDs) == 0 {
				continue
			}
			publication.result = sanitized
			codePublications[taskID] = publication
			rejectedClaims[sanitized.ClaimID] = true
			trace := newSourceRecheckTrace(codeRequest, sanitized, 0)
			emitSourceRecheckDiagnostic(sourceRecheckBaseDiagnostic(
				trace, "task_summary", "evidence_excluded",
			))
		}
	} else if code, ok := config.Code.(interface {
		RecheckCodeRAGPublication(context.Context, CodeRAGVerificationRequest, CodeRAGVerificationResult) (CodeRAGExecutionMetrics, error)
	}); ok {
		routes, routeErr := fact.SelectVerificationRoutesV2(ctx, config.Answer, request)
		if routeErr != nil {
			return rechecks, rejectedClaims, routeErr
		}
		for _, taskID := range codeTasks {
			publication, exists := codePublications[taskID]
			if !exists {
				continue
			}
			if !publication.published {
				continue
			}
			codeRequest := CodeRAGVerificationRequest{
				Scope: config.Scope, QuestionText: config.QuestionText,
				ClaimID: publication.result.ClaimID, Answer: config.Answer,
				RouteRequest: request, Routes: routes, Budget: config.CodeBudget,
			}
			if _, recheckErr := code.RecheckCodeRAGPublication(ctx, codeRequest, publication.result); recheckErr != nil {
				return rechecks, rejectedClaims, recheckErr
			}
			rechecks++
		}
	}
	return rechecks, rejectedClaims, nil
}

func stage54InputGaps(input Stage53EvidenceBatchInput) []string {
	gaps := append([]string(nil), input.Gaps...)
	for _, claim := range input.Claims {
		gaps = append(gaps, claim.Gaps...)
	}
	return sortedUnique(gaps)
}

func stage54BatchGaps(input Stage53EvidenceBatchInput, filteredClaims, filteredEvidence int) []string {
	gaps := stage54InputGaps(input)
	failedClaims := 0
	for _, claim := range input.Claims {
		if stage54ClaimHasTerminalFailure(claim) {
			failedClaims++
		}
	}
	if filteredClaims > failedClaims {
		gaps = append(gaps, "claim_budget_filtered")
	}
	if failedClaims > 0 {
		gaps = append(gaps, "claim_required_method_failed_filtered")
	}
	if filteredEvidence > 0 {
		gaps = append(gaps, "evidence_budget_filtered")
	}
	return sortedUnique(gaps)
}

func stage54BatchMetrics(batch fact.JointBatchResultV2, rawEvidence int) fact.Stage54ExecutionMetrics {
	return fact.Stage54ExecutionMetrics{
		ActualEvidenceGenerate: batch.GenerateCalls, StreamCalls: batch.StreamCalls, ToolCalls: batch.ToolCalls,
		RawEvidenceCount: rawEvidence, ModelEvidenceCount: stage54EvidenceCount(batch.Input),
		JointInputJSONBytes: batch.InputBytes, MessageBytes: batch.MessageBytes,
		FilteredClaims: batch.FilteredClaims, FilteredEvidence: batch.FilteredEvidence,
		TokenizerState: batch.Tokenizer, TokenCount: batch.TokenCount, TokenLimit: batch.TokenLimit,
		ExecutionTime: batch.ExecutionTime,
	}
}

func stage54EvidenceCount(input fv.JointEvidenceInputV2) int {
	count := 0
	for _, claim := range input.Claims {
		count += len(claim.Evidence)
	}
	return count
}

func mergeStage54Metrics(dst *fact.Stage54ExecutionMetrics, src fact.Stage54ExecutionMetrics) {
	dst.ActualEvidenceGenerate += src.ActualEvidenceGenerate
	dst.StreamCalls += src.StreamCalls
	dst.ToolCalls += src.ToolCalls
	dst.RawEvidenceCount += src.RawEvidenceCount
	dst.ModelEvidenceCount += src.ModelEvidenceCount
	dst.JointInputJSONBytes += src.JointInputJSONBytes
	dst.MessageBytes += src.MessageBytes
	dst.FilteredClaims += src.FilteredClaims
	dst.FilteredEvidence += src.FilteredEvidence
	dst.InvalidCitations += src.InvalidCitations
	if src.TokenizerState != "" {
		dst.TokenizerState = src.TokenizerState
	}
	dst.TokenCount += src.TokenCount
	if src.TokenLimit > dst.TokenLimit {
		dst.TokenLimit = src.TokenLimit
	}
	dst.ExecutionTime += src.ExecutionTime
}

func countStage54SemanticMetrics(metrics *fact.Stage54ExecutionMetrics, results []fact.ClaimSemanticResultV2) {
	for _, result := range results {
		for _, domain := range result.DomainResults {
			metrics.ValidCitations += len(domain.Citations)
			switch domain.Relation {
			case "supports":
				metrics.SupportResults++
			case "refutes":
				metrics.RefuteResults++
			case "conflict":
				metrics.ConflictResults++
			default:
				metrics.InsufficientResults++
			}
		}
	}
}

type stage54CounterModel struct {
	model.ToolCallingChatModel
	attempted  atomic.Int32
	generates  atomic.Int32
	streams    atomic.Int32
	tools      atomic.Int32
	runner     *stage54EvidenceRunner
	tokenState *d.TokenState
	tokenCount *int
}

func (m *stage54CounterModel) Generate(ctx context.Context, messages []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	if m.attempted.Add(1) > 1 {
		return nil, errors.New("joint semantic: duplicate generation")
	}
	if m.runner != nil && m.runner.tokenLimit > 0 {
		parts := make([]string, 0, len(messages))
		for _, message := range messages {
			if message != nil {
				parts = append(parts, message.Content)
			}
		}
		count, err := m.runner.countTokens(ctx, []byte(strings.Join(parts, "\n")))
		if err != nil || count <= 0 {
			return nil, errors.New("joint semantic token budget uncertified")
		}
		if count > m.runner.remainingTokens {
			if m.tokenState != nil {
				*m.tokenState = d.TokensRestricted
			}
			if m.tokenCount != nil {
				*m.tokenCount = count
			}
			return nil, errors.New("joint semantic token budget exceeded")
		}
		m.runner.remainingTokens -= count
		if m.tokenState != nil {
			*m.tokenState = d.TokensCounted
		}
		if m.tokenCount != nil {
			*m.tokenCount = count
		}
	}
	m.generates.Add(1)
	return m.ToolCallingChatModel.Generate(ctx, messages, opts...)
}

func (m *stage54CounterModel) Stream(ctx context.Context, messages []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	m.streams.Add(1)
	return m.ToolCallingChatModel.Stream(ctx, messages, opts...)
}

func (m *stage54CounterModel) WithTools(tools []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	m.tools.Add(1)
	return m.ToolCallingChatModel.WithTools(tools)
}
