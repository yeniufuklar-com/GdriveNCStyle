# Ortak Fark Listesi — Uygulama Planı

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** NCommander (F9) ve Karşılaştırma sekmesinin tek bir arka uç motoruyla, alt klasörler dahil fark listesi üretmesi ve kopyala/taşı/sil işlemlerinin yalnızca bu listeye, NC kuyruğu üzerinden, güvenli biçimde uygulanması.

**Architecture:** `pkg/ncommander` içine yeni `diff_*.go` dosyaları: kaynak türüne göre ağaç tarayıcıları → saf `BuildDiff` → `Manager` içinde tek etkin `DiffSet` deposu (kilitler, seçim, eskime). İşler mevcut `TransferEngine` kuyruğuna girer; kuyruk öğe başına göreli hedef, anlık görüntü doğrulaması ve yeni `delete` iş türü kazanır. Ön yüzde paylaşılan `diffList.js` modülü iki sekmeye aynı onay penceresini ve API'yi verir.

**Tech Stack:** Go 1.27 (Wails v2.15), modernc.org/sqlite, google.golang.org/api/drive/v3, düz ES modülleri (Vite), Node test betikleri (`frontend/test_*.mjs`).

**Spec:** `docs/superpowers/specs/2026-12-15-ortak-fark-listesi-design.md` — her görev bu belgeyi de okur; § numaraları ona aittir.

## Global Constraints

- Dal: `gdrive-saas`. Her görev kendi commit'iyle biter; **push yok**, derleme yok (AGENTS.md: derlemeden önce sürüm kullanıcıya sorulur).
- Sabitler tek yerde (`pkg/ncommander/diff_model.go`): `DiffMtimeTolerance = 2 * time.Second`, `DiffFTPMtimeTolerance = 60 * time.Second`, `DiffConflictWindow = 10 * time.Second`.
- İşlem yapılabilir durumlar yalnızca `left_only`, `right_only`, `modified`, `conflict`. `name_conflict`, `unknown`, `uncomparable`, `duplicate` ve bunların **iki taraftaki** alt ağaçları hiçbir işe giremez (§7.2, §7.3 kural 4).
- Yerel silme → işletim sistemi çöpü (`LocalFileSource.Trash`); Drive silme → Drive çöpü (`GDriveFileSource.Delete`); FTP/SFTP/NCShare → kalıcı.
- Mevcut korumalar değişmez: korunan sistem yolları, kök/birim silme yasağı, Drive kökü/sanal klasörler, taşımada boyut+MD5 doğrulaması, "tainted" klasörlerin korunması.
- Yeni log mesajları `i18n.Tf("log_diff_NNN", "<Türkçe metin>", ...)`; yeni arayüz metinleri `t('diff_…', '<Türkçe>')` / `tf(...)`; 9 dil (`lang/lang_{ar,de,el,en,es,fa,fr,ru,tr}.json`) Görev 13'te doldurulur. fmt yer tutucuları Türkçe metinle aynı olmalı (`langfiles_test.go` denetler).
- Ad karşılaştırmaları Unicode NFC'ye normalize edilmiş adlarla yapılır (`golang.org/x/text/unicode/norm`; go.mod'da yoksa eklenir).
- Göreli yollar her zaman `/` ayraçlı, baştaki/sondaki `/` olmadan; kök `""`.
- Ön yüze giden tüm yeni Go tiplerinin JSON alan adları snake_case'tir (`DiffJobPreview.SameFilesUntouched` → `same_files_untouched`, `DiffSetView.ProfileName` → `profile_name` vb.); ön yüz kodu ve testleri bu adları kullanır.
- Var olan testler kırılmaz: `go test -count=1 ./...` ve `npm --prefix frontend run test:regression`.
- Wails bağlamaları her arka uç API değişikliğinden sonra `wails generate module` ile yeniden üretilir ve commit'e eklenir (`frontend/wailsjs/go/main/App.{js,d.ts}`, `frontend/wailsjs/go/models.ts`).

## Review Focus

