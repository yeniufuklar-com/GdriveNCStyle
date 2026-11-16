# Sertleştirme Turu 2: Windows Kurulu Düzen Veri Klasörü, Güvenlik Taramaları ve Küçük Açıklar — Uygulama Planı

> **Durum:** PLAN — onay bekleniyor (AGENTS.md: kod değişikliği, derleme, sürüm ve Drive senkronu için açık onay gerekir).
> **Tarih:** 15 Kasım 2026 · **Taban:** `master` @ `3810e48` (v2.7.0) · **Önerilen dal:** `hardening/windows-datadir-and-scans`
> **Kaynak:** `docs/HANDOVER_2026-11.md` §9'a girmemiş üç bulgu grubu (madde 1: Windows kurulum klasörü izinleri; madde 2: taranmamış bağımlılıklar ve CSP; madde 3: küçük açıklar).

## 0. Değişmeyecekler (sert kısıtlar)

| # | Kısıt | Nasıl korunur |
|---|---|---|
| K1 | **Windows taşınabilir (portable) sürüm** ve herhangi bir klasörden çalışan `GDriveTools.exe` bugünkü gibi **kendi klasörüne** yazar. | Yeni kural yalnızca "Program Files altında kurulu" düzeni tanır; başka her yer bugünkü davranışta kalır. `portable.flag` kaçış kapağı eklenir. Test: Windows karar tablosu. |
| K2 | **Linux** (ikili, `.deb`, AppImage) davranışı **değişmez**. | `pkg/appdir`'in Linux/macOS dalına dokunulmaz; mevcut `pkg/appdir` ve kök paket testleri aynen geçmeli. Yeni kod yalnızca `GOOS=="windows"` dalında. |
| K3 | Geliştirici düzeni (`build/bin`) ve mevcut hesapların/ayarların **kaybolmaması**. | Taşıma "kopyala, doğrula, sonra sil" sırasıyla; doğrulama başarısızsa kaynak silinmez. |
| K4 | v2.5.x–v2.7.0 güvenceleri (MD5 taşıma, token silme kuralı, TOFU, atomik yazma, kilit sırası) bozulmaz. | Mevcut tüm testler + inceleme. |

## 1. Madde 1 — Windows kurulu düzende veri klasörü ve kurulum izinleri

### 1.1 Mevcut durum ve neden böyle
- `build/windows/installer/project.nsi:240-242`: `icacls "$INSTDIR" /grant *S-1-5-32-545:(OI)(CI)M /T` — **tüm yerel kullanıcılara** `C:\Program Files\GDriveTools` altında özyinelemeli Değiştir izni. Yorum satırındaki gerekçe: kullanıcıların ayar/hesap/token/log yazabilmesi.
- Kök neden: Windows'ta `pkg/appdir` kuralı "her zaman exe klasörü" (portable-öncelikli tasarım, `PROJECT_STATE.md` "Tek Başına Çalışabilir Dağıtım"). Program Files normal kullanıcıya yazılamaz; izin verilmezse Windows yazmaları `%LOCALAPPDATA%\VirtualStore`'a yönlendirir (`app.go` `OpenWorkingFolder` bunun için özel kod taşır).
- Bu tasarımın güvenlik ödünleşimi **hiçbir belgede kayıtlı değil** (belge/commit araması: kayıt yok).

### 1.2 Risk
1. Program dosyaları (`GDriveTools.exe`, `Uninstall.exe`) normal kullanıcı/süreç tarafından değiştirilebilir (yönetici o dosyayı çalıştırınca yetki yükselmesi).
2. `tokens/`, `credentials.json`, `accounts.json`, `.master_key`, `queue.db` makinedeki her yerel kullanıcıya açık.
3. Çoklu kullanıcılı makinede kullanıcılar aynı hesapları ve aynı kuyruğu paylaşır (istenmeyen davranış).

### 1.3 Tasarım

**A. Düzen tespiti (yalnızca Windows)** — `pkg/appdir` içinde saf karar fonksiyonu (enjekte edilebilir `GOOS`, ortam değişkenleri, dosya var mı sorgusu):

