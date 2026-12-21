package fact

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	d "ai-eino-interview-agent/internal/domain/coderag"
)

type VerificationEnvelopeV2 struct {
	SchemaVersion          string
	InputRef               fv.InputRef
	ExtractionContentHash  string
	RequirementContentHash string
	Request                VerificationRouteRequestV2
	Requirements           fv.VerificationRequirementEnvelope
	Plan                   VerificationPlanV2
	Budget                 VerificationBudgetV2
	BudgetRevision         uint64
	Reservation            VerificationReservation
	Tasks                  []VerificationTask
	Claims                 []ClaimVerificationV2
	BatchResults           []JointBatchResultV2
	Metrics                Stage54ExecutionMetrics
}

type ClaimVerificationV2 struct {
	AtomicClaim        fv.AtomicClaim
	PreliminaryLLM     fv.PreliminaryLLM
	RequiredDomains    []fv.EvidenceDomain
	MethodResults      []MethodVerificationResultV2
	Semantic           *ClaimSemanticResultV2
	FinalVerdict       ie.Verdict
	FinalizationStatus fv.FinalizationStatus
	DecisionBasis      string
	Severity           ie.Severity
	Reason             string
	Correction         string
	// CorrectionSupportStatus is the server-validated boundary between a
	// refuted claim and its optional standard answer. Only "supported" may carry
	// Correction text; "unavailable" keeps Correction empty while preserving
	// the refutation needed by the unchanged CORRECTIVE route.
	CorrectionSupportStatus fv.CorrectionSupportStatus
	CorrectionEvidenceRefs  []string
	CitationIDs             []string
	UncertaintyCodes        []string
	OperationalErrors       []string
}

type MethodVerificationResultV2 struct {
	Method            fv.VerificationMethod
	Domain            fv.EvidenceDomain
	ReservationID     string
	TaskID            string
	ExecutionStatus   string
	Relation          string
	Coverage          fv.SemanticCoverageV2
	Reason            string
	ExpectedForm      string
	SemanticSignature string
	Form              string
	Bindings          []rules.InputBinding
	CitationIDs       []string
}

type ClaimSemanticResultV2 struct {
	ClaimID                 string
	DomainResults           []DomainSemanticResultV2
	OverallRelation         string
	OverallReason           string
	NecessaryPremise        bool
	RefutedProposition      string
	NecessityBasis          string
	CorrectionText          string
	CorrectionEvidenceRefs  []string
	CorrectionSupportStatus fv.CorrectionSupportStatus
	Unresolved              []string
}

type DomainSemanticResultV2 struct {
	Domain    fv.EvidenceDomain
	Relation  string
	Coverage  fv.SemanticCoverageV2
	Citations []BoundJointCitationV2
	Reason    string
	Source    string
}

