package lexicon

import (
	"bufio"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode"
)

// WordNetSense is one structured sense from Princeton WordNet 3.1.
type WordNetSense struct {
	POS       string   `json:"pos"` // "noun", "verb", "adj", "adv"
	POSByte   byte     `json:"pos_byte"`
	Offset    int      `json:"offset"`
	Rank      int      `json:"rank"` // 1-based rank within POS
	Def       string   `json:"def"`
	Examples  []string `json:"examples,omitempty"`
	Synonyms  []string `json:"synonyms,omitempty"`
	Antonyms  []string `json:"antonyms,omitempty"`
	Hypernyms []string `json:"hypernyms,omitempty"`
	Similar   []string `json:"similar,omitempty"`
}

// WordNetDefinition holds all WordNet senses found for a looked-up word or phrase.
type WordNetDefinition struct {
	Query    string         `json:"query"`
	Resolved string         `json:"resolved,omitempty"`
	Senses   []WordNetSense `json:"senses,omitempty"`
}

// CandidateLemmas returns normalized lookup forms (original, provided lemma,
// and de-inflected English bases) in priority order for dictionary lookup.
func (b *Bundle) CandidateLemmas(word, lemma string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		s = cleanDictQuery(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	w := cleanDictQuery(word)
	l := cleanDictQuery(lemma)
	add(w)
	add(l)

	if w == "" || strings.Contains(w, " ") {
		return out
	}

	// Reverse lookup irregular inflection tables when available.
	if b != nil {
		for base, infl := range b.IrregPlural {
			if infl == w {
				add(base)
			}
		}
		for base, infl := range b.IrregPast {
			if infl == w {
				add(base)
			}
		}
		for base, infl := range b.IrregPart {
			if infl == w {
				add(base)
			}
		}
		for base, infl := range b.IrregComp {
			if infl == w {
				add(base)
			}
		}
		for base, infl := range b.IrregSuper {
			if infl == w {
				add(base)
			}
		}
	}

	// Regular English morphological stripping fallbacks.
	if strings.HasSuffix(w, "ies") && len(w) > 4 {
		add(w[:len(w)-3] + "y")
	}
	if strings.HasSuffix(w, "ves") && len(w) > 4 {
		add(w[:len(w)-3] + "f")
		add(w[:len(w)-3] + "fe")
	}
	if strings.HasSuffix(w, "es") && len(w) > 3 {
		add(w[:len(w)-2])
		add(w[:len(w)-1])
	}
	if strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") && len(w) > 2 {
		add(w[:len(w)-1])
	}
	if strings.HasSuffix(w, "ied") && len(w) > 4 {
		add(w[:len(w)-3] + "y")
	}
	if strings.HasSuffix(w, "ed") && len(w) > 3 {
		stem := w[:len(w)-2]
		add(stem)
		add(stem + "e")
		if len(stem) >= 2 && stem[len(stem)-1] == stem[len(stem)-2] {
			add(stem[:len(stem)-1])
		}
	}
	if strings.HasSuffix(w, "ing") && len(w) > 4 {
		stem := w[:len(w)-3]
		add(stem)
		add(stem + "e")
		if len(stem) >= 2 && stem[len(stem)-1] == stem[len(stem)-2] {
			add(stem[:len(stem)-1])
		}
	}
	if strings.HasSuffix(w, "ier") && len(w) > 4 {
		add(w[:len(w)-3] + "y")
	}
	if strings.HasSuffix(w, "er") && len(w) > 3 {
		stem := w[:len(w)-2]
		add(stem)
		add(stem + "e")
		if len(stem) >= 2 && stem[len(stem)-1] == stem[len(stem)-2] {
			add(stem[:len(stem)-1])
		}
	}
	if strings.HasSuffix(w, "iest") && len(w) > 5 {
		add(w[:len(w)-4] + "y")
	}
	if strings.HasSuffix(w, "est") && len(w) > 4 {
		stem := w[:len(w)-3]
		add(stem)
		add(stem + "e")
		if len(stem) >= 2 && stem[len(stem)-1] == stem[len(stem)-2] {
			add(stem[:len(stem)-1])
		}
	}
	if strings.HasSuffix(w, "ly") && len(w) > 4 {
		add(w[:len(w)-2])
	}
	return out
}

