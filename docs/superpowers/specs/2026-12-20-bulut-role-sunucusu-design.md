# GDriveTools Bulut Röle Sunucusu (`gdrivetools-relay`) Tasarım Dokümanı

**Tarih:** 2026-12-20  
**Durum:** Onaylandı — Faz 1 Uygulamada  
**İlgili Paketler:** `pkg/relayserver`, `cmd/gdrivetools-relay` (Faz 1); `pkg/cloudrelay`, `pkg/shareservice`, `pkg/ncommander`, `frontend` (Faz 2); `scripts/install_relay_server.sh` (Faz 3)

---

## 1. Amaç ve Mimari Genel Bakış

Kullanıcının FTP/FTPS/SFTP ⇄ Google Drive aktarım talimatını verip masaüstü uygulamasını ve hatta bilgisayarını kapatabilmesi için Linux VPS/VM üzerinde 7/24 çalışan, bağımsız bir Go orkestratörü (`gdrivetools-relay`) oluşturulur.

```
[GDriveTools / gdrivetools-service (PC-1)] ──┐
[GDriveTools / gdrivetools-service (PC-2)] ──┼─ HTTPS/TLS + Auth + X-Client-ID ─► [gdrivetools-relay]
[Supervisor GDriveTools (PC-3)]            ──┘                                        ├── SQLite (relay_queue.db, WAL)
                                                                                      ├── AES-256-GCM zarf + Argon2id
                                                                                      ├── Fair Worker Pool (global + per-host)
                                                                                      └── 127.0.0.1 loopback ─► [rclone rcd]
```

- `rclone rcd` dış ağa kapalı, yalnızca `127.0.0.1` üzerinden çalışır.
- Tüm istemciler tek merkezi `gdrivetools-relay` API'siyle konuşur; bu sayede çoklu bilgisayar kullanımında sunucu aşırı yüklenmez ve tüm işler tek otorite (`relay_queue.db`) üzerinden takip edilir.

## 2. Sağlayıcı Uyumluluğu

- Mevcut `rclone_daemon` (*Rclone RC — Doğrudan*) sağlayıcısı hiç bozulmadan korunur.
- Yanına yeni **`relay_server`** (*GDriveTools Bulut Röle Sunucusu — 7/24 Kuyruk*) sağlayıcısı eklenir.

## 3. Çoklu İstemci ve Supervisor Yetki Modeli

- Her istemci her `/api/v1/*` isteğinde `X-Client-ID` (zorunlu) ve `X-Client-Name` (opsiyonel) başlıklarını gönderir. Sunucu cihazları `relay_clients` tablosunda kaydeder.
- **Normal cihaz:** Yalnızca kendi `client_id` değerine ait işleri listeleyebilir, inceleyebilir, duraklatabilir, devam ettirebilir, iptal edebilir, yeniden deneyebilir, önceliğini değiştirebilir ve silebilir. Başka cihazların işlerine erişim `403 Forbidden` ile reddedilir.
- **Supervisor:**
  - Sunucuda parola yalnızca tek yönlü **Argon2id** hash (`m=65536,t=1,p=4`, 16 byte rastgele salt) olarak `relay_meta` tablosunda saklanır.
  - `POST /api/v1/supervisor/auth`: Parolayı doğrular. IP başına 5 ardışık başarısız denemede 15 dakika ban (`429 Too Many Requests` + `Retry-After`) uygulanır. Başarılı girişte `masterKey` ile HMAC-SHA256 imzalı `SupervisorToken` (`v1.<payload>.<mac>`, `password_version` içerir) döner.
  - `POST /api/v1/supervisor/password`: Geçerli `X-Supervisor-Token` veya `current_password` ile parolayı değiştirir; `password_version` artırılır. Böylece diğer makinelerdeki eski Supervisor token'ları anında `401 supervisor_token_invalid` ile düşer; değiştiren cihaza yeni token döner.
  - Supervisor tüm cihazların işlerini görür (`?all=1` veya `?client_id=...`), yönetir, iptal eder ve siler; `/api/v1/clients` listesini görebilir.
  - Faz 2'de masaüstü uygulaması, alınan `SupervisorToken` değerini yerel `config.json` içinde AES-256-GCM şifreli olarak hatırlar.

## 4. Boğulma Koruması, Büyük Klasörler ve Adil Zamanlama

- **Sabit RAM:** Tüm kuyruk SQLite (`relay_queue.db`, WAL, `SetMaxOpenConns(1)`) üzerinde tutulur; 100.000+ dosya RAM'i büyütmez.
- **Eşzamanlılık Limitleri:**
  - `global_max_concurrent` (varsayılan `2`, aralık `1..32`): Tüm makinelerin toplam aktif transfer tavanı.
  - `max_per_host` (varsayılan `2`, aralık `1..16`): Aynı hedef/kaynak FTP/SFTP sunucusuna eşzamanlı bağlantı tavanı.
- **Round-Robin Adil Zamanlama:** İşçi havuzu her seçimde `lastClientID`'den sonraki aktif `client_id`'den başlayarak `max_per_host` limitini aşmayan, `PAUSED`/`PAUSED_QUOTA` olmayan, en yüksek öncelikli ilk `PENDING` öğeyi atomik olarak `RUNNING` yapar.
- **Idempotency:** `(client_id, idempotency_key)` benzersiz kısmi indeksi sayesinde ağ kopmasında tekrar gönderilen istek çift iş yaratmaz (`200 OK` ile mevcut iş döner).
- **Teslim Kipleri:**
  - `server_scan`: Normal F5/F6 için istemci yalnızca kök yolları gönderip anında `202 Accepted` alır. Sunucu `ListRecursive` ile akış halinde 200'erli batch'lerle `relay_items` tablosuna yazar.
  - `manifest`: Fark (F9) / Arama (Alt+F7) gibi özel seçili listelerde istemci `ManifestItems` ilk batch'ini gönderir, gerekirse `POST /api/v1/jobs/{id}/items` ile 1000'erli ek paketler yükler ve `complete: true` ile işi `PENDING` yapar.

