package document

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/chunking"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func technicalSample() string {
	return strings.Join([]string{"# 合成技术示例", "", "说明：以下内容仅用于离线排版测试。", "", "## 遍历", "", "假设输入长度为 n；先读取每个元素，再累加结果。", "", "```go", "sum := 0", "for _, x := range values {", "    sum += x", "}", "```", "", "## 公式", "", "固定上述假设，使用以下示意公式。", "", "$$", "T(n) = a*n + b", "$$", "", "n 表示输入长度，a、b 为常量。", "", "| 条件 | 说明 |", "| --- | --- |", "| n >= 0 | 合成边界条件 |", "", "- 保留条件说明", "- 不把样例作为外部权威证据", ""}, "\n")
}

func sampleInput() BuildInput {
	return BuildInput{
		Source: domain.SourceRecord{
			SourceID: "go-spec", Scope: domain.KnowledgeScope{Type: domain.PublicTechnical, KnowledgeBaseID: "tech"},
			Title: "人工技术样例", URI: "urn:synthetic:go-spec", Authority: domain.AuthorityOfficial, ApprovalStatus: domain.ApprovalPending,
		},
		Revision: "snapshot-1", TechnicalApplicability: domain.TechnicalApplicability{Status: domain.ApplicabilityUnknown},
		Text: technicalSample(), Format: chunking.Markdown, Options: chunking.Options{TargetBytes: 100, MaxBytes: 300},
	}
}

