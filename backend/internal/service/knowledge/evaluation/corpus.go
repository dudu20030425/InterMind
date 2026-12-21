package evaluation

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"encoding/json"
	"io"
	"io/fs"
	"reflect"
	"strings"
)

type CorpusAudit struct {
	Documents                     int      `json:"documents"`
	Chunks                        int      `json:"chunks"`
	PendingDocuments              int      `json:"pending_documents"`
	CalibrationCases              int      `json:"calibration_cases"`
	HoldoutCases                  int      `json:"holdout_cases"`
	LabeledPositiveCases          int      `json:"labeled_positive_cases"`
	InsufficientEvidenceCases     int      `json:"insufficient_evidence_cases"`
	CompleteSemanticJudgmentCases int      `json:"complete_semantic_judgment_cases"`
	Warnings                      []string `json:"warnings"`
}

type Corpus struct {
	data  DatasetPair
	audit CorpusAudit
}

func (c *Corpus) Datasets() DatasetPair { return freezeData(c.data) }
func (c *Corpus) Audit() CorpusAudit {
	a := c.audit
	a.Warnings = append([]string(nil), a.Warnings...)
	return a
}

func readArchive(fsys fs.FS, name string, limit int64) ([]byte, error) {
	if !fs.ValidPath(name) {
		return nil, ErrCorpus
	}
	f, err := fsys.Open(name)
	if err != nil {
		return nil, ErrCorpus
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil, ErrCorpus
	}
	return b, nil
}

