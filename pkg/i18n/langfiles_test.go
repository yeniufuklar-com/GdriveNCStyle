package i18n

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLangFilesLogKeysKeepFormatVerbs makes sure every translated backend log
// line keeps the Turkish line's fmt verbs, so Tf never silently falls back.
func TestLangFilesLogKeysKeepFormatVerbs(t *testing.T) {
	read := func(lang string) map[string]string {
		raw, err := os.ReadFile(filepath.Join("..", "..", "lang", "lang_"+lang+".json"))
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("%s: %v", lang, err)
		}
		return m
	}
	tr := read("tr")
	for _, lang := range []string{"en", "de", "es", "fr", "ru", "ar", "el", "fa"} {
		d := read(lang)
		for key, base := range tr {
			if !strings.HasPrefix(key, "log_") || strings.HasPrefix(key, "log_ui_") {
				continue
			}
			got, ok := d[key]
			if !ok {
				t.Errorf("%s: missing %s", lang, key)
				continue
			}
			if !equalArgVerbs(argVerbs(base), argVerbs(got)) ||
				strings.Count(base, "%%") != strings.Count(got, "%%") {
				t.Errorf("%s: %s format verbs differ from tr", lang, key)
			}
		}
	}
}
