package coderag

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestKeywordTermsAndBoundaries(t *testing.T) {
	q := vectorRequest()
	q.Keywords = []string{"saveAnswer", "saveAnswer", "save", "answer", "save_answer", "HTTPServer2", "internal/service/a.go", "保存答案"}
	terms := keywordTerms(q)
	for _, term := range terms {
		if term.Text == "save" || term.Text == "answer" {
			t.Fatal("duplicate components", terms)
		}
	}
	if got := identifierParts("HTTPServer2_saveAnswer"); !reflect.DeepEqual(got, []string{"http", "server", "2", "save", "answer"}) {
		t.Fatal(got)
	}
	for _, test := range []struct {
		query, body, kind string
		match             bool
	}{{"save", "unsaved", "", false}, {"save", "saveAnswer", "component", true}, {"saveAnswer", "saveAnswer()", "identifier", true}, {"HTTPServer2", "http_server_2()", "component", true}, {"保存答案", "这里保存答案并返回", "han_phrase", true}, {"saveAnswer", "SaveAnswer()", "identifier", true}, {"e.saveAnswer", "e.saveAnswer(ctx)", "identifier", true}} {
		q.Keywords = []string{test.query}
		score, reasons := keywordScore([]byte(test.body), "a.go", keywordTerms(q))
		if (score > 0) != test.match {
			t.Fatal(test, score, reasons)
		}
		if test.match && reasons[0].Kind != test.kind {
			t.Fatal(test, reasons)
		}
	}
	q.Keywords = []string{"a.go"}
	score, why := keywordScore([]byte("package p"), "internal/a.go", keywordTerms(q))
	if score != 2 || why[0].Kind != "path" {
		t.Fatal(score, why)
	}
	q.Keywords = []string{"how", "the", "什么"}
	if keywordTerms(q) != nil {
		t.Fatal("generic-only terms should skip")
	}
}
func TestKeywordScoringFormula(t *testing.T) {
	q := vectorRequest()
	q.Keywords = []string{"saveAnswer"}
	terms := keywordTerms(q)
	score, _ := keywordScore([]byte("saveAnswer"), "a.go", terms)
	want := 2 / (1 + 10.0/4096)
	if math.Abs(score-want) > 1e-12 {
		t.Fatal(score, want)
	}
	repeated, _ := keywordScore([]byte(strings.Repeat("saveAnswer ", 50)), "a.go", terms)
	long, _ := keywordScore([]byte("saveAnswer"+strings.Repeat(" ", 4096)), "a.go", terms)
	if repeated <= score || repeated >= 2*score || long >= score {
		t.Fatal(score, repeated, long)
	}
	q.Keywords = []string{"saveAnswer", "save", "answer", "saveAnswer"}
	duplicate, _ := keywordScore([]byte("saveAnswer"), "a.go", keywordTerms(q))
	if duplicate != score {
		t.Fatal(score, duplicate)
	}
	t.Logf("keyword actual example: single=%0.12f repeated50=%0.12f padded=%0.12f", score, repeated, long)
}

// A normalized root casts one vote across input paths and case variants.
func TestKeywordNormalizedVariants(t *testing.T) {
	q := vectorRequest()
	q.Keywords = []string{"saveAnswer"}
	want := keywordTerms(q)
	body := []byte("save_answer()")
	wantScore, _ := keywordScore(body, "a.go", want)
	if len(want) != 1 || !reflect.DeepEqual(want[0].Parts, []string{"save", "answer"}) || wantScore <= 0 {
		t.Fatal("baseline", want, wantScore)
	}
	variants := [][]string{{"saveAnswer"}, {"saveAnswer", "saveanswer"}, {"saveanswer", "saveAnswer"}, {"saveAnswer", "SAVEANSWER"}, {"SAVEANSWER", "saveAnswer"}, {"saveAnswer", "saveanswer", "SAVEANSWER", "saveAnswer"}}
	for _, mode := range []string{"keywords", "semantic"} {
		t.Run(mode, func(t *testing.T) {
			for _, words := range variants {
				t.Run(strings.Join(words, "+"), func(t *testing.T) {
					q := vectorRequest()
					if mode == "semantic" {
						q.Keywords = nil
						q.SemanticQuery = strings.Join(words, " ")
					} else {
						q.Keywords = words
					}
					terms := keywordTerms(q)
					score, reasons := keywordScore(body, "a.go", terms)
					t.Logf("mode=%s words=%q terms=%+v score=%.12f reasons=%+v", mode, words, terms, score, reasons)
					if !reflect.DeepEqual(terms, want) {
						t.Errorf("terms=%+v want=%+v", terms, want)
					}
					if math.Abs(score-wantScore) > 1e-12 || len(reasons) != 1 || reasons[0].Kind != "component" {
						t.Errorf("score=%.12f want=%.12f reasons=%+v", score, wantScore, reasons)
					}
				})
			}
		})
	}
}

