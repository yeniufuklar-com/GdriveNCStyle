package config

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestSearchAliases_DefaultsWrittenOnce(t *testing.T) {
	_ = os.Remove(GetSearchAliasesFilePath())

	got, err := LoadSearchAliases()
	if err != nil {
		t.Fatalf("LoadSearchAliases() unexpected error: %v", err)
	}
	want := DefaultSearchAliases()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LoadSearchAliases() = %+v, want %+v", got, want)
	}
	if _, err := os.Stat(GetSearchAliasesFilePath()); err != nil {
		t.Fatalf("expected search_aliases.json to be created: %v", err)
	}

	if err := SaveSearchAliases([]SearchAlias{}); err != nil {
		t.Fatalf("SaveSearchAliases(empty) unexpected error: %v", err)
	}

	gotAfter, err := LoadSearchAliases()
	if err != nil {
		t.Fatalf("LoadSearchAliases() after empty save unexpected error: %v", err)
	}
	if gotAfter == nil || len(gotAfter) != 0 {
		t.Fatalf("LoadSearchAliases() after empty save = %#v, want empty non-nil slice", gotAfter)
	}
}

func TestSearchAliases_Validation(t *testing.T) {
	_ = os.Remove(GetSearchAliasesFilePath())

	errCases := []struct {
		name string
		list []SearchAlias
	}{
		{
			// The query compiler folds I/ı/İ/i together, so these would shadow each other.
			name: "dotless i duplicate",
			list: []SearchAlias{
				{Name: "Isim", Patterns: []string{"*.jpg"}},
				{Name: "isim", Patterns: []string{"*.png"}},
			},
		},
		{
			name: "case-insensitive duplicate Turkish",
			list: []SearchAlias{
				{Name: "Medya", Patterns: []string{"*.jpg"}},
				{Name: "medya", Patterns: []string{"*.png"}},
			},
		},
		{
			name: "space in name",
			list: []SearchAlias{
				{Name: "a b", Patterns: []string{"*.jpg"}},
			},
		},
		{
			name: "name longer than 32 chars",
			list: []SearchAlias{
				{Name: strings.Repeat("a", 33), Patterns: []string{"*.jpg"}},
			},
		},
		{
			name: "whitespace-only patterns",
			list: []SearchAlias{
				{Name: "bos", Patterns: []string{"  "}},
			},
		},
	}

	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := SaveSearchAliases(tc.list); err == nil {
				t.Fatalf("SaveSearchAliases(%+v) expected error, got nil", tc.list)
			}
		})
	}

	valid := []SearchAlias{
		{Name: "arşiv_2", Patterns: []string{"*.zip"}},
	}
	if err := SaveSearchAliases(valid); err != nil {
		t.Fatalf("SaveSearchAliases(%+v) unexpected error: %v", valid, err)
	}
}

func TestSearchAliases_RoundTrip(t *testing.T) {
	_ = os.Remove(GetSearchAliasesFilePath())

	input := []SearchAlias{
		{Name: "foto", Patterns: []string{" *.jpg ", "", "*.png"}},
	}
	if err := SaveSearchAliases(input); err != nil {
		t.Fatalf("SaveSearchAliases() unexpected error: %v", err)
	}

	got, err := LoadSearchAliases()
	if err != nil {
		t.Fatalf("LoadSearchAliases() unexpected error: %v", err)
	}
	want := []SearchAlias{
		{Name: "foto", Patterns: []string{"*.jpg", "*.png"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LoadSearchAliases() = %+v, want %+v", got, want)
	}
}

func TestSearchAliases_CorruptFile(t *testing.T) {
	_ = os.Remove(GetSearchAliasesFilePath())

	if err := os.WriteFile(GetSearchAliasesFilePath(), []byte("{bozuk"), 0o600); err != nil {
		t.Fatalf("WriteFile() unexpected error: %v", err)
	}

	if _, err := LoadSearchAliases(); err == nil {
		t.Fatal("LoadSearchAliases() expected error on corrupt JSON, got nil")
	}
}
