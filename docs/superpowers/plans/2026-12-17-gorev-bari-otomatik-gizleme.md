# Biten Görev Barını Otomatik Gizleme — Uygulama Planı

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Hatasız biten işlerin ilerleme barı, kullanıcı pencereye bakarken ayarlanan süre (varsayılan 8 sn) dolunca kendiliğinden kapansın.

**Architecture:** DOM'suz saf kurallar `progressAutoHideCore.js` içinde, zamanlayıcı ve dikkat takibi `progressAutoHide.js` içinde. Tek bir 250 ms'lik ticker tüm kurulu barları yönetir. Süre dolunca barın kendi ✕ düğmesine `click()` yapılır, böylece ✕ ile aynı kod yolu çalışır. Go tarafına sadece ayarın saklandığı int alan eklenir.

**Tech Stack:** Vanilla JS (Vite, Wails v2 WebView), node `assert` regresyon betikleri, Go `pkg/config`.

**Spec:** `docs/superpowers/specs/2026-12-17-gorev-bari-otomatik-gizleme-design.md`

## Global Constraints

- Varsayılan 8 sn; -1 = kapalı (sadece ✕); en düşük 5; en yüksek 3600.
- Ayar anahtarı: `progress_auto_hide_sec` (config.json). Saklanan 0 / alan yok = varsayılan 8.
- Hatalı, halt veya PAUSED_QUOTA ile biten barlar otomatik kapanmaz.
- Dikkat = `document.hasFocus()` VE `document.visibilityState === 'visible'` VE `#app-dialog-modal` açık değil (`style.display !== 'flex'`) VE fare bar üzerinde değil VE son fare/klavye hareketi `finishedAt - 5000` ms'den yeni.
- Dikkat yokken sayaç tam süreye geri döner.
- Metinler yalnızca `textContent` ile yazılır (projenin CSP / XSS kuralı). Satır içi `onclick` yok.
- Yeni metin anahtarları 9 dil dosyasının hepsine (`lang/lang_*.json`) ve `frontend/src/modules/i18n.js` içindeki TR yedeklerine eklenir.

## Review Focus

1. **Kuyrukta sıradaki iş hemen başlarsa:** NCommander bitip yeni iş başlıyorsa (`showOperationProgress`) sayaç iptal olmalı. Bar yeni işin ortasında kapanmamalı. → Task 3 Step 1'deki statik test + Task 4 elle test.
2. **Kullanıcı ✕'e kendisi basarsa:** zamanlayıcı ve geri sayım yazısı temizlenmeli, ikinci bir `click()` tetiklenmemeli. → Task 2 Step 1 (`cancel` sonrası tick'te `onExpire` çağrılmaz).
3. **Uyarı penceresi açıkken süre dolması:** İndirme/Yükleme/Gmail/Dedup bitince açılan uyarı kapanmadan sayaç ilerlememeli. → Task 1 `hasAttention` testi (`modalOpen: true` → false).
4. **Bozuk ayar değeri:** kutuya boş, harf, 0, 2, 99999 veya -7 girilirse uygulama çökmemeli, değer normalize edilmeli. → Task 1 `normalizeAutoHideSec` testleri.
5. **Uygulama iş bittiğinde zaten kullanılıyorsa:** bitişten 5 sn önce fare hareketi varsa sayaç ek harekete gerek kalmadan başlamalı. → Task 1 `hasAttention` testi.

---

### Task 1: Saf kurallar modülü

**Files:**
- Create: `frontend/src/modules/progressAutoHideCore.js`
- Create: `frontend/test_progress_autohide.mjs`
- Modify: `frontend/package.json` (`test:regression` sonuna `&& node test_progress_autohide.mjs`)

**Interfaces:**
- Produces:
  - `DEFAULT_AUTO_HIDE_SEC = 8`, `MIN_AUTO_HIDE_SEC = 5`, `MAX_AUTO_HIDE_SEC = 3600`, `RECENT_ACTIVITY_MS = 5000`
  - `normalizeAutoHideSec(raw: any) -> number` (sonuç -1 veya 5..3600 arası bir tam sayı)
  - `hasAttention({ focused, visible, modalOpen, hovered, lastActivityAt, finishedAt }: object) -> boolean`
  - `stepCountdown(remainingMs: number, fullMs: number, dtMs: number, attention: boolean) -> number`
  - `isCleanFinish(kind: 'nc'|'download'|'upload'|'gmail'|'dedup', data: object) -> boolean`

