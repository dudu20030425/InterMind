package project

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"time"

	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const topicGenerationCountsKey = "TopicGenerations"

type topicRow struct {
	TopicID          string    `gorm:"column:topic_id;type:char(64) character set ascii collate ascii_bin;primaryKey"`
	ProjectID        uint64    `gorm:"column:project_id;type:bigint unsigned;primaryKey"`
	VersionID        uint64    `gorm:"column:version_id;type:bigint unsigned;primaryKey"`
	TopicProfile     string    `gorm:"column:topic_profile;type:varchar(128);primaryKey"`
	Name             string    `gorm:"column:name;type:varchar(255)"`
	Aliases          []byte    `gorm:"column:aliases;type:json"`
	BusinessScenario string    `gorm:"column:business_scenario;type:text"`
	Mechanisms       []byte    `gorm:"column:mechanisms;type:json"`
	TechnicalTags    []byte    `gorm:"column:technical_tags;type:json"`
	Competencies     []byte    `gorm:"column:competencies;type:json"`
	QuestionIntents  []byte    `gorm:"column:question_intents;type:json"`
	CognitiveDepths  []byte    `gorm:"column:cognitive_depths;type:json"`
	Importance       string    `gorm:"column:importance;type:varchar(16)"`
	SourceStatus     string    `gorm:"column:source_status;type:varchar(16)"`
	EvidenceRefs     []byte    `gorm:"column:evidence_refs;type:json"`
	CreatedAt        time.Time `gorm:"column:created_at;type:datetime(3)"`
}

func (topicRow) TableName() string { return "opt2_project_topics" }

type topicGenerationMarker struct {
	Protocol    string                 `json:"protocol"`
	Profile     topic.Profile          `json:"profile"`
	Status      topic.GenerationStatus `json:"status"`
	TopicsHash  p.Hash                 `json:"topics_hash"`
	TopicCount  int                    `json:"topic_count"`
	GeneratedAt time.Time              `json:"generated_at"`
	ModelCalls  int                    `json:"model_calls"`
	Input       topic.InputStats       `json:"input"`
}

func encodeTopicRow(value topic.ProjectTopic) (topicRow, error) {
	aliases, err := json.Marshal(value.Aliases)
	if err != nil {
		return topicRow{}, err
	}
	mechanisms, err := json.Marshal(value.Mechanisms)
	if err != nil {
		return topicRow{}, err
	}
	tags, err := json.Marshal(value.TechnicalTags)
	if err != nil {
		return topicRow{}, err
	}
	competencies, err := json.Marshal(value.Competencies)
	if err != nil {
		return topicRow{}, err
	}
	intents, err := json.Marshal(value.QuestionIntents)
	if err != nil {
		return topicRow{}, err
	}
	depths, err := json.Marshal(value.CognitiveDepths)
	if err != nil {
		return topicRow{}, err
	}
	refs, err := json.Marshal(value.EvidenceRefs)
	if err != nil {
		return topicRow{}, err
	}
	return topicRow{
		TopicID: value.TopicID, ProjectID: value.ProjectID, VersionID: value.ProjectVersionID,
		TopicProfile: value.TopicProfile, Name: value.Name, Aliases: aliases,
		BusinessScenario: value.BusinessScenario, Mechanisms: mechanisms,
		TechnicalTags: tags, Competencies: competencies, QuestionIntents: intents,
		CognitiveDepths: depths, Importance: string(value.Importance),
		SourceStatus: string(value.SourceStatus), EvidenceRefs: refs,
	}, nil
}

