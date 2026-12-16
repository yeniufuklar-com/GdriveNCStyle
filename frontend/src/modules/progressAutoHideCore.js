// Pure, DOM-free and Wails-free rules for auto-hiding a finished progress bar.
// progressAutoHide.js drives the timer with these; the node regression test
// (test_progress_autohide.mjs) imports this file only.

export const DEFAULT_AUTO_HIDE_SEC = 8;
export const MIN_AUTO_HIDE_SEC = 5;
export const MAX_AUTO_HIDE_SEC = 3600;
// Input seen this long before the job finished still counts as "the user is here".
export const RECENT_ACTIVITY_MS = 5000;

/**
 * The setting "progress_auto_hide_sec" as the timer uses it: -1 (off) or
 * 5..3600 whole seconds. A stored 0 means "no value yet" (old config.json),
 * so it and anything unreadable fall back to the default.
 */
export function normalizeAutoHideSec(raw) {
    const n = (raw === null || raw === '' || typeof raw === 'boolean') ? NaN : Number(raw);
    if (!Number.isFinite(n) || n === 0) return DEFAULT_AUTO_HIDE_SEC;
    if (n < 0) return -1;
    return Math.min(MAX_AUTO_HIDE_SEC, Math.max(MIN_AUTO_HIDE_SEC, Math.round(n)));
}

/**
 * Whether the user can be expected to see the bar right now: the window is in
 * front and visible, the bar itself is rendered (its tab is the active one),
 * no modal dialog covers it, the pointer is not resting on
 * the bar (reading it), and there was keyboard/mouse input since shortly
 * before the job finished (a focused window alone does not mean someone is
 * at the desk).
 */
export function hasAttention({ focused, visible, rendered, modalOpen, hovered, lastActivityAt, finishedAt }) {
    if (!focused || !visible || !rendered || modalOpen || hovered) return false;
    return Number(lastActivityAt) >= Number(finishedAt) - RECENT_ACTIVITY_MS;
}

/** One timer tick: count down while attended, start over from full otherwise. */
export function stepCountdown(remainingMs, fullMs, dtMs, attention) {
    if (!attention) return fullMs;
    return Math.max(0, remainingMs - dtMs);
}

/**
 * Real time between two ticks, capped at two ticks: after the page was
 * throttled (hidden) or the system slept, the first tick back must not take
 * the whole gap off the countdown.
 */
export function clampTickDt(dtMs, tickMs) {
    return Math.min(Math.max(0, dtMs), 2 * tickMs);
}

/**
 * Whether a finished bar may close by itself. Failed, halted or paused jobs
 * keep their bar until ✕ so the reason stays readable.
 * - nc: data.view is describeTransferFinish()'s result; a warning (items
 *   skipped, listed under failed transfers) keeps the bar too.
 * - download/upload: the same halt test main.js uses for its alert.
 * - gmail: its finish event carries no failure signal.
 * - dedup: the backend reports errors with stopped=true too, which cannot be
 *   told apart from a user stop, so a stopped dedup bar stays.
 */
export function isCleanFinish(kind, data) {
    const d = data || {};
    switch (kind) {
        case 'nc': {
            const v = d.view || {};
            return !v.halted && !v.showErrorsAlert && !v.warning;
        }
        case 'download':
        case 'upload':
            return !(d.halt_code && !d.stopped);
        case 'gmail':
            return true;
        case 'dedup':
            return !d.stopped;
        default:
            return false;
    }
}
