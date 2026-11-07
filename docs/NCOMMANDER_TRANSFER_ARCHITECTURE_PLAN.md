# 🤝 NCommander Aktarım Mimarisi: Claude CLI Konsültasyon Raporu & Nihai Uygulama Planı (v2.0)

> [!IMPORTANT]
> **Konsültasyon Özeti (Antigravity + Claude Code CLI `v2.1.318` Ortak İncelemesi):**
> Hazırladığımız ilk mimari plan ve mevcut kaynak kodlar (`operations.go`, `gdrive_source.go`, `local_source.go`, `upload.go`, `backoff.go`, `merge_ops.go`, `sftp_source.go`) **Claude Code CLI** tarafından satır satır incelenmiştir. Claude, tespit ettiğimiz 7 darboğazı doğrulamış ve üzerine **mevcut kodda gizli kalan 6 kritik bulgu ile mimariyi mükemmelleştiren 5 mühendislik revizyonu** eklemiştir.

---

## 1. Claude Code CLI Tarafından Doğrulanan Darboğazlar ve Ek Bulgular

| # | İlk Plandaki Tespitimiz | Claude CLI Doğrulaması | Claude'un Derinlemesine Ek Tespitleri |
| :--- | :--- | :--- | :--- |
| **1** | Tarama sırasında tek thread'de seri Drive klasörü yaratma (`2 RTT/klasör`) | ✅ **Doğrulandı** | `operations.go:423,488` ve `gdrive_source.go:508-537`. Klasör yaratma hatası yutuluyor. |
| **2** | Dosya başına çifte `resolveFileID` ve `PageSize(1000)` sayfalama eksikliği | ✅ **Doğrulandı (Daha Ağır!)** | Yeni bir dosya için `Stat` içinde 2 kez (`resolveFileID` + `ResolveFolderID`), `Upload` içinde 1 kez daha olmak üzere dosya başına **2 değil 3 gereksiz `Files.List`** çağrısı yapılıyor! 1000+ dosyalı klasörlerde sayfalama olmadığı için mükerrer dosya üretiyor. |
| **3** | `OpMove` sonunda `os.RemoveAll` nedeniyle kısmi hatada veri kaybı | ✅ **Doğrulandı (Kritik!)** | Ek olarak `ConflictSkip` ve `ConflictNewerOnly` kollarında da çok tehlikeli bir veri kaybı var (Bkz. Bölüm 2.1). |
| **4** | `CreateDirectory` hatalarının sessizce yutulması | ✅ **Doğrulandı** | Ayrıca `Stat` ve `Exists` metodları da ağ/kota hatalarını "dosya yok" sanıyor (**Fail-Open Bug** - Bkz. Bölüm 2.2). |
| **5** | Çoklu seçimde `parentDir`'in $N$ defa listelenmesi (`O(N²)`) | ✅ **Doğrulandı** | `operations.go:398` her seçili öğe için üst dizini tekrar okuyor. |
| **6** | Sembolik bağ (Symlink) ve özel dosya tehlikeleri | ✅ **Geliştirildi** | Go `os.ReadDir` symlink'leri dizin saymaz ama **FIFO (Named Pipe), Socket ve Cihaz (`/dev/zero`)** dosyalarında `os.Open` sonsuza kadar kilitlenir ve `context` bile iptal edemez! Ayrıca Linux'ta `strings.ToLower` ile `visitedPaths` tutmak `Photos` ve `photos` klasörlerinden birini sessizce atlar (`os.SameFile` kullanılmalı). |
| **7** | `make(chan TransferTask, totalCount)` bellek birikimi | ✅ **Doğrulandı** | Sabit boyutlu kanalda (`cap: 4096`) `Stop` basıldığında oluşabilecek **Producer Deadlock** tehlikesine dikkat çekildi (Bkz. Bölüm 2.4). |

---

## 2. Claude Konsültasyonu ile Keşfedilen 6 Kritik Gizli Tehlike ve Çözümleri

