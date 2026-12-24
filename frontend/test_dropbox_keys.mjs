// frontend/test_dropbox_keys.mjs
// Dropbox App Key setup: guide tabs, key form, routing without a key, languages.

import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const rootDir = path.resolve(__dirname, '..');
// Windows checkouts have CRLF line ends; the source is cut at line ends below.
const read = (p) => fs.readFileSync(path.join(rootDir, p), 'utf8').replace(/\r\n/g, '\n');

const html = read('frontend/index.html');
const settingsSrc = read('frontend/src/modules/settings.js');
const ncSrc = read('frontend/src/modules/tabNCommander.js');

console.log('🧪 Running Dropbox app key tests...\n');

const modalStart = html.indexOf('id="modal-credentials-guide"');
const modal = html.slice(modalStart, html.indexOf('<!-- FOLDER & FILE INSPECTOR', modalStart));

console.log('--- Suite 1: guide markup ---');
for (const id of [
    'guide-tab-google', 'guide-tab-dropbox', 'guide-pane-google', 'guide-pane-dropbox',
    'guide-dbx-open-console', 'guide-dbx-redirect-url', 'guide-dbx-copy-redirect', 'guide-dbx-scopes',
    'guide-dbx-full-key', 'guide-dbx-folder-key', 'guide-dbx-save', 'guide-dbx-import', 'guide-dbx-export',
    'guide-dbx-status', 'guide-dbx-add-full', 'guide-dbx-add-appfolder',
]) {
    assert.ok(modal.includes(`id="${id}"`), `the guide modal must contain id="${id}"`);
}
// The redirect address and the permissions come from the backend only.
for (const secret of ['53682', 'account_info.read', 'files.content.write']) {
    assert.ok(!html.includes(secret), `index.html must not hard-code ${secret}`);
}
assert.ok(modal.includes('data-i18n="dbx_guide_secret_note"'), 'the App Secret warning must be shown');

// ---------------------------------------------------------------------------
// settings.js with its imports replaced by stubs, against a minimal DOM.
function fakeElement(id) {
    const attrs = {};
    const classes = new Set();
    return {
        id, style: {}, value: '', disabled: false, innerHTML: '', textContent: '', listeners: {},
        classList: {
            add: (c) => classes.add(c), remove: (c) => classes.delete(c), contains: (c) => classes.has(c),
            toggle: (c, on) => (on ? classes.add(c) : classes.delete(c)),
        },
        setAttribute: (k, v) => { attrs[k] = v; },
        getAttribute: (k) => attrs[k],
        addEventListener(type, fn) { this.listeners[type] = fn; },
        querySelectorAll: () => [],
        focus() { this.focused = true; },
    };
}
const elements = new Map();
globalThis.document = {
    getElementById(id) {
        if (!html.includes(`id="${id}"`)) return null;
        if (!elements.has(id)) elements.set(id, fakeElement(id));
        return elements.get(id);
    },
};
const $ = (id) => document.getElementById(id);

const calls = [];
let status = {};
const app = {
    GetDropboxIntegrationStatus: async () => status,
    GetDropboxAccounts: async () => [],
    AddNewDropboxAccount: async (mode) => { calls.push(['add', mode]); return null; },
    SaveDropboxAppKeys: async (full, folder) => { calls.push(['save', full, folder]); },
    ImportDropboxAppKeysFile: async () => { calls.push(['import']); return true; },
    ExportDropboxAppKeysFile: async () => { calls.push(['export']); return true; },
    GetSetupStatus: async () => ({ has_credentials: false }),
};
globalThis.window = {
    go: { main: { App: app } },
    ncReloadDropboxAccounts: () => calls.push(['ncReload']),
};

const stubs = `
const t = (k, f) => f || k;
const tf = (k, f, v = {}) => String(f || k).replace(/\\{(\\w+)\\}/g, (m, n) => (n in v ? v[n] : m));
const showAppAlert = async (msg) => { globalThis.__alerts.push(msg); };
const providerIconHtml = () => '';
const logAction = () => {};
`;
globalThis.__alerts = [];
const mod = await import('data:text/javascript;base64,' +
    Buffer.from(stubs + settingsSrc.replace(/^import[\s\S]*?;$/gm, '')).toString('base64'));

const emptyStatus = {
    full_configured: false, app_folder_configured: false, full_source: '', app_folder_source: '',
    full_key: '', app_folder_key: '', keys_error: '',
    redirect_url: 'http://127.0.0.1:1/test-callback', scopes: ['scope.one', 'scope.two'],
};

