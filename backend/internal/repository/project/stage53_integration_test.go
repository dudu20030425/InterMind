package project_test

import (
	"context"
	"errors"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fact "ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	p "ai-eino-interview-agent/internal/domain/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
	factverification "ai-eino-interview-agent/internal/service/factverification"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/chunking"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"ai-eino-interview-agent/internal/service/knowledge/indexing"
	"github.com/cloudwego/eino/components/embedding"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

type stage53PublicSDK struct {
	mu       sync.Mutex
	configs  map[string]indexing.ImportConfig
	rows     map[string]map[domain.ChunkID]indexing.StoredRecord
	searches atomic.Int32
}

func (s *stage53PublicSDK) DescribeCollection(_ context.Context, collection string) (*entity.Collection, error) {
	s.mu.Lock()
	config, ok := s.configs[collection]
	s.mu.Unlock()
	if !ok {
		return nil, errors.New("unknown collection")
	}
	schemaValue, err := indexing.ExpectedSchema(config)
	return &entity.Collection{Name: collection, Schema: schemaValue}, err
}

func (s *stage53PublicSDK) DescribeIndex(context.Context, string, string, ...client.IndexOption) ([]entity.Index, error) {
	index, err := entity.NewIndexHNSW(entity.COSINE, 16, 128)
	return []entity.Index{index}, err
}

func (s *stage53PublicSDK) Insert(context.Context, string, string, ...entity.Column) (entity.Column, error) {
	return nil, errors.New("insert forbidden")
}

func (s *stage53PublicSDK) Upsert(_ context.Context, collection, partition string, columns ...entity.Column) (entity.Column, error) {
	if partition != "" {
		return nil, errors.New("partition forbidden")
	}
	ids := columns[0].(*entity.ColumnVarChar).Data()
	texts := columns[1].(*entity.ColumnVarChar).Data()
	metadata := columns[2].(*entity.ColumnJSONBytes)
	vectors := columns[3].(*entity.ColumnFloatVector).Data()
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, id := range ids {
		raw, err := metadata.ValueByIdx(i)
		if err != nil {
			return nil, err
		}
		s.rows[collection][domain.ChunkID(id)] = indexing.StoredRecord{
			ChunkID: domain.ChunkID(id), Content: texts[i],
			Metadata: slices.Clone(raw), Vector: slices.Clone(vectors[i]),
		}
	}
	return entity.NewColumnVarChar("id", slices.Clone(ids)), nil
}

func (s *stage53PublicSDK) Snapshot(_ context.Context, target indexing.VerificationTarget) (indexing.StorageSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := indexing.StorageSnapshot{Database: target.Database, Collection: target.Collection, Complete: true}
	for _, record := range s.rows[target.Collection] {
		out.Records = append(out.Records, record)
	}
	slices.SortFunc(out.Records, func(a, b indexing.StoredRecord) int {
		return strings.Compare(string(a.ChunkID), string(b.ChunkID))
	})
	return out, nil
}

func (s *stage53PublicSDK) Search(
	ctx context.Context,
	collection string,
	_ []string,
	_ string,
	_ []string,
	vectors []entity.Vector,
	_ string,
	_ entity.MetricType,
	k int,
	_ entity.SearchParam,
	_ ...client.SearchQueryOptionFunc,
) ([]client.SearchResult, error) {
	s.searches.Add(1)
	query := []float32(vectors[0].(entity.FloatVector))
	type scored struct {
		record indexing.StoredRecord
		score  float32
	}
	items := []scored{}
	s.mu.Lock()
	for _, record := range s.rows[collection] {
		var dot, a, b float64
		for i, value := range query {
			dot += float64(value * record.Vector[i])
			a += float64(value * value)
			b += float64(record.Vector[i] * record.Vector[i])
		}
		items = append(items, scored{record, float32(dot / math.Sqrt(a*b))})
	}
	s.mu.Unlock()
	slices.SortFunc(items, func(a, b scored) int {
		if a.score > b.score {
			return -1
		}
		if a.score < b.score {
			return 1
		}
		return strings.Compare(string(a.record.ChunkID), string(b.record.ChunkID))
	})
	if len(items) > k {
		items = items[:k]
	}
	ids, texts, metadata, scores := []string{}, []string{}, [][]byte{}, []float32{}
	for _, item := range items {
		ids = append(ids, string(item.record.ChunkID))
		texts = append(texts, item.record.Content)
		metadata = append(metadata, item.record.Metadata)
		scores = append(scores, item.score)
	}
	return []client.SearchResult{{
		ResultCount: len(items),
		IDs:         entity.NewColumnVarChar("id", ids),
		Fields: client.ResultSet{
			entity.NewColumnVarChar("id", ids), entity.NewColumnVarChar("content", texts),
			entity.NewColumnJSONBytes("metadata", metadata),
		},
		Scores: scores,
	}}, nil
}

type stage53PublicEmbedding struct {
	mu      sync.Mutex
	calls   atomic.Int32
	queries []string
}

func (e *stage53PublicEmbedding) EmbedStrings(_ context.Context, texts []string, _ ...embedding.Option) ([][]float64, error) {
	e.calls.Add(1)
	e.mu.Lock()
	e.queries = append(e.queries, append([]string(nil), texts...)...)
	e.mu.Unlock()
	return [][]float64{{0, 1, 0}}, nil
}

func (e *stage53PublicEmbedding) capturedQueries() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.queries...)
}