1. **Türkçe/Unicode adlar:** macOS/NCShare'den gelen NFD `café` ile yerel NFC `café` aynı dosya sayılmalı; `İ/ı` gibi Türkçe harfler yalnızca büyük/küçük harf farkıysa `name_conflict` olmalı, asla iki ayrı "yalnızca bir tarafta" öğesi değil. → Görev 4 testleri.
2. **Tarama sırasında çıkarılan/takılan USB veya kopan ağ:** klasör zaman aşımına uğrarsa `unknown` olmalı, karşı taraf silme adayı olmamalı. → Görev 2 testi (bloklanan sahte kaynak).
3. **FTP saat dilimi kayması:** sunucu yerel saatini UTC gibi bildirir; boyutu eşit ve tarih farkı tam saat katı (±60 sn) olan dosyalar `same` sayılmalı (yoksa her şey "değişmiş" görünür). → Görev 1 testi.
4. **Çok büyük ağaç (100 bin+ dosya):** `BuildDiff` 100 000 girdide 3 sn altında; panel işaretleri klasör başına istenir, Karşılaştırma sekmesi sayfalı (500'lük) okur — arayüz donmamalı. → Görev 4 testi, Görev 8/12 API tasarımı.
5. **Windows yol ayracı ve sürücü harfi:** `C:\Veri\a\b.txt` kökü `C:\Veri` olan taramada `a/b.txt` olmalı; işte hedef yol yine Windows ayracıyla kurulmalı. → Görev 2 testi (`relPathFor` saf fonksiyonu), Görev 5 testi (`itemTargetDir`).

## Execution routing (orchestration)

Ana döngü (bu oturum) her görev için bir alt ajan çalıştırır, sonucu diff ve test çıktısıyla denetler, sonra sıradakine geçer. Alt ajan bir görevde iki denemede başarısız olursa ya da denetimde ciddi sorun çıkarsa **ana döngü görevi devralır ve kendisi kodlar** (kullanıcı onayı, 2026-12-15).

| Görev | Model | Neden |
|---|---|---|
| 1 Model + kurallar | sonnet | Saf, tablo tanımlı |
| 2 Genel tarayıcı | opus | Eşzamanlılık, zaman aşımı, hata yayılımı |
| 3 Drive tarayıcısı | opus | Drive API, mükerrer/kısayol/Doküman |
| 4 BuildDiff | opus | Projenin çekirdeği, güvenlik kuralları |
| 5 Kuyruk: göreli hedef + anlık görüntü | opus | Kuyruk motoruna dokunur |
| 6 Yeniden doğrulama + klasör temizliği | opus | Veri güvenliği |
| 7 Silme iş türü | opus | Kalıcı kuyruk, devam ettirme |
| 8 Depo, kilit, iş üretimi, App bağlamaları | opus | Bütünleştirme |
| 9 NCShare düzeltmeleri | sonnet | Dar kapsam |
| 10 diffList.js ortak ön yüz | sonnet | Sıkı tanımlı |
| 11 NC sekmesi entegrasyonu | opus | 8 bin satırlık dosya |
| 12 Karşılaştırma sekmesi | opus | Yeniden yazım |
| 13 Dil dosyaları | sonnet | Toplu çeviri |
| 14 Eski kodun temizliği + uçtan uca test | sonnet → final branch review opus | |

---

### Task 1: Fark modeli ve karşılaştırma kuralları

**Files:**
- Create: `pkg/ncommander/diff_model.go`, `pkg/ncommander/diff_rules.go`
- Test: `pkg/ncommander/diff_rules_test.go`

**Interfaces:**
- Produces (diff_model.go):
  - `type DiffStatus string` sabitleri: `DiffLeftOnly="left_only"`, `DiffRightOnly="right_only"`, `DiffModified="modified"`, `DiffConflict="conflict"`, `DiffNameConflict="name_conflict"`, `DiffUnknown="unknown"`, `DiffUncomparable="uncomparable"`, `DiffDuplicate="duplicate"`; `func (s DiffStatus) Actionable() bool`.
  - `type DiffSide string` (`DiffSideLeft="left"`, `DiffSideRight="right"`), `func (s DiffSide) Other() DiffSide`.
  - `type DiffMeta struct { FullPath string; IsDir bool; Size int64; Mtime *time.Time; Md5, DriveID, MimeType string }` (json: `full_path,is_dir,size,mtime,md5,drive_id,mime_type`).
  - `type DiffItem struct { RelPath, Name string; IsDir bool; Status DiffStatus; NewerSide string; Left, Right *DiffMeta; SubtreeFiles, SubtreeDirs, SubtreeBytes int64; LockedBy string }` (json snake_case; `LockedBy` → `locked_by,omitempty`). `NewerSide` ∈ `left|right|equal|unknown`.
  - `type DiffRoot struct { SourceKind, RootPath, Display string }`.
  - `type DiffSummary struct { Counts map[DiffStatus]int64; Bytes map[DiffStatus]int64; SameFiles, SameDirs, Skipped, UnreadableDirs int64 }`.
  - `type DiffState string`: `scanning|ready|stale|cancelled|failed`.
  - `type ScanError struct { Side DiffSide; RelPath, Message string }`.
  - `type DiffOptions struct { ContentVerify bool }`.
  - `type DiffSet struct { ID string; CreatedAt time.Time; Left, Right DiffRoot; Profile CompareProfile; Options DiffOptions; Items []DiffItem; Summary DiffSummary; State DiffState; ScanErrors []ScanError; SameFilesPerDir map[DiffSide]map[string]int64; ChildCount map[DiffSide]map[string]int64 }` — son iki alan `json:"-"`; `SameFilesPerDir[side][relDir]` = o klasörün doğrudan altındaki aynı dosya sayısı; `ChildCount[side][relDir]` = o taraftaki doğrudan çocuk sayısı.
  - Sabitler: Global Constraints'teki üç süre.
- Produces (diff_rules.go):
  - `type CompareProfile struct { Name string; MtimeTolerance time.Duration; Md5BothSides bool; LocalMd5OnMtimeMismatch bool; FTPHourShift bool }`.
  - `func ProfileFor(left, right FileSourceKind, opts DiffOptions) CompareProfile` — §9 tablosu: herhangi biri FTP → `ftp` (60 sn, `FTPHourShift=true`); iki taraf da `gdrive`/`gdrive_link` → `drive` (`Md5BothSides`); bir taraf yerel, diğeri Drive → `local_drive` (`LocalMd5OnMtimeMismatch=true`); herhangi biri SFTP → `sftp`; NCShare↔Drive → `ncshare_drive` (MD5 yok); diğer → `strict`. `opts.ContentVerify` yalnızca `strict` (yerel↔yerel) ve `local_drive`'da etkili: `Name` aynı kalır, BuildDiff boyutu eşit tüm dosyalar için MD5 ister.
  - `type FileFacts struct { Size int64; Mtime *time.Time; Md5 string }`
  - `func ClassifyFile(l, r FileFacts, p CompareProfile) (status DiffStatus, newer string, needMd5 bool)` — `status==""` "aynı" demek; `needMd5=true` dönerse çağıran yerel MD5'i hesaplayıp `ResolveWithMd5` çağırır.
  - `func ResolveWithMd5(l, r FileFacts, localMd5, driveMd5 string) (DiffStatus, string)`.

- [ ] **Step 1: Write the failing tests** (`diff_rules_test.go`, tablo testi `TestClassifyFile`):
  - strict: aynı boyut, tarih farkı 1.9 sn → `""`, `equal`; 2.1 sn → `modified`, daha yeni taraf.
  - strict: boyut farklı, tarih farkı 5 sn → `conflict`; boyut farklı, tarih farkı 11 sn → `modified`.
  - herhangi taraf tarihi `nil`: boyut eşit → `""`, `unknown`; boyut farklı → `conflict`, `unknown`.
  - ftp: aynı boyut, fark 59 sn → `""`; fark 3 saat + 30 sn → `""` (`FTPHourShift`); fark 3 saat + 90 sn → `modified`.
  - drive: iki MD5 eşit, tarih 1 saat farklı → `""`; MD5 farklı, boyut eşit → `modified`.
  - local_drive: boyut eşit, tarih 1 saat farklı → `needMd5=true`; `ResolveWithMd5` eşit → `""`, farklı → `modified` ve tarihe göre daha yeni taraf.
  - ncshare_drive: boyut eşit, tarih 1 saat farklı → `modified`, `needMd5=false`.
  - `TestProfileFor`: (local,local)→strict, (local,gdrive)→local_drive, (gdrive,gdrive_link)→drive, (ftp,gdrive)→ftp, (sftp,local)→sftp, (ncshare,gdrive)→ncshare_drive, (ncshare,local)→strict.
  - `TestDiffStatusActionable`: yalnızca dört durum true.
- [ ] **Step 2:** `go test ./pkg/ncommander -run 'TestClassifyFile|TestProfileFor|TestDiffStatusActionable' -count=1` → FAIL (tanımsız).
- [ ] **Step 3:** İki dosyayı yaz. Tarih karşılaştırmaları `math.Abs` ile; `FTPHourShift` için fark `d`, `k = round(d/1h)`, `|d - k·1h| ≤ 60 sn` ve `1 ≤ k ≤ 14` ise aynı say.
- [ ] **Step 4:** Aynı komut → PASS.
- [ ] **Step 5:** `git add pkg/ncommander/diff_model.go pkg/ncommander/diff_rules.go pkg/ncommander/diff_rules_test.go && git commit -m "feat(diff): add diff model and per-source compare rules"`

---

### Task 2: Genel ağaç tarayıcısı (Yerel, FTP, SFTP, NCShare)

**Files:**
- Create: `pkg/ncommander/diff_scan.go`
- Test: `pkg/ncommander/diff_scan_test.go`

**Interfaces:**
- Consumes: `FileSource.List`, `FileEntry`.
- Produces:
  - `type ScanEntry struct { RelPath, Name string; IsDir bool; Size int64; Mtime *time.Time; Md5, DriveID, MimeType, FullPath string; Uncomparable bool }`
  - `type ScanResult struct { Entries map[string][]ScanEntry; Unreadable map[string]string; Skipped int64; Files, Dirs int64 }` — anahtar NFC-normalize edilmiş göreli yol; dilim birden fazla elemanlıysa mükerrer.
  - `type ScanProgress func(dirs, files int64)`
  - `type TreeScanner interface { Scan(ctx context.Context, rootPath string, progress ScanProgress) (*ScanResult, error) }`
  - `func NewTreeScanner(src FileSource) TreeScanner` — Drive türleri için Görev 3'ün tarayıcısını döner; diğerleri için `genericScanner`.
  - `func relPathFor(kind FileSourceKind, root, full string) (string, bool)` — saf; Windows ayracını ve sürücü harfini işler.
  - `func normName(s string) string` — NFC.
- Davranış: kök `List` hatası → `Scan` hata döner. Alt klasör `List` hatası veya zaman aşımı → `Unreadable[rel] = mesaj`, alt ağaç taranmaz, tarama sürer. `IsSymlink`, `IsVirtual` girdiler ve özel dosyalar `Skipped`'e. Eşzamanlılık: local 8, ftp 2, sftp 4, ncshare 4. Klasör başına zaman aşımı: local 10 sn, diğer 60 sn (`List` ctx'e uymuyorsa goroutine + `select` ile). `ctx` iptali → `ctx.Err()`.