func TestKeywordNormalizationSplitSelection(t *testing.T) {
	for _, test := range []struct {
		name  string
		words []string
		parts [][]string
		want  []string
		body  string
	}{
		{"acronym", []string{"HTTPServer", "HttpServer", "Httpserver"}, [][]string{{"http", "server"}, {"http", "server"}, {"httpserver"}}, []string{"http", "server"}, "http_server()"},
		{"more_components", []string{"ABcD", "AbCD", "Abcd"}, [][]string{{"a", "bc", "d"}, {"ab", "cd"}, {"abcd"}}, []string{"a", "bc", "d"}, "a_bc_d()"},
		{"equal_count_lexical_tie", []string{"ABc", "AbC", "Abc"}, [][]string{{"a", "bc"}, {"ab", "c"}, {"abc"}}, []string{"a", "bc"}, "a_bc()"},
	} {
		t.Run(test.name, func(t *testing.T) {
			for i, word := range test.words {
				actual := identifierParts(word)
				t.Logf("identifierParts(%q)=%q", word, actual)
				if !reflect.DeepEqual(actual, test.parts[i]) {
					t.Fatalf("parts=%q want=%q", actual, test.parts[i])
				}
				q := vectorRequest()
				q.Keywords = []string{word}
				terms := keywordTerms(q)
				if len(terms) != 1 || !reflect.DeepEqual(terms[0].Parts, actual) {
					t.Fatalf("single variant changed: %+v", terms)
				}
			}
			var firstScore float64
			for n, order := range [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
				q := vectorRequest()
				q.Keywords = []string{test.words[order[0]], test.words[order[1]], test.words[order[2]]}
				terms := keywordTerms(q)
				score, _ := keywordScore([]byte(test.body), "a.go", terms)
				t.Logf("order=%q terms=%+v score=%.12f", q.Keywords, terms, score)
				if len(terms) != 1 || !reflect.DeepEqual(terms[0].Parts, test.want) {
					t.Errorf("terms=%+v want one root with parts=%q", terms, test.want)
				}
				if n == 0 {
					firstScore = score
				}
				if score <= 0 || math.Abs(score-firstScore) > 1e-12 {
					t.Errorf("order-dependent score=%.12f first=%.12f", score, firstScore)
				}
			}
		})
	}
}

func TestKeywordNormalizedRedundantComponents(t *testing.T) {
	q := vectorRequest()
	q.Keywords = []string{"saveAnswer"}
	want := keywordTerms(q)
	q.Keywords = []string{"saveAnswer", "saveanswer", "SAVEANSWER", "save", "answer"}
	terms := keywordTerms(q)
	if !reflect.DeepEqual(terms, want) {
		t.Errorf("redundant components: %+v want=%+v", terms, want)
	}
	for _, body := range []string{"saveAnswer()", "save_answer()", "saveAnswer save_answer()", "unsaved"} {
		before, _ := keywordScore([]byte(body), "a.go", want)
		after, _ := keywordScore([]byte(body), "a.go", terms)
		t.Logf("body=%q baseline=%.12f variants=%.12f", body, before, after)
		if before != after {
			t.Errorf("body=%q score=%v want=%v", body, after, before)
		}
	}
}
