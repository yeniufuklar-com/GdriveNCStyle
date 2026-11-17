package ncommander

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

// -----------------------------------------------------------------------------
// 1. Permission Validation Tests
// -----------------------------------------------------------------------------

func TestNCSharePermissionValidation(t *testing.T) {
	validModes := []string{
		NCSharePermRO,   // "ro"
		NCSharePermDrop, // "drop"
		NCSharePermRW,   // "rw"
	}

	for _, mode := range validModes {
		t.Run("valid_"+mode, func(t *testing.T) {
			if !IsValidPermission(mode) {
				t.Errorf("Expected IsValidPermission(%q) to be true, got false", mode)
			}
			if !IsValidSharePerm(mode) {
				t.Errorf("Expected IsValidSharePerm(%q) to be true, got false", mode)
			}
		})
	}

	invalidModes := []string{
		"",
		"RO",
		"Drop",
		"RW",
		"read",
		"write",
		"admin",
		"full",
		"r",
		"w",
		"ro ",
		" drop",
		"rw\n",
		"drop-upload",
	}

	for _, mode := range invalidModes {
		t.Run("invalid_"+mode, func(t *testing.T) {
			if IsValidPermission(mode) {
				t.Errorf("Expected IsValidPermission(%q) to be false, got true", mode)
			}
			if IsValidSharePerm(mode) {
				t.Errorf("Expected IsValidSharePerm(%q) to be false, got true", mode)
			}
		})
	}
}

// -----------------------------------------------------------------------------
// 2. Magnet URI Formatting Tests
// -----------------------------------------------------------------------------

