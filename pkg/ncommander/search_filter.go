package ncommander

// Dosya arama sorgu dili (tasarım: docs/superpowers/specs/2026-12-18-dosya-arama-design.md §2, §2.1).
// Kural frontend/src/modules/filterUtils.js compileSearchQuery ile birebir
// aynıdır; iki taraf testdata/search_filter_vectors.json ile sınanır.

import (
	"errors"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// SearchAlias kayıtlı filtre grubu (rumuz): Name → Patterns.
type SearchAlias struct {
	Name     string   `json:"name"`
	Patterns []string `json:"patterns"`
}

// SearchTerm sorgudaki tek terim.
type SearchTerm struct {
	Text    string
	Quoted  bool
	Exclude bool
}

// searchAliasMaxDepth iç içe rumuz çözümünün üst sınırı.
const searchAliasMaxDepth = 8

var (
	ErrSearchEmptyQuery    = errors.New("arama sorgusu boş")
	ErrSearchAliasCycle    = errors.New("rumuzlar birbirini döngüsel olarak çağırıyor")
	ErrSearchAliasDepth    = errors.New("rumuzlar çok derin iç içe")
	ErrSearchUnclosedQuote = errors.New("kapanmamış tırnak")
)

// SearchErrCode sorgu hatasının ön yüzle paylaşılan kodu ("" = sorgu hatası değil).
func SearchErrCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrSearchEmptyQuery):
		return "empty"
	case errors.Is(err, ErrSearchAliasCycle):
		return "alias_cycle"
	case errors.Is(err, ErrSearchAliasDepth):
		return "alias_depth"
	case errors.Is(err, ErrSearchUnclosedQuote):
		return "unclosed_quote"
	}
	return ""
}

// foldSearchText eşleştirme için metni katlar: NFC, Türkçe küçük harf ve
// ı→i (I, ı, İ, i birbirine eşittir; "img*" "IMG_0001.JPG"yi bulur).
func foldSearchText(s string) string {
	s = norm.NFC.String(s)
	s = strings.ToLowerSpecial(unicode.TurkishCase, s)
	return strings.ReplaceAll(s, "ı", "i")
}

// ParseSearchTerms sorguyu virgüllerden terimlere böler (tırnak içi virgül
// bölmez), boş terimleri atar. Terim başındaki "!" dışlamadır; ardından gelen
// "..." düz metindir ("" = tırnak karakteri).
func ParseSearchTerms(query string) ([]SearchTerm, error) {
	var raws []string
	var cur strings.Builder
	inQuote := false
	rs := []rune(query)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == '"':
			if inQuote && i+1 < len(rs) && rs[i+1] == '"' {
				cur.WriteString(`""`)
				i++
				continue
			}
			inQuote = !inQuote
			cur.WriteRune(r)
		case r == ',' && !inQuote:
			raws = append(raws, cur.String())
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	if inQuote {
		return nil, ErrSearchUnclosedQuote
	}
	raws = append(raws, cur.String())

	var terms []SearchTerm
	for _, raw := range raws {
		s := strings.TrimSpace(raw)
		var t SearchTerm
		if strings.HasPrefix(s, "!") {
			t.Exclude = true
			s = strings.TrimSpace(s[1:])
		}
		if len(s) >= 2 && strings.HasPrefix(s, `"`) && strings.HasSuffix(s, `"`) {
			t.Quoted = true
			s = strings.ReplaceAll(s[1:len(s)-1], `""`, `"`)
		}
		if s == "" {
			continue
		}
		t.Text = s
		terms = append(terms, t)
	}
	return terms, nil
}

// searchMatcher tek bir deseni eşler.
type searchMatcher struct {
	contains string         // joker yoksa: katlanmış ad içinde geçer
	re       *regexp.Regexp // jokerli desen (tam ad)
	alsoBase bool           // desende nokta yoksa uzantısız ada da uygula
}

func (m *searchMatcher) match(folded string) bool {
	if m.re == nil {
		return strings.Contains(folded, m.contains)
	}
	if m.re.MatchString(folded) {
		return true
	}
	if m.alsoBase {
		if dot := strings.LastIndex(folded, "."); dot > 0 {
			return m.re.MatchString(folded[:dot])
		}
	}
	return false
}

// CompiledQuery derlenmiş arama sorgusu.
type CompiledQuery struct {
	include []*searchMatcher
	exclude []*searchMatcher
}

// Match ad sorguya uyuyorsa true: dahil desenlerinden en az biri eşleşir
// (dahil yoksa hepsi eşleşmiş sayılır) ve dışlama desenlerinin hiçbiri eşleşmez.
func (q *CompiledQuery) Match(name string) bool {
	f := foldSearchText(name)
	for _, m := range q.exclude {
		if m.match(f) {
			return false
		}
	}
	if len(q.include) == 0 {
		return true
	}
	for _, m := range q.include {
		if m.match(f) {
			return true
		}
	}
	return false
}

func compileSearchPattern(text string, quoted bool) *searchMatcher {
	p := foldSearchText(text)
	if quoted || !strings.ContainsAny(p, "*?%") {
		return &searchMatcher{contains: p}
	}
	var b strings.Builder
	b.WriteString("^")
	for _, r := range p {
		switch r {
		case '*', '%':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	b.WriteString("$")
	return &searchMatcher{re: regexp.MustCompile("(?s)" + b.String()), alsoBase: !strings.Contains(p, ".")}
}

// CompileSearchQuery sorguyu rumuzlarla genişletip derler.
func CompileSearchQuery(query string, aliases []SearchAlias) (*CompiledQuery, error) {
	byName := make(map[string]SearchAlias, len(aliases))
	for _, a := range aliases {
		byName[foldSearchText(strings.TrimSpace(a.Name))] = a
	}
	q := &CompiledQuery{}
	var expand func(terms []SearchTerm, negate bool, stack []string) error
	expand = func(terms []SearchTerm, negate bool, stack []string) error {
		for _, t := range terms {
			ex := t.Exclude != negate
			if !t.Quoted {
				key := foldSearchText(t.Text)
				if a, ok := byName[key]; ok {
					for _, s := range stack {
						if s == key {
							return ErrSearchAliasCycle
						}
					}
					if len(stack) >= searchAliasMaxDepth {
						return ErrSearchAliasDepth
					}
					var sub []SearchTerm
					for _, p := range a.Patterns {
						ts, err := ParseSearchTerms(p)
						if err != nil {
							return err
						}
						sub = append(sub, ts...)
					}
					if err := expand(sub, ex, append(stack, key)); err != nil {
						return err
					}
					continue
				}
			}
			m := compileSearchPattern(t.Text, t.Quoted)
			if ex {
				q.exclude = append(q.exclude, m)
			} else {
				q.include = append(q.include, m)
			}
		}
		return nil
	}
	terms, err := ParseSearchTerms(query)
	if err != nil {
		return nil, err
	}
	if len(terms) == 0 {
		return nil, ErrSearchEmptyQuery
	}
	if err := expand(terms, false, nil); err != nil {
		return nil, err
	}
	if len(q.include) == 0 && len(q.exclude) == 0 {
		return nil, ErrSearchEmptyQuery
	}
	return q, nil
}
