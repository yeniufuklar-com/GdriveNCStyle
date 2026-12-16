// Regression tests for auto-hiding finished progress bars.
// Part 1: pure rules (progressAutoHideCore.js, no DOM, no Wails).
import assert from 'node:assert/strict';
import {
    DEFAULT_AUTO_HIDE_SEC, normalizeAutoHideSec, hasAttention, stepCountdown, isCleanFinish, clampTickDt
} from './src/modules/progressAutoHideCore.js';

// --- normalizeAutoHideSec: stored 0 / missing / junk → default 8 ---
assert.equal(DEFAULT_AUTO_HIDE_SEC, 8);
for (const v of [undefined, null, '', 'abc', 0, '0', NaN]) assert.equal(normalizeAutoHideSec(v), 8, String(v));
assert.equal(normalizeAutoHideSec(-1), -1);
assert.equal(normalizeAutoHideSec('-1'), -1);
assert.equal(normalizeAutoHideSec(-7), -1);
assert.equal(normalizeAutoHideSec(2), 5);
assert.equal(normalizeAutoHideSec('12'), 12);
assert.equal(normalizeAutoHideSec(12.6), 13);
assert.equal(normalizeAutoHideSec(99999), 3600);

// --- hasAttention: focused + visible + no modal + not hovered + recent input ---
const base = { focused: true, visible: true, rendered: true, modalOpen: false, hovered: false, finishedAt: 10000, lastActivityAt: 10001 };
assert.equal(hasAttention(base), true);
assert.equal(hasAttention({ ...base, rendered: false }), false);  // bar on an inactive tab
assert.equal(hasAttention({ ...base, focused: false }), false);
assert.equal(hasAttention({ ...base, visible: false }), false);
assert.equal(hasAttention({ ...base, modalOpen: true }), false);
assert.equal(hasAttention({ ...base, hovered: true }), false);
assert.equal(hasAttention({ ...base, lastActivityAt: 5000 }), true);   // exactly 5 s before finish
assert.equal(hasAttention({ ...base, lastActivityAt: 4999 }), false);  // older → user may be away
assert.equal(hasAttention({ ...base, lastActivityAt: 0 }), false);

// --- stepCountdown: counts down with attention, back to full without ---
assert.equal(stepCountdown(8000, 8000, 250, true), 7750);
assert.equal(stepCountdown(100, 8000, 250, true), 0);
assert.equal(stepCountdown(3000, 8000, 250, false), 8000);
// clampTickDt: a throttled / asleep page must not eat the countdown in one tick
assert.equal(clampTickDt(3600000, 250), 500);
assert.equal(clampTickDt(260, 250), 260);
assert.equal(clampTickDt(-5, 250), 0);

// --- isCleanFinish: failed / halted / paused bars stay open ---
assert.equal(isCleanFinish('nc', { view: { halted: false, showErrorsAlert: false } }), true);
assert.equal(isCleanFinish('nc', { view: { halted: true, showErrorsAlert: false } }), false);
assert.equal(isCleanFinish('nc', { view: { halted: false, showErrorsAlert: true } }), false);
assert.equal(isCleanFinish('nc', { view: { halted: false, showErrorsAlert: false, warning: true } }), false); // skipped items
assert.equal(isCleanFinish('download', { stopped: false }), true);
assert.equal(isCleanFinish('download', { stopped: true }), true);
assert.equal(isCleanFinish('download', { halt_code: 'drive_full' }), false);
assert.equal(isCleanFinish('upload', { halt_code: 'daily_limit', stopped: true }), true);
assert.equal(isCleanFinish('gmail', { stopped: true }), true);
assert.equal(isCleanFinish('dedup', { stopped: false }), true);
assert.equal(isCleanFinish('dedup', { stopped: true }), false);
console.log('progress autohide core OK');