console.log('--- Suite 2: values from the backend ---');
status = {
    ...emptyStatus, full_configured: true, full_source: 'user', full_key: 'testfullkey0001',
    app_folder_configured: true, app_folder_source: 'builtin',
};
await mod.refreshDropboxGuide();
assert.equal($('guide-dbx-redirect-url').textContent, status.redirect_url);
assert.equal($('guide-dbx-scopes').textContent, 'scope.one, scope.two');
assert.equal($('guide-dbx-full-key').value, 'testfullkey0001');
assert.equal($('guide-dbx-folder-key').value, '', 'a built-in key is not put into the form');
assert.ok($('guide-dbx-status').textContent.includes('Full Dropbox'), 'status line must name the modes');

status = { ...emptyStatus, keys_error: 'broken <img src=x>' };
await mod.refreshDropboxGuide();
assert.ok($('guide-dbx-status').textContent.includes('broken <img src=x>'), 'read error must be shown');
assert.equal($('guide-dbx-status').innerHTML, '', 'dynamic values must not be written as HTML');

console.log('--- Suite 3: adding an account ---');
status = { ...emptyStatus };
await mod.loadAndRenderDropboxAccounts();
assert.equal($('btn-add-dropbox-full').disabled, false, 'add button stays enabled without a key');
assert.equal($('btn-add-dropbox-appfolder').disabled, false, 'add button stays enabled without a key');
assert.equal($('dropbox-integration-hint').style.display, 'block');

await mod.addDropboxAccount('full');
assert.equal($('modal-credentials-guide').style.display, 'flex', 'without a key the guide opens');
assert.equal($('guide-pane-dropbox').style.display, 'flex', 'on the Dropbox tab');
assert.equal($('guide-pane-google').style.display, 'none');
assert.ok(!calls.some(c => c[0] === 'add'), 'no sign-in without a key');

mod.hideSetupGuideModal();
status = { ...emptyStatus, app_folder_configured: true, app_folder_source: 'user' };
await mod.addDropboxAccount('app_folder');
assert.deepEqual(calls.filter(c => c[0] === 'add'), [['add', 'app_folder']]);
assert.equal($('modal-credentials-guide').style.display, 'none');

await mod.showSetupGuideModal();
assert.equal($('guide-pane-google').style.display, 'flex', 'the guide opens on the Google tab by default');
assert.equal($('guide-pane-dropbox').style.display, 'none');

console.log('--- Suite 4: saving, importing and exporting ---');
calls.length = 0;
$('guide-dbx-full-key').value = 'testfullkey0001';
$('guide-dbx-folder-key').value = 'testfolderkey0001';
await mod.saveDropboxKeys();
assert.deepEqual(calls[0], ['save', 'testfullkey0001', 'testfolderkey0001']);
assert.ok(calls.some(c => c[0] === 'ncReload'), 'NCommander must be refreshed after saving');
calls.length = 0;
await mod.importDropboxKeys();
assert.ok(calls.some(c => c[0] === 'import') && calls.some(c => c[0] === 'ncReload'));
calls.length = 0;
await mod.exportDropboxKeys();
assert.deepEqual(calls, [['export']]);
app.SaveDropboxAppKeys = async () => { throw new Error('rejected'); };
globalThis.__alerts.length = 0;
await mod.saveDropboxKeys();
assert.ok(globalThis.__alerts.some(m => m.includes('rejected')), 'a failed save must be reported');

console.log('--- Suite 5: NCommander ---');
assert.ok(ncSrc.includes('window.openDropboxSetupGuide'), 'NCommander must open the Dropbox guide');
assert.ok(settingsSrc.includes('window.openDropboxSetupGuide ='), 'settings.js must provide that hook');
assert.ok(!/if \(dbxStatus\.(full|app_folder)_configured\)/.test(ncSrc),
    'the add options must be offered without a key too');

