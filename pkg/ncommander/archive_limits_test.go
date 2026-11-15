package ncommander

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

func writeZip(t *testing.T, dir string, fill func(zw *zip.Writer)) string {
	t.Helper()
	p := filepath.Join(dir, "t.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	fill(zw)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestArchive_HighRatioEntryCapped(t *testing.T) {
	dir := t.TempDir()
	p := writeZip(t, dir, func(zw *zip.Writer) {
		w, _ := zw.CreateHeader(&zip.FileHeader{Name: "bomb.txt", Method: zip.Deflate})
		chunk := bytes.Repeat([]byte(" "), 1<<20)
		for i := 0; i < 30; i++ {
			if _, err := w.Write(chunk); err != nil {
				t.Fatal(err)
			}
		}
	})
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	var buf bytes.Buffer
	err := ExtractArchiveFile(p, "bomb.txt", &buf)
	runtime.ReadMemStats(&after)
	if !errors.Is(err, ErrArchiveLimit) {
		t.Fatalf("want ErrArchiveLimit, got %v", err)
	}
	if !strings.Contains(err.Error(), "en fazla 25 MB") || !strings.HasPrefix(err.Error(), "Arşiv içindeki dosya önizleme için çok büyük (") {
		t.Fatalf("unexpected message: %v", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("nothing should be copied, got %d", buf.Len())
	}
	if after.HeapAlloc > before.HeapAlloc && after.HeapAlloc-before.HeapAlloc > 64<<20 {
		t.Fatalf("heap grew too much: %d", after.HeapAlloc-before.HeapAlloc)
	}
}

func TestArchive_LyingHeaderStoppedAtCopyTime(t *testing.T) {
	var raw bytes.Buffer
	fw, _ := flate.NewWriter(&raw, flate.BestSpeed)
	chunk := bytes.Repeat([]byte(" "), 1<<20)
	for i := 0; i < 40; i++ {
		fw.Write(chunk)
	}
	fw.Close()
	p := writeZip(t, t.TempDir(), func(zw *zip.Writer) {
		w, err := zw.CreateRaw(&zip.FileHeader{
			Name: "lie.txt", Method: zip.Deflate,
			CompressedSize64: uint64(raw.Len()), UncompressedSize64: 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		w.Write(raw.Bytes())
	})
	var buf bytes.Buffer
	err := ExtractArchiveFile(p, "lie.txt", &buf)
	// Newer Go stdlib already aborts with zip.ErrFormat once more bytes than
	// declared are produced; our copy-time LimitReader is the second line of
	// defence. Either way the extraction must fail and stay bounded.
	if !errors.Is(err, ErrArchiveLimit) && !errors.Is(err, zip.ErrFormat) {
		t.Fatalf("want limit/format error, got %v", err)
	}
	if buf.Len() > maxArchivePreviewBytes+1 {
		t.Fatalf("copied too much: %d", buf.Len())
	}
}

func TestArchive_SmallEntryStillWorks(t *testing.T) {
	p := writeZip(t, t.TempDir(), func(zw *zip.Writer) {
		w, _ := zw.Create("a/b.txt")
		w.Write([]byte("hello"))
	})
	var buf bytes.Buffer
	if err := ExtractArchiveFile(p, "a/b.txt", &buf); err != nil || buf.String() != "hello" {
		t.Fatalf("got %q %v", buf.String(), err)
	}
}

func TestArchive_ManyEntries(t *testing.T) {
	const n = 150000
	p := writeZip(t, t.TempDir(), func(zw *zip.Writer) {
		for i := 0; i < n; i++ {
			if _, err := zw.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("d/f%d", i), Method: zip.Store}); err != nil {
				t.Fatal(err)
			}
		}
	})
	// 150k entries in ONE directory: refused.
	if _, err := ListArchiveEntries(p, "d"); !errors.Is(err, ErrArchiveLimit) || !strings.Contains(err.Error(), "Bu klasörde çok fazla öğe var (150000, en fazla 100.000)") {
		t.Fatalf("want limit error, got %v", err)
	}
	// The root only has one folder, so it lists fine.
	if es, err := ListArchiveEntries(p, ""); err != nil || len(es) != 1 {
		t.Fatalf("root: %v %v", len(es), err)
	}
	st, _ := os.Stat(p)
	meta := inspectZip(p, st.Size())
	if meta == nil || len(meta.SampleFiles) != maxArchiveSampleFiles || !meta.HasMoreFiles ||
		meta.TotalFiles != n || meta.MoreFilesCount != n-maxArchiveSampleFiles || meta.Partial {
		t.Fatalf("bad meta: %+v", meta)
	}
}

func TestArchive_ManyDirsListSubfolder(t *testing.T) {
	const n = 150000
	p := writeZip(t, t.TempDir(), func(zw *zip.Writer) {
		for i := 0; i < n; i++ {
			if _, err := zw.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("d%d/f%d", i%5000, i), Method: zip.Store}); err != nil {
				t.Fatal(err)
			}
		}
	})
	es, err := ListArchiveEntries(p, "d7")
	if err != nil || len(es) != 30 || !strings.HasPrefix(es[0].Name, "f") {
		t.Fatalf("got %v %v", es, err)
	}
}

