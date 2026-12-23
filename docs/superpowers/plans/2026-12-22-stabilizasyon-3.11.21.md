# Stabilizasyon (önerilen sürüm 3.11.21) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Denetimde kanıtlanan veri kaybı, Dropbox, e-posta ve tünel hatalarını testleriyle kapatmak ve test zincirini güvenilir hale getirmek.

**Architecture:** Mevcut paket sınırları korunur; her düzeltme kendi paketinde kalır. Rölenin çakışma kuralları masaüstü motorunun kurallarıyla eşitlenir. Yeni özellik eklenmez.

**Tech Stack:** Go, Wails v2, Vanilla JS, SQLite, GitHub Actions.

**Spec:** `docs/DENETIM_RAPORU_2026-12-22.md` (B1–B19). Kırmızı kanıt testleri paketlerdeki testlere taşındı.

## Orkestrasyon

| Rol | Model | Görev |
|---|---|---|
| Orkestratör / Supervisor | Opus 5.6 (ana oturum) | Görevi dağıtır, sırayı ve kapsamı korur, testleri **kendisi** yeniden çalıştırır |
| Uygulayıcı | Sonnet 5.6 (alt ajan) | Önce kırmızı test, sonra kod, sonra commit |
| Denetmen | Opus 5.6 (her görevde yeni alt ajan) | Diff'i yalnızca görev metni ve raporla karşılaştırır; kod yazmaz |
| Yedek uygulayıcı | Opus 5.6 (alt ajan) | Yükseltme koşulunda görevi devralır |

**Opus'a yükseltme koşulu:** Sonnet iki turda testi geçiremezse, denetmen aynı önemli bulguyu iki kez yazarsa ya da çözüm görevin dosya listesinin dışına taşarsa.
**Görev kapısı:** hedef test yeşil + paketin tüm testleri yeşil + `go vet` temiz + denetmen onayı. Kapı geçilmeden sonraki göreve başlanmaz.
**Sıra:** 0 → 1 → 2 → 3 → 4 → 5 → 6 → 7 → 8 → 9. Görevler tek çalışma ağacında, sırayla yürür.

## Global Constraints

- Derleme, sürüm artırma, Drive senkronu, push ve VPS kurulumu **ayrı kullanıcı onayı** ister (AGENTS.md).
- Dropbox'ta kalıcı silme eklenmez; `delete_v2` korunur.
- Kaynak dosya, içerik eşitliği kanıtlanmadan silinmez.
- Rölede hata olunca yerel aktarıma sessizce düşülmez.
- Kullanıcıya görünen her yeni metin 9 dil dosyasına eklenir.
- Sır, token ve App Key commit edilmez.
- Yeni Go bağımlılığı eklenmez; Görev 8 yalnızca mevcutları yükseltir.

## Review Focus

- FTP kaynağı MD5 vermez: aynı boyut ve tarihte F6 → kaynak kalır, öğe "atlandı" olur (Görev 1).
- Emoji içeren dosya adı (BMP dışı) → iki parçalı `\uD83D\uDE00` kaçışı (Görev 2).
- Son parçanın (`finish`) yanıtı kaybolur → dosya bozulmaz, yükleme tamamlanır (Görev 3).
- `client_modified` olmayan Dropbox kaydı → `server_modified` kullanılır (Görev 4).
- Mail gövdesinde `</body>` yoksa → altbilgi sona eklenir (Görev 5).

---

### Task 0: Çalışma ağacını güvenceye al

**Files:** yalnızca git; içerik değişmez.

- [ ] `git switch -c fix/stabilizasyon-3.11.21`
- [ ] `git status --short --ignored` çıktısında `*.local.env`, `dropbox_accounts.json` ve `tokens/` commit adayı olmamalı.
- [ ] Üç commit: (a) `pkg/relayserver`, `cmd/gdrivetools-relay`; (b) `pkg/shareservice`; (c) kalan 3.11.17–3.11.20 değişiklikleri ve denetim belgeleri.
- [ ] `git diff --cached | grep -iE 'app_key=.+|refresh_token|password='` her commit öncesi elle gözden geçirilir.
- [ ] `git status --short` boş. Push yapılmaz.

