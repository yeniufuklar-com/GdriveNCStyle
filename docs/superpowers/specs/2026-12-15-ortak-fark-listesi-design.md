# Ortak Fark Listesi (Derin Karşılaştırma + Farklara Göre İşlem) — Tasarım

- **Tarih:** 2026-12-15
- **Dal:** `gdrive-saas` (taban: v3.7.1, `aff6fb3`)
- **Durum:** Taslak, kullanıcı onayı bekliyor
- **Seçilen yaklaşım:** A — tek motor, arka uçta fark listesi

---

## 1. Amaç ve neden

Kullanıcı iki klasörü (alt klasörleri ve içindeki dosyalarla birlikte) karşılaştırıp **yalnızca farklı olan** dosya ve klasörler üzerinde kopyalama, taşıma veya silme yapmak istiyor. Bugün:

- NCommander'da F9 alt klasörlerdeki farkları buluyor ama ayrıntılı listeyi atıyor; panelde sadece en üst seviyedeki öğeyi seçiyor (`frontend/src/modules/tabNCommander.js` `comparePanels`, `pkg/ncommander/compare.go` `FilterDifferingEntriesFromCompareItems`). Alt klasöre girince seçim de siliniyor (`loadPanel`).
- Bu seçimle F6 (taşı) / F8 (sil) yapılırsa **aynı olan dosyalar da** taşınıyor veya siliniyor, çünkü seçili klasörün tüm ağacı işleme giriyor. Kopyalamada "akıllı atla" varsayılanı bunu gizliyor; taşıma ve silmede gerçek veri riski var.
- Derin karşılaştırma sadece Yerel↔Drive ve Yerel↔Yerel'de var. FTP, SFTP, NCShare ve Drive↔Drive'da yalnızca açık klasör karşılaştırılıyor ve klasörler hep "aynı" sayılıyor.
- "Karşılaştır & Fark Analizi" sekmesi yalnızca Yerel(sol)↔Drive(sağ) çalışıyor; işlemleri Yükleme/İndirme sekmelerinin ayrı motorlarıyla yapıyor, NC kuyruğuna girmiyor; silme ve taşıma yok.
- Fark kuralı iki ayrı dosyada kopya halinde (`pkg/gdrive/compare.go`, `pkg/ncommander/compare.go`).

Hedeflenen sonuç: kullanıcı karşılaştırmayı hangi ekrandan başlatırsa başlatsın aynı algoritma çalışır, farklar dosya+klasör bazında bir listede tutulur, işlemler yalnızca bu listeye uygulanır ve kullanıcıya bunu açıkça söyleyen, rahatlatıcı bir onay mesajı gösterilir. Karşılaştırma sekmesinden başlatılan işler arka planda NC kuyruğunda sürer; kullanıcı NC'de çalışmaya devam eder ("başlat ve unut").

## 2. Hedefler

1. **Tek motor:** NC (F9) ve Karşılaştırma sekmesi aynı arka uç fonksiyonlarını çağırır; fark kuralı tek yerde tanımlıdır.
2. **Fark listesi (DiffSet):** Alt klasörler dahil tüm farklar dosya ve klasör bazında arka uçta bir kimlikle saklanır; işlemler boyunca yaşar.
3. **Yalnızca farklara işlem:** Kopyala / taşı / sil yalnızca listedeki (ve kullanıcının seçtiği kategorilerdeki) öğelere uygulanır; hedefte alt klasör yapısı korunur.
4. **Rahatlatıcı onay:** "Sadece farklı olan X dosya ve Y klasör silinecek/taşınacak. Her iki tarafta aynı olan Z dosyaya dokunulmayacak." türünde mesaj ve etkilenen öğelerin listesi.
5. **Her kaynak türü, iki yön:** Yerel/USB, Google Drive (ve `gdrive_link`), FTP, SFTP, NCShare — her iki tarafta, her iki yönde.
6. **Kaynağa göre doğru hassasiyet:** Yerel/USB ve NCShare hassas; Drive değişkenliğe karşı önlemli; FTP/SFTP basit ve toleranslı.
7. **Başlat ve unut:** Karşılaştırma sekmesindeki işlemler NC'nin kalıcı kuyruğuna iş olarak girer.

## 3. Hedef olmayanlar

- Sürekli/otomatik (zamanlanmış) eşitleme.
- Uzak sunucularda (FTP XMD5, SFTP check-file vb.) sunucu taraflı hash.
- NCShare'e yeni bir "tüm ağacı tek istekte döndüren" uç nokta eklemek (ileride düşünülebilir; bu sürümde klasör başına liste isteği kullanılır).
- Google Dokümanlar (yerel Google formatları) için içerik karşılaştırması.
- Karşılaştırma sekmesindeki "Drive mükerrer temizleme" düğmesinin değiştirilmesi (olduğu gibi kalır).

