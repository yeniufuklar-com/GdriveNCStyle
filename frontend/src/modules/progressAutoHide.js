// Auto-hide for finished progress bars (NCommander, download, upload, Gmail,
// dedup). A bar armed with scheduleAutoHide() closes itself through its own ✕
// button once the delay from the settings (#progress-autohide-sec-input) has
// run down while the user could see it; see progressAutoHideCore.js for the
// rules. Focus and visibility are polled on every tick instead of trusting
// focus/blur events, which WebViews do not deliver reliably on minimise.
//
// i18n.js pulls in the Wails runtime, so the translator is injected (see
// main.js) to keep this module importable in Node tests.
import { normalizeAutoHideSec, hasAttention, stepCountdown, clampTickDt } from './progressAutoHideCore.js';

const TICK_MS = 250;
const COUNTDOWN_CLASS = 'progress-autohide-countdown';

let tf = (key, fallback, vars = {}) => String(fallback).replace(/\{(\w+)\}/g, (m, name) => (
    Object.prototype.hasOwnProperty.call(vars, name) ? String(vars[name]) : m
));
export function setAutoHideTranslator(fn) {
    if (typeof fn === 'function') tf = fn;
}

const entries = new Map();
let lastActivityAt = 0;
let intervalId = null;
let lastTickAt = 0;
let activityHooked = false;

function markActivity() {
    lastActivityAt = Date.now();
}

/** Installs the page-wide input listeners that tell "someone is at the desk". Once. */
export function initProgressAutoHide() {
    if (activityHooked || typeof document === 'undefined') return;
    activityHooked = true;
    const opts = { passive: true, capture: true };
    for (const type of ['pointermove', 'pointerdown', 'keydown', 'wheel']) {
        document.addEventListener(type, markActivity, opts);
    }
}

function autoHideSeconds() {
    const input = document.getElementById('progress-autohide-sec-input');
    return normalizeAutoHideSec(input ? input.value : undefined);
}

function renderCountdown(entry) {
    entry.span.textContent = tf('progress_autohide_countdown', '{sec} sn', { sec: Math.ceil(entry.remainingMs / 1000) });
}

function isRendered(el) {
    return !!el && typeof el.getClientRects === 'function' && el.getClientRects().length > 0;
}

// Any modal overlay on screen (app dialog, settings, viewer, properties...).
function anyModalOpen() {
    const overlays = typeof document.querySelectorAll === 'function' ? document.querySelectorAll('.modal-overlay') : [];
    for (const m of overlays) {
        if (isRendered(m)) return true;
    }
    return false;
}

function attentionFor(entry) {
    return hasAttention({
        focused: typeof document.hasFocus === 'function' ? document.hasFocus() : true,
        visible: document.visibilityState !== 'hidden',
        rendered: isRendered(entry.container),
        modalOpen: anyModalOpen(),
        hovered: entry.hovered,
        lastActivityAt,
        finishedAt: entry.finishedAt,
    });
}

function tick(dtMs) {
    for (const [id, entry] of [...entries]) {
        entry.remainingMs = stepCountdown(entry.remainingMs, entry.fullMs, dtMs, attentionFor(entry));
        if (entry.remainingMs > 0) {
            renderCountdown(entry);
            continue;
        }
        const closeBtn = entry.closeBtn;
        cancelAutoHide(id);
        pressClose(closeBtn);
    }
}

// Runs the ✕ button's own handlers only: a bubbling click (closeBtn.click())
// would also reach window/document "click outside" handlers and close any
// context menu or dropdown the user has open.
function pressClose(closeBtn) {
    const ev = typeof MouseEvent === 'function'
        ? new MouseEvent('click', { bubbles: false, cancelable: true })
        : new Event('click', { bubbles: false, cancelable: true });
    closeBtn.dispatchEvent(ev);
}

function ensureTicker() {
    if (intervalId !== null || entries.size === 0) return;
    lastTickAt = Date.now();
    intervalId = setInterval(() => {
        const now = Date.now();
        const dt = clampTickDt(now - lastTickAt, TICK_MS);
        lastTickAt = now;
        tick(dt);
    }, TICK_MS);
}

function stopTickerIfIdle() {
    if (entries.size === 0 && intervalId !== null) {
        clearInterval(intervalId);
        intervalId = null;
    }
}

/**
 * Arms the auto-hide for one finished bar. `container` is the bar (hover
 * pauses it), `closeBtn` its ✕ (clicked when the time is up). A previous timer
 * for the same id is replaced. Does nothing when the setting is -1.
 */
export function scheduleAutoHide(id, { container, closeBtn } = {}) {
    cancelAutoHide(id);
    if (!container || !closeBtn || !closeBtn.parentNode) return;
    const sec = autoHideSeconds();
    if (sec < 0) return;

    const span = document.createElement('span');
    span.className = COUNTDOWN_CLASS;
    span.title = tf('progress_autohide_title', 'Bu bar birazdan kendiliğinden kapanacak. Fare üzerindeyken bekler.');
    closeBtn.parentNode.insertBefore(span, closeBtn);

    const entry = {
        container,
        closeBtn,
        span,
        fullMs: sec * 1000,
        remainingMs: sec * 1000,
        finishedAt: Date.now(),
        hovered: typeof container.matches === 'function' ? container.matches(':hover') : false,
    };
    entry.onEnter = () => { entry.hovered = true; };
    entry.onLeave = () => { entry.hovered = false; };
    entry.onClose = () => cancelAutoHide(id);
    container.addEventListener('mouseenter', entry.onEnter);
    container.addEventListener('mouseleave', entry.onLeave);
    closeBtn.addEventListener('click', entry.onClose, { once: true });

    entries.set(id, entry);
    renderCountdown(entry);
    ensureTicker();
}

/** Drops the timer and countdown of one bar (new job started, ✕ pressed...). */
export function cancelAutoHide(id) {
    const entry = entries.get(id);
    if (!entry) return;
    entries.delete(id);
    entry.container.removeEventListener('mouseenter', entry.onEnter);
    entry.container.removeEventListener('mouseleave', entry.onLeave);
    entry.closeBtn.removeEventListener('click', entry.onClose);
    entry.span.remove();
    stopTickerIfIdle();
}

/** Test hook: one tick of dtMs. */
export function _tickForTest(dtMs) {
    tick(dtMs);
}
