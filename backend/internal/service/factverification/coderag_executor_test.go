package factverification

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	fact "ai-eino-interview-agent/chatApp/agent_service/fact"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	d "ai-eino-interview-agent/internal/domain/coderag"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
	repo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
)

const stage52Source = "package cache\n\nfunc UseRedis() string {\n\treturn \"redis cache\"\n}\n"

type stage52BasisReader struct {
	basis            plan.QuestionBasis
	err              error
	publicationErr   error
	calls            int
	publicationCalls int
}

func (r *stage52BasisReader) GetQuestionBasis(context.Context, ip.Scope, int32) (plan.QuestionBasis, error) {
	r.calls++
	return r.basis, r.err
}
func (r *stage52BasisReader) CheckQuestionBasisPublication(context.Context, ip.Scope, int32, plan.PublicationBinding) error {
	r.publicationCalls++
	return r.publicationErr
}

type stage52SourceReader struct {
	file       p.ProjectFile
	fileErr    error
	chunkLoc   p.SourceLocation
	chunkRaw   []byte
	chunkErr   error
	fileCalls  int
	chunkCalls int
}

func (r *stage52SourceReader) GetFile(context.Context, p.Scope, uint64) (p.ProjectFile, error) {
	r.fileCalls++
	return r.file, r.fileErr
}
func (r *stage52SourceReader) ReadReadyChunkSource(context.Context, p.Scope, string) (p.SourceLocation, []byte, error) {
	r.chunkCalls++
	return r.chunkLoc, append([]byte(nil), r.chunkRaw...), r.chunkErr
}

type stage52RAG struct {
	build      p.IndexBuild
	recheckErr error
	retrieve   func(d.CodeSearchRequest) (rag.EvidenceResult, error)
	rechecks   int
	calls      int
	queries    []d.CodeSearchRequest
}

func (r *stage52RAG) Build() p.IndexBuild { return r.build }
func (r *stage52RAG) Recheck(context.Context) error {
	r.rechecks++
	return r.recheckErr
}
func (r *stage52RAG) RetrieveEvidence(_ context.Context, q d.CodeSearchRequest, _ rag.EvidenceOptions) (rag.EvidenceResult, error) {
	r.calls++
	r.queries = append(r.queries, q)
	if r.retrieve == nil {
		return rag.EvidenceResult{}, errors.New("unexpected retrieval")
	}
	return r.retrieve(q)
}

type stage52Fixture struct {
	request CodeRAGVerificationRequest
	rag     *stage52RAG
	basis   *stage52BasisReader
	source  *stage52SourceReader
	file    p.ProjectFile
	loc     p.SourceLocation
	scope   p.Scope
	build   p.IndexBuild
}

func stage52ProjectFile(t *testing.T) (p.ProjectFile, p.SourceLocation) {
	t.Helper()
	hash := p.HashBytes([]byte(stage52Source))
	file := p.ProjectFile{
		FileID: 41, VersionID: 4, Path: "cache.go", PathHash: p.HashBytes([]byte("cache.go")),
		Language: "go", ByteSize: uint64(len(stage52Source)), ContentHash: &hash,
		RawContent: []byte(stage52Source), Disposition: p.Included, ParseStatus: p.ParseParsed,
	}
	if err := file.Validate(); err != nil {
		t.Fatal(err)
	}
	span := p.ByteSpan{StartByte: uint64(bytes.Index(file.RawContent, []byte("UseRedis"))), EndByte: uint64(bytes.Index(file.RawContent, []byte("}\n")) + 2)}
	loc, _, err := p.NewLineIndex(file.RawContent).LocateVerifiedSpan(file, span)
	if err != nil {
		t.Fatal(err)
	}
	return file, loc
}

