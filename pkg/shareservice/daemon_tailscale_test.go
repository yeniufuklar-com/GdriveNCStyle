package shareservice

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/ncommander"
)

func TestDaemonWaitsForTailscaleNodeBeforeLoadingShares(t *testing.T) {
	cases := []struct {
		name      string
		authKey   string
		savedLog  bool
		free      bool // the other owner lets go
		wantCalls int32
	}{
		{name: "nothing to wait for", wantCalls: 0},
		{name: "auth key, node released", authKey: "tskey-auth-test", free: true, wantCalls: 1},
		{name: "saved login, node released", savedLog: true, free: true, wantCalls: 1},
		{name: "never released", authKey: "tskey-auth-test", wantCalls: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			restore := appdir.Override(tmp)
			defer restore()
			cfg := &config.AppConfig{
				NCShareIncludePublicIP:  boolPtr(false),
				NCShareEnableUPnP:       boolPtr(false),
				NCShareFixedPort:        freeTCPPort(t),
				NCShareTailscaleAuthKey: tc.authKey,
				ShareService:            config.DefaultShareServiceConfig(),
			}
			if err := config.SaveConfig(cfg); err != nil {
				t.Fatal(err)
			}
			if tc.savedLog {
				dir := filepath.Join(tmp, "tsnet-state")
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "tailscaled.state"), []byte(`{"_current-profile":"p"}`), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			release := make(chan struct{})
			var calls atomic.Int32
			origWait, origTimeout := waitTailscaleFree, tailscaleNodeWait
			defer func() { waitTailscaleFree, tailscaleNodeWait = origWait, origTimeout }()
			tailscaleNodeWait = 5 * time.Second
			if !tc.free {
				tailscaleNodeWait = 300 * time.Millisecond
			}
			waitTailscaleFree = func(ctx context.Context) error {
				calls.Add(1)
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ncommander.ErrTailscaleNodeBusy
				}
			}

			d, err := NewDaemon("test", tmp)
			if err != nil {
				t.Fatal(err)
			}
			if err := d.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
			defer func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = d.Shutdown(ctx)
			}()

			if tc.free {
				early, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
				defer cancel()
				if d.WaitSharesLoaded(early) == nil {
					t.Fatal("shares loaded while another process owned the node")
				}
				close(release)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := d.WaitSharesLoaded(ctx); err != nil {
				t.Fatalf("shares never loaded: %v", err)
			}
			if calls.Load() != tc.wantCalls {
				t.Fatalf("wait calls = %d, want %d", calls.Load(), tc.wantCalls)
			}
		})
	}
}