### 🚨 Bulgu A: `ConflictSkip` ve `ConflictNewerOnly` Kollarında Veri Kaybı (`operations.go:538-598`)
- **Mevcut Kodda Ne Oluyor?**
  - `operations.go:538-542`: Kullanıcı **Taşı (`OpMove`)** seçti ve çakışma kuralı **Atla (`ConflictSkip`)**. Hedefte aynı isimde ama **tamamen farklı içerikte/boyutta** bir dosya var. Kod dosyayı yüklemeden atlıyor **AMA hemen alt satırda `e.deleteSourceIfMove` çağırarak kaynak dosyayı siliyor!**
  - `operations.go:590-598`: Kullanıcı **Taşı (`OpMove`)** + **Sadece Yenileri Yaz (`ConflictNewerOnly`)** seçti. Hedefteki dosya daha yeni olduğu için aktarım atlanıyor **AMA kaynak dosya yine siliniyor!**
- **Kesin Çözüm:**
  - `OpMove` işleminde bir kaynak dosya **yalnızca**:
    1. Hedefe başarıyla yüklendiği ve boyut/MD5 bütünlüğü doğrulandığında, **VEYA**
    2. Hedefteki mevcut dosyanın kaynak dosya ile **birebir aynı içerikte olduğu kanıtlandığında** (`SmartSkip` / `MD5Verify`) silinebilir!
  - `ConflictSkip` veya `ConflictNewerOnly` nedeniyle **aktarılmadan atlanan** ve içeriği doğrulanmayan kaynak dosyalar **asla silinmemelidir**.

### 🚨 Bulgu B: "Fail-Open" (API Hatasında "Dosya Yok" Kabulü) Mükerrer Dosya Felaketi
- **Mevcut Kodda Ne Oluyor?**
  - `operations.go:535` (`targetEntry, statErr := task.TargetFs.Stat(...)`): Eğer Google Drive API anlık olarak `403 Rate Limit`, `429 Too Many Requests` veya ağ zaman aşımı hatası dönerse `statErr != nil` olur. Kod bunu **"dosya hedefte yok"** olarak yorumlayıp çakışma kontrolünü atlar!
  - Ardından `gdrive_source.go:440` (`existingID, _, _ := s.resolveFileID(...)`) hatayı `_` ile yutar ve `existingID == ""` olduğu için `Files.Create` çağırır!
- **Kesin Çözüm:**
  - `ErrNotFound` (`os.ErrNotExist`) ile gerçek G/Ç ve API hataları kesin olarak ayrılacak (`errors.Is(err, os.ErrNotExist)`).
  - Eğer `Stat` veya klasör indeksleme çağrısı `os.ErrNotExist` **dışında** bir ağ/API hatası dönerse, görev "dosya yok" varsayımıyla devam etmeyecek; hata döndürüp kaynak dosyayı koruyacak!

### 🚨 Bulgu C: `isNewlyCreated` Bayrağı Yerine **"Yetkili Klasör İndeksi + İsim Rezervasyonu (Authoritative Folder Index + Reservation)"**
- **Birleştirilmiş Üstün Çözüm (`AuthoritativeFolderIndex`):**
  - Ayrı bir boolean bayrak yerine, **yeni yaratılan her klasör bellekte boş (`0 elemanlı`) ve `authoritative: true` (yetkili) bir dosya indeksiyle başlatılır!**
  - Böylece:
    1. Yeni yaratılan klasör için Drive API'ye **hiçbir `Files.List` / `Stat` sorgusu atılmaz (%100 Fast-Path hızı aynen korunur)**.
    2. Aynı aktarım oturumu içinde bir worker o klasöre `rapor.pdf` yazmaya başladığında indeks üzerinde `Pending` ➔ `Committed` rezervasyonu yapar. Saniyenin binde biri sonra başka bir worker aynı klasöre `rapor.pdf` veya `generateUniqueName` ile `rapor (1).pdf` yazmak isterse bunu bellek indeksinden **0 ms'de ve yarışsız (race-free)** olarak görür!

