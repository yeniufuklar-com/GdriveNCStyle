# NCommander Özyinelemeli Dosya Arama — Uygulama Planı

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** NC'de aktif panelin klasöründen başlayan, tüm kaynaklarda çalışan özyinelemeli dosya arama; sonuçlar arka uçta tutulan, filtrelenip sıralanabilen bir listede; listeye kopyala/taşı/sil ve "Aynı mı?" (ad+boyut → MD5) kontrolü.

**Architecture:** Arka uçta tek etkin `SearchSet` (`pkg/ncommander/search_*.go`), mevcut `TreeScanner`'a eklenen akış kancasıyla doldurulur; filtre/sıralama/sayfalama arka uçta, ön yüz sanal kaydırmayla sayfa ister. İşler `diff_jobs.go` modeliyle `StartTransferDetailed` / `StartDeleteJob` üzerinden NC kalıcı kuyruğuna girer. Ön yüz ayrı modüllerde (`searchDialog.js`, `searchCore.js`); `tabNCommander.js`'e yalnızca giriş noktaları eklenir.

**Tech Stack:** Go 1.26, Wails v2, `modernc.org/sqlite`, düz JS (Vite), Node `.mjs` regresyon testleri.

**Spec:** `docs/superpowers/specs/2026-12-18-dosya-arama-design.md` (onaylı, 2026-12-18)

## Global Constraints

