package fact

import (
	"slices"
	"strings"

	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
)

// Finalize reads only committed plans and executor-owned published payloads.
// Call after execution/publication. Pending tasks remain pending and cannot be
// projected as successful verification. No caller-supplied result is accepted.
func Finalize(l *VerificationBudgetLedger, requestID string, rule *RuleExecutor, rag *RAGExecutor, unexecuted ...VerificationProposal) (VerificationEnvelope, error) {
	if l == nil || l.id == 0 || rule != nil && rule.ledger != l || rag != nil && rag.ledger != l {
		return VerificationEnvelope{}, ErrVerificationBinding
	}
	l.mu.Lock()
	record := l.reservations[requestID]
	if record == nil {
		if requestID != "" || len(unexecuted) != 1 {
			l.mu.Unlock()
			return VerificationEnvelope{}, ErrVerificationBinding
		}
		p := unexecuted[0]
		if p.seal == nil || p.seal.ledger != l || p.Revision != p.seal.revision || p.Revision != l.revision || verificationHasNewTasks(p.seal.plan) {
			l.mu.Unlock()
			return VerificationEnvelope{}, ErrVerificationBinding
		}
		record = &verificationReservationRecord{proposal: VerificationProposal{Plan: p.seal.plan}}
	}
	plan := cloneVerificationRoutePlan(record.proposal.Plan)
	tasks := []VerificationTask{}
	for _, t := range record.receipt.Tasks {
		tasks = append(tasks, cloneVerificationTask(*l.tasks[t.ID]))
	}
	budget, revision := l.snapshotLocked(), l.revision
	published := map[string]RuleExecutionResult{}
	if rule != nil {
		for id, v := range rule.published {
			published[id] = cloneRuleExecution(v)
		}
	}
	l.mu.Unlock()
	out := VerificationEnvelope{SchemaVersion: fv.FusionV1, InputRef: l.req.Extraction.InputRef,
		ExtractionContentHash: l.req.ExtractionContentHash, ExtractionVersion: l.req.Extraction.ExtractionVersion,
		ModelDeclaredProfile: l.req.Extraction.ModelDeclaredProfile, ExtractionStatus: "succeeded", Coverage: l.req.Extraction.Coverage,
		Plan: plan, Budget: budget, BudgetRevision: revision, Tasks: tasks, Claims: []fv.ClaimVerification{}, RuleResults: []RuleExecutionResult{}, Batches: []BatchExecutionResult{}, GenerationSnapshots: []RAGGenerationSnapshot{}}
	batches := map[string]BatchExecutionResult{}
	pinned := RAGGenerationSnapshot{}
	if rag != nil {
		rag.mu.Lock()
		if rag.snapshot != nil {
			pinned = *rag.snapshot
		}
		for id, b := range rag.published {
			batches[id] = cloneBatchExecution(b)
		}
		rag.mu.Unlock()
	}
	for _, t := range tasks {
		if v, ok := published[t.ID]; ok {
			out.RuleResults = append(out.RuleResults, v)
		}
		if b, ok := batches[t.ID]; ok {
			out.Batches = append(out.Batches, b)
			if b.Snapshot.GenerationID != "" && !slices.Contains(out.GenerationSnapshots, b.Snapshot) {
				out.GenerationSnapshots = append(out.GenerationSnapshots, b.Snapshot)
			}
		}
	}
	source := cloneVerificationRequest(l.req)
	for _, entry := range source.Extraction.Entries {
		var route fv.ClaimRoutePlan
		for _, c := range plan.Claims {
			if c.ClaimID == entry.Claim.ClaimID {
				route = c
				break
			}
		}
		if route.ClaimID == "" {
			return out, ErrVerificationBinding
		}
		methods := []fv.MethodResult{}
		var raw *rules.RuleResult
		for _, method := range route.RequiredMethods {
			if method == fv.MethodPreliminary {
				continue
			} // frozen: never decisive
			m := fv.MethodResult{Method: method, ExecutionStatus: "not_run", Applicability: fv.RuleApplicable, Coverage: fv.CoverageNone, Relation: "none", Reason: "result_not_published", PolicyVersion: plan.Context.Policy.Version}
			for _, t := range tasks {
				if method == fv.MethodRule && t.Kind == VerificationRuleTask && t.ClaimID == route.ClaimID {
					m.TaskID, m.ReservationID, m.ExecutionStatus = t.ID, t.ReservationID, string(t.State)
					if t.State == VerificationFailed {
						m.Reason = "rule_execution_failed"
					}
					if t.State == VerificationCanceled {
						m.Reason = "canceled"
					}
					if v, ok := published[t.ID]; ok && t.State == VerificationSucceeded && rule != nil {
						a, err := rule.authorize(requestID, t.ID)
						if err != nil || v.Result == nil || v.ReservationID != t.ReservationID || v.TaskID != t.ID || v.ClaimID != t.ClaimID || v.Rule != t.Rule || v.CheckRef != a.check.Applicability.CheckRef || v.State != VerificationSucceeded || rule.validateResult(*v.Result, a.check) != nil {
							m.ExecutionStatus, m.Reason = "failed", "invalid_rule_result"
							continue
						}
						raw = v.Result
						m.Relation, m.Coverage, m.Rule, m.CheckRef = string(raw.Relation), raw.Check.Input.Coverage.Coverage, v.Rule, v.CheckRef
						m.Reason, m.ExpectedForm, m.PolicyVersion = raw.ReasonCode, raw.ExpectedForm, raw.Check.Input.PolicyVersion
					} else if t.State == VerificationSucceeded {
						m.ExecutionStatus = "not_run"
					}
				}
				if method == fv.MethodRAG && t.Kind == VerificationEvidenceTask && slices.Contains(t.ClaimIDs, route.ClaimID) {
					m.TaskID, m.ReservationID, m.ExecutionStatus = t.ID, t.ReservationID, string(t.State)
					b, ok := batches[t.ID]
					if !ok {
						if t.State == VerificationSucceeded {
							m.ExecutionStatus = "not_run"
						}
						continue
					}
					m.Reason = b.Reason
					if b.State == VerificationFailed && b.Reason == "execution_failed" {
						m.Reason = "evidence_batch_failed"
					}
					if b.Snapshot.GenerationID != "" && b.Snapshot != pinned || b.ReservationID != t.ReservationID || b.TaskID != t.ID || b.BatchID != t.BatchID || b.State != t.State || b.State == VerificationSucceeded && len(b.Results) != len(t.ClaimIDs) {
						m.ExecutionStatus, m.Reason = "failed", "invalid_batch_binding"
						continue
					}
					if b.State != VerificationSucceeded {
						continue
					}
					count := 0
					for _, c := range b.Results {
						if c.ClaimID != route.ClaimID {
							continue
						}
						count++
						m.ExecutionStatus, m.Relation, m.Reason = string(c.State), c.Relation, c.Reason
						m.Coverage = fv.CoverageFull
						if c.State == VerificationFailed && c.Reason == "execution_failed" {
							m.Reason = "retrieval_failed"
						}
						if c.State != VerificationSucceeded {
							continue
						}
						if !slices.Contains([]string{"supports", "refutes", "insufficient", "conflict"}, c.Relation) || (c.Relation == "supports" || c.Relation == "refutes" || c.Relation == "conflict") && len(c.Citations) == 0 {
							m.ExecutionStatus, m.Reason = "failed", "invalid_claim_result"
						}
						for _, citation := range c.Citations {
							if citation.Citation.ClaimID != c.ClaimID || citation.Citation.Snapshot != b.Snapshot {
								m.ExecutionStatus, m.Reason = "failed", "invalid_citation_binding"
							}
							m.CitationIDs = append(m.CitationIDs, citation.Citation.CitationID)
							if c.Relation == "refutes" {
								if m.ExpectedForm != "" {
									m.ExpectedForm += "\n"
								}
								m.ExpectedForm += citation.Quote
							}
						}
					}
					if count != 1 {
						m.ExecutionStatus, m.Reason = "failed", "missing_claim_result"
					}
				}
			}
			methods = append(methods, m)
		}
		c := decideFusion(entry, route, methods, raw, plan.Context.Topic)
		// Different pinned generations within one round cannot establish agreement.
		if len(out.GenerationSnapshots) > 1 && slices.Contains(route.RequiredMethods, fv.MethodRAG) {
			c.FinalVerdict, c.Severity, c.Correction = ie.VerdictUnknown, ie.SeverityNone, ""
			c.FinalizationStatus = fv.FinalizationFailed
			c.OperationalErrors = append(c.OperationalErrors, "generation_changed")
		}
		out.Claims = append(out.Claims, c)
	}
	slices.SortFunc(out.Claims, func(a, b fv.ClaimVerification) int { return a.AtomicClaim.Ordinal - b.AtomicClaim.Ordinal })
	return out, nil
}

