# GDrive Araçları (GdriveNCStyle) - Proje Durumu ve Hafıza Özeti

> **Bu dosya, projenin başka bir bilgisayara veya yeni bir AI oturumuna taşınması durumunda yapay zeka asistanının tüm geçmişi, yapılanları ve sonraki adımları eksiksiz hatırlaması için hazırlanmıştır.**

---

## 📌 Proje Genel Bilgisi
- **Proje Adı:** GDrive Araçları (gdrive_mirror_wails)
- **Güncel Sürüm:** **v3.12.5**
- **Sürümleme Kuralı:** SemVer (`MAJOR.MINOR.PATCH`). Hedef sürüm numarası her derleme ve sürüm artırımından önce proje sahibine sorulur (AGENTS.md); derleme, Drive senkronu ve push için ayrıca açık onay gerekir. (Eski `2.0.XX` yazımı v2.4.0 öncesine aittir.)
- **Çalışma Alanı:** Repo kök dizini (`GdriveNCStyle/`)
- **Hedef Platformlar:** Linux (`linux/amd64`) ve Windows (`windows/amd64`)
- **Mimari:** Go 1.27.5 (Backend, `go.mod`) + Wails v2 (IPC & Native Window) + Vanilla JS / HTML5 / CSS3 (Frontend Vite) + Google Drive API v3 + Gmail API v1.
- **Hedef Platformlar:** **Linux Mint (Cinnamon/XFCE/MATE, Ubuntu Noble)** + **Windows (10/11)** + **Android (Tablet/Telefon)** [Tam Hibrit].

---

## ✅ Bu Oturumda Tamamlanan Tüm İşlemler

### 67. NCShare gömülü Tailscale & 3.12.5
- **Kapsam:** Gömülü Tailscale'i aynı anda tek süreç çalıştırır (`tsnet-state.lock`); servis çalışırken Ayarlar'daki Tailscale işlemleri IPC üzerinden yürür; Tailscale misafirleri kendi IP'leriyle görünür ve sahte adres başlıkları yok sayılır. Plan: `docs/superpowers/plans/2026-12-25-ncshare-tailscale-kimlik.md`.
- **Not:** Uygulama ve servis birlikte güncellenmelidir. Röle kodu değişmedi; 3.12.1 röle yeterlidir. Gerçek Tailscale ve Windows servisiyle deneme yapılmadı.

### 66. NCShare atma ve durdurma & 3.12.4
- **Kapsam:** Misafiri atmak ve paylaşımı durdurmak süren tüm aktarımları keser (web bağlantısı, ZIP ve düzenleyici kaydı dahil); yarım yükleme asıl adıyla kaydedilmez; `test/ncshare_e2e` Go paketi onarıldı. Plan: `docs/superpowers/plans/2026-12-24-ncshare-atma.md`.
- **Not:** Röle kodu değişmedi; 3.12.1 röle yeterlidir. Kökteki `e2e_ncshare_app_test.go` derlenmiyor ve `frontend_e2e.mjs` kısmen kalıyor (CI dışında).

### 65. FTP beklemeleri, bağlantı sınırı & 3.12.3
- **Kapsam:** Boştaki FTP bağlantısının süreli yoklanması; FXP başlangıcı 10 sn ve olmayan çiftin program kapanana kadar hatırlanması; tek iş parçacığında FXP kapalı ve FTP hesabı başına en çok 2 bağlantı; yavaş adımların günlüğe yazılması. Plan: `docs/superpowers/plans/2026-12-24-ftp-bekleme.md`.
- **Not:** Röle kodu değişmedi; 3.12.1 röle yeterlidir. Gerçek FTP sunucularıyla deneme yapılmadı.

### 64. FTP IPv4 geçişi, FXP düzeltmeleri & 3.12.2
- **Kapsam:** IPv6 veri bağlantısı çalışmayan FTP sunucusunda IPv4'e geçiş; FXP kilitlenmesi, durdurma, ilerleme ve `.part` ile güvenli yazma; Windows'ta aktarım sürerken kapanma. Planlar: `docs/superpowers/plans/2026-12-24-ftp-ipv4-gecisi.md`, `docs/superpowers/plans/2026-12-24-fxp-durdurma-ve-kapanis.md`.
- **Not:** Röle kodu değişmedi; 3.12.1 röle yeterlidir. Gerçek FTP sunucularıyla deneme yapılmadı.

### 63. Rölede içerik kanıtı & 3.12.1
- **Kapsam:** F6 + Akıllı Atla, MD5 bildirmeyen tarafta (FTP/SFTP) MD5'i rölede `operations/hashsumfile` ile hesaplar; eşitlik kanıtlanırsa kaynak silinir. Silmeden önce kaynak ve hedef yeniden okunur. Klasörler dosya sayısına katılmaz. Eksik Dropbox App Key için açık mesaj ve kurulum düğmesi.
- **Not:** Röle sunucusu da 3.12.1 olmalıdır.

### 62. Dropbox App Key içe aktarma & 3.12.0
- **Kapsam:** Kurulum rehberinde Dropbox sekmesi (anahtar girme, içe/dışa aktarma), `dropbox_app_keys.json`, hesap başına App Key; paketlere anahtar gömülmez (`GDT_EMBED_DROPBOX_KEYS=1` hariç). Plan: `docs/superpowers/plans/2026-12-23-dropbox-anahtar-ice-aktarma.md`.
- **Testler:** Go ve frontend testleri geçti; gerçek Dropbox hesabıyla deneme yapılmadı.

### 61. Windows düzeltmeleri & 3.11.22
- **Kapsam:** Go testlerinin Windows'ta ilk tam çalıştırılmasında çıkan hatalar: eşsiz iş/hesap/geçici dosya kimlikleri (`fsutil.UniqueNano`), açık dosyanın üzerine kayıtta sınırlı yeniden deneme, korunan Dropbox klasörleri, NCShare sabit port denetimi.
- **Testler:** GitHub Actions kontrollerinin dördü de geçti (PR 2). Gerçek Dropbox, SMTP ve tünel denemesi yapılmadı.

### 60. Stabilizasyon & 3.11.21
- **Kapsam:** Konsültasyon özetine göre denetim (`docs/DENETIM_RAPORU_2026-12-22.md`, B1–B19) ve plan (`docs/superpowers/plans/2026-12-22-stabilizasyon-3.11.21.md`). B12 sonraya bırakıldı; B19 (GitHub Actions'ın gerçekte çalışması) push ile sınanır.
- **Dosya kaybı düzeltmeleri:** Rölede hedef kaydı kopyadan önce kalıcı yazılır (`relay_writes`, ek tablo; `synchronous=FULL`), kaynak yalnızca kanıtlanan kopyadan sonra silinir (`pkg/relayserver/reserve.go`, `pkg/cloudrelay/transfer_proof.go`, `job_end.go`). NCommander'da hedefler iş soyu boyunca ayrılır (`target_reservation.go`, `queue_items` içinde `CLAIMED` satırları) ve Drive kaynakları tek kimlikle okunur, doğrulanır, silinir (`drive_identity.go`).
- **Diğer:** Dropbox başlık/oturum/karşılaştırma düzeltmeleri, e-posta ve röle uyarıları, tünel yedeği, dışa açık rölede kimlik bilgisi zorunluluğu, Go 1.27.5 ve bağımlılıklar, CI'da tüm Go ve frontend testleri + `govulncheck`.
- **VPS:** `scripts/relay_vps.sh deploy` ön denetim, yedek ve otomatik geri dönüş yapar; `rollback` vardır. Röle sürümü (`RelayServerVersion`) artık masaüstüyle birlikte artar; `bump_version` betikleri de günceller.
- **Canlı denenmeyenler:** Gerçek Dropbox hesabı, SMTP ve farklı posta sağlayıcıları, gerçek tüneller, Windows ve macOS'ta çalışma. rclone 1.76.1 yalnızca yerel FTP/SFTP sunucularıyla denendi.
- **Sonraki işler:** Drive'da aynı adlı klasörlerin aktarılması; röle sunucusu işlerinde aynı adlı Drive dosyası denetimi; `pkg/sftp` v1.13.13 ve `grpc` v1.83.2; Dockerfile'daki golang:1.22; yeni masaüstü eski röleyle konuşunca uyarı; uzun Dropbox beklemelerinde günlük satırı.

### 59. Kurumsal E-Posta Kimliği & 3.11.20 Derlemesi
- **Marka:** E-posta konusu, `From` görünen adı, `Organization`, `Reply-To`, `X-Mailer` ve altbilgi için **`GDrive Araçları Rapor Servis Hizmeti`** kullanılıyor; mail kimliğinden `Yeni Ufuklar Bilgisayar Bilişim Teknolojileri` kaldırıldı.
- **Teknik başlıklar:** Her mesaja tekil `Message-ID` (`<hex@domain>`), `Organization`, `Reply-To`, `X-Mailer` ve `Auto-Submitted: auto-generated` eklendi. Düz metin ve HTML gövdelere kurumsal altbilgi eklendi.
- **Konu başlıkları:** Rapor `[GDrive Araçları Rapor Servis Hizmeti] Sistem Raporu — GG.AA.YYYY`; SMTP doğrulama `[...] SMTP Bağlantı Doğrulaması`; güvenlik, servis, paylaşım, tünel ve bulut uyarıları aynı marka altında standartlaştırıldı. Test mailindeki "Test" ifadesi kaldırıldı.
- **Testler:** `go test ./pkg/shareservice` ve frontend regresyon suite'i 26/26 geçti (yalnızca `test_phase3_regression.mjs`; diğer frontend test dosyaları o sırada zincirde değildi, 3.11.21'de hepsi eklendi). `go test ./...` içindeki `pkg/ncommander` ağ/tünel testleri ve NSIS upgrade testi bu ortamda ayrıca başarısız (bu değişikliklerle ilgisiz).
- **Derleme:** Full dağıtım **3.11.20** başarılı: Linux binary/deb/AppImage; Windows exe/service/NSIS setup/portable ZIP. Build artifact Drive senkronizasyonu ortamda `gdrive` CLI bulunmadığı için yapılamadı.
- **Teslimat doğrulaması:** 22.12.2026 17:39'da gönderilen `[GDrive Araçları Rapor Servis Hizmeti] Paylaşım Servisi Başlatıldı` bildirimi Gmail Gelen Kutusu'na ulaştı (`GDrive Araçları Rapor Servis Hizmeti <service@yeniufuklar.net>`). Bu, mailin MailChannels/PMG filtresini bu alıcı için geçtiğini doğruluyor.
- **Sürüm politikası:** Bu derleme **3.11.20**; sonraki derleme **3.11.21**.

### 58. NCommander Sağlayıcı Etiketleri & 3.11.19 Derlemesi
- Google Drive ve Dropbox için sağlayıcı rozeti + tam sağlayıcı adı + hesap yaklaşımı uygulandı. `sourceIdentity.js` sağlayıcı ikonlarını (Simple Icons CC0), adları ve etiket formatını merkezîleştirdi; panel başlığı, kaynak menüsü, breadcrumb, iş/kuyruk, karşılaştırma/favori etiketleri ve hesap kartları güncellendi.
- 9 dilde sağlayıcı grubu/kaynak adlarındaki ortak bulut emojisi kaldırıldı; `Full Dropbox` / `App Folder` mod etiketleri korundu. Frontend regresyon testleri 26/26 geçti.
- **Sürüm politikası:** Her derlemede son sürüm numarası +1 artırılır. Bu derleme **3.11.19**; sonraki derleme **3.11.20**.
- Full dağıtım derlemesi tamamlandı: Linux EXE/DEB/AppImage; Windows EXE/service/NSIS setup/portable ZIP. Dropbox App Key'leri binary'lere gömüldü. Build artifact Drive senkronizasyonu ortamda `gdrive` CLI bulunmadığı için yapılamadı.