## 4. Anti-hedefler (teknik olarak çalışsa bile başarısızlık sayılır)

- Her iki tarafta aynı olan **tek bir dosyanın** bile silinmesi veya taşınması.
- Okunamayan bir klasörün "sadece karşı tarafta var" sayılıp karşı taraftaki içeriğin silinmeye aday olması.
- Karşılaştırmadan sonra değişmiş bir öğenin, değiştiği fark edilmeden silinmesi/taşınması.
- Drive'da aynı adlı iki dosyadan birinin sessizce yok sayılması ve diğerinin buna göre işlem görmesi.
- Taşıma sonrası içinde listede olmayan öğe kalan bir klasörün kaldırılması.
- Karşılaştırma sekmesinden başlatılan işin kullanıcıyı o sekmede beklemeye zorlaması.

## 5. Kısıtlar

- Wails v2 (Go arka uç + düz JS ön yüz). Mevcut paketler: `pkg/ncommander` (kaynaklar, işlemler, kuyruk), `pkg/gdrive` (Drive motorları).
- `FileSource` arayüzü (`pkg/ncommander/source.go`) yalnızca tek klasör listeler (`List`), hash yöntemi yoktur.
- Hash bilgisi: yalnızca Drive sunucusu MD5 verir (Google Dokümanlar hariç). Yerel MD5 dosyanın tamamını okumayı gerektirir. FTP/SFTP/NCShare'de hash yalnızca tam indirmeyle mümkün; bu tasarımda kullanılmaz.
- Tarih hassasiyeti: yerel ns; NCShare ns (JSON); SFTP 1 sn; FAT32 USB 2 sn; FTP `LIST` dakika (yıl eksik olabilir), `MLSD` saniye.
- NC kuyruğu (`pkg/ncommander/queue_db.go`, SQLite) kalıcıdır, işler sırayla (tek aktif iş) çalışır, devam ettirilebilir.
- Silme bugün kuyrukta değil (`Manager.DeleteWithOptions`, senkron).
- Kuyruktaki kopyalama/taşıma hedefi düzleştirir (`operations.go` ~2377: `RelativePath: matched.Name`).
- Tüm yeni arayüz metinleri ve log mesajları 9 dilde (`lang/lang_*.json`, `scripts/sync_langs.mjs`), Türkçe varsayılan metinle `t()/tf()`, arka uçta `i18n.Tf`.
- Proje kuralları (AGENTS.md): plan onayı olmadan kod yok; derlemeden önce sürüm numarası kullanıcıya sorulur.

## 6. Yaklaşımlar

