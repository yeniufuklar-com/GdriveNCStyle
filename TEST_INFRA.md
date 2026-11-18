# NCShare Network, DDNS, UPnP & Tunnel E2E Test Infrastructure (`TEST_INFRA.md`)

## 1. Overview & Purpose

This document specifies the requirement-driven, opaque-box End-to-End (E2E) test suite for NCShare's production WAN/NAT traversal, DDNS, fixed-port TLS persistence, UPnP port mapping, Cloudflare & SSH tunnels, Wails bindings, Settings UI, and 9-language i18n (**Features F1–F14**, `v2.10.0`, branch `feature/ncshare`).

The suite is organized into 4 progressive tiers:
- **Tier 1 (Feature Coverage — Happy Path)**: ≥ 5 test cases per feature F1–F14 (70 cases total).
- **Tier 2 (Boundary, Corner & Negative Error Cases)**: ≥ 5 test cases per feature F1–F14 (70 cases total).
- **Tier 3 (Cross-Feature Pairwise Combinations)**: 16 pairwise integration cases (`T3-01`..`T3-16`).
- **Tier 4 (Real-World Application Scenarios)**: 8 multi-step end-to-end user scenarios (`T4-S1`..`T4-S8`).

---

## 2. How to Run the E2E Suite

### Unified Single-Command Runner
```bash
bash ./test/ncshare_e2e/run_e2e.sh
```

### Individual Stages
1. **Stage 1 — Go Opaque-Box Package E2E (`F1–F9`, Tiers 1–4)**:
   ```bash
   go test -v -race -count=1 -timeout=120s -tags=e2e_ncshare ./test/ncshare_e2e/...
   ```
2. **Stage 2 — Go Wails `App` Integration E2E (`F10–F11`, Tiers 1–3)**:
   ```bash
   go test -v -race -count=1 -timeout=60s -tags=e2e_ncshare -run '^TestE2E_NCShare_' .
   ```
3. **Stage 3 — Node ESM Frontend, WailsJS, CSP & 9-Language i18n E2E (`F11–F14`, Tiers 1–4)**:
   ```bash
   node ./test/ncshare_e2e/frontend_e2e.mjs
   ```

---

## 3. Pass / Fail Semantics & Timeouts

- **Exit Code `0`**: All 3 stages pass with zero test failures, zero `-race` data race warnings, zero leaked temporary files in `~/.config/GDriveTools` or `build/bin/`, and all features `F1–F14` verified.
- **Fail-Fast Runner**: `run_e2e.sh` runs with `set -euo pipefail`. Any non-zero exit code in Stage 1, Stage 2, or Stage 3 immediately aborts and reports the failing stage.
- **Stage Timeouts**:
  - Stage 1: `-timeout=120s` (per-test network/process deadlines are `<= 6s`, typically `< 1s`).
  - Stage 2: `-timeout=60s`.
  - Stage 3: runs in `< 2s` via native Node ESM (`node:assert/strict`).

---

## 4. Strict Isolation & Offline Hermeticity Guarantees

1. **Strict Build-Tag Isolation (`//go:build e2e_ncshare`)**:
   - Every `.go` file in `test/ncshare_e2e/` and `e2e_ncshare_app_test.go` uses `//go:build e2e_ncshare` (never `|| test`).
   - Default `go test ./...`, `go test -race -count=1 ./pkg/ncommander/...`, and `go vet ./...` ignore `e2e_ncshare` tests completely with zero side effects.

