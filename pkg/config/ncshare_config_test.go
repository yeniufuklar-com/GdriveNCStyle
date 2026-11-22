package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestNCShareConfig_Defaults(t *testing.T) {
	cases := []struct {
		name string
		path func(t *testing.T) string
	}{
		{
			name: "missing_file",
			path: func(t *testing.T) string {
				return filepath.Join(t.TempDir(), "none.json")
			},
		},
		{
			name: "empty_json",
			path: func(t *testing.T) string {
				return writeConfigJSON(t, `{}`)
			},
		},
		{
			name: "legacy_config_without_keys",
			path: func(t *testing.T) string {
				return writeConfigJSON(t, `{"selected_language":"en","concurrent_workers":4}`)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := LoadConfigFromPath(tc.path(t))
			if err != nil {
				t.Fatalf("LoadConfigFromPath error: %v", err)
			}
			if cfg.NCSharePublicHost != "" {
				t.Errorf("NCSharePublicHost = %q, want empty", cfg.NCSharePublicHost)
			}
			if cfg.NCShareFixedPortValue() != DefaultNCShareFixedPort {
				t.Errorf("NCShareFixedPortValue() = %d, want %d", cfg.NCShareFixedPortValue(), DefaultNCShareFixedPort)
			}
			if !cfg.NCShareEnableUPnPEnabled() {
				t.Errorf("NCShareEnableUPnPEnabled() = false, want true")
			}
			if cfg.NCShareCloudflareToken != "" {
				t.Errorf("NCShareCloudflareToken = %q, want empty", cfg.NCShareCloudflareToken)
			}
			if cfg.NCShareIncludePublicIP == nil || !*cfg.NCShareIncludePublicIP {
				t.Errorf("NCShareIncludePublicIP = %v, want *true", cfg.NCShareIncludePublicIP)
			}
			if !cfg.NCShareIncludePublicIPEnabled() {
				t.Errorf("NCShareIncludePublicIPEnabled() = false, want true")
			}
		})
	}

	t.Run("nil_config", func(t *testing.T) {
		var c *AppConfig
		if !c.NCShareIncludePublicIPEnabled() {
			t.Fatal("nil *AppConfig must default NCShareIncludePublicIPEnabled() to true")
		}
		NormalizeConfig(nil) // must not panic
	})
}

func TestNCShareConfig_IncludePublicIP_States(t *testing.T) {
	loadCases := []struct {
		name string
		body string
		want bool
	}{
		{"omitted", `{}`, true},
		{"explicit_null", `{"ncshare_include_public_ip":null}`, true},
		{"explicit_true", `{"ncshare_include_public_ip":true}`, true},
		{"explicit_false", `{"ncshare_include_public_ip":false}`, false},
	}

	for _, tc := range loadCases {
		t.Run("load_"+tc.name, func(t *testing.T) {
			cfg, err := LoadConfigFromPath(writeConfigJSON(t, tc.body))
			if err != nil {
				t.Fatalf("LoadConfigFromPath(%s) error: %v", tc.body, err)
			}
			if cfg.NCShareIncludePublicIP == nil || *cfg.NCShareIncludePublicIP != tc.want {
				t.Fatalf("NCShareIncludePublicIP = %v, want %v", cfg.NCShareIncludePublicIP, tc.want)
			}
			if cfg.NCShareIncludePublicIPEnabled() != tc.want {
				t.Fatalf("NCShareIncludePublicIPEnabled() = %v, want %v", cfg.NCShareIncludePublicIPEnabled(), tc.want)
			}
		})
	}

	t.Run("raw_json_unmarshal", func(t *testing.T) {
		for _, body := range []string{`{}`, `{"ncshare_include_public_ip":null}`} {
			var raw AppConfig
			if err := json.Unmarshal([]byte(body), &raw); err != nil {
				t.Fatalf("Unmarshal(%s) error: %v", body, err)
			}
			if raw.NCShareIncludePublicIP != nil {
				t.Fatalf("%s: expected nil pointer, got %v", body, *raw.NCShareIncludePublicIP)
			}
			if !raw.NCShareIncludePublicIPEnabled() {
				t.Fatalf("%s: expected NCShareIncludePublicIPEnabled() == true", body)
			}
		}

		var rawFalse AppConfig
		if err := json.Unmarshal([]byte(`{"ncshare_include_public_ip":false}`), &rawFalse); err != nil {
			t.Fatalf("Unmarshal(false) error: %v", err)
		}
		if rawFalse.NCShareIncludePublicIP == nil || *rawFalse.NCShareIncludePublicIP {
			t.Fatalf("expected non-nil false pointer, got %v", rawFalse.NCShareIncludePublicIP)
		}
		if rawFalse.NCShareIncludePublicIPEnabled() {
			t.Fatal("expected NCShareIncludePublicIPEnabled() == false")
		}
	})
}

