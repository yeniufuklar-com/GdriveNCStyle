# NCShare embedded Tailscale: one owner, real guest addresses

**Status:** approved by the user on 2026-12-25. Base: 159726f (3.12.4).

**Goal:** Only one process at a time runs the embedded Tailscale node, and every guest that arrives through it is seen with their own address, which they cannot fake.

## Findings in 3.12.4

1. **Two processes, one node identity (read in code, not tried live).** The app and the background service use the same `tsnet-state` directory. `StartShareService` closes the app's node, but `NCGetTunnelCapabilities` (Settings) and `dialNCShareEndpoint` (opening someone's `100.x` / `*.ts.net` share) start it again through `getOrStartTsnetServer("")` while the service runs. "Log out" in the app also deletes the directory under the running service.
2. **Guests on the embedded `100.x` address all appear as `127.0.0.1` (read in code; address handling seen in a loopback test).** `pipeLocalConn` opens a new loopback connection. PIN lock, brute-force ban, rate limit and allow/block lists therefore treat them as one guest.
3. **Fake address accepted (proven with a loopback test).** `extractWebClientIP` trusts proxy headers from loopback. The `100.x` forwarder passes guest headers through, and the Funnel proxy keeps the guest's own `CF-Connecting-IP` and `X-Forwarded-For`. A guest can thus dodge a ban or an address list, or get another address banned. A valid link and PIN are still needed to reach files.
4. The guest list stores `RemoteAddr`, so tunnel guests show as `127.0.0.1` even when the real address is known.

## Global constraints

- No change to the guest protocol, link format or stored shares. Older guests keep working. Relay, FTP and Drive code untouched. No new dependency.
- Tests never contact Tailscale, open a browser or read the real data directory: loopback, temporary directories and function seams only.
- Auth keys and login addresses are never logged. New UI texts go into all 9 language files with identical key sets.
- The system-wide Tailscale is never started, stopped or changed.
- Role split: Sonnet 5.6 writes, Opus 5.6 reviews each task and takes over if it gets stuck.

## Task 1: real guest addresses

Files: `ncshare_tailscale.go`, `ncshare_weblink.go`, `ncshare_server.go`, tests beside them (all in `pkg/ncommander`).

- **Forwarder:** record "local address of the new loopback connection -> tailnet address of the guest" before the first byte is copied; remove it before that connection is closed. `extractWebClientIP` checks this record first and, when found, ignores all headers.
- **Funnel proxy:** drop incoming `CF-Connecting-IP`, `X-Forwarded-For` and `X-Real-IP`, then set `X-Real-IP` itself. The address comes from `ipn.FunnelConn.Src` (reached through `tls.Conn.NetConn()` in the proxy server's `ConnContext`), otherwise from the connection's `RemoteAddr`. `RemoteAddr` alone is the Funnel relay's address, not the guest's.
- **Session:** `RemoteIP` and the fallback client ID use the resolved address.
- Header handling for cloudflared and the SSH tunnel stays as it is.

Tests, failing on the old code: two forwarder guests with different addresses, one locked out by wrong PINs, the other still gets in; fake headers ignored on forwarder and Funnel; `FunnelConn.Src` used through TLS; guest list shows the resolved address; records removed after close; a Cloudflare header from a plain loopback connection still works. Race detector clean.

## Task 2: one owner for the node

Files: new `tsnet_lock.go`, `tsnet_lock_unix.go`, `tsnet_lock_windows.go` and `ncshare_tailscale.go` in `pkg/ncommander`; `daemon.go` in `pkg/shareservice`; `app_shareservice.go`.

- **Lock:** an operating system file lock on `tsnet-state.lock`, beside the directory (logout deletes the directory). Taken before the node starts, held while it lives, released on close and by the system after a crash. When taken, starting returns `ErrTailscaleNodeBusy`; when the file cannot be opened, the real cause. Uses `golang.org/x/sys`, already present.
- **App gives way:** while attached to the service the app never starts the node, also with an older service that takes no lock. On attaching it closes its own node, unless it is itself hosting shares; then it logs a warning.
- **Service started by the system while the app is open:** an app that holds the node checks every 5 s for a running service and gives way. The service waits up to 15 s for the lock before loading its shares, only when an embedded login or auth key exists. After that it goes on with the other tunnels, as today.
- Logout deletes the directory only while holding the lock.

Tests: a second process (test binary started again) is refused and gets the lock after the first is killed; close releases; app attached to the service never calls the start function; service waits and then proceeds; logout refused while another process owns the node.

## Task 3: Settings talks to the service

Files: `ipc_protocol.go`, `ipc_server.go`, `ipc_client.go` in `pkg/shareservice`; `ncshare_tailscale.go`; `app.go`; `frontend/src/modules/settings.js`; language files.

- New authenticated local calls: `GET /v1/tailscale/status`, `POST /v1/tailscale/login`, `POST /v1/tailscale/logout`, `POST /v1/tailscale/funnel`. With the service attached, the four app functions use them; otherwise they work as today.
- **Browser:** the Windows service cannot show one. It returns the address and the app opens it, only if it starts with `https://login.tailscale.com/`. Login may take 25 s, so this call gets its own 40 s limit instead of the client's 20 s.
- **Older service:** the call is missing, so Settings shows "update the share service" and does not start a node.
- Logout while the service runs asks first, saying that guests connected through Tailscale are cut off.

Tests: each call through a real test daemon with fake Tailscale functions; missing token refused; no browser call inside the service; foreign address not opened; older service gives the message; the key does not appear in logs.

## Known effects

- While the service runs, the app opens other people's bare `100.x` shares through the computer's own Tailscale only. Without one, that address does not work; `*.ts.net` Funnel, Cloudflare and LAN addresses do. Carrying this traffic through the service is left out.
- Anyone who put `127.0.0.1` on the allow list to admit tailnet guests must add `100.64.0.0/10` instead. This goes into the changelog.
- Two addresses remain when both Tailscales are on. That is correct: they are two devices.

## Final check

Vet for Linux and Windows, all Go packages, race run for `pkg/ncommander` and `pkg/shareservice`, frontend tests, whole-branch review by Opus 5.6. Live check by the user on the Windows server: service running, open Settings several times during a download, then compare guest addresses. Version number, build and push are asked separately.