// DefineWordNet returns full Princeton WordNet 3.1 definitions, examples,
// synonyms, antonyms, and hypernyms for word (falling back to lemma /
// de-inflected forms if needed). If ptbPOS is provided, senses matching that
// part of speech are listed first.
func (b *Bundle) DefineWordNet(word, lemma, ptbPOS string) WordNetDefinition {
	q := cleanDictQuery(word)
	res := WordNetDefinition{Query: q}
	if b == nil || q == "" {
		return res
	}

	posOrder := []byte{'n', 'v', 'a', 'r'}
	if pref := PTBToWN(ptbPOS); pref != 0 {
		ordered := []byte{pref}
		for _, p := range posOrder {
			if p != pref {
				ordered = append(ordered, p)
			}
		}
		posOrder = ordered
	}

	cands := b.CandidateLemmas(word, lemma)
	if b.WordNetReady {
		for _, cand := range cands {
			var senses []WordNetSense
			for _, pos := range posOrder {
				offs := b.Index[pos][cand]
				for rank, off := range offs {
					syn := b.Synsets[pos][off]
					if syn == nil {
						continue
					}
					def, exs := splitWordNetGloss(syn.Gloss)
					var syns []string
					for _, sw := range syn.Words {
						if !strings.EqualFold(sw, cand) {
							syns = append(syns, sw)
						}
					}
					var ants, hypers, sims []string
					seenAnt := map[string]bool{}
					seenHyp := map[string]bool{}
					seenSim := map[string]bool{}
					for _, ptr := range syn.Pointers {
						target := b.Synsets[ptr.TargetPOS][ptr.TargetOff]
						if target == nil || len(target.Words) == 0 {
							continue
						}
						switch ptr.Symbol {
						case "!":
							for _, tw := range target.Words {
								if !seenAnt[tw] && len(ants) < 4 {
									seenAnt[tw] = true
									ants = append(ants, tw)
								}
							}
						case "@":
							tw := target.Words[0]
							if !seenHyp[tw] && len(hypers) < 3 {
								seenHyp[tw] = true
								hypers = append(hypers, tw)
							}
						case "&":
							for _, tw := range target.Words {
								if !seenSim[tw] && len(sims) < 4 {
									seenSim[tw] = true
									sims = append(sims, tw)
								}
							}
						}
					}
					senses = append(senses, WordNetSense{
						POS:       wnPOSName(pos),
						POSByte:   pos,
						Offset:    syn.Offset,
						Rank:      rank + 1,
						Def:       def,
						Examples:  exs,
						Synonyms:  syns,
						Antonyms:  ants,
						Hypernyms: hypers,
						Similar:   sims,
					})
				}
			}
			if len(senses) > 0 {
				res.Resolved = cand
				res.Senses = senses
				return res
			}
		}
		return res
	}

	// Offline fallback senses when WordNet 3.1 dict files are not unpacked.
	for _, cand := range cands {
		if fb, ok := fallbackSenses[cand]; ok {
			res.Resolved = cand
			for i, fs := range fb {
				res.Senses = append(res.Senses, WordNetSense{
					POS:      wnPOSName(fs.POS),
					POSByte:  fs.POS,
					Offset:   fs.Offset,
					Rank:     i + 1,
					Def:      fs.Gloss,
					Synonyms: append([]string(nil), fs.Synonyms...),
				})
			}
			return res
		}
	}
	return res
}

func wnPOSName(p byte) string {
	switch p {
	case 'n':
		return "noun"
	case 'v':
		return "verb"
	case 'a', 's':
		return "adj"
	case 'r':
		return "adv"
	default:
		return "word"
	}
}