type BoundJointCitationV2 struct {
	CitationID   string
	EvidenceID   string
	ClaimID      string
	Domain       fv.EvidenceDomain
	Quote        string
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

type JointBatchResultV2 struct {
	Protocol         string
	ReservationID    string
	TaskID           string
	BatchID          string
	ClaimIDs         []string
	TaskIDs          []string
	Input            fv.JointEvidenceInputV2
	InputBytes       int
	MessageBytes     int
	EvidenceCount    int
	FilteredClaims   int
	FilteredEvidence int
	Tokenizer        d.TokenState
	TokenCount       int
	TokenLimit       int
	GenerateCalls    int
	StreamCalls      int
	ToolCalls        int
	Results          []ClaimSemanticResultV2
	Gaps             []string
	ExecutionTime    time.Duration
}

type Stage54ExecutionMetrics struct {
	ReservedEvidenceLLMCalls int
	ActualEvidenceGenerate   int
	StreamCalls              int
	ToolCalls                int
	BatchInputsPrepared      int
	ModelClaims              int
	RawEvidenceCount         int
	ModelEvidenceCount       int
	JointInputJSONBytes      int
	MessageBytes             int
	SourceRechecks           int
	FilteredClaims           int
	FilteredEvidence         int
	TokenizerState           d.TokenState
	TokenCount               int
	TokenLimit               int
	ValidCitations           int
	InvalidCitations         int
	SupportResults           int
	RefuteResults            int
	InsufficientResults      int
	ConflictResults          int
	CorrectClaims            int
	IncorrectClaims          int
	UnknownClaims            int
	FinalizationCounts       []string
	SeverityCounts           []string
	ExecutionTime            time.Duration
}

const CorrectionUnavailableFollowup = "现有合法源码证据已充分反驳该主张，但尚不足以形成经证据支持的标准答案；请仅依据已确认的源码证据重新核对结论与适用边界。"

func legacyCorrectionV2(claim ClaimVerificationV2) string {
	if claim.FinalVerdict == ie.VerdictIncorrect {
		switch claim.CorrectionSupportStatus {
		case fv.CorrectionSupportSupported:
			return claim.Correction
		case fv.CorrectionSupportUnavailable:
			return CorrectionUnavailableFollowup
		}
	}
	return claim.Correction
}

// TrustedNumericBusinessRelationV2 exposes the existing numeric rule helper to
// the upper-layer Fusion V2 without duplicating its precision semantics.
func TrustedNumericBusinessRelationV2(result rules.RuleResult, topic fv.TrustedTopicContext) string {
	return numericBusinessRelation(result, topic)
}

func (e VerificationEnvelopeV2) Validate(answer string) error {
	if e.SchemaVersion != fv.FusionV2 {
		return fmt.Errorf("fusion v2: schema")
	}
	if e.Request.SchemaVersion != VerificationRouteRequestSchemaV2 {
		return fmt.Errorf("fusion v2: request schema")
	}
	if e.Request.Extraction.InputRef != e.InputRef ||
		e.Request.Requirements.ExtractionContentHash != e.ExtractionContentHash ||
		e.Request.Requirements.ContentHash != e.RequirementContentHash {
		return fmt.Errorf("fusion v2: request binding")
	}
	if e.Plan.InputRef != e.InputRef ||
		e.Plan.ExtractionContentHash != e.ExtractionContentHash ||
		e.Plan.RequirementContentHash != e.RequirementContentHash {
		return fmt.Errorf("fusion v2: plan binding")
	}
	if e.Reservation.ID == "" && e.Reservation.Revision == 0 && len(e.Tasks) == 0 && len(e.BatchResults) == 0 {
		// Legitimate sealed zero-task finalization owns no fabricated reservation.
	} else if e.Reservation.Revision == 0 || e.Reservation.InputRef != e.InputRef ||
		e.Reservation.ExtractionContentHash != e.ExtractionContentHash ||
		e.Reservation.RequirementContentHash != e.RequirementContentHash ||
		e.Reservation.PolicyVersion != e.Request.Context.Policy.Version {
		return fmt.Errorf("fusion v2: reservation binding")
	}
	if err := e.Request.Validate(answer); err != nil {
		return fmt.Errorf("fusion v2 request: %w", err)
	}
	if err := e.Requirements.Validate(answer, e.Request.Extraction); err != nil {
		return fmt.Errorf("fusion v2 requirements: %w", err)
	}
	if err := e.Plan.ValidateBinding(answer, e.Request); err != nil {
		return fmt.Errorf("fusion v2 plan: %w", err)
	}
	if err := e.Budget.Validate(e.Request.Context.Policy); err != nil {
		return fmt.Errorf("fusion v2 budget: %w", err)
	}
	if e.Claims == nil || len(e.Claims) != len(e.Request.Extraction.Entries) {
		return fmt.Errorf("fusion v2 claims count")
	}
	planClaims := make(map[string]ClaimVerificationPlanV2, len(e.Plan.Claims))
	for _, claim := range e.Plan.Claims {
		if claim.ClaimID == "" {
			return fmt.Errorf("fusion v2: invalid plan claim")
		}
		if _, exists := planClaims[claim.ClaimID]; exists {
			return fmt.Errorf("fusion v2: duplicate plan claim")
		}
		planClaims[claim.ClaimID] = claim
	}
	for i, claim := range e.Claims {
		entry := e.Request.Extraction.Entries[i]
		planned, plannedOK := planClaims[claim.AtomicClaim.ClaimID]
		atomicEqual := reflect.DeepEqual(claim.AtomicClaim, entry.Claim)
		preliminaryEqual := claim.PreliminaryLLM == entry.Preliminary
		if !atomicEqual || !preliminaryEqual || !plannedOK || claim.AtomicClaim.Ordinal != i ||
			!slices.Equal(claim.RequiredDomains, planned.RequiredDomains) ||
			claim.RequiredDomains == nil || claim.MethodResults == nil || claim.CitationIDs == nil ||
			claim.UncertaintyCodes == nil || claim.OperationalErrors == nil {
			return fmt.Errorf("fusion v2 claims[%d]: source binding claim=%s entry=%s ordinal=%d/%d atomic=%t preliminary=%t domains=%t methods=%t citations=%t uncertainty=%t errors=%t",
				i, claim.AtomicClaim.ClaimID, entry.Claim.ClaimID, claim.AtomicClaim.Ordinal, i,
				atomicEqual, preliminaryEqual, claim.RequiredDomains != nil, claim.MethodResults != nil,
				claim.CitationIDs != nil, claim.UncertaintyCodes != nil, claim.OperationalErrors != nil)
		}
		switch claim.FinalizationStatus {
		case fv.Finalized, fv.DeferredBudget, fv.PlannedSkip, fv.RiskBlocked, fv.FinalizationFailed, fv.FinalizationCanceled, fv.Pending:
		default:
			return fmt.Errorf("fusion v2: invalid finalization status")
		}
		if claim.FinalizationStatus != fv.Finalized && claim.FinalVerdict != ie.VerdictUnknown {
			return fmt.Errorf("fusion v2 claims[%d]: status/verdict", i)
		}
		if claim.FinalVerdict == ie.VerdictUnknown &&
			(claim.Correction != "" || claim.Severity != ie.SeverityNone ||
				claim.CorrectionSupportStatus != "" || len(claim.CorrectionEvidenceRefs) != 0) {
			return fmt.Errorf("fusion v2 claims[%d]: unknown correction", i)
		}
		if claim.FinalVerdict == ie.VerdictIncorrect {
			if err := validateStage54CorrectionV2(claim); err != nil {
				return fmt.Errorf("fusion v2 claims[%d]: %w", i, err)
			}
		}
		if claim.FinalVerdict == ie.VerdictCorrect || claim.FinalVerdict == ie.VerdictIncorrect {
			supported := false
			for _, method := range claim.MethodResults {
				if method.ExecutionStatus == "succeeded" &&
					(claim.FinalVerdict == ie.VerdictCorrect && method.Relation == "supports" ||
						claim.FinalVerdict == ie.VerdictIncorrect && method.Relation == "refutes") {
					supported = true
					break
				}
			}
			if !supported {
				return fmt.Errorf("fusion v2 claims[%d]: verdict lacks supporting method result", i)
			}
			if claim.FinalVerdict == ie.VerdictCorrect && claim.DecisionBasis == "semantic_all_domains_supported" {
				if claim.Semantic == nil {
					return fmt.Errorf("fusion v2 claims[%d]: semantic support missing", i)
				}
				for _, required := range claim.RequiredDomains {
					result, ok := stage54DomainResultV2(claim.Semantic, required)
					semanticSupports := ok && result.Relation == "supports" && result.Coverage == fv.SemanticCoverageFull
					ruleSupports := false
					if required == fv.EvidenceDomainPublic {
						for _, method := range claim.MethodResults {
							if method.Method == fv.MethodRule && method.ExecutionStatus == "succeeded" &&
								method.Relation == "supports" && method.Coverage == fv.SemanticCoverageFull {
								ruleSupports = true
								break
							}
						}
					}
					if !semanticSupports && !ruleSupports {
						return fmt.Errorf("fusion v2 claims[%d]: incomplete semantic support", i)
					}
				}
			}
		}
		if claim.Semantic != nil {
			if claim.Semantic.ClaimID != claim.AtomicClaim.ClaimID || claim.Semantic.DomainResults == nil {
				return fmt.Errorf("fusion v2 claims[%d]: semantic binding", i)
			}
			if !slices.Equal(claim.CitationIDs, sortedCitationIDsV2(citationIDsOfSemanticV2(*claim.Semantic))) {
				return fmt.Errorf("fusion v2 claims[%d]: citation index", i)
			}
			domains := map[fv.EvidenceDomain]bool{}
			for _, domain := range claim.Semantic.DomainResults {
				if !domain.Domain.Valid() || domains[domain.Domain] ||
					(domain.Relation == "supports" || domain.Relation == "refutes") &&
						len(domain.Citations) == 0 && domain.Source != "rule" {
					return fmt.Errorf("fusion v2 claims[%d]: semantic domain", i)
				}
				domains[domain.Domain] = true
				for _, citation := range domain.Citations {
					if citation.ClaimID != claim.AtomicClaim.ClaimID || citation.Domain != domain.Domain ||
						citation.CitationID == "" || citation.Quote == "" {
						return fmt.Errorf("fusion v2 claims[%d]: semantic citation", i)
					}
					if domain.Domain == fv.EvidenceDomainPublic {
						if citation.GenerationID == "" || citation.DocumentID == "" ||
							citation.VersionID == "" || citation.ChunkID == "" || citation.SourceID == "" {
							return fmt.Errorf("fusion v2 claims[%d]: public citation locator", i)
						}
					} else if domain.Domain == fv.EvidenceDomainPrivate {
						if citation.ProjectID == 0 || citation.BuildID == "" || citation.ManifestHash == "" ||
							citation.FileID == 0 || citation.Path == "" || citation.ContentHash == "" ||
							citation.FileHash == "" || citation.EndByte <= citation.StartByte {
							return fmt.Errorf("fusion v2 claims[%d]: private citation locator", i)
						}
					} else {
						return fmt.Errorf("fusion v2 claims[%d]: semantic citation domain", i)
					}
				}
			}
			for _, required := range claim.RequiredDomains {
				if !domains[required] {
					return fmt.Errorf("fusion v2 claims[%d]: missing semantic domain", i)
				}
			}
		}
		result := ie.FactCheckResult{
			Quote: claim.AtomicClaim.LegacyQuote, Claim: claim.AtomicClaim.ClaimText,
			ClaimType: claim.AtomicClaim.ClaimType, Verdict: claim.FinalVerdict,
			Severity: claim.Severity, Reason: claim.Reason, Correction: legacyCorrectionV2(claim),
		}
		if err := result.Validate(answer); err != nil {
			return fmt.Errorf("fusion v2 claims[%d] legacy contract: %w", i, err)
		}
	}
	taskByID := map[string]VerificationTask{}
	for _, task := range e.Tasks {
		if task.ID == "" || task.ReservationID == "" {
			return fmt.Errorf("fusion v2: invalid task")
		}
		if _, exists := taskByID[task.ID]; exists {
			return fmt.Errorf("fusion v2: duplicate task")
		}
		if e.Reservation.ID != "" && task.ReservationID != e.Reservation.ID {
			return fmt.Errorf("fusion v2: task reservation")
		}
		switch task.State {
		case VerificationReserved, VerificationRunning, VerificationSucceeded, VerificationFailed, VerificationCanceled:
		default:
			return fmt.Errorf("fusion v2: invalid task state")
		}
		taskByID[task.ID] = task
	}
	if e.Reservation.ID == "" {
		if len(e.Tasks) != 0 {
			return fmt.Errorf("fusion v2: unowned task")
		}
	} else {
		if len(e.Tasks) != len(e.Reservation.Tasks) {
			return fmt.Errorf("fusion v2: task count")
		}
		for _, receiptTask := range e.Reservation.Tasks {
			task, ok := taskByID[receiptTask.ID]
			if !ok {
				return fmt.Errorf("fusion v2: missing task")
			}
			receiptTask.State = task.State
			if !reflect.DeepEqual(task, receiptTask) {
				return fmt.Errorf("fusion v2: task identity")
			}
		}
	}
	for i, claim := range e.Claims {
		methods := map[fv.VerificationMethod]bool{}
		for _, method := range claim.MethodResults {
			if methods[method.Method] {
				return fmt.Errorf("fusion v2 claims[%d]: duplicate method", i)
			}
			methods[method.Method] = true
			if method.TaskID == "" {
				continue
			}
			task, ok := taskByID[method.TaskID]
			if !ok || task.ReservationID != method.ReservationID || task.State != VerificationTaskState(method.ExecutionStatus) {
				return fmt.Errorf("fusion v2 claims[%d]: method task binding", i)
			}
			wantKind := VerificationSelectTask
			if method.Method == fv.MethodRule {
				wantKind = VerificationRuleTask
			}
			if task.Kind != wantKind || task.ClaimID != claim.AtomicClaim.ClaimID ||
				task.Method != method.Method || method.Domain != "" && task.EvidenceDomain != method.Domain {
				return fmt.Errorf("fusion v2 claims[%d]: method identity", i)
			}
			if method.Method != fv.MethodRule {
				if claim.Semantic == nil {
					normalNoEvidence := method.Relation == "insufficient" &&
						method.Coverage == fv.SemanticCoverageNone &&
						len(method.CitationIDs) == 0 &&
						claim.FinalizationStatus == fv.Finalized &&
						!claimInPublishedBatchInputV2(e.BatchResults, claim.AtomicClaim.ClaimID)
					if method.Relation != "" && !normalNoEvidence {
						return fmt.Errorf("fusion v2 claims[%d]: method result without semantic", i)
					}
					continue
				}
				domain, ok := stage54DomainResultV2(claim.Semantic, method.Domain)
				if !ok || method.Relation != domain.Relation || method.Coverage != domain.Coverage ||
					!slices.Equal(method.CitationIDs, citationIDsOfDomainV2(domain)) {
					return fmt.Errorf("fusion v2 claims[%d]: method semantic mismatch", i)
				}
			}
		}
		if claim.FinalizationStatus == fv.Finalized || claim.FinalizationStatus == fv.FinalizationFailed ||
			claim.FinalizationStatus == fv.FinalizationCanceled {
			for _, required := range planClaims[claim.AtomicClaim.ClaimID].RequiredMethods {
				if !methods[required] {
					return fmt.Errorf("fusion v2 claims[%d]: missing method", i)
				}
			}
		}
	}
	semanticClaims := map[string]bool{}
	batches := map[string]bool{}
	for i := range e.BatchResults {
		batch := &e.BatchResults[i]
		task, ok := taskByID[batch.TaskID]
		if !ok || batch.Protocol != fv.JointSemanticProtocolV2 ||
			batch.ReservationID == "" || task.ReservationID != batch.ReservationID ||
			task.State != VerificationSucceeded || task.Kind != VerificationEvidenceTask || task.BatchID != batch.BatchID ||
			batches[batch.BatchID] || !slices.Equal(task.DependsOn, batch.TaskIDs) ||
			!slices.Equal(task.ClaimIDs, batch.ClaimIDs) {
			return fmt.Errorf("fusion v2 batches[%d]: task binding", i)
		}
		batches[batch.BatchID] = true
		if batch.StreamCalls != 0 || batch.ToolCalls != 0 || batch.GenerateCalls < 0 || batch.GenerateCalls > 1 ||
			len(batch.Input.Claims) > 0 && batch.GenerateCalls != 1 ||
			len(batch.Input.Claims) == 0 && batch.GenerateCalls != 0 ||
			len(batch.Results) != len(batch.Input.Claims) {
			return fmt.Errorf("fusion v2 batches[%d]: execution contract", i)
		}
		inputClaims := make(map[string]fv.JointClaimInputV2, len(batch.Input.Claims))
		for _, inputClaim := range batch.Input.Claims {
			if _, exists := inputClaims[inputClaim.ClaimID]; exists || !slices.Contains(batch.ClaimIDs, inputClaim.ClaimID) {
				return fmt.Errorf("fusion v2 batches[%d]: input claim binding", i)
			}
			inputClaims[inputClaim.ClaimID] = inputClaim
		}
		for _, taskID := range batch.TaskIDs {
			selectTask, exists := taskByID[taskID]
			if !exists || selectTask.Kind != VerificationSelectTask && selectTask.Kind != VerificationRuleTask {
				return fmt.Errorf("fusion v2 batches[%d]: dependency state", i)
			}
			switch selectTask.State {
			case VerificationSucceeded:
			case VerificationFailed, VerificationCanceled:
				if _, contributed := inputClaims[selectTask.ClaimID]; contributed {
					return fmt.Errorf("fusion v2 batches[%d]: failed dependency contributed evidence", i)
				}
			case VerificationReserved, VerificationRunning:
				return fmt.Errorf("fusion v2 batches[%d]: incomplete dependency", i)
			default:
				return fmt.Errorf("fusion v2 batches[%d]: invalid dependency state", i)
			}
		}
		for _, result := range batch.Results {
			inputClaim, exists := inputClaims[result.ClaimID]
			if !exists || semanticClaims[result.ClaimID] {
				return fmt.Errorf("fusion v2 batches[%d]: foreign result", i)
			}
			claim := claimByIDV2(e.Claims, result.ClaimID)
			if claim == nil || claim.Semantic == nil || !reflect.DeepEqual(*claim.Semantic, result) {
				return fmt.Errorf("fusion v2 batches[%d]: semantic publication binding", i)
			}
			for _, domain := range result.DomainResults {
				for _, citation := range domain.Citations {
					if !jointCitationInInputV2(inputClaim, citation) {
						return fmt.Errorf("fusion v2 batches[%d]: citation input binding", i)
					}
				}
			}
			semanticClaims[result.ClaimID] = true
		}
	}
	for _, claim := range e.Claims {
		if claim.Semantic != nil && !semanticClaims[claim.AtomicClaim.ClaimID] {
			return fmt.Errorf("fusion v2: semantic result without published batch")
		}
	}
	return nil
}

func stage54DomainResultV2(semantic *ClaimSemanticResultV2, domain fv.EvidenceDomain) (DomainSemanticResultV2, bool) {
	for _, result := range semantic.DomainResults {
		if result.Domain == domain {
			return result, true
		}
	}
	return DomainSemanticResultV2{}, false
}

func citationIDsOfDomainV2(result DomainSemanticResultV2) []string {
	out := make([]string, 0, len(result.Citations))
	for _, citation := range result.Citations {
		out = append(out, citation.CitationID)
	}
	return out
}

func citationIDsOfSemanticV2(result ClaimSemanticResultV2) []string {
	out := []string{}
	for _, domain := range result.DomainResults {
		for _, citation := range domain.Citations {
			out = append(out, citation.CitationID)
		}
	}
	return out
}

func sortedCitationIDsV2(ids []string) []string {
	out := slices.Clone(ids)
	slices.Sort(out)
	return slices.Compact(out)
}

func claimByIDV2(claims []ClaimVerificationV2, claimID string) *ClaimVerificationV2 {
	for i := range claims {
		if claims[i].AtomicClaim.ClaimID == claimID {
			return &claims[i]
		}
	}
	return nil
}

func jointCitationInInputV2(claim fv.JointClaimInputV2, citation BoundJointCitationV2) bool {
	for _, evidence := range claim.Evidence {
		if evidence.CitationID == citation.CitationID && evidence.EvidenceID == citation.EvidenceID &&
			evidence.Domain == citation.Domain && strings.Contains(evidence.Content, citation.Quote) {
			return true
		}
	}
	return false
}

func claimInPublishedBatchInputV2(batches []JointBatchResultV2, claimID string) bool {
	for _, batch := range batches {
		for _, claim := range batch.Input.Claims {
			if claim.ClaimID == claimID {
				return true
			}
		}
	}
	return false
}

func stage54CorrectionRefsBoundV2(semantic ClaimSemanticResultV2, refs []string) bool {
	if semantic.CorrectionSupportStatus != fv.CorrectionSupportSupported ||
		strings.TrimSpace(semantic.CorrectionText) == "" || len(semantic.Unresolved) != 0 ||
		len(refs) == 0 {
		return false
	}
	allowed := map[string]bool{}
	for _, domain := range semantic.DomainResults {
		if domain.Relation != "refutes" || domain.Coverage != fv.SemanticCoverageFull {
			continue
		}
		for _, citation := range domain.Citations {
			if citation.CitationID != "" {
				allowed[citation.CitationID] = true
			}
		}
	}
	seen := map[string]bool{}
	for _, ref := range refs {
		if ref == "" || seen[ref] || !allowed[ref] {
			return false
		}
		seen[ref] = true
	}
	return true
}

func validateStage54CorrectionV2(claim ClaimVerificationV2) error {
	if claim.Severity == ie.SeverityNone {
		return fmt.Errorf("incorrect severity")
	}
	switch claim.CorrectionSupportStatus {
	case fv.CorrectionSupportSupported:
		if strings.TrimSpace(claim.Correction) == "" || len(claim.Correction) > 2048 {
			return fmt.Errorf("supported correction missing")
		}
		if claim.DecisionBasis == "semantic_refuted" {
			if claim.Semantic == nil ||
				claim.Correction != claim.Semantic.CorrectionText ||
				!slices.Equal(claim.CorrectionEvidenceRefs, claim.Semantic.CorrectionEvidenceRefs) ||
				len(claim.CorrectionEvidenceRefs) == 0 ||
				!stage54CorrectionRefsBoundV2(*claim.Semantic, claim.CorrectionEvidenceRefs) {
				return fmt.Errorf("correction evidence binding")
			}
		}
	case "":
		// Backward-compatible validation for previously sealed V2 fixtures.
		// New finalizations always set an explicit status.
		if strings.TrimSpace(claim.Correction) == "" || len(claim.Correction) > 2048 {
			return fmt.Errorf("legacy correction missing")
		}
	case fv.CorrectionSupportUnavailable:
		if claim.Correction != "" || len(claim.CorrectionEvidenceRefs) != 0 {
			return fmt.Errorf("unavailable correction carried content")
		}
		if claim.DecisionBasis == "semantic_refuted" &&
			(claim.Semantic == nil ||
				claim.Semantic.CorrectionSupportStatus != fv.CorrectionSupportUnavailable ||
				claim.Semantic.CorrectionText != "" ||
				len(claim.Semantic.CorrectionEvidenceRefs) != 0) {
			return fmt.Errorf("unavailable correction mismatch")
		}
	default:
		return fmt.Errorf("incorrect correction status")
	}
	return nil
}

func cloneStage54Envelope(e VerificationEnvelopeV2) VerificationEnvelopeV2 {
	out := e
	out.Budget.Facts = slices.Clone(e.Budget.Facts)
	out.Tasks = slices.Clone(e.Tasks)
	for i := range out.Tasks {
		out.Tasks[i] = cloneVerificationTask(out.Tasks[i])
	}
	out.Claims = slices.Clone(e.Claims)
	for i := range out.Claims {
		claim := &out.Claims[i]
		claim.RequiredDomains = slices.Clone(claim.RequiredDomains)
		claim.MethodResults = slices.Clone(claim.MethodResults)
		claim.CorrectionEvidenceRefs = slices.Clone(claim.CorrectionEvidenceRefs)
		claim.CitationIDs = slices.Clone(claim.CitationIDs)
		claim.UncertaintyCodes = slices.Clone(claim.UncertaintyCodes)
		claim.OperationalErrors = slices.Clone(claim.OperationalErrors)
		if claim.Semantic != nil {
			semantic := *claim.Semantic
			semantic.DomainResults = slices.Clone(claim.Semantic.DomainResults)
			semantic.CorrectionEvidenceRefs = slices.Clone(claim.Semantic.CorrectionEvidenceRefs)
			semantic.Unresolved = slices.Clone(claim.Semantic.Unresolved)
			claim.Semantic = &semantic
		}
	}
	out.BatchResults = slices.Clone(e.BatchResults)
	out.Metrics.FinalizationCounts = slices.Clone(e.Metrics.FinalizationCounts)
	out.Metrics.SeverityCounts = slices.Clone(e.Metrics.SeverityCounts)
	return out
}
