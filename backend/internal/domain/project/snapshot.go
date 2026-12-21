package project

import (
	"bytes"
	"encoding/json"
	"sort"
	"strings"
	"unicode/utf8"
)

// Snapshot contains pre-database immutable input. File VersionID/FileID are zero.
// JSON encodings below are protocol v1: fixed struct field order, Go encoding/json,
// no indentation/newline; records sorted by unnormalized UTF-8 path bytes.
type SnapshotStats struct {
	IncludedCount    int
	ExcludedCount    int
	IncludedBytes    uint64
	ExclusionSummary map[string]int
}
type Snapshot struct {
	Files []ProjectFile
	SnapshotStats
	ManifestHash  Hash
	FilterProfile string
}
type manifestFile struct {
	Path            string
	Language        string
	ByteSize        uint64
	ContentHash     *Hash // JSON null explicitly means unknown
	Disposition     Disposition
	ExclusionReason *string
}

func SealSnapshot(files []ProjectFile, profile string) (Snapshot, error) {
	s := Snapshot{Files: append([]ProjectFile(nil), files...), FilterProfile: profile, SnapshotStats: SnapshotStats{ExclusionSummary: map[string]int{}}}
	if profile == "" || len(profile) > 255 {
		return Snapshot{}, ErrInvalid
	}
	sort.Slice(s.Files, func(i, j int) bool { return s.Files[i].Path < s.Files[j].Path })
	records := make([]manifestFile, 0, len(files))
	meaningful := false
	for i, f := range s.Files {
		if f.FileID != 0 || f.VersionID != 0 || i > 0 && s.Files[i-1].Path == f.Path {
			return Snapshot{}, ErrInvalid
		}
		check := f
		check.VersionID = 1
		if check.Validate() != nil {
			return Snapshot{}, ErrInvalid
		}
		records = append(records, manifestFile{f.Path, f.Language, f.ByteSize, f.ContentHash, f.Disposition, f.ExclusionReason})
		if f.Disposition == Included {
			s.IncludedCount++
			s.IncludedBytes += f.ByteSize
			raw := bytes.TrimPrefix(f.RawContent, []byte{0xef, 0xbb, 0xbf})
			if len(bytes.TrimSpace(raw)) > 0 {
				meaningful = true
			}
		} else {
			s.ExcludedCount++
			s.ExclusionSummary[*f.ExclusionReason]++
		}
	}
	if !meaningful {
		return Snapshot{}, ErrInvalid
	}
	b, e := json.Marshal(struct {
		Protocol string
		Files    []manifestFile
	}{"source-manifest-v1", records})
	if e != nil {
		return Snapshot{}, e
	}
	s.ManifestHash = HashBytes(b)
	return s, nil
}

type SubmitRequest struct {
	OwnerID, ProjectID   uint64 // trusted owner; ProjectID=0 creates a project
	Name                 string // only meaningful when creating a project
	RequestKey           *string
	ExternalModelConsent bool
}

func (r SubmitRequest) Fingerprint(s Snapshot) Hash {
	operation := "create_project"
	name := r.Name
	if r.ProjectID != 0 {
		operation = "create_version"
		name = ""
	}
	b, _ := json.Marshal(struct {
		Protocol, Operation string
		OwnerID, ProjectID  uint64
		Name                string
		ManifestHash        Hash
		Consent             bool
		FilterProfile       string
	}{"source-request-v1", operation, r.OwnerID, r.ProjectID, name, s.ManifestHash, r.ExternalModelConsent, s.FilterProfile})
	return HashBytes(b)
}

type SubmitResult struct {
	ProjectID, VersionID, VersionNo, JobID uint64
	VersionStatus                          VersionStatus
	JobStatus                              JobStatus
	ManifestHash                           Hash
	SnapshotStats
	Reused bool
}

// VersionJob is one management read snapshot. Callers must obtain it from a
// single repository statement rather than combining independent reads.
type VersionJob struct {
	Version ProjectVersion
	Job     ImportJob
}

func (r SubmitRequest) Validate() error {
	if r.OwnerID == 0 || r.ProjectID == 0 && (!utf8.ValidString(r.Name) || strings.TrimSpace(r.Name) == "" || utf8.RuneCountInString(r.Name) > 255) || r.ProjectID != 0 && r.Name != "" {
		return ErrInvalid
	}
	if r.RequestKey != nil && (!utf8.ValidString(*r.RequestKey) || strings.TrimSpace(*r.RequestKey) == "" || len(*r.RequestKey) > 128) {
		return ErrInvalid
	}
	return nil
}
