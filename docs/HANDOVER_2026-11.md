# GDrive Araçları — Devir Teslim Raporu (Kasım 2026, v2.7.0)

> **Tarih:** 15 Kasım 2026 · **Sürüm:** v2.7.0 · **Dal:** `master` (`73fb00d`, `origin/master` ile aynı, çalışma ağacı temiz)
> **Okuyucu:** proje sahibi ve projeyi devralacak mühendis/ajan.
> **Kapsam:** 10–11 Kasım 2026'daki iki çalışma dalgası (sertleştirme v2.5.0–v2.5.3; kota dayanıklılığı ve klasör akışı v2.6.0–v2.7.0) ve projeyi sürdürmek için gereken bilgi.
> **Kaynaklar:** `git log`, `CHANGELOG.md`, `PROJECT_STATE.md`, `docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md` (bundan sonra "plan"), iki özet belge, `AGENTS.md`, `scripts/`, kod. Bu raporda "doğrulanmadı" yazan her madde gerçekten denenmemiştir; sayılar komutla ölçülmüştür (§6.6).

---

## 1. Özet ve durum

| Konu | Durum |
|---|---|
| Sürüm | v2.7.0 (`app.go` `AppVersion`, `wails.json`, `frontend/package.json` aynı) |
| Dal | `master` = `origin/master` = `73fb00d` (özellik dalının birleştirme commit'i). Açık dal/PR yok. |
| Dalga 1 (10 Kasım) | Kod incelemesi + sertleştirme A–F (v2.5.0), Windows ikon/MSI düzeltmeleri (v2.5.1, v2.5.2), `.deb` masaüstü kısayolu (v2.5.3), depo hijyeni. Bitti. |
| Dalga 2 (10–11 Kasım) | Plan WP0–WP10: WP8 hariç hepsi uygulandı (WP8 ölçüme göre bilerek atlandı, karar D7). v2.6.0, v2.6.1, v2.6.2, v2.7.0 ve sonrasında WP9'un kalan kısmı (`6e7d901`, sürüm artırılmadı). Bitti, `master`'a birleştirildi. |
| Bekleyen | v2.7.0'ın Windows'ta gerçek kullanımı; plan §5.4 elle doğrulama listesinin 1, 2, 3, 5, 6, 7. maddeleri; çevirilerin ana dilde incelenmesi; günlük limitin gerçek Google davranışının gözlenmesi. Ayrıntı §10. |

**En önemli 5 risk**

1. **Gerçek Drive doğrulaması dar.** Gerçek Google Drive'da yalnızca WP6 (idempotent oluşturma) yolları sınandı. WP1–WP5, WP7, WP9, WP10 yalnızca sahte (mock) Drive sunucusu ve otomatik testlerle doğrulandı (§8).
2. **Günlük limit varsayımı.** Google'ın günlük yükleme sınırı rakamı, hata `reason` kodu, sıfırlama zamanı ve 24 saatlik bekleme gerçek hesapta hiç gözlenmedi. Uygulamanın kendi yumuşak limiti (varsayılan 700 GB) bir tahmindir.
3. **Arayüz gerçek pencerede sistematik denenmedi.** v2.6.1 ve v2.6.2 arayüz düzeltmeleri başsız Chrome ve otomatik testlerle doğrulandı; Windows ve Linux penceresinde denenmedi. Kullanıcının kendi kullanımında bulunan sorunlar (§2.3) bunun gerçek bir boşluk olduğunu gösterdi.
4. **Paylaşılan sürücüler (Shared Drive).** Kota koruması orada bilerek kapalı; kimlikli oluşturma/kopyalama ve kimliksiz yedek yolun orada devreye girmesi doğrulanmadı.
5. **Derleme betikleri Drive'a koşulsuz senkron yapar.** `scripts/build_full_distribution.sh`, `scripts/build_linux.sh`, `scripts/build_windows.sh` (ve `build_all.sh`) her çalıştırmada `scripts/sync_build_to_drive.sh` çağırır; `scripts/bump_version.sh` tam derlemeyi de başlatır. Kullanıcı onayı olmadan çalıştırmak AGENTS.md'yi ihlal eder (§7).

---

## 2. Zaman çizelgesi

### 2.1 Dalga 1 — Kod incelemesi ve sertleştirme (10 Kasım 2026)

Taban: v2.4.2 (`1751f9a`). `1751f9a..568b5e6` arası 15 commit; 81 dosya, 9731 ekleme, 822 silme (`git diff --shortstat`).

| Sürüm | Değişiklik | Commit |
|---|---|---|
| (v2.5.0 öncesi) | **A** — `pkg/fsutil.WriteFileAtomic` (geçici dosya + fsync + rename, 0600); `config.json`, `remote_profiles.json`, `favorites.json`, `.master_key` atomik; şifreleme hatasında parola düz metne düşmez; bozuk `.master_key` üzerine yazılmaz | `b53dd9b` |
| | **B** — token yalnızca kesin `invalid_grant`'ta silinir; OAuth geri dönüş adresi sertleştirildi (`state`, kaçışlama, zaman aşımı); bozuk `accounts.json` korunur ve yedeklenir; `tokens/` 0700 | `72567f6` |
| | **C** — NCommander taşımada kaynak yalnızca MD5 eşitliği kanıtlanınca silinir (`pkg/ncommander/move_verify.go`); mükerrer temizliği yalnızca MD5'i aynı dosyayı siler; eksik indirme reddedilir; rename ad doğrulaması; önizleme/zip boyut sınırları | `9803b88` |
| | **E** — SFTP sunucu anahtarı ve FTPS sertifikası için TOFU sabitleme (`known_hosts.json`), `[HOSTKEY_MISMATCH]`, arayüzde güvenli onay penceresi; C'nin SFTP/FTP dosya değişiklikleri de bu commit'te | `b42bd68` |
| | **D2** — Gmail izni eksikse token silinmez | `9482244` |
| | **D** — `authMu → engineMu → stateMu` kilit sırası; çalışan motor değiştirilmez; hesap değişiminde tüm motorlar yeni servise geçer (`UpdateService`); kök paket testleri gerçek kimlik bilgilerinden izole (`app_testmain_test.go`) | `c06e523` |
| | **F** — `build/deb_package/usr/bin/GDriveTools` git takibinden çıkarıldı, `known_hosts.json` yok sayılır | `a5148d7` |
| v2.5.0 | sürüm artırımı | `64ced7b` |
| v2.5.1 | Windows görev çubuğu ikonu: `build/windows/icon.ico` yeniden üretildi (16–128 BMP, 256 PNG); MSI kısayol ikonları | `ab97bb7`, `09b4a94` |
| v2.5.2 | NSIS kurulum programı eski MSI kurulumlarını kaldırır, bozuk adlı kısayolları temizler, kısayollara ikon atar; MSI dağıtımdan çıkarıldı | `b271cec`, `d3382fe` |
| v2.5.3 | `.deb` ilk kurulumda kullanıcı masaüstüne kısayol koyar (`scripts/deb/`) | `6d54d73`, `0d15a02` |
| — | `.gitignore`: `*.deb`, `*.msi`, `*.AppImage`, `*.zip`, `*.rar`, `*.7z`, `*.apk` | `568b5e6` |
| — | İki özet belge eklendi (sonradan değerlendirilip kısmen hatalı bulundu, §2.2) | `84c1616`, `6e0f38b` |

**"Paket G" hakkında:** Depoda "hardening G" etiketli commit yok; `git log --all` yalnızca A, B, C, D, D2, E, F'yi gösterir. `PROJECT_STATE.md` madde 30 "7 sertleştirme commit'i" (A, B, C, D, D2, E, F) ve "bağımsız son incelemede bulunan 15 bulgu düzeltildi" der. G'nin ayrı bir paket mi yoksa bu son inceleme turu mu olduğu depodan **doğrulanamadı**.

### 2.2 Dalga 2 — Kota dayanıklılığı ve klasör akışı (10–11 Kasım 2026)

Dal `feature/transfer-quota-and-folder-optimization`, taban `6e0f38b` (v2.5.3). Dalda 28 commit; `master`'a `73fb00d` ile birleştirildi. Birleştirmenin toplam farkı: 149 dosya, 26975 ekleme, 954 silme.

Başlangıç noktası: iki özet belge (`docs/TRANSFER_HARDENING_AND_SAFETY_EXECUTIVE_SUMMARY.md`, `docs/LAZY_FOLDER_CREATION_AND_STREAMING_PIPELINE_SUMMARY.md`) koda karşı değerlendirildi. Bazı iddialar ölçülmemiş veya hatalı çıktı (ör. bağlantı havuzu 256/128 yazıyor, kodda 128/64; "32 işçi" yazıyor, yapılandırma 16'nın üstünü 6'ya sıfırlıyordu; "%99,9 hızlanma" ölçülmemiş; var olmayan `executeTransferTask` adı). Bulgular planın §2'sinde (K1–K7, F1–F6); düzeltmeler iki belgenin başına "Düzeltme notu" olarak eklendi, gövdeleri tarihsel kayıt olarak bırakıldı.

| Sürüm | Paket / değişiklik | Commit |
|---|---|---|
| — | Plan belgesi | `918d32e` |
| (v2.6.0 öncesi) | WP9a — işçi sınırı 32 (sıfırlama yerine sınırlama), yükleme parçası bellek bütçesi eşzamanlılık ipucuna bağlı | `4e3b763` |
| | WP0 — ölçüm altyapısı, karakterizasyon testleri | `6f15e7e` |
| | WP1 — hata sınıflandırma, kalıcı hatada iş durdurma; inceleme düzeltmeleri | `ffbfc68`, `152b4f7` |
| | WP5 — iş ömürlü hedef klasör garantisi, FTP/SFTP klasör düzeltmesi | `24e083d` |
| | WP7 — işin yarattığı boş klasörlerin temizliği; WP5/WP7 inceleme düzeltmeleri | `1c36cfa`, `508f31e` |
| | WP2 — hesap bazlı hız sınırı koordinasyonu, ortak `Retry-After` | `7648dd5` |
| | WP3 — isteğe bağlı uyarlanabilir eşzamanlılık (AIMD) | `dd759b2` |
| | WP4 — kota ön kontrolü, günlük sayaç, `PAUSED_QUOTA`; inceleme düzeltmeleri | `9cdeb0c`, `385da94` |
| | WP10 — istek istatistikleri, bekleme göstergesi | `cd9e9b2` |
| v2.6.0 | sürüm artırımı | `12ac1d2` |
| | Wails modelleri yeniden üretildi | `c3f4adf` |
| v2.6.1 | `pkg/appdir`: program klasörü salt okunursa veri `~/.config/GDriveTools/`; inceleme düzeltmeleri; duraklatılmış iş kartı, duraklatma metni, durdurma sayımı | `e3ff2da`, `0baaae6`, `d737b2c`, `24d1343` |
| v2.6.2 | "Göz At" düğmesi genişliği, iki satıra sarılan duraklatma metni | `15a54f7`, `1ec8347` |
| — | Spike S6.1 ve S6.1b sonuçları (gerçek Drive) | `63f2c90`, `76b59c1` |
| v2.7.0 | WP6 — idempotent Drive oluşturma; gerçek Drive son kontrolü; sürüm artırımı | `a12f58d`, `bc40383`, `02225a2` |
| (v2.7.0 sonrası) | Wails modelleri; WP9b — `api_max_retries`, `api_max_backoff_seconds`, `scripts/check_doc_refs.sh` | `93f1566`, `6e7d901` |
| — | Birleştirme | `73fb00d` |

Not: `6e7d901` v2.7.0'dan sonra geldi ama sürüm numarası artırılmadı. Bu commit'i içeren bir derleme v2.7.0 adını taşır; CHANGELOG'da bu ayarlar için ayrı bir sürüm girişi yok.

### 2.3 Gerçek kullanımda bulunan ve düzeltilen sorunlar

Bunlar otomatik testlerin yakalamadığı, proje sahibinin uygulamayı kullanırken gördüğü sorunlardır:

| Sorun | Kök neden | Düzeltme |
|---|---|---|
| Kotada duraklatılmış iş kartı sıfır genişliğe sıkıştı | "Devam et" düğmesi `.btn-compact`'ten `width:100%` miras aldı | `d737b2c` (v2.6.1); "Göz At" düğmesi için aynı sorun `15a54f7` (v2.6.2) |
| Kota duraklatması "kalıcı hata" diye gösterildi | Duraklatma ve kalıcı hata aynı metin yolunu kullanıyordu | `d737b2c` |
| İş yokken boş "AKTİF İŞLEM" kartı | Kart `is_running` yerine başka alana bakıyordu | `d737b2c` |
| "Durdur" ile kesilen dosya tamamlanmış/ERROR sayıldı | Sayım ve log seviyesi | `d737b2c` |
| `.deb`/AppImage'de ayarlar, hesaplar, token ve kuyruk kaydedilemedi | Veri salt okunur program klasörüne (`/usr/bin`, AppImage bağlama noktası) yazılmaya çalışılıyordu | `pkg/appdir`, `e3ff2da`, `0baaae6` (v2.6.1) |
| Günlük yumuşak limit eşzamanlı dosyalarla aşıldı | `RunQuota.Before` kontrol ve rezervasyonu tek adımda yapmıyordu | `a12f58d` içinde (v2.7.0), test `TestRunQuota_ConcurrentBefore_NeverPassesSoftLimit` |
| Uzun duraklatma mesajı sözcük ortasında kesildi | Tek satır | `15a54f7` |

### 2.4 Bağımsız incelemenin değeri (kanıt)

Her paket, kodu yazan ajandan ayrı bir ajan tarafından incelendi. Yakalanan gerçek hatalardan bazıları:

- **Devam ettirmede tamamlanan dosya listesinin kaybolması:** duraklatılan iş devam ettirilince hemen yeniden duraklarsa veya süreç çökerse tamamlanan öğe kümesi kayboluyor, bitmiş dosyalar yeniden aktarılıyordu. Düzeltme `385da94` (küme yeni işe tek işlemde taşınır); testler `TestReview1_ResumeRepauseResume_KeepsCompletedSet`, `TestReview1_ResumeThenCrash_CompletedSetPersisted`.
- **Aynı işin iki kez başlatılması:** zamanlayıcı istemi ve kuyruk çekmecesi aynı işi iki kez başlatabiliyordu; `RESUMING` ile atomik sahiplenme (`385da94`).
- **WP1'de devam ettirilen işin her şeyi baştan çalıştırması:** "ikisini de tut" kipinde `(1)` kopyaları üretiyordu (`152b4f7`); testler `TestResume_KeepBoth_DoesNotDuplicateCompletedFiles`, `TestResume_Overwrite_DoesNotRewriteCompletedFiles`.
- **WP7'de dolu klasörün çöpe atılma riski:** gecikmeli Drive listesi, bu işte dosya almış klasörü boş gösterebiliyordu (`508f31e`).
- **WP6'da yeni kimlikle çift klasör (H1):** doğrulanamayan bir oluşturmadan sonra sonraki deneme yeni kimlik alıyor ve korumayı kaybediyordu; "belirsiz sonuç" kaydı ile aynı kimlik yeniden kullanılır (plan §11.5).
- **WP6'da liste sürerken başka motorun oluşturduğu klasör (H2):** yetkili indeksin tamlık zamanı yanlış alınıyordu (plan §11.5).

---

## 3. Mimari harita

### 3.1 Paketler

| Paket / dosya | Görev |
|---|---|
| `main.go`, `app.go` | Wails giriş noktası ve bağlı metotlar (`App`). Motorların oluşturulması, hesap değişimi, ayarların uygulanması (`app.go` içinde `SaveConfig` ve başlangıç kurulumu), NCommander köprüsü (`NC…` metotları). Kilitler: `authMu`, `engineMu`, `stateMu`. |
| `throttle_bridge.go` | WP10: hesap bekleme olaylarını arayüze (`drive:throttle`) taşır. |
| `pkg/gdrive` | Drive/Gmail kimlik doğrulama (`auth.go`, `account_manager.go`), `BackoffTransport` (`backoff.go`), eşitleme/indirme (`sync.go`), yükleme sekmesi (`upload.go`), birleştirme/mükerrer (`dedup.go`), karşılaştırma, hata sınıfları, throttle, eşzamanlılık kapısı, kota korumaları, kimlik havuzu, klasör çözümleyici. |
| `pkg/ncommander` | Çift panelli dosya yöneticisi: `TransferEngine` (`operations.go`), kaynaklar (`local_source.go`, `gdrive_source.go`, `ftp_source.go`, `sftp_source.go`, `ftp_fxp.go`), kuyruk (`queue_db.go`), devre kesici (`circuit_breaker.go`, `account_breakers.go`), taşıma doğrulaması (`move_verify.go`), TOFU (`known_hosts.go`), hedef klasör garantisi (`target_dirs.go`), yetim temizliği (`dir_cleanup.go`), WP4 bağlantısı (`quota_wp4.go`), iş istatistikleri (`job_stats.go`), eşzamanlılık (`concurrency.go`). |
| `pkg/config` | `config.json` (`config.go`), parola şifreleme (`crypto.go`), favoriler, uzak profiller. |
| `pkg/appdir` | Veri dizini çözümleyici (tek kaynak). Yalnızca standart kütüphaneyi içe aktarır. |
| `pkg/gmail` | Gmail ek kaydedici (`attachments.go`). |
| `pkg/fsutil` | `WriteFileAtomic`. |
| `pkg/logger` | Dosya logu. |
| `pkg/tray` | Windows tepsi simgesi; diğer platformlarda saplama. |
| `frontend/` | Vanilla JS + Vite. Ana modüller `frontend/src/modules/` (`tabNCommander.js`, `settings.js`, `state.js`, `dialogs.js` …). Wails bağları `frontend/wailsjs/`. |
| `lang/` | 9 dil sözlüğü (`lang_tr.json` … `lang_el.json`). |
| `test/simulation/` | `simulation` etiketli kaos/mock Drive testleri. |
| `scripts/` | Derleme, paketleme, sürüm, Drive senkronu, `check_doc_refs.sh`, `spikes/`. |

### 3.2 Önemli kavramlar

**Hata sınıfları** — `pkg/gdrive/errclass.go`. `ErrorClass`: `ClassTransient`, `ClassRateLimited`, `ClassDailyLimit`, `ClassStorageFull`, `ClassPermissionDenied`, `ClassNotFound`, `ClassAuthInvalid`, `ClassNetwork`, `ClassCancelled`, `ClassUnknown`. `Classify(err)` ve `ClassifyResponse(status, body)`; `ParseRetryAfter` saniye ve HTTP tarih biçimini okur. `JobHalter` işi durdurma kararını verir: Drive dolu, günlük limit, kesin `invalid_grant` anında; art arda 5 yetki hatası (`DefaultPermissionHaltThreshold`); düz 401 için art arda iki kez. Bilinmeyen sınıf eski davranışı korur.

**AccountThrottle** — `pkg/gdrive/throttle.go`. Hesap (token dosyası) başına ortak duraklama: 429/403-hız sınırı yanıtı o hesabın tüm isteklerini durdurur; `Retry-After` paylaşılır, en fazla 5 dk (`DefaultMaxRetryAfter`). Yeniden başlarken tek deneme isteği ve rastgele gecikme. `DefaultThrottles` kayıt defteri; `BindServiceThrottle` servisle bağlar. Gmail aynı hesap için ayrı anahtar kullanır (`auth.go`, `#gmail` soneki). Kısa hız sınırı dönemlerinde yeniden deneme hakkı 60 sn'ye kadar tüketilmez (`DefaultMaxRateLimitWait`, `backoff.go`).

**Devre kesiciler** — `pkg/ncommander/circuit_breaker.go`, `account_breakers.go`. Kesici hesap/kaynak anahtarı başınadır; bir hesabın sınırı diğer hesabı ve yerel/FTP aktarımını durdurmaz. Yalnızca hız sınırı ve ağ hataları kesiciyi açar.

**ConcurrencyGate** — `pkg/gdrive/concurrency_gate.go`; motor bağlantıları `pkg/gdrive/engine_concurrency.go`, `pkg/ncommander/concurrency.go`. Dinamik sınırlı semafor. `concurrency_mode: "auto"` iken AIMD: hız sınırında yarıya iner, art arda 20 başarılı dosyada bir artar, artışlar arasında bekleme vardır (`AIMDTuning`). `fixed` kipi WP3 öncesiyle aynıdır.

**Kota korumaları** — `pkg/gdrive/quota_guard.go`. `DailyUploadTracker` (hesap başına kayan 24 saat, `queue.db` `quota_usage` tablosunda kalıcı), `StorageSpaceGuard` (iş sırasında boş alan), `EvaluateQuotaPreflight` (işten önce uyarı; arayüz `NCPreflightDriveQuota`), `RunQuota` (iş başına kontrol + rezervasyon, tek kilit altında), `DailySoftLimitError` (uygulamanın kendi limiti, Google'ınkinden ayrı mesaj). `SharedDriveAwareQuota` paylaşılan sürücü hedeflerinde korumayı kapatır.

**queue.db** — `pkg/ncommander/queue_db.go`, SQLite WAL. Tablolar `queue_jobs`, `queue_items`, `quota_usage`. Şema sürümü `PRAGMA user_version` (şu an 1, `queueDBSchemaVersion`); v0→v1 göçü sütun ekler (`worker_count`, `max_speed_mbps`, `pause_reason`, `resume_after`) ve göç öncesi yanına `queue.db.v0-<zaman>.bak` yedeği yazar. İş durumları: `PENDING`, `RUNNING`, `COMPLETED`, `FAILED`, `CANCELLED`, `PAUSED_QUOTA`, `RESUMING` (geçici; açılışta geri alınır). `PAUSED_QUOTA` işleri yalnızca kullanıcı onayıyla devam eder (`NCResumeQueueJob`, `NCResumeUnfinishedJobs`).

**Hedef klasör garantisi** — `pkg/ncommander/target_dirs.go`. Hedef klasör iş başına bir kez, tekil uçuşla garanti edilir; başarısızlık önbelleğe yazılmaz. Mock ölçümü: 5.000 dosya / 500 klasörde `CreateDirectory` 5.000 → 500. Drive klasör indeksi iş boyunca süresi dolmaz; boşta gezinmede 10 dk.

**Yetim klasör temizliği** — `pkg/ncommander/dir_cleanup.go`. İş iptal/durma/hatayla biterse yalnızca işin kendi yarattığı ve hâlâ boş klasörler, en derinden başlayarak kaldırılır; Drive'da çöp kutusuna. Başka motora verilmiş veya bu işte dosya almış klasöre dokunulmaz.

**Kimlik havuzu ve idempotent oluşturma** — `pkg/gdrive/idempotent.go`. `IDPool` hesap başına `files.generateIds` ile 100'lük doldurulur. `CreateIdempotent`: havuz kimliğiyle gönder; `409 fileIdInUse`'ta `files.get` ile ad/üst/tür/(boyut, MD5) eşleşirse benimse, aksi hâlde `ErrPresetIDConflict`; `400 fileIdNotUsable`'da havuz 10 dk kapatılır ve kimliksiz yola düşülür. Kimliksiz POST 5xx veya belirsiz ağ hatasında yeniden gönderilmez (`ErrOutcomeUnknown`), önce ad ile aranır; birden fazla eşleşmede `ErrAmbiguousTarget` ve "Mükerrer klasörleri birleştir" önerisi. Taşıma kuralı `backoff.go`'da (`WithPresetFileID`).

**Ortak klasör çözümleyici** — `pkg/gdrive/folder_resolver.go` (`FolderResolver`, `FolderResolverFor`). Hesap başına önbellek + tekil uçuş; yükleme sekmesi ve NCommander aynı çözümleyiciyi kullanır, böylece iki motor aynı yolu oluşturunca tek klasör çıkar. Süreç başınadır; iki ayrı uygulama süreci arasında ortak değildir.

**Veri dizini** — `pkg/appdir/appdir.go` (`Resolve`, `ProbeWritable`, `HasAppData`). Windows: program klasörü; yalnızca Program Files altında kurulu kopya (ve exe yanında `portable.flag` yoksa) `%LOCALAPPDATA%\GDriveTools` (dal `hardening/windows-datadir-and-scans`, sürümü henüz belirlenmedi; ayrıntı §7.5). AppImage: her zaman `~/.config/GDriveTools/` (`XDG_CONFIG_HOME` dikkate alınır). Diğer: program klasörü içinde uygulama verisi varsa veya yazılabiliyorsa orası, değilse `~/.config/GDriveTools/` (0700). Geliştirici düzeni (`build/bin`) değişmedi.

---

## 4. Güvenlik ve veri güvencesi: korunması gereken değişmezler

Bu kuralları değiştiren her iş açık bir karar ve yeni test gerektirir. Testi silmek veya gevşetmek yerine gerekçeyle güncelleyin.

| # | Değişmez | Nerede | Sabitleyen testler (örnek) |
|---|---|---|---|
| 1 | Taşımada kaynak, hedefle MD5 eşitliği kanıtlanmadan silinmez (akıllı atla, akış, tampon, FXP, hesaplar arası Drive). MD5'siz Google dokümanı hesaplar arası taşınırken kopyalanır, kaynak silinmez. | `pkg/ncommander/move_verify.go`, `operations.go` | `pkg/ncommander/hardening_c_test.go`: `TestHardening_Move_CorruptedLocalTarget_KeepsSource`, `TestHardening_Move_CorruptedRemoteTarget_KeepsSource`, `TestHardening_Move_SmartSkipSameSizeAndDate_DifferentContent_KeepsSource`, `TestHardening_Move_Normal_DeletesSource` |
| 2 | OAuth token dosyası yalnızca kesin `invalid_grant`'ta ve yalnızca varsayılan hesabın kendi token'ı için silinir. Ağ hatası, 5xx, 400/401, dosya bazlı yetki hatası, eksik Gmail izni token silmez. Motorlar hiç token silmez. | `pkg/gdrive/auth.go` (`IsDefinitiveTokenRejection`), `app.go` | `pkg/gdrive/hardening_test.go` (`TestGetClientForTokenFile_TransientRefreshError_KeepsToken`), `pkg/gdrive/token_removal_test.go`, `pkg/gmail/token_removal_test.go`, `app_hardening_test.go` (`TestExecuteWithAuthRecovery_InvalidGrant_RemovesOnlyDefaultToken`) |
| 3 | SFTP/FTPS sunucu kimliği ilk bağlantıda sabitlenir (TOFU); değişirse bağlantı reddedilir; arayüz yalnızca kullanıcının gördüğü parmak izini kaydeder; bozuk `known_hosts.json` üzerine yazılmaz. | `pkg/ncommander/known_hosts.go`, `sftp_source.go`, `ftp_source.go` | `pkg/ncommander/known_hosts_test.go`, `known_hosts_remote_test.go`, `app_knownhosts_test.go` (`TestNCTrustKnownHost_WritesShownIdentityOnly`) |
| 4 | Yapılandırma, hesap, token, uzak profil, favori, `.master_key`, `known_hosts.json` ve F4 kaydı atomik yazılır (0600). Şifreleme başarısızsa parola düz metin kaydedilmez. Bozuk/okunamayan `accounts.json`, `remote_profiles.json`, `.master_key` üzerine yazılmaz. | `pkg/fsutil/atomic.go` ve çağıranlar | `pkg/fsutil/atomic_test.go`, `pkg/config/hardening_test.go`, `pkg/gdrive/hardening_test.go` (`TestLoadOrMigrate_CorruptAccountsJSON_BackupAndNoMigration`), `app_hardening_test.go` (`TestNCSaveRemoteProfile_LoadErrorDoesNotOverwrite`) |
| 5 | Kilit sırası `authMu → engineMu → stateMu`; `stateMu` ağ G/Ç veya OAuth sırasında tutulmaz; çalışan motor değiştirilmez. | `app.go` (`App` tipinin yorumu) | `app_hardening_test.go`: `TestAuth_ConcurrentCalls_NoRace`, `TestAuth_FastReadersNotBlockedDuringOAuth`, `TestEnsureAuthenticated_DoesNotReplaceRunningEngine`; `-race` |
| 6 | `tokens/` ve kurulu düzendeki veri dizini 0700. | `pkg/gdrive/auth.go`, `pkg/appdir` | `TestGetTokensDirPath_CreatesWith0700_KeepsExisting`, `pkg/appdir/appdir_test.go` (`TestResolve_ExistingOpenConfigDirIsTightened`) |
| 7 | Veri dizini kuralı (§3.2): Windows'ta Program Files dışı (taşınabilir, `build/bin`) ve yazılabilir program klasörü değişmez; içinde veri olan program klasörü yazma yoklaması başarısız olsa da korunur (bu kural Windows kurulu düzende bilerek uygulanmaz). | `pkg/appdir/appdir.go`, `pkg/appdir/windows_layout.go` | `pkg/appdir/appdir_test.go` (`TestResolve_DecisionTable`, `TestResolve_ReadOnlyExeDirWithExistingData`), `pkg/appdir/windows_layout_test.go` (`TestResolve_WindowsInstalledDecisionTable`) |
| 13 | Windows kurulu düzende eski veri taşınırken kaynak; kopya doğrulanıp günlükle yerine alınmadan, işaret yazılmadan ve hedef yeniden SHA-256 ile doğrulanmadan silinmez; yalnızca günlükteki karmayla hâlâ aynı olan kaynak dosyası silinir. Kesintide günlük ileri tamamlanır ya da geri alınır; `committed` günlüğü asla yeniden taşıma yapmaz; iki örnek kilitle sıraya girer; yükseltilmiş süreç taşımaz. Taşıma `NewApp`'in ilk satırında, hiçbir veri okunmadan ve `queue.db` açılmadan yapılır. | `pkg/datamigrate/migrate.go`, `app_datadir_migration.go` | `pkg/datamigrate/migrate_test.go` (`TestRun_CrashAtEveryStep`, `TestRun_MarkerWriteFailureDoesNotRemigrate`, `TestLock_ConcurrentRunsOneMigrates`, `TestRun_Phase2RehashMismatchKeepsSource`), `app_windows_installed_test.go` (`TestWindowsInstalled_StartupMigratesBeforeFirstRead`, `TestWindowsInstalled_FailedMigrationIsSurfacedAndRetried`) |
| 8 | Testler gerçek `credentials.json`/token/hesap dosyalarına ve internete dokunmaz; her `TestMain` veri dizinini geçici klasöre sabitler. | `app_testmain_test.go`, paket `TestMain`'leri, `test/simulation/appdir_testmain_test.go` | tüm test paketi |
| 9 | Yetim temizliği yalnızca işin yarattığı ve boş doğrulanmış klasörü kaldırır; Drive'da çöp kutusu, kalıcı silme yok. | `pkg/ncommander/dir_cleanup.go` | WP7 testleri (`508f31e` ile genişletildi) |
| 10 | `strict_idempotent_create` kapalıyken davranış WP6 öncesiyle birebir aynı. | `pkg/gdrive/idempotent.go` | `TestWP6_SettingOff_OldBehaviour`, `TestChar_BackoffRetriesPOSTOnServerError`, `TestChar_UploadAndNCCreateDuplicateFolders` |
| 11 | Kalıcı hata sınıfları (Drive dolu, günlük limit, yetki) yeniden denenmez ve kesiciyi açmaz. | `backoff.go`, `circuit_breaker.go`, `errclass.go` | `TestEngine_StorageFull_HaltsJobWithPendingRemainder`, `test/simulation/halt_wp1_test.go` |
| 12 | Günlük yumuşak limitte kontrol + rezervasyon atomik. | `RunQuota` (`quota_guard.go`) | `TestRunQuota_ConcurrentBefore_NeverPassesSoftLimit`, `TestEngine_DailySoftLimit_PausesBeforeExceeding` |
| 14 | Arayüz Content-Security-Policy altında çalışır (§4.1): betik yalnızca paketten (`script-src 'self'`), `'unsafe-eval'`, betikte `'unsafe-inline'` ve uzak kaynak yok; `index.html`'de satır içi betik/`on*=` yok; JS'de `eval`/`new Function`/`document.write`/dize argümanlı zamanlayıcı yok. | `frontend/index.html` (CSP `<meta>`) | `frontend/test_phase3_regression.mjs` Suite 21 |

### 4.1 Content-Security-Policy (plan 2 §2.2, F3)

Politika yalnızca `frontend/index.html` başındaki `<meta http-equiv="Content-Security-Policy">` etiketindedir (Go tarafında, `wails.json`'da ya da asset sunucusunda başlık yok); bu yüzden WebView2 (`http://wails.localhost`), WebKitGTK ve WKWebView (`wails://wails`) için aynıdır, `'self'` her platformda sayfanın kendi kökenidir.

```
default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:;
font-src 'self'; connect-src 'self'; media-src 'none'; frame-src 'none'; worker-src 'none';
object-src 'none'; base-uri 'none'; form-action 'none'
```

| Yönerge | Neden |
|---|---|
| `default-src 'self'` | Listelenmeyen her tür yalnızca paketten. |
| `script-src 'self'` | Vite paketi ve Wails'in `/wails/runtime.js`, `/wails/ipc.js` dosyaları aynı kökenden, harici `<script src>`. Satır içi betik, `on*=` öznitelikleri, `eval`/`new Function`/dize zamanlayıcı engellenir: arayüze HTML enjekte edilse bile kod çalıştıramaz. |
| `style-src 'self' 'unsafe-inline'` | **Bilinçli gevşetme.** `index.html` ve JS ile üretilen `innerHTML` şablonları çok sayıda `style="…"` özniteliği kullanır; bu olmadan başsız Chrome taramasında 11 adımda 477 stil ihlali çıktı. CSS betik çalıştıramaz; `img-src`/`default-src` uzak adresleri kapattığı için CSS ile dışarı veri sızdırma da engelli. |
| `img-src 'self' data:` | NCommander F3 görsel önizlemesi arka uçtan gelen base64 `data:` adresidir. `blob:` kullanılmıyor, eklenmedi. |
| `font-src 'self'` | Uzak yazı tipi yok. |
| `connect-src 'self'` | Uygulama ağ isteği yapmaz; Wails IPC `chrome.webview.postMessage` / `webkit.messageHandlers` ile gider, CSP'ye tabi değildir. Go→JS çağrıları (`ExecuteScript`, `webkit_web_view_run_javascript`, `evaluateJavaScript`) yerel API'dir, sayfa CSP'si onları yönetmez. |
| `media-src`, `frame-src`, `worker-src`, `object-src 'none'` | Ses/video, iframe, worker, eklenti yok (PDF önizlemesi metin bilgisidir, iframe değil). |
| `base-uri 'none'`, `form-action 'none'` | Enjekte `<base>` ile göreli adres kaçırma ve form gönderimi kapalı. |

`frame-ancestors` `<meta>` içinde yok sayıldığı için yazılmadı. Wails ek bir `wails:`/`ipc:`/`http://wails.localhost` kaynağı gerektirmiyor (v2.15 kaynağından: betikler aynı kökenden harici dosya; ayrıca asset sunucusu bu betikleri `<head>`'in en başına, CSP etiketinden önce ekler).

**Boş/bozuk arayüz CSP yüzünden mi?** `wails dev` ile açın, sağ tık → İncele (ya da F12) → Console: `Refused to …` / `violates the following Content Security Policy directive` satırları hangi yönergenin neyi engellediğini söyler. Gevşetme yalnızca `index.html`'deki `<meta>` etiketinde yapılır; gerekçesi etiketin üstündeki yoruma ve Suite 21'e yazılır. `'unsafe-eval'`, betikte `'unsafe-inline'` ve uzak köken eklenmez (Suite 21 reddeder). Bilinen geliştirme notu: `wails dev` altında Vite HMR web soketi `connect-src 'self'` dışında kalabilir; arayüz yine çalışır, değişiklik sonrası elle yenilemek gerekebilir (doğrulanmadı).

**Doğrulama:** Suite 21 (etiket, yönergeler, satır içi betik/olay işleyicisi yokluğu, JS'de `eval` benzeri kullanım yokluğu). Başsız Chrome ile derlenmiş sayfa üzerinde Wails bağlamaları taklit edilerek 5 sekme, 4 dil, tüm NCommander diyalogları ve kuyruk çekmecesi 51 adımda gezildi: 0 ihlal. Negatif sayfada satır içi betik, `onclick`, `eval`, `new Function`, dize `setTimeout`, uzak betik/görsel/fetch, `<object>`, `<iframe>`, `<base>` engellendi; CSP'siz kontrol sayfasında aynı denemeler çalıştı. Gerçek WebView2/WebKitGTK'da denenmedi.

**Proje sahibi için elle doğrulama (Windows WebView2 ve Linux WebKitGTK, her ikisinde):**
1. Uygulama açılır, beş sekme (GDrive'dan Lokale, Lokalden GDrive'a, Karşılaştır, Gmail, NCommander) boş kalmadan, stiller yerinde yüklenir.
2. NCommander kuyruk çekmecesi açılır; Aktif/Başarısız sekmeleri ve bekleyen iş kartındaki "Göz At" önizlemesi görünür.
3. F3 önizleme: bir görsel (PNG/JPG) resim olarak, bir metin dosyası metin olarak, bir PDF bilgi metniyle gösterilir; Alt+Enter Özellikler penceresi ve sekmeleri açılır.
4. Tema penceresi açılır, renk değişikliği ve Sıfırla uygulanır.
5. Ayarlar penceresi açılır/kaydedilir; dil seçici en az İngilizce ve Arapça'ya geçip Türkçe'ye döner, metinler değişir.
6. NCommander'da F5 ile küçük bir kopyalama başlatılır; ilerleme çubuğu ve dosya adı canlı güncellenir, iş tamamlanır.

Herhangi biri bozuksa DevTools konsolundaki `Refused to …` satırını kaydedin.

---

## 5. Ayarlar (`config.json`)

Yeni arka uç ayarları `pkg/config/config.go` içindeki `AppConfig` alanlarıdır. `concurrency_mode` dışındakilerin arayüzde denetimi yoktur; yalnızca `config.json` elle düzenlenerek değişir. Arayüz kaydı ayar nesnesini sıfırdan kurduğu için bu alanlar `KeepBackendOnlySettings` ile diskteki değerden korunur. Uygulama noktaları: başlangıçta `app.go`'daki kurulum bloğu ve `SaveConfig` (her ikisi `app.go` içinde).

| Ayar | Tür | Varsayılan | Anlam | Okunduğu yer |
|---|---|---|---|---|
| `concurrency_mode` | string | `"fixed"` | `"auto"` = AIMD, işçi kaydırıcısı üst sınır olur. Bilinmeyen değer `fixed`. Arayüzde var (işçi kaydırıcısının yanında). | `config.NormalizeConcurrencyMode` → `ncManager.SetConcurrencyMode`; motorlar `pkg/gdrive/engine_concurrency.go` |
| `daily_upload_soft_limit_gb` | *int | 700 (`DefaultDailyUploadSoftLimitGB`) | Hesap başına kayan 24 saatte bu kadar GiB'den sonra Drive işleri `PAUSED_QUOTA`. 0 = kapalı, negatif/yok = varsayılan. | `DailyUploadSoftLimitBytes` → `quotaTracker.SetSoftLimitBytes` |
| `storage_space_guard` | *bool | açık | İş içi boş alan koruması ve ön kontrol. Paylaşılan sürücü hedefinde zaten devre dışı. | `StorageSpaceGuardEnabled` → `setStorageSpaceGuard` |
| `cleanup_empty_created_dirs` | *bool | açık | WP7 yetim boş klasör temizliği. | `CleanupEmptyCreatedDirsEnabled` → `ncManager.SetCleanupEmptyCreatedDirs` |
| `strict_idempotent_create` | *bool | açık | WP6. `false` = WP6 öncesi davranış. | `StrictIdempotentCreateEnabled` → `gdrive.SetStrictIdempotentCreate` |
| `api_max_retries` | *int | 5 | Bir Google isteğinin geçici hatada yeniden deneme sayısı. Aralık 0–10; negatif/yok = 5, üstü 10'a sınırlanır. | `APIMaxRetriesValue` → `gdrive.SetAPIRetryLimits` |
| `api_max_backoff_seconds` | *int | 32 | İki deneme arası üstel bekleme üst sınırı (sn). Aralık 1–300; ≤0/yok = 32. | `APIMaxBackoffSecondsValue` → `gdrive.SetAPIRetryLimits` |

Notlar:
- `api_*` ayarları Drive ve Gmail aktarımlarına uygulanır, önbellekteki servisler bir sonraki istekte yeni değeri kullanır. Sunucunun `Retry-After`'ı (5 dk üst sınır) ve hız sınırı bekleme bütçesi (60 sn) bu ayarlardan bağımsızdır (plan §11.3).
- İşçi sayısı (`concurrent_workers`) 32'nin üstünde 32'ye sınırlanır (WP9; eski "16'dan büyükse 6" sıfırlaması kalktı).
- Sabitlerin (60 sn bütçe, 20 başarı, artış yasağı süresi, 700 GB) gerçek trafikle ayarı yapılmadı.

---

## 6. Test ve doğrulama yöntemi

### 6.1 Komutlar ve sonuçlar (15 Kasım 2026, `73fb00d`, bu rapor yazılırken çalıştırıldı)

| Komut | Sonuç | Süre (ölçülen, gerçek) |
|---|---|---|
| `go build ./... && go vet ./... && GOOS=windows go vet . ./pkg/...` | Temiz | 4,3 sn (derleme önbelleği sıcak) |
| `go test -race -count=1 ./...` | Geçti, 10 paketin hepsi `ok` (en uzun: `pkg/gdrive` 53,8 sn, `pkg/ncommander` 35,7 sn) | 56,1 sn |
| `go test -tags=simulation -count=1 ./test/simulation/...` | Geçti | 19,9 sn |
| `(cd frontend && npm run -s test:regression)` | Geçti, 20/20 suite | 0,5 sn |
| `bash scripts/check_doc_refs.sh` | 243 başvuru denetlendi, 0 eksik | — |
| `bash scripts/deb/test_desktop_shortcut.sh` | çalıştırılmadı (bu rapor için) | — |

Ortam: go1.26.0 linux/amd64. Süreler bu makinede tek ölçümdür; karşılaştırma için kullanmayın.

### 6.2 Test altyapısı

- **Sahte Drive sunucusu:** `test/simulation/mock_drive_server.go` (`MockDriveServer`). Uç nokta sayaçları, `files.generateIds`, kimlikli create/copy/çok parçalı/resumable yükleme, `409 fileIdInUse`, `400 fileIdNotUsable` (`SetPresetIDsUnusable`), kimliğin sonlandırmada bağlanması.
- **Hata enjeksiyonu:** `test/simulation/mock_faults.go` (`InjectFault`, `FaultHandle`): reason bazlı 403/429/5xx, "oluştur-sonra-bağlantıyı-kes". `SetBeforeRespond` yanıt öncesi kanca (yarış ve kayıp yanıt senaryoları). `mock_ratelimit.go` sunucu tarafı hız sınırı; `chaos_engine.go` kaos testleri.
- **Çağrı sayacı:** `pkg/ncommander/countingsource_test.go` (`CountingSource`): `FileSource` sarmalayıcı, `CreateDirectory`/`Stat`/`List`/`Upload` sayar.
- **Karakterizasyon testleri:** `pkg/ncommander/char_wp0_test.go` (`TestChar_*`). Bilerek değiştirilen davranışlar bunlarda gerekçeyle güncellendi.
- **Simülasyon:** `simulation` derleme etiketi gerekir; etiketsiz `go test ./...` bu dosyaların etiketli olanlarını derlemez.
- **Frontend:** `frontend/test_phase3_regression.mjs`, Suite 1–20 (dil sözlüklerinin 9 dilde simetrisi, XSS kaçışlama, kuyruk çekmecesi, kesici bandı, eşzamanlılık kipi, kota ön kontrolü, duraklatılmış kart düzeni…). Tarayıcı açmaz; kaynak ve sözlük sözleşmelerini denetler. Ayrıca `frontend/test_m2_adversarial.mjs` var (bu rapor için çalıştırılmadı).
- **Gerçek saate bağlı testler:** test dosyalarının 26'sı `time.Sleep` kullanıyor (116 test dosyası içinde; `grep -l`). Plan §11.4 "bazı testler gerçek saate bağlıdır" der; yavaş veya yüklü makinede bunlar ara sıra kırmızı olabilir. Hangilerinin kırılgan olduğu tek tek listelenmedi.

### 6.3 Arayüz görsel doğrulama

v2.6.1 ve v2.6.2 arayüz düzeltmeleri başsız (headless) Chrome ile, uygulamanın CSS/JS'ini yükleyen geçici bir sayfa (harness) üzerinden ekran görüntüsü alınarak doğrulandı. Bu harness depoda **yok** (geçici dizinde kuruldu). Yeniden gerekirse: `frontend/index.html` ve `frontend/src/style.css` ile ilgili DOM parçasını sahte verilerle kuran küçük bir sayfa, başsız Chrome `--screenshot`. Gerçek Wails penceresinin yerini tutmaz.

### 6.4 Spike programı (gerçek Drive)

- Kod: `scripts/spikes/wp6_s61/main.go` (S6.1, S6.1b; `GDT_SPIKE_MODE=b`) ve `scripts/spikes/wp6_s61/final.go` (`GDT_SPIKE_MODE=final`, uygulamanın kendi kod yolları).
- `//go:build spike` etiketi: normal `go build ./...`, `go vet`, `go test` bunları derlemez. Çalıştırma: `go run -tags spike ./scripts/spikes/wp6_s61`.
- Token ve OAuth istemci dosyası ortam değişkeniyle verilen **kopyalardan** okunur; yenilenen token diske yazılmaz. Hangi değişkenler olduğu kaynak dosyanın başındadır.
- Sonuçlar plan §S6.1, §S6.1b ve §11.6'da. Ham çıktılar depoya alınmadı.
- Kural (§11.3): spike yalnızca ayrılmış test hesabında, ayrılmış test klasörü altında, küçük ve geri alınabilir işlemlerle çalışır.

### 6.5 Belge başvuru denetimi

`scripts/check_doc_refs.sh` planın tamamını ve iki özet belgenin "Düzeltme notu" bloklarını tarar: ters tırnaklı dosya yolu, kod sembolü ve commit kimliklerinin depoda var olduğunu doğrular. Derlemeye bağlı değil, elle çalıştırılır. **Bu rapor dosyasını taramaz** (betikteki `PLAN` ve `SUMMARIES` değişkenleri sabit). Bu rapordaki adlar ayrıca `grep` ile tek tek kontrol edildi.

### 6.6 Bu rapordaki sayıların kaynağı

Commit sayıları `git rev-list --count`, satır sayıları `git diff --shortstat`, test sayıları `grep`, süreler `time` ile ölçüldü. Plan §11.2'deki ölçümler (mock) plandan aktarıldı, yeniden çalıştırılmadı.

---

## 7. Derleme, sürümleme ve dağıtım

### 7.1 Betikler

| Betik | Ne yapar | Dikkat |
|---|---|---|
| `scripts/build_full_distribution.sh` | Frontend → Linux ikilisi (`build_linux.sh`) → `.deb` (`package_deb.sh`) → AppImage (`package_appimage.sh`) → Windows exe + NSIS (`build_windows.sh`) → taşınabilir ZIP (`package_portable_windows.sh`) → `build/bin` kullanıcı dosyalarını geri yükler → Drive senkronu | AGENTS.md: açık onay olmadan çalıştırılmaz. İçinde 3 Drive senkron çağrısı olur (linux, windows, sonda). |
| `scripts/bump_version.sh` | Sürümü dosyalarda günceller, CHANGELOG girişi üretir, **sonra `build_full_distribution.sh`'ı çalıştırır** | Yalnızca sürüm artırmak için kullanmayın; derleme ve senkronu da başlatır. |
| `scripts/build_linux.sh`, `build_windows.sh`, `build_all.sh` | Tek platform/ikisi | Her biri sonunda `sync_build_to_drive.sh` çağırır. |
| `scripts/sync_build_to_drive.sh` → `sync_build_to_drive.py` | `build/bin` çıktılarını Drive'daki dağıtım klasörüne kopyalar (`make sync-drive`) | Atlama bayrağı yok. |
| `scripts/sync_source_to_drive.py` | Kaynak kodu Drive'a yedekler | AGENTS.md: açık onay gerekir. |
| `scripts/package_msi.sh` | MSI (elle, isteğe bağlı) | Dağıtımda yok (v2.5.2). |
| `scripts/deb/postinst`, `prerm`, `desktop-shortcut.sh` | `.deb` masaüstü kısayolu | Test: `scripts/deb/test_desktop_shortcut.sh`. Gerçek `dpkg -i` otomatik denenmedi. |

Dağıtım çıktıları (`build/bin/`): NSIS kurulum programı (`GDriveTools-x64-setup.exe`), taşınabilir ZIP, `.deb`, `.AppImage`, Linux ve Windows ikilileri. MSI dağıtımdan çıktı.

### 7.2 "Derle ama Drive'a gönderme" yöntemi

Proje sahibi bunu sık ister. Betiklerde atlama bayrağı olmadığından:

1. Geçici bir dizinde `python3` adlı bir kabuk betiği (shim) oluşturun: ilk argüman `sync_build_to_drive.py` ile bitiyorsa 0 ile çıkar ve bir log satırı yazar; değilse gerçek `python3`'ü aynı argümanlarla `exec` eder.
2. Bu dizini `PATH`'in başına koyarak derleme betiğini çalıştırın.
3. Shim logunda beklenen sayıda atlanmış çağrı olduğunu kontrol edin (`build_full_distribution.sh` için 3).

Betiklere kalıcı bir `--no-sync` bayrağı eklemek doğal bir iyileştirmedir ama AGENTS.md'deki "her derlemeden sonra senkron" kuralıyla birlikte sahibine sorulmalıdır.

### 7.3 Elle sürüm artırımı

`bump_version.sh` derlemeyi tetiklediği için, sürüm numarası onaylandıktan sonra betiğin yaptığı düzenlemeleri elle uygulayın: `app.go` (`AppVersion`), `main.go`, `wails.json`, `build/windows/installer/wails_tools.nsh`, `frontend/package.json` ve `frontend/package-lock.json` (üstteki iki sürüm alanı), `frontend/src/modules/state.js`, `frontend/index.html`, `PROJECT_STATE.md`; CHANGELOG girişini elle yazın. Hangi satırların değiştiğini görmek için betiğin `sed` adımlarını okuyun. Bu repoda v2.6.x ve v2.7.0 artırımları bu şekilde ayrı `chore(release)` commit'leriyle yapıldı.

### 7.4 Bilinen derleme tuzakları

- **npm sürümü (Linux):** Debian'ın npm 9.2.0'ı `frontend/package.json`'daki `overrides.rollup` takma adını (`npm:@rollup/wasm-node`) ayrıştıramaz (`Invalid comparator`). Derleme makinesinde npm 10.9.2 kullanıcı düzeyinde kurulu (`~/.local`, `PATH`'te `/usr/bin`'den önce). Hata yeniden çıkarsa önce `command -v npm` kontrol edin; `package.json`'daki geçersiz kılmayı "düzeltmeyin", geçerlidir. `wails build`, `package.json` değiştiğinde (ör. her sürüm artırımında) `npm install` çalıştırır.
- **`makensis` OutFile:** `project.nsi` çıktıyı doğrudan `build/bin/…-setup.exe`'ye yazar ve komut satırı `-X` seçeneği betikteki `OutFile`'ı geçersiz kılmaz. Test amaçlı kurulum programını, `OutFile`'ı değiştirilmiş geçici bir `.nsi` kopyasından derleyin; aksi hâlde kullanıcının kurduğu dosyanın üzerine yazılır.
- **wine testleri ev dizinine sızar:** Ayrı `WINEPREFIX` yetmez; wine menü oluşturucu gerçek `~/.local/share/applications/wine/`, `~/.config/menus/applications-merged/` ve `~/.local/share/icons/hicolor/` altına başlatıcı yazar ("(Env)" ekli menü girdisi kullanıcıyı yanılttı). `HOME`, `XDG_DATA_HOME`, `XDG_CONFIG_HOME`'u geçici dizine verin veya `WINEDLLOVERRIDES=winemenubuilder.exe=d` kullanın; test sonrası yalnızca test önekine işaret eden dosyaları silin.
- **`build/bin` gerçek kullanıcı verisi içerir:** `config.json`, `accounts.json`, `credentials.json`, `tokens/`, `queue.db`, `.master_key`. Geliştirici düzeninde uygulama veriyi burada tutar. Okumayın, değiştirmeyin; tam derleme betiği bunları yedekleyip geri yükler.
- **Windows ikon önbelleği:** ikon değişikliğinden sonra görev çubuğundaki sabitlenmiş öğenin kaldırılıp yeniden sabitlenmesi gerekebilir.

### 7.5 Windows veri klasörü (kurulu düzen)

Dal `hardening/windows-datadir-and-scans` (plan `docs/PLAN_HARDENING_2_WINDOWS_DATADIR_AND_SCANS.md` §1); sürüm numarası henüz verilmedi.

- **Kural** (`pkg/appdir/windows_layout.go`, `WindowsInstalledDataDir`): exe yanında `portable.flag` → program klasörü; exe klasörü Program Files altında (bilinen klasör API'si, yedek ortam değişkenleri) → kullanıcı klasörü; diğer her yer (taşınabilir ZIP, `build/bin`, `D:\…`) → program klasörü, eskisi gibi. Kullanıcı klasörü seçimi **yapışkan**: veri/taşıma durumu içeren klasör (önce `%LOCALAPPDATA%\GDriveTools`, sonra `%APPDATA%\GDriveTools`) hep yeniden kullanılır, o an kullanılamıyorsa sert hata (`datadir_unusable`); hiçbiri veri içermiyorsa yerel, olmazsa dolaşan (`datadir_roaming` uyarısı). Dolaşan klasörde veri varken yerel klasör sonradan düzelse de dolaşan klasör kullanılmaya devam eder (en basit güvenli seçim).
- **Kilit + günlük protokolü** (`pkg/datamigrate/migrate.go` başlığı):
  - Kilit `.migration.lock`: sahip belirteci; yalnızca O_EXCL ile oluşturulur. Kalp atışı (2 sn), bayat (30 sn) kilit devralma ve bırakma yalnızca `.migration.lock.takeover` koruyucusu (O_EXCL) altında ve kilit koruyucu altında yeniden denetlenerek yapılır. Kilidini kaybeden çalıştırma bir sonraki değişiklikten (günlük yazımı, yeniden adlandırma, işaret, silme) önce durur, yalnızca kendi günlüksüz geçici kopyasını siler, kilidi en çok 5 dk bekler ve durumu baştan okur. Bekleme sırasında pencere yoktur (bilinen).
  - Günlük: pending → geçici kopya + SHA-256 → `committing` → yeniden adlandırmalar (çakışanlar `*.premigration-*`, `queue.db*` tek birim, `accounts.json`/`config.json` en son) → `committed` → işaret → fsync + yeniden SHA-256 → `verified` → günlükle hâlâ aynı olan kaynak dosyaları silinir → `done` → 14 gün sonra kenara alınanlar, `.migration-rolled-back-*`, geçici kopyalar ve 1 günden eski `*.tmp-*` silinir.
  - Kesintide `committing`: her dosya doğrulanıyorsa ileri tamamla, değilse geri al; geri alınan öğeler silinmez, `.migration-rolled-back-<zaman>` içinde saklanır ve uyarılır. `committed`/`verified` asla yeniden taşımaz. **Tek kaynak silme kuralı (istisnasız):** bir kaynak dosya YALNIZCA hedef kopyasının SHA-256'sı günlükle aynıysa silinir. Değişim zamanına hiç bakılmaz (saat geri alınabilir, FAT 2 sn hassasiyetli). Eksik ya da farklı hedef asla kaynak silmeye yol açmaz: dosya `TargetKept`'e yazılır, bir kez bildirilir, silme yeniden denenmez. Aynı çalıştırmada doğrulanamayan dosyalar önce `VerifyFailed` olarak kaydedilir; bu kayıt yazılamazsa günlük `committed` kalır ve hiçbir şey silinmez. Yalnızca eksik `queue.db-wal`/`-shm` kabul edilir. Günlük sürüm 2; sürüm 1 günlükte `verified` aşaması yeniden `committed` sayılıp bu kurala göre doğrulanır. `CommittedAt` yalnızca bilgi amaçlıdır. Sonuç: uygulamanın sonradan meşru olarak değiştirdiği ya da sildiği dosyaların (ör. invalid_grant sonrası token, yeniden kaydedilmiş config.json) eski kopyaları Program Files'ta kalır; kurulumun verdiği Users:(M) izniyle birlikte "tam kazıma" kaldırmaya ya da elle silinene dek durur. Geri almada önce günlük silinir, sonra geçici klasör `.migration-rolled-back-*` olarak kenara alınır; günlük varken geçici klasör yoksa öğeler geri alınmış sayılır (yalnızca kenara alınanlar geri yüklenir). Kilit sahipliği her değişiklikten önce denetlenir; tek işlemlik TOCTOU penceresi kalır (uyku/hazırda bekleme canlı bir sahibi bayat gösterebilir). Kilit ve koruyucu yaşı `|şimdi−mtime|` (saat geri alınsa da bayatlar); kilit okuması paylaşım ihlalinde birkaç kez yeniden denenir. Önceki başarısız denemenin oturum verisi kenara alınırsa adı loglanır ve arayüzde bir kez söylenir.
- **Oturum koruyucusu (birden fazla pencere):** kurulu düzendeki her örnek `Local\GDriveTools-<veri klasörü karması>` mutex'ini ömrü boyunca açık tutar. Engellenen örnek ileti kutusundan ÖNCE kendi mutex tutamacını kapatır ve 3 çıkış koduyla çıkar. Mutex adı `Global\GDriveTools-<veri klasörü karması>` (kullanıcıya özel veri klasörü sayesinde kullanıcılar ayrışır). Taşıma gerekiyorken (günlük `committing`, pending ya da boş hedef + verili kaynak) başka canlı örnek varsa — ya da hiçbir kullanıcı klasörü kullanılamıyorsa — örnek **engellenir**: pending işaretlenir, `NewApp` başka hiçbir şey yapmaz (yapılandırma, log, `tokens/`, hesaplar, token yenileme, tepsi, `queue.db` yok), `main` arayüz başlatmadan Türkçe yerel ileti kutusu gösterip çıkar (ileti gösterilemese de çıkar). Başka örnek iletisi sistem tepsisi simgesini (sağ tık → Çık) ve son çare Görev Yöneticisi'ni anlatır. Mutex oluşturulamazsa (bilinmeyen durum) taşıma yalnızca kendi kilidiyle sürer ve uyarı loglanır. Taşıma gerekmiyorsa çoklu pencere eskisi gibi.
- **Yükseltilmiş süreç:** yalnızca `TokenElevationTypeFull` ("Yönetici olarak çalıştır", başka hesapla yükseltme) taşımaz/silmez, pending işaretler ve bekleyen taşıma varsa `elevated` uyarısı gösterir. UAC kapalı / yerleşik Administrator (`Default`) ve normal kullanıcı (`Limited`) normal taşır. Bitiş sayfası uygulamayı `explorer.exe` üzerinden yönetici olmadan başlatır.
- **Çoklu kullanıcı:** veriyi ilk açan kullanıcı alır, veri yalnızca onun profilindedir; diğer kullanıcılar boş başlar. Eski kopya silinemediyse sonraki kullanıcı onu da taşıyabilir.
- **Kurulum programı** (`project.nsi`): Klasör kuralları: sürücü/birim kökü (`C:\`, `\\sunucu\paylaşım`), Program Files'ın kendisi, `%WINDIR%` ve altı, sistem klasörü, `C:\Users`, profil, Belgeler, Masaüstü, AppData, ProgramData, Temp kurulum klasörü olarak reddedilir (dizin sayfasında İleri kapalı; sessiz kurulumda bölüm başında durur). `$INSTDIR` `$PROGRAMFILES64`/`$PROGRAMFILES32`'nin en az bir alt klasöründeyse eski geniş izin kaldırılır (`/remove:g`) ve yalnızca bulunan eski veri öğelerine `Users:(M)`; Klasör sahipliği: kurulumdan önce yoksa, `GDriveTools.exe` içeriyorsa ya da kayıt defterindeki `InstallLocation` ile aynıysa "bizim" sayılır (`uninstall.exe` ölçüt değildir; önceden var olan boş bir klasör yabancı sayılır). İzinlere her iki dalda yalnızca bizim klasörümüzde dokunulur: Program Files altında `/remove:g` + dar izinler, dışarıda eski geniş izin (kalan risk); başka bir uygulamanın klasöründe (ör. `C:\Program Files\OtherApp`, `Common Files`) hiçbir izin işlemi yapılmaz, uyarılır. Kısa ad (`~`), `/` ya da `\\?\` öneki içeren yollar reddedilir; NSIS bağlantıları (junction) çözemez. Paylaşılan bir klasöre kurulmuş eski bir kurulumda kaldırıcı, GDriveTools.exe oradaysa `lang` klasörünü siler (bilinen sınır). NSIS bağlantıları (junction) ve 8.3 kısa adları çözemez; uygulama exe yolunu bağlantı üzerinden de çözdüğünden bu tür yollarda iki karar ayrışabilir (bilinen sınır). Kaldırma: soru sessiz modda "ayarları koru" (`/SD IDYES`); "ayarları koru" hiçbir veri silmez (program klasöründeki eski kopyalar dahil; onları uygulama doğruladıktan sonra siler); "tam kazıma" yalnızca kaldırıcıyı çalıştıran hesabın `%LOCALAPPDATA%\GDriveTools` klasörünü ve program klasöründeki eski veriyi siler (diğer hesapların klasörleri kalır). Kaldırıcı genel adlı öğeleri (`logs`, `backup`, `lang`, `tokens`, `config.json`…) yalnızca kendi klasöründe (kök/sistem klasörü değil ve GDriveTools.exe orada) siler.
- **Bilinen engel:** `%LOCALAPPDATA%\GDriveTools\config.json` veya `accounts.json` önceden varsa (ör. bir test) taşıma yapılmaz.
- **Linux'ta doğrulanan:** karar tablosu, yedek zinciri ve yapışkan seçim; kilit/koruyucu (zorlanmış iki alıcı sıralaması, kayıp kilit → bekle ve bitmiş taşımayı gör, eşzamanlı 3 çalıştırma); her adımda ve kurtarma sırasında çökme (temiz ve önceden verili hedef), geri alma sırasında çökme; ikinci aşama kuralları; oturum koruyucusu ve üç yükseltme türü (seam'lerle); kök paket simülasyonu; `makensis` ile geçici kopyanın derlenmesi (`GDT_TEST_MAKENSIS=1 go test -run TestInstallerNSI .`). Tam çökme taraması: `GDT_CRASH_SWEEP=full go test -run TestRun_CrashAtEveryStep ./pkg/datamigrate/`. **Doğrulanmayan:** gerçek Windows ACL'leri ve `icacls` çıktısı, NSIS kök tespiti, bilinen klasör API'si, `TokenElevationType`, adlı mutex (farklı bütünlük düzeyleri), `MOVEFILE_WRITE_THROUGH`, `explorer.exe` ile yetkisiz başlatma, kaldırıcının kullanıcı bağlamı.
- **Sahibin Windows doğrulama listesi** (plan §1.5, ek denetimlerle):
  0. **Güncellemeden önce:** `C:\Program Files\GDriveTools` klasörünü elle yedekleyin (3 hesabın token'ları, `.master_key`, `queue.db` yalnızca orada); hiçbir `GDriveTools.exe` çalışmadığından emin olun (Görev Yöneticisi); `%LOCALAPPDATA%\GDriveTools\config.json` ve `accounts.json` OLMADIĞINI denetleyin (varsa taşıma yapılmaz).
  1. **Yeni kurulum** (temiz makine/VM): kurulum → hesap ekle → ayarlar kalıcı mı, veri `%LOCALAPPDATA%\GDriveTools` altında mı, `C:\Program Files\GDriveTools`'a yazılmıyor mu; `icacls "C:\Program Files\GDriveTools"` çıktısında Users'ta yalnızca `(RX)`.
  2. **v2.7.0'dan güncelleme** (verili kurulum): uygulamayı normal kullanıcı olarak açın (bitiş sayfasındaki "Çalıştır" da olur); hesaplar, ayarlar, kuyruk, favoriler geldi mi; `%LOCALAPPDATA%\GDriveTools\.migration-journal` içinde `"phase": "done"` var mı; eski veri Program Files'tan silindi mi; ikinci açılış sorunsuz mu.
  3. **Taşınabilir ZIP:** ayrı klasörde çalıştır; veri aynı klasöre yazılıyor mu.
  4. **İkinci Windows kullanıcısı:** boş başlıyor mu, ilk kullanıcının token'larına erişemiyor mu.
  5. **Kaldırma:** "ayarları koru" (hiçbir veri silinmemeli) ve "tam kazıma" her ikisi; ayrıca `Uninstall.exe /S` ayarları korumalı.
  6. **Yönetici olarak çalıştırma:** güncellemeden sonra ilk açılışı "Yönetici olarak çalıştır" ile yapın: uyarı çıkıyor mu, hiçbir şey taşınmıyor/silinmiyor mu; sonra normal açılışta taşıma yapılıyor mu.
  7. **İkinci pencere:** güncellemeden sonra uygulamayı yönetici olarak açık bırakıp ikinci kez normal açın: ikinci pencere arayüz açmadan uyarı kutusu gösterip kapanmalı, veri taşınmamalı, `%LOCALAPPDATA%\GDriveTools` içinde `tokens`/`logs` oluşmamalı.
  8. **Tepsi simgesi:** 7. adımdaki ilk pencereyi küçültüp yalnızca tepsi simgesinde bırakın; uyarıdaki talimatla (simgeye sağ tık → Çık) kapatılabiliyor mu, sonra normal açılışta taşıma yapılıyor mu.
  9. **Dolu klasöre kurulum:** içinde başka dosyalar bulunan mevcut bir klasöre (Program Files dışı) kurun: uyarı çıkmalı, `icacls` ile o klasöre Users yazma izni verilmemiş olmalı; `C:\`, `C:\Program Files`, `C:\Users`, Belgeler gibi klasörlerde İleri düğmesi kapalı olmalı.

---

## 8. Doğrulananlar ve doğrulanmayanlar

| Alan | Sahte (mock) sunucu / otomatik test | Gerçek Drive | Gerçek arayüz (pencere) |
|---|---|---|---|
| WP1 hata sınıflandırma, kalıcı hatada durma | Evet | Hayır | Hayır |
| WP2 hesap bazlı duraklama, `Retry-After` | Evet (ölçüm §11.2) | Hayır | Hayır |
| WP3 AIMD | Evet (ölçüm §11.2) | Hayır | Hayır |
| WP4 ön kontrol, günlük sayaç, `PAUSED_QUOTA`, devam | Evet | Hayır | Hayır |
| WP5 iş ömürlü klasör garantisi | Evet (5.000 → 500) | Hayır | Hayır |
| WP5 FTP/SFTP klasör komutu sayısı | Sahte istemciyle | Gerçek FTP/SFTP sunucusunda hayır | Hayır |
| WP6 kimlikli oluşturma/yükleme/kopya, kayıp yanıt, iki motor aynı klasör, ayar kapalı kontrolü | Evet | **Evet** (uygulamanın kod yollarıyla, arayüzsüz; §11.6) | Hayır |
| WP7 yetim temizliği | Evet | Hayır | Hayır |
| WP9 işçi sınırı, `api_*` ayarları | Evet | Hayır | Hayır |
| WP10 istatistik ve bekleme göstergesi | Evet | Hayır | Hayır |
| v2.6.1/v2.6.2 arayüz düzeltmeleri | Frontend regresyon + başsız Chrome | — | Hayır |
| Sertleştirme A–F | Evet (`-race`) | Kısmen, sahibin günlük kullanımında; sistematik değil | Sahibin kullanımında |
| `.deb` kısayolu | Sahte `getent`/`runuser`/`gio` ile | — | Gerçek `dpkg -i` otomatik denenmedi |
| NSIS eski MSI temizliği | wine içinde izole | — | Gerçek Windows'ta denenmedi |

**Hiç doğrulanmayanlar**

- Google'ın günlük yükleme limiti rakamı, hata `reason` kodu, sıfırlama zamanı; 24 saatlik bekleme sonrası devam.
- Paylaşılan sürücülerde kota davranışı, kimlikli oluşturma/kopya ve kimliksiz yedek yolun gerçekten devreye girmesi.
- Ayar sabitlerinin gerçek trafikle ayarı (60 sn yeniden deneme bütçesi, 10 sn deneme isteği, 20 başarı eşiği, 30 sn artış yasağı, 700 GB).
- Büyük (resumable, parçalı) yüklemede parça ortasında kayıp yanıt.
- Kimliklerin saatler/günler sonra geçerliliği (yalnızca ~99 sn denendi).
- İki ayrı uygulama sürecinin aynı klasörü aynı anda oluşturması (çözümleyici süreç başınadır).
- AppImage'in gerçek çalıştırılması ve kurulu Linux kopyasında uçtan uca hesap ekleme.
- FTP/SFTP gerçek sunucuda klasör komutu sayımı (plan §5.4 madde 5).
- Çevirilerin ana dili konuşanlarca incelenmesi (9 dil; yalnızca anahtar simetrisi testli).
- Plan §5.4 elle doğrulama listesi: 1, 2, 3, 5, 6, 7. maddeler bekliyor; 4. madde gerçek Drive'da kod yollarıyla doğrulandı, arayüzden değil.
- `npm audit` / Go modül güvenlik taraması bu rapor için çalıştırılmadı; bağımlılıkların güncelliği hakkında iddia yok.

---

## 9. Bilinen sınırlar ve borçlar

### 9.1 Plandan kabul edilen sapmalar (plan §11.3, özet)

- Yetki hataları anında değil, art arda 5 hatadan sonra işi durdurur.
- `cleanup_empty_created_dirs` ve diğer arka uç ayarları işaretçi (`*bool`/`*int`) olarak saklanır; yok = varsayılan.
- Gmail, Drive'dan ayrı throttle anahtarı kullanır.
- Özet belgelerin gövdesi değiştirilmedi; düzeltmeler başlarındaki notta.
- WP6: 409 sonrası (eşleşme doğrulanmış) benimsenen öğe "bu işin oluşturduğu" sayılır; ad ile benimsenen sayılmaz.
- WP6: kullanıcının "başarısızları yeniden dene"si yeni bir mantıksal işlemdir (yeni kimlik).
- WP6: önceden var olan çift klasörlerde normal aramada ilki kullanılır, bir kez uyarı loglanır.
- WP6: kimliksiz POST katı kuralı tüm POST'lara uygulanır; idempotent sayılan uçlar listesi planda.
- WP6: NCommander `Upload` akışı geri sarılamadığından kimliksiz yedek yol yalnızca akış okunmadıysa aynı işlemde denenir.
- WP6: kullanıcı "Yeni klasör" komutu kimlikle oluşturur ama ad araması yapmaz (bilerek aynı adlı klasör açılabilir).

### 9.2 Düşük öncelikli bulgular ve borçlar

- **Günlük limit, iş başına uçuştaki bayt:** aynı hesaba aynı anda yazan iki ayrı iş birbirinin uçuştaki dosyalarını görmez; yumuşak limit eşzamanlı dosya sayısı kadar aşılabilir. Günlük pencere boşken ilk dosya her zaman kabul edilir (limitten büyük tek dosya hiç çalışamaz olmasın diye).
- **Yükleme sekmesi duraklatmada boş klasör** bırakabilir (yetim temizliği NCommander'dadır).
- **`queue.db.v0-*.bak` yedekleri** hiçbir zaman otomatik silinmez.
- **`sudo` ile çalıştırma:** kurulu kopya `sudo` ile açılırsa program klasörü yazılabilir olduğundan veriler `/usr/bin` içine yazılır.
- **Kurulu düzende "lang klasörünü aç"** boş klasör gösterir (sözlükler programın içinden okunur; kullanıcı `lang_xx.json` koyarak geçersiz kılabilir).
- **Veri taşınmaz:** kurulu Linux kopyası `~/.config/GDriveTools` içinde boş başlar.
- **L6/L7 (inceleme kararı, değiştirilmedi):** devam ettirilebilir yüklemenin başlatma isteği 409 alırsa sahiplenilen dosya "bu işin" sayılır; havuz ve çözümleyici token dosyasına göre anahtarlıdır, aynı token dosyası başka hesapla yeniden yetkilendirilirse eski önbellek taşınabilir (sonuç veri kaybı değil, 404 veya kimliksiz yol).
- **`gofmt` temiz değil:** izlenen 188 `.go` dosyasından 23'ü `gofmt -l` listesinde (ör. `main.go`, `pkg/gdrive/client.go`, `pkg/ncommander/gdrive_source.go`, `pkg/gmail/attachments.go`). 22'si v2.4.2'de (`1751f9a`) de biçimsizdi; yalnızca `pkg/ncommander/char_wp0_test.go` Dalga 2'de (WP0) biçimsiz eklendi. Biçimlendirme ayrı, yalnızca biçim içeren bir commit'te yapılmalı.
- **Eski/çelişkili belgeler:** `HANDOVER.md` (v2.2.2), `LINUX_HANDOVER.md` (v2.4.2), `TODO.md` güncel değil. `PROJECT_STATE.md` başındaki "2.0.XX sürümleme kuralı" ve "Go 1.22+" ifadeleri eski (`go.mod`: `go 1.26.0`). Plan belgesinin üst bilgisindeki "Dal `master`'a birleştirilmedi" ifadesi `73fb00d` ile geçersiz kaldı. `CHANGELOG.md`'de v2.2.2 ve öncesi girişlerde başta bozuk `n## ` satırları var.
- **Plan belgesi gerçek test hesabı ve Drive nesne kimlikleri içeriyor** (§S6.1, §S6.1b, §11.6). Bunlar gizli anahtar değil ama depo paylaşılırsa kaldırılması düşünülmeli; bu rapor onları tekrar etmez.
- **`6e7d901` sürümsüz:** v2.7.0'dan sonra eklenen ayarlar için CHANGELOG girişi yok (§2.2).

---

## 10. Sonraki adımlar (öncelik sırasıyla)

1. **v2.7.0'ı Windows'ta gerçek kullanım.** Neden: arayüz ve kurulum programı gerçek Windows'ta hiç sistematik denenmedi; kullanıcının ana platformu. Nasıl doğrulanır: NSIS ile kurulum (eski sürümün üzerine), görev çubuğu ikonu, küçük bir NCommander kopyalama/taşıma, kuyruk çekmecesinde duraklatılmış kart (gerekirse `daily_upload_soft_limit_gb` çok küçük verilerek), "Göz At" düğmesi, iş sonu istatistik logu.
2. **Plan §5.4 elle doğrulama listesi (1, 2, 3, 5, 6, 7).** Neden: Faz A/B yalnızca mock'ta sınandı. Nasıl: ayrılmış test hesabı ve test klasöründe, §11.6'daki kurallarla; sonuçları plan §11'e ekleyin. Madde 5 için yerel bir FTP/SFTP konteyneri ve sunucu günlüğünde komut sayısı.
3. **Üretimde günlük limit ve `reason` kodlarını gözlemleyin.** Neden: 700 GB ve 24 saat varsayım. Nasıl: büyük yükleme yapan gerçek kullanımda logda `daily_limit` / `storage_full` sınıflı satırları ve Google'ın döndürdüğü `reason`'ı kaydedin; kota doldurma denemesi yapmayın (§11 kuralları).
4. **Linux kurulu kopyada uçtan uca hesap ekleme.** Neden: `pkg/appdir` sonrası kurulu düzen boş başlar ve `credentials.json` içe aktarma, OAuth, token kaydı bu dizinde yapılmalı; AppImage gerçek çalıştırılmadı. Nasıl: `.deb` ve AppImage ile temiz kullanıcıda kurulum rehberi → hesap ekle → küçük yükleme; `~/.config/GDriveTools` izinleri (0700) ve içeriği.
5. **WP8'i yeniden ölçüp karar verin.** Neden: yüksek gecikmeli hedeflerde (uzak FTP, yavaş bağlantı) kazanç olabilir; küçük işlerde kazanç ölçülmedi. Nasıl: WP0 karşılaştırma ölçümü yapay gecikmeyle (100 ms+) ve daha büyük klasör ağaçlarıyla; işçilerin klasör beklemeye harcadığı pay anlamlıysa planlayın.
6. **Çeviri incelemesi.** Neden: v2.5.0 ve v2.6.x'te eklenen metinler 9 dilde ajanlarca yazıldı. Nasıl: ana dili konuşanlarca; anahtar simetrisini Suite 4 zaten denetler.
7. **Yedek dosya temizliği.** `queue.db.v0-*.bak` için en az N gün sonra silme veya kullanıcıya sorma; küçük iş, migration testine ek.
8. **Belge temizliği.** Eski handover belgelerini arşivleyin veya bu rapora yönlendirin; plan üst bilgisini "birleştirildi" yapın; CHANGELOG'daki `n## ` satırlarını düzeltin; `6e7d901` için not ekleyin.
9. **`gofmt` commit'i.** Yalnızca biçim; davranış değişmediğini `go test -race` ile doğrulayın.
10. **Bağımlılık güncellemeleri.** Önce `npm audit` ve `govulncheck` (kuruluysa) çalıştırın, sonucu görmeden iddia etmeyin. Capacitor/Vite ve Wails sürüm atlamaları ayrı planlanmalı.

---

## 11. Çalışma biçimi ve devir kuralları

### 11.1 Proje sahibinin kalıcı tercihleri

- İletişim Türkçe.
- **Önce sor:** hedef sürüm numarası (AGENTS.md); derleme; Drive senkronu (derleme ve kaynak); `git push`; `master`'a birleştirme.
- **Plan onayı:** kod değişikliği, mimari düzenleme veya derlemeden önce ayrıntılı plan ve açık onay (AGENTS.md, `.agents/rules/plan_approval.md`).
- "Derle ama Drive'a gönderme" sık kullanılan bir istektir (§7.2).
- Commit'ler küçük ve paket başına; sürüm artırımı ayrı `chore(release)` commit'i.
- Doğrulanmamış şey "doğrulandı" diye yazılmaz; CHANGELOG girişlerinde "Doğrulama Notu" geleneği var.

### 11.2 Alt ajan modeli (iki dalgada kullanılan)

- Bir **orkestra şefi model** iş paketlerini tanımlar, her alt ajan için brif yazar, sonuçları birleştirir ve kararları sahibine sorar.
- **Alt ajanlar (Opus/Sonnet sınıfı):** orta-zor paketler (ör. WP2, WP4, WP6) daha güçlü sınıfa gevşek brifle; kapsamı net, küçük işler (ör. çeviri anahtarları, CSS düzeltmesi, test eklemesi) daha hafif sınıfa sıkı brifle verildi.
- Her alt ajan raporu bir **iddiadır**: orkestra şefi farkı (`git diff`) okur, kapsam dışı dosya değişikliği arar ve `go build`, `go vet`, `GOOS=windows go vet`, `go test -race`, simülasyon ve frontend testlerini kendisi çalıştırır.
- Her paket **önce kırmızı** testle başlar (hatayı yeniden üreten test, düzeltmeden önce kırmızı olduğu gösterilir).
- **Bağımsız inceleme** kodu yazan ajandan ayrı bir ajanla yapılır; bulgular H/M/L diye sınıflanır ve düzeltme ayrı commit olur (`152b4f7`, `508f31e`, `385da94`, `0baaae6`). §2.4 bunun neden gerekli olduğunu gösterir.

### 11.3 Gerçek hesapla çalışma kuralları (plan §5.4-A)

- Parola hiçbir betiğe, komuta, ortam değişkenine, belgeye veya depoya yazılmaz; Google girişini kullanıcı uygulamanın OAuth penceresinde kendisi yapar.
- Token yalnızca yerelde (`tokens/`, git dışı) kalır; spike'lar token'ın kopyasını okur, yenilenen token'ı diske yazmaz.
- Testler yalnızca ayrılmış test hesabının ayrılmış test klasöründe çalışır; gerçek kullanıcı verisine dokunulmaz; temizlik kullanıcı onayıyla.
- Büyük yükleme veya kota doldurma yapılmaz; "Drive dolu" ve günlük limit yalnızca mock ile sınanır.
- Hesap kimlikleri, e-posta adresleri ve Drive nesne kimlikleri yeni belgelere yazılmaz.

### 11.4 Kapsam dışı bırakılanlar

- v2.5.x sertleştirme semantiği (MD5, atomiklik, TOFU, token) WP'lerde değiştirilmedi.
- Bant genişliği sınırlayıcı (`pkg/gdrive/ratelimit.go`) değiştirilmedi.
- FXP, arşiv inceleme, Gmail ek kaydetme mantığı (Gmail yalnızca WP6 kimlikli oluşturma ve throttle anahtarı aldı).
- Drive toplu istek ucu (`/batch/drive/v3`) değerlendirilmedi.
- WP8 (hibrit klasör ön hazırlığı).
- Android (Capacitor) derlemesi bu iki dalgada denenmedi.

---

## 12. Referanslar

### 12.1 Belgeler

| Belge | İçerik |
|---|---|
| `AGENTS.md`, `.agents/rules/*.md` | Zorunlu süreç kuralları |
| `CHANGELOG.md` | Sürüm notları, "Doğrulama Notu" ve "Bilinen sınır" maddeleri |
| `PROJECT_STATE.md` | Oturum bazlı ayrıntılı geçmiş (madde 30–37 bu iki dalga) |
| `docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md` | Dalga 2 planı, kararlar (§8), spike sonuçları, uygulama durumu ve açık kalanlar (§11) |
| `docs/TRANSFER_HARDENING_AND_SAFETY_EXECUTIVE_SUMMARY.md` | Eski özet; başındaki düzeltme notunu okuyun |
| `docs/LAZY_FOLDER_CREATION_AND_STREAMING_PIPELINE_SUMMARY.md` | Eski özet; başındaki düzeltme notunu okuyun |
| `docs/NCOMMANDER_TRANSFER_ARCHITECTURE_PLAN.md` | Daha eski NCommander aktarım mimari planı |
| `HANDOVER.md`, `LINUX_HANDOVER.md`, `TODO.md` | Eski (v2.2.2 / v2.4.2); tarihsel |

### 12.2 Dosya dizini (sık gerekenler)

| Konu | Dosya |
|---|---|
| Bağlı metotlar, kilitler, ayar uygulama | `app.go` |
| Hata sınıfları, iş durdurma | `pkg/gdrive/errclass.go` |
| Yeniden deneme, kimliksiz POST kuralı | `pkg/gdrive/backoff.go` |
| Hesap throttle | `pkg/gdrive/throttle.go`, `pkg/gdrive/throttle_stats.go` |
| AIMD | `pkg/gdrive/concurrency_gate.go` |
| Kota korumaları | `pkg/gdrive/quota_guard.go`, `pkg/ncommander/quota_wp4.go` |
| İdempotent oluşturma, kimlik havuzu | `pkg/gdrive/idempotent.go` |
| Klasör çözümleyici | `pkg/gdrive/folder_resolver.go` |
| NCommander motoru | `pkg/ncommander/operations.go` |
| Kuyruk | `pkg/ncommander/queue_db.go` |
| Taşıma doğrulaması | `pkg/ncommander/move_verify.go` |
| TOFU | `pkg/ncommander/known_hosts.go` |
| Veri dizini | `pkg/appdir/appdir.go` |
| Ayarlar | `pkg/config/config.go` |
| Mock Drive | `test/simulation/mock_drive_server.go`, `test/simulation/mock_faults.go` |
| Frontend regresyon | `frontend/test_phase3_regression.mjs` |
| Spike | `scripts/spikes/wp6_s61/` |

### 12.3 Komut kartı

```bash
# Derleme + statik denetim (çıktı dosyası üretmez)
go build ./... && go vet ./... && GOOS=windows go vet . ./pkg/...

# Testler
go test -race -count=1 ./...
go test -tags=simulation -count=1 ./test/simulation/...
(cd frontend && npm run -s test:regression)
bash scripts/check_doc_refs.sh
bash scripts/deb/test_desktop_shortcut.sh

# Biçim denetimi (bilinen 23 dosya listelenir, §9.2)
gofmt -l $(git ls-files '*.go')

# Canlı geliştirme (Linux)
wails dev -tags webkit2_41

# Aşağıdakiler AGENTS.md gereği AÇIK ONAY ister ve Drive senkronu yapar:
#   bash scripts/build_full_distribution.sh
#   bash scripts/bump_version.sh <sürüm>      # tam derlemeyi de çalıştırır
#   make sync-drive / python3 scripts/sync_source_to_drive.py

# Spike (yalnızca test hesabı, kurallar §11.3)
#   go run -tags spike ./scripts/spikes/wp6_s61
```
