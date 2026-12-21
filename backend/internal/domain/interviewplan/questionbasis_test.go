package interviewplan

import (
	"encoding/json"
	"errors"
	"os"
	"testing"

	d "ai-eino-interview-agent/internal/domain/coderag"
)

func TestGenerationProfileSeparatesEvidenceAndFullInputTokens(t *testing.T) {
	profile := GenerationProfile{
		Version: QuestionBasisProfile, InstructionVersion: QuestionInstructionID, InputPolicy: QuestionInputPolicy,
		ModelProfile: "fixture", MaxInputBytes: 100, InputBytes: 80, OutputBytes: 20,
		EvidenceTokenizer: d.TokensCounted, EvidenceTokenCount: 12, EvidenceTokenLimit: 50,
		FullInputTokenizer: d.TokensUnknown, FullInputTokenCount: nil, ChatCalls: 1,
	}
	if err := profile.Validate(); err != nil {
		t.Fatalf("valid profile rejected: %v", err)
	}
	profile.FullInputTokenizer = d.TokensCounted
	if err := profile.Validate(); !errors.Is(err, ErrQuestionBasisInvalid) {
		t.Fatalf("fabricated full-input tokenizer accepted: %v", err)
	}
}

func TestStage45HistoricalV2BasisJSONCompatibility(t *testing.T) {
	raw, err := os.ReadFile("../../../../Optimization02-Stage4.6-evidence/stage4.6-multiround.json")
	if err != nil {
		t.Fatal(err)
	}
	var historical struct {
		PublishedQ1 struct {
			Basis QuestionBasis `json:"Basis"`
		} `json:"published_q1"`
	}
	if err = json.Unmarshal(raw, &historical); err != nil {
		t.Fatal(err)
	}
	basis := historical.PublishedQ1.Basis
	if err = basis.Validate(); err != nil {
		t.Fatal(err)
	}
	if basis.BasisHash != "6a1e7ca11e6f8e32fc4047479ff9df21a97e1602f8e67c95f81cdacef9be7535" ||
		basis.Publication == nil || basis.Publication.Validate(basis) != nil {
		t.Fatal("historical basis hash or publication binding changed")
	}
	if len(basis.EvidenceRefs) != 1 || basis.EvidenceRefs[0].Roles != nil {
		t.Fatal("historical missing roles were fabricated")
	}
	encoded, err := json.Marshal(basis)
	if err != nil {
		t.Fatal(err)
	}
	if basis.contentHash() != basis.BasisHash || len(encoded) == 0 {
		t.Fatal("historical canonical hash changed")
	}
	t.Logf("STAGE52_FIX_HISTORICAL_BASIS hash=%s bytes=%d roles=%v", basis.BasisHash, len(encoded), basis.EvidenceRefs[0].Roles)
}