// splitWordNetGloss separates a WordNet gloss into its definition text and any
// trailing quoted example sentences.
func splitWordNetGloss(gloss string) (string, []string) {
	gloss = strings.TrimSpace(gloss)
	if gloss == "" {
		return "", nil
	}
	// WordNet separates examples with `; "` (or occasionally `"` at start).
	idx := strings.Index(gloss, `; "`)
	if idx < 0 {
		return gloss, nil
	}
	def := strings.TrimSpace(gloss[:idx])
	rest := strings.TrimSpace(gloss[idx+1:])
	var examples []string
	for _, part := range strings.Split(rest, ";") {
		p := strings.TrimSpace(part)
		if len(p) >= 2 && strings.HasPrefix(p, `"`) && strings.HasSuffix(p, `"`) {
			examples = append(examples, strings.Trim(p, `"`))
		} else if p != "" {
			if len(examples) > 0 {
				// Semicolon inside a quoted example sentence; rejoin.
				examples[len(examples)-1] += "; " + strings.TrimSuffix(p, `"`)
			} else {
				def += "; " + p
			}
		}
	}
	return def, examples
}

func cleanDictQuery(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, ".,;:!?\"'()[]{}«»“”‘’—–")
	s = strings.Join(strings.Fields(s), " ")
	return strings.ToLower(s)
}

// ---------------------------------------------------------------------------
// Oxford English Dictionary (2nd Edition) local DICT (.index + .dict) reader
// ---------------------------------------------------------------------------

// OEDSense is one numbered/lettered definition block inside an OED article.
type OEDSense struct {
	Definition string   `json:"definition"`
	Quotes     []string `json:"quotes,omitempty"`
}

// OEDArticle is one reconstructed headword article from oed.dict (e.g.
// "bridge, n. 1", "livelihood 1").
type OEDArticle struct {
	Headword string     `json:"headword"`
	Header   string     `json:"header,omitempty"` // pronunciation, forms, etymology
	Senses   []OEDSense `json:"senses,omitempty"`
}

// OEDDefinition holds all OED articles found for a looked-up word or phrase.
type OEDDefinition struct {
	Query    string       `json:"query"`
	Resolved string       `json:"resolved,omitempty"`
	Articles []OEDArticle `json:"articles,omitempty"`
	Source   string       `json:"source,omitempty"`
}

// OEDDict reads a local Oxford English Dictionary in uncompressed DICT format
// (oed.index + oed.dict) via on-disk binary search with zero startup cost.
type OEDDict struct {
	Dir       string
	IndexPath string
	DictPath  string

	mu       sync.Mutex
	idxFile  *os.File
	idxSize  int64
	dictFile *os.File
	cache    map[string]OEDDefinition
}

// OpenOED opens an OED DICT directory containing oed.index and oed.dict.
func OpenOED(dir string) (*OEDDict, error) {
	if dir == "" {
		return nil, fmt.Errorf("empty OED directory")
	}
	idxPath := filepath.Join(dir, "oed.index")
	dictPath := filepath.Join(dir, "oed.dict")
	idxF, err := os.Open(idxPath)
	if err != nil {
		return nil, err
	}
	st, err := idxF.Stat()
	if err != nil {
		idxF.Close()
		return nil, err
	}
	dictF, err := os.Open(dictPath)
	if err != nil {
		idxF.Close()
		return nil, err
	}
	return &OEDDict{
		Dir:       dir,
		IndexPath: idxPath,
		DictPath:  dictPath,
		idxFile:   idxF,
		idxSize:   st.Size(),
		dictFile:  dictF,
		cache:     map[string]OEDDefinition{},
	}, nil
}

// Close closes the underlying OED index and dict files.
func (d *OEDDict) Close() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var firstErr error
	if d.idxFile != nil {
		if err := d.idxFile.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		d.idxFile = nil
	}
	if d.dictFile != nil {
		if err := d.dictFile.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		d.dictFile = nil
	}
	return firstErr
}

// Ready reports whether the local OED files are open and searchable.
func (d *OEDDict) Ready() bool {
	return d != nil && d.idxFile != nil && d.dictFile != nil && d.idxSize > 0
}

// OpenDefaultOED discovers and opens a local OED DICT installation by checking
// CIV_OED_DIR, GoldenDict/GoldenDict-ng config paths, /usr/share/oad, and
// <root>/ext-ref/lexicon/{oad,oed}. Returns nil if none is present.
func OpenDefaultOED(root string) *OEDDict {
	for _, dir := range DiscoverOEDDirs(root) {
		if d, err := OpenOED(dir); err == nil {
			return d
		}
	}
	return nil
}