func stage52QuestionBasis(t *testing.T, scope ip.Scope, projectScope p.Scope, build p.IndexBuild, question, claim string, file p.ProjectFile, loc p.SourceLocation, roles []d.EvidenceRole) plan.QuestionBasis {
	t.Helper()
	scopeIP := scope
	questionPlan := plan.QuestionPlan{
		Profile: plan.QuestionPlanProfile, Scope: scopeIP, TopicPlanHash: p.HashBytes([]byte("stage52-plan")),
		TopicPlanRevision: 1, ProjectID: projectScope.ProjectID, ProjectVersionID: projectScope.VersionID,
		SnapshotBuildID: build.BuildID, SnapshotManifest: build.ManifestHash, Initial: true,
		SourceIntent: plan.ProjectGrounded, EntryID: string(p.HashBytes([]byte("stage52-entry"))),
		TopicID: string(p.HashBytes([]byte("stage52-topic"))), TargetID: string(p.HashBytes([]byte("stage52-target"))),
		CoverageKey: string(p.HashBytes([]byte("stage52-coverage"))), Mechanism: "Redis", TargetName: "缓存实现",
		QuestionIntent: topic.IntentMechanism, CognitiveDepth: topic.DepthAnalyze, Objective: "说明源码中的 Redis 缓存机制",
		RequiredEvidence: []d.EvidenceRole{d.Implementation}, Reason: "stage52 fixture",
	}
	evidenceID := d.SourceEvidenceID(projectScope, loc)
	basis := plan.QuestionBasis{
		Profile: plan.QuestionBasisProfile, BasisStatus: plan.QuestionBasisDraft, Scope: scopeIP,
		QuestionIndex: 1, QuestionText: question, ProjectID: projectScope.ProjectID, ProjectVersionID: projectScope.VersionID,
		SnapshotBuildID: build.BuildID, SnapshotManifest: build.ManifestHash,
		TopicPlanRevision: 1, TopicPlanHash: questionPlan.TopicPlanHash, QuestionPlan: questionPlan,
		SourceIntent: plan.ProjectGrounded, SourceStatus: plan.EvidenceFound, SourceMode: plan.ProjectEvidence,
		EvidenceRefs: []plan.EvidenceRef{{
			ModelRef: "E1", EvidenceID: evidenceID, Roles: append([]d.EvidenceRole(nil), roles...),
			VersionID: projectScope.VersionID, FileID: file.FileID, Path: file.Path, FileHash: *file.ContentHash,
			ContentHash: loc.ContentHash, StartLine: loc.StartLine, EndLine: loc.EndLine,
			StartByte: loc.StartByte, EndByte: loc.EndByte, SourceKind: topic.SourceFile,
		}},
		AssessmentPoints: []plan.AssessmentPoint{{
			Description: claim, Kind: plan.ProjectFact, Importance: plan.PointRequired,
			EvidenceRefs: []string{evidenceID}, EvaluationCriteria: "说明源码机制",
			AcceptableAlternatives: []string{},
		}},
		Generation: plan.GenerationProfile{
			Version: plan.QuestionBasisProfile, InstructionVersion: plan.QuestionInstructionID,
			InputPolicy: plan.QuestionInputPolicy, ModelProfile: "fixture", MaxInputBytes: 100,
			InputBytes: 50, OutputBytes: 10, EvidenceTokenizer: d.TokensUnknown,
			FullInputTokenizer: d.TokensUnknown, ChatCalls: 1,
		},
	}
	if err := basis.Seal(time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := basis.BindPublication(time.Now().UTC(), plan.PublicationBinding{
		PublicationID: 9, EventID: "stage52-published", QuestionIndex: 1,
		QuestionHash: basis.QuestionHash, QuestionText: basis.QuestionText,
		CoverageKey: basis.QuestionPlan.CoverageKey,
	}); err != nil {
		t.Fatal(err)
	}
	return basis
}

func stage52FixtureFor(t *testing.T, claimScope fv.ClaimScope) stage52Fixture {
	return stage52FixtureForClaim(t, claimScope, "项目使用 Redis 实现缓存。", "请说明项目中 Redis 缓存机制的实现。")
}

func stage52FixtureForClaim(t *testing.T, claimScope fv.ClaimScope, claimText, question string) stage52Fixture {
	return stage52FixtureForClaimAndIndex(t, claimScope, claimText, question, 1)
}

func stage52FixtureForClaimAndIndex(
	t *testing.T,
	claimScope fv.ClaimScope,
	claimText, question string,
	questionIndex int32,
) stage52Fixture {
	t.Helper()
	scope := ip.Scope{UserID: 1, ReportID: 2, SessionID: "stage52-session"}
	answer := claimText
	hash, err := fv.AnswerHash(answer)
	if err != nil {
		t.Fatal(err)
	}
	ref := fv.InputRef{Owner: fv.OwnerScope{UserID: scope.UserID, ReportID: scope.ReportID, SessionID: scope.SessionID}, AttemptID: "stage52-attempt", QuestionIndex: questionIndex, DialogueID: 3, AnswerHash: hash}
	public := fv.PrivateProject
	if claimScope == fv.ClaimScopeMixed {
		public = fv.PublicUnknown
	}
	claim := fv.AtomicClaim{Ordinal: 0, InputRef: ref, QuoteSpans: []fv.QuoteSpan{{Start: 0, End: len(answer)}}, LegacyQuote: answer,
		ClaimText: claimText, ClaimType: intervieweval.ClaimTypePrinciple, Candidates: fv.CandidateSemantics{Subject: "Redis", Object: "缓存机制"},
		Negation: fv.Affirmed, Conditions: fv.Conditions{Status: fv.NotExpressed, Texts: []string{}},
		VersionContext: fv.VersionContext{Status: fv.NotExpressed, Text: ""}, SpeechAct: fv.Assertion,
		PublicCheckability: public, Criticality: fv.Core, ExtractionVersion: "atomic-extraction/v2"}
	claim.ClaimID, err = fv.GenerateClaimID(answer, claim)
	if err != nil {
		t.Fatal(err)
	}
	extraction := fv.ExtractionEnvelope{SchemaVersion: fv.SchemaV1, InputRef: ref, ExtractionVersion: "atomic-extraction/v2",
		Coverage: fv.ExtractionCoverage{Status: fv.DeclaredComplete, Reason: "fixture"}, Entries: []fv.ExtractionEntry{{Claim: claim,
			Preliminary: fv.PreliminaryLLM{Verdict: fv.PreliminaryUnknown, Severity: fv.SeverityNone, Reason: "待证据", Correction: ""}}}}
	domains := []fv.EvidenceDomain{fv.EvidenceDomainPrivate}
	if claimScope == fv.ClaimScopeMixed {
		domains = []fv.EvidenceDomain{fv.EvidenceDomainPublic, fv.EvidenceDomainPrivate}
	}
	requirements, err := fv.NewVerificationRequirementEnvelope(answer, extraction, []fv.ClaimRequirementDraft{{Scope: claimScope, EvidenceDomains: domains}})
	if err != nil {
		t.Fatal(err)
	}
	buildID := p.HashBytes([]byte("stage52-build"))
	manifest := p.HashBytes([]byte("stage52-manifest"))
	projectScope := p.Scope{OwnerID: scope.UserID, ProjectID: 3, VersionID: scope.UserID + 3}
	build := p.IndexBuild{Scope: projectScope, BuildID: buildID, ManifestHash: manifest, Target: p.IndexTarget{Name: "stage52", Fixture: true}}
	binding := fv.PrivateProjectAvailability{Status: fv.ProjectAvailable, Project: fv.TrustedProjectBinding{
		OwnerID: projectScope.OwnerID, ProjectID: projectScope.ProjectID, VersionID: projectScope.VersionID,
		SnapshotBuildID: string(buildID), SnapshotManifestHash: string(manifest), Fixture: true,
	}}
	routing := fv.RoutingContext{
		Policy: fv.DefaultRoutingPolicy(),
		Topic: fv.TrustedTopicContext{SnapshotID: "stage52-topic/v1", SourceRef: "stage52-fixture",
			Topic: fv.TrustedText{Status: fv.Confirmed, Text: "Redis"}, Variant: fv.TrustedText{Status: fv.Unconfirmed, Text: ""},
			Version: fv.TrustedText{Status: fv.Unconfirmed, Text: ""}, Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}}},
		Rules:     fv.RuleCatalogView{SnapshotID: "stage52-rules/v1", Checks: []fv.RuleApplicability{}},
		Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeAvailable, SnapshotRef: "stage52-public/v1"},
		Budget:    fv.BudgetSnapshot{Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1, ChargedLLMCalls: 1, RemainingMS: 8000},
		Conflicts: []fv.TrustedConflict{},
	}
	routeRequest := fact.VerificationRouteRequestV2{SchemaVersion: fact.VerificationRouteRequestSchemaV2, Extraction: extraction, Requirements: requirements, Context: routing, PrivateProject: binding}
	routes, err := fact.SelectVerificationRoutesV2(context.Background(), answer, routeRequest)
	if err != nil {
		t.Fatal(err)
	}
	file, loc := stage52ProjectFile(t)
	ragFake := &stage52RAG{build: build}
	return stage52Fixture{
		request: CodeRAGVerificationRequest{Scope: scope, QuestionText: question, ClaimID: claim.ClaimID, Answer: answer, RouteRequest: routeRequest, Routes: routes},
		rag:     ragFake, basis: &stage52BasisReader{}, source: &stage52SourceReader{file: file, chunkLoc: loc, chunkRaw: append([]byte(nil), file.RawContent[loc.StartByte:loc.EndByte]...)}, file: file, loc: loc, scope: projectScope, build: build,
	}
}

