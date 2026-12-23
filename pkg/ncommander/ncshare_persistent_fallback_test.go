package ncommander

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLoadPersistentShares_BusyFixedPortFallsBackToEphemeral(t *testing.T) {
	// Occupy a port to simulate fixed port being temporarily busy on restart
	busyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer busyLn.Close()
	busyPort := busyLn.Addr().(*net.TCPAddr).Port

	tmpDir := t.TempDir()
	shareDir := filepath.Join(tmpDir, "shared_folder")
	if err := os.MkdirAll(shareDir, 0o755); err != nil {
		t.Fatal(err)
	}
	storageFile := filepath.Join(tmpDir, "nc_shares.json")
	storagePayload := NCShareStorageFile{
		Version: 1,
		Shares: []NCShareState{
			{
				ID:         "nc-busy-port-1",
				LocalPath:  shareDir,
				Name:       "BusyPortShare",
				ShareKind:  NCShareKindMagnet,
				Token:      "tok-busy-1234",
				Permission: NCSharePermRO,
				Port:       busyPort,
				UseTunnel:  false,
				Persistent: true,
				CreatedAt:  time.Now(),
			},
		},
	}
	raw, _ := json.Marshal(storagePayload)
	if err := os.WriteFile(storageFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	mgr := NewNCShareHostManager()
	defer mgr.Close()
	mgr.SetStoragePath(storageFile)
	mgr.SetUseTLS(false)
	mgr.SetNetworkConfig(NCShareNetworkConfig{
		FixedPort:       busyPort,
		IncludePublicIP: false,
		EnableUPnP:      false,
	})

	var logMu sync.Mutex
	var logs []string
	mgr.SetLogger(func(level, msg string) {
		logMu.Lock()
		logs = append(logs, level+":"+msg)
		logMu.Unlock()
	})

	loaded, err := mgr.LoadPersistentShares()
	if err != nil {
		t.Fatalf("expected LoadPersistentShares fallback to succeed, got err=%v", err)
	}
	if len(loaded) != 1 || loaded[0].ShareID != "nc-busy-port-1" {
		t.Fatalf("expected 1 loaded share, got %d", len(loaded))
	}
	if mgr.Port() == 0 || mgr.Port() == busyPort {
		t.Fatalf("expected fallback to a different non-zero port, got %d (busy=%d)", mgr.Port(), busyPort)
	}

	logMu.Lock()
	joined := strings.Join(logs, "\n")
	logMu.Unlock()
	if !strings.Contains(joined, "WARNING:NCShare:") {
		t.Fatalf("expected WARNING log for fixed port fallback, got: %s", joined)
	}
}

func TestAcquireSharedTsnetFunnelCtx_TimeoutDoesNotBlockWaiter(t *testing.T) {
	resetSharedTsnetFunnel()
	defer resetSharedTsnetFunnel()

	listenStarted := make(chan struct{})
	releaseListen := make(chan struct{})
	defer close(releaseListen)

	var firstWG sync.WaitGroup
	firstWG.Add(1)
	go func() {
		defer firstWG.Done()
		ctx1, cancel1 := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel1()
		_, _ = acquireSharedTsnetFunnelCtx(
			ctx1,
			"test-host|http://127.0.0.1:49821",
			"http",
			49821,
			"test-host.ts.net",
			false,
			func() (net.Listener, error) {
				close(listenStarted)
				<-releaseListen
				return nil, errors.New("delayed")
			},
			nil,
		)
	}()

	<-listenStarted

	start := time.Now()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel2()
	_, err := acquireSharedTsnetFunnelCtx(
		ctx2,
		"test-host|http://127.0.0.1:49821",
		"http",
		49821,
		"test-host.ts.net",
		false,
		nil,
		nil,
	)
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded for second caller while first is in-flight, got err=%v", err)
	}
	if elapsed > 400*time.Millisecond {
		t.Fatalf("second caller was blocked for too long (%v) despite 80ms context deadline", elapsed)
	}
	firstWG.Wait()
}