func TestNCShareFormatMagnetURI(t *testing.T) {
	t.Run("standard_valid_formatting", func(t *testing.T) {
		payload := NCMagnetPayload{
			ShareID:     "nc-9f8a2b1c4e6d",
			Token:       "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
			Fingerprint: "SHA256:dGhpcyBpcyBhIHZhbGlkIHNoYTI1NiBmaW5nZXJwcmludAo",
			Endpoints:   []string{"http://192.168.1.45:49821"},
			Name:        "DesignAssets",
			HostName:    "Demo-Workstation",
			Permission:  NCSharePermRO,
			PINRequired: false,
			Version:     1,
		}

		uri, err := FormatMagnetURI(payload, "WorkFiles")
		if err != nil {
			t.Fatalf("FormatMagnetURI failed: %v", err)
		}

		if !strings.HasPrefix(uri, "ncshare://v1/") {
			t.Errorf("URI missing prefix: %s", uri)
		}
		if !strings.HasSuffix(uri, "#WorkFiles") {
			t.Errorf("URI missing alias suffix: %s", uri)
		}

		// Round-trip parse verification
		parsed, alias, err := ParseMagnetURI(uri)
		if err != nil {
			t.Fatalf("ParseMagnetURI round-trip failed: %v", err)
		}
		if alias != "WorkFiles" {
			t.Errorf("Alias mismatch: got %q, want WorkFiles", alias)
		}
		if parsed.ShareID != payload.ShareID || parsed.Token != payload.Token || parsed.Name != payload.Name {
			t.Errorf("Parsed payload mismatch: %+v vs %+v", parsed, payload)
		}
		if parsed.Permission != NCSharePermRO {
			t.Errorf("Permission mismatch: got %q, want %q", parsed.Permission, NCSharePermRO)
		}
	})

	t.Run("url_encoded_display_alias", func(t *testing.T) {
		payload := NCMagnetPayload{
			ShareID:    "nc-123456789abc",
			Token:      "random-secret-token",
			Endpoints:  []string{"https://abc-123.trycloudflare.com"},
			Name:       "Proje",
			Permission: NCSharePermRW,
			Version:    1,
		}

		complexAlias := "Proje Dosyaları & Şablonlar / 2026 (Demo PC)"
		uri, err := FormatMagnetURI(payload, complexAlias)
		if err != nil {
			t.Fatalf("FormatMagnetURI failed: %v", err)
		}

		if strings.Contains(uri, " ") {
			t.Errorf("URI fragment contains unescaped space: %s", uri)
		}

		_, parsedAlias, err := ParseMagnetURI(uri)
		if err != nil {
			t.Fatalf("ParseMagnetURI failed: %v", err)
		}
		if parsedAlias != complexAlias {
			t.Errorf("Decoded alias mismatch:\ngot:  %q\nwant: %q", parsedAlias, complexAlias)
		}
	})

	t.Run("cplusplus_and_symbols_alias", func(t *testing.T) {
		payload := NCMagnetPayload{
			ShareID:    "nc-cpp-symbols",
			Token:      "cpp-token-999",
			Endpoints:  []string{"http://127.0.0.1:49152"},
			Name:       "CPPNotes",
			Permission: NCSharePermRO,
		}

		alias := "C++ & Go Projesi"
		uri, err := FormatMagnetURI(payload, alias)
		if err != nil {
			t.Fatalf("FormatMagnetURI failed: %v", err)
		}

		_, parsedAlias, err := ParseMagnetURI(uri)
		if err != nil {
			t.Fatalf("ParseMagnetURI failed: %v", err)
		}
		if parsedAlias != alias {
			t.Errorf("Decoded alias mismatch: got %q, want %q", parsedAlias, alias)
		}
	})

	t.Run("empty_alias_fallback_host_and_name", func(t *testing.T) {
		payload := NCMagnetPayload{
			ShareID:    "nc-fallback-001",
			Token:      "tok-001",
			Endpoints:  []string{"http://127.0.0.1:8080"},
			Name:       "SharedDocs",
			HostName:   "HostPC",
			Permission: NCSharePermDrop,
			Version:    1,
		}

		uri, err := FormatMagnetURI(payload, "")
		if err != nil {
			t.Fatalf("FormatMagnetURI failed: %v", err)
		}

		if !strings.Contains(uri, "#") {
			t.Errorf("Expected fallback fragment in URI, got: %s", uri)
		}

		_, parsedAlias, err := ParseMagnetURI(uri)
		if err != nil {
			t.Fatalf("ParseMagnetURI failed: %v", err)
		}
		if parsedAlias != "HostPC - SharedDocs" {
			t.Errorf("Expected fallback alias 'HostPC - SharedDocs', got %q", parsedAlias)
		}
	})

	t.Run("empty_alias_fallback_name_only", func(t *testing.T) {
		payload := NCMagnetPayload{
			ShareID:    "nc-fallback-002",
			Token:      "tok-002",
			Endpoints:  []string{"http://127.0.0.1:8080"},
			Name:       "Documents",
			Permission: NCSharePermRO,
		}

		uri, err := FormatMagnetURI(payload, "")
		if err != nil {
			t.Fatalf("FormatMagnetURI failed: %v", err)
		}

		_, parsedAlias, err := ParseMagnetURI(uri)
		if err != nil {
			t.Fatalf("ParseMagnetURI failed: %v", err)
		}
		if parsedAlias != "Documents" {
			t.Errorf("Expected fallback alias 'Documents', got %q", parsedAlias)
		}
	})

	t.Run("default_permission_and_version", func(t *testing.T) {
		payload := NCMagnetPayload{
			ShareID:   "nc-defaults",
			Token:     "tok-defaults",
			Endpoints: []string{"http://127.0.0.1:8080"},
			Name:      "DefaultsTest",
			// Permission empty -> should default to NCSharePermRO ("ro")
			// Version 0 -> should default to NCShareProtocolVersion (1)
		}

		uri, err := FormatMagnetURI(payload, "Test")
		if err != nil {
			t.Fatalf("FormatMagnetURI failed: %v", err)
		}

		parsed, _, err := ParseMagnetURI(uri)
		if err != nil {
			t.Fatalf("ParseMagnetURI failed: %v", err)
		}
		if parsed.Permission != NCSharePermRO {
			t.Errorf("Expected defaulted permission %q, got %q", NCSharePermRO, parsed.Permission)
		}
		if parsed.Version != NCShareProtocolVersion {
			t.Errorf("Expected defaulted version %d, got %d", NCShareProtocolVersion, parsed.Version)
		}
	})

	t.Run("multiple_endpoints_and_flags", func(t *testing.T) {
		futureExp := time.Now().Add(24 * time.Hour).Unix()
		payload := NCMagnetPayload{
			ShareID: "nc-multi-ep",
			Token:   "secret-token",
			Endpoints: []string{
				"https://tunnel-1.trycloudflare.com",
				"https://ssh-proxy.lhr.life",
				"http://192.168.1.100:49821",
			},
			Name:        "MultiNode",
			Permission:  NCSharePermRW,
			PINRequired: true,
			ExpiresAt:   futureExp,
			Version:     1,
		}

		uri, err := FormatMagnetURI(payload, "MultiNode")
		if err != nil {
			t.Fatalf("FormatMagnetURI failed: %v", err)
		}

		parsed, _, err := ParseMagnetURI(uri)
		if err != nil {
			t.Fatalf("ParseMagnetURI failed: %v", err)
		}

		if len(parsed.Endpoints) != 3 {
			t.Fatalf("Expected 3 endpoints, got %d", len(parsed.Endpoints))
		}
		if parsed.Endpoints[0] != payload.Endpoints[0] || parsed.Endpoints[1] != payload.Endpoints[1] || parsed.Endpoints[2] != payload.Endpoints[2] {
			t.Errorf("Endpoints mismatch: %+v vs %+v", parsed.Endpoints, payload.Endpoints)
		}
		if !parsed.PINRequired {
			t.Errorf("PINRequired flag was not preserved")
		}
		if parsed.ExpiresAt != futureExp {
			t.Errorf("Expiration mismatch: got %d, want %d", parsed.ExpiresAt, futureExp)
		}
	})

	t.Run("formatting_validation_errors", func(t *testing.T) {
		validEP := []string{"http://localhost:8080"}

		// Missing ShareID
		p1 := NCMagnetPayload{Token: "tok", Endpoints: validEP, Name: "n", Permission: "ro"}
		if _, err := FormatMagnetURI(p1, ""); err == nil || !errors.Is(err, ErrMissingShareID) {
			t.Errorf("Expected ErrMissingShareID for missing ShareID, got %v", err)
		}

		// Missing Token
		p2 := NCMagnetPayload{ShareID: "sid", Endpoints: validEP, Name: "n", Permission: "ro"}
		if _, err := FormatMagnetURI(p2, ""); err == nil || !errors.Is(err, ErrMissingToken) {
			t.Errorf("Expected ErrMissingToken for missing Token, got %v", err)
		}

		// Empty Endpoints
		p3 := NCMagnetPayload{ShareID: "sid", Token: "tok", Endpoints: []string{}, Name: "n", Permission: "ro"}
		if _, err := FormatMagnetURI(p3, ""); err == nil || !errors.Is(err, ErrMissingEndpoints) {
			t.Errorf("Expected ErrMissingEndpoints for empty Endpoints, got %v", err)
		}

		// Missing Name
		p4 := NCMagnetPayload{ShareID: "sid", Token: "tok", Endpoints: validEP, Permission: "ro"}
		if _, err := FormatMagnetURI(p4, ""); err == nil || !errors.Is(err, ErrMissingShareName) {
			t.Errorf("Expected ErrMissingShareName for missing Name, got %v", err)
		}

		// Invalid Permission
		p5 := NCMagnetPayload{ShareID: "sid", Token: "tok", Endpoints: validEP, Name: "n", Permission: "invalid_perm"}
		if _, err := FormatMagnetURI(p5, ""); err == nil || !errors.Is(err, ErrInvalidPermission) {
			t.Errorf("Expected ErrInvalidPermission for invalid permission, got %v", err)
		}
	})
}

