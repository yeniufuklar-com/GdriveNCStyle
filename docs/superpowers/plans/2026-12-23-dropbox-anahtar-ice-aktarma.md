# Dropbox App Key İçe Aktarma — Tasarım ve Uygulama Planı

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:subagent-driven-development. Steps use checkbox syntax.

**Goal:** Kullanıcı kendi Dropbox App Key'ini yardım ekranından bir kez girer veya bir dosyadan içe aktarır; dağıtılan paketlerde App Key bulunmaz.

**Neden:** Pakete gömülü anahtarı kullanan herkes geliştiricinin Dropbox uygulamasına bağlanır (50 kullanıcıda Production onayı zorunlu, kötüye kullanımda uygulama durdurulabilir). Google Drive'daki `credentials.json` akışının karşılığı isteniyor.

**Değerlendirilen yollar:** (A) paketlerden çıkar + içe aktarma ekranı — **kullanıcı bunu seçti (2026-12-23)**; (B) gömülü kalsın + isteğe bağlı içe aktarma — paketi alan herkes aynı uygulamaya bağlanır.

**Tech Stack:** Go 1.27.5, Wails v2, Vanilla JS/Vite, 9 dil dosyası (`lang/*.json`).

## Global Constraints

- Dosya adı `dropbox_app_keys.json`, uygulama veri klasöründe (`appdir.Dir`), izin 0600, `fsutil.WriteFileAtomic`. Biçim: `{"version":1,"full":"<key>","app_folder":"<key>"}`; boş alan yazılmaz.
- Öncelik: kullanıcının dosyası, yoksa derlemede gömülen (`FullDropboxAppKey`/`AppFolderDropboxAppKey` değişkenleri kalır).
- Geçerli anahtar: kırpıldıktan sonra `^[A-Za-z0-9]{8,64}$`. Geçersiz veya tümü boş girdi hiçbir şeyi değiştirmez.
- App Secret hiçbir yerde istenmez, okunmaz, yazılmaz. Anahtar değerleri loglanmaz.
- Hiçbir hata yolunda token dosyası veya hesap kaydı silinmez (bugünkü yeni hesap ekleme geri alması hariç).
- Yeni metinler 9 dilin hepsinde. Türkçe metin sade olsun.
- Repo herkese açık: gerçek anahtar, e-posta, sunucu adresi yok; testlerde `testfullkey0001` gibi uydurma değerler.
- Sürüm numarası değişmez; derleme betiği çalıştırılmaz; push yok.

## Review Focus

1. 3.11.22'de (gömülü anahtarla) bağlanmış, `app_key` alanı olmayan hesap: anahtar içe aktarılınca yeniden giriş yapmadan çalışır.
2. Anahtar sonradan değiştirilir: eski hesap kendi anahtarıyla yenilenmeye devam eder.
3. Yalnızca bir modun anahtarı olan dosya: diğer modun kayıtlı anahtarı silinmez.
4. Bozuk `dropbox_app_keys.json`: program açılır, durum "okunamadı" der, dosya kullanıcı yenisini kaydetmeden ezilmez.
5. Yanlış anahtar: hesap eklenemez veya yenilenemez; token durur, mesaj anahtara yönlendirir.

### Task 1: Anahtar deposu ve hesap bağı (`pkg/dropbox`)

**Files:** Create `pkg/dropbox/app_keys.go`, `pkg/dropbox/app_keys_test.go`. Modify `modes.go`, `oauth.go`, `account_manager.go`, `pkg/datamigrate/migrate.go` (Items), `.gitignore`.

**Produces:**
- `type AppKeys struct { Full, AppFolder string }` (JSON `full`, `app_folder`)
- `func ParseAppKeysFile(data []byte) (AppKeys, error)`
- `func MergeAppKeys(in AppKeys) error` — dolu alanları günceller, boş alanlara dokunmaz (içe aktarma)
- `func SetAppKeys(in AppKeys) error` — ikisini de yazar, boş alan o modun kullanıcı anahtarını kaldırır (elle giriş)
- `func ExportAppKeys() ([]byte, error)` — kullanılan anahtarlar; hiç yoksa `ErrNotConfigured`
- `IntegrationStatus` ek alanları: `full_source`, `app_folder_source` (`"user"|"builtin"|""`), `full_key`, `app_folder_key` (yalnızca kullanıcı anahtarı, form doldurmak için), `keys_error`, `redirect_url`, `scopes`
- `AccountProfile.AppKey` (`json:"app_key,omitempty"`)

