# Değişiklik Günlüğü (Changelog)

Bu projedeki tüm önemli değişiklikler bu dosyada belgelenecektir.
Format [Keep a Changelog](https://keepachangelog.com/tr/1.0.0/) standardına ve [SemVer](https://semver.org/lang/tr/) sürümleme modeline dayanır.

---

## [1.0.0] - 2026-09-06

### Eklendi
- **Google Drive İndirme Motoru:** Çok seviyeli klasör ağacı, "Topmost Checked Node" hiyerarşik hedef seçimi, özyinelemeli (recursive) indirme ve sayfalama optimizasyonu (`PageSize=1000`).
- **5 Seviyeli Çakışma Yönetimi:** `smart_skip`, `newer_only`, `always_overwrite`, `keep_both` ve `md5_verify` indirme/yükleme politikaları.
- **Lokalden Drive'a Yükleme:** Sürükle-bırak (Drag & Drop) desteği, klasör yapısını koruyarak Drive'a yükleme, Google Workspace doküman türü dönüşümleri.
- **Karşılaştırma & Fark Analizi:** Yerel dizin ile Drive klasörü arasında boyut, MD5 hash ve tarih bazlı fark analizi.
- **Gmail Ek Kaydedici:** E-posta eklerini yerel diske otomatik indirme, e-posta gövdesi görselleştirme ve dinamik CPU iş parçacığı (worker) havuzu.
- **Sistem Tepsisi (Tray):** Arka planda sessiz çalışma, küçültme ve Windows bildirim entegrasyonu.
- **Sürüm ve CI/CD Otomasyonu:** Tek komutla sürüm artırma (`scripts/bump_version.ps1`), GitHub Actions otomatik Windows derleme hattı (`.github/workflows/ci.yml`) ve otomatik dağıtım (`.github/workflows/release.yml`).

### Güvenlik & Optimizasyon
- OAuth 2.0 PKCE / Rastgele CSRF State token güvenliği ve dinamik yerel port seçimi.
- Google Drive sorgularında tek tırnak ve ters eğik çizgi enjeksiyon koruması (`EscapeDriveQueryLiteral`).
- Göreli yol (`..`) traversal koruması ve Windows yasaklı karakter temizleme (`SanitizeFileName`, `SanitizePath`).
- Bellek içi atomik durum yönetimi (`sync/atomic`) ile sıfır disk I/O tepsi döngüsü.
- DOM manipülasyonlarında XSS koruması (`escapeHtml`).
