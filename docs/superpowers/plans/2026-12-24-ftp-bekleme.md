# FTP waiting and connection count: implementation plan

**Goal:** No unbounded or needless waits before an FTP copy, and few connections when the user runs one worker (shared hosting may ban clients with many connections).

**Found in 3.12.2:** `FTPFileSource.acquire` probes a pooled connection with `NoOp()`, which has no deadline and ignores ctx (proven: still blocked after 45 s with a silent server). FXP waits 30 s per new pair, keyed by host text. With one worker, scan, copy and FXP still open several connections.

## Global constraints
- Nothing changes for SFTP, Drive, Dropbox, local or relay code.
- No new dependency. New log texts go through `i18n.Tf` with keys in all 9 `lang/*.json` (identical key sets).
- Never log passwords. No data-loss regressions: `.part` handling and move verification stay as they are.
- Tests run on loopback only, with shortened timeouts through package variables, and restore those variables.

## Changes
1. **Pool probe** (`ftp_source.go`): `ftpProbeTimeout = 3s`, `ftpIdleMax = 60s` (package variables). A pooled connection idle longer than `ftpIdleMax` is closed and redialed without a probe. Otherwise `NoOp` runs bounded by `ftpProbeTimeout` and ctx; on timeout or cancel the connection is closed, which also ends the probe goroutine. Cancel returns `ctx.Err()`. `s.mu` is never held while waiting for the server.
2. **FXP start** (`ftp_fxp.go`): `fxpStartTimeout = 10s`.
3. **FXP pair memory** (`ftp_fxp.go`): remembered until the program exits, keyed by IPv4 address and port, so host name and IP are one pair. Resolve each host at most once per process (bounded, ctx aware); when it cannot be resolved the lower-case host is the key. Log text 090 no longer says "1 hour" (all languages).
4. **One worker, no FXP** (`operations.go`): a job whose worker count is 1 does not try FXP. Logged once per job (new key): FXP is off with one worker, choose 2 or more to use it.
5. **One worker, at most 2 connections per FTP account** (`ftp_source.go`, `operations.go`): while such a job runs, its FTP sources allow at most 2 connections; surplus idle ones are closed at the start; the limit returns to 10 at the end, also after stop, error or panic. A caller above the limit waits, and wakes on release, close, limit raise and ctx cancel. First check that no code path holds one connection while it asks for another in a way that can deadlock at 2, including source and target being the same `FTPFileSource`; report what was checked.
6. **Slow step log** (`ftp_source.go`): connecting, waiting for a free connection, listing or creating a folder that takes longer than `ftpSlowStep = 5s` writes one INFO line with step, host and seconds (new key).

## Tests
Each fails on the old code where it covers a fix.
- Silent pooled connection: next operation succeeds on a fresh connection within the probe limit; cancel during the probe returns quickly.
- Idle connection is redialed without a NOOP; a fresh one is reused.
- Pair memory: failure under the IP is skipped under the host name; no expiry.
- Engine: one worker never sends PORT and logs once; two workers do try FXP.
- Engine: with one worker the fake server never sees more than 2 simultaneous sessions, for two servers and for a copy within one server, and the job finishes; the limit is restored after success and after stop.
- Slow step logged once, fast step not logged.