// -----------------------------------------------------------------------------
// 3. Magnet URI Parsing Tests (Positive & Negative)
// -----------------------------------------------------------------------------

func TestNCShareParseMagnetURI_ValidVariations(t *testing.T) {
	futureExp := time.Now().Add(2 * time.Hour).Unix()
	basePayload := NCMagnetPayload{
		ShareID:    "nc-valid-123",
		Token:      "tok-456",
		Endpoints:  []string{"http://10.0.0.1:8080"},
		Name:       "ValidShare",
		Permission: NCSharePermRO,
		ExpiresAt:  futureExp,
		Version:    1,
	}
	jsonBytes, err := json.Marshal(basePayload)
	if err != nil {
		t.Fatal(err)
	}

	rawB64URL := base64.RawURLEncoding.EncodeToString(jsonBytes)
	paddedB64URL := base64.URLEncoding.EncodeToString(jsonBytes)
	stdB64 := base64.StdEncoding.EncodeToString(jsonBytes)

	testCases := []struct {
		name      string
		uri       string
		wantAlias string
	}{
		{
			name:      "raw_base64url_with_alias",
			uri:       "ncshare://v1/" + rawB64URL + "#MyAlias",
			wantAlias: "MyAlias",
		},
		{
			name:      "padded_base64url_with_alias",
			uri:       "ncshare://v1/" + paddedB64URL + "#PaddedAlias",
			wantAlias: "PaddedAlias",
		},
		{
			name:      "standard_base64_fallback",
			uri:       "ncshare://v1/" + stdB64 + "#StdAlias",
			wantAlias: "StdAlias",
		},
		{
			name:      "without_fragment",
			uri:       "ncshare://v1/" + rawB64URL,
			wantAlias: "",
		},
		{
			name:      "case_insensitive_uppercase_scheme",
			uri:       "NCSHARE://V1/" + rawB64URL + "#UpperScheme",
			wantAlias: "UpperScheme",
		},
		{
			name:      "case_insensitive_mixed_scheme",
			uri:       "NcShare://v1/" + rawB64URL + "#MixedScheme",
			wantAlias: "MixedScheme",
		},
		{
			name:      "whitespace_trimmed",
			uri:       "  \t ncshare://v1/" + rawB64URL + "#TrimmedAlias \n ",
			wantAlias: "TrimmedAlias",
		},
		{
			name:      "url_unescaped_turkish_alias",
			uri:       "ncshare://v1/" + rawB64URL + "#" + url.PathEscape("Fotoğraflar & Belgeler"),
			wantAlias: "Fotoğraflar & Belgeler",
		},
		{
			name:      "multiple_hash_symbols_in_uri",
			uri:       "ncshare://v1/" + rawB64URL + "#Part1#Part2",
			wantAlias: "Part1#Part2",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			payload, alias, err := ParseMagnetURI(tc.uri)
			if err != nil {
				t.Fatalf("Unexpected parse error: %v", err)
			}
			if payload.ShareID != basePayload.ShareID {
				t.Errorf("ShareID mismatch: got %q, want %q", payload.ShareID, basePayload.ShareID)
			}
			if alias != tc.wantAlias {
				t.Errorf("Alias mismatch: got %q, want %q", alias, tc.wantAlias)
			}
		})
	}
}

