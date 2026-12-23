package main

import (
	"bytes"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gdrive_mirror_wails/pkg/relayserver"
)

// newPreflightFixture writes a relay.env whose data directory is <tmp>/data and
// returns both paths. Nothing inside the data directory is created.
func newPreflightFixture(t *testing.T, extraEnv string) (envFile, dataDir string) {
	t.Helper()
	root := t.TempDir()
	dataDir = filepath.Join(root, "data")
	envFile = filepath.Join(root, "relay.env")
	body := "RELAY_LISTEN=0.0.0.0:8443\nRELAY_API_USER=relay\nRELAY_API_PASS=test-pass\nRELAY_DATA_DIR=" + dataDir + "\n" + extraEnv
	if err := os.WriteFile(envFile, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return envFile, dataDir
}

type testJob struct {
	status string
	cred   bool
}

// seedJobs creates the real relay schema and inserts jobs. With keepOpen the
// writer stays connected, so the rows live in the -wal file as on a running relay.
func seedJobs(t *testing.T, dataDir string, keepOpen bool, jobs ...testJob) {
	t.Helper()
	dbPath := filepath.Join(dataDir, relayserver.DatabaseFileName)
	store, err := relayserver.OpenStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if keepOpen {
		t.Cleanup(func() { _ = db.Close() })
		if _, err := db.Exec("PRAGMA wal_autocheckpoint=0"); err != nil {
			t.Fatal(err)
		}
	}
	for i, j := range jobs {
		var cred any
		if j.cred {
			cred = []byte{1}
		}
		if _, err := db.Exec(`INSERT INTO relay_jobs
			(id, client_id, op_type, conflict_policy, status, scan_mode, cred_envelope_enc, created_at, updated_at)
			VALUES (?, 'c', 'copy', 'skip', ?, 'server', ?, 'now', 'now')`,
			string(rune('a'+i)), j.status, cred); err != nil {
			t.Fatal(err)
		}
	}
	if !keepOpen {
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// snapshot reads every file of dir. The -shm index is shared memory that any
// reader may touch, so only its presence is compared.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return out
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), "-shm") {
			out[e.Name()] = ""
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

func assertUnchanged(t *testing.T, before, after map[string]string) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("preflight changed the file set: %d files before, %d after", len(before), len(after))
	}
	for name, content := range before {
		got, ok := after[name]
		if !ok || got != content {
			t.Fatalf("preflight changed %s", name)
		}
	}
}