func TestNCShareConfig_SaveLoadRoundTrip(t *testing.T) {
	t.Run("populated_with_include_public_ip_false", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "config.json")
		cfg, err := LoadConfigFromPath(p)
		if err != nil {
			t.Fatal(err)
		}
		port8443 := 8443
		cfg.NCSharePublicHost = "share.example.com"
		cfg.NCShareFixedPort = &port8443
		cfg.NCShareIncludePublicIP = boolPtr(false)
		cfg.NCShareEnableUPnP = boolPtr(true)
		cfg.NCShareCloudflareToken = "cf-tok-secret-123"

		if err := SaveConfigToPath(cfg, p); err != nil {
			t.Fatal(err)
		}

		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]interface{}
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		if got, ok := m["ncshare_public_host"]; !ok || got != "share.example.com" {
			t.Errorf("ncshare_public_host = %v (present=%v), want share.example.com", got, ok)
		}
		if got, ok := m["ncshare_fixed_port"]; !ok || got != float64(8443) {
			t.Errorf("ncshare_fixed_port = %v (present=%v), want 8443", got, ok)
		}
		if got, ok := m["ncshare_include_public_ip"]; !ok || got != false {
			t.Errorf("ncshare_include_public_ip = %v (present=%v), want false", got, ok)
		}
		if got, ok := m["ncshare_enable_upnp"]; !ok || got != true {
			t.Errorf("ncshare_enable_upnp = %v (present=%v), want true", got, ok)
		}
		if got, ok := m["ncshare_cloudflare_token"]; !ok || got != "cf-tok-secret-123" {
			t.Errorf("ncshare_cloudflare_token = %v (present=%v), want cf-tok-secret-123", got, ok)
		}

		back, err := LoadConfigFromPath(p)
		if err != nil {
			t.Fatal(err)
		}
		if back.NCSharePublicHost != "share.example.com" ||
			back.NCShareFixedPortValue() != 8443 ||
			back.NCShareIncludePublicIPEnabled() ||
			!back.NCShareEnableUPnPEnabled() ||
			back.NCShareCloudflareToken != "cf-tok-secret-123" {
			t.Fatalf("round-trip mismatch: %+v", back)
		}
	})

	t.Run("zero_values_omitempty_with_include_public_ip_true", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "config.json")
		zeroPort := 0
		cfg := &AppConfig{
			NCSharePublicHost:      "",
			NCShareFixedPort:       &zeroPort,
			NCShareIncludePublicIP: boolPtr(true),
			NCShareEnableUPnP:      boolPtr(false),
			NCShareCloudflareToken: "",
		}
		if err := SaveConfigToPath(cfg, p); err != nil {
			t.Fatal(err)
		}

		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]interface{}
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		for _, omittedKey := range []string{
			"ncshare_public_host",
			"ncshare_cloudflare_token",
		} {
			if _, exists := m[omittedKey]; exists {
				t.Errorf("expected key %q to be omitted when zero-valued, got %v", omittedKey, m[omittedKey])
			}
		}
		if got, ok := m["ncshare_include_public_ip"]; !ok || got != true {
			t.Errorf("ncshare_include_public_ip = %v (present=%v), want true", got, ok)
		}

		back, err := LoadConfigFromPath(p)
		if err != nil {
			t.Fatal(err)
		}
		if back.NCSharePublicHost != "" ||
			back.NCShareFixedPortValue() != 0 ||
			!back.NCShareIncludePublicIPEnabled() ||
			back.NCShareEnableUPnPEnabled() ||
			back.NCShareCloudflareToken != "" {
			t.Fatalf("zero-value round-trip mismatch: %+v", back)
		}
	})

	t.Run("save_normalizes_copy_without_mutating_caller", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "config.json")
		badPort := 70000
		cfg := &AppConfig{
			NCSharePublicHost:      "  share.example.com  ",
			NCShareFixedPort:       &badPort,
			NCShareIncludePublicIP: nil,
			NCShareCloudflareToken: "\ttok-123\n",
		}
		if err := SaveConfigToPath(cfg, p); err != nil {
			t.Fatal(err)
		}

		// Caller's struct must NOT be mutated.
		if cfg.NCSharePublicHost != "  share.example.com  " ||
			cfg.NCShareFixedPort == nil || *cfg.NCShareFixedPort != 70000 ||
			cfg.NCShareIncludePublicIP != nil ||
			cfg.NCShareCloudflareToken != "\ttok-123\n" {
			t.Fatalf("caller struct was mutated by SaveConfigToPath: %+v", cfg)
		}

		back, err := LoadConfigFromPath(p)
		if err != nil {
			t.Fatal(err)
		}
		if back.NCSharePublicHost != "share.example.com" ||
			back.NCShareFixedPortValue() != 0 ||
			!back.NCShareIncludePublicIPEnabled() ||
			back.NCShareCloudflareToken != "tok-123" {
			t.Fatalf("saved normalized config mismatch: %+v", back)
		}
	})
}

