# GDrive Araçları & NCommander (`v3.11.14`)

**🌐 Dil:** [English](README.md) · **Türkçe**

![Sürüm](https://img.shields.io/badge/s%C3%BCr%C3%BCm-v3.11.14-2563eb)
![Go](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)
![Wails](https://img.shields.io/badge/Wails-v2.15.0-df0000)
![Frontend](https://img.shields.io/badge/Frontend-Vite%205%20%7C%20Vanilla%20JS-646CFF)
![Kuyruk](https://img.shields.io/badge/Kuyruk-SQLite%20WAL-003B57?logo=sqlite&logoColor=white)
![Tünel](https://img.shields.io/badge/T%C3%BCnel-Tailscale%20tsnet%20%2B%20Cloudflare-4B32C3)
![Diller](https://img.shields.io/badge/%C3%87oklu%20Dil-9%20Dil%20(2140%20Anahtar)-10b981)
![Platform](https://img.shields.io/badge/Platform-Linux%20%26%20Windows-0f172a)
![Lisans](https://img.shields.io/badge/Lisans-MIT-green)

**GDrive Araçları & NCommander**, Go (`1.27`) ve Wails `v2.15` tabanlı; yerel disk, çoklu Google Drive hesabı, harici Drive paylaşım bağlantıları, FTP/FTPS/SFTP sunucuları, Gmail ekleri ve gömülü P2P/tarayıcı paylaşım sunucusu arasında yüksek hızlı, dayanıklı ve güvenli dosya yönetimi sunan hibrit masaüstü uygulamasıdır.

> **Hızlı Bağlantılar:**
> [📖 Temel Kullanım Kılavuzu](KULLANIM_KILAVUZU.md) · [🛡️ Uzman Kullanıcı ve Sistem Yöneticisi Kılavuzu](docs/UZMAN_KULLANIM_KILAVUZU.md) · [📝 Değişiklik Günlüğü (CHANGELOG)](CHANGELOG.md)

![NCommander Çift Panelli Dosya Yöneticisi](docs/img/ncommander_overview.png)

---

## Öne Çıkan Özellikler (`v3.11.14`)

### 1. NCommander Çift Panelli Dosya Yöneticisi & Seçimli Sekme Arayüzü
- **Sade Varsayılan Arayüz:** Açılışta **📁 NCommander** doğrudan ana ekran olarak gelir; **GDrive'dan Lokale**, **Lokalden GDrive'a**, **Karşılaştır & Fark Analizi** ve **Gmail Ek Kaydedici** sekmeleri varsayılan kapalıdır ve Ayarlar penceresinden isteğe bağlı olarak açılabilir veya sekme başlığına sağ tıklanarak (`🙈 Sekmeyi Gizle`) anında gizlenebilir.
- **Çoklu Kaynak Desteği:** Her iki panelde bağımsız olarak **Yerel Disk**, **Çoklu Google Drive Hesabı**, **`Benimle Paylaşılanlar` (Shared with Me)**, harici **Google Drive Paylaşım Linki (`gdrive_link`)**, **FTP / FTPS / SFTP** ve **NCShare P2P (`ncmagnet`)** kaynakları bağlanabilir.
- **ZIP Arşivi İçi Gezinme:** `.zip` arşivlerine çift tıklayarak klasör gibi açma, içindeki dosya/alt klasörleri seçip çıkarma veya karşıya kopyalama.
- **Klasik Norton Commander Klavye Akışı:** `F1–F10`, `Shift+F6` (yeniden adlandır), `Shift+F8` / `Shift+Del` (yerel kalıcı silme), `Ctrl+F3..F6` (sıralama), `Ctrl+J` / `Alt+Q` (kuyruk çekmecesi), `Alt+Enter` (özellikler), `Ctrl+D` (Frecency favori hızlı seçici), `*` / `+` / `-` ve `Shift+↑/↓` seçim kısayolları.
- **Türkçe-Duyarlı Wildcard Filtreleme:** `İ/ı/I/i`, `Ş/ş`, `Ğ/ğ`, `Ü/ü`, `Ö/ö`, `Ç/ç` karakterlerini normalize eden arama ve `*`, `?` desen eşleşmesi (`filterUtils.js`).
- **Güvenli Silme Modeli:** Yerel panellerde varsayılan silme (`Del` / `F8`) dosyaları işletim sistemi Çöp Kutusu'na gönderir (`SHFileOperationW` Windows'ta; `gio trash` + `.trashinfo` Linux'ta) ve Çöp Kutusu başarısız olursa kalıcı silmeye düşmez. Yerel panelde kalıcı silme (`Shift+Del` / `Shift+F8`) ise 6 iş parçacıklı paralel motor ve iptal düğmesi ile çalışır; Google Drive ve paylaşılan Drive linklerinde kalıcı silme tamamen kapalıdır.
- **F9 Birleşik Fark Listesi (`v3.8.0–v3.8.2`):** Tüm kaynaklar arasında paylaşımlı fark motoru; kopyalama, taşıma ve silme öncesi anlık görüntü (snapshot) doğrulaması ve tamamlanan ilerleme çubuklarını otomatik gizleme.
- **Alt+F7 Özyinelemeli Dosya Arama (`v3.9.0`):** Akışlı ağaç taraması, wildcard ve kayıtlı takma ad filtreleri, hızlı Google Drive araması, sonuçlardan doğrudan kopyalama/taşıma/silme ve konuma gitme.
- **Akıllı Sütun Genişliği Normalizasyonu:** `Paylaşan`, `Tür` veya `Boyut` sütunları gizlendiğinde boşa çıkan alan otomatik olarak `Ad` sütununa aktarılır (toplam her zaman `%100`, sürükleme sırasında alt sınır korumalı).

**İsteğe bağlı sekmeler:** NCommander'ın yanında dört görev sekmesi bulunur. Varsayılan olarak kapalıdırlar; **Ayarlar → Görünür Sekmeler** bölümünden açılabilir, sekme başlığına sağ tıklanarak yeniden gizlenebilirler.
- **GDrive'dan Lokale:** Seçilen Drive klasör ve dosyalarını yerel bir klasöre indirir ve eşler.
- **Lokalden GDrive'a:** Yerel klasörleri sürükle-bırak ve klasör içi seçimle Drive'a yükler.
- **Karşılaştır:** Yerel bir klasörü Drive klasörüyle yan yana koyar, farkları gösterir ve iki yönde eşitler.
- **Gmail Ek Kaydedici:** E-posta eklerini tarih, gönderen veya dosya türüne göre süzerek Drive'a kaydeder.

Bu sekmeler büyük hacimli işler için uygundur. Büyük bir indirme, yükleme ya da Gmail arşivlemesi kendi ilerleme çubuğuyla arka planda sürerken siz varsayılan Çift Panel ekranında çalışmaya devam edebilirsiniz.

### 2. NCShare P2P (`ncmagnet`) & Tarayıcı İndirme Linkleri (`Web Link`)
- **NCShare P2P (`ncshare://v1/`):** Yerel bir klasörü salt-okunur (`ro`), bırakma kutusu (`drop`) veya okuma/yazma (`rw`) izinleriyle, opsiyonel PIN ve TLS parmak izi doğrulamasıyla başka bir NCommander istemcisine açma, canlı misafir oturumlarını izleme ve tek tıkla bağlantıyı sonlandırma (Kick).
- **Tarayıcı İndirme Linkleri (`/d/<shareID>?t=<token>`):** Karşı tarafta hiçbir uygulama olmadan yalnızca tarayıcı üzerinden tek dosya veya klasör indirme:
  - Varsayılan **24 saat** geçerlilik ve **4 indirme** hakkı (1s–7g / Süresiz ve 1–10 / Süresiz seçenekleri, opsiyonel HMAC çerezli PIN koruması).
  - Klasör paylaşımlarında anlık **streaming ZIP (`/zip`)** veya alt klasör gezintisiyle tekil dosya (`/raw`) indirme.
  - **2 Saatlik Klasör Oturum Pasaportu (`ncw_sid_<shareID>`):** Klasörde birden fazla dosyayı tek tek indiren aynı tarayıcı oturumu yalnızca **1 hak** harcar; `4/4` dolduğunda yeni kişiler anında `410 Gone` alırken aktif oturum sahibi 2 saatlik penceresi bitene kadar kalan dosyaları indirebilir.
  - **Canlı Takip & 200 Kayıtlı Arşiv Yöneticisi:** Üst çubuktaki bağımsız düğmeden canlı linklerin indirme geçmişini (gerçek istemci IP'si, `+1 Hak` / `Oturum` etiketi, dosya, boyut, tarayıcı/OS) izleme, süre/hak uzatma, sonlandırma ve arşivden tek tıkla aynı link/token ile yeniden canlıya alma.
- **5 Kademeli Akıllı Ağ ve Tünel Mimarisi:**
  1. Gömülü `tsnet` ile **Tailscale Funnel** (birden fazla eşzamanlı paylaşım için ortak referans sayaçlı `:443` HTTPS reverse proxy)
  2. Otomatik **Cloudflare Tunnel** (`trycloudflare.com` Quick Tunnel veya Named Tunnel token)
  3. **SSH Tüneli**
  4. **DDNS (`ncshare_public_host`) + UPnP IGD** otomatik port yönlendirme
  5. **Yalnızca Yerel Ağ (LAN) Modu:** Harici WAN IP sorgusu, UPnP ve `100.x.x.x` Tailnet IP'si olmadan doğrudan RFC1918 yerel ağ IP'si

  **Neden tünel?** Ev veya ofis bağlantısından doğrudan paylaşım çoğu zaman mümkün olmuyor. Türkiye'deki birçok servis sağlayıcı dahil olmak üzere pek çok internet sağlayıcısı aboneleri CGNAT ya da bir proxy arkasından, dahili bir IP adresiyle internete çıkarıyor. Bu durumda port yönlendirme ve UPnP bilgisayarı internetten erişilebilir hale getiremiyor. Tailscale Funnel ve Cloudflare Tunnel ise bağlantıyı içeriden dışarıya doğru kurduğu için paylaşımlar ve Web Linkler genel IP ya da açık port gerektirmeden çalışıyor. Bağlantınız dışarıdan gelen bağlantılara izin veriyorsa DDNS + UPnP ve yerel ağ modu da kullanılabilir.

### 3. Yüksek Hızlı Transfer Motoru & SQLite Kalıcı Kuyruk
- **SQLite (`queue.db` WAL Modu) Kalıcılık & Kurtarma:** Yarıda kalan veya çöken transfer işleri uygulama açılışında kurtarma kartıyla devam ettirilebilir; saf Go (`modernc.org/sqlite`) sürücüsü sayesinde CGO bağımlılığı yoktur.
- **Uyarlanabilir Eşzamanlılık (`fixed` / `auto` AIMD):** 1–32 eşzamanlı worker ve 3 kademeli parçalı hız sınırı (**1 MB/s – 10 GB/s** veya sınırsız); Google API `429`/`5xx` yanıtlarına göre çalışan AIMD hız denetleyicisi.
- **Hesap Bazlı Devre Kesici & Kota Koruması:** Kalıcı veya tekrarlayan API hatalarında sorunlu hesabı izole eden Circuit Breaker, günlük yumuşak yükleme limiti ön kontrolü (`PAUSED_QUOTA`, varsayılan 700 GB/24s), boş kalan hedef klasör temizliği ve `strict_idempotent_create` ile mükerrer dosya oluşturmayı engelleme.

### 4. Google Drive Senkronizasyon, Dedup & Gmail Ek Arşivleyici
- **GDrive ↔ Lokal Sekmeleri:** Hiyerarşik seçim sepeti, sürükle-bırak yükleme, otomatik MIME ve Workspace dönüştürmeleri, çakışma politikaları (`smart_skip`, `newer_only`, `always_overwrite`, `keep_both`, `md5_verify`).
- **Mükerrer Temizliği & ACL Paylaşım Yönetimi:** Drive içi aynı ad/MD5'li çift dosya ve klasörleri birleştirme; dosya/klasör erişim yetkilerini (`reader` / `commenter` / `writer` ve genel erişim) düzenleme.
- **Gmail Ek Kaydedici:** Tarih aralığı, son N gün, gönderen/konu filtresi, dosya uzantısı beyaz listesi ve e-posta gövdesini görsel olarak kaydetme desteğiyle ekleri doğrudan Drive'a arşivleme.

### 5. 7/24 Bulut Röle Sunucusu (`gdrivetools-relay`) & ⚡ Röle Merkezi (`v3.10.01–v3.11.14`)
- **Bilgisayara Uğramadan Uzak Sunucu ⇄ Bulut Aktarımı:** FTP/FTPS/SFTP ve Google Drive arasındaki `F5` (Kopyala), `F6` (Taşı) (`server_scan`) ile `F9` Fark Listesi ve `Alt+F7` Dosya Arama (`manifest` modu, 1000'li batch ve onay penceresinde yerel aktarım seçeneği) aktarımlarını doğrudan uzak sunucu üzerinden gerçekleştirir (`0 KB` yerel internet kullanımı).
- **Kalıcı Çoklu İstemci Kuyruğu & Adil Zamanlama:** `gdrivetools-relay` sunucusu SQLite WAL kuyruğu, iş tamamlandığında anında silinen AES-256-GCM kimlik zarfları, cihazlar arası round-robin adil zamanlama (`max_per_host`), doğrulanmış F6 kaynak temizliği ve SSE / delta eşitlemesiyle 7/24 çalışır.
- **⚡ Röle Merkezi Canlı Görünürlük & Özet Çekmece:** Sol üstte `🟢 Canlı` göstergesi (ipucunda `seq`), okunaklı `Kaynak → Hedef` klasör başlıkları, kart üzerinde `SCANNING` canlı tarama sayacı, aktif/son biten dosya satırları, anlık aktarım hızı (MB/s) & tahmini kalan süre (ETA) ve karta tıklayınca açılan 4 gruplu hafif özet çekmece (`GET /api/v1/jobs/{id}/summary`: Aktif / Son Tamamlananlar / Sıradakiler / Hatalılar).
- **Supervisor Erişimi & Çift Modlu Arka Plan Senkronizasyonu:** `gdrivetools-service` çalışırken masaüstü uygulaması kapalı olsa bile bulut işlerini eşitler ve SMTP uyarıları gönderir; servis kapalıyken masaüstü uygulaması doğrudan arka plan SSE + delta senkronizasyonu (`Direct Mode`) yürütür. Yetkili Supervisor oturumları tüm cihazların işlerini izleyebilir, iptal edebilir ve silebilir. Supervisor parolası değişimi, tüm oturumların sonlandırılması ve Admin parola değişimi ayrı Admin parolası gerektirir.
- **Tek Komutla VPS Kurulumu:** [`scripts/relay_install.env.example`](scripts/relay_install.env.example) dosyasını `scripts/relay_install.local.env` olarak kopyalayıp (git dışıdır) kendi IP/seçeneklerinizi yazın ve `sudo bash scripts/install_relay_server.sh` (veya `--env-file YOL`) çalıştırın; boş bırakılan parolalar sunucuda güvenli şekilde rastgele üretilir ve TLS + CA sabitlemeli, yerel `127.0.0.1` Rclone RC bağlantılı systemd servisleri kurulur.
- **Mevcut Sunucuda Parola Sıfırlama:** `--supervisor-pass` / `--admin-pass` seçenekleri yalnızca ilk kurulumda kullanılır. Kurulu sunucuda `sudo -u gdrivetools-relay /usr/local/bin/gdrivetools-relay reset-supervisor-password --data-dir /var/lib/gdrivetools-relay` (veya `reset-admin-password`) komutunu `--password '...'` ile çalıştırın.

### 6. 7/24 Arka Plan Paylaşım Servisi
- **Başsız Servis (`gdrivetools-service` / `GDriveToolsService.exe`):** Masaüstü uygulaması kapatılsa dahi NCShare Magnet ve Web Link paylaşımları tüm kurallarıyla (süre, indirme hakkı, PIN, `ro`/`drop`/`rw` yetkileri) çalışmaya devam eder.
- **İşletim Sistemi Entegrasyonu:** Linux'ta `systemd --user` (+ `loginctl enable-linger`), Windows'ta SCM servisi (`GDriveToolsShareService`); kurulum, başlatma/durdurma ve açılışta otomatik başlatma Ayarlar penceresinden yönetilir. Uygulama açıldığında paylaşımlar kimlik doğrulamalı yerel IPC üzerinden kesintisiz devralınır.
- **Güvenlik Duvarı, Günlük & E-posta Raporu:** CIDR izin/engel listeleri, IP başına hız sınırı ve brute-force otomatik engelleme; gizli bilgileri maskeleyen günlük ve denetim kayıtları; şifreli SMTP ile zamanlanmış özet raporlar ve kritik güvenlik uyarıları.

### 7. Güvenlik & 9 Dilli Arayüz
- **Güvenlik:** Katı CSP (`default-src 'self'`, sıfır satır içi JS), cihaza özgü 32 bayt rastgele `.master_key` ile AES-GCM (`enc:v1:`) gizli anahtar şifreleme, SFTP ve FTPS için TOFU `known_hosts.json` doğrulaması, NCShare TLS parmak izi sabitleme, PIN oran sınırlaması ve path traversal/symlink koruması.
- **9 Tam Simetrik Dil (2140 Anahtar):** Türkçe (`tr`), İngilizce (`en`), Almanca (`de`), Yunanca (`el`), İspanyolca (`es`), Farsça (`fa`), Fransızca (`fr`), Rusça (`ru`), Arapça (`ar`).

---

## Teknoloji Yığını

| Katman | Teknoloji / Kütüphane | Rol |
| :--- | :--- | :--- |
| **Çekirdek & IPC** | Go `1.27.4` · Wails `v2.15.0` | Çoklu platform masaüstü çatısı ve Go–JS köprüsü |
| **Ön Yüz (UI)** | Vite `5.4.21` · Vanilla ES6 JS · HTML5 · CSS3 | CSP uyumlu, sıfır framework bağımlılıklı modüler arayüz |
| **Kalıcı Kuyruk** | `modernc.org/sqlite v1.62.0` | CGO'suz SQLite WAL kuyruk ve durum veritabanı |
| **Google APIs** | `google.golang.org/api v0.287.1` · `oauth2 v0.37.0` | Drive v3 ve Gmail v1 çoklu hesap OAuth2 istemcileri |
| **Tünel & Ağ** | `tailscale.com v1.104.7` (`tsnet`) · `goupnp v1.3.0` | Gömülü Tailscale Funnel (`:443`), Cloudflare, SSH, UPnP |
| **Uzak Protokoller** | `pkg/sftp v1.13.11` · `jlaffaye/ftp v0.2.4` · `x/crypto` | SFTP (SSH anahtar + TOFU) ve FTP/FTPS/FXP istemcileri |
| **Sistem Tepsisi & OS** | `go-toast/v2` · `godbus/dbus/v5` · Win32 / XDG | Windows Tray/Toast ve Linux `notify-send` / `gio` entegrasyonu |

---

## Sistem Mimarisi

```mermaid
flowchart TB
    UI["Ön Yüz (Vite ES6 + CSP Sıkı Mod)"] <-->|"Wails v2 IPC (app.go)"| Core["Uygulama Çekirdeği (GDriveTools)"]

    Core --> NC["NCommander Motoru (pkg/ncommander)"]
    Core --> GD["Google Drive Motoru (pkg/gdrive)"]
    Core --> GM["Gmail Ek Arşivleyici (pkg/gmail)"]
    Core --> CFG["Yapılandırma & Şifreleme (pkg/config + pkg/appdir)"]
    Core <-->|"Yerel IPC"| SVC["7/24 Servis (pkg/shareservice)"]
    Core <-->|"HTTPS + CA Sabitleme"| RELAY["7/24 Bulut Röle (cmd/gdrivetools-relay)"]
    SVC <-->|"Delta + SSE Eşitleme"| RELAY

    NC --> FS["Yerel Disk & OS Çöp Kutusu"]
    NC --> DB["SQLite Kuyruk (queue.db WAL)"]
    NC --> REM["FTP / FTPS / SFTP (known_hosts.json)"]
    NC --> NCS["NCShare & Web Link Sunucusu (HTTP/TLS)"]
    SVC --> NCS
    RELAY --> RCLONE["Loopback Rclone RC (FTP/SFTP <-> Drive)"]

    NCS --> NET["5 Kademeli Erişim (Tailscale tsnet / Cloudflare / SSH / UPnP / LAN)"]
    GD --> GAPI["Google Drive API v3 (AIMD + Devre Kesici)"]
    GM --> MAPI["Gmail API v1"]
```

### Paket Yapısı (`pkg/`)
| Paket | Açıklama |
| :--- | :--- |
| [pkg/ncommander](pkg/ncommander) | Çift panelli dosya soyutlama katmanı (`Source`), SQLite kuyruk yöneticisi, fark/arama motorları, NCShare P2P & Web Link sunucusu, tüneller |
| [pkg/relayserver](pkg/relayserver) | 7/24 Bulut Röle HTTP/SSE API, SQLite adil kuyruk, Argon2id/HMAC Supervisor yetkisi ve AES-GCM kimlik zarfları |
| [pkg/cloudrelay](pkg/cloudrelay) | Bulut Röle ve Rclone RC istemci bağdaştırıcıları |
| [pkg/shareservice](pkg/shareservice) | Başsız paylaşım ve bulut röle eşitleme servisi: daemon, IPC, OS servis entegrasyonu, SMTP raporları |
| [pkg/gdrive](pkg/gdrive) | Çoklu hesap OAuth2 yönetimi, Drive v3 indirme/yükleme/karşılaştırma, AIMD uyarlanabilir eşzamanlılık, devre kesici ve kota koruması |
| [pkg/gmail](pkg/gmail) | Gmail v1 arama, ek filtreleme ve Drive'a arşivleme akışı |
| [pkg/config](pkg/config) | `config.json`, `favorites.json`, `remote_profiles.json` ve `.master_key` AES-GCM şifreleme yardımcıları |
| [pkg/appdir](pkg/appdir) | Windows kurulu/portable ve Linux/AppImage veri dizini çözümleyicisi |
| [pkg/fsutil](pkg/fsutil) | Atomik dosya yazma ve güvenli dosya sistemi yardımcıları |
| [pkg/datamigrate](pkg/datamigrate) | Windows `Program Files` kurulumlarında eski veri taşıma modülü |
| [pkg/tray](pkg/tray) & [pkg/logger](pkg/logger) | Sistem tepsisi entegrasyonu ve yapılandırılabilir günlükleme |

---

## Dağıtım Paketleri ve Kurulum

Tam dağıtım derlemesi [`scripts/build_full_distribution.sh`](scripts/build_full_distribution.sh) çalıştırıldığında `build/bin/` altında **6 resmi hedef çıktı** üretilir:

| Platform | Çıktı Dosyası | Açıklama |
| :--- | :--- | :--- |
| **Windows (Kurulum)** | `build/bin/GDriveTools-x64-setup.exe` (+ `Uninstall.exe`) | NSIS kurulum sihirbazı (kullanıcı verilerini `%LOCALAPPDATA%\GDriveTools` içinde tutar) |
| **Windows (Taşınabilir)** | `build/bin/GDriveTools-v3.11.14-portable-windows-amd64.zip` | Kurulum gerektirmeyen taşınabilir klasör ve ZIP arşivi (`GDriveToolsService.exe` dahil) |
| **Windows (Doğrudan)** | `build/bin/GDriveTools.exe` | Tek başına çalıştırılabilir `windows/amd64` ikili dosyası (+ `GDriveToolsService.exe`) |
| **Linux (Debian/Ubuntu/Mint)** | `build/bin/GDriveTools_3.11.14_amd64.deb` | Sistem menüsü, simge ve `gdrivetools-service` entegrasyonlu `.deb` paketi |
| **Linux (Taşınabilir)** | `build/bin/GDriveTools_3.11.14_x86_64.AppImage` | Evrensel taşınabilir AppImage paketi (`gdrivetools-service` dahil) |
| **Linux (Doğrudan)** | `build/bin/GDriveTools` | Yerel ELF çalıştırılabilir dosyası (`+ gdrivetools-service`, `gdrivetools-relay`) |

---

## Geliştirme, Test ve Derleme

### Ön Koşullar
- **Go:** `1.27+`
- **Node.js:** `20+` (`npm`)
- **Wails CLI:** `v2.15.0` (`go install github.com/wailsapp/wails/v2/cmd/wails@latest`)
- **Linux Mint / Ubuntu Geliştirme Paketleri:** `make setup-linux` (veya `bash ./scripts/setup_linux.sh`) — `libgtk-3-dev`, `libwebkit2gtk-4.1-dev` (veya `4.0`), `build-essential`, `libnotify-bin`
- **Çapraz Derleme (Linux → Windows Kurulum):** `mingw-w64` (`x86_64-w64-mingw32-gcc`) ve `makensis` (NSIS)

### Test Komutları
```bash
# Tüm Go backend testleri (race detector önerilir)
go test -race -count=1 ./pkg/... .

# Yalnızca NCShare / Web Link testleri
go test -race -run TestWebLink ./pkg/ncommander/... -count=1

# Frontend build ve tüm Node.js regresyon + CSP/i18n testleri
cd frontend && npm run build && \
  node test_phase3_regression.mjs && \
  node test_shared_with_me_regression.mjs && \
  node test_delete_nonempty.mjs && \
  node test_share_menu.mjs

# Sandbox kaos ve simülasyon testleri / Makefile kısayolu
make test-simulation
make test
```

### Derleme Komutları
```bash
# Yerel Linux ikili dosyası
make build-linux

# Yalnızca Windows (.exe) çapraz derleme
wails build -platform windows/amd64

# Windows tam scripti (.exe + NSIS Setup + Uninstall)
make build-windows

# Tüm Linux + Windows 6 dağıtım paketi (tam dağıtım)
bash scripts/build_full_distribution.sh
```

---

## CI / CD (GitHub Actions)

- **[`.github/workflows/ci.yml`](.github/workflows/ci.yml):** `master` / `main` dalına yapılan her `push` ve `pull_request` işleminde `windows-latest` üzerinde `npm ci`, frontend regresyon testleri, `npm run build`, `go test -v -count=1 ./...` ve `wails build` doğrulamasını çalıştırır.
- **[`.github/workflows/release.yml`](.github/workflows/release.yml):** `v*` etiketlerinde (`git tag v3.6.5`) otomatik üretim derlemesi alıp `GDriveTools.exe` ve `GDriveTools-v*-windows-amd64.zip` paketlerini GitHub Releases sayfasında yayınlar.

---

## Dokümantasyon Haritası
- **[Kullanım Kılavuzu (Başlangıç)](KULLANIM_KILAVUZU.md):** İlk kurulum, OAuth hesabı bağlama ve temel ekranlar.
- **[Uzman Kullanıcı ve Sistem Yöneticisi Kılavuzu](docs/UZMAN_KULLANIM_KILAVUZU.md):** Veri dizinleri, tüm klavye kısayolları, NCShare/Web Link tünel & oturum pasaportu mimarisi, SQLite kuyruk/AIMD, gizli `config.json` parametreleri, güvenlik duvarı ve sorun giderme.
- **[Değişiklik Günlüğü](CHANGELOG.md):** Sürüm bazlı tüm yenilikler ve düzeltmeler.

---

## Katkıda Bulunma
Hata bildirimleri ve öneriler için [Issues](../../issues) sayfasını kullanabilirsiniz. Pull request göndermeden önce `go test ./...` ve frontend regresyon testlerinin geçtiğinden emin olun.

---

## Lisans ve Telif Hakkı
Bu proje [MIT Lisansı](LICENSE) ile lisanslanmıştır. Copyright © 2026 **Yeni Ufuklar Bilgisayar Bilişim Teknolojileri**.

> Google Drive™ ve Gmail™, Google LLC'nin ticari markalarıdır. Bu proje Google ile bağlantılı değildir ve Google tarafından onaylanmamıştır.
