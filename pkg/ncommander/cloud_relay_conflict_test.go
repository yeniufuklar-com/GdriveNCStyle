package ncommander

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"gdrive_mirror_wails/pkg/cloudrelay"
	"gdrive_mirror_wails/pkg/config"
)

func TestRelayConflictString_EveryAction(t *testing.T) {
	want := map[ConflictAction]string{
		"":                      "smart_skip",
		ConflictSmartSkip:       "smart_skip",
		ConflictSkip:            "skip",
		ConflictOverwrite:       "overwrite",
		ConflictAlwaysOverwrite: "overwrite",
		ConflictRename:          "rename",
		ConflictKeepBoth:        "rename",
	}
	for action, policy := range want {
		if got, err := relayConflictString(action); err != nil || got != policy {
			t.Errorf("%q: got %q, %v; want %q", action, got, err, policy)
		}
	}
	for _, action := range []ConflictAction{ConflictNewerOnly, ConflictMD5Verify, "from_the_future"} {
		got, err := relayConflictString(action)
		if err == nil || got != "" || !strings.Contains(err.Error(), string(action)) {
			t.Errorf("%q must be refused by name, got %q, %v", action, got, err)
		}
	}
}

func TestRelayRefusedPolicySubmitsNothing(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.NotFound(w, r)
	}))
	defer srv.Close()
	cli, err := cloudrelay.NewRelayServerClient(cloudrelay.RelayServerOptions{EndpointURL: srv.URL, ClientID: "pc", ClientName: "PC"})
	if err != nil {
		t.Fatal(err)
	}
	bridge := NewNCommanderCloudRelayBridge(&config.CloudRelayConfig{Enabled: true, Provider: config.CloudRelayProviderRelayServer}, cli, nil, nil)
	src := &FTPFileSource{profile: config.RemoteServerProfile{Protocol: "ftp", Host: "src.example.invalid", Port: 21, Username: "anonymous"}}
	tgt := &FTPFileSource{profile: config.RemoteServerProfile{Protocol: "ftp", Host: "dst.example.invalid", Port: 21, Username: "anonymous"}}
	details := []QueueItemDetail{{Path: "/a.bin", Name: "a.bin"}}

	for _, action := range []ConflictAction{ConflictNewerOnly, ConflictMD5Verify, "from_the_future"} {
		if _, err := bridge.SubmitManifestJob(context.Background(), OpMove, src, tgt, details, "/d", action); err == nil || !strings.Contains(err.Error(), string(action)) {
			t.Errorf("manifest %q: want a refusal naming the policy, got %v", action, err)
		}
		// A nil source proves the refusal comes before the source is read.
		if _, err := bridge.SubmitServerJob(context.Background(), OpMove, nil, tgt, []string{"/a.bin"}, "/d", action); err == nil || !strings.Contains(err.Error(), string(action)) {
			t.Errorf("server scan %q: want a refusal naming the policy, got %v", action, err)
		}
	}
	if n := requests.Load(); n != 0 {
		t.Fatalf("refused jobs reached the server %d times", n)
	}
}