### 57. Dropbox Hesapları + NCommander USB Algılama (v3.11.17)
- `pkg/dropbox/`: OAuth 2.0 PKCE (Full Dropbox ve App Folder ayrı uygulama anahtarları), `dropbox_accounts.json` çoklu hesap yöneticisi, 0600 token dosyaları, yenileme token'ı, Dropbox API istemcisi (sayfalı listeleme, indirme, tek/oturumlu yükleme, get_metadata, klasör oluşturma, taşıma, `delete_v2`, kota, hesap bilgisi, 429/5xx yeniden deneme).
- `pkg/ncommander/dropbox_source.go`: `SourceDropbox`, `dropbox:<hesap-id>` kaynak çözümlemesi, `FileSource` işlemleri, `DirCreationTracker` / `CreatedDirCleaner`, kuyruk kaynak etiketi, karşılaştırma/arama uyumu, silme işleminde Dropbox silinen dosyalar semantiği. Dropbox kalıcı silme, paylaşım linkleri ve Bulut Röle adaptörü bu sürümde kapsam dışı.
- Ayarlar → Hesap bölümü sağlayıcı gruplarına ayrıldı; Google Drive + Dropbox kartları, Full Dropbox/App Folder ekleme butonları, kota yenileme/kaldırma. NCommander kaynak seçici, karşılaştırma kaynak listesi ve kaynak imzası Dropbox hesaplarını içerir. NCommander USB algılama: Yenile sürücüleri yeniler, görünürken 2,5 sn periyodik + odak/sekme tazeleme, kök listesi otomatik yenileme.
- 9 dilde 22 yeni anahtar; `pkg/dropbox` ve `pkg/ncommander` birim testleri, frontend Suite 25. Masaüstü sürümü **3.11.17**'ye yükseltildi. Dropbox App Key'leri `scripts/dropbox_app_keys.local.env` üzerinden `-ldflags -X` ile derlemeye gömüldü. Full dağıtım derlemesi tamamlandı: Linux EXE/DEB/AppImage; Windows EXE/service/NSIS setup/portable ZIP. Build artifact Drive senkronizasyonu ortamda `gdrive` CLI bulunmadığı için yapılamadı.

### 56. 7/24 Bağımsız Bulut Röle Sunucusu (`gdrivetools-relay`) & Supervisor Yetki Sistemi (v3.11.0)
- `pkg/relayserver/` & `cmd/gdrivetools-relay/`: SQLite WAL (`relay_queue.db`), loopback `rclone rcd`, AES-256-GCM iş bazlı şifreli kimlik zarfı (anında imha / 7 gün TTL), round-robin + `global_max_concurrent` + `max_per_host`, `server_scan`/`manifest`, F6 boyut/MD5 doğrulamalı silme ve Drive hesap bazlı `PAUSED_QUOTA`.
- Supervisor yetki sistemi: Argon2id parola hash, 5 hatalı denemede 15 dk IP ban (`429`), `password_version` destekli HMAC-SHA256 token (parola değişiminde diğer cihazların oturumları düşer), tüm cihazların işlerini listeleme/iptal/silme/yönetme.
- Çift modlu köprü & UI: `pkg/cloudrelay/relay_server_client.go`, `queue.db` v2 (`queue_db_relay.go`), `pkg/shareservice/relay_sync.go` + `/v1/cloudrelay/*` IPC, `app_cloudrelay.go`, Ayarlar **🛡️ Supervisor Yetkisi** kartı, **`☁️ Bulut İşleri`** paneli, 9 dil `+26` anahtar.
- `scripts/install_relay_server.sh` (sıfır kesinti loopback `127.0.0.1:15572`, `--rclone-port`, `systemd` + TLS/CA) ve `scripts/build_linux.sh` / `scripts/build_full_distribution.sh` entegrasyonu.

### 55. NCommander Bulut Aktarım Rölesi — Rclone RC (v3.10.01)
- Genişletilebilir `pkg/cloudrelay` paketi (`Provider` arayüzü, `RcloneDaemonProvider`, `CloudRunJobProvider` stub, `RegisterAdapter` / `BuildAdapterSpec` ile `FTP/FTPS`, `SFTP` ve `Google Drive` stateless JSON adaptörleri, Base64/PEM CA sabitleme ve önbellekli `/core/obscure`).
- `pkg/config/config.go` içinde `CloudRelayConfig` (şifreli parola, `SanitizeForUI`, `KeepBackendOnlySettings`, `MaxConcurrentTransfers` 1–8 varsayılan 2, `FTPSAllowSelfSigned`); `pkg/gdrive/relay_auth.go` içinde 5 dk erken yenilemeli `ExportOAuthCredentialsForRelay`.
- `pkg/ncommander/cloud_relay_bridge.go` & `operations.go`: Çift yönlü `FTP/FTPS/SFTP ⇄ Google Drive` röle hızlı yolu, özel eşzamanlılık semaforu, ara hatada sessiz yerel düşüş yasağı ve 0 KB yerel doğrulamalı F6 Taşıma (`TargetFs.Stat` boyut/MD5 kontrolü).
- `app.go` & frontend: 4. Ayarlar sekmesi (`☁️ Bulut Aktarım (Rclone)` — `frontend/src/modules/cloudRelaySettings.js`), `showAppConfirmWithOption`, F5/F6 ön kontrol/yerel geçiş akışı, 9 dilde `log_*` anahtarları.