- [ ] **Step 1: Write the failing tests:**
  - `TestGenericScannerLocalTree`: geçici dizinde `a/b/c.txt`, `a/d.txt`, `e/` → `Entries` anahtarları `a`, `a/b`, `a/b/c.txt`, `a/d.txt`, `e`; `Files==2`, `Dirs==3`.
  - `TestGenericScannerSkipsSymlink` (Linux): `link -> a` → `Skipped==1`, `link` anahtarı yok.
  - `TestGenericScannerUnreadableSubdir`: sahte `FileSource` (`countingsource_test.go` kalıbı) `/root/bad` için hata döner → `Unreadable["bad"]` dolu, `bad/...` girdisi yok, hata dönmez.
  - `TestGenericScannerTimeout`: sahte kaynak `/root/slow` listesinde `ctx` bitene kadar bloklar; tarayıcı zaman aşımı test için 100 ms'ye ayarlanabilir (paket değişkeni `diffDirTimeoutOverride`) → `Unreadable["slow"]`.
  - `TestGenericScannerRootError` → hata.
  - `TestGenericScannerCancel`: iptal edilmiş ctx → `context.Canceled`.
  - `TestRelPathFor`: (local, `C:\Veri`, `C:\Veri\a\b.txt`) → `a/b.txt`; (ftp, `/pub`, `/pub/x/y`) → `x/y`; kök dışı yol → `false`.
  - `TestNormNameNFC`: NFD `cafe\u0301` → NFC `café`.
- [ ] **Step 2:** `go test ./pkg/ncommander -run 'TestGenericScanner|TestRelPathFor|TestNormName' -count=1` → FAIL.
- [ ] **Step 3:** `diff_scan.go`'yu yaz (iş havuzu + kanal; sonuç haritasına tek mutex).
- [ ] **Step 4:** Aynı komut → PASS; ayrıca `go test -race ./pkg/ncommander -run TestGenericScanner -count=1` → PASS.
- [ ] **Step 5:** `git commit -m "feat(diff): recursive tree scanner for local, ftp, sftp and ncshare"` (yalnız bu dosyalar).

---

### Task 3: Drive ağaç tarayıcısı

**Files:**
- Create: `pkg/ncommander/diff_scan_gdrive.go`
- Test: `pkg/ncommander/diff_scan_gdrive_test.go`
- Modify: `pkg/ncommander/diff_scan.go` (`NewTreeScanner` Drive dalı)

