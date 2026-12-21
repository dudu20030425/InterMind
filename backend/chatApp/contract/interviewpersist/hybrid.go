package interviewpersist

import (
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
)

const HybridAssessmentV2 uint16 = 2

type HybridPolicyBinding struct {
	RunID           uint64
	Version, Digest string
	Eligible        []int
	FactRouting     []strategy.FactRoutingSignal
}

func MarshalHybrid(a AssessmentDTO) ([]byte, error) {
	if a.SchemaVersion != HybridAssessmentV2 {
		return nil, fmt.Errorf("hybrid assessment version")
	}
	legacy := a
	legacy.SchemaVersion = SchemaV1
	if err := checkValue(reflect.ValueOf(legacy), 0); err != nil {
		return nil, err
	}
	if err := validateAssessmentLocal(legacy); err != nil {
		return nil, err
	}
	data, err := json.Marshal(a)
	if len(data) > MaxAssessmentBytes {
		return nil, fmt.Errorf("hybrid assessment too large")
	}
	return data, err
}
func DecodeHybrid(data []byte) (AssessmentDTO, error) {
	var a AssessmentDTO
	if len(data) > MaxAssessmentBytes {
		return a, fmt.Errorf("hybrid assessment capacity")
	}
	if err := decodeStrict(data, reflect.ValueOf(&a).Elem()); err != nil {
		return a, err
	}
	_, err := MarshalHybrid(a)
	return a, err
}
func HashHybrid(a AssessmentDTO) (string, error) {
	data, err := MarshalHybrid(a)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(append([]byte("hybrid-assessment/v2\x00"), data...))), nil
}
func validateHybridAssessment(a AssessmentDTO, sources SourceData) error {
	if _, err := MarshalHybrid(a); err != nil {
		return err
	}
	input, err := ResolveInput(a.Scope, a.Input, sources)
	if err != nil {
		return err
	}
	if a.Fact.Value != nil {
		if err = a.Fact.Value.Validate(input.Answer); err != nil {
			return err
		}
	}
	var binding *HybridPolicyBinding
	for i := range sources.HybridPolicies {
		if sources.HybridPolicies[i].RunID == a.RunID {
			if binding != nil {
				return fmt.Errorf("duplicate hybrid binding")
			}
			binding = &sources.HybridPolicies[i]
		}
	}
	if binding == nil || binding.Version != strategy.HybridPolicyV1 || !validHash(binding.Digest) {
		return fmt.Errorf("missing hybrid policy binding")
	}
	if a.Decision != nil {
		decision, e := strategy.RouteHybrid(context.Background(), strategy.Request{
			Input: input, Assessment: asParallel(a), Budget: a.Decision.Budget,
			FactRouting: binding.FactRouting,
		}, binding.Eligible)
		if e != nil || !reflect.DeepEqual(decision, a.Decision.Decision) {
			return fmt.Errorf("hybrid decision replay mismatch")
		}
	}
	return nil
}
