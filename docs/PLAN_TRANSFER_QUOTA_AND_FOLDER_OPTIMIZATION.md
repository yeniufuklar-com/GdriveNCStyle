# Kopyalama/Taşıma: Google Kota Dayanıklılığı ve Klasör Akışı Optimizasyonu — Uygulama Planı

> **Durum:** UYGULANDI — kararlar alındı (§8); WP8 dışındaki tüm paketler uygulandı (WP8 ölçüme göre bilerek atlandı, karar D7). Sürümler v2.6.0 – v2.7.0. Dal `master`'a `73fb00d` ile birleştirildi ve GitHub'a gönderildi. Ayrıntı: §11.
> **Tarih:** 10 Kasım 2026 · **Taban:** `master` @ `6e0f38b` (v2.5.3) · **Dal:** `feature/transfer-quota-and-folder-optimization`
> **Kaynak değerlendirmeler:**
> 1. `docs/TRANSFER_HARDENING_AND_SAFETY_EXECUTIVE_SUMMARY.md` değerlendirmesi (kota/hata yönetimi)
> 2. `docs/LAZY_FOLDER_CREATION_AND_STREAMING_PIPELINE_SUMMARY.md` değerlendirmesi (klasör akışı)
>
> Bu belge, iki değerlendirmenin bulgularını, doğrulama sonuçlarını ve uygulanacak işleri **testleriyle birlikte** tek yerde toplar. Kodda hiçbir değişiklik bu belge yazılırken yapılmamıştır.

---

## 1. Amaç ve kapsam

**Amaç:** Google Drive'a/Drive'dan yapılan kopyalama ve taşıma işlemlerinin (a) Google kota/hız sınırına takılmadan veya takıldığında doğru davranarak, (b) daha hızlı ve daha az API isteğiyle, (c) veri ve klasör bütünlüğünü bozmadan yürütülmesi.

**Kapsam içi:** `pkg/ncommander` (TransferEngine, GDrive/FTP/SFTP/Local kaynakları, devre kesici, kuyruk veritabanı), `pkg/gdrive` (BackoffTransport, yükleme/indirme motorları, hesap yöneticisi), ilgili Wails metotları (`app.go`), arayüz (`tabNCommander.js`, ayar paneli, 9 dil dosyası) ve testler.

**Kapsam dışı (bilinçli):**
- v2.5.x sertleştirmesinin semantiği değişmez: taşımada MD5 zorunluluğu, atomik yazım, TOFU, token güvenliği olduğu gibi kalır.
- Bant genişliği sınırlayıcı (`ratelimit.go`) değişmez (yalnızca MB/s; API istek hızıyla ilgisi yok).
- FXP, arşiv inceleme, Gmail ek kaydetme.

---

## 2. Mevcut durum: doğrulanmış bulgular

Her bulgu kodla doğrulanmıştır (gerektiğinde geçici test katmanıyla; depo değiştirilmeden).

### 2.1 Kota / hata yönetimi (Rapor 1)

