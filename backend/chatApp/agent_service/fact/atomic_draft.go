package fact

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"ai-eino-interview-agent/chatApp/agent_service/structured"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

const (
	MaxAtomicInputBytes  = 32 << 10 // User JSON only; excludes system instruction.
	MaxAtomicOutputBytes = 32 << 10
	MaxAtomicHistory     = 5
)

// Draft types expose only model-supplied semantics. Business identities,
// offsets, protocol versions and model runtime identity are never model fields.
type DraftAssessment struct {
	CoverageStatus string       `json:"coverage_status"`
	CoverageReason string       `json:"coverage_reason"`
	Claims         []DraftClaim `json:"claims"`
}

// DraftAssessmentV2 is deliberately separate from the frozen V1 decoder. It
// keeps every extraction field while replacing model-declared
// public_checkability with an explicit V2 evidence-scope candidate.
type DraftAssessmentV2 struct {
	CoverageStatus string         `json:"coverage_status"`
	CoverageReason string         `json:"coverage_reason"`
	Claims         []DraftClaimV2 `json:"claims"`
}

type DraftClaimV2 struct {
	Quotes              []DraftQuote `json:"quotes"`
	Claim               string       `json:"claim"`
	ClaimType           string       `json:"claim_type"`
	Subject             string       `json:"subject"`
	Relation            string       `json:"relation"`
	Object              string       `json:"object"`
	Quantifier          string       `json:"quantifier"`
	Negation            string       `json:"negation"`
	ConditionStatus     string       `json:"condition_status"`
	ConditionTexts      []string     `json:"condition_texts"`
	VersionStatus       string       `json:"version_status"`
	VersionText         string       `json:"version_text"`
	ComparisonText      string       `json:"comparison_text"`
	FormulaText         string       `json:"formula_text"`
	SpeechAct           string       `json:"speech_act"`
	VerificationScope   string       `json:"verification_scope"`
	EvidenceDomains     []string     `json:"evidence_domains"`
	ImportanceHint      string       `json:"importance_hint"`
	PreliminaryVerdict  string       `json:"preliminary_verdict"`
	PreliminarySeverity string       `json:"preliminary_severity"`
	Reason              string       `json:"reason"`
	Correction          string       `json:"correction"`
}
type DraftQuote struct {
	Quote      string `json:"quote"`
	Occurrence string `json:"occurrence"`
}
type DraftClaim struct {
	Quotes              []DraftQuote `json:"quotes"`
	Claim               string       `json:"claim"`
	ClaimType           string       `json:"claim_type"`
	Subject             string       `json:"subject"`
	Relation            string       `json:"relation"`
	Object              string       `json:"object"`
	Quantifier          string       `json:"quantifier"`
	Negation            string       `json:"negation"`
	ConditionStatus     string       `json:"condition_status"`
	ConditionTexts      []string     `json:"condition_texts"`
	VersionStatus       string       `json:"version_status"`
	VersionText         string       `json:"version_text"`
	ComparisonText      string       `json:"comparison_text"`
	FormulaText         string       `json:"formula_text"`
	SpeechAct           string       `json:"speech_act"`
	PublicCheckability  string       `json:"public_checkability"`
	ImportanceHint      string       `json:"importance_hint"`
	PreliminaryVerdict  string       `json:"preliminary_verdict"`
	PreliminarySeverity string       `json:"preliminary_severity"`
	Reason              string       `json:"reason"`
	Correction          string       `json:"correction"`
}

// BuildAtomicExtractionInput keeps the last five ordered turns. Existing
// persistence builds history in ascending question order; no sorting is done
// here. Callers must not mutate input concurrently. No server identity is sent.
func BuildAtomicExtractionInput(input intervieweval.AssessmentInput) ([]byte, error) {
	prepared, err := prepareAtomicExtractionInput(input)
	if err != nil {
		return nil, err
	}
	return marshalAtomicExtractionInput(prepared)
}

