package ncommander

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

var bdT0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func bdRes() *ScanResult {
	return &ScanResult{
		Entries:      make(map[string][]ScanEntry),
		Unreadable:   make(map[string]string),
		SkippedPaths: make(map[string]string),
	}
}

func bdBase(rel string) string {
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		return rel[i+1:]
	}
	return rel
}

func bdDir(r *ScanResult, rel string) {
	r.Entries[rel] = append(r.Entries[rel], ScanEntry{RelPath: rel, Name: bdBase(rel), IsDir: true, FullPath: "/root/" + rel})
	r.Dirs++
}

func bdFileAt(r *ScanResult, rel string, size int64, mt time.Time, md5 string) *ScanEntry {
	t := mt
	r.Entries[rel] = append(r.Entries[rel], ScanEntry{RelPath: rel, Name: bdBase(rel), Size: size, Mtime: &t, Md5: md5, FullPath: "/root/" + rel})
	r.Files++
	s := r.Entries[rel]
	return &s[len(s)-1]
}

func bdFile(r *ScanResult, rel string, size int64) *ScanEntry {
	return bdFileAt(r, rel, size, bdT0, "")
}

// bdNoMd5 fails the test if BuildDiff asks for a hash.
func bdNoMd5(t *testing.T) LocalMD5Func {
	return func(ctx context.Context, side DiffSide, e ScanEntry) (string, error) {
		t.Errorf("unexpected md5 call: %s %s", side, e.RelPath)
		return "", errors.New("unexpected")
	}
}

func bdStrict() CompareProfile { return ProfileFor(SourceLocal, SourceLocal, DiffOptions{}) }

type bdOut struct {
	items      []DiffItem
	byPath     map[string]DiffItem
	sum        DiffSummary
	samePerDir map[DiffSide]map[string]int64
	childCount map[DiffSide]map[string]int64
}

func bdBuild(t *testing.T, l, r *ScanResult, p CompareProfile, opts DiffOptions, md5 LocalMD5Func) bdOut {
	t.Helper()
	items, sum, same, child, err := BuildDiff(context.Background(), l, r, p, opts, md5)
	if err != nil {
		t.Fatalf("BuildDiff: %v", err)
	}
	out := bdOut{items: items, byPath: make(map[string]DiffItem), sum: sum, samePerDir: same, childCount: child}
	for _, it := range items {
		if _, dup := out.byPath[it.RelPath]; dup {
			t.Fatalf("two items for %q: %+v", it.RelPath, items)
		}
		out.byPath[it.RelPath] = it
	}
	return out
}

