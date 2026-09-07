# Değişiklik Günlüğü (Changelog)

Bu projedeki tüm önemli değişiklikler bu dosyada belgelenecektir.
Format [Keep a Changelog](https://keepachangelog.com/tr/1.0.0/) standardına ve [SemVer](https://semver.org/lang/tr/) sürümleme modeline dayanır.

---

## [Unreleased]

## [1.4.0] - 2026-09-07

### Added
- feat(release): Conventional Commits akilli surumleme ve hibrit yukseltme komutlari eklendi
- feat(release): SemVer surum yonetimi, CHANGELOG ve GitHub Actions release is akisi eklendi
- feat(logger): add log rotation, 14-day retention, 10MB size capping, and level filtering

### Fixed
- fix(perf): autoSaveConfig fonksiyonuna 300ms debounce ekleyerek disk I/O ve IPC firtinasini onle
- fix(i18n): fallbackTranslations nesnesini tum 108 anahtarla esitle ve UI ham anahtar riskini onle
- fix(concurrency): isAppMinimized alanini atomic.Bool yaparak veri yarisini (Data Race) onle
- fix(release): bump_version.ps1 regex kaliplarini ve index.html / wails.json basliklarini v1.3.0 ile senkronize et
- fix(tray): tray_stub.go alanlarini ve loword yardimcisini Linux testleri icin uyumlu hale getir
- fix(i18n): dil secim kutusuna anlik degisim dinleyicisi eklendi ve tum dil sozlukleri 108 anahtara esitlendi
- fix(ui): frontend state.js ve index.html icindeki surum basligini senkronize et


## [1.3.0] - 2026-09-06
### Eklendi (Added)
- feat(release): Conventional Commits akilli surumleme ve hibrit yukseltme komutlari eklendi
- feat(release): SemVer surum yonetimi, CHANGELOG ve GitHub Actions release is akisi eklendi
- feat(logger): add log rotation, 14-day retention, 10MB size capping, and level filtering
- feat(download): add persistent download targets basket list
- feat(ui): implement TODO-3.4 quick search and filter boxes for trees and lists

### Düzeltildi (Fixed)
- fix(i18n): dil secim kutusuna anlik degisim dinleyicisi eklendi ve tum dil sozlukleri 108 anahtara esitlendi
- fix(ui): frontend state.js ve index.html icindeki surum basligini senkronize et
- fix(frontend): implement deterministic topmost-checked tree selection architecture and align window title
- fix(frontend): resolve tree selector class typo and keep direct children in download targets
- fix(frontend): harmonize folder selection in download tree to keep only parent folder in targets
- fix(security): address OWASP vulnerabilities (OAuth CSRF, XSS, query injection, symlink loop, file permissions)
- fix(ui): use full names with dynamic width and CSS text-overflow ellipsis
- fix(search): implement deep recursive search for Drive trees, upload paths, and modal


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