func stage52EvidenceResult(q d.CodeSearchRequest, build p.IndexBuild, source p.ProjectFile, loc p.SourceLocation, roles []d.EvidenceRole) rag.EvidenceResult {
	evidenceID := d.SourceEvidenceID(build.Scope, loc)
	coverage := d.EvidenceCoverage{RequiredRoles: roles, MissingRoles: []d.EvidenceRole{}, ByRole: map[d.EvidenceRole][]string{}}
	for _, role := range roles {
		coverage.ByRole[role] = []string{evidenceID}
	}
	return rag.EvidenceResult{CodeEvidenceBundle: d.CodeEvidenceBundle{
		EvidencePayload: d.EvidencePayload{QueryID: q.QueryID, Purpose: q.Purpose, Claim: q.Claim, Snapshot: build,
			Evidence: []d.CodeEvidence{{EvidenceID: evidenceID, Location: loc, Source: string(source.RawContent[loc.StartByte:loc.EndByte]), ChunkID: "",
				Origins: []d.EvidenceOrigin{}, Seeds: []d.EvidenceSeed{}, Relations: []d.EvidenceRelation{},
				Parents: []d.EvidenceParent{}, Roles: []d.EvidenceRoleAnchor{}, Targets: []d.EvidenceTargetAnchor{}}},
			Coverage: coverage},
		Status: d.Found, Tokens: d.EvidenceTokens{State: d.TokensUnknown}},
		HybridMetrics: rag.HybridMetrics{LogicalCalls: 1, EmbeddingCalls: 1, SearchCalls: 1},
		Lanes:         [3]rag.HybridLane{{Name: "vector", Started: true}, {Name: "keyword", Started: true}, {Name: "symbol", Started: true}},
	}
}

