package project_test

import (
	p "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
	service "ai-eino-interview-agent/internal/service/project"
	parsing "ai-eino-interview-agent/internal/service/project/parsing"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func derivedFixture(t *testing.T) (*repo.MySQL, p.Scope, p.SubmitRequest, []byte, service.DerivedOutput) {
	t.Helper()
	r := repo.NewOfflineRepositoryForTest(t)
	files := map[string][]byte{
		"src/a.go":     []byte("package demo\ntype A struct{}\ntype B struct{}\ntype Runner interface{Run()}\nfunc(A)Run(){}\nfunc(B)Run(){}\nfunc Calls(r Runner){Target();Target();A{}.Run();B{}.Run();r.Run()}\n"),
		"src/b.go":     []byte("package demo\nfunc Target(){}\n"),
		"src/long.go":  []byte("package demo\nfunc Long(){\n" + strings.Repeat("Target() // 中文语句\n", 400) + "}\n"),
		"partial/a.go": []byte("package demo\nimport \"missing/example\"\nfunc T(){}\nfunc C(){T(); example.Unknown(); println(1)}\n"),
		"app.py":       []byte("# 文本\r\n" + strings.Repeat("print('ok')\n", 400)), "bad.go": []byte("package demo\nfunc () F(){}"), ".env": []byte("private fixture do not store"), "README.md": []byte("# Navigation"),
	}
	scope, request, archive := zipUpload(t, r, files)
	parser, _ := parsing.New(r)
	if _, e := parser.ParseVersion(context.Background(), scope); e != nil {
		t.Fatal(e)
	}
	builder, _ := service.NewDerivation(r, p.DefaultSplitterConfig())
	out, e := builder.BuildDerivedKnowledge(context.Background(), scope)
	if e != nil {
		t.Fatal(e)
	}
	return r, scope, request, archive, out
}
func TestZIPToDerivedKnowledgeReadbackAndRepoMap(t *testing.T) {
	r, scope, request, archive, out := derivedFixture(t)
	ctx := context.Background()
	occ, e := r.ListOccurrences(ctx, scope)
	if e != nil {
		t.Fatal(e)
	}
	chunks, e := r.ListChunks(ctx, scope)
	if e != nil {
		t.Fatal(e)
	}
	files, e := r.ListFiles(ctx, scope)
	if e != nil {
		t.Fatal(e)
	}
	symbols, e := r.ListSymbols(ctx, scope)
	if e != nil {
		t.Fatal(e)
	}
	st := out.Result.Stats
	if st.Relations.Exact == 0 || st.Relations.CandidateTarget == 0 || st.Relations.CandidateNoTarget == 0 || st.Relations.Unresolved == 0 || st.Relations.CrossFileTarget == 0 {
		t.Fatal("missing relation classes", st)
	}
	bySymbol := map[uint64]p.Symbol{}
	for _, s := range symbols {
		bySymbol[s.SymbolID] = s
	}
	callsToTarget := 0
	interfaceBound := false
	for _, o := range occ {
		if o.TargetSymbolID != nil {
			target := bySymbol[*o.TargetSymbolID]
			if o.Kind == "call" && target.ShortName == "Target" {
				callsToTarget++
			}
			if o.TargetText == "r.Run" {
				if target.Kind != "interface_method" || target.Receiver != "Runner" || o.Resolution != p.Exact {
					t.Fatal("dynamic dispatch fabricated")
				}
				interfaceBound = true
			}
			if o.TargetText == "A{}.Run" && target.Receiver != "A" || o.TargetText == "B{}.Run" && target.Receiver != "B" {
				t.Fatal("receiver mixup")
			}
		}
	}
	if callsToTarget < 402 || !interfaceBound {
		t.Fatal("real positions merged", callsToTarget)
	}
	byFile := map[uint64][]p.Chunk{}
	for _, c := range chunks {
		byFile[c.FileID] = append(byFile[c.FileID], c)
		loc, raw, e := r.ReadChunkSource(ctx, scope, c.ChunkID)
		if e != nil || p.HashBytes(raw) != c.ContentHash || loc.EndLine < loc.StartLine {
			t.Fatal(loc, e)
		}
	}
	for _, f := range files {
		list := byFile[f.FileID]
		sort.Slice(list, func(i, j int) bool { return list[i].Ordinal < list[j].Ordinal })
		var joined []byte
		for _, c := range list {
			joined = append(joined, f.RawContent[c.StartByte:c.EndByte]...)
		}
		if f.Disposition == p.Included && !bytes.Equal(joined, f.RawContent) {
			t.Fatal("coverage lost")
		}
	}
	reversedFiles := append([]p.ProjectFile(nil), files...)
	reversedSymbols := append([]p.Symbol(nil), symbols...)
	reversedChunks := append([]p.DerivedChunk(nil), out.Result.Chunks...)
	for i, j := 0, len(reversedFiles)-1; i < j; i, j = i+1, j-1 {
		reversedFiles[i], reversedFiles[j] = reversedFiles[j], reversedFiles[i]
	}
	for i, j := 0, len(reversedSymbols)-1; i < j; i, j = i+1, j-1 {
		reversedSymbols[i], reversedSymbols[j] = reversedSymbols[j], reversedSymbols[i]
	}
	for i, j := 0, len(reversedChunks)-1; i < j; i, j = i+1, j-1 {
		reversedChunks[i], reversedChunks[j] = reversedChunks[j], reversedChunks[i]
	}
	navigation, e := p.BuildRepoMap(scope, out.Result.ManifestHash, out.Result.ParserProfile, out.Result.SplitterProfile, reversedFiles, reversedSymbols, occ, reversedChunks, st)
	if e != nil || navigation.Digest() != out.Result.RepoMap.Digest() {
		t.Fatal("nondeterministic RepoMap", e)
	}
	data, _ := json.Marshal(navigation)
	if bytes.Contains(data, []byte("private fixture do not store")) {
		t.Fatal("excluded body in map")
	}
	for _, im := range navigation.Imports {
		if im.Status != "declared_only" {
			t.Fatal("fake dependency")
		}
	}
	builder, _ := service.NewDerivation(r, p.DefaultSplitterConfig())
	again, e := builder.BuildDerivedKnowledge(ctx, scope)
	if e != nil || !again.Receipt.Reused || !reflect.DeepEqual(out.Result, again.Result) {
		t.Fatal("derived replay", e)
	}
	uploader, _ := service.New(r, service.DefaultLimits())
	uploadReplay, e := uploader.SubmitZIP(ctx, request, bytes.NewReader(archive), int64(len(archive)))
	if e != nil || !uploadReplay.Reused {
		t.Fatal("upload replay", e)
	}
	parser, _ := parsing.New(r)
	parseReplay, e := parser.ParseVersion(ctx, scope)
	if e != nil || !parseReplay.Receipt.Reused {
		t.Fatal("parse replay", e)
	}
	changedConfig := p.DefaultSplitterConfig()
	changedConfig.TargetMinBytes--
	different, _ := service.NewDerivation(r, changedConfig)
	if _, e := different.BuildDerivedKnowledge(ctx, scope); !errors.Is(e, repo.ErrConflict) {
		t.Fatal("strategy silently overwritten", e)
	}
	parsedCopy := parseReplay.Result
	parsedCopy.References = append(append([]p.StaticReference(nil), parsedCopy.References...), parseReplay.Result.References[0])
	dedup, e := p.MapOccurrences(scope, parsedCopy, parseReplay.Receipt)
	if e != nil || len(dedup) != len(out.Result.Occurrences) {
		t.Fatal("duplicate reference identity", e)
	}
	alternate := parseReplay.Result.References[0]
	alternate.Kind = "alternative_reference"
	parsedCopy.References = append(parsedCopy.References, alternate)
	distinct, e := p.MapOccurrences(scope, parsedCopy, parseReplay.Receipt)
	if e != nil || len(distinct) != len(dedup)+1 {
		t.Fatal("distinct relation semantics merged", e)
	}
	t.Logf("ZIP derived files=%d stats=%+v timing=%+v readback=%d occurrences=%d", len(files), st, out.Timings, len(chunks), len(occ))
}
func TestRealFiveFileDerivedKnowledge(t *testing.T) {
	ctx := context.Background()
	r := repo.NewOfflineRepositoryForTest(t)
	names := []string{"api/handler/interview/mianshi/engine.go", "api/handler/interview/mianshi/types.go", "chatApp/agent_service/fact/verification_route.go", "internal/service/interviewpersistence/service.go", "internal/service/knowledge/indexing/retrieval_sdk.go"}
	files := map[string][]byte{}
	for _, name := range names {
		raw, e := os.ReadFile(filepath.Join("../../..", name))
		if e != nil {
			t.Fatal(e)
		}
		files[name] = raw
	}
	scope, _, _ := zipUpload(t, r, files)
	parser, _ := parsing.New(r)
	parsed, e := parser.ParseVersion(ctx, scope)
	if e != nil {
		t.Fatal(e)
	}
	if parsed.Result.Stats.Symbols != 95 || parsed.Result.Stats.References != 507 {
		t.Fatal("parse baseline changed", parsed.Result.Stats)
	}
	builder, _ := service.NewDerivation(r, p.DefaultSplitterConfig())
	out, e := builder.BuildDerivedKnowledge(ctx, scope)
	if e != nil {
		t.Fatal(e)
	}
	occ, e := r.ListOccurrences(ctx, scope)
	if e != nil {
		t.Fatal(e)
	}
	chunks, e := r.ListChunks(ctx, scope)
	if e != nil {
		t.Fatal(e)
	}
	symbols, e := r.ListSymbols(ctx, scope)
	if e != nil {
		t.Fatal(e)
	}
	byID := map[uint64]p.Symbol{}
	for _, s := range symbols {
		byID[s.SymbolID] = s
	}
	started := time.Now()
	locations := map[string]p.SourceLocation{}
	for _, c := range chunks {
		loc, raw, e := r.ReadChunkSource(ctx, scope, c.ChunkID)
		if e != nil || p.HashBytes(raw) != c.ContentHash {
			t.Fatal("real readback", e)
		}
		locations[c.ChunkID] = loc
	}
	readback := time.Since(started)
	sourceFiles, e := r.ListFiles(ctx, scope)
	if e != nil {
		t.Fatal(e)
	}
	fileByID := map[uint64]p.ProjectFile{}
	for _, f := range sourceFiles {
		fileByID[f.FileID] = f
	}
	started = time.Now()
	for _, c := range chunks {
		if _, _, e := p.LocateChunk(fileByID[c.FileID], c); e != nil {
			t.Fatal(e)
		}
	}
	locatorTime := time.Since(started)
	metrics, _ := json.MarshalIndent(struct {
		Timing            service.DerivationTimings
		Locator, Readback string
		Chunks            int
	}{out.Timings, locatorTime.String(), readback.String(), len(chunks)}, "", "  ")
	evidenceDir := evidenceOutputDir(t, "STAGE24_EVIDENCE_DIR")
	if e = os.WriteFile(filepath.Join(evidenceDir, "real-timings.json"), metrics, 0600); e != nil {
		t.Fatal(e)
	}
	examples := []map[string]any{}
	wanted := map[string]bool{"session.claimExecution": true, "e.run": true, "session.Snapshot": true}
	for _, o := range occ {
		if !wanted[o.TargetText] || o.SourceSymbolID == nil || o.TargetSymbolID == nil {
			continue
		}
		source, target := byID[*o.SourceSymbolID], byID[*o.TargetSymbolID]
		if source.ShortName != "RunInterviewLoop" && source.ShortName != "Finish" {
			continue
		}
		f, e := r.GetFile(ctx, scope, o.FileID)
		if e != nil {
			t.Fatal(e)
		}
		related := []p.Chunk{}
		for _, c := range chunks {
			if c.FileID == o.FileID && c.StartByte <= o.StartByte && c.EndByte >= o.EndByte {
				related = append(related, c)
			}
		}
		examples = append(examples, map[string]any{"occurrence": o, "source": source, "target": target, "path": f.Path, "raw": string(f.RawContent[o.StartByte:o.EndByte]), "chunks": related})
		delete(wanted, o.TargetText)
	}
	if len(examples) != 3 {
		t.Fatal("missing relation examples", len(examples))
	}
	write := func(name string, v any) {
		b, e := json.MarshalIndent(v, "", "  ")
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(evidenceDir, name), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	write("real-repomap.json", out.Result.RepoMap)
	write("real-derived.json", out.Result)
	write("real-relations.json", examples)
	write("real-locators.json", locations)
	t.Logf("REAL derived stats=%+v timing=%+v readback=%v locator=%v verified_chunks=%d persisted_occurrences=%d examples=%d", out.Result.Stats, out.Timings, readback, locatorTime, len(chunks), len(occ), len(examples))
}
func TestRepresentativeDirectoryDerivedScale(t *testing.T) {
	ctx := context.Background()
	r, queries := repo.NewDerivedTestRepository(t)
	directory := "internal/service/interviewpersistence"
	entries, e := os.ReadDir("../../../" + directory)
	if e != nil {
		t.Fatal(e)
	}
	inputs := map[string][]byte{}
	var sourceBytes int
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		name := directory + "/" + entry.Name()
		raw, e := os.ReadFile("../../../" + name)
		if e != nil {
			t.Fatal(e)
		}
		inputs[name] = raw
		sourceBytes += len(raw)
	}
	scope, _, _ := zipUpload(t, r, inputs)
	parser, _ := parsing.New(r)
	if _, e := parser.ParseVersion(ctx, scope); e != nil {
		t.Fatal(e)
	}
	builder, _ := service.NewDerivation(r, p.DefaultSplitterConfig())
	queryStart := len(queries())
	out, e := builder.BuildDerivedKnowledge(ctx, scope)
	if e != nil {
		t.Fatal(e)
	}
	telemetry := map[string]int{}
	for _, q := range queries()[queryStart:] {
		fields := strings.Fields(q)
		if len(fields) > 0 {
			telemetry[fields[0]]++
		}
	}
	started := time.Now()
	chunks, e := r.ListChunks(ctx, scope)
	if e != nil {
		t.Fatal(e)
	}
	for _, chunk := range chunks {
		_, raw, e := r.ReadChunkSource(ctx, scope, chunk.ChunkID)
		if e != nil || p.HashBytes(raw) != chunk.ContentHash {
			t.Fatal("scale readback", e)
		}
	}
	readback := time.Since(started)
	data := struct {
		Directory              string
		InputFiles, InputBytes int
		Stats                  p.DerivationStats
		Timing                 service.DerivationTimings
		Readback               string
		SQL                    map[string]int
	}{directory, len(inputs), sourceBytes, out.Result.Stats, out.Timings, readback.String(), telemetry}
	encoded, _ := json.MarshalIndent(data, "", "  ")
	if e = os.WriteFile(filepath.Join(evidenceOutputDir(t, "STAGE24_EVIDENCE_DIR"), "directory-scale.json"), encoded, 0600); e != nil {
		t.Fatal(e)
	}
	t.Logf("directory=%s files=%d bytes=%d stats=%+v timing=%+v readback=%v SQL=%v", directory, len(inputs), sourceBytes, out.Result.Stats, out.Timings, readback, telemetry)
}