// DiscoverOEDDirs returns candidate directories that contain oed.index and oed.dict.
func DiscoverOEDDirs(root string) []string {
	var candidates []string
	seen := map[string]bool{}
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		dir = filepath.Clean(dir)
		if seen[dir] {
			return
		}
		seen[dir] = true
		candidates = append(candidates, dir)
	}

	if env := os.Getenv("CIV_OED_DIR"); env != "" {
		add(env)
	}

	// Read GoldenDict / GoldenDict-ng configured dictionary paths.
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cfgPaths := []string{
			filepath.Join(home, ".goldendict", "config"),
			filepath.Join(home, ".config", "goldendict", "config"),
			filepath.Join(home, ".config", "goldendict-ng", "config"),
		}
		for _, cfg := range cfgPaths {
			for _, p := range parseGoldenDictPaths(cfg) {
				add(p)
				// Also check immediate subdirectories if a parent dict dir was configured.
				if entries, err := os.ReadDir(p); err == nil {
					for _, e := range entries {
						if e.IsDir() {
							add(filepath.Join(p, e.Name()))
						}
					}
				}
			}
		}
	}

	add("/usr/share/oad")
	if root != "" {
		add(filepath.Join(root, "ext-ref", "lexicon", "oad"))
		add(filepath.Join(root, "ext-ref", "lexicon", "oed"))
	}

	var found []string
	for _, dir := range candidates {
		if hasOEDFiles(dir) {
			found = append(found, dir)
		}
	}
	return found
}

func hasOEDFiles(dir string) bool {
	s1, e1 := os.Stat(filepath.Join(dir, "oed.index"))
	s2, e2 := os.Stat(filepath.Join(dir, "oed.dict"))
	return e1 == nil && e2 == nil && !s1.IsDir() && !s2.IsDir() && s1.Size() > 0 && s2.Size() > 0
}

type goldenDictConfig struct {
	Paths struct {
		Path []string `xml:"path"`
	} `xml:"paths"`
}

func parseGoldenDictPaths(cfgPath string) []string {
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return nil
	}
	var cfg goldenDictConfig
	if err := xml.Unmarshal(raw, &cfg); err != nil {
		return nil
	}
	return cfg.Paths.Path
}

// Define looks up word in the local OED, trying candidate lemmas (e.g.
// de-inflected forms) if the exact word has no OED article.
func (d *OEDDict) Define(word string, candidateLemmas []string) OEDDefinition {
	q := cleanDictQuery(word)
	out := OEDDefinition{Query: q}
	if !d.Ready() || q == "" {
		return out
	}
	out.Source = d.Dir

	cands := []string{q}
	seen := map[string]bool{q: true}
	for _, c := range candidateLemmas {
		cc := cleanDictQuery(c)
		if cc != "" && !seen[cc] {
			seen[cc] = true
			cands = append(cands, cc)
		}
	}

	for _, cand := range cands {
		res := d.lookupExact(cand)
		if len(res.Articles) > 0 {
			res.Query = q
			res.Resolved = cand
			res.Source = d.Dir
			return res
		}
	}
	return out
}

type dictChunk struct {
	key    string
	offset int64
	length int64
}