func TestCodeRAGExecutorReusesPublishedBasisWithoutRetrieval(t *testing.T) {
	fixture := stage52FixtureFor(t, fv.ClaimScopePrivate)
	fixture.basis.basis = stage52QuestionBasis(t, fixture.request.Scope, fixture.scope, fixture.build, fixture.request.QuestionText, fixture.request.RouteRequest.Extraction.Entries[0].Claim.ClaimText, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation})
	fixture.basis.err = nil
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Run(context.Background(), fixture.request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != d.Found || len(result.Evidence) != 1 || !slices.Contains(result.Evidence[0].Sources, EvidenceFromQuestionBasis) ||
		result.Metrics.LogicalCodeRAGCalls != 0 || result.Metrics.EmbeddingCalls != 0 || result.Metrics.MilvusSearchCalls != 0 ||
		result.Metrics.ChatModelCalls != 0 || fixture.rag.calls != 0 || fixture.basis.calls != 1 ||
		fixture.basis.publicationCalls != 1 || result.Metrics.PublicationCheckCalls != 1 || fixture.source.fileCalls != 1 {
		t.Fatalf("reuse result=%+v metrics=%+v basis=%d rag=%d file=%d", result, result.Metrics, fixture.basis.calls, fixture.rag.calls, fixture.source.fileCalls)
	}
	if result.Purpose != d.Verification || result.ClaimText != fixture.request.RouteRequest.Extraction.Entries[0].Claim.ClaimText ||
		result.QueryID == "" {
		t.Fatal("claim/query result identity", result)
	}
	if result.QuestionBasis == nil || result.QuestionBasis.PublicationID != 9 || result.Scope != fixture.scope || result.Snapshot != fixture.build {
		t.Fatal("question basis/snapshot identity", result.QuestionBasis, result.Scope, result.Snapshot)
	}
	t.Logf("STAGE52_REUSE status=%s evidence=%d basis_reads=%d publication_checks=%d source_reads=%d code_rag=%d embedding=%d search=%d chat=%d",
		result.Status, len(result.Evidence), result.Metrics.QuestionBasisReadCalls, result.Metrics.PublicationCheckCalls,
		result.Metrics.BasisSourceReadbackCalls, result.Metrics.LogicalCodeRAGCalls, result.Metrics.EmbeddingCalls,
		result.Metrics.MilvusSearchCalls, result.Metrics.ChatModelCalls)
}