### 🚨 Bulgu D: Streaming Producer Kanal Kilitlenmesi (Deadlock)
- **Kesin Çözüm:** Tüm kanal gönderimleri her zaman `context` duyarlı `select` ile yapılacak:
  ```go
  select {
  case taskChan <- task:
  case <-ctx.Done():
      return ctx.Err()
  }
  ```

### 🚨 Bulgu E: Tüm Kaynaklarda Güvenli Boş Klasör Silme (`RemoveEmptyDir`) ve Yükleme Sonrası MD5 Doğrulaması
- **Kesin Çözüm:**
  1. `OpMove` sonunda kaynak klasör temizliği için **yalnızca klasör boşsa silen** `RemoveEmptyDir(ctx, path)` davranışı uygulanacak (`Local` için `os.Remove`, `SFTP` için `client.RemoveDirectory`, `GDrive` için alt öğe sayısı `0` kontrolü).
  2. Yerel ➔ Drive yüklemelerinde `io.TeeReader` ile akış sırasında yerel MD5 hesaplanacak ve `Files.Create`/`Files.Update` yanıtındaki `md5Checksum` + `size` ile karşılaştırılacak. Eşleşmezse hata döndürülecek ve kaynak dosya silinmeyecek!
  3. Kaynak dosya silinmeden hemen önce (`OpMove`) yerel dosyanın `Size` ve `ModTime` değerlerinin aktarım başındakiyle aynı olduğu kontrol edilecek (**TOCTOU koruması**).

### 🚨 Bulgu F: Veri Yarışı (`GetStatus` Data Race) ve Sorgu Kaçışı (`EscapeDriveQueryLiteral`)
- `operations.go:117` (`GetStatus`): `e.currentSpeedStr` okunurken `e.mu.Lock()` alınacak.
- `gdrive_source.go:195,521`: `strings.ReplaceAll(seg, "'", "\\'")` yerine `gdrive.EscapeDriveQueryLiteral` kullanılacak.

---

## 3. Değiştirilecek Dosyalar ve Uygulama Sırası

1. **`pkg/ncommander/gdrive_source.go`:**
   - `os.ErrNotExist` ayrımı, `resolveFileID` sayfalama (`NextPageToken`) ve `EscapeDriveQueryLiteral` düzeltmesi.
   - Path-segment **Singleflight** (`EnsureDirectory`) ve **Yetkili Klasör İndeksi (`folderFileIndex` + `Pending/Committed` isim rezervasyonu)**.
   - `Upload` içinde mükerrer `resolveFileID` çağrısının kaldırılması, `io.TeeReader` ile MD5 doğrulaması ve `RemoveEmptyDirectory` metodu.
2. **`pkg/ncommander/local_source.go`, `ftp_source.go`, `sftp_source.go`:**
   - Yerel hedefe yazmada atomik `.part` geçici dosya + `os.Rename` güvencesi ve `RemoveEmptyDirectory` (`os.Remove`).
3. **`pkg/ncommander/operations.go`:**
   - `StartTransfer` içinde **Streaming Producer-Consumer** mimarisi (`select` korumalı kanal, taramada 0 hedef API).
   - Özel dosya filtresi (`FIFO`, `Socket`, `Device`, `Symlink`) ve `os.SameFile` döngüsel dizin koruması.
   - `ConflictSkip` ve `ConflictNewerOnly` veri koruma düzeltmesi, TOCTOU kontrolü, `RemoveEmptyDirectory` temizliği ve `GetStatus()` data race düzeltmesi.
4. **`frontend/src/modules/tabNCommander.js` & `pkg/ncommander/operations_test.go`:**
   - Dinamik tarama/aktarım ilerleme çubuğu uyumu ve `-race` birim testleri.