// Part 2: the timer controller (progressAutoHide.js) on a minimal fake DOM.
class FakeEl {
    constructor(tag = 'div') { this.tag = tag; this.children = []; this.listeners = {}; this.style = {}; this.parentNode = null; this.className = ''; this.textContent = ''; this.title = ''; this.clicks = 0; }
    addEventListener(type, fn, opts) { (this.listeners[type] ||= []).push({ fn, once: !!(opts && opts.once) }); }
    removeEventListener(type, fn) { this.listeners[type] = (this.listeners[type] || []).filter(l => l.fn !== fn); }
    dispatch(type) { this.dispatchEvent({ type, bubbles: false }); }
    dispatchEvent(ev) {
        if (ev.type === 'click') this.clicks++;
        for (const l of [...(this.listeners[ev.type] || [])]) { if (l.once) this.removeEventListener(ev.type, l.fn); l.fn(ev); }
        if (ev.bubbles && this.parentNode) this.parentNode.dispatchEvent(ev);
        return true;
    }
    click() { this.dispatchEvent({ type: 'click', bubbles: true }); }
    getClientRects() { return (this.rendered === false || this.style.display === 'none') ? [] : [{}]; }
    insertBefore(child, ref) { child.parentNode = this; const i = this.children.indexOf(ref); this.children.splice(i < 0 ? this.children.length : i, 0, child); }
    appendChild(child) { this.insertBefore(child, null); }
    remove() { if (this.parentNode) { this.parentNode.children = this.parentNode.children.filter(c => c !== this); this.parentNode = null; } }
    matches() { return false; }
    querySelector(sel) {
        const cls = sel.replace(/^\./, '');
        for (const c of this.children) { if (c.className === cls) return c; const d = c.querySelector(sel); if (d) return d; }
        return null;
    }
}
const doc = new FakeEl('document');
let focused = true;
const secInput = new FakeEl('input'); secInput.value = '8';
const modal = new FakeEl('div'); modal.style.display = 'none';
const settingsModal = new FakeEl('div'); settingsModal.style.display = 'none';
doc.hasFocus = () => focused;
doc.visibilityState = 'visible';
doc.getElementById = (id) => ({ 'progress-autohide-sec-input': secInput, 'app-dialog-modal': modal }[id] || null);
doc.createElement = (tag) => new FakeEl(tag);
doc.querySelectorAll = (sel) => (sel === '.modal-overlay' ? [modal, settingsModal] : []);
globalThis.document = doc;
let intervalCb = null;
globalThis.setInterval = (cb) => { intervalCb = cb; return 1; };   // ticks are driven by _tickForTest
globalThis.clearInterval = () => {};

const ah = await import('./src/modules/progressAutoHide.js');
ah.initProgressAutoHide();

function makeBar() {
    const container = new FakeEl('section');
    const header = new FakeEl('div');
    const closeBtn = new FakeEl('button');
    container.appendChild(header);
    header.appendChild(closeBtn);
    return { container, closeBtn };
}
const countdownOf = (bar) => bar.container.querySelector('.progress-autohide-countdown');

// Attended: closes via ✕ after the full delay, shows the countdown meanwhile.
{
    const bar = makeBar();
    doc.dispatch('pointermove');
    ah.scheduleAutoHide('a', bar);
    assert.ok(countdownOf(bar), 'countdown span shown');
    assert.equal(countdownOf(bar).textContent, '8 sn');
    ah._tickForTest(7000);
    assert.equal(bar.closeBtn.clicks, 0);
    assert.equal(countdownOf(bar).textContent, '1 sn');
    ah._tickForTest(1000);
    assert.equal(bar.closeBtn.clicks, 1);
    assert.equal(countdownOf(bar), null, 'countdown removed after hide');
    ah._tickForTest(10000);
    assert.equal(bar.closeBtn.clicks, 1, 'no second click');
}
// Window not focused (minimised / tray / other app): never counts; starts once back.
{
    const bar = makeBar();
    doc.dispatch('keydown');
    ah.scheduleAutoHide('b', bar);
    focused = false;
    ah._tickForTest(20000);
    assert.equal(bar.closeBtn.clicks, 0);
    focused = true;
    ah._tickForTest(7999);
    assert.equal(bar.closeBtn.clicks, 0, 'full delay again after attention returns');
    ah._tickForTest(1);
    assert.equal(bar.closeBtn.clicks, 1);
}
// An app dialog open: waits for it.
{
    const bar = makeBar();
    doc.dispatch('pointerdown');
    ah.scheduleAutoHide('c', bar);
    modal.style.display = 'flex';
    ah._tickForTest(20000);
    assert.equal(bar.closeBtn.clicks, 0);
    modal.style.display = 'none';
    ah._tickForTest(8000);
    assert.equal(bar.closeBtn.clicks, 1);
}
// Pointer on the bar: waits.
{
    const bar = makeBar();
    doc.dispatch('wheel');
    ah.scheduleAutoHide('d', bar);
    bar.container.dispatch('mouseenter');
    ah._tickForTest(20000);
    assert.equal(bar.closeBtn.clicks, 0);
    bar.container.dispatch('mouseleave');
    ah._tickForTest(8000);
    assert.equal(bar.closeBtn.clicks, 1);
}
// cancelAutoHide: no click, countdown gone.
{
    const bar = makeBar();
    doc.dispatch('pointermove');
    ah.scheduleAutoHide('e', bar);
    ah.cancelAutoHide('e');
    ah._tickForTest(10000);
    assert.equal(bar.closeBtn.clicks, 0);
    assert.equal(countdownOf(bar), null);
}
// User presses ✕ first: timer drops, no extra click later.
{
    const bar = makeBar();
    doc.dispatch('pointermove');
    ah.scheduleAutoHide('f', bar);
    bar.closeBtn.click();
    assert.equal(countdownOf(bar), null);
    ah._tickForTest(10000);
    assert.equal(bar.closeBtn.clicks, 1);
}
// Setting -1: off, nothing shown.
{
    const bar = makeBar();
    secInput.value = '-1';
    doc.dispatch('pointermove');
    ah.scheduleAutoHide('g', bar);
    assert.equal(countdownOf(bar), null);
    ah._tickForTest(10000);
    assert.equal(bar.closeBtn.clicks, 0);
    secInput.value = '8';
}
// Re-scheduling the same id replaces the old timer (one countdown, one click).
{
    const bar = makeBar();
    doc.dispatch('pointermove');
    ah.scheduleAutoHide('h', bar);
    ah.scheduleAutoHide('h', bar);
    assert.equal(bar.container.children[0].children.filter(c => c.className === 'progress-autohide-countdown').length, 1);
    ah._tickForTest(8000);
    assert.equal(bar.closeBtn.clicks, 1);
}
// Bar not rendered (its tab is inactive): waits until it is shown again.
{
    const bar = makeBar();
    doc.dispatch('pointermove');
    ah.scheduleAutoHide('i', bar);
    bar.container.rendered = false;
    ah._tickForTest(20000);
    assert.equal(bar.closeBtn.clicks, 0, 'hidden tab must not count');
    bar.container.rendered = true;
    ah._tickForTest(8000);
    assert.equal(bar.closeBtn.clicks, 1);
}
// Any other modal overlay (settings, viewer...) open: waits.
{
    const bar = makeBar();
    doc.dispatch('pointermove');
    ah.scheduleAutoHide('j', bar);
    settingsModal.style.display = 'flex';
    ah._tickForTest(20000);
    assert.equal(bar.closeBtn.clicks, 0, 'open settings modal must not count');
    settingsModal.style.display = 'none';
    ah._tickForTest(8000);
    assert.equal(bar.closeBtn.clicks, 1);
}
// The expiry click must not bubble (window "click outside" handlers close open menus).
{
    const bar = makeBar();
    doc.dispatch('pointermove');
    ah.scheduleAutoHide('k', bar);
    ah._tickForTest(8000);
    assert.equal(bar.closeBtn.clicks, 1, '✕ handler ran');
    assert.equal(bar.container.clicks, 0, 'click must not bubble out of ✕');
}
// A huge gap between real ticks (page throttled / system asleep) restarts nothing in one go.
{
    const realNow = Date.now;
    let now = 1_000_000;
    Date.now = () => now;
    try {
        const bar = makeBar();
        doc.dispatch('pointermove');
        ah.scheduleAutoHide('l', bar);
        assert.ok(typeof intervalCb === 'function', 'ticker started');
        now += 3_600_000;
        intervalCb();
        assert.equal(bar.closeBtn.clicks, 0, 'one hour gap must not expire the bar at once');
        ah.cancelAutoHide('l');
    } finally {
        Date.now = realNow;
    }
}
console.log('progress autohide controller OK');