**Interfaces:**
- Consumes: `GDriveFileSource` (Drive servisi ve `ResolveFolderID`), Görev 2 tipleri.
- Produces: `func newGDriveTreeScanner(src *GDriveFileSource) TreeScanner`.
- Davranış: kökün klasör kimliği `ResolveFolderID` ile; `Files.List` alanları `nextPageToken, files(id, name, mimeType, modifiedTime, size, md5Checksum, shortcutDetails, trashed)`, `q = '<id>' in parents and trashed = false`, `SupportsAllDrives/IncludeItemsFromAllDrives`, sayfa 1000, eşzamanlılık 6, mevcut Drive geri çekilme/yeniden deneme sarmalayıcısı (gdrive_source.go'daki çağrı kalıbı). Google yerel türleri (`application/vnd.google-apps.*`, klasör hariç) → `Uncomparable=true`; kısayollar → `Skipped`. Adlar `getVirtualDisplayName` ile (NC listesiyle aynı ad), sonra `normName`. Mükerrer adlar aynı anahtarın dilimine eklenir (silinmez). `SharedWithMe` sanal kökü ve tek dosyalı `gdrive_link` → hata.

- [ ] **Step 1: Write the failing tests** — `test/simulation` sahte Drive sunucusu veya `httptest` ile Drive servisi (gdrive_source_test.go'daki kurulum kalıbı):
  - `TestGDriveScannerTree`: `A/x.bin` (md5 `abc`), `A/B/` → anahtarlar `A`, `A/x.bin` (`Md5=="abc"`), `A/B`.
  - `TestGDriveScannerDuplicates`: aynı klasörde iki `rapor.pdf` → `len(Entries["rapor.pdf"])==2`.
  - `TestGDriveScannerGoogleDocAndShortcut`: Doküman → `Uncomparable`, adı uzantılı; kısayol → `Skipped==1`.
  - `TestGDriveScannerUnreadableFolder`: bir alt klasörün listesi 403 → `Unreadable["A/B"]`.
- [ ] **Step 2:** `go test ./pkg/ncommander -run TestGDriveScanner -count=1` → FAIL.
- [ ] **Step 3:** Yaz.
- [ ] **Step 4:** PASS (+ `-race`).
- [ ] **Step 5:** `git commit -m "feat(diff): google drive tree scanner with md5, duplicates and docs"`.

---

### Task 4: BuildDiff ve karşılaştırma orkestrasyonu

**Files:**
- Create: `pkg/ncommander/diff_build.go`, `pkg/ncommander/diff_compare.go`
- Test: `pkg/ncommander/diff_build_test.go`, `pkg/ncommander/diff_compare_test.go`

**Interfaces:**
- Consumes: Görev 1–3.
- Produces:
  - `type LocalMD5Func func(ctx context.Context, side DiffSide, e ScanEntry) (string, error)`
  - `func BuildDiff(ctx context.Context, left, right *ScanResult, p CompareProfile, opts DiffOptions, md5 LocalMD5Func) (items []DiffItem, sum DiffSummary, samePerDir, childCount map[DiffSide]map[string]int64, err error)`
  - `type DiffCompareRequest struct { LeftKind, LeftPath, RightKind, RightPath string; ContentVerify bool }` (json snake_case)
  - `func (m *Manager) RunDiffCompare(ctx context.Context, req DiffCompareRequest) (*DiffSet, error)` — iki tarafı paralel tarar, `nc:diff_progress` olayı `{side, dirs, files}` (en fazla 4/sn), sonra BuildDiff; `DiffSet.ID` yeni UUID, `State=ready`. Aynı kaynak ve iç içe kökler → hata `"kaynak ve hedef klasör aynı ya da iç içe olamaz"`. Yerel MD5 için mevcut `gdrive.CalculateFileMD5`.
- BuildDiff kuralları (§7.3, §9):
  1. Birebir anahtar eşleşmesi; eşleşmeyenler için `strings.ToLower` + Türkçe-duyarsız (`unicode.SimpleFold` tabanlı EqualFold) eşleşme → `name_conflict` (tek öğe; `Left`/`Right` dolu).
  2. Dilim uzunluğu >1 → `duplicate` (her mükerrer için ayrı öğe değil, yol başına tek öğe; `Left`/`Right` ilk girdi), karşı taraftaki eşi dahil.
  3. Dosya↔klasör → `name_conflict`.
  4. Bir taraftaki `Unreadable` yolun altındaki her şey: karşı taraftaki eşler `unknown`; okunamayan klasörün kendisi `unknown` öğesi.
  5. Kural 1–4'teki yolların **her iki** taraftaki tüm torunları öğe üretmez ve sayılmaz (işlem dışı alt ağaç).
  6. Yalnızca bir tarafta olan klasör → tek öğe, `SubtreeFiles/Dirs/Bytes` dolu; torunları ayrıca listelenmez.
  7. İki tarafta klasör → öğe yok (`SameDirs++`).
  8. `Uncomparable` dosya iki tarafta veya tek tarafta → `uncomparable`.
  9. İki tarafta dosya → `ClassifyFile`; `needMd5` veya `opts.ContentVerify` → `md5` ile `ResolveWithMd5`; MD5 hatası → `conflict`.
  10. `samePerDir[side][parentRel]` ve `childCount[side][parentRel]` her girdi için doldurulur.

- [ ] **Step 1: Write the failing tests** (`diff_build_test.go`, girdiler elle kurulmuş `ScanResult`):
  - `TestBuildDiffFolderOnlyOneSide`: sol `X/`, `X/a`, `X/b/c` (sağda yok) → tek öğe `X`, `left_only`, `SubtreeFiles==2`, `SubtreeDirs==1`.
  - `TestBuildDiffBothSidesDir`: iki tarafta `D/`, `D/same.txt` (eşit), `D/new.txt` yalnızca solda → tek öğe `D/new.txt` `left_only`; `SameFiles==1`; `samePerDir[left]["D"]==1`.
  - `TestBuildDiffUnreadablePropagates`: sağda `Unreadable["P"]`, solda `P/a`, `P/b` → yalnızca `P` `unknown`; `P/a` için öğe yok; hiçbir `left_only` yok. (Anti-hedef 2)
  - `TestBuildDiffCaseOnlyName`: sol `Rapor.txt`, sağ `rapor.txt` → tek `name_conflict`; `left_only`/`right_only` sayısı 0. Aynısı `İstanbul` / `istanbul` için.
  - `TestBuildDiffNFC`: iki taraf NFC/NFD `café.txt` aynı boyut/tarih → öğe yok.
  - `TestBuildDiffDuplicateBlocksSubtree`: sağda iki `X` klasörü, solda `X/a` → tek `duplicate` öğesi `X`, `X/a` için öğe yok. (Anti-hedef 4)
  - `TestBuildDiffFileVsDir` → `name_conflict`, torunlar yok.
  - `TestBuildDiffMd5Path`: local_drive, boyut eşit tarih farklı, `md5` fonksiyonu Drive MD5'iyle aynı döner → öğe yok; farklı döner → `modified`.
  - `TestBuildDiffLarge`: 100 000 dosyalı iki eşit sonuç → 3 sn altında, öğe yok.
  - `diff_compare_test.go`: `TestRunDiffCompareLocal` (iki geçici dizin, beklenen öğeler, `State==ready`, olay en az bir kez), `TestRunDiffCompareRejectsNested`.
- [ ] **Step 2:** `go test ./pkg/ncommander -run 'TestBuildDiff|TestRunDiffCompare' -count=1` → FAIL.
- [ ] **Step 3:** Yaz.
- [ ] **Step 4:** PASS (+ `-race`).
- [ ] **Step 5:** `git commit -m "feat(diff): build diff list with safe folder, case and duplicate rules"`.

---

### Task 5: Kuyruk — öğe başına göreli hedef ve anlık görüntü taşıma

**Files:**
- Modify: `pkg/ncommander/queue_db.go` (`QueueItemDetail`), `pkg/ncommander/operations.go` (`TransferJob`, `startTransfer`, `streamScanAndEnqueue`, `ScanAndPrepareTasks`, `executeTransferJob`), `pkg/ncommander/manager.go`
- Test: `pkg/ncommander/diff_queue_test.go`

**Interfaces:**
- Produces:
  - `QueueItemDetail` yeni alanlar: `RelTarget string \`json:"rel_target,omitempty"\``, `Snapshot *ItemSnapshot \`json:"snapshot,omitempty"\``, `TargetSnapshot *ItemSnapshot \`json:"target_snapshot,omitempty"\``. (ItemsJSON içinde kalıcıdır; şema değişikliği gerekmez; eski kayıtlar alanlar boş okunur.)
  - `type ItemSnapshot struct { IsDir bool; Size int64; MtimeUnixNano int64; Md5 string; SubtreeFiles, SubtreeDirs, SubtreeBytes int64 }` (json snake_case) — `diff_model.go`'ya.
  - `TransferJob` yeni alanlar: `DiffID string`, `CleanupDirs []string` (bellekte; kalıcı değil).
  - `func itemTargetDir(kind FileSourceKind, base, rel string) string` — `rel==""` → `base`; aksi hâlde `joinPath(kind, base, rel parçaları...)`.
  - `func (m *Manager) StartTransferDetailed(ctx context.Context, op OperationType, srcKind string, details []QueueItemDetail, tgtKind, targetDir string, conflict ConflictAction, diffID string, cleanupDirs []string) (string, error)` — iş kimliğini döner; mevcut `StartTransfer` bunu çağıran ince sarmalayıcıya dönüşebilir.
- Davranış: her iki tarama yolu (akışlı ve önceden hazırlanan) her öğe için `itemTargetDir(tgt.Kind(), job.TargetDir, detail.RelTarget)` kullanır; hedefteki ara klasörler mevcut tembel klasör oluşturma (`jobTargetDirs`) ile yaratılır. `RelTarget` boş olan eski işler birebir eskisi gibi davranır.

- [ ] **Step 1: Write the failing tests:**
  - `TestItemTargetDir`: (local `/t`, `a/b`) → `/t/a/b`; (gdrive `/`, `a`) → `/a`; boş rel → base.
  - `TestQueueItemDetailJSONBackCompat`: eski `[{"path":"/x","name":"x","is_dir":false}]` → alanlar boş; yeni alanlarla gidiş-dönüş eşit.
  - `TestDetailedCopyPreservesStructure`: yerel→yerel, öğeler `src/a/b/c.txt` (`RelTarget "a/b"`) ve `src/d.txt` (`""`) → hedefte `t/a/b/c.txt` ve `t/d.txt`; `t/c.txt` yok.
  - `TestDetailedJobResumeKeepsRelTarget`: iş durdurulup `ResumeUnfinishedJobs` ile sürdürülünce kalan dosya yine `t/a/b/` altına iner.
- [ ] **Step 2:** `go test ./pkg/ncommander -run 'TestItemTargetDir|TestQueueItemDetailJSON|TestDetailed' -count=1` → FAIL.
- [ ] **Step 3:** Değişiklikleri yap.
- [ ] **Step 4:** PASS; ardından `go test -count=1 ./pkg/ncommander` tamamı → PASS (regresyon).
- [ ] **Step 5:** `git commit -m "feat(queue): per-item relative target and snapshots for transfer jobs"`.

---

### Task 6: İşlem öncesi yeniden doğrulama ve diff taşımalarında klasör temizliği

**Files:**
- Create: `pkg/ncommander/diff_verify.go`
- Modify: `pkg/ncommander/operations.go` (`executeTaskWithDirs`, `deleteSourceIfMove`, taşıma sonu klasör temizliği ~1861)
- Test: `pkg/ncommander/diff_verify_test.go`

**Interfaces:**
- Consumes: Görev 5 `ItemSnapshot`, `TransferJob.CleanupDirs`.
- Produces:
  - `func verifySnapshot(ctx context.Context, fs FileSource, path string, snap *ItemSnapshot, tol time.Duration) (ok bool, reason string, err error)` — `snap==nil` → `true`. Dosya: `Stat` ile boyut ve tarih (`tol` içinde); Drive'da `Md5Checksum` doluysa eşitliği. Klasör: alt ağacı Görev 2 tarayıcısıyla en fazla 20 000 girdi sayar; sayılar/bayt farklı ya da sınır aşıldı → `false`. Yok → `false, "not_found"`.
  - Neden kodları: `changed_since_compare`, `not_found`, `too_large_to_verify`.
  - `func snapshotTolerance(kind FileSourceKind) time.Duration` — FTP için `DiffFTPMtimeTolerance`, diğerleri `DiffMtimeTolerance`; FTP'de saat kayması kuralı (Görev 1 `FTPHourShift`) burada da geçerlidir.
- Davranış:
  - Taşımada kaynak silinmeden önce, kopyalamada/taşımada hedefin üzerine yazılmadan önce (`TargetSnapshot` doluysa) `verifySnapshot`. Başarısız → öğe **atlanır**, `RecordItem(..., "SKIPPED", reason)`, kaynak klasör `taintPath` ile korunur.
  - `TargetSnapshot==nil` iken hedefte dosya varsa: işin çakışma politikası uygulanır (asla sessiz üzerine yazma).
  - `DiffID != ""` taşıma işlerinde, mevcut temizlik `sourceFolders` + `CleanupDirs` birleşimini en derinden işler; yalnızca gerçekten boş ve tainted olmayanları `RemoveEmptyDirectory` ile kaldırır; karşılaştırma kökünü asla.
  - "SKIPPED" yeni bir öğe durumu: `GetFailedItems` ve arayüz "atlandı" olarak gösterir (Görev 11 kullanır).

- [ ] **Step 1: Write the failing tests:**
  - `TestVerifySnapshotFileChanged`: dosya boyutu sonradan değişmiş → `false, changed_since_compare`.
  - `TestVerifySnapshotDirChanged`: klasöre dosya eklenmiş → `false`.
  - `TestDiffMoveSkipsChangedSource`: yerel taşıma işi, bir dosya anlık görüntüden sonra değiştirilmiş → kaynakta duruyor, hedefte yok, öğe `SKIPPED`.
  - `TestDiffMoveCleanupKeepsNonEmpty`: `D/a` (taşınan), `D/same` (listede yok) → `D` kaynakta kalıyor. `E/x` tek çocuk ve `CleanupDirs` içinde → `E` kaldırılıyor. (Anti-hedef 5)
  - `TestDiffOverwriteVerifiesTarget`: hedef anlık görüntüden sonra değişmiş → üzerine yazılmıyor, `SKIPPED`.
- [ ] **Step 2:** `go test ./pkg/ncommander -run 'TestVerifySnapshot|TestDiffMove|TestDiffOverwrite' -count=1` → FAIL.
- [ ] **Step 3:** Yaz.
- [ ] **Step 4:** PASS + `go test -count=1 ./pkg/ncommander`.
- [ ] **Step 5:** `git commit -m "feat(queue): re-verify snapshots before destructive steps, safe diff move cleanup"`.

---

### Task 7: Kuyrukta silme iş türü

**Files:**
- Create: `pkg/ncommander/delete_job.go`
- Modify: `pkg/ncommander/models.go` (`OpDelete OperationType = "delete"`), `pkg/ncommander/operations.go` (iş çalıştırıcıda `OpDelete` dalı, `RetryFailedItems`), `pkg/ncommander/manager.go` (devam ettirme), `pkg/ncommander/queue_db.go` (gerekirse op türü doğrulaması)
- Test: `pkg/ncommander/delete_job_test.go`

**Interfaces:**
- Produces:
  - `func (m *Manager) StartDeleteJob(ctx context.Context, srcKind string, details []QueueItemDetail, diffID string) (string, error)`
  - `func (e *TransferEngine) executeDeleteJob(job TransferJob) (bool, []string, *JobHaltedEvent)` — her öğe: `verifySnapshot` → yerelde `LocalFileSource.Trash`, diğerlerinde `FileSource.Delete`; `RecordItem` (COMPLETED/FAILED/SKIPPED); olaylar mevcut `nc:start`, `nc:progress` (dosya sayısı tabanlı), `nc:job_completed`; iptal/duraklat mevcut kontrollerle.
- Davranış: `TgtFs` nil. Kayıt `op_type="delete"`, `tgt_kind=""`. Devam ettirmede tamamlanan yollar atlanır. Korunan yol kontrolleri (`validateLocalDeleteTarget`, Drive kökü) aynen uygulanır.

- [ ] **Step 1: Write the failing tests:**
  - `TestDeleteJobTrashesLocal`: geçici `XDG_DATA_HOME` ile yerel çöp; öğeler çöpte, kaynakta yok.
  - `TestDeleteJobSkipsChanged`: değişmiş öğe silinmiyor, `SKIPPED`.
  - `TestDeleteJobRefusesProtected`: `/` veya sistem yolu → FAILED, hiçbir şey silinmiyor.
  - `TestDeleteJobResume`: iş yarıda durdurulup sürdürülünce kalanlar siliniyor, tamamlananlara tekrar dokunulmuyor.
  - `TestDeleteJobPersistedOpType`: kayıt `op_type=="delete"`.
- [ ] **Step 2:** `go test ./pkg/ncommander -run TestDeleteJob -count=1` → FAIL.
- [ ] **Step 3:** Yaz.
- [ ] **Step 4:** PASS + `go test -count=1 ./pkg/ncommander`.
- [ ] **Step 5:** `git commit -m "feat(queue): queued, resumable delete job type"`.

---

### Task 8: Fark deposu, kilitler, iş üretimi ve App bağlamaları

**Files:**
- Create: `pkg/ncommander/diff_store.go`, `pkg/ncommander/diff_jobs.go`, `app_diff.go`
- Modify: `pkg/ncommander/manager.go` (depo alanı, iş bitiş kancası), `pkg/ncommander/operations.go` (`SetJobFinishedHook`), `app.go` (mutasyon bildirimleri)
- Test: `pkg/ncommander/diff_store_test.go`, `pkg/ncommander/diff_jobs_test.go`, `app_diff_test.go`
- Regenerate: `frontend/wailsjs/...`

**Interfaces:**
- Consumes: Görev 4–7.
- Produces (Manager):
  - `func (m *Manager) StartDiffCompare(ctx context.Context, req DiffCompareRequest) (*DiffSetView, error)` — çalışan karşılaştırma varsa hata; `RunDiffCompare` sonucunu depolar, `nc:diff_changed {id, state}` yayar.
  - `func (m *Manager) CancelDiffCompare()`, `func (m *Manager) CurrentDiff() *DiffSetView`, `func (m *Manager) ClearDiff()`
  - `type DiffSetView struct { ID string; CreatedAt time.Time; Left, Right DiffRoot; ProfileName string; State DiffState; Summary DiffSummary; ScanErrors []ScanError }`
  - `func (m *Manager) DiffDirMarks(side DiffSide, dirPath string) map[string]string` — `dirPath` o tarafın kökü altındaysa doğrudan çocuk adı → durum ya da `"contains"` (altında işlem yapılabilir fark olan, iki tarafta olan klasör); değilse boş harita.
  - `type DiffItemsPage struct { Items []DiffItem; Total int; Offset int }`; `func (m *Manager) DiffItems(filter string, offset, limit int) DiffItemsPage` — `filter`: `all|left_only|right_only|modified|conflict|blocked`; sıralama `RelPath`.
  - `type DiffJobRequest struct { DiffID string; Op string; Side DiffSide; Categories []string; ScopePaths []string }` — `Op` ∈ `copy|move|delete|sync`; kategoriler `only_here`, `modified`, `modified_newer_here`, `modified_newer_there`, `conflict`; `ScopePaths` o taraftaki göreli yollar (boş = tümü).
  - `type DiffJobPreview struct { Items []DiffItem; TotalItems, Files, Dirs int; Bytes int64; SameFilesUntouched int64; ExcludedBlocked, ExcludedLocked int; Source, Target DiffRoot; PermanentDelete bool }` — `Items` en fazla 500; `SameFilesUntouched` = kapsamdaki klasörlerin `SameFilesPerDir` toplamı.
  - `func (m *Manager) PreviewDiffJob(req DiffJobRequest) (*DiffJobPreview, error)`
  - `func (m *Manager) StartDiffJob(ctx context.Context, req DiffJobRequest) ([]string, error)` — iş kimlikleri. Kurallar:
    - DiffSet `ready` değilse veya `DiffID` eşleşmiyorsa hata (`"karşılaştırma eski, yeniden karşılaştırın"`).
    - Seçim = kapsam ∩ kategoriler ∩ işlem yapılabilir ∩ kilitsiz.
    - copy/move: "yeni" öğeler (karşıda yok) → bir iş, `smart_skip`; "üzerine yazılacak" öğeler (`modified`/`conflict`) → ayrı iş, `overwrite`, `TargetSnapshot` zorunlu. Hedef her zaman karşı kök + `RelTarget = path.Dir(RelPath)` (`"."` → `""`). Taşımada `CleanupDirs` = kaynak tarafta `ChildCount[dir]` çocuklarının hepsi bu işte olan ve `SameFilesPerDir[dir]==0` olan klasörler (kökten derine, kök hariç).
    - delete: `StartDeleteJob`.
    - sync: soldan sağa (`left_only` + `modified` newer=left) ve sağdan sola (`right_only` + `modified` newer=right) kopyalama işleri.
    - Öğeler `LockedBy=jobID` ile kilitlenir.
  - İş bitince (`SetJobFinishedHook(func(jobID, status string))`): kilit kalkar; `COMPLETED` kaydı olan dosya öğeleri ve hiç başarısız/atlanmış torunu olmayan klasör öğeleri DiffSet'ten düşer; `nc:diff_changed` yayılır.
  - `func (m *Manager) NoteMutation(sourceKind, path string)` — yol bir DiffSet kökü altındaysa (aynı kaynak) `State=stale`, `nc:diff_changed`.
- Produces (App, `app_diff.go`, ince sarmalayıcılar): `NCDiffCompare(req ncommander.DiffCompareRequest) (*ncommander.DiffSetView, error)`, `NCDiffCancel()`, `NCDiffCurrent() *ncommander.DiffSetView`, `NCDiffClear()`, `NCDiffDirMarks(side string, dirPath string) map[string]string`, `NCDiffItems(filter string, offset int, limit int) ncommander.DiffItemsPage`, `NCDiffPreview(req ncommander.DiffJobRequest) (*ncommander.DiffJobPreview, error)`, `NCDiffStartJob(req ncommander.DiffJobRequest) ([]string, error)`. Drive kaynakları için mevcut `ensureSourceAuthenticated` çağrılır.
- `app.go`'da NC mutasyon girişleri (`NCStartCopy` hedefi, `NCStartMove` kaynak+hedef, `NCDelete`, `NCDeletePermanent`, yeniden adlandırma, klasör oluşturma, içerik kaydetme) `ncManager.NoteMutation` çağırır.

- [ ] **Step 1: Write the failing tests:**
  - `TestDiffDirMarks`: `D/new.txt` left_only → kökte `{"D":"contains"}`, `D` içinde `{"new.txt":"left_only"}`; kök dışı yol → boş.
  - `TestPreviewDeleteDefaultsOnlyHere`: kategori `only_here` → `modified` öğeler sayılmıyor; `SameFilesUntouched` doğru; FTP kaynakta `PermanentDelete==true`.
  - `TestPreviewExcludesBlockedAndLocked`.
  - `TestStartDiffJobCopyPreservesStructure` (yerel↔yerel uçtan uca): iş bitince hedefte yapı doğru, öğeler DiffSet'ten düştü.
  - `TestStartDiffJobLocksPreventOverlap`: kopyalama kuyruktayken `delete only_here` önizlemesi o öğeleri `ExcludedLocked` sayıyor. (Spec §12.5)
  - `TestStartDiffJobRejectsStale`: `NoteMutation` sonrası hata.
  - `TestDiffDeleteNeverTouchesIdentical` (Anti-hedef 1): 50 aynı + 5 yalnızca-solda dosya, sol silme işi → 50 dosyanın hepsi yerinde.
  - `app_diff_test.go`: `TestNCDiffCompareNilManager` (mevcut nil-servis test kalıbı) → hata, panik yok.
- [ ] **Step 2:** `go test ./pkg/ncommander -run 'TestDiffDirMarks|TestPreview|TestStartDiffJob|TestDiffDelete' -count=1 && go test . -run TestNCDiff -count=1` → FAIL.
- [ ] **Step 3:** Yaz; `wails generate module`.
- [ ] **Step 4:** PASS + `go test -count=1 ./...`.
- [ ] **Step 5:** `git commit -m "feat(diff): diff store, item locks, diff jobs and app bindings"` (wailsjs dahil).

---

### Task 9: NCShare düzeltmeleri

**Files:**
- Modify: `pkg/ncommander/ncshare_source.go` (~707 ve `newRequest`), `pkg/ncommander/ncshare_server.go` (`handleFiles` etkinlik kaydı), `pkg/ncommander/diff_scan.go` (NCShare taramasında başlık)
- Test: `pkg/ncommander/ncshare_source_test.go`, `pkg/ncommander/ncshare_server_test.go`

**Interfaces:**
- Produces:
  - Sunucu yanıtında tarih yoksa `List` artık `ModifiedUtc=nil`, `ModTimeStr=""` döner (şimdiki zaman yazmaz). Ön yüzün `nil` tarihi gösterebildiği (boş hücre) doğrulanır.
  - İstemci başlığı `X-NCShare-Scan-ID: <uuid>`: tarayıcı bir tarama boyunca aynı kimliği gönderir (`func (s *NCShareFileSource) WithScanID(id string) FileSource` ya da eşdeğer bağlam değeri — uygulayıcı seçer).
  - Sunucu: bu başlık varsa Browse etkinliğini tarama kimliği başına yalnızca **ilk** istekte kaydeder (10 dk TTL'li küçük harita); başlıksız istekler eskisi gibi. Eski istemci/sunucu ile uyum korunur.

- [ ] **Step 1: Write the failing tests:** `TestNCShareListNilMtime` (httptest sunucusu tarihsiz girdi → `ModifiedUtc==nil`), `TestNCShareScanIDSingleActivity` (aynı tarama kimliğiyle 5 liste → 1 Browse etkinliği; başlıksız 2 liste → 2 etkinlik).
- [ ] **Step 2:** `go test ./pkg/ncommander -run 'TestNCShareListNilMtime|TestNCShareScanID' -count=1` → FAIL.
- [ ] **Step 3:** Yaz.
- [ ] **Step 4:** PASS + `go test -count=1 ./pkg/ncommander -run NCShare`.
- [ ] **Step 5:** `git commit -m "fix(ncshare): no fake mtime, one activity entry per compare scan"`.

---

### Task 10: Ortak ön yüz modülü `diffList.js`

**Files:**
- Create: `frontend/src/modules/diffList.js`, `frontend/test_difflist_regression.mjs`
- Modify: `frontend/package.json` (`test:regression` sonuna `&& node test_difflist_regression.mjs`), `frontend/src/style.css` (diyalog stilleri)

**Interfaces:**
- Consumes: Görev 8 bağlamaları (`callApp` kalıbı, tabNCommander.js'deki gibi), `showAppConfirm`/dialogs.js, `t`/`tf`.
- Produces (export):
  - `diffState` — `{ current: DiffSetView|null }`; `EventsOn('nc:diff_changed')` ile güncellenir; `onDiffChanged(cb)` aboneliği.
  - `runDiffCompare(req) → Promise<DiffSetView>`, `cancelDiffCompare()`, `clearDiff()`, `getDirMarks(side, dirPath) → Promise<Object>` (dizin başına önbellek, `nc:diff_changed` ile temizlenir).
  - `defaultCategories(op) → string[]` — `delete`: `['only_here']`; `copy`/`move`: `['only_here','modified_newer_here']`; `sync`: `[]`.
  - `buildSummaryText(preview, op) → string` — saf; örnek: "Sadece farklı olan 12 dosya ve 3 klasör silinecek. Her iki tarafta aynı olan 840 dosyaya dokunulmayacak." (`tf('diff_confirm_main_delete', ...)`, `..._move`, `..._copy`, `..._sync`).
  - `openDiffJobDialog({ op, side, scopePaths }) → Promise<string[]|null>` — kategori onay kutuları (sayılarla; değişince `NCDiffPreview` yeniden), hedef satırı ("Hedef: …"), kaydırılabilir öğe listesi (en fazla 500 + "ve N öğe daha"), dışlananlar satırı, çöp/kalıcı uyarısı (kalıcıysa kırmızı, `dangerous`), "Fark listesini kullanmadan uygula" onay kutusu (seçilirse `null` döner ve çağıran eski akışa geçer — dönüş `{legacy:true}`), Onayla → `NCDiffStartJob`, başarıda bildirim "İş kuyruğa eklendi…".
  - `statusClass(status) → string` — `left_only|right_only`→`nc-diff-only`, `modified`→`nc-diff-modified`, `conflict`→`nc-diff-conflict`, `contains`→`nc-diff-contains`, diğer dördü→`nc-diff-blocked`.
- [ ] **Step 1: Write the failing test** `test_difflist_regression.mjs` (DOM'suz saf fonksiyonlar; mevcut `test_phase3_regression.mjs` içe aktarma kalıbı): `defaultCategories('delete')` → `['only_here']`; `buildSummaryText({files:12,dirs:3,same_files_untouched:840},'delete')` Türkçe metni birebir içerir; `statusClass('duplicate')==='nc-diff-blocked'`.
- [ ] **Step 2:** `node frontend/test_difflist_regression.mjs` → FAIL.
- [ ] **Step 3:** Yaz.
- [ ] **Step 4:** PASS; `npm --prefix frontend run test:regression` → PASS.
- [ ] **Step 5:** `git commit -m "feat(ui): shared diff list module and confirm dialog"`.

---

### Task 11: NCommander entegrasyonu

**Files:**
- Modify: `frontend/src/modules/tabNCommander.js` (`comparePanels`, `renderTable`, `loadPanel`, `performCopy`, `performMove`, `performDelete`, kuyruk çekmecesi op etiketleri, sağ tık menüsü), `frontend/index.html` (sağ tık "Karşılaştırmayı temizle"), `frontend/src/style.css` (`nc-diff-*` renkleri, tüm temalarda)
- Test: `frontend/test_difflist_regression.mjs` (yeni saf yardımcılar için)

**Interfaces:**
- Consumes: Görev 10.
- Produces (saf, test edilebilir, `diffList.js`'e konur): `panelSideForDiff(diff, panel) → 'left'|'right'|null` — panelin kaynağı ve yolu DiffSet'in hangi kökü altındaysa o taraf; `relPathInRoot(diff, side, fullPath) → string|null`.
- Davranış (§10):
  - F9 → `runDiffCompare({left_kind, left_path, right_kind, right_path, content_verify: localStorage['diff_content_verify']==='1'})`, ilerleme `nc:diff_progress` ile düğmede/durum rozetinde, tekrar F9 veya Esc iptal. Bitince özet penceresi (yeni kategoriler dahil) ve aktif dizindeki fark içeren girdiler seçilir (eski davranış).
  - `renderTable`: panel DiffSet kökü altındaysa `getDirMarks` → satıra `statusClass` (seçim sınıfından bağımsız). `loadPanel` sonrası yeniden çizer; kök dışında işaret yok.
  - F5/F6/F8: `panelSideForDiff` dolu ve `diffState.current.state==='ready'` → `openDiffJobDialog({op, side, scopePaths})` (seçili girdilerin göreli yolları); `{legacy:true}` → mevcut akış. DiffSet `stale` → panelde uyarı şeridi "Karşılaştırma eski — yeniden karşılaştır (F9)" ve F5/F6/F8 eski akış.
  - Kuyruk çekmecesi `op_type==='delete'` için "Silme" etiketi; "SKIPPED" öğeler "atlandı (neden)" olarak.
  - `NCComparePanels`/`NCCompare` çağrıları ve Karşılaştırma sekmesine elle aktarım kaldırılır (sekme artık `diffState`'i dinler).
- [ ] **Step 1: Write the failing test:** `panelSideForDiff` — sol kök `local:/v/a`, panel `local:/v/a/x` → `'left'`; `local:/v/b` → `null`; `relPathInRoot` Windows yolu `C:\v\a\x\y.txt` → `x/y.txt`.
- [ ] **Step 2:** `node frontend/test_difflist_regression.mjs` → FAIL.
- [ ] **Step 3:** Yaz.
- [ ] **Step 4:** PASS; `npm --prefix frontend run test:regression` ve `npm --prefix frontend run build` → başarılı.
- [ ] **Step 5:** Elle doğrulama (ana döngü, `run` becerisi veya `wails dev` ile): iki geçici yerel klasörde F9, alt klasöre gir-çık işaretler duruyor, F8 diyaloğu doğru sayılar. Sonra `git commit -m "feat(nc): F9 uses shared diff list, diff-aware F5/F6/F8"`.

---

### Task 12: Karşılaştır & Fark Analizi sekmesi

**Files:**
- Modify: `frontend/index.html` (compare sekmesi ~241-345), `frontend/src/modules/tabCompare.js`, `frontend/src/style.css`
- Test: `frontend/test_difflist_regression.mjs`

**Interfaces:**
- Consumes: Görev 10, NC'nin kaynak listesi (`ncState.remoteProfiles`, Drive hesapları — tabNCommander.js'deki kaynak seçici doldurma fonksiyonu dışa aktarılır ve yeniden kullanılır).
- Davranış (§11):
  - Her taraf: kaynak seçici + yol girişi + "Gözat" (yerel: mevcut klasör seçici; Drive: mevcut ağaç seçici; diğer türler: yol elle yazılır). ⇄ yön değiştir. Geçmiş/favoriler yeni çift biçimini (`{left_kind,left_path,right_kind,right_path}`) saklar; eski biçim (yerel+Drive) okunup dönüştürülür.
  - "İçerik doğrula (yavaş)" onay kutusu (varsayılan kapalı; profil FTP/SFTP/NCShare içeriyorsa devre dışı) → `content_verify`. Seçim `localStorage['diff_content_verify']`'da saklanır; NC'deki F9 da aynı değeri kullanır (Görev 11).
  - "Karşılaştır" → `runDiffCompare`. Sonuç ve NC'den gelen her DiffSet `onDiffChanged` ile görünür.
  - Rozetler: Toplam, Aynı (sayı), Yalnızca solda, Yalnızca sağda, Değişmiş, Çakışan, İşlem dışı (ad çakışması + bilinmiyor + karşılaştırılamaz + mükerrer), Okunamayan klasör. Sütun başlıkları kaynak adlarıyla.
  - Liste `NCDiffItems(filter, offset, 500)`; kaydırma sonunda "Daha fazla yükle". Filtreler yalnızca görünüm.
  - Eylemler: Sol→Sağ kopyala, Sağ→Sol kopyala, Sol→Sağ taşı, Sağ→Sol taşı, Solda sil, Sağda sil, İki yönlü eşitle → `openDiffJobDialog`. Kapsam = tümü.
  - "Drive mükerrer temizleme" düğmesi korunur (yalnızca bir taraf Drive ise etkin).
  - `SyncCompareUpload`/`SyncCompareDownload`/`CompareFolders` çağrıları kaldırılır.
- [ ] **Step 1: Write the failing test:** geçmiş dönüştürücü `migrateCompareHistoryEntry({localPath:'/a', drivePath:'Drive', driveID:'x'})` → `{left_kind:'local', left_path:'/a', right_kind:'gdrive', right_path:'Drive', right_drive_id:'x'}`.
- [ ] **Step 2:** FAIL. **Step 3:** Yaz. **Step 4:** testler + `npm --prefix frontend run build` → başarılı; elle doğrulama: sekmeden iş başlat, NC'ye geç, kuyruk çekmecesinde ilerliyor.
- [ ] **Step 5:** `git commit -m "feat(compare): compare tab on shared diff engine, any source, fire-and-forget"`.

---

### Task 13: Dil dosyaları

**Files:**
- Modify: `lang/lang_{ar,de,el,en,es,fa,fr,ru,tr}.json`, `scripts/sync_langs.mjs`

- [ ] **Step 1:** Görev 1–12'de eklenen tüm `diff_*`, `log_diff_*` ve yeni `nc_*`/`cmp_*` anahtarlarını kod içinden topla (`grep -rhoE "(t|tf|Tf)\\(['\"](diff_|log_diff_)[a-z0-9_]+" pkg app*.go frontend/src`), Türkçe varsayılan metinleri `lang_tr.json`'a, çevirileri diğer 8 dile ekle (`sync_langs.mjs` mevcut kalıbıyla).
- [ ] **Step 2:** `go test ./pkg/i18n/... . -run Lang -count=1` (dil dosyası yer tutucu testi) → PASS; her dosyada anahtar sayısı eşit (`node -e` ile kontrol).
- [ ] **Step 3:** `git commit -m "feat(i18n): translate diff list strings into all 9 languages"`.

---

### Task 14: Eski kodun temizliği ve son doğrulama

**Files:**
- Modify/Delete: `app.go` (`NCComparePanels`, `NCCompare`, `CompareFolders`, `SyncCompareUpload`, `SyncCompareDownload`), `pkg/ncommander/compare.go` (+ testi), `pkg/gdrive/compare.go`; yalnızca `grep` başka kullanıcı bulmazsa. `StartUploadExplicitTasks`/`StartDownloadExplicitTasks` başka yerde kullanılıyorsa kalır.
- Docs: `CHANGELOG.md` `[Unreleased]` altına özellik özeti; `docs/UZMAN_KULLANIM_KILAVUZU.md`'ye kısa bölüm.

- [ ] **Step 1:** `grep -rn "NCComparePanels\|NCCompare\b\|CompareFolders\|SyncCompareUpload\|SyncCompareDownload\|CompareLocalDirectoriesRecursive\|FilterDifferingEntriesFromCompareItems" --include=*.go --include=*.js . | grep -v node_modules` → yalnızca tanımlar kalmalı; kaldır; `wails generate module`.
- [ ] **Step 2:** `go vet ./... && go test -race -count=1 ./... && npm --prefix frontend run test:regression && npm --prefix frontend run build` → hepsi başarılı.
- [ ] **Step 3:** `git commit -m "refactor(compare): remove legacy compare paths replaced by diff list"`.
- [ ] **Step 4:** Tüm dal için bağımsız inceleme (opus): spec §2 hedefleri ve §4 anti-hedefleri tek tek kontrol, bulgular düzeltilir.