console.log('--- Suite 6: languages ---');
const langs = ['tr', 'en', 'de', 'fr', 'es', 'ru', 'el', 'ar', 'fa'];
const dicts = Object.fromEntries(langs.map(l => [l, JSON.parse(read(`lang/lang_${l}.json`))]));
const keys = (l) => Object.keys(dicts[l]).sort();
for (const l of langs) assert.deepEqual(keys(l), keys('tr'), `lang_${l}.json must have the same keys as lang_tr.json`);
const used = new Set();
for (const m of modal.matchAll(/data-i18n(?:-title|-placeholder)?="(dbx_[\w]+|guide_tab_[\w]+)"/g)) used.add(m[1]);
for (const m of settingsSrc.matchAll(/\btf?\('(dbx_[\w]+)'/g)) used.add(m[1]);
assert.ok(used.size > 15, `expected the guide's keys, found ${used.size}`);
for (const l of langs) {
    for (const key of [...used, 'acc_dropbox_not_configured']) {
        assert.ok(String(dicts[l][key] || '').trim(), `lang_${l}.json must define ${key}`);
    }
}
// Every text element of the Dropbox pane is translatable.
const pane = modal.slice(modal.indexOf('id="guide-pane-dropbox"'));
for (const m of pane.matchAll(/<(button|h4|p|label)\b([^>]*)>/g)) {
    assert.ok(/data-i18n/.test(m[2]) || pane.slice(m.index, m.index + 600).includes('data-i18n'),
        `untranslated <${m[1]}> in the Dropbox pane`);
}

console.log('--- Suite 7: NCommander panel without a key ---');
// loadPanel with its collaborators replaced; the marker and helpers come from the source.
const fnSource = (name) => {
    const start = ncSrc.search(new RegExp(`(export )?(async )?function ${name}\\(`));
    assert.ok(start >= 0, `${name} not found`);
    return ncSrc.slice(start, ncSrc.indexOf('\n}\n', start) + 2).replace(/^export /, '');
};
const markerDecl = ncSrc.match(/const DROPBOX_KEY_MISSING_MARKER = .*;/)?.[0] || '';
const escapeHtml = new Function(`return ${fnSource('escapeHtml')}`)();

async function listWithError(message) {
    const button = { listeners: {}, addEventListener(type, fn) { this.listeners[type] = fn; } };
    const tbody = {
        innerHTML: '',
        querySelector(sel) {
            return sel === '.nc-dbx-setup-btn' && this.innerHTML.includes('nc-dbx-setup-btn') ? button : null;
        },
    };
    const panel = { source: 'dropbox:dropbox_1', selectedItems: new Set() };
    const ran = [];
    let opened = 0;
    const scope = {
        ncState: { panels: { left: panel } },
        document: { getElementById: (id) => (id === 'nc-left-tbody' ? tbody : null) },
        window: { openDropboxSetupGuide: () => { opened++; } },
        console: { error: () => {} },
        t: (k, f) => (k === 'nc_dbx_key_missing' ? dicts.tr[k] + ' <b>' : dicts.tr[k] || f || k),
        escapeHtml,
        callApp: async () => { throw new Error(message); },
        getSourceLabel: () => '', isComputerRoot: () => false, getVisibleColumnCount: () => 5,
        updateProviderBadge: () => {}, renderBreadcrumbs: () => {}, applyColumnConfig: () => {},
        applyFilter: () => {}, refreshPanelDiffMarks: () => {},
        updatePanelFooter: () => ran.push('footer'), updateDiffBanner: () => ran.push('banner'),
        isHostKeyMismatchError: () => false, isRemoteProfileSource: () => false,
        retryPanelAfterHostKeyMismatch: () => {},
    };
    const loadPanel = new Function(...Object.keys(scope),
        `${markerDecl}\n${fnSource('ncErrorText')}\nreturn ${fnSource('loadPanel')}`)(...Object.values(scope));
    await loadPanel('left', '/');
    assert.deepEqual(ran, ['footer', 'banner'], 'the rest of the error handling must run');
    assert.equal(panel.isLoading, false);
    return { html: tbody.innerHTML, button, opened: () => opened };
}

const missing = await listWithError('[DROPBOX_APP_KEY_MISSING] Dropbox anahtarı eksik.');
assert.ok(missing.html.includes(escapeHtml(dicts.tr.nc_dbx_key_missing + ' <b>')), 'localized, escaped message');
assert.ok(!missing.html.includes('DROPBOX_APP_KEY_MISSING'), 'the code is not shown');
assert.ok(/<button type="button" class="btn [^"]*nc-dbx-setup-btn"/.test(missing.html));
assert.ok(missing.html.includes(dicts.tr.nc_dbx_open_setup));
assert.ok(!/onclick/i.test(missing.html));
missing.button.listeners.click();
assert.equal(missing.opened(), 1, 'the button opens the Dropbox guide');

const other = await listWithError('kaynak doğrulanamadı: dropbox:dropbox_1');
assert.ok(other.html.includes(`${dicts.tr.title_error}: kaynak doğrulanamadı: dropbox:dropbox_1`));
assert.ok(!other.html.includes('<button'), 'other errors get no button');

console.log('✅ Dropbox app key tests passed.');
