# Bağımlılık Güvenlik Taraması — 15 Kasım 2026

Kapsam: Plan `docs/PLAN_HARDENING_2_WINDOWS_DATADIR_AND_SCANS.md` §2.1. **Yalnızca ölçüm**: hiçbir bağımlılık, `go.mod`, `go.sum`, `package.json` veya `package-lock.json` değiştirilmedi; otomatik güncelleme yapılmadı. Aşağıdaki "etki" ve "eylem" sütunları öneridir, karar sahibe aittir.

## 1. Araçlar ve komutlar

| Öğe | Değer |
|---|---|
| govulncheck | v1.9.0 (geçici GOBIN'e kuruldu; `~/go/bin` dokunulmadı) |
| Zafiyet veritabanı | https://vuln.go.dev, "DB updated" 2026-11-11 02:51 UTC |
| Go (taramada kullanılan) | go1.26.0 linux/amd64 (`go.mod`: `go 1.26.0`, `toolchain` satırı yok) |
| npm / node | 10.9.2 / v18.19.1 |
| Tarama tarihi | 15 Kasım 2026 |

Komutlar (depo kökünden):

```
go install golang.org/x/vuln/cmd/govulncheck@latest
govulncheck ./...                        # Linux
GOOS=windows govulncheck ./...           # Windows
govulncheck -show verbose ./...          # ulaşılamayan bulguların listesi için (her iki GOOS)
cd frontend && npm audit --json          # salt okunur
```

Çıkış kodları: govulncheck her iki platformda 3 (bulgu var), npm audit 1 (bulgu var).

## 2. Özet

| Alan | Sonuç |
|---|---|
| Go, Linux | Kodunuz etkileniyor: 43 zafiyet (2 modül + standart kütüphane). Ek olarak içe aktarılan paketlerde 9, gerekli modüllerde 9 zafiyet var; çağrı yolu görülmüyor. |
| Go, Windows | Aynı 43 zafiyet (kimlikler birebir aynı). Ek olarak paketlerde 8, modüllerde 10 (GO-2026-4864 Windows'ta modül düzeyine düşüyor). |
| npm | 7 bulgu: 1 critical, 2 high, 4 moderate (toplam 132 bağımlılık: 100 prod, 33 dev, 25 opsiyonel). Hepsi geliştirme/derleme zamanı araçlarında; uygulama paketinde (`frontend/dist`) bunlara ait kod yok (bkz. §4). |

govulncheck'in son özet satırları (Linux ve Windows'ta aynı ilk paragraf):

> Your code is affected by 43 vulnerabilities from 2 modules and the Go standard library.
> This scan also found 9 vulnerabilities in packages you import and 9 vulnerabilities in modules you require, but your code doesn't appear to call these vulnerabilities.  (Linux)
>
> This scan also found 8 vulnerabilities in packages you import and 10 vulnerabilities in modules you require, but your code doesn't appear to call these vulnerabilities.  (Windows)

Bu çıktı "temiz" değildir; 43 ulaşılabilir bulgu raporlanmıştır.

## 3. Go bulguları

### 3.1 Genel değerlendirme

43 bulgunun 3 kaynağı vardır; **tek bir ortak neden**: derleme araç zinciri go1.26.0 ve üç modül sürümü eski.

| Kaynak | Mevcut | Düzeltme (ulaşılan bulgular için en yüksek) |
|---|---|---|
| Go standart kütüphanesi (31 bulgu) | go1.26.0 | go1.26.11 (GO-2026-6859 için gerekli en yüksek sürüm) |
| `golang.org/x/net` (5 bulgu) | v0.58.0 | v0.60.0 (ulaşılamayan 2 ek bulgu için v0.62.0) |
| `golang.org/x/crypto` (2 bulgu) | v0.55.0 | v0.56.0 |
| `google.golang.org/grpc` (1 bulgu) | v1.83.0 | v1.83.1 (paket düzeyi ulaşılamayan GO-2026-6443 için v1.83.2) |

Önemli not: Standart kütüphane bulguları `go.mod` içindeki bağımlılıklarla değil, uygulamayı **derleyen Go sürümüyle** ilgilidir. Yani çözüm `go.mod` değil, derleme makinesindeki ve CI'daki Go sürümünü 1.26.11'e (veya daha yenisine) çıkarmaktır. Bu, ikili dosyaları yeniden derlemeyi gerektirir; var olan sürümlü ikililer eski stdlib ile derlenmiş durumdadır.

Ulaşılabilirlik "REACHABLE" = govulncheck çağrı yığını gösteriyor. Aşağıdaki bulgularda hepsi bu sınıftadır. Çağrı yığınları örnek izlerdir (govulncheck genelde ilk 1-3 yolu gösterir).

### 3.2 Standart kütüphane (go1.26.0, hepsi REACHABLE)

| OSV | Başlık (özet) | Düzeltme | Bizim paketimizden örnek yol |
|---|---|---|---|
| GO-2026-6859 | net/http HTTP/1 sunucu çökmesi (MaxBytesReader) | 1.26.11 | `pkg/logger`, `pkg/ncommander/gdrive_source.go`, `pkg/gdrive/auth.go` (http.Client çağrıları) |
| GO-2026-6809 | crypto/x509 ele geçirilmiş ara sertifikaların güvenden çıkarılması | 1.26.10 | `pkg/ncommander/ftp_fxp.go` (TLS el sıkışma) |
| GO-2026-6613, 6605 | net/http CONNECT sonrası bağlantı senkron bozulması (sunucu/istemci) | 1.26.9 | `pkg/logger`, `pkg/ncommander/gdrive_source.go` |
| GO-2026-6608 | net/textproto MIME başlık bellek sınırı aşımı | 1.26.9 | `test/simulation/mock_drive_server.go` (yalnızca test aracı) ve ağ kodu |
| GO-2026-6607, 6090, 5856, 4870 | crypto/tls (ECH, post-handshake, KeyUpdate) | 1.26.2 - 1.26.9 | `pkg/ncommander/ftp_source.go` |
| GO-2026-6600, 6599, 6091, 4982, 4980, 4865, 4603 | html/template kaçışlama (XSS türleri) | 1.26.1 - 1.26.9 | `pkg/gdrive/auth.go` (OAuth geri dönüş sayfası), `pkg/ncommander/operations.go` |
| GO-2026-6218, 4601 | net/url ayrıştırma | 1.26.1 - 1.26.6 | `pkg/ncommander/gdrive_source.go` |
| GO-2026-6089, 5026, 4918 | net/http (ReadHeaderTimeout, Punycode, HTTP/2 SETTINGS döngüsü) | 1.26.3 - 1.26.6 | `pkg/gdrive/auth.go`, `pkg/ncommander/gdrive_source.go` |
| GO-2026-6088 | encoding/xml özyineleme derinliği | 1.26.6 | `pkg/ncommander/preview.go` |
| GO-2026-5972 | encoding/asn1 özyineleme derinliği | 1.26.6 | `pkg/ncommander/sftp_source.go` |
| GO-2026-5039 | net/textproto hata iletisinde kaçışsız girdi | 1.26.4 | `pkg/ncommander/operations.go` |
| GO-2026-5037, 4947, 4946, 4866, 4600, 4599 | crypto/x509 sertifika doğrulama (isim kısıtı, zincir, politika) | 1.26.1 - 1.26.4 | `pkg/ncommander/ftp_fxp.go` |
| GO-2026-4986, 4977 | net/mail ikinci dereceden dize birleştirme | 1.26.3 | `pkg/gmail/attachments.go` |
| GO-2026-4971 | net: NUL bayt ile Dial/LookupPort paniği (Windows) | 1.26.3 | `pkg/ncommander/sftp_source.go` |
| GO-2026-4869 | archive/tar sınırsız ayırma (eski GNU sparse) | 1.26.2 | `pkg/ncommander/archive_inspector.go` |
| GO-2026-4602 | os: FileInfo, Root dışına çıkabilir | 1.26.1 | `pkg/gdrive/auth.go` |

### 3.3 Modül bulguları (REACHABLE)

| OSV | Modül@sürüm | Düzeltme | Yol |
|---|---|---|---|
| GO-2026-6617, 6612, 6611, 6603 (HTTP/2 sunucu tarafı: HPACK yarışı, akış kontrolü, CPU, Trailer belleği) | golang.org/x/net@v0.58.0 | v0.60.0 | `pkg/gdrive/auth.go:351` |
| GO-2026-6610 (HTTP/2 taşıma, hatalı başlık) | golang.org/x/net@v0.58.0 | v0.60.0 | `pkg/gdrive/backoff.go:484` |
| GO-2026-6355, 6354 (ssh kanal kilitlenmesi, DoS) | golang.org/x/crypto@v0.55.0 | v0.56.0 | `pkg/ncommander/sftp_source.go:132` |
| GO-2026-6348 (gRPC HTTP/2 DATA parçalanması, OOM) | google.golang.org/grpc@v1.83.0 | v1.83.1 | `pkg/ncommander/ftp_fxp.go:51` (Google API istemcileri üzerinden) |

### 3.4 Ulaşılamayan (çağrı yolu görülmeyen) bulgular

Yalnızca bilgi; mevcut kodda çağrılmıyor, ancak bağımlılık güncellenirse zaten kapanır.

- Paket düzeyi (içe aktarılıyor, çağrılmıyor): GO-2026-6609, 6604 (Windows'ta Root.Mkdir kavşak izleme), 6443, 5942, 5038, 4981, 4976, 4970, 4864 (yalnızca Linux listesinde paket düzeyi).
- Modül düzeyi (gerekli, içe aktarılmıyor): GO-2026-6866, 6860 (x/net/html, v0.62.0), 6441 (grpc xDS RBAC, v1.83.1), 6222, 5066, 5062, 5061, 4961 (x/image, v0.45.0), 5932 (x/crypto/openpgp, bakımsız paket; düzeltme "pseudo-version").
- Dikkat: `x/image` bulguları çağrılmıyor görünse de uygulama görsel önizleme yapıyorsa (WEBP/TIFF) `x/image` doğrudan dolaylı olarak devreye girebilir; govulncheck çağrı yolu bulmadığı için sonuç "ulaşılamaz"dır, ama bu statik analizin sınırıdır (yansıma/eklenti yolları görülmez).

### 3.5 Bu uygulama için sömürülebilirlik değerlendirmesi

Uygulama bir masaüstü istemcisidir; kendi yerel arayüzünü yükler; yalnızca Google API'leri ile FTP/SFTP sunucularıyla konuşur. Bu varsayımlarla:

- **HTTP/1 ve HTTP/2 *sunucu* bulguları** (GO-2026-6859, 6617, 6612, 6611, 6603, 6348'in sunucu yönü): Uygulamanın internete açık bir HTTP sunucusu yok. Ancak `pkg/gdrive/auth.go` OAuth için yerel geri dönüş (loopback) HTTP dinleyicisi açıyor olabilir (çağrı yığını `auth.go` içinden geçiyor). Bu dinleyici yalnızca OAuth sırasında kısa süre açık ve 127.0.0.1'e bağlıysa saldırı yüzeyi çok dar (yerel süreç/kullanıcı); bağlama adresi ve süresi bu taramada **doğrulanmadı** (bkz. §6).
- **İstemci tarafı bulgular** (HTTP/2 taşıma, CONNECT, TLS, x509, xml/asn1): Google API'lerine ve kullanıcının girdiği FTP/SFTP sunucularına karşı. Kötü niyetli ya da ele geçirilmiş bir FTP/SFTP/FXP sunucusu kullanıcıyı DoS (CPU/bellek/çökme) veya sertifika doğrulama zafiyetlerine maruz bırakabilir. Kullanıcı güvenilmeyen sunucuya bağlanırsa gerçek risk budur. Google uçları için risk düşük.
- **html/template XSS bulguları**: Yerel OAuth sayfası gibi sabit şablonlarda kullanıcı denetimli girdi yoksa etkisi düşük; girdinin kaynağı doğrulanmadı.
- **archive/tar GO-2026-4869**: Kullanıcı kötü amaçlı bir `.tar` arşivini önizlerse bellek şişirme mümkün. Plan §3b ile ilişkili; gerçek tehdit.
- **net/mail** (`pkg/gmail`): Kötü amaçlı e-posta üstbilgisiyle CPU harcatma; Gmail içeriği özelinde gerçek.
- **crypto/x509 / TLS**: FTP(S)/FXP bağlantıları için gerçek; sertifika doğrulaması açıkken ilgili.

Sonuç: Tek tek şiddet değerlendirmesi yapılmadı (OSV kayıtlarında CVSS yok); genel görünüm "çoğu DoS/kaynak tüketimi, bir kısmı sertifika doğrulama". Kesin "sömürülebilir" ya da "sömürülemez" iddiası yoktur.

## 4. npm bulguları (`npm audit`, salt okunur)

Özet: **critical 1, high 2, moderate 4** (yedi paket). Hepsi `package.json`'daki `devDependencies` (vite) veya `dependencies` altındaki **`@capacitor/cli`** zincirindedir.

| Paket | Önem | Doğrudan? | Zafiyetler (örnek, advisory) | Tür | Düzeltme |
|---|---|---|---|---|---|
| tar | critical | dolaylı (@capacitor/cli) | GHSA-23hp-3jrh-7fpw (DoS) ve ~11 diğer node-tar advisory (yol aşımı, symlink/hardlink dosya yazma, ayrıştırma DoS); `<=7.5.20` | derleme/CLI | `npm audit` önerisi: `@capacitor/cli` 2.5.0 (major, anlamsız geri sürüm), gerçek çözüm: tar >= 7.5.21 sağlayan `@capacitor/cli` |
| @capacitor/cli | high | doğrudan | tar + rimraf zincirinden | derleme/CLI (Android) | aynı |
| vite | high | doğrudan | GHSA-4w7w-66w2-5vf9, GHSA-587h-7wmj-h5pm (launch-editor Windows, high), GHSA-fx2h-pf6j-xcff, GHSA-rq7h-c2jc-7f22, GHSA-9jrq-w75r-8gcw vb. (`<=6.4.3`) | dev sunucusu | vite 6.4.6 (major) |
| esbuild | moderate | dolaylı (vite) | GHSA-67mh-4wv8-2f99 (dev sunucusuna herhangi bir siteden istek), `<=0.24.2` | dev sunucusu | vite 6.4.6 ile |
| glob | moderate | dolaylı | GHSA-3g3m-2fjr-6pw4 | derleme/CLI | @capacitor/cli yükseltmesi |
| minimatch | moderate | dolaylı | GHSA-g3hv-75wg-m249 (ReDoS) | derleme/CLI | aynı |
| rimraf | moderate | dolaylı | glob üzerinden | derleme/CLI | aynı |

Kurulu sürümler (yerel `node_modules`): vite 5.4.21, esbuild 0.21.5, rollup 4.68.0 (`overrides`: `npm:@rollup/wasm-node`).

Uygulama paketinde mi? `frontend/dist` yalnızca `index.html` ve iki dosya içerir (`assets/index-*.js` ~274 KB, `assets/index-*.css` ~64 KB). Bu paketlerde "capacitor" geçen satır sayısı 0'dır (grep). `@capacitor/core` `src/modules/platformAdapter.js` içinde içe aktarılıyor, ama `dist` içindeki mevcut derleme onu içermiyor görünüyor (dist'in güncel olup olmadığı doğrulanmadı). Yani:

- **vite, esbuild, rollup, @capacitor/cli, tar, glob, minimatch, rimraf**: geliştirici makinesinde çalışan araçlardır; son kullanıcıya dağıtılan uygulamaya girmezler. Bulguların etkisi geliştirici makinesi ile sınırlıdır: Vite/esbuild bulguları yalnızca `vite` dev sunucusu çalışırken (`npm run dev`), tar bulguları yalnızca güvenilmeyen tar arşivi açan CLI komutlarında anlamlı.
- `@capacitor/cli` `dependencies` altında listelenmiş ama bir CLI aracıdır (Android köprüsü için); `devDependencies`'e taşınması düzenleme önerisi olabilir (karar sahibe ait).
- npm'in önerdiği `fixAvailable` değerleri (ör. `@capacitor/cli@2.5.0`) mantıksız geri sürümdür; otomatik düzeltmeyi (`npm audit fix --force`) **uygulamayın**.

## 5. Triaj ve önerilen eylemler

| # | Bulgu grubu | Ulaşılabilir mi? | Bu uygulamada etki | Önerilen eylem |
|---|---|---|---|---|
| 1 | Go standart kütüphane (31 OSV) | Evet (çağrı yığını var) | Çoğu istemci tarafı DoS/doğrulama; yerel OAuth dinleyicisi ve arşiv/e-posta ayrıştırma gerçek yüzey | Derleme araç zincirini go1.26.11'e (veya yeni yama sürümüne) yükselt; `go.mod`'a `toolchain go1.26.11` eklemeyi karar sahibi değerlendirsin; yeniden derle (sürüm numarası kullanıcıdan sorulmalı) |
| 2 | `x/net` v0.58.0 (5 OSV) | Evet | Yerel OAuth HTTP/2 yolu ve istemci taşıması | v0.60.0'a (tercihen v0.62.0, ulaşılamayan 2 bulguyu da kapatır) küçük bump; test paketi çalıştır |
| 3 | `x/crypto` v0.55.0 (2 OSV, ssh) | Evet (`sftp_source.go`) | Kötü niyetli SFTP sunucusu SSH kanal kilitlenmesi | v0.56.0'a bump |
| 4 | `grpc` v1.83.0 (1 OSV ulaşılabilir) | Evet (dolaylı, Google istemcileri) | Google uçlarına karşı düşük | v1.83.1 (tercihen 1.83.2) bump |
| 5 | `x/image` (5 OSV, ulaşılamaz) | Hayır | Çağrı yolu yok | x/image v0.45.0'a bump istenirse aynı turda yapılabilir; aciliyeti yok |
| 6 | `x/crypto/openpgp` GO-2026-5932 | Hayır | Paket içe aktarılmıyor | Yoksay; sebep: kullanılmıyor |
| 7 | npm: vite/esbuild | Dev sunucusunda | Yalnızca `npm run dev` sırasında yerel | Yoksay (üretim paketine girmiyor) veya Vite 5.x yama/6.x atlayışı **sahibin onayıyla ayrı iş** (plan: Vite atlayışı onay ister) |
| 8 | npm: @capacitor/cli, tar, glob, minimatch, rimraf | Hayır (uygulamaya girmiyor) | Yalnızca geliştirici makinesi | Yoksay veya `@capacitor/cli`'nın tar'ı güncelleyen sürümünü ayrıca ara; karar sahibine ait |

Notlar: (a) Go modül bump'ları (2-4) tek bir küçük, test edilmiş yama sürümü olarak yapılabilir; fakat bu görev kapsamında yapılmamıştır. (b) Hangi bulguların gerçekten çalışma zamanında tetiklenebileceği için govulncheck dışı manuel doğrulama (özellikle OAuth dinleyici bağlama adresi) gerekir.

## 6. Taranmayanlar / sınırlar

- Sistem kitaplıkları: Linux'ta WebKitGTK, GTK, libc vb.; Windows'ta sistem DLL'leri.
- WebView2 çalışma zamanı (Windows) ve WebKitGTK (Linux): Microsoft/dağıtım güncellemeleriyle yönetilir; taranmadı.
- Wails çalışma zamanı ikilileri ve CGO/ikili ek bileşenler yalnızca Go modülü olarak (govulncheck kaynak modunda) kapsanır; derlenmiş `build/bin` ikilileri bu taramada **okunmadı ve taranmadı**.
- Harici araçlar: `7z`, `unrar` ve benzeri sistem ikilileri.
- İçerik güvenliği ve uygulama mantığı açıkları (CSP, `innerHTML` kullanımı vb.) bu taramanın dışındadır (plan §2.2).
- govulncheck statik analizdir: yansıma, eklenti ve CGO yolları görülmeyebilir; "ulaşılamaz" kesin güvence değildir. Veritabanı yalnızca Go zafiyetlerini kapsar.
- `npm audit` yalnızca npm advisory veritabanını kullanır; Android/Capacitor yerel katmanı (Gradle bağımlılıkları) taranmadı.
- Yalnızca Linux ve Windows için `GOOS` taraması yapıldı (macOS, Android yok).
- Taramalarda `go install` yoluyla go1.26.11 araç zinciri indirildi (govulncheck v1.9.0 `go >= 1.26.0` gerektirdi; uygulama taraması yerel go1.26.0 ile yürüdü).
- Bulgu sayıları ve DB içeriği 15 Kasım 2026 tarihli anlık görüntüdür.

## 7. Önerilen sonraki adımlar

1. Karar: derleme Go sürümünü 1.26.11'e çıkar (stdlib bulgularının tamamı için). `toolchain` satırı eklenip eklenmeyeceğine karar ver.
2. Küçük, test edilmiş bir yama sürümünde `x/net` -> v0.62.0, `x/crypto` -> v0.56.0 (veya yenisi), `grpc` -> v1.83.2 bump'ı; ardından `govulncheck ./...` (Linux + Windows) tekrar çalıştırıp özet satırını karşılaştır.
3. Yerel OAuth geri dönüş dinleyicisini incele: yalnızca 127.0.0.1, kısa ömürlü, tek istekli mi (HTTP sunucu bulgularının gerçek yüzeyi).
4. Güvenilmeyen arşiv (tar/zip) önizlemesi ve Gmail ayrıştırması için sınırlar (plan §3b) önceliklendir.
5. npm tarafı: dev sunucu kullanımı dışında etkisi yok; Vite 5 -> 6 atlayışı ve `@capacitor/cli` güncellemesi sahibin onayıyla ayrı iş olarak planlansın. `npm audit fix --force` kullanma.
6. Taramayı CI/yayın öncesi kontrol listesine ekle; sonuç görülmeden "temiz" iddia etme.

## 8. Düzeltme sonrası yeniden tarama

Yapılan değişiklik (yalnızca bu iki kalem): `go.mod`'a `toolchain go1.26.11` satırı eklendi (`go 1.26.0` yönergesi korundu) ve üç modül en küçük düzeltici sürüme yükseltildi. `frontend/package*.json` değiştirilmedi.

| Öğe | Önce | Sonra |
|---|---|---|
| Go toolchain | go1.26.0 | go1.26.11 (`toolchain` satırı; `GOTOOLCHAIN=auto` ilk `go` komutunda indirir) |
| golang.org/x/net | v0.58.0 | v0.60.0 |
| golang.org/x/crypto | v0.55.0 | v0.57.0 (not: x/net v0.60.0 x/crypto >= v0.57.0 istiyor; v0.56.0 denendi, `go get` reddetti) |
| google.golang.org/grpc | v1.83.0 | v1.83.1 |

`go mod tidy` başka modül sürümü değiştirmedi (go.sum: yalnızca bu üç modülün satırları).

Komutlar:

```
go mod edit -toolchain=go1.26.11
go get golang.org/x/net@v0.60.0 golang.org/x/crypto@v0.57.0 google.golang.org/grpc@v1.83.1 && go mod tidy
govulncheck ./...                  # Linux
GOOS=windows govulncheck ./...     # Windows
govulncheck -show verbose ./...    # ulaşılamayan bulgular
```

Son özet satırları (Linux ve Windows birebir aynı):

> Your code is affected by 0 vulnerabilities.
> This scan also found 1 vulnerability in packages you import and 8 vulnerabilities in modules you require, but your code doesn't appear to call these vulnerabilities.

Kalan bulgular (hiçbiri çağrılmıyor / erişilemiyor; Linux ve Windows aynı küme):

| OSV | Modül | Kullanılan | Düzeltme | Durum |
|---|---|---|---|---|
| GO-2026-6443 | google.golang.org/grpc | v1.83.1 | v1.83.2 | içe aktarılan pakette, çağrı yolu yok (sunucu tarafı panic; uygulama gRPC sunucusu çalıştırmıyor) |
| GO-2026-6866 | golang.org/x/net | v0.60.0 | v0.62.0 | yalnızca modül düzeyi, erişilemez |
| GO-2026-6860 | golang.org/x/net | v0.60.0 | v0.62.0 | yalnızca modül düzeyi, erişilemez |
| GO-2026-6222 | golang.org/x/image | v0.41.0 | v0.45.0 | modül düzeyi, erişilemez |
| GO-2026-5066, -5062, -5061 | golang.org/x/image | v0.41.0 | v0.43.0 | modül düzeyi, erişilemez |
| GO-2026-4961 | golang.org/x/image | v0.41.0 | v0.42.0 | modül düzeyi, erişilemez |
| GO-2026-5932 | golang.org/x/crypto | v0.57.0 | v0.58.1-0.20261009181718-2f1f834330b2 (henüz etiketli sürüm yok) | modül düzeyi, erişilemez |

Sonuç: etkilenen (erişilebilir) zafiyet sayısı 43 -> 0. "Temiz" değil: 9 erişilemez bulgu kalıyor; bunlar için ayrı karar gerekir (özellikle x/image v0.45.0, x/net v0.62.0, grpc v1.83.2 küçük yükseltmeleri).

Derleme sistemi notu: Sürümler artık Go >= 1.26.11 ile derlenmelidir. `toolchain` satırı sayesinde PATH'teki `go` (>= 1.21) gerekli sürümü otomatik indirir; `wails build` ve `scripts/build_linux.sh`, `build_windows.sh`, `build_full_distribution.sh` PATH'teki `go`'yu çağırdığı için ek ayar gerekmez (çalıştırılmadan, yalnızca okunarak incelendi; hiçbirinde Go sürümü/GOTOOLCHAIN sabitlenmemiş, `wails.json`'da da yok). Dikkat: `.github/workflows/ci.yml` ve `release.yml` `go-version: '1.22'` kullanıyor; `go.mod` `go 1.26.0` istediğinden bu zaten `GOTOOLCHAIN=auto` ile ilgili sürümü indirmeye dayanıyor. Ağ/`GOTOOLCHAIN=local` olan ortamlarda derleme başarısız olur; CI'da `go-version-file: go.mod` kullanmak daha açık olur (yapılmadı).
