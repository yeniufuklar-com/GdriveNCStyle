package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gdrive_mirror_wails/pkg/relayserver"
)

const RelayServerVersion = "3.11.15"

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
	case "reset-supervisor-password":
		os.Exit(runResetSupervisorPassword(args))
	case "reset-admin-password":
		os.Exit(runResetAdminPassword(args))
	case "run":
		os.Exit(runServer(args))
	default:
		fmt.Fprintf(os.Stderr, "Bilinmeyen alt komut: %s (kullanım: run | version | reset-supervisor-password | reset-admin-password)\n", sub)
		os.Exit(2)
	}
}

func runResetSupervisorPassword(args []string) int {
	fs := flag.NewFlagSet("reset-supervisor-password", flag.ContinueOnError)
	dataDir := fs.String("data-dir", envOr("RELAY_DATA_DIR", relayserver.DefaultDataDir), "Röle veri dizini")
	newPass := fs.String("password", "", "Yeni supervisor parolası (boşsa rastgele üretilir)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	dbPath := filepath.Join(*dataDir, relayserver.DatabaseFileName)
	store, err := relayserver.OpenStore(dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Veritabanı açılamadı: %v\n", err)
		return 1
	}
	defer store.Close()

	plain := strings.TrimSpace(*newPass)
	if plain == "" {
		g, gErr := relayserver.GenerateRandomPassword(20)
		if gErr != nil {
			fmt.Fprintf(os.Stderr, "Rastgele parola üretilemedi: %v\n", gErr)
			return 1
		}
		plain = g
	}
	if len(plain) < 8 {
		fmt.Fprintln(os.Stderr, "Hata: supervisor parolası en az 8 karakter olmalıdır.")
		return 2
	}
	hash, err := relayserver.HashPassword(plain)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Parola hash'lenemedi: %v\n", err)
		return 1
	}
	newVer, err := store.UpdateSupervisorPassword(hash)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Parola güncellenemedi: %v\n", err)
		return 1
	}
	fmt.Printf("Supervisor parolası sıfırlandı (password_version=%d).\n", newVer)
	if strings.TrimSpace(*newPass) == "" {
		fmt.Printf("Yeni rastgele parola: %s\n", plain)
	}
	return 0
}

func runResetAdminPassword(args []string) int {
	fs := flag.NewFlagSet("reset-admin-password", flag.ContinueOnError)
	dataDir := fs.String("data-dir", envOr("RELAY_DATA_DIR", relayserver.DefaultDataDir), "Röle veri dizini")
	newPass := fs.String("password", "", "Yeni admin parolası (boşsa rastgele üretilir)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	store, err := relayserver.OpenStore(filepath.Join(*dataDir, relayserver.DatabaseFileName))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Veritabanı açılamadı: %v\n", err)
		return 1
	}
	defer store.Close()

	plain := strings.TrimSpace(*newPass)
	if plain == "" {
		g, gErr := relayserver.GenerateRandomPassword(20)
		if gErr != nil {
			fmt.Fprintf(os.Stderr, "Rastgele parola üretilemedi: %v\n", gErr)
			return 1
		}
		plain = g
	}
	if len(plain) < 8 {
		fmt.Fprintln(os.Stderr, "Hata: admin parolası en az 8 karakter olmalıdır.")
		return 2
	}
	hash, err := relayserver.HashPassword(plain)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Parola hash'lenemedi: %v\n", err)
		return 1
	}
	if err := store.UpdateAdminPassword(hash); err != nil {
		fmt.Fprintf(os.Stderr, "Parola güncellenemedi: %v\n", err)
		return 1
	}
	fmt.Println("Admin parolası sıfırlandı.")
	if strings.TrimSpace(*newPass) == "" {
		fmt.Printf("Yeni rastgele admin parolası: %s\n", plain)
	}
	return 0
}

func runServer(args []string) int {
	cfg := relayserver.DefaultConfig()
	cfg.Version = RelayServerVersion

	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.StringVar(&cfg.ListenAddr, "listen", envOr("RELAY_LISTEN", cfg.ListenAddr), "HTTP/TLS dinleme adresi")
	fs.StringVar(&cfg.DataDir, "data-dir", envOr("RELAY_DATA_DIR", cfg.DataDir), "Röle veri dizini")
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
	cfg.Normalize()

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
	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("[gdrivetools-relay] v%s dinliyor: %s (max_concurrent=%d, max_per_host=%d)",
			cfg.Version, cfg.ListenAddr, cfg.GlobalMaxConcurrent, cfg.MaxPerHost)
		if cfg.TLSCertFile != "" && cfg.TLSKeyFile != "" {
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
