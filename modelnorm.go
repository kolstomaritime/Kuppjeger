package main

// Model names on FINN are often typed by the seller (MC and boats especially),
// so the same model turns up as "CB 125 R", "CB125R" and "CB 125R", and trim
// words get glued on ("MT-09 SP", "Ténéré 700 World Raid"). This file turns a
// raw make/model into stable keys:
//
//	make key     – "Harley-Davidson", "HARLEY DAVIDSON" → "harleydavidson"
//	variant key  – spelling-proof full model: "CB 125 R" = "CB125R" → "cb125r"
//	family key   – the model line: "MT-09", "MT-09 SP", "MT 09 Y-AMT" → "mt09"
//
// The raw text is never changed in the database; keys are worked out when read.

import (
	"math"
	"sort"
	"strings"
	"sync"
	"unicode"
)

type modelInfo struct {
	Family, FamilyName string // key, and how it reads ("MT-09", "CB 125")
	Variant            string // family key + "|" + the rest ("cb125|r")
	VariantName        string // "CB 125 R"
}

var (
	modelCacheMu sync.Mutex
	modelCache   = map[string]modelInfo{}
)

var foldMap = map[rune]string{
	'é': "e", 'è': "e", 'ê': "e", 'ë': "e", 'á': "a", 'à': "a", 'â': "a", 'ä': "a", 'å': "a",
	'æ': "ae", 'ø': "o", 'ö': "o", 'ó': "o", 'ò': "o", 'ô': "o", 'ü': "u", 'ú': "u", 'ù': "u",
	'í': "i", 'ì': "i", 'ï': "i", 'ç': "c", 'ñ': "n", 'ß': "ss",
}

// foldKey lower-cases, removes accents and drops everything but letters and digits.
func foldKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if f, ok := foldMap[r]; ok {
			b.WriteString(f)
		} else if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
		} else if r >= 128 && unicode.IsLetter(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func makeKey(s string) string { return foldKey(s) }

// modelTokens splits a model name into words: spaces, hyphens, slashes, brackets.
// Decimal numbers ("1.6", "2,0") stay whole.
func modelTokens(s string) []string {
	// keep "V-Rod", "E-Clutch" together: a single letter joined by a hyphen
	rs := []rune(s)
	for i := 1; i+1 < len(rs); i++ {
		if rs[i] == '-' && unicode.IsLetter(rs[i-1]) && unicode.IsLetter(rs[i+1]) && (i == 1 || !unicode.IsLetter(rs[i-2]) && !unicode.IsDigit(rs[i-2])) {
			rs[i] = '‐' // U+2010: shown as a hyphen, not a word break
		}
	}
	s = string(rs)
	return strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("-_/\\()[]{}+&:;|\"'", r)
	})
}

func hasDigit(s string) bool {
	for _, r := range s {
		if unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func isDecimal(s string) bool {
	return strings.ContainsAny(s, ".,") && hasDigit(s)
}

// isTypeCode says whether a word is a factory type code like "FLHXS" or "VRSCDX"
// (only upper-case letters, 3–6 of them).
func isTypeCode(s string) bool {
	n := 0
	for _, r := range s {
		if !unicode.IsUpper(r) {
			return false
		}
		n++
	}
	return n >= 3 && n <= 6
}

// numberStem keeps a word's letters and first number and drops what follows:
// "750X" → "750", "YZ250F" → "YZ250", "R1" → "R1", "Z1000" → "Z1000".
func numberStem(s string) string {
	rs := []rune(s)
	i := 0
	for i < len(rs) && !unicode.IsDigit(rs[i]) {
		i++
	}
	for i < len(rs) && unicode.IsDigit(rs[i]) {
		i++
	}
	return string(rs[:i])
}

// modelOf works out the keys for a raw model name (cached). makeName is used to
// drop the make when the seller repeated it ("Yamaha MT-07").
func modelOf(makeName, raw string) modelInfo {
	ck := makeName + "\x00" + raw
	modelCacheMu.Lock()
	if m, ok := modelCache[ck]; ok {
		modelCacheMu.Unlock()
		return m
	}
	modelCacheMu.Unlock()
	m := computeModel(makeName, raw)
	modelCacheMu.Lock()
	if len(modelCache) > 200000 {
		modelCache = map[string]modelInfo{}
	}
	modelCache[ck] = m
	modelCacheMu.Unlock()
	return m
}

// Words sellers add that say nothing about the model. Everything from the first
// of these onwards is ignored ("MT-07 Demo", "R 1250 GS Kampanje …").
var modelStopWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`demo demosykkel demosalg nyhet nyheter kampanje kampanjepris høstkampanje
		høstkupp tilbud kupp spesialpris solgt lager modell modellår årsmodell garanti service servicehistorikk
		pen meget svært veldig utrolig ny nye nytt lav lite kun inkl ink inklusiv med m og for til fra som
		bestill levering spar kr kroner frakt fullutstyrt utstyrt påkostet påkost godt gode god klar sikre
		reservert reserver selges salg pris ny pris eier eiere a1 a2 abs mil km fabrikkny norsk norskregistrert
		registrert reg førstegang tlf telefon sees må se denne prisen leasing finansiering rente vinterlagring
		vinterpris julekampanje black friday 1eier skolesykkel på sjekk godkjent innbytte innbyttesykkel få senket
		pent eksemplar strøken strøkent topp mye nyservice nyservicet nyoverhalt overhalt solges kampanjerente
		januar februar mars april mai juni juli august september oktober november desember høst vår sommer vinter
		bytte byttes evt eventuelt vurderes prisant prisantydning fast obs kjøp kjøpes leie selger`) {
		modelStopWords[foldKey(w)] = true
	}
}

