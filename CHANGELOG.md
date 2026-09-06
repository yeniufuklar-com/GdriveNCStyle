# Değişiklik Günlüğü (Changelog)

Bu projedeki tüm önemli değişiklikler bu dosyada belgelenecektir.
Format [Keep a Changelog](https://keepachangelog.com/tr/1.0.0/) standardına ve [SemVer](https://semver.org/lang/tr/) sürümleme modeline dayanır.

---

## [Unreleased]

## [1.2.041] - 2026-09-06

### Değiştirildi (Changed)
- Sürüm v1.2.041 yayınlandı.

## [1.0.0] - 2026-09-06

### Eklendi (Added)
- **Google Drive İndirme Motoru:** Çok seviyeli klasör ağacı, "Topmost Checked Node" hiyerarşik hedef seçimi, özyinelemeli (recursive) indirme ve sayfalama optimizasyonu (`PageSize=1000`).
- **5 Seviyeli Çakışma Yönetimi:** `smart_skip`, `newer_only`, `always_overwrite`, `keep_both` ve `md5_verify` indirme/yükleme politikaları.
- **Lokalden Drive'a Yükleme:** Sürükle-bırak (Drag & Drop) desteği, klasör yapısını koruyarak Drive'a yükleme, Google Workspace doküman türü dönüşümleri.
- **Karşılaştırma & Fark Analizi:** Yerel dizin ile Drive klasörü arasında boyut, MD5 hash ve tarih bazlı fark analizi.
- **Gmail Ek Kaydedici:** E-posta eklerini yerel diske otomatik indirme, e-posta gövdesi görselleştirme ve dinamik CPU iş parçacığı (worker) havuzu.
- **Sistem Tepsisi (Tray):** Arka planda sessiz çalışma, küçültme ve Windows bildirim entegrasyonu.
- **Sürüm ve Dağıtım Otomasyonu:** Conventional Commits tabanlı akıllı sürüm hesaplama ve tek komutla sürüm artırma (`scripts/bump_version.ps1`), otomatik GitHub Actions Windows derleme ve release iş akışı (`.github/workflows/release.yml`).

### Güvenlik ve Kararlılık
- OAuth 2.0 PKCE / Rastgele CSRF State token güvenliği ve dinamik yerel port seçimi.
- Google Drive sorgularında tek tırnak ve ters eğik çizgi enjeksiyon koruması (`EscapeDriveQueryLiteral`).
- Göreli yol (`..`) traversal koruması ve Windows yasaklı karakter temizleme (`SanitizeFileName`, `SanitizePath`).
- Bellek içi atomik durum yönetimi (`sync/atomic`) ile sıfır disk I/O tepsi döngüsü.
- DOM manipülasyonlarında XSS koruması (`escapeHtml`).