func TestCodeRAGExecutorUnconfirmedPublicationSearchesNormally(t *testing.T) {
	fixture := stage52FixtureFor(t, fv.ClaimScopePrivate)
	fixture.basis.basis = stage52QuestionBasis(t, fixture.request.Scope, fixture.scope, fixture.build, fixture.request.QuestionText, fixture.request.RouteRequest.Extraction.Entries[0].Claim.ClaimText, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation})
	fixture.basis.publicationErr = plan.ErrNotPublished
	fixture.rag.retrieve = func(q d.CodeSearchRequest) (rag.EvidenceResult, error) {
		return stage52EvidenceResult(q, fixture.build, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation}), nil
	}
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Run(context.Background(), fixture.request)
	if err != nil {
		t.Fatal(err)
	}
	if result.QuestionBasis != nil || result.Metrics.ReusedEvidenceCount != 0 ||
		result.Metrics.PublicationCheckCalls != 1 || fixture.source.fileCalls != 0 || fixture.rag.calls != 1 {
		t.Fatal("unconfirmed publication was reused", result, fixture.source, fixture.rag)
	}
}

func TestCodeRAGExecutorSearchesAndDeduplicatesIncompleteBasis(t *testing.T) {
	fixture := stage52FixtureFor(t, fv.ClaimScopePrivate)
	fixture.basis.basis = stage52QuestionBasis(t, fixture.request.Scope, fixture.scope, fixture.build, fixture.request.QuestionText, fixture.request.RouteRequest.Extraction.Entries[0].Claim.ClaimText, fixture.file, fixture.loc, nil)
	fixture.rag.retrieve = func(q d.CodeSearchRequest) (rag.EvidenceResult, error) {
		return stage52EvidenceResult(q, fixture.build, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation}), nil
	}
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Run(context.Background(), fixture.request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != d.Found || len(result.Evidence) != 1 || len(result.Evidence[0].Sources) != 2 ||
		result.Metrics.LogicalCodeRAGCalls != 1 || result.Metrics.EmbeddingCalls != 1 || result.Metrics.MilvusSearchCalls != 1 ||
		result.Metrics.CandidatesBeforeDedup != 2 || result.Metrics.CandidatesAfterDedup != 1 {
		t.Fatalf("merge result=%+v metrics=%+v", result.Evidence, result.Metrics)
	}
	if len(fixture.rag.queries) != 1 || fixture.rag.queries[0].Purpose != d.Verification || fixture.rag.queries[0].Claim == "" ||
		!reflect.DeepEqual(fixture.rag.queries[0].PriorEvidenceIDs, []string{fixture.basis.basis.EvidenceRefs[0].EvidenceID}) {
		t.Fatal("verification query mapping", fixture.rag.queries)
	}
	t.Logf("STAGE52_SEARCH status=%s evidence=%d sources=%v before=%d after=%d code_rag=%d embedding=%d search=%d prior=%v",
		result.Status, len(result.Evidence), result.Evidence[0].Sources, result.Metrics.CandidatesBeforeDedup,
		result.Metrics.CandidatesAfterDedup, result.Metrics.LogicalCodeRAGCalls, result.Metrics.EmbeddingCalls,
		result.Metrics.MilvusSearchCalls, fixture.rag.queries[0].PriorEvidenceIDs)
}