func TestNCShareParseMagnetURI_InvalidCases(t *testing.T) {
	pastExp := time.Now().Add(-1 * time.Hour).Unix()
	expiredPayload := NCMagnetPayload{
		ShareID:    "nc-expired-01",
		Token:      "tok-exp",
		Endpoints:  []string{"http://10.0.0.1:8080"},
		Name:       "ExpiredShare",
		Permission: NCSharePermRO,
		ExpiresAt:  pastExp,
		Version:    1,
	}
	expiredJSON, _ := json.Marshal(expiredPayload)
	expiredB64 := base64.RawURLEncoding.EncodeToString(expiredJSON)

	testCases := []struct {
		name      string
		uri       string
		wantErrIs error
	}{
		{
			name:      "empty_string",
			uri:       "",
			wantErrIs: ErrInvalidMagnetScheme,
		},
		{
			name:      "whitespace_only",
			uri:       "   \t\n  ",
			wantErrIs: ErrInvalidMagnetScheme,
		},
		{
			name:      "http_scheme",
			uri:       "http://localhost:8080/share",
			wantErrIs: ErrInvalidMagnetScheme,
		},
		{
			name:      "magnet_torrent_scheme",
			uri:       "magnet:?xt=urn:btih:d3b07384d113edec49eaa6238ad5ff00",
			wantErrIs: ErrInvalidMagnetScheme,
		},
		{
			name:      "unsupported_version_v2",
			uri:       "ncshare://v2/payload#alias",
			wantErrIs: ErrInvalidMagnetScheme,
		},
		{
			name:      "missing_slash_after_version",
			uri:       "ncshare://v1payload#alias",
			wantErrIs: ErrInvalidMagnetScheme,
		},
		{
			name:      "corrupted_base64",
			uri:       "ncshare://v1/!!!not-base64???#alias",
			wantErrIs: ErrCorruptedMagnetPayload,
		},
		{
			name:      "base64_of_non_json_string",
			uri:       "ncshare://v1/" + base64.RawURLEncoding.EncodeToString([]byte("hello world plain text")) + "#alias",
			wantErrIs: ErrCorruptedMagnetPayload,
		},
		{
			name:      "truncated_json",
			uri:       "ncshare://v1/" + base64.RawURLEncoding.EncodeToString([]byte(`{"sid":"123"`)) + "#alias",
			wantErrIs: ErrCorruptedMagnetPayload,
		},
		{
			name:      "missing_sid",
			uri:       "ncshare://v1/" + base64.RawURLEncoding.EncodeToString([]byte(`{"tok":"t","ep":["http://a"],"name":"n","perm":"ro"}`)),
			wantErrIs: ErrMissingShareID,
		},
		{
			name:      "missing_tok",
			uri:       "ncshare://v1/" + base64.RawURLEncoding.EncodeToString([]byte(`{"sid":"s","ep":["http://a"],"name":"n","perm":"ro"}`)),
			wantErrIs: ErrMissingToken,
		},
		{
			name:      "empty_ep",
			uri:       "ncshare://v1/" + base64.RawURLEncoding.EncodeToString([]byte(`{"sid":"s","tok":"t","ep":[],"name":"n","perm":"ro"}`)),
			wantErrIs: ErrMissingEndpoints,
		},
		{
			name:      "missing_name",
			uri:       "ncshare://v1/" + base64.RawURLEncoding.EncodeToString([]byte(`{"sid":"s","tok":"t","ep":["http://a"],"perm":"ro"}`)),
			wantErrIs: ErrMissingShareName,
		},
		{
			name:      "invalid_permission_string",
			uri:       "ncshare://v1/" + base64.RawURLEncoding.EncodeToString([]byte(`{"sid":"s","tok":"t","ep":["http://a"],"name":"n","perm":"superuser"}`)),
			wantErrIs: ErrInvalidPermission,
		},
		{
			name:      "empty_permission",
			uri:       "ncshare://v1/" + base64.RawURLEncoding.EncodeToString([]byte(`{"sid":"s","tok":"t","ep":["http://a"],"name":"n","perm":""}`)),
			wantErrIs: ErrInvalidPermission,
		},
		{
			name:      "expired_magnet_link",
			uri:       "ncshare://v1/" + expiredB64 + "#Expired",
			wantErrIs: ErrMagnetExpired,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ParseMagnetURI(tc.uri)
			if err == nil {
				t.Fatalf("Expected error for %s, got nil", tc.name)
			}
			if tc.wantErrIs != nil && !errors.Is(err, tc.wantErrIs) {
				t.Errorf("Error type mismatch: got %v, want %v", err, tc.wantErrIs)
			}
		})
	}
}