func TestArchive_HostileNames(t *testing.T) {
	dir := t.TempDir()
	p := writeZip(t, dir, func(zw *zip.Writer) {
		for _, n := range []string{"../x", "/abs", `a\..\b`, `C:\w`, "ok.txt", "./c.txt", "./a/b.txt", "a/./d.txt", "..foo"} {
			w, err := zw.Create(n)
			if err != nil {
				t.Fatal(err)
			}
			w.Write([]byte("x"))
		}
	})
	before, _ := os.ReadDir(filepath.Dir(dir))
	for _, inner := range []string{"", "a"} {
		entries, err := ListArchiveEntries(p, inner)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			_, in := SplitArchivePath(e.FullPath)
			for _, part := range strings.Split(in, "/") {
				if part == ".." {
					t.Fatalf("FullPath escapes root: %q", e.FullPath)
				}
			}
			if !strings.HasPrefix(e.FullPath, p+ArchiveSeparator+"/") {
				t.Fatalf("FullPath outside archive: %q", e.FullPath)
			}
		}
	}
	var buf bytes.Buffer
	if err := ExtractArchiveFile(p, "../x", &buf); err == nil {
		t.Fatal("entry with .. component must not be extractable")
	}
	root, _ := ListArchiveEntries(p, "")
	names := map[string]bool{}
	for _, e := range root {
		names[e.Name] = true
	}
	for _, want := range []string{"abs", "ok.txt", "c.txt", "a", "C:", "..foo"} {
		if !names[want] {
			t.Errorf("root listing missing %q: %v", want, names)
		}
	}
	if names["x"] || names[".."] || names["b"] {
		t.Errorf("escaping entry leaked into listing: %v", names)
	}
	sub, _ := ListArchiveEntries(p, "a")
	subNames := map[string]bool{}
	for _, e := range sub {
		subNames[e.Name] = true
	}
	if !subNames["b.txt"] || !subNames["d.txt"] {
		t.Errorf("a/ listing wrong: %v", subNames)
	}
	buf.Reset()
	if err := ExtractArchiveFile(p, "c.txt", &buf); err != nil || buf.String() != "x" {
		t.Fatalf("extract ./c.txt: %v", err)
	}
	after, _ := os.ReadDir(filepath.Dir(dir))
	if len(before) != len(after) {
		t.Fatalf("files created outside TempDir")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "x")); err == nil {
		t.Fatal("x created outside")
	}
}