// cleanModel cuts a model text at the first sign of sales talk: "*", "!", "|",
// "¤", " - ", "//", a comma, a bracket …
func cleanModel(raw string) string {
	s := " " + raw + " "
	// "FXSTB / I Softail" – a slash with a one-letter suffix belongs to the code
	for _, sep := range []string{" / I ", " /I ", " / i "} {
		s = strings.Replace(s, sep, " ", 1)
	}
	cut := len(s)
	for _, sep := range []string{"*", "!", "|", "│", "¤", "//", " - ", " – ", " — ", ",", "(", ":", "\"", "#", "?", " / ", "/ ", " /", "...", "…", "+ "} {
		if i := strings.Index(s, sep); i >= 0 && i < cut {
			cut = i
		}
	}
	return strings.TrimSpace(s[:cut])
}

func isYear(t string) bool {
	if len(t) != 4 || !hasDigit(t) {
		return false
	}
	for _, r := range t {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return t >= "1950" && t <= "2035"
}

func isAllDigits(t string) bool {
	for _, r := range t {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return t != ""
}

// noise says whether a word is sales talk or a number that isn't part of the
// model name (years, horsepower, kilowatts, prices).
func noise(t string) bool {
	k := foldKey(t)
	if k == "" || modelStopWords[k] || isYear(t) {
		return true
	}
	for _, suf := range []string{"hk", "kw", "km", "mil", "cc", "ccm", "kr"} {
		if strings.HasSuffix(k, suf) && hasDigit(k) && isAllDigits(strings.TrimSuffix(k, suf)) {
			return true
		}
	}
	return false
}

func computeModel(makeName, raw string) modelInfo {
	m := modelInfo{}
	toks := modelTokens(cleanModel(raw))
	// the make repeated in the model: "Yamaha MT-07"
	for len(toks) > 1 && makeName != "" && strings.HasPrefix(foldKey(makeName), foldKey(toks[0])) && len(foldKey(toks[0])) >= 3 {
		toks = toks[1:]
	}
	// stop at the first sales word
	for i, t := range toks {
		if i > 0 && noise(t) {
			toks = toks[:i]
			break
		}
	}
	if len(toks) == 0 {
		return m
	}
	// A leading factory code before the model name: "FLHXS Street Glide Special"
	// → "Street Glide Special". Not when the whole text is in capitals.
	if len(toks) >= 2 && isTypeCode(toks[0]) && !hasDigit(toks[1]) && len([]rune(toks[1])) > 1 && strings.ToUpper(raw) != raw {
		toks = toks[1:]
	}
	var fam, rest []string
	switch {
	case isAllDigits(toks[0]) && !isYear(toks[0]): // KTM, Husqvarna: "390 Duke", "1290 Super Duke R"
		n := 2
		if len(toks) > 2 && strings.EqualFold(toks[1], "super") {
			n = 3
		}
		n = min(n, len(toks))
		fam, rest = toks[:n], toks[n:]
	default:
		for i, t := range toks {
			if i > 2 {
				break
			}
			if hasDigit(t) && !isDecimal(t) {
				stem := numberStem(t)
				fam = append(append([]string{}, toks[:i]...), stem)
				if tail := strings.TrimPrefix(t, stem); tail != "" {
					rest = append(rest, tail) // "CB125R" → family CB125, variant R
				}
				rest = append(rest, toks[i+1:]...)
				break
			}
		}
		if fam == nil { // no model number: the first two words ("Road King", "Fat Boy")
			n := min(2, len(toks))
			if n == 2 && (isDecimal(toks[1]) || hasDigit(toks[1])) { // "Golf 1.6 TDI" → Golf
				n = 1
			}
			fam, rest = toks[:n], toks[n:]
		}
	}
	if len(rest) > 2 {
		rest = rest[:2]
	}
	m.FamilyName = strings.Join(fam, " ")
	if len(fam) == 2 && strings.Contains(raw, fam[0]+"-"+fam[1]) { // keep "MT-09" as typed
		m.FamilyName = fam[0] + "-" + fam[1]
	}
	m.Family = foldKey(m.FamilyName)
	m.Variant = m.Family + "|" + foldKey(strings.Join(rest, ""))
	m.VariantName = strings.TrimSpace(m.FamilyName + " " + strings.Join(rest, " "))
	return m
}

// ---------------------------------------------------------------- grouping for the statistics page

// ModelGroup is one model family with the variants in it.
type ModelGroup struct {
	Key      string
	Name     string // how it is most often written
	Count    int
	Variants []GroupCount
	VarKeys  []string
}

type nameCounter map[string]map[string]int // key → spelling → count

func (n nameCounter) add(key, name string, c int) {
	if n[key] == nil {
		n[key] = map[string]int{}
	}
	n[key][name] += c
}

// best picks the most used spelling, preferring one that isn't ALL CAPS.
func (n nameCounter) best(key string) string {
	best, bc := "", math.MinInt
	for s, c := range n[key] {
		if strings.ToUpper(s) == s && strings.ToLower(s) != s {
			c = c*2/3 - 1 // shouting loses ties
		}
		if c > bc || c == bc && s < best {
			best, bc = s, c
		}
	}
	return calmCaps(best)
}

// calmCaps writes shouted words ("SOFTAIL DEUCE") as "Softail Deuce", leaving
// short codes and words with digits alone ("XL", "GTL", "FJR1300").
func calmCaps(s string) string {
	ws := strings.Split(s, " ")
	for i, w := range ws {
		rs := []rune(w)
		vowels := 0
		for _, r := range strings.ToLower(w) {
			if strings.ContainsRune("aeiouæøåéü", r) {
				vowels++
			}
		}
		letters := true
		for _, r := range rs {
			letters = letters && unicode.IsLetter(r)
		}
		if letters && len(rs) >= 5 && vowels >= 2 && !hasDigit(w) && strings.ToUpper(w) == w && strings.ToLower(w) != w {
			ws[i] = string(rs[0]) + strings.ToLower(string(rs[1:]))
		}
	}
	return strings.Join(ws, " ")
}

// parentFamilies works out which two-word families belong under a one-word
// family that also exists ("Golf GTI" under "Golf").
func parentFamilies(infos map[string]modelInfo) map[string]string {
	have := map[string]bool{}
	for _, mi := range infos {
		have[mi.Family] = true
	}
	parent := map[string]string{}
	for _, mi := range infos {
		ws := modelTokens(mi.FamilyName)
		if len(ws) == 2 && !hasDigit(mi.FamilyName) {
			if p := foldKey(ws[0]); p != mi.Family && have[p] {
				parent[mi.Family] = p
			}
		}
	}
	return parent
}

// ModelSet groups one make's raw model names into families and variants.
type ModelSet struct {
	makeName string
	parent   map[string]string
}

func newModelSet(makeName string, raws map[string]int) *ModelSet {
	infos := map[string]modelInfo{}
	for raw := range raws {
		infos[raw] = modelOf(makeName, raw)
	}
	return &ModelSet{makeName, parentFamilies(infos)}
}

// keys gives a listing's family and variant key within this set.
func (ms *ModelSet) keys(raw string) (family, variant string) {
	mi := modelOf(ms.makeName, raw)
	f := mi.Family
	if p, ok := ms.parent[f]; ok {
		f = p
	}
	return mergedFamily(ms.makeName, f), mi.Variant // the user's own combinations win
}

// groupModels lists the families (most listings first) with their variants.
func groupModels(makeName string, raws map[string]int) []ModelGroup {
	return newModelSet(makeName, raws).group(raws)
}

// group counts raws (model name → listings) into this set's families.
func (ms *ModelSet) group(raws map[string]int) []ModelGroup {
	makeName := ms.makeName
	famCount := map[string]int{}
	famNames, varNames := nameCounter{}, nameCounter{}
	varCount := map[string]map[string]int{}
	for raw, c := range raws {
		mi := modelOf(makeName, raw)
		if mi.Family == "" {
			continue
		}
		f, v := ms.keys(raw)
		famCount[f] += c
		if f == mi.Family {
			famNames.add(f, mi.FamilyName, c)
		} else {
			famNames.add(f, mi.FamilyName, 0) // fallback name if the target has none of its own
		}
		varNames.add(v, mi.VariantName, c)
		if varCount[f] == nil {
			varCount[f] = map[string]int{}
		}
		varCount[f][v] += c
	}
	var out []ModelGroup
	for f, c := range famCount {
		g := ModelGroup{Key: f, Name: famNames.best(f), Count: c}
		if len(varCount[f]) > 1 {
			var ks []string
			for k := range varCount[f] {
				ks = append(ks, k)
			}
			sort.Slice(ks, func(i, j int) bool {
				a, b := varCount[f][ks[i]], varCount[f][ks[j]]
				if a != b {
					return a > b
				}
				return ks[i] < ks[j]
			})
			for _, k := range ks {
				name := varNames.best(k)
				if strings.HasSuffix(k, "|") {
					name += " (plain)" // just the model, no variant given
				}
				g.Variants = append(g.Variants, GroupCount{Name: name, Count: varCount[f][k]})
				g.VarKeys = append(g.VarKeys, k)
			}
		}
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	return out
}