// -----------------------------------------------------------------------------
// 4. Magnet Preview Tests
// -----------------------------------------------------------------------------

func TestNCSharePreviewMagnetURI(t *testing.T) {
	futureExp := time.Now().Add(1 * time.Hour).Unix()
	payload := NCMagnetPayload{
		ShareID:     "nc-preview-123",
		Token:       "secret-tok",
		Endpoints:   []string{"https://abc.trycloudflare.com", "http://192.168.1.5:8080"},
		Name:        "Financials",
		HostName:    "Accountant-PC",
		Permission:  NCSharePermDrop,
		PINRequired: true,
		ExpiresAt:   futureExp,
		Version:     1,
	}

	uri, err := FormatMagnetURI(payload, "Finance 2026")
	if err != nil {
		t.Fatalf("FormatMagnetURI failed: %v", err)
	}

	preview, err := PreviewMagnetURI(uri)
	if err != nil {
		t.Fatalf("PreviewMagnetURI failed: %v", err)
	}

	if preview.ShareID != payload.ShareID {
		t.Errorf("ShareID mismatch: got %q, want %q", preview.ShareID, payload.ShareID)
	}
	if preview.Name != payload.Name {
		t.Errorf("Name mismatch: got %q, want %q", preview.Name, payload.Name)
	}
	if preview.HostName != payload.HostName {
		t.Errorf("HostName mismatch: got %q, want %q", preview.HostName, payload.HostName)
	}
	if preview.Permission != NCSharePermDrop {
		t.Errorf("Permission mismatch: got %q, want %q", preview.Permission, NCSharePermDrop)
	}
	if len(preview.Endpoints) != 2 {
		t.Errorf("Endpoints length mismatch: got %d, want 2", len(preview.Endpoints))
	}
	if !preview.RequiresPIN {
		t.Errorf("RequiresPIN should be true")
	}
	if preview.IsExpired {
		t.Errorf("IsExpired should be false for future expiration")
	}
	if preview.ExpiresAt != futureExp {
		t.Errorf("ExpiresAt mismatch: got %d, want %d", preview.ExpiresAt, futureExp)
	}
	if preview.Alias != "Finance 2026" {
		t.Errorf("Alias mismatch: got %q, want 'Finance 2026'", preview.Alias)
	}

	// Expired link preview should succeed with IsExpired = true
	pastExp := time.Now().Add(-1 * time.Hour).Unix()
	expiredPayload := payload
	expiredPayload.ExpiresAt = pastExp
	expiredURI, err := FormatMagnetURI(expiredPayload, "Expired Share")
	if err != nil {
		t.Fatalf("FormatMagnetURI for expired failed: %v", err)
	}

	expPreview, err := PreviewMagnetURI(expiredURI)
	if err != nil {
		t.Fatalf("PreviewMagnetURI for expired link returned unexpected error: %v", err)
	}
	if !expPreview.IsExpired {
		t.Errorf("Expected expPreview.IsExpired to be true")
	}
	if expPreview.ShareID != expiredPayload.ShareID {
		t.Errorf("ShareID mismatch in expired preview")
	}

	// Invalid URI preview should fail
	if _, err := PreviewMagnetURI("invalid-scheme://foo"); err == nil {
		t.Errorf("Expected error for invalid URI preview, got nil")
	}
}

