package main

import (
	"math"
	"testing"
)

const auto = `{"events":[
{"tStartMs":0,"dDurationMs":9000},
{"tStartMs":1000,"dDurationMs":7000,"segs":[{"utf8":"marie"},{"utf8":" thérèse","tOffsetMs":500},{"utf8":" ne","tOffsetMs":900},{"utf8":" jurez","tOffsetMs":1100}]},
{"tStartMs":2500,"dDurationMs":10,"segs":[{"utf8":"\n"}]},
{"tStartMs":2600,"dDurationMs":5000,"segs":[{"utf8":"pas"},{"utf8":" marie","tOffsetMs":3000},{"utf8":" thérèse","tOffsetMs":3400}]},
{"tStartMs":9000,"dDurationMs":1000,"segs":[{"utf8":"[Musique]"}]}]}`

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestFind(t *testing.T) {
	words, err := parseSubs([]byte(auto))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		expr string
		want []clip
	}{
		{"Marie.THERESE ne jurez pas", []clip{{span{1, 4.1}, 2.6, "marie thérèse ne jurez pas"}}}, // sur deux lignes
		{"thérèse", []clip{{span{1.5, 1.9}, 1.5, "thérèse"}, {span{6, 7.5}, 6, "thérèse"}}},
		{" jur", []clip{{span{2.1, 2.6}, 2.1, "jurez"}}}, // mot entier, sans le précédent
		{"musique", nil},
		{"x*", nil},
	} {
		re, err := compile(tc.expr)
		if err != nil {
			t.Fatal(err)
		}
		got := find(words, re)
		if len(got) != len(tc.want) {
			t.Errorf("find(%q) = %v, want %v", tc.expr, got, tc.want)
			continue
		}
		for i, w := range tc.want {
			g := got[i]
			if g.text != w.text || !near(g.start, w.start) || !near(g.end, w.end) || !near(g.last, w.last) {
				t.Errorf("find(%q)[%d] = %v, want %v", tc.expr, i, g, w)
			}
		}
	}
}

func TestParseSubsMultiWord(t *testing.T) {
	words, err := parseSubs([]byte(`{"events":[{"tStartMs":1000,"dDurationMs":1000,"segs":[{"utf8":"ne jurez\npas"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(words) != 3 || !near(words[1].start, 1.2) || !near(words[2].start, 1.7) || !near(words[2].end, 2) {
		t.Errorf("parseSubs() = %v", words)
	}
}

func TestSnap(t *testing.T) {
	c := clip{span: span{27, 29.6}, last: 28.7}
	got := snap(c, []span{{26.6, 27.05}, {27.7, 27.9}, {29.2, 30.3}})
	if !near(got.start, 26.95) || !near(got.end, 29.35) {
		t.Errorf("snap() = %v", got)
	}
	if got := snap(c, nil); got != c {
		t.Errorf("snap() sans silence = %v, want %v", got, c)
	}
}

func TestSlug(t *testing.T) {
	if got := slug("Marie-Thérèse, ne jurez pas !"); got != "marie-therese-ne-jurez-pas" {
		t.Errorf("slug() = %q", got)
	}
}

func TestParseSpan(t *testing.T) {
	if got, err := parseSpan("12.5-15"); err != nil || got != (span{12.5, 15}) {
		t.Errorf("parseSpan() = %v, %v", got, err)
	}
	for _, s := range []string{"", "12", "15-12", "-1-3", "a-b", "NaN-3", "1-Inf"} {
		if got, err := parseSpan(s); err == nil {
			t.Errorf("parseSpan(%q) = %v, want erreur", s, got)
		}
	}
}