### Task 1: Röle Akıllı Atla veri kaybı (B1, B2)

**Files:** Modify `pkg/relayserver/engine.go` (`executeItem`); Test `pkg/relayserver/engine_test.go`

**Interfaces:** Produces `func decideSmartSkip(src, dst *RemoteEntry, expectedSize int64, op string) smartSkipDecision`; değerler `smartSkipVerified`, `smartSkipKeepSource`, `smartSkipRename`.

Karar tablosu, yukarıdan aşağı ilk eşleşen:

| Durum | Karar |
|---|---|
| Boyut farklı | `smartSkipRename` |
| İki MD5 var, eşit | `smartSkipVerified` (move ise kaynağı sil) |
| İki MD5 var, farklı | tarih aynı ve move ise `smartSkipKeepSource`, değilse `smartSkipRename` |
| MD5 eksik | `smartSkipKeepSource` (aktarma yok, kaynak silinmez) |

- [ ] `relayserver_audit_test.go.txt` içindeki `TestAuditSmartSkipMove` ve `TestAuditSmartSkipOverwrite` testlerini `TestEngine_SmartSkip…` adıyla taşı.
- [ ] Tablo testi `TestDecideSmartSkip` ekle: yukarıdaki dört satır ve "FTP: MD5 yok, boyut+tarih aynı, move → keepSource".
- [ ] `go test ./pkg/relayserver -run SmartSkip` → FAIL.
- [ ] Kararı uygula. `KeepSource` öğesi `ItemStatusSkipped` ve "içerik eşitliği doğrulanamadı; kaynak silinmedi" mesajıyla biter.
- [ ] `go test ./pkg/relayserver` → PASS. Commit: `fix(relay): smart skip never deletes or overwrites unverified files`

### Task 2: Dropbox başlık kodlaması (B3)

**Files:** Modify `pkg/dropbox/client.go`; Test `pkg/dropbox/client_test.go`

**Interfaces:** Produces `func headerSafeJSON(v any) (string, error)`

- [ ] Testler: `TestAuditHeaderASCII` taşınır (Türkçe yol; her bayt < 0x7F). `TestHeaderSafeJSON`: `😀` → `\ud83d\ude00`, `0x7F` → `\u007f`, çözülünce özgün yol geri gelir.
- [ ] FAIL gör → `doContent` ve `doDownload` içinde kullan → `go test ./pkg/dropbox` PASS.
- [ ] Commit: `fix(dropbox): escape non-ASCII paths in Dropbox-API-Arg`

### Task 3: Dropbox yükleme dayanıklılığı (B4, B8, B9)

**Files:** Modify `pkg/dropbox/client.go`, `pkg/dropbox/errors.go`; Create `pkg/dropbox/content_hash.go`; Test ilgili `_test.go`

**Interfaces:** Produces `APIError.CorrectOffset *int64`; `func NewContentHasher() hash.Hash` (4 MiB blokların SHA-256'larının SHA-256'sı); `func ContentHashHex(r io.Reader) (string, error)`

- [ ] `TestAuditAppendLostResponse`, `TestAuditPagingStale` taşınır. `TestAuditRetryAfter` 30 sn beklemeyecek şekilde, bekleme süresini döndüren saf bir `retryDelay(attempt int, retryAfter time.Duration) time.Duration` testi olarak yazılır: 300 sn → 300 sn; 0 → 500 ms, 1 sn, 2 sn.
- [ ] `TestUploadFinishLostResponse`: ilk `finish` işlenir ama 503 döner; sonuç hatasız, içerik eksiksiz ve tek kopya.
- [ ] `TestUploadHashMismatch`: `finish` yanıtındaki `content_hash` yerel hash ile uyuşmazsa `Upload` hata döner.
- [ ] `TestContentHash`: boş veri, 4 MiB sınırı ve 4 MiB + 1 bayt, yukarıdaki tanımla hesaplanan değerlerle karşılaştırılır.
- [ ] FAIL gör → uygula. `correct_offset == offset+len(parça)` ise parça alınmış sayılır; parçanın ortasıysa kalan kısım gönderilir; başka değer hatadır. `ListFolder` her sayfada yeni yapı kullanır.
- [ ] `go test ./pkg/dropbox` PASS. Commit: `fix(dropbox): resume upload sessions and verify content hash`

