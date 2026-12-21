package factverification

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// Fixed vectors independently computed by Python hashlib, not by the Go implementation.
const goldenAnswerHash = `cd6e0e9656067fb5d711b828051cd5d20a2440d6d1b5828988fdf47d5e84372f`
const goldenIdentity = `{"input_ref":{"owner":{"user_id":1,"report_id":2,"session_id":"session"},"attempt_id":"attempt","question_index":1,"dialogue_id":3,"answer_hash":"cd6e0e9656067fb5d711b828051cd5d20a2440d6d1b5828988fdf47d5e84372f"},"ordinal":0,"quote_spans":[{"start":0,"end":17}],"claim_text":"Go支持\u003c\u0026\u003e\n\"🙂"}`
const goldenClaimID = `claim_df21981cc48671915b5782e5275b1c1b5cdea7f6a1fd03ca98dc4239d638df39`
const goldenCanonical = `{"schema_version":"fact-extraction/v1","input_ref":{"owner":{"user_id":1,"report_id":2,"session_id":"session"},"attempt_id":"attempt","question_index":1,"dialogue_id":3,"answer_hash":"cd6e0e9656067fb5d711b828051cd5d20a2440d6d1b5828988fdf47d5e84372f"},"extraction_version":"extractor/v1","coverage":{"status":"declared_complete","reason":"模型声明；非证明"},"entries":[{"claim":{"claim_id":"claim_df21981cc48671915b5782e5275b1c1b5cdea7f6a1fd03ca98dc4239d638df39","ordinal":0,"input_ref":{"owner":{"user_id":1,"report_id":2,"session_id":"session"},"attempt_id":"attempt","question_index":1,"dialogue_id":3,"answer_hash":"cd6e0e9656067fb5d711b828051cd5d20a2440d6d1b5828988fdf47d5e84372f"},"quote_spans":[{"start":0,"end":17}],"legacy_quote":"Go支持\u003c\u0026\u003e\n\"🙂","claim_text":"Go支持\u003c\u0026\u003e\n\"🙂","claim_type":"definition","candidates":{"subject":"","relation":"","object":"","quantifier":""},"negation":"affirmed","conditions":{"status":"not_expressed","texts":[]},"version_context":{"status":"unknown","text":""},"comparison":"","formula":"","speech_act":"assertion","public_checkability":"public_technical","criticality":"core","extraction_version":"extractor/v1","model_declared_profile":""},"preliminary":{"verdict":"unknown","severity":"none","reason":"未核验","correction":""}}],"model_declared_profile":""}`
const goldenContentHash = `efa47e6d7a3eb6af2f26a72f3f85840a55a43bfac4646e118e75d6f621b9ac0d`

