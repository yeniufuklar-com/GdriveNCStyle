package gdrive

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

// dedupFakeDrive models a duplicate folder "dup" holding one file "f1".
// Moving f1 (PATCH files/f1 with addParents) succeeds unless moveFails is
// set; trashing "dup" is recorded.
type dedupFakeDrive struct {
	mu        sync.Mutex
	moveFails bool
	moved     bool
	trashed   bool
}

func (f *dedupFakeDrive) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/files"):
		q := r.URL.Query().Get("q")
		files := []map[string]string{}
		if strings.Contains(q, "'dup' in parents") && !f.moved {
			files = append(files, map[string]string{"id": "f1", "name": "keep-me.txt", "mimeType": "text/plain"})
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"files": files})
	case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/files/f1"):
		if f.moveFails {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(bodyInsufficientPermissions))
			return
		}
		f.moved = true
		_, _ = w.Write([]byte(`{"id":"f1"}`))
	case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/files/dup"):
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"trashed":true`) {
			f.trashed = true
		}
		_, _ = w.Write([]byte(`{"id":"dup"}`))
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":404,"message":"not found"}}`))
	}
}

func newDedupFake(t *testing.T, moveFails bool) (*dedupFakeDrive, *drive.Service) {
	t.Helper()
	f := &dedupFakeDrive{moveFails: moveFails}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	ds, err := drive.NewService(context.Background(), option.WithHTTPClient(srv.Client()), option.WithEndpoint(srv.URL+"/"))
	if err != nil {
		t.Fatal(err)
	}
	return f, ds
}

// A duplicate folder whose contents could not be moved must NOT be trashed:
// the files still inside would go to the trash with it.
func TestDedupMerge_MoveFails_FolderNotTrashed(t *testing.T) {
	f, ds := newDedupFake(t, true)
	rec := &logRecorder{}
	e := NewDedupEngine(ds, rec.log, nil)
	moved, trashed := 0, 0
	_ = e.mergeFolderRecursive(context.Background(), ds, "primary", "dup", "Klasor", &moved, &trashed)

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.trashed || trashed != 0 {
		t.Errorf("duplicate folder with unmoved content was trashed")
	}
	found := false
	rec.mu.Lock()
	for _, l := range rec.logs {
		if strings.HasPrefix(l, "WARNING: ") && strings.Contains(l, "çöpe taşınmadı") {
			found = true
		}
	}
	rec.mu.Unlock()
	if !found {
		t.Errorf("missing WARNING about skipping the non-empty folder; logs: %v", rec.logs)
	}
}

// Regression: when everything was moved the emptied folder is still trashed.
func TestDedupMerge_AllMoved_FolderTrashed(t *testing.T) {
	f, ds := newDedupFake(t, false)
	e := NewDedupEngine(ds, nil, nil)
	moved, trashed := 0, 0
	if err := e.mergeFolderRecursive(context.Background(), ds, "primary", "dup", "Klasor", &moved, &trashed); err != nil {
		t.Fatalf("merge: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.trashed || trashed != 1 || moved != 1 {
		t.Errorf("expected moved=1 trashed=1 (server trashed=%v), got moved=%d trashed=%d", f.trashed, moved, trashed)
	}
}
