# Uzman Kullanıcı ve Sistem Yöneticisi Kılavuzu (`v3.5.0`)

Bu kılavuz; **GDrive Araçları & NCommander** uygulamasını ileri düzeyde yöneten uzman kullanıcılar (power-user), ağ/sistem yöneticileri ve birden fazla Google Drive hesabı veya uzaktan dosya paylaşımı kullanan ekipler için hazırlanmıştır. Temel başlangıç adımları için [Kullanım Kılavuzu](../KULLANIM_KILAVUZU.md) dosyasına bakabilirsiniz.

---

## İçindekiler
1. [Veri Dizini Mimarisi, Kurulum Modları ve Taşınabilirlik](#1-veri-dizini-mimarisi-kurulum-modları-ve-taşınabilirlik)
2. [NCommander Klavye-Odaklı Uzman İş Akışı](#2-ncommander-klavye-odaklı-uzman-iş-akışı)
3. [Çoklu Google Drive Hesapları, Benimle Paylaşılanlar ve Drive Link Bağlama](#3-çoklu-google-drive-hesapları-benimle-paylaşılanlar-ve-drive-link-bağlama)
4. [NCShare P2P (ncmagnet) ve 5 Kademeli Ağ / Tünel Mimarisi](#4-ncshare-p2p-ncmagnet-ve-5-kademeli-ağ--tünel-mimarisi)
5. [Tarayıcı İndirme Linkleri (Web Link), 2 Saatlik Oturum Pasaportu ve Arşiv](#5-tarayıcı-indirme-linkleri-web-link-2-saatlik-oturum-pasaportu-ve-arşiv)
6. [SQLite Kalıcı Transfer Kuyruğu, AIMD ve Koruma Mekanizmaları](#6-sqlite-kalıcı-transfer-kuyruğu-aimd-ve-koruma-mekanizmaları)
7. [Uzak Sunucular (FTP / FTPS / SFTP), FXP ve Arşiv İçi Gezinme](#7-uzak-sunucular-ftp--ftps--sftp-fxp-ve-arşiv-içi-gezinme)
8. [İleri Düzey config.json Referansı](#8-i̇leri-düzey-configjson-referansı)
9. [Güvenlik Modeli ve Güvenlik Duvarı / Ağ Kuralları](#9-güvenlik-modeli-ve-güvenlik-duvarı--ağ-kuralları)
10. [Uzman Sorun Giderme Matrisi](#10-uzman-sorun-giderme-matrisi)

---

## 1. Veri Dizini Mimarisi, Kurulum Modları ve Taşınabilirlik

Uygulama tüm durum, şifre, kuyruk ve paylaşım dosyalarını tek bir veri dizininde tutar. Veri dizininin neresi olacağı çalışma biçimine göre `pkg/appdir` tarafından otomatik belirlenir:

| İşletim Sistemi ve Mod | Veri Dizini Konumu | Açıklama |
| :--- | :--- | :--- |
| **Windows (NSIS Kurulu — `Program Files`)** | `%LOCALAPPDATA%\GDriveTools` (yedek: `%APPDATA%\GDriveTools`) | `Program Files` salt-okunur tutulduğu için her Windows kullanıcısı kendi izole verisine sahiptir. |
| **Windows (Portable ZIP / Taşınabilir)** | Çalıştırılabilir dosyanın (`GDriveTools.exe`) bulunduğu klasör | USB bellek veya farklı bir sürücüde taşınır. `Program Files` içinde bile `portable.flag` dosyası konulursa exe yanını zorlar. |
| **Linux (`.AppImage`)** | `$XDG_CONFIG_HOME/GDriveTools` (varsayılan `~/.config/GDriveTools`) | AppImage salt-okunur bağlandığı için daima kullanıcı yapılandırma dizini (`0700`) kullanılır. |
| **Linux (`.deb` veya doğrudan binary)** | Mevcut veri dosyası varsa ya da yazılabilirse exe klasörü; aksi halde `~/.config/GDriveTools` | Sistem geneli `/usr/bin/GDriveTools` kurulumlarında otomatik `~/.config/GDriveTools` seçilir. |

### Veri Dizinindeki Kritik Dosyalar

| Dosya / Klasör | İşlevi |
| :--- | :--- |
| `config.json` | Tüm uygulama ayarları, NCShare ağ parametreleri, uzak sunucu profilleri ve gelişmiş arka uç seçenekleri. |
| `accounts.json` ve `tokens/` | Çoklu Google Drive / Gmail hesap profilleri ve OAuth2 yenileme belirteçleri. |
| `credentials.json` | Google Cloud OAuth2 istemci kimlik bilgileri. |
| `.master_key` | İlk çalıştırmada üretilen 32 baytlık cihaza özgü AES-GCM ana anahtarı (`0600` izinli). |
| `queue.db` (`-wal`, `-shm`) | SQLite WAL modunda tutulan kalıcı transfer kuyruğu ve iş durum veritabanı. |
| `nc_shares.json` | Kalıcı `ncmagnet` ve canlı `Web Link` paylaşımları, indirme sayaçları ve aktif 2 saatlik klasör `session_passes` kayıtları. |
| `nc_weblink_archive.json` | Süresi dolan, limiti biten veya sonlandırılan Web Link'lerin geçmiş arşivi (en yeni üstte, en fazla 200 kayıt). |
| `favorites.json` | NCommander Frecency tabanlı birleşik yer imleri. |
| `remote_profiles.json` | Kayıtlı FTP, FTPS, SFTP, `ncshare` ve `gdrive_link` profilleri (parolalar `enc:v1:` ile şifrelenir). |
| `known_hosts.json` | SFTP SSH sunucu anahtarları ve FTPS TLS sertifikaları için TOFU parmak izi kayıtları. |
| `ncshare_cert.pem` / `ncshare_key.pem` | NCShare HTTPS sunucusunun yerel TLS sertifikası ve özel anahtarı. |
| `logs/` ve `tsnet/` | Uygulama günlükleri ve gömülü Tailscale düğümü durum dizini. |

> **Başka Bilgisayara Taşıma Uyarısı:** Şifrelenmiş uzak sunucu parolalarının veya tünel anahtarlarının yeni bilgisayarda çözülebilmesi için veri dizinini yedeklerken **`.master_key` dosyasını mutlaka birlikte taşıyın** ve bu dosyanın başkalarının eline geçmemesine dikkat edin.

---

## 2. NCommander Klavye-Odaklı Uzman İş Akışı

Fare kullanmadan iki panel arasında tam hakimiyet kurmak için desteklenen tüm klavye kısayolları:

| Kısayol | İşlev |
| :--- | :--- |
| `Tab` | Sol ve sağ panel arasında odak değiştir |
| `Enter` | Klasöre gir, `.zip` arşivini sanal klasör gibi aç veya yerel dosyayı varsayılan programla çalıştır |
| `Backspace` | Bir üst klasöre çık (arşiv içindeyse arşivden çıkar) |
| `Space` / `Insert` | İmlecin bulunduğu öğeyi seç/bırak ve aşağı in |
| `Shift + ↑` / `Shift + ↓` | Çapa noktası üzerinden aralık (range) seçimi yap |
| `Ctrl + A` / `Ctrl + Shift + A` | Tümünü seç / Tüm seçimi temizle |
| `*` (`Numpad *`) | Seçimi tersine çevir (Invert selection) |
| `+` / `-` (`Numpad +` / `-`) | Wildcard desenine göre seç veya seçimi kaldır |
| `F1` | Klavye kısayol yardım penceresi |
| `F2` veya `Shift + F6` | Yeniden adlandır |
| `F3` / `F4` | Dosya önizleme / Düzenleme |
| `F5` | Aktif panelden hedef panele kopyala (kuyruğa ekle) |
| `F6` | Aktif panelden hedef panele taşı |
| `F7` | Yeni klasör oluştur |
| `F8` veya `Delete` | **Varsayılan silme** (Yerel panellerde işletim sistemi Çöp Kutusu'na gönderir) |
| `Shift + F8` veya `Shift + Delete` | **Kalıcı yerel silme** (6 worker paralel silme; Drive ve paylaşılan Drive linklerinde engellidir) |
| `F9` | Panelleri derin karşılaştır ve farkları hizala |
| `F10` | Tema seçici ve özel tema yuvaları |
| `Ctrl + F3` / `F4` / `F5` / `F6` | Aktif paneli Ada / Uzantıya / Tarihe / Boyuta göre sırala |
| `Ctrl + J` veya `Alt + Q` | Alttaki açılır **Transfer Kuyruğu Çekmecesi**'ni aç/kapat |
| `Alt + Enter` | Seçili öğe veya çoklu seçim özellikleri / boyut özeti |
| `Ctrl + D` / `Ctrl + Shift + D` | Favoriler hızlı seçiciyi (Frecency) aç / Aktif klasörü favorilere ekle |

### Türkçe-Duyarlı Arama ve Wildcard Filtreleme
Panel üstündeki filtre kutusu tüm karakterleri Türkçe kurallarına (`İ/ı/I/i`, `Ş/ş`, `Ğ/ğ`, `Ü/ü`, `Ö/ö`, `Ç/ç`) göre normalize eder (`normalizeTr`):
- **Düz metin:** `fatura` yazıldığında dosya adının herhangi bir yerinde geçen tüm eşleşmeler süzülür.
- **Wildcard (`*` ve `?`):** `*.pdf`, `rapor_2026_??.*` gibi kalıplar tam eşleşme olarak değerlendirilir.
- **Uzantısız desen kolaylığı:** Desen içinde nokta yoksa (`fatura*`), hem tam dosya adına hem de uzantısız taban ada bakılır; böylece `fatura*` ifadesi `fatura.pdf` ve `fatura_01.xlsx` dosyalarını da yakalar.

### Çakışma Politikaları ve Silme Güvenliği
- **Çakışma Modları:** `smart_skip` (boyut ve tarih eşleşiyorsa atlar), `newer_only` (kaynak daha yeniyse günceller), `always_overwrite` (koşulsuz üzerine yazar), `keep_both` (hedefte `(1)` sonekiyle korur), `md5_verify` (MD5 karma doğrulaması yapar).
- **Yerel Silme Garantisi:** Normal silme (`Del`/`F8`) Windows'ta `SHFileOperationW` (Geri Dönüşüm Kutusu), Linux'ta `gio trash` (veya Freedesktop `.trashinfo`) kullanır; Çöp Kutusu başarısız olursa sistem kesinlikle kalıcı silmeye düşmez. Çok öğeli yerel kalıcı silmede (`Shift+Del`) 700 ms sonra sağ üstte iptal düğmeli canlı sayaç hapı (`#nc-delete-status-pill`) belirir.

### Fark Listesi: F9 ve Karşılaştırma Sekmesi
Alt klasörler dahil karşılaştırma tek bir ortak motorla yapılır; NCommander (F9) ve **Karşılaştırma** sekmesi aynı listeyi ve aynı onay penceresini kullanır.
- **F9:** İki panelin açık klasörlerini özyinelemeli karşılaştırır (F9 veya `Esc` ile iptal edilir). Panellerde yalnızca bir tarafta olanlar mavi, değişmiş olanlar turuncu, çakışanlar kırmızı, karşılaştırılamayanlar (bilinmiyor, ad çakışması, mükerrer) gri üstü noktalı çizgili görünür; alt öğeleri farklı olan klasörlerde işaret belirir. Aynı olan öğeler listeye girmez, yalnızca sayı olarak raporlanır.
- **F5 / F6 / F8:** Kopyala, taşı ve sil yalnızca listelenen farklara uygulanır. Onay penceresinde kategorileri seçersiniz (yalnızca bir tarafta olanlar, değişmiş-burada yeni, değişmiş-diğer tarafta yeni, değişmiş, çakışma); pencere "aynı olan dosyalara dokunulmaz" bilgisini ve her kategorinin sayısını gösterir. Eşitleme (sync) yalnızca "tek tarafta olanlar" ve "yeni olan taraf kazanır" kategorilerini sunar. İşler transfer kuyruğuna girer ve yeniden başlatmada devam eder.
- **Silme güvenliği:** Yerel ve Drive silme çöp kutusuna gider; FTP/SFTP/NCShare silme kalıcıdır ve pencerede kırmızı uyarı çıkar. Her kopyalama, taşıma, silme ve üzerine yazma adımından önce öğe (kopyalamada kaynak ve üzerine yazılacak hedef) yeniden doğrulanır; karşılaştırmadan sonra değişen veya bulunamayan öğeler atlanır ve nedeni raporlanır.
- **Shift+Del fark listesini dikkate almaz:** Karşılaştırılan bir kökün içinde Shift+Del eski kalıcı silmedir; seçili klasörlerdeki her şeyi (iki tarafta aynı olan dosyalar dahil) siler. Bu yüzden önce ek bir uyarı çıkar; yalnızca farkları silmek için F8 kullanın.
- **Atlanan öğeler ve yeniden deneme:** Kuyruk çekmecesinin "Hatalı" görünümünde atlanan öğeler `ATLANDI (neden)` ve "Yeniden karşılaştırın (F9)" ipucuyla gösterilir; yeniden deneme yalnızca başarısız öğeleri (kayıtlı anlık görüntüyle yeniden doğrulayarak) çalıştırır, atlananları asla yeniden denemez. Yalnızca atlanan öğesi olan işte yeniden deneme düğmesi gösterilmez.
- **Eskime uyarısı:** Karşılaştırmadan sonra bir klasörün içeriği değişirse panelde "Karşılaştırma eski — yeniden karşılaştır (F9)" bandı çıkar; işlem yapmadan önce F9 ile yenileyin.
- **Karşılaştırma sekmesi:** Sol ve sağ için herhangi bir kaynak (yerel, Drive hesabı, FTP/SFTP, NCShare) ve klasör seçilir; `⇄` yönü değiştirir. "İçerik doğrula", boyutu aynı olan dosyalar için ek bir MD5 denetimi yapar (boyut/tarih karşılaştırmasının yerine geçmez; yalnızca Yerel↔Yerel ve Yerel↔Drive çiftlerinde kullanılabilir). Drive klasör ağacı seçicisi Drive kökünden başlar. Kökler kaynağın kurallarıyla normalize edilir (FTP/SFTP/NCShare'de `pub` → `/pub`); bulunamayan bir kök hata verir, yalnızca sürücü harfi (`C:`) kabul edilmez (`C:\` kullanın). Son karşılaştırmalar geçmişte, sık kullanılanlar **Favori Karşılaştırmalar** altında tutulur. Sonuçlar 500'lük sayfalarla okunur.
- **Hiçbir zaman dokunulmayanlar:** Aynı olan dosyalar, `ad çakışması`, `bilinmiyor`, `karşılaştırılamayan` ve `mükerrer` öğeler (ve iki taraftaki alt ağaçları), korunan sistem yolları ile Drive kökü/sanal klasörler işleme girmez.

---

## 3. Çoklu Google Drive Hesapları, Benimle Paylaşılanlar ve Drive Link Bağlama

- **Çoklu Hesap Panel Transferleri:** Sol panele *İş Hesabı*, sağ panele *Kişisel Hesap* bağlayıp `F5` ile doğrudan aktarım yapılabilir; kuyruk motoru aynı hesap veya farklı hesap ayrımını gözeterek transferi yürütür.
- **Benimle Paylaşılanlar (Virtual Pinned Folder):** Drive kaynağının kökünde her zaman en üstte sabitlenen sanal **`Benimle Paylaşılanlar`** klasörü bulunur; öğelerin yanında paylaşan kişi rozeti (`.nc-shared-by-badge`) görüntülenir.
- **Harici Drive Paylaşım Linki Bağlama (`gdrive_link`):** Uzak Bağlantı penceresinde Google Drive paylaşım URL'si (`drive.google.com/drive/folders/...` veya `/file/d/...`) girildiğinde klasör veya tek dosya panelde salt-okunur kaynak olarak açılır ve seçili Drive hesabınızın OAuth token'ı üzerinden doğrudan yerel diske ya da başka bir Drive'a kopyalanabilir.
- **Drive Paylaşım & İzin Yönetimi (ACL):** Drive panelinde sağ tık menüsünden dosya/klasörlerin genel erişim düzeyi (`restricted` / `anyone`), kişi bazlı rolleri (`reader`, `commenter`, `writer`) yönetilebilir ve paylaşım linki kopyalanabilir.
- **Mükerrer Temizliği:** Drive klasörlerindeki aynı isimli çift klasörleri birleştirme ve aynı içerikli çift dosyaları Çöp Kutusu'na gönderme araçları bağlam menüsünden çalıştırılır.

---

## 4. NCShare P2P (`ncmagnet`) ve 5 Kademeli Ağ / Tünel Mimarisi

**NCShare**, hiçbir aracı bulut depolamaya dosya yüklemeden bilgisayarınızdaki bir klasörü başka bir **NCommander** örneğine (`ncshare://v1/...`) açmanızı sağlar. İzin modları:
- **`ro` (Salt-Okunur):** Listeleme, dosya bilgisi ve indirme.
- **`drop` (Bırakma Kutusu):** Misafirler yalnızca dosya yükleyebilir, içerik listesini göremez ve indiremez.
- **`rw` (Tam Yetki):** İndirme, yükleme, klasör oluşturma, yeniden adlandırma ve silme.

### 5 Kademeli Erişim Çözümleme Zinciri

```mermaid
flowchart TD
    REQ["Paylaşım Oluştur (Magnet veya Web Link)"] --> LAN{"Yalnızca Yerel Ağ mı? (EnableTunnel = false)"}
    LAN -->|"Evet"| RFC["RFC1918 Yerel LAN IP Seç (WAN/UPnP/Tailnet Atla)"]
    LAN -->|"Hayır"| TS["1. Gömülü Tailscale Funnel (Ortak :443 Proxy)"]
    TS -->|"Web Link & Funnel Kapalıysa"| CF["2. Cloudflare Tunnel (Named Token veya trycloudflare)"]
    TS -->|"Magnet & Yalnız Tailnet TLS"| TNET["Tailnet HTTPS / 100.x.x.x P2P"]
    CF -->|"Başarısızsa"| SSH["3. SSH Reverse Tunnel"]
    SSH -->|"Başarısızsa"| UPNP["4. DDNS + UPnP IGD Port Yönlendirme"]
    UPNP -->|"Başarısızsa"| FALL["5. Harici WAN IP / Yerel LAN IP"]
```

### Kritik Mimari Noktalar
- **Ortak Referans Sayaçlı `:443` Tailscale Funnel Proxy (`sharedTsnetFunnel`):** Gömülü `tsnet` düğümü yalnızca bir kez `:443` dinleyicisi açar; aynı anda birden fazla NCShare veya Web Link paylaşıldığında hepsi tek HTTPS proxy (`https://<hostname>.tail*.ts.net`) üzerinden çoklanır ve son paylaşım kapanana kadar dinleyici açık kalır.
- **Tailscale Funnel Kapalıysa Web Link Koruması:** Web Link oluştururken `WithRequirePublic(true)` etkinleştirilir; Tailscale Funnel yönetici panelinden açık değilse uygulama tarayıcının erişemeyeceği `100.x.x.x` Tailnet IP'si yerine otomatik olarak Cloudflare Tunnel veya SSH tüneline geçer.
- **Yalnızca Yerel Ağ (`EnableTunnel: false`):** WAN IP keşfi, UPnP ve Tailscale `100.x.x.x` enjeksiyonu tamamen atlanır; yalnızca ev/ofis ağındaki diğer makinelerin erişebileceği RFC1918 LAN IP'si (örn. `192.168.1.x`) üretilir.
- **Canlı Monitör & İstemci Atma (Kick):** Üst çubuktaki NCShare hapından aktif misafir oturumları, IP'ler, son etkinlikler ve anlık transfer ilerlemesi izlenir; istenen oturum tek tıkla kesilebilir (`RevokedIDs`).

---

## 5. Tarayıcı İndirme Linkleri (`Web Link`), 2 Saatlik Oturum Pasaportu ve Arşiv

**Web Link (`/d/<shareID>?t=<token>`)**, karşı tarafta program kurulumu olmadan doğrudan modern tarayıcıdan dosya veya klasör indirilmesini sağlar.

### Klasör Paylaşımlarında 2 Saatlik Oturum Pasaportu Akışı

```mermaid
flowchart LR
    V["Ziyaretçi /d/nc-xxxx Açılış Sayfası"] --> C1["Çerez Ver: ncw_sid_nc-xxxx (0 Hak)"]
    C1 --> DL1["İlk Dosya (/raw) veya ZIP (/zip)"]
    DL1 --> PASS{"Geçerli Pasaport Var mı?"}
    PASS -->|"Hayır (Yeni Oturum)"| DEC["+1 Hak Düş & 2 Saatlik Pasaport Başlat"]
    PASS -->|"Evet (2 Saat İçinde)"| FREE["Ek Hak Düşmez (Etiket: Oturum)"]
    DEC --> LIM{"Kota Doldu mu? (Örn. 4/4)"}
    LIM -->|"Yeni Ziyaretçi"| G410["Anında 410 Gone"]
    LIM -->|"Aktif Pasaportlu"| WAIT["2 Saat Süresince İndirmeye Devam Eder"]
    WAIT -->|"Tüm Pasaportlar Bitince"| ARCH["Otomatik Arşiv (limit_reached)"]
```

### Kurallar ve İnce Detaylar
- **Klasör vs Tek Dosya Farkı:**
  - **Klasör Web Link'leri:** İlk tekil dosya veya ZIP indirmesinde 1 hak tüketir ve ziyaretçiye sunucu taraflı **2 saatlik (`DefaultWebLinkSessionPassTTL`)** pasaport açar (linkin bitiş süresini aşmaz). Aynı ziyaretçi klasördeki 50 dosyayı tek tek indirse de ek hak harcanmaz. İndirme geçmişi tablosunda hak düşen ilk dosya **`+1 Hak`**, aynı oturumdaki diğer dosyalar **`Oturum`** rozetiyle gösterilir.
  - **Tek Dosya Web Link'leri:** Oturum pasaportu uygulanmaz; her yeni indirme girişimi 1 hak tüketir.
- **Parçalı (`Range`) İndirmelerde Doğru Sayım:** Chrome, Edge veya indirme yöneticilerinin (IDM vb.) yaptığı çok parçalı indirmelerde `Range: bytes=0-N` ilk parçası tam **1 indirme** sayılır; `HEAD` istekleri, küçük ön yoklamalar (`<= 1024 B` ve tam dosyayı kapsamayan) ve devam parçaları (`start > 0`) sayacı çift artırmaz.
- **Tünel Arkasında Gerçek İstemci IP'si:** Tailscale Funnel veya Cloudflare Tunnel yerel loopback (`127.0.0.1` / `::1`) üzerinden ters proxy yaptığında sunucu sırasıyla `CF-Connecting-IP`, `X-Forwarded-For` (ilk IP) ve `X-Real-IP` başlıklarından gerçek ziyaretçi IP'sini alır; doğrudan LAN bağlantılarında ise sahte `X-Forwarded-For` başlıkları yok sayılır.
- **Aynı Öğe İçin Çoklu Link:** Her yeni Web Link oluşturma işlemi bağımsız `ShareID` ve 256-bit `token` üretir; böylece aynı dosya için farklı kişilere farklı kota, süre ve PIN verilebilir.
- **Canlı Takip & Arşiv Yöneticisi:**
  - Üst çubuktaki Web Link hapı canlı link varken `🔗 X Canlı Link`, yalnızca arşiv varsa `🔗 Link Arşivi (Y)` olarak görünür.
  - Canlı kartlardan **+1s / +6s / +24s / +7g / Süresiz** süre uzatma, **+1 / +4 / +10 / Sınırsız** hak ekleme veya anında **Sonlandır** işlemi yapılabilir.
  - Süresi biten, kotası dolan veya sonlandırılan tüm linkler `nc_weblink_archive.json` içine (en fazla **200** kayıt) taşınır; ziyaretçiler `410 Gone` durum sayfası görür. Arşiv sekmesinden **🔄 Yeniden Canlıya Al** ile aynı URL/Token korunarak link taze **24 saat / 4 hak** ve mevcut indirme geçmişiyle anında tekrar açılabilir.

---

## 6. SQLite Kalıcı Transfer Kuyruğu, AIMD ve Koruma Mekanizmaları

```mermaid
flowchart LR
    ACT["F5/F6 veya Transfer Başlat"] --> PRE["Kota & Disk Alanı Ön Kontrolü"]
    PRE -->|"Yetersiz"| PAUSE["PAUSED_QUOTA (Güvenli Bekleme)"]
    PRE -->|"Uygun"| QDB["SQLite queue.db (WAL Kalıcı Kayıt)"]
    QDB --> RUN["İş Parçacığı Havuzu (fixed veya auto AIMD)"]
    RUN -->|"HTTP 429 / 5xx"| CB["Hesap Devre Kesici + Üstel Geri Çekilme"]
    CB -->|"Pencere Azalt / Bekle"| RUN
    RUN -->|"Tamamlandı"| CLEAN["Başarısız İse Oluşturulan Boş Klasörleri Temizle"]
```

- **Çökme Kurtarma (Crash Recovery):** Program beklenmedik biçimde kapansa dahi `queue.db` içindeki yarım kalmış işler bir sonraki açılışta kurtarma kartıyla devam ettirilir.
- **`fixed` vs `auto` (AIMD) Eşzamanlılık:**
  - `fixed` (varsayılan): Seçtiğiniz worker sayısı (`1–32`) sabit kullanılır.
  - `auto` (AIMD — *Additive Increase, Multiplicative Decrease*): Seçtiğiniz worker sayısını üst sınır olarak alır; API yanıtları akıcıyken hızı kademeli artırır, Google `429 Rate Limit` geldiğinde eşzamanlılığı anında düşürerek 429 fırtınasını önler ve arayüzde `drive:throttle` uyarısı gösterir.
- **3 Kademeli Hız Sınırlama:** Ayarlar çubuğu `1–100 MB/s` arasında 2.5 MB/s hassasiyetle, `125–1000 MB/s` arasında 25 MB/s adımlarla ve `1000–10000 MB/s (10 GB/s)` arasında 250 MB/s adımlarla çalışır (`0` = Sınırsız).
- **Idempotent Oluşturma & Boş Klasör Temizliği:** `strict_idempotent_create` etkin olduğunda belirsiz ağ kopmalarında ID'siz yeniden `create` çağrısı gönderilmez (mükerrer dosya önlenir). İş iptal edilir veya hatayla durursa kuyruğun kendi oluşturduğu ama içi boş kalan hedef klasörler otomatik temizlenir.

---

## 7. Uzak Sunucular (FTP / FTPS / SFTP), FXP ve Arşiv İçi Gezinme

- **SFTP Anahtar Doğrulaması & TOFU (`known_hosts.json`):** İlk bağlantıda sunucunun SSH ortak anahtar parmak izi `known_hosts.json` içine `0600` izinle kaydedilir. Sonraki bağlantılarda sunucu anahtarı değişirse olası Ortadaki Adam (MITM) saldırısını önlemek için bağlantı engellenir.
- **FTP / FTPS ve Server-to-Server FXP:** Açık/örtük TLS sertifikaları da sistem CA havuzu yoksa `known_hosts.json` üzerinden TOFU ile sabitlenir. İki uzak FTP profili arasında desteklenen sunucularda doğrudan FXP aktarım yolu kullanılabilir.
- **Sanal Arşiv Gezinmesi:** Yerel `.zip` arşivleri açıldığında yalnızca seçilen tekil dosya veya klasörler geçici bellek/disk şişirmesi yapılmadan karşı panele aktarılabilir.

---

## 8. İleri Düzey `config.json` Referansı

Arayüzde kalabalık yapmaması için yalnızca `config.json` üzerinden yönetilebilen veya ince ayar yapılabilen uzman parametreleri şunlardır (`pkg/config/config.go` içinde arayüz kayıtları arasında `KeepBackendOnlySettings` ile korunurlar):

| Anahtar | Tip | Varsayılan / Aralık | Açıklama |
| :--- | :--- | :--- | :--- |
| `concurrency_mode` | `string` | `"fixed"` (`"fixed"` \| `"auto"`) | AIMD uyarlanabilir eşzamanlılık modu. |
| `concurrent_workers` | `int` | `1..32` | Maksimum eşzamanlı transfer iş parçacığı. |
| `max_speed_mbps` | `int` | `0..10000` (`0` = sınırsız) | Aktarım hız sınırı (MB/sn). |
| `daily_upload_soft_limit_gb` | `int` | `700` (`0` = kapalı) | Hesap başına 24 saatlik pencere için yumuşak Drive yükleme sınırı (GiB); aşılınca `PAUSED_QUOTA` moduna geçer. |
| `storage_space_guard` | `bool` | `true` | Transfer öncesi ve sırasında disk/Drive kota alanı koruma kontrolü. |
| `strict_idempotent_create` | `bool` | `true` | Önceden üretilmiş ID ile çift dosya oluşturmayı engelleyen güvenli Drive oluşturma modu. |
| `cleanup_empty_created_dirs` | `bool` | `true` | İş iptal/hata ile biterse yeni açılmış boş klasörleri temizleme (Drive'da çöp kutusuna taşır). |
| `api_max_retries` | `int` | `5` (`0..10`) | Geçici API hatalarında (`5xx`, `429`) yeniden deneme sayısı. |
| `api_max_backoff_seconds` | `int` | `32` (`1..300`) | İki yeniden deneme arası maksimum üstel bekleme süresi (sn). |
| `log_level` | `string` | `"normal"` (`"normal"` \| `"debug"`) | Ayrıntılı tanılama günlüklerini etkinleştirir. |
| `ncshare_fixed_port` | `int` | `49821` (`0` = dinamik port) | NCShare/Web Link yerel HTTP/TLS dinleme portu. |
| `ncshare_tunnel_provider` | `string` | `"auto"` / `"tailscale"` / `"cloudflare"` / `"both"` | Tünel sağlayıcı öncelik stratejisi. |
| `ncshare_public_host` | `string` | `""` | DDNS alan adı veya sabit genel IP adresi. |
| `ncshare_include_public_ip` | `bool` | `true` | Magnet bağlantılarında harici WAN IP'yi aday uç noktalara ekler. |
| `ncshare_enable_upnp` | `bool` | `true` | Yönlendiricide otomatik UPnP TCP port yönlendirmesini dener. |
| `ncshare_cloudflare_token` | `string` | `""` | Opsiyonel Cloudflare Named Tunnel token'ı (`enc:v1:` ile şifrelenir). |
| `ncshare_tailscale_auth_key` | `string` | `""` | Etkileşimsiz gömülü `tsnet` başlangıcı için Tailscale Auth Key (`enc:v1:` ile şifrelenir). |

**Örnek Uzman `config.json` Parçası:**
```json
{
  "concurrency_mode": "auto",
  "concurrent_workers": 16,
  "max_speed_mbps": 0,
  "daily_upload_soft_limit_gb": 700,
  "storage_space_guard": true,
  "strict_idempotent_create": true,
  "cleanup_empty_created_dirs": true,
  "api_max_retries": 7,
  "api_max_backoff_seconds": 60,
  "log_level": "debug",
  "ncshare_fixed_port": 49821,
  "ncshare_tunnel_provider": "auto",
  "ncshare_enable_upnp": true
}
```

---

## 9. Güvenlik Modeli ve Güvenlik Duvarı / Ağ Kuralları

### Yerleşik Güvenlik Katmanları
- **Katı Content Security Policy (CSP):** `default-src 'self'; script-src 'self'; object-src 'none'; base-uri 'none'; form-action 'none'` — harici betik, `eval` ve satır içi olay işleyiciler kesinlikle yasaktır.
- **Şifreli Gizli Depolama:** Uzak sunucu parolaları, Tailscale auth key ve Cloudflare token'ı 32 bayt rastgele `.master_key` ile **AES-256-GCM** (`enc:v1:`) formatında şifrelenir.
- **NCShare TLS & Yetkilendirme:** Self-signed X.509 sertifika parmak izi `ncshare://v1/` linki içine gömülerek istemci tarafında doğrulanır. Web Link PIN oturumları HMAC-SHA256 imzalı `HttpOnly; SameSite=Lax` çerezlerle taşınır ve gerçek istemci IP'si üzerinden brute-force kilidine (`PINRateLimiter`) tabidir.
- **Yol Gezinme (Path Traversal) ve Symlink Koruması:** Paylaşılan klasör dışına çıkan `..` yolları ve sembolik bağlantılar hem gezinti hem ZIP oluşturma sırasında reddedilir.

### Güvenlik Duvarı Port Rehberi
- **Yalnızca Yerel Ağ (LAN) veya Doğrudan UPnP Paylaşımları İçin:** Varsayılan **TCP `49821`** (veya `ncshare_fixed_port` ile belirlediğiniz özel port) için gelen bağlantıya izin verilmelidir:
  - **Linux (`ufw`):** `sudo ufw allow 49821/tcp comment "NCommander NCShare"`
  - **Windows Defender Güvenlik Duvarı (PowerShell Admin):** `New-NetFirewallRule -DisplayName "NCommander NCShare" -Direction Inbound -Protocol TCP -LocalPort 49821 -Action Allow`
- **Tailscale Funnel veya Cloudflare Tunnel Kullanırken:** Dışarıdan gelen bağlantı doğrudan tünel üzerinden `127.0.0.1` loopback'e yönlendirildiği için modemde port açmaya gerek yoktur; uygulamanın giden TCP `443` (HTTPS / WSS) ve UDP (Tailscale WireGuard/STUN) çıkışına izin verilmesi yeterlidir.

---

## 10. Uzman Sorun Giderme Matrisi

| Belirti / Hata | Olası Neden | Kesin Çözüm |
| :--- | :--- | :--- |
| **Web Link'te Tailscale Funnel seçili ama URL `trycloudflare.com` geliyor** | Tailscale hesabınızda (ACL/Admin Console) **Funnel** yetkisi kapalı veya henüz etkinleşmemiştir. | Tailscale Yönetici Konsolu'ndan `funnel` niteliğini cihazınıza/grubunuza ekleyin; geçici olarak Cloudflare Tunnel otomatik yedek olarak zaten güvenli çalışır. |
| **LAN Web Link başka bilgisayardan açılmıyor** | Windows/Linux güvenlik duvarı `49821` portunu engelliyor veya iki bilgisayar farklı alt ağda / misafir Wi-Fi'de (Client Isolation) bulunuyor. | TCP `49821` gelen kuralı açın ve istemcilerin aynı yerel alt ağda (`192.168.x.x`) olduğundan emin olun. |
| **Tünel arkasından indiren herkesin IP'si `127.0.0.1` görünüyordu (`v3.4.2` öncesi)** | Reverse proxy arkasında `r.RemoteAddr` loopback adresiydi. | `v3.4.3+` sürümünde `extractWebClientIP` otomatik `CF-Connecting-IP` / `X-Forwarded-For` / `X-Real-IP` okur; eski paylaşımı `v3.4.3` ile açmanız yeterlidir. |
| **Transfer `PAUSED_QUOTA` durumuna geçti** | Günlük 700 GiB yumuşak sınır aşıldı veya Drive depolama alanı doldu. | İsterseniz Drive alanını boşaltın ya da geçici istisna gerekiyorsa `config.json` içinde `daily_upload_soft_limit_gb` değerini ayarlayın (uygulamayı kapatıp düzenleyin). |
| **Sürekli Google API `429` hız sınırı uyarısı** | Eşzamanlı worker sayısı API kotasını zorluyor. | `config.json` veya Ayarlar'dan `concurrency_mode: "auto"` (AIMD) modunu seçin; sistem hızı otomatik optimize edecektir. |
| **Google hesabı `invalid_grant` / oturum yenileme hatası veriyor** | OAuth yenileme belirtecinin süresi dolmuş veya uygulama yetkisi kaldırılmış. | İlgili hesabı Ayarlar'dan yeniden yetkilendirin; çoklu hesaplarda diğer hesaplar etkilenmez. |
| **Windows `Program Files` altında ayarlar kaydedilmiyor gibi görünüyor** | `portable.flag` varlığı veya eksik kullanıcı izinleri. | Kurulu sürüm veriyi `%LOCALAPPDATA%\GDriveTools` içinde tutar; taşınabilir kullanmak istiyorsanız uygulamayı kullanıcı yazılabilir bir klasöre (örn. `D:\GDriveTools\`) açın. |
| **SFTP bağlantısı sunucu anahtarı uyuşmazlığıyla reddediliyor** | Karşı sunucunun SSH anahtarı yenilenmiş veya araya başka cihaz girmiş olabilir. | Sunucu değişikliğinden eminseniz veri dizinindeki `known_hosts.json` içinden yalnızca o ana bilgisayar kaydını kaldırıp yeniden bağlanın. |
| **Derin hata ayıklama gerekiyor** | `normal` günlük düzeyi yetersiz kalıyor. | Ayarlar → Günlük düzeyini **`debug`** yapın ve `enable_file_logging: true` iken `logs/` altındaki günlük dosyalarını inceleyin. |
