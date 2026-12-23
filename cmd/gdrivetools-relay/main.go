package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gdrive_mirror_wails/pkg/relayserver"
)

const RelayServerVersion = "3.11.21"

const installedRelayEnvFile = "/etc/gdrivetools-relay/relay.env"

var (
	errResetPasswordWeak  = errors.New("parola en az 8 karakter olmalıdır")
	errResetPasswordBlank = errors.New("parola yalnızca boşluklardan oluşamaz")
)

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envIntOr(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

// resolveRelayDataDir finds the relay data directory using the same precedence
// for the server and the reset commands: explicit flag > RELAY_DATA_DIR >
// installed /etc/gdrivetools-relay/relay.env > portable default.
func resolveRelayDataDir(explicit, envValue, envFile string) string {
	if v := strings.TrimSpace(explicit); v != "" {
		return v
	}
	if v := strings.TrimSpace(envValue); v != "" {
		return v
	}
	if v := readEnvFileValue(envFile, "RELAY_DATA_DIR"); v != "" {
		return v
	}
	return relayserver.DefaultDataDir
}

func readEnvFileValue(path, key string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) != key {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 {
			if (v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'') {
				v = v[1 : len(v)-1]
			}
		}
		return strings.TrimSpace(v)
	}
	return ""
}

func relayDatabasePath(dataDir string) string {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		dir = relayserver.DefaultDataDir
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	return filepath.Join(dir, relayserver.DatabaseFileName)
}

func openExistingStoreForReset(dbPath string) (*relayserver.Store, error) {
	st, err := os.Stat(dbPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("veritabanı bulunamadı: %s (yanlış veri dizini olabilir; kurulu VPS'te --data-dir /var/lib/gdrivetools-relay kullanın)", dbPath)
		}
		return nil, err
	}
	if st.IsDir() {
		return nil, fmt.Errorf("veritabanı yolu bir dizin: %s", dbPath)
	}
	return relayserver.OpenStore(dbPath)
}

func chooseResetPassword(raw string) (plain, generated string, err error) {
	if raw == "" {
		g, gErr := relayserver.GenerateRandomPassword(20)
		if gErr != nil {
			return "", "", fmt.Errorf("rastgele parola üretilemedi: %w", gErr)
		}
		return g, g, nil
	}
	if strings.TrimSpace(raw) == "" {
		return "", "", errResetPasswordBlank
	}
	if len(raw) < 8 {
		return "", "", errResetPasswordWeak
	}
	return raw, "", nil
}

func resetSupervisorPasswordInStore(store *relayserver.Store, raw string) (int64, string, error) {
	plain, generated, err := chooseResetPassword(raw)
	if err != nil {
		return 0, "", err
	}
	hash, err := relayserver.HashPassword(plain)
	if err != nil {
		return 0, "", fmt.Errorf("parola hash'lenemedi: %w", err)
	}
	newVer, err := store.UpdateSupervisorPassword(hash)
	if err != nil {
		return 0, "", fmt.Errorf("parola güncellenemedi: %w", err)
	}
	return newVer, generated, nil
}

func resetAdminPasswordInStore(store *relayserver.Store, raw string) (string, error) {
	plain, generated, err := chooseResetPassword(raw)
	if err != nil {
		return "", err
	}
	hash, err := relayserver.HashPassword(plain)
	if err != nil {
		return "", fmt.Errorf("parola hash'lenemedi: %w", err)
	}
	if err := store.UpdateAdminPassword(hash); err != nil {
		return "", fmt.Errorf("parola güncellenemedi: %w", err)
	}
	return generated, nil
}

// isLoopbackListen reports whether addr accepts connections from this machine
// only. An empty host listens on every interface.
func isLoopbackListen(addr string) (bool, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false, err
	}
	if strings.EqualFold(host, "localhost") {
		return true, nil
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback(), nil
}

