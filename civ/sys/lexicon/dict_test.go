package lexicon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func encodeDictB64(v int64) string {
	if v == 0 {
		return "A"
	}
	var buf [16]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = dictB64Alphabet[v%64]
		v /= 64
	}
	return string(buf[i:])
}

func writeSyntheticOED(t *testing.T, dir string) {
	t.Helper()
	type rec struct {
		key  string
		body string
	}
	// Entries written in dict order; index will be sorted alphabetically by key.
	entries := []rec{
		{
			key: "livelihood 1",
			body: "livelihood 1\n (ˈlaɪvlɪhʊd)Forms: 1 líflád.[OE. líflád.]\n",
		},
		{
			key: "livelihood 1",
			body: "livelihood 1\n 1. Course of life, lifetime; conduct. Obs.\n\nc1000: Benedictine Rule 9/20 “ealle heora liflade.”\n",
		},
		{
			key: "livelihood 1",
			body: "livelihood 1\n 2. Means of living, maintenance, sustenance.\n\na1300: Fall & Passion 37 “his liuelod he most swink sore.”\n",
		},
		{
			key: "livelihood 2 obs",
			body: "ˈlivelihood 2 Obs.\n [f. lively a. + -hood.]\n",
		},
		{
			key: "livelihood 2 obs",
			body: "ˈlivelihood 2 Obs.\n = liveliness in various senses.\n\n1566: Painter Pal. Pleas. I. 106 “debilitate the livelihoode.”\n",
		},
		{
			key: "steady",
			body: "over-steadfast, -steady\n see over-.\n",
		},
		{
			key: "steady",
			body: "steady, a.\n (ˈstɛdi)[f. stead n. + -y.]\n",
		},
		{
			key: "steady",
			body: "steady, a.\n 1. Firmly fixed in place; not shaking or tottering.\n\n1530: Palsgr. 326/2 “Stedye, ferme.”\n",
		},
		{
			key: "steady state",
			body: "steady state\n Physics. A condition in which variables remain constant.\n\n1897: Nature 123 “a steady state of flow.”\n",
		},
	}

	var dictBuf strings.Builder
	type idxLine struct {
		key string
		off int64
		ln  int64
	}
	var idxLines []idxLine
	for _, e := range entries {
		off := int64(dictBuf.Len())
		dictBuf.WriteString(e.body)
		idxLines = append(idxLines, idxLine{key: e.key, off: off, ln: int64(len(e.body))})
	}
	// Deliberately keep sorted by key (ASCII order), matching oed.index.
	var idxBuf strings.Builder
	for _, il := range idxLines {
		idxBuf.WriteString(il.key)
		idxBuf.WriteByte('\t')
		idxBuf.WriteString(encodeDictB64(il.off))
		idxBuf.WriteByte('\t')
		idxBuf.WriteString(encodeDictB64(il.ln))
		idxBuf.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(dir, "oed.dict"), []byte(dictBuf.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "oed.index"), []byte(idxBuf.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestOEDDictLookupHomographsAndFiltering(t *testing.T) {
	dir := t.TempDir()
	writeSyntheticOED(t, dir)

	oed, err := OpenOED(dir)
	if err != nil {
		t.Fatalf("OpenOED: %v", err)
	}
	defer oed.Close()

	// 1. Homograph suffixes ("livelihood 1", "livelihood 2 obs") should both match "livelihood".
	def := oed.Define("livelihood", nil)
	if len(def.Articles) != 2 {
		t.Fatalf("expected 2 OED articles for livelihood, got %d: %+v", len(def.Articles), def.Articles)
	}
	if def.Articles[0].Headword != "livelihood 1" || !strings.Contains(def.Articles[0].Header, "líflád") {
		t.Fatalf("unexpected first article header: %+v", def.Articles[0])
	}
	if len(def.Articles[0].Senses) != 2 || !strings.Contains(def.Articles[0].Senses[1].Definition, "Means of living") {
		t.Fatalf("unexpected livelihood senses: %+v", def.Articles[0].Senses)
	}
	if len(def.Articles[0].Senses[1].Quotes) != 1 || !strings.Contains(def.Articles[0].Senses[1].Quotes[0], "a1300:") {
		t.Fatalf("expected dated OED quote parsed separately, got %+v", def.Articles[0].Senses[1])
	}

	// 2. "steady" should filter out "over-steadfast, -steady" and NOT pull in "steady state".
	defSteady := oed.Define("steady", nil)
	if len(defSteady.Articles) != 1 || defSteady.Articles[0].Headword != "steady, a." {
		t.Fatalf("expected only 'steady, a.', got %+v", defSteady.Articles)
	}

	// 3. Inflected lookup ("livelihoods") should resolve via candidate lemmas.
	b := &Bundle{}
	defPl := oed.Define("livelihoods", b.CandidateLemmas("livelihoods", ""))
	if defPl.Resolved != "livelihood" || len(defPl.Articles) != 2 {
		t.Fatalf("expected livelihoods -> livelihood, got resolved=%q articles=%d", defPl.Resolved, len(defPl.Articles))
	}

	// 4. Multi-word compound lookup ("steady state") should match directly.
	defPhrase := oed.Define("steady state", nil)
	if len(defPhrase.Articles) != 1 || defPhrase.Articles[0].Headword != "steady state" {
		t.Fatalf("expected 'steady state' article, got %+v", defPhrase.Articles)
	}
}

func TestWordNetDefineAndGlossSplit(t *testing.T) {
	def, exs := splitWordNetGloss(`financial means whereby one lives; "each child was expected to pay for their keep"; "he could no longer earn his own livelihood"`)
	if def != "financial means whereby one lives" {
		t.Fatalf("unexpected def: %q", def)
	}
	if len(exs) != 2 || !strings.Contains(exs[1], "livelihood") {
		t.Fatalf("unexpected examples: %+v", exs)
	}

	// Offline fallback Bundle still defines known words cleanly.
	b := &Bundle{
		Synsets: map[byte]map[int]*Synset{'n': {}, 'v': {}, 'a': {}, 'r': {}},
		Index:   map[byte]map[string][]int{'n': {}, 'v': {}, 'a': {}, 'r': {}},
	}
	wn := b.DefineWordNet("living", "living", "NN")
	if len(wn.Senses) == 0 || !strings.Contains(wn.Senses[0].Def, "financial means") {
		t.Fatalf("expected fallback WordNet senses for living, got %+v", wn)
	}
}

func TestRealLocalOEDIfInstalled(t *testing.T) {
	oed := OpenDefaultOED("")
	if oed == nil {
		t.Skip("no local OED installed")
	}
	defer oed.Close()

	for _, w := range []string{"livelihood", "steady", "bridge", "endure", "order"} {
		def := oed.Define(w, nil)
		if len(def.Articles) == 0 {
			t.Fatalf("expected local OED articles for %q", w)
		}
	}
}
