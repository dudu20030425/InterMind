package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	"reflect"
	"testing"
)

func rrfNode(id string, v, k, s int, exact bool) d.HybridCandidate {
	c := d.HybridCandidate{ChunkID: id, ExactTarget: exact}
	if v > 0 {
		c.Vector = &d.VectorVote{Rank: v}
	}
	if k > 0 {
		c.Keyword = &d.KeywordVote{Rank: k}
	}
	if s > 0 {
		c.Symbol = &d.SymbolVote{Rank: s}
	}
	return c
}
func rrfIDs(c []d.HybridCandidate) []string {
	out := []string{}
	for _, n := range c {
		out = append(out, n.ChunkID)
	}
	return out
}
func TestStage34RRF(t *testing.T) {
	cases := []struct {
		name string
		in   []d.HybridCandidate
		want []string
	}{
		{"hand_math", []d.HybridCandidate{rrfNode("A", 1, 3, 0, false), rrfNode("B", 2, 1, 1, false), rrfNode("C", 0, 2, 3, false), rrfNode("D", 3, 0, 0, false), rrfNode("E", 0, 0, 2, false)}, []string{"B", "A", "C", "E", "D"}},
		{"one_lane", []d.HybridCandidate{rrfNode("a", 2, 0, 0, false), rrfNode("b", 1, 0, 0, false)}, []string{"b", "a"}},
		{"two_lane", []d.HybridCandidate{rrfNode("a", 1, 0, 0, false), rrfNode("b", 2, 1, 0, false)}, []string{"b", "a"}},
		{"empty", nil, []string{}},
		{"exact_tie", []d.HybridCandidate{rrfNode("a", 1, 2, 3, false), rrfNode("z", 3, 1, 2, true), rrfNode("b", 2, 3, 1, false)}, []string{"z", "a", "b"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, e := RankRRF(tc.in)
			if e != nil || !reflect.DeepEqual(rrfIDs(out), tc.want) {
				t.Fatal(out, e)
			}
			if tc.name == "hand_math" {
				want := map[string][3]float64{"A": {1.0 / 61, 1.0 / 63, 0}, "B": {1.0 / 62, 1.0 / 61, 1.0 / 61}, "C": {0, 1.0 / 62, 1.0 / 63}, "D": {1.0 / 63, 0, 0}, "E": {0, 0, 1.0 / 62}}
				for _, c := range out {
					w := want[c.ChunkID]
					if c.Contributions.Vector != w[0] || c.Contributions.Keyword != w[1] || c.Contributions.Symbol != w[2] || c.RRFScore != w[0]+w[1]+w[2] {
						t.Fatal("hand math", c, w)
					}
				}
			}
			for n, c := range out {
				if c.RRFRank != n+1 || c.RRFScore != c.Contributions.Vector+c.Contributions.Keyword+c.Contributions.Symbol {
					t.Fatal(c)
				}
			}
			for i, j := 0, len(tc.in)-1; i < j; i, j = i+1, j-1 {
				tc.in[i], tc.in[j] = tc.in[j], tc.in[i]
			}
			again, e := RankRRF(tc.in)
			if e != nil || !reflect.DeepEqual(out, again) {
				t.Fatal("unstable", out, again, e)
			}
		})
	}
	for _, bad := range [][]d.HybridCandidate{{rrfNode("a", 0, 0, 0, false)}, {rrfNode("a", 13, 0, 0, false)}, {rrfNode("a", 1, 0, 0, false), rrfNode("a", 2, 0, 0, false)}, {{ChunkID: "a", Symbol: &d.SymbolVote{Rank: 0}}}} {
		if _, e := RankRRF(bad); e == nil {
			t.Fatal("invalid union accepted")
		}
	}
}
func TestStage34Seeds(t *testing.T) {
	in := []d.HybridCandidate{}
	for i, id := range []string{"a", "b", "c", "d", "e", "f"} {
		in = append(in, rrfNode(id, i+1, 0, 0, i >= 3))
	}
	ranked, e := RankRRF(in)
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		k   int
		ids []string
	}{{0, []string{}}, {1, []string{"d"}}, {2, []string{"d", "e"}}, {3, []string{"a", "d", "e"}}, {6, []string{"a", "b", "c", "d", "e", "f"}}, {8, []string{"a", "b", "c", "d", "e", "f"}}} {
		t.Run(string(rune('0'+tc.k)), func(t *testing.T) {
			got, e := SelectSeeds(ranked, tc.k)
			if e != nil || !reflect.DeepEqual(rrfIDs(got), tc.ids) {
				t.Fatal(got, e)
			}
			for n, c := range got {
				if c.SeedRank != n+1 || c.RRFScore != ranked[c.RRFRank-1].RRFScore {
					t.Fatal(c)
				}
			}
		})
	}
	if ranked[0].SeedRank != 0 {
		t.Fatal("input mutated")
	}
	if _, e := SelectSeeds(ranked, 9); e == nil {
		t.Fatal("budget")
	}
	ranked[0].RRFRank = 2
	if _, e := SelectSeeds(ranked, 2); e == nil {
		t.Fatal("rank")
	}
}

func TestStage34RRFUnionBounds(t *testing.T) {
	oversized := make([]d.HybridCandidate, 33)
	if _, e := RankRRF(oversized); e == nil {
		t.Fatal("union cap")
	}
	a, b := rrfNode("a", 1, 0, 0, false), rrfNode("b", 2, 0, 0, false)
	b.Scope.OwnerID = 1
	if _, e := RankRRF([]d.HybridCandidate{a, b}); e == nil {
		t.Fatal("mixed scopes")
	}
}