// -----------------------------------------------------------------------------
// 5. FileEntry Badge Fields JSON Serialization Tests
// -----------------------------------------------------------------------------

func TestNCShareFileEntryBadgeFieldsJSON(t *testing.T) {
	t.Run("unshared_file_entry_omits_badge_fields", func(t *testing.T) {
		entry := FileEntry{
			Name:        "notes.txt",
			FullPath:    "/home/user/notes.txt",
			IsDir:       false,
			Size:        1024,
			SizeDisplay: "1.00 KB",
			TypeLabel:   "Metin Belgesi (.txt)",
			// IsShared: false, ShareID: "", ShareActiveCount: 0
		}

		bytes, err := json.Marshal(entry)
		if err != nil {
			t.Fatalf("json.Marshal failed: %v", err)
		}

		rawJSON := string(bytes)
		if strings.Contains(rawJSON, "is_shared") {
			t.Errorf("JSON unexpectedly contains 'is_shared': %s", rawJSON)
		}
		if strings.Contains(rawJSON, "share_id") {
			t.Errorf("JSON unexpectedly contains 'share_id': %s", rawJSON)
		}
		if strings.Contains(rawJSON, "share_active_count") {
			t.Errorf("JSON unexpectedly contains 'share_active_count': %s", rawJSON)
		}

		var decoded FileEntry
		if err := json.Unmarshal(bytes, &decoded); err != nil {
			t.Fatalf("json.Unmarshal failed: %v", err)
		}
		if decoded.IsShared || decoded.ShareID != "" || decoded.ShareActiveCount != 0 {
			t.Errorf("Decoded badge fields should be zero-values: %+v", decoded)
		}
	})

	t.Run("shared_folder_entry_serializes_badge_fields", func(t *testing.T) {
		entry := FileEntry{
			Name:             "SharedProjects",
			FullPath:         "/data/SharedProjects",
			IsDir:            true,
			TypeLabel:        "Dosya Klasörü",
			IsShared:         true,
			ShareID:          "nc-share-8888",
			ShareActiveCount: 5,
		}

		bytes, err := json.Marshal(entry)
		if err != nil {
			t.Fatalf("json.Marshal failed: %v", err)
		}

		rawJSON := string(bytes)
		if !strings.Contains(rawJSON, `"is_shared":true`) {
			t.Errorf("JSON missing 'is_shared: true': %s", rawJSON)
		}
		if !strings.Contains(rawJSON, `"share_id":"nc-share-8888"`) {
			t.Errorf("JSON missing 'share_id': %s", rawJSON)
		}
		if !strings.Contains(rawJSON, `"share_active_count":5`) {
			t.Errorf("JSON missing 'share_active_count': %s", rawJSON)
		}

		var decoded FileEntry
		if err := json.Unmarshal(bytes, &decoded); err != nil {
			t.Fatalf("json.Unmarshal failed: %v", err)
		}
		if !decoded.IsShared {
			t.Errorf("Decoded IsShared should be true")
		}
		if decoded.ShareID != "nc-share-8888" {
			t.Errorf("Decoded ShareID mismatch: got %q, want nc-share-8888", decoded.ShareID)
		}
		if decoded.ShareActiveCount != 5 {
			t.Errorf("Decoded ShareActiveCount mismatch: got %d, want 5", decoded.ShareActiveCount)
		}
	})
}

// -----------------------------------------------------------------------------
// 6. NCShareInfo and Extended Models JSON Serialization Tests
// -----------------------------------------------------------------------------