// LoadCorpus reads only the fixed archive entries; it never resolves Source.URI,
// follows authority URLs, reads keys, or passes labels into a retrieval client.
func LoadCorpus(fsys fs.FS) (*Corpus, error) {
	var manifest struct {
		Schema    string   `json:"schema"`
		Status    string   `json:"status"`
		Revision  string   `json:"revision"`
		Allow     []string `json:"ingest_allowlist"`
		Documents []struct {
			document.BuildInput
			Path string `json:"markdown_path"`
			Hash string `json:"raw_sha256"`
		} `json:"documents"`
	}
	raw, err := readArchive(fsys, "manifest.json", 1<<20)
	if err != nil || json.Unmarshal(raw, &manifest) != nil {
		return nil, ErrCorpus
	}
	if manifest.Schema != "optimization01-public-corpus-manifest-v1" || manifest.Status != "pending" || len(manifest.Documents) != 8 || len(manifest.Allow) != 8 {
		return nil, ErrCorpus
	}
	data := DatasetPair{PendingSources: true, Versions: map[string]domain.VersionID{}}
	var bundles []document.DocumentBundle
	bySource := map[string]document.DocumentBundle{}
	allow := map[string]bool{}
	for _, p := range manifest.Allow {
		if !fs.ValidPath(p) || !strings.HasPrefix(p, "documents/") || !strings.HasSuffix(p, ".md") || allow[p] {
			return nil, ErrCorpus
		}
		allow[p] = true
	}
	for _, d := range manifest.Documents {
		if !allow[d.Path] || d.Revision != manifest.Revision || d.Source.Scope.Type != domain.PublicTechnical || d.Source.ApprovalStatus != domain.ApprovalPending || d.Source.Authority != domain.AuthorityCuratedSecondary {
			return nil, ErrCorpus
		}
		delete(allow, d.Path)
		if _, ok := bySource[d.Source.SourceID]; ok {
			return nil, ErrCorpus
		}
		text, err := readArchive(fsys, d.Path, 1<<20)
		if err != nil || digest(text) != d.Hash {
			return nil, ErrCorpus
		}
		in := d.BuildInput
		in.Text = string(text)
		bundle, err := document.Build(in)
		if err != nil || document.ValidateBundle(bundle) != nil || bundle.Source.ValidateForEvidence() == nil {
			return nil, ErrCorpus
		}
		data.Catalog = append(data.Catalog, bundle.Source.SourceID)
		data.Versions[bundle.Source.SourceID] = bundle.Document.VersionID
		bySource[bundle.Source.SourceID] = bundle
		bundles = append(bundles, bundle)
	}
	if len(allow) != 0 {
		return nil, ErrCorpus
	}
	var compat struct {
		Schema    string                    `json:"schema"`
		Documents int                       `json:"total_documents"`
		Chunks    int                       `json:"total_chunks"`
		Bundles   []document.DocumentBundle `json:"bundles"`
	}
	raw, err = readArchive(fsys, "compatibility/check_results.json", 4<<20)
	if err != nil || json.Unmarshal(raw, &compat) != nil || compat.Schema != "optimization01-offline-compatibility-evidence-v1" || compat.Documents != len(bundles) || !reflect.DeepEqual(compat.Bundles, bundles) {
		return nil, ErrCorpus
	}
	chunks := 0
	for _, b := range bundles {
		chunks += len(b.Chunks)
	}
	if chunks != compat.Chunks {
		return nil, ErrCorpus
	}
	audit := CorpusAudit{Documents: len(bundles), Chunks: chunks, PendingDocuments: len(bundles), Warnings: []string{"semantic relevance judgments are partial: unlisted sources remain unjudged", "insufficient evidence does not establish that no semantically relevant documents exist", "standard precision/recall and negative-query false-positive rate need exhaustive relevance review", "sources and annotations remain pending; corpus loading grants no indexing approval"}}
	for _, split := range []string{"calibration", "holdout"} {
		var input struct {
			Schema string `json:"schema"`
			Split  string `json:"split"`
			Status string `json:"label_status"`
			Cases  []struct {
				ID         string `json:"case_id"`
				Query      string `json:"query"`
				Sufficient *bool  `json:"sufficient_relevant_evidence"`
				Fact       string `json:"expected_fact_judgment"`
				Note       string `json:"evidence_relevance"`
				Sources    []struct {
					ID        string   `json:"source_id"`
					Sections  []string `json:"sections"`
					Relevance string   `json:"relevance"`
				} `json:"expected_sources"`
			} `json:"cases"`
		}
		raw, err = readArchive(fsys, "evaluation/"+split+".json", 1<<20)
		if err != nil || json.Unmarshal(raw, &input) != nil || input.Schema != "optimization01-retrieval-evaluation-v1" || input.Split != split || input.Status != "pending_human_review" || len(input.Cases) != 16 {
			return nil, ErrDataset
		}
		var cases []Case
		for _, r := range input.Cases {
			c := Case{CaseID: r.ID, Query: r.Query, Judgments: map[string]bool{}, Anchors: map[string][]string{}, SufficientEvidence: r.Sufficient, FactJudgment: r.Fact, AnnotationNote: r.Note}
			for _, s := range r.Sources {
				b, ok := bySource[s.ID]
				if !ok || s.Relevance != "relevant" || len(s.Sections) == 0 {
					return nil, ErrDataset
				}
				if _, dup := c.Judgments[s.ID]; dup {
					return nil, ErrDataset
				}
				for _, section := range s.Sections {
					found := false
					for _, chunk := range b.Chunks {
						if sectionMatch(chunk.Locator.Section, section) {
							found = true
							break
						}
					}
					if !found {
						return nil, ErrDataset
					}
				}
				c.Judgments[s.ID] = true
				c.Anchors[s.ID] = append([]string(nil), s.Sections...)
			}
			if len(c.Judgments) > 0 {
				audit.LabeledPositiveCases++
			}
			if c.FactJudgment == "insufficient_evidence" {
				audit.InsufficientEvidenceCases++
			}
			cases = append(cases, c)
		}
		if split == "calibration" {
			data.Calibration = cases
			audit.CalibrationCases = len(cases)
		} else {
			data.Holdout = cases
			audit.HoldoutCases = len(cases)
		}
	}
	if err := data.Validate(); err != nil {
		return nil, err
	}
	return &Corpus{data: data, audit: audit}, nil
}
