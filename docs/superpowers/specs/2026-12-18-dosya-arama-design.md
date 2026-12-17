# NCommander Özyinelemeli Dosya Arama — Tasarım

- **Tarih:** 2026-12-18
- **Dal:** `gdrive-saas` (taban: v3.8.2, `05da2c7`)
- **Durum:** Taslak, kullanıcı onayı bekliyor
- **Seçilen yaklaşım:** A — ayrı arama penceresi, sonuçlar arka uçta (`SearchSet`); ileride "Panele aktar" (C) eklenebilecek şekilde
- **İkinci görüş:** Antigravity / Gemini 4 Hydrogen (High), konuşma `5b019d1f-77f1-4c69-86f3-96fe47d28528`

---

## 1. Amaç ve neden

Kullanıcı NCommander'da bir klasörden başlayıp **en alt klasöre kadar** dosya aramak, sonuçları **tam yolu ile** bir listede görmek ve bu listeye doğrudan **kopyala / taşı / sil** uygulamak istiyor. Tipik kullanım: dağınık arşivlerdeki medya/video dosyalarını bulmak, kopyalarını (birebir aynı dosyaları) ayıklamak, toplu taşımak.

Bugün NC'de yalnızca açık klasör içinde hızlı arama (`filterUtils.js` `matchWildcard`) var; alt klasörlerde arama, sonuç listesi ve listeye işlem yok.

## 2. Hedefler

1. **Özyinelemeli arama:** Aktif panelin açık klasöründen başlar, tüm alt klasörlere iner. Kaynak, panelin kaynağıdır: Yerel/USB, Google Drive (ve `gdrive_link`), FTP, SFTP, NCShare — **hepsi ilk sürümde**.
2. **Filtre dili:**
   - `*` ve `%` = herhangi bir karakter dizisi (boş dahil), `?` = tek karakter.
   - Joker yoksa ad içinde geçer (bugünkü `matchWildcard` davranışı: `rapor` → adında "rapor" geçen).
   - Virgülle çoklu filtre: `*.jpg, *.png`.
   - `!` ile dışlama: `medya, !*.tmp`.
   - Kural: **(dahil filtrelerinden en az biri eşleşir — dahil filtresi yoksa hepsi eşleşmiş sayılır) VE (dışlama filtrelerinin hiçbiri eşleşmez)**.
   - Büyük/küçük harf ve Türkçe karakter duyarsız (`toLocaleLowerCase('tr')` ile aynı kural, Go tarafında da).
   - Joker içermeyen ama noktasız terimin uzantısız ada da uygulanması gibi mevcut `matchWildcard` incelikleri korunur.
3. **Rumuzlar (kayıtlı filtre grupları):** Ad → filtre listesi. Örn. `medya` = `*.jpg, *.jpeg, *.png, *.gif, *.heic, *.webp`; `video` = `*.avi, *.mp4, *.mkv, *.mov, *.wmv`. Filtre kutusunda rumuz adları filtrelerle karışık ve virgülle yazılır: `medya, video, *.pdf`. Rumuz içinde rumuz yazılabilir (döngü korumalı). Rumuzlar ayarlarda saklanır, arama penceresinden eklenir/düzenlenir/silinir. Hazır gelen `medya`, `video` (ve öneri: `belge`, `arşiv`, `ses`) silinebilir.
   - Bir terim hem rumuz adıyla hem ad içi aramayla eşleşebiliyorsa **rumuz önceliklidir**; rumuz yerine düz metin aramak için tırnak: `"medya"`.
