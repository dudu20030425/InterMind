package fact

import (
	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	"context"
	"fmt"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"strings"
	"sync/atomic"
	"time"
)

type CountedModel struct {
	model.ToolCallingChatModel
	Calls  atomic.Int32
	onCall func()
}

func (m *CountedModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.Calls.Add(1)
	if m.onCall != nil {
		m.onCall()
	}
	return m.ToolCallingChatModel.Generate(ctx, in, opts...)
}

type Pipeline struct {
	Atomic *AtomicService
	RAG    *RAGExecutorConfig
}
type PipelineResult struct {
	Envelope                                                                         *VerificationEnvelope
	Legacy                                                                           *ie.FactAssessment
	AtomicGenerate, EvidenceGenerate, Rule, Select, EvidenceBatch, Embedding, Search int
	Failure                                                                          string
}

func (p *Pipeline) Verify(ctx context.Context, in ie.AssessmentInput, ref fv.InputRef, topic fv.TrustedTopicContext, observed ...*PipelineCounters) (out PipelineResult, err error) {
	counter := &PipelineCounters{}
	if len(observed) > 0 && observed[0] != nil {
		counter = observed[0]
	}
	defer counter.Snapshot(&out)
	defer func() {
		if err != nil && out.Failure == "" {
			out.Failure = "fact_pipeline_failed"
		}
	}()
	if p == nil || p.Atomic == nil {
		return out, fmt.Errorf("hybrid pipeline uninitialized")
	}
	start := time.Now()
	counted := &CountedModel{ToolCallingChatModel: p.Atomic.model, onCall: func() { counter.Atomic.Add(1) }}
	extractor := &AtomicService{model: counted, timeout: p.Atomic.timeout}
	extraction, err := extractor.ExtractAndPrecheck(ctx, in, ref)
	out.AtomicGenerate = int(counted.Calls.Load())
	if err != nil {
		out.Failure = "extraction_failed"
		return out, err
	}
	hash, err := fv.ContentHash(in.Answer, extraction)
	if err != nil {
		return out, err
	}
	remaining := fv.DefaultRoutingPolicy().Budget.TotalMS - int(time.Since(start)/time.Millisecond)
	if deadline, ok := ctx.Deadline(); ok && int(time.Until(deadline)/time.Millisecond) < remaining {
		remaining = int(time.Until(deadline) / time.Millisecond)
	}
	if remaining < 0 {
		remaining = 0
	}
	req := fv.VerificationRouteRequest{SchemaVersion: fv.RoutingSchemaV1, Extraction: extraction, ExtractionContentHash: hash, Context: fv.RoutingContext{Policy: fv.DefaultRoutingPolicy(), Topic: topic, Rules: fv.RuleCatalogView{SnapshotID: "empty", Checks: []fv.RuleApplicability{}}, Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeUnavailable, SnapshotRef: "knowledge_config_unavailable"}, Budget: fv.BudgetSnapshot{Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1, ChargedLLMCalls: 1, RemainingMS: remaining}, Conflicts: []fv.TrustedConflict{}}}
	registry := rules.NewRegistry()
	checks := []rules.ApplicabilityResult{}
	for _, entry := range extraction.Entries {
		raw := entry.Claim.LegacyQuote
		ids := []string{}
		switch {
		case strings.Contains(raw, "Attention") || strings.Contains(raw, "注意力") || strings.Contains(topic.Topic.Text, "Attention"):
			ids = []string{"ATT-SDP", "ATT-SDP-NUM"}
		case strings.Contains(raw, "LoRA") || strings.Contains(topic.Topic.Text, "LoRA"):
			ids = []string{"LORA-SYM", "LORA-NUM"}
		case strings.Contains(raw, "cosine") || strings.Contains(raw, "余弦") || strings.Contains(topic.Topic.Text, "余弦"):
			ids = []string{"VEC-COS"}
		}
		for _, id := range ids {
			rule := fv.RuleReference{RuleID: id, RuleVersion: "v1"}
			var binding rules.BindingRequest
			switch {
			case strings.HasPrefix(id, "ATT"):
				binding, err = rules.BindAttention(in.Answer, req, entry.Claim.ClaimID, rule)
			case strings.HasPrefix(id, "LORA"):
				binding, err = rules.BindLoRA(in.Answer, req, entry.Claim.ClaimID, rule)
			default:
				binding, err = rules.BindVector(in.Answer, req, entry.Claim.ClaimID, rule)
			}
			if err != nil {
				return out, err
			}
			check, e := registry.CheckApplicability(ctx, in.Answer, req, binding)
			if e != nil {
				return out, e
			}
			checks = append(checks, check)
		}
	}
	req.Context.Rules, err = registry.Catalog(in.Answer, req, checks)
	if err != nil {
		return out, err
	}
	if p.RAG != nil && p.RAG.Repository != nil {
		c := p.RAG
		probe := &RAGExecutor{repo: c.Repository, scope: c.Selector.Retrieval.Registration.Scope, profile: c.Selector.Model.Profile, queryPolicy: c.Selector.Model.QueryPolicy, policyVersion: c.Selector.Policy.Version}
		if c.Selector.Policy.MinScore != nil {
			probe.minScore = *c.Selector.Policy.MinScore
		}
		snapshot, manifest, e := probe.readSnapshot(ctx)
		if e == nil {
			for _, document := range manifest.Documents {
				if c.Approval == nil || c.Approval.Check(ctx, document) != nil {
					e = ErrRAGGeneration
					break
				}
			}
		}
		if e == nil {
			req.Context.Knowledge = fv.PublicKnowledgeAvailability{Status: fv.KnowledgeAvailable, SnapshotRef: snapshot.GenerationID}
		}
	}
	ledger, err := NewVerificationBudgetLedger(ctx, in.Answer, req)
	if err != nil {
		out.Failure = "ledger_failed"
		return out, err
	}
	plan, err := ledger.Prepare(ctx)
	if err != nil {
		out.Failure = "planning_failed"
		return out, err
	}
	if !verificationHasNewTasks(plan.Plan) {
		envelope, e := Finalize(ledger, "", nil, nil, plan)
		if e != nil {
			return out, e
		}
		out.Envelope = &envelope
		out.Legacy, err = ProjectLegacy(envelope, in.Answer)
		return out, err
	}
	receipt, err := ledger.Reserve(ctx, "hybrid-round", plan)
	if err != nil {
		return out, err
	}
	ruleExecutor, err := NewRuleExecutor(registry, ledger, checks)
	if err != nil {
		return out, err
	}
	var rag *RAGExecutor
	if len(plan.Plan.EvidenceBatches) > 0 {
		if p.RAG == nil {
			return out, ErrVerificationBinding
		}
		config := *p.RAG
		if config.Model != nil {
			config.Model = &CountedModel{ToolCallingChatModel: config.Model, onCall: func() { counter.Evidence.Add(1) }}
		}
		emb := &pipelineEmbedding{EmbeddingBackend: config.Selector.Model.Backend, calls: &counter.Embedding}
		search := &pipelineSearch{SearchSDKClient: config.Search.Client, calls: &counter.Search}
		if config.Selector.Model.Backend != nil {
			config.Selector.Model.Backend = emb
		}
		if config.Search.Client != nil {
			config.Search.Client = search
		}
		defer func() { out.Embedding = int(emb.calls.Load()); out.Search = int(search.calls.Load()) }()
		rag, err = NewRAGExecutor(ctx, ledger, config)
		if err != nil {
			out.Failure = "rag_construction_failed"
		}
	}
	for _, task := range receipt.Tasks {
		switch task.Kind {
		case VerificationRuleTask:
			counter.Rule.Add(1)
			out.Rule++
			_, _ = ruleExecutor.Execute(ctx, "hybrid-round", task.ID)
		case VerificationSelectTask:
			if rag != nil {
				counter.Select.Add(1)
				out.Select++
				_, _ = rag.ExecuteSelect(ctx, "hybrid-round", task.ID)
			}
		case VerificationEvidenceTask:
			if rag != nil {
				counter.Batch.Add(1)
				out.EvidenceBatch++
				batch, _ := rag.ExecuteBatch(ctx, "hybrid-round", task.ID)
				out.EvidenceGenerate += batch.GenerateCalls
			}
		}
	}
	envelope, e := Finalize(ledger, "hybrid-round", ruleExecutor, rag)
	if e != nil {
		return out, e
	}
	out.Envelope = &envelope
	out.Legacy, err = ProjectLegacy(envelope, in.Answer)
	if err != nil {
		out.Failure = "strict_projection_failed"
	}
	return out, err
}
