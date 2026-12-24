# NCShare kick and stop: implementation plan

**Goal:** Kicking a guest or stopping a share ends every transfer that is running, not only the last one started.

**Found in 3.12.3 (proven with loopback tests):** `NCShareSession.CancelFunc` holds one transfer. A second transfer overwrites it, and whichever ends first sets it to nil, so a kick misses the others. `StopShare` and `StopAllShares` cancel nothing: a 64 MB download ran to its end after both. Web link downloads and ZIPs have no cancel at all. A kicked guest gets in again with a new client ID, since link and PIN stay valid.

## Global constraints
- Host side only: no protocol change, older guests keep working. Relay, FTP and Drive code untouched. No new dependency.
- New UI texts in all 9 `lang/*.json` (identical key sets). Never log tokens, PINs or links.
- Kicking one guest never disturbs another guest's transfers. No IP blocking.
- An aborted upload never appears under its final name and leaves no `.nc_upload_*` file; an existing target keeps its content.
- Expiry and settings changes behave as before: a running transfer is not cut by them.

## Changes
1. **Transfer registry** (`ncshare_server.go`, `ncshare_models.go`): each share instance keeps all running transfers (session ID, path, cancel). It replaces `CancelFunc`. Registering is refused, under the same lock, when the session is revoked or the share is stopped, so a request that passed the earlier checks cannot slip through; the guest then gets the existing "session revoked" reply. `ActiveTransfer` shows a transfer that is still running, and is empty only when none is.
2. **Kick** cancels all transfers of that session.
3. **Stop** (`StopShare`, `StopAllShares`) cancels all transfers of the share, web link file and ZIP downloads included. Program exit keeps its present drain behaviour.
4. **Stalled peers:** a cancel must also end a transfer blocked in a network read or write (client stopped sending or receiving), for example with `http.ResponseController` deadlines, without affecting other requests. Works over HTTP/1.1 with TLS.
5. **Upload commit:** after the last byte, a cancelled transfer is not renamed into place.
6. **Kick dialog** (`ncshareDialog.js`): the confirm text also says that a guest who knows the link can connect again; to block for good, change the PIN, or stop the share and give out a new link.
7. **`test/ncshare_e2e`** (build tag `e2e_ncshare`): make it compile and pass again without weakening assertions. Run only what stays on loopback; report tests that need the internet or a router instead of running them.

## Tests
Kept in the package, each failing on the old code where it covers a fix: kick with two downloads; kick after a small download finished during a large one; kick with parallel uploads (no final file, no temporary file, old target kept); another guest unaffected; stop share with a direct download, a web link file and a ZIP; stop all shares; kick and stop with a peer that stopped reading or sending; register after kick refused; ActiveTransfer with two transfers. Race detector clean.