func TestNCShareInfoJSON(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	expireTime := now.Add(48 * time.Hour)

	info := NCShareInfo{
		ShareID:      "nc-share-alpha",
		LocalPath:    "/home/user/SharedDocs",
		Name:         "SharedDocs",
		MagnetURI:    "ncshare://v1/payload#SharedDocs",
		Permission:   NCSharePermRW,
		ActiveGuests: 3,
		TunnelActive: true,
		TunnelURL:    "https://alpha.trycloudflare.com",
		DirectURL:    "http://192.168.1.10:49821",
		Persistent:   true,
		HasPIN:       false,
		CreatedAt:    now,
		ExpiresAt:    &expireTime,
		MaxUploadMB:  250,
	}

	bytes, err := json.Marshal(info)
	if err != nil {
		t.Fatalf("json.Marshal(NCShareInfo) failed: %v", err)
	}

	var decoded NCShareInfo
	if err := json.Unmarshal(bytes, &decoded); err != nil {
		t.Fatalf("json.Unmarshal(NCShareInfo) failed: %v", err)
	}

	if decoded.ShareID != info.ShareID || decoded.Name != info.Name || decoded.Permission != info.Permission {
		t.Errorf("Decoded NCShareInfo basic fields mismatch: %+v vs %+v", decoded, info)
	}
	if decoded.ActiveGuests != 3 || !decoded.TunnelActive || !decoded.Persistent {
		t.Errorf("Decoded NCShareInfo state fields mismatch: %+v", decoded)
	}
	if decoded.TunnelURL != info.TunnelURL || decoded.DirectURL != info.DirectURL {
		t.Errorf("Decoded URLs mismatch: %+v", decoded)
	}
	if decoded.ExpiresAt == nil || !decoded.ExpiresAt.Equal(expireTime) {
		t.Errorf("Decoded ExpiresAt mismatch: got %v, want %v", decoded.ExpiresAt, expireTime)
	}
	if decoded.MaxUploadMB != 250 {
		t.Errorf("Decoded MaxUploadMB mismatch: got %d, want 250", decoded.MaxUploadMB)
	}

	// Test with nil ExpiresAt and empty optional URLs
	info2 := NCShareInfo{
		ShareID:    "nc-share-beta",
		LocalPath:  "/data/tmp",
		Name:       "Tmp",
		MagnetURI:  "ncshare://v1/beta#Tmp",
		Permission: NCSharePermRO,
		CreatedAt:  now,
		ExpiresAt:  nil,
	}
	bytes2, _ := json.Marshal(info2)
	raw2 := string(bytes2)
	if strings.Contains(raw2, "expires_at") || strings.Contains(raw2, "tunnel_url") {
		t.Errorf("OmitEmpty fields unexpectedly present: %s", raw2)
	}
}