- [ ] `AppKeyForMode` önceliği: kullanıcı, sonra gömülü. Test: ikisi, yalnız biri, hiçbiri.
- [ ] Yeni hesap: OAuth'un başında seçilen anahtar hem yetkilendirmede hem ilk istemcide kullanılır ve profile yazılır (akış sürerken anahtar değişse bile). Aynı e-postayla yeniden ekleme `AppKey`'i de günceller.
- [ ] Hesabın istemcisi önce `profile.AppKey`, boşsa `AppKeyForMode` kullanır. Boş olan, başarılı bir token **yenilemesinden** sonra kullanılan anahtara sabitlenir; yalnızca süresi dolmamış erişim token'ı kullanıldıysa sabitlenmez (anahtar kanıtlanmamıştır). Test sahte token sunucusuyla: yenileme isteğindeki `client_id` doğrulanır.
- [ ] Yanlış anahtar hataları (`invalid_client`, `invalid_grant`): token ve profil durur; hata, hesabın başka bir App Key ile bağlanmış olabileceğini ve Yardım > Dropbox Kurulumu'nu söyler.
- [ ] `dropbox_app_keys.json` `datamigrate.Items` ve `.gitignore`'a eklenir (kökte ve `build/bin` altında).

### Task 2: Uygulama API'si ve yardım ekranı

**Files:** Modify `app.go`, `frontend/index.html` (`modal-credentials-guide`), `frontend/src/modules/settings.js`, `frontend/src/modules/tabNCommander.js` (durum ipucu), `lang/lang_*.json`, `frontend/wailsjs/go/**`; Create `frontend/test_dropbox_keys.mjs` ve `test:regression` zincirine ekle.

**Produces (App):** `ImportDropboxAppKeysFile() (bool, error)` (dosya penceresi), `SaveDropboxAppKeys(full, appFolder string) error`, `ExportDropboxAppKeysFile() (bool, error)` (kaydet penceresi, varsayılan ad `dropbox_app_keys.json`, 0600), `OpenDropboxAppConsole()` (`https://www.dropbox.com/developers/apps`).

- [ ] Kılavuz penceresinde Google ve Dropbox iki sekme. Dropbox sekmesi: 1) Console düğmesi + talimat (Scoped access; Full Dropbox ve/veya App folder; yönlendirme adresi kopyalama düğmesiyle; 5 izin; izinlerden sonra Submit); 2) iki anahtar kutusu + Kaydet, Dosyadan İçe Aktar, Dışa Aktar, durum satırı; 3) Dropbox hesabı bağla düğmeleri. "App Secret'ı girmeyin veya paylaşmayın" notu.
- [ ] Yönlendirme adresi ve izinler `GetDropboxIntegrationStatus`'tan gelir, HTML'e yazılmaz.
- [ ] Anahtar yokken Dropbox ekleme düğmeleri devre dışı kalmaz; kılavuzun Dropbox sekmesini açar. NCommander'daki ipucu da oraya yönlendirir.
- [ ] Kaydetme/içe aktarma sonrası durum ve düğmeler yeniden başlatma olmadan güncellenir; anahtarı eksik diye bağlanamamış Dropbox hesapları NCommander'a yeniden kaydedilmeye çalışılır.
- [ ] Dinamik değerler `textContent`/`value` ile basılır. Tüm Dropbox metinleri `t()`/`data-i18n`, 9 dilde.

### Task 3: Derleme, belgeler

**Files:** Modify `scripts/build_linux.sh`, `scripts/build_windows.sh`, `scripts/build_windows.ps1`, `scripts/build_full_distribution.sh`, `.github/workflows/release.yml`, `scripts/dropbox_app_keys.local.env.example`, `README.md`, `CHANGELOG.md` (`[Unreleased]`).

- [ ] Betikler anahtarı yalnızca `GDT_EMBED_DROPBOX_KEYS=1` verilirse gömer; varsayılan çıktı "Dropbox App Keys: gömülmüyor". `release.yml`'den anahtar adımı ve secret'lar kalkar.
- [ ] `dropbox_app_keys.json` betiklerin koruma/geri yükleme listelerine girer; `.deb`, AppImage, taşınabilir ZIP ve NSIS paketlerine girmediği betiklerin kopyalama listelerinden doğrulanır.
- [ ] CHANGELOG "Yükseltmeden önce okuyun": Dropbox kullananlar yükseltmeden sonra anahtarı bir kez içe aktarmalıdır; bağlı hesaplar silinmez.

**Doğrulama:** `go test ./...`, `-race` (dropbox, kök paket), `go vet` Linux + `GOOS=windows`, `npm run test:regression`, `npm run build`, 9 dilde aynı anahtar kümesi.