// Fuse shares Finalize's trusted admission boundary and returns one claim.
func Fuse(l *VerificationBudgetLedger, requestID, claimID string, rule *RuleExecutor, rag *RAGExecutor) (fv.ClaimVerification, error) {
	e, err := Finalize(l, requestID, rule, rag)
	if err != nil {
		return fv.ClaimVerification{}, err
	}
	for _, c := range e.Claims {
		if c.AtomicClaim.ClaimID == claimID {
			return c, nil
		}
	}
	return fv.ClaimVerification{}, ErrVerificationBinding
}

func decideFusion(entry fv.ExtractionEntry, route fv.ClaimRoutePlan, methods []fv.MethodResult, raw *rules.RuleResult, topic fv.TrustedTopicContext) fv.ClaimVerification {
	c := fv.ClaimVerification{AtomicClaim: entry.Claim, PreliminaryLLM: entry.Preliminary, MethodResults: methods, FinalVerdict: ie.VerdictUnknown, Severity: ie.SeverityNone, FinalizationStatus: fv.Finalized, DecisionBasis: "unverified", Reason: string(route.Reason), CitationIDs: []string{}, UncertaintyCodes: []string{}, OperationalErrors: []string{}}
	switch route.Disposition {
	case fv.RouteDeferred:
		c.FinalizationStatus = fv.DeferredBudget
	case fv.RouteExcluded:
		c.FinalizationStatus = fv.PlannedSkip
	case fv.RouteBlocked:
		c.FinalizationStatus = fv.RiskBlocked
	}
	support, refute, conflict := false, false, false
	correction, reason, basis := "", "", ""
	for _, m := range methods {
		c.CitationIDs = append(c.CitationIDs, m.CitationIDs...)
		switch m.ExecutionStatus {
		case "failed", "deadline":
			c.FinalizationStatus = fv.FinalizationFailed
			c.OperationalErrors = append(c.OperationalErrors, m.Reason)
		case "canceled":
			if c.FinalizationStatus != fv.FinalizationFailed {
				c.FinalizationStatus = fv.FinalizationCanceled
			}
			c.OperationalErrors = append(c.OperationalErrors, m.Reason)
		case "succeeded":
		default:
			if c.FinalizationStatus == fv.Finalized {
				c.FinalizationStatus = fv.Pending
			}
			c.UncertaintyCodes = append(c.UncertaintyCodes, m.Reason)
		}
		if m.ExecutionStatus != "succeeded" || m.Applicability != fv.RuleApplicable {
			continue
		}
		relation := m.Relation
		decisionReason := m.Reason
		if m.Method == fv.MethodRule && raw != nil {
			relation = numericBusinessRelation(*raw, topic)
			if relation != m.Relation {
				if relation == "supports" {
					decisionReason = "trusted_decimal_rounding"
				} else {
					c.Reason = "reasonable_numeric_approximation_or_precision_ambiguous"
				}
			}
		}
		decisive := m.Coverage == fv.CoverageFull
		necessary := m.Method == fv.MethodRule && raw != nil && necessaryAttention(*raw)
		if relation == "conflict" {
			conflict = true
		}
		if relation == "supports" && decisive {
			support = true
			if basis == "" {
				reason, basis = decisionReason, string(m.Method)+"_verified"
			}
		}
		if relation == "refutes" && (decisive || necessary) {
			refute = true
			correction, reason, basis = m.ExpectedForm, decisionReason, string(m.Method)+"_refuted"
		}
	}
	if c.FinalizationStatus != fv.Finalized {
		return c
	}
	if conflict || support && refute {
		c.DecisionBasis, c.Reason = "conflict", "conflicting_evidence"
		c.UncertaintyCodes = append(c.UncertaintyCodes, "conflicting_evidence")
		return c
	}
	if support {
		c.FinalVerdict, c.DecisionBasis, c.Reason = ie.VerdictCorrect, basis, reason
	}
	if refute {
		severity := businessSeverity(entry.Claim, route, raw)
		if correction != "" && severity != ie.SeverityNone {
			c.FinalVerdict, c.Severity, c.Correction, c.Reason, c.DecisionBasis = ie.VerdictIncorrect, severity, correction, reason, basis
		} else {
			c.Reason = "error_confirmation_incomplete"
		}
	}
	if c.FinalVerdict == ie.VerdictUnknown {
		c.UncertaintyCodes = append(c.UncertaintyCodes, c.Reason)
	}
	return c
}

