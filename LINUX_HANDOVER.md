# 🤝 GDriveTools & NCommander - Linux Geçiş & Handover Özeti (v2.4.2)

> **Tarih:** 09 Kasım 2026  
> **Aktif Sürüm:** `v2.4.2`  
> **Uzak Depo (Git):** `https://github.com/yeniufuklar-com/GDriveAynalama.git`  
> **Varsayılan Dal:** `master` (Tam senkronize)

---

## 📌 1. Son Yapılan Geliştirmeler Özeti (v2.4.2)

1. **NCommander Mimari Sertleştirme (Görev 1-9):**
   * **Local Silme Güvenliği (R1):** `local_source.go` içindeki `os.RemoveAll` kaldırılarak `isRootOrVolume` ve güvenli `os.Remove` mekanizmasına geçildi.
   * **Drive Sunucu Tarafı Kopya/Taşıma (R2):** Üzerine yazma durumlarında mükerrer dosya oluşumu ve hatalı yedek akışlar (`ErrSourceCleanupFailed`) engellendi.
   * **Google Workspace Dosyaları Çöp Kutusu (R3):** Docs, Sheets, Slides taşınırken silinmek yerine `Trashed: true` ile Drive çöp kutusuna alınması sağlandı.
   * **Goroutine Defer Yarış Durumu (R4):** `finishLocked()` atomik motor temizliği ile `defer` yarış durumu kapatıldı.
   * **Önizleme Akışı Senkronizasyonu (R5):** `recordStreamPreviewItem` veri yarışları giderildi.
   * **Thread-Safe Servis Erişimi (R6):** 15 metodun tamamında `s.Service()` thread-safe getter yapısına geçildi.
   * **Atomik Listeleme İndeksi (R7):** Sayfalama bitmeden indeks kaydedilmiyor, bekleyen rezervasyonlar korunuyor.
   * **Case-Sensitive Drive İndeksi (R8):** `strings.ToLower` kaldırılarak `Photos` ve `photos` bağımsız hale getirildi; belirsizlikte `ErrAmbiguous` yönetimi kuruldu.
   * **Benzersiz İsim Rezervasyonu (R9):** `NameReserver` arayüzü ile paralel worker'ların aynı `(1)` adını seçme yarışı kapatıldı.
2. **Test & Kalite Güvencesi:**
   * 143 test fonksiyonu, 235+ assertion ile `go test -v -race ./pkg/ncommander/...` altında **%100 PASS (0 Data Race)** ile mühürlendi.
   * `teamwork_victory_auditor` tarafından bağımsız adli inceleme sonucunda **`VICTORY CONFIRMED`** kararı verildi.
3. **Windows Derlemesi:**
   * `build_full.bat` ve `build_full.ps1` betiklerine NSIS otomatik tespit ve UTF-8 BOM düzeltmesi uygulandı.
   * Windows binary ve setup paketleri v2.4.2 olarak başarıyla derlendi.
4. **Linux Derleme Betiği Hazırlandı:**
   * Kök dizine tüm paketleme tiplerini tek seferde üreten **`build_linux_all.sh`** eklendi.

---

## 🚀 2. Linux Tarafında Hızlı Başlangıç (Quickstart)

Linux terminalinizi açıp projeyi çekin ve derleyin:

```bash
# 1. Projeyi güncelleyin (veya klonlayın)
git pull origin master

# 2. Linux bağımlılıklarını kontrol edin (Ubuntu / Mint / Debian)
sudo apt update
sudo apt install -y golang nodejs npm libgtk-3-dev libwebkit2gtk-4.1-dev

# 3. Tüm 3 Linux paket tipini tek komutla derleyin (Binary + .deb + .AppImage):
bash build_linux_all.sh
```

### Derleme Çıktıları (`build/bin/` altında oluşur):
1. **ELF Binary:** `build/bin/GDriveTools` (Doğrudan `./build/bin/GDriveTools` ile çalıştırılabilir)
2. **Debian Paketi:** `build/bin/GDriveTools_2.4.2_amd64.deb` (`sudo dpkg -i ...` ile kurulabilir)
3. **Portable AppImage:** `build/bin/GDriveTools_2.4.2_x86_64.AppImage` (Çift tıklanarak her Linux'ta çalışır)

---

## 🧪 3. Linux'ta Test Komutları

```bash
# NCommander testlerini yarış durumu denetimiyle koşturmak için:
go test -v -race ./pkg/ncommander/...

# Statik kod analizi:
go vet ./...
```

---

## ⚠️ 4. Kritik Kurallar (AGENTS.md Hatırlatması)

* Yeni bir derleme ve sürüm yükseltme öncesinde kullanıcıya mutlaka hedef versiyon bilgisini sorun.
* Kod değişikliği veya mimari düzenlemeye geçmeden önce detaylı plan hazırlayıp onay alın.
* Derleme sonrası `sync_build_to_drive.sh` ile `build/bin/` çıktılarının Google Drive'a senkronizasyonunu sağlayın.