func TestSplitArchivePath(t *testing.T) {
	cases := []struct{ in, file, inner string }{
		{"x.zip::/a/b", "x.zip", "a/b"},
		{"x.zip::", "x.zip", ""},
		{"x.zip", "x.zip", ""},
		{"a::b.zip::/c", "a", "b.zip::/c"},
		{`x.zip::\a\b\`, "x.zip", "a\\b"},
		{"-x.zip::/f", "-x.zip", "f"},
		{"x.zip::///a//", "x.zip", "a"},
	}
	for _, c := range cases {
		f, i := SplitArchivePath(c.in)
		if f != c.file || i != c.inner {
			t.Errorf("%q => (%q,%q) want (%q,%q)", c.in, f, i, c.file, c.inner)
		}
	}
}

func TestParseCliOutput_HugeAndLongLine(t *testing.T) {
	const n = 200000
	var b7, bu bytes.Buffer
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b7, "Path = f%d\nSize = 2\nFolder = -\n\n", i)
		fmt.Fprintf(&bu, "Name: f%d\nType: File\nSize: 2 \n\n", i)
	}
	long := strings.Repeat("z", 70*1024)
	fmt.Fprintf(&b7, "Path = %s\nSize = 5\n\n", long)
	fmt.Fprintf(&bu, "Name: %s\nSize: 5\n\n", long)
	for name, meta := range map[string]*ArchiveMetadata{
		"7z":    parse7zOutput(b7.Bytes(), 100),
		"unrar": parseUnrarOutput(bu.Bytes(), 100),
	} {
		if meta.TotalFiles != n+1 || meta.UncompressedSize != 2*n+5 {
			t.Errorf("%s totals: %d files %d bytes", name, meta.TotalFiles, meta.UncompressedSize)
		}
		if len(meta.SampleFiles) != maxArchiveSampleFiles || !meta.HasMoreFiles || meta.MoreFilesCount != n+1-maxArchiveSampleFiles {
			t.Errorf("%s samples: %d more=%v/%d", name, len(meta.SampleFiles), meta.HasMoreFiles, meta.MoreFilesCount)
		}
	}
}

func writeFakeBin(t *testing.T, name, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake archiver")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestInspectViaCli_OutputCap(t *testing.T) {
	writeFakeBin(t, "7z", "b='Path = a\nSize = 1\n'\nyes \"$b\"")
	start := time.Now()
	meta := inspectViaCli("whatever.7z", 10)
	if meta == nil || meta.TotalFiles < 1000 || len(meta.SampleFiles) != maxArchiveSampleFiles || !meta.HasMoreFiles || !meta.Partial {
		t.Fatalf("bad meta: %+v", meta)
	}
	if time.Since(start) > 25*time.Second {
		t.Fatalf("too slow: %v", time.Since(start))
	}
}

func TestRunBoundedOutput_Overflow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip()
	}
	// No blank line (no complete record) in the capped output: empty result.
	out, trunc, err := runBoundedOutput(context.Background(), execCmd("yes", "abc"), 1000)
	if err != nil || !trunc || len(out) != 0 {
		t.Fatalf("len=%d trunc=%v err=%v", len(out), trunc, err)
	}
	// Complete records only: the trailing partial record is dropped.
	out, trunc, err = runBoundedOutput(context.Background(), execCmd("sh", "-c", `b='Path = a
Size = 1
'; yes "$b"`), 1000)
	if err != nil || !trunc || len(out) == 0 || len(out) > 1000 || !bytes.HasSuffix(out, []byte("Size = 1\n\n")) {
		t.Fatalf("len=%d trunc=%v err=%v tail=%q", len(out), trunc, err, out[max(0, len(out)-20):])
	}
}

func TestCompleteRecords(t *testing.T) {
	if got := completeRecords([]byte("Path = a\nSize = 1\n\nPath = b\nSi")); string(got) != "Path = a\nSize = 1\n\n" {
		t.Fatalf("%q", got)
	}
	if got := completeRecords([]byte("Path = a\r\nSize = 1\r\n\r\nPath = b")); string(got) != "Path = a\r\nSize = 1\r\n\r\n" {
		t.Fatalf("%q", got)
	}
	if got := completeRecords([]byte("Path = a\nSize")); len(got) != 0 {
		t.Fatalf("%q", got)
	}
}

func TestInspectViaCli_Timeout(t *testing.T) {
	writeFakeBin(t, "7z", `sleep 6`)
	old := archiveCliTimeout
	archiveCliTimeout = 300 * time.Millisecond
	defer func() { archiveCliTimeout = old }()
	start := time.Now()
	if meta := inspectViaCli("x.7z", 1); meta != nil {
		t.Fatalf("expected nil, got %+v", meta)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("timeout not honoured: %v", d)
	}
}

func TestScanTarStream_GzBombTimeout(t *testing.T) {
	old := archiveScanTimeout
	archiveScanTimeout = 2 * time.Second
	defer func() { archiveScanTimeout = old }()

	pr, pw := io.Pipe()
	go func() {
		gz := gzip.NewWriter(pw)
		tw := tar.NewWriter(gz)
		tw.WriteHeader(&tar.Header{Name: "a.txt", Mode: 0o644, Size: 0})
		tw.WriteHeader(&tar.Header{Name: "big", Mode: 0o644, Size: 1 << 40})
		zeros := make([]byte, 1<<20)
		for {
			if _, err := tw.Write(zeros); err != nil {
				return
			}
		}
	}()
	defer pr.Close()
	gr, err := gzip.NewReader(pr)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	meta := scanTarStream(gr, 1)
	if !meta.HasMoreFiles || !meta.Partial || meta.TotalFiles != 2 {
		t.Fatalf("bad meta: %+v", meta)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("scan did not stop")
	}
}

func TestLimitedScanReader_ByteCap(t *testing.T) {
	lr := &limitedScanReader{r: strings.NewReader(strings.Repeat("a", 100)), maxBytes: 10, deadline: time.Now().Add(time.Minute)}
	b, err := io.ReadAll(lr)
	if len(b) != 10 || !errors.Is(err, errScanLimit) || !lr.hit {
		t.Fatalf("len=%d err=%v", len(b), err)
	}
}

type countingBody struct{ n *int64 }

func (c countingBody) Read(p []byte) (int, error) {
	*c.n += int64(len(p))
	for i := range p {
		p[i] = 'x'
	}
	if *c.n > 64<<20 {
		return len(p), io.EOF
	}
	return len(p), nil
}
func (c countingBody) Close() error { return nil }

func TestInspectRemoteArchive_RangeIgnored(t *testing.T) {
	var served int64
	client := &http.Client{Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{}, Body: countingBody{&served}, Request: req}, nil
	})}
	srv, err := drive.NewService(context.Background(), option.WithHTTPClient(client), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	_ = InspectRemoteArchive(context.Background(), srv, "id", "a.rar", 1<<30)
	// Allow a little read-ahead slack from the HTTP plumbing.
	if served == 0 || served > 512*1024+64*1024 {
		t.Fatalf("served bytes = %d", served)
	}
}

