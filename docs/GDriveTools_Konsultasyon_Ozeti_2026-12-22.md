# GDrive Araçları — Konsültasyon Özeti

- **Tarih:** 22.12.2026
- **Kapsam:** Son çalışma (v3.11.20), Dropbox entegrasyonu, Cloud Relay sunucusu ve mevcut build/test durumu
- **Amaç:** Başka bir AI ile teknik konsültasyon için kısa, kendi kendine yeterli özet

---

## 0. Kısa durum

- **Masaüstü uygulaması:** v3.11.20. Sonraki derleme kuralı: **v3.11.21**.
- **Dropbox entegrasyonu:** v3.11.17’de eklendi; v3.11.19’da sağlayıcı etiketleri düzeltildi.
- **Cloud Relay sunucusu (`gdrivetools-relay`):** VPS’te **v3.11.17** sürümünde. 3.11.20 için yeniden deploy edilmedi.
- **Build:** 3.11.20 full dağıtım başarılı. Drive artifact senkronizasyonu `gdrive` CLI olmadığı için yapılamadı.
- **Git durumu:** HEAD `f1a8f76`; 3.11.17, 3.11.19 ve 3.11.20 değişiklikleri commit edilmedi. Mevcut çalışma ağacı korunmalı.

---

## 1. Son çalışma: Kurumsal e-posta kimliği (v3.11.20)

### Yapılanlar

- Paylaşım Servisi’nin test, rapor ve uyarı mailleri **`GDrive Araçları Rapor Servis Hizmeti`** kimliğine taşındı.
- Kaldırılan eski kimlik: `Yeni Ufuklar Bilgisayar Bilişim Teknolojileri`.
- Eklenen başlıklar:
  - `Message-ID` (`<hex@domain>`)
  - `Organization`
  - `Reply-To`
  - `X-Mailer`
  - `Auto-Submitted: auto-generated`
- Düz metin ve HTML gövdelere kurumsal altbilgi eklendi.
- Test mailindeki “Test” ifadesi kaldırıldı.
- Konu başlıkları standartlaştırıldı:
  - `[GDrive Araçları Rapor Servis Hizmeti] Sistem Raporu — GG.AA.YYYY`
  - `[GDrive Araçları Rapor Servis Hizmeti] SMTP Bağlantı Doğrulaması`
  - `[GDrive Araçları Rapor Servis Hizmeti] Güvenlik Bildirimi — ...`
  - Örnek: `[GDrive Araçları Rapor Servis Hizmeti] Paylaşım Servisi Başlatıldı`

### Teslimat durumu

- Uygulama mailleri SMTP sunucusu tarafından kabul ediliyor. cPanel “Teslimatı İzle” kayıtlarında **“Kabul Edilen”** ve `send_via_mailchannels / mailchannels_smtp / pmg.guzel.net.tr` yönlendirmesi görülüyor.
- Webmail’den Gmail’e gönderim çalışıyor; sorun uygulama maillerinin teslimindeydi.
- Hosting daha önce benzer mesajları reklam/toplu mail sanıp düşürmüştü; MailChannels/PMG logları ve `service@yeniufuklar.net` için allowlist talebi gerekiyordu.
- Son doğrulama: 22.12.2026 17:39’da gönderilen “Paylaşım Servisi Başlatıldı” bildirimi Gmail **Gelen Kutusu**’na ulaştı. Gönderen `GDrive Araçları Rapor Servis Hizmeti <service@yeniufuklar.net>` görünüyor.
- Bu, yalnızca bu alıcı için doğrulama. Farklı alıcılar, farklı sağlayıcılar ve allowlistin kalıcı olup olmadığı henüz kapsamlı doğrulanmadı.

### Kod ve dosyalar

- `pkg/shareservice/mail_brand.go`
- `pkg/shareservice/mailer.go`
- `pkg/shareservice/reporter.go`
- `pkg/shareservice/daemon.go`
- `pkg/shareservice/watchdog.go`
- `pkg/shareservice/relay_sync.go`
- `pkg/shareservice/mailer_reporter_test.go`
- `CHANGELOG.md`
- `PROJECT_STATE.md`

---

