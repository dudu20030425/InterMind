package factverification

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

const (
	answerDomain   = "fact-extraction-answer/v1\x00"
	claimDomain    = "fact-atomic-claim/v1\x00"
	envelopeDomain = "fact-extraction-envelope/v1\x00"
)

func digest(domain string, data []byte) string {
	h := sha256.New()
	_, _ = h.Write([]byte(domain))
	_, _ = h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}
func AnswerHash(answer string) (string, error) {
	if err := validateAnswer(answer); err != nil {
		return "", err
	}
	return digest(answerDomain, []byte(answer)), nil
}

// claimIdentity freezes field order/boundaries; ClaimID itself and semantic
// metadata are excluded. All InputRef fields, including AnswerHash, are covered.
type claimIdentity struct {
	InputRef   InputRef    `json:"input_ref"`
	Ordinal    int         `json:"ordinal"`
	QuoteSpans []QuoteSpan `json:"quote_spans"`
	ClaimText  string      `json:"claim_text"`
}

func GenerateClaimID(answer string, c AtomicClaim) (string, error) {
	if err := c.validateContent(answer); err != nil {
		return "", err
	}
	b, err := json.Marshal(claimIdentity{c.InputRef, c.Ordinal, c.QuoteSpans, c.ClaimText})
	if err != nil {
		return "", err
	}
	return "claim_" + digest(claimDomain, b), nil
}

// CanonicalEncode validates first, then encodes fixed structs in declaration
// order using encoding/json.Marshal: UTF-8, base-10 integers, JSON escaping
// (including HTML and U+2028/U+2029), no whitespace/newline. Array order is never
// changed. Nil collections are rejected; [] is encoded literally. Optional text
// is "", never null/omitted. All strings reject malformed UTF-8 before Marshal.
// Per-field/count limits bound intermediate allocation; escaped output has an
// independent 64 KiB cap. The exact bytes are frozen by golden tests.
func CanonicalEncode(answer string, e ExtractionEnvelope) ([]byte, error) {
	if err := e.Validate(answer); err != nil {
		return nil, err
	}
	b, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	if len(b) > MaxCanonicalBytes {
		return nil, fmt.Errorf("canonical encoding exceeds %d bytes", MaxCanonicalBytes)
	}
	return b, nil
}

// ContentHash covers the entire canonical envelope, including generated IDs,
// all declarations, preliminary reasoning and ordered entries. Raw Answer is
// represented by its validated hash; no self-referential digest field exists.
// Hashes are integrity checks, not signatures or authorization proofs.
func ContentHash(answer string, e ExtractionEnvelope) (string, error) {
	b, err := CanonicalEncode(answer, e)
	if err != nil {
		return "", err
	}
	return digest(envelopeDomain, b), nil
}