- [ ] **Step 1: Write the failing test** — `frontend/test_progress_autohide.mjs` (`test_difflist_regression.mjs` gibi; DOM yok):

```js
import assert from 'node:assert/strict';
import { DEFAULT_AUTO_HIDE_SEC, normalizeAutoHideSec, hasAttention, stepCountdown, isCleanFinish } from './src/modules/progressAutoHideCore.js';

assert.equal(DEFAULT_AUTO_HIDE_SEC, 8);
for (const v of [undefined, null, '', 'abc', 0, '0', NaN]) assert.equal(normalizeAutoHideSec(v), 8, String(v));
assert.equal(normalizeAutoHideSec(-1), -1);
assert.equal(normalizeAutoHideSec('-1'), -1);
assert.equal(normalizeAutoHideSec(-7), -1);
assert.equal(normalizeAutoHideSec(2), 5);
assert.equal(normalizeAutoHideSec('12'), 12);
assert.equal(normalizeAutoHideSec(12.6), 13);
assert.equal(normalizeAutoHideSec(99999), 3600);

const base = { focused: true, visible: true, modalOpen: false, hovered: false, finishedAt: 10000, lastActivityAt: 10001 };
assert.equal(hasAttention(base), true);
assert.equal(hasAttention({ ...base, focused: false }), false);
assert.equal(hasAttention({ ...base, visible: false }), false);
assert.equal(hasAttention({ ...base, modalOpen: true }), false);
assert.equal(hasAttention({ ...base, hovered: true }), false);
assert.equal(hasAttention({ ...base, lastActivityAt: 5000 }), true);   // bitişten tam 5 sn önce
assert.equal(hasAttention({ ...base, lastActivityAt: 4999 }), false);  // daha eski → masada değil
assert.equal(hasAttention({ ...base, lastActivityAt: 0 }), false);

assert.equal(stepCountdown(8000, 8000, 250, true), 7750);
assert.equal(stepCountdown(100, 8000, 250, true), 0);
assert.equal(stepCountdown(3000, 8000, 250, false), 8000);             // dikkat gidince tam süre

assert.equal(isCleanFinish('nc', { view: { halted: false, showErrorsAlert: false } }), true);
assert.equal(isCleanFinish('nc', { view: { halted: true, showErrorsAlert: false } }), false);
assert.equal(isCleanFinish('nc', { view: { halted: false, showErrorsAlert: true } }), false);
assert.equal(isCleanFinish('download', { stopped: false }), true);
assert.equal(isCleanFinish('download', { stopped: true }), true);
assert.equal(isCleanFinish('download', { halt_code: 'drive_full' }), false);
assert.equal(isCleanFinish('upload', { halt_code: 'daily_limit', stopped: true }), true);
assert.equal(isCleanFinish('gmail', { stopped: true }), true);
assert.equal(isCleanFinish('dedup', { stopped: false }), true);
assert.equal(isCleanFinish('dedup', { stopped: true }), false);
console.log('progress autohide core OK');
```

- [ ] **Step 2: Run test to verify it fails**

Run: `cd frontend && node test_progress_autohide.mjs`
Expected: FAIL, `Cannot find module ... progressAutoHideCore.js`

- [ ] **Step 3: Implement `progressAutoHideCore.js`**

Kararlar:
- `normalizeAutoHideSec`: `Number(raw)`. Sonlu değilse veya 0 ise → 8. `< 0` → -1. Diğerleri: `Math.round`, sonra 5..3600 aralığına sıkıştırılır.
- `isCleanFinish`:
  - `nc` → `!data.view.halted && !data.view.showErrorsAlert`.
  - `download` ve `upload` → `!(data.halt_code && !data.stopped)` (`main.js` içindeki halt koşulunun aynısı).
  - `gmail` → `true`. Gmail bitiş olayında hata alanı yok.
  - `dedup` → `!data.stopped`. Go tarafındaki dedup hatası `Stopped: true` ile geliyor. Kullanıcının kendi durdurmasından ayırt edilemediği için açık kalır.
