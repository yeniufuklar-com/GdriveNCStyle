# GDriveTools & NCommander - Proje Kuralları ve Geliştirme Yönergeleri

## 📌 Sürüm Belirleme ve Derleme Kuralı (Zorunlu / Kalıcı)
- **Her derleme ve sürüm güncelleme işleminden önce kullanıcıya mutlaka hedef versiyon bilgisini sor:**
  - Kullanıcı açıkça bir sürüm numarası belirtmediği sürece otomatik sürüm artırma veya doğrudan derleme işlemi başlatma.
  - Derlemeden önce mevcut sürümü (örn. v2.0.21) ve önerilen sürümleri (Patch, Minor, Major veya özel versiyon numarası) kullanıcıya sorarak onayını al.

## 📌 Plan Onayı Kuralı (Zorunlu / Kalıcı)
- **Kullanıcıya plan onaylatılmadan işlem yapma:**
  - Projede herhangi bir kod değişikliği, mimari düzenleme veya derleme işlemine geçmeden önce mutlaka detaylı plan hazırla ve kullanıcıdan açık onay al.

## 📌 Derleme Sonrası Google Drive Senkronizasyon Kuralı (Zorunlu / Kalıcı)
- **Her derleme sonrasında derlenen programları Google Drive'a kopyala:**
  - Derleme tamamlandığında `build/bin/` altındaki tüm ikili dosyalar ve dağıtım paketleri, Google Drive üzerindeki karşılık gelen klasöre senkronize edilmelidir:
    - **Drive Klasör Yolu:** `GDriveTools/build/bin/`
    - **Drive Klasör ID:** `<DRIVE_BUILD_FOLDER_ID>`
  - Bu işlem için `scripts/sync_build_to_drive.sh` (veya `make sync-drive`) kullanılmalıdır.