func mustBuild(t *testing.T, in BuildInput) DocumentBundle {
	t.Helper()
	b, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateBundle(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func clone(b DocumentBundle) DocumentBundle {
	if b.Chunks != nil {
		b.Chunks = append([]domain.Chunk{}, b.Chunks...)
	}
	if b.Document.TechnicalApplicability.Versions != nil {
		b.Document.TechnicalApplicability.Versions = append([]string{}, b.Document.TechnicalApplicability.Versions...)
	}
	return b
}

func TestTechnicalGoldenBundle(t *testing.T) {
	b := mustBuild(t, sampleInput())
	if len(b.NormalizedText) != 471 || b.Document.DocumentID != "4b5845fbe2faa8e355f890a3f78cf4e07ebc930f9a2a4533e081ca98fa2aff4a" ||
		b.Document.ContentHash != "a82e0cb0ecd8e71a69d9a3e2a5f7e5011bd659146e31d662ec8f7af653d5facf" ||
		b.Document.VersionID != "659c740e05aedeeef83308af8e8905bfe604bec42008e8c666b12628858e5cbe" || len(b.Chunks) != 4 {
		t.Fatal("document golden vector mismatch; do not rewrite expected values")
	}
	wantVersion := "structure-aware-v1;norm=lf-strip-leading-bom-v1;format=markdown;target=100;max=300;doc=1048576;lines=65536;blocks=16384;segments=4096;section=1024"
	if b.SplitterVersion != wantVersion {
		t.Fatal("incomplete splitter version")
	}
	for i, tt := range []struct {
		start, end int64
		hash, id   string
	}{
		{0, 74, "01669f032c3806ac66686a0542aa15ee6888484f5c2d7e98c4944cd1c47fdec2", "9c7384d3d4ec6e1e849d6f77880e8c2c9d4aa4ac543e4222f8cba984e911d9da"},
		{75, 217, "ac9d7fa3feefa998d11fac11868c27cc46a021558901b13e86f2f049d35dc58c", "8acffbc2ffd676c0fe2621bfedb48c06db3f0c6991b31b4f0c18ffa5cdaadf01"},
		{218, 343, "ec66d8880bba53f317ec203dfec315a41c662ca997dd2432fdb410d81bd2874b", "8a53b5cb70430cd86a5da04821355e8873ff59134968bf14f7b06ad5fc5575f9"},
		{344, 471, "c95275b207b5d5ca6fc98b277feef7f0c7bd3792571e9b780962f1df4b94576e", "b05adfe0fe92163e15409ce664ea06954094e67f7440a82b022012b0030d52ca"},
	} {
		c := b.Chunks[i]
		if c.Locator.StartByte != tt.start || c.Locator.EndByte != tt.end || string(c.ContentHash) != tt.hash || string(c.ChunkID) != tt.id ||
			c.ChunkIndex != int64(i) || c.Content != b.NormalizedText[tt.start:tt.end] || c.ValidateFor(b.Document) != nil || c.SplitterVersion != wantVersion {
			t.Fatalf("chunk %d golden mismatch", i)
		}
	}
	encoded, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	t.Log("BUNDLE_EXAMPLE=" + string(encoded))
}

func TestNormalizationAndDocumentVersions(t *testing.T) {
	base := sampleInput()
	a := mustBuild(t, base)
	for _, text := range []string{base.Text, strings.ReplaceAll(base.Text, "\n", "\r\n"), "\ufeff" + base.Text} {
		in := base
		in.Text = text
		if !reflect.DeepEqual(a, mustBuild(t, in)) {
			t.Fatal("equivalent normalization changed bundle")
		}
	}
	for _, tt := range []struct {
		name string
		edit func(*BuildInput)
	}{
		{"content", func(in *BuildInput) { in.Text += "changed\n" }},
		{"trailing_space", func(in *BuildInput) { in.Text += " " }},
		{"revision", func(in *BuildInput) { in.Revision = "snapshot-2" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := base
			tt.edit(&in)
			b := mustBuild(t, in)
			if a.Document.DocumentID != b.Document.DocumentID || a.Document.VersionID == b.Document.VersionID {
				t.Fatal("version change not reflected")
			}
			if tt.name == "revision" && a.Document.ContentHash != b.Document.ContentHash {
				t.Fatal("same content different revision changed hash")
			}
		})
	}
}

func TestMetadataDoesNotAuthorizeOrChangeContentIdentity(t *testing.T) {
	a := mustBuild(t, sampleInput())
	for _, tt := range []struct {
		name string
		edit func(*BuildInput)
	}{
		{"pending", func(in *BuildInput) { in.Source.ApprovalStatus = domain.ApprovalPending }},
		{"revoked", func(in *BuildInput) { in.Source.ApprovalStatus = domain.ApprovalRevoked }},
		{"unknown_authority", func(in *BuildInput) { in.Source.Authority = domain.AuthorityUnknown }},
		{"title_uri", func(in *BuildInput) { in.Source.Title = "Other"; in.Source.URI = "urn:other" }},
		{"known_applicability", func(in *BuildInput) {
			in.TechnicalApplicability = domain.TechnicalApplicability{Status: domain.ApplicabilityKnown, Versions: []string{"Go 1.24"}}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := sampleInput()
			tt.edit(&in)
			b := mustBuild(t, in)
			if a.Document.DocumentID != b.Document.DocumentID || a.Document.VersionID != b.Document.VersionID || !reflect.DeepEqual(a.Chunks, b.Chunks) {
				t.Fatal("metadata changed content identity")
			}
			if b.Source.ValidateForEvidence() == nil {
				t.Fatal("pending/revoked/unknown declaration unexpectedly evidence eligible")
			}
		})
	}
}

func TestScopeIdentityAndSplitterGeneration(t *testing.T) {
	a := mustBuild(t, sampleInput())
	for _, tt := range []struct {
		name string
		edit func(*BuildInput)
	}{
		{"kb", func(in *BuildInput) { in.Source.Scope.KnowledgeBaseID = "Tech" }},
		{"source", func(in *BuildInput) { in.Source.SourceID = "go-spec-2" }},
		{"private_scope", func(in *BuildInput) {
			in.Source.Scope = domain.KnowledgeScope{Type: domain.PrivateProject, KnowledgeBaseID: "tech", OwnerID: 9, ProjectID: "p"}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := sampleInput()
			tt.edit(&in)
			if b := mustBuild(t, in); b.Document.DocumentID == a.Document.DocumentID {
				t.Fatal("scope/source change collided")
			}
		})
	}
	private := sampleInput()
	private.Source.Scope = domain.KnowledgeScope{Type: domain.PrivateProject, KnowledgeBaseID: "tech", OwnerID: 1, ProjectID: "p"}
	p := mustBuild(t, private)
	for _, tt := range []struct {
		owner   uint64
		project string
	}{{2, "p"}, {1, "P"}} {
		in := private
		in.Source.Scope.OwnerID, in.Source.Scope.ProjectID = tt.owner, tt.project
		if mustBuild(t, in).Document.DocumentID == p.Document.DocumentID {
			t.Fatal("private owner/project collision")
		}
	}
	for _, tt := range []struct {
		name string
		edit func(*BuildInput)
	}{
		{"target", func(in *BuildInput) { in.Options.TargetBytes = 99 }},
		{"max", func(in *BuildInput) { in.Options.MaxBytes = 299 }},
		{"format", func(in *BuildInput) { in.Format = chunking.PlainText }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := sampleInput()
			tt.edit(&in)
			b := mustBuild(t, in)
			if !reflect.DeepEqual(b.Document, a.Document) || b.SplitterVersion == a.SplitterVersion || b.Chunks[0].ChunkID == a.Chunks[0].ChunkID {
				t.Fatal("splitter generation identity semantics")
			}
		})
	}
	in := sampleInput()
	in.Text, in.Format, in.Options = "重复\n\n重复\n", chunking.PlainText, chunking.Options{TargetBytes: 1, MaxBytes: 32}
	b := mustBuild(t, in)
	if len(b.Chunks) != 2 || b.Chunks[0].Content != b.Chunks[1].Content || b.Chunks[0].ContentHash != b.Chunks[1].ContentHash || b.Chunks[0].ChunkID == b.Chunks[1].ChunkID {
		t.Fatal("repeated text must retain distinct indexed chunk identities")
	}
}

func TestBuildFailuresReturnZeroAndSafeErrors(t *testing.T) {
	for _, tt := range []struct {
		name string
		edit func(*BuildInput)
		kind error
	}{
		{"source", func(in *BuildInput) { in.Source.SourceID = "" }, ErrInput},
		{"encoding_metadata", func(in *BuildInput) { in.Source.Title = string([]byte{0xff}) }, ErrInput},
		{"revision_empty", func(in *BuildInput) { in.Revision = "" }, ErrInput},
		{"revision_space", func(in *BuildInput) { in.Revision = " v1" }, ErrInput},
		{"applicability_zero", func(in *BuildInput) { in.TechnicalApplicability.Status = "" }, ErrInput},
		{"known_empty", func(in *BuildInput) { in.TechnicalApplicability.Status = domain.ApplicabilityKnown }, ErrInput},
		{"unknown_nonempty", func(in *BuildInput) { in.TechnicalApplicability.Versions = []string{"v1"} }, ErrInput},
		{"format", func(in *BuildInput) { in.Format = "other" }, ErrInput},
		{"options", func(in *BuildInput) { in.Options.TargetBytes = 0 }, ErrInput},
		{"invalid_utf8", func(in *BuildInput) { in.Text = string([]byte{0xff}) }, ErrSplit},
		{"empty", func(in *BuildInput) { in.Text = "" }, ErrSplit},
		{"unclosed", func(in *BuildInput) { in.Text = "```\nPRIVATE_MARKER" }, ErrSplit},
		{"too_long_line", func(in *BuildInput) { in.Text = strings.Repeat("x", 301) }, ErrSplit},
		{"document_capacity", func(in *BuildInput) { in.Text = strings.Repeat("x", chunking.MaxDocumentBytes+1) }, ErrResourceLimit},
		{"split_resource", func(in *BuildInput) { in.Text = strings.Repeat("\n", chunking.MaxLines+1) + "x" }, ErrResourceLimit},
		{"source_capacity", func(in *BuildInput) { in.Source.SourceID = strings.Repeat("x", MaxIdentityFieldBytes+1) }, ErrResourceLimit},
		{"kb_capacity", func(in *BuildInput) { in.Source.Scope.KnowledgeBaseID = strings.Repeat("x", MaxIdentityFieldBytes+1) }, ErrResourceLimit},
		{"project_capacity", func(in *BuildInput) { in.Source.Scope.ProjectID = strings.Repeat("x", MaxIdentityFieldBytes+1) }, ErrResourceLimit},
		{"title_capacity", func(in *BuildInput) { in.Source.Title = strings.Repeat("x", MaxMetadataBytes+1) }, ErrResourceLimit},
		{"uri_capacity", func(in *BuildInput) { in.Source.URI = strings.Repeat("x", MaxMetadataBytes+1) }, ErrResourceLimit},
		{"revision_capacity", func(in *BuildInput) { in.Revision = strings.Repeat("x", MaxIdentityFieldBytes+1) }, ErrResourceLimit},
		{"versions_capacity", func(in *BuildInput) { in.TechnicalApplicability.Versions = make([]string, MaxApplicableVersions+1) }, ErrResourceLimit},
		{"version_label_capacity", func(in *BuildInput) {
			in.TechnicalApplicability.Versions = []string{strings.Repeat("x", MaxVersionLabelBytes+1)}
		}, ErrResourceLimit},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := sampleInput()
			in.Source.URI = "urn:PRIVATE_MARKER"
			tt.edit(&in)
			b, err := Build(in)
			if !errors.Is(err, tt.kind) || !reflect.DeepEqual(b, DocumentBundle{}) {
				t.Fatalf("not zero failure: %v", err)
			}
			if strings.Contains(err.Error(), "PRIVATE_MARKER") || strings.Contains(err.Error(), in.Text) && in.Text != "" && len(in.Text) > 16 {
				t.Fatal("error leaked input")
			}
		})
	}
	for _, rev := range []string{"latest", "CURRENT", "HEAD", "main", "master", "stable", "nightly", "default", "trunk", "refs/heads/release"} {
		t.Run("floating_"+rev, func(t *testing.T) {
			in := sampleInput()
			in.Revision = rev
			b, err := Build(in)
			if !errors.Is(err, ErrInput) || !reflect.DeepEqual(b, DocumentBundle{}) {
				t.Fatal("floating revision accepted")
			}
		})
	}
}