- Dosyada import ve DOM erişimi yok.

- [ ] **Step 4: Run test to verify it passes**

Run: `cd frontend && node test_progress_autohide.mjs`
Expected: `progress autohide core OK`

- [ ] **Step 5: Commit**

```bash
git add -- frontend/src/modules/progressAutoHideCore.js frontend/test_progress_autohide.mjs frontend/package.json
git commit -m "feat(ui): pure rules for auto-hiding finished progress bars"
```

---

### Task 2: Zamanlayıcı ve dikkat takibi denetleyicisi

**Files:**
- Create: `frontend/src/modules/progressAutoHide.js`
- Modify: `frontend/test_progress_autohide.mjs` (denetleyici testleri, sahte `document` / `window` ile)
- Modify: `frontend/src/style.css` (`.progress-autohide-countdown`)

**Interfaces:**
- Consumes: Task 1'in tüm dışa aktarımları; `t`, `tf` (`./i18n.js`). Node testinde i18n'in yan etkisi sorun çıkarırsa `progressAutoHide.js` translator'ı `setAutoHideTranslator(fn)` ile alır (diffListCore'daki desen).
- Produces:
  - `scheduleAutoHide(id: string, { container: HTMLElement, closeBtn: HTMLElement }) -> void`. Süre `#progress-autohide-sec-input` değerinden, `normalizeAutoHideSec` ile okunur. -1 ise hiçbir şey yapmaz.
  - `cancelAutoHide(id: string) -> void`
  - `initProgressAutoHide() -> void`. Belge düzeyinde `pointermove`, `pointerdown`, `keydown`, `wheel` dinleyicilerini `{ passive: true, capture: true }` ile bir kez kurar ve `lastActivityAt = Date.now()` günceller.
  - Test kancası: `_tickForTest(dtMs: number) -> void`

Davranış:
- `schedule`:
  - Aynı id için önceki kaydı iptal eder.
  - `finishedAt = Date.now()` alır.
  - `container` üzerinde `mouseenter` / `mouseleave` ile `hovered` durumunu tutar.
  - `closeBtn`'e `{ once: true }` click dinleyicisi ekler; bu dinleyici `cancelAutoHide(id)` çağırır.
  - `closeBtn`'den hemen önce bir `<span class="progress-autohide-countdown">` ekler. `title` = `t('progress_autohide_title')`, metin = `tf('progress_autohide_countdown', '{sec} sn', { sec })` (kalan saniye yukarı yuvarlanır).
- Ticker:
  - Kayıt varken tek bir `setInterval(250)` çalışır, kayıt kalmayınca durur.
  - Her tick'te `focused = document.hasFocus()` okunur. Odak olaylarına güvenmek yerine her tick'te sorgulanır; WebView odak olaylarını güvenilir vermese de doğru çalışır.
  - `visible = document.visibilityState === 'visible'`.
  - `modalOpen = document.getElementById('app-dialog-modal')?.style.display === 'flex'`.
  - `stepCountdown` uygulanır. Sonuç 0 ise kayıt silinir, span kaldırılır, `closeBtn.click()` çağrılır.
- `cancel`: span'ı ve dinleyicileri kaldırır, kaydı siler.

- [ ] **Step 1: Write the failing test** (aynı dosyaya, sahte DOM ile):
  - `schedule('x', …)` + `hasFocus` true + `_tickForTest`'ten önce bir aktivite → 8000 ms tick sonrası `closeBtn.clicks === 1`.
  - Aynı kurulumda `hasFocus` false → 20 000 ms tick sonrası `clicks === 0`. Sonra odak gelince 8000 ms → `clicks === 1`.
  - `schedule`, ardından `cancelAutoHide('x')`, ardından 10 000 ms tick → `clicks === 0` ve container'da `.progress-autohide-countdown` yok.
  - Input değeri `-1` → `schedule` span eklemez, 10 000 ms → `clicks === 0`.
  - `closeBtn` kullanıcı tarafından tıklanırsa (dinleyici çalışır), sonraki tick'lerde ek `click` yok.

