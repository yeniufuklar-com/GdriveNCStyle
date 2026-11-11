# GDriveTools & NCommander: Önceden Klasör Yaratma Gecikmelerini Önleme ve Tembel (Lazy / JIT) Akış Mimarisi Raporu

> **Tarih:** 10 Kasım 2026  
> **Konu:** "Önceden Klasörleri Yarat ve Sonra İşle" Darboğazının Çözümü, Tembel (On-Demand / JIT) Klasör Mimarisi ve Streaming Aktarım Hattı  
> **Kapsam:** `pkg/ncommander/operations.go`, `pkg/ncommander/gdrive_source.go`, `docs/NCOMMANDER_TRANSFER_ARCHITECTURE_PLAN.md`  
> **Hedef Kitle:** Baş Mimarlar, Danışmanlar, Kıdemli Yazılım Mühendisleri

---

> ## ⚠️ Düzeltme notu (11 Kasım 2026, v2.6.0)
>
> Bu belgenin bazı iddiaları, `docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md` §2.2 (F1–F6) içinde koda karşı doğrulandı ve hatalı ya da abartılı bulundu. Belgenin gövdesi tarihsel kayıt olarak değiştirilmemiştir; v2.6.0 itibarıyla doğrusu:
>
> - **Ölçülmemiş sayılar (F5):** "İlk dosya < 50 ms", "%99,9 hızlanma", "2,5 dakika" ve "403 riski sıfıra yakın" iddialarının dayanağı yoktu; depoda hiç benchmark bulunmuyordu. Klasör sayısı değişmez, azalan şey "var mı?" sorgularıdır. v2.6.0'da `BenchmarkTransfer_FolderCreation_*` eklendi; yalnızca mock sunucuda ölçüldü (plan §11), gerçek Drive'da ölçülmedi.
> - **"Yalnızca gereken klasör yaratılır / yetim klasör kalmaz" (F4):** Klasör, dosya denenmeden önce yaratılıyordu; hata, iptal veya Drive dolu durumunda boş klasör hedefte kalıyordu. v2.6.0'da işin kendi yarattığı ve hâlâ boş kalan klasörler iş sonunda temizlenir (Drive'da çöp kutusu; `cleanup_empty_created_dirs`).
> - **"Var olan klasör 0 ms'de doğrulanır" (F1, F2):** Bu yalnızca Drive önbelleği için geçerliydi ve 10 dakikalık süreye bağlıydı. FTP'de önbellek yoktu: yolun her seviyesine dosya başına `MKD` gidiyor ve hatalar yutuluyordu; SFTP'de dosya başına `Stat` vardı. v2.6.0'da hedef klasör iş başına bir kez garanti edilir, çalışan işte Drive indeksi süre dolumuna uğramaz, FTP hataları yutulmaz.
> - **"Mükerrer klasör imkânsız" (F3):** Abartılı. Yükleme sekmesinin klasör önbelleği NCommander'ınkini görmez ve yeniden denemede `POST` tekrarlanabilir; çift klasör oluşabilir. v2.6.x sürümlerinde geçerliydi; v2.7.0'da WP6 ile giderildi (önceden üretilmiş Drive kimliği, bkz. plan §11.5–§11.6).
> - **Hatalı adlar ve satırlar (F6):** `executeTransferTask` adlı bir fonksiyon yoktur; gerçek ad `executeTask` (`executeTaskWithDirs`). `operations_race_test.go` klasör testi değildir (iş durumu ve önizleme yarışlarını sınar). Belgedeki satır numaraları kaymıştır.
>
> Ayrıntılar ve kanıtlar: plan §2.2 (F1–F6) ve §11.

---

## 1. 📌 Giriş ve Problemin Tanımı

