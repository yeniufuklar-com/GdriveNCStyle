# 📌 GDriveAynalama: Proje Yol Haritası ve Görev Takip Listesi (TODO)

Bu doküman, projenin 4 ana fazını ve alt görevlerini içerir. Faz 1 ve Faz 2 başarıyla tamamlanmış ve test edilmiştir. Faz 3 ve Faz 4 sıradaki geliştirme hedeflerini temsil eder.

---

## 🛠️ Faz 1: Acil & Kararlılık İyileştirmeleri (Kritik Öncelik) `[TAMAMLANDI ✅]`

- [x] **TODO-1.1:** `pkg/gdrive/auth.go` içerisindeki `http.HandleFunc` global çakışmasını `http.NewServeMux()` ile izole et ve olası program çökmesini engelle. *(Commit: `e5c629e`)*
- [x] **TODO-1.2:** OAuth tarayıcı onay akışına 3 dakikalık context timeout ekle; kullanıcı tarayıcıyı kapattığında arka yüzün sonsuza kadar askıda kalmasını önle. *(Commit: `9645a82`)*
- [x] **TODO-1.3:** `pkg/gdrive/sync.go` ve `upload.go` içerisindeki `sync:start` ve `upload:start` eventlerinin fırlatılma zamanını düzelt (işlem bitiminde progress barın anlık sıfırlanması sorununu çöz). *(Commit: `e642e12`)*
- [x] **TODO-1.4:** `logger.go`, `auth.go` (`token.json`, `credentials.json`) dosya yollarını `config.go` gibi `os.Executable()` mutlak dizinine bağla. *(Commit: `e551ee4`)*
- [x] **TODO-1.5:** Temel algoritmalara (`sanitizeFileName`, `sanitizePath`, `newer_only`, `smart_skip`, `keep_both`, `CalculateFileMD5`, Google Workspace MIME export) birim testleri (`*_test.go`) yazarak regresyon koruması sağla. *(Commit: `d5f37ce`)*

---

## ⚡ Faz 2: Performans ve Ağ Optimizasyonları (Orta Öncelik) `[TAMAMLANDI ✅]`

- [x] **TODO-2.1:** **Ayarlanabilir Worker ve Bant Genişliği Limiti:**
  - Ayarlar ekranına Eşzamanlı İş Parçacığı Sayısı (1 - 16) ve Maksimum İndirme/Yükleme Hızı (MB/s) slider'ı ekle. Token-Bucket tabanlı hız sınırlayıcı entegre et. *(Commit: `c7c3d10`)*
- [x] **TODO-2.2:** **Google Drive Exponential Backoff (Hata Toleransı):**
  - Drive API'den dönen HTTP 429 (Too Many Requests) ve 503 (Service Unavailable) hatalarında otomatik bekleme, Full Jitter ve üstel geri çekilme (backoff retry) mekanizması kur. *(Commit: `35517e1`)*
- [x] **TODO-2.3:** **Kaldığı Yerden Devam Etme (Resumable Upload):**
  - Büyük dosyalarda (100MB+) ağ kopması yaşandığında dosyanın baştan değil, son aktarılan parçadan (chunk) devam etmesini sağla (`googleapi.ChunkSize`, `ProgressUpdater`). *(Commit: `8bf14f3`)*
- [x] **TODO-2.4:** **Gmail Headless Edge/Chrome Worker Havuzu:**
  - Gmail e-posta gövdesini resme dönüştürürken 5 worker'ın aynı anda 5 ayrı Edge başlatması yerine tek bir dönüştürücü kuyruk mekanizması (`imageRenderMu`), 6 sn zaman aşımı ve Pure-Go fallback ile sistem kaynaklarını rahatlat. *(Commit: `f4ed0a1`)*

---

## 🎨 Faz 3: Kullanıcı Arayüzü & Deneyimi (UI / UX) `[SIRADAKİ HEDEF 🎯]`

- [x] **TODO-3.1: Sürükle & Bırak (Drag & Drop) Desteği:**
  - Windows Dosya Gezgini'nden klasör veya dosyaları doğrudan Yükleme Sekmesi'ne sürükleyip bırakarak listeye ekleme imkanı sağla (`options.DragAndDrop`, `OnFileDrop`, görsel drop zone). *(Commit: `600fc31`)*
- [x] **TODO-3.2: Masaüstü Sistem Tepsisi (System Tray) & Bildirimler:**
  - Uygulama simge durumuna küçültüldüğünde Windows Sistem Tepsisi'ne (saatin yanına) insin (`pkg/tray`, `Shell_NotifyIconW`, sağ tık menüsü, sol tık geri yükleme).
  - İndirme, yükleme veya Gmail ek kaydetme bittiğinde Windows yerel bildirim balonu (Toast Notification) göstersin. *(Commit: `TODO-3.2`)*
- [x] **TODO-3.3: Frontend Kod Modülerleştirmesi:**
  - `main.js` dosyasını sekme bazlı ES modüllerine bölerek kod okunabilirliğini ve yüklenme hızını artır (`modules/state.js`, `i18n.js`, `dialogs.js`, `logger.js`, `settings.js`, `tabDownload.js`, `tabUpload.js`, `tabCompare.js`, `tabGmail.js`, `driveTreeContextMenu.js`).
- [x] **TODO-3.4: Arama & Filtreleme Kutuları:**
  - Drive klasör ağacında, yüklenecekler listesinde, hedef Drive ağacında ve yerel klasör içeriği modalında Türkçe uyumlu, hiyerarşi korumalı hızlı arama/filtreleme kutuları ve sayaç rozetleri eklendi (`modules/filterUtils.js`).


---

## 🚀 Faz 4: Yeni Nesil Fonksiyonel Yenilikler (Vizyon Özellikleri) `[PLANLANDI 📋]`

- [ ] **TODO-4.1: Zamanlanmış Otomatik Senkronizasyon (Scheduler / Görev Zamanlayıcı):**
  - Kullanıcının belirleyeceği periyotlarda (örn. "Her gece saat 03:00'te" veya "Her 4 saatte bir") arka planda sessizce indirme, yükleme veya Gmail taraması yapma özelliği.
- [ ] **TODO-4.2: İki Yönlü Akıllı Eşitleme Sihirbazı (Bidirectional True Sync):**
  - Karşılaştırma sekmesinde tek tıkla hem Drive'daki yenilikleri yerele, hem yereldeki yenilikleri Drive'a aktaran akıllı iki yönlü ayna (mirror) motoru.
- [ ] **TODO-4.3: Güvenli Çöp Kutusu / Arşivleme Politikası:**
  - Silinen dosyaların tamamen kaybolmasını engellemek için yerelde veya Drive'da silinmesi gereken dosyaları özel bir `_Arsiv_Silinenler` klasörüne taşıma opsiyonu.
- [ ] **TODO-4.4: Raporlama ve Dışa Aktarma (Export):**
  - Tamamlanan senkronizasyon ve karşılaştırma sonuçlarını Excel (CSV) veya HTML/PDF raporu olarak dışa aktarabilme.
- [ ] **TODO-4.5: Google Drive Arama Sonuçlarında Birebir Karakter/Alt Metin Eşleşmesi (Exact Substring Post-Filtering):**
  - Drive API'nin token (kelime) bazlı arama kısıtını aşmak için, arama sonucunda dönen adayları Go arka yüzünde `strings.Contains` ile ikinci bir süzgeçten geçirme; `[2029-09-10]` gibi köşeli parantez, tire, özel karakter ve tam kelime öbeklerini harfi harfine filtreleme opsiyonu.

