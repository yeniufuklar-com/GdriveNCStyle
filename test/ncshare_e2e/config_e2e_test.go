//go:build e2e_ncshare

package ncshare_e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"gdrive_mirror_wails/pkg/config"
)

// =============================================================================
// Feature F1: AppConfig NCShare Network Fields (Tier 1 & Tier 2)
// =============================================================================

func TestE2E_F1_Tier1_AppConfigNCShareFields(t *testing.T) {
	t.Run("T1-F1-01_PopulatedFiveFieldRoundTrip", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.json")
		in := &config.AppConfig{
			NCSharePublicHost:      "share.example.com",
			NCShareFixedPort:       intPtr(8443),
			NCShareIncludePublicIP: boolPtr(false),
			NCShareEnableUPnP:      boolPtr(true),
			NCShareCloudflareToken: "cf-tok-123",
		}
		if err := config.SaveConfigToPath(in, cfgPath); err != nil {
			t.Fatalf("SaveConfigToPath: %v", err)
		}

		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("json.Unmarshal raw: %v", err)
		}
		for _, k := range []string{
			"ncshare_public_host",
			"ncshare_fixed_port",
			"ncshare_include_public_ip",
			"ncshare_enable_upnp",
			"ncshare_cloudflare_token",
		} {
			if _, ok := doc[k]; !ok {
				t.Fatalf("expected JSON key %q in saved config.json, got keys=%v", k, doc)
			}
		}

		got, err := config.LoadConfigFromPath(cfgPath)
		if err != nil {
			t.Fatalf("LoadConfigFromPath: %v", err)
		}
		if got.NCSharePublicHost != "share.example.com" ||
			got.NCShareFixedPortValue() != 8443 ||
			got.NCShareIncludePublicIP == nil || *got.NCShareIncludePublicIP != false ||
			!got.NCShareEnableUPnPEnabled() ||
			got.NCShareCloudflareToken != "cf-tok-123" {
			t.Fatalf("round-trip mismatch: got=%+v", got)
		}
	})

	t.Run("T1-F1-02_MissingFileDefaults", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "missing.json")
		got, err := config.LoadConfigFromPath(cfgPath)
		if err != nil {
			t.Fatalf("expected nil error on missing config, got %v", err)
		}
		if got.NCSharePublicHost != "" ||
			got.NCShareFixedPortValue() != config.DefaultNCShareFixedPort ||
			got.NCShareIncludePublicIP == nil || !*got.NCShareIncludePublicIP ||
			!got.NCShareEnableUPnPEnabled() ||
			got.NCShareCloudflareToken != "" {
			t.Fatalf("unexpected defaults: %+v", got)
		}
	})

	t.Run("T1-F1-03_LegacyConfigCompatibility", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(cfgPath, []byte(`{"selected_language":"en","concurrent_workers":8}`), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := config.LoadConfigFromPath(cfgPath)
		if err != nil {
			t.Fatalf("LoadConfigFromPath: %v", err)
		}
		if got.SelectedLanguage != "en" || got.ConcurrentWorkers != 8 {
			t.Fatalf("legacy fields lost: lang=%q workers=%d", got.SelectedLanguage, got.ConcurrentWorkers)
		}
		if !got.NCShareIncludePublicIPEnabled() || got.NCShareFixedPortValue() != config.DefaultNCShareFixedPort || got.NCSharePublicHost != "" {
			t.Fatalf("unexpected NCShare defaults on legacy config: %+v", got)
		}
	})

	t.Run("T1-F1-04_ZeroValueOmitemptyBehavior", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.json")
		in := &config.AppConfig{
			NCSharePublicHost:      "",
			NCShareFixedPort:       intPtr(0),
			NCShareIncludePublicIP: boolPtr(true),
			NCShareEnableUPnP:      boolPtr(false),
			NCShareCloudflareToken: "",
		}
		if err := config.SaveConfigToPath(in, cfgPath); err != nil {
			t.Fatalf("SaveConfigToPath: %v", err)
		}
		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		for _, omitted := range []string{"ncshare_public_host", "ncshare_cloudflare_token"} {
			if _, exists := doc[omitted]; exists {
				t.Fatalf("expected zero-value key %q to be omitted by omitempty", omitted)
			}
		}
		if v, exists := doc["ncshare_fixed_port"]; !exists || v != float64(0) {
			t.Fatalf("expected ncshare_fixed_port=0 to be serialized, got %v (exists=%v)", v, exists)
		}
		if v, exists := doc["ncshare_enable_upnp"]; !exists || v != false {
			t.Fatalf("expected ncshare_enable_upnp=false to be serialized, got %v (exists=%v)", v, exists)
		}
		if v, exists := doc["ncshare_include_public_ip"]; !exists || v != true {
			t.Fatalf("expected ncshare_include_public_ip=true to be serialized, got %v (exists=%v)", v, exists)
		}
	})

	t.Run("T1-F1-05_AtomicWriteAndFileMode", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.json")
		if err := config.SaveConfigToPath(&config.AppConfig{NCSharePublicHost: "atomic.test"}, cfgPath); err != nil {
			t.Fatalf("SaveConfigToPath: %v", err)
		}
		fi, err := os.Stat(cfgPath)
		if err != nil {
			t.Fatalf("Stat: %v", err)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
			t.Fatalf("expected mode 0600, got %o", fi.Mode().Perm())
		}
	})
}