func decodeTopicRow(row topicRow) (topic.ProjectTopic, error) {
	var out topic.ProjectTopic
	out.TopicID, out.ProjectID, out.ProjectVersionID = row.TopicID, row.ProjectID, row.VersionID
	out.TopicProfile, out.Name, out.BusinessScenario = row.TopicProfile, row.Name, row.BusinessScenario
	out.Importance, out.SourceStatus = topic.Importance(row.Importance), topic.SourceStatus(row.SourceStatus)
	if json.Unmarshal(row.Aliases, &out.Aliases) != nil ||
		json.Unmarshal(row.Mechanisms, &out.Mechanisms) != nil ||
		json.Unmarshal(row.TechnicalTags, &out.TechnicalTags) != nil ||
		json.Unmarshal(row.Competencies, &out.Competencies) != nil ||
		json.Unmarshal(row.QuestionIntents, &out.QuestionIntents) != nil ||
		json.Unmarshal(row.CognitiveDepths, &out.CognitiveDepths) != nil ||
		json.Unmarshal(row.EvidenceRefs, &out.EvidenceRefs) != nil {
		return topic.ProjectTopic{}, ErrIntegrity
	}
	return out, nil
}

func (r *MySQL) GetTopicSet(ctx context.Context, scope p.Scope, profileID string) (topic.TopicSet, error) {
	if !scope.Valid() || !p.Hash(profileID).Valid() {
		return topic.TopicSet{}, ErrInvalid
	}
	version, err := r.GetReadyVersion(ctx, scope)
	if err != nil {
		return topic.TopicSet{}, err
	}
	marker, err := readTopicMarker(version.Counts, profileID)
	if err != nil {
		return topic.TopicSet{}, err
	}
	var rows []topicRow
	if err := r.db.WithContext(ctx).Where("project_id = ? AND version_id = ? AND topic_profile = ?", scope.ProjectID, scope.VersionID, profileID).Order("topic_id ASC").Find(&rows).Error; err != nil {
		return topic.TopicSet{}, err
	}
	set := topic.TopicSet{
		Scope: scope, Profile: marker.Profile, Status: marker.Status,
		Topics:     make([]topic.ProjectTopic, 0, len(rows)),
		TopicsHash: marker.TopicsHash, GeneratedAt: marker.GeneratedAt,
		ModelCalls: marker.ModelCalls, Input: marker.Input,
	}
	for _, row := range rows {
		value, err := decodeTopicRow(row)
		if err != nil {
			return topic.TopicSet{}, ErrIntegrity
		}
		set.Topics = append(set.Topics, value)
	}
	sort.Slice(set.Topics, func(i, j int) bool { return set.Topics[i].TopicID < set.Topics[j].TopicID })
	if marker.Protocol != topic.TopicProtocol || marker.Profile.ID() != profileID || marker.TopicCount != len(set.Topics) || marker.TopicsHash != topic.TopicsHash(set.Topics) || set.Validate() != nil {
		return topic.TopicSet{}, ErrIntegrity
	}
	return set, nil
}

func readTopicMarker(counts []byte, profileID string) (topicGenerationMarker, error) {
	if len(counts) == 0 {
		return topicGenerationMarker{}, ErrNotFound
	}
	var all map[string]json.RawMessage
	if json.Unmarshal(counts, &all) != nil {
		return topicGenerationMarker{}, ErrIntegrity
	}
	raw := all[topicGenerationCountsKey]
	if len(raw) == 0 {
		return topicGenerationMarker{}, ErrNotFound
	}
	var generations map[string]topicGenerationMarker
	if json.Unmarshal(raw, &generations) != nil || generations == nil {
		return topicGenerationMarker{}, ErrIntegrity
	}
	marker, ok := generations[profileID]
	if !ok {
		return topicGenerationMarker{}, ErrNotFound
	}
	return marker, nil
}