## 2. Dropbox entegrasyonu (v3.11.17; UI etiketleri v3.11.19)

### Yapılanlar

- **İki erişim modu:** Full Dropbox ve App Folder; her mod için ayrı Dropbox uygulaması ve App Key.
- **OAuth 2.0 PKCE**, yenileme token’ı, `0600` token dosyaları, `dropbox_accounts.json` ile çoklu hesap yönetimi.
- Aynı e-postanın Full Dropbox ve App Folder hesapları ayrı hesaplar olarak tutuluyor.
- Dropbox API istemcisi: sayfalı listeleme, indirme, tek/oturumlu yükleme, `get_metadata`, klasör oluşturma, taşıma, `delete_v2`, kota, hesap bilgisi, 429/5xx yeniden deneme.
- NCommander’da `dropbox:<hesap-id>` kaynak türü:
  - Listeleme, indirme, yükleme, klasör oluşturma, kopyalama, taşıma, silme.
  - Arama, karşılaştırma ve kuyruk işlemleri.
  - Dropbox silme işlemi `delete_v2` ile yapılıyor; kalıcı silme yok.
- Ayarlar → Bulut Hesapları bölümü sağlayıcı gruplarına ayrıldı; Dropbox hesap kartları, kota çubuğu, ekleme/kaldırma akışı.
- 9 dilde yeni anahtarlar; NCommander kaynak seçici, karşılaştırma kaynak listesi ve kaynak imzası Dropbox hesaplarını içeriyor.
- 3.11.19’da Google Drive/Dropbox sağlayıcı rozetleri, tam ad + hesap etiketleri ve sağlayıcıya özel ikonlar eklendi.

### Kapsam dışı

- Dropbox kalıcı silme ve paylaşım linkleri.
- **Bulut Röle adaptörü:** Dropbox bulut röle sunucusunda desteklenmiyor.
- Dropbox için sunucu taraflı doğrudan Google Drive → Dropbox aktarımı yok.

### Performans bulguları

- Google Drive ↔ Dropbox aktarımı röleyle değil, istemci üzerinden yapılıyor:
  - Uzak kaynaktan geçici yerel dosyaya indirme.
  - Ardından Dropbox’a yükleme.
- Dropbox yükleme oturumu şu an 8 MB parçalarla sıralı ilerliyor; büyük tek dosya için paralel parça yükleme yok.
- 6 worker yalnızca farklı dosyaları paralelleştiriyor; tek büyük dosyayı bölmüyor.
- Uzak-uzak aktarımda ilerleme/hız gösterimi iki faz nedeniyle yarıya düşürülüyor; kullanıcının gördüğü hız gerçek toplam hızın yaklaşık yarısı olabilir.
- Gözlenen senaryoda 1 Gbps bağlantıya rağmen UI hızı ~1,16–2,5 MB/s (gerçek aktarım yaklaşık iki katı) seviyesindeydi.

### Kod ve dosyalar

- `pkg/dropbox/`
- `pkg/ncommander/dropbox_source.go`
- `pkg/ncommander/dropbox_source_test.go`
- `frontend/src/modules/sourceIdentity.js`
- `frontend/src/modules/tabNCommander.js`
- `frontend/src/modules/settings.js`

App Key’ler `scripts/dropbox_app_keys.local.env` üzerinden build sırasında `-ldflags -X` ile binary’lere gömülüyor; dosya git’e girmiyor. Yeni hesap eklemek yeniden derleme gerektirmiyor.

---

## 3. Cloud Relay Sunucusu (`gdrivetools-relay`, v3.11.17)

### Mimari

- Google Cloud VPS üzerinde çalışan Go tabanlı **Bulut Röle Sunucusu**.
- **SQLite WAL** job kuyruğu (`relay_queue.db`).
- Loopback `rclone rcd` sağlayıcısı.
- AES-256-GCM iş bazlı şifreli kimlik zarfı; tamamlanınca imha / 7 gün TTL.
- Round-robin, `global_max_concurrent`, `max_per_host`.
- `server_scan` / manifest, F6 boyut + MD5 doğrulamalı silme.
- Google Drive hesap bazlı `PAUSED_QUOTA` davranışı.
- systemd servis, TLS/CA, loopback rclone portu ve kurulum scripti.