### 54. Arama Penceresi Düzeltmeleri (v3.9.1)
- Kopyalama/taşıma hedefi sonuçların arandığı panelin karşısındaki paneldir (`resultsPanel`; yenilemeden sonra `inferResultsPanel`), onay penceresinde iki panel arasında hedef seçimi ve "hedef = arama klasörü" uyarısı (`frontend/src/modules/searchEntry.js`, `searchDialog.js`).
- Yol kolonu filtresi tam yola, `\` ve `/` eşit sayılarak uygulanır (`pkg/ncommander/search_query.go`); sürüklenebilir kolon genişliği (`searchColumnLayout`, localStorage `nc_search_column_widths`); "Temizle" düğmesi (`NCSearchClear`).

### 53. NCommander Özyinelemeli Dosya Arama (v3.9.0)
- Tasarım ve plan: `docs/superpowers/specs/2026-12-18-dosya-arama-design.md`, `docs/superpowers/plans/2026-12-18-dosya-arama.md`. Arka uç `pkg/ncommander/search_*.go` (sorgu dili, rumuzlar `search_aliases.json`, arama kümesi/akışlı tarama, sayfalı görünüm, işler, MD5 önbelleği `search_md5_cache.db`, hızlı Drive taraması); ön yüz `frontend/src/modules/search{Core,Entry,Dialog}.js` + `src/search.css`; testler `frontend/test_search_core.mjs`, `test_search_nc_integration.mjs`.
- Açık konu: aynı Drive klasöründe aynı adlı öğeler işlere alınmaz (kuyruk yol ile çözer; Drive ID ile adreslenen kuyruk öğesi gerekir). Drive/SFTP/FTP uçtan uca canlı testte doğrulanacak.
- `pkg/ncommander` testleri artık Windows'ta da derleniyor (FIFO testi `diff_scan_linux_test.go`'ya taşındı); CI'nin diğer Windows test hataları v3.7.x'ten beri master'da da var.

### 52. Yeniden Kurulum / Yükseltmede Servisi Otomatik Durdurma & Başlatma (v3.6.4)
- `build/windows/installer/project.nsi`: Kurulum öncesinde `QueryShareServiceState` (`advapi32`) ve `StopRunningAppsForUpgrade` ile çalışan `GDriveToolsShareService` (önceden aktifse `$ShareServiceWasRunning=1` kaydedilerek) ve açık `GDriveTools.exe` kapatılır; dosya güncellemesi bitince `Section "-RestartService"` önceden aktif servisi otomatik başlatır.
- `scripts/deb/postinst`: `.deb` yükseltmesinde (`$2` dolu) zaten aktif olan sistem/kullanıcı `gdrivetools-share.service` birimleri otomatik yeniden başlatılır; `installer_nsi_test.go` ve `scripts/deb/test_desktop_shortcut.sh` ile doğrulandı.

### 51. Servis Modu Paylaşım İşaretlemesi, Sade `🧲`/`🔗` İkon Rozetleri & Servis Rozeti Dil Düzeltmesi (v3.6.3)
- `pkg/ncommander/models.go`, `ncshare_server.go` & `app.go`: `FileEntry` modeline `WebLinkShared`/`WebLinkShareID`/`WebLinkCount` eklendi; `AnnotateEntriesFromShares()` ile hem masaüstü hem 7/24 servis modunda (Windows harf büyüklüğü duyarsız yol eşleştirmesiyle) klasör/dosyalar işaretlendi.
- `frontend/src/modules/tabNCommander.js`, `style.css` & `lang/*.json`: Klasör ve dosya satırlarına yazısız sade **`🧲`** (aktif misafirde yeşil) ve **`🔗`** rozetleri (Modern + Retro tema, tooltip + tek tıkla Monitör / Web Link Yöneticisi) ile 9 dilde `813` simetrik anahtar eklendi.
- `frontend/src/main.js`, `serviceSettings.js` & `i18n.js`: `refreshServiceToolbarBadge()` açılışta `loadLanguage()` sonrasına alındı, dil değişiminde yenilenmesi sağlandı ve `t('key', 'yedek')` kullanımıyla `nc_service_pill_active` ham anahtar sızıntısı giderildi.

### 50. Windows Servis Çökme, SCM Zaman Aşımı & IPC Güvenilirlik Düzeltmeleri (v3.6.2)
- `pkg/shareservice/os_service_windows.go`: `QueryOSStatus()` içindeki `var cfgBuf [4096]byte` + `unsafe.Pointer` `QueryServiceConfig` `0xc0000005` çökmesi `mgr.Service.Query()` + `windows/registry` okumasıyla sıfır `unsafe` olacak şekilde düzeltildi; UAC yardımcısına `--data-dir` ve `service_logs/helper-last-error.txt` hata raporlaması eklendi.
- `pkg/shareservice/daemon.go` & `app_shareservice.go`: `Daemon.Start()` IPC/workers başladıktan hemen sonra döner, `LoadPersistentShares()` arka planda (`WaitSharesLoaded` + `nc:shares-changed`) çalışır (Windows SCM 30 sn `Error 1053` önlendi); `SetUseTLS(true)` uyumsuzluğu kaldırıldı ve `StartShareService()` öncesi `.service_ipc_token` ön-oluşturma eklendi.

### 49. Kalıcı Paylaşım Yükleme, Tünel Kilidi & Veri Taşıma Düzeltmeleri (v3.6.1)
- `app.go` açılışında `LoadPersistentShares()` non-blocking çalıştırılıp hata/atlama logları ve `nc:shares-changed` olayı eklendi.
- `ncshare_server.go` sabit port meşgulse retry + ephemeral fallback ve `nc_shares.json` yazma/atlama diagnostik logları eklendi; `ncshare_tailscale.go` `acquireSharedTsnetFunnelCtx` single-flight başlatmasıyla kilit blokajı giderildi.
- `pkg/datamigrate/migrate.go` ve `build/windows/installer/project.nsi` listelerine `nc_shares.json`, `nc_weblink_archive.json`, `ncshare_cert.pem`, `ncshare_key.pem`, `tsnet-state` eklendi; süreli Magnet paylaşımları da `persistent: true` yapıldı.

### 48. 7/24 Çapraz Platform Arka Plan Paylaşım Servisi (v3.6.0)
- **Başsız Servis & OS Yönetimi (`cmd/gdrivetools-service/`, `pkg/shareservice/`):** Wails/GUI bağımlılığı olmayan `gdrivetools-service` (Linux `systemd --user` + `linger` / sistem yedeği) ve `GDriveToolsService.exe` (Windows SCM `GDriveToolsShareService` + UAC `runas`) ile masaüstü uygulaması kapansa dahi NCShare Web Link ve Magnet paylaşımlarının tüm kurallarıyla 7/24 sürmesi sağlandı.
- **Güvenlik, Devir (Handoff), Loglar ve SMTP Raporlama (`pkg/ncommander/ncshare_guard.go`, `app_shareservice.go`):** CIDR IP allow/blocklist, IP hız sınırı, brute-force geçici IP ban, tünel watchdog, `service_logs/` (`0700`/`0600`) günlük & JSONL denetim izleri (PIN/token maskeleme), AES-256-GCM şifreli SMTP parolası, zamanlanmış özet raporlar/uyarılar ve kimlik doğrulamalı yerel IPC + SSE köprüsü eklendi.
- **3 Sekmeli Servis Ayarları UI, 9 Dil & Paketleme (`frontend/src/modules/serviceSettings.js`, `lang/*.json`, `scripts/*`):** Ayarlar modalı, `#nc-service-status-pill`, 9 dil × 812 simetrik anahtar ve `.deb`/`.AppImage`/NSIS Setup/Windows Portable paketleme entegrasyonu tamamlandı.

### 47. Ayarlarda Seçimli Sekme Görünürlüğü (v3.5.0)
- **Yapılandırma (`pkg/config/config.go`):** `AppConfig`'e `show_tab_download`, `show_tab_upload`, `show_tab_compare`, `show_tab_gmail` boolean alanları eklendi (varsayılan `false`); varsayılan `ActiveTab` `"ncommander"` olarak güncellendi.
- **Arayüz & Anlık Uygulama (`frontend/index.html`, `settings.js`, `main.js`, `state.js`):**
  - Ayarlar modalına `#settings-visible-tabs-list` eklendi (`NCommander` bu listede yer almaz, her zaman görünür).
  - Tüm isteğe bağlı sekmeler kapalıyken `#main-tab-nav` tamamen gizlenir ve yalnızca NCommander araç çubuğundaki `#nc-toolbar-app-badge` rozeti görünür; en az 1 sekme açıldığında `📁 NCommander` en solda (1. sekme) görünür ve alt rozet gizlenir.
  - Kutucuk değişiklikleri veya görünür isteğe bağlı sekme başlıklarına sağ tıklayıp **`🙈 Sekmeyi Gizle`** (`#tab-header-context-menu` / `tab_ctx_hide`) seçilmesi anlık uygulanır, Ayarlar kutucuğuyla senkronize edilir ve kaydedilir; açık olan sekme kapatılırsa otomatik `NCommander`'a geçilir (arka plan işleri kesilmez) ve `GDrive'dan Lokale` ağacı yalnızca sekme etkinleştirilip açıldığında yüklenir. 9 dil dosyası `730` anahtarla simetrik güncellendi.

### 46. Klasör Web Link 2 Saatlik Oturum Pasaportu, Parçalı Range & Tünel Gerçek IP (v3.4.3)
- **2 Saatlik Klasör Oturum Pasaportu (`ncshare_models.go`, `ncshare_server.go`, `ncshare_weblink.go`):**
  - Klasör Web Link'lerinde ilk dosya veya ZIP indirmesinde `ncw_sid_<shareID>` çerezi ile 2 saatlik pasaport (`DefaultWebLinkSessionPassTTL`) tanımlanır; aynı oturumda diğer tekil dosyaları indirmek ek hak tüketmez (`SameSession: true`).
  - Kota dolduğunda yeni ziyaretçiler anında `410 Gone` alırken aktif pasaport sahipleri süreleri bitene kadar devam eder; süre dolduğunda `SweepExpiredWebLinks` otomatik arşive alır ve `SessionPasses` `nc_shares.json` içinde kalıcı saklanır. Tek dosya linklerinde her yeni indirme 1 hak tüketmeye devam eder.
- **Parçalı `Range` Sayacı & Tünel Gerçek İstemci IP'si (`ncshare_weblink.go`, `ncshare_tailscale.go`):**
  - `isCreditableDownloadRequest`: tarayıcıların parçalı `Range: bytes=0-N` indirmelerinde sayacın `0/4` kalması düzeltildi (yalnızca küçük yoklamalar ve `start > 0` devam parçaları hariç tutulur).
  - `extractWebClientIP` ve `sharedTsnetFunnel` proxy başlıklarıyla (`CF-Connecting-IP`, `X-Forwarded-For`, `X-Real-IP`, `X-Forwarded-Proto`) tünel arkasında `127.0.0.1` yerine gerçek istemci IP'si kaydedilir.
- **Arayüz & Çoklu Dil (`ncshareDialog.js`, `style.css`, `lang/*.json`):** Geçmiş tablosuna `+1 Hak` / `Oturum` rozetleri ve kota dolumu sırasında `⏳ Aktif oturum` kart rozeti eklendi; 9 dil dosyası `727` anahtarla simetrik güncellendi.

### 45. Tarayıcı Linki (Web Link) Canlı Takip & Arşiv Yöneticisi (v3.4.2)
- **Üst Çubuk & Ayrı Yönetim Modalı (`frontend/index.html`, `ncshareDialog.js`, `style.css`):**
  - Magnet pill'inden bağımsız `#nc-weblink-global-pill` düğmesi eklendi (canlı link varken `🔗 X Canlı Link`, canlı yoksa arşivde kayıt varsa pasif `🔗 Link Arşivi (Y)`).
  - `#nc-weblink-manager-modal` üzerinde **🟢 Canlı Linkler** (kalan hak/süre, kopyala, süre uzat `+1s/+6s/+24s/+7g/Süresiz`, hak artır `+1/+4/+10/Sınırsız`, sonlandır, indirilen dosya/IP/tarih/boyut/tarayıcı geçmişi tablosu) ve **📦 Arşiv** (süresi dolan, limiti dolan veya sonlandırılan en fazla 200 kayıt; tek tıkla aynı link/token ile 24s / 4 hak olarak `🔄 Yeniden Canlıya Al`, tekli silme ve arşivi temizleme) eklendi.
- **Kalıcılık & Otomatik Arşivleme (`ncshare_models.go`, `ncshare_server.go`, `ncshare_weblink.go`, `app.go`):**
  - İndirme olayları (`NCWebLinkDownloadEvent`: IP, tarih/saat, yol, boyut, `UserAgent` özeti) `nc_shares.json` ve `nc_weblink_archive.json` içinde kalıcı tutulur; son indirme bittiğinde, süre dolduğunda veya sonlandırıldığında link otomatik arşive taşınır ve ziyaretçiye `410 Gone` bilgi sayfası döner. 9 dil dosyası `724` anahtarla simetrik güncellendi.

### 44. Tailscale Funnel Ortak `:443` Proxy & Web Link Cloudflare Yedeği (v3.4.1)
- **Sorun:** İkinci/eşzamanlı paylaşım açıldığında `tsnet.ListenFunnel("tcp", ":443")` zaten dinlenen `:443` yüzünden hata verip Web Link'i özel `100.x.x.x` Tailnet IP'sine düşürüyordu; ayrıca Funnel kapalıyken `100.x.x.x` başarılı tünel sanıldığı için Cloudflare yedeği devreye girmiyordu.
- **Çözüm (`pkg/ncommander/ncshare_tailscale.go`, `ncshare_server.go`):**
  - `:443` Funnel/TLS dinleyicisi referans sayaçlı tek bir ortak `sharedTsnetFunnel` proxy'sine dönüştürüldü; tüm eşzamanlı paylaşımlar `https://<hostname>.tail*.ts.net` adresini paylaşır ve son paylaşım kapanana kadar dinleyici açık kalır.
  - Web Link paylaşımlarında `TailscaleFunnelProvider.WithRequirePublic(true)` etkinleştirildi; Funnel kapalıysa özel `100.x.x.x` IP yerine hata dönülerek `PriorityFallbackProvider` üzerinden **Cloudflare Tunnel** (`trycloudflare.com`) yedeğine düşülür.
  - Yalnızca Yerel Ağ / LAN modunda (`EnableTunnel: false`) Web Link oluşturulurken harici WAN IP sorgusu, UPnP ve Tailscale `100.x.x.x` IP enjeksiyonu atlanır; yalnızca gerçek özel LAN IP'si (RFC1918) seçilir.

### 43. NCShare Tarayıcı İndirme Linki (Web Link) Özelliği (v3.4.0)
- **Backend (`pkg/ncommander/ncshare_models.go`, `ncshare_server.go`, `ncshare_weblink.go`):**
  - Mevcut `NCShareHostManager` HTTP/TLS ve bulut tünel (`Cloudflare` / `Tailscale` / `UPnP` / `LAN`) altyapısı üzerinden tarayıcıdan indirilebilir `/d/<shareID>?t=<token>` bağlantıları (`ShareKind: "weblink"`) eklendi.
  - Yerel paneldeki hem tek dosyalar (`IsFile: true`) hem de klasörler desteklenir; varsayılan **24 saat** geçerlilik (`DefaultWebLinkExpiresMin = 1440`) ve **4 indirme** limiti (`DefaultWebLinkMaxDownloads = 4`) uygulanır.
  - Tek dosyada `/raw` indirmesi, klasörde streaming `archive/zip` (`/zip`) ve alt klasör gezintisi/tekil dosya indirmesi sunulur; `HEAD` ve `Range` devam/probe istekleri ekstra indirme hakkı düşmez (`isCreditableDownloadRequest`).
  - Opsiyonel PIN koruması (`HttpOnly` HMAC çerezi + oran sınırlaması), `nc_shares.json` kalıcılığı ve aynı klasörde `magnet` paylaşımlarıyla çakışmasız çalışma sağlandı.
- **Ön Yüz & Çoklu Dil (`frontend/index.html`, `ncshareDialog.js`, `tabNCommander.js`, `lang/lang_*.json`):**
  - Yerel panel sağ tık menüsüne `#nc-ctx-weblink-create`, oluşturma modalı `#nc-weblink-create-modal` (1s/6s/24s/7g/Süresiz, 1/4/10/Sınırsız, opsiyonel PIN) ve Canlı Paylaşım Monitörü entegrasyonu eklendi; 9 dil dosyası `687` anahtarla simetrik güncellendi.

### 42. NCommander Dolu Klasör Silme Uyarısı ve Ön Yüz Onay Akışı (Unreleased)
- **Ön yüz (`frontend/src/modules/tabNCommander.js`):** `performDelete` güncellendi:
  - Eşzamanlı silme çağrılarını engelleyen `ncState.isDeleting` kilidi.
  - Silme öncesinde `NCDeleteSummary` çağrısıyla taranan klasör içeriği (`logAction('INFO', t('nc_delete_scanning'))`).
  - Dolu klasörler için tehlike stilinde (`showAppConfirm(..., { dangerous: true })`) detaylı onay:
    - Tek dolu klasör (`nc_confirm_delete_nonempty_single` / `_trash`): dosya sayısı, alt klasör sayısı ve biçimlendirilmiş boyut gösterimi.
    - Çoklu seçim (`nc_confirm_delete_nonempty_multi` / `_trash`): seçilen öğe, dolu klasör sayısı, toplam dosya, alt klasör ve boyut; `truncated` durumunda sayılarda `+` işareti (`10000+ dosya, 500+ alt klasör (5 GB+)`).
    - Yalnızca dosya veya boş klasörde mevcut standart onay (`nc_confirm_delete` / Drive için `nc_confirm_delete_trash`).
    - Özet taraması başarısız olursa güvenli varsayımla dolu kabul edilip `nc_delete_summary_failed` tehlike uyarısı.
    - Silme işleminde korunan sistem klasörü hatası dönerse `nc_delete_protected_path` ile kullanıcı dostu hata uyarısı (`showAppAlert`).
- **Wails JS/TS Bağlamaları (`frontend/wailsjs/`):**
  - `frontend/wailsjs/go/main/App.js` ve `App.d.ts` içine `NCDeleteSummary` bağlaması.
  - `frontend/wailsjs/go/models.ts` içine `ncommander.DeleteSummary` ve `ncommander.DeleteItemSummary` modelleri.
- **Testler (`frontend/test_delete_nonempty.mjs`):**
  - Wails bağlamaları ve TypeScript modellerinin sözleşme kontrolleri.
  - i18n anahtarları ve yer tutucu ({count}, {name}, {files}, {dirs}, {size}, {path}) kontrolleri.
  - Eşzamanlılık kilidi (`isDeleting`) doğrulaması.
  - 4 senaryo testi: (1) boş klasör/yalnızca dosya, (2) tek dolu klasör (yerel ve Drive), (3) çoklu seçim + truncated (sayılarda `+`), (4) özet tarama hatası (güvenli uyarı).
  - Korunan sistem yolu hata yakalama testi.
  - Tüm testler (`test_delete_nonempty.mjs`, `test_share_menu.mjs`, `test_phase3_regression.mjs`) 100% başarıyla geçmektedir.

### 41. Google Drive "Paylaş" özelliği: Paylaş… penceresi ve Bağlantıyı kopyala (v2.9.0)
- **Go (`pkg/ncommander/sharing.go`, `manager.go`, `app.go`):** `NCGetShareLinks/GetShareInfo/ShareAddPeople/ShareUpdateRole/ShareRemove/ShareSetGeneralAccess/CopyToClipboard`; hata biçimi `share_error:<kod>: <Türkçe ileti>`; yol kuralı `id:<driveId>` ya da sanal yol; tüm çağrılarda `SupportsAllDrives`; kısayollar hedef dosyaya yönlenir, kök paylaşılamaz. Genel erişimde daraltma önce geniş izni siler (fail-closed), devralınan izinlere dokunulmaz, aranabilir izin yeniden oluşturulur. `permissions.create` `shareDoOnce` ile tek denemeli; günlükte ham hata metni/e-posta/mesaj yok (`maskEmail`).
- **Bağlantı katmanı (`pkg/gdrive/backoff.go`):** `/permissions` POST'u yalnızca `sendNotificationEmail=false` iken idempotent; bildirimli paylaşımda belirsiz hatada yeniden gönderilmez (yinelenen davet e-postası).
- **Ön yüz:** `frontend/src/modules/shareDialog.js` (yeni), `tabNCommander.js` (alt menü, `wireNCContextSubmenu`, `handleGlobalKeydown` paylaşım penceresi açıkken erken döner), `driveTreeContextMenu.js`, `index.html`, `style.css`; 9 dilde 69 anahtar. Testler: `frontend/test_share_menu.mjs`, `pkg/ncommander/sharing_test.go`, `app_share_test.go`, `pkg/gdrive/backoff_share_notify_test.go`.
- **Doğrulama sınırı:** Gerçek Drive hesabıyla ve arayüzde elle denenmedi; Aşama 3 (sahiplik devri, süreli erişim, "paylaşılmış" simgesi) yapılmadı.

### 40. Sertleştirme Turu 2: arşiv sınırları, atomik credentials, bağımlılık güvenliği (v2.8.0)
- **Arşiv sınırları (`pkg/ncommander/archive_limits.go`):** önizleme 25 MB görsel / 15 MB metin (düzenleme önizlemesi 10 MB), 100.000 girdi/klasör, 2.000 örnek dosya, harici araç çıktısı 32 MB, tar taraması 2 GB / 30 sn; aşımda `ErrArchiveLimit`, `Partial` toplamlar alt sınırdır ve arayüz "… ve N dosya daha" / "en az N" gösterir.
- **Kimlik bilgileri (`pkg/gdrive/auth.go`):** `credentials.json` içe aktarma `fsutil.WriteFileAtomic` ile atomik; göreli `tokens/<ad>` ve `<ad>` yolları önce veri klasöründe aranır (başka göreli ve mutlak yollar değişmedi).
- **Bağımlılıklar:** Go 1.26.11 (`toolchain` satırı), x/net v0.60.0, x/crypto v0.57.0, grpc v1.83.1; govulncheck ulaşılabilir 43 -> 0, kalan 9 ulaşılamaz bulgu ve npm audit derleme-araçları bulguları `docs/SECURITY_SCAN_2026-11.md` içinde. Bu tura 38 (Windows veri klasörü) ve 39 (CSP) de dahildir; `api_max_retries`/`api_max_backoff_seconds`, `scripts/check_doc_refs.sh` ve `docs/HANDOVER_2026-11.md` v2.7.0 sonrası eklendi.
- **Doğrulama sınırı:** Windows kurulum programı, ACL ve WebView2 yalnızca Linux'ta testler ve incelemelerle doğrulandı; gerçek Windows makinesinde denenmedi.

### 39. Arayüz Content-Security-Policy (plan 2 §2.2, F3; v2.8.0)
- **Politika (`frontend/index.html`, tek yer):** `default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; media-src 'none'; frame-src 'none'; worker-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'`. Gevşetmeler yalnızca stil öznitelikleri (`'unsafe-inline'` stil için) ve F3 görsel önizlemesi (`data:`); gerekçeler etiketin üstündeki yorumda.
- **Wails v2.15 bulgusu:** `/wails/runtime.js` ve `/wails/ipc.js` aynı kökenden harici betik olarak `<head>` başına eklenir; IPC postMessage, Go→JS yerel `ExecuteScript`/`evaluateJavaScript` → ek köken/şema gerekmez.
- **Testler:** Suite 21 (`test_phase3_regression.mjs`, 21/21). Başsız Chrome taraması (bağlamalar taklit, 5 sekme, 4 dil, diyaloglar, kuyruk, F3, F5 ilerleme): 0 ihlal; negatif sayfa (satır içi betik, `eval`, uzak kaynak) engellendi. Gerçek WebView2/WebKitGTK'da elle doğrulama listesi `docs/HANDOVER_2026-11.md` §4.1.

### 38. Windows Kurulu Düzen: Kullanıcıya Özel Veri Klasörü, Günlüklü Taşıma ve Kurulum İzinleri (v2.8.0)
- **Kural (`pkg/appdir/windows_layout.go`):** Windows'ta exe klasörü bir Program Files klasörü altında (önce bilinen klasör API'si, yedek `%ProgramFiles%`/`%ProgramFiles(x86)%`/`%ProgramW6432%`) ve yanında `portable.flag` yoksa veri klasörü kullanıcıya özeldir. Seçim **yapışkandır**: veri ya da taşıma durumu (`config.json`, `accounts.json`, işaret, günlük, pending) içeren kullanıcı klasörü (önce `%LOCALAPPDATA%\GDriveTools`, sonra `%APPDATA%\GDriveTools`) yeniden kullanılır; o anda kullanılamıyorsa sert hata (`SourceWindowsNoUserDir`, başka klasöre geçilmez). Veri yoksa önce yerel, olmazsa dolaşan klasör (`UserDirFallback`, arayüzde `datadir_roaming` uyarısı). Diğer her yer (taşınabilir ZIP, `build/bin`) program klasörü, eskisi gibi. Linux/macOS dalı değişmedi.
- **Taşıma (`pkg/datamigrate`):** `NewApp`'in ilk satırında. Kilit `.migration.lock` (sahip belirteci, O_EXCL ile oluşturulur, 2 sn kalp atışı, 30 sn sonra bayat); kalp atışı, bayat kilit devralma ve bırakma yalnızca kısa ömürlü `.migration.lock.takeover` koruyucusu altında ve kilit yeniden denetlenerek yapılır (iki alıcı aynı bayat gözleme göre davranamaz; kimse sahibi olmadığı kilidi silmez). Kilidini kaybeden çalıştırma bir sonraki değişiklikten önce durur, yalnızca kendi geçici kopyasını siler ve bekleyip durumu baştan okur (en çok 5 dk). Günlük: `committing → committed → (işaret) → verified → done`; kesintide ileri tamamla ya da geri al (geri alınan öğeler `.migration-rolled-back-*` içinde saklanır, uyarı); tek kaynak silme kuralı (istisnasız): bir kaynak dosya YALNIZCA hedef kopyasının SHA-256'sı günlükle aynıysa silinir; eksik ya da farklı hedef (değişim zamanı ne olursa olsun; saat geri alınabilir, FAT 2 sn hassasiyetli) kaynak kopyayı kalıcı olarak korur (`TargetKept`, bir kez bildirilir, yeniden denenmez); yalnızca eksik `queue.db-wal`/`-shm` kabul edilir. Aynı çalıştırmada doğrulanamayan dosyalar önce `VerifyFailed` olarak kaydedilir; kayıt yazılamazsa hiçbir şey silinmez. Günlük sürüm 2; sürüm 1 günlükte `verified` aşaması yeniden doğrulanır. Geri almada önce günlük silinir, sonra geçici klasör kenara alınır; geçici klasör yoksa öğeler geri alınmış sayılır. Uygulamanın sonradan meşru olarak değiştirdiği/sildiği dosyaların eski kopyaları bu yüzden kalır (Users:(M) izniyle, tam kazıma ya da elle silinene dek). Kilit sahipliği her değişiklikten önce denetlenir (tek işlemlik TOCTOU penceresi kalır); kilit/koruyucu yaşı `|şimdi−mtime|`; kilit okuması paylaşım ihlalinde birkaç kez yeniden denenir. Önceki başarısız denemeden kalan oturum verisi kenara alınınca loglanır ve arayüzde bir kez söylenir (`shelved`). `queue.db*` tek birim; 14 gün sonra kenara alınanlar, geri alınanlar, geçici kopyalar ve 1 günden eski `*.tmp-*` silinir.
- **Uygulama (`app_datadir_migration.go`):** oturum koruyucusu: kurulu düzendeki her örnek `Local\GDriveTools-<veri klasörü karması>` adlı mutex'i ömrü boyunca açık tutar (`sessionguard_windows.go`); taşıma gerekiyorken başka canlı örnek varsa (adlı mutex `Global\GDriveTools-<karma>`) ve ayrıca hiçbir kullanıcı klasörü kullanılamıyorsa örnek **engellenir**: `NewApp` hiçbir şey yapmadan döner (yapılandırma, log, klasör, hesap, token, tepsi, kuyruk yok), `main` oturum mutex'ini kapatır, arayüzü başlatmadan Türkçe yerel bir ileti kutusu gösterir ve 3 çıkış koduyla çıkar (`app_blocked_startup.go`); başka örnek iletisi sistem tepsisi simgesini ve Görev Yöneticisi'ni anlatır. Oturum kilidi belirlenemezse taşıma kendi kilidiyle sürer ve uyarı loglanır. Yükseltme: yalnızca `TokenElevationTypeFull` (yönetici olarak çalıştır) taşımayı atlar; UAC kapalı / yerleşik Administrator (`Default`) normal taşır (`elevation_windows.go`); `elevated` uyarısı yalnızca bekleyen taşıma varsa. Durumlar: `failed`, `cleanup_failed`, `elevated`, `datadir_unusable`, `other_instance`, `datadir_roaming` (9 dilde 7 metin; kurulum rehberi engelleyici durumlarda açılmaz).
- **Kurulum programı (`project.nsi`):** Program Files'ın en az bir alt klasörüne kurulumda geniş izin kaldırılır ve yalnızca bulunan eski veri öğelerine `Users:(M)`; Klasör izinlerine (her iki dalda: Program Files'ta `/remove:g` + dar izinler, dışarıda eski geniş izin) yalnızca klasör bizimse dokunulur: kurulumdan önce yoksa, GDriveTools.exe içeriyorsa ya da kayıt defterindeki `InstallLocation` ile aynıysa (uninstall.exe ölçüt değildir); yabancı klasörde uyarı verilir (kalan risk: Program Files dışı kendi klasöründe geniş izin); kısa ad (`~`), `/` ya da `\\?\` içeren yollar reddedilir; sürücü/birim kökü, Program Files'ın kendisi, Windows/sistem klasörleri ve kullanıcı klasörleri (Kullanıcılar, profil, Belgeler, Masaüstü, AppData, ProgramData, Temp) dizin sayfasında ve kurulum bölümünde reddedilir. Kaldırıcı genel adlı öğeleri (logs, backup, lang, tokens, config.json…) yalnızca kendi klasöründe (GDriveTools.exe varsa, kök/sistem klasörü değilse) siler. Bitiş sayfası uygulamayı `explorer.exe` ile yönetici olmadan başlatır. Kaldırma: soru sessiz modda "ayarları koru" seçer (`/SD IDYES`); "ayarları koru" hiçbir veri silmez (eski kopyalar dahil); "tam kazıma" kaldırıcıyı çalıştıran hesabın klasörünü siler.
- **Doğrulama sınırı:** Linux'ta otomatik testler (karar tablosu, yapışkan seçim, kilit/koruyucu ve zorlanmış devralma sıralaması, her adımda ve kurtarma sırasında çökme, geri alma sırasında çökme, oturum koruyucusu ve yükseltme türleri seam'lerle) ve `makensis` derlemesi; gerçek Windows'ta denenmedi (`docs/HANDOVER_2026-11.md` §7.5).

### 37. İdempotent Drive Oluşturma, Çift Öğe Önleme ve Günlük Limit Düzeltmesi (v2.7.0)
- **Çift öğe önleme (WP6):** Klasör/dosya oluşturma ve sunucu kopyası hesap başına kimlik havuzundan (`files.generateIds`) alınan kimlikle yapılır; kimlik mantıksal işlemin tüm yeniden denemelerinde korunur, `409 fileIdInUse` yalnızca ad/üst/tür/boyut-MD5 eşleşirse benimsenir. Kimliksiz POST 5xx/belirsiz ağ hatasında yeniden gönderilmez (`ErrOutcomeUnknown`), önce ad ile doğrulanır; birden fazla eşleşmede `ErrAmbiguousTarget` ve birleştirme aracı önerisi. Ortak `FolderResolver` (yükleme sekmesi + NCommander, hesap başına tek). Ayar: `strict_idempotent_create` (`config.json`, varsayılan açık).
- **WP4 düzeltmesi:** `RunQuota.Before` kontrol+rezervasyonu atomik yapar (eşzamanlı işçiler günlük yumuşak limiti aşabiliyordu).
- **Faz C durumu:** Faz C tamamlandı; yalnızca WP8 (hibrit klasör ön hazırlığı) bilerek atlandı, çünkü ölçümler küçük işlerde kazanç göstermedi.
- **Doğrulama sınırı:** Gerçek Drive test hesabında uygulamanın kod yollarıyla doğrulandı (plan §11.6); paylaşılan sürücü, parça ortasında kesilen büyük yükleme, saatler sonra kimlik ve iki ayrı süreç doğrulanmadı.

### 36. Kuyruk "Göz At" Düğmesi ve Duraklatma Durum Metni Düzeltmeleri (v2.6.2)
- **Arayüz:** `.nc-queue-btn-preview` `.btn-compact`'ten gelen `width:100%` değerini `width:auto; flex:0 0 auto` ile geçersiz kılar (düğme artık kartı doldurmaz). Duraklatma/durdurma mesajı `setNcStatusText` ile `.nc-op-halt-text` sınıfını alır: en fazla 2 satır (`line-clamp`), tam metin `title` içinde; normal metinde `setProgressFileText` sınıfı kaldırır. Regresyon paketine ilgili denetimler eklendi.
- **Doğrulama sınırı:** Başsız Chrome ve otomatik testlerle doğrulandı; gerçek Windows penceresinde denenmedi.

### 35. Linux Veri Klasörü (Salt Okunur Program Klasörü) ve Duraklatılmış İş Düzeltmeleri (v2.6.1)
- **Veri klasörü (`pkg/appdir`):** Tek çözümleyici; Windows'ta her zaman program klasörü, AppImage içinde her zaman `~/.config/GDriveTools/` (`XDG_CONFIG_HOME` dikkate alınır, 0700), diğer durumlarda program klasörü (içinde zaten uygulama verisi varsa ya da gerçekten yazılabiliyorsa; yazma yoklamasıyla), aksi halde `~/.config/GDriveTools/`. `config`, `logger`, `gdrive`, `gmail`, `ncommander`, `app.go` bu çözümleyiciyi kullanır. Kurulu (kullanıcı yapılandırma) düzeninde çalışma klasöründeki `credentials.json`, `accounts.json`, `token.json`, `tokens/`, `lang/` yedek aramaları kapalıdır; `lang/` bu düzende diske açılmaz (sözlükler binary'den, kullanıcı dosyası öncelikli). Başlangıç logu veri klasörünü ve nedenini yazar; "çalışma klasörünü aç" bu klasörü açar. Test `TestMain`'leri veri klasörünü sabitler.
- **Kuyruk çekmecesi:** Duraklatılmış iş kartı "Devam et" düğmesinin `width:100%` miras almasıyla sıfır genişliğe sıkışıyordu (CSS düzeltildi). `renderActiveJobCard` artık `is_running` alanına güvenir; çalışan iş yokken boş "AKTİF İŞLEM" kartı çıkmaz.
- **Duraklatma metinleri/log:** Kota duraklatması (`halt_paused`) "kalıcı hata" olarak gösterilmez ve loglanmaz (WARNING, "duraklatıldı"). Uygulamanın günlük yumuşak limiti (`daily_soft_limit`) için ayrı mesaj: son 24 saat kullanımı, limit, devam zamanı ve `daily_upload_soft_limit_gb` ipucu (`DailySoftLimitError`, `HaltReason/HaltPaused/HaltDailyUsed/HaltDailyLimit` alanları). "Durdur" ile kesilen dosya tamamlanmış sayılmaz (`processedCount`, `completedTasks`) ve ERROR yerine WARNING loglanır; hata listesi ve FAILED kuyruk öğesi eskisi gibi kalır. 9 dilde 6 yeni metin, frontend regresyon paketi genişletildi.
- **Bilinen sınırlar:** Veri taşınmaz (kurulu Linux kopyası boş başlar); `sudo` ile çalıştırılan kurulu kopya yazılabilir `/usr/bin` içine yazar; kurulu düzende "lang klasörünü aç" boş klasör gösterir; günlük yumuşak limit dosya başlamadan önce denetlenip tamamlanınca sayıldığından uçuştaki dosyalar kadar aşılabilir.
- **Doğrulama sınırı:** Arayüz düzeltmeleri başsız Chrome ve otomatik testlerle doğrulandı; gerçek Windows/Linux penceresinde denenmedi.

### 34. Kopyalama/Taşıma: Google Kota Dayanıklılığı ve Klasör Akışı Optimizasyonu, Faz A + Faz B (v2.6.0)
- **Plan ve dal:** `docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md`; dal `feature/transfer-quota-and-folder-optimization` (paket başına commit). Uygulama durumu ve ölçümler planın §11'inde.
- **Faz A (WP0, WP1, WP5, WP7, WP9):** Ölçüm altyapısı ve karakterizasyon testleri (`CountingSource`, genişletilmiş mock Drive, `TestChar_*`). `pkg/gdrive/errclass.go` ile tek hata sınıflandırması; Drive dolu/günlük limit/geçersiz kimlik/art arda 5 yetki hatasında iş temizce durur (`nc:job_halted`), devre kesiciyi yalnızca hız sınırı ve ağ hataları açar. İş ömürlü hedef klasör indeksi (5.000 dosya / 500 klasörde `CreateDirectory` 5.000 → 500), FTP hata yutmanın ve FTP/SFTP dosya başına klasör işleminin kaldırılması. İşin yarattığı boş klasörlerin iptal/hata sonrası temizliği (`cleanup_empty_created_dirs`, Drive'da çöp kutusu). İşçi sınırı 32'ye hizalandı (`>16 → 6` sıfırlaması kalktı), yığın bütçesi eşzamanlılık ipucuna bağlandı.
- **Faz B (WP2, WP3, WP4, WP10):** Hesap bazlı `AccountThrottle` ve ortak `Retry-After` (en çok 5 dk), hesap/kaynak başına devre kesiciler (Gmail ayrı kısıtlayıcı). İsteğe bağlı otomatik eşzamanlılık (AIMD, `concurrency_mode`, varsayılan `fixed`). Kota ön kontrolü, `storage_space_guard` (paylaşılan sürücü hedeflerinde kapalı), kalıcı kayan 24 saatlik `DailyUploadTracker` (`daily_upload_soft_limit_gb`, varsayılan 700), `PAUSED_QUOTA` ile duraklat ve kaldığı yerden devam et. `queue.db` şeması sürüm 1'e otomatik yükselir (yedek: `queue.db.v0-<zaman>.bak`, otomatik silinmez). İş sonu istek istatistikleri logu ve `drive:throttle` bekleme göstergesi; 9 dil, frontend regresyon paketi 19.
- **Düzeltme:** "Başarısız olanları yeniden dene" düğmesi başarıda bile hata gösteriyordu.
- **Doğrulama sınırı:** Yalnızca mock Drive sunucusu ve otomatik testlerle doğrulandı; gerçek Google Drive'da, gerçek uygulama arayüzünde ve Windows'ta denenmedi.
- **Yapılmadı (Faz C):** WP6 (idempotent oluşturma / çift öğe önleme, `files.generateIds` spike'ı, ortak klasör çözümleyici) ve WP8 (isteğe bağlı klasör ön hazırlığı) başlanmadı.

### 33. Linux .deb: Kurulumla Masaüstü Kısayolu (v2.5.3)
- **Betikler:** `scripts/deb/postinst` (ilk kurulumda `desktop-shortcut.sh add`, menü/ikon önbelleği yenileme), `prerm` (kaldırmada `remove`), `desktop-shortcut.sh` (kullanıcıları `getent` ile bulur, `XDG_DESKTOP_DIR`'i okur, dosya işlemlerini `runuser` ile kullanıcı olarak yapar). `package_deb.sh` bunları pakete koyar.
- **Güvenlik/davranış:** Root olarak kullanıcı dizinine yazılmaz (sembolik bağ ile yetki yükseltme yok); var olan dosya ezilmez; kaldırmada yalnızca paketle birebir aynı kısayol silinir; betikler hata olsa da kurulumu bozmaz.
- **Test:** `scripts/deb/test_desktop_shortcut.sh` (sahte getent/runuser/gio, fakeroot ile kök yolu; 26 kontrol). Bilerek bozulmuş 3 betik sürümünü yakaladığı doğrulandı. Gerçek `dpkg -i` kurulumu otomatik denenmedi.
- **Not:** wine ile Windows kurulum denemeleri gerçek `~/.local/share/applications/wine`, `~/.config/menus` ve `~/.local/share/icons` altına başlatıcı yazar; bunlar test sonrası temizlenmeli.

### 32. Kurulum Programı: Eski MSI Temizliği ve Kısayol İkonları, MSI Dağıtımdan Çıkarıldı (v2.5.2)
- **Kök Neden:** Kullanıcı makinesinde kalan "GDrive Tools" 2.1.0/2.1.1 MSI kurulumları ikonsuz kısayol bırakıyor, görev çubuğu/Başlat ikonu boş sayfa görünüyordu (kod veya exe kaynaklı değildi).
- **NSIS (`project.nsi`):** Kurulum başında eski MSI kurulumları `MsiEnumRelatedProductsW` (UpgradeCode `{B6C81234-A71B-4C91-9EF3-E2D851F79A11}`) ve kayıt defteri taramasıyla bulunup `msiexec /x ... /qn` ile kaldırılır; bozuk adlı ve "GDrive Tools" kısayolları silinir; Başlat/masaüstü/kaldırma kısayollarına ikon açıkça atanır.
- **MSI:** `build_full_distribution.sh` artık MSI üretmez; `package_msi.sh` elle kullanım için kaldı.
- **Doğrulama:** wine 9.0 içinde izole ortamda: eski MSI kuruldu → yeni kurulum programı `/S` ile çalıştırıldı → MSI kaydı ve kısayolları kalktı, ayar/token dosyaları korundu, yeni kısayolların ikon alanı exe'yi gösteriyor, ikinci çalıştırma (güncelleme) sorunsuz. Gerçek Windows'ta denenmedi.

### 31. Windows Görev Çubuğu ve Kısayol İkonu Düzeltmesi (v2.5.1)
- **icon.ico Yeniden Üretimi:** `build/appicon.png`'den `convert` + `icotool` ile 9 boyutlu ikon üretildi (16, 20, 24, 32, 40, 48, 64, 128 BMP; 256 PNG). Önceki dosyada tüm boyutlar PNG idi ve 48x48 yoktu; görev çubuğu boş sayfa gösteriyordu.
- **MSI İkonları:** `scripts/package_msi.sh` içine `<Icon>` öğesi, kısayollara `Icon=`/`IconIndex=` ve `ARPPRODUCTICON` eklendi; `msiinfo` ile Icon/Shortcut/Property tabloları doğrulandı.
- **Not:** Windows ikon önbelleği nedeniyle kurulumdan sonra görev çubuğundaki eski sabitlenmiş öğenin kaldırılıp yeniden sabitlenmesi gerekebilir.

### 30. Kapsamlı Sertleştirme: Veri Kaybı, Token Güvenliği, Eşzamanlılık ve SFTP/FTPS Kimlik Sabitleme (v2.5.0)
- **Atomik Yazım ve Parola Şifreleme (A):** Yeni `pkg/fsutil.WriteFileAtomic`; tüm yapılandırma, hesap ve token dosyaları atomik ve 0600 yazılıyor. Şifreleme hatasında parola düz metne düşmüyor, bozuk `.master_key` korunuyor.
- **OAuth ve Token Güvenliği (B, D2):** Token yalnızca kesin `invalid_grant` yanıtında, yalnızca varsayılan hesabın token'ı için siliniyor; motorlar ve Gmail motoru hiçbir koşulda token silmiyor. OAuth geri dönüş adresi sertleştirildi; bozuk/okunamayan `accounts.json` korunuyor.
- **NCommander Veri Güvenliği (C):** Taşımada kaynak yalnızca MD5 eşitliği kanıtlanınca siliniyor; mükerrer dosya temizliği MD5'siz silmiyor; eksik indirme reddediliyor; rename ad doğrulaması, atomik F4 kaydı, önizleme ve zip boyut sınırları, özel geçici açma klasörü, arşiv CLI `--` ayracı.
- **App Eşzamanlılık ve Hesap Değişimi (D):** `authMu → engineMu → stateMu` kilit düzeni; çalışan motor asla değiştirilmiyor; hesap değişiminde/yeniden yetkilendirmede tüm motorlar yeni servise geçiyor (`UpdateService`); güvenli `emit`; Drive klasör birleştirme yalnızca boş klasörü çöpe atıyor.
- **SFTP/FTPS TOFU (E):** `known_hosts.json`; ilk bağlantıda kayıt, değişimde `[HOSTKEY_MISMATCH]` reddi; CA→self-signed düşüşü engelleniyor; arayüzde güvenli onay penceresi (Enter onaylamaz) ve `NCTrustKnownHost` ile yalnızca gösterilen parmak izine güven.
- **Depo Hijyeni (F):** Deb paket ikilisi git takibinden çıkarıldı.
- **Kalite Güvencesi:** Her paket önce-kırmızı-sonra-yeşil testlerle uygulandı; kök paket testleri gerçek kimlik bilgilerinden izole (`TestMain`). `go test -race -count=3 ./...` yeşil; 7 sertleştirme commit'inin her biri tek başına derleniyor ve testleri geçiyor. Bağımsız son incelemede bulunan 15 bulgu düzeltildi.

### 29. NCommander Mimari Sertleştirme, Veri Güvenliği ve Yarış Durumu (Race Condition) Gidermeleri (v2.4.2)
- **LocalFileSource Güvenli Silme (R1):** `LocalFileSource.Delete` içindeki `os.RemoveAll` kaldırılarak `isRootOrVolume` sınır koruması, `os.Lstat` ve özyinelemesiz `os.Remove` mekanizmasına geçildi; tek dosya silme sırasında dolu klasör veya kök disklerin silinmesi kesin olarak engellendi.
- **Drive Sunucu Tarafı Kopya/Taşıma İzolasyonu (R2):** Üzerine yazma çakışmalarında mükerrer dosya oluşturan `Files.Copy` atlatılarak doğrudan `Update` akışına yönlendirildi; sunucu tarafı transferlerde isim rezervasyonu sağlandı ve `ErrSourceCleanupFailed` tipi tanımlanarak ikinci kopya oluşturan hatalı yedek akışlar kapatıldı.
- **Google Native Dosyaları (Docs/Sheets) Çöp Kutusu Garantisi (R3):** Google Docs, Sheets, Slides ve Drawings taşınırken kalıcı `Files.Delete` yerine `Trashed: true` ile Drive çöp kutusuna taşınması sağlandı.
- **Goroutine Defer Yarış Durumunun Kapatılması (R4):** `StartTransfer` motor durumu temizliği normal çıkış yollarında `finishLocked()` ile `e.mu` kilidi altında atomik hale getirildi; goroutine `defer`'ı yalnızca panik kurtarma durumuna sınırlandırılarak sonraki transferlerin durumunu ezmesi önlendi.
- **Önizleme Akışı Veri Yarışı Giderimi (R5):** `recordStreamPreviewItem` fonksiyonundaki `activeJobID` kilitsiz okuması kaldırılarak tüm senkronizasyon `streamPreviewMu` altına toplandı.
- **Thread-Safe Servis Erişimi (R6):** `gdrive_source.go` içerisindeki tüm doğrudan `s.srv` erişimleri anlık snapshot alan thread-safe `s.Service()` getter metoduna geçirildi.
- **Atomik Listeleme İndeksi (R7):** `List()` sayfalama tamamlanmadan indeks kaydedilmiyor; yarım kalan sayfalarda önbelleğin ezilmesi ve `Pending` rezervasyonların silinmesi önlendi.
- **Case-Sensitive Drive İndeksi (R8):** Drive klasör indeksinden `strings.ToLower` kaldırılarak tam harf duyarlı eşlemeye geçildi; `Photos` ve `photos` gibi dosyaların bağımsız barınması sağlandı, belirsizlikte `ErrAmbiguous` yönetimi kuruldu.
- **Benzersiz İsim Rezervasyonu (R9):** `NameReserver` arayüzü tanımlandı, Drive kaynağı ve `TransferEngine` ile entegre edildi. `generateUniqueName` aday adları atomik rezerve ederek context (`WithReservedTarget`) üzerinden iletti ve eşzamanlı worker çarpışmaları engellendi.
- **Kalite Güvencesi:** 143 test fonksiyonu, 235+ assertion ile ThreadSanitizer (`go test -v -race`) altında 0 race condition ile %100 doğrulandı; `teamwork_victory_auditor` tarafından bağımsız VICTORY CONFIRMED onayı verildi.

### 28. NCommander FIFO İş Kuyruğu, Çapraz Sekme Koordinasyonu ve Veri Güvenliği Sertleştirme (v2.3.0)
- **NCommander FIFO Job Queue (İş Kuyruğu):** TransferEngine içine sıralı FIFO iş kuyruğu mimarisi eklendi; kullanıcı arka arkaya F5/F6 tetiklediğinde işlem reddedilmez, sıraya alınır ve önceki iş bitince sıradaki işlem otomatik olarak yürütülür.
- **İlerleme Kartı ve Kuyruk Rozeti:** `tabNCommander.js` üzerinde yeni transferler kartı sıfırlamaz, sırada bekleyen işlem sayısı (`[📋 Kuyrukta: +N]`) kart ve durum rozetlerinde dinamik olarak yansıtılır.
- **Paylaşımlı Global RateLimiter:** `App` seviyesinde tekil `globalRateLimiter` oluşturularak `SyncEngine`, `UploadEngine` ve `TransferEngine` ile paylaşıldı. Hız kuralı tüm sekmelerde merkezi ve kilitlenmesiz olarak yürütülür.
- **Çapraz Sekme Drive Önbellek İptali:** `uploadEngine`, `dedupEngine` veya `gmailEngine` tamamlandığında `NCommander` Drive önbellekleri (`InvalidateAllGDriveCaches`) otomatik geçersiz kılınır.
- **Veri Güvenliği ve Atomik İndirme:**
  - `Remote ➔ Local` akışlarında `.gdrivetools-tmp-*` geçici dosyası ve atomik `os.Rename` kullanılarak hedef dosya ezilmeleri önlendi.
  - `MergeDuplicateFolders` ve `DeduplicateFilesInDirectory` meşguliyet kontrolleri `CompareAndSwap` atomik korumasına alındı.
  - MD5 hesaplama hatasında dosya silme kusuru giderildi; dosya korunarak işlem atlandı.
  - Aktif işlem varken Google Drive varsayılan hesap değişimine karşı atomik koruma (`IsAnyOperationRunning`) eklendi.
- **Google Drive Derleme Aynalama Entegrasyonu:** Derleme sonrasında `build/bin/` içeriklerinin otomatik Google Drive (`GDriveTools/build/bin/` ID: `scripts/drive_ids.local.env`) klasörüne senkronize edilmesi için `scripts/sync_build_to_drive.py` geliştirildi ve derleme betiklerine bağlandı.

### 27. 10 Gbps Hız Desteği, Dinamik Bellek Havuzları ve 32 Worker Ölçekleme (v2.2.2)
- **Kilit-Serbest (Lock-Free) Sınırsız Hız:** `pkg/gdrive/ratelimit.go` içerisinde `MaxSpeedMBps == 0` durumunda mutex ve atomic sayıcıları devre dışı bırakan sıfır ek yüklü doğrudan akış.
- **Büyük Paket Deadlock Çözümü:** `count > maxBurst` durumlarında token kovasının kilitlenmesini önleyen dilimleme (slicing) mantığı.
- **Hafıza Havuzu (1 MB `sync.Pool`):** GC baskısını ve bellek tüketimini önleyen 1 MB'lık dinamik tampon havuzu.
- **Google Drive Chunk & Worker Ölçekleme:** 512 MB bellek sınırı dahilinde 64 MB'a kadar uyarlanabilir yükleme parçaları ve 32 paralel worker desteği.
- **0 - 10.000 MB/s Hız Denetimi:** Arayüzde parçalı slider ve doğrudan tıklanabilir sayısal giriş; transfer anında dinamik hız değişimi (`SetMaxSpeedMBps`).

### 26. NCommander Canlı İlerleme, Tarayıcı Kuyruğu ve UX İyileştirmeleri (v2.2.1)
- **Unblocked Scanner Queue:** Tarayıcı kanal kuyruk kapasitesi `4096`'dan `131072`'ye çıkarılarak büyük dizin ağaçlarında anında toplam dosya ve MB keşfi sağlandı.
- **Hibrit İlerleme Yüzdesi (%):** Tarama devam ederken ve dosyalar kopyalanırken progress bar'ın gerçek durumu canlı yansıtması sağlandı.
- **Canlı Konsol `#sync-status` Rozeti:** NCommander operasyonları sırasında alt paneldeki durum rozetinin güncel kalması sağlandı.
- **Linux Sürücü Butonları:** `/m`, `/h` kısaltmaları yerine `/ (Kök)`, `🏠 user`, `💾 DATA` gibi açıklayıcı etiketler tanımlandı.

### 25. v2.0 Streaming TransferEngine & Veri Kaybı Önleme Mimarisi (v2.2.0)
- **Authoritative Singleflight Folder Index:** Google Drive'da paralel worker'ların aynı klasörü mükerrer oluşturmasını engelleyen tekil uçuş dizini.
- **Fail-Closed Stat:** Ağ/API hatalarında dosyanın yok sayılmasını önleyen hata fırlatma sözleşmesi.
- **Güvenli Taşıma (OpMove):** Bulut yüklemesi tamamlandıktan sonra MD5 veya boyut doğrulanmadan kaynak yerel dosya asla silinmez.
- **Atomik İndirme:** `.gdrivetools-tmp-*` uzantısıyla geçici indirme ve başarı anında atomik taşıma.
- **Boş Dizin Temizliği:** Taşıma sonrası kaynak dizin ağacındaki boş klasörlerin güvenle temizlenmesi (`RemoveEmptyDirectory`).

### 24. Linux Ortamında Pencere Minimize İyileştirmesi ve Tray Desteği Kontrolü (v2.0.16)
- **Kök Neden:** `MinimizeToTray = true` açıkken pencere minimize edildiğinde arka plan döngüsü `runtime.WindowHide()` çağırarak pencereyi masaüstünden tamamen gizliyordu. Windows'ta Win32 API ile saatin yanına tepsi simgesi konurken, Linux'ta yerel tepsi simgesi bulunmadığı için pencere tamamen kayboluyordu.
- **Platform Kontrollü `HasTraySupport()`:** `pkg/tray/tray_windows.go` (`true`) ve `pkg/tray/tray_stub.go` (`false`) modüllerine `HasTraySupport()` eklendi.
- **Güvenli Minimize:** `app.go` içerisindeki arka plan gizleme izleyicisi ve `MinimizeToTray()` metodu sadece yerel tepsi desteği olan platformlarda (`Windows`) `WindowHide` yapacak şekilde güncellendi. Linux ortamında pencere minimize edildiğinde işletim sisteminin standart görev çubuğu / panelinde simge olarak kalması ve tıklandığında anında geri açılması sağlandı.

### 23. Bağımsız Dağıtım (Zero-Config Standalone Bootstrap) & İlk Kurulum Rehberi (v2.0.15)
- **Tek Başına Çalışabilir Dağıtım (`BootstrapEnvironment`):** Uygulama (`GDriveTools.exe` veya Linux ikilisi) hiçbir yan dosya veya klasörün bulunmadığı tertemiz bir dizine kopyalanıp çalıştırıldığında:
  1. `lang/` klasörü ve gömülü (embed) 9 dil JSON dosyası (`tr`, `en`, `de`, `fr`, `es`, `ru`, `ar`, `fa`, `el`) diske otomatik çıkartılır. Yapılandırma yoksa varsayılan dil **Türkçe (`tr`)** olarak seçilir.
  2. `logs/` klasörü ve ilk çalışma günlüğü log dosyası anında oluşturulur.
  3. `tokens/` klasörü gelecekteki OAuth jetonları için hazır edilir.
- **İnteraktif İlk Kurulum Rehberi Modalı (`#modal-credentials-guide`):**
  - Uygulama ilk açılışta `credentials.json` veya kayıtlı hesap/jeton bulamazsa kullanıcıyı karşılayan 3 adımlı kurulum rehberini otomatik açar.
  - **1. Adım:** "🌐 Google Cloud Console'u Aç" butonu ile tek tıkla API & OAuth istemcisi oluşturma ekranına yönlendirir.
  - **2. Adım:** "📁 credentials.json Dosyasını Seç & İçe Aktar" butonu ile seçilen dosyayı doğrular, geçerliyse çalışma dizinine kaydeder ve durum rozetini günceller. İstenirse "📂 Klasörü Aç" butonu ile dosya yöneticisinde çalışma dizinini açar.
  - **3. Adım:** "☁️ Google Hesabı Ekle" butonu ile OAuth yetkilendirmesini başlatır.
  - **Sürekli Erişim:** İhtiyaç duyulduğunda hem üst başlık çubuğundaki **"❓ Kurulum Rehberi"** butonundan hem de Ayarlar modalından rehber yeniden görüntülenebilir.
  - **Çevrimdışı / NCommander Kullanımı:** Google hesabı bağlamadan da yerel diskler ve FTP/SFTP arasında dosya yöneticisi olarak çalışabilmesi için "Daha Sonra / Çevrimdışı Kullan" seçeneği sunulmuştur.

### 22. Akıllı FXP (FTP'den FTP'ye Doğrudan Sunucu Transferi) ve Otomatik Yedek Akış (v2.0.14)
- **0 KB İstemci Kotası (Doğrudan Sunucudan Sunucuya):** `pkg/ncommander/ftp_fxp.go` modülü geliştirildi. İki FTP sunucusu arasında dosya kopyalama/taşıma yapılırken istemci bilgisayarı aradan çıkarıp doğrudan `PASV` + `PORT` + `STOR` + `RETR` ile sunucular arası yüksek hızlı aktarım sağlandı.
- **Akıllı NAT & Public IP Çözümleme:** Hedef sunucunun yerel/özel NAT IP dönmesi durumunda profil ana makinesinin genel (public) IP adresi otomatik çözümlenerek `PORT` komutuna enjekte edilir.
- **Şeffaf Güvenlik Geri Düşüşü (Automatic Fallback):** Sunuculardan birinde FXP / Anti-Bounce güvenlik kısıtlaması (`500 Illegal PORT`, `501 Foreign address`) olması durumunda aktarım hata vermeden sessizce güvenli yerel disk tamponu (`spoolCopyRemoteToRemote`) akışına geri düşer ve transferi tamamlar.

### 21. FTP ↔ Google Drive ve Uzak-Uzak Aktarımlarında Güvenilir Spool Tamponu & Chunking (v2.0.13)
- **Kök Neden & Donma Sorunu:** FTP'den Google Drive'a kopyalama yaparken doğrudan `io.Pipe` üzerinden iki ağ soketinin kilitlenmesi durumunda; Google Drive API'nin HTTP istek aralıkları (backoff/throttling) veya parçalı yükleme (resumable chunk) adımları sırasında FTP veri soketinin beklemesi nedeniyle FTP sunucularının boşta kalma zaman aşımına (`421 Timeout`) uğraması ve Drive SDK'nın seek edilemeyen boru akışında başarısız chunk'ı yeniden deneyemeyip donup kalması problemi çözüldü.
- **Akıllı Spool Tampon Mekanizması (`spoolCopyRemoteToRemote`):** `pkg/ncommander/operations.go` içerisine iki uzak uç nokta (FTP ↔ GDrive, SFTP ↔ GDrive vb.) arasındaki aktarımlar için geçici disk tamponu eklendi. Dosya FTP'den tam hat hızıyla indirilip FTP bağlantısı derhal serbest bırakılır; ardından Google Drive'a 8MB'lık standart yeniden denenebilir (resumable) parçalarla yüklenir.
- **Lokal Doğrudan Giriş/Çıkış Optimizasyonu:** `Local -> Remote` aktarımlarda doğrudan `os.Open`, `Remote -> Local` aktarımlarda doğrudan `os.Create` kullanılarak boru ve tampon maliyeti sıfırlandı.
- **Google Drive Parçalı Yükleme (8MB Resumable Chunk):** `pkg/ncommander/gdrive_source.go` içerisindeki `Upload` metoduna `googleapi.ChunkSize(8*1024*1024)` desteği eklenerek büyük dosyalarda kesintisiz ve hataya dayanıklı aktarım sağlandı.
- **BackoffTransport Akış İyileştirmesi:** `pkg/gdrive/backoff.go` içerisinde yalnızca JSON üstveri isteklerinin gövdesi tamponlanacak şekilde sınırlandırıldı, medya akışlarının gereksiz bellek tüketmesi önlendi.

### 20. FTP Eşzamanlı Bağlantı Havuzu & Socket Karışmasını Önleme (v2.0.12)
- **Kök Neden:** FTP protokolü (RFC 959), port 21 kontrol soketinde durum korumalı (stateful) ve ardışıl (sequential) çalışır. NCommander transfer motoru 6 paralel iş parçacığı (worker) ile dosya yüklemeye başladığında, hepsi aynı anda tek bir `*ftp.ServerConn` kontrol soketine `STOR`, `MKD`, `CWD` komutları gönderdiği için soket senkronizasyonu bozulup bağlantı sunucu tarafından kapatılıyor (`use of closed network connection`) idi.
- **FTP Bağlantı Havuzu (Connection Pool):** `pkg/ncommander/ftp_source.go` içerisine thread-safe, 10 bağlantıya kadar dinamik ölçeklenen `pool chan *ftp.ServerConn` mekanizması eklendi.
- **İzole & Güvenli Aktarım:** Her iş parçacığı (`Upload`, `Download`, `List`, `CreateDirectory` vb.) havuzdan kendine özel bir bağlantı edinir (`acquireConn`) ve işlem bittiğinde bağlantıyı test ederek havuza iade eder (`releaseConn`). Ağ veya soket hatası alan bağlantılar havuzdan güvenle temizlenir.

### 19. Google Drive İstek Hızı Düzenleyici & Burst Pacing (v2.0.11)
- **25ms Mikro İstek Aralığı (Throttling / Pacer):** `pkg/gdrive/backoff.go` içerisine `pace(ctx)` metodu ve thread-safe `lastRequestMu` mekanizması entegre edildi. Seri/eşzamanlı istekler arasındaki ani tepe (burst spike) noktaları 25ms seviyesinde dengelenerek Google'ın ani hız sınırına takılma riski sıfırlandı.
- **Context İptal Desteği:** Pacing sırasında kullanıcı işlemi iptal ettiğinde bekleme anında sonlandırılır.

### 18. Google Drive TTL Önbelleği & Ön Ekli Temizleme (v2.0.10)
- **10 Dakikalık TTL Destekli RAM Önbelleği:** `pkg/ncommander/gdrive_source.go` içerisine süreli (`folderCacheEntry`, `GetFolderCache`, `SetFolderCache`) bellek yapısı kuruldu.
- **Ön Ekli Hiyerarşik Temizleme (Prefix Invalidation):** Bir klasör silindiğinde, adı değiştirildiğinde veya taşındığında o klasör ve altındaki tüm yollar önbellekten otomatik olarak temizlenir.
- **Mükerrer Sorguların Sıfırlanması:** Dizin listeleme sırasında taze gelen tüm Drive ID'leri önbelleğe kaydedilerek `ResolveFolderID` için Google'a yapılan mükerrer `Files.List` sorguları engellendi.

### 17. Google Drive Klasör Özelliklerinde İsteğe Bağlı (On-Demand) Hesaplama (v2.0.09)
- **Drive API Kotasını Koruyan Buton Mekanizması:** NCommander'da Google Drive klasör özelliklerinde açılışta derin otomatik tarama kaldırıldı; yerine "İçerik" satırına şık bir "Hesapla" butonu eklendi.
- **Tek Butonla Boyut ve İçerik Senkronizasyonu:** Kullanıcı butona bastığında klasörün toplam boyutu ve alt dosya/klasör sayısı tek bir asenkron taleple hesaplanıp güncellenir.
- **Lokal Klasörler:** Yerel diskte kota kısıtı olmadığı için anlık otomatik hesaplama devam eder.

### 16. Google Drive İstek Sınırı (403 userRateLimitExceeded) Otomatik İyileştirme (v2.0.08)
- **403 Rate Limit Tespiti & Exponential Backoff:** `pkg/gdrive/backoff.go` içerisindeki `BackoffTransport` modülüne Google API'nin döndürdüğü `HTTP 403 (userRateLimitExceeded, rateLimitExceeded, quotaExceeded)` yanıtlarını otomatik yakalayıp 1-32 sn üstel geri çekilme (exponential backoff & jitter) ile şeffaf olarak yeniden deneme yeteneği eklendi.
- **POST/PUT Request Body Tamponlaması:** Klasör oluşturma, taşıma ve yeniden adlandırma gibi POST/PATCH isteklerinde yeniden deneme sırasında request body'nin güvenle tekrar okunabilmesi sağlandı.
- **Kullanıcı Dostu Hata Mesajları:** NCommander ve genel arayüzde olası kota/yoğunluk durumlarında teknik hata kodları yerine anlaşılır Türkçe bilgilendirme sağlandı.

### 15. Google Drive Sıkıştırılmış Paketleri İndirmeden İnceleme (v2.0.07)
- **Doğrudan Buluttan Range Reader (HTTP Range 206):** `pkg/ncommander/archive_remote.go` modülü geliştirildi. Google Drive API `Files.Get().Header().Set("Range", ...)` üzerinden dosyayı tamamen indirmeden yalnızca başlık/dizin bloklarını talep eden `gdriveRangeReaderAt` mekanizması kuruldu.
- **ZIP/JAR/APK Merkezi Dizin Okuma:** ZIP dosyalarının sonundaki Central Directory tablosu ~few KB HTTP Range ile okunarak tüm dosya/klasör listesi, sıkıştırılmamış toplam boyut ve sıkıştırma oranı hesaplandı.
- **RAR5/RAR4 Uzaktan Başlık Taraması:** Google Drive'daki RAR paketlerinin ilk 512KB'lık başlık bölgesi Range ile alınıp Pure Go parser ile indirmeden içerdiği dosyalar ve klasörler başarıyla listelendi.
- **Özellikler Penceresi Entegrasyonu:** `pkg/ncommander/properties.go` içerisindeki `getGDriveItemProperties` Google Drive paneliyle tam uyumlu hale getirildi.

### 14. RAR5, Sınırsız Arşiv Listesi ve Google Drive Medya Metaverisi (v2.0.06)
- **RAR5 ve RAR4 Geliştirmesi:** `pkg/ncommander/archive_inspector.go` içerisine Pure Go RAR5 (`0x52 0x61 0x72 0x21 0x1A 0x07 0x01 0x00`) başlık ayrıştırıcısı (VINT, CRC32, HEAD_FILE), RAR4 Türkçe ve Unicode ad çözümlemesi ve 7z/unrar/WinRAR CLI yedek yolu entegre edildi.
- **Sınırsız Arşiv Dosya Listesi:** 10 dosya sınırlaması kaldırılarak arşivdeki tüm dosyaların/klasörlerin listelenmesi ve dikey kaydırılabilir (scrollable) arayüz kutusu sağlandı.
- **Google Drive Doğrudan Medya Metaverisi:** `pkg/ncommander/properties.go` içerisindeki `getGDriveItemProperties` sorgusuna `imageMediaMetadata` ve `videoMediaMetadata` eklendi. Drive'daki görsel boyutları (piksel) ile video çözünürlüğü ve video süresi dosyayı indirmeye gerek kalmadan doğrudan sunucudan alınıp gösterildi.

### 1. Go Modülü ve Bağımlılıklar
- `go.mod` dosyası standart Go sürümleri (Go 1.22+) ile uyumlu hale getirildi.
- `go mod tidy` çalıştırıldı ve tüm bağımlılıklar Linux & Windows uyumlu olarak kilitlendi.

### 2. Dosya Gezgini (NCommander) Sürücü ve Kök Listeleme
- `pkg/ncommander/local_source_windows.go`: Windows `kernel32.dll` ve mantıksal sürücü (`C:\`, `D:\`) kodları `//go:build windows` altına izole edildi.
- `pkg/ncommander/local_source_unix.go`: Linux Mint için dosya sistemi kökü (`/`), ev dizini (`~`), bağlı harici diskler (`/media/$USER/*`, `/mnt`) listelemesi `//go:build !windows` ile eklendi.
- `local_source.go`, `gdrive_source.go`, `ftp_source.go`, `sftp_source.go`: Dosya ve URL açıcılar Linux (`xdg-open`), Windows (`cmd /c start`) ve macOS (`open`) için dinamik hale getirildi.

### 3. Masaüstü Bildirimleri & Sistem Tepsisi
- `pkg/tray/tray_stub.go`: Linux Mint masaüstü ortamında `notify-send` ile yerel balon bildirimleri gösterimi sağlandı.

### 4. Gmail Headless Tarayıcı Tespiti
- `pkg/gmail/attachments.go`: Linux üzerindeki Chrome, Chromium, Brave, Edge yolları ve `PATH` araması eklendi.

### 5. Otomasyon ve Kurulum Betikleri
- `scripts/setup_linux.sh`: Linux Mint / Ubuntu'da `golang`, `libgtk-3-dev`, `libwebkit2gtk-4.1-dev`, `build-essential`, `nodejs`, `npm`, `wails` kuran tek komutluk script.
- `scripts/bump_version.sh`: Linux için Conventional Commits sürüm artırma betiği.
- `scripts/build_linux.sh`: Linux Mint için `-tags webkit2_41` ile derleme betiği.
- `scripts/build_windows.sh`: Linux üzerinden Windows `.exe` çapraz derleme (cross-compilation) betiği.
- `scripts/build_all.sh`: Hem Linux hem Windows sürümlerini tek seferde derleyen betik.
- `build/linux/GDriveTools.desktop`: Linux Mint menüsü için masaüstü başlatıcı kısayolu.
- `Makefile`: İşletim sistemini algılayıp Windows'ta PowerShell, Linux'ta Bash çalıştıran hibrit yapı.

### 6. Testler ve Doğrulama
- Tüm birim testler (`pkg/ncommander`, `pkg/config`, `pkg/tray`, `pkg/gdrive`, `pkg/gmail`, `app_test.go`) **%100 başarıyla** geçti.
- **Linux Derlemesi:** `build/bin/GDriveTools` (21 MB) başarıyla üretildi.
- **Windows Derlemesi:** `build/bin/GDriveTools.exe` (22 MB) başarıyla üretildi.
- **Canlı Geliştirme (wails dev):** Linux Mint Cinnamon ekranında hot-reload ile test edildi.

### 7. Android Platform Genişletmesi (Capacitor + Web + Gradle)
- **Mobil Arayüz & Dokunmatik Uyumluluk:** `frontend/src/style.css` mobil medya sorguları (@media <= 768px), kaydırılabilir sekmeler, minimum 44px dokunmatik hedefler ve NCommander için akıllı tek panel geçiş düğmesi (`btn-nc-mobile-left`, `btn-nc-mobile-right`) eklendi.
- **Capacitor Altyapısı:** `@capacitor/core`, `@capacitor/cli`, `@capacitor/android` entegre edildi. `frontend/capacitor.config.json` yapılandırıldı ve `npx cap add android` ile tam Gradle projesi (`frontend/android/`) üretildi.
- **Çift Modlu Platform Köprüsü (`platformAdapter.js`):** Wails masaüstü (`window.go`, `window.runtime`) ile Android ortamı arasında şeffaf algılama ve polyfill sağlandı. Masaüstü kodları bozulmadan Android/Web üzerinde güvenle çalışabilirlik garanti altına alındı.
- **Android Depolama ve Ağ İzinleri:** `AndroidManifest.xml` içerisine `INTERNET`, `ACCESS_NETWORK_STATE`, `MANAGE_EXTERNAL_STORAGE`, `READ_EXTERNAL_STORAGE`, `WRITE_EXTERNAL_STORAGE`, `POST_NOTIFICATIONS` ve `requestLegacyExternalStorage="true"` eklendi.
- **Derleme Otomasyonu:**
  - `scripts/build_android.ps1` (Windows PowerShell)
  - `scripts/build_android.sh` (Linux Mint / Bash)
  - `Makefile` içerisine `make build-android` hedefi eklendi.
### 8. Karşılaştırma & Fark Analizi Arayüz İyileştirmesi ve Çift Platform Derlemesi
- **Karşılaştır Sekmesi Düzeni:**
  - Yerel Klasör ve Google Drive Klasörü bölümleri aynı satırda %50 - %50 eşit paylaşıma getirildi.
  - "Drive'dan Değiştir / Seç..." butonu sadeleştirilerek "Gözat..." yapıldı.
  - "🧹 Ekranı Temizle" ve "🔍 Karşılaştır & Fark Bul" butonları alt satıra ve sağa yanaşık hizalandı.
### 9. NCommander Google Drive Benzersiz ID Seçim Düzeltmesi
- **Problem:** Google Drive mimarisinde aynı isimde birden fazla klasör/dosya bulunabilmesi sebebiyle, NCommander'da bir klasöre tıklandığında aynı ada sahip diğer tüm klasörlerin de seçili hale gelmesi sorunu giderildi.
- **Çözüm:** `frontend/src/modules/tabNCommander.js` içerisinde `getEntryKey(entry)` yardımcı fonksiyonu tanımlandı. Google Drive öğeleri için `gdrive:drive_id` benzersiz anahtarı kullanılarak tıklama, çift tıklama, Shift/Ctrl çoklu seçim, sağ tık bağlam menüsü, desen seçimi ve tersine çevirme işlemlerinin bağımsız çalışması sağlandı.

### 10. Tüm Arayüz ve Tema Ayarlarının config.json Dosyasına Taşınması
- **Amaç:** Linux (WebKit2GTK) ve Windows (WebView2) webview motorlarının yerel `localStorage` belleklerinin birbirinden bağımsız olması sebebiyle oluşan tema/ayar farklılıklarını önlemek.
- **Uygulanan Değişiklikler:**
  - `pkg/config/config.go`: `AppConfig` yapısına `nc_theme`, `nc_theme_slots`, `nc_column_config`, `nc_conflict_mode`, `drive_tree_sort_order` ve `log_height` alanları eklendi.
  - `frontend/src/modules/tabNCommander.js`: NCommander aktif teması, 5 özel kayıt slotu, sütun genişlik/görünürlük yapılandırmaları ve çakışma modu `state.config` üzerinden okunup kaydedilecek şekilde bağlandı.
  - `frontend/src/modules/logger.js`: Log konsolu yükseklik boyutu `config.json` ile eşitlendi.
  - `frontend/src/modules/settings.js`: `autoSaveConfig()` mekanizması tüm bu UI tercihlerini otomatik olarak `config.json` dosyasına yazacak şekilde genişletildi.
- **Sonuç:** Hem Linux hem de Windows sürümleri aynı `config.json` dosyasını okuyarak tamamen aynı tema ve arayüz ayarlarıyla açılır.

### 11. Anında Durdurma (Cancel Context), Güvenli Kapatma Uyarısı ve Başlangıç/Bitiş Logları
- **Sorun:** Çoklu iş parçacıklı yükleme/indirme sırasında (örneğin 10 worker) "Durdur" butonuna basıldığında aktif HTTP transferinde olan worker'ların hemen sonlanmaması ve pencere sağ üstteki "X" butonundan kapatıldığında arkadaki işlemler hakkında uyarı verilmeden kapanması.
- **Çözüm:**
  - **İptal Context'i (Cancel Context):** `UploadEngine` ve `SyncEngine` bileşenlerine `activeCancel context.CancelFunc` ve `activeFiles sync.Map` eklendi. "Durdur" butonuna tıklandığında aktif HTTP istekleri `activeCancel()` ile anında iptal edilir ve çalışan iş parçacıkları dosya isimleriyle birlikte loglanır.
  - **Pencere Kapatma Koruması (OnBeforeClose):** `app.go` ve `main.go` içerisine `OnBeforeClose` kancası entegre edildi. Arka planda aktif bir işlem varken pencere kapatılmak istendiğinde kullanıcıya onay diyaloğu (`Kapat` / `Vazgeç`) gösterilir. Kullanıcı "Kapat" derse tüm motorlar durdurulup çıkış yapılır, "Vazgeç" derse kapatma engellenir.
  - **Başlangıç ve Bitiş Logları:** Yükleme, indirme, kopyalama, taşıma ve silme işlemlerinde hem ekranda hem de disk loglarında başlangıç (`🚀 Başladı: dosya adı (boyut)`) ve bitiş (`✅ Tamamlandı: dosya adı (süre)`) açıkça loglanır.


### 12. İşlem Barlarında Responsive Dosya/Klasör İsmi Gösterimi (Dinamik Ortadan Kısaltma)
- **Talep:** İndirme, Yükleme, Gmail ve NCommander işlem barlarındaki "İşleniyor: [dosya/klasör adı]" alanlarında ekranda yeterli yer varsa tam ismin gösterilmesi; yer daraldığında ise ortadan `"..."` eklenerek (`Dosyaismi...falandır.ext`) dinamik olarak sığdırılması.
- **Uygulama:**
  - `frontend/src/modules/state.js`: `fitDisplayNameToWidth(text, maxPixelWidth, fontStyle)` ve `setProgressFileText(element, fullText, prefix, suffix)` fonksiyonları geliştirildi. HTML5 Canvas `measureText` API'si ve ikili arama (binary search) ile konteynerin piksel genişliğine göre ortadan dinamik kısaltma sağlandı.
  - Pencere boyutu değiştiğinde (resize) tüm aktif progress barlarının metinlerinin anında otomatik yeniden hesaplanması sağlandı.
  - `frontend/src/style.css`: `.progress-file-info` ve `.nc-op-file-info` içerisindeki sabit `max-width: 450px` sınırlamaları kaldırıldı; `flex: 1 1 auto; min-width: 0;` ile tam duyarlı hale getirildi.
  - `main.js`, `tabDownload.js`, `tabUpload.js`, `tabGmail.js`, `tabNCommander.js` dosyalarındaki tüm işlem barları `setProgressFileText` mekanizmasına bağlandı ve `title` özniteliğiyle üzerine gelindiğinde tam yolun daima okunabilmesi sağlandı.

### 13. Akıllı Atla (Smart Skip) İçin MD5 Hash Doğrulaması ve Otomatik Numaralandırma
- **Sorun:** Dosya adı ve boyutu aynı olmasına rağmen Google Drive veya farklı ortamlarda yükleme tarihi/değiştirilme tarihi farklı olan dosyaların Akıllı Atla modunda gereksiz yere baştan yüklenmesi.
- **Çözüm ve Mimari:**
  - `pkg/ncommander/operations.go`: `ConflictSmartSkip` moduna iki aşamalı akıllı doğrulama eklendi:
    1. **Hızlı Geçiş:** Boyut ve Tarih (±2 sn toleransla) aynıysa anında 0 ms ile atlanır.
    2. **MD5 Doğrulaması:** Boyut aynı ancak Tarih farklı ise Google Drive'ın hazır `md5Checksum` değeri ile yerel dosyanın MD5 hash'i karşılaştırılır.
       - **MD5 Aynıysa:** İçeriğin birebir aynı olduğu kesinleşir; transfer atlanır (Move/F6 işleminde yereldeki kaynak dosya güvenle silinir).
       - **MD5 Farklıysa:** Boyut ve isim aynı olsa dahi içerik farklı olduğu için hedefteki dosyanın ezilmesini önlemek amacıyla hedefte otomatik `(1)` şeklinde numaralandırılarak (`dosya (1).mp4`) aktarılır.
  - `pkg/gdrive/upload.go` ve `pkg/gdrive/sync.go`: Ana Yükleme ve İndirme motorlarındaki `smart_skip` mantığı da aynı MD5 doğrulama ve numaralandırma mimarisiyle güncellendi.
  - `pkg/ncommander/models.go` ve `gdrive_source.go`: `FileEntry` modeline `Md5Checksum` alanı entegre edildi.
  - `pkg/ncommander/operations_test.go`: Farklı tarihli ama aynı/farklı MD5 hash senaryolarını test eden kapsamlı birim testleri eklendi.

---

## 🚀 Hızlı Komutlar Özeti

```bash
# Canlı Geliştirme Modu (Hot-Reload):
wails dev -tags webkit2_41

# Linux İçin Derleme:
make build-linux

# Windows İçin Derleme (Linux üzerinden cross-compile veya yerel):
make build-windows

# Android Projesi Senkronizasyonu & APK Derleme:
make build-android
# veya PowerShell ile:
powershell -ExecutionPolicy Bypass -File ./scripts/build_android.ps1

# Android Projesini Android Studio ile Açma:
cd frontend && npx cap open android

# İki Masaüstü Platformunu Birden Derleme:
make build-all

# Testleri Koşturma:
make test
```