| ID | Bulgu | Kanıt (dosya:satır) | Etki |
|---|---|---|---|
| **K1** | `storageQuotaExceeded` (Drive dolu, kalıcı) devre kesiciyi "hız sınırı" olarak açıyor; kesici sonsuz 15→30→60 sn döngüsüne giriyor. `dailyLimitExceeded` kesiciyi açmıyor ama transport 5 kez yeniden deniyor, sonra her dosya tek tek başarısız oluyor | `circuit_breaker.go:396` (`isHTTP429Error`, ayrıca `"quotaexceeded"` alt dizgisi), `backoff.go:179` (403 gövde kontrolü) | Kullanıcıya "Drive dolu" denmez; iş saatlerce takılır veya yüzlerce başarısız dosya üretir |
| **K2** | Yeniden denemede **POST** (dosya/klasör oluşturma, kopya) tekrar gönderiliyor; yanıt kaybolduysa ilk istek sunucuda tamamlanmış olabilir → aynı adlı çift dosya/klasör. Drive aynı ada izin verir; çift klasör sonradan `ErrAmbiguous` ile o klasöre yazmaları bozar | `backoff.go` `RoundTrip` (ağ hatası ve 5xx'te koşulsuz yeniden deneme) | Çift öğe, kullanıcı verisinde kirlilik |
| **K3** | Devre kesici yalnızca NCommander'da; yükleme ve indirme sekmelerinde yok | `operations.go:1302` (yalnızca TransferEngine), `pkg/gdrive/*` içinde kesici yok | Kota hatasında kalan tüm dosyalar sırayla başarısız olur |
| **K4** | Tek global kesici: bir hesabın 429'u diğer hesabı ve Google'la ilgisiz FTP/yerel aktarımları da durdurur. Kesici, transport 5 denemeyi bitirdikten **sonra** devreye girer; diğer işçiler o sırada aynı hatayı alır. `Retry-After` yalnızca isteği alan işçiyi bekletir | `circuit_breaker.go:217`, `operations.go:1302-1312`, `backoff.go:173` | Gereksiz duraklama + gereksiz hata + sürü etkisi |
| **K5** | Sabit işçi sayısı (otomatik ayar yok). Limit tutarsızlıkları: yapılandırma yüklemede `>16 → 6`, yükleme motorunda `>16 → 6`, NCommander'da `>32 → 32`, arayüz kaydırıcısı 32'ye kadar. Yığın boyutu bütçesi işçi sayısını **8 sabit** varsayıyor (32 işçide ≥1 GB dosyalarda bellek ~2 GB'a çıkabilir) | `config.go:165`, `upload.go:236,360`, `operations.go:848`, `index.html:831-834`, `gdrive_source.go:1093` | Kullanıcı 20 seçer, 6 alır; bellek bütçesi aşılabilir |
| **K6** | İş öncesi boş alan kontrolü yok; günlük yüklenen bayt takibi yok; günlük limitte "sonra devam et" durumu yok (kuyruk yalnızca PENDING/RUNNING) | `app.go:2240` (`NCStartCopy`), `queue_db.go:180,323` (şema ve `GetUnfinishedJobs`); kota sorgusu (`app.go:2223`) hazır ama işlerde kullanılmıyor | Sürpriz başarısızlık; günlük 750 GB benzeri sınırda iş ölür |
| **K7** | Küçük: `Retry-After` yalnızca saniye biçiminde okunuyor (HTTP tarihi yok); yeniden deneme sayısı/süresi sabit (5, 32 sn); `MaxIdleConns` belgede 256/128, kodda 128/64 | `backoff.go:173-176`, `backoff.go:40`, `auth.go:252` | Düşük |

### 2.2 Klasör akışı (Rapor 2)

| ID | Bulgu | Kanıt | Etki |
|---|---|---|---|
| **F1** | Hedef klasör **her dosya görevinde** yeniden isteniyor. Drive'da önbellek bunu 0'a indiriyor; **FTP'de önbellek yok**: yolun her seviyesine ayrı `MKD` gidiyor ve tüm hatalar yutuluyor (`_ = c.MakeDir`). SFTP'de dosya başına bir `Stat`. | `operations.go:2034`, `ftp_source.go:453`, `sftp_source.go:448` | Örn. 6 seviye, 5.000 dosya ≈ 30.000 gidiş-geliş; yetki hatası sessizce yutulur |
| **F2** | Drive klasör indeksi/önbelleği **10 dakikalık** süreye bağlı; işin kendi yarattığı klasörler bile süresi dolunca yeniden sorgulanır/listelenir | `gdrive_source.go:245` ve `EnsureDirectory` (`:1216`) içindeki `10*time.Minute` | Saatler süren işlerde periyodik yeniden listeleme (büyük klasörde çok sayfa) |
| **F3** | Çift klasör "imkânsız" değil: yükleme sekmesinin ayrı klasör önbelleği (`upload.go:34`, `getOrCreateSubfolder` `:1030`) ve NCommander'ın önbelleği birbirini görmez; ayrıca K2 (yeniden denemede çift Create) | `upload.go:34,1030`, `gdrive_source.go:1216` | Aynı hedefe iki yerden yazınca/yeniden denemede çift klasör |
| **F4** | Yetim klasör temizliği yok: klasör, dosya denenmeden önce yaratılır ve hata/iptal/kota sonrası geri alınmaz; çakışma kuralı "atla" olsa da klasör önce yaratılır | `operations.go:2034` (JIT yaratma), iş sonu temizliği yok | Boş klasör kirliliği (özellikle K1 senaryosunda) |
| **F5** | "İlk dosya <50 ms", "%99,9 hızlanma", "403 riski sıfıra yakın" iddiaları **ölçülmemiş**; depoda hiç benchmark yok. Klasör sayısı aynı kalır; azalan şey "var mı?" sorgularıdır | depoda `func Benchmark` yok | Karar vermeyi zorlaştırır |
| **F6** | Belge hataları: `executeTransferTask` adlı fonksiyon yok (gerçeği `executeTask`); `operations_race_test.go` klasör testi değil; satır numaraları kaymış | iki belge | Düşük |

**Doğrulanan güçlü yönler (korunacak):** taramanın hedefe hiç dokunmaması (`streamScanAndEnqueue` `:1442`), boş klasör görevi (`validChildren==0`), Drive'da yolu başına tekil uçuş + yeni klasörün "yetkili ve boş" işaretlenmesi (klasör başına 2 yerine 1 çağrı), ardışık `BackoffTransport`/`pace`, devre kesici durum makinesi ve kanarya mantığı.

---

## 3. Tasarım ilkeleri

1. **Veri güvenliği her şeyin önünde:** v2.5.x garantileri (MD5, atomiklik) bozulmaz. Şüphede *silme/üzerine yazma yok*.
2. **Muhafazakâr varsayılanlar:** yeni davranışlar (otomatik eşzamanlılık, yetim temizliği) için varsayılan kararı §8'de kullanıcıya bırakılmıştır.
3. **Önce kırmızı test:** her paket, hatayı/eksikliği yeniden üreten testle başlar; düzeltmeden sonra yeşile döndüğü kanıtlanır.
4. **Geri uyumluluk:** `config.json` ve `queue.db` eski sürümlerle açılır (migration testli); Wails bağlı metot imzaları korunur, yeni metotlar eklenebilir.
5. **Ölçerek ilerle:** hız/çağrı sayısı iddiaları ölçülür (WP0), sonuçlar belgeye yazılır.
6. **Küçük, bağımsız commit'ler:** paket başına commit; sürüm yükseltme ve derleme ayrıca onaya tabi.

---

## 4. İş paketleri

Boyut: S ≈ ≤1 gün, M ≈ 2-3 gün, L ≈ 4+ gün (ajan destekli, test ve inceleme dahil).

### WP0 — Ölçüm altyapısı ve karakterizasyon testleri (S–M)
**Amaç:** Bugünkü davranışı sayılarla sabitlemek; sonraki paketlerin kazancını kanıtlamak.
**Yeni/değişen:**
- `pkg/ncommander/countingsource_test.go`: `FileSource` sarmalayıcı (çağrı sayaçları: `CreateDirectory`, `Stat`, `List`, `Upload`…).
- Mock Drive genişletmesi (`test/simulation` ve `pkg/ncommander` yardımcıları): uç nokta başına sayaç; hata enjeksiyonu (reason bazlı: `rateLimitExceeded`, `userRateLimitExceeded`, `dailyLimitExceeded`, `storageQuotaExceeded`, `forbidden`); "oluştur-sonra-bağlantıyı-kes" kipi; yapay gecikme; `about` (kota) ucu.
- Sahte saat arayüzü (`clock`): TTL ve günlük sayaç testleri için.
**Karakterizasyon testleri (bugünü belgeler; sonraki paketler bilerek değiştirir):**
- `TestChar_EngineCallsCreateDirectoryPerFile` (N dosya, M klasör → N çağrı)
- `TestChar_StorageQuotaTripsBreaker` (`isHTTP429Error` true)
- `TestChar_BackoffRetriesPOSTOnServerError`
- `TestChar_UploadAndNCCreateDuplicateFolders` (iki motor, aynı hedef)
**Ölçümler:** `BenchmarkTransfer_FolderCreation_*` (mock + 100 ms gecikme): ilk dosya süresi, toplam süre, hedef API çağrı sayısı. Sonuçlar bu belgeye eklenir.
**Kabul:** Temel sayılar kayıtlı; mevcut tüm testler yeşil.

### WP1 — Hata sınıflandırma katmanı ve "kalıcı hatada dur" (M)
**Amaç:** K1'i kapatmak; tüm katmanlar aynı sınıflandırmayı kullansın.
**Yeni:** `pkg/gdrive/errclass.go`:
`ErrorClass` ∈ {Transient, RateLimited, DailyLimit, StorageFull, PermissionDenied, NotFound, AuthInvalid, Network, Cancelled, Unknown} + `Classify(err)` ve `ClassifyResponse(status, body)` → `{Class, Retryable, RetryAfter, Reason, UserMessageKey}`. `googleapi.Error`, `url.Error`, `net.Error`, `oauth2.RetrieveError`, bağlam hatalarını işler.
**Değişen:**
- `backoff.go:179`: 403'te yalnızca Transient/RateLimited yeniden denenir; DailyLimit/StorageFull/Permission anında döner.
- `circuit_breaker.go:396`: yalnızca RateLimited ve Network kesiciyi açar (`"quotaexceeded"` alt dizgisi kaldırılır).
- `operations.go` işçi döngüsü: kalıcı sınıfta (StorageFull/Permission/AuthInvalid) iş durur; kalan görevler FAILED değil **PENDING** kalır, ilk başarısız dosyalar bildirilir. Yükleme/indirme motorları aynı mantıkla durur (dosya başına hata seli yok).
- `app.go`: `nc:job_halted` olayı (neden kodu + mesaj anahtarı).
- Arayüz: olay işleyicisi (`tabNCommander.js` `nc:circuit_breaker` yanında) + 9 dilde yeni anahtarlar (`nc_halt_storage_full`, `nc_halt_daily_limit`, `nc_halt_permission`, `nc_halt_auth`).
**Testler:**
- `errclass_test.go`: tablo güdümlü ≥25 durum, gerçek Google hata JSON örnekleriyle (403: `rateLimitExceeded`, `userRateLimitExceeded`, `dailyLimitExceeded`, `storageQuotaExceeded`, `forbidden`, `insufficientFilePermissions`, `sharingRateLimitExceeded`, `appNotAuthorizedToFile`; 401; 404; 400; 429; 500/502/503/504; bağlantı sıfırlama, DNS, TLS, zaman aşımı; `context.Canceled/DeadlineExceeded`).
- `backoff_test.go` ekleri: `storageQuotaExceeded` → **1 istek**, yeniden deneme yok; `dailyLimitExceeded` → 1 istek; `userRateLimitExceeded` → yeniden denenir; `Retry-After` saniye ve HTTP-tarih biçimleri.
- `circuit_breaker_test.go` ekleri: StorageFull kesiciyi açmaz; RateLimited açar (mevcut 6 test aynen yeşil).
- Motor testi: `TestEngine_StorageFull_HaltsJobWithPendingRemainder` (50 görev, işçi=4 → en fazla 4 uçuştaki deneme; kalanlar PENDING; mesaj kodu doğru).
- Simülasyon: `ChaosConfig.ForbiddenReason`; `TestSimulation_StorageFull_StopsCleanly`.
- Frontend: Suite 15 (olay + 9 dilde anahtar varlığı).
**Kabul:** "Drive dolu" senaryosu bir kesici döngüsünden uzun sürmeden durur; kullanıcı açık mesaj görür; sonsuz bekleme yok.

### WP2 — Hesap bazlı koordinasyon ve ortak `Retry-After` (M–L)
**Amaç:** K3, K4 ve K7'nin `Retry-After` kısmı.
**Yeni:** `pkg/gdrive/throttle.go`: `AccountThrottle` (hesap kimliği başına; ortak `pausedUntil`, kesici, sayaçlar). `AccountManager` bunu hesap başına tutar.
**Değişen:**
- `BackoffTransport` (`auth.go:292` kurulumunda `AccountThrottle` bağlanır): her istek öncesi ortak duraklamayı bekler; 429/403-rate'te `Retry-After` (saniye **ve HTTP-tarih**) tüm işçiler için ortak duraklama olur; yeniden başlarken rastgele gecikme (sürü etkisi yok).
- `TransferEngine`: kesici **hesap/kaynak anahtarıyla** (`gdrive:<hesapID>`); `BeforeTransfer` yalnızca görevin dokunduğu Google hesapları için; çapraz hesapta iki anahtar. Google dışı aktarımlar durmaz. Olay yüküne `account` alanı eklenir (arayüz geriye uyumlu).
- `SyncEngine`/`UploadEngine`: aynı `AccountThrottle` (işçi döngüsünde ön kontrol).
**Testler:**
- `throttle_test.go`: ortak duraklama (N goroutine, 1'i `Retry-After: 2` alır → pencerede diğerleri **0** istek; httptest sayacı); hesaplar bağımsız; yeniden başlama gecikmesi sınırları; `-race`.
- Motor: `TestEngine_RateLimitOnAccountA_DoesNotPauseAccountB`, `TestEngine_RateLimitOnDrive_DoesNotPauseLocalToLocal`.
- Mevcut `circuit_breaker_test.go` (6 test) ve `backoff_test.go` (9 test) uyum katmanıyla yeşil kalır.
- Yükleme/indirme: kota hatasında ortak duraklama + kalan görevlerin hata seli üretmemesi.
**Kabul:** İki hesaplı karma işte bir hesabın 429'u diğerini ve yerel aktarımı durdurmaz; sürü etkisi testle kanıtlı.

### WP3 — Uyarlanabilir eşzamanlılık (AIMD) (M–L)
**Amaç:** K5'in "sabit işçi" kısmı: sınıra dayanmadan en yüksek hız.
**Tasarım:** `ConcurrencyGate` (dinamik sınırlı semafor, L ∈ [1, Lmax]). RateLimited olayında `L = max(1, L/2)` (30 sn artış yasağı); art arda K=20 başarılı görevde `L+1`. Ayar: `concurrency_mode: "fixed" | "auto"` (**varsayılan karar §8-D1**); kaydırıcı `Lmax` olur; durum olayında geçerli L ("Otomatik: 5/12"). TransferEngine, SyncEngine, UploadEngine bu kapıyı kullanır (işçi başlatıp durdurmak yerine kapı).
**Testler:**
- `concurrency_gate_test.go` (`pkg/gdrive`): sınırlar, eşzamanlı Acquire/Release, küçülürken kilitlenme yok, bağlam iptali, `-race`.
- AIMD simülasyonu (kaos 429 patlamaları): L yarıya iner, sonra yavaşça artar; hiçbir zaman <1 veya >Lmax.
- Regresyon: `fixed` kipi mevcut davranışla aynı (`TestTransferEngine_StreamingParallelExecution` yeşil).
- Frontend: Suite 16 (kontrol, kaydet/yükle, 9 dil).
**Kabul:** Simüle edilmiş sınır altında, sabit 16 işçiye göre toplam 429 sayısı belirgin düşük; verim sabit-düşük (ör. 4) ayara göre yüksek (ölçülmüş).

### WP4 — Kota ön kontrolü, günlük sayaç, "sonra devam et" (M–L)
**Amaç:** K6.
**Tasarım:**
- **Ön kontrol:** Drive hedefli işte, seçili öğelerin boyutu ucuzca biliniyorsa `About.Get(storageQuota)` ile boş alan kıyaslanır; yetmiyorsa uyarı (devam/iptal). Toplam bilinmiyorsa (akışlı tarama) iş sırasında her ~5 GB'ta (60 sn önbellekli) kontrol; boş alan bitmeden **önce** StorageFull sınıfıyla durur.
- **Günlük sayaç:** `queue.db`'de `quota_usage(account_id, day, bytes)`; başarılı Drive yükleme/kopyalamalarında artar; yumuşak limit (varsayılan 700 GB, ayarlanabilir); kayan 24 saat penceresi (Google'ın sıfırlama saati doğrulanana kadar).
- **Duraklat ve devam et:** `queue_jobs.status` için `PAUSED_QUOTA` + `resume_after` sütunu (`PRAGMA user_version` ile migration); `GetUnfinishedJobs` kapsamına eklenir; uygulama açılışında/zamanı gelince "devam edilsin mi?" (**karar §8-D2**).
**Testler:**
- `queue_db_migration_test.go`: eski şema dosyası açılır, veri korunur, yeni sütun/durum çalışır.
- Durum geçişleri; `resume_after` geçince devam; kapatıp açınca korunur.
- Ön kontrol: `TestPreflight_FreeSpaceLessThanEstimate_Warns`, `_UnknownTotal_NoBlock`, `_ChecksEvery5GB`.
- Sayaç: gün/pencere kayması (sahte saat), yumuşak limitte duraklama.
- `app` testi: devam et olayı; frontend Suite 17.
**Kabul:** Dolu hesaba/limite yaklaşınca iş başarısız dosya üretmeden duraklar veya baştan uyarır; uygulama yeniden açıldığında kaldığı yerden devam edilebilir.

### WP5 — Klasör oluşturma: genel önbellek, FTP/SFTP düzeltmesi, iş ömürlü indeks (M)
**Amaç:** F1, F2.
**Değişen:**
- `TransferEngine`: iş ömürlü `ensureTargetDir` (tekil uçuş + "yaratıldı" kümesi; kaynak türünden bağımsız). `operations.go:2034` doğrudan çağrı yerine bunu kullanır; `/a/b/c` garantilenince `/a`, `/a/b` de işaretlenir. Hata olursa "garanti edildi" işaretlenmez (yeniden deneme çalışır).
- FTP: `createDirRecursive` (`ftp_source.go:453`) küçük bir arayüze (`MakeDir`, `ChangeDir/List`) ayrılır; "zaten var" ile "yetki yok/geçici hata" ayrılır, ikincisi **hata döner**. SFTP yalnızca klasör başına bir kez çağrılır.
- Drive: iş sırasında kullanılan/yaratılan indeks girdileri **iş-kuşağına sabitlenir** (aktif iş boyunca süre dolmaz); boşta gezinmede 10 dk TTL korunur.
**Testler:**
- `TestEngine_EnsureTargetDir_CountsPerDir`: 5.000 dosya / 500 klasör (sahte kaynak) → `CreateDirectory` ≤ 500 (+ ata sayısı); derin yol, ata kaydı.
- Eşzamanlılık: 16 işçi aynı klasör → 1 çağrı; `-race`.
- Hata yolu: ensure başarısız → dosya başarısız, önbelleğe yazılmaz, yeniden denemede çalışır.
- FTP: sahte `ftpDirClient` ile "var", "yetki yok", "geçici hata" ayrımı; hata yutulmaz.
- Drive: sahte saat 10 dk+ ilerletilirken aktif iş → ek `List` çağrısı **0**; iş bitince TTL geri gelir.
- WP0 benchmark'ı yeniden: önce/sonra tablo belgeye.
**Kabul:** FTP/SFTP'de klasör başına çağrı sayısı klasör sayısıyla orantılı (dosya sayısıyla değil); uzun işte periyodik yeniden listeleme yok.

### WP6 — Çift dosya/klasör önleme: idempotent oluşturma ve ortak çözümleyici (L)
**Amaç:** K2, F3.
**Önce spike (S6.1):** Gerçek Drive test hesabında `files.generateIds` + aynı kimlikle iki kez `Create` → beklenen 409; resumable yükleme + hazır kimlik. Sonuç bu belgeye yazılır. Spike olumsuzsa (b) yolu tek başına uygulanır.
**Tasarım:**
- (a) `BackoffTransport` isteği sınıflandırır: idempotent (GET/HEAD/PUT/DELETE, kimlikli PATCH/POST) tam yeniden denenir; **kimliksiz POST** (Create/Copy) yalnızca isteğin işlenmediği kesin olduğunda (429, 403-rate, istek yazılmadan oluşan bağlantı hatası) denenir; 5xx/belirsiz ağ hatasında `ErrOutcomeUnknown` döner.
- (b) Çağıranlar (EnsureDirectory, yükleme Create, Copy) `ErrOutcomeUnknown`'da **önce doğrular** (`Files.List` ad+üst) ve mevcut olanı benimser, yoksa bir kez oluşturur.
- (c) Spike olumluysa kimlikler önceden üretilir (hesap başına havuz, 100'lük), Create kimlikle yapılır; 409 → `Get` ile benimse.
- (d) Ortak `DriveFolderResolver` (hesap başına, `AccountManager` sahibi): yükleme sekmesi (`upload.go:34,1030`), NCommander ve birleştirme aynı önbellek/tekil uçuşu kullanır.
- Ayar bayrağı: `strict_idempotent_create` (spike sonrası varsayılan açık).
**Testler:**
- `TestDrive_CreateThenDropConnection_NoDuplicates` (dosya ve klasör; sonuçta **tam 1** öğe).
- Transport: kimliksiz POST 500'de **1 istek**, 429'da yeniden denenir; kimlikli POST denenir.
- `TestCrossEngine_SameTargetPath_ExactlyOneFolder` (UploadEngine + TransferEngine, 8 goroutine).
- Mevcut çift klasör varsa `ErrAmbiguous` kurtarma: sessiz seçim yok, birleştirme önerisi loglanır.
- Mevcut `TestGDriveSource_Singleflight*` ve `merge_ops_test` yeşil.
**Kabul:** Belirsiz ağ hatasında ve iki motorlu eşzamanlı yazmada çift öğe oluşmaz (mock'ta kanıtlı; gerçek Drive spike'ıyla doğrulanmış).
**Risk:** En büyük davranış değişikliği; bayrakla yayınlanır.

#### S6.1 sonuçları (gerçek Drive, 11 Kasım 2026)
**Ortam:** Sahibin ayrılmış test hesabı (ayrılmış test hesabı kimliği (rapora yazılmadı)), §5.4-A kurallarıyla. Betik `scripts/spikes/wp6_s61/main.go` (`//go:build spike`; çalıştırma: `go run -tags spike ./scripts/spikes/wp6_s61`, token ve istemci dosyası ortam değişkeniyle verilen **kopyalardan** okunur, yenilenen token diske yazılmaz). Uygulamanın kapsamlarıyla (`drive` + `gmail.modify`) kimlik doğrulandı, hata yok. Tüm nesneler `GDriveTools-TEST/spike-S61-20261111T…Z/` altında (kök kimliği `<spike-folder-id>`; `GDriveTools-TEST` bu çalıştırmada yaratıldı). Toplam 108 istek, ~102 sn (ortalama ~1,06 istek/sn), 37 başarılı oluşturma; hiçbir şey silinmedi/çöpe atılmadı. Ham sonuç JSON'u depoya alınmadı.

| # | Deneme | Sonuç (gerçek Drive) |
|---|---|---|
| 1 | `files.generateIds` (`space=drive`, `type=files`, count=10) ve parametresiz (count=5) | İkisi de **200**, ~210–240 ms. Üretilen kimlikler hem klasör hem dosya için kullanılabildi; parametresiz üretilen kimlik de klasörde çalıştı. |
| 2 | Hazır kimlikle klasör, sonra **aynı kimlikle** tekrar (aynı ad / farklı ad / farklı üst klasör) | İlk: **200**. Sonrakilerin hepsi **409**, `reason=fileIdInUse`, mesaj "A file already exists with the provided ID." (~440–600 ms). Üst klasörde **tam 1** nesne kaldı; ad değişmedi. |
| 2b | Klasörün kimliğiyle **dosya** oluşturma | **409 `fileIdInUse`** (tür fark etmez). |
| 2c | İki goroutine aynı anda aynı kimlikle klasör | Biri **200**, diğeri **409 `fileIdInUse`**; sonuç **1** nesne. |
| 3 | Hazır kimlikle küçük dosya, uygulamanın yolu `Create(...).Media(r)` (8 MB altı, `ChunkSize` yok → tek istek), ayrıca zorlanmış resumable (`ResumableMedia`) ve `Media(r, ChunkSize(256 KB))` | Üç kipte de ilk **200**; aynı kimlikle ikinci deneme (aynı içerik) ve üçüncü (farklı içerik) **409 `fileIdInUse`**. Her durumda **1** nesne; içerik (md5) **ilk yüklemeninki**, 409 içeriği değiştirmez. Yükleme süresi ~1,1–2,5 sn. |
| 4 | Kontrol: kimliksiz, aynı ad + aynı üst, iki kez (klasör ve dosya) | Hepsi **200**; **2** klasör (farklı kimlikler) ve **2** dosya. İş paketinin önkoşulu (Drive çift öğeye izin verir) doğrulandı. |
| 5 | Okuma-yazma tutarlılığı: oluşturma döndükten hemen sonra `files.get` (kimlikle), ardından `files.list` (`'<üst>' in parents and name='<ad>' and trashed=false`); 0/50/100/250/500/1000/2000/5000 ms planı | Klasör 15/15, dosya 5/5: `get` **200** (217–319 ms); **ilk** `list` (oluşturmadan 217–319 ms sonra başladı) nesneyi **her seferinde buldu**; sonraki adımlara gerek kalmadı. Gecikmeli görünme **gözlenmedi**. |
| 6a | Uydurma (üretilmemiş) kimlik | **400 `fileIdNotUsable`** ("The provided file ID is not usable."). Sunucu kimliğin kendi ürettiği bir kimlik olmasını doğruluyor. |
| 6b | Üretilen kimliğin ~99 sn sonra kullanılması | **200** (bu kadar kısa sürede geçerliliğini yitirmiyor; daha uzun süre denenmedi). |

**Karar (S6.1):**
- **(c) yolu uygulanabilir.** Aynı kimlikle tekrar `Create` deterministik olarak `409 fileIdInUse` verir ve ikinci nesne oluşmaz; klasör, tek istekli medya yüklemesi ve resumable yüklemede aynı. Belirsiz ağ hatasından sonra aynı kimlikle yeniden denemek güvenlidir. Eşzamanlı iki yazıcıda da tek nesne kalır.
- **(b) yolu, bu ölçümlerde güvenilir** (20/20 denemede ~250 ms içinde `list` ile görünür). Ancak bu tek hesap, tek istemci, düşük yükte ölçüldü; yalnızca (b)'ye dayanmak iki motorun aynı anda oluşturmasını (yarış) çözmez — iki taraf da "yok" görüp oluşturabilir. (c) ise yarışı da sunucuda çözer.

**WP6 tasarımına etkisi (öneri):**
1. (c)'yi birincil yol yap: kimlik havuzu (hesap başına, `generateIds` count ≤ 1000, burada 10 ile denendi); `Create` hep kimlikli; aynı mantıksal oluşturma için **aynı kimlik** tüm yeniden denemelerde korunur (yeni kimlik alınırsa koruma kaybolur).
2. `409 fileIdInUse` → `files.get(id)` ile benimse; ancak **körü körüne değil**: ad, üst klasör ve (dosyada) boyut/md5 beklenenle karşılaştırılır. 409 farklı üst klasör/ad/türde de dönüyor; eşleşmezse bu bir kimlik çakışması/hata sayılır, sessizce benimsenmez. Dosyada 409 içeriği güncellemez.
3. `400 fileIdNotUsable` → kimlik havuzu bozuk/uygunsuz demektir: havuz boşaltılır, kimliksiz (b) yoluna düşülür; döngü yok.
4. (a) taşıma sınıflandırması kalır, ama kimlikli `Create` artık idempotent sayılır ve 5xx/belirsiz ağ hatasında normal yeniden denenir; `ErrOutcomeUnknown` yalnızca kimliksiz POST'lar (ör. `Copy`, havuz boşken) için gerekir.
5. (b) yedek yol olarak kalır (kimliksiz Copy, havuz kullanılamazken); okuma-yazma gecikmesi gözlenmediğinden ek bekleme gerekmez, yine de "bulunamadı" sonrası tek bir kısa (≈1 sn) tekrar sorgu ucuz bir emniyet payıdır.
6. `Copy` (sunucu tarafı kopya) için kimlikli davranış S6.1b'de doğrulandı (aşağıda): `Copy` de kimlikle yapılmalı.

**Doğrulanmadı:** paylaşılan sürücüde (Shared Drive) kimlikli oluşturma; kimliklerin saatler/günler sonra geçerliliği; yüksek yükte/başka istemciden `list` görünürlüğü; Google'ın resmi belgelerindeki ifade (yalnızca gözlem).

#### S6.1b ek spike: `files.copy` ve yarıda bırakılmış resumable oturum (gerçek Drive, 11 Kasım 2026)
Aynı test hesabı ve kurallar; aynı betik `GDT_SPIKE_MODE=b GDT_SPIKE_ROOT=<kök>` ile (ilk çalıştırma tekrarlanmaz). Tüm nesneler mevcut spike kökü altındaki `copy-S61b/` klasöründe (`<spike-folder-id>`). 21 istek, ~19 sn; 7 nesne oluşturuldu (klasör dahil); hiçbir şey silinmedi.

| # | Deneme | Sonuç (gerçek Drive) |
|---|---|---|
| B1 | `files.copy` gövdede hazır kimlikle (`File{Id, Name, Parents}`), küçük dosya | **200**; kopya **verilen kimliği aldı**, md5 kaynakla aynı (~1,1 sn). |
| B1 | Aynı kimlikle aynı kopya tekrar; ayrıca farklı adla | İkisi de **409 `fileIdInUse`** ("A file already exists with the provided ID."). Sonuç: **1** kopya; farklı adlı nesne oluşmadı. |
| B1b | Klasör kopyalama (kimlikle) | **403 `cannotCopyFile`** ("This file cannot be copied by the user.") — API klasör kopyalamaz; beklendiği gibi. |
| B2 | Kimliksiz `files.copy`, iki kez | İkisi de **200**; **2** kopya, farklı kimlikler. `Copy` için de çift öğe önkoşulu doğrulandı. |
| B3 | Hazır kimlikle resumable oturum (600 KiB, 256 KiB parça), yalnızca ilk parça gönderildi (**308**, `Range: bytes=0-262143`), oturum açık bırakıldı; ardından **aynı kimlikle** yeni tek istekli `Create` | Yeni `Create` **200** — açık oturum kimliği **rezerve etmiyor**. Ardından eski oturumun kalanı gönderildi: **409 `fileIdInUse`** (sonlandırma anında). Sonuç: kimlikte **1** nesne (yeni oluşturulan), yarım oturumdan nesne yok. |

**Sonuç (S6.1b):**
- `Copy` için de (c) yolu geçerli: kimlikli `Copy` idempotenttir, tekrar 409 verir, çift kopya oluşmaz. WP6'da `Copy` da kimlik havuzundan kimlikle çağrılmalı; (b) doğrulama yolu yalnızca havuz kullanılamazken gerekir.
- Kimlik, resumable oturum açılınca değil **sonlandırmada** bağlanır. Yarım kalmış eski bir oturumun geç tamamlanması çift üretmez (409 alır). Tasarım notları: (1) yeniden denemede yeni oturum açmak güvenli, eski oturum zararsız; (2) eski oturumun sonlandırma 409'u "başkası yazdı" anlamına gelir, `get` ile ad/üst/md5 doğrulanarak benimsenmeli; (3) aynı kimlikle iki farklı içerik yarışırsa **önce sonlanan kazanır** — içerik eşleşmesi md5 ile kontrol edilmeli.

### WP7 — Yetim klasör temizliği (M)
**Amaç:** F4.
**Tasarım:** İşin **kendi yarattığı** hedef klasörler izlenir (`EnsureDirectory` "yaratıldı mı" bilgisini döndürür; Local/SFTP için `Stat` ön kontrolü; Drive indeksinden; FTP'de belirsizse izlenmez). İş hata/iptal/durdurmayla bittiğinde, izlenenler **derinden yüzeye** doğru, yalnızca hâlâ **boşsa** `RemoveEmptyDirectory` ile kaldırılır (Drive'da çöp kutusu). İşin yaratmadığı klasöre hiçbir zaman dokunulmaz. Ayar `cleanup_empty_created_dirs` (**varsayılan §8-D3**).
**Testler:**
- Yarıda iptal (yerel hedef) → yaratılan boş klasör **kalmaz**.
- Tüm yüklemeler başarısız (sahte hedef) → temizlenir; dosya almış klasör **kalır**.
- İşten önce var olan boş klasör **kalır**; temizlik sırasında başka bir süreç dosya koyduysa (dolu) kalır.
- Drive: `Trashed:true` kullanılır, kalıcı silme yok (mock'ta doğrulanır).
- Taşıma işleri etkilenmez (v2.5.x kaynak silme testleri yeşil); `-race`.
**Kabul:** K1/"Drive dolu" senaryosunda hedefte iş kaynaklı boş klasör kalmaz.

### WP8 — Hibrit klasör ön hazırlığı (opsiyonel, ölçüme bağlı) (M)
**Kapı:** WP0/WP5 ölçümlerinde işçilerin klasör beklemeye harcadığı pay anlamlıysa yapılır (**karar §8-D7**).
**Tasarım:** Tarayıcı, sıradaki ≤ 2×işçi klasör için ipucu gönderir; 2 arka plan goroutine `ensureTargetDir`'i önceden çalıştırır (yalnızca yüksek gecikmeli hedeflerde). Sınırlı, iptale duyarlı. Ek yetim riski WP7'yle karşılanır.
**Testler:** 100 ms yapay gecikmede ilk dosya/toplam süre (önce/sonra); eşzamanlılık sınırı; iptalde goroutine sızıntısı yok (`runtime.NumGoroutine` karşılaştırması); WP7 entegrasyonu.

### WP9 — Tutarlılık düzeltmeleri ve ayarlanabilirlik (S)
**Değişen:**
- İşçi sınırları: `config.go:165`, `upload.go:236,360` → **sıfırlama yerine sınırlama** (ör. 20 → 20; üst sınır arayüzle aynı, **§8-D4**).
- Yığın bütçesi: `gdrive_source.go:1093` gerçek iş işçi sayısıyla çağrılır.
- Yapılandırılabilir: `api_max_retries` (5), `api_max_backoff_seconds` (32) (gelişmiş; arayüzsüz).
- Belge düzeltmeleri: iki özet belgedeki hatalı fonksiyon/test adları, abartılı iddialar, `MaxIdleConns` değerleri; WP0/WP5 ölçüm sonuçları eklenir.
**Testler:** `config_test` (20→20, 40→üst sınır, 0→6); yığın bütçesi (32 işçide toplam ≤ 512 MB); yeniden deneme ayarı yüklenir; belgedeki sembol adlarının kodda var olduğunu denetleyen küçük betik (`scripts/check_doc_refs.sh`).

### WP10 — Gözlemlenebilirlik (S–M)
**Amaç:** Ayarı veriyle yapabilmek.
**Değişen:** `AccountThrottle` sayaçları (istek, 429, yeniden deneme, bekleme süresi, bayt); iş sonu özet logu ("N Drive isteği, M hız sınırı olayı, ortalama işçi, toplam bekleme"); isteğe bağlı `nc:throttle_stats` olayı ve küçük arayüz göstergesi.
**Testler:** transport sayaçları (httptest), özet biçimi, olay yükü, frontend Suite 17 ek kontrolü.

---

## 5. Test stratejisi

### 5.1 Katmanlar

| Katman | Araç / komut | Kapsam |
|---|---|---|
| Birim | `go test ./...` | sınıflandırma, kapı, sayaç, önbellek, migration |
| Yarış | `go test -race -count=1 ./...` (kritik paketler `-count=3`) | tüm eşzamanlılık değişiklikleri |
| Mock Drive entegrasyonu | `pkg/ncommander` httptest, `test/simulation` (kaos) | çağrı sayıları, hata enjeksiyonu, çift öğe, AIMD |
| Simülasyon | `go test -tags=simulation ./test/simulation/...` | 429/503/403 reason'ları, "dolu", bağlantı kopması |
| Frontend | `npm run test:regression` (14 paket + yeni Suite 15–17) | olaylar, ayarlar, 9 dil anahtarı, XSS |
| Platform | `GOOS=windows go vet . ./pkg/...` | Windows derlenebilirliği |
| Ölçüm | `go test -bench` (mock + gecikme) | önce/sonra çağrı sayısı ve süre |
| Elle (gerçek) | §5.4 | gerçek Drive/FTP/SFTP davranışı |

### 5.2 Test altyapısı (WP0'da kurulur, diğer paketler kullanır)
`CountingSource`; genişletilmiş mock Drive (reason bazlı hata, "oluştur-sonra-kes", gecikme, kota ucu); sahte saat; ortak `testutil` yardımcıları. Testler gerçek `credentials.json`/token/hesap dosyalarına ve internete dokunmaz (mevcut `TestMain` izolasyonu korunur).

### 5.3 Regresyonda korunacaklar
v2.5.x sertleştirme testleri (MD5 taşıma, atomik yazım, TOFU, token, hesap yöneticisi), `backoff_test` (9), `ratelimit_test` (17), `circuit_breaker_test` (6), `gdrive_source_test` (tekil uçuş, yetkili hızlı yol, sıfır liste), `operations_test` (akış, boş klasör taşıma), kaos simülasyonu, frontend 14 paket. **Hiçbir mevcut test sessizce silinmez veya gevşetilmez**; kasıtlı davranış değişikliği olan karakterizasyon testleri gerekçesiyle güncellenir.

### 5.4 Elle doğrulama listesi (gerçek ortam; kod/derleme sonrası)
1. Test hesabında 500 klasör / 5.000 küçük dosya kopyala: toplam `Create`, süre, 403/429 olay sayısı (WP10 özetinden) — önce/sonra.
2. İki hesap arası aktarım sırasında birinde 429 üretilirse diğerinin sürmesi.
3. İşi ortasında iptal et → hedefte boş klasör kalmıyor.
4. Yükleme sekmesi + NCommander aynı hedef klasöre aynı anda → çift klasör yok.
5. Yerel bir FTP sunucusu (ör. container) ve SFTP: sunucu günlüğünde klasör komutu sayısı.
6. Drive'a yakın-dolu/ kota hesabı varsa: ön kontrol uyarısı ve "dolu" mesajı (yoksa yalnızca mock ile doğrulanır).
7. Windows'ta kurulu uygulamada arayüz akışları (uyarı pencereleri, ayar kaydı).

### 5.4-A Gerçek Drive test hesabı: çalışma kuralları (D8)
- **Giriş (parola) yalnızca kullanıcı tarafından, uygulamanın OAuth penceresinde yapılır.** Hesap parolası bir betiğe, komuta, ortam değişkenine, belgeye veya depoya yazılmaz; ajanlar parolayı kullanmaz.
- Hesap uygulamada "Hesap Ekle" ile bağlanır; oluşan token yalnızca `tokens/` altında yerelde kalır (`.gitignore` kapsamında, commit edilmez).
- OAuth istemcisi "Test" modundaysa bu hesabın Google Cloud ekranında **test kullanıcısı** olarak eklenmiş olması gerekir.
- Testler yalnızca bu hesabın kendi, **ayrılmış bir test klasörü** altında çalışır (ör. `GDriveTools-TEST/`); gerçek kullanıcı verisi içeren hesaplara/klasörlere dokunulmaz. Her çalıştırma sonunda test klasörü kullanıcı onayıyla temizlenir.
- Spike/ölçüm kodu depodaki test paketlerinin dışında tutulur (ör. `scripts/spikes/`, token yolu ortam değişkeniyle verilir); bu kod yalnızca küçük ve geri alınabilir işlemler yapar (klasör/dosya oluşturma, kota okuma).
- Gerçek hesapta büyük yükleme veya "kota doldurma" denemesi yapılmaz; "Drive dolu" ve günlük limit davranışları yalnızca mock ile sınanır.

### 5.5 Genel kabul ölçütleri
- `go build ./... && go vet ./... && go test -race -count=1 ./...` yeşil; simülasyon ve frontend yeşil.
- Her paket için "önce kırmızı" kanıtı raporda.
- Ölçülebilir hedefler: FTP klasör komutu sayısı ∝ klasör sayısı; "Drive dolu"da sonsuz bekleme yok; iki hesaplı işte çapraz duraklama yok; çift öğe 0.

---

## 6. Sıra, fazlar ve bağımlılıklar

```
WP0 ─┬─► WP1 ──► WP7
     ├─► WP5 ──► WP8 (opsiyonel)
     ├─► WP9
     └─► WP2 ─┬─► WP3
              ├─► WP4 (WP1'e de bağlı)
              └─► WP10
WP6: spike (S6.1) WP0'dan sonra paralel başlayabilir; uygulama WP2/WP5 sonrası.
```

| Faz | Paketler | Neden bu sırada |
|---|---|---|
| **A — Gerçek hataları kapat** | WP0, WP1, WP5, WP7, WP9 | Düşük risk, yüksek değer: Drive dolu döngüsü, FTP aşırı istek, yetim klasör, tutarsız limitler |
| **B — Akıllı akış denetimi** | WP2, WP3, WP4, WP10 | Hesap bazlı koordinasyon, otomatik eşzamanlılık, ön kontrol/devam |
| **C — Veri bütünlüğü derinleştirme** | WP6 (+ WP8 ölçüme bağlı) | Spike sonucuna ve ölçümlere bağlı, en büyük davranış değişikliği |

Dal: `feature/transfer-quota-and-folder-optimization` (tek dal; paket başına commit). Faz sonlarında sürüm önerisi ayrıca sorulur.

---

## 7. Riskler ve azaltma

| Risk | Azaltma |
|---|---|
| Hata sınıflandırması yanlış sınıfa düşürürse (ör. geçici hatayı kalıcı sayıp işi durdurmak) | Bilinmeyen = Transient (bugünkü davranış); reason listesi gerçek Google çıktılarıyla testli; kalıcı sınıflar dar tutulur |
| Hesap bazlı kesici API yüzeyi değişikliği arayüzü bozar | `CircuitBreaker` tipi/olayı korunur, `account` alanı eklenir; frontend Suite genişletilir |
| Otomatik eşzamanlılık beklenmedik yavaşlık | Varsayılan `fixed` (D1); alt sınır 1, üst sınır kullanıcı ayarı; günlükte görünür |
| Yetim temizliği kullanıcı klasörünü silerse | Yalnızca işin yarattığı + boş doğrulanmış klasör; Drive'da çöp kutusu; testle kanıtlı; ayar ile kapatılabilir |
| `queue.db` migration'ı eski veriyi bozar | `user_version` + yedek kopya + migration testi (eski şema dosyası) |
| Idempotent create (WP6) gerçek Drive'da beklenmedik davranır | Spike zorunlu; bayrakla yayın; mock + gerçek doğrulama |
| Google kota rakamları/sıfırlama saati yanlış varsayılırsa | Rakamlar sabit kodlanmaz (ayarlanabilir); §9 doğrulama listesi |
| Kapsam büyümesi | Fazlı yayın; WP8 ve WP6(c) ölçüm/spike kapısına bağlı |

---

## 8. Kararlar (10 Kasım 2026, kullanıcı tarafından verildi)

| # | Karar | Sonuç |
|---|---|---|
| D1 | Otomatik eşzamanlılık varsayılanı | **Kapalı** (`concurrency_mode: "fixed"`); isteyen açar |
| D2 | Günlük limitte davranış | **Duraklat + kaldığı yerden devam** (`PAUSED_QUOTA`) |
| D3 | Yetim klasör temizliği varsayılanı | **Açık** (`cleanup_empty_created_dirs: true`; yalnızca işin yarattığı, boş doğrulanmış klasörler) |
| D4 | İşçi üst sınırı hizalaması | Arayüzle uyumlu **32** (WP9: `>32` sınırlanır, `>16 → 6` sıfırlaması kalkar) |
| D5 | Sürüm numarası ve derleme | **Açık** — her fazın sonunda ayrıca sorulacak (AGENTS.md) |
| D6 | Drive'a senkronizasyon | **Açık** — her derlemede ayrıca onay |
| D7 | WP8 (hibrit ön hazırlık) | **Ölçüme göre**: WP0/WP5 sonuçlarına bakıldıktan sonra karar |
| D8 | Gerçek Drive test hesabı | **Evet, sağlandı.** Kimlik bilgisi bu belgede, kodda veya depoda **tutulmaz**; gerçek Drive adımlarında Google girişini (OAuth onayı) kullanıcı kendisi yapar. Kurallar için bkz. §5.4-A |

---

## 9. Doğrulanması gereken varsayımlar (spike / belge kontrolü)

Aşağıdakiler bu planda **bilgiye dayalı varsayım** olarak geçer; ilgili pakette Google'ın güncel belgelerinden ve gerçek hesapta doğrulanır:
1. Günlük yükleme sınırı (yaygın bilgi: 750 GB/gün) ve sunucu tarafı kopyaların buna sayılıp sayılmadığı; sıfırlama saati.
2. Kullanıcı başına istek sınırı (yaygın bilgi: 60 sn'de 12.000 sorgu) ve oluşturma işlemlerinin ayrıca daha düşük sürdürülebilir hızı.
3. `files.generateIds` ve aynı kimlikle ikinci `Create`'in 409 dönmesi. — **Gerçek Drive'da doğrulandı (S6.1):** 409 `fileIdInUse`, klasör ve dosyada (tek istek ve resumable), tek nesne kalır; uydurma kimlik 400 `fileIdNotUsable`. `files.copy` kimlikle de aynı (S6.1b). Paylaşılan sürücü doğrulanmadı.
4. Hata `reason` değerlerinin tam listesi (`storageQuotaExceeded`, `dailyLimitExceeded`, yükleme sınırı vb.) ve JSON biçimleri.
5. Hizmete özgü toplu istek ucunun (`/batch/drive/v3`) güncel durumu (meta veri işlemleri için olası ek optimizasyon; bu planda **yok**, ölçüm sonrası değerlendirilir).
6. Yeni yaratılan klasörün `files.list` içinde gecikmeli görünme olasılığı. — **Gerçek Drive'da gözlenmedi (S6.1):** 15 klasör + 5 dosyada, oluşturmadan ~220–320 ms sonraki ilk `list` her seferinde buldu; `get` her seferinde 200. Tek hesap/tek istemci/düşük yükte ölçüldü.

---

## 10. Süreç kuralları (AGENTS.md)

- Bu plan **onaylanmadan** kod değişikliği, derleme veya sürüm yükseltme yapılmaz.
- Her derleme/sürüm öncesi hedef sürüm sorulur; tam derleme ve kaynak/Drive senkronizasyonu ayrıca açık onay ister.
- Alt ajan kullanılırsa her paket için: önce-kırmızı test kanıtı, kapsam dışı dosya kontrolü, `go build/vet/test -race` bağımsız doğrulaması, bağımsız inceleme turu.
- Commit paket başına; `git push` ve `master`'a birleştirme ayrıca onaya tabidir.

---

## 11. Uygulama durumu ve ölçüm sonuçları (11 Kasım 2026)

Sürüm v2.6.0 ile Faz A ve Faz B tamamlandı. Faz C'den WP6 uygulandı (`a12f58d`), gerçek Drive'da son kontrolü yapıldı (§11.6) ve v2.7.0'a girdi; WP8 bilerek atlandı. WP9'un kalan kısmı (yeniden deneme ayarları ve `scripts/check_doc_refs.sh`) v2.7.0 sonrasında eklendi. Gerçek Drive doğrulaması yalnızca WP6 için yapıldı (§11.6); diğer paketler sahte (mock) Drive sunucusu ve otomatik testlerle doğrulandı.

### 11.1 Paket durumu

| Faz | Paket | Durum | Commit |
|---|---|---|---|
| A | WP0 — ölçüm altyapısı ve karakterizasyon testleri | Tamam | `6f15e7e` |
| A | WP1 — hata sınıflandırma ve "kalıcı hatada dur" | Tamam | `ffbfc68`, düzeltme `152b4f7` |
| A | WP5 — iş ömürlü klasör indeksi, FTP/SFTP düzeltmesi | Tamam | `24e083d`, düzeltme `508f31e` |
| A | WP7 — yetim klasör temizliği | Tamam | `1c36cfa`, düzeltme `508f31e` |
| A | WP9 — işçi sınırı, yığın bütçesi, yeniden deneme ayarları, belge denetim betiği | Tamam | `4e3b763`; ayarlar ve betik: bu dalın son commit'i |
| B | WP2 — hesap bazlı koordinasyon, ortak `Retry-After` | Tamam | `7648dd5` |
| B | WP3 — uyarlanabilir eşzamanlılık (AIMD) | Tamam | `dd759b2` |
| B | WP4 — kota ön kontrolü, günlük sayaç, duraklat ve devam et | Tamam | `9cdeb0c`, düzeltme `385da94` |
| B | WP10 — gözlemlenebilirlik | Tamam | `cd9e9b2` |
| C | WP6 — idempotent oluşturma, çift öğe önleme | Tamam (mock + gerçek Drive son kontrolü, §11.6; spike S6.1/S6.1b) | `a12f58d`, belge `bc40383` |
| C | WP8 — hibrit klasör ön hazırlığı (opsiyonel) | Bilerek atlandı (ölçüm: küçük işlerde kazanç yok; karar D7) | — |

### 11.2 Ölçüm sonuçları (yalnızca mock sunucu)

| Ölçüm | Sonuç |
|---|---|
| `Retry-After` duraklama penceresinde (170–172) aynı hesaba giden istek | **0** |
| A hesabı hız sınırındayken B hesabının engellenme süresi | ≥ 15 sn → yaklaşık **20 ms** |
| 400 dosya, sunucu sınırı 8: sabit 16 işçi | 7,6 sn, 69–90 hız sınırı hatası |
| 400 dosya, sunucu sınırı 8: otomatik kip | 3,6 sn, 3–9 hız sınırı hatası |
| Kısa hız sınırı döneminde başarısız dosya | 3 → **0** |
| 5.000 dosya / 500 klasör, hedef `CreateDirectory` (WP5) | 5.000 → 500 |

### 11.3 Plandan kabul edilen sapmalar

- Yetki hataları (`PermissionDenied`) anında değil, **art arda 5 hatadan sonra** işi durdurur (tek seferlik yetki hatası dosya bazlı kalır).
- FTP/SFTP `Upload` içindeki dosya başına klasör oluşturma kaldırıldı; klasör, iş ömürlü indeks üzerinden bir kez garanti edilir.
- `cleanup_empty_created_dirs` ayarı yapılandırmada işaretçi (`*bool`) olarak saklanır (ayar yokken varsayılan açık).
- Gmail, hesap bazlı `AccountThrottle`'dan ayrı kendi kısıtlayıcısını kullanır.
- WP9 belge düzeltmeleri iki özet belgenin başına "Düzeltme notu" olarak eklendi (gövdeleri tarihsel kayıt olarak değiştirilmedi).
- WP9: `api_max_retries` (varsayılan 5, 0–10) ve `api_max_backoff_seconds` (varsayılan 32, 1–300 sn) yalnızca config.json'dadır (arayüz yok); yok/null/geçersiz = varsayılan, aralık dışı değer sınırlanır, `KeepBackendOnlySettings` ile korunur, açılışta ve `SaveConfig`'te uygulanır. `NewBackoffTransport` ile kurulan tüm aktarımlar (Drive ve Gmail) önbellekteki servisler dahil bir sonraki istekte yeni değeri kullanır; alana açıkça değer atanmış aktarım (testler, simülasyon sunucusu) kendi değerini korur. Sunucunun `Retry-After` süresi (5 dk üst sınır) ve hız sınırı bekleme bütçesi (60 sn) bu ayarlardan bağımsızdır.
- WP9: `scripts/check_doc_refs.sh` planın tamamında ve iki özet belgenin düzeltme notlarında ters tırnaklı sembol, dosya yolu ve commit başvurularını denetler; derlemeye bağlanmadı, elle çalıştırılır. Belgelerin bilerek andığı kod dışı adlar (eski hatalı ad `executeTransferTask`, standart kütüphane, Google hata kodu vb.) betikteki izin listesindedir.
- **WP6:** Kendi havuz kimliğimizle alınan `409 fileIdInUse` sonrası (ad/üst/tür/md5 eşleşirse) benimsenen öğe "bu işin oluşturduğu" sayılır (kimlik yalnızca bu işleme verilmiştir; yetim temizliği onu silebilir). Ad ile listeleyerek benimsenen (belirsiz sonuç sonrası) veya başka motorun/kullanıcının oluşturduğu klasör **hiçbir zaman** "oluşturuldu" sayılmaz.
- **WP6:** Aynı kimlik, bir mantıksal işlemin tüm taşıma yeniden denemelerinde ve taşımanın açtığı yeni resumable oturumda korunur. Kullanıcının "başarısızları yeniden dene"si veya yeni iş yeni bir mantıksal işlemdir (yeni kimlik); orada koruma mevcut "hedefte var mı?" kontrolüdür.
- **WP6:** Normal klasör aramasında (doğrulama yolu dışında) önceden var olan aynı adlı çift klasörlerde bugünkü gibi ilki kullanılır, ancak artık bir kez uyarı loglanır ve "Mükerrer klasörleri birleştir" aracı önerilir. `ErrAmbiguous` yalnızca belirsiz sonuç sonrası doğrulamada (birden fazla eşleşme) döner.
- **WP6:** Kimliksiz POST katı kuralı tüm POST'lara uygulanır; şu uçlar idempotent sayılır ve eskisi gibi yeniden denenir: `/modify`, `/batchModify`, `/trash`, `/untrash`, `/batchDelete`, `/permissions`, `/watch`, `/stop`. Gmail etiket oluşturma `ErrOutcomeUnknown` alırsa etiketi bir kez listeleyip bulur.
- **WP6:** `400 fileIdNotUsable` sonrası hesabın kimlik havuzu boşaltılır ve **10 dk** kullanılmaz; başarısız havuz doldurma sonrası 30 sn bekleme. Kimlikli oluşturmada kota/hız dışı `403` (yetki/bilinmeyen; paylaşılan sürücü olasılığı) da bir kez kimliksiz yoldan denenir, havuz boşaltılmaz.
- **WP6:** NCommander `Upload` kaynak akışı geri sarılamadığından kimliksiz yedek yol yalnızca akış henüz okunmadıysa (resumable başlatma reddi) aynı işlemde denenir; aksi hâlde dosya bu sefer hata alır, sonraki deneme havuz kapalı olduğundan doğrudan kimliksiz yoldan gider. Yükleme sekmesi yerel dosyayı baştan okuyarak yedek yolu her zaman dener.
- **WP6:** Ortak klasör çözümleyicinin kayıtları: üst klasörün tam listesine sahip çağıran (NCommander yetkili indeks) için yalnızca o listeden **sonra** yazılmış kayıtlar geçerlidir; diğer çağıranlar için 10 dk. Yeniden adlandırma/taşıma/çöpe atma/silme (NCommander, Drive istemcisi, birleştirme aracı) ilgili kaydı düşürür.
- **WP6:** Kullanıcının "Yeni klasör" komutu (`CreateDriveFolder`) kimlikle oluşturur ama ad araması yapmaz (bilerek aynı adlı klasör açılabilir, eskisi gibi).

### 11.4 Açık kalanlar

- **Gerçek Drive'da doğrulanmayanlar:** günlük limit rakamı ve hata `reason` kodu, 24 saatlik bekleme, paylaşılan sürücü (kota davranışı; kimlikli oluşturma/kopyalama ve yedek yolun orada gerçekten devreye girmesi), ayar sabitlerinin ayarı (60 sn yeniden deneme bütçesi, 10 sn deneme isteği, 20 başarı, 30 sn artış yasağı; `api_max_retries` / `api_max_backoff_seconds` yalnızca otomatik testlerle sınandı).
- **WP6'da doğrulanmayanlar:** büyük (resumable, parçalı) yüklemede parça ortasında kayıp yanıt; kimliklerin saatler/günler sonra geçerliliği; iki ayrı uygulama örneğinin (iki süreç) aynı klasörü aynı anda oluşturması (süreçler arası ortak önbellek yok; yalnızca her işlemin kendi kimliği korur).
- Arayüz, sahibin kendi kullanımında gördükleri dışında gerçek pencerelerde sistematik olarak denenmedi.
- Çeviriler ana dili konuşanlarca gözden geçirilmedi.
- §5.4 elle doğrulama listesi: 1, 2, 3, 5, 6 ve 7. maddeler bekliyor; 4. madde (yükleme sekmesi + NCommander aynı hedefe aynı anda → çift klasör yok) gerçek Drive'da uygulamanın kod yollarıyla doğrulandı (§11.6, 3. kontrol; arayüzden değil).
- Yükleme sekmesi duraklatmada boş klasör bırakabilir.
- `queue.db.v0-*.bak` yedekleri hiçbir zaman silinmez.
- Bazı testler gerçek saate bağlıdır.

### 11.5 WP6 uygulama notları (11 Kasım 2026)

- **Kimlik havuzu** (`pkg/gdrive/idempotent.go`, `IDPool`): hesap başına (hesabın `AccountThrottle`'ına, yoksa servise bağlı), tembel doldurma (`files.generateIds`, 100'lük), eşzamanlı güvenli, bir kimlik bir kez verilir.
- **Taşıma kuralı** (`backoff.go`): kimlik taşıyan POST (bağlam işareti `WithPresetFileID` veya JSON gövdede `id`) idempotenttir, eskisi gibi yeniden denenir. Kimliksiz, idempotent olmayan POST yalnızca kesin işlenmediğinde (429, 403 hız sınırı, istek yazılmadan oluşan bağlantı hatası — `httptrace.WroteRequest`) yeniden denenir; 5xx / yazıldıktan sonra kopan bağlantıda `ErrOutcomeUnknown` döner (sınıf: Transient/Network, kesici ve motor davranışı değişmez).
- **Mantıksal oluşturma** (`CreateIdempotent`): havuz kimliğiyle gönder → `409 fileIdInUse`'ta `files.get` ile ad/üst/tür/(boyut, md5) karşılaştırıp yalnızca eşleşirse benimse, aksi hâlde `ErrPresetIDConflict` → `400 fileIdNotUsable`'da havuzu boşalt ve bir kez kimliksiz yol: `ErrOutcomeUnknown`'da `files.list` (üst+ad, çöpte değil; dosyada boyut/md5 süzgeci), 1 eşleşme → benimse, 0 → ~1 sn sonra tekrar sorgu, yine 0 → bir kez oluştur, >1 → `ErrAmbiguousTarget` + Türkçe birleştirme önerisi.
- **Ortak çözümleyici** (`pkg/gdrive/folder_resolver.go`, `FolderResolver`): hesap başına önbellek + tekil uçuş; yükleme sekmesi (`getOrCreateDriveFolderID`) ve NCommander (`ensureDirectory` → `ensureDirViaResolver`) kullanır. Yalnızca kendi `Create`'i klasörü üreten çağıran "oluşturuldu" bildirir (WP7 izleme).
- **Dönüştürülen çağrı yerleri:** NCommander klasör (`ensureDirectory`), dosya (`Upload`), sunucu kopyası (`ServerSideCopy`, `CrossAccountServerSideCopy` — hedef hesabın havuzu), yükleme sekmesi klasör ve dosya, kullanıcı "Yeni klasör" (`CreateDriveFolder`), Gmail ek kaydedici (2 klasör + dosya). Kimliksiz kalanlar: ayar kapalıyken eski yollar (`getOrCreateSubfolder`, eski `ensureDirectory` dalı), içerik güncelleme (`Files.Update`+medya, PATCH), `Permissions.Create`, Gmail `Labels.Create` (Drive kimliği yok), `scripts/spikes`.
- **Ayar:** `strict_idempotent_create` (config.json, işaretçi; yok/null = açık; `KeepBackendOnlySettings` ile korunur). Kapalı = WP6 öncesi davranış (testle sabit: `TestChar_BackoffRetriesPOSTOnServerError`, `TestChar_UploadAndNCCreateDuplicateFolders`, `TestWP6_SettingOff_OldBehaviour`).
- **Mock:** `files.generateIds`, kimlikli create/copy/çok parçalı/resumable, `409 fileIdInUse`, `400 fileIdNotUsable` (`SetPresetIDsUnusable`), kimlik sonlandırmada bağlanır (S6.1b).
- **Bağımsız inceleme düzeltmeleri (11 Kasım 2026):**
  - *H1 — doğrulanamayan oluşturmadan sonra yeni kimlikle çift:* hesap başına "belirsiz sonuç" kaydı (`IDPool.pending`, anahtar: tür+üst+ad, 2 sa). Kimlikli oluşturma belirsiz biterse (yeniden denemeler ve `get` başarısız, ya da bağlam iptali) aynı mantıksal hedefin sonraki oluşturması **aynı kimliği** yeniden kullanır (→ 409 → doğrulayıp benimser); kimliksiz oluşturma belirsiz biterse sonraki deneme (yetkili indeks olsa bile) önce ad ile arar. Klasör, NCommander dosya yüklemesi ve yükleme sekmesi aynı yoldan geçer. Yeniden kullanılan kimlik başka içerik taşıyorsa (eski içerikli yükleme) veya artık kabul edilmiyorsa yeni kimliğe geçilir.
  - *H2 — liste sürerken başka motorun oluşturduğu klasör:* yetkili indeksin "tamlık zamanı" artık listenin **ilk sayfası istenmeden önce** (yeni klasörde `Create`'ten önce) alınır.
  - *M1:* Ortak çözümleyici bir klasörü hangi motora verdiğini kaydeder; NCommander yetim temizliği başka motora (ör. yükleme sekmesine) verilmiş klasörü çöpe atmaz. Yeniden adlandırma/taşıma/çöpe atma/silmede çözümleyici kaydı işlemden önce **ve sonra** düşürülür.
  - *M2:* Ad ile doğrulamada dosya yalnızca MD5'i bilinen ve eşit ise benimsenir (yükleme sekmesi yerel MD5'i yalnızca gerektiğinde hesaplar); MD5 bilinmiyorsa (ör. Google Dokümanı kopyası) benimsenmez, işlem `ErrOutcomeUnknown` ile hata verir ve yeniden gönderilmez.
  - *L1–L5:* İptal edilen liderin yerine geçen bekleyen arama yapar; kimlik havuzu doldurulurken bekleyenler kendi bağlamlarına uyar (kilit ağ çağrısında tutulmaz); NCommander'ın çözümleyiciye bildirdiği kayıt indeksin liste zamanıyla damgalanır; `ForgetID` ters indeksle çalışır; `RunQuota` hesap anahtarı çözümünü (App kilitleri) ve sayaç deposu G/Ç'sini kendi kilidi dışında yapar, kontrol+rezervasyon ve sayma+serbest bırakma yine atomiktir.
  - *Bilinen, değiştirilmeyen (L5 notu):* günlük pencere boşken (kullanılan = 0) ilk dosya her zaman kabul edilir (limitten büyük tek dosya hiç çalışamaz olmasın diye); uçuştaki baytlar **iş başına** tutulur, aynı hesaba aynı anda yazan iki ayrı iş/motor birbirinin uçuştaki dosyalarını görmez (yumuşak limit bu durumda en fazla eşzamanlı dosya sayısı kadar aşılabilir). L6 ve L7 inceleme maddeleri için kod değişikliği gerekmedi (inceleme kararı).
  - *Bilinen, değiştirilmeyen (L6, L7 — inceleme kararı):* (L6) NCommander'da devam ettirilebilir yüklemenin *başlatma* isteği 409 alırsa sahiplenilen dosya "bu işin oluşturduğu" sayılır ve bütünlük denetimi onu silebilir; bu yalnızca havuz kimliği çakışmasında olur, pratikte beklenmez. (L7) Havuz ve çözümleyici token dosyasına göre anahtarlanır; aynı token dosyası başka bir Google hesabıyla yeniden yetkilendirilirse eski hesabın kimlikleri ve klasör önbelleği taşınabilir; sonuç veri kaybı değil 404 veya kimliksiz yola düşmedir.
- **Ek düzeltme (WP4):** `RunQuota.Before` kontrol ile uçuştaki rezervasyonu tek adımda yapmıyordu; eşzamanlı işçiler günlük yumuşak limiti birlikte aşabiliyordu (`TestEngine_DailySoftLimit_PausesBeforeExceeding` ara sıra "uploads = 11"). Kontrol+rezervasyon ve sayma+serbest bırakma artık aynı kilit altında; `TestRunQuota_ConcurrentBefore_NeverPassesSoftLimit` düzeltme öncesi kırmızıydı (11 kabul, beklenen 9).

### 11.6 Gerçek Drive son kontrol (WP6, 11 Kasım 2026, `a12f58d`)

Aynı test hesabı, §5.4-A kuralları. Ham API çağrısı değil, **uygulamanın kendi kod yolları** kullanıldı: NCommander `GDriveFileSource` (`EnsureDirectory`, `Upload`, `ServerSideCopy`) ve yükleme sekmesi `UploadEngine.EnsureDriveFolder`. Servis `auth.go` ile aynı katmanlarla kuruldu (oauth2 → `BackoffTransport` + hesap kısıtlayıcısı, `BindServiceThrottle` → hesap başına tek kimlik havuzu ve klasör çözümleyici); token yalnızca bellekte. `BackoffTransport`'un altına sayan ve tek seferlik hata enjekte eden bir `RoundTripper` kondu: "kayıp yanıt" denemesinde gerçek POST Drive'a ulaşır ve işlenir, yanıt atılır ve uygulamaya bağlantı hatası (`connection reset`) döner. Betik: `scripts/spikes/wp6_s61/final.go` (`GDT_SPIKE_MODE=final`, `spike` etiketi). Klasör: spike kökü altında `wp6-final-20261111T134805Z` (`<spike-folder-id>`). Toplam 57 istek, ~50 sn (~1,1 istek/sn; 429/403 yok); 17 nesne (klasör dahil); hiçbir şey silinmedi. `strict_idempotent_create` açık (4. madde hariç).

| # | Kontrol | Beklenen | Gözlenen | Sonuç |
|---|---|---|---|---|
| 1 | NCommander: iç içe 2 klasör + 3 küçük dosya + 1 sunucu kopyası | Her öğe 1 kez; `generateIds` çağrılır; tüm create/copy gövdelerinde `id` | n1=1, n2=1, dosya=3, kopya=1; `generateIds` 1 kez (100'lük havuz); 6/6 create/copy POST'u kimlikli, hepsi 200; 8 istek | ✅ |
| 2a | Klasör oluşturmada kayıp yanıt | Aynı kimlikle yeniden deneme → 409 → benimse; 1 klasör, hata yok | `create 200 (yanıt atıldı)` → ~1 sn sonra aynı kimlikle `409` → `get 200` → benimsendi; **1** klasör | ✅ |
| 2b | Dosya yüklemede (çok parçalı, tek istek) kayıp yanıt | Aynı | `upload 200 (atıldı)` → `409` → `get 200`; **1** dosya; çok parçalı gövde yeniden denemede doğru gönderildi | ✅ |
| 2c | Sunucu kopyasında kayıp yanıt | Aynı | `copy 200 (atıldı)` → `409` → `get 200`; **1** kopya | ✅ |
| 3 | Yükleme sekmesi (4 goroutine) + NCommander (4 goroutine) aynı anda `cross/a/b` | Her seviyede tek klasör; 8 çağıranın hepsi aynı kimlik | cross=1, a=1, b=1; 8/8 aynı kimlik; yalnızca 3 create POST'u (kimlikli) | ✅ |
| 4 | Kontrol: ayar **kapalı**, klasör oluşturmada kayıp yanıt | Eski davranış: kimliksiz POST yeniden gönderilir → 2 klasör | `create 200 (atıldı)` → `create 200` (kimliksiz); **2** klasör | ✅ (test yolu gerçekten sınıyor) |

**Not:** Testteki istek hızlandırıcı (700 ms aralık) 3. maddede istekleri ağda sıraya koyar; goroutine'ler mantıksal olarak aynı anda yarışır, tekilleştirmeyi ortak çözümleyici yapar. Doğrulanmayanlar: büyük (resumable, parçalı) yüklemede parça ortasında kayıp yanıt; paylaşılan sürücü; uygulamanın arayüzden tam iş akışı (GUI çalıştırılmadı).

---

## Ek A — Referans konumlar (v2.5.3, `6e0f38b`)

| Konu | Konum |
|---|---|
| 403 hız sınırı gövde kontrolü | `pkg/gdrive/backoff.go:179` |
| `Retry-After` okuma | `pkg/gdrive/backoff.go:173` |
| Yeniden deneme sabitleri | `pkg/gdrive/backoff.go:40` |
| Hata sınıflandırıcı (bugünkü) | `pkg/ncommander/circuit_breaker.go:396` |
| Kesici hata girişi | `pkg/ncommander/circuit_breaker.go:217` |
| İşçi döngüsünde kesici | `pkg/ncommander/operations.go:1302` |
| İşçi sayısı sınırı | `pkg/ncommander/operations.go:848` |
| Hedef klasör (görev başına) | `pkg/ncommander/operations.go:2034` |
| Akışlı tarama | `pkg/ncommander/operations.go:1442` |
| Drive `EnsureDirectory` | `pkg/ncommander/gdrive_source.go:1216` |
| Drive indeks TTL | `pkg/ncommander/gdrive_source.go:245` |
| Yığın bütçesi çağrısı | `pkg/ncommander/gdrive_source.go:1093` |
| FTP klasör oluşturma | `pkg/ncommander/ftp_source.go:453` |
| SFTP klasör oluşturma | `pkg/ncommander/sftp_source.go:448` |
| Yükleme klasör önbelleği / oluşturma | `pkg/gdrive/upload.go:34`, `:1030` |
| İşçi limitleri | `pkg/config/config.go:165`, `pkg/gdrive/upload.go:236,360` |
| Bağlantı havuzu | `pkg/gdrive/auth.go:252` |
| BackoffTransport kurulumu | `pkg/gdrive/auth.go:292` |
| Kuyruk şeması / `GetUnfinishedJobs` | `pkg/ncommander/queue_db.go:180`, `:323` |
| Arayüz kesici olayı | `frontend/src/modules/tabNCommander.js:5566` |
| İşçi kaydırıcısı | `frontend/index.html:831-834` |
| Kaos motoru | `test/simulation/chaos_engine.go:65` |
| Kota sorgusu (mevcut) | `app.go:2223` |
| Kopyalama başlatma | `app.go:2240` |