func TestNCShareExtendedModelsJSON(t *testing.T) {
	now := time.Now().Truncate(time.Second)

	t.Run("session_json_and_cancelfunc_omission", func(t *testing.T) {
		session := NCShareSession{
			SessionID:       "sess-guest-1",
			ClientID:        "client-uuid-999",
			ClientName:      "Mehmet (Laptop)",
			RemoteIP:        "192.168.1.150",
			ConnectedAt:     now,
			LastSeen:        now,
			CurrentPath:     "/SubFolder/Reports",
			ActiveTransfer:  "Archive.zip",
			TransferBytes:   1048576,
			TransferTotal:   5242880,
			TransferPercent: 20.0,
			TransferSpeed:   2.5,
			Revoked:         false,
			CancelFunc:      func() {},
		}

		bytes, err := json.Marshal(session)
		if err != nil {
			t.Fatalf("json.Marshal(NCShareSession) failed: %v", err)
		}

		rawJSON := string(bytes)
		if strings.Contains(rawJSON, "CancelFunc") || strings.Contains(rawJSON, "cancelFunc") {
			t.Errorf("Private cancelFunc was not ignored by JSON serializer: %s", rawJSON)
		}

		var decoded NCShareSession
		if err := json.Unmarshal(bytes, &decoded); err != nil {
			t.Fatalf("json.Unmarshal failed: %v", err)
		}
		if decoded.SessionID != session.SessionID || decoded.ClientName != session.ClientName {
			t.Errorf("Decoded session mismatch: %+v", decoded)
		}
		if decoded.TransferPercent != 20.0 || decoded.TransferSpeed != 2.5 {
			t.Errorf("Decoded transfer metrics mismatch: %+v", decoded)
		}
	})

	t.Run("activity_log_json", func(t *testing.T) {
		event := NCShareActivityLog{
			EventID:    "evt-001",
			ShareID:    "nc-share-1",
			ClientID:   "client-1",
			ClientName: "Guest",
			RemoteIP:   "192.168.1.10",
			Action:     "download",
			Path:       "/video.mp4",
			Size:       10000000,
			BytesXfer:  5000000,
			SpeedMBs:   12.5,
			Status:     "progress",
			Timestamp:  now,
		}

		bytes, err := json.Marshal(event)
		if err != nil {
			t.Fatalf("Marshal event failed: %v", err)
		}

		var decoded NCShareActivityLog
		if err := json.Unmarshal(bytes, &decoded); err != nil {
			t.Fatalf("Unmarshal event failed: %v", err)
		}
		if decoded.EventID != event.EventID || decoded.Action != "download" || decoded.Status != "progress" {
			t.Errorf("Decoded event mismatch: %+v", decoded)
		}
	})

	t.Run("detailed_status_composite_json", func(t *testing.T) {
		status := NCShareDetailedStatus{
			ShareInfo: NCShareInfo{
				ShareID:      "nc-composite",
				Name:         "CompositeShare",
				ActiveGuests: 1,
			},
			Sessions: []NCShareSession{
				{
					SessionID:  "sess-1",
					ClientName: "Guest 1",
				},
			},
			RecentEvents: []NCShareActivityLog{
				{
					EventID: "evt-1",
					Action:  "connect",
				},
			},
		}

		bytes, err := json.Marshal(status)
		if err != nil {
			t.Fatalf("Marshal detailed status failed: %v", err)
		}

		var decoded NCShareDetailedStatus
		if err := json.Unmarshal(bytes, &decoded); err != nil {
			t.Fatalf("Unmarshal detailed status failed: %v", err)
		}

		if decoded.ShareInfo.ShareID != "nc-composite" {
			t.Errorf("Composite ShareInfo mismatch: %+v", decoded.ShareInfo)
		}
		if len(decoded.Sessions) != 1 || decoded.Sessions[0].ClientName != "Guest 1" {
			t.Errorf("Composite Sessions mismatch: %+v", decoded.Sessions)
		}
		if len(decoded.RecentEvents) != 1 || decoded.RecentEvents[0].Action != "connect" {
			t.Errorf("Composite RecentEvents mismatch: %+v", decoded.RecentEvents)
		}
	})

	t.Run("create_and_update_requests_json", func(t *testing.T) {
		createReq := NCShareCreateRequest{
			LocalPath:    "/home/user/Data",
			Name:         "Data",
			Permission:   NCSharePermRO,
			EnableTunnel: true,
			PIN:          "9876",
			Persistent:   true,
			ExpiresInMin: 120,
			MaxUploadMB:  500,
		}

		cBytes, err := json.Marshal(createReq)
		if err != nil {
			t.Fatalf("Marshal create request failed: %v", err)
		}
		var decodedCreate NCShareCreateRequest
		if err := json.Unmarshal(cBytes, &decodedCreate); err != nil {
			t.Fatalf("Unmarshal create request failed: %v", err)
		}
		if decodedCreate.LocalPath != createReq.LocalPath || decodedCreate.PIN != "9876" {
			t.Errorf("Create request mismatch: %+v", decodedCreate)
		}

		newPIN := "1234"
		hasPIN := true
		maxMB := 1000
		updateReq := NCShareUpdateRequest{
			Permission:  NCSharePermRW,
			PIN:         &newPIN,
			HasPIN:      &hasPIN,
			MaxUploadMB: &maxMB,
		}

		uBytes, err := json.Marshal(updateReq)
		if err != nil {
			t.Fatalf("Marshal update request failed: %v", err)
		}
		var decodedUpdate NCShareUpdateRequest
		if err := json.Unmarshal(uBytes, &decodedUpdate); err != nil {
			t.Fatalf("Unmarshal update request failed: %v", err)
		}
		if decodedUpdate.Permission != NCSharePermRW {
			t.Errorf("Update permission mismatch: %s", decodedUpdate.Permission)
		}
		if decodedUpdate.PIN == nil || *decodedUpdate.PIN != "1234" {
			t.Errorf("Update PIN mismatch")
		}
		if decodedUpdate.HasPIN == nil || !*decodedUpdate.HasPIN {
			t.Errorf("Update HasPIN mismatch")
		}
	})

	t.Run("storage_file_and_state_json", func(t *testing.T) {
		state := NCShareState{
			ID:          "nc-stored-1",
			LocalPath:   "/storage/docs",
			Name:        "Docs",
			Token:       "tok-stored",
			Permission:  NCSharePermRO,
			PINHash:     "hash123",
			PINRequired: true,
			Port:        49821,
			UseTunnel:   true,
			Persistent:  true,
			CreatedAt:   now,
			MaxUploadMB: 100,
		}
		storeFile := NCShareStorageFile{
			Version: 1,
			Shares:  []NCShareState{state},
		}

		bytes, err := json.Marshal(storeFile)
		if err != nil {
			t.Fatalf("Marshal storage file failed: %v", err)
		}

		var decoded NCShareStorageFile
		if err := json.Unmarshal(bytes, &decoded); err != nil {
			t.Fatalf("Unmarshal storage file failed: %v", err)
		}
		if decoded.Version != 1 || len(decoded.Shares) != 1 {
			t.Fatalf("Storage file header mismatch: %+v", decoded)
		}
		if decoded.Shares[0].ID != state.ID || decoded.Shares[0].Port != 49821 {
			t.Errorf("Decoded share state mismatch: %+v", decoded.Shares[0])
		}
	})
}