func (d *OEDDict) lookupExact(key string) OEDDefinition {
	d.mu.Lock()
	defer d.mu.Unlock()

	if cached, ok := d.cache[key]; ok {
		return cached
	}
	res := OEDDefinition{Query: key, Resolved: key, Source: d.Dir}
	chunks := d.findIndexChunksLocked(key)
	if len(chunks) == 0 && len(key) == 1 {
		// Single-letter keys like "a" sometimes have a leading space in oed.index.
		chunks = d.findIndexChunksLocked(" " + key)
	}
	if len(chunks) == 0 {
		d.storeCacheLocked(key, res)
		return res
	}

	// Sort chunks by byte offset in oed.dict to restore exact OED article & sense order.
	sort.Slice(chunks, func(i, j int) bool {
		if chunks[i].offset != chunks[j].offset {
			return chunks[i].offset < chunks[j].offset
		}
		return chunks[i].length < chunks[j].length
	})

	// Deduplicate identical (offset, length) spans.
	uniq := chunks[:0]
	for _, ch := range chunks {
		if len(uniq) > 0 && uniq[len(uniq)-1].offset == ch.offset && uniq[len(uniq)-1].length == ch.length {
			continue
		}
		uniq = append(uniq, ch)
	}
	chunks = uniq

	// Read and group chunks by their OED article header line.
	type rawArticle struct {
		headword string
		primary  bool
		bodies   []string
	}
	var articles []*rawArticle
	byHead := map[string]*rawArticle{}

	for _, ch := range chunks {
		if ch.length <= 0 || ch.length > 4<<20 {
			continue
		}
		buf := make([]byte, ch.length)
		n, err := d.dictFile.ReadAt(buf, ch.offset)
		if err != nil && err != io.EOF {
			continue
		}
		txt := string(buf[:n])
		head, body, _ := strings.Cut(txt, "\n")
		head = strings.TrimSpace(head)
		body = strings.TrimSpace(strings.ReplaceAll(body, "\u00a0", " "))
		if head == "" {
			continue
		}
		art, ok := byHead[head]
		if !ok {
			art = &rawArticle{
				headword: head,
				primary:  matchesOEDHeadword(head, strings.TrimSpace(key)),
			}
			byHead[head] = art
			articles = append(articles, art)
		}
		if body != "" {
			art.bodies = append(art.bodies, body)
		}
	}

	// Prefer primary headword articles over cross-reference stubs like
	// "over-steadfast, -steady -> see over-." or "banal, a.".
	var selected []*rawArticle
	for _, a := range articles {
		if a.primary {
			selected = append(selected, a)
		}
	}
	if len(selected) == 0 {
		selected = articles
	}

	for _, ra := range selected {
		art := buildOEDArticle(ra.headword, ra.bodies)
		if art.Header != "" || len(art.Senses) > 0 {
			res.Articles = append(res.Articles, art)
		}
	}

	d.storeCacheLocked(key, res)
	return res
}

func (d *OEDDict) storeCacheLocked(key string, res OEDDefinition) {
	if len(d.cache) >= 256 {
		// Simple bounded reset so cache never grows unbounded.
		d.cache = map[string]OEDDefinition{}
	}
	d.cache[key] = res
}

// findIndexChunksLocked binary-searches the sorted oed.index file for exact
// matches and homograph/status-qualified variants (e.g. "livelihood 1",
// "livelihood 2 obs") without loading the 25MB index into memory.
func (d *OEDDict) findIndexChunksLocked(key string) []dictChunk {
	if d.idxFile == nil || d.idxSize <= 0 {
		return nil
	}
	// Binary search for the first byte offset whose line key >= key.
	lo, hi := int64(0), d.idxSize
	for lo < hi {
		mid := lo + (hi-lo)/2
		lineStart := mid
		if mid > 0 {
			nextStart, ok := d.nextLineStartLocked(mid)
			if !ok {
				hi = mid
				continue
			}
			lineStart = nextStart
		}
		line, err := d.readLineAtLocked(lineStart)
		if err != nil {
			hi = mid
			continue
		}
		k, _, _ := strings.Cut(line, "\t")
		if k < key {
			lo = lineStart + int64(len(line)) + 1
		} else {
			hi = mid
		}
	}

	// Rewind slightly if lo landed mid-line and align to start of line.
	startOff := lo
	if startOff > 0 {
		if aligned, ok := d.nextLineStartLocked(startOff - 1); ok {
			startOff = aligned
		}
	}

	if _, err := d.idxFile.Seek(startOff, io.SeekStart); err != nil {
		return nil
	}
	br := bufio.NewReaderSize(d.idxFile, 32*1024)
	var chunks []dictChunk
	prefixSpace := key + " "
	const maxScan = 2500
	for scanned := 0; scanned < maxScan; scanned++ {
		line, err := br.ReadString('\n')
		if len(line) == 0 && err != nil {
			break
		}
		line = strings.TrimRight(line, "\r\n")
		parts := strings.Split(line, "\t")
		if len(parts) != 3 {
			if err != nil {
				break
			}
			continue
		}
		k := parts[0]
		if k < key {
			if err != nil {
				break
			}
			continue
		}
		if k != key && !strings.HasPrefix(k, prefixSpace) {
			break
		}
		if k == key || isOEDQualifierSuffix(k[len(prefixSpace):]) {
			off, ok1 := decodeDictB64(parts[1])
			ln, ok2 := decodeDictB64(parts[2])
			if ok1 && ok2 && ln > 0 {
				chunks = append(chunks, dictChunk{key: k, offset: off, length: ln})
			}
		}
		if err != nil {
			break
		}
	}
	return chunks
}

