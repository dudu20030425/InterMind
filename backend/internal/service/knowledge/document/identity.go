package document

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

func contentHash(text string) domain.ContentHash {
	h := sha256.Sum256([]byte(text))
	return domain.ContentHash(hex.EncodeToString(h[:]))
}

func identity(fields ...string) (string, error) {
	b, err := CanonicalEncode(fields)
	if err != nil {
		return "", err
	}
	return string(contentHash(string(b))), nil
}

func documentID(s domain.KnowledgeScope, sourceID string) (domain.DocumentID, error) {
	id, err := identity("document-v1", string(s.Type), s.KnowledgeBaseID,
		strconv.FormatUint(s.OwnerID, 10), s.ProjectID, sourceID)
	return domain.DocumentID(id), err
}

func versionID(doc domain.DocumentID, revision string, hash domain.ContentHash) (domain.VersionID, error) {
	id, err := identity("version-v1", string(doc), revision, string(hash))
	return domain.VersionID(id), err
}

func chunkID(version domain.VersionID, splitter string, index int64, hash domain.ContentHash) (domain.ChunkID, error) {
	if index < 0 {
		return "", ErrInput
	}
	id, err := identity("chunk-v1", string(version), splitter, strconv.FormatInt(index, 10), string(hash))
	return domain.ChunkID(id), err
}