4. **Sonuç tablosu:** Kolonlar **Ad, Tam Yol, Boyut, Tarih, Tür (uzantı), Aynı mı?**. Her kolon başlığı tıklanınca artan/azalan sıralar; başlığın altında kolon filtresi kutusu vardır (Ad/Tam Yol/Tür: metin + joker; Boyut: `>10MB`, `<1KB`, `1MB-5MB`; Tarih: `2023`, `>2023-05-01`, `2023-01..2023-06`; Aynı mı?: aynı / farklı / kontrol edilmedi / kontrol edilemez). Filtre ve sıralama birlikte çalışır.
5. **Listede işlem:** Seçili sonuçlara (veya filtrelenmiş tüm görünüme) kopyala (F5), taşı (F6), sil (F8). Hedef: karşı panelin açık klasörü (kaynak türü fark etmez; mevcut NC aktarım matrisi). Onay penceresinde:
   - **Klasör yapısını koru (varsayılan):** hedefte arama kökü altındaki göreli yol yeniden kurulur (`Tatil/2023/a.jpg` → `<hedef>/Tatil/2023/a.jpg`).
   - **Tek klasöre düzleştir (seçenek):** hepsi hedef klasöre; çakışmada `a (2).jpg`, `a (3).jpg`… Çakışma kontrolü hem hedefteki mevcut adlara hem de **aynı iş içinde önceden üretilen adlara** bakar; numara uzantıdan önce gelir (`arsiv (2).tar.gz`, `README (2)`, `.gitignore (2)`).
   - Hedefte zaten olan dosya için mevcut NC çakışma seçenekleri (atla / akıllı atla / üzerine yaz / ikisini de tut) aynen kullanılır.
   - Silme: mevcut NC silme kuralları (yerel çöp kutusu / kalıcı silme seçeneği, Drive çöp kutusu).
   - İşlemler NC'nin kalıcı kuyruğunda arka planda yürür ("başlat ve unut"). Tamamlanan taşıma/silme sonrası listede ilgili satırlar "taşındı/silindi" olarak işaretlenir ya da kaldırılır.
6. **"Aynı mı?" kontrolü (tek tık):** Pencerede "🟰 Aynıları bul" düğmesi.
   - 1. aşama: **Ad + boyut** aynı olanlar aday grup olur (tek kalanlar "farklı/benzersiz", I/O yok). Ad karşılaştırması aramadaki gibi büyük/küçük harf duyarsız.
   - 2. aşama: Adaylar için **MD5**. Drive MD5'i hazır verir (ek maliyet yok). Yerelde dosya okunarak hesaplanır. SFTP/FTP/NCShare'de dosyanın indirilmesi gerekir: başlamadan önce "X dosya, toplam Y GB okunacak/indirilecek" onayı sorulur.
   - Sonuç: Aynı mı? kolonunda grup rozeti (`🟰 Grup 3 · 4 dosya`); aynı ad+boyut ama farklı MD5 → "≠ içerik farklı". Gruba tıklanınca tablo o grubu filtreler.
   - Kolay temizlik: "Her gruptan biri hariç seç" (en eski / en yeni / en kısa yol tutulur seçenekleriyle) → ardından normal sil/taşı.
   - Google Dokümanlar (MD5/boyut yok) ve okunamayan dosyalar "kontrol edilemez" olarak ayrılır.
   - Hash kontrolü iptal edilebilir, ilerleme gösterir.
7. **Canlı ilerleme ve iptal:** Arama arka planda yürür; bulunan dosya ve taranan klasör sayısı akar; "Durdur" o ana kadar bulunanları listede bırakır. Okunamayan klasörler aramayı durdurmaz, ayrı bir "okunamadı (N)" bölümünde listelenir.
8. **Konuma git:** Sonuç satırına çift tık (veya Enter) → aktif panel o dosyanın klasörüne gider, dosya seçili gelir, pencere küçülür/kapanır.
9. **Çoklu dil:** Tüm yeni metinler ve loglar 9 dilde (`lang/lang_*.json`, `scripts/sync_langs.mjs`), Türkçe varsayılan metinle `t()/tf()`, arka uçta `i18n.Tf`.

### 2.1 Filtre grameri *(Claude'un kararı — builder check S4)*

- Sorgu virgülle terimlere bölünür; **tırnak içindeki virgül bölmez** (`"rapor, 2023"` tek terim). Terim başı/sonu boşlukları atılır, boş terimler yok sayılır.
- Terim başındaki `!` dışlamadır; tırnakla birleşir: `!"medya"`, `!*.tmp`.
- Tırnaklı terim **düz metindir**: joker (`* ? %`) yorumlanmaz, rumuz olarak çözülmez, ad içinde geçer ("içerir") olarak eşleşir. Tırnak içinde `"` yazmak için `""`.
- Tırnaksız terim: rumuz adıyla birebir (büyük/küçük harf duyarsız) eşleşiyorsa rumuz genişletilir; değilse joker varsa joker deseni (tam ad, noktasızsa uzantısız ada da), joker yoksa "içerir".
- Rumuzun içindeki terimler aynı gramerle çözülür; rumuzu `!` ile çağırmak (`!video`) içindeki tüm desenleri dışlamaya çevirir.

## 3. Hedef olmayanlar