// validateExposure refuses a listener that others can reach unless logging in to
// the API requires a secret.
func validateExposure(cfg relayserver.Config) error {
	loopback, err := isLoopbackListen(cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("dinleme adresi çözümlenemedi (RELAY_LISTEN): %w", err)
	}
	if loopback {
		return nil
	}
	// The API accepts either mode, so a token does not make up for a Basic login
	// that needs no password.
	if strings.TrimSpace(cfg.APIUsername) != "" && cfg.APIPassword == "" {
		return fmt.Errorf("%q adresi dışarıya açık ve RELAY_API_USER tanımlı ama RELAY_API_PASS boş: kullanıcı adı parolasız giriş yapabilir. RELAY_API_PASS tanımlayın, RELAY_API_USER değerini kaldırıp RELAY_API_TOKEN kullanın ya da RELAY_LISTEN için loopback bir adres (örn. 127.0.0.1:8443) kullanın", cfg.ListenAddr)
	}
	if strings.TrimSpace(cfg.APIToken) != "" || cfg.APIPassword != "" {
		return nil
	}
	return fmt.Errorf("%q adresi dışarıya açık ama API kimlik bilgisi yok: RELAY_API_USER/RELAY_API_PASS veya RELAY_API_TOKEN tanımlayın ya da RELAY_LISTEN için loopback bir adres (örn. 127.0.0.1:8443) kullanın", cfg.ListenAddr)
}

// Exit codes of the preflight subcommand; scripts/relay_vps.sh depends on them.
const (
	preflightOK      = 0
	preflightError   = 1
	preflightExposed = 3
	preflightBusy    = 4
)

// readServiceEnv reads relay.env the way systemd's EnvironmentFile= does for the
// lines the installer writes: a later line wins and a name that is not a plain
// variable name (such as "export X") is ignored.
func readServiceEnv(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	values := map[string]string{}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || strings.ContainsAny(k, " \t") {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		values[k] = v
	}
	return values, scanner.Err()
}

// sqliteFileURI builds the file: URI of a database. A Windows path becomes
// file:///C:/dir/x.db; without the third slash SQLite reads "C:" as a host.
func sqliteFileURI(dbPath string, query url.Values) string {
	p := filepath.ToSlash(dbPath)
	if len(p) > 1 && p[1] == ':' {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p, RawQuery: query.Encode()}
	return u.String()
}

// countActiveJobs counts the jobs a restart would interrupt: scanning, running
// with stored credentials or with an item in flight, or queued with the
// credentials it needs to run. It only reads: it neither
// creates nor migrates anything. A missing database means no jobs.
func countActiveJobs(dbPath string) (int, error) {
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	query := url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(5000)"}}
	wal, err := os.Stat(dbPath + "-wal")
	switch {
	case errors.Is(err, os.ErrNotExist):
		// Everything is in the main file. immutable keeps SQLite from creating
		// the -wal and -shm files a WAL database would otherwise need.
		query.Set("immutable", "1")
	case err != nil:
		return 0, err
	default:
		if _, err := os.Stat(dbPath + "-shm"); err != nil {
			if !errors.Is(err, os.ErrNotExist) || wal.Size() > 0 {
				return 0, fmt.Errorf("-wal dosyası -shm olmadan okunamıyor (servisi bir kez başlatıp durdurun): %w", err)
			}
			query.Set("immutable", "1")
		}
	}
	db, err := sql.Open("sqlite", sqliteFileURI(dbPath, query))
	if err != nil {
		return 0, err
	}
	defer db.Close()

	var n int
	err = db.QueryRow(`SELECT COUNT(*) FROM relay_jobs
		WHERE status = ?
		   OR (status IN (?, ?) AND cred_envelope_enc IS NOT NULL)
		   OR (status = ? AND EXISTS (
		       SELECT 1 FROM relay_items i WHERE i.job_id = relay_jobs.id AND i.status = ?))`,
		relayserver.JobStatusScanning, relayserver.JobStatusPending, relayserver.JobStatusRunning,
		relayserver.JobStatusRunning, relayserver.ItemStatusRunning).Scan(&n)
	return n, err
}