- [ ] **Step 2: Run test to verify it fails**

Run: `cd frontend && node test_progress_autohide.mjs`
Expected: FAIL, `progressAutoHide.js` bulunamadı.

- [ ] **Step 3: Implement `progressAutoHide.js` and CSS**

`.progress-autohide-countdown`: küçük (11 px), `opacity: .75`, `margin-right: 6px`, `font-variant-numeric: tabular-nums`. Renk barın başlık rengini devralsın.

- [ ] **Step 4: Run test to verify it passes**

Run: `cd frontend && node test_progress_autohide.mjs`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add -- frontend/src/modules/progressAutoHide.js frontend/test_progress_autohide.mjs frontend/src/style.css
git commit -m "feat(ui): attention-aware countdown that closes finished progress bars"
```

---

### Task 3: Barlara bağlama, ayar ve çeviriler

**Files:**
- Modify: `frontend/src/modules/tabNCommander.js`
  - `onTransferFinished`: `isCleanFinish('nc', { view })` true ise `scheduleAutoHide('nc', { container: card, closeBtn: btnClose })`.
  - `showOperationProgress`: başına `cancelAutoHide('nc')`.
- Modify: `frontend/src/main.js`
  - `sync:finished` / `upload:finished` / `gmail:finished` / `dedup:finished`: `isCleanFinish(kind, data)` true ise `scheduleAutoHide`. Kart = ilgili `*-progress-section`, düğme = `btn-close-*-progress`.
  - `sync:start` / `upload:start` / `gmail:start` / `dedup:start`: `cancelAutoHide(kind)`.
  - `initProgressAutoHide()` uygulama açılışında bir kez çağrılır.
  - `loadInitialData`: `#progress-autohide-sec-input.value = normalizeAutoHideSec(cfg.progress_auto_hide_sec)`.
- Modify: `frontend/src/modules/settings.js`
  - `executeSaveConfig` → `progress_auto_hide_sec: normalizeAutoHideSec(input.value)`. Normalize edilen değer kutuya geri yazılır.
  - Kutuya `change` → `autoSaveConfig`.
- Modify: `frontend/index.html`. Genel sekmede bildirim satırının hemen altına:
  - Bir etiket (`data-i18n="label_progress_autohide_sec"`).
  - `<input type="number" id="progress-autohide-sec-input" min="-1" max="3600" step="1" value="8">`.
  - Açıklama metni (`data-i18n="hint_progress_autohide_sec"`).
  - Stil, mevcut checkbox satırlarıyla aynı.
- Modify: `lang/lang_{tr,en,de,es,fr,ru,ar,el,fa}.json` ve `frontend/src/modules/i18n.js` (TR yedekleri).
- Modify: `pkg/config/config.go`
  - `ProgressAutoHideSec int` alanı, `json:"progress_auto_hide_sec"`. Saklanan 0 = varsayılan; normalizasyon ön yüzde yapılır.
- Create: `pkg/config/progress_autohide_setting_test.go`
- Modify: `frontend/test_progress_autohide.mjs` (statik kontroller)

Metinler (tr / en kesin; diğer diller doğal çeviri):

| Anahtar | tr | en |
|---|---|---|
| `label_progress_autohide_sec` | Biten görev barını otomatik gizle (saniye) | Auto-hide finished task bar (seconds) |
| `hint_progress_autohide_sec` | Varsayılan 8. -1 girerseniz bar sadece ✕ ile kapanır. Sayaç yalnızca pencere öndeyken işler; hatalı işlerin barı açık kalır. | Default 8. Enter -1 to close the bar only with ✕. The countdown runs only while the window is in front; bars of failed tasks stay open. |
| `progress_autohide_countdown` | {sec} sn | {sec} s |
| `progress_autohide_title` | Bu bar birazdan kendiliğinden kapanacak. Fare üzerindeyken bekler. | This bar will close by itself shortly. It waits while the pointer is over it. |

