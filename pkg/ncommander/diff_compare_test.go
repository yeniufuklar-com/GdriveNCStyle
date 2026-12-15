package ncommander

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type diffEventLog struct {
	mu     sync.Mutex
	events []map[string]interface{}
}

func (l *diffEventLog) emit(name string, payload interface{}) {
	if name != "nc:diff_progress" {
		return
	}
	p, _ := payload.(map[string]interface{})
	l.mu.Lock()
	l.events = append(l.events, p)
	l.mu.Unlock()
}

func dcWrite(t *testing.T, path, content string, mt time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mt, mt); err != nil {
		t.Fatal(err)
	}
}

func TestRunDiffCompareLocal(t *testing.T) {
	left, right := t.TempDir(), t.TempDir()
	mt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	dcWrite(t, filepath.Join(left, "same.txt"), "same", mt)
	dcWrite(t, filepath.Join(right, "same.txt"), "same", mt)
	dcWrite(t, filepath.Join(left, "onlyL.txt"), "L", mt)
	dcWrite(t, filepath.Join(left, "sub", "x.txt"), "xx", mt)
	dcWrite(t, filepath.Join(right, "onlyR", "y.txt"), "yyy", mt)
	dcWrite(t, filepath.Join(left, "both", "m.txt"), "short", mt)
	dcWrite(t, filepath.Join(right, "both", "m.txt"), "longer content", mt.Add(time.Hour))

	log := &diffEventLog{}
	m := NewManager(nil, nil, log.emit)
	ds, err := m.RunDiffCompare(context.Background(), DiffCompareRequest{
		LeftKind: "local", LeftPath: left, RightKind: "local", RightPath: right,
	})
	if err != nil {
		t.Fatalf("RunDiffCompare: %v", err)
	}
	if ds.State != DiffStateReady {
		t.Fatalf("State = %s, want ready", ds.State)
	}
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(ds.ID) {
		t.Fatalf("ID = %q, want a UUID v4", ds.ID)
	}
	if ds.CreatedAt.IsZero() || ds.Profile.Name != "strict" {
		t.Fatalf("CreatedAt=%v Profile=%+v", ds.CreatedAt, ds.Profile)
	}
	if ds.Left.SourceKind != "local" || ds.Left.RootPath != left || ds.Right.RootPath != right {
		t.Fatalf("roots = %+v / %+v", ds.Left, ds.Right)
	}
	if got := bdDescribe(ds.Items); got != "both/m.txt:modified,onlyL.txt:left_only,onlyR:right_only,sub:left_only" {
		t.Fatalf("items = %s", got)
	}
	for _, it := range ds.Items {
		if it.RelPath == "sub" && (it.SubtreeFiles != 1 || it.SubtreeBytes != 2 || it.Left.FullPath != filepath.Join(left, "sub")) {
			t.Fatalf("sub = %+v", it)
		}
	}
	if ds.Summary.SameFiles != 1 || ds.Summary.SameDirs != 1 || len(ds.ScanErrors) != 0 {
		t.Fatalf("summary = %+v, scan errors = %v", ds.Summary, ds.ScanErrors)
	}
	if ds.SameFilesPerDir[DiffSideLeft][""] != 1 || ds.ChildCount[DiffSideLeft][""] != 4 {
		t.Fatalf("SameFilesPerDir=%v ChildCount=%v", ds.SameFilesPerDir, ds.ChildCount)
	}

	log.mu.Lock()
	defer log.mu.Unlock()
	if len(log.events) == 0 {
		t.Fatal("no nc:diff_progress event")
	}
	// The last event of each side carries that side's final totals.
	last := map[string]map[string]interface{}{}
	for _, e := range log.events {
		side, _ := e["side"].(string)
		last[side] = e
	}
	wantFinal := map[string][2]int64{"left": {2, 4}, "right": {2, 3}} // dirs, files
	for side, w := range wantFinal {
		e := last[side]
		if e == nil || e["dirs"] != w[0] || e["files"] != w[1] {
			t.Fatalf("last %s event = %#v, want dirs=%d files=%d", side, e, w[0], w[1])
		}
	}
	for _, e := range log.events {
		side, _ := e["side"].(string)
		_, dOK := e["dirs"].(int64)
		_, fOK := e["files"].(int64)
		if (side != "left" && side != "right") || !dOK || !fOK {
			t.Fatalf("event payload = %#v", e)
		}
	}
}