- Dosya **içeriğinde** metin arama (grep).
- Adı farklı ama içeriği aynı dosyaları bulma (ileride; bu sürümde yalnızca ad+boyut adayları hash'lenir).
- Sunucu taraflı hash (FTP XMD5, SFTP `check-file`), kısmi hash / xxHash / BLAKE3 (Drive yalnızca tam MD5 verdiği için ortak paydada işe yaramaz; yerel-yerel hızlandırma olarak ileride).
- Sonuçları NC paneline sanal klasör olarak aktarma ("Panele aktar", yaklaşım C) — bu sürümde yok, ama mimari buna açık (§7.4).
- Birden fazla aramanın aynı anda çalışması (tek etkin arama; yenisi eskisini iptal eder — Claude'un kararı).
- Kayıtlı aramalar / arama geçmişi (rumuz dışında) — ileride.
- Zamanlanmış/otomatik arama.

## 4. Anti-hedefler (çalışsa bile başarısızlık)

- Kullanıcının seçmediği bir dosyanın kopyalanması, taşınması veya silinmesi.
- Drive'da aynı adlı iki dosyadan yanlış olana işlem yapılması (işlemler Drive'da **dosya kimliğiyle** yapılır).
- Kısayol veya sembolik bağlantı döngüsünde aramanın sonsuza dek sürmesi ya da aynı dosyanın onlarca kez listelenmesi.
- Düzleştirmede bir dosyanın başka bir dosyanın üzerine sessizce yazması.
- İçeriği farklı iki dosyanın "aynı" gösterilmesi (MD5 doğrulanmadan "aynı" denmez; ad+boyut eşleşmesi yalnızca "aday"dır).
- Büyük sonuç kümelerinde (100k+) arayüzün donması.
- Arama sürerken seçimlerin satır kaymasıyla başka dosyalara geçmesi.
- FTP/SFTP/NCShare'de kullanıcı onayı olmadan gigabaytlarca indirme yapılması.

## 5. Kısıtlar

- Wails v2 (Go arka uç + düz JS/Vite ön yüz). Paketler: `pkg/ncommander` (kaynaklar, işlemler, kuyruk), `pkg/config`.
- `FileSource` (`pkg/ncommander/source.go`) yalnızca tek klasör listeler; özyineleme `TreeScanner` ile yapılır (`diff_scan.go`, kaynak türüne göre eşzamanlılık `diffScanConcurrency` ve klasör zaman aşımı `diffDirTimeout`; sembolik bağlantılar ve sanal girdiler zaten atlanıyor).
- Kopyala/taşı/sil NC kuyruğundan (`queue_db.go`, SQLite, kalıcı, tek aktif iş). `QueueItemDetail` zaten `RelTarget` (yapıyı koruma) ve `TargetName` (düzleştirmede yeni ad) alanlarını taşıyor; silme de kuyrukta (`delete_job.go`). Fark listesi işleri (`diff_jobs.go` `StartDiffJob`, `diffJobDetail`, `diffNewItemRelTarget`) aynı yolu kullanıyor — model alınacak.
- Fark listesindeki "işlemden hemen önce öğeyi yeniden oku, snapshot ile karşılaştır" güvencesi (`ItemSnapshot`, `diff_verify.go`) arama işlerinde de uygulanır.
- MD5 altyapısı: `move_verify.go` `contentHasher`, Drive `Md5Checksum` alanı (`FileEntry`).
- `tabNCommander.js` 8.500+ satır; bu özellik onu en az düzeyde değiştirir (kısayol + "konuma git" + onay penceresi çağrısı). Yeni kod ayrı modüllerde.
- Proje kuralları (AGENTS.md): plan onayı olmadan kod yok; derlemeden önce sürüm numarası kullanıcıya sorulur; derleme sonrası Drive senkronu.

## 6. Yaklaşımlar

| | Yaklaşım | Artı | Eksi |
|---|---|---|---|
| **A (seçildi)** | Ayrı tam ekran arama penceresi; sonuçlar arka uçta `SearchSet`; filtre/sıralama arka uçta, ön yüze sayfa sayfa; işlemler NC kuyruğundan (diff_jobs modeli) | Tüm hedefleri karşılar; panel koduna minimum dokunur; büyük listelerde ölçeklenir; diff altyapısını yeniden kullanır | Panelin bazı özellikleri (önizleme, yeniden adlandırma) pencerede yok; "konuma git" ile panele geçilir |
| B | Sonuçları NC paneline sanal klasör olarak aktarmak (Total Commander "feed to listbox") | F5/F6/F8 ve tüm panel davranışı hazır | Panel tek-klasör varsayımına dayanıyor (8.500 satır); kuyruk hedefi düzleştiriyor; kolon filtresi yok; yüksek regresyon riski |
| C | A + sonradan "Panele aktar" | En geniş kullanım | Ek kısmı B kadar riskli; ihtiyaç doğarsa ayrı iş |

Kullanıcı A'yı "C'ye açık" olarak seçti. Gemini 4 Hydrogen da aynı öneriyi verdi.

## 7. Tasarım

### 7.1 Kullanıcı akışı

1. NC'de aktif panelde bir klasördeyken **Alt+F7** (veya araç çubuğunda 🔍 düğmesi, panel sağ tık "Burada ara…").
2. Arama penceresi açılır:

```
┌ 🔍 Dosya Ara ─────────────────────────────────────────────── [_][×] ┐
│ Nerede: [Drive] /Arşiv/Fotoğraflar          ☐ Klasörleri de listele  │
│ Ne:     [medya, video, !*.tmp           ] [Rumuzlar ▾]  [Ara] [Durdur]│
│ ⏳ 12.430 klasör tarandı · 8.211 dosya bulundu · 3 klasör okunamadı   │
├──────────────────────────────────────────────────────────────────────┤
│ ☐ Ad ▲      │ Tam Yol              │ Boyut  │ Tarih      │ Tür │ Aynı │
│  [*.jpg   ] │ [tatil            ]  │ [>1MB] │ [2023    ] │ [ ] │ [▾ ] │
│ ☑ a.jpg     │ /Tatil/2023/a.jpg    │ 2.1 MB │ 12.05.2023 │ jpg │ 🟰 3 │
│ ☐ a.jpg     │ /Yedek/Tatil/a.jpg   │ 2.1 MB │ 12.05.2023 │ jpg │ 🟰 3 │
│ ☐ b.png     │ /Is/Sunum/b.png      │ 340 KB │ 01.02.2024 │ png │ —    │
├──────────────────────────────────────────────────────────────────────┤
│ 2 seçili (4.2 MB) / 8.211 görünür  [🟰 Aynıları bul] [Gruptan biri hariç seç]│
│ [F5 Kopyala] [F6 Taşı] [F8 Sil]  → Hedef: [Yerel] /home/ufuk/Toplanan │
└──────────────────────────────────────────────────────────────────────┘
```

3. Sonuçlar akarak gelir; kullanıcı bu sırada sıralayabilir/filtreleyebilir/seçebilir.
4. F5/F6/F8 → onay penceresi (özet: X dosya, Y bayt, hedef, yapıyı koru/düzleştir, çakışma seçeneği, ilk 500 öğe listesi) → kuyruk işi.
5. Arama veya hash sürerken pencere kapatılırsa iş **arka planda sürer** (başlat ve unut); NC araç çubuğunda küçük bir `🔍 Arama sürüyor… (N bulundu)` rozeti çıkar, tıklayınca pencere açılır ve durum arka uçtan yeniden okunur; bitince rozet "🔍 N sonuç" olur. Durdurmak için penceredeki "Durdur". Olay abonelikleri pencere modülünden değil, modül yüklenişinde bir kez kurulur (`diffList.js` deseni). *(Claude'un kararı — builder check S3)*
   Pencere kapatılsa da `SearchSet` arka uçta kalır; yeniden açıldığında son sonuçlar görünür (yeni arama başlatana veya uygulama kapanana kadar). Uygulama yeniden başlatıldığında saklanmaz.

### 7.2 Arka uç: arama motoru (`pkg/ncommander/search_*.go`)

- **`SearchRequest`**: `{source_kind, root_path, drive_folder_id?, query, include_dirs, follow_symlinks=false}`.
- **Filtre derleme (`search_filter.go`)**: sorgu → rumuz genişletme (döngü koruması, en fazla derinlik 8) → dahil/dışla desen listesi → derlenmiş eşleyiciler. Go'da `matchWildcard` ile **birebir aynı** kural; ortak test vektörleri (JSON) hem Go hem JS testlerinde kullanılır (`filterUtils.js` de `%` ve `!` desteği kazanır, ön yüzde canlı önizleme ve kolon filtresi için).
- **Tarama (`search_scan.go`)**: `TreeScanner` deseniyle (kaynağa göre eşzamanlılık ve klasör zaman aşımı; `diff_scan.go`'daki yardımcılar paylaşılır). Her bulunan girdi filtreden geçer; eşleşen `SearchItem` `SearchSet`'e eklenir. Okunamayan klasörler `failed_dirs` listesine. `context` ile iptal.
  - Sembolik bağlantılar varsayılan olarak izlenmez (mevcut davranış). Drive kısayolları izlenmez; listede kısayol olarak gösterilir ama işlem/hash dışı (`kontrol edilemez`). Ziyaret edilen klasör kimliği seti ile döngü koruması (Drive'da bir klasörün birden fazla ebeveyni olabilir).
- **Drive hızlı yolu (`search_scan_gdrive.go`)**: (1) Kökten yalnızca klasörleri listeleyerek `folderID → tamYol` haritası çıkar (sayfa 1000, sınırlı eşzamanlılık); (2) dosyaları toplu çek: alt klasör sayısı azsa `('id1' in parents or …)` parçalı sorgular, çoksa tüm Drive'dan (`trashed=false`, uygunsa `name contains` / uzantı ön filtresiyle) çekip `parents ∈ harita` ile süz; (3) kesin filtre Go tarafında. `fields` yalnızca `id,name,parents,size,modifiedTime,md5Checksum,mimeType,shortcutDetails`. Hangi yolun seçileceği (eşik) ve paylaşılan sürücü/“Benimle paylaşılanlar” davranışı uygulayıcıya bırakılır; doğruluk `TreeScanner` ile aynı sonucu vermelidir (test). Hızlı yol başarısız olursa klasör klasör taramaya düşer.
- **Olaylar**: `nc:search_progress` (taranan klasör, bulunan, okunamayan, durum) en fazla ~4/sn; `nc:search_changed` (yeni sonuçlar / bitti / iptal / temizlendi).

### 7.3 Arka uç: `SearchSet` ve sorgulama (`search_store.go`)

- Tek etkin `SearchSet` (yeni arama eskisini iptal eder ve değiştirir): `id`, `created_at`, `root {source_kind, root_path, root_display, drive_folder_id}`, `query`, `items[]`, `failed_dirs[]`, `state` (running/done/cancelled/error), sayaçlar.
- **`SearchItem`**: `id` (kararlı, artan tamsayı), `name`, `full_path`, `rel_path` (arama köküne göre), `is_dir`, `size`, `mtime`, `ext`, `drive_id`, `mime_type`, `md5`, `hash_state` (none/candidate/same/different/unhashable/error), `group_id`, `op_state` (—/kuyrukta/kopyalandı/taşındı/silindi/hata).
- **`NCSearchQueryPage(view)`**: `view = {sort_col, sort_dir, col_filters{…}, group_id?, offset, limit}` → `{rows[], total_visible, total_all, visible_bytes}`. Filtre/sıralama arka uçta; ön yüz yalnızca görünen sayfayı ister (sanal kaydırma, ~100–200 satırlık pencere).
- **Seçim**: kimlik bazlı. Ön yüz seçimi `Set<id>` olarak tutar; "tümünü seç" = "geçerli görünümün tümü" (arka uca `view` gönderilir, arka uç kimlikleri çözer). Arama sürerken yeni gelen satırlar seçimi bozmaz.
- Bellek: 200k öğe hedefi; öğe başına küçük yapı. Üst sınır (ör. 1.000.000) aşılırsa arama durur ve kullanıcı uyarılır.

### 7.4 "Panele aktar"a açıklık (C)

`SearchSet` kimlikli ve sayfalanabilir olduğu için ileride NC paneli bir "sanal arama klasörü" görünümüyle aynı `NCSearchQueryPage`'i kullanabilir. Bu sürümde yalnızca API bu kullanım düşünülerek tasarlanır; panel tarafı yapılmaz.

### 7.5 İşlemler (`search_jobs.go`)

- **`NCSearchPreviewJob(req)` / `NCSearchStartJob(req)`**: `req = {search_id, op: copy|move|delete, ids[] | view, layout: keep_tree|flatten, conflict, target {kind, path, drive_folder_id}, worker_count, max_speed_mbps, permanent_delete}`.
- `diff_jobs.go` modeli: öğe başına `QueueItemDetail{Path, Name, IsDir, RelTarget, Snapshot, TargetName, ExactName}`.
  - `keep_tree`: `RelTarget = dir(rel_path)`; hedefte ara klasörler oluşturulur.
  - `flatten`: `RelTarget = ""`, `TargetName` = çakışmasız ad (planlama anında hedef klasörün mevcut adları + iş içinde üretilen adlar; çalışma anında yine de çakışma olursa mevcut "ikisini de tut" kuralıyla yeni ad).
  - Drive kaynağında öğe `drive_id` ile çözülür (aynı adlı kardeşler).
  - Her öğenin arama anındaki görüntüsü `Snapshot` olarak konur; işlemden önce yeniden okunup karşılaştırılır (değiştiyse atlanır ve raporlanır — `diff_verify.go` kuralı).
- Klasör sonuçları (`include_dirs` açıksa) seçilirse klasör tüm içeriğiyle işlenir; onay penceresi bunu açıkça yazar ("Seçili 2 klasör tüm içeriğiyle kopyalanacak"). **Düzleştirme modunda da** seçili klasör hedefe tek bir alt klasör olarak (iç yapısı korunarak) aktarılır; düzleştirme yalnızca dosya sonuçlarına uygulanır, klasör adı çakışırsa klasöre de `(2)` eklenir. *(Claude'un kararı — builder check S1)* Bir klasör ve onun içindeki bir sonuç birlikte seçiliyse içteki tekrar işlenmez.
- Taşı/sil sonrası iş tamamlandıkça ilgili `SearchItem.op_state` güncellenir ve `nc:search_changed` yayınlanır. Taşıma sonrası boş kalan kaynak klasörler **silinmez** (yalnızca dosyalar taşındığı için; kullanıcı istemedi).

### 7.6 "Aynı mı?" (`search_hash.go`)

- **Kapsam** *(Claude'un kararı — builder check S2)*: seçili satır varsa yalnızca seçililer, yoksa geçerli görünüm (kolon filtreleri uygulanmış liste). Düğme arama sürerken pasiftir. Sonradan kolon filtresi değişse de bulunan `group_id`/`hash_state` korunur; yeni arama başlayınca sıfırlanır. Yeniden basıldığında daha önce hash'lenmiş öğeler tekrar okunmaz.
- `NCSearchFindDuplicates({search_id, ids[] | view})`: önce ad(normalize)+boyut gruplama; tek kalanlar `different`; boyutu 0 olanlar aynı ad ise doğrudan `same` (içerik yok), dizinler hariç.
- Maliyet önizlemesi: `NCSearchHashPreview` → `{to_read_local_bytes, to_download_bytes, files_by_kind}`; FTP/SFTP/NCShare varsa ön yüz onay sorar; yalnızca Yerel/Drive ise doğrudan başlar.
- Hash: Drive → `md5Checksum` (yoksa `unhashable`); Yerel → akışla MD5 (`contentHasher`), sınırlı eşzamanlılık (diskte 2, SSD ayrımı yok); uzak → `Download` ile akış halinde MD5, diske yazmadan; kaynak başına mevcut eşzamanlılık/kısıt kuralları ve hız sınırı.
- **Yerel MD5 önbelleği**: SQLite (mevcut `queue_db` dosyası veya yanında ayrı tablo/dosya — uygulayıcı seçer), anahtar `(normalize yol)`, değer `size, mtime_ns, md5, last_seen`; boyut+mtime eşleşirse yeniden okunmaz; 90 gün görülmeyen kayıtlar temizlenir.
- Gruplama: aynı ad+boyut+MD5 → `group_id`; aynı ad+boyut, farklı MD5 → `different` ("≠ içerik farklı").
- İlerleme olayı `nc:search_hash_progress`; iptal edilebilir.
- **"Gruptan biri hariç seç"**: grup başına tutulacak dosya kuralı — en eski tarih / en yeni tarih / en kısa tam yol (varsayılan: en kısa yol); kalanları seçer, işlem yapmaz.

### 7.7 Rumuzlar (`pkg/config`)

- `AppConfig`'e `search_aliases: [{name, patterns[]}]` (veya ayrı `search_aliases.json` — mevcut `favorites.go` deseni; uygulayıcı seçer). Ad: harf/rakam/`_`/`-`, büyük/küçük harf duyarsız, benzersiz.
- Varsayılanlar yalnızca alan hiç yoksa yazılır (kullanıcının sildiği varsayılan geri gelmez).
- Bağlamalar: `NCSearchAliasesGet/Save`. Ön yüz: "Rumuzlar ▾" menüsü (tıklayınca kutuya eklenir) + "Rumuzları düzenle…" küçük modalı.

### 7.8 Ön yüz (`frontend/src/modules/searchDialog.js`, `searchCore.js`)

- `searchCore.js`: saf yardımcılar (sorgu ayrıştırma önizlemesi, kolon filtresi sözdizimi ayrıştırma, düzleştirme ad üretimi önizlemesi, boyut/tarih biçimleri) — Node testli.
- `searchDialog.js`: pencere, sanal kaydırmalı tablo, kolon başlığı sıralama/filtre, seçim (`Set<id>`, Shift/Ctrl tıklama, Space, Ctrl+A = görünümün tümü), klavye (F5/F6/F8, Enter = konuma git, Esc = kapat), olay abonelikleri, onay pencereleri (`dialogs.js` `showAppConfirm` deseni).
- `tabNCommander.js` değişiklikleri: Alt+F7 kısayolu, araç çubuğu/sağ tık girişleri, `ncGoToPath(panel, kind, dirPath, selectName)` (yoksa eklenir), pencere açıkken NC kısayollarının engellenmesi (mevcut modal koruması, ~7313. satır).
- Tema: Modern + Retro (mevcut `style.css` değişkenleri).

### 7.9 Hata ve kenar durumlar

- Okunamayan klasör → `failed_dirs` (yol + kısa sebep), arama sürer.
- Kaynak bağlantısı arama ortasında koparsa: mevcut yeniden deneme/geri çekilme kuralları; tükenirse arama "hata" durumuyla biter, bulunanlar kalır.
- Arama sürerken F5/F6/F8: izinli; o anki seçim kullanılır, onay penceresi "arama sürüyor, yalnızca şu ana kadar bulunanlar" uyarısı verir.
- Arama kökü panelden silinir/taşınırsa: işlemlerdeki snapshot kontrolü korur.
- `%` dosya adlarında gerçek karakter olarak da geçebilir: `%` ve `*` eşdeğer olduğundan gerçek `%` aramak için tırnak içinde düz metin (`"100%"`) kullanılır (tırnak içi joker yorumlanmaz). Yardım ipucunda yazar.

## 8. Test

- Go: filtre derleyici (ortak JSON vektörleri), rumuz genişletme (döngü), tarama (sahte `FileSource` ile tüm kaynak davranışları: okunamayan klasör, symlink, Drive aynı ad/kısayol/çoklu ebeveyn), Drive hızlı yol = klasör klasör tarama eşitliği, `NCSearchQueryPage` filtre/sıralama/sayfalama, düzleştirme ad üretimi, iş planlama (`keep_tree`/`flatten`, klasör+içerik tekrarı), hash gruplama ve önbellek, iptal.
- JS (Node): `searchCore.js` ve `filterUtils.js` (ortak vektörler).
- Mevcut test altyapısı (`TEST_INFRA.md`) üzerinden uçtan uca: yerel ağaçta arama → düzleştirerek kopyala → hash bul → gruptan biri hariç sil.
- 9 dil anahtar simetrisi (`scripts/sync_langs.mjs`).

## 9. Uygulayıcıya bırakılanlar

- Drive hızlı yolunda sorgu stratejisi eşiği ve paylaşılan sürücü ayrıntıları (doğruluk testi şartıyla).
- Rumuzların `AppConfig` içinde mi ayrı dosyada mı tutulacağı.
- MD5 önbelleğinin SQLite yerleşimi.
- Sanal kaydırma sayfa boyutu, olay yayın sıklığı.
- Varsayılan rumuz içeriklerinin tam listesi (`belge`, `arşiv`, `ses` önerisi dahil).

## 10. Uygulama notu (süreç)

- Kodlamada Antigravity / Gemini 4 Hydrogen (medium/high) alt ajan olarak, uygun görülen sınırlı parçalarda kullanılacak (ör. `searchCore.js`, tablo arayüzü, 9 dil çevirileri, testler). Kuyruk/işlem yolu ve arama çekirdeği Claude tarafından yazılır ve tüm Antigravity çıktısı gözden geçirilir.
- Derleme öncesi sürüm numarası kullanıcıya sorulur (AGENTS.md).
