package cloudrelay

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// proofRC is a fake rcd whose core/stats answers statsBody (empty: HTTP 500).
type proofRC struct {
	mu        sync.Mutex
	statsBody string
	configs   []any
	groups    []string
	deleted   bool
}

func (f *proofRC) serve(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/operations/copyfile":
		f.configs = append(f.configs, body["_config"])
		group, _ := body["_group"].(string)
		f.groups = append(f.groups, group)
		f.deleted = false
		_, _ = w.Write([]byte(`{"jobid":5}`))
	case "/job/status":
		_, _ = w.Write([]byte(`{"finished":true,"success":true}`))
	case "/core/stats":
		if f.statsBody == "" || f.deleted || body["group"] != f.groups[len(f.groups)-1] {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(f.statsBody))
	case "/core/stats-delete":
		f.deleted = true
		_, _ = w.Write([]byte(`{}`))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestCopyFileNeedsProofOfTransfer(t *testing.T) {
	cases := []struct {
		name, stats string
		size        int64
		proven      bool
	}{
		{"real transfer", `{"bytes":100,"transfers":1,"checks":0}`, 100, true},
		{"zero bytes", `{"bytes":0,"transfers":1}`, 0, true},
		{"server side copy", `{"bytes":0,"transfers":1,"serverSideCopies":1,"serverSideCopyBytes":100}`, 100, true},
		{"skipped with a check", `{"bytes":0,"transfers":0,"checks":1}`, 100, false},
		{"skipped silently", `{"bytes":0,"transfers":0,"checks":0}`, 100, false},
		{"no transfers field", `{"bytes":100}`, 100, false},
		{"stats unreadable", "", 100, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake := &proofRC{statsBody: c.stats}
			srv := httptest.NewTLSServer(http.HandlerFunc(fake.serve))
			defer srv.Close()
			p, err := NewRcloneDaemonProvider(RcloneDaemonOptions{EndpointURL: srv.URL, CACertRaw: certToPEM(t, srv.Certificate()), PollInterval: 5 * time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			req := CopyFileRequest{JobID: "j", TaskID: "a.txt", Src: RemoteSpec{RemotePath: "a"}, Dst: RemoteSpec{RemotePath: "b"}, ExpectedSize: c.size}
			for i := 0; i < 2; i++ {
				_, err = p.CopyFile(context.Background(), req, nil)
				if c.proven && err != nil {
					t.Fatalf("real transfer reported as failed: %v", err)
				}
				if !c.proven && !errors.Is(err, ErrTransferNotProven) {
					t.Fatalf("expected ErrTransferNotProven, got %v", err)
				}
			}
			cfg, _ := fake.configs[0].(map[string]any)
			if cfg["IgnoreTimes"] != true {
				t.Errorf("copyfile must send _config.IgnoreTimes, got %v", fake.configs[0])
			}
			// Two files of one name must not share (or inherit) stats.
			if fake.groups[0] == fake.groups[1] {
				t.Errorf("stats group reused: %q", fake.groups[0])
			}
		})
	}
}