type stage53PublicApproval struct {
	mu      sync.Mutex
	records map[domain.VersionID]indexing.DocumentApproval
	revoked bool
}

func (a *stage53PublicApproval) Check(_ context.Context, document indexing.DocumentApproval) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.revoked || !reflect.DeepEqual(a.records[document.Document.VersionID], document) {
		return errors.New("approval mismatch")
	}
	return nil
}

type stage53NeverModel struct{}

func (*stage53NeverModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return nil, errors.New("semantic generation forbidden in Stage53")
}

func (*stage53NeverModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("semantic generation forbidden in Stage53")
}

func (*stage53NeverModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return nil, errors.New("tools forbidden in Stage53")
}

type stage53PublicHarness struct {
	repo      *indexing.MemoryImportRepository
	sdk       *stage53PublicSDK
	embedding *stage53PublicEmbedding
	approval  *stage53PublicApproval
	service   *indexing.ManagedService
	adapter   *indexing.EinoAdapter
	manifest  indexing.GenerationManifest
	source    domain.SourceRecord
}

func newStage53PublicHarness(t *testing.T) *stage53PublicHarness {
	t.Helper()
	return newStage53PublicHarnessWithText(t,
		"Cosine similarity is the dot product divided by the product of vector norms.",
		"stage53-public-cosine", "Stage53 cosine fixture", "urn:stage53:public:cosine")
}

func newStage53PublicHarnessWithText(t *testing.T, text, sourceID, title, uri string) *stage53PublicHarness {
	t.Helper()
	return newStage53PublicHarnessWithChunking(t, text, sourceID, title, uri, 4096)
}