## 5. Güvenlik: Şifreli Kimlik Zarfı ve Otomatik İmha

- Her işin `CredentialEnvelope` (`Src`, `Dst`, `DriveAccountKey`, `HostKey`) verisi `RELAY_MASTER_KEY` (32 byte hex veya `DataDir/.relay_master_key`, `0600`) ile **AES-256-GCM** şifrelenip `cred_envelope_enc` sütununda saklanır (sunucu yeniden başlasa da iş devam eder).
- **API yanıtlarında, loglarda ve event payload'larında** kimlik zarfı, OAuth token, FTP parolası veya Supervisor parolası **asla** yer almaz. Yalnızca `has_credentials` ve `credentials_expired` alanları döner.
- İş terminal duruma (`COMPLETED`, `CANCELLED`, `FAILED`) geçtiğinde `cred_envelope_enc` ve `cred_expires_at` aynı transaction içinde **anında `NULL` yapılır** (Not: retry beklentisi olan `FAILED` ve `PAUSED_QUOTA` işlerinde **7 gün TTL** uygulanır; `COMPLETED`, `CANCELLED` ve `DELETE` işlemlerinde anında imha edilir).
- Periyodik süpürücü süresi dolan `cred_expires_at <= now` zarflarını temizler ve `cred_expired = 1` işaretler.

## 6. F6 Taşıma, Çakışma Politikaları ve Kota

- **Çakışma Politikaları** (kopyalama öncesi `Stat` kontrolüyle):
  - `skip`: Hedef varsa `SKIPPED`.
  - `smart_skip`: Boyut eşit ve (modTime farkı ≤ 2 sn VEYA her iki tarafta MD5 mevcut ve eşit) ise `SKIPPED` (F6 ise kaynak güvenle silinir); boyut eşit ama MD5 farklıysa otomatik `dosya (1).ext` yeniden adlandırma; aksi halde üzerine yazma.
  - `rename`: Çakışmayan `dosya (1).ext`, `dosya (2).ext`... adı üretme.
  - `overwrite`: Doğrudan üzerine yazma.
- **F6 Doğrulamalı Silme (`op_type == "move"`):**
  - Kopya tamamlandıktan sonra hedef `Stat` ile kontrol edilir: hedef var olmalı, boyutu uyuşmalı (`expectedSize` varsa eşit) ve her iki tarafta MD5 varsa eşit olmalıdır.
  - Doğrulama başarılıysa `DeleteFile(src)` çağrılır. Doğrulama başarısızsa kaynak **kesinlikle silinmez** ve öğe `FAILED` olur.
  - İş bitiminde `failed_items == 0 && skipped_items == 0` ise tüm çocukları başarıyla taşınmış kaynak klasörler en derinden yukarıya `RemoveEmptyDir` ile temizlenir. Hata veya atlama içeren klasörlere dokunulmaz.
- **Google Drive Kota İzolasyonu:** `userRateLimitExceeded`, `dailyLimitExceeded`, `storageQuotaExceeded`, `quotaExceeded` hatalarında öğe `PENDING` durumuna geri alınır ve **yalnızca aynı `drive_account_key`** üzerindeki aktif iş `PAUSED_QUOTA` olur (`storageQuotaExceeded` için `resume_after = NULL`, günlük kota için `now + 24h`). Başka Drive hesaplarının işleri etkilenmez.

## 7. API ve Senkronizasyon Sözleşmesi (Faz 1 ↔ Faz 2)

- `GET /health` (açık)
- `POST /api/v1/supervisor/auth`, `GET /api/v1/supervisor/status`, `POST /api/v1/supervisor/password`
- `GET /api/v1/clients` (yalnızca Supervisor)
- `POST /api/v1/jobs`, `POST /api/v1/jobs/{id}/items`, `GET /api/v1/jobs`, `GET /api/v1/jobs/{id}`
- `POST /api/v1/jobs/{id}/pause`, `/resume`, `/cancel`, `/retry`
- `PATCH /api/v1/jobs/{id}/priority`, `DELETE /api/v1/jobs/{id}`
- `GET /api/v1/events?since_seq=N&limit=500&all=1` (cursor delta sync)
- `GET /api/v1/events/stream?since_seq=N&all=1` (SSE, 15s `: ping`)

## 8. Faz 2 ve Faz 3 Özeti

- **Faz 2:** `pkg/cloudrelay/relay_server_provider.go` (SSE + `since_seq` delta sync + offline outbox), `pkg/shareservice/` çift modlu bulut köprüsü (servis çalışıyorsa servis yürütür ve IPC ile masaüstüne yayar, yoksa masaüstü doğrudan bağlanır + SMTP özet/hata bildirimi), `pkg/ncommander/queue_db.go` uzlaştırma kolonları, Ayarlar'da `relay_server` + cihaz adı + Supervisor giriş/parola değiştirme/çıkış UI, kuyrukta cihaz filtresi + 9 dil.
- **Faz 3:** `scripts/install_relay_server.sh` (`systemd`: `gdrivetools-rclone.service` + `gdrivetools-relay.service`, `RELAY_MASTER_KEY`, TLS/CA veya reverse proxy şablonu, başlangıç Supervisor parolası), derleme betikleri entegrasyonu, canlı VPS testi ve sürümleme.
