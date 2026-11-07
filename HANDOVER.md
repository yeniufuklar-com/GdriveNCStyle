# GDriveTools (GDrive Araçları) - Devir Teslim & Handover Dokümanı (v2.2.2)

> **Tarih:** 07 Kasım 2026  
> **Aktif Sürüm:** `v2.2.2`  
> **Hedef Platformlar:** Linux (`linux/amd64`), Windows (`windows/amd64`), Android (Capacitor)  
> **Varsayılan Git Dalı:** `master` (GitHub ile tam senkronize)

---

## 1. 📌 Yönetici Özeti (Executive Summary)

Bu proje; Google Drive API v3, Gmail API v1, yerel dosya sistemleri, FTP ve SFTP arasında yüksek performanslı, çift panelli (Norton/Total Commander tarzı) ve çok kanallı bir dosya aktarım ve senkronizasyon masaüstü/mobil uygulamasıdır.

Bu oturumda mimari açıdan 3 büyük kilometre taşı başarıyla tamamlanmış, kapsamlı birim ve yarış (-race) testlerinden geçirilmiş, bağımsız Claude denetimi ile doğrulanmış ve **v2.2.2** sürümü olarak hem yerel hem de uzak GitHub deposuna (`origin/master`) push edilmiştir.

---

## 2. 🚀 Tamamlanan Mimari ve Fonksiyonel Kilometre Taşları

### A. v2.0 Streaming TransferEngine & Veri Kaybı Önleme Mimarisi (v2.2.0)
- **Tekil Uçuş Yetkili Klasör Dizini (Authoritative Singleflight Folder Index):** Google Drive'da paralel worker'ların aynı klasörü mükerrer oluşturmasını engelleyen `singleflight.Group` + RAM index mimarisi (`pkg/ncommander/gdrive_source.go`).
- **Fail-Closed Stat Sözleşmesi:** Ağ/API hatalarında dosyanın "yok" varsayılmasını engelleyen, kesin hata fırlatan `Stat()` mekanizması.
- **Güvenli Taşıma (OpMove) & Çift Doğrulama:** Buluta yükleme tamamlandıktan sonra MD5 hash veya dosya boyutu doğrulanmadan kaynak yerel dosya asla silinmez.
- **Atomik Yerel İndirme:** İndirmeler `.gdrivetools-tmp-*` uzantılı geçici dosyaya yapılır, başarıyla tamamlanınca atomik `os.Rename` ile nihai hedefe taşınır.
- **Boş Klasör Temizliği (`RemoveEmptyDirectory`):** Taşıma sonrasında kaynak dizin ağacındaki boş klasörler güvenli bir şekilde temizlenir.

### B. Canlı İlerleme, Tarayıcı Kuyruğu ve UI/UX İyileştirmeleri (v2.2.1)
- **Unblocked Scanner Queue:** Ön tarama kuyruk kapasitesi `4096`'dan `131072`'ye çıkarılarak büyük dizin ağaçlarında toplam dosya sayısı ve megabayt bilgisi anında keşfedilir.
- **Hibrit Yüzde (%) ve Canlı MB Hesaplama:** Tarama devam ederken ve dosyalar aktarılırken progress bar gerçek durumu canlı ve gecikmesiz yansıtır.
- **Canlı Konsol `#sync-status` Rozeti:** NCommander operasyonları sırasında alt durum rozeti ("İşlem durduruldu" gibi eski mesajlar yerine) aktif operasyon durumunu, worker sayısını ve aktarım tipini dinamik olarak gösterir.
- **Linux Sürücü Butonları Etiketleme:** `/m`, `/h` gibi belirsiz kısaltmalar yerine `/ (Kök)`, `🏠 user`, `💾 DATA` gibi kullanıcı dostu etiketler gösterilir.