func TestNCShareConfig_FixedPortClamping(t *testing.T) {
	cases := []struct {
		name string
		body string
		want int
	}{
		{"negative_one", `{"ncshare_fixed_port":-1}`, 0},
		{"negative_large", `{"ncshare_fixed_port":-65535}`, 0},
		{"zero", `{"ncshare_fixed_port":0}`, 0},
		{"min_positive", `{"ncshare_fixed_port":1}`, 1},
		{"valid_8443", `{"ncshare_fixed_port":8443}`, 8443},
		{"max_valid", `{"ncshare_fixed_port":65535}`, 65535},
		{"above_max", `{"ncshare_fixed_port":65536}`, 0},
		{"way_above_max", `{"ncshare_fixed_port":999999}`, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := LoadConfigFromPath(writeConfigJSON(t, tc.body))
			if err != nil {
				t.Fatalf("LoadConfigFromPath(%s) error: %v", tc.body, err)
			}
			if cfg.NCShareFixedPortValue() != tc.want {
				t.Fatalf("NCShareFixedPortValue() = %d, want %d", cfg.NCShareFixedPortValue(), tc.want)
			}
		})
	}
}

func TestNCShareConfig_StringTrimming(t *testing.T) {
	cases := []struct {
		name      string
		body      string
		wantHost  string
		wantToken string
	}{
		{
			name:      "trim_host_and_token",
			body:      `{"ncshare_public_host":"  myhost.duckdns.org \t\n","ncshare_cloudflare_token":" \n eyJhIjoiMSJ9 \t "}`,
			wantHost:  "myhost.duckdns.org",
			wantToken: "eyJhIjoiMSJ9",
		},
		{
			name:      "whitespace_only_becomes_empty",
			body:      `{"ncshare_public_host":"   \t  ","ncshare_cloudflare_token":"   "}`,
			wantHost:  "",
			wantToken: "",
		},
		{
			name:      "clean_strings_preserved",
			body:      `{"ncshare_public_host":"clean.example.org","ncshare_cloudflare_token":"clean-token"}`,
			wantHost:  "clean.example.org",
			wantToken: "clean-token",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := LoadConfigFromPath(writeConfigJSON(t, tc.body))
			if err != nil {
				t.Fatalf("LoadConfigFromPath(%s) error: %v", tc.body, err)
			}
			if cfg.NCSharePublicHost != tc.wantHost {
				t.Errorf("NCSharePublicHost = %q, want %q", cfg.NCSharePublicHost, tc.wantHost)
			}
			if cfg.NCShareCloudflareToken != tc.wantToken {
				t.Errorf("NCShareCloudflareToken = %q, want %q", cfg.NCShareCloudflareToken, tc.wantToken)
			}
		})
	}
}

