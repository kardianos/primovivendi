package ngram

import "testing"

func TestWordRateTokenizationQuirksAndCurlyApostrophe(t *testing.T) {
	m := NewEmpty()
	m.loaded = true
	m.unigrams["can"] = 1200.0
	m.unigrams["do"] = 900.0
	m.unigrams["did"] = 800.0
	m.unigrams["horse"] = 85.0
	m.unigrams["horses"] = 40.0
	m.unigrams["well"] = 700.0
	m.unigrams["built"] = 120.0
	m.unigrams["enter"] = 150.0
	m.unigrams["stand"] = 200.0

	cases := []struct {
		word    string
		wantMin float64
	}{
		{"cannot", 1000.0},
		{"horse's", 50.0},
		{"horse’s", 50.0},
		{"horses'", 30.0},
		{"horses’", 30.0},
		{"don't", 10.0},
		{"didn’t", 10.0},
		{"well-built", 100.0},
		{"re-enter", 100.0},
	}
	for _, tc := range cases {
		if got := m.WordRate(tc.word); got < tc.wantMin {
			t.Errorf("WordRate(%q) = %.2f, want >= %.2f", tc.word, got, tc.wantMin)
		}
	}

	// ScoreSentence and Detail must not split curly-apostrophe contractions into bogus rare tokens ("didn").
	s := "The horse’s rider didn’t stand still; he cannot lose a well-built saddle."
	sc := m.ScoreSentence(s)
	for _, rw := range sc.RareWordList {
		if rw == "didn" || rw == "horse's" || rw == "cannot" || rw == "well-built" {
			t.Fatalf("unexpected false rare word %q in %v", rw, sc.RareWordList)
		}
	}
	d := m.Detail(s)
	for _, rw := range d.Rare {
		if rw.Word == "didn" || rw.Word == "horse's" || rw.Word == "cannot" || rw.Word == "well-built" {
			t.Fatalf("unexpected false rare word %+v in Detail", rw)
		}
	}

	// Unloaded model must not flag ordinary words as rare from a sparse ref corpus.
	unloaded := NewEmpty()
	unloaded.refTotalToks = 1000
	if got := unloaded.WordRate("ordinary"); got < 1.0 {
		t.Fatalf("unloaded WordRate returned %.2f (would falsely flag as rare)", got)
	}
}