func preflight(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := runPreflight(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func wantLines(active string) string {
	return "version=" + RelayServerVersion + "\nexposure=ok\nactive_jobs=" + active + "\n"
}

func TestSQLiteFileURI(t *testing.T) {
	q := url.Values{"mode": {"ro"}}
	for path, want := range map[string]string{
		"/var/lib/relay/a?b#c%20/relay.db": "file:///var/lib/relay/a%3Fb%23c%2520/relay.db?mode=ro",
		"C:/Users/x y/relay.db":            "file:///C:/Users/x%20y/relay.db?mode=ro",
	} {
		if got := sqliteFileURI(path, q); got != want {
			t.Errorf("%s: got %s, want %s", path, got, want)
		}
	}
}

func TestPreflightMissingDatabaseIsZeroAndCreatesNothing(t *testing.T) {
	envFile, dataDir := newPreflightFixture(t, "")
	code, stdout, stderr := preflight(t, "--env-file", envFile)
	if code != 0 || stdout != wantLines("0") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Fatalf("data directory must not be created: %v", err)
	}
}

func TestPreflightIdleDatabase(t *testing.T) {
	envFile, dataDir := newPreflightFixture(t, "")
	seedJobs(t, dataDir, false,
		testJob{relayserver.JobStatusCompleted, false},
		testJob{relayserver.JobStatusFailed, true},
		testJob{relayserver.JobStatusCancelled, false},
		testJob{relayserver.JobStatusPaused, true},
		testJob{relayserver.JobStatusPausedQuota, true},
		testJob{relayserver.JobStatusPending, false}, // no credentials: cannot run
	)
	before := snapshot(t, dataDir)
	code, stdout, stderr := preflight(t, "--env-file", envFile)
	if code != 0 || stdout != wantLines("0") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	assertUnchanged(t, before, snapshot(t, dataDir))
}

func TestPreflightActiveJobsInLiveWAL(t *testing.T) {
	envFile, dataDir := newPreflightFixture(t, "")
	seedJobs(t, dataDir, true,
		testJob{relayserver.JobStatusScanning, false},
		testJob{relayserver.JobStatusRunning, true},
		testJob{relayserver.JobStatusPending, true},
		testJob{relayserver.JobStatusCompleted, false},
	)
	before := snapshot(t, dataDir)
	if before[relayserver.DatabaseFileName+"-wal"] == "" {
		t.Fatal("fixture must leave rows in the WAL file")
	}
	code, stdout, stderr := preflight(t, "--env-file", envFile)
	if code != 4 || stdout != wantLines("3") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	assertUnchanged(t, before, snapshot(t, dataDir))
}

func TestPreflightClosedWALDatabaseAndOddPath(t *testing.T) {
	envFile, dataDir := newPreflightFixture(t, "")
	odd := dataDir + " a?b#c%20"
	if runtime.GOOS == "windows" {
		odd = dataDir + " a#c%20" // '?' cannot be in a Windows name
	}
	seedJobs(t, dataDir, false, testJob{relayserver.JobStatusRunning, true})
	if err := os.Rename(dataDir, odd); err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(envFile)
	if err := os.WriteFile(envFile, append(body, []byte("RELAY_DATA_DIR=\""+odd+"\"\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, odd)
	code, stdout, stderr := preflight(t, "--env-file="+envFile)
	if code != 4 || stdout != wantLines("1") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	assertUnchanged(t, before, snapshot(t, odd))
}

// A RUNNING job whose credentials expired is never picked again and is not
// reset at startup; it must not block every later deploy.
func TestPreflightRunningWithoutCredentials(t *testing.T) {
	envFile, dataDir := newPreflightFixture(t, "")
	seedJobs(t, dataDir, false,
		testJob{relayserver.JobStatusRunning, false}, // id "a": nothing in flight
		testJob{relayserver.JobStatusRunning, false}, // id "b": one item in flight
	)
	if code, stdout, stderr := preflight(t, "--env-file", envFile); code != 0 || stdout != wantLines("0") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	db, err := sql.Open("sqlite", filepath.Join(dataDir, relayserver.DatabaseFileName))
	if err != nil {
		t.Fatal(err)
	}
	for job, status := range map[string]string{"a": relayserver.ItemStatusPending, "b": relayserver.ItemStatusRunning} {
		if _, err := db.Exec(`INSERT INTO relay_items (job_id, src_rel_path, dst_rel_path, name, status, updated_at)
			VALUES (?, 's', 'd', 'n', ?, 'now')`, job, status); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if code, stdout, stderr := preflight(t, "--env-file", envFile); code != 4 || stdout != wantLines("1") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestPreflightExposureRefused(t *testing.T) {
	// Later lines win, as systemd reads an EnvironmentFile.
	envFile, dataDir := newPreflightFixture(t, "RELAY_API_PASS=\n")
	seedJobs(t, dataDir, false, testJob{relayserver.JobStatusRunning, true})
	before := snapshot(t, dataDir)
	code, stdout, _ := preflight(t, "--env-file", envFile)
	lines := strings.Split(strings.TrimRight(stdout, "\n"), "\n")
	if code != 3 || len(lines) != 3 || !strings.HasPrefix(lines[1], "exposure=") ||
		!strings.Contains(lines[1], "RELAY_API_PASS") || lines[2] != "active_jobs=1" {
		t.Fatalf("code=%d stdout=%q", code, stdout)
	}
	assertUnchanged(t, before, snapshot(t, dataDir))
}

func TestPreflightIgnoresTheCallersEnvironment(t *testing.T) {
	t.Setenv("RELAY_API_TOKEN", "test-token")
	t.Setenv("RELAY_LISTEN", "127.0.0.1:1")
	envFile, _ := newPreflightFixture(t, "RELAY_API_USER=\nRELAY_API_PASS=\n")
	if code, stdout, _ := preflight(t, "--env-file", envFile); code != 3 {
		t.Fatalf("only the env file counts: code=%d stdout=%q", code, stdout)
	}
}

func TestPreflightErrors(t *testing.T) {
	garbage, garbageDir := newPreflightFixture(t, "")
	if err := os.MkdirAll(garbageDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(garbageDir, relayserver.DatabaseFileName), []byte(strings.Repeat("not sqlite ", 200)), 0o600); err != nil {
		t.Fatal(err)
	}

	noTable, noTableDir := newPreflightFixture(t, "")
	if err := os.MkdirAll(noTableDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(noTableDir, relayserver.DatabaseFileName), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// A -wal without its -shm index cannot be read without creating a file.
	orphanWAL, orphanDir := newPreflightFixture(t, "")
	seedJobs(t, orphanDir, false)
	if err := os.WriteFile(filepath.Join(orphanDir, relayserver.DatabaseFileName+"-wal"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	// The data "directory" is a file, so the database path cannot be examined.
	notDir, notDirPath := newPreflightFixture(t, "")
	if err := os.WriteFile(notDirPath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := map[string][]string{
		"garbage database":   {"--env-file", garbage},
		"database w/o table": {"--env-file", noTable},
		"orphan WAL":         {"--env-file", orphanWAL},
		"data dir is a file": {"--env-file", notDir},
		"missing env file":   {"--env-file", filepath.Join(t.TempDir(), "none.env")},
		"unknown flag":       {"--nope"},
		"extra argument":     {"extra"},
	}
	if runtime.GOOS == "windows" {
		t.Log("skipping \"data dir is a file\": Windows reports a path below a file as missing, which means no jobs; the relay runs on Linux only")
		delete(cases, "data dir is a file")
	}
	for name, args := range cases {
		code, stdout, stderr := preflight(t, args...)
		if code != 1 || strings.Contains(stdout, "active_jobs=") || stderr == "" {
			t.Errorf("%s: code=%d stdout=%q stderr=%q", name, code, stdout, stderr)
		}
		if strings.Contains(stdout+stderr, "test-pass") {
			t.Errorf("%s: output leaks a secret", name)
		}
	}
}

func TestReadServiceEnvFollowsSystemd(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.env")
	body := "# c\n; c\nexport RELAY_API_TOKEN=ignored\nRELAY_LISTEN=1\r\n  RELAY_LISTEN = \"127.0.0.1:9\"  \nRELAY_API_PASS='a b'\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readServiceEnv(path)
	if err != nil {
		t.Fatal(err)
	}
	if got["RELAY_LISTEN"] != "127.0.0.1:9" || got["RELAY_API_PASS"] != "a b" || got["RELAY_API_TOKEN"] != "" {
		t.Fatalf("unexpected values for keys %v", len(got))
	}
}