**Interfaces:**
- Consumes: `scheduleAutoHide`, `cancelAutoHide`, `initProgressAutoHide` (Task 2); `normalizeAutoHideSec`, `isCleanFinish` (Task 1).

- [ ] **Step 1: Write the failing tests**

`test_progress_autohide.mjs` sonuna statik kontroller (`test_service_settings.mjs` desenindeki gibi `readText`):
- `index.html` içinde `id="progress-autohide-sec-input"` var.
- 9 dil dosyasının her birinde yukarıdaki 4 anahtar var; `progress_autohide_countdown` değeri `{sec}` içeriyor.
- `tabNCommander.js` içindeki `showOperationProgress` gövdesinde `cancelAutoHide('nc')` geçiyor; `onTransferFinished` gövdesinde `scheduleAutoHide('nc'` geçiyor.
- `main.js` içinde 4 türün her biri (`download`, `upload`, `gmail`, `dedup`) için hem `scheduleAutoHide('<kind>'` hem `cancelAutoHide('<kind>')` geçiyor.
- `settings.js` içinde `progress_auto_hide_sec:` geçiyor.

`pkg/config/progress_autohide_setting_test.go` (`cleanup_setting_wp7_test.go` desenindeki `writeConfigJSON` ile):
- `TestProgressAutoHide_OldConfigWithoutKeyIsZero`: `{"selected_language":"en"}` → `cfg.ProgressAutoHideSec == 0`.
- `TestProgressAutoHide_SaveLoadRoundTrip`: önce -1, sonra 30 kaydedilip okunduğunda aynı değer geri geliyor.

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd frontend && node test_progress_autohide.mjs`, ardından `go test ./pkg/config/ -run ProgressAutoHide`
Expected: ikisi de FAIL (eksik id, anahtar ve alan).

- [ ] **Step 3: Implement the wiring, setting, translations and Go field** (yukarıdaki dosya listesine göre)

- [ ] **Step 4: Run all tests to verify they pass**

Run: `cd frontend && npm run test:regression && npm run build`, ardından `go test ./pkg/config/ ./pkg/i18n/` ve `go vet ./...`
Expected: tümü PASS / başarılı build.

- [ ] **Step 5: Commit**

```bash
git add -- frontend/src/modules/tabNCommander.js frontend/src/main.js frontend/src/modules/settings.js frontend/index.html frontend/src/modules/i18n.js lang/ pkg/config/config.go pkg/config/progress_autohide_setting_test.go frontend/test_progress_autohide.mjs
git commit -m "feat(ui): auto-hide finished progress bars after a configurable delay"
```

---

### Task 4: Gerçek uygulamada doğrulama (Linux)

**Files:** yok (yalnızca doğrulama; bulunan hata ilgili task'a geri döner)

- [ ] **Step 1:** `wails dev` (veya projenin `run` yolu) ile uygulamayı aç.
- [ ] **Step 2:** NCommander'da küçük bir kopyalama yap, fareyi oynat → bar ~8 sn içinde kapanıyor, ✕ yanında geri sayım görünüyor.
- [ ] **Step 3:** Kopyalama sırasında pencereyi küçült, iş bitsin, 20 sn bekle, geri getir → bar duruyor. Fare hareketiyle sayaç başlıyor.
- [ ] **Step 4:** Fare bar üzerindeyken sayaç tam süreye dönüp bekliyor.
- [ ] **Step 5:** Ayara -1 gir → bar kapanmıyor, geri sayım yok. Uygulamayı yeniden açınca değer korunuyor.
- [ ] **Step 6:** Kuyruğa 2 iş at → birinci bitince sayaç başlasa bile ikinci iş başlayınca iptal oluyor.
- [ ] **Step 7:** Linux WebKitGTK'da `document.hasFocus()` küçültmede `false` dönmüyorsa: spec'teki Yaklaşım B'yi (Go `window:attention` olayı) ayrı bir task olarak ekle ve kullanıcıya bildir.
- [ ] **Step 8:** Windows (WebView2) doğrulaması derleme sonrası canlı testte kullanıcıyla yapılır. Derleme için AGENTS.md gereği önce sürüm numarası sorulur.