### Yetki ve güvenlik

- Admin / Supervisor yetki ayrımı.
- Argon2id parola hash’i.
- 5 hatalı denemede 15 dakika IP ban (`429`).
- `password_version` destekli HMAC-SHA256 token; parola değişince diğer oturumlar düşüyor.
- Admin doğrulama kapısı; supervisor token’ları ve tüm cihaz işlerini yönetme.
- 3.11.16’da password reset / admin verification gate düzeltmeleri; 3.11.17’de pause/resume/retry sırasında `sql.RawBytes` tarama düzeltmesi yapıldı.

### Desteklenen aktarımlar

- **FTP/FTPS/SFTP ↔ Google Drive** (çift yönlü) sunucu tarafı hızlı yol.
- **Dropbox desteklenmiyor.**
- Local, NCShare, scoped paylaşım linkleri ve aynı/çapraz Google Drive hesapları bu röle kapsamı dışında.
- Desteklenmeyen çiftlerde sessizce yerel aktarıma düşülmüyor; kullanıcıya uygun şekilde bildiriliyor.

### Kod ve dosyalar

- `cmd/gdrivetools-relay/main.go`
- `pkg/relayserver/`
- `pkg/ncommander/cloud_relay_bridge.go`
- `pkg/cloudrelay/`

### Dağıtım durumu

- VPS’te röle sunucusu **3.11.17** sürümünde.
- 3.11.20 masaüstü derlemesi yapıldı; röle sunucusuna yeni sürüm deploy edilmedi.
- 3.11.20 dağıtımında Drive artifact senkronizasyonu yine yapılamadı (`gdrive` CLI yok).

---

## 4. Test ve derleme durumu

- `go test ./pkg/shareservice`: geçti.
- `go test ./pkg/dropbox/...`: geçti.
- Frontend regresyon testleri: **26/26** geçti.
- Bilinen ilgisiz başarısızlıklar: `pkg/ncommander` ağ/tünel testleri ve NSIS upgrade testi bu ortamda başarısız.
- **3.11.20 full dağıtım** başarılı: Linux binary/DEB/AppImage; Windows EXE/service/NSIS setup/portable ZIP.
- **Git:** HEAD `f1a8f76`; 3.11.17/3.11.19/3.11.20 değişiklikleri uncommitted.
- **Sürüm kuralı:** Sonraki derleme **3.11.21**.

---

## 5. Konsültasyonda odaklanılacak sorular

1. **E-posta teslimatı:** Tek alıcıda Gmail Gelen Kutusu’na düşmesi kalıcı çözüm için yeterli mi? SPF/DKIM/DMARC, MailChannels/PMG allowlist’i, farklı alıcı sağlayıcıları ve gönderim hızı nasıl doğrulanmalı?
2. **Dropbox performansı:** Tek büyük dosya için 8 MB sıralı parça yükleme yeterli mi, yoksa paralel parça yükleme / streaming pipeline mı gerekli? Gerçek Dropbox API limitleri ve hız bottleneck’i nasıl ölçülmeli?
3. **Dropbox ve Cloud Relay:** Dropbox için röle adaptörü eklenmeli mi? Bu, Google Drive → Dropbox aktarımlarında sunucu taraflı hız kazandırır mı, maliyet/karmaşıklık değer mi?
4. **Cloud Relay güvenlik/mimari:** Admin/supervisor modeli, kimlik zarfı, rclone loopback yapısı, TLS, hata durumunda yerel düşüş yasağı ve kota duraklatma davranışı için ek risk var mı?
5. **Süreç:** Büyük ve çok sürümlü uncommitted değişiklikler commit/branch stratejisi açısından nasıl yönetilmeli? 3.11.20 build artifact’ları Drive’a nasıl senkronize edilmeli?

---

## 6. Operasyon notu

- Bilgisayar açılışında başlatma için **“Sistem açılışta otomatik başlat”** kutusu işaretli olmalı.
- Çökmeye karşı otomatik yeniden başlatma kutusu yalnızca çökme kurtarmasını yönetir; bilgisayar açılışında başlatmaz.
