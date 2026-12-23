# GDrive Tools & NCommander

**🌐 Language:** **English** · [Türkçe](README.tr.md)

![Version](https://img.shields.io/badge/version-v3.11.14-2563eb)
![Go](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)
![Wails](https://img.shields.io/badge/Wails-v2.15-df0000)
![Frontend](https://img.shields.io/badge/Frontend-Vite%205%20%7C%20Vanilla%20JS-646CFF)
![Queue](https://img.shields.io/badge/Queue-SQLite%20WAL-003B57?logo=sqlite&logoColor=white)
![Platform](https://img.shields.io/badge/Platform-Linux%20%26%20Windows-0f172a)
![Languages](https://img.shields.io/badge/UI-9%20languages%20(2140%20keys)-10b981)
![License](https://img.shields.io/badge/License-MIT-green)

**A dual-pane file commander for Google Drive, local disks, FTP/FTPS/SFTP and peer-to-peer sharing, built with Go and Wails.**

GDrive Tools & NCommander is a cross-platform desktop application for moving, syncing and sharing files between your local disk, multiple Google Drive accounts, Drive share links, FTP/FTPS/SFTP servers and Gmail attachments. It combines a classic Norton Commander-style workflow with a resilient transfer engine, a persistent job queue and a built-in sharing server that works even when the app is closed.

![NCommander dual-pane file manager](docs/img/ncommander_overview_en_v2.png)

---

## ✨ Features

### 📁 NCommander: dual-pane file manager
- Each pane can open **Local disk**, **multiple Google Drive accounts**, **Shared with me**, external **Drive share links**, **FTP / FTPS / SFTP** and **NCShare P2P** sources.
- Classic keyboard workflow: `F1–F10`, `Shift+F6` rename, `Ctrl+F3..F6` sorting, `Ctrl+D` favorites, `Alt+Enter` properties, `*` / `+` / `-` selection.
- Browse inside `.zip` archives like folders and extract or copy their contents.
- **F9 unified diff list:** shared comparison engine across all sources (local, Drive, FTP/FTPS/SFTP, NCShare) with snapshot verification before copy/move/delete and configurable auto-hide for completed progress bars.
- **Alt+F7 recursive file search:** streaming tree scan, wildcard and saved alias filters, fast Google Drive search, and direct copy/move/delete or jump-to-location from results.
- Safe delete: local deletes go to the OS Recycle Bin / Trash by default; permanent delete is explicit (`Shift+Del`) and disabled on Drive sources.
- Accent-aware search and wildcard filtering (`*`, `?`), including Turkish characters.
- Smart column width normalization: hiding columns (`Owner`, `Type`, `Size`) automatically expands the `Name` column to keep total width at `100%` with smooth resize bounds.

### 🗂️ Optional tabs
Next to NCommander there are four task tabs. They are off by default: turn them on under **Settings → Visible Tabs**, and right-click a tab title to hide it again.
- **GDrive → Local:** downloads selected Drive folders and files to a local folder and keeps them mirrored.
- **Local → GDrive:** uploads local folders to Drive, with drag and drop and per-folder selection.
- **Compare:** puts a local folder next to a Drive folder, shows what differs and syncs in either direction.
- **Gmail Attachment Saver:** saves email attachments to Drive, filtered by date, sender or file type.

These tabs are made for large jobs. A big download, upload or Gmail archive keeps running in the background with its own progress bar, so you can go on working in the default dual-pane screen meanwhile.

### 🚀 Transfer engine and persistent queue
- **SQLite (WAL) job queue:** interrupted or crashed transfers resume on the next start. Pure-Go driver, no CGO needed.
- **Adaptive concurrency:** 1–32 workers in fixed or automatic (AIMD) mode, driven by Google API `429`/`5xx` responses; optional bandwidth limit from 1 MB/s to 10 GB/s.
- Per-account circuit breaker, daily upload quota guard and idempotent folder creation to avoid duplicates.
- Conflict policies: smart skip, newer only, always overwrite, keep both, MD5 verify.
- File names that are invalid on Windows (e.g. `:` in Drive names) are sanitized automatically on local targets.

### 🔗 NCShare: P2P and browser download links
- Share a local folder with another NCommander client as **read-only**, **drop box** or **read/write**, with optional PIN and TLS fingerprint pinning, live guest monitoring and one-click kick.
- **Web Links:** share files or folders that anyone can download in a browser, with no app needed. Links have expiry times (24 h by default) and download limits (4 by default), optional PIN, streamed ZIP for folders, and a live download tracker with an archive.
- **Five ways to reach your shares:** embedded Tailscale Funnel (`tsnet`), Cloudflare Tunnel, SSH tunnel, DDNS + UPnP port mapping, or LAN-only mode.

  **Why tunnels?** Sharing straight from a home or office connection often doesn't work. Many internet providers, including many in Turkey, put customers behind CGNAT or a proxy with an internal IP address, so port forwarding and UPnP can't make your computer reachable from the internet. Tailscale Funnel and Cloudflare Tunnel connect outward instead, so shares and Web Links work without a public IP or open ports. If your connection does allow incoming connections, DDNS + UPnP and LAN mode are still there.

### ☁️ 24/7 Cloud Relay Server (`gdrivetools-relay`) & ⚡ Relay Hub
- **Zero local bandwidth for Remote ⇄ Cloud:** transfer files directly between FTP/FTPS/SFTP and Google Drive via a remote VPS/relay (`Rclone RC` daemon mode or the dedicated `gdrivetools-relay` server) without routing data through your PC — supporting both `F5`/`F6` (`server_scan`) and `F9` Diff List / `Alt+F7` File Search (`manifest` mode in 1,000-item batches, with per-job local fallback opt-out).
- **Persistent multi-client queue & fair scheduling:** `gdrivetools-relay` runs 24/7 with an SQLite WAL queue, AES-256-GCM encrypted per-job credential envelopes (immediately shredded on completion), round-robin fair scheduling (`max_per_host`), verified F6 move cleanup and SSE/delta sync.
- **⚡ Relay Hub live visibility & summary drawer:** shows `🟢 Live` status (`seq` cursor on hover), readable `Source → Target` labels, live `SCANNING` progress, active/last-completed file paths, client-side transfer speed (MB/s) & ETA, and a click-to-expand 4-group summary drawer (`GET /api/v1/jobs/{id}/summary`: Active, Recently Completed, Up Next, Failed) with zero extra load on closed cards.
- **Supervisor & dual-mode background sync:** `gdrivetools-service` continuously syncs cloud job status and sends SMTP alerts even when the desktop app is closed; when the service is off, the desktop app automatically runs a lightweight direct-mode background SSE + delta sync loop. Authorized Supervisor sessions can monitor, cancel or delete jobs across multiple PCs. Rotating the Supervisor password, revoking all sessions and changing the Admin password require the separate Admin password.
- **Trust boundary (`X-Client-ID`):** the API password (or Bearer token) is the only access control between devices. `X-Client-ID` is a label chosen by the client, not a proof of identity, so **devices that share the API password trust each other**: any of them can send another device's ID and view or control its jobs. Give the API credential only to devices you trust.
- **Listener safety:** the server refuses to start on a non-loopback `RELAY_LISTEN` address unless `RELAY_API_PASS` or `RELAY_API_TOKEN` is set. The password must not be empty: `RELAY_API_USER` without `RELAY_API_PASS` is refused even when a token is also set. It logs a warning when such a listener has no TLS (fine only behind a TLS-terminating reverse proxy).
- **Same-target protection has one limit:** the relay never writes one target file from two items at once, but it recognises a target by protocol, host, port and path (or Drive folder ID). One physical folder reached through two addresses or protocols (for example `ftp://host/dir` and `sftp://host/dir`, or a host name and its IP) is not recognised as the same target; do not send two transfers into it that way at the same time.
- **One-command VPS setup:** copy [`scripts/relay_install.env.example`](scripts/relay_install.env.example) to `scripts/relay_install.local.env` (git-ignored), set your host/options, and run `sudo bash scripts/install_relay_server.sh` (or pass `--env-file PATH`) to deploy TLS with CA pinning, loopback `rclone rcd`, and systemd services. Empty passwords are auto-generated securely on the server.
- **Existing server password reset:** the `--supervisor-pass` / `--admin-pass` options only seed the first installation. On an installed server use `sudo -u gdrivetools-relay /usr/local/bin/gdrivetools-relay reset-supervisor-password --data-dir /var/lib/gdrivetools-relay` (or `reset-admin-password`) followed by `--password '...'`.

### 🛡️ 24/7 background share service
- A headless service (`gdrivetools-service` / `GDriveToolsService.exe`) keeps shares and Web Links online after the desktop app is closed.
- Runs as a `systemd --user` service on Linux and as a Windows service; install, start/stop and autostart are controlled from the Settings window, and shares hand over seamlessly through an authenticated local IPC channel.
- CIDR allow/block lists, per-IP rate limiting, automatic brute-force blocking, redacted service and audit logs, and scheduled SMTP email reports with security alerts.

### ☁️ Google Drive sync and Gmail archiving
- GDrive → Local and Local → GDrive mirroring with a selection basket, drag-and-drop upload and Google Workspace export.
- Duplicate cleanup (same name/MD5) and permission (ACL) management for files and folders.
- **Gmail attachment saver:** filter by date range, sender, subject or file type, and archive attachments (optionally the email body as an image) straight to Drive.

### 🔒 Security and localization
- Strict CSP with no inline scripts, AES-GCM encryption of stored secrets with a per-device master key, TOFU host key verification for SFTP/FTPS, path traversal and symlink protection.
- UI in **9 languages:** English, Turkish, German, Greek, Spanish, Persian, French, Russian and Arabic.

---

## 📦 Installation

Download the latest build from the [Releases](../../releases) page, or build it yourself (see below).

| Platform | Package |
| :--- | :--- |
| Windows (installer) | `GDriveTools-x64-setup.exe` |
| Windows (portable) | `GDriveTools-vX.Y.Z-portable-windows-amd64.zip` |
| Linux (Debian / Ubuntu / Mint) | `GDriveTools_X.Y.Z_amd64.deb` |
| Linux (portable) | `GDriveTools_X.Y.Z_x86_64.AppImage` |

### Connecting Google Drive
The app uses your own Google Cloud OAuth client, so your data never passes through a third-party server:

1. In the [Google Cloud Console](https://console.cloud.google.com/), create a project and enable the **Google Drive API** (and the **Gmail API** if you want the attachment saver).
2. Create an **OAuth client ID** of type *Desktop app* and download it as `credentials.json` (see [`credentials.json.example`](credentials.json.example) for the format).
3. In the app, import `credentials.json` and add your Google account(s).

### Connecting Dropbox

The packages contain no Dropbox App Key, so you register your own Dropbox app once:

1. Open the [Dropbox App Console](https://www.dropbox.com/developers/apps) and create an app with **Scoped access**. *Full Dropbox* and *App folder* are separate apps; create the one(s) you want.
2. Under **Settings**, add the redirect URI shown in the app (`http://127.0.0.1:53682/dropbox/callback`).
3. Under **Permissions**, enable `account_info.read`, `files.metadata.read`, `files.metadata.write`, `files.content.read` and `files.content.write`, then press **Submit**.
4. In the app, open the setup guide's **Dropbox** tab, enter the App Key and press save (or import a `dropbox_app_keys.json` file), then add your account.

The App Secret is never needed; do not enter or share it.

Tokens and settings are stored only on your computer. Never commit your `credentials.json` or tokens; they are already listed in `.gitignore`.

---

## 🛠️ Building from source

### Prerequisites
- **Go** 1.27+
- **Node.js** 20+ with npm
- **Wails CLI** v2.15: `go install github.com/wailsapp/wails/v2/cmd/wails@latest`
- **Linux:** `libgtk-3-dev`, `libwebkit2gtk-4.1-dev` (or 4.0), `build-essential` — or run `make setup-linux`
- **Cross-building the Windows installer on Linux:** `mingw-w64` and `makensis` (NSIS)

### Build

```bash
# Linux binary
make build-linux

# Windows .exe + NSIS installer
make build-windows

# All 6 distribution packages (Windows installer, portable ZIP, .exe, .deb, AppImage, Linux binary)
bash scripts/build_full_distribution.sh
```

### Test

```bash
# Go backend tests
go test -race -count=1 ./pkg/... .

# Frontend build and regression tests
cd frontend && npm run build && node test_phase3_regression.mjs
```

---

## 🧱 Architecture

```mermaid
flowchart TB
    UI["Frontend (Vite + Vanilla JS, strict CSP)"] <-->|"Wails v2 IPC"| Core["App core (Go)"]

    Core --> NC["NCommander engine (pkg/ncommander)"]
    Core --> GD["Google Drive engine (pkg/gdrive)"]
    Core --> GM["Gmail archiver (pkg/gmail)"]
    Core --> CFG["Config & encryption (pkg/config)"]
    Core <-->|"Local IPC"| SVC["24/7 share service (pkg/shareservice)"]
    Core <-->|"HTTPS + CA Pin"| RELAY["24/7 Cloud Relay (cmd/gdrivetools-relay)"]
    SVC <-->|"Delta + SSE sync"| RELAY

    NC --> FS["Local disk & OS trash"]
    NC --> DB["SQLite job queue (WAL)"]
    NC --> REM["FTP / FTPS / SFTP"]
    NC --> NCS["NCShare & Web Link server"]
    SVC --> NCS
    RELAY --> RCLONE["Loopback Rclone RC (FTP/SFTP <-> Drive)"]

    NCS --> NET["Tailscale / Cloudflare / SSH / UPnP / LAN"]
    GD --> GAPI["Google Drive API v3"]
    GM --> MAPI["Gmail API v1"]
```

| Package | Purpose |
| :--- | :--- |
| [`pkg/ncommander`](pkg/ncommander) | Source abstraction, transfer engine, SQLite queue, diff/search engines, NCShare / Web Link server and tunnels |
| [`pkg/relayserver`](pkg/relayserver) | 24/7 Cloud Relay HTTP/SSE API, SQLite fair queue, Argon2id/HMAC supervisor auth and AES-GCM credential envelopes |
| [`pkg/cloudrelay`](pkg/cloudrelay) | Cloud Relay & Rclone RC client adapters and transfer bridge |
| [`pkg/gdrive`](pkg/gdrive) | Multi-account OAuth2, Drive v3 transfers, adaptive concurrency, circuit breaker, quota guard |
| [`pkg/gmail`](pkg/gmail) | Gmail search, attachment filtering and Drive archiving |
| [`pkg/shareservice`](pkg/shareservice) | Headless share & relay-sync service: daemon, IPC, OS service integration, logging, email reports |
| [`pkg/config`](pkg/config) | Settings, favorites, remote profiles and AES-GCM secret encryption |
| [`pkg/appdir`](pkg/appdir) | Data directory resolution for installed, portable and AppImage builds |

**Tech stack:** Go · Wails v2 · Vite · SQLite (`modernc.org/sqlite`) · Google APIs · Tailscale `tsnet` · `pkg/sftp` · `jlaffaye/ftp`

---

## 📚 Documentation

The detailed guides are currently in Turkish:

- [User guide](KULLANIM_KILAVUZU.md): first setup, connecting accounts, main screens
- [Expert & administrator guide](docs/UZMAN_KULLANIM_KILAVUZU.md): data directories, shortcuts, sharing and tunnel architecture, hidden settings, troubleshooting
- [Changelog](CHANGELOG.md)

---

## 🤝 Contributing

Bug reports and feature requests are welcome in [Issues](../../issues). Before opening a pull request, please make sure `go test ./...` and the frontend regression tests pass.

## 📄 License

Released under the [MIT License](LICENSE). Copyright © 2026 **Yeni Ufuklar Bilgisayar Bilişim Teknolojileri**.

> Google Drive™ and Gmail™ are trademarks of Google LLC. This project is not affiliated with or endorsed by Google.
