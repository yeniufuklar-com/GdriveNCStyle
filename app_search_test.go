package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/ncommander"
)

// Without an NC manager every search binding answers an error or an empty
// value, never a panic.
func TestNCSearch_NilManager(t *testing.T) {
	app := &App{}
	if v, err := app.NCSearchStart(ncommander.SearchRequest{SourceKind: "local", RootPath: "/", Query: "*"}); err == nil || v != nil {
		t.Fatalf("NCSearchStart = %v, %v; want error", v, err)
	}
	app.NCSearchCancel()
	app.NCSearchClear()
	app.NCSearchCancelDuplicates()
	if v := app.NCSearchCurrent(); v != nil {
		t.Fatalf("NCSearchCurrent = %+v", v)
	}
	if p := app.NCSearchPage(ncommander.SearchView{}, 0, 10); p.Rows == nil || p.TotalAll != 0 {
		t.Fatalf("NCSearchPage = %+v", p)
	}
	if ids := app.NCSearchResolveIDs(ncommander.SearchView{}); ids == nil || len(ids) != 0 {
		t.Fatalf("NCSearchResolveIDs = %v", ids)
	}
	if _, err := app.NCSearchPreviewJob(ncommander.SearchJobRequest{Op: "copy"}); err == nil {
		t.Fatal("NCSearchPreviewJob: want error")
	}
	if ids, err := app.NCSearchStartJob(ncommander.SearchJobRequest{Op: "copy"}); err == nil || len(ids) != 0 {
		t.Fatalf("NCSearchStartJob = %v, %v", ids, err)
	}
	if _, err := app.NCSearchHashPreview("x", nil, nil); err == nil {
		t.Fatal("NCSearchHashPreview: want error")
	}
	if err := app.NCSearchFindDuplicates("x", nil, nil); err == nil {
		t.Fatal("NCSearchFindDuplicates: want error")
	}
	if ids := app.NCSearchSelectAllButOne("x", nil, "shortest_path"); ids == nil || len(ids) != 0 {
		t.Fatalf("NCSearchSelectAllButOne = %v", ids)
	}
}

// An empty alias list in the request is filled from the saved aliases, so
// the default "medya" alias resolves.
func TestNCSearchStart_LoadsAliases(t *testing.T) {
	app := isolateApp(t, NewApp())
	if app.ncManager == nil {
		t.Skip("no NC manager in this build")
	}
	dir := t.TempDir()
	for _, n := range []string{"tatil.jpg", "not.txt"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := app.NCSearchStart(ncommander.SearchRequest{SourceKind: "local", RootPath: dir, Query: "medya"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		v := app.NCSearchCurrent()
		if v != nil && v.State != ncommander.SearchRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("search did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
	p := app.NCSearchPage(ncommander.SearchView{}, 0, 10)
	if p.TotalAll != 1 || p.Rows[0].Name != "tatil.jpg" {
		t.Fatalf("page = %+v, want only tatil.jpg", p)
	}
	al, err := app.NCSearchAliasesGet()
	if err != nil || len(al) == 0 {
		t.Fatalf("aliases = %v, %v", al, err)
	}
	if err := app.NCSearchAliasesSave(append(al, al[0])); err == nil {
		t.Fatal("saving a duplicate alias name: want error")
	}
}
