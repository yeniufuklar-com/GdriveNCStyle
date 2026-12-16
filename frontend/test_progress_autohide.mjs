// Regression tests for auto-hiding finished progress bars.
// Part 1: pure rules (progressAutoHideCore.js, no DOM, no Wails).
import assert from 'node:assert/strict';
import {
    DEFAULT_AUTO_HIDE_SEC, normalizeAutoHideSec, hasAttention, stepCountdown, isCleanFinish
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
const base = { focused: true, visible: true, modalOpen: false, hovered: false, finishedAt: 10000, lastActivityAt: 10001 };
assert.equal(hasAttention(base), true);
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

// --- isCleanFinish: failed / halted / paused bars stay open ---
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
