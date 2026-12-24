// frontend/test_relay_jobs_card.mjs
// Progress and status badge of the Cloud Relay job card.

import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const rootDir = path.resolve(__dirname, '..');
const read = (p) => fs.readFileSync(path.join(rootDir, p), 'utf8');

const lang = JSON.parse(read('lang/lang_tr.json'));
globalThis.__lang = lang;

// The module imports the Wails runtime, so load it with its imports stubbed.
const stubHeader = `
const t = (k, f) => globalThis.__lang[k] || f || k;
const tf = (k, f, vars = {}) => String(t(k, f)).replace(/\\{(\\w+)\\}/g, (m, n) => (n in vars ? String(vars[n]) : m));
const escapeHtml = (s) => String(s);
const formatBytesProgress = () => '';
const isRelaySupervisorActive = () => false;
`;
const src = read('frontend/src/modules/cloudRelayJobs.js').replace(/^import .*$/gm, '');
const mod = await import('data:text/javascript;base64,' + Buffer.from(stubHeader + src).toString('base64'));

const list = { innerHTML: '', querySelectorAll: () => [] };
globalThis.document = { getElementById: (id) => (id === 'relay-jobs-list' ? list : null) };

async function card(job) {
    globalThis.window = { go: { main: { App: { RelayGetJobs: async () => [{ id: 'j1', ...job }] } } } };
    await mod.refreshRelayJobsModal();
    return list.innerHTML;
}

console.log('🧪 Running relay job card tests...\n');

// A move whose files were all proven identical transfers nothing.
let html = await card({ status: 'COMPLETED', op_type: 'move', total_items: 72, completed_items: 72, total_bytes: 5000, transferred_bytes: 0 });
assert.match(html, /100% \(72\/72/, 'a completed job shows 100% whatever its bytes');
assert.ok(html.includes('✅ TAMAMLANDI') && html.includes('#16a34a'), 'green badge when no source was kept');

html = await card({ status: 'COMPLETED', op_type: 'move', total_items: 0, total_bytes: 0 });
assert.match(html, /100% \(0\/0/, 'an empty-folder job shows 100%');

html = await card({ status: 'COMPLETED', op_type: 'move', total_items: 72, skipped_items: 72, total_bytes: 5000 });
assert.ok(html.includes('⚠️ Bitti: 72 kaynak silinmedi') && html.includes('#d97706'), 'amber badge when sources were kept');
assert.ok(!html.includes('TAMAMLANDI'), 'no green badge when sources were kept');

html = await card({ status: 'COMPLETED', op_type: 'copy', total_items: 2, skipped_items: 2 });
assert.ok(html.includes('✅ TAMAMLANDI'), 'a copy that skipped files stays green');

html = await card({ status: 'RUNNING', op_type: 'move', total_items: 4, skipped_items: 1, total_bytes: 100, transferred_bytes: 25 });
assert.match(html, /25% \(0\/4/, 'a running job still follows its bytes');
assert.ok(html.includes('ÇALIŞIYOR'), 'other statuses keep their badge');

// Every language carries the same keys, with the placeholder.
const keys = Object.keys(lang).sort();
for (const code of ['tr', 'en', 'de', 'es', 'fr', 'ru', 'el', 'ar', 'fa']) {
    const data = JSON.parse(read(`lang/lang_${code}.json`));
    assert.deepEqual(Object.keys(data).sort(), keys, `lang_${code}.json key set differs`);
    assert.ok(data.relay_status_completed_kept?.includes('{count}'), `lang_${code}.json badge must keep {count}`);
}

console.log('✅ Relay job card tests passed.');