func TestNCShareConfig_KeepBackendOnlySettings_PreservationAndUIClearing(t *testing.T) {
	t.Run("preserve_include_public_ip_when_omitted", func(t *testing.T) {
		payload := `{"selected_language":"tr","concurrent_workers":6}`
		cases := []struct {
			name   string
			onDisk *AppConfig
			want   bool
		}{
			{"stored_false", &AppConfig{NCShareIncludePublicIP: boolPtr(false)}, false},
			{"stored_true", &AppConfig{NCShareIncludePublicIP: boolPtr(true)}, true},
			{"stored_absent", &AppConfig{}, true},
			{"nil_onDisk", nil, true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var incoming AppConfig
				if err := json.Unmarshal([]byte(payload), &incoming); err != nil {
					t.Fatal(err)
				}
				if incoming.NCShareIncludePublicIP != nil {
					t.Fatalf("expected nil before KeepBackendOnlySettings, got %v", incoming.NCShareIncludePublicIP)
				}
				KeepBackendOnlySettings(&incoming, tc.onDisk)
				if incoming.NCShareIncludePublicIP == nil || *incoming.NCShareIncludePublicIP != tc.want {
					t.Fatalf("NCShareIncludePublicIP = %v, want %v", incoming.NCShareIncludePublicIP, tc.want)
				}
				if incoming.NCShareIncludePublicIPEnabled() != tc.want {
					t.Fatalf("NCShareIncludePublicIPEnabled() = %v, want %v", incoming.NCShareIncludePublicIPEnabled(), tc.want)
				}
			})
		}
	})

	t.Run("explicit_include_public_ip_in_payload_wins", func(t *testing.T) {
		inFalse := AppConfig{NCShareIncludePublicIP: boolPtr(false)}
		KeepBackendOnlySettings(&inFalse, &AppConfig{NCShareIncludePublicIP: boolPtr(true)})
		if inFalse.NCShareIncludePublicIP == nil || *inFalse.NCShareIncludePublicIP || inFalse.NCShareIncludePublicIPEnabled() {
			t.Fatalf("explicit false was overwritten: %v", inFalse.NCShareIncludePublicIP)
		}

		inTrue := AppConfig{NCShareIncludePublicIP: boolPtr(true)}
		KeepBackendOnlySettings(&inTrue, &AppConfig{NCShareIncludePublicIP: boolPtr(false)})
		if inTrue.NCShareIncludePublicIP == nil || !*inTrue.NCShareIncludePublicIP || !inTrue.NCShareIncludePublicIPEnabled() {
			t.Fatalf("explicit true was overwritten: %v", inTrue.NCShareIncludePublicIP)
		}
	})

	t.Run("ui_clearing_other_4_fields_not_overwritten_by_onDisk", func(t *testing.T) {
		port8443 := 8443
		onDisk := &AppConfig{
			NCSharePublicHost:      "ddns.example.org",
			NCShareFixedPort:       &port8443,
			NCShareIncludePublicIP: boolPtr(false),
			NCShareEnableUPnP:      boolPtr(true),
			NCShareCloudflareToken: "tok-abc",
		}

		payloads := []struct {
			name       string
			body       string
			wantPort   int
			wantUPnP   bool
		}{
			{
				name:     "explicit_zero_values",
				body:     `{"ncshare_public_host":"","ncshare_fixed_port":0,"ncshare_include_public_ip":false,"ncshare_enable_upnp":false,"ncshare_cloudflare_token":""}`,
				wantPort: 0,
				wantUPnP: false,
			},
			{
				name:     "omitted_empty_fields",
				body:     `{"ncshare_include_public_ip":false}`,
				wantPort: 8443,
				wantUPnP: true,
			},
			{
				name:     "whitespace_cleared_strings",
				body:     `{"ncshare_public_host":"   ","ncshare_fixed_port":0,"ncshare_include_public_ip":false,"ncshare_enable_upnp":false,"ncshare_cloudflare_token":"\t\n"}`,
				wantPort: 0,
				wantUPnP: false,
			},
		}

		for _, tc := range payloads {
			t.Run(tc.name, func(t *testing.T) {
				var incoming AppConfig
				if err := json.Unmarshal([]byte(tc.body), &incoming); err != nil {
					t.Fatal(err)
				}
				KeepBackendOnlySettings(&incoming, onDisk)

				if incoming.NCSharePublicHost != "" {
					t.Errorf("NCSharePublicHost = %q, want empty (must not restore onDisk)", incoming.NCSharePublicHost)
				}
				if incoming.NCShareFixedPortValue() != tc.wantPort {
					t.Errorf("NCShareFixedPortValue() = %d, want %d", incoming.NCShareFixedPortValue(), tc.wantPort)
				}
				if incoming.NCShareEnableUPnPEnabled() != tc.wantUPnP {
					t.Errorf("NCShareEnableUPnPEnabled() = %v, want %v", incoming.NCShareEnableUPnPEnabled(), tc.wantUPnP)
				}
				if incoming.NCShareCloudflareToken != "" {
					t.Errorf("NCShareCloudflareToken = %q, want empty (must not restore onDisk)", incoming.NCShareCloudflareToken)
				}
				if incoming.NCShareIncludePublicIP == nil || *incoming.NCShareIncludePublicIP {
					t.Errorf("NCShareIncludePublicIP = %v, want false", incoming.NCShareIncludePublicIP)
				}
			})
		}

		// Verify onDisk itself was not mutated.
		if onDisk.NCSharePublicHost != "ddns.example.org" ||
			onDisk.NCShareFixedPortValue() != 8443 ||
			onDisk.NCShareIncludePublicIP == nil || *onDisk.NCShareIncludePublicIP ||
			!onDisk.NCShareEnableUPnPEnabled() ||
			onDisk.NCShareCloudflareToken != "tok-abc" {
			t.Fatalf("onDisk was unexpectedly mutated: %+v", onDisk)
		}
	})

	t.Run("nil_safety", func(t *testing.T) {
		port8443 := 8443
		onDisk := &AppConfig{
			NCSharePublicHost:      "ddns.example.org",
			NCShareFixedPort:       &port8443,
			NCShareIncludePublicIP: boolPtr(false),
			NCShareEnableUPnP:      boolPtr(true),
			NCShareCloudflareToken: "tok-abc",
		}
		KeepBackendOnlySettings(nil, onDisk)
		KeepBackendOnlySettings(nil, nil)
	})
}

