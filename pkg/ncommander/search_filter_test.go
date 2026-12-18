package ncommander

import (
	"encoding/json"
	"os"
	"testing"
)

type searchFilterVector struct {
	Name    string        `json:"name"`
	Query   string        `json:"query"`
	Aliases []SearchAlias `json:"aliases"`
	Matches []string      `json:"matches"`
	Rejects []string      `json:"rejects"`
	Error   string        `json:"error"`
}

func loadSearchFilterVectors(t *testing.T) []searchFilterVector {
	t.Helper()
	data, err := os.ReadFile("testdata/search_filter_vectors.json")
	if err != nil {
		t.Fatalf("vektör dosyası okunamadı: %v", err)
	}
	var vs []searchFilterVector
	if err := json.Unmarshal(data, &vs); err != nil {
		t.Fatalf("vektör dosyası çözülemedi: %v", err)
	}
	if len(vs) == 0 {
		t.Fatal("vektör dosyası boş")
	}
	return vs
}

func TestSearchFilter_Vectors(t *testing.T) {
	for _, v := range loadSearchFilterVectors(t) {
		v := v
		t.Run(v.Name, func(t *testing.T) {
			q, err := CompileSearchQuery(v.Query, v.Aliases)
			if v.Error != "" {
				if err == nil {
					t.Fatalf("hata %q bekleniyordu, derleme başarılı", v.Error)
				}
				if got := SearchErrCode(err); got != v.Error {
					t.Fatalf("hata kodu = %q, beklenen %q (%v)", got, v.Error, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("beklenmeyen hata: %v", err)
			}
			for _, name := range v.Matches {
				if !q.Match(name) {
					t.Errorf("%q eşleşmeliydi", name)
				}
			}
			for _, name := range v.Rejects {
				if q.Match(name) {
					t.Errorf("%q eşleşmemeliydi", name)
				}
			}
		})
	}
}

func TestParseSearchTerms_Grammar(t *testing.T) {
	terms, err := ParseSearchTerms(` a, "b, c" , !d, !"e""f" ,, `)
	if err != nil {
		t.Fatal(err)
	}
	want := []SearchTerm{
		{Text: "a"},
		{Text: "b, c", Quoted: true},
		{Text: "d", Exclude: true},
		{Text: `e"f`, Quoted: true, Exclude: true},
	}
	if len(terms) != len(want) {
		t.Fatalf("terim sayısı = %d (%+v), beklenen %d", len(terms), terms, len(want))
	}
	for i := range want {
		if terms[i] != want[i] {
			t.Errorf("terim %d = %+v, beklenen %+v", i, terms[i], want[i])
		}
	}
}

func TestParseSearchTerms_UnclosedQuote(t *testing.T) {
	if _, err := ParseSearchTerms(`a, "b`); SearchErrCode(err) != "unclosed_quote" {
		t.Fatalf("unclosed_quote bekleniyordu, alınan %v", err)
	}
}