func TestE2E_F1_Tier2_AppConfigBoundariesAndErrors(t *testing.T) {
	t.Run("T2-F1-01_CorruptedJSONReturnsError", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(cfgPath, []byte(`{"ncshare_fixed_port": 8443, `), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := config.LoadConfigFromPath(cfgPath); err == nil {
			t.Fatalf("expected JSON syntax error for truncated config.json")
		}
	})

	t.Run("T2-F1-02_CallerImmutabilityOnSave", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.json")
		in := &config.AppConfig{
			NCSharePublicHost:      "  a.com  ",
			NCShareFixedPort:       intPtr(70000),
			NCShareIncludePublicIP: nil,
			NCShareCloudflareToken: "\ttok\n",
		}
		if err := config.SaveConfigToPath(in, cfgPath); err != nil {
			t.Fatalf("SaveConfigToPath: %v", err)
		}
		if in.NCSharePublicHost != "  a.com  " || in.NCShareFixedPort == nil || *in.NCShareFixedPort != 70000 || in.NCShareIncludePublicIP != nil || in.NCShareCloudflareToken != "\ttok\n" {
			t.Fatalf("SaveConfigToPath mutated caller struct: %+v", in)
		}
		got, err := config.LoadConfigFromPath(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if got.NCSharePublicHost != "a.com" || got.NCShareFixedPort == nil || *got.NCShareFixedPort != 0 || !got.NCShareIncludePublicIPEnabled() || got.NCShareCloudflareToken != "tok" {
			t.Fatalf("saved normalized fields mismatch: %+v", got)
		}
	})

	t.Run("T2-F1-03_WrongJSONFieldTypes", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(cfgPath, []byte(`{"ncshare_fixed_port":"notanumber","ncshare_enable_upnp":"true"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := config.LoadConfigFromPath(cfgPath); err == nil {
			t.Fatalf("expected JSON type unmarshal error")
		}
	})

	t.Run("T2-F1-04_NestedNonExistentParentDir", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "nested", "sub", "config.json")
		if err := config.SaveConfigToPath(&config.AppConfig{NCShareFixedPort: intPtr(9443)}, cfgPath); err != nil {
			t.Fatalf("SaveConfigToPath: %v", err)
		}
		got, err := config.LoadConfigFromPath(cfgPath)
		if err != nil {
			t.Fatalf("LoadConfigFromPath: %v", err)
		}
		if got.NCShareFixedPortValue() != 9443 {
			t.Fatalf("expected port 9443, got %d", got.NCShareFixedPort)
		}
	})

	t.Run("T2-F1-05_IPv6AndSpecialTokenRoundTrip", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.json")
		in := &config.AppConfig{
			NCSharePublicHost:      "[2001:db8::1]:8443",
			NCShareCloudflareToken: "eyJ+a/b=123_-",
			NCShareIncludePublicIP: boolPtr(true),
		}
		if err := config.SaveConfigToPath(in, cfgPath); err != nil {
			t.Fatal(err)
		}
		got, err := config.LoadConfigFromPath(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if got.NCSharePublicHost != "[2001:db8::1]:8443" || got.NCShareCloudflareToken != "eyJ+a/b=123_-" {
			t.Fatalf("lossy round-trip: %+v", got)
		}
	})
}

// =============================================================================
// Feature F2: NCShareIncludePublicIPEnabled, NormalizeConfig & KeepBackendOnlySettings
// =============================================================================

func TestE2E_F2_Tier1_NormalizationAndKeepBackendOnlySettings(t *testing.T) {
	t.Run("T1-F2-01_PointerBoolFourStates", func(t *testing.T) {
		if !(&config.AppConfig{NCShareIncludePublicIP: nil}).NCShareIncludePublicIPEnabled() {
			t.Fatal("nil pointer must default to true")
		}
		if !(&config.AppConfig{NCShareIncludePublicIP: boolPtr(true)}).NCShareIncludePublicIPEnabled() {
			t.Fatal("*true must return true")
		}
		if (&config.AppConfig{NCShareIncludePublicIP: boolPtr(false)}).NCShareIncludePublicIPEnabled() {
			t.Fatal("*false must return false")
		}

		dir := t.TempDir()
		for _, tc := range []struct {
			name string
			raw  string
			want bool
		}{
			{"empty", `{}`, true},
			{"null", `{"ncshare_include_public_ip":null}`, true},
			{"true", `{"ncshare_include_public_ip":true}`, true},
			{"false", `{"ncshare_include_public_ip":false}`, false},
		} {
			p := filepath.Join(dir, tc.name+".json")
			if err := os.WriteFile(p, []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := config.LoadConfigFromPath(p)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if got.NCShareIncludePublicIPEnabled() != tc.want {
				t.Fatalf("%s: got %v, want %v", tc.name, got.NCShareIncludePublicIPEnabled(), tc.want)
			}
		}
	})

	t.Run("T1-F2-02_ValidPortPreservation", func(t *testing.T) {
		for _, port := range []int{0, 1, 8443, 65535} {
			cfg := &config.AppConfig{NCShareFixedPort: intPtr(port)}
			config.NormalizeConfig(cfg)
			if cfg.NCShareFixedPort == nil || *cfg.NCShareFixedPort != port {
				t.Fatalf("valid port %d changed to %v", port, cfg.NCShareFixedPortValue())
			}
		}
	})

	t.Run("T1-F2-03_StringTrimming", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.json")
		raw := `{"ncshare_public_host":"  my.ddns.org \t","ncshare_cloudflare_token":"\n tok-abc \r"}`
		if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := config.LoadConfigFromPath(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if got.NCSharePublicHost != "my.ddns.org" || got.NCShareCloudflareToken != "tok-abc" {
			t.Fatalf("expected trimmed strings, got host=%q token=%q", got.NCSharePublicHost, got.NCShareCloudflareToken)
		}
	})

	t.Run("T1-F2-04_KeepBackendPreservesOmittedIncludePublicIP", func(t *testing.T) {
		onDisk := &config.AppConfig{NCShareIncludePublicIP: boolPtr(false)}
		in := config.AppConfig{NCShareIncludePublicIP: nil}
		config.KeepBackendOnlySettings(&in, onDisk)
		if in.NCShareIncludePublicIP == nil || *in.NCShareIncludePublicIP != false {
			t.Fatalf("expected omitted NCShareIncludePublicIP to preserve false from onDisk, got %v", in.NCShareIncludePublicIP)
		}
	})

	t.Run("T1-F2-05_ExplicitPayloadOverridesOnDisk", func(t *testing.T) {
		onDiskFalse := &config.AppConfig{NCShareIncludePublicIP: boolPtr(false)}
		inTrue := config.AppConfig{NCShareIncludePublicIP: boolPtr(true)}
		config.KeepBackendOnlySettings(&inTrue, onDiskFalse)
		if !inTrue.NCShareIncludePublicIPEnabled() {
			t.Fatal("explicit true must override onDisk false")
		}

		onDiskTrue := &config.AppConfig{NCShareIncludePublicIP: boolPtr(true)}
		inFalse := config.AppConfig{NCShareIncludePublicIP: boolPtr(false)}
		config.KeepBackendOnlySettings(&inFalse, onDiskTrue)
		if inFalse.NCShareIncludePublicIPEnabled() {
			t.Fatal("explicit false must override onDisk true")
		}
	})
}

func TestE2E_F2_Tier2_NormalizationBoundaries(t *testing.T) {
	t.Run("T2-F2-01_NilReceiverAndNilArgs", func(t *testing.T) {
		var nilCfg *config.AppConfig
		if !nilCfg.NCShareIncludePublicIPEnabled() {
			t.Fatal("nil *AppConfig must return true")
		}
		config.NormalizeConfig(nil)
		config.KeepBackendOnlySettings(nil, nil)
	})

	t.Run("T2-F2-02_PortOutOfRangeClamping", func(t *testing.T) {
		dir := t.TempDir()
		for _, port := range []int{-1, -65535, 65536, 999999} {
			p := filepath.Join(dir, "cfg.json")
			raw, _ := json.Marshal(map[string]any{"ncshare_fixed_port": port})
			if err := os.WriteFile(p, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := config.LoadConfigFromPath(p)
			if err != nil {
				t.Fatal(err)
			}
			if got.NCShareFixedPort == nil || *got.NCShareFixedPort != 0 {
				t.Fatalf("out-of-range port %d clamped to %d, want 0", port, got.NCShareFixedPortValue())
			}
		}
	})

	t.Run("T2-F2-03_WhitespaceOnlyHostAndToken", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(cfgPath, []byte(`{"ncshare_public_host":"   \t\n ","ncshare_cloudflare_token":"   "}`), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := config.LoadConfigFromPath(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if got.NCSharePublicHost != "" || got.NCShareCloudflareToken != "" {
			t.Fatalf("expected empty strings after trim, got host=%q tok=%q", got.NCSharePublicHost, got.NCShareCloudflareToken)
		}
	})

	t.Run("T2-F2-04_UIClearingMustNotRestoreOnDisk", func(t *testing.T) {
		onDisk := &config.AppConfig{
			NCSharePublicHost:      "old.ddns.net",
			NCShareFixedPort:       intPtr(8443),
			NCShareIncludePublicIP: boolPtr(true),
			NCShareEnableUPnP:      boolPtr(true),
			NCShareCloudflareToken: "old-token",
		}
		in := config.AppConfig{
			NCSharePublicHost:      "",
			NCShareFixedPort:       intPtr(0),
			NCShareIncludePublicIP: boolPtr(false),
			NCShareEnableUPnP:      boolPtr(false),
			NCShareCloudflareToken: "",
		}
		config.KeepBackendOnlySettings(&in, onDisk)
		if in.NCSharePublicHost != "" || in.NCShareFixedPort == nil || *in.NCShareFixedPort != 0 || in.NCShareEnableUPnPEnabled() || in.NCShareCloudflareToken != "" || in.NCShareIncludePublicIPEnabled() {
			t.Fatalf("cleared UI fields resurrected from onDisk: %+v", in)
		}
		if onDisk.NCSharePublicHost != "old.ddns.net" || onDisk.NCShareFixedPortValue() != 8443 {
			t.Fatalf("onDisk mutated: %+v", onDisk)
		}
	})

	t.Run("T2-F2-05_BothNilDefaultsToTrue", func(t *testing.T) {
		in := config.AppConfig{}
		config.KeepBackendOnlySettings(&in, nil)
		if in.NCShareIncludePublicIP == nil || !*in.NCShareIncludePublicIP {
			t.Fatalf("expected *true when both incoming and onDisk are nil, got %v", in.NCShareIncludePublicIP)
		}
	})
}

// =============================================================================
// Tier 3 Pairwise (Config layer half of T3-02)
// =============================================================================

func TestE2E_T3_02_KeepBackendOnlySettingsMixedLifecycle(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	limit := 123
	initial := &config.AppConfig{
		NCSharePublicHost:      "host.old",
		NCShareFixedPort:       intPtr(9000),
		NCShareIncludePublicIP: boolPtr(false),
		NCShareEnableUPnP:      boolPtr(true),
		NCShareCloudflareToken: "secret",
		DailyUploadSoftLimitGB: &limit,
	}
	if err := config.SaveConfigToPath(initial, cfgPath); err != nil {
		t.Fatal(err)
	}

	onDisk, err := config.LoadConfigFromPath(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	// Step 1: older payload omits NCShareIncludePublicIP and DailyUploadSoftLimitGB (nil)
	partial := config.AppConfig{
		NCSharePublicHost:      "host.old",
		NCShareFixedPort:       intPtr(9000),
		NCShareEnableUPnP:      boolPtr(true),
		NCShareCloudflareToken: "secret",
	}
	config.KeepBackendOnlySettings(&partial, onDisk)
	if err := config.SaveConfigToPath(&partial, cfgPath); err != nil {
		t.Fatal(err)
	}
	reloaded, err := config.LoadConfigFromPath(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.NCShareIncludePublicIPEnabled() {
		t.Fatal("Step 1: expected NCShareIncludePublicIPEnabled=false to be preserved")
	}
	if reloaded.DailyUploadSoftLimitGB == nil || *reloaded.DailyUploadSoftLimitGB != 123 {
		t.Fatalf("Step 1: expected DailyUploadSoftLimitGB=123, got %v", reloaded.DailyUploadSoftLimitGB)
	}

	// Step 2: modern UI payload explicitly clears all 4 UI fields and sets IncludePublicIP=true
	cleared := config.AppConfig{
		NCSharePublicHost:      "",
		NCShareFixedPort:       intPtr(0),
		NCShareIncludePublicIP: boolPtr(true),
		NCShareEnableUPnP:      boolPtr(false),
		NCShareCloudflareToken: "",
	}
	config.KeepBackendOnlySettings(&cleared, reloaded)
	if err := config.SaveConfigToPath(&cleared, cfgPath); err != nil {
		t.Fatal(err)
	}
	finalCfg, err := config.LoadConfigFromPath(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if finalCfg.NCSharePublicHost != "" || finalCfg.NCShareFixedPort == nil || *finalCfg.NCShareFixedPort != 0 || finalCfg.NCShareEnableUPnPEnabled() || finalCfg.NCShareCloudflareToken != "" {
		t.Fatalf("Step 2: expected 4 cleared UI fields, got %+v", finalCfg)
	}
	if !finalCfg.NCShareIncludePublicIPEnabled() {
		t.Fatal("Step 2: expected explicit IncludePublicIP=true")
	}
	if finalCfg.DailyUploadSoftLimitGB == nil || *finalCfg.DailyUploadSoftLimitGB != 123 {
		t.Fatalf("Step 2: expected backend-only DailyUploadSoftLimitGB=123 preserved, got %v", finalCfg.DailyUploadSoftLimitGB)
	}
}