func TestCodeRAGExecutorNoBasisAndStatuses(t *testing.T) {
	for _, tc := range []struct {
		name      string
		basis     plan.QuestionBasis
		err       error
		want      d.Status
		retrieval func(q d.CodeSearchRequest, fixture stage52Fixture) (rag.EvidenceResult, error)
	}{
		{"no_basis_no_match", plan.QuestionBasis{}, repo.ErrNotFound, d.NoMatch, func(q d.CodeSearchRequest, fixture stage52Fixture) (rag.EvidenceResult, error) {
			return rag.EvidenceResult{CodeEvidenceBundle: d.CodeEvidenceBundle{EvidencePayload: d.EvidencePayload{QueryID: q.QueryID, Purpose: q.Purpose, Claim: q.Claim, Snapshot: fixture.build, Evidence: []d.CodeEvidence{}, Coverage: d.EvidenceCoverage{}}, Status: d.NoMatch}, HybridMetrics: rag.HybridMetrics{LogicalCalls: 1}}, nil
		}},
		{"partial", plan.QuestionBasis{}, repo.ErrNotFound, d.Partial, func(q d.CodeSearchRequest, fixture stage52Fixture) (rag.EvidenceResult, error) {
			result := stage52EvidenceResult(q, fixture.build, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation})
			result.Status = d.Partial
			result.Coverage.Gaps = []string{"final_evidence_budget"}
			return result, nil
		}},
		{"missing_role", plan.QuestionBasis{}, repo.ErrNotFound, d.Partial, func(q d.CodeSearchRequest, fixture stage52Fixture) (rag.EvidenceResult, error) {
			return stage52EvidenceResult(q, fixture.build, fixture.file, fixture.loc, []d.EvidenceRole{}), nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := stage52FixtureFor(t, fv.ClaimScopePrivate)
			fixture.basis.basis, fixture.basis.err = tc.basis, tc.err
			fixture.rag.retrieve = func(q d.CodeSearchRequest) (rag.EvidenceResult, error) { return tc.retrieval(q, fixture) }
			executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
			if err != nil {
				t.Fatal(err)
			}
			result, err := executor.Run(context.Background(), fixture.request)
			if err != nil {
				t.Fatal(err)
			}
			if result.Status != tc.want || result.Metrics.QuestionBasisReadCalls != 1 || result.Metrics.BasisSourceReadbackCalls != 0 {
				t.Fatal(result)
			}
		})
	}
}

func TestCodeRAGExecutorMixedKeepsPrivateEvidenceOnly(t *testing.T) {
	fixture := stage52FixtureFor(t, fv.ClaimScopeMixed)
	fixture.basis.err = repo.ErrNotFound
	fixture.rag.retrieve = func(q d.CodeSearchRequest) (rag.EvidenceResult, error) {
		return stage52EvidenceResult(q, fixture.build, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation}), nil
	}
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Run(context.Background(), fixture.request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != d.Found || !reflect.DeepEqual(result.RequiredDomains, []fv.EvidenceDomain{fv.EvidenceDomainPublic, fv.EvidenceDomainPrivate}) ||
		len(result.Evidence) != 1 || result.Metrics.ChatModelCalls != 0 || fixture.basis.calls != 1 || fixture.rag.calls != 1 {
		t.Fatal("mixed private-only boundary", result)
	}
	t.Logf("STAGE52_MIXED status=%s domains=%v evidence=%d code_rag=%d embedding=%d search=%d chat=%d",
		result.Status, result.RequiredDomains, len(result.Evidence), result.Metrics.LogicalCodeRAGCalls,
		result.Metrics.EmbeddingCalls, result.Metrics.MilvusSearchCalls, result.Metrics.ChatModelCalls)
}

