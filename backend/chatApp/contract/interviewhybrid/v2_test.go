package interviewhybrid

import (
	"strings"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
)

func TestVerificationDetailV2RoundTrip(t *testing.T) {
	claimID := "claim-v2"
	payload := PayloadV2{
		SchemaVersion: SchemaV2, StrategyVersion: strategy.HybridPolicyV1,
		InputRef: fv.InputRef{
			Owner:     fv.OwnerScope{UserID: 1, ReportID: 2, SessionID: "session"},
			AttemptID: "attempt", QuestionIndex: 1, DialogueID: 1,
		},
		Envelope: fact.VerificationEnvelopeV2{
			SchemaVersion: fv.FusionV2,
			Claims: []fact.ClaimVerificationV2{{
				AtomicClaim: fv.AtomicClaim{ClaimID: claimID, ClaimText: "claim"},
			}},
		},
		FactIndexToClaimID: []string{claimID},
		Eligible:           []int{},
	}
	data, err := EncodeV2(payload)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeV2(data)
	if err != nil || decoded.SchemaVersion != SchemaV2 ||
		decoded.FactIndexToClaimID[0] != claimID ||
		DigestV2(data) == Digest(data) {
		t.Fatalf("V2 codec: %v %+v", err, decoded)
	}
	payload.SchemaVersion = SchemaV1
	if _, err := EncodeV2(payload); err == nil {
		t.Fatal("V2 codec accepted V1 schema")
	}
	if _, err := DecodeV2([]byte(strings.Replace(string(data), SchemaV2, SchemaV1, 1))); err == nil {
		t.Fatal("V2 decoder accepted relabeled V1 schema")
	}
}

func TestVerificationDetailV2AllowsOnlyFailedNoEnvelope(t *testing.T) {
	answer := "standard attention denominator is sqrt(d_k)"
	hash, err := fv.AnswerHash(answer)
	if err != nil {
		t.Fatal(err)
	}
	ref := fv.InputRef{
		Owner:     fv.OwnerScope{UserID: 1, ReportID: 2, SessionID: "session"},
		AttemptID: "attempt", QuestionIndex: 1, DialogueID: 1, AnswerHash: hash,
	}
	failed := p.RoleDTO[ie.FactAssessment]{
		Status: "failed",
		Error: &p.ErrorDTO{
			Stage: p.StageFact, Category: "execution", SafeMessage: "extraction failed",
		},
	}
	payload := PayloadV2{
		SchemaVersion: SchemaV2, StrategyVersion: strategy.HybridPolicyV1,
		InputRef: ref, Fact: failed, FactIndexToClaimID: []string{}, Eligible: []int{},
	}
	payload.ProjectionHash = ProjectionHashV2(failed)
	data, err := EncodeV2(payload)
	if err != nil || payload.HasEnvelope() {
		t.Fatalf("failed no-envelope encode: %v has=%t", err, payload.HasEnvelope())
	}
	decoded, err := DecodeV2(data)
	if err != nil {
		t.Fatal(err)
	}
	input := ie.AssessmentInput{QuestionIndex: 1, Question: "q", Answer: answer, Domain: "Python", Difficulty: "advanced", History: []ie.DialogueTurn{}}
	if err = decoded.Validate(p.Scope{UserID: 1, ReportID: 2, SessionID: "session"}, "attempt", input, 1, failed); err != nil {
		t.Fatalf("failed no-envelope validate: %v", err)
	}

	success := p.RoleDTO[ie.FactAssessment]{
		Status: "succeeded",
		Value:  &ie.FactAssessment{Status: ie.FactStatusCompleted, Claims: []ie.FactCheckResult{}},
	}
	invalid := payload
	invalid.Fact = success
	invalid.ProjectionHash = ProjectionHashV2(success)
	if _, err = EncodeV2(invalid); err == nil {
		t.Fatal("success without envelope accepted")
	}

	partial := payload
	partial.Envelope.InputRef = ref
	if _, err = EncodeV2(partial); err != nil {
		t.Fatal(err)
	}
	if err = partial.Validate(p.Scope{UserID: 1, ReportID: 2, SessionID: "session"}, "attempt", input, 1, failed); err == nil {
		t.Fatal("partial envelope treated as legitimate absence")
	}
}