// runPreflight reports, without starting or changing anything, whether this
// binary could replace the installed service now.
func runPreflight(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("preflight", flag.ContinueOnError)
	fs.SetOutput(stderr)
	envFile := fs.String("env-file", installedRelayEnvFile, "Servisin ortam dosyası")
	if err := fs.Parse(args); err != nil {
		return preflightError
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "Hata: beklenmeyen argüman: %s\n", fs.Arg(0))
		return preflightError
	}
	env, err := readServiceEnv(*envFile)
	if err != nil {
		fmt.Fprintf(stderr, "Hata: ortam dosyası okunamadı: %v\n", err)
		return preflightError
	}
	// The same values and fallbacks runServer takes from its environment.
	value := func(key string) string { return strings.TrimSpace(env[key]) }
	cfg := relayserver.DefaultConfig()
	if v := value("RELAY_LISTEN"); v != "" {
		cfg.ListenAddr = v
	}
	cfg.APIUsername = value("RELAY_API_USER")
	cfg.APIPassword = value("RELAY_API_PASS")
	cfg.APIToken = value("RELAY_API_TOKEN")
	cfg.DataDir = resolveRelayDataDir("", env["RELAY_DATA_DIR"], *envFile)
	if !filepath.IsAbs(cfg.DataDir) {
		// systemd starts the service in "/".
		cfg.DataDir = filepath.Join("/", cfg.DataDir)
	}
	cfg.Normalize()

	fmt.Fprintf(stdout, "version=%s\n", RelayServerVersion)
	code, exposure := preflightOK, "ok"
	if err := validateExposure(cfg); err != nil {
		code, exposure = preflightExposed, strings.Join(strings.Fields(err.Error()), " ")
	}
	fmt.Fprintf(stdout, "exposure=%s\n", exposure)

	active, err := countActiveJobs(filepath.Join(cfg.DataDir, relayserver.DatabaseFileName))
	if err != nil {
		fmt.Fprintf(stderr, "Hata: veritabanı okunamadı: %v\n", err)
		return preflightError
	}
	fmt.Fprintf(stdout, "active_jobs=%d\n", active)
	if code == preflightOK && active > 0 {
		return preflightBusy
	}
	return code
}

func tlsEnabled(cfg relayserver.Config) bool {
	return cfg.TLSCertFile != "" && cfg.TLSKeyFile != ""
}

// exposureWarning returns the log line for a public listener without TLS, or "".
func exposureWarning(cfg relayserver.Config) string {
	if loopback, err := isLoopbackListen(cfg.ListenAddr); err != nil || loopback || tlsEnabled(cfg) {
		return ""
	}
	return fmt.Sprintf("UYARI: %s adresinde TLS olmadan dinleniyor; önünde TLS sonlandıran bir ters vekil yoksa parolalar ağda açık gider (RELAY_TLS_CERT/RELAY_TLS_KEY).", cfg.ListenAddr)
}

// newHTTPServer has no ReadTimeout or WriteTimeout on purpose: they would cut
// SSE streams. JSON bodies get their own read deadline in relayserver.
func newHTTPServer(cfg relayserver.Config, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

func main() {
	sub := "run"
	args := os.Args[1:]
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		args = args[1:]
	}

	switch sub {
	case "version":
		fmt.Println(RelayServerVersion)
	case "preflight":
		os.Exit(runPreflight(args, os.Stdout, os.Stderr))
	case "reset-supervisor-password":
		os.Exit(runResetSupervisorPassword(args))
	case "reset-admin-password":
		os.Exit(runResetAdminPassword(args))
	case "run":
		os.Exit(runServer(args))
	default:
		fmt.Fprintf(os.Stderr, "Bilinmeyen alt komut: %s (kullanım: run | version | preflight | reset-supervisor-password | reset-admin-password)\n", sub)
		os.Exit(2)
	}
}