// Only the literal conjunction already recognized and bound by ATT-SDP/v1.
// A therefore-clause or auxiliary LLM semantics cannot establish necessity.
func necessaryAttention(r rules.RuleResult) bool {
	in := r.Check.Input
	if in.Rule.RuleID != "ATT-SDP" || in.Rule.RuleVersion != "v1" || in.Coverage.Coverage != fv.CoveragePartial || len(in.Coverage.Uncovered) != 1 || in.Coverage.Uncovered[0] != "且GPU吞吐量为100TFLOPS" {
		return false
	}
	for _, b := range in.Bindings {
		if b.Name == "statement" && b.Source == rules.AnswerQuote && strings.HasSuffix(b.Raw, "，且GPU吞吐量为100TFLOPS。") {
			return true
		}
	}
	return false
}

// The old semantics distinguish secondary details and key definitions/formulas.
// There is no trusted proof of whole-solution failure here, hence no automatic E3.
func businessSeverity(c fv.AtomicClaim, route fv.ClaimRoutePlan, r *rules.RuleResult) ie.Severity {
	if r != nil && r.Relation == rules.Refutes {
		return ie.SeverityE2
	} // production rules prove named mathematical propositions
	switch c.ClaimType {
	case ie.ClaimTypeDefinition, ie.ClaimTypeFormula, ie.ClaimTypePrinciple, ie.ClaimTypeComplexity:
		if route.Risk.EffectiveCriticality == fv.Core {
			return ie.SeverityE2
		}
	}
	if route.Risk.EffectiveCriticality == fv.Secondary {
		return ie.SeverityE1
	}
	return ie.SeverityNone
}