func newStage53PublicHarnessWithChunking(
	t *testing.T, text, sourceID, title, uri string, targetBytes int,
) *stage53PublicHarness {
	t.Helper()
	h := &stage53PublicHarness{
		repo: indexing.NewMemoryImportRepository(),
		sdk: &stage53PublicSDK{
			configs: map[string]indexing.ImportConfig{},
			rows:    map[string]map[domain.ChunkID]indexing.StoredRecord{},
		},
		embedding: &stage53PublicEmbedding{},
		approval:  &stage53PublicApproval{records: map[domain.VersionID]indexing.DocumentApproval{}},
	}
	scope := domain.KnowledgeScope{Type: domain.PublicTechnical, KnowledgeBaseID: "stage53-public"}
	h.source = domain.SourceRecord{
		Scope: scope, SourceID: sourceID, Title: title,
		URI: uri, Authority: domain.AuthorityCuratedSecondary,
		ApprovalStatus: domain.ApprovalApproved,
	}
	bundle, err := document.Build(document.BuildInput{
		Source: h.source, Revision: "fixture-v1",
		TechnicalApplicability: domain.TechnicalApplicability{
			Status: domain.ApplicabilityKnown, Versions: []string{"fixture-v1"},
		},
		Text:    text,
		Format:  chunking.Markdown,
		Options: chunking.Options{TargetBytes: targetBytes, MaxBytes: targetBytes},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.adapter, err = indexing.NewEinoAdapter(h.embedding)
	if err != nil {
		t.Fatal(err)
	}
	h.service, err = indexing.NewManagedService(
		h.repo, h.adapter,
		indexing.BoundUpsertClient{Database: "offline", Client: h.sdk},
		h.sdk, h.approval,
	)
	if err != nil {
		t.Fatal(err)
	}
	manifest := indexing.GenerationManifest{
		Scope: bundle.Source.Scope, GenerationID: "stage53-public-generation", Database: "offline",
		Collection: "stage53_public_collection",
		Profile: indexing.EmbeddingProfile{
			Model: "stage53-artificial", ModelRevision: "fixture-v1", Dimension: 3,
			Metric: domain.MetricCOSINE, InputPolicy: indexing.ExactChunkContentV1,
		},
		BatchSize: 1,
	}
	approval := indexing.DocumentApproval{
		Source: bundle.Source, Document: bundle.Document,
		SplitterVersion: bundle.SplitterVersion, ChunkIDs: []domain.ChunkID{},
	}
	for _, chunk := range bundle.Chunks {
		approval.ChunkIDs = append(approval.ChunkIDs, chunk.ChunkID)
	}
	slices.Sort(approval.ChunkIDs)
	manifest.Documents = []indexing.DocumentApproval{approval}
	manifest.RequiredDocuments = []domain.DocumentID{bundle.Document.DocumentID}
	h.approval.records[bundle.Document.VersionID] = approval
	generation, err := h.service.RegisterGeneration(context.Background(), manifest)
	if err != nil {
		t.Fatal(err)
	}
	manifest = generation.Manifest
	h.sdk.mu.Lock()
	h.sdk.configs[manifest.Collection] = indexing.ImportConfig{
		Scope: manifest.Scope, Database: manifest.Database, Collection: manifest.Collection,
		Profile: manifest.Profile, Source: bundle.Source, ApprovedDocument: bundle.Document,
		SplitterVersion: bundle.SplitterVersion, BatchSize: manifest.BatchSize,
	}
	h.sdk.rows[manifest.Collection] = map[domain.ChunkID]indexing.StoredRecord{}
	h.sdk.mu.Unlock()
	result, err := h.service.Import(context.Background(), manifest.GenerationID, bundle)
	if err != nil || result.State.Status != indexing.Verified {
		t.Fatalf("public import: %v %s", err, result.State.Status)
	}
	generation, err = h.service.VerifyGeneration(context.Background(), manifest.GenerationID)
	if err != nil {
		t.Fatal(err)
	}
	active, err := h.service.ActiveGeneration(context.Background(), manifest.Scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.service.Publish(context.Background(), indexing.PublishRequest{
		GenerationID: manifest.GenerationID, ExpectedVersion: generation.Version,
		ExpectedActive: active, Proof: generation.Proof,
	}); err != nil {
		t.Fatal(err)
	}
	h.manifest = manifest
	return h
}

func (h *stage53PublicHarness) config(userID uint64) fact.RAGExecutorConfig {
	minScore := .5
	return fact.RAGExecutorConfig{
		Principal: access.Principal{UserID: userID}, TopK: 1,
		Repository: h.repo,
		Search:     indexing.BoundSearchClient{Database: "offline", Client: h.sdk},
		Approval:   h.approval,
		Model:      &stage53NeverModel{},
		Selector: indexing.EvidenceSelectorConfig{
			Retrieval: indexing.RetrievalConfig{Registration: access.Registration{
				Scope: h.manifest.Scope, Enabled: true, Database: "offline", Collection: "unused",
			}},
			Model: indexing.QueryEmbeddingBinding{
				Profile: h.manifest.Profile, QueryPolicy: indexing.RawQueryV1, Backend: h.adapter,
			},
			Sources: []domain.SourceRecord{h.source},
			Policy: indexing.EvidencePolicy{
				Version: "stage53-offline-v1", Profile: h.manifest.Profile,
				QueryPolicy: indexing.RawQueryV1, MinScore: &minScore,
			},
		},
	}
}

func stage53Claim(t *testing.T, answer string, ref fv.InputRef, ordinal int, quote string, claimType ie.ClaimType, checkability fv.PublicCheckability, preliminary fv.PreliminaryLLM) fv.ExtractionEntry {
	t.Helper()
	span, err := fv.LocateQuote(answer, quote, 1)
	if err != nil {
		t.Fatal(err)
	}
	claim := fv.AtomicClaim{
		Ordinal: ordinal, InputRef: ref, QuoteSpans: []fv.QuoteSpan{span},
		LegacyQuote: quote, ClaimText: quote, ClaimType: claimType,
		Candidates: fv.CandidateSemantics{Subject: "Redis", Relation: "behavior", Object: "cache"},
		Negation:   fv.Affirmed, Conditions: fv.Conditions{Status: fv.NotExpressed, Texts: []string{}},
		VersionContext: fv.VersionContext{Status: fv.NotExpressed, Text: ""},
		SpeechAct:      fv.Assertion, PublicCheckability: checkability,
		Criticality: fv.Core, ExtractionVersion: "atomic-extraction/v2",
	}
	claim.ClaimID, err = fv.GenerateClaimID(answer, claim)
	if err != nil {
		t.Fatal(err)
	}
	return fv.ExtractionEntry{Claim: claim, Preliminary: preliminary}
}

type stage53RealExecutors struct {
	code         *factverification.CodeRAGExecutor
	public       *stage53PublicHarness
	projectScope p.Scope
	snapshot     rag.Snapshot
}

func newStage53RealExecutors(t *testing.T, source []byte) stage53RealExecutors {
	t.Helper()
	projectRepo, projectScope, projectEmbedding, projectIndex, boundary, snapshot, _, _, _ :=
		stage33Ready(t, map[string][]byte{"cache.go": source})
	projectSDK, err := rag.NewFixtureSearchSDK(snapshot, projectIndex)
	if err != nil {
		t.Fatal(err)
	}
	projectAdapter, err := rag.NewFixtureAdapter(boundary, rag.BoundClient{Database: "private_test", Client: projectSDK}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	projectBackend := &stage32Backend{embedding: projectEmbedding}
	embeddingBinding, err := rag.NewEmbeddingBinding(projectEmbedding.Spec(), 4096, 0, "", nil, projectBackend)
	if err != nil {
		t.Fatal(err)
	}
	vector, err := rag.NewVectorRetriever(embeddingBinding, projectAdapter, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	keyword, err := rag.NewKeywordRetriever(boundary, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	symbol, err := rag.NewSymbolRetriever(boundary, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	hybrid, err := rag.NewHybridRetriever(vector, keyword, symbol, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	projectRAG, err := factverification.NewStage3VerificationRAG(hybrid, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	codeExecutor, err := factverification.NewCodeRAGExecutor(projectRepo, projectRepo, projectRAG, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return stage53RealExecutors{
		code: codeExecutor, public: newStage53PublicHarness(t),
		projectScope: projectScope, snapshot: snapshot,
	}
}

func TestStage53RealOfflineEndToEnd(t *testing.T) {
	source := []byte("package vector\n\nfunc CosineSimilarity() string {\n\treturn \"余弦相似度 = dot product / (norm a * norm b)\"\n}\n")
	executors := newStage53RealExecutors(t, source)
	projectScope := executors.projectScope
	snapshot := executors.snapshot
	public := executors.public
	codeExecutor := executors.code

	scope := ip.Scope{UserID: projectScope.OwnerID, ReportID: 7, SessionID: "stage53-e2e"}
	question := "请核验余弦相似度公式及项目实现。"
	answer := "向量a=[1,2]，向量b=[2,1]，余弦相似度为0.8。"
	hash, err := fv.AnswerHash(answer)
	if err != nil {
		t.Fatal(err)
	}
	ref := fv.InputRef{
		Owner:     fv.OwnerScope{UserID: scope.UserID, ReportID: scope.ReportID, SessionID: scope.SessionID},
		AttemptID: "stage53-e2e-attempt", QuestionIndex: 1, DialogueID: 1, AnswerHash: hash,
	}
	entries := []fv.ExtractionEntry{stage53Claim(t, answer, ref, 0, answer, ie.ClaimTypeFormula,
		fv.PublicTechnical, fv.PreliminaryLLM{Verdict: fv.PreliminaryUnknown, Severity: fv.SeverityNone, Reason: "待公式与源码证据"})}
	entries[0].Claim.Candidates = fv.CandidateSemantics{
		Subject: "余弦相似度", Relation: "equals", Object: "0.8",
	}
	entries[0].Claim.Formula = "dot(a,b)/(||a||*||b||)"
	entries[0].Claim.ClaimID, err = fv.GenerateClaimID(answer, entries[0].Claim)
	if err != nil {
		t.Fatal(err)
	}
	extraction := fv.ExtractionEnvelope{
		SchemaVersion: fv.SchemaV1, InputRef: ref, ExtractionVersion: "atomic-extraction/v2",
		Coverage: fv.ExtractionCoverage{Status: fv.DeclaredComplete, Reason: "stage53 real fixture"},
		Entries:  entries,
	}
	routing := fv.RoutingContext{
		Policy: fv.DefaultRoutingPolicy(),
		Topic: fv.TrustedTopicContext{
			SnapshotID: "stage53-topic/v1", SourceRef: "stage53-e2e",
			Topic:   fv.TrustedText{Status: fv.Confirmed, Text: "余弦相似度"},
			Variant: fv.TrustedText{Status: fv.Unconfirmed}, Version: fv.TrustedText{Status: fv.Unconfirmed},
			Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}},
		},
		Rules:     fv.RuleCatalogView{SnapshotID: "stage53-rules/v1", Checks: []fv.RuleApplicability{}},
		Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeAvailable, SnapshotRef: "stage53-public/v1"},
		Budget: fv.BudgetSnapshot{
			Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1, ChargedLLMCalls: 1, RemainingMS: 8000,
		},
		Conflicts: []fv.TrustedConflict{{
			ClaimID: entries[0].Claim.ClaimID, SourceRef: "stage53-trusted-conflict/v1",
		}},
	}
	extractionHash, err := fv.ContentHash(answer, extraction)
	if err != nil {
		t.Fatal(err)
	}
	v1Request := fv.VerificationRouteRequest{
		SchemaVersion: fv.RoutingSchemaV1, Extraction: extraction,
		ExtractionContentHash: extractionHash, Context: routing,
	}
	registry := rules.NewRegistry()
	ruleRef := fv.RuleReference{RuleID: "VEC-COS", RuleVersion: "v1"}
	binding, err := rules.BindVector(answer, v1Request, entries[0].Claim.ClaimID, ruleRef)
	if err != nil {
		t.Fatal(err)
	}
	check, err := registry.CheckApplicability(context.Background(), answer, v1Request, binding)
	if err != nil {
		t.Fatal(err)
	}
	checks := []rules.ApplicabilityResult{check}
	routing.Rules, err = registry.Catalog(answer, v1Request, checks)
	if err != nil {
		t.Fatal(err)
	}
	if check.Applicability.Status != fv.RuleApplicable || check.Applicability.Coverage != fv.CoverageFull {
		t.Fatalf("real rule not applicable: %+v", check.Applicability)
	}
	requirements, err := fv.NewVerificationRequirementEnvelope(answer, extraction, []fv.ClaimRequirementDraft{
		{Scope: fv.ClaimScopeMixed, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic, fv.EvidenceDomainPrivate}},
	})
	if err != nil {
		t.Fatal(err)
	}
	build := snapshot.Build()
	routeRequest := fact.VerificationRouteRequestV2{
		SchemaVersion: fact.VerificationRouteRequestSchemaV2,
		Extraction:    extraction, Requirements: requirements, Context: routing,
		PrivateProject: fv.PrivateProjectAvailability{
			Status: fv.ProjectAvailable,
			Project: fv.TrustedProjectBinding{
				OwnerID: projectScope.OwnerID, ProjectID: projectScope.ProjectID, VersionID: projectScope.VersionID,
				SnapshotBuildID: string(build.BuildID), SnapshotManifestHash: string(build.ManifestHash), Fixture: true,
			},
		},
	}
	candidates, err := fact.SelectVerificationRoutesV2(context.Background(), answer, routeRequest)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates.Candidates) != 1 ||
		!slices.Equal(candidates.Candidates[0].RequiredMethods,
			[]fv.VerificationMethod{fv.MethodRule, fv.MethodRAG, fv.MethodCodeRAG}) {
		t.Fatalf("unexpected V2 routes: %+v", candidates.Candidates)
	}
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, routeRequest)
	if err != nil {
		t.Fatal(err)
	}
	ruleExecutor, err := fact.NewRuleExecutor(registry, ledger, checks)
	if err != nil {
		t.Fatal(err)
	}
	publicExecutor, err := fact.NewRAGExecutor(context.Background(), ledger, public.config(scope.UserID))
	if err != nil {
		t.Fatal(err)
	}
	result, err := factverification.RunStage53V2(context.Background(), ledger, factverification.Stage53V2Config{
		RequestID: "stage53-real", Answer: answer, QuestionText: question, Scope: scope,
		Rule: ruleExecutor, Public: publicExecutor, Code: codeExecutor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Metrics.ReservedRuleCalls != 1 || result.Metrics.ReservedPublicSelectCalls != 1 ||
		result.Metrics.ReservedCodeSelectCalls != 1 || result.Metrics.ReservedEvidenceBatches != 1 ||
		result.Metrics.ChargedFactUnits != 1 {
		t.Fatalf("reserved costs: %+v", result.Metrics)
	}
	if result.Metrics.ActualRuleAttempts != 1 || result.Metrics.ActualPublicSelectAttempts != 1 ||
		result.Metrics.ActualCodeRAGAttempts != 1 || result.Metrics.PublicEmbeddingCalls != 1 ||
		result.Metrics.PublicMilvusSearchCalls != 1 || result.Metrics.CodeEmbeddingCalls != 1 ||
		result.Metrics.CodeMilvusSearchCalls != 1 || result.Metrics.ActualEvidenceGenerate != 0 {
		t.Fatalf("actual costs: %+v", result.Metrics)
	}
	if len(result.Batches) != 1 || len(result.Batches[0].ClaimIDs) != 1 ||
		result.Batches[0].Status != factverification.Stage53BatchReady ||
		len(result.Batches[0].Claims[0].Signals) != 3 {
		t.Fatalf("real evidence batch: %+v", result.Batches)
	}
	t.Logf("STAGE53_REAL tasks=%d batch=%s claims=%d signals=%d metrics=%+v",
		len(result.Tasks), result.Batches[0].Status, len(result.Batches[0].ClaimIDs),
		len(result.Batches[0].Claims[0].Signals), result.Metrics)
}

func TestStage53FixRealMultiClaimBatchAndPublicQueryIsolation(t *testing.T) {
	source := []byte("package cache\n\nfunc UseRedis() string {\n\treturn \"redis cache lookup\"\n}\n")
	executors := newStage53RealExecutors(t, source)
	projectScope := executors.projectScope
	snapshot := executors.snapshot
	public := executors.public

	scope := ip.Scope{UserID: projectScope.OwnerID, ReportID: 8, SessionID: "stage53-fix-multi"}
	question := "请核验 Redis 公共事实、项目实现和混合命题。"
	answer := "Redis 键可配置过期时间。项目使用 Redis 实现缓存。Redis 缓存提高读取效率。"
	hash, err := fv.AnswerHash(answer)
	if err != nil {
		t.Fatal(err)
	}
	ref := fv.InputRef{
		Owner:     fv.OwnerScope{UserID: scope.UserID, ReportID: scope.ReportID, SessionID: scope.SessionID},
		AttemptID: "stage53-fix-multi-attempt", QuestionIndex: 1, DialogueID: 1, AnswerHash: hash,
	}
	entries := []fv.ExtractionEntry{
		stage53Claim(t, answer, ref, 0, "Redis 键可配置过期时间。", ie.ClaimTypePrinciple,
			fv.PublicTechnical, fv.PreliminaryLLM{Verdict: fv.ProvisionalCorrect, Severity: fv.SeverityNone, Reason: "公共事实"}),
		stage53Claim(t, answer, ref, 1, "项目使用 Redis 实现缓存。", ie.ClaimTypePrinciple,
			fv.PrivateProject, fv.PreliminaryLLM{Verdict: fv.PreliminaryUnknown, Severity: fv.SeverityNone, Reason: "项目事实"}),
		stage53Claim(t, answer, ref, 2, "Redis 缓存提高读取效率。", ie.ClaimTypePrinciple,
			fv.PrivateProject, fv.PreliminaryLLM{Verdict: fv.PreliminaryUnknown, Severity: fv.SeverityNone, Reason: "混合事实"}),
	}
	extraction := fv.ExtractionEnvelope{
		SchemaVersion: fv.SchemaV1, InputRef: ref, ExtractionVersion: "atomic-extraction/v2",
		Coverage: fv.ExtractionCoverage{Status: fv.DeclaredComplete, Reason: "stage53-fix multi fixture"},
		Entries:  entries,
	}
	requirements, err := fv.NewVerificationRequirementEnvelope(answer, extraction, []fv.ClaimRequirementDraft{
		{Scope: fv.ClaimScopePublic, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic}},
		{Scope: fv.ClaimScopePrivate, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPrivate}},
		{Scope: fv.ClaimScopeMixed, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPublic, fv.EvidenceDomainPrivate}},
	})
	if err != nil {
		t.Fatal(err)
	}
	build := snapshot.Build()
	routeRequest := fact.VerificationRouteRequestV2{
		SchemaVersion: fact.VerificationRouteRequestSchemaV2,
		Extraction:    extraction, Requirements: requirements,
		Context: fv.RoutingContext{
			Policy: fv.DefaultRoutingPolicy(),
			Topic: fv.TrustedTopicContext{
				SnapshotID: "stage53-fix-topic/v1", SourceRef: "stage53-fix",
				Topic: fv.TrustedText{
					Status: fv.Confirmed,
					Text:   "AcmePrivateProject:/internal/secret/config Redis",
				},
				Variant: fv.TrustedText{Status: fv.Unconfirmed}, Version: fv.TrustedText{Status: fv.Unconfirmed},
				Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}},
			},
			Rules:     fv.RuleCatalogView{SnapshotID: "stage53-fix-rules/v1", Checks: []fv.RuleApplicability{}},
			Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeAvailable, SnapshotRef: "stage53-public/v1"},
			Budget: fv.BudgetSnapshot{
				Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1, ChargedLLMCalls: 1, RemainingMS: 8000,
			},
			Conflicts: []fv.TrustedConflict{},
		},
		PrivateProject: fv.PrivateProjectAvailability{
			Status: fv.ProjectAvailable,
			Project: fv.TrustedProjectBinding{
				OwnerID: projectScope.OwnerID, ProjectID: projectScope.ProjectID, VersionID: projectScope.VersionID,
				SnapshotBuildID: string(build.BuildID), SnapshotManifestHash: string(build.ManifestHash), Fixture: true,
			},
		},
	}
	candidates, err := fact.SelectVerificationRoutesV2(context.Background(), answer, routeRequest)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates.Candidates) != 3 ||
		!slices.Equal(candidates.Candidates[0].RequiredMethods, []fv.VerificationMethod{fv.MethodRAG}) ||
		!slices.Equal(candidates.Candidates[1].RequiredMethods, []fv.VerificationMethod{fv.MethodCodeRAG}) ||
		!slices.Equal(candidates.Candidates[2].RequiredMethods, []fv.VerificationMethod{fv.MethodRAG, fv.MethodCodeRAG}) {
		t.Fatalf("multi claim routes: %+v", candidates.Candidates)
	}
	ledger, err := fact.NewVerificationBudgetLedgerV2(context.Background(), answer, routeRequest)
	if err != nil {
		t.Fatal(err)
	}
	publicExecutor, err := fact.NewRAGExecutor(context.Background(), ledger, public.config(scope.UserID))
	if err != nil {
		t.Fatal(err)
	}
	result, err := factverification.RunStage53V2(context.Background(), ledger, factverification.Stage53V2Config{
		RequestID: "stage53-fix-multi", Answer: answer, QuestionText: question, Scope: scope,
		Public: publicExecutor, Code: executors.code,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Batches) != 1 || result.Batches[0].Status != factverification.Stage53BatchReady ||
		len(result.Batches[0].ClaimIDs) != 3 || len(result.Batches[0].Claims) != 3 {
		t.Fatalf("real multi claim batch: %+v", result.Batches)
	}
	signals := 0
	for _, claim := range result.Batches[0].Claims {
		signals += len(claim.Signals)
	}
	if signals != 4 || result.Metrics.ActualPublicLogicalRetrievals != 2 ||
		result.Metrics.ActualCodeLogicalRetrievals != 2 || result.Metrics.ActualEvidenceGenerate != 0 {
		t.Fatalf("real multi claim metrics: signals=%d metrics=%+v", signals, result.Metrics)
	}
	queries := public.embedding.capturedQueries()
	if len(queries) != 3 {
		t.Fatalf("captured public queries: %v", queries)
	}
	for _, query := range queries {
		if strings.Contains(query, "AcmePrivateProject") ||
			strings.Contains(query, "/internal/secret/config") ||
			strings.Contains(query, "func UseRedis") {
			t.Fatalf("unsafe public query: %q", query)
		}
		if strings.Contains(query, "技术定义、公式") && !strings.Contains(query, "Redis") {
			t.Fatalf("public query lost allowed Redis concept: %q", query)
		}
	}
	t.Logf("STAGE53_FIX_REAL_MULTI batch=%s claims=%d signals=%d metrics=%+v queries=%v",
		result.Batches[0].Status, len(result.Batches[0].ClaimIDs), signals, result.Metrics, queries)
}