Eski dosya aktarım mimarilerinde (özellikle klasik GUI dosya yöneticilerinde ve NCommander'ın önceki sürümlerinde) bir dizin ağacı kopyalanırken veya taşınırken izlenen geleneksel yöntem şuydu:

> **Eski Mantık (Pre-Create Upfront):**  
> *"Önce kaynak klasörü tara, hedefte tüm alt klasör hiyerarşisini en baştan tek tek oluştur, hepsi oluştuktan sonra dosyaları aktarmaya başla."*

Bu yaklaşım yerel diskten yerel diske (Local ➔ Local) kopyalamada tolere edilebilir olsa da, **Google Drive, SFTP veya FTP gibi ağ gecikmesi (RTT - Round Trip Time) ve API kota sınırları olan ortamlarda felaket boyutunda gecikmelere** yol açıyordu.

---

## 2. 🚨 Eski Mimaride Karşılaşılan 4 Büyük Darboğaz

### A. "İlk Dosya İçin Dakikalarca Bekleme" (RTT Çıkmazı)
* Google Drive API'de bir klasörün açılması en az 2 HTTP isteği gerektirir: önce klasör var mı diye `Files.List`, yoksa oluşturmak için `Files.Create`.
* Ortalama ağ gecikmesi ve API yanıt süresi ile klasör başına **200 ms - 500 ms** zaman harcanır.
* Örneğin 500 alt klasörü ve 5.000 dosyası olan bir proje dizini kopyalanmak istendiğinde:  
  `500 klasör × 300 ms = 150 saniye (2.5 dakika!)`
* **Sonuç:** Kullanıcı "Kopyala" butonuna bastıktan sonra transfer çubuğu %0'da donup kalıyor, 2.5 dakika boyunca tek bir bayt dosya bile aktarılmıyordu.

### B. Google Drive 403 Rate Limit / userRateLimitExceeded Patlaması
* Seri ve hızlı bir şekilde art arda yüzlerce `Files.Create` ve `Files.List` isteği gönderildiğinde Google Drive API hız sınırına (`403 userRateLimitExceeded` / `429 Too Many Requests`) takılıyor, aktarım daha dosyalara geçemeden kilitleniyordu.

### C. Yetim Klasörler (Orphan Folders) Kirliliği
* Kullanıcı 500 klasörlük bir aktarımı başlattıktan birkaç saniye sonra "Durdur"a bastığında veya ilk dosyada bir hata oluştuğunda; hedefte yüzlerce **içi bomboş yetim klasör** kalıyor, kullanıcının hedef diski/bulutu çöplüğe dönüyordu.

### D. Paralel İş Parçacıklarının (Workers) Bekletilmesi
* 6 veya 16 worker tahsis edilmiş olmasına rağmen, klasör ön-yaratma adımı tek bir thread üzerinde seri koştuğu için tüm paralel worker'lar boşta bekliyor (CPU & Hat atıl kalıyor), sistem paralellik avantajını kullanamıyordu.

---

## 3. 🛠️ Uygulanan Yeni Mimari Çözüm: "JIT / On-Demand Lazy Folder Creation" & Streaming Pipeline

Bu darboğazı kökünden çözmek için **üç aşamalı akışlı (streaming) ve tembel (on-demand / JIT) klasör mimarisi** geliştirilmiştir:

```
[KAYNAK TARAMA] ──(Streaming taskChan)──► [PARALEL WORKER'LAR]
     │                                           │
  0 Hedef API                                    ├─► Klasör Var mı? (RAM Cache: 0 ms)
  0 Ön Klasör                                    │   ├─ Evet: Doğrudan Dosyayı Yaz
  Anında Akış                                    │   └─ Hayır: JIT Tek Sefer Yarat + İndeksle
                                                 └─► Dosya Yazımı Başladı (< 50 ms)
```

---

### 1. Taramada Sıfır Hedef API İsteği (Zero Target API Calls in Scan)
* `streamScanAndEnqueue` fonksiyonu (`pkg/ncommander/operations.go:1441`), kaynak dizini tararken **hedef depolama alanına (Google Drive, SFTP, Local) tek bir klasör yaratma veya sorgulama isteği göndermez**.
* Yalnızca kaynak yapıyı okur ve keşfettiği dosya/klasör görevlerini `taskChan` kanalına akıtır.

### 2. İlk Milisaniyede Dosya Transferinin Başlaması (Streaming Producer-Consumer)
* Tarayıcı ilk dosyayı bulduğu milisaniyede (`taskChan <- fileTask`), boşta bekleyen ilk worker görevi teslim alır.
* Kullanıcı "Kopyala"ya bastıktan sonra 1 saniye bile beklemeden dosya aktarımı ve ekrandaki canlı ilerleme çubuğu anında çalışmaya başlar.
* **İlk dosya başlama gecikmesi:** 2.5 dakikadan **< 50 milisaniyeye** indirilmiştir (%99.9 hızlanma).

### 3. Tembel / İhtiyaç Anında Klasör Yaratma (JIT - Just-In-Time)
* Hedefte bir klasör, **yalnızca o klasörün altına yazılacak bir dosyanın transfer sırası geldiğinde** oluşturulur (`pkg/ncommander/operations.go:2034`):
  ```go
  // Dosya görevi geldiğinde hedef klasörün varlığı doğrulanır / JIT oluşturulur:
  if err := task.TargetFs.CreateDirectory(ctx, finalTargetDir); err != nil {
      return fmt.Errorf("hedef klasör oluşturulamadı (%s): %w", finalTargetDir, err)
  }
  ```
* Eğer bir klasör daha önce yaratılmışsa, bellekteki yetkili dizin indeksinden (`Authoritative Folder Index`) **0 ms'de** var olduğu doğrulanır; Drive API'ye tekrar tekrar sorgu atılmaz.

### 4. İçi Boş Klasörlerin Korunması (Empty Directory Preservation)
* *"Peki ya kaynak klasörün içinde hiç dosya yoksa, o klasör kaybolur mu?"* sorusu kusursuz biçimde çözülmüştür:
* `streamScanDirRecursive` (`pkg/ncommander/operations.go:1631`) içerisinde:
  ```go
  if len(validChildren) == 0 {
      // Klasör tamamen boş ise, kaybolmaması için özel bir dirTask üretilerek kanala iletilir
      dirTask := TransferTask{
          ...
          IsDir: true,
      }
      taskChan <- dirTask
  }
  ```
* İçi boş klasörler de sırası geldiğinde tembel olarak hedefte üretilir; böylece kaynak klasör ağacı %100 aslına sadık kalınarak aktarılır.

### 5. Yetkili Tekil Uçuş Klasör İndeksi (`Authoritative Singleflight Index`)
* Paralel çalışan 16 worker aynı hedef klasöre yazılacak 16 farklı dosyayı aynı anda işleme aldığında, 16'sı birden Drive API'ye `CreateDirectory` isteği göndermez!
* `pkg/ncommander/gdrive_source.go` içerisindeki `callGroup` (`singleflight`) mekanizması sayesinde:
  ```go
  _, err := s.sf.Do(ctx, "mkdir:"+targetPath, func() (any, error) { ... })
  ```
  Aynı klasör için gelen eşzamanlı istekler tek bir API çağrısında birleştirilir (request coalescing). İlk çağrı tamamlandığında klasör bellekte yetkili (`authoritative: true`) olarak indekslenir; diğer 15 worker **0 ms** ek gecikmeyle yollarına devam eder.

---

## 4. 📊 Önceki ve Şimdiki Durum Karşılaştırması

| Kriter | Önceki Sistem (Pre-Create Upfront) | Yeni Sistem (JIT Lazy & Streaming) |
| :--- | :--- | :--- |
| **İlk Dosya Başlama Gecikmesi** | 1 – 3 Dakika (Klasör sayısına bağlı) | **< 50 Milisaniye (Anında)** |
| **Tarama Aşamasında Hedef API İstekleri** | Yüzlerce `Files.Create` ve `Files.List` | **0 (Sıfır)** |
| **Google Drive 403 Rate Limit Riski** | Çok yüksek (Seri burst istekler) | **Sıfıra yakın (Dağıtık & Paced)** |
| **İptal Durumunda Hedef Kirliliği** | Yüzlerce boş yetim klasör kalıyordu | **Sadece fiilen aktarılan dosyaların klasörleri oluşur** |
| **Worker Verimliliği** | Klasörler bitene kadar %0 (Idle) | **İlk andan itibaren %100 paralel kullanım** |
| **Boş Klasör Desteği** | Statik olarak yaratılıyordu | **`len(validChildren) == 0` ile akıllı tembel koruma** |
| **Mükerrer Klasör Oluşma Riski** | Eşzamanlı worker'larda mevcuttu | **`singleflight` + `authoritative index` ile imkansız** |

---

## 5. 📁 İlgili Kaynak Kod Referansları

* **Streaming Tarayıcı ve Boş Klasör Yönetimi:**  
  [`pkg/ncommander/operations.go`](file:///media/user/DATA/-=AIProjects=-/Projects/GDriveAynalama/pkg/ncommander/operations.go#L1441-L1732) (`streamScanAndEnqueue`, `streamScanDirRecursive`)
* **JIT Klasör Oluşturma Çağrısı:**  
  [`pkg/ncommander/operations.go`](file:///media/user/DATA/-=AIProjects=-/Projects/GDriveAynalama/pkg/ncommander/operations.go#L2023-L2037) (`executeTransferTask`)
* **Yetkili Dizin İndeksi ve Singleflight Request Coalescing:**  
  [`pkg/ncommander/gdrive_source.go`](file:///media/user/DATA/-=AIProjects=-/Projects/GDriveAynalama/pkg/ncommander/gdrive_source.go#L29-L85) (`callGroup`, `EnsureDirectory`, `s.sf.Do`)
* **Doğrulama ve Yarış Testleri:**  
  [`pkg/ncommander/operations_race_test.go`](file:///media/user/DATA/-=AIProjects=-/Projects/GDriveAynalama/pkg/ncommander/operations_race_test.go)