func TestRunDiffCompareContentVerify(t *testing.T) {
	left, right := t.TempDir(), t.TempDir()
	mt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	dcWrite(t, filepath.Join(left, "f.bin"), "aaaa", mt)
	dcWrite(t, filepath.Join(right, "f.bin"), "bbbb", mt)
	dcWrite(t, filepath.Join(left, "g.bin"), "cccc", mt)
	dcWrite(t, filepath.Join(right, "g.bin"), "cccc", mt)

	m := NewManager(nil, nil, nil)
	req := DiffCompareRequest{LeftKind: "local", LeftPath: left, RightKind: "local", RightPath: right}
	ds, err := m.RunDiffCompare(context.Background(), req)
	if err != nil {
		t.Fatalf("RunDiffCompare: %v", err)
	}
	if len(ds.Items) != 0 {
		t.Fatalf("without content verify: items = %s", bdDescribe(ds.Items))
	}

	req.ContentVerify = true
	ds, err = m.RunDiffCompare(context.Background(), req)
	if err != nil {
		t.Fatalf("RunDiffCompare: %v", err)
	}
	if got := bdDescribe(ds.Items); got != "f.bin:modified" || !ds.Options.ContentVerify || ds.Summary.SameFiles != 1 {
		t.Fatalf("with content verify: items = %s, options = %+v, summary = %+v", got, ds.Options, ds.Summary)
	}
}

func TestRunDiffCompareRejectsNested(t *testing.T) {
	base := t.TempDir()
	sub := filepath.Join(base, "a", "b")
	sibling := filepath.Join(base, "ab")
	for _, d := range []string{sub, sibling} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m := NewManager(nil, nil, nil)
	const msg = "kaynak ve hedef klasör aynı ya da iç içe olamaz"
	for _, c := range []struct{ l, r string }{
		{base, base},
		{base, sub},
		{sub, base},
		{filepath.Join(base, "a"), sub + string(filepath.Separator)},
	} {
		_, err := m.RunDiffCompare(context.Background(), DiffCompareRequest{LeftKind: "local", LeftPath: c.l, RightKind: "LOCAL", RightPath: c.r})
		if err == nil || !strings.Contains(err.Error(), msg) {
			t.Fatalf("%s vs %s: err = %v, want %q", c.l, c.r, err, msg)
		}
	}
	// "a" and "ab" share a string prefix but are not nested.
	if _, err := m.RunDiffCompare(context.Background(), DiffCompareRequest{LeftKind: "local", LeftPath: filepath.Join(base, "a"), RightKind: "local", RightPath: sibling}); err != nil {
		t.Fatalf("siblings must be accepted: %v", err)
	}
}

func TestRunDiffCompareMissingRootFails(t *testing.T) {
	m := NewManager(nil, nil, nil)
	_, err := m.RunDiffCompare(context.Background(), DiffCompareRequest{
		LeftKind: "local", LeftPath: filepath.Join(t.TempDir(), "missing"), RightKind: "local", RightPath: t.TempDir(),
	})
	if err == nil {
		t.Fatal("a missing root must fail the comparison")
	}
}

func TestDiffRootsNested(t *testing.T) {
	cases := []struct {
		kind FileSourceKind
		a, b string
		want bool
	}{
		{SourceLocal, `C:\Veri`, `c:\veri\a`, true},
		{SourceLocal, `C:\Veri`, `C:\Veri2`, false},
		{SourceGDrive, "/", "/A", true},
		{SourceGDrive, "/A/B", "/A", true},
		{SourceGDrive, "/A", "/AB", false},
		{SourceGDrive, "/A", "/B", false},
	}
	for _, c := range cases {
		if got := diffRootsNested(c.kind, c.a, c.b); got != c.want {
			t.Errorf("diffRootsNested(%s, %q, %q) = %v, want %v", c.kind, c.a, c.b, got, c.want)
		}
	}
}