- Tüm yeni arayüz metinleri ve loglar 9 dilde (`lang/lang_*.json`), Türkçe varsayılan metinle `t('key','Türkçe')` / `tf(...)`; arka uçta `i18n.Tf("log_search_NNN", "Türkçe %s", ...)`. Anahtar simetrisi `node scripts/sync_langs.mjs` ile korunur.
- Filtre kuralı: `(dahil desenlerinden en az biri eşleşir; dahil yoksa hepsi eşleşmiş sayılır) VE (dışlama desenlerinin hiçbiri eşleşmez)`. `*` ve `%` = herhangi dizi, `?` = tek karakter. Türkçe büyük/küçük harf duyarsız (Go: `strings.ToLowerSpecial(unicode.TurkishCase, …)`, JS: `toLocaleLowerCase('tr')`), adlar NFC.
- Gramer (spec §2.1): virgül böler, tırnak içi virgül bölmez; `!` dışlama, tırnakla birleşir; tırnaklı terim düz "içerir" (joker/rumuz yok), `""` = tırnak karakteri; tırnaksız terim önce rumuz, sonra joker (tam ad + noktasızsa uzantısız ad), yoksa "içerir"; `!rumuz` tüm desenleri dışlar; rumuz içi rumuz derinlik ≤ 8, döngüde hata.
- Varsayılan rumuzlar (yalnızca dosya yoksa yazılır): `medya` = `*.jpg, *.jpeg, *.png, *.gif, *.heic, *.webp, *.bmp, *.tif, *.tiff`; `video` = `*.avi, *.mp4, *.mkv, *.mov, *.wmv, *.m4v, *.webm, *.mpg, *.mpeg`; `belge` = `*.pdf, *.doc, *.docx, *.xls, *.xlsx, *.ppt, *.pptx, *.odt, *.ods, *.txt, *.rtf`; `arşiv` = `*.zip, *.rar, *.7z, *.tar, *.gz, *.tgz, *.bz2, *.xz`; `ses` = `*.mp3, *.wav, *.flac, *.aac, *.ogg, *.m4a, *.wma`.
- Tek etkin arama; yeni arama eskisini iptal edip değiştirir. Uygulama yeniden başlayınca `SearchSet` saklanmaz.
- Sembolik bağlantılar ve Drive kısayolları izlenmez (mevcut tarayıcı davranışı).
- Sonuç üst sınırı 1.000.000 öğe; aşılırsa arama `limit` durumuyla durur.
- Olay adları: `nc:search_progress` (≤ 4/sn), `nc:search_changed`, `nc:search_hash_progress` (≤ 4/sn).
- Düzleştirmede ad üretimi: `ad (N).uzantı`, N=2'den; uzantı son noktadan (`arsiv.tar.gz` → `arsiv.tar (2).gz` değil, **çift uzantı listesi** `.tar.gz .tar.bz2 .tar.xz` korunur → `arsiv (2).tar.gz`); nokta ile başlayan ve başka noktası olmayan ad (`.gitignore`) ve uzantısız ad (`README`) → sona ` (N)`.
- Proje kuralları (AGENTS.md): derlemeden önce sürüm numarası kullanıcıya sorulur; derleme sonrası `make sync-drive`; full derleme/kaynak senkronu yalnızca açık onayla. Bu plan derleme adımı içermez.
- Commit mesajları `feat(search): …` / `test(search): …` biçiminde, sonunda `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- **Antigravity delegasyonu:** "Uygulayan" satırı Antigravity olan görevler `~/.claude/skills/antigravity/scripts/agy.sh -m gemini-4-hydrogen-<medium|high>` ile, görev metni + Interfaces bloğu + ilgili test vektörleriyle verilir; Antigravity dosya izinlerini uygulamada kullanıcı onaylar. Çıktıyı Claude inceler, testleri kendisi çalıştırır ve commit eder.

## Review Focus

1. **Arama kökü sanal klasör** (Drive kökü `/`, "Benimle paylaşılanlar", NCShare kök listesi): anlaşılır hata ("Bu konumda arama yapılamaz: …") veya düzgün tarama — asla boş "0 sonuç" sessizliği değil. → Task 5 testi `TestSearch_VirtualRootRejected`.
2. **Unicode NFC/NFD adlar** (NCShare/macOS'tan gelen NFD): filtre eşleşmesi ve "Aynı mı?" ad gruplaması NFC'ye normalize edilmiş adla yapılmalı. → Task 1 vektörü `nfd_name`, Task 8 testi `TestFindDuplicates_NFDNamesGroupTogether`.
3. **Arama ile hash arasında değişen dosya** (boyut değişti): "aynı" denmemeli, `error`/`different` olmalı. → Task 8 testi `TestFindDuplicates_SizeChangedSinceSearch`.
4. **Taşıma hedefi arama kökünün içinde veya kaynağın kendisi** (aynı klasöre taşıma): öğe kendi üstüne taşınmamalı, atlanıp raporlanmalı. → Task 7 testi `TestSearchJob_MoveOntoSelfSkipped`.
5. **Eski aramanın işi bitince yeni arama açıksa**: `op_state` yalnızca işin ait olduğu `SearchSet`'e (set ID) yazılmalı. → Task 7 testi `TestSearchJob_FinishAfterNewSearchIgnored`.

---

### Task 1: Filtre grameri ve derleyici (Go) + ortak test vektörleri

**Uygulayan:** Claude

**Files:**
- Create: `pkg/ncommander/search_filter.go`
- Create: `pkg/ncommander/testdata/search_filter_vectors.json`
- Test: `pkg/ncommander/search_filter_test.go`

**Interfaces:**
- Produces:
  - `type SearchAlias struct { Name string \`json:"name"\`; Patterns []string \`json:"patterns"\` }` (config paketi de aynı JSON şeklini kullanır; Task 3)
  - `type CompiledQuery struct { … }` ve `func (q *CompiledQuery) Match(name string) bool`
  - `func CompileSearchQuery(query string, aliases []SearchAlias) (*CompiledQuery, error)` — hatalar: `ErrSearchEmptyQuery`, `ErrSearchAliasCycle`, `ErrSearchAliasDepth`, `ErrSearchUnclosedQuote`
  - `func ParseSearchTerms(query string) ([]SearchTerm, error)`; `type SearchTerm struct { Text string; Quoted, Exclude bool }`
  - Vektör dosyası şeması: `[{ "name": "...", "query": "...", "aliases": [{name,patterns}], "matches": ["a.jpg"], "rejects": ["b.txt"], "error": "" }]`

- [ ] **Step 1: Vektör dosyasını yaz** — en az şu durumlar: `star_ext` (`*.jpg` ↔ `A.JPG` eşleşir, `a.jpeg` değil), `percent` (`ara%bad.com` ↔ `araXYZbad.com`), `question` (`*.jp?`), `contains` (`rapor` ↔ `2023_Rapor.pdf`), `basename_no_dot` (`foto*` ↔ `foto1.png`), `multi` (`*.jpg, *.png`), `exclude` (`medya, !*.tmp.jpg`), `only_exclude` (`!*.tmp` ↔ her şey ama `.tmp` değil), `quoted_percent` (`"100%"` ↔ `rapor_100%.txt`, `rapor_1000.txt` değil), `quoted_comma` (`"rapor, 2023"`), `quoted_alias_literal` (`"medya"` ↔ `medya_listesi.txt`), `exclude_alias` (`!video`), `alias_nested`, `alias_cycle` (error `alias_cycle`), `turkish_case` (`İSTANBUL*` ↔ `istanbul.jpg`; `ı`/`I` ayrımı), `nfd_name` (NFD `şeker.jpg` ↔ `şeker*`), `escaped_quote` (`"a""b"` ↔ `a"b.txt`), `unclosed_quote` (error).
- [ ] **Step 2: Testi yaz** — `TestSearchFilter_Vectors` vektörleri okuyup her `matches`'ın `Match`=true, her `rejects`'in false, `error` doluysa `errors.Is` ile ilgili hata olduğunu doğrular; `TestParseSearchTerms_Grammar` tablo testi (`a, "b, c", !d, !"e"` → 4 terim, doğru Quoted/Exclude).
- [ ] **Step 3: Çalıştır, başarısız olduğunu gör** — `go test ./pkg/ncommander -run 'TestSearchFilter|TestParseSearchTerms' -count=1` → FAIL (tanımsız).
- [ ] **Step 4: Uygula** — `regexp` derlemesi terim başına bir kez; eşleştirme `norm.NFC` + Türkçe küçük harf. Joker kuralı `filterUtils.js` `matchWildcard` ile aynı (noktasız desen uzantısız ada da).
- [ ] **Step 5: Testleri geçir** — aynı komut → PASS.
- [ ] **Step 6: Commit** — `git add pkg/ncommander/search_filter.go pkg/ncommander/search_filter_test.go pkg/ncommander/testdata/search_filter_vectors.json && git commit -m "feat(search): query grammar and wildcard compiler"`

### Task 2: JS filtre eşdeğerliği

**Uygulayan:** Antigravity (gemini-4-hydrogen-medium)

**Files:**
- Modify: `frontend/src/modules/filterUtils.js`
- Create: `frontend/test_search_filter.mjs`
- Modify: `frontend/package.json` (`test:regression` sonuna `&& node test_search_filter.mjs`)

**Interfaces:**
- Consumes: `pkg/ncommander/testdata/search_filter_vectors.json` (Task 1)
- Produces: `export function compileSearchQuery(query, aliases) -> { match(name): boolean }` (hata durumunda `{ error: 'alias_cycle'|'alias_depth'|'unclosed_quote'|'empty' }` fırlatır), `export function parseSearchTerms(query) -> [{text, quoted, exclude}]`. Mevcut `matchWildcard(name, term)` `%`'i `*` gibi kabul edecek şekilde genişler; mevcut çağıranların davranışı başka türlü değişmez.

- [ ] **Step 1: Test yaz** — `test_search_filter.mjs` vektör dosyasını `../pkg/ncommander/testdata/search_filter_vectors.json`'dan okur, Go testindeki aynı üç kontrolü yapar; ayrıca `matchWildcard('ara1bad.com','ara%bad.com') === true`.
- [ ] **Step 2: Çalıştır, başarısız** — `cd frontend && node test_search_filter.mjs` → FAIL.
- [ ] **Step 3: Uygula** — NFC: `name.normalize('NFC')`.
- [ ] **Step 4: Geçir** — `cd frontend && npm run test:regression` → tümü PASS.
- [ ] **Step 5: Commit** — `feat(search): JS query compiler matching Go vectors`

### Task 3: Rumuz deposu (config) ve veri taşıma listesi

**Uygulayan:** Antigravity (gemini-4-hydrogen-medium)

**Files:**
- Create: `pkg/config/search_aliases.go`
- Test: `pkg/config/search_aliases_test.go`
- Modify: `pkg/datamigrate/migrate.go` (taşınacak dosyalar listesine `search_aliases.json`, `search_md5_cache.db`)
- Modify: `build/windows/installer/project.nsi` (aynı liste, v3.6.1 deseni)

**Interfaces:**
- Produces:
  - `const SearchAliasesFileName = "search_aliases.json"`
  - `type SearchAlias struct { Name string \`json:"name"\`; Patterns []string \`json:"patterns"\` }`
  - `func DefaultSearchAliases() []SearchAlias` (Global Constraints'teki 5 rumuz, bu sırayla)
  - `func LoadSearchAliases() ([]SearchAlias, error)` — dosya yoksa varsayılanları **yazar** ve döner; dosya varsa olduğu gibi (boş liste dahil) döner
  - `func SaveSearchAliases(list []SearchAlias) error` — doğrulama: ad `^[\p{L}\p{N}_-]{1,32}$`, Türkçe-duyarsız benzersiz, desen listesi boş değil; `fsutil` atomik yazma; `favorites.go` gibi mutex.

- [ ] **Step 1: Test yaz** — `TestSearchAliases_DefaultsWrittenOnce` (ilk Load varsayılanları yazar; Save([]) sonrası Load boş döner — silinen varsayılan geri gelmez), `TestSearchAliases_Validation` (`"Medya"` ve `"medya"` birlikte → hata; `"a b"` → hata; boş desen → hata), `TestSearchAliases_RoundTrip`. Uygulama dizini mevcut `appdir_testmain_test.go` deseniyle geçici dizine yönlendirilir.
- [ ] **Step 2: Çalıştır, başarısız** — `go test ./pkg/config -run TestSearchAliases -count=1` → FAIL.
- [ ] **Step 3: Uygula.**
- [ ] **Step 4: Geçir** — aynı komut + `go test ./pkg/datamigrate -count=1` + `go test . -run TestInstallerNSI -count=1` → PASS.
- [ ] **Step 5: Commit** — `feat(search): saved filter aliases`

### Task 4: Tarayıcıya akış kancası

**Uygulayan:** Claude

**Files:**
- Modify: `pkg/ncommander/diff_scan.go`, `pkg/ncommander/diff_scan_gdrive.go`
- Test: `pkg/ncommander/diff_scan_sink_test.go`

**Interfaces:**
- Produces:
  - `type ScanSink struct { Visit func(parentRel string, entries []ScanEntry); Unreadable func(rel, reason string); Discard bool }`
  - `func WithScanSink(ctx context.Context, s *ScanSink) context.Context`
  - Davranış: sink varsa her klasör kaydedildikten sonra (kilit dışında) `Visit` çağrılır; `Discard=true` ise `ScanResult.Entries`'e yazılmaz (bellek), sayaçlar ve alt klasör gezintisi aynı kalır. Okunamayan klasörde `Unreadable`. Sink yoksa davranış birebir aynı (fark listesi testleri değişmeden geçer).

- [ ] **Step 1: Test yaz** — sahte `FileSource` (mevcut diff_scan testlerindeki yardımcı) ile 3 seviyeli ağaç: `TestScanSink_VisitsEveryDirOnce` (tüm dosyalar tam bir kez gelir, `Discard` ile `Entries` boş, `Files` sayacı doğru), `TestScanSink_UnreadableReported`, `TestScanSink_GDriveScannerVisits` (mevcut Drive tarayıcı test sahtesiyle).
- [ ] **Step 2: Başarısız** — `go test ./pkg/ncommander -run TestScanSink -count=1` → FAIL.
- [ ] **Step 3: Uygula** — `record` sonrası sink çağrısı; `mu` dışında.
- [ ] **Step 4: Geçir** — `go test ./pkg/ncommander -run 'TestScanSink|TestDiff' -count=1` → PASS.
- [ ] **Step 5: Commit** — `feat(search): streaming sink for tree scanners`

### Task 5: SearchSet deposu ve arama motoru

**Uygulayan:** Claude

**Files:**
- Create: `pkg/ncommander/search_model.go`, `pkg/ncommander/search_store.go`
- Modify: `pkg/ncommander/manager.go` (`Manager`'a `search searchStore` alanı)
- Test: `pkg/ncommander/search_store_test.go`

**Interfaces:**
- Consumes: `CompileSearchQuery` (Task 1), `WithScanSink`, `NewTreeScanner` (Task 4), `Manager.GetSource`.
- Produces:
  - `type SearchRequest struct { SourceKind, RootPath, DriveFolderID, Query string; Aliases []SearchAlias; IncludeDirs bool }` (JSON: snake_case)
  - `type SearchState string` = `running|done|cancelled|error|limit`
  - `type SearchItem struct { ID int64; Name, FullPath, RelPath string; IsDir bool; Size int64; Mtime *time.Time; Ext, DriveID, MimeType, Md5 string; HashState string /* none|same|different|unhashable|error */; GroupID int; OpState string /* ""|queued|copied|moved|deleted|failed */ }`
  - `type SearchSetView struct { ID string; CreatedAt time.Time; Root DiffRoot; Query string; State SearchState; Error string; Dirs, Files, Matched int64; FailedDirs []ScanError; TotalBytes int64 }`
  - `func (m *Manager) StartSearch(ctx context.Context, req SearchRequest) (*SearchSetView, error)` — kökü `normalizeDiffRequest` kurallarıyla normalize eder; sanal kök (`IsVirtual`, Drive `/` ve paylaşılanlar kökü) → `ErrSearchVirtualRoot`; çalışan aramayı iptal eder; eşleşmeyi sink'te yapar (`Discard: true`), öğe kimliği artan sayaç.
  - `func (m *Manager) CancelSearch()`, `func (m *Manager) CurrentSearch() *SearchSetView`, `func (m *Manager) ClearSearch()`
  - Olaylar: `nc:search_progress {id, dirs, files, matched, failed}`, `nc:search_changed {id, state}` (yeni sonuç partileri ≤ 4/sn birleştirilir).
  - İç: `func (s *searchStore) itemsLocked() []SearchItem` (Task 6/7/8 kullanır), `s.mu sync.Mutex`, `s.set *searchSet`, `s.src FileSource`.

- [ ] **Step 1: Test yaz** — `TestSearch_FindsNestedMatches` (3 seviye, `*.jpg` → doğru `RelPath`ler), `TestSearch_IncludeDirs`, `TestSearch_UnreadableDirKeepsGoing` (state `done`, `FailedDirs` 1), `TestSearch_CancelKeepsFound` (state `cancelled`, `Matched > 0`), `TestSearch_NewSearchReplacesOld`, `TestSearch_VirtualRootRejected`, `TestSearch_LimitStops` (limit test için `searchMaxItems` değişkeni 5'e çekilir → state `limit`).
- [ ] **Step 2: Başarısız** — `go test ./pkg/ncommander -run TestSearch_ -count=1` → FAIL.
- [ ] **Step 3: Uygula.**
- [ ] **Step 4: Geçir** — aynı komut, `-race` ile de → PASS.
- [ ] **Step 5: Commit** — `feat(search): backend search set and engine`

### Task 6: Sayfalı sorgu — kolon filtresi, sıralama, seçim çözümü

**Uygulayan:** Antigravity (gemini-4-hydrogen-high)

**Files:**
- Create: `pkg/ncommander/search_query.go`
- Test: `pkg/ncommander/search_query_test.go`

**Interfaces:**
- Consumes: `SearchItem`, `searchStore.itemsLocked()` (Task 5), `CompileSearchQuery` (Ad/Tam Yol/Tür kolon filtreleri aynı derleyiciyle, rumuzsuz).
- Produces:
  - `type SearchView struct { SortCol string /* name|path|size|mtime|ext|same */; SortDesc bool; ColFilters map[string]string; GroupID int; OnlySelectedIDs []int64 }`
  - `type SearchPage struct { Rows []SearchItem; TotalVisible, TotalAll int; VisibleBytes int64 }`
  - `func (m *Manager) SearchPage(view SearchView, offset, limit int) SearchPage` (limit ≤ 1000)
  - `func (m *Manager) SearchResolveIDs(view SearchView) []int64` (görünümün tüm kimlikleri, sırayla)
  - `func parseSizeFilter(s string) (min, max int64, err error)` — `>10MB`, `<1KB`, `1MB-5MB`, `5MB` (= tam), birimler B/KB/MB/GB/TB 1024 tabanlı, ondalık nokta ve virgül.
  - `func parseDateFilter(s string, loc *time.Location) (from, to time.Time, err error)` — `2023`, `2023-05`, `2023-05-01`, `>2023-05-01`, `<2023`, `2023-01..2023-06` (bitiş dahil, dönem sonu).
  - `same` kolon filtresi değerleri: `same|different|none|unhashable` (`error` → `unhashable` ile listelenir).
  - Sıralama kararlı; eşitlikte `RelPath`, sonra `ID`. `same` sıralaması: `GroupID` (0 en sonda).

- [ ] **Step 1: Test yaz** — `TestParseSizeFilter` ve `TestParseDateFilter` tablo testleri (yukarıdaki her biçim + geçersiz `">abc"` hata), `TestSearchPage_SortAndFilter` (10 öğe; boyut azalan + `ext=jpg` → beklenen kimlik sırası), `TestSearchPage_Paging`, `TestSearchResolveIDs_MatchesView`.
- [ ] **Step 2: Başarısız** — `go test ./pkg/ncommander -run 'TestParse(Size|Date)Filter|TestSearchPage|TestSearchResolveIDs' -count=1` → FAIL.
- [ ] **Step 3: Uygula** — her çağrıda filtrelenmiş+sıralı kimlik dizisi önbelleklenir (anahtar: view JSON + set sürüm sayacı); sürüm her yeni sonuç partisi / hash / op_state değişiminde artar.
- [ ] **Step 4: Geçir** → PASS.
- [ ] **Step 5: Commit** — `feat(search): paged query with column filters and sorting`

### Task 7: Arama sonuçlarına işlemler (kopyala/taşı/sil)

**Uygulayan:** Claude (ad üretimi `flattenName` → Antigravity hydrogen-medium, Step 1–4'ün yalnız o kısmı)

**Files:**
- Create: `pkg/ncommander/search_names.go` (saf ad üretimi), `pkg/ncommander/search_jobs.go`
- Modify: `pkg/ncommander/manager.go` (iş bitiş kancası çoklu: `SetJobFinishedHook(func(id, st){ m.diffJobFinished(id, st); m.searchJobFinished(id, st) })`)
- Test: `pkg/ncommander/search_names_test.go`, `pkg/ncommander/search_jobs_test.go`

**Interfaces:**
- Consumes: `searchStore` (Task 5), `SearchResolveIDs` (Task 6), `StartTransferDetailed`, `StartDeleteJob`, `QueueItemDetail{Path, Name, IsDir, RelTarget, Snapshot, TargetName, ExactName}`, `diffItemSnapshot` deseni.
- Produces:
  - `func flattenName(name string, taken func(string) bool) string` (Global Constraints'teki kurallar; `taken` hedefteki + iş içindeki adlar, Türkçe-duyarsız karşılaştırma hedef kaynağın kuralına göre)
  - `type SearchJobRequest struct { SearchID string; Op string /* copy|move|delete */; IDs []int64; View *SearchView; Layout string /* keep_tree|flatten */; Conflict ConflictAction; TargetKind, TargetPath, TargetDriveFolderID string; WorkerCount, MaxSpeedMBps int; PermanentDelete bool }`
  - `type SearchJobPreview struct { Items []SearchItem /* ≤500 */; Files, Dirs int; Bytes int64; Renamed int; SkippedSelf int; RunningSearch bool; Target DiffRoot; PermanentDelete bool }`
  - `func (m *Manager) PreviewSearchJob(req SearchJobRequest) (*SearchJobPreview, error)`, `func (m *Manager) StartSearchJob(ctx context.Context, req SearchJobRequest) ([]string, error)`
  - `func (m *Manager) searchJobFinished(jobID, status string)` — işin set ID'si etkin setle aynı değilse hiçbir şey yapmaz; copy: COMPLETED → `copied`, aksi `failed`; move/delete: her kaynak yolu `Stat` edilir, yoksa `moved`/`deleted`, varsa `failed`; `nc:search_changed {id, state:"ops"}`.
  - Kurallar: `keep_tree` → `RelTarget = parent(RelPath)`; `flatten` → dosyalar `RelTarget=""`, `TargetName=flattenName(...)`, seçili klasörler hedefe tek alt klasör (adı çakışırsa `flattenName`); bir klasör ve altındaki öğe birlikte seçiliyse alttaki çıkarılır; kaynak yolu hedef yoluyla aynıysa atlanır (`SkippedSelf`); Drive öğeleri `DriveID` ile (`ExactName: true`); her öğeye arama anındaki `Snapshot`.

- [ ] **Step 1: Test yaz (ad üretimi)** — `TestFlattenName`: `a.jpg`+{a.jpg} → `a (2).jpg`; {a.jpg, a (2).jpg} → `a (3).jpg`; `arsiv.tar.gz` → `arsiv (2).tar.gz`; `.gitignore` → `.gitignore (2)`; `README` → `README (2)`; `A.JPG`+{a.jpg} (duyarsız hedef) → `A (2).JPG`.
- [ ] **Step 2: Test yaz (işler)** — sahte kaynaklar ve mevcut transfer test kuruluşuyla: `TestSearchJob_KeepTreeTargets` (RelTarget'lar), `TestSearchJob_FlattenRenamesWithinJob` (iki farklı klasörden `a.jpg` → `a.jpg`, `a (2).jpg`), `TestSearchJob_FolderWithChildDeduped`, `TestSearchJob_FolderInFlattenStaysFolder`, `TestSearchJob_MoveOntoSelfSkipped`, `TestSearchJob_DeleteMarksDeleted`, `TestSearchJob_FinishAfterNewSearchIgnored`, `TestSearchJob_DriveUsesID` (aynı adlı iki Drive dosyası, yalnız seçilen işlenir).
- [ ] **Step 3: Başarısız** — `go test ./pkg/ncommander -run 'TestFlattenName|TestSearchJob_' -count=1` → FAIL.
- [ ] **Step 4: Uygula** — `search_names.go` (Antigravity), `search_jobs.go` (Claude).
- [ ] **Step 5: Geçir** — aynı komut + `go test ./pkg/ncommander -run TestDiff -count=1` (kanca değişikliği fark listesini bozmadı) → PASS.
- [ ] **Step 6: Commit** — `feat(search): copy/move/delete jobs from search results`

### Task 8: "Aynı mı?" — gruplama, MD5, önbellek, "gruptan biri hariç seç"

**Uygulayan:** Claude (önbellek `search_md5_cache.go` → Antigravity hydrogen-medium)

**Files:**
- Create: `pkg/ncommander/search_hash.go`, `pkg/ncommander/search_md5_cache.go`
- Test: `pkg/ncommander/search_hash_test.go`, `pkg/ncommander/search_md5_cache_test.go`

**Interfaces:**
- Consumes: `searchStore`, `SearchResolveIDs`, `contentHasher` (`move_verify.go`), `FileSource.Download`, `Stat`.
- Produces:
  - `type SearchHashPreview struct { Candidates, Groups int; LocalBytes, DownloadBytes int64; DownloadByKind map[string]int64; Unhashable int }`
  - `func (m *Manager) PreviewFindDuplicates(searchID string, ids []int64, view *SearchView) (*SearchHashPreview, error)` (ids boşsa view; ikisi de yoksa tüm set)
  - `func (m *Manager) StartFindDuplicates(ctx context.Context, searchID string, ids []int64, view *SearchView) error`, `func (m *Manager) CancelFindDuplicates()`; arama `running` iken `ErrSearchRunning`.
  - `func (m *Manager) SelectAllButOne(searchID string, groupIDs []int, keep string /* shortest_path|oldest|newest */) []int64`
  - Önbellek: `type md5Cache struct{…}`; `func openMD5Cache(path string) (*md5Cache, error)`, `Get(path string, size, mtimeNs int64) (string, bool)`, `Put(path string, size, mtimeNs int64, md5 string) error`, `Prune(olderThan time.Duration) error`; dosya `appdir.Path("search_md5_cache.db")`, tablo `md5_cache(path TEXT PRIMARY KEY, size INTEGER, mtime_ns INTEGER, md5 TEXT, last_seen INTEGER)`; açılışta 90 günden eski kayıtlar silinir.
  - Kurallar: gruplama anahtarı `NFC+Türkçe küçük ad | boyut`; tek kalan → `different`; boyut 0 → `same` (aynı ad); dizinler ve Google Doküman (`mime_type` `application/vnd.google-apps.*` kısayol hariç) → `unhashable`; hash öncesi `Stat` ile boyut kontrolü, değişmişse `error`; Drive `md5Checksum`, Yerel akışla MD5 (eşzamanlılık 2, önbellekli), uzak `Download` → hasher (diske yazmaz, kaynağın mevcut eşzamanlılık sınırı); aynı ad+boyut+MD5 → aynı `GroupID` (1'den), farklı MD5 → `different`; önceden hash'lenmiş öğe (`Md5` dolu ve `HashState` `same|different`) tekrar okunmaz; `nc:search_hash_progress {done, total, bytes}`.

- [ ] **Step 1: Test yaz** — `TestMD5Cache_HitMissAndPrune`; `TestFindDuplicates_GroupsSameContent` (3 aynı + 1 aynı ad/boyut farklı içerik → 1 grup 3 öğe + 1 `different`), `TestFindDuplicates_SingletonsNoIO` (sahte kaynakta Download çağrısı sayısı 0), `TestFindDuplicates_DriveUsesServerMD5` (Download 0), `TestFindDuplicates_GoogleDocUnhashable`, `TestFindDuplicates_NFDNamesGroupTogether`, `TestFindDuplicates_SizeChangedSinceSearch`, `TestFindDuplicates_RejectedWhileSearching`, `TestPreviewFindDuplicates_DownloadBytesOnlyRemote`, `TestSelectAllButOne_ShortestPath`.
- [ ] **Step 2: Başarısız** — `go test ./pkg/ncommander -run 'TestMD5Cache|TestFindDuplicates|TestPreviewFindDuplicates|TestSelectAllButOne' -count=1` → FAIL.
- [ ] **Step 3: Uygula.**
- [ ] **Step 4: Geçir** (`-race` ile) → PASS.
- [ ] **Step 5: Commit** — `feat(search): duplicate check with cached MD5`

### Task 9: Wails bağlamaları

**Uygulayan:** Claude

**Files:**
- Create: `app_search.go`
- Test: `app_search_test.go`
- Regenerate: `frontend/wailsjs/go/main/App.{js,d.ts}`, `frontend/wailsjs/go/models.ts` (`wails generate module`)

**Interfaces:**
- Produces (hepsi `a.ncManager == nil` → `errNCNotStarted`; kaynak doğrulaması `ensureSourceAuthenticated`):
  - `NCSearchStart(req ncommander.SearchRequest) (*ncommander.SearchSetView, error)` — `req.Aliases` boşsa `config.LoadSearchAliases()` ile doldurur
  - `NCSearchCancel()`, `NCSearchCurrent() *ncommander.SearchSetView`, `NCSearchClear()`
  - `NCSearchPage(view ncommander.SearchView, offset, limit int) ncommander.SearchPage`, `NCSearchResolveIDs(view ncommander.SearchView) []int64`
  - `NCSearchPreviewJob(req ncommander.SearchJobRequest) (*ncommander.SearchJobPreview, error)`, `NCSearchStartJob(req ncommander.SearchJobRequest) ([]string, error)`
  - `NCSearchHashPreview(searchID string, ids []int64, view *ncommander.SearchView) (*ncommander.SearchHashPreview, error)`, `NCSearchFindDuplicates(searchID string, ids []int64, view *ncommander.SearchView) error`, `NCSearchCancelDuplicates()`, `NCSearchSelectAllButOne(searchID string, groupIDs []int, keep string) []int64`
  - `NCSearchAliasesGet() ([]config.SearchAlias, error)`, `NCSearchAliasesSave(list []config.SearchAlias) error`
  - `ncommander.SearchAlias` ile `config.SearchAlias` arasında çevirme bu dosyada.

- [ ] **Step 1: Test yaz** — `TestNCSearch_NilManager` (tüm bağlamalar panik yapmadan hata/boş döner), `TestNCSearchStart_LoadsAliases` (geçici appdir, `medya` rumuzu çözülür).
- [ ] **Step 2: Başarısız** — `go test . -run TestNCSearch -count=1` → FAIL.
- [ ] **Step 3: Uygula, bağlamaları üret** — `wails generate module`.
- [ ] **Step 4: Geçir** — `go test . -run TestNCSearch -count=1 && go vet ./...` → PASS.
- [ ] **Step 5: Commit** — `feat(search): Wails bindings` (+ `chore(bindings): regenerate models for search`)

### Task 10: Ön yüz saf yardımcıları (`searchCore.js`)

**Uygulayan:** Antigravity (gemini-4-hydrogen-medium)

**Files:**
- Create: `frontend/src/modules/searchCore.js`, `frontend/test_search_core.mjs`
- Modify: `frontend/package.json` (`test:regression` sonuna ekle)

**Interfaces:**
- Produces (i18n bağımsız; çevirmen `setSearchTranslator(fn)` ile enjekte, `filterUtils.js` deseni):
  - `selectionReduce(state, action)` — `state = {ids:Set, anchor:id|null}`; action türleri `click`, `ctrlClick`, `shiftClick(rangeIds)`, `toggle`, `setAll(ids)`, `clear`, `removeMissing(existingIds)`
  - `formatSearchProgress({dirs, files, matched, failed, state})` → kısa metin
  - `hashStateBadge(item)` → `{text, cls, title}` (`🟰 N`, `≠`, `—`, `⚠`)
  - `confirmSummaryText(preview, op, layout)` → onay metni (spec §7.5 cümleleri: "Seçili 2 klasör tüm içeriğiyle kopyalanacak", "arama sürüyor, yalnızca şu ana kadar bulunanlar", yeniden adlandırma sayısı, kendi üstüne atlanan sayısı)
  - `hashCostText(hashPreview)` → "X dosya, toplam Y GB indirilecek" (yalnız `DownloadBytes > 0` ise onay gerekir: `needsHashConfirm(preview)`)
  - `colFilterHint(col)` → ipucu metni

- [ ] **Step 1: Test yaz** — her fonksiyon için tablo testleri; `shiftClick` aralığı, `removeMissing` silinen satırları düşürür, `needsHashConfirm({DownloadBytes:0})===false`.
- [ ] **Step 2: Başarısız** → `cd frontend && node test_search_core.mjs` FAIL.
- [ ] **Step 3: Uygula.**
- [ ] **Step 4: Geçir** → `npm run test:regression` PASS.
- [ ] **Step 5: Commit** — `feat(search): pure UI helpers`

### Task 11: Arama penceresi (`searchDialog.js`, HTML, CSS)

**Uygulayan:** Antigravity (gemini-4-hydrogen-high), Claude inceler ve tarayıcıda doğrular

**Files:**
- Create: `frontend/src/modules/searchDialog.js`
- Modify: `frontend/index.html` (`#nc-search-modal`, `#nc-search-alias-modal`), `frontend/src/style.css` (Modern + Retro)

**Interfaces:**
- Consumes: Task 9 bağlamaları, Task 10 yardımcıları, `compileSearchQuery` (Task 2; kutuda canlı hata gösterimi), `showAppConfirm` (`dialogs.js`), `t/tf` (`i18n.js`), `getEffectiveMaxSpeedMBps` (`settings.js`).
- Produces:
  - `export function openSearchDialog({ sourceKind, rootPath, driveFolderId, rootDisplay, getTarget, goToPath })` — `getTarget() -> {kind, path, driveFolderId, display}` (karşı panel), `goToPath(kind, dirPath, selectName)` (Task 12)
  - `export function isSearchDialogOpen()`; `export function onSearchStatus(cb)` (rozet için: `{state, matched}`)
  - Olay abonelikleri modül yüklenişinde bir kez (`diffList.js` deseni); pencere kapalıyken de durum tutulur.
  - Davranış (spec §7.1, §7.8): üst satır Nerede/Ne/Rumuzlar▾/Ara/Durdur, "Klasörleri de listele"; ilerleme satırı; tablo sanal kaydırma (görünür satır + 50 tampon, sayfa 200), başlık tıklaması sıralama (▲▼), başlık altı kolon filtre kutuları (300 ms gecikmeli), satır seçimi (`selectionReduce`), Space/Ctrl+A/Shift/Ctrl, Enter/çift tık = `goToPath`, F5/F6/F8 → `NCSearchPreviewJob` → onay (Yapıyı koru / Tek klasöre düzleştir radyo, çakışma seçeneği mevcut NC seçimi, silmede kalıcı silme kutusu) → `NCSearchStartJob`; "🟰 Aynıları bul" (arama sürerken pasif) → `NCSearchHashPreview` → gerekirse onay → `NCSearchFindDuplicates`; "Aynı mı?" rozetine tıklama o grubu süzer (`view.GroupID`, rozet yanında "× grup süzgecini kaldır"); "Gruptan biri hariç seç" (tutulacak: en kısa yol/en eski/en yeni); "okunamadı (N)" açılır bölümü; Esc kapatır (iş sürer); rumuz düzenleme modalı (`NCSearchAliasesGet/Save`).

- [ ] **Step 1: Arayüz iskeletini ve tabloyu kur** — HTML/CSS + `openSearchDialog`; sayfa isteme ve sanal kaydırma.
- [ ] **Step 2: Tarayıcıda doğrula** — `run` becerisiyle uygulamayı aç (dev), yerel bir test ağacında (`/tmp/claude-…/scratchpad/search_tree`, 3 seviye, 2.000 dosya) `*.jpg, !*_tmp*` ara; beklenen: sonuçlar akar, sıralama/filtre çalışır, 2.000 satırda kaydırma akıcı, konsolda hata yok.
- [ ] **Step 3: İşlemler ve "Aynı mı?" akışını bağla.**
- [ ] **Step 4: Tarayıcıda doğrula** — düzleştirerek kopyala (iki `a.jpg` → `a.jpg`, `a (2).jpg` hedefte), "Aynıları bul" → gruplar, "Gruptan biri hariç seç" + sil (çöpe) → satırlar "silindi"; ekran görüntüsü kullanıcıya gönderilir.
- [ ] **Step 5: Commit** — `feat(search): search window UI`

### Task 12: NCommander entegrasyonu

**Uygulayan:** Claude

**Files:**
- Modify: `frontend/src/modules/tabNCommander.js`, `frontend/index.html` (araç çubuğu düğmesi `#nc-toolbar-search-btn`, rozet `#nc-search-status-pill`, sağ tık `#nc-ctx-search-here`)
- Test: `frontend/test_search_nc_integration.mjs` (kısayol eşlemesi saf fonksiyonla), `package.json`

**Interfaces:**
- Consumes: `openSearchDialog`, `isSearchDialogOpen`, `onSearchStatus` (Task 11).
- Produces: `ncGoToPath(panelId, kind, dirPath, selectName)` (`tabNCommander.js`; panel kaynağı farklıysa önce kaynak değiştirir, klasörü yükler, adı seçer ve görünür kaydırır); `export function ncSearchShortcut(e) -> boolean` (Alt+F7, `e.code==='F7' && e.altKey`).
- Davranış: Alt+F7 / araç çubuğu / sağ tık "Burada ara…" aktif paneli kök yapar (sağ tıkta tıklanan klasör); arama penceresi açıkken NC kısayolları mevcut modal korumasıyla engellenir (~7313. satır listesine `isSearchDialogOpen()`); rozet `🔍 Arama sürüyor… (N)` / `🔍 N sonuç`, tıklayınca pencere açılır; kapalı sonuç yoksa gizli.

- [ ] **Step 1: Test yaz** — `ncSearchShortcut` Alt+F7 → true, F7 → false (F7 MkDir korunur).
- [ ] **Step 2: Başarısız → uygula → geçir** — `cd frontend && node test_search_nc_integration.mjs`.
- [ ] **Step 3: Tarayıcıda doğrula** — Alt+F7 açılır; F7 hâlâ klasör oluşturur; Enter ile konuma gidip dosya seçili gelir (Yerel ve Drive panelinde); pencere kapatılıp arama sürerken rozet görünür.
- [ ] **Step 4: Commit** — `feat(search): NCommander entry points and go-to-location`

### Task 13: 9 dil

**Uygulayan:** Antigravity (gemini-4-hydrogen-medium)

**Files:**
- Modify: `lang/lang_*.json` (9 dosya)

**Interfaces:**
- Consumes: Task 5–12'de eklenen tüm `t('…')` anahtarları ve `log_search_NNN` anahtarları (Claude listeyi çıkarıp Türkçe metinleriyle verir: `grep -rhoE "t\\('nc_search_[a-z0-9_]+'|log_search_[0-9]+" frontend/src pkg app_search.go`).

- [ ] **Step 1: Anahtar listesini çıkar ve Antigravity'ye ver** (Türkçe kaynak + bağlam).
- [ ] **Step 2: Doğrula** — `node scripts/sync_langs.mjs --check` (yoksa betiğin raporu) → 9 dosya simetrik, eksik/fazla anahtar yok; `go test ./pkg/i18n -count=1` → PASS.
- [ ] **Step 3: Commit** — `feat(search): translations for 9 languages`

### Task 14: Drive hızlı arama yolu

**Uygulayan:** Claude

**Files:**
- Create: `pkg/ncommander/search_scan_gdrive.go`
- Test: `pkg/ncommander/search_scan_gdrive_test.go`

**Interfaces:**
- Consumes: Task 5 motoru (Drive kaynağında önce bu yol denenir, hata olursa `NewTreeScanner` yoluna düşer ve `INFO` loglanır).
- Produces: `func driveFastSearch(ctx context.Context, src *GDriveFileSource, rootFolderID, rootPath string, sink *ScanSink) (handled bool, err error)` — (1) yalnız klasörleri gezerek `folderID → relPath` haritası; (2) klasör sayısı ≤ 50 ise `('id1' in parents or …)` 40'arlı parçalar, aksi halde `trashed=false` tüm dosyalar (`corpora=user`; paylaşılan sürücü kökünde `handled=false`) + `parents ∈ harita` süzmesi; (3) eşleşme sink'te (Task 5'teki aynı derlenmiş sorgu). `fields`: `nextPageToken, files(id,name,parents,size,modifiedTime,md5Checksum,mimeType,shortcutDetails)`.

- [ ] **Step 1: Test yaz** — Drive sahte sunucusu (mevcut `gdrive_source` testlerindeki `httptest` deseni) ile: `TestDriveFastSearch_EqualsTreeScan` (aynı ağaçta hızlı yol ve `gdriveScanner` aynı `RelPath` kümesini verir; aynı adlı kardeşler ve çoklu ebeveynli klasör dahil), `TestDriveFastSearch_FallbackOnError`, `TestDriveFastSearch_ShortcutsNotFollowed`.
- [ ] **Step 2: Başarısız → uygula → geçir** — `go test ./pkg/ncommander -run TestDriveFastSearch -count=1`.
- [ ] **Step 3: Commit** — `feat(search): fast Drive search path`

### Task 15: Son doğrulama

**Uygulayan:** Claude

- [ ] **Step 1:** `make test` → tüm Go ve ön yüz testleri PASS (çıktı kaydedilir).
- [ ] **Step 2:** `go vet ./... && go test -race ./pkg/ncommander -run 'Search|ScanSink|FindDuplicates|MD5Cache|FlattenName' -count=1` → PASS.
- [ ] **Step 3:** Uygulamada uçtan uca senaryo (spec §8): yerel ağaçta `medya, !*.tmp` → düzleştirerek kopyala → Aynıları bul → gruptan biri hariç sil; Drive panelinde aynı sorgu; SFTP/FTP test sunucusunda (`TEST_INFRA.md`) arama + indirme onaylı hash. Ekran görüntüleri kullanıcıya.
- [ ] **Step 4:** Tüm dalın gözden geçirilmesi (`superpowers:requesting-code-review`).
- [ ] **Step 5:** `PROJECT_STATE.md` ve `CHANGELOG.md`'ye madde (sürüm numarası kullanıcıya sorulduktan sonra; derleme ayrıca onaylı).