### Task 4: Dropbox tarih ve içerik karşılaştırması (B5, B10)

**Files:** Modify `pkg/ncommander/dropbox_source.go`, `models.go`, `operations.go`; Test `dropbox_source_test.go`

**Interfaces:** Consumes `dropbox.ContentHashHex`. Produces `FileEntry.ContentHash string` (`json:"content_hash,omitempty"`); `func (e *TransferEngine) sameContent(ctx context.Context, srcFs FileSource, srcPath string, tgtFs FileSource, tgtPath string, tgt *FileEntry) (equal, known bool, err error)`

- [ ] `TestAuditDropboxMtime` taşınır; ayrıca `client_modified` yokken `server_modified` kullanıldığı test edilir.
- [ ] `TestSmartSkip_LocalToDropbox`: aynı boyut + farklı tarih + aynı hash → atlanır; farklı hash → numaralı adla yüklenir ve hedef korunur.
- [ ] FAIL gör → uygula. Local↔Dropbox ve Dropbox↔Dropbox `content_hash` ile; Drive ve Local'in mevcut MD5 yolu değişmez; diğer çiftler `known=false`.
- [ ] `go test ./pkg/ncommander -run 'Dropbox|SmartSkip|Diff'` PASS. Commit: `fix(ncommander): use Dropbox client_modified and content_hash`

### Task 5: E-posta (B6, B11)

**Files:** Modify `pkg/shareservice/reporter.go`, `mailer.go`, `mail_brand.go`; Test `mailer_reporter_test.go`

**Interfaces:** Produces `func appendHTMLFooter(body, footer string) string`; `func encodeSubject(s string) string`

- [ ] `mail` kanıt testleri taşınır. Ek: `</body>` içermeyen gövdede altbilgi sonda; `mime.WordDecoder` ile çözülen konu özgün metne eşit; kodlu sözcükler ≤ 75, satırlar ≤ 76 karakter.
- [ ] FAIL gör → uygula. `cloudrelay` uyarıları `AlertOnServiceLifecycle` ayarına bağlanır (yeni ayar ve çeviri gerektirmemesi için plan kararı).
- [ ] `go test ./pkg/shareservice` PASS. Commit: `fix(mail): deliver relay alerts and emit RFC-compliant subjects`

### Task 6: Tünel yedeği (B7)

**Files:** Modify `pkg/ncommander/ncshare_tunnel.go`; Test `ncshare_tailscale_test.go`

- [ ] `TestAuditTunnelLost` taşınır (20/20 adres korunmalı). Ek: hazır Cloudflare adresi, SSH takılıyken 1 sn içinde döner; hiçbir sağlayıcı yanıt vermezse süre sonunda hata döner; `Stop()` sonrası takılı sağlayıcı da durur.
- [ ] FAIL gör → `PriorityFallbackProvider.Start` yedekleri kendisi paralel başlatır, ilk geçerli adreste döner, kalanları iptal edip durdurur. "both" modunun davranışı değişmez.
- [ ] `go test -race ./pkg/ncommander -run 'Tunnel|WebLink'` PASS. Commit: `fix(ncshare): keep first working fallback tunnel`

### Task 7: Röle sertleştirme (B13)

**Files:** Modify `cmd/gdrivetools-relay/main.go`, `pkg/relayserver/http_api.go`; Test ilgili `_test.go`

**Interfaces:** Produces `func validateExposure(cfg relayserver.Config) error`