func prepareAtomicExtractionInput(input intervieweval.AssessmentInput) (intervieweval.AssessmentInput, error) {
	if err := input.Validate(); err != nil {
		return intervieweval.AssessmentInput{}, fmt.Errorf("atomic input: %w", err)
	}
	if _, err := fv.AnswerHash(input.Answer); err != nil {
		return intervieweval.AssessmentInput{}, fmt.Errorf("atomic input answer: %w", err)
	}
	for _, field := range []struct{ name, value string }{{"question", input.Question}, {"domain", input.Domain}, {"difficulty", input.Difficulty}} {
		if !utf8.ValidString(field.value) {
			return intervieweval.AssessmentInput{}, fmt.Errorf("atomic input %s: invalid UTF-8", field.name)
		}
	}
	start := len(input.History) - MaxAtomicHistory
	if start < 0 {
		start = 0
	}
	history := input.History[start:]
	for i, turn := range history {
		if !utf8.ValidString(turn.Question) || !utf8.ValidString(turn.Answer) {
			return intervieweval.AssessmentInput{}, fmt.Errorf("atomic input history[%d]: invalid UTF-8", i)
		}
	}
	input.History = append([]intervieweval.DialogueTurn{}, history...)
	// Sum raw bytes before Marshal as a lower bound, limiting intermediate
	// allocation even for directly supplied oversized strings. Escapes are checked
	// against the actual serialized limit below.
	remaining := MaxAtomicInputBytes
	consume := func(s string) bool {
		if len(s) > remaining {
			return false
		}
		remaining -= len(s)
		return true
	}
	if !consume(input.Question) || !consume(input.Answer) || !consume(input.Domain) || !consume(input.Difficulty) {
		return intervieweval.AssessmentInput{}, fmt.Errorf("atomic input: capacity exceeded")
	}
	for _, turn := range input.History {
		if !consume(turn.Question) || !consume(turn.Answer) {
			return intervieweval.AssessmentInput{}, fmt.Errorf("atomic input: capacity exceeded")
		}
	}
	return input, nil
}

func marshalAtomicExtractionInput(value any) ([]byte, error) {
	b, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("atomic input: JSON encode failed")
	}
	if len(b) > MaxAtomicInputBytes {
		return nil, fmt.Errorf("atomic input: serialized capacity exceeded")
	}
	return b, nil
}

// DecodeAtomicDraft supplements the legacy decoder only at this entry point.
// Syntax/schema failure always returns zero; no JSON extraction or repair.
func DecodeAtomicDraft(raw string) (DraftAssessment, error) {
	return decodeAtomicDraftObject[DraftAssessment](raw)
}

func DecodeAtomicDraftV2(raw string) (DraftAssessmentV2, error) {
	return decodeAtomicDraftObject[DraftAssessmentV2](raw)
}

func decodeAtomicDraftObject[T any](raw string) (T, error) {
	var zero T
	if len(raw) > MaxAtomicOutputBytes || strings.TrimSpace(raw) == "" {
		return zero, fmt.Errorf("atomic draft: empty or oversized output")
	}
	if !utf8.ValidString(raw) {
		return zero, fmt.Errorf("atomic draft: invalid UTF-8")
	}
	if !json.Valid([]byte(raw)) {
		return zero, fmt.Errorf("atomic draft: invalid JSON")
	}
	if !validAtomicSurrogates(raw) {
		return zero, fmt.Errorf("atomic draft: invalid Unicode surrogate")
	}
	draft, err := structured.DecodeObject[T](raw)
	if err != nil {
		// The old decoder includes untrusted unknown keys in errors. Do not wrap
		// or expose it through this new boundary.
		return zero, fmt.Errorf("atomic draft: strict JSON schema rejected")
	}
	return draft, nil
}

// raw is already syntactically valid UTF-8 JSON. Only genuine \u escapes inside
// strings are examined; escaped literal backslashes are skipped as a pair.
// JSON permits lone UTF-16 surrogates but Go replaces them, so reject them here.
func validAtomicSurrogates(raw string) bool {
	inString := false
	for i := 0; i < len(raw); i++ {
		if raw[i] == '"' {
			inString = !inString
			continue
		}
		if !inString || raw[i] != '\\' {
			continue
		}
		if raw[i+1] != 'u' {
			i++
			continue
		}
		x, _ := strconv.ParseUint(raw[i+2:i+6], 16, 16)
		if x >= 0xDC00 && x <= 0xDFFF {
			return false
		}
		if x >= 0xD800 && x <= 0xDBFF {
			if i+12 > len(raw) || raw[i+6:i+8] != "\\u" {
				return false
			}
			y, _ := strconv.ParseUint(raw[i+8:i+12], 16, 16)
			if y < 0xDC00 || y > 0xDFFF {
				return false
			}
			i += 6
		}
		i += 5
	}
	return true
}