func execCmd(name string, args ...string) *exec.Cmd { return exec.Command(name, args...) }

func TestScanTarStream_PlainTarSeeksPastHugeEntry(t *testing.T) {
	var head bytes.Buffer
	tw := tar.NewWriter(&head)
	const big = int64(3) << 30
	if err := tw.WriteHeader(&tar.Header{Name: "big.bin", Mode: 0o644, Size: big}); err != nil {
		t.Fatal(err)
	}
	var tail bytes.Buffer
	tw2 := tar.NewWriter(&tail)
	tw2.WriteHeader(&tar.Header{Name: "after.txt", Mode: 0o644, Size: 2})
	tw2.Write([]byte("hi"))
	tw2.Close()

	p := filepath.Join(t.TempDir(), "sparse.tar")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	f.Write(head.Bytes())
	if _, err := f.WriteAt(tail.Bytes(), int64(head.Len())+big); err != nil {
		t.Skipf("sparse files unsupported: %v", err)
	}
	f.Close()

	start := time.Now()
	meta := inspectTar(p, 1)
	if meta == nil || meta.TotalFiles != 2 || meta.HasMoreFiles || meta.Partial {
		t.Fatalf("bad meta: %+v", meta)
	}
	if meta.UncompressedSize != big+2 {
		t.Fatalf("size %d", meta.UncompressedSize)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("tar entry data was read instead of seeked")
	}
}

func TestArchiveTooLargeError_CopyTimeWording(t *testing.T) {
	msg := archiveTooLargeError(0, 25<<20).Error()
	if !strings.Contains(msg, "en az 25 MB") || strings.Contains(msg, "en fazla") {
		t.Fatalf("%s", msg)
	}
}
