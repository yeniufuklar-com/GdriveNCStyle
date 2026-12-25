// frontend/test_tailscale_settings.mjs
// Embedded Tailscale in Settings: states, buttons, logout confirmation, languages.

import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const rootDir = path.resolve(__dirname, '..');
// Windows checkouts have CRLF line ends.
const read = (p) => fs.readFileSync(path.join(rootDir, p), 'utf8').replace(/\r\n/g, '\n');

const settingsSrc = read('frontend/src/modules/settings.js');
const tr = JSON.parse(read('lang/lang_tr.json'));
globalThis.__lang = tr;

console.log('🧪 Running Tailscale settings tests...\n');

const elements = new Map();
globalThis.document = {
    getElementById(id) {
        if (!elements.has(id)) elements.set(id, { id, style: {}, textContent: '', innerHTML: '', title: '', value: '' });
        return elements.get(id);
    },
};
const $ = (id) => document.getElementById(id);
let caps = null;
globalThis.window = { go: { main: { App: { NCGetTunnelCapabilities: async () => caps } } } };

const stubs = `
const t = (k, f) => globalThis.__lang[k] || f || k;
`;
const mod = await import('data:text/javascript;base64,' +
    Buffer.from(stubs + settingsSrc.replace(/^import[\s\S]*?;$/gm, '')).toString('base64'));

const buttons = () => ['btn-login-tailscale', 'btn-enable-tailscale-funnel', 'btn-uninstall-tailscale']
    .map((id) => $(id).style.display !== 'none');

async function show(c) {
    caps = c;
    await mod.refreshNCShareTunnelCapabilities();
    return $('ncshare-tailscale-status').textContent;
}

let text = await show({ tailscale_logged_in: true, tailscale_funnel_ready: false, tailscale_ip: '100.64.0.7' });
assert.ok(text.startsWith(tr.settings_ncshare_ts_funnel_disabled) && text.includes('100.64.0.7'));
assert.deepEqual(buttons(), [false, true, true], 'logged in');

text = await show({ tailscale_logged_in: false });
assert.equal(text, tr.settings_ncshare_ts_needs_login);
assert.deepEqual(buttons(), [true, false, false], 'needs login');

for (const [state, key] of [
    ['busy', 'settings_ncshare_ts_busy'],
    ['unavailable', 'settings_ncshare_ts_unavailable'],
    ['outdated', 'settings_ncshare_ts_service_outdated'],
]) {
    await show({ tailscale_logged_in: false });
    text = await show({ tailscale_logged_in: false, tailscale_via_service: true, tailscale_service_state: state });
    assert.ok(tr[key], `${key} missing`);
    assert.equal(text, tr[key], `${state} is not "logged out"`);
    assert.deepEqual(buttons(), [false, false, false], `${state}: no buttons`);
}

console.log('--- logout confirmation ---');
const plain = mod.tailscaleLogoutConfirmText({ tailscale_via_service: false });
assert.equal(plain, tr.settings_ncshare_uninstall_ts_confirm);
const viaService = mod.tailscaleLogoutConfirmText({ tailscale_via_service: true });
assert.ok(viaService.startsWith(plain) && viaService.includes(tr.settings_ncshare_uninstall_ts_service_note));
assert.equal((settingsSrc.match(/confirm\(tailscaleLogoutConfirmText\(/g) || []).length, 1, 'asks once');

console.log('--- languages ---');
const keys = ['settings_ncshare_ts_busy', 'settings_ncshare_ts_unavailable',
    'settings_ncshare_ts_service_outdated', 'settings_ncshare_uninstall_ts_service_note',
    'log_ncshare_tailscale_011', 'log_app_134', 'log_app_135'];
const fallback = read('frontend/src/modules/i18n.js');
for (const code of ['tr', 'en', 'de', 'es', 'fr', 'ru', 'el', 'ar', 'fa']) {
    const data = JSON.parse(read(`lang/lang_${code}.json`));
    assert.deepEqual(Object.keys(data).sort(), Object.keys(tr).sort(), `lang_${code}.json key set differs`);
    for (const key of keys) {
        assert.ok(String(data[key] || '').trim(), `lang_${code}.json must define ${key}`);
        if (code !== 'tr') assert.notEqual(data[key], tr[key], `lang_${code}.json ${key} is not translated`);
    }
}
for (const key of keys.filter((k) => k.startsWith('settings_'))) {
    assert.ok(fallback.includes(`${key}: ${JSON.stringify(tr[key])}`), `built-in dictionary: ${key}`);
}

console.log('✅ Tailscale settings tests passed.');
