# Plan: Dolu Klasör Silme + Silme Öncesi Uyarı (NCommander)

## Arka plan
- v2.4.2 (commit `419a3d3`, Task 1) `LocalFileSource.Delete` içinde `os.RemoveAll` → `os.Remove` yapıldı.
  Sonuç: Yerel panelde **dolu klasör silinemiyor** ("directory not empty").
- SFTP (`removeDirRecursive`) ve FTP (`RemoveDirRecur`) zaten özyinelemeli siliyor.
- Drive: `pkg/ncommander/gdrive_source.go:1395` — native dosyalar çöpe, **diğer her şey (klasörler dahil) `Files.Delete` ile KALICI siliniyor.** (Bkz. Adım 6.)
- UI (`frontend/src/modules/tabNCommander.js:2402` `performDelete`) yalnızca genel "N öğe silinsin mi?" onayı gösteriyor; klasör dolu mu bakmıyor. Windows/Linux farkı yok.

## Adım 1 — Backend: silme özeti
**Dosya:** yeni `pkg/ncommander/delete_summary.go`
```go
type DeleteSummary struct {
    Items        []DeleteItemSummary `json:"items"`
    TotalFiles   int   `json:"totalFiles"`
    TotalDirs    int   `json:"totalDirs"`
    TotalBytes   int64 `json:"totalBytes"`
    Truncated    bool  `json:"truncated"`   // limit aşıldı → "10.000+"
    HasNonEmpty  bool  `json:"hasNonEmpty"`
}
type DeleteItemSummary struct {
    Path string `json:"path"`; Name string `json:"name"`
    IsDir bool `json:"isDir"`; Files int `json:"files"`; Dirs int `json:"dirs"`
    Bytes int64 `json:"bytes"`; NonEmpty bool `json:"nonEmpty"`
}
func (m *Manager) DeleteSummary(ctx context.Context, sourceKind string, items []string, limit int) (*DeleteSummary, error)
```
- Kaynaktan bağımsız: `FileSource.Stat` + `FileSource.List` (source.go) ile BFS yürüyüş. Ek arayüz gerekmez.
- `limit` (öneri 10000) aşılınca dur, `Truncated=true`. `ctx` iptalini her listede kontrol et.
- Sembolik bağ olan klasörlere inme (FileEntry'de symlink bilgisi varsa kullan; yoksa yerel için `os.Lstat`).
- Drive için ilk seviye `List` yeterli olabilir (hız): `NonEmpty` kesin, sayılar "en az" olarak; ya da aynı limitle tam yürüyüş. Öneri: aynı BFS, limit 2000 (API kotası).

**Dosya:** `app.go` (`NCDelete` yanında, ~2778)
```go
func (a *App) NCDeleteSummary(sourceKind string, items []string) (*ncommander.DeleteSummary, error)
```
- 15 sn timeout'lu context. Sonra `wails generate module` → `frontend/wailsjs/go/main/App.{js,d.ts}`, `models.ts` güncellenir.

## Adım 2 — Yerel özyinelemeli silme (güvenli)
**Dosya:** `pkg/ncommander/local_source.go:266` `Delete`
```go
clean := filepath.Clean(path)
if isRootOrVolume(clean) || isProtectedSystemPath(clean) { return err }
fi, err := os.Lstat(clean)
if err != nil { return err }
if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() { return os.Remove(clean) } // bağın kendisi
return os.RemoveAll(clean) // Go RemoveAll içteki symlink'leri takip ETMEZ
```
- `ctx` iptali: istenirse `RemoveAll` yerine `filepath.WalkDir` ile alttan üste silme + her adımda `ctx.Err()` kontrolü (büyük ağaçlar için tercih edilir).

## Adım 3 — Korunan sistem yolları
**Dosya:** `local_source.go` içine `isProtectedSystemPath(clean string) bool`
- Windows: `%SystemRoot%` (C:\Windows), `C:\Program Files`, `C:\Program Files (x86)`, `C:\ProgramData`, `C:\Users`, kullanıcı profil kökü (`os.UserHomeDir()`).
- Linux/macOS: `/bin /boot /dev /etc /lib /lib64 /proc /root /sbin /sys /usr /var /home /opt`, `$HOME` kökü.
- Karşılaştırma: Windows'ta büyük/küçük harf duyarsız (`strings.EqualFold`), `filepath.Clean` sonrası. Yalnızca **tam eşleşme** reddedilir (alt klasörler silinebilir).
- `runtime.GOOS` ile ayır; testlerde fonksiyona OS parametresi verilebilir hale getir.

## Adım 4 — Frontend onay akışı
**Dosya:** `frontend/src/modules/tabNCommander.js` `performDelete`
1. `items` alındıktan sonra: `const summary = await callApp('NCDeleteSummary', panel.source, items)` (hata olursa → güvenli varsayım: dolu kabul et, genel uyarı + "içerik denetlenemedi" notu).
2. `summary.hasNonEmpty === false` → mevcut `nc_confirm_delete` onayı (değişmez).
3. `hasNonEmpty === true` → yeni uyarı (`showAppConfirm`, tehlike stili):
   - Tek klasör: `nc_confirm_delete_nonempty_single` → "'{name}' klasörü dolu: {files} dosya, {dirs} alt klasör ({size}). İçindekilerle birlikte KALICI olarak silinecek. Devam edilsin mi?"
   - Çoklu: `nc_confirm_delete_nonempty_multi` → "{count} öğe seçildi; bunlardan {nonEmpty} klasör dolu. Toplam {files} dosya, {dirs} alt klasör ({size}) silinecek. Devam edilsin mi?"
   - `truncated` ise sayılarda "{n}+" göster.
   - Drive için metinde "kalıcı" yerine kaynağa göre doğru ifade (Adım 6 kararına bağlı).
4. Özet sürerken kısa "Klasör içeriği denetleniyor…" göstergesi (`nc_delete_scanning`).
5. Boyut biçimlendirme için mevcut yardımcı (formatBytes vb.) kullanılsın.

## Adım 5 — i18n
`lang/lang_{tr,en,de,es,fr,ru,ar,el,fa}.json` + `frontend/src/modules/i18n.js` fallback'leri:
`nc_confirm_delete_nonempty_single`, `nc_confirm_delete_nonempty_multi`, `nc_delete_scanning`, `nc_delete_summary_failed`, `nc_delete_protected_path`.

## Adım 6 — (Karar gerekli) Drive klasör silme
Şu an Drive'da klasör/dosya `Files.Delete` ile kalıcı siliniyor. Öneri: tüm Drive silmelerini `Trashed: true` ile çöpe taşı (tutarlı + geri alınabilir). Yapılırsa onay metni Drive için "çöp kutusuna taşınacak" olur.

## Adım 7 — Testler
- `pkg/ncommander/local_source_test.go`:
  - dolu klasör (iç içe dosya + alt klasör) siliniyor
  - klasörün içindeki symlink'in **hedefi silinmiyor**
  - klasörün kendisi symlink ise yalnızca bağ siliniyor, hedef kalıyor
  - kök/volume ve korunan sistem yolları reddediliyor (Windows yolları için tablo testi)
- `pkg/ncommander/delete_summary_test.go`: sayımlar, `limit` → `Truncated`, ctx iptali, boş klasör `NonEmpty=false`, sahte FileSource ile.
- `app_*_test.go`: `NCDeleteSummary` bilinmeyen kaynak hatası.
- Frontend: `frontend/test_*.mjs` tarzında `performDelete` akışı (boş → eski onay, dolu → yeni onay, özet hatası → güvenli uyarı).
- `go test ./pkg/ncommander/... -race`.

## Adım 8 — Belgeler
- `CHANGELOG.md` (Unreleased): "Yerel panelde dolu klasör silme geri getirildi; dolu klasörler için içerik özetli uyarı; sistem klasörü koruması."
- `PROJECT_STATE.md` güncelle.

## Kapsam dışı / kurallar
- Sürüm artırma ve derleme YOK (AGENTS.md: önce kullanıcıya sürüm sorulur). Full build / kaynak Drive senkronu onaysız çalıştırılmaz.
- Çalışma ağacında paylaşım (sharing) özelliğine ait commit edilmemiş değişiklikler var; bu iş ayrı commit'te tutulmalı.
