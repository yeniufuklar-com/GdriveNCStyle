package ncommander

import (
	"testing"
	"time"
)

func tp(base time.Time, d time.Duration) *time.Time {
	t := base.Add(d)
	return &t
}

func TestClassifyFile(t *testing.T) {
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	strict := ProfileFor(SourceLocal, SourceLocal, DiffOptions{})
	ftp := ProfileFor(SourceFTP, SourceLocal, DiffOptions{})
	drive := ProfileFor(SourceGDrive, SourceGDrive, DiffOptions{})
	ld := ProfileFor(SourceLocal, SourceGDrive, DiffOptions{})
	sftp := ProfileFor(SourceSFTP, SourceLocal, DiffOptions{})
	ncd := ProfileFor(SourceNCShare, SourceGDrive, DiffOptions{})

	cases := []struct {
		name    string
		l, r    FileFacts
		p       CompareProfile
		status  DiffStatus
		newer   string
		needMd5 bool
	}{
		{"strict same 1.9s", FileFacts{10, tp(base, 0), ""}, FileFacts{10, tp(base, 1900*time.Millisecond), ""}, strict, "", "equal", false},
		{"strict modified 2.1s right newer", FileFacts{10, tp(base, 0), ""}, FileFacts{10, tp(base, 2100*time.Millisecond), ""}, strict, DiffModified, "right", false},
		{"strict modified 2.1s left newer", FileFacts{10, tp(base, 2100*time.Millisecond), ""}, FileFacts{10, tp(base, 0), ""}, strict, DiffModified, "left", false},
		{"strict size diff 5s conflict", FileFacts{10, tp(base, 0), ""}, FileFacts{11, tp(base, 5*time.Second), ""}, strict, DiffConflict, "right", false},
		{"strict size diff 11s modified", FileFacts{10, tp(base, 11*time.Second), ""}, FileFacts{11, tp(base, 0), ""}, strict, DiffModified, "left", false},
		{"nil mtime same size", FileFacts{10, nil, ""}, FileFacts{10, tp(base, 0), ""}, strict, "", "unknown", false},
		{"nil mtime diff size", FileFacts{10, tp(base, 0), ""}, FileFacts{11, nil, ""}, strict, DiffConflict, "unknown", false},
		{"ftp 59s", FileFacts{10, tp(base, 0), ""}, FileFacts{10, tp(base, 59*time.Second), ""}, ftp, "", "equal", false},
		{"ftp 3h30s", FileFacts{10, tp(base, 0), ""}, FileFacts{10, tp(base, 3*time.Hour+30*time.Second), ""}, ftp, "", "equal", false},
		{"ftp 3h90s", FileFacts{10, tp(base, 0), ""}, FileFacts{10, tp(base, 3*time.Hour+90*time.Second), ""}, ftp, DiffModified, "right", false},
		{"drive md5 equal", FileFacts{10, tp(base, 0), "aa"}, FileFacts{10, tp(base, time.Hour), "AA"}, drive, "", "equal", false},
		{"drive md5 differ", FileFacts{10, tp(base, 0), "aa"}, FileFacts{10, tp(base, 0), "bb"}, drive, DiffModified, "equal", false},
		{"local_drive needs md5", FileFacts{10, tp(base, 0), ""}, FileFacts{10, tp(base, time.Hour), "aa"}, ld, "", "right", true},
		{"drive md5 differ size differ 5s conflict", FileFacts{10, tp(base, 0), "aa"}, FileFacts{11, tp(base, 5*time.Second), "bb"}, drive, DiffConflict, "right", false},
		{"drive md5 differ size differ 11s modified", FileFacts{10, tp(base, 0), "aa"}, FileFacts{11, tp(base, 11*time.Second), "bb"}, drive, DiffModified, "right", false},
		{"sftp same 2s", FileFacts{10, tp(base, 0), ""}, FileFacts{10, tp(base, 2*time.Second), ""}, sftp, "", "equal", false},
		{"sftp modified 3s", FileFacts{10, tp(base, 0), ""}, FileFacts{10, tp(base, 3*time.Second), ""}, sftp, DiffModified, "right", false},
		{"ncshare_drive modified", FileFacts{10, tp(base, 0), ""}, FileFacts{10, tp(base, time.Hour), "aa"}, ncd, DiffModified, "right", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, n, m := ClassifyFile(c.l, c.r, c.p)
			if s != c.status || n != c.newer || m != c.needMd5 {
				t.Fatalf("got (%q,%q,%v) want (%q,%q,%v)", s, n, m, c.status, c.newer, c.needMd5)
			}
		})
	}

	// ResolveWithMd5 boş MD5
	l0 := FileFacts{10, tp(base, time.Hour), ""}
	r0 := FileFacts{10, tp(base, 0), "aa"}
	if s, n := ResolveWithMd5(l0, r0, "", "aa"); s != DiffModified || n != "left" {
		t.Fatalf("empty md5: got (%q,%q)", s, n)
	}

	// ResolveWithMd5
	l := FileFacts{10, tp(base, time.Hour), ""}
	r := FileFacts{10, tp(base, 0), "aa"}
	if s, n := ResolveWithMd5(l, r, "AA", "aa"); s != "" || n != "equal" {
		t.Fatalf("equal md5: got (%q,%q)", s, n)
	}
	if s, n := ResolveWithMd5(l, r, "cc", "aa"); s != DiffModified || n != "left" {
		t.Fatalf("differ md5: got (%q,%q)", s, n)
	}
}

