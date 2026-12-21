package project_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	fact "ai-eino-interview-agent/chatApp/agent_service/fact"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
	factverification "ai-eino-interview-agent/internal/service/factverification"
)

func TestStage52RealHybridVerificationPipeline(t *testing.T) {
	source := []byte("package cache\n\nfunc UseRedis() string {\n\treturn \"redis cache lookup\"\n}\n")
	r, projectScope, embedding, idx, boundary, snapshot, _, _, _ := stage33Ready(t, map[string][]byte{"cache.go": source})
	sdk, err := rag.NewFixtureSearchSDK(snapshot, idx)
	if err != nil {
		t.Fatal(err)
	}
	adapter, err := rag.NewFixtureAdapter(boundary, rag.BoundClient{Database: "private_test", Client: sdk}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	backend := &stage32Backend{embedding: embedding}
	embeddingBinding, err := rag.NewEmbeddingBinding(embedding.Spec(), 4096, 0, "", nil, backend)
	if err != nil {
		t.Fatal(err)
	}
	vector, err := rag.NewVectorRetriever(embeddingBinding, adapter, time.Second)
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
	snapshotAccess, err := factverification.NewStage3VerificationRAG(hybrid, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	executor, err := factverification.NewCodeRAGExecutor(r, r, snapshotAccess, rag.EvidenceOptions{})
	if err != nil {
		t.Fatal(err)
	}

	scope := ip.Scope{UserID: projectScope.OwnerID, ReportID: 2, SessionID: "stage52-real-hybrid"}
	answer := "项目使用 Redis 实现缓存。"
	question := "请说明项目如何使用 Redis 实现缓存。"
	hash, err := fv.AnswerHash(answer)
	if err != nil {
		t.Fatal(err)
	}
	inputRef := fv.InputRef{Owner: fv.OwnerScope{UserID: scope.UserID, ReportID: scope.ReportID, SessionID: scope.SessionID},
		AttemptID: "stage52-attempt", QuestionIndex: 1, DialogueID: 1, AnswerHash: hash}
	claim := fv.AtomicClaim{Ordinal: 0, InputRef: inputRef, QuoteSpans: []fv.QuoteSpan{{Start: 0, End: len(answer)}},
		LegacyQuote: answer, ClaimText: answer, ClaimType: intervieweval.ClaimTypePrinciple,
		Candidates: fv.CandidateSemantics{Subject: "Redis", Object: "缓存"}, Negation: fv.Affirmed,
		Conditions:     fv.Conditions{Status: fv.NotExpressed, Texts: []string{}},
		VersionContext: fv.VersionContext{Status: fv.NotExpressed, Text: ""}, SpeechAct: fv.Assertion,
		PublicCheckability: fv.PrivateProject, Criticality: fv.Core, ExtractionVersion: "atomic-extraction/v2"}
	claim.ClaimID, err = fv.GenerateClaimID(answer, claim)
	if err != nil {
		t.Fatal(err)
	}
	extraction := fv.ExtractionEnvelope{SchemaVersion: fv.SchemaV1, InputRef: inputRef, ExtractionVersion: "atomic-extraction/v2",
		Coverage: fv.ExtractionCoverage{Status: fv.DeclaredComplete, Reason: "stage52 integration"},
		Entries:  []fv.ExtractionEntry{{Claim: claim, Preliminary: fv.PreliminaryLLM{Verdict: fv.PreliminaryUnknown, Severity: fv.SeverityNone, Reason: "待源码证据"}}}}
	requirements, err := fv.NewVerificationRequirementEnvelope(answer, extraction, []fv.ClaimRequirementDraft{{
		Scope: fv.ClaimScopePrivate, EvidenceDomains: []fv.EvidenceDomain{fv.EvidenceDomainPrivate},
	}})
	if err != nil {
		t.Fatal(err)
	}
	build := snapshot.Build()
	binding := fv.PrivateProjectAvailability{Status: fv.ProjectAvailable, Project: fv.TrustedProjectBinding{
		OwnerID: projectScope.OwnerID, ProjectID: projectScope.ProjectID, VersionID: projectScope.VersionID,
		SnapshotBuildID: string(build.BuildID), SnapshotManifestHash: string(build.ManifestHash), Fixture: true,
	}}
	routing := fv.RoutingContext{
		Policy: fv.DefaultRoutingPolicy(),
		Topic: fv.TrustedTopicContext{SnapshotID: "stage52-real-topic/v1", SourceRef: "stage52-real-fixture",
			Topic: fv.TrustedText{Status: fv.Confirmed, Text: "Redis"}, Variant: fv.TrustedText{Status: fv.Unconfirmed, Text: ""},
			Version: fv.TrustedText{Status: fv.Unconfirmed, Text: ""}, Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}}},
		Rules:     fv.RuleCatalogView{SnapshotID: "stage52-real-rules/v1", Checks: []fv.RuleApplicability{}},
		Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeAvailable, SnapshotRef: "stage52-real-public/v1"},
		Budget:    fv.BudgetSnapshot{Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1, ChargedLLMCalls: 1, RemainingMS: 8000},
		Conflicts: []fv.TrustedConflict{},
	}
	routeRequest := fact.VerificationRouteRequestV2{SchemaVersion: fact.VerificationRouteRequestSchemaV2, Extraction: extraction, Requirements: requirements, Context: routing, PrivateProject: binding}
	routes, err := fact.SelectVerificationRoutesV2(context.Background(), answer, routeRequest)
	if err != nil {
		t.Fatal(err)
	}
	result, err := executor.Run(jobContext, factverification.CodeRAGVerificationRequest{
		Scope: scope, QuestionText: question, ClaimID: claim.ClaimID, Answer: answer,
		RouteRequest: routeRequest, Routes: routes,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != d.Found || len(result.Evidence) == 0 || result.QuestionBasis != nil ||
		result.Metrics.QuestionBasisReadCalls != 1 || result.Metrics.LogicalCodeRAGCalls != 1 ||
		result.Metrics.ChatModelCalls != 0 || result.Metrics.EmbeddingCalls != 1 || result.Metrics.MilvusSearchCalls != 1 {
		t.Fatalf("real hybrid result=%+v", result)
	}
	for _, item := range result.Evidence {
		loc := item.Evidence.Location
		if loc.VersionID != projectScope.VersionID || loc.FileID == 0 || loc.Path == "" ||
			p.HashBytes([]byte(item.Evidence.Source)) != loc.ContentHash ||
			item.Evidence.EvidenceID != d.SourceEvidenceID(projectScope, loc) {
			t.Fatal("claim evidence binding", item.Evidence)
		}
		if item.Evidence.ChunkID != "" {
			readLoc, readSource, err := r.ReadReadyChunkSource(jobContext, projectScope, item.Evidence.ChunkID)
			if err != nil || readLoc != loc || !bytes.Equal(readSource, []byte(item.Evidence.Source)) {
				t.Fatal("authoritative chunk readback", item.Evidence, readLoc, err)
			}
		} else {
			file, err := r.GetFile(jobContext, projectScope, loc.FileID)
			if err != nil || !bytes.Equal(file.RawContent[loc.StartByte:loc.EndByte], []byte(item.Evidence.Source)) {
				t.Fatal("authoritative span readback", item.Evidence, err)
			}
		}
	}
	t.Logf("STAGE52_REAL_HYBRID result=%+v metrics=%+v", result.Status, result.Metrics)
}