// Part 3: wiring, setting and translations (static checks on the sources).
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
const rootDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const readText = (rel) => fs.readFileSync(path.join(rootDir, rel), 'utf8');
const fnBody = (src, name) => {
    const start = src.indexOf(`export function ${name}(`);
    assert.ok(start >= 0, `${name} not found`);
    const next = src.indexOf('\nexport ', start + 1);
    return src.slice(start, next < 0 ? undefined : next);
};

assert.match(readText('frontend/index.html'), /id="progress-autohide-sec-input"/);

const AUTOHIDE_KEYS = ['label_progress_autohide_sec', 'hint_progress_autohide_sec', 'progress_autohide_countdown', 'progress_autohide_title'];
for (const lang of ['tr', 'en', 'de', 'es', 'fr', 'ru', 'ar', 'el', 'fa']) {
    const json = JSON.parse(readText(`lang/lang_${lang}.json`));
    for (const key of AUTOHIDE_KEYS) assert.ok(json[key], `lang_${lang}.json missing ${key}`);
    assert.match(json.progress_autohide_countdown, /\{sec\}/, `lang_${lang}.json countdown needs {sec}`);
}
const i18nSrc = readText('frontend/src/modules/i18n.js');
for (const key of AUTOHIDE_KEYS) assert.ok(i18nSrc.includes(`${key}:`), `i18n.js TR fallback missing ${key}`);

const ncSrc = readText('frontend/src/modules/tabNCommander.js');
assert.ok(fnBody(ncSrc, 'showOperationProgress').includes("cancelAutoHide('nc')"), 'new NC job must cancel the timer');
assert.ok(fnBody(ncSrc, 'onTransferFinished').includes("scheduleAutoHide('nc'"), 'finished NC job must arm the timer');

const mainSrc = readText('frontend/src/main.js');
for (const kind of ['download', 'upload', 'gmail', 'dedup']) {
    assert.ok(mainSrc.includes(`scheduleAutoHide('${kind}'`), `main.js must arm ${kind}`);
    assert.ok(mainSrc.includes(`cancelAutoHide('${kind}')`), `main.js must cancel ${kind}`);
}
assert.ok(mainSrc.includes('initProgressAutoHide()'), 'main.js must init the activity tracking');
assert.ok(mainSrc.includes('setAutoHideTranslator(tf)'), 'main.js must inject the translator');
assert.match(readText('frontend/src/modules/settings.js'), /progress_auto_hide_sec:/);
console.log('progress autohide wiring OK');