func TestProfileFor(t *testing.T) {
	cases := []struct {
		l, r FileSourceKind
		want string
	}{
		{SourceLocal, SourceLocal, "strict"},
		{SourceLocal, SourceGDrive, "local_drive"},
		{SourceGDrive, SourceGDriveLink, "drive"},
		{SourceFTP, SourceGDrive, "ftp"},
		{SourceSFTP, SourceLocal, "sftp"},
		{SourceNCShare, SourceGDrive, "ncshare_drive"},
		{SourceNCShare, SourceLocal, "strict"},
	}
	for _, c := range cases {
		if got := ProfileFor(c.l, c.r, DiffOptions{}).Name; got != c.want {
			t.Errorf("(%s,%s) = %s want %s", c.l, c.r, got, c.want)
		}
	}
	if p := ProfileFor(SourceFTP, SourceLocal, DiffOptions{}); !p.FTPHourShift || p.MtimeTolerance != DiffFTPMtimeTolerance {
		t.Errorf("ftp profile wrong: %+v", p)
	}
}

func TestResolveWithMd5(t *testing.T) {
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l := FileFacts{10, tp(base, 0), ""}
	r := FileFacts{10, tp(base, time.Hour), "aa"}
	if s, _ := ResolveWithMd5(l, r, "", "aa"); s != DiffModified {
		t.Fatalf("empty local md5: %q", s)
	}
	if s, _ := ResolveWithMd5(l, r, "aa", ""); s != DiffModified {
		t.Fatalf("empty drive md5: %q", s)
	}
}

func TestProfileForContentVerify(t *testing.T) {
	if n := ProfileFor(SourceLocal, SourceLocal, DiffOptions{ContentVerify: true}).Name; n != "strict" {
		t.Fatalf("got %s", n)
	}
}

func TestDiffStatusActionable(t *testing.T) {
	all := []DiffStatus{DiffLeftOnly, DiffRightOnly, DiffModified, DiffConflict, DiffNameConflict, DiffUnknown, DiffUncomparable, DiffDuplicate}
	want := map[DiffStatus]bool{DiffLeftOnly: true, DiffRightOnly: true, DiffModified: true, DiffConflict: true}
	for _, s := range all {
		if s.Actionable() != want[s] {
			t.Errorf("%s Actionable=%v", s, s.Actionable())
		}
	}
	if DiffSideLeft.Other() != DiffSideRight || DiffSideRight.Other() != DiffSideLeft {
		t.Error("Other broken")
	}
}