| | Yaklaşım | Artı | Eksi |
|---|---|---|---|
| **A (seçildi)** | Tek arka uç motoru; kaynak türüne göre tarayıcılar; fark listesi arka uçta; tüm işlemler NC kuyruğundan | 6 hedefin hepsini karşılar; "başlat ve unut" kendiliğinden gelir; kural tek yerde | En büyük iş; kuyruk motoruna dokunur |
| B | Mevcut iki karşılaştırıcıyı koru, FTP/SFTP/NCShare için ayrı karşılaştırıcılar ekle, liste ön yüzde | Daha hızlı | Kural birden fazla yerde kalır (hedef 1'e aykırı); liste yeniden başlatmada kaybolur; başlat-unut için yine kuyruk gerekir |
| C | A'nın aşamalı hali (önce Yerel/USB+Drive, sonra diğerleri) | Riskli kısım küçük alanda denenir | Sonuç A ile aynı, iki sürüme yayılır |

Kullanıcı A'yı seçti. Riski azaltmak için uygulama planı A'yı test edilebilir adımlara böler (bkz. §14), ama teslim tek bir sürümdür.

## 7. Kavramlar

### 7.1 Fark listesi (DiffSet)

Arka uçta tutulan, bir karşılaştırmanın sonucudur.

- `id` (benzersiz), `created_at`
- `left` / `right`: `{source_kind, root_path, root_display, drive_folder_id?}`
- `profile`: uygulanan karşılaştırma kuralı (§9), ve kullanıcı seçenekleri (ör. "içerik doğrula")
- `items[]`: `DiffItem` listesi (aynı olanlar dahil değil; yalnızca sayıları tutulur — bkz. §7.3)
- `summary`: kategori başına sayılar ve bayt toplamları, aynı olan dosya/klasör sayısı, atlanan (sembolik bağ, kısayol) sayısı, okunamayan klasör sayısı
- `state`: `scanning | ready | stale | cancelled | failed`
- `scan_errors[]`: okunamayan klasörler (taraf, yol, hata)

Kurallar:
- Aynı anda **tek etkin** DiffSet vardır (en son karşılaştırma). Yeni karşılaştırma eskisinin yerini alır. Hangi ekrandan başlatıldığı fark etmez; iki ekran da aynı DiffSet'i gösterir.
- DiffSet bellekte tutulur. Uygulama kapanınca kaybolur. Ondan üretilen kuyruk işleri kendi öğe listelerini kuyruğa yazdığı için devam ettirme DiffSet'e ihtiyaç duymaz.

### 7.2 Fark öğesi (DiffItem)

- `rel_path` (kökten göreli, `/` ayraçlı), `name`, `is_dir`
- `status` (kategori):
  - `left_only` — yalnızca solda var
  - `right_only` — yalnızca sağda var
  - `modified` — iki tarafta var, içerik farklı (§9 kuralına göre)
  - `conflict` — iki tarafta var, hangisinin yeni olduğu belirsiz (bugünkü tanım: boyut farklı, tarih farkı 10 sn'den az; veya tarih bilinmiyor ve boyut farklı)
  - `name_conflict` — bir tarafta dosya, diğer tarafta aynı adlı klasör; ya da adlar yalnızca büyük/küçük harfle farklı
  - `unknown` — bir taraftaki üst klasör okunamadığı için karşılaştırılamadı
  - `uncomparable` — Google Dokümanlar dosyası (boyut/MD5 yok)
  - `duplicate` — aynı klasörde aynı adlı birden fazla öğe (Drive)
- `newer_side`: `left | right | equal | unknown`
- `left` / `right` meta: `{full_path, size, mtime, md5?, drive_id?, drive_modified_time?, mime_type?}`
- Klasör öğeleri için: `subtree_files`, `subtree_dirs`, `subtree_bytes` (yalnızca bir tarafta olan klasörlerde)

İşlem yapılabilir kategoriler: `left_only`, `right_only`, `modified`, `conflict`. Diğerleri (`name_conflict`, `unknown`, `uncomparable`, `duplicate`) **hiçbir zaman** işleme girmez — kullanıcı seçse bile; listede ve özetlerde ayrı gösterilir ve elle çözülmesi gerektiği söylenir.

`conflict` öğeleri yalnızca kullanıcı onay penceresinde "Çakışanlar"ı açıkça işaretlerse işlenir: kopyalama/taşımada hedefteki dosyanın üzerine yazılır (dosya↔dosya; klasör hiçbir zaman silinmez), silmede bu taraftaki dosya silinir.

### 7.3 Klasör kuralları

1. **Yalnızca bir tarafta olan klasör** tek bir öğe olarak listeye girer (`left_only`/`right_only`, `is_dir=true`, alt ağaç sayılarıyla). Altındaki dosyalar ayrıca listelenmez; o klasörün tamamı farktır.
2. **İki tarafta da olan klasör** hiçbir zaman işlem yapılabilir öğe değildir. Yalnızca içindeki farklı öğeler listelenir. Bu klasörler arayüzde "içinde fark var" işaretiyle gösterilir (fark listesinden türetilir).
3. Bir tarafta klasör, diğer tarafta aynı adlı dosya varsa: `name_conflict`. Hiçbir işleme girmez. Klasör tarafındaki alt ağaç da karşılaştırılmaz ve işleme girmez (karşı tarafta eşi yok sayılmaz).
4. Bir yol `duplicate`, `name_conflict` veya `unknown` ise, o yolun **her iki taraftaki** alt ağacı da işleme girmez. Karşı taraftaki eş öğeler asla "yalnızca bu tarafta" olarak raporlanmaz (anti-hedef 2 ve 4).

## 8. Tarama

### 8.1 Ortak tarayıcı

Her kaynak türü için bir "tarayıcı" (scanner) bir kökü alt klasörleriyle birlikte tarar ve `rel_path → meta` haritası üretir.

- **Genel tarayıcı:** `FileSource.List` üzerinden yürür. Yerel, FTP, SFTP, NCShare ve Drive dışındaki her şey bunu kullanır.
- **Drive tarayıcısı:** bugünkü paralel taramayı (`scanDriveConcurrent`) temel alır; istenen alanlara `md5Checksum`, `shortcutDetails`, `trashed` eklenir.
- Ortak davranış:
  - `context` ile iptal edilebilir.
  - Kaynak türüne göre eşzamanlılık sınırı (öneri: yerel 8, Drive 6 (bugünkü), FTP 2, SFTP 4, NCShare 4). Kesin değerler uygulayıcının kararı.
  - Klasör başına zaman aşımı (yerelde bugünkü `readDirWithTimeout` mantığı; takılan USB/ağ sürücüsü için).
  - **Okunamayan klasör sessizce atlanmaz:** `scan_errors`e yazılır; o klasörün yolu "okunamadı" olarak işaretlenir. Diğer taraftaki aynı yol ve altındaki her şey `unknown` olur (bkz. anti-hedef 2). Bu, bugünkü `_ = scan...Recursive(...)` davranışının düzeltilmesidir.
  - Kök klasör okunamazsa karşılaştırma hata ile biter.
  - Sembolik bağlar, aygıt dosyaları, kanallar takip edilmez ve işleme girmez; özetteki "atlanan" sayısına eklenir.
  - Tarama sırasında ilerleme olayı yayınlanır (taranan klasör/dosya sayısı, hangi taraf), arayüz bunu gösterir.

### 8.2 Kaynağa özgü önlemler

- **Yerel / USB:** Bugünkü iki yerel tarayıcı (`pkg/gdrive/compare.go` ve `pkg/ncommander/compare.go`) tek bir uygulamada birleştirilir; zaman aşımlı sürüm esas alınır, `ctx` desteği eklenir.
- **Google Drive:**
  - Google Dokümanlar dosyaları → `uncomparable`.
  - Kısayollar takip edilmez → "atlanan".
  - Aynı klasörde aynı adlı birden fazla öğe → hepsi `duplicate` olarak listelenir (bugün rastgele biri kayboluyor). Mükerrer adlı klasörler birleştirilmez; §7.3 kural 4 gereği bu yolun iki taraftaki alt ağacı da işleme girmez. Kullanıcı mükerrerleri mevcut "Drive mükerrer temizleme" ile çözüp yeniden karşılaştırabilir.
  - Yalnızca çöpte olmayanlar (`trashed = false`).
  - `gdrive_link` kaynağı tek dosyaya işaret ediyorsa karşılaştırma yapılamaz uyarısı (bugünkü davranış korunur).
- **NCShare:**
  - Tarih bilgisi gelmeyen öğeye "şimdiki zaman" yazılması (`ncshare_source.go` ~707) karşılaştırma için kaldırılır: tarih yoksa "bilinmiyor" kabul edilir ve kural boyuta göre karar verir (§9).
  - Karşı taraftaki etkinlik günlüğünün her klasör için bir satırla dolmaması gerekir. Nasıl yapılacağı (istemcinin "karşılaştırma taraması" olduğunu bildirmesi ve sunucunun bunları tek özet satırında toplaması vb.) uygulayıcının kararı; eski sürüm sunucularla uyum korunmalıdır (sunucu bu bilgiyi tanımıyorsa yine çalışmalı).
  - Paylaşım izinleri "silme"ye izin vermiyorsa silme işi bu öğeler için hata verir; onay penceresinde mümkünse önceden uyarılır.
- **FTP / SFTP:** Genel tarayıcı; FTP'de eşzamanlılık düşük tutulur (sunucuların bağlantı sınırları).

## 9. Karşılaştırma kuralları

Kural, iki tarafın **daha az hassas olanına** göre seçilir.

| Taraflar | Dosya "aynı" sayılır eğer… | Tarih toleransı |
|---|---|---|
| Yerel/USB ↔ Yerel/USB, NCShare dahil | boyut eşit **ve** tarih tolerans içinde | 2 sn |
| Drive ↔ Drive | iki tarafta MD5 varsa MD5 eşit; yoksa boyut + tarih | 2 sn |
| Yerel ↔ Drive | boyut + tarih eşitse aynı. Boyut eşit, tarih farklıysa: yerel dosyanın MD5'i hesaplanır ve Drive MD5'iyle karşılaştırılır (yalnızca bu durumdaki dosyalar için); MD5 eşitse aynı | 2 sn |
| NCShare ↔ Drive | boyut + tarih (NCShare'de hash yok; MD5 için indirme yapılmaz). Boyut eşit, tarih farklıysa `modified` | 2 sn |
| herhangi ↔ SFTP | boyut + tarih | 2 sn |
| herhangi ↔ FTP | boyut + tarih; sunucu tarih vermiyorsa yalnızca boyut | 60 sn |

Ek kurallar:
- **"İçerik doğrula" seçeneği** (varsayılan kapalı): Yerel↔Yerel ve Yerel↔Drive'da boyutu eşit tüm dosyalar için MD5 karşılaştırılır. Yavaştır; arayüzde bu söylenir. FTP/SFTP/NCShare içeren karşılaştırmalarda seçenek devre dışıdır.
- **Tarih bilinmiyorsa** (NCShare'de eksik, FTP'de yok): yalnızca boyut karşılaştırılır; `newer_side = unknown`. Boyut farklı ve yön bilinmiyorsa `conflict`.
- `modified` / `conflict` ayrımı bugünkü tanımı korur: boyut farklı ve tarih farkı 10 sn'den az → `conflict`; aksi hâlde `modified`.
- **Ad eşleştirme:** önce birebir ad eşleşmesi. Yalnızca büyük/küçük harf farkıyla eşleşen adlar `name_conflict` olarak raporlanır (sol+sağ "yalnızca bir tarafta" diye iki ayrı öğe olarak **raporlanmaz**; aksi hâlde silme hatalı aday üretir).
- Tüm sabitler (2 sn, 10 sn, 60 sn) tek yerde tanımlanır.

## 10. Arayüz — NCommander

### 10.1 F9 sonrası

- F9 karşılaştırmayı başlatır; tarama ilerlemesi gösterilir ve iptal edilebilir.
- Bitince her iki panelde fark öğeleri **seçimden ayrı** renklerle işaretlenir (kategori başına renk: yalnızca bu tarafta, değişmiş, çakışan, bilinmiyor/karşılaştırılamaz). İki tarafta da olan ve içinde fark bulunan klasörler "içinde fark var" işaretiyle gösterilir.
- Bu işaretler kullanıcı karşılaştırılan kökün altında gezinirken (alt klasöre girip çıkarken) korunur. Kök ağacının dışına çıkıldığında işaretler gizlenir ama DiffSet silinmez; geri dönünce yeniden görünür.
- F9 ayrıca, bugünkü gibi, aktif dizindeki fark içeren öğeleri seçer (alışkanlığı bozmamak için).
- Sonuç özeti penceresi bugünkü gibi kategori sayılarını gösterir; okunamayan klasör, karşılaştırılamaz ve mükerrer sayıları eklenir.
- Fark listesini kaldırmak için bir "Karşılaştırmayı temizle" eylemi (menü/sağ tık) bulunur.

### 10.2 F5 / F6 / F8 fark listesi etkinken

Koşul: etkin bir DiffSet var, durumu `ready`, ve aktif panelin bulunduğu klasör karşılaştırılan kökün içinde.

- **Hedef her zaman DiffSet'in karşı köküdür:** F5/F6'da öğe `karşı_kök/rel_path` konumuna yazılır; karşı panelin o an hangi klasörde, hangi kaynakta olduğu önemli değildir. Onay penceresi hedefi açıkça gösterir ("Hedef: <kaynak adı> › <karşı kök>"). Karşı panelin kaynağı veya klasörü değişse de DiffSet eskimez (eskime kuralları §10.3'te).
- İşlem, **seçili öğelerin altındaki fark öğelerine** uygulanır. Yani seçim, fark listesine bir süzgeç olur: kullanıcı bir klasörün seçimini kaldırırsa o klasörün altındaki farklar işleme girmez. Seçim yoksa imleçteki öğe kullanılır (bugünkü davranış).
- Onay penceresi:
  - Başlık ve ana cümle: "Sadece farklı olan **X dosya ve Y klasör** silinecek / taşınacak / kopyalanacak. Her iki tarafta aynı olan **Z dosyaya** dokunulmayacak."
  - Kategori seçenekleri (aç/kapa), her birinin yanında sayı ve boyut:
    - **Silme (F8):** ☑ Sadece bu tarafta olanlar · ☐ Değişmiş olanlar · ☐ Çakışanlar
    - **Kopyalama/Taşıma (F5/F6), bu taraftan karşıya:** ☑ Sadece bu tarafta olanlar · ☑ Değişmiş — bu taraf daha yeni · ☐ Değişmiş — karşı taraf daha yeni · ☐ Çakışanlar
  - Etkilenen öğelerin kaydırılabilir listesi (göreli yollarla).
  - İşleme girmeyecek gruplar ayrıca belirtilir: "N öğe okunamadığı/karşılaştırılamadığı için işleme alınmadı."
  - Çöp kutusu bilgisi: Yerel ve Drive'da "çöp kutusuna taşınacak"; FTP/SFTP/NCShare'de kırmızı uyarı: "Bu sunucuda çöp kutusu yok, silinen öğeler geri alınamaz."
  - "Fark listesini kullanmadan, seçili öğelerin tamamına uygula" seçeneği (bugünkü davranış) — varsayılan kapalı, seçilirse bugünkü onay akışına geçilir.
- Onaydan sonra iş NC kuyruğuna girer (§12) ve kuyruk panelinde izlenir.

### 10.3 DiffSet'in eskimesi

- DiffSet'ten üretilen bir iş tamamlanınca, işlenen öğeler listeden düşülür (veya "tamamlandı" olarak işaretlenir) ve paneller yeniden çizilir.
- Kullanıcı karşılaştırılan köklerde liste dışı bir işlem yaparsa (elle kopyalama, silme, yeniden adlandırma vb.) DiffSet `stale` olur. Panelde "Karşılaştırma eski — yeniden karşılaştır (F9)" uyarısı görünür; `stale` durumundaki DiffSet ile F5/F6/F8 fark listesi modunda çalışmaz.
- Otomatik yeniden karşılaştırma yapılmaz (Drive'da maliyetli); kullanıcıya tek tıkla yeniden karşılaştırma sunulur.

## 11. Arayüz — Karşılaştır & Fark Analizi sekmesi

- **Kaynak seçimi:** her iki taraf için NC'deki tüm kaynak türleri seçilebilir (Yerel, Drive hesapları, `gdrive_link`, FTP, SFTP, NCShare profilleri) ve klasör seçici. "Yönü değiştir" (⇄) düğmesi tarafları yer değiştirir.
- Karşılaştırma aynı arka uç fonksiyonunu çağırır ve **aynı DiffSet'i** üretir. NC'de F9 ile yapılan karşılaştırma da bu sekmede görünür (bugün yalnızca Yerel↔Drive için yapılan aktarımın yerine).
- Özet rozetleri ve filtreler korunur; yeni kategoriler (ad çakışması, bilinmiyor, karşılaştırılamaz, mükerrer, okunamayan klasör) eklenir. Aynı olan öğeler DiffSet'te tutulmadığından satır olarak listelenmez: "Tümü" filtresi tüm fark kategorilerini gösterir, aynı olanlar yalnızca sayı olarak rozette görünür. Filtreler yalnızca görünümü etkiler; hangi öğelerin işleneceğini onay penceresindeki kategori seçimleri belirler. Sol/sağ sütunlar kaynak adlarını gösterir (artık "Yerel"/"Drive" sabit değil).
- **Eylemler** (hepsi NC kuyruğuna iş ekler, §10.2'deki aynı onay penceresini kullanır):
  - Sol → Sağ kopyala, Sağ → Sol kopyala
  - Sol → Sağ taşı, Sağ → Sol taşı
  - Solda sil, Sağda sil
  - İki yönlü eşitle (her değişmiş dosyada yeni olan kazanır — bugünkü davranış; sadece-bir-tarafta olanlar karşıya kopyalanır)
- İş kuyruğa girince kısa bildirim: "İş kuyruğa eklendi. NCommander'da çalışmaya devam edebilirsiniz; ilerleme kuyruk panelinde." Sekme bekletmez.
- Bu eylemler artık `SyncCompareUpload`/`SyncCompareDownload` (Yükleme/İndirme motorları) kullanmaz. O arka uç fonksiyonlarının kaldırılıp kaldırılmayacağı uygulayıcının kararı (başka yerde kullanılmıyorsa kaldırılabilir).
- "Drive mükerrer temizleme" düğmesi değişmeden kalır.
- Sekme bugünkü gibi ayarlardan gizlenebilir.

## 12. Kuyruk ve işlemler

### 12.1 Yapıyı koruyan kopyalama/taşıma

- Kuyruk işleri, her öğe için **hedefte göreli yolunu** taşır: `a/b/c.txt` → `hedef_kök/a/b/c.txt`. Gerekli ara klasörler hedefte oluşturulur (bugünkü tembel klasör oluşturma mantığıyla).
- Yalnızca bir tarafta olan klasör öğesi, bugünkü gibi bütün ağacıyla kopyalanır/taşınır.
- Çakışma politikası: fark listesinden gelen işlerde, kullanıcı "karşı taraf daha yeni" veya "çakışanlar"ı açıkça seçmedikçe hedefteki daha yeni dosyanın üzerine yazılmaz. Mevcut politika altyapısı (`smart_skip`, `newer_only`, `overwrite` …) kullanılır; hangi politikanın hangi kategoriye eşleneceği uygulayıcının kararı, ama kural şu: kullanıcının onay penceresinde seçtiği şey yapılır, fazlası yapılmaz.

### 12.2 Silme kuyruğa girer

- Kuyruğa yeni bir iş türü: **silme**. Kalıcıdır, devam ettirilebilir, iptal edilebilir, ilerlemesi kuyruk panelinde görünür.
- Yerel → işletim sistemi çöp kutusu; Drive → Drive çöp kutusu; FTP/SFTP/NCShare → kalıcı silme (onayda kırmızı uyarı).
- Mevcut korumalar korunur: korunan sistem yolları, kök/birim silme yasağı, Drive kökü ve sanal klasörlerin silinememesi.
- Fark listesi dışındaki normal F8 davranışının da kuyruğa alınıp alınmayacağı uygulayıcının kararı; değiştirilirse bugünkü onay ve özet akışı korunmalıdır.

### 12.3 İşlem öncesi yeniden doğrulama (her öğe için)

Her silme, taşıma ve üzerine yazma öncesinde öğe yeniden okunur ve DiffSet'teki anlık görüntüyle karşılaştırılır:

- Dosya: boyut ve tarih (Drive'da ek olarak `md5Checksum` ve `modifiedTime`). Farklıysa öğe **atlanır** ve "karşılaştırmadan sonra değişmiş" nedeniyle raporlanır.
- Yalnızca bir tarafta olan klasör: klasör hâlâ var mı, ve alt ağacındaki dosya/klasör sayısı ve toplam bayt anlık görüntüyle aynı mı? Değilse **atlanır**. (Uygulayıcı bunun için alt ağacı yeniden saymanın maliyetini kaynak türüne göre sınırlayabilir; sınır aşılırsa öğe atlanır, silinmez.)
- Öğe artık yoksa: silme için "zaten yok", taşıma/kopyalama için "kaynak bulunamadı" — hata değil, raporlanır.
- Kopyalama/taşıma hedefi: hedefte aynı yolda DiffSet'te olmayan yeni bir dosya belirmişse, mevcut çakışma politikası uygulanır (sessizce üzerine yazılmaz).

### 12.4 Taşıma ve klasör temizliği

- Taşıma bugünkü güvenli akışı kullanır: kopyala → boyut + MD5 doğrula → kaynağı sil; doğrulama başarısızsa kaynak korunur.
- Taşıma sonrası **boşalan kaynak klasörler** en derinden başlayarak kaldırılır, ancak yalnızca:
  - klasör listede "yalnızca bu tarafta" klasör öğesi olarak varsa, ya da
  - klasörün DiffSet'e göre tüm içeriği bu işte taşınan öğelerden oluşuyorsa ve taşıma sonrası gerçekten boşsa.
- İçinde başka öğe kalan (aynı olan dosyalar, atlanan veya başarısız öğeler) klasörler **asla** kaldırılmaz. Bugünkü "lekeli klasör" (tainted) mekanizması bu kurala uyacak şekilde genişletilir.
- Karşılaştırma kökünün kendisi asla kaldırılmaz.

### 12.5 Öğe kilidi (aynı DiffSet'ten art arda işler)

- DiffSet'ten bir iş kuyruğa eklendiğinde, o işe giren öğeler (ve klasör öğelerinin alt ağaçları) **kilitlenir**. İş bitene (tamamlanma, iptal veya hata) kadar kilitli öğeler aynı DiffSet'ten üretilen başka bir işe giremez.
- Onay penceresi kilitli öğeleri ayrıca gösterir: "N öğe kuyruktaki başka bir işte olduğu için bu işleme alınmadı."
- Örnek: "Sol → Sağ kopyala" kuyruktayken "Solda sil" yapılırsa, kopyalanmakta olan öğeler silmeye girmez. Kopyalama bitince bu öğeler listeden düşer (§10.3), çünkü artık iki tarafta aynıdır.
- Böylece "aynı olan dosyaya dokunulmaz" kuralı, karşı tarafı her silmeden önce yeniden okumadan sağlanır ve kullanıcı yine de birden fazla işi beklemeden kuyruğa ekleyebilir.
- Uygulama yeniden başlatılınca DiffSet kaybolur; kuyrukta devam eden işler kendi öğe listeleri ve anlık görüntüleriyle (§12.3) güvenle sürer.

### 12.6 İş sonu raporu

Kuyruk panelinde ve log'da: işlenen, atlanan (nedenleriyle: değişmiş, bulunamadı, izin yok), başarısız öğe sayıları. Atlanan ve başarısız öğeler bugünkü "başarısız öğeleri yeniden dene" akışında görünür.

## 13. Hata durumları ve kenar durumlar

- Kök okunamaz → karşılaştırma hatası, DiffSet oluşmaz.
- Alt klasör okunamaz → `scan_errors`, karşı taraf `unknown`; özet ve panelde gösterilir.
- Tarama iptal edilirse DiffSet `cancelled` olur, işlem yapılamaz.
- Karşılaştırma sürerken ikinci karşılaştırma başlatılamaz (bugünkü `isComparing` korunur), ama kuyruk işleri çalışmaya devam eder.
- Drive kota/oran sınırı: tarama mevcut geri çekilme (backoff) mekanizmalarını kullanır.
- Aynı kaynakta iki taraf (ör. Yerel↔Yerel) iç içe köklerse (biri diğerinin alt klasörü) karşılaştırma reddedilir.
- Bağlantı (FTP/SFTP/NCShare oturumu) iş sırasında koparsa mevcut yeniden deneme/devre kesici davranışı geçerlidir; yeniden doğrulama kural olarak bağlantı geri gelince yapılır.

## 14. Test beklentileri

- Kural tablosu (§9) için tablo testleri: her taraf çifti, tarih toleransı sınırları, tarih bilinmiyor, büyük/küçük harf, MD5 yolu.
- Klasör kuralları (§7.3) ve okunamayan klasör → `unknown` (anti-hedef 2'nin testi).
- Drive: Google Dokümanlar, kısayol, mükerrer adlar (sahte Drive sunucusu `test/simulation` kullanılabilir).
- NCShare: eksik tarih.
- Kuyruk: yapıyı koruyan kopyalama/taşıma, kuyruğa alınmış silme (devam ettirme dahil), yeniden doğrulamada atlama, taşıma sonrası klasör temizliğinde "içinde başka öğe kalan klasör kaldırılmaz".
- Anti-hedef 1 için uçtan uca test: aynı dosyalar içeren bir ağaçta fark listesiyle silme/taşıma sonrası aynı dosyaların hepsi yerinde.
- Ön yüz regresyon testleri (`npm --prefix frontend run test:regression`) güncellenir; yeni dil anahtarları dil dosyası testinden geçer.

Uygulama planı işi test edilebilir adımlara böler; önerilen sıra (kesin sıra uygulayıcının): ortak motor + kurallar + yerel tarayıcı → Drive tarayıcısı → kuyruk (yapı koruma, silme işi, yeniden doğrulama, klasör temizliği) → NC arayüzü → Karşılaştırma sekmesi → FTP/SFTP/NCShare → dil dosyaları.

## 15. Kullanıcının verdiği kararlar

- Yaklaşım A.
- Silmede varsayılan: yalnızca aktif paneldeki listedeki öğeler; "sadece bu tarafta olanlar" açık, "değişmiş olanlar" kapalı.
- Yerel ve Drive silmeleri çöp kutusuna gider.
- FTP/SFTP basit tutulur; NCShare teknik sorun yoksa hassas; Drive için değişkenliğe karşı önlem; Yerel/USB hassas ve iç içe hassas kural.
- Karşılaştırma iki yönlü; iki modül aynı fonksiyonları kullanır; Karşılaştırma sekmesi "başlat ve unut".
- Silme ve taşımada "sadece farklı olanlar …" rahatlatıcı mesajı.

## 16. Tasarımcının (asistanın) verdiği kararlar — kullanıcı düzeltebilir

- FTP/SFTP/NCShare'de silme kalıcıdır; onayda kırmızı uyarı (kullanıcı bunu kapatmak isterse fark listesinden silme bu türlerde tamamen devre dışı bırakılabilir).
- Karşılaştırma sekmesinde tüm kaynak türleri seçilebilir.
- Aynı anda tek etkin DiffSet; bellekte tutulur.
- Seçim, fark listesine süzgeç olarak davranır (§10.2).
- Kopyalama/taşıma kategorilerinin varsayılanları (§10.2).
- Yerel↔Drive'da "boyut eşit, tarih farklı" dosyalar için otomatik MD5 kontrolü (yanlış "değişmiş" sonuçlarını önlemek için).
- Büyük/küçük harf farkı ve dosya↔klasör çakışması `name_conflict` olarak raporlanır ve hiçbir zaman işlenmez.
- Otomatik yeniden karşılaştırma yok; DiffSet `stale` olur.
- F5/F6 hedefi her zaman DiffSet'in karşı köküdür, karşı panelin konumu değil (§10.2).
- Aynı DiffSet'ten art arda işlerde öğe kilidi (§12.5).
- NCShare ↔ Drive'da boyut eşit, tarih farklı → `modified` (indirip hash hesaplanmaz).
- `conflict` yalnızca açık seçimle işlenir; `name_conflict`, `duplicate`, `unknown`, `uncomparable` hiçbir zaman işlenmez ve bu yolların iki taraftaki alt ağaçları da işlem dışıdır.
- Karşılaştırma sekmesinde aynı olanlar satır olarak gösterilmez, yalnızca sayı; filtreler sadece görünümü etkiler.
- Kuyruk veritabanı şeması yeni iş türü (silme), öğe başına göreli hedef yol ve anlık görüntü bilgisi için geçişle (migration) genişletilir; eski kayıtlar okunmaya devam eder.
- Hedef sürüm numarası derlemeden önce kullanıcıya sorulur (AGENTS.md).

## 17. Uygulayıcıya bırakılanlar

- Paket/dosya yerleşimi, tip ve fonksiyon adları, Wails bağlama (binding) imzaları.
- Eşzamanlılık sayıları, zaman aşımı süreleri.
- Renkler ve simgeler (mevcut temalarla uyumlu olmak şartıyla).
- Çakışma politikası eşlemesinin ayrıntısı (§12.1 kuralına uymak şartıyla).
- NCShare etkinlik günlüğü kalabalığının nasıl önleneceği (§8.2 şartlarıyla).
- Klasör yeniden doğrulamasında maliyet sınırları (§12.3 şartıyla: sınır aşılırsa silinmez).
- Eski `SyncCompareUpload`/`SyncCompareDownload`/`NCCompare` fonksiyonlarının akıbeti.