func bdDescribe(items []DiffItem) string {
	parts := make([]string, 0, len(items))
	for _, it := range items {
		parts = append(parts, it.RelPath+":"+string(it.Status))
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

func bdWant(t *testing.T, o bdOut, want string) {
	t.Helper()
	if got := bdDescribe(o.items); got != want {
		t.Fatalf("items = %q, want %q", got, want)
	}
}

func TestBuildDiffFolderOnlyOneSide(t *testing.T) {
	l, r := bdRes(), bdRes()
	bdDir(l, "X")
	bdFile(l, "X/a", 10)
	bdDir(l, "X/b")
	bdFile(l, "X/b/c", 5)

	o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	bdWant(t, o, "X:left_only")
	it := o.byPath["X"]
	if !it.IsDir || it.Name != "X" || it.SubtreeFiles != 2 || it.SubtreeDirs != 1 || it.SubtreeBytes != 15 {
		t.Fatalf("item = %+v", it)
	}
	if it.Left == nil || it.Left.FullPath != "/root/X" || !it.Left.IsDir || it.Right != nil {
		t.Fatalf("metas = %+v / %+v", it.Left, it.Right)
	}
	if o.sum.Counts[DiffLeftOnly] != 1 || o.sum.Bytes[DiffLeftOnly] != 15 {
		t.Fatalf("summary = %+v", o.sum)
	}
	if o.childCount[DiffSideLeft][""] != 1 || o.childCount[DiffSideLeft]["X"] != 2 || o.childCount[DiffSideLeft]["X/b"] != 1 {
		t.Fatalf("childCount = %v", o.childCount)
	}
}

func TestBuildDiffBothSidesDir(t *testing.T) {
	l, r := bdRes(), bdRes()
	for _, s := range []*ScanResult{l, r} {
		bdDir(s, "D")
		bdFile(s, "D/same.txt", 7)
	}
	bdFile(l, "D/new.txt", 3)

	o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	bdWant(t, o, "D/new.txt:left_only")
	it := o.byPath["D/new.txt"]
	if it.Name != "new.txt" || it.IsDir || it.Left == nil || it.Left.Size != 3 || it.Right != nil {
		t.Fatalf("item = %+v", it)
	}
	if o.sum.SameFiles != 1 || o.sum.SameDirs != 1 {
		t.Fatalf("SameFiles=%d SameDirs=%d, want 1/1", o.sum.SameFiles, o.sum.SameDirs)
	}
	if o.samePerDir[DiffSideLeft]["D"] != 1 || o.samePerDir[DiffSideRight]["D"] != 1 {
		t.Fatalf("samePerDir = %v", o.samePerDir)
	}
	if o.childCount[DiffSideLeft]["D"] != 2 || o.childCount[DiffSideRight]["D"] != 1 {
		t.Fatalf("childCount = %v", o.childCount)
	}
	if o.sum.Counts[DiffLeftOnly] != 1 || o.sum.Bytes[DiffLeftOnly] != 3 {
		t.Fatalf("summary = %+v", o.sum)
	}
}

// Anti-goal 2: an unreadable folder never makes the other side's content a
// one-sided (deletable) difference.
func TestBuildDiffUnreadablePropagates(t *testing.T) {
	l, r := bdRes(), bdRes()
	bdDir(l, "P")
	bdFile(l, "P/a", 1)
	bdFile(l, "P/b", 2)
	bdDir(r, "P")
	r.Unreadable["P"] = "permission denied"

	o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	bdWant(t, o, "P:unknown")
	it := o.byPath["P"]
	if it.Left == nil || it.Right == nil || !it.IsDir || it.NewerSide != "unknown" {
		t.Fatalf("item = %+v", it)
	}
	if o.sum.Counts[DiffLeftOnly] != 0 || o.sum.UnreadableDirs != 1 {
		t.Fatalf("summary = %+v", o.sum)
	}
}

func TestBuildDiffUnreadablePrefixBoundary(t *testing.T) {
	l, r := bdRes(), bdRes()
	bdDir(l, "P")
	bdFile(l, "P/a", 1)
	bdFile(l, "Pa", 1)
	bdFile(l, "P-x", 1)
	bdDir(r, "P")
	r.Unreadable["P"] = "timeout"

	o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	bdWant(t, o, "P-x:left_only,P:unknown,Pa:left_only")
}

func TestBuildDiffUnreadableDeepAndOtherSide(t *testing.T) {
	// Unreadable on the left, the right still has the folder's content:
	// the content is never right_only.
	l, r := bdRes(), bdRes()
	for _, s := range []*ScanResult{l, r} {
		bdDir(s, "A")
		bdDir(s, "A/B")
	}
	l.Unreadable["A/B"] = "io error"
	bdFile(r, "A/B/x", 1)
	bdDir(r, "A/B/C")
	bdFile(r, "A/B/C/y", 1)
	bdFile(r, "A/z", 1)

	o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	bdWant(t, o, "A/B:unknown,A/z:right_only")
}

func TestBuildDiffUnreadableInsideOneSidedFolder(t *testing.T) {
	// A one-sided folder whose subtree could not be read fully is not a
	// complete, actionable difference.
	l, r := bdRes(), bdRes()
	bdDir(l, "N")
	bdFile(l, "N/a", 4)
	bdDir(l, "N/locked")
	l.Unreadable["N/locked"] = "permission denied"

	o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	bdWant(t, o, "N:unknown")
	if it := o.byPath["N"]; it.SubtreeFiles != 1 || it.SubtreeDirs != 1 || it.NewerSide != "unknown" {
		t.Fatalf("item = %+v", it)
	}
	if o.sum.Counts[DiffLeftOnly] != 0 || o.sum.Counts[DiffUnknown] != 1 {
		t.Fatalf("summary = %+v", o.sum)
	}
}

func TestBuildDiffCaseOnlyName(t *testing.T) {
	cases := []struct{ left, right string }{
		{"Rapor.txt", "rapor.txt"},
		{"İstanbul", "istanbul"},
		{"ılık.txt", "ILIK.txt"},
		{"Işık", "işık"},
	}
	for _, c := range cases {
		t.Run(c.left, func(t *testing.T) {
			l, r := bdRes(), bdRes()
			bdFile(l, c.left, 5)
			bdFile(r, c.right, 5)
			o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
			if len(o.items) != 1 || o.items[0].Status != DiffNameConflict {
				t.Fatalf("items = %+v, want one name_conflict", o.items)
			}
			it := o.items[0]
			if it.Left == nil || it.Right == nil || it.Left.FullPath != "/root/"+c.left || it.Right.FullPath != "/root/"+c.right {
				t.Fatalf("metas = %+v / %+v", it.Left, it.Right)
			}
			if o.sum.Counts[DiffLeftOnly] != 0 || o.sum.Counts[DiffRightOnly] != 0 {
				t.Fatalf("summary = %+v", o.sum)
			}
		})
	}
}

func TestBuildDiffCaseOnlyFolderBlocksSubtree(t *testing.T) {
	l, r := bdRes(), bdRes()
	bdDir(l, "Docs")
	bdFile(l, "Docs/a", 1)
	bdFile(l, "Docs/only-left", 1)
	bdDir(r, "docs")
	bdFile(r, "docs/a", 1)
	bdFile(r, "docs/only-right", 1)

	o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	if len(o.items) != 1 || o.items[0].Status != DiffNameConflict || !o.items[0].IsDir {
		t.Fatalf("items = %+v, want one name_conflict folder", o.items)
	}
}

func TestBuildDiffCaseVariantNextToExactMatch(t *testing.T) {
	// Right has both "a" and "A" (case-sensitive file system), left only
	// "a": neither may become a one-sided difference.
	l, r := bdRes(), bdRes()
	bdFile(l, "a", 1)
	bdFile(r, "a", 1)
	bdFile(r, "A", 1)
	// Variants on one side only stay ordinary one-sided items.
	bdFile(l, "k", 1)
	bdFile(l, "K", 1)

	o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	bdWant(t, o, "A:name_conflict,K:left_only,k:left_only")
}

func TestBuildDiffNFC(t *testing.T) {
	l, r := bdRes(), bdRes()
	bdFile(l, "café.txt", 9) // NFD
	bdFile(r, "café.txt", 9)  // NFC
	bdDir(l, "Müller")
	bdDir(r, "Müller")
	bdFile(l, "Müller/x", 1)
	bdFile(r, "Müller/x", 1)

	o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	bdWant(t, o, "")
	if o.sum.SameFiles != 2 || o.sum.SameDirs != 1 {
		t.Fatalf("summary = %+v", o.sum)
	}
}

func TestBuildDiffNFCAndNFDOnOneSideAreDuplicates(t *testing.T) {
	l, r := bdRes(), bdRes()
	bdFile(l, "café.txt", 1)
	bdFile(l, "café.txt", 1)
	bdFile(r, "café.txt", 1)

	o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	bdWant(t, o, "café.txt:duplicate")
}

// Anti-goal 4: a Drive duplicate never silently picks one of the copies.
func TestBuildDiffDuplicateBlocksSubtree(t *testing.T) {
	l, r := bdRes(), bdRes()
	bdDir(l, "X")
	bdFile(l, "X/a", 1)
	bdDir(r, "X")
	bdDir(r, "X")
	r.Entries["X"][1].FullPath = "/root/X (2)"
	// Duplicate files with no counterpart: one item, not right_only.
	bdFile(r, "f.txt", 1)
	bdFile(r, "f.txt", 2)

	o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	bdWant(t, o, "X:duplicate,f.txt:duplicate")
	it := o.byPath["X"]
	if it.Left == nil || it.Right == nil || it.Right.FullPath != "/root/X" || !it.IsDir {
		t.Fatalf("item = %+v", it)
	}
	if f := o.byPath["f.txt"]; f.Left != nil || f.Right == nil || f.Right.Size != 1 {
		t.Fatalf("f.txt = %+v", f)
	}
	if o.childCount[DiffSideRight][""] != 4 {
		t.Fatalf("childCount[right][root] = %d, want 4 (every entry)", o.childCount[DiffSideRight][""])
	}
	if o.sum.Counts[DiffDuplicate] != 2 || o.sum.Counts[DiffLeftOnly] != 0 || o.sum.Counts[DiffRightOnly] != 0 {
		t.Fatalf("summary = %+v", o.sum)
	}
}

func TestBuildDiffFileVsDir(t *testing.T) {
	l, r := bdRes(), bdRes()
	bdFile(l, "N", 3)
	bdDir(r, "N")
	bdFile(r, "N/x", 1)
	bdDir(r, "N/sub")
	bdFile(r, "N/sub/y", 1)

	o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	bdWant(t, o, "N:name_conflict")
	it := o.byPath["N"]
	if it.Left == nil || it.Left.IsDir || it.Right == nil || !it.Right.IsDir {
		t.Fatalf("item = %+v", it)
	}
}

func TestBuildDiffSkippedCounterpartBlocked(t *testing.T) {
	l, r := bdRes(), bdRes()
	bdDir(l, "X")
	bdFile(l, "X/a", 1)
	r.SkippedPaths["X"] = "shortcut"
	r.Skipped = 1
	// A local symlink facing a real Drive file.
	l.SkippedPaths["s.txt"] = "symlink"
	l.Skipped = 1
	bdFile(r, "s.txt", 1)
	// Skipped on both sides with no real entry: nothing to report.
	l.SkippedPaths["both"] = "symlink"
	r.SkippedPaths["both"] = "shortcut"

	o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	bdWant(t, o, "X:uncomparable,s.txt:uncomparable")
	if it := o.byPath["X"]; it.Left == nil || it.Right != nil || !it.IsDir {
		t.Fatalf("X = %+v", it)
	}
	if o.sum.Counts[DiffLeftOnly] != 0 || o.sum.Counts[DiffRightOnly] != 0 || o.sum.Skipped != 2 {
		t.Fatalf("summary = %+v", o.sum)
	}
	// Skipped items are real children of their folder.
	if o.childCount[DiffSideLeft][""] != 3 || o.childCount[DiffSideRight][""] != 3 {
		t.Fatalf("childCount = %v", o.childCount)
	}
}

func TestBuildDiffSkippedCaseVariantBlocked(t *testing.T) {
	l, r := bdRes(), bdRes()
	bdDir(l, "Foto")
	bdFile(l, "Foto/a", 1)
	r.SkippedPaths["foto"] = "shortcut"

	o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	bdWant(t, o, "Foto:uncomparable")
}

func TestBuildDiffUncomparable(t *testing.T) {
	l, r := bdRes(), bdRes()
	bdFile(l, "Doc.docx", 0).Uncomparable = true
	bdFile(r, "Doc.docx", 0).Uncomparable = true
	bdFile(r, "Only.xlsx", 0).Uncomparable = true

	o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	bdWant(t, o, "Doc.docx:uncomparable,Only.xlsx:uncomparable")
}

func TestBuildDiffModifiedAndConflict(t *testing.T) {
	l, r := bdRes(), bdRes()
	bdFileAt(l, "m.txt", 5, bdT0.Add(time.Hour), "")
	bdFileAt(r, "m.txt", 9, bdT0, "")
	bdFileAt(l, "c.txt", 5, bdT0, "")
	bdFileAt(r, "c.txt", 9, bdT0.Add(3*time.Second), "")

	o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	bdWant(t, o, "c.txt:conflict,m.txt:modified")
	if m := o.byPath["m.txt"]; m.NewerSide != "left" || m.Left.Size != 5 || m.Right.Size != 9 {
		t.Fatalf("m.txt = %+v", m)
	}
	if o.sum.Bytes[DiffModified] != 9 {
		t.Fatalf("Bytes = %v", o.sum.Bytes)
	}
}

func TestBuildDiffNilMtimeIsUnknown(t *testing.T) {
	l, r := bdRes(), bdRes()
	bdFile(l, "a", 5)
	r.Entries["a"] = []ScanEntry{{RelPath: "a", Name: "a", Size: 5, FullPath: "/root/a"}}
	bdFile(l, "b", 5)
	r.Entries["b"] = []ScanEntry{{RelPath: "b", Name: "b", Size: 6, FullPath: "/root/b"}}

	o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	bdWant(t, o, "b:conflict")
	if o.byPath["b"].NewerSide != "unknown" || o.sum.SameFiles != 1 {
		t.Fatalf("b = %+v, summary = %+v", o.byPath["b"], o.sum)
	}
}

func TestBuildDiffMd5Path(t *testing.T) {
	p := ProfileFor(SourceLocal, SourceGDrive, DiffOptions{})
	mk := func() (*ScanResult, *ScanResult) {
		l, r := bdRes(), bdRes()
		bdFileAt(l, "f.bin", 5, bdT0, "")
		bdFileAt(r, "f.bin", 5, bdT0.Add(time.Hour), "abc")
		return l, r
	}
	hashWith := func(sum string, err error, calls *int) LocalMD5Func {
		return func(ctx context.Context, side DiffSide, e ScanEntry) (string, error) {
			*calls++
			if side != DiffSideLeft || e.RelPath != "f.bin" {
				t.Errorf("md5 asked for %s %s, want the local left file", side, e.RelPath)
			}
			return sum, err
		}
	}

	var calls int
	l, r := mk()
	o := bdBuild(t, l, r, p, DiffOptions{}, hashWith("ABC", nil, &calls))
	bdWant(t, o, "")
	if calls != 1 || o.sum.SameFiles != 1 {
		t.Fatalf("calls=%d SameFiles=%d", calls, o.sum.SameFiles)
	}

	l, r = mk()
	o = bdBuild(t, l, r, p, DiffOptions{}, hashWith("zzz", nil, &calls))
	bdWant(t, o, "f.bin:modified")
	if o.byPath["f.bin"].NewerSide != "right" {
		t.Fatalf("item = %+v", o.byPath["f.bin"])
	}

	l, r = mk()
	o = bdBuild(t, l, r, p, DiffOptions{}, hashWith("", errors.New("read error"), &calls))
	bdWant(t, o, "f.bin:conflict")

	// Same size and date: no hash needed.
	l, r = bdRes(), bdRes()
	bdFileAt(l, "f.bin", 5, bdT0, "")
	bdFileAt(r, "f.bin", 5, bdT0, "abc")
	bdBuild(t, l, r, p, DiffOptions{}, bdNoMd5(t))
}

func TestBuildDiffContentVerify(t *testing.T) {
	l, r := bdRes(), bdRes()
	bdFile(l, "same.bin", 5)
	bdFile(r, "same.bin", 5)
	bdFile(l, "diff.bin", 5)
	bdFile(r, "diff.bin", 5)
	bdFile(l, "size.bin", 5)
	bdFile(r, "size.bin", 6)
	hashes := map[string]string{"left/same.bin": "h1", "right/same.bin": "h1", "left/diff.bin": "h2", "right/diff.bin": "h3"}
	md5 := func(ctx context.Context, side DiffSide, e ScanEntry) (string, error) {
		h, ok := hashes[string(side)+"/"+e.RelPath]
		if !ok {
			t.Errorf("unexpected md5 call: %s %s", side, e.RelPath)
		}
		return h, nil
	}
	o := bdBuild(t, l, r, bdStrict(), DiffOptions{ContentVerify: true}, md5)
	bdWant(t, o, "diff.bin:modified,size.bin:conflict")
	if o.sum.SameFiles != 1 {
		t.Fatalf("SameFiles = %d", o.sum.SameFiles)
	}
}

func TestBuildDiffCancelDuringMd5(t *testing.T) {
	l, r := bdRes(), bdRes()
	for i := 0; i < 3; i++ {
		name := fmt.Sprintf("f%d", i)
		bdFile(l, name, 5)
		bdFile(r, name, 5)
	}
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	md5 := func(c context.Context, side DiffSide, e ScanEntry) (string, error) {
		calls++
		cancel()
		<-c.Done()
		return "", c.Err()
	}
	_, _, _, _, err := BuildDiff(ctx, l, r, bdStrict(), DiffOptions{ContentVerify: true}, md5)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if calls != 1 {
		t.Fatalf("md5 calls = %d, want 1 (no hashing after cancel)", calls)
	}
}

func TestBuildDiffRejectsNil(t *testing.T) {
	if _, _, _, _, err := BuildDiff(context.Background(), nil, bdRes(), bdStrict(), DiffOptions{}, nil); err == nil {
		t.Fatal("nil left must be an error")
	}
}

func TestBuildDiffLarge(t *testing.T) {
	const dirs, perDir = 1000, 100
	mk := func() *ScanResult {
		r := bdRes()
		for d := 0; d < dirs; d++ {
			dir := fmt.Sprintf("dir%04d", d)
			bdDir(r, dir)
			for f := 0; f < perDir; f++ {
				bdFile(r, fmt.Sprintf("%s/file%03d.dat", dir, f), int64(f))
			}
		}
		return r
	}
	l, r := mk(), mk()
	if l.Files != 100000 {
		t.Fatalf("files = %d", l.Files)
	}

	start := time.Now()
	items, sum, _, _, err := BuildDiff(context.Background(), l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("BuildDiff: %v", err)
	}
	if len(items) != 0 || sum.SameFiles != 100000 || sum.SameDirs != dirs {
		t.Fatalf("items=%d SameFiles=%d SameDirs=%d", len(items), sum.SameFiles, sum.SameDirs)
	}
	// The race detector slows BuildDiff several-fold; the 3 s budget is
	// asserted only in normal builds (raceEnabled: diff_race*_test.go).
	if !raceEnabled && elapsed >= 3*time.Second {
		t.Fatalf("BuildDiff took %s for 100 000 files, want < 3s", elapsed)
	}
	t.Logf("BuildDiff 100 000 files: %s (race=%v)", elapsed, raceEnabled)
}

// Anti-goal 4: copying or moving a one-sided folder that holds same-named
// Drive items would let one copy overwrite the other on the target.
func TestBuildDiffDuplicateInsideOneSidedFolder(t *testing.T) {
	l, r := bdRes(), bdRes()
	bdDir(r, "Y")
	bdFile(r, "Y/a.txt", 1)
	bdFile(r, "Y/a.txt", 2)
	bdFile(r, "Y/b.txt", 3)

	o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	bdWant(t, o, "Y:duplicate")
	if it := o.byPath["Y"]; it.SubtreeFiles != 3 || it.SubtreeBytes != 6 || it.Right == nil || it.Left != nil {
		t.Fatalf("item = %+v", it)
	}
	if o.sum.Counts[DiffRightOnly] != 0 {
		t.Fatalf("summary = %+v", o.sum)
	}
}

// Anti-goal 2: an unreadable folder (even without its own entry) blocks a
// case variant of its path on the other side.
func TestBuildDiffUnreadableCaseVariantBlocked(t *testing.T) {
	l, r := bdRes(), bdRes()
	l.Unreadable["P"] = "permission denied"
	bdDir(r, "p")
	bdFile(r, "p/a", 1)

	o := bdBuild(t, l, r, bdStrict(), DiffOptions{}, bdNoMd5(t))
	if len(o.items) != 1 {
		t.Fatalf("items = %q, want one blocked item", bdDescribe(o.items))
	}
	if st := o.items[0].Status; st != DiffUnknown && st != DiffNameConflict {
		t.Fatalf("status = %s, want unknown or name_conflict", st)
	}
	if o.sum.Counts[DiffRightOnly] != 0 || o.sum.Counts[DiffLeftOnly] != 0 {
		t.Fatalf("summary = %+v", o.sum)
	}
}

// ContentVerify is an extra check: when it cannot get a hash, the result of
// the size+date rule stands (no needless modified/conflict rows).
func TestBuildDiffContentVerifyKeepsSameOnMissingHash(t *testing.T) {
	l, r := bdRes(), bdRes()
	bdFile(l, "empty.bin", 5)
	bdFile(r, "empty.bin", 5)
	bdFile(l, "err.bin", 5)
	bdFile(r, "err.bin", 5)
	bdFileAt(l, "old.bin", 5, bdT0.Add(time.Hour), "")
	bdFileAt(r, "old.bin", 5, bdT0, "")
	md5 := func(ctx context.Context, side DiffSide, e ScanEntry) (string, error) {
		switch e.RelPath {
		case "err.bin", "old.bin":
			return "", errors.New("read error")
		case "empty.bin":
			if side == DiffSideRight {
				return "", nil
			}
		}
		return "h-" + e.RelPath, nil
	}
	o := bdBuild(t, l, r, bdStrict(), DiffOptions{ContentVerify: true}, md5)
	// empty.bin / err.bin stay same; old.bin keeps the size+date verdict.
	bdWant(t, o, "old.bin:modified")
	if o.sum.SameFiles != 2 {
		t.Fatalf("SameFiles = %d, want 2", o.sum.SameFiles)
	}

	// Cancellation during a ContentVerify hash still aborts.
	ctx, cancel := context.WithCancel(context.Background())
	_, _, _, _, err := BuildDiff(ctx, l, r, bdStrict(), DiffOptions{ContentVerify: true}, func(c context.Context, side DiffSide, e ScanEntry) (string, error) {
		cancel()
		return "", c.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}
