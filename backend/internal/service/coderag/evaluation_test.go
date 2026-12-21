package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	"encoding/json"
	"math"
	"testing"
)

func TestEvaluationMath(t *testing.T) {
	g := EvaluationGold{Groups: [][]string{{"a", "b"}, {"c"}}, Roles: map[string][]d.EvidenceRole{"a": {d.Definition}, "b": {d.Condition}, "c": {d.Definition, d.Condition}}, Required: []d.EvidenceRole{d.Definition, d.Condition}}
	result, e := Evaluate(g, []RankedEvidence{{"wrong", true}, {"a", true}, {"c", false}}, 4)
	if e != nil {
		t.Fatal(e)
	}
	for _, pair := range [][2]float64{{*result.Recall, 2.0 / 3}, {*result.Precision, .5}, {*result.ReciprocalRank, .5}, {*result.BestGroupCoverage, 1}, {*result.RoleCoverage, 1}, {*result.ReadbackAccuracy, 2.0 / 3}} {
		if math.Abs(pair[0]-pair[1]) > 1e-12 {
			t.Fatal(result)
		}
	}
	other, _ := Evaluate(g, []RankedEvidence{{"b", true}}, 4)
	mrr := (*result.ReciprocalRank + *other.ReciprocalRank) / 2
	if mrr != .75 {
		t.Fatal(mrr)
	}
	actual, _ := json.Marshal(result)
	t.Logf("SYNTHETIC_METRICS=%s MRR=%g", actual, mrr)
	empty, _ := Evaluate(g, nil, 4)
	if *empty.Recall != 0 || *empty.Precision != 0 || *empty.ReciprocalRank != 0 || empty.ReadbackAccuracy != nil {
		t.Fatal(empty)
	}
	noGold, e := Evaluate(EvaluationGold{}, []RankedEvidence{{"x", true}}, 4)
	if e != nil || !noGold.NoGold || noGold.Recall != nil || noGold.Precision != nil || noGold.ReciprocalRank != nil || *noGold.ReadbackAccuracy != 1 {
		t.Fatal(noGold, e)
	}
	if _, e = Evaluate(g, []RankedEvidence{{"a", true}, {"a", true}}, 4); e == nil {
		t.Fatal("duplicate ranking")
	}
}