func (r *MySQL) SaveTopicSet(ctx context.Context, set topic.TopicSet) error {
	if r.inTx || set.Validate() != nil || set.GeneratedAt.IsZero() {
		return ErrInvalid
	}
	set.Normalize()
	if set.Validate() != nil {
		return ErrInvalid
	}
	rows := make([]topicRow, 0, len(set.Topics))
	for _, value := range set.Topics {
		row, err := encodeTopicRow(value)
		if err != nil {
			return ErrInvalid
		}
		row.CreatedAt = set.GeneratedAt
		rows = append(rows, row)
	}
	return r.Transaction(ctx, func(tx *MySQL) error {
		var projectRowValue projectRow
		if err := tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("owner_id = ? AND project_id = ? AND deleted_at IS NULL", set.Scope.OwnerID, set.Scope.ProjectID).
			Take(&projectRowValue).Error; err != nil {
			return err
		}
		var versionRowValue projectVersionRow
		if err := tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("project_id = ? AND version_id = ? AND deleted_at IS NULL", set.Scope.ProjectID, set.Scope.VersionID).
			Take(&versionRowValue).Error; err != nil {
			return err
		}
		if versionRowValue.Status != p.Ready {
			return ErrNotReady
		}
		if err := tx.validateTopicEvidence(ctx, set); err != nil {
			return err
		}
		counts := map[string]json.RawMessage{}
		if len(versionRowValue.Counts) > 0 && json.Unmarshal(versionRowValue.Counts, &counts) != nil {
			return ErrIntegrity
		}
		generations := map[string]topicGenerationMarker{}
		if raw := counts[topicGenerationCountsKey]; len(raw) > 0 {
			if json.Unmarshal(raw, &generations) != nil || generations == nil {
				return ErrIntegrity
			}
		}
		if _, exists := generations[set.Profile.ID()]; exists {
			return ErrConflict
		}
		for _, row := range rows {
			if err := tx.db.WithContext(ctx).Create(&row).Error; err != nil {
				if errors.Is(err, gorm.ErrDuplicatedKey) {
					return ErrConflict
				}
				return err
			}
		}
		generations[set.Profile.ID()] = topicGenerationMarker{
			Protocol: topic.TopicProtocol, Profile: set.Profile, Status: set.Status,
			TopicsHash: set.TopicsHash, TopicCount: len(set.Topics),
			GeneratedAt: set.GeneratedAt, ModelCalls: set.ModelCalls, Input: set.Input,
		}
		encodedGenerations, err := json.Marshal(generations)
		if err != nil {
			return err
		}
		counts[topicGenerationCountsKey] = encodedGenerations
		encodedCounts, err := json.Marshal(counts)
		if err != nil {
			return err
		}
		result := tx.db.WithContext(ctx).Model(&projectVersionRow{}).
			Where("project_id = ? AND version_id = ? AND status = ?", set.Scope.ProjectID, set.Scope.VersionID, p.Ready).
			Updates(map[string]any{"counts": string(encodedCounts)})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrIntegrity
		}
		return nil
	})
}

func (tx *MySQL) validateTopicEvidence(ctx context.Context, set topic.TopicSet) error {
	type authoritative struct {
		location p.SourceLocation
		file     p.ProjectFile
	}
	byChunk := map[string]authoritative{}
	for _, value := range set.Topics {
		for _, ref := range value.EvidenceRefs {
			auth, ok := byChunk[ref.ChunkID]
			if !ok {
				location, raw, err := tx.ReadReadyChunkSource(ctx, set.Scope, ref.ChunkID)
				if err != nil {
					return ErrIntegrity
				}
				file, err := tx.GetFile(ctx, set.Scope, location.FileID)
				if err != nil || file.Disposition != p.Included || location.ByteSpan.StartByte >= location.ByteSpan.EndByte || p.HashBytes(raw) != location.ContentHash {
					return ErrIntegrity
				}
				auth = authoritative{location: location, file: file}
				byChunk[ref.ChunkID] = auth
			}
			if !reflect.DeepEqual(auth.location, ref.Location) || d.SourceEvidenceID(set.Scope, auth.location) != ref.EvidenceID {
				return ErrIntegrity
			}
			status, kind := topic.ClassifySource(auth.file)
			if ref.Status != status || ref.Kind != kind {
				return ErrIntegrity
			}
		}
	}
	return nil
}