### C. 10 Gbps Yüksek Hız & Çoklu İş Parçacığı Ölçekleme (v2.2.2)
- **Kilit-Serbest (Lock-Free) Sınırsız Hız:** Hız limiti kapatıldığında (`MaxSpeedMBps == 0`) mutex veya sayaç maliyetine girmeyen kilit-serbest doğrudan geçiş.
- **Hafıza Havuzları (`sync.Pool`):** Transfer ve tampon kopyalamalarda GC yükünü önlemek için 1 MB'lık dinamik `sync.Pool` bellek havuzu.
- **Ölçeklenebilir Worker & Parçalı Yükleme:** Worker sayısı 32'ye kadar dinamik seçilebilir; 512 MB bellek bütçesi dahilinde 64 MB'a kadar uyarlanabilir Google Drive resumable chunk boyutu.
- **Yüksek Hızlı HTTP Taşıma Katmanı:** `MaxIdleConns: 256`, `MaxIdleConnsPerHost: 128` ile 10 Gbps hatları doyurabilen ağ soketi havuzu.
- **Dinamik Hız Denetleyicisi:** Arayüzde `0 - 10.000 MB/s` arası logaritmik/parçalı kaydırıcı (slider) ve doğrudan tıklanabilir sayısal giriş kutusu; transfer sırasında anında canlı hız ayarı (`SetMaxSpeedMBps`).

---

## 3. 🧪 Kalite Güvencesi ve Test Raporu

Tüm değişiklikler tam kapsamlı testlerle doğrulanmıştır:

| Test Paketi | Komut | Durum |
| :--- | :--- | :--- |
| **Go Backend Unit & Race Tests** | `go test -race -count=1 ./pkg/...` | **%100 PASS** (0 Race Condition) |
| **Frontend Regresyon & Güvenlik** | `npm --prefix frontend run test:regression` | **%100 PASS** (13 Test Paketi) |
| **Statik Analiz** | `go vet ./...` | **%100 Temiz** |

---

## 4. 📂 Git Durumu ve Depo Yapısı

- **Master Dalı:** `origin/master` (Commit: `a001fe2`)
- **Özellik Dalı:** `origin/feat/nc-streaming-transfer` (Merged to `master`)
- **Etiket (Release Tag):** `v2.2.2`
- **Yedek Dalı:** `origin/backup/v2.1.1-stable`
- **Çalışma Ağacı:** Temiz (`working tree clean`). Hassas kullanıcı dosyaları (`credentials.json`, `tokens/`, `config.json`) `.gitignore` altında korunmaktadır.

---

## 5. 🏗️ Dağıtım ve Kurulum Paketleri

`build/bin/` altında derlenen paketler:
- **Windows Kurulum (.exe):** `build/bin/GDriveTools-x64-setup.exe` (11 MB)
- **Windows MSI (.msi):** `build/bin/GDriveTools_2.2.2_x64.msi` (8.9 MB)
- **Windows Portable (.zip):** `build/bin/GDriveTools-v2.2.2-portable-windows-amd64.zip` (8.4 MB)
- **Linux Binary:** `build/bin/GDriveTools` (22 MB)

---

## 6. ⚠️ Gelecek Geliştiriciler / AI Asistanlar İçin Kritik Kurallar

1. **Sürüm Belirleme ve Derleme Kuralı (AGENTS.md):**
   - Kullanıcı açıkça bir sürüm numarası belirtmediği sürece **asla otomatik sürüm artırma veya doğrudan build işlemi başlatmayın**.
   - Derlemeden önce mevcut sürümü ve önerilen sürümü kullanıcıya sorarak onayını alın.
2. **Hassas Dosya İzolasyonu:**
   - Dışarıya dosya sunarken veya link oluştururken asla doğrudan `build/bin/` dizinini HTTP sunucusuna açmayın; hassas jetonlar (`tokens/`, `credentials.json`) sızmaması için `/tmp/` altında izole release klasörü kullanın.
3. **Sandbox Kullanımı:**
   - Komutları öncelikle varsayılan sanal alanda (`BypassSandbox: false`) çalıştırın; yalnızca ağ veya dış dosya sistemi erişimi gerektiğinde kullanıcı onayıyla `BypassSandbox: true` kullanın.
