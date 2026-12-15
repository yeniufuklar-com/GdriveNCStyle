package main

import (
	"testing"

	"gdrive_mirror_wails/pkg/ncommander"
)

// Görev 8: NCommander yöneticisi yokken fark listesi bağlamaları hata döner,
// panik yapmaz.
func TestNCDiffCompareNilManager(t *testing.T) {
	app := &App{}
	if v, err := app.NCDiffCompare(ncommander.DiffCompareRequest{LeftKind: "local", LeftPath: "/a", RightKind: "local", RightPath: "/b"}); err == nil || v != nil {
		t.Fatalf("NCDiffCompare with nil manager = %v, %v; want error", v, err)
	}
	app.NCDiffCancel()
	app.NCDiffClear()
	if v := app.NCDiffCurrent(); v != nil {
		t.Fatalf("NCDiffCurrent = %+v", v)
	}
	if m := app.NCDiffDirMarks("left", "/a"); m == nil || len(m) != 0 {
		t.Fatalf("NCDiffDirMarks = %v", m)
	}
	if p := app.NCDiffItems("all", 0, 10); p.Items == nil || p.Total != 0 {
		t.Fatalf("NCDiffItems = %+v", p)
	}
	if _, err := app.NCDiffPreview(ncommander.DiffJobRequest{Op: "copy"}); err == nil {
		t.Fatal("NCDiffPreview: want error")
	}
	if r := app.NCDiffStartJob(ncommander.DiffJobRequest{Op: "copy"}); r.Error == "" || len(r.JobIDs) != 0 || r.JobIDs == nil {
		t.Fatalf("NCDiffStartJob = %+v", r)
	}
}

// Without a comparison the bindings answer empty, never panic.
func TestNCDiffBindingsWithoutDiffSet(t *testing.T) {
	app := isolateApp(t, NewApp())
	if app.ncManager == nil {
		t.Skip("no NC manager in this build")
	}
	if v := app.NCDiffCurrent(); v != nil {
		t.Fatalf("NCDiffCurrent = %+v", v)
	}
	if r := app.NCDiffStartJob(ncommander.DiffJobRequest{Op: "copy"}); r.Error == "" {
		t.Fatal("NCDiffStartJob without a diff list: want error")
	}
	if _, err := app.NCDiffPreview(ncommander.DiffJobRequest{Op: "copy"}); err == nil {
		t.Fatal("NCDiffPreview without a diff list: want error")
	}
}