2. **Directory & Environment Isolation (`e2e_testmain_test.go` & `app_testmain_test.go`)**:
   - `TestMain` creates an isolated temporary root directory (`os.MkdirTemp`), overrides `HOME`, `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `LOCALAPPDATA`, and `APPDATA` to temp subdirectories, clears `HTTP_PROXY`/`HTTPS_PROXY`/`ALL_PROXY`, calls `appdir.Override(tmpAppDir)`, and changes working directory (`os.Chdir`) into a temp workspace.
   - Real user config (`~/.config/GDriveTools`) and `build/bin/` are never read or modified.
   - `run_e2e.sh` runs pre-flight and post-flight snapshots of `~/.config/GDriveTools` and `build/bin/` to assert zero modifications.

3. **Hermetic Offline Network Guard**:
   - `e2e_testmain_test.go` installs an offline-guard `http.DefaultTransport` that permits only loopback (`127.0.0.1`, `localhost`, `[::1]`) traffic and rejects any unmocked external HTTP/HTTPS request.
   - Tests for `DiscoverPublicIP` (`F3`) and `InstallCloudflared` (`F5`) swap `http.DefaultTransport` (via `withMockHTTPTransport`, restored in `t.Cleanup`) to route `api.ipify.org`, `ipv4.icanhazip.com`, `v4.ident.me`, `checkip.amazonaws.com`, and `github.com` to local `httptest.Server` loopback fixtures.
   - Tests for `CloudflareTunnelProvider` & `CloudflareNamedTunnelProvider` (`F5`, `F6`, `F9`) use temporary executable mock scripts in `t.TempDir()` placed on `PATH` or `appdir/bin/` (using `/bin/sleep` so they remain functional even when `PATH=""`).
   - **Unexported Network Seams (`SSDP 239.255.255.250:1900` & `ssh.localhost.run:22`)**: Because `package ncshare_e2e` tests strictly against exported APIs without modifying `pkg/ncommander`, `test/ncshare_e2e/` exercises exported validation, protocol normalization, context cancellation, short-timeout fallback, `TunnelManager` orchestration, and graceful degradation offline (e.g., pre-canceled `ctx` on `SSHTunnelProvider.Start` prevents external TCP dial), while white-box loopback UDP SSDP and in-process `x/crypto/ssh` server handshaking remain covered in `pkg/ncommander/ncshare_{upnp,tunnel,server}_test.go`.

4. **Zero Google Drive Sync Compliance**:
   - No E2E test or script ever invokes `scripts/sync_build_to_drive.sh`, `scripts/sync_source_to_drive.py`, `build_all.sh`, or `build_full_distribution.sh`.

---

## 5. Directory Layout & File Mapping

```text
GDriveAynalama/
├── TEST_INFRA.md                          # This infrastructure specification
├── e2e_ncshare_app_test.go                # //go:build e2e_ncshare — F10 & F11 Wails App E2E (package main)
└── test/ncshare_e2e/
    ├── run_e2e.sh                         # Unified 3-stage E2E runner + isolation audit
    ├── e2e_testmain_test.go               # //go:build e2e_ncshare — TestMain appdir/HOME/HTTP-offline isolation
    ├── helpers_test.go                    # //go:build e2e_ncshare — loopback HTTP transport mock, fake cloudflared, TLS/port helpers
    ├── config_e2e_test.go                 # //go:build e2e_ncshare — F1, F2 (Tiers 1–2) & T3-02 config layer
    ├── network_upnp_e2e_test.go           # //go:build e2e_ncshare — F3, F4, F5 (Tiers 1–2)
    ├── tunnel_e2e_test.go                 # //go:build e2e_ncshare — F6, F7 (Tiers 1–2) & T3-06, T3-07
    ├── server_endpoints_e2e_test.go       # //go:build e2e_ncshare — F8, F9 (Tiers 1–2), T3-01,03..05,08..11 & T4-S1..S7
    └── frontend_e2e.mjs                   # Node ESM — F11 (wailsjs), F12, F13, F14 (Tiers 1–2), T3-12..16, T4-S2/S3/S8 UI