func TestNCShareConfig_TunnelProviderAndTailscaleAuthKey(t *testing.T) {
	// Default value is "auto"
	var nilCfg *AppConfig
	if got := nilCfg.NCShareTunnelProviderValue(); got != NCShareTunnelProviderAuto {
		t.Fatalf("nilCfg.NCShareTunnelProviderValue() = %q, want %q", got, NCShareTunnelProviderAuto)
	}

	cases := []struct {
		in   string
		want string
	}{
		{"", NCShareTunnelProviderAuto},
		{"  auto  ", NCShareTunnelProviderAuto},
		{"invalid", NCShareTunnelProviderAuto},
		{"TAILSCALE", NCShareTunnelProviderTailscale},
		{" cloudflare ", NCShareTunnelProviderCloudflare},
		{"BoTh", NCShareTunnelProviderBoth},
	}
	for _, tc := range cases {
		if got := NormalizeNCShareTunnelProvider(tc.in); got != tc.want {
			t.Errorf("NormalizeNCShareTunnelProvider(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	cfg := AppConfig{
		NCShareTunnelProvider:   "  Tailscale ",
		NCShareTailscaleAuthKey: "  tskey-auth-12345 \n",
	}
	NormalizeConfig(&cfg)
	if cfg.NCShareTunnelProvider != NCShareTunnelProviderTailscale {
		t.Errorf("NCShareTunnelProvider = %q, want %q", cfg.NCShareTunnelProvider, NCShareTunnelProviderTailscale)
	}
	if cfg.NCShareTailscaleAuthKey != "tskey-auth-12345" {
		t.Errorf("NCShareTailscaleAuthKey = %q, want %q", cfg.NCShareTailscaleAuthKey, "tskey-auth-12345")
	}

	// KeepBackendOnlySettings preserves provider when omitted by an older UI payload
	onDisk := &AppConfig{NCShareTunnelProvider: NCShareTunnelProviderBoth}
	omitted := AppConfig{}
	KeepBackendOnlySettings(&omitted, onDisk)
	if omitted.NCShareTunnelProviderValue() != NCShareTunnelProviderBoth {
		t.Errorf("KeepBackendOnlySettings omitted provider = %q, want %q", omitted.NCShareTunnelProviderValue(), NCShareTunnelProviderBoth)
	}

	// Explicit change overrides onDisk
	explicit := AppConfig{NCShareTunnelProvider: NCShareTunnelProviderCloudflare}
	KeepBackendOnlySettings(&explicit, onDisk)
	if explicit.NCShareTunnelProviderValue() != NCShareTunnelProviderCloudflare {
		t.Errorf("KeepBackendOnlySettings explicit provider = %q, want %q", explicit.NCShareTunnelProviderValue(), NCShareTunnelProviderCloudflare)
	}

	// KeepBackendOnlySettings preserves custom NCShareDomainName when omitted by UI payload
	onDiskDomain := &AppConfig{NCShareDomainName: "Ofis-Sunucu"}
	uiPayload := AppConfig{}
	KeepBackendOnlySettings(&uiPayload, onDiskDomain)
	if uiPayload.NCShareDomainName != "Ofis-Sunucu" {
		t.Errorf("KeepBackendOnlySettings domain = %q, want %q", uiPayload.NCShareDomainName, "Ofis-Sunucu")
	}
}