- [ ] Testler: `0.0.0.0` + kimlik bilgisi yok → hata; `127.0.0.1` + yok → izin; `0.0.0.0` + parola → izin. Supervisor parola sürümü değişince açık `all=1` olay akışı en geç bir ping aralığında kapanır.
- [ ] FAIL gör → uygula. `IdleTimeout` 120 sn. Genel `WriteTimeout` konmaz (SSE'yi keser); JSON gövdesi için 30 sn okuma sınırı `http.ResponseController` ile verilir.
- [ ] TLS'siz ve loopback dışı dinlemede günlüğe uyarı yazılır, çalışma engellenmez.
- [ ] `X-Client-ID` sınırı `README.md` röle bölümüne yazılır: API parolasını paylaşan cihazlar birbirine güvenir.
- [ ] `go test ./pkg/relayserver ./cmd/gdrivetools-relay` PASS. Commit: `fix(relay): refuse unauthenticated public listener`

### Task 8: Test zinciri, CI ve bağımlılıklar (B14–B18)

**Files:** Modify `frontend/src/main.js`, `frontend/src/modules/cloudRelayJobs.js`, `installer_nsi_test.go`, `pkg/ncommander/ncshare_source_test.go`, `go.mod`, `go.sum`, `.github/workflows/ci.yml`, `.github/workflows/release.yml`

- [ ] Import'lara `.js` ekle → `npm run test:regression` `exit 0`.
- [ ] NSIS testi `nsExec::Exec '"$SYSDIR\taskkill.exe" /IM ${PRODUCT_EXECUTABLE}'` metnini bekler. EndpointFallback testi çalışan uç olarak fixture'ın `127.0.0.1` adresini kullanır.
- [ ] Yükselt: Go 1.27.5, `golang.org/x/net` v0.64.0, `otel/trace` v1.47.0, `klauspost/compress` v1.20.2 → `govulncheck ./...` "No vulnerabilities found".
- [ ] CI'ye Ubuntu işi ekle: `go vet`, `go test ./...`, frontend testleri, `govulncheck`. Release'te App Key'ler depo değişkenlerinden `-ldflags` ile gelir; yoksa uyarı basılır.
- [ ] `go test ./...` → **0 başarısız**. Commit: `chore(ci): make full test chain green and patch vulnerabilities`

### Task 9: Son denetim ve teslim

- [ ] Opus denetmen tüm dalı rapora göre inceler; önemli bulgular ilgili göreve döner.
- [ ] `go vet ./...`, `go test ./...`, `npm run test:regression`, `govulncheck ./...` çıktıları kaydedilir.
- [ ] `CHANGELOG.md` `[Unreleased]` ve `PROJECT_STATE.md` güncellenir; "26/26" ifadesi zincirin tamamını anlatacak biçimde düzeltilir.
- [ ] Kanıt testleri klasörü silinir (testler artık paketlerde).
- [ ] Kullanıcıya sorulur: sürüm numarası, full derleme, Drive senkronu, VPS'e röle kurulumu.

**Canlı kabul (kullanıcıyla):** Türkçe adlı küçük ve 100 MB'tan büyük dosyayı Dropbox'a yükle/indir; rölede Akıllı Atla ile F6; Gmail, Outlook ve Yahoo'da SPF/DKIM/DMARC sonucu.

### Sonradan eklenen görevler (kullanıcı onayıyla)

- **Task 7b:** NCommander'da dosyanın kendi üzerine taşınması dosyayı siliyordu; artık atlanır.
- **Task 9b:** Aynı hedef ada dönüşen kaynaklar, "Başarısızları yeniden dene" ve Drive'da aynı adlı dosyalar (hedef ayırma, iş soyu, tek Drive kimliği).
- **Task 10:** `scripts/relay_vps.sh deploy` ön denetim, yedek, geri dönüş; röle `version` / `preflight`.

## Sonraki paketler (bu planın dışında, ayrı plan)

1. **Dropbox hızı (B12):** ölçüm → eşzamanlı oturum (4 MiB katı parçalar, 4 paralel) → `copy_v2`/`move_v2` → iki fazlı ilerlemede gerçek hız.
2. **Drive artifact senkronu:** `gdrive` CLI yerine `rclone`.
3. **Röleye Dropbox:** yalnızca 1. paketin ölçümü gerekli gösterirse.