func TestAnnotateEntriesFromShares_MagnetAndWebLink(t *testing.T) {
	tmp := t.TempDir()
	magnetOnlyDir := filepath.Join(tmp, "magnet_only")
	bothDir := filepath.Join(tmp, "both_dir")
	filePath := filepath.Join(tmp, "report.pdf")
	plainDir := filepath.Join(tmp, "plain_dir")

	for _, d := range []string{magnetOnlyDir, bothDir, plainDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filePath, []byte("pdf"), 0o644); err != nil {
		t.Fatal(err)
	}

	entries := []FileEntry{
		{Name: "magnet_only", FullPath: magnetOnlyDir, IsDir: true},
		{Name: "both_dir", FullPath: bothDir, IsDir: true},
		{Name: "report.pdf", FullPath: filePath, IsDir: false},
		{Name: "plain_dir", FullPath: plainDir, IsDir: true},
	}

	shares := []NCShareInfo{
		{
			ShareID:      "sh-mag-1",
			LocalPath:    magnetOnlyDir,
			ShareKind:    NCShareKindMagnet,
			ActiveGuests: 3,
		},
		{
			ShareID:      "sh-mag-2",
			LocalPath:    bothDir,
			ShareKind:    NCShareKindMagnet,
			ActiveGuests: 0,
		},
		{
			ShareID:   "wl-dir-1",
			LocalPath: bothDir,
			ShareKind: NCShareKindWebLink,
		},
		{
			ShareID:   "wl-dir-2",
			LocalPath: bothDir,
			ShareKind: NCShareKindWebLink,
		},
		{
			ShareID:   "wl-file-1",
			LocalPath: filePath,
			ShareKind: NCShareKindWebLink,
		},
	}

	out := AnnotateEntriesFromShares(entries, shares)

	if !out[0].IsShared || out[0].ShareID != "sh-mag-1" || out[0].ShareActiveCount != 3 || out[0].WebLinkShared {
		t.Fatalf("unexpected annotation for magnetOnlyDir: %+v", out[0])
	}
	if !out[1].IsShared || out[1].ShareID != "sh-mag-2" || !out[1].WebLinkShared || out[1].WebLinkCount != 2 {
		t.Fatalf("unexpected annotation for bothDir: %+v", out[1])
	}
	if out[2].IsShared || !out[2].WebLinkShared || out[2].WebLinkShareID != "wl-file-1" || out[2].WebLinkCount != 1 {
		t.Fatalf("unexpected annotation for filePath: %+v", out[2])
	}
	if out[3].IsShared || out[3].WebLinkShared || out[3].WebLinkCount != 0 {
		t.Fatalf("unexpected annotation for plainDir: %+v", out[3])
	}
}

// A Windows machine: the wildcard address can be bound although another
// program holds the port on 127.0.0.1. The port must still count as busy.
func TestStartServer_PortHeldOnLoopbackOnly(t *testing.T) {
	const busyPort = 45678
	oldListen, oldProbe := listenTCP, probeLoopbackPort
	defer func() { listenTCP, probeLoopbackPort = oldListen, oldProbe }()
	probeLoopbackPort = true
	busyErr := errors.New("only one usage of each socket address")
	listenTCP = func(addr string) (net.Listener, error) {
		if addr == "127.0.0.1:45678" {
			return nil, busyErr
		}
		return net.Listen("tcp", "127.0.0.1:0")
	}

	mgr := NewNCShareHostManager()
	defer mgr.Close()
	mgr.SetUseTLS(false)
	mgr.SetNetworkConfig(NCShareNetworkConfig{FixedPort: busyPort})
	err := mgr.StartServer("")
	if err == nil || mgr.Port() != 0 {
		t.Fatalf("a port another program serves on 127.0.0.1 must be refused: err=%v port=%d", err, mgr.Port())
	}
	if !strings.Contains(err.Error(), busyErr.Error()) || !strings.Contains(err.Error(), "NCShare") {
		t.Errorf("the message must hold the cause and the way out: %v", err)
	}
	if err := mgr.StartServer("0.0.0.0:0"); err != nil {
		t.Fatalf("the fallback to a free port must work: %v", err)
	}
}
