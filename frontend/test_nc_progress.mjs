// frontend/test_nc_progress.mjs
// NCommander progress bar: stopping state and server-to-server (FXP) text.

import assert from 'node:assert/strict';
import fs from 'node:fs';
import { formatElapsed, progressFileLine, requestStop } from './src/modules/ncProgressCore.js';

const read = (p) => fs.readFileSync(new URL(p, import.meta.url), 'utf8').replace(/\r\n/g, '\n');
const tr = JSON.parse(read('../lang/lang_tr.json'));
const tf = (k, f, vars) => String(tr[k] || f).replace(/\{(\w+)\}/g, (m, n) => (n in vars ? String(vars[n]) : m));

assert.equal(formatElapsed(0), '00:00');
assert.equal(formatElapsed(65_900), '01:05');
assert.equal(formatElapsed(3_723_000), '1:02:03');

const view = { stopping: false, elapsedMs: 42_000 };
assert.equal(progressFileLine({ current_file: 'a.bin' }, view, tf), 'a.bin');
assert.equal(progressFileLine({}, view, tf), null);
assert.equal(progressFileLine({ current_file: 'a.bin', server_to_server: true, running_files: 3, active_workers: 6 }, view, tf),
    'Sunucudan sunucuya aktarılıyor (00:42, 3 dosya)');

// A late progress event must not overwrite "stopping".
const state = { stopping: false };
const shown = [];
let release;
const pending = requestStop(state, {
    call: () => new Promise((resolve) => { release = resolve; }),
    showStopping: () => shown.push('stopping'),
    showFailed: () => shown.push('failed')
});
assert.deepEqual(shown, ['stopping'], 'shown before the call returns');
assert.equal(progressFileLine({ current_file: 'a.bin', server_to_server: true }, { ...state, elapsedMs: 0 }, tf), null);
release();
await pending;
assert.equal(state.stopping, true, 'stays until the finish event');

// A failed stop call does not leave the bar stuck.
await requestStop(state, {
    call: async () => { throw new Error('boom'); },
    showStopping: () => {},
    showFailed: () => shown.push('failed')
});
assert.equal(state.stopping, false);
assert.equal(shown.at(-1), 'failed');

// The module is wired: the finish event and the next job clear the state.
const tab = read('./src/modules/tabNCommander.js');
for (const fn of ['showOperationProgress', 'onTransferFinished']) {
    const body = tab.slice(tab.indexOf(`export function ${fn}(`)).slice(0, 600);
    assert.match(body, /ncRun\.stopping = false/, `${fn} must clear the stopping state`);
}
assert.match(tab, /requestStop\(ncRun/);

console.log('✅ NCommander progress tests passed.');