func TestCanonicalGolden(t *testing.T) {
	e := fixture(t, fixtureAnswer)
	b, err := CanonicalEncode(fixtureAnswer, e)
	if err != nil || string(b) != goldenCanonical {
		t.Fatalf("canonical mismatch: %s; %v", b, err)
	}
	if e.InputRef.AnswerHash != goldenAnswerHash || e.Entries[0].Claim.ClaimID != goldenClaimID {
		t.Fatal("identity golden mismatch")
	}
	identity, err := json.Marshal(claimIdentity{e.InputRef, 0, e.Entries[0].Claim.QuoteSpans, fixtureAnswer})
	if err != nil || string(identity) != goldenIdentity {
		t.Fatalf("identity bytes %s %v", identity, err)
	}
	h, err := ContentHash(fixtureAnswer, e)
	if err != nil || h != goldenContentHash {
		t.Fatal("content golden", h, err)
	}
	for i := 0; i < 3; i++ {
		again, err := CanonicalEncode(fixtureAnswer, e)
		if err != nil || !bytes.Equal(b, again) {
			t.Fatal("nondeterministic encoding", err)
		}
	}
	t.Logf("GOLDEN: answer=%s claim=%s content=%s bytes=%d", goldenAnswerHash, goldenClaimID, h, len(b))
	if !strings.Contains(string(b), `"texts":[]`) || !strings.Contains(string(b), `"subject":""`) {
		t.Fatal("empty encoding policy changed")
	}
}
func TestClaimIdentitySensitivity(t *testing.T) {
	e := fixture(t, fixtureAnswer)
	base := e.Entries[0].Claim
	want := base.ClaimID
	mutations := []struct {
		name   string
		change func(*AtomicClaim) string
	}{
		{"user", func(c *AtomicClaim) string { c.InputRef.Owner.UserID++; return fixtureAnswer }},
		{"report", func(c *AtomicClaim) string { c.InputRef.Owner.ReportID++; return fixtureAnswer }},
		{"session", func(c *AtomicClaim) string { c.InputRef.Owner.SessionID += "x"; return fixtureAnswer }},
		{"attempt", func(c *AtomicClaim) string { c.InputRef.AttemptID += "x"; return fixtureAnswer }},
		{"question", func(c *AtomicClaim) string { c.InputRef.QuestionIndex++; return fixtureAnswer }},
		{"dialogue", func(c *AtomicClaim) string { c.InputRef.DialogueID++; return fixtureAnswer }},
		{"answer", func(c *AtomicClaim) string {
			a := fixtureAnswer + "x"
			h, err := AnswerHash(a)
			if err != nil {
				t.Fatal(err)
			}
			c.InputRef.AnswerHash = h
			return a
		}},
		{"ordinal", func(c *AtomicClaim) string { c.Ordinal++; return fixtureAnswer }},
		{"span", func(c *AtomicClaim) string {
			c.QuoteSpans = []QuoteSpan{{2, 8}}
			c.LegacyQuote = "支持"
			return fixtureAnswer
		}},
		{"text", func(c *AtomicClaim) string { c.ClaimText += "x"; return fixtureAnswer }},
	}
	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			c := base
			a := tc.change(&c)
			id, err := GenerateClaimID(a, c)
			if err != nil || id == want {
				t.Fatal("identity insensitive", id, err)
			}
			if err := c.Validate(a); err == nil {
				t.Fatal("stale ID accepted")
			}
		})
	}
	a, b := base, base
	a.InputRef.Owner.SessionID = "ab"
	a.InputRef.AttemptID = "c"
	b.InputRef.Owner.SessionID = "a"
	b.InputRef.AttemptID = "bc"
	ai, ae := GenerateClaimID(fixtureAnswer, a)
	bi, be := GenerateClaimID(fixtureAnswer, b)
	if ae != nil || be != nil || ai == bi {
		t.Fatal("field boundary ambiguity", ae, be)
	}
	e.Entries[0].Claim.Comparison = "不同参考对象"
	id, err := GenerateClaimID(fixtureAnswer, e.Entries[0].Claim)
	if err != nil || id != want {
		t.Fatal("metadata changed identity", err)
	}
	h, err := ContentHash(fixtureAnswer, e)
	if err != nil || h == goldenContentHash {
		t.Fatal("metadata absent from integrity", err)
	}
	e = fixture(t, fixtureAnswer)
	e.Entries[0].Preliminary.Reason = "篡改理由"
	h, err = ContentHash(fixtureAnswer, e)
	if err != nil || h == goldenContentHash {
		t.Fatal("reason absent from integrity", err)
	}
	if h, err = ContentHash(fixtureAnswer+"x", e); err == nil || h != "" {
		t.Fatal("changed answer binding")
	}
}
func TestArrayOrderAndSpecialCharacters(t *testing.T) {
	e := fixture(t, fixtureAnswer)
	c := &e.Entries[0].Claim
	c.Conditions = Conditions{Expressed, []string{"a", "b"}}
	resign(t, fixtureAnswer, &e)
	h, err := ContentHash(fixtureAnswer, e)
	if err != nil {
		t.Fatal(err)
	}
	c.Conditions.Texts = []string{"b", "a"}
	h2, err := ContentHash(fixtureAnswer, e)
	if err != nil || h == h2 {
		t.Fatal("condition order lost", err)
	}
	e.Entries = append(e.Entries, e.Entries[0])
	e.Entries[1].Claim.Ordinal = 1
	e.Entries[1].Claim.ClaimText = "第二条"
	resign(t, fixtureAnswer, &e)
	h, err = ContentHash(fixtureAnswer, e)
	if err != nil {
		t.Fatal(err)
	}
	e.Entries[0], e.Entries[1] = e.Entries[1], e.Entries[0]
	if _, err = CanonicalEncode(fixtureAnswer, e); err == nil {
		t.Fatal("reorder without ordinal update accepted")
	}
	for i := range e.Entries {
		e.Entries[i].Claim.Ordinal = i
	}
	resign(t, fixtureAnswer, &e)
	h2, err = ContentHash(fixtureAnswer, e)
	if err != nil || h == h2 {
		t.Fatal("entry order lost", err)
	}
	e = fixture(t, fixtureAnswer)
	e.Entries[0].Claim.ClaimText = "\x00\t\r\\\"<&>\u2028\u2029"
	resign(t, fixtureAnswer, &e)
	b, err := CanonicalEncode(fixtureAnswer, e)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, []byte(`"claim_text":"\u0000\t\r\\\"\u003c\u0026\u003e\u2028\u2029"`)) {
		t.Fatalf("escape protocol changed: %s", b)
	}
}

const goldenEmptyCanonical = `{"schema_version":"fact-extraction/v1","input_ref":{"owner":{"user_id":1,"report_id":2,"session_id":"session"},"attempt_id":"attempt","question_index":1,"dialogue_id":3,"answer_hash":"cd6e0e9656067fb5d711b828051cd5d20a2440d6d1b5828988fdf47d5e84372f"},"extraction_version":"extractor/v1","coverage":{"status":"no_checkable_claims","reason":"模型声明；非证明"},"entries":[],"model_declared_profile":""}`
const goldenEmptyHash = "267745f83753f233f50242e03a55741d4bfbb76817f1c0c9fc1cbbec24f8b720"

func TestEmptyEnvelopeGolden(t *testing.T) {
	e := fixture(t, fixtureAnswer)
	e.Entries = []ExtractionEntry{}
	e.Coverage.Status = NoCheckableClaims
	b, err := CanonicalEncode(fixtureAnswer, e)
	if err != nil || string(b) != goldenEmptyCanonical {
		t.Fatalf("empty golden %s %v", b, err)
	}
	h, err := ContentHash(fixtureAnswer, e)
	if err != nil || h != goldenEmptyHash {
		t.Fatal("empty hash", h, err)
	}
}