| Koşul | Veri klasörü |
|---|---|
| Exe yanında `portable.flag` var | exe klasörü (K1 kaçış kapağı) |
| Exe klasörü `%ProgramFiles%`, `%ProgramFiles(x86)%` veya `%ProgramW6432%` **altında** | **`%LOCALAPPDATA%\GDriveTools`** (kullanıcıya özel) |
| Diğer her yer (taşınabilir ZIP, `build/bin`, kullanıcı klasörleri, `D:\Araçlar\…`) | exe klasörü — **bugünkü davranış** |
| `%LOCALAPPDATA%` okunamıyor/oluşturulamıyor | exe klasörü (bugünkü davranış; çökme yok) |

Yol karşılaştırması büyük/küçük harfe duyarsız, normalize edilmiş (`\` ve `/`, sondaki ayraç, `..`). Çevre değişkeni sembolik bağ/kardeş klasör (`Program Files2`) tuzaklarına karşı "öneke tam klasör sınırında" eşleşir.

**B. Kurulu düzende uygulama içi sonuçlar** (Linux'taki `~/.config` düzeniyle aynı mantık yeniden kullanılır, yeni kod azdır):
- `LegacyLookups()` = false (çalışma dizini / `build/bin` yedekleri kapalı).
- Dil sözlükleri gömülü kopyadan sunulur (`extractLang := appdir.IsExeDir()` zaten false döner).
- M1 kuralı ("exe klasöründe veri varsa tercih") **Windows kurulu düzende uygulanmaz** (aksi halde taşıma yok sayılırdı).
- `OpenWorkingFolder` ve `GetSetupStatus().BaseDir` yeni klasörü gösterir; VirtualStore yönlendirmesi yalnızca exe-klasörü düzeninde.
- Açılış logu yeni bir kaynak etiketiyle (`kurulu düzen: …\AppData\Local\GDriveTools`) yazılır.

**C. Veri taşıma (ilk açılışta, `queue.db` açılmadan önce, kurulu düzende)**
- **Ne zaman:** hedefte `config.json` ve `accounts.json` yok **ve** kaynakta bunlardan biri var.
- **Kaynak sırası:** (1) exe klasörü (`C:\Program Files\GDriveTools`), (2) o kullanıcının `…\VirtualStore\Program Files\GDriveTools` klasörü (izin yokken yönlendirilmiş eski veriler).
- **Kapsam:** `config.json`, `accounts.json`, `credentials.json`, `tokens\`, `.master_key`, `favorites.json`, `remote_profiles.json`, `known_hosts.json`, `queue.db` (+ `-wal`, `-shm` varsa). `logs\` taşınmaz (kayıp kabul edilebilir; yeni log başlar). `.master_key` **mutlaka** `remote_profiles.json` ile birlikte (parolalar çözülemez olmasın).
- **Yöntem (K3):** geçici klasöre kopyala → her dosya için boyut + SHA-256 doğrula → hedef klasöre atomik yeniden adlandır → `.migrated-from-programfiles` işaret dosyası yaz (tekrar denemeyi önler) → **ancak o zaman** kaynak dosyaları silmeyi dene. Doğrulama başarısızsa kaynak dokunulmaz, hedef temizlenir, uyarı loglanır, uygulama kaynaktan okumaya düşmeden **boş** başlamaz: hata arayüzde gösterilir ("verileriniz bulunamadı, taşıma başarısız oldu") ve yeniden denenir.
- **Silinemeyen kaynak:** loglanır ve arayüzde bir kez uyarılır; kaldırma sırasında silinir (bkz. D-W3).
- **Çoklu kullanıcı:** taşımayı ilk açan kullanıcı alır; diğer kullanıcılar boş başlar (artık hesaplar paylaşılmaz). Belgelenir.

**D. Kurulum programı (`project.nsi`)**
- **Yeni kurulum:** `icacls … /grant` satırı **kaldırılır**; Program Files varsayılan (yalnızca Yöneticiler değiştirir; Users okur/çalıştırır).
- **Güncelleme (eski v2.0–v2.7.0 kurulumu üzerinde):** (a) `icacls "$INSTDIR" /remove:g *S-1-5-32-545 /T` ile eski geniş izin kaldırılır; (b) yalnızca **bulunan eski veri öğeleri** için (yukarıdaki kapsam listesi) `Users:(M)` verilir — uygulamanın taşıma sonrası kaynağı silebilmesi için; (c) kök klasörde ve program dosyalarında yazma izni **kalmaz**.
- **Kaldırma:** "Ayarları koru" seçeneği artık `%LOCALAPPDATA%\GDriveTools`'ı korur; "tam kazıma" yolu zaten bu klasörü siler. Program Files'ta kalmış eski veri öğeleri her iki yolda silinir.
- `RequestExecutionLevel admin` ve `InstallDir` değişmez.

### 1.4 Testler
- **Birim (Linux'ta çalışır):** karar tablosu (`GOOS=windows` enjeksiyonu): Program Files / (x86) / W6432 altı → kurulu; `portable.flag` → exe; `D:\…`, `C:\Users\…`, `C:\Program Files2\…`, büyük/küçük harf, ayraç varyantları → exe; `LOCALAPPDATA` boş → exe. Linux/macOS dalı için mevcut tablolar **değişmeden** geçmeli (K2).
- **Taşıma (geçici klasörlerle):** tam başarı; yarıda kesilen kopya (temizlenir, yeniden denenir); hedefte veri varken dokunmama; doğrulama hatası → kaynak silinmez; `queue.db` + WAL; `.master_key` ile `remote_profiles.json` birlikte; kaynakta yazma izni yokken silme hatası tolere edilir; VirtualStore kaynağı; idempotans (ikinci açılış hiçbir şey yapmaz).
- **Kök paket:** kurulu düzen simülasyonuyla `BootstrapEnvironment`, `queueDBPath`, dil sunumu, `GetSetupStatus`.
- **Kurulum betiği:** `makensis` ile **geçici bir `.nsi` kopyasından** derleme denemesi (gerçek `build/bin` kurulum programının üzerine yazılmaz — hafıza notu); betikte `grant … /T` satırının bulunmadığı, `remove:g` ve dar izin satırlarının bulunduğu metin testi.
- **Tüm paket seti:** `go build ./... && go vet ./... && GOOS=windows go vet . ./pkg/...`, `go test -race -count=1 ./...`, simülasyon etiketi, arayüz regresyonu.

### 1.5 Sizin Windows'ta yapacağınız doğrulama (kurulum programı Linux'ta sınanamaz)
1. **Yeni kurulum** (temiz makine/VM): kurulum → hesap ekle → ayarlar kalıcı mı, veri `%LOCALAPPDATA%\GDriveTools` altında mı, `C:\Program Files\GDriveTools`'a yazılmıyor mu; `icacls "C:\Program Files\GDriveTools"` çıktısında Users'ta yalnızca `(RX)`.
2. **v2.7.0'dan güncelleme** (verili kurulum): 3 hesap, ayarlar, kuyruk, favoriler geldi mi; eski veri Program Files'tan silindi mi; ikinci açılış sorunsuz mu.
3. **Taşınabilir ZIP:** ayrı klasörde çalıştır; veri **aynı klasöre** yazılıyor mu (K1).
4. **İkinci Windows kullanıcısı:** boş başlıyor mu, ilk kullanıcının token'larına erişemiyor mu.
5. **Kaldırma:** "ayarları koru" ve "tam kazıma" her ikisi.

### 1.6 Riskler ve azaltma
| Risk | Azaltma |
|---|---|
| Taşıma hatası = hesap kaybı hissi | Kopyala-doğrula-sonra-sil; başarısızlıkta kaynak durur; yedek niyetine kaynak ilk sürümde **silinmez** seçeneği (D-W3) |
| Installer'ın yanlış ACL'si kullanıcıyı kilitler | Yalnızca eski veri öğelerine dar izin; geri dönüş: eski installer sürümü; sizin test VM adımı zorunlu |
| `Program Files` dışına kurulan özel kurulumlar | Tespit yalnızca Program Files altı; diğerleri bugünkü gibi (K1) |
| Güncelleme sırasında uygulama açık | Mevcut installer kapatma davranışı korunur; taşıma uygulama başlarken yapılır |

## 2. Madde 2 — Taranmamış bağımlılıklar ve Content-Security-Policy

### 2.1 Bağımlılık taramaları (kod değişikliği yok, önce ölç)
- `govulncheck` kurulu değil → `go install golang.org/x/vuln/cmd/govulncheck@<sabit sürüm>` ve `npm audit` (yalnızca okuma; ağ erişimi gerekir).
- Çıktı `docs/SECURITY_SCAN_2026-11.md` olarak kaydedilir: her bulgu için **ulaşılabilir mi** (govulncheck çağrı grafiği), etki, düzeltme sürümü, önerilen eylem.
- **Otomatik güncelleme yapılmaz.** Düzeltme gerektiren bulgular için ayrı, küçük ve test edilmiş sürüm artırımı önerilir; bağımlılık atlayışları (Wails, Vite) sizin onayınızla ayrı iş olur.
- Sonuç görülmeden "temiz" ya da "açık var" iddia edilmez (rapor §10 madde 10'daki kural).

### 2.1.1 Tarama sonucu ve alınan karar (15 Kasım 2026, `docs/SECURITY_SCAN_2026-11.md`)
`govulncheck` (v1.9.0) Linux ve Windows'ta aynı **43 ulaşılabilir zafiyet** buldu: 31'i Go 1.26.0 standart kitaplığında, 5'i `golang.org/x/net` v0.58.0'da, 2'si `golang.org/x/crypto` v0.55.0'da, 1'i `google.golang.org/grpc` v1.83.0'da. `npm audit` 7 bulgu (1 kritik) verdi; hepsi derleme/geliştirme araçlarında (uygulama paketine girmiyor).
**Karar (proje sahibi onayladı):** (1) Derleme Go sürümü **1.26.11**'e çıkarılır (`go.mod`'a `toolchain go1.26.11` satırı; `go` yönergesi 1.26.0 kalır); (2) `x/net` → v0.60.0, `x/crypto` → v0.56.0, `grpc` → v1.83.1 (en küçük düzeltme sürümleri; yalnızca küçük sıçrama). Bu iki iş **tek ve ayrı bir commit** olarak yapılır; sonra tarama yinelenip ulaşılabilir sayının düştüğü kanıtlanır. npm/vite/capacitor bu turda **yapılmaz** (yalnızca derleme zamanı; ayrı plan).
**Kabul ölçütü:** tam test seti (yarış dedektörüyle, Windows `go vet`, simülasyon, arayüz) yeşil; tarama yeniden çalıştırıldığında Go standart kitaplığı bulguları sıfır, üç modülün bulguları sıfır; yeni bulgu çıkarsa raporlanır.
**Risk ve azaltma:** `toolchain` satırı Go'nun yeni sürümü kendiliğinden indirmesine yol açar (ağ erişimi; ilk derlemede ~tek seferlik indirme) — derleme betikleri ve Wails CLI'ın `go`'yu bu şekilde bulması denenir; bir modül güncellemesi test kıran bir davranış değişikliği getirirse o modül tek tek geri alınır ve raporlanır.

### 2.2 Content-Security-Policy
- **Bulgular:** `frontend/index.html`'de satır içi olay yöneticisi yok (`onclick=` vb. 0), tek modül betiği (`./src/main.js`), dış `http(s)` kaynağı yok; ancak `innerHTML` ~93 yerde kullanılıyor (kaçışlama `escapeHtml`'e bağlı) ve JS ile üretilen HTML'de `style="…"` öznitelikleri olabilir.
- **Çalışma:** (1) kaynak envanteri: betik, stil (satır içi öznitelikler dahil), görsel (`data:`, `blob:`), `fetch`/WebSocket/Wails çalışma zamanı kaynakları, WebView2 (Windows) ve WebKitGTK (Linux) farkları. (2) Aday politika: `default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'` — envantere göre gevşetilir/sıkılaştırılır; `'unsafe-eval'` kabul edilmez. (3) `<meta http-equiv="Content-Security-Policy">` olarak eklenir. (4) Başsız Chrome harness'ı + 20 regresyon paketi + konsol CSP ihlali taraması.
- **Riski:** arayüzün sessizce bozulması. Azaltma: ihlal taraması sıfır olmadan birleşmez; Windows ve Linux gerçek pencerede sizin doğrulamanız (tema, kuyruk çekmecesi, önizleme, ayarlar, dil seçici) zorunlu; geri dönüş tek satır.

## 3. Madde 3 — Küçük açıklar

| # | Konu | Çalışma | Test |
|---|---|---|---|
| 3a | `credentials.json` içe aktarma atomik değil (`pkg/gdrive/auth.go:92` düz `os.WriteFile`) | `fsutil.WriteFileAtomic(…, 0600)` ile değiştir (diğer tüm gizli dosyalarla aynı) | Mevcut atomik yazma test kalıbı: yarıda kesilen yazmada eski dosya bozulmaz |
| 3b | Arşiv önizleme/çıkarma: sınır yok olabilir | **Önce salt okunur denetim:** `ListArchiveEntries`, `ExtractArchiveFile`, `InspectArchive`, dış araç çağrısı (`7z`/`unrar` için argüman enjeksiyonu `--` ile korunuyor, zaman aşımı 30 sn var; `cmd.Output()` çıktı boyutu sınırsız). Bulgulara göre: giriş sayısı, açılmış toplam boyut, sıkıştırma oranı ve dış araç çıktı boyutu üst sınırları (sabit + hata mesajı) | Üretilen küçük "bomba" zip/gzip (yüksek oran), çok girişli arşiv, dev çıktı veren sahte araç; bellek/süre sınırı |
| 3c | `ResolveTokenPath` göreli yolu önce çalışma dizinine bakıyor (`auth.go`, `legacyLookups` açıkken) | Göreli kayıtlı yol için **önce veri klasörü**, çalışma dizini yalnızca bulunamazsa (geliştirici düzeni). Portable düzende veri klasörü zaten exe klasörü olduğundan davranış aynı kalır (K1) | Çalışma dizininde sahte `tokens/` varken veri klasöründekinin seçildiği; geliştirici düzeni geriye uyumu |

## 4. Fazlar, sıra ve sürüm önerisi

| Faz | İçerik | Risk | Önerilen sürüm |
|---|---|---|---|
| **F1** | 2.1 taramalar, **2.1.1 Go 1.26.11 + 3 modül güncellemesi (ayrı commit)**, 3a, 3c, 3b denetimi + sınırlar | Düşük–orta (bağımlılık güncellemesi) | v2.7.1 (yama) |
| **F2** | Madde 1: Windows kurulu düzen + taşıma + installer | **Yüksek** (veri yeri değişir) | v2.8.0 (davranış değişikliği) |
| **F3** | 2.2 CSP | Orta (arayüz) | v2.8.0 ile birlikte ya da ayrı yama |

Sıra gerekçesi: F1 düşük riskli ve hemen kazanç; F2 gerçek Windows doğrulaması gerektirdiği için ayrı bir aday sürüm olarak sizin test turunuzdan geçer; F3 arayüzü etkilediğinden F2'den sonra, ayrı doğrulanır.

## 5. Yürütme biçimi (AGENTS.md ve orkestrasyon kuralları)
- Yeni dal: `hardening/windows-datadir-and-scans`; paket başına yerel commit; **push, birleştirme, sürüm artırımı, derleme ve Drive senkronu her biri için ayrıca sizden onay**.
- Uygulamayı Opus alt ajanları yazar, ayrı bir Opus incelemesi salt okunur denetler, ben her teslimi testle doğrularım (rapor "iddia"dır).
- Derleme gerektiğinde: önce sürüm numarasını sorarım; Drive senkronu varsayılan olarak **atlanır** (python3 shim), siz isterseniz yapılır.
- Gerçek hesapla çalışma kuralları (plan §5.4-A) geçerli kalır; bu tur için gerçek Drive gerekmez.

## 6. Kararlar (onayınız gerekiyor)

| # | Karar | Önerim |
|---|---|---|
| D-W1 | Windows kurulu düzende veri klasörü | `%LOCALAPPDATA%\GDriveTools` (makineye özel, dolaşıma girmez; token ve SQLite için doğru) — alternatif `%APPDATA%` |
| D-W2 | Kurulu düzen tespiti | Program Files altı **ve** `portable.flag` yok — alternatif: kurucunun bıraktığı işaret dosyası (daha açık ama kopyalanan klasörde yanıltır) |
| D-W3 | Taşıma sonrası eski veri | Doğrulama sonrası **sil** (aksi halde sızıntı sürer); ilk sürümde silme yerine yeniden adlandırma ve kaldırmada silme seçeneği de mümkün |
| D-W4 | Çoklu kullanıcı | İlk açan kullanıcı taşır, diğerleri boş başlar |
| D-W5 | Faz sırası ve sürüm | F1→v2.7.1, F2(+F3)→v2.8.0 |
| D-S1 | Bağımlılık düzeltmeleri | **Karar verildi (15 Kasım):** Go 1.26.11 toolchain + `x/net`, `x/crypto`, `grpc` küçük sürüm artışı → F1'e dahil (§2.1.1); npm/vite/capacitor kapsam dışı |

## 7. Kapsam dışı
- Windows taşınabilir sürümün veri yerinin değiştirilmesi (K1), Linux düzeninin değiştirilmesi (K2).
- Wails/Vite büyük sürüm atlayışları (taramadan sonra ayrı plan).
- Yeni özellik; yalnızca güvenlik ve dayanıklılık.