func runResetSupervisorPassword(args []string) int {
	fs := flag.NewFlagSet("reset-supervisor-password", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "Röle veri dizini (boşsa RELAY_DATA_DIR veya /etc/gdrivetools-relay/relay.env kullanılır)")
	newPass := fs.String("password", "", "Yeni supervisor parolası (boşsa rastgele üretilir)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	dbPath := relayDatabasePath(resolveRelayDataDir(*dataDir, os.Getenv("RELAY_DATA_DIR"), installedRelayEnvFile))
	store, err := openExistingStoreForReset(dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Veritabanı açılamadı: %v\n", err)
		return 1
	}
	defer store.Close()

	newVer, generated, err := resetSupervisorPasswordInStore(store, *newPass)
	if err != nil {
		if errors.Is(err, errResetPasswordWeak) || errors.Is(err, errResetPasswordBlank) {
			fmt.Fprintf(os.Stderr, "Hata: %v.\n", err)
			return 2
		}
		fmt.Fprintf(os.Stderr, "Hata: %v\n", err)
		return 1
	}
	fmt.Printf("Supervisor parolası sıfırlandı (password_version=%d).\nVeritabanı: %s\n", newVer, dbPath)
	if generated != "" {
		fmt.Printf("Yeni rastgele parola: %s\n", generated)
	}
	return 0
}

func runResetAdminPassword(args []string) int {
	fs := flag.NewFlagSet("reset-admin-password", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "Röle veri dizini (boşsa RELAY_DATA_DIR veya /etc/gdrivetools-relay/relay.env kullanılır)")
	newPass := fs.String("password", "", "Yeni admin parolası (boşsa rastgele üretilir)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	dbPath := relayDatabasePath(resolveRelayDataDir(*dataDir, os.Getenv("RELAY_DATA_DIR"), installedRelayEnvFile))
	store, err := openExistingStoreForReset(dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Veritabanı açılamadı: %v\n", err)
		return 1
	}
	defer store.Close()

	generated, err := resetAdminPasswordInStore(store, *newPass)
	if err != nil {
		if errors.Is(err, errResetPasswordWeak) || errors.Is(err, errResetPasswordBlank) {
			fmt.Fprintf(os.Stderr, "Hata: %v.\n", err)
			return 2
		}
		fmt.Fprintf(os.Stderr, "Hata: %v\n", err)
		return 1
	}
	fmt.Printf("Admin parolası sıfırlandı.\nVeritabanı: %s\n", dbPath)
	if generated != "" {
		fmt.Printf("Yeni rastgele admin parolası: %s\n", generated)
	}
	return 0
}

func runServer(args []string) int {
	cfg := relayserver.DefaultConfig()
	cfg.Version = RelayServerVersion

	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.StringVar(&cfg.ListenAddr, "listen", envOr("RELAY_LISTEN", cfg.ListenAddr), "HTTP/TLS dinleme adresi")
	dataDirFlag := fs.String("data-dir", "", "Röle veri dizini (boşsa RELAY_DATA_DIR veya /etc/gdrivetools-relay/relay.env kullanılır)")
	fs.StringVar(&cfg.TLSCertFile, "tls-cert", envOr("RELAY_TLS_CERT", ""), "TLS sertifika dosyası (PEM)")
	fs.StringVar(&cfg.TLSKeyFile, "tls-key", envOr("RELAY_TLS_KEY", ""), "TLS özel anahtar dosyası (PEM)")
	fs.StringVar(&cfg.APIUsername, "api-user", envOr("RELAY_API_USER", ""), "API Basic Auth kullanıcı adı")
	fs.StringVar(&cfg.APIPassword, "api-pass", envOr("RELAY_API_PASS", ""), "API Basic Auth parolası")
	fs.StringVar(&cfg.APIToken, "api-token", envOr("RELAY_API_TOKEN", ""), "API Bearer token")
	fs.StringVar(&cfg.RcloneURL, "rclone-url", envOr("RELAY_RCLONE_URL", cfg.RcloneURL), "Loopback rclone rcd URL")
	fs.StringVar(&cfg.RcloneUsername, "rclone-user", envOr("RELAY_RCLONE_USER", ""), "Loopback rclone kullanıcı adı")
	fs.StringVar(&cfg.RclonePassword, "rclone-pass", envOr("RELAY_RCLONE_PASS", ""), "Loopback rclone parolası")
	fs.StringVar(&cfg.MasterKeyHex, "master-key", envOr("RELAY_MASTER_KEY", ""), "32 byte hex master key")
	fs.StringVar(&cfg.InitialSupervisorPassword, "supervisor-init-password", envOr("RELAY_SUPERVISOR_INIT_PASSWORD", ""), "İlk kurulum supervisor parolası")
	fs.StringVar(&cfg.InitialAdminPassword, "admin-init-password", envOr("RELAY_ADMIN_INIT_PASSWORD", ""), "İlk kurulum admin parolası")
	fs.IntVar(&cfg.GlobalMaxConcurrent, "max-concurrent", envIntOr("RELAY_MAX_CONCURRENT", cfg.GlobalMaxConcurrent), "Küresel maksimum eşzamanlı aktarım")
	fs.IntVar(&cfg.MaxPerHost, "max-per-host", envIntOr("RELAY_MAX_PER_HOST", cfg.MaxPerHost), "Host başına maksimum eşzamanlı aktarım")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg.DataDir = resolveRelayDataDir(*dataDirFlag, os.Getenv("RELAY_DATA_DIR"), installedRelayEnvFile)
	if abs, err := filepath.Abs(cfg.DataDir); err == nil {
		cfg.DataDir = abs
	}
	cfg.Normalize()
	if err := validateExposure(cfg); err != nil {
		log.Printf("[gdrivetools-relay] başlatılmadı: %v", err)
		return 1
	}
	if warning := exposureWarning(cfg); warning != "" {
		log.Printf("[gdrivetools-relay] %s", warning)
	}

	masterKey, err := relayserver.LoadOrGenerateMasterKey(cfg.DataDir, cfg.MasterKeyHex)
	if err != nil {
		log.Fatalf("[gdrivetools-relay] master key hatası: %v", err)
	}
	cipher, err := relayserver.NewEnvelopeCipher(masterKey)
	if err != nil {
		log.Fatalf("[gdrivetools-relay] cipher hatası: %v", err)
	}

	dbPath := filepath.Join(cfg.DataDir, relayserver.DatabaseFileName)
	store, err := relayserver.OpenStore(dbPath)
	if err != nil {
		log.Fatalf("[gdrivetools-relay] veritabanı hatası: %v", err)
	}
	defer store.Close()
	log.Printf("[gdrivetools-relay] veritabanı: %s", dbPath)

	supExisted := store.HasSupervisorPassword()
	generatedPass, err := store.EnsureSupervisorPassword(cfg.InitialSupervisorPassword)
	if err != nil {
		log.Fatalf("[gdrivetools-relay] supervisor parola kurulum hatası: %v", err)
	}
	if generatedPass != "" {
		log.Printf("[gdrivetools-relay] İLK KURULUM SUPERVISOR PAROLASI: %s (lütfen hemen kaydedip değiştirin)", generatedPass)
	}

	generatedAdmin, err := store.EnsureAdminPassword(cfg.InitialAdminPassword, supExisted)
	if err != nil {
		log.Fatalf("[gdrivetools-relay] admin parola kurulum hatası: %v", err)
	}
	if generatedAdmin != "" {
		log.Printf("[gdrivetools-relay] İLK KURULUM ADMIN PAROLASI: %s (lütfen hemen kaydedin)", generatedAdmin)
	} else if supExisted && cfg.InitialAdminPassword == "" {
		log.Printf("[gdrivetools-relay] Not: Admin parolası henüz ayrı belirlenmediyse mevcut Supervisor parolasıyla aynıdır; masaüstünden değiştirin.")
	}

	backend := relayserver.NewRcloneBackend(cfg.RcloneURL, cfg.RcloneUsername, cfg.RclonePassword, cfg.PollInterval)
	engine := relayserver.NewEngine(store, cipher, backend, cfg)
	if err := engine.Start(context.Background()); err != nil {
		log.Fatalf("[gdrivetools-relay] engine başlatma hatası: %v", err)
	}
	defer engine.Stop()

	srv := relayserver.NewServer(cfg, store, cipher, engine, masterKey)
	httpSrv := newHTTPServer(cfg, srv.Handler())

	errCh := make(chan error, 1)
	go func() {
		log.Printf("[gdrivetools-relay] v%s dinliyor: %s (max_concurrent=%d, max_per_host=%d)",
			cfg.Version, cfg.ListenAddr, cfg.GlobalMaxConcurrent, cfg.MaxPerHost)
		if tlsEnabled(cfg) {
			httpSrv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
			errCh <- httpSrv.ListenAndServeTLS(cfg.TLSCertFile, cfg.TLSKeyFile)
		} else {
			errCh <- httpSrv.ListenAndServe()
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-sigCh:
		log.Printf("[gdrivetools-relay] kapatma sinyali alındı: %v", sig)
	case serveErr := <-errCh:
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			log.Printf("[gdrivetools-relay] HTTP sunucu hatası: %v", serveErr)
			return 1
		}
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutCtx)
	return 0
}