func (d *OEDDict) nextLineStartLocked(pos int64) (int64, bool) {
	if pos >= d.idxSize {
		return 0, false
	}
	buf := make([]byte, 256)
	cur := pos
	for cur < d.idxSize {
		n, err := d.idxFile.ReadAt(buf, cur)
		if n > 0 {
			for i := 0; i < n; i++ {
				if buf[i] == '\n' {
					next := cur + int64(i) + 1
					if next >= d.idxSize {
						return 0, false
					}
					return next, true
				}
			}
			cur += int64(n)
		}
		if err != nil {
			return 0, false
		}
	}
	return 0, false
}

func (d *OEDDict) readLineAtLocked(pos int64) (string, error) {
	if pos >= d.idxSize {
		return "", io.EOF
	}
	buf := make([]byte, 256)
	var sb strings.Builder
	cur := pos
	for cur < d.idxSize {
		n, err := d.idxFile.ReadAt(buf, cur)
		if n > 0 {
			for i := 0; i < n; i++ {
				if buf[i] == '\n' {
					sb.Write(buf[:i])
					return strings.TrimRight(sb.String(), "\r"), nil
				}
			}
			sb.Write(buf[:n])
			cur += int64(n)
		}
		if err != nil {
			if err == io.EOF && sb.Len() > 0 {
				return strings.TrimRight(sb.String(), "\r"), nil
			}
			return "", err
		}
	}
	return strings.TrimRight(sb.String(), "\r"), nil
}

const dictB64Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

func decodeDictB64(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	var v int64
	for i := 0; i < len(s); i++ {
		idx := strings.IndexByte(dictB64Alphabet, s[i])
		if idx < 0 {
			return 0, false
		}
		v = v*64 + int64(idx)
	}
	return v, true
}

var oedQualifierTokens = map[string]bool{
	"obs": true, "rare": true, "dial": true, "arch": true, "sc": true, "us": true,
	"n": true, "v": true, "a": true, "adv": true, "adj": true, "sb": true,
	"int": true, "prep": true, "conj": true, "pron": true, "ppl": true, "pa": true,
	"pple": true, "vbl": true, "attrib": true, "or": true, "and": true,
	"noncewd": true, "erron": true, "fig": true, "hist": true, "law": true,
	"med": true, "bot": true, "zool": true, "geol": true, "mil": true, "naut": true,
	"pol": true, "theol": true, "math": true, "mus": true, "gram": true,
	"slang": true, "colloq": true, "orig": true, "chiefly": true,
}

func isOEDQualifierSuffix(suffix string) bool {
	fields := strings.Fields(strings.ToLower(suffix))
	if len(fields) == 0 {
		return false
	}
	for _, f := range fields {
		if isAllDigits(f) || oedQualifierTokens[f] {
			continue
		}
		return false
	}
	return true
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// matchesOEDHeadword reports whether an OED entry's first line (e.g.
// "ˈlivelihood 2 Obs." or "bridge, n. 1") is genuinely an entry for query
// rather than a suffix cross-reference like "over-steadfast, -steady".
func matchesOEDHeadword(headLine, query string) bool {
	h := strings.TrimSpace(headLine)
	h = strings.TrimLeft(h, "ˈˌ†‖|* ")
	hl := strings.ToLower(h)
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return false
	}
	if hl == q {
		return true
	}
	if !strings.HasPrefix(hl, q) {
		return false
	}
	next := hl[len(q)]
	return next == ',' || next == ' ' || next == '.' || next == '(' || next == ';' || next == ':'
}