func TestCodeRAGExecutorIntegrityAndContextFailuresDoNotFallback(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*testing.T, *stage52Fixture)
		want   error
	}{
		{"cross_user", func(_ *testing.T, f *stage52Fixture) { f.request.Scope.UserID++ }, d.ErrIntegrity},
		{"cross_project", func(_ *testing.T, f *stage52Fixture) { f.rag.build.Scope.ProjectID++ }, d.ErrIntegrity},
		{"cross_version", func(_ *testing.T, f *stage52Fixture) { f.rag.build.Scope.VersionID++ }, d.ErrIntegrity},
		{"manifest_mismatch", func(_ *testing.T, f *stage52Fixture) {
			f.rag.build.ManifestHash = p.HashBytes([]byte("wrong-manifest"))
		}, d.ErrIntegrity},
		{"snapshot_revoked", func(_ *testing.T, f *stage52Fixture) { f.rag.recheckErr = d.ErrAuthorization }, d.ErrAuthorization},
		{"basis_integrity", func(_ *testing.T, f *stage52Fixture) { f.basis.err = repo.ErrIntegrity }, d.ErrIntegrity},
		{"source_hash", func(t *testing.T, f *stage52Fixture) {
			claim := f.request.RouteRequest.Extraction.Entries[0].Claim
			f.basis.basis = stage52QuestionBasis(t, f.request.Scope, f.scope, f.build, f.request.QuestionText, claim.ClaimText, f.file, f.loc, []d.EvidenceRole{d.Implementation})
			f.source.file.ContentHash = ptrHash(p.HashBytes([]byte("wrong")))
		}, d.ErrIntegrity},
		{"retrieval_error", func(_ *testing.T, f *stage52Fixture) {
			f.basis.err = repo.ErrNotFound
			f.rag.retrieve = func(d.CodeSearchRequest) (rag.EvidenceResult, error) { return rag.EvidenceResult{}, d.ErrExecution }
		}, d.ErrExecution},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := stage52FixtureFor(t, fv.ClaimScopePrivate)
			tc.mutate(t, &fixture)
			executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
			if err != nil {
				t.Fatal(err)
			}
			_, err = executor.Run(context.Background(), fixture.request)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err=%v want %v", err, tc.want)
			}
		})
	}
}

func ptrHash(h p.Hash) *p.Hash { return &h }

func TestCodeRAGExecutorEvidenceRefWithoutChunkReadback(t *testing.T) {
	fixture := stage52FixtureFor(t, fv.ClaimScopePrivate)
	basis := stage52QuestionBasis(t, fixture.request.Scope, fixture.scope, fixture.build, fixture.request.QuestionText, fixture.request.RouteRequest.Extraction.Entries[0].Claim.ClaimText, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation})
	fixture.basis.basis = basis
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Run(context.Background(), fixture.request)
	if err != nil {
		t.Fatal(err)
	}
	if fixture.source.fileCalls != 1 || fixture.source.chunkCalls != 0 || len(result.Evidence) != 1 || result.Evidence[0].Evidence.ChunkID != "" {
		t.Fatal("non-chunk locator read", fixture.source, result)
	}
}

func TestCodeRAGExecutorEvidenceRefWithChunkReadback(t *testing.T) {
	fixture := stage52FixtureFor(t, fv.ClaimScopePrivate)
	basis := stage52QuestionBasis(t, fixture.request.Scope, fixture.scope, fixture.build, fixture.request.QuestionText, fixture.request.RouteRequest.Extraction.Entries[0].Claim.ClaimText, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation})
	basis.EvidenceRefs[0].ChunkID = string(p.HashBytes([]byte("stage52-chunk")))
	if err := basis.Seal(time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	fixture.basis.basis = basis
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Run(context.Background(), fixture.request)
	if err != nil {
		t.Fatal(err)
	}
	if fixture.source.fileCalls != 0 || fixture.source.chunkCalls != 1 || len(result.Evidence) != 1 ||
		result.Evidence[0].Evidence.ChunkID != basis.EvidenceRefs[0].ChunkID {
		t.Fatal("chunk locator read", fixture.source, result)
	}
}

func TestCodeRAGExecutorUnpublishedBasisSearchesNormally(t *testing.T) {
	fixture := stage52FixtureFor(t, fv.ClaimScopePrivate)
	basis := stage52QuestionBasis(t, fixture.request.Scope, fixture.scope, fixture.build, fixture.request.QuestionText, fixture.request.RouteRequest.Extraction.Entries[0].Claim.ClaimText, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation})
	basis.Publication = nil
	if err := basis.Seal(time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	fixture.basis.basis = basis
	fixture.rag.retrieve = func(q d.CodeSearchRequest) (rag.EvidenceResult, error) {
		return stage52EvidenceResult(q, fixture.build, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation}), nil
	}
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Run(context.Background(), fixture.request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != d.Found || result.QuestionBasis != nil || result.Metrics.ReusedEvidenceCount != 0 ||
		fixture.rag.calls != 1 || fixture.source.fileCalls != 0 {
		t.Fatal("unpublished basis must search without reuse", result)
	}
}