```

---

## 6. Feature Coverage Checklist (`F1–F14`)

| Feature | Description | Test File(s) | Tiers Covered |
|---|---|---|---|
| **F1** | `AppConfig` NCShare Network Fields | `config_e2e_test.go` | Tier 1 (5), Tier 2 (5), Tier 3 (`T3-01`), Tier 4 (`T4-S1,S2,S4,S5`) |
| **F2** | `NCShareIncludePublicIPEnabled()`, Normalization & `KeepBackendOnlySettings` | `config_e2e_test.go`, `e2e_ncshare_app_test.go` | Tier 1 (5), Tier 2 (5), Tier 3 (`T3-02,T3-03`), Tier 4 (`T4-S1,S2,S5`) |
| **F3** | `DiscoverPublicIP` (2.5s Parallel) | `network_upnp_e2e_test.go`, `server_endpoints_e2e_test.go` | Tier 1 (5), Tier 2 (5), Tier 3 (`T3-03,T3-04`), Tier 4 (`T4-S1`) |
| **F4** | Pure-Go SSDP + SOAP UPnP Port Mapping | `network_upnp_e2e_test.go`, `server_endpoints_e2e_test.go` | Tier 1 (5), Tier 2 (5), Tier 3 (`T3-10`), Tier 4 (`T4-S4,S6`) |
| **F5** | `ResolveCloudflaredBinary`, `GetTunnelCapabilities` & `InstallCloudflared` | `network_upnp_e2e_test.go`, `tunnel_e2e_test.go` | Tier 1 (5), Tier 2 (5), Tier 3 (`T3-06,T3-07`), Tier 4 (`T4-S2,S3,S7`) |
| **F6** | `CloudflareNamedTunnelProvider` & Quick Tunnel | `tunnel_e2e_test.go`, `server_endpoints_e2e_test.go` | Tier 1 (5), Tier 2 (5), Tier 3 (`T3-05,T3-06,T3-07`), Tier 4 (`T4-S2,S3,S7`) |
| **F7** | `SSHTunnelProvider` In-Memory Ed25519 Auth & `TunnelManager` | `tunnel_e2e_test.go`, `server_endpoints_e2e_test.go` | Tier 1 (5), Tier 2 (5), Tier 3 (`T3-07,T3-08`), Tier 4 (`T4-S7`) |
| **F8** | `NCShareNetworkConfig`, Fixed Port & Persistent TLS Identity | `server_endpoints_e2e_test.go` | Tier 1 (5), Tier 2 (5), Tier 3 (`T3-01,T3-08..T3-11`), Tier 4 (`T4-S1..S7`) |
| **F9** | Smart `Endpoints` Ordering, Lock-Free Network I/O & UPnP Cleanup | `server_endpoints_e2e_test.go` | Tier 1 (5), Tier 2 (5), Tier 3 (`T3-03..05,09..11`), Tier 4 (`T4-S1..S7`) |
| **F10** | `app.go` Startup & `SaveConfig` Network Config Propagation | `e2e_ncshare_app_test.go` | Tier 1 (5), Tier 2 (5), Tier 3 (`T3-02,T3-12`), Tier 4 (`T4-S1,S5`) |
| **F11** | `app.go` Wails Bindings (`NCGetTunnelCapabilities`, `NCInstallCloudflared`) & `wailsjs` | `e2e_ncshare_app_test.go`, `frontend_e2e.mjs` | Tier 1 (5), Tier 2 (5), Tier 3 (`T3-12,T3-14`), Tier 4 (`T4-S3,S8`) |
| **F12** | Settings Modal UI (`#settings-modal`) & Scrollable Layout / CSP | `frontend_e2e.mjs` | Tier 1 (5), Tier 2 (5), Tier 3 (`T3-13..T3-16`), Tier 4 (`T4-S2,S3,S8`) |
| **F13** | Frontend Settings Hydration, Save & Cloudflared Controls | `frontend_e2e.mjs` | Tier 1 (5), Tier 2 (5), Tier 3 (`T3-13,T3-14,T3-16`), Tier 4 (`T4-S2,S3,S5,S8`) |
| **F14** | 9-Language i18n Symmetry & Regression Suite | `frontend_e2e.mjs` | Tier 1 (5), Tier 2 (5), Tier 3 (`T3-15`), Tier 4 (`T4-S3,S8`) |