func buildOEDArticle(headword string, bodies []string) OEDArticle {
	art := OEDArticle{Headword: headword}
	var headerParts []string
	for i, body := range bodies {
		paras := splitOEDParagraphs(body)
		if len(paras) == 0 {
			continue
		}
		// The first chunk of an OED article typically contains pronunciation
		// "(...)", historical Forms, and etymology "[...]".
		if i == 0 && len(art.Senses) == 0 && isOEDHeaderBlock(paras[0]) {
			headerParts = append(headerParts, paras[0])
			if len(paras) > 1 {
				// Any remaining paragraphs after header become a sense.
				art.Senses = append(art.Senses, parseOEDSense(paras[1:]))
			}
			continue
		}
		art.Senses = append(art.Senses, parseOEDSense(paras))
	}
	art.Header = strings.Join(headerParts, "\n")
	return art
}

func splitOEDParagraphs(body string) []string {
	raw := strings.Split(body, "\n\n")
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		p = strings.TrimSpace(strings.Join(strings.Fields(p), " "))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func isOEDHeaderBlock(p string) bool {
	if p == "" {
		return false
	}
	if strings.HasPrefix(p, "(") || strings.HasPrefix(p, "[") ||
		strings.HasPrefix(p, "Forms:") || strings.HasPrefix(p, "Also ") {
		return true
	}
	// Starts with an IPA/form block before Forms: or [.
	if strings.Contains(p, "Forms:") && !startsWithSenseMarker(p) {
		return true
	}
	return false
}

func startsWithSenseMarker(p string) bool {
	if len(p) < 2 {
		return false
	}
	if p[0] >= '0' && p[0] <= '9' {
		return true
	}
	if (p[0] >= 'a' && p[0] <= 'z') && p[1] == '.' {
		return true
	}
	if strings.HasPrefix(p, "I.") || strings.HasPrefix(p, "II.") || strings.HasPrefix(p, "A.") || strings.HasPrefix(p, "B.") {
		return true
	}
	return false
}

func parseOEDSense(paras []string) OEDSense {
	var defParts []string
	var quotes []string
	for _, p := range paras {
		if isOEDQuote(p) {
			quotes = append(quotes, p)
		} else if len(quotes) == 0 {
			defParts = append(defParts, p)
		} else {
			quotes = append(quotes, p)
		}
	}
	if len(defParts) == 0 && len(quotes) > 0 {
		defParts = append(defParts, quotes[0])
		quotes = quotes[1:]
	}
	return OEDSense{
		Definition: strings.Join(defParts, " "),
		Quotes:     quotes,
	}
}

// isOEDQuote detects dated OED historical quotations like "1387: Trevisa...",
// "c1000: ...", "a1300: ...", "[1837: ...", "α 1382: ...", "1553-87: ...".
func isOEDQuote(p string) bool {
	s := strings.TrimSpace(p)
	s = strings.TrimLeft(s, "[(")
	// Optional Greek branch prefix ("α ", "β ", "γ ")
	for _, r := range s {
		if unicode.Is(unicode.Greek, r) {
			s = strings.TrimSpace(s[len(string(r)):])
		}
		break
	}
	// Optional approximate-date prefix ("c", "a", "c.", "a.")
	if len(s) >= 5 && (s[0] == 'c' || s[0] == 'a') && (s[1] >= '0' && s[1] <= '9') {
		s = s[1:]
	} else if len(s) >= 6 && (s[0] == 'c' || s[0] == 'a') && s[1] == '.' {
		s = strings.TrimSpace(s[2:])
	}
	// Expect 3-4 digits (year) followed by ':' or '-' or '–' or '/' or ' ' then ':'.
	digits := 0
	for digits < len(s) && s[digits] >= '0' && s[digits] <= '9' {
		digits++
	}
	if digits < 3 || digits > 4 {
		return false
	}
	rest := s[digits:]
	if strings.HasPrefix(rest, ":") {
		return true
	}
	// Date ranges like "1553-87:" or "1600–10:" or "1800/1:"
	if len(rest) > 1 && (rest[0] == '-' || rest[0] == '/' || strings.HasPrefix(rest, "–")) {
		if colon := strings.IndexByte(rest, ':'); colon > 0 && colon <= 10 {
			return true
		}
	}
	return false
}
