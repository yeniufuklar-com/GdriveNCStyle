package i18n

import "testing"

func TestFallbackWithoutDictionary(t *testing.T) {
	_ = Load("tr", "")
	if got := Tf("log_x", "%d dosya kopyalandı", 3); got != "3 dosya kopyalandı" {
		t.Fatalf("got %q", got)
	}
}

func TestTranslatesAndKeepsArgs(t *testing.T) {
	if err := Load("en", `{"log_x": "%d files copied", "log_y": "Done"}`); err != nil {
		t.Fatal(err)
	}
	defer Load("tr", "")
	if got := Tf("log_x", "%d dosya kopyalandı", 3); got != "3 files copied" {
		t.Fatalf("got %q", got)
	}
	if got := T("log_y", "Bitti"); got != "Done" {
		t.Fatalf("got %q", got)
	}
	if got := T("log_missing", "Eksik"); got != "Eksik" {
		t.Fatalf("got %q", got)
	}
}

func TestMismatchedVerbsFallBack(t *testing.T) {
	if err := Load("de", `{"log_z": "%s Dateien"}`); err != nil {
		t.Fatal(err)
	}
	defer Load("tr", "")
	if got := Tf("log_z", "%d dosya", 2); got != "2 dosya" {
		t.Fatalf("got %q", got)
	}
}

func TestReorderedArgsAccepted(t *testing.T) {
	if err := Load("en", `{"log_r": "%[2]d folders named '%[1]s'", "log_bad": "%[2]s and %[1]s"}`); err != nil {
		t.Fatal(err)
	}
	defer Load("tr", "")
	if got := Tf("log_r", "'%s' adlı %d klasör", "a", 3); got != "3 folders named 'a'" {
		t.Fatalf("got %q", got)
	}
	if got := Tf("log_bad", "%s ve %d", "x", 1); got != "x ve 1" {
		t.Fatalf("bad verbs should fall back, got %q", got)
	}
}