func TestCodeRAGExecutorDoesNotReuseUnrelatedBasisEvidence(t *testing.T) {
	fixture := stage52FixtureFor(t, fv.ClaimScopePrivate)
	basis := stage52QuestionBasis(t, fixture.request.Scope, fixture.scope, fixture.build, fixture.request.QuestionText, fixture.request.RouteRequest.Extraction.Entries[0].Claim.ClaimText, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation})
	basis.QuestionPlan.Mechanism = "PostgreSQL"
	basis.QuestionPlan.TargetName = "订单事务"
	basis.AssessmentPoints[0].Description = "PostgreSQL 订单事务实现"
	basis.Publication = nil
	if err := basis.Seal(time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := basis.BindPublication(time.Now().UTC(), plan.PublicationBinding{
		PublicationID: 9, EventID: "stage52-published", QuestionIndex: 1,
		QuestionHash: basis.QuestionHash, QuestionText: basis.QuestionText,
		CoverageKey: basis.QuestionPlan.CoverageKey,
	}); err != nil {
		t.Fatal(err)
	}
	fixture.basis.basis = basis
	fixture.rag.retrieve = func(q d.CodeSearchRequest) (rag.EvidenceResult, error) {
		return stage52EvidenceResult(q, fixture.build, fixture.file, fixture.loc, []d.EvidenceRole{d.Implementation}), nil
	}
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Run(context.Background(), fixture.request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Metrics.ReusedEvidenceCount != 0 || fixture.source.fileCalls != 0 || fixture.rag.calls != 1 ||
		len(result.Evidence) != 1 || !slices.Contains(result.Evidence[0].Sources, EvidenceFromNewCodeRAG) {
		t.Fatal("unrelated basis evidence was reused", result, fixture.source, fixture.rag)
	}
}

func TestCodeRAGExecutorCanceledContextDoesNotSearch(t *testing.T) {
	fixture := stage52FixtureFor(t, fv.ClaimScopePrivate)
	executor, err := NewCodeRAGExecutor(fixture.basis, fixture.source, fixture.rag, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := executor.Run(ctx, fixture.request); !errors.Is(err, context.Canceled) ||
		fixture.rag.calls != 0 || fixture.basis.calls != 0 {
		t.Fatal("canceled execution fell back", err, fixture.rag.calls, fixture.basis.calls)
	}
}

func TestCodeRAGQueryNoModelAndDeterministic(t *testing.T) {
	fixture := stage52FixtureFor(t, fv.ClaimScopePrivate)
	claim := fixture.request.RouteRequest.Extraction.Entries[0].Claim
	first, err := buildVerificationSearchRequest(fixture.request, claim, fixture.build, []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := buildVerificationSearchRequest(fixture.request, claim, fixture.build, []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) || first.Purpose != d.Verification || !strings.Contains(first.SemanticQuery, claim.ClaimText) ||
		first.Budget != d.DefaultSearchBudget() {
		t.Fatal("deterministic verification query", first, second)
	}
}

func TestValidateSnapshotBindingAllowsVerifiedProductionTarget(t *testing.T) {
	fixture := stage52FixtureFor(t, fv.ClaimScopePrivate)
	fixture.build.Target.Fixture = false
	fixture.request.RouteRequest.PrivateProject.Project.Fixture = false
	fixture.request.RouteRequest.PrivateProject.Project.Mode = fv.LocalProjectBindingV1
	if err := validateSnapshotBinding(fixture.request, fixture.build); err != nil {
		t.Fatalf("verified production target rejected: %v", err)
	}
	fixture.build.Target.Name = ""
	if err := validateSnapshotBinding(fixture.request, fixture.build); !errors.Is(err, d.ErrIntegrity) {
		t.Fatalf("invalid production target accepted: %v", err)
	}
}
