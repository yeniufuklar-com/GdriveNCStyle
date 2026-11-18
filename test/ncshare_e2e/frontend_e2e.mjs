// test/ncshare_e2e/frontend_e2e.mjs
// Opaque-box Node ESM E2E tests for F11 (wailsjs), F12 (DOM/Layout/CSP),
// F13 (Settings Hydration/Save/Cloudflared controls), F14 (9-lang i18n),
// Tier 3 (T3-12..T3-16), and Tier 4 (T4-S8).

import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const rootDir = path.resolve(__dirname, '..', '..');
const read = (rel) => fs.readFileSync(path.join(rootDir, rel), 'utf8');

const LANG_CODES = ['tr', 'en', 'de', 'es', 'fr', 'ru', 'ar', 'el', 'fa'];
const REQUIRED_IDS = [
    'ncshare-public-host-input',
    'ncshare-fixed-port-input',
    'ncshare-include-public-ip-checkbox',
    'ncshare-enable-upnp-checkbox',
    'ncshare-cloudflare-token-input',
    'ncshare-cloudflared-status',
    'btn-install-cloudflared',
];

let passed = 0;
let failed = 0;
const failures = [];

async function runTest(id, fn) {
    try {
        await fn();
        passed++;
        console.log(`  PASS  ${id}`);
    } catch (err) {
        failed++;
        failures.push({ id, err });
        console.log(`  FAIL  ${id}: ${err.message}`);
    }
}

// ---------------------------------------------------------------------------
// Minimal In-Memory DOM + Wails IPC Harness for Real ESM Module Execution
// ---------------------------------------------------------------------------

function createMockElement(id, tag = 'div', attrs = {}) {
    let textVal = '';
    let innerHtmlGuardThrows = false;
    const listeners = new Map();
    const classSet = new Set();
    const el = {
        id,
        tagName: tag.toUpperCase(),
        type: attrs.type || '',
        value: attrs.value ?? '',
        checked: Boolean(attrs.checked),
        disabled: Boolean(attrs.disabled),
        style: {},
        dataset: {},
        children: [],
        attributes: new Map(Object.entries(attrs)),
        classList: {
            add: (...cls) => cls.forEach((c) => classSet.add(c)),
            remove: (...cls) => cls.forEach((c) => classSet.delete(c)),
            contains: (c) => classSet.has(c),
        },
        getAttribute: (k) => el.attributes.get(k) ?? null,
        setAttribute: (k, v) => el.attributes.set(k, String(v)),
        removeAttribute: (k) => el.attributes.delete(k),
        addEventListener: (ev, cb) => {
            if (!listeners.has(ev)) listeners.set(ev, []);
            listeners.get(ev).push(cb);
        },
        removeEventListener: (ev, cb) => {
            const arr = listeners.get(ev) || [];
            listeners.set(ev, arr.filter((fn) => fn !== cb));
        },
        dispatchEvent: async (evObj) => {
            const ev = typeof evObj === 'string' ? { type: evObj, target: el, preventDefault() {}, stopPropagation() {} } : evObj;
            if (!ev.target) ev.target = el;
            const cbs = listeners.get(ev.type) || [];
            for (const cb of cbs) {
                await cb(ev);
            }
            if (ev.type === 'click' && typeof el.onclick === 'function') {
                await el.onclick(ev);
            }
        },
        click: async () => {
            await el.dispatchEvent('click');
        },
        appendChild: (c) => el.children.push(c),
        querySelectorAll: () => [],
        get textContent() {
            return textVal;
        },
        set textContent(v) {
            textVal = String(v ?? '');
        },
        get innerHTML() {
            return textVal;
        },
        set innerHTML(v) {
            if (innerHtmlGuardThrows) {
                throw new Error(`Security violation: innerHTML assignment forbidden on #${id}`);
            }
            textVal = String(v ?? '');
        },
        _enableStrictTextContentGuard() {
            innerHtmlGuardThrows = true;
        },
    };
    return el;
}

function setupMockEnvironment(appStubs = {}) {
    const elements = new Map();
    const ensure = (id, tag = 'div', attrs = {}) => {
        if (!elements.has(id)) elements.set(id, createMockElement(id, tag, attrs));
        return elements.get(id);
    };

    // Standard settings modal controls + NCShare controls
    ensure('btn-open-settings', 'button', { type: 'button' });
    ensure('settings-modal', 'div');
    ensure('btn-close-settings-modal', 'button', { type: 'button' });
    ensure('btn-save-and-close-settings', 'button', { type: 'button' });
    ensure('btn-save-settings', 'button', { type: 'button' });
    ensure('btn-clear-log', 'button', { type: 'button' });
    ensure('log-console', 'div');
    ensure('local-path-input', 'input');
    ensure('enable-logging-checkbox', 'input', { type: 'checkbox', checked: true });
    ensure('log-level-select', 'select', { value: 'normal' });
    ensure('minimize-to-tray-checkbox', 'input', { type: 'checkbox', checked: true });
    ensure('enable-notifications-checkbox', 'input', { type: 'checkbox', checked: true });
    ensure('upload-target-drive-id', 'input', { value: 'root' });
    ensure('download-conflict-mode-select', 'select', { value: 'smart_skip' });
    ensure('upload-conflict-mode-select', 'select', { value: 'smart_skip' });
    ensure('concurrent-workers-slider', 'input', { value: '6' });
    ensure('concurrency-mode-select', 'select', { value: 'fixed' });
    ensure('max-speed-slider', 'input', { value: '0' });
    ensure('lang-selector', 'select', { value: 'tr' });
    ensure('gdrive-accounts-list', 'div');
    ensure('app-dialog-modal', 'div');
    ensure('app-dialog-title', 'h3');
    ensure('app-dialog-header', 'div');
    ensure('app-dialog-message', 'div');
    ensure('btn-dialog-cancel', 'button');
    ensure('btn-dialog-confirm', 'button');
    ensure('btn-close-app-dialog', 'button');

    // Required NCShare settings controls
    ensure('ncshare-public-host-input', 'input', { type: 'text', value: '' });
    ensure('ncshare-fixed-port-input', 'input', { type: 'number', value: '0' });
    ensure('ncshare-include-public-ip-checkbox', 'input', { type: 'checkbox', checked: true });
    ensure('ncshare-enable-upnp-checkbox', 'input', { type: 'checkbox', checked: false });
    ensure('ncshare-cloudflare-token-input', 'input', { type: 'password', value: '' });
    const statusEl = ensure('ncshare-cloudflared-status', 'span');
    statusEl._enableStrictTextContentGuard();
    ensure('btn-install-cloudflared', 'button', { type: 'button' });

    const bodyEl = createMockElement('body', 'body');
    const store = new Map();

    globalThis.localStorage = {
        getItem: (k) => (store.has(k) ? store.get(k) : null),
        setItem: (k, v) => store.set(k, String(v)),
        removeItem: (k) => store.delete(k),
    };

    globalThis.document = {
        title: '',
        body: bodyEl,
        getElementById: (id) => elements.get(id) || null,
        querySelector: () => null,
        querySelectorAll: (selector) => {
            if (selector === '[data-i18n]') {
                return [...elements.values()].filter((e) => e.attributes.has('data-i18n'));
            }
            if (selector === '[data-i18n-placeholder]') {
                return [...elements.values()].filter((e) => e.attributes.has('data-i18n-placeholder'));
            }
            if (selector === '[data-i18n-title]') {
                return [...elements.values()].filter((e) => e.attributes.has('data-i18n-title'));
            }
            return [];
        },
        createElement: (tag) => createMockElement('', tag),
        addEventListener: () => {},
        removeEventListener: () => {},
    };

    globalThis.window = {
        go: {
            main: {
                App: {
                    GetConfig: async () => ({}),
                    SaveConfig: async () => {},
                    GetGDriveAccounts: async () => [],
                    GetLanguageFile: async (code) => read(`lang/lang_${code}.json`),
                    LogFromUI: async () => {},
                    NCGetTunnelCapabilities: async () => ({
                        cloudflared_available: false,
                        cloudflared_installable: true,
                        ssh_available: true,
                        upnp_supported: true,
                    }),
                    NCInstallCloudflared: async () => '/tmp/bin/cloudflared',
                    ...appStubs,
                },
            },
        },
        runtime: {
            WindowSetTitle: () => {},
        },
        addEventListener: () => {},
        removeEventListener: () => {},
    };

    return { elements, bodyEl };
}

function extractSettingsModalSlice(html) {
    const start = html.indexOf('id="settings-modal"');
    assert.ok(start >= 0, '#settings-modal not found in frontend/index.html');
    const nextModal = html.indexOf('id="modal-credentials-guide"', start);
    assert.ok(nextModal > start, '#modal-credentials-guide boundary not found');
    return html.slice(start, nextModal);
}

function extractNCShareI18nKeys(modalHtml, settingsSrc) {
    const keys = new Set();
    for (const m of modalHtml.matchAll(/data-i18n(?:-[a-z]+)?=["']([^"']+)["']/g)) {
        if (m[1].includes('ncshare') || m[1].includes('cloudflared')) {
            keys.add(m[1]);
        }
    }
    for (const m of settingsSrc.matchAll(/\bt\(\s*['"]([^'"]+)['"]/g)) {
        if (m[1].includes('ncshare') || m[1].includes('cloudflared')) {
            keys.add(m[1]);
        }
    }
    return [...keys].sort();
}

function findDuplicateJSONKeys(rawText) {
    // Simple object-level duplicate key scanner for flat lang/lang_*.json dictionaries
    const seen = new Set();
    const dups = [];
    const lines = rawText.split(/\r?\n/);
    for (const line of lines) {
        const m = line.match(/^\s*"([^"\\]+)"\s*:/);
        if (m) {
            if (seen.has(m[1])) dups.push(m[1]);
            seen.add(m[1]);
        }
    }
    return dups;
}

const toDataUrl = (code) => 'data:text/javascript;base64,' + Buffer.from(code, 'utf8').toString('base64');

let cachedModules = null;
async function loadFrontendModules() {
    if (cachedModules) return cachedModules;
    const { pathToFileURL } = await import('node:url');
    const appUrl = pathToFileURL(path.join(rootDir, 'frontend/wailsjs/go/main/App.js')).href;
    const stateUrl = pathToFileURL(path.join(rootDir, 'frontend/src/modules/state.js')).href;
    const dialogsUrl = pathToFileURL(path.join(rootDir, 'frontend/src/modules/dialogs.js')).href;
    const runtimeUrl = toDataUrl(read('frontend/wailsjs/runtime/runtime.js'));

    const rewriteCommonImports = (src) =>
        src
            .replace(/(['"])\.\.\/\.\.\/wailsjs\/go\/main\/App\.js\1/g, JSON.stringify(appUrl))
            .replace(/(['"])\.\.\/\.\.\/wailsjs\/runtime\/runtime\.js\1/g, JSON.stringify(runtimeUrl))
            .replace(/(['"])\.\/state\.js\1/g, JSON.stringify(stateUrl))
            .replace(/(['"])\.\/dialogs\.js\1/g, JSON.stringify(dialogsUrl));

    const i18nUrl = toDataUrl(rewriteCommonImports(read('frontend/src/modules/i18n.js')));
    const loggerStubUrl = toDataUrl(`
        import { LogFromUI } from ${JSON.stringify(appUrl)};
        export function logAction(level, msg) { return LogFromUI(level, msg).catch(() => {}); }
        export function setupLogPanelResize() {}
    `);
    const settingsCode = rewriteCommonImports(read('frontend/src/modules/settings.js'))
        .replace(/(['"])\.\/i18n\.js\1/g, JSON.stringify(i18nUrl))
        .replace(/(['"])\.\/logger\.js\1/g, JSON.stringify(loggerStubUrl));
    const settingsUrl = toDataUrl(settingsCode);

    const [appMod, stateMod, i18nMod, settingsMod] = await Promise.all([
        import(appUrl),
        import(stateUrl),
        import(i18nUrl),
        import(settingsUrl),
    ]);
    cachedModules = { appMod, stateMod, i18nMod, settingsMod };
    return cachedModules;
}

// ---------------------------------------------------------------------------
// Load files & modules
// ---------------------------------------------------------------------------

const indexHtml = read('frontend/index.html');
const styleCss = read('frontend/src/style.css');
const settingsSrc = read('frontend/src/modules/settings.js');
const mainSrc = read('frontend/src/main.js');
const i18nSrc = read('frontend/src/modules/i18n.js');
const appJsSrc = read('frontend/wailsjs/go/main/App.js');
const appDtsSrc = read('frontend/wailsjs/go/main/App.d.ts');
const modelsTsSrc = read('frontend/wailsjs/go/models.ts');

console.log('🧪 Running NCShare Frontend, WailsJS & i18n E2E Suite (F11–F14, Tiers 1–4)...\n');

// ===========================================================================
// F11 (Frontend / wailsjs surface): T1-F11-03, T1-F11-04, T2-F11-03, T2-F11-05
// ===========================================================================
console.log('--- F11: WailsJS Bindings & Models ---');
await runTest('T1-F11-03_WailsJSExportsTunnelBindings', async () => {
    const appMod = await import('../../frontend/wailsjs/go/main/App.js');
    assert.equal(typeof appMod.NCGetTunnelCapabilities, 'function', 'App.js must export NCGetTunnelCapabilities');
    assert.equal(typeof appMod.NCInstallCloudflared, 'function', 'App.js must export NCInstallCloudflared');
    assert.ok(/export\s+function\s+NCGetTunnelCapabilities\s*\(\s*\)\s*:\s*Promise</.test(appDtsSrc), 'App.d.ts must declare NCGetTunnelCapabilities');
    assert.ok(/export\s+function\s+NCInstallCloudflared\s*\(\s*\)\s*:\s*Promise<string>/.test(appDtsSrc), 'App.d.ts must declare NCInstallCloudflared(): Promise<string>');
});

await runTest('T1-F11-04_ModelsTSDefinesFiveNCShareFieldsAndCapabilitiesDTO', async () => {
    for (const field of [
        'ncshare_public_host',
        'ncshare_fixed_port',
        'ncshare_include_public_ip',
        'ncshare_enable_upnp',
        'ncshare_cloudflare_token',
    ]) {
        assert.ok(modelsTsSrc.includes(field), `models.ts AppConfig must include ${field}`);
    }
    for (const capField of [
        'cloudflared_available',
        'cloudflared_path',
        'cloudflared_version',
        'cloudflared_installable',
        'ssh_available',
        'upnp_supported',
        'platform',
    ]) {
        assert.ok(modelsTsSrc.includes(capField), `models.ts NCShareTunnelCapabilities must include ${capField}`);
    }
});

await runTest('T2-F11-03_WailsJSProxyForwardsZeroArgs', async () => {
    const calls = [];
    setupMockEnvironment({
        NCGetTunnelCapabilities: async (...args) => {
            calls.push({ fn: 'NCGetTunnelCapabilities', args });
            return { cloudflared_available: true, cloudflared_version: '2026.1.0' };
        },
        NCInstallCloudflared: async (...args) => {
            calls.push({ fn: 'NCInstallCloudflared', args });
            return '/tmp/cloudflared';
        },
    });
    const appMod = await import('../../frontend/wailsjs/go/main/App.js');
    assert.equal(typeof appMod.NCGetTunnelCapabilities, 'function');
    assert.equal(typeof appMod.NCInstallCloudflared, 'function');
    const caps = await appMod.NCGetTunnelCapabilities();
    const p = await appMod.NCInstallCloudflared();
    assert.equal(caps.cloudflared_available, true);
    assert.equal(p, '/tmp/cloudflared');
    assert.deepEqual(calls, [
        { fn: 'NCGetTunnelCapabilities', args: [] },
        { fn: 'NCInstallCloudflared', args: [] },
    ]);
});

await runTest('T2-F11-05_ModelsTSAppConfigRetainsFalsyValues', async () => {
    const appCfgMatch = modelsTsSrc.match(/export class AppConfig \{[\s\S]*?\n\t\}/);
    assert.ok(appCfgMatch, 'AppConfig class must exist in models.ts');
    const block = appCfgMatch[0];
    assert.ok(block.includes('source["ncshare_fixed_port"]'), 'AppConfig constructor must assign ncshare_fixed_port directly');
    assert.ok(block.includes('source["ncshare_include_public_ip"]'), 'AppConfig constructor must assign ncshare_include_public_ip directly');
    assert.ok(block.includes('source["ncshare_enable_upnp"]'), 'AppConfig constructor must assign ncshare_enable_upnp directly');
    assert.ok(!/source\["ncshare_fixed_port"\]\s*\|\|/.test(block), 'ncshare_fixed_port must not use truthy || fallback');
    assert.ok(!/source\["ncshare_include_public_ip"\]\s*\|\|/.test(block), 'ncshare_include_public_ip must not use truthy || fallback');
});

// ===========================================================================
// F12: Settings Modal UI & Scrollable Layout (Tier 1 & Tier 2)
// ===========================================================================
console.log('\n--- F12: Settings Modal DOM, Layout & CSP ---');
const modalHtml = extractSettingsModalSlice(indexHtml);

await runTest('T1-F12-01_RequiredNCShareIDsPresentInSettingsModal', () => {
    for (const id of REQUIRED_IDS) {
        assert.ok(modalHtml.includes(`id="${id}"`), `#settings-modal must contain id="${id}"`);
    }
});

await runTest('T1-F12-02_ScrollableModalBodyLayout', () => {
    const hasModalBodyOverflow = /#settings-modal\s+\.modal-body[\s\S]{0,300}overflow-y\s*:\s*auto/.test(styleCss) ||
        /class="modal-body"[^>]*style="[^"]*overflow-y\s*:\s*auto/.test(modalHtml) ||
        /\.modal-body\s*\{[\s\S]{0,200}overflow-y\s*:\s*auto/.test(styleCss);
    assert.ok(hasModalBodyOverflow, '#settings-modal .modal-body must enable overflow-y: auto');
    const hasHeightCap = /#settings-modal\s+\.modal-card[\s\S]{0,300}max-height/.test(styleCss) ||
        /class="modal-card"[^>]*style="[^"]*max-height/.test(modalHtml);
    assert.ok(hasHeightCap, '#settings-modal .modal-card must define max-height');
});

await runTest('T1-F12-03_InputTypesAndNumericBounds', () => {
    assert.match(modalHtml, /id="ncshare-fixed-port-input"[^>]*type="number"|type="number"[^>]*id="ncshare-fixed-port-input"/);
    assert.match(modalHtml, /id="ncshare-fixed-port-input"[^>]*min="0"/);
    assert.match(modalHtml, /id="ncshare-fixed-port-input"[^>]*max="65535"/);
    assert.match(modalHtml, /id="ncshare-include-public-ip-checkbox"[^>]*type="checkbox"|type="checkbox"[^>]*id="ncshare-include-public-ip-checkbox"/);
    assert.match(modalHtml, /id="ncshare-enable-upnp-checkbox"[^>]*type="checkbox"|type="checkbox"[^>]*id="ncshare-enable-upnp-checkbox"/);
    assert.match(modalHtml, /id="ncshare-cloudflare-token-input"[^>]*type="password"|type="password"[^>]*id="ncshare-cloudflare-token-input"/);
    assert.match(modalHtml, /id="btn-install-cloudflared"[^>]*type="button"|type="button"[^>]*id="btn-install-cloudflared"/);
});

await runTest('T1-F12-04_DataI18nCoverageInNCShareSection', () => {
    const ncKeys = extractNCShareI18nKeys(modalHtml, settingsSrc);
    assert.ok(ncKeys.length >= 6, `expected >= 6 NCShare i18n keys in #settings-modal / settings.js, got ${ncKeys.length}`);
});

await runTest('T1-F12-05_StrictCSPCompliance', () => {
    assert.ok(indexHtml.includes("script-src 'self'"), 'CSP meta tag must keep script-src self');
    assert.equal(modalHtml.match(/\son[a-z]+\s*=/i), null, '#settings-modal must have zero inline on* handlers');
    assert.ok(!/javascript:|<script\b/i.test(modalHtml), '#settings-modal must have zero scripts or javascript: URLs');
    assert.ok(!/\beval\s*\(|new Function\s*\(/.test(settingsSrc), 'settings.js must not use eval/new Function');
});

await runTest('T2-F12-01_NoDuplicateIDsInIndexHTML', () => {
    for (const id of REQUIRED_IDS) {
        const matches = indexHtml.match(new RegExp(`id="${id}"`, 'g')) || [];
        assert.equal(matches.length, 1, `id="${id}" must appear exactly once in index.html, found ${matches.length}`);
    }
});

await runTest('T2-F12-02_NoInnerHTMLForCloudflaredStatus', () => {
    const badMatches = settingsSrc.match(/cloudflaredStatus[^;\n]*innerHTML|ncshare-cloudflared-status[\s\S]{0,160}innerHTML/gi);
    assert.equal(badMatches, null, 'settings.js must never assign innerHTML on cloudflared status');
});

await runTest('T2-F12-03_InstallButtonExplicitTypeButton', () => {
    const tagMatch = modalHtml.match(/<button[^>]*id="btn-install-cloudflared"[^>]*>/);
    assert.ok(tagMatch, '#btn-install-cloudflared button tag must exist');
    assert.ok(/type="button"/.test(tagMatch[0]), '#btn-install-cloudflared must declare type="button"');
});

await runTest('T2-F12-04_ModalFooterOutsideScrollableBody', () => {
    const bodyIdx = modalHtml.indexOf('class="modal-body"');
    const ncHostIdx = modalHtml.indexOf('id="ncshare-public-host-input"');
    const footerIdx = modalHtml.indexOf('class="modal-footer"');
    assert.ok(bodyIdx >= 0 && ncHostIdx > bodyIdx && footerIdx > ncHostIdx, 'NCShare controls must be inside .modal-body before .modal-footer');
});

await runTest('T2-F12-05_ZeroUnsafeJSOrRemoteURLs', () => {
    assert.ok(!/https?:\/\/(?!schemas\.|www\.w3\.org)/i.test(settingsSrc), 'settings.js must not embed external http/https URLs');
    assert.ok(!/setTimeout\s*\(\s*["'`]/.test(settingsSrc), 'settings.js must not pass string to setTimeout');
});

// ===========================================================================
// F13: Frontend Settings Hydration, Save & Cloudflared Controls (Tier 1 & Tier 2)
// ===========================================================================
console.log('\n--- F13: Settings Hydration, Save & Cloudflared Controls ---');

await runTest('T1-F13-01_HydrationFromGetConfig', () => {
    // Verify main.js hydrates all 5 NCShare controls from cfg
    for (const key of [
        'ncshare_public_host',
        'ncshare_fixed_port',
        'ncshare_include_public_ip',
        'ncshare_enable_upnp',
        'ncshare_cloudflare_token',
    ]) {
        assert.ok(mainSrc.includes(key), `main.js must hydrate ${key} from GetConfig()`);
    }
    for (const id of [
        'ncshare-public-host-input',
        'ncshare-fixed-port-input',
        'ncshare-include-public-ip-checkbox',
        'ncshare-enable-upnp-checkbox',
        'ncshare-cloudflare-token-input',
    ]) {
        assert.ok(mainSrc.includes(id) || settingsSrc.includes(id), `main.js or settings.js must reference #${id}`);
    }
});

await runTest('T1-F13-02_AutoSaveConfigSerializesFiveNCShareFields', async () => {
    const savedPayloads = [];
    const { elements } = setupMockEnvironment({
        SaveConfig: async (cfg) => savedPayloads.push(cfg),
    });

    const { settingsMod } = await loadFrontendModules();
    elements.get('ncshare-public-host-input').value = '  ddns.io  ';
    elements.get('ncshare-fixed-port-input').value = '8443';
    elements.get('ncshare-include-public-ip-checkbox').checked = false;
    elements.get('ncshare-enable-upnp-checkbox').checked = true;
    elements.get('ncshare-cloudflare-token-input').value = '  tok  ';

    await settingsMod.autoSaveConfig(true);
    assert.equal(savedPayloads.length, 1, 'SaveConfig must be called once');
    const got = savedPayloads[0];
    assert.equal(got.ncshare_public_host, 'ddns.io');
    assert.equal(got.ncshare_fixed_port, 8443);
    assert.equal(got.ncshare_include_public_ip, false);
    assert.equal(got.ncshare_enable_upnp, true);
    assert.equal(got.ncshare_cloudflare_token, 'tok');
});

await runTest('T1-F13-03_SettingsOpenRefreshesTunnelCapabilitiesStatus', async () => {
    const { elements } = setupMockEnvironment({
        NCGetTunnelCapabilities: async () => ({
            cloudflared_available: true,
            cloudflared_path: '/usr/local/bin/cloudflared',
            cloudflared_version: 'cloudflared version 2026.1.0',
            cloudflared_installable: true,
            ssh_available: true,
            upnp_supported: true,
        }),
    });

    const { settingsMod } = await loadFrontendModules();
    settingsMod.setupSettingsUI();
    await elements.get('btn-open-settings').click();
    await new Promise((r) => setTimeout(r, 20));

    const statusText = elements.get('ncshare-cloudflared-status').textContent;
    assert.ok(statusText.includes('2026.1.0'), `expected status textContent to include version, got ${JSON.stringify(statusText)}`);
});

await runTest('T1-F13-04_InstallCloudflaredClickLifecycle', async () => {
    let available = false;
    let installCalls = 0;
    let resolveInstall;
    const { elements } = setupMockEnvironment({
        NCGetTunnelCapabilities: async () => ({
            cloudflared_available: available,
            cloudflared_version: available ? '2026.4.0' : '',
            cloudflared_installable: true,
        }),
        NCInstallCloudflared: () => {
            installCalls++;
            return new Promise((resolve) => {
                resolveInstall = () => {
                    available = true;
                    resolve('/tmp/appdir/bin/cloudflared');
                };
            });
        },
    });

    const { settingsMod } = await loadFrontendModules();
    settingsMod.setupSettingsUI();
    await elements.get('btn-open-settings').click();
    await new Promise((r) => setTimeout(r, 20));

    const btn = elements.get('btn-install-cloudflared');
    const clickPromise = btn.click();
    await new Promise((r) => setTimeout(r, 10));
    assert.equal(btn.disabled, true, 'install button must be disabled while install is pending');
    resolveInstall();
    await clickPromise;
    await new Promise((r) => setTimeout(r, 20));

    assert.equal(installCalls, 1);
    assert.equal(btn.disabled, false, 'install button must re-enable after completion');
    assert.ok(elements.get('ncshare-cloudflared-status').textContent.includes('2026.4.0'), 'status must refresh after install');
});

await runTest('T1-F13-05_AutoSaveOnNCShareInputChangeEvents', async () => {
    const saved = [];
    const { elements } = setupMockEnvironment({
        SaveConfig: async (cfg) => saved.push(cfg),
    });
    const { settingsMod } = await loadFrontendModules();
    settingsMod.setupSettingsUI();

    for (const id of [
        'ncshare-public-host-input',
        'ncshare-fixed-port-input',
        'ncshare-include-public-ip-checkbox',
        'ncshare-enable-upnp-checkbox',
        'ncshare-cloudflare-token-input',
    ]) {
        const before = saved.length;
        await elements.get(id).dispatchEvent('change');
        await new Promise((r) => setTimeout(r, 350));
        assert.ok(saved.length > before, `changing #${id} must trigger autoSaveConfig -> SaveConfig`);
    }
});

await runTest('T2-F13-01_MainHydratesOmittedIncludePublicIPAsTrue', () => {
    assert.match(
        mainSrc,
        /ncshare_include_public_ip\s*!==\s*false/,
        'main.js must default ncshare-include-public-ip-checkbox.checked to true when undefined/null (!== false)'
    );
});

await runTest('T2-F13-02_InvalidAndOutOfRangeFixedPortClampedToZero', async () => {
    const saved = [];
    const { elements } = setupMockEnvironment({
        SaveConfig: async (cfg) => saved.push(cfg),
    });
    const { settingsMod } = await loadFrontendModules();

    for (const bad of ['', '-5', '99999', 'abc']) {
        elements.get('ncshare-fixed-port-input').value = bad;
        await settingsMod.autoSaveConfig(true);
        const last = saved[saved.length - 1];
        assert.equal(last.ncshare_fixed_port, 0, `bad port ${JSON.stringify(bad)} must clamp to 0, got ${last.ncshare_fixed_port}`);
    }
});

await runTest('T2-F13-03_InstallCloudflaredRejectionReenablesButtonSafely', async () => {
    const { elements } = setupMockEnvironment({
        NCGetTunnelCapabilities: async () => ({ cloudflared_available: false, cloudflared_installable: true }),
        NCInstallCloudflared: async () => {
            throw new Error('network failed');
        },
    });
    const { settingsMod } = await loadFrontendModules();
    settingsMod.setupSettingsUI();
    await elements.get('btn-install-cloudflared').click();
    await new Promise((r) => setTimeout(r, 20));
    assert.equal(elements.get('btn-install-cloudflared').disabled, false, 'button must re-enable after install error');
});

await runTest('T2-F13-04_UnsupportedPlatformInstallButtonState', async () => {
    const { elements } = setupMockEnvironment({
        NCGetTunnelCapabilities: async () => ({
            cloudflared_available: false,
            cloudflared_installable: false,
            platform: 'freebsd/amd64',
        }),
    });
    const { settingsMod } = await loadFrontendModules();
    settingsMod.setupSettingsUI();
    await elements.get('btn-open-settings').click();
    await new Promise((r) => setTimeout(r, 20));

    const btn = elements.get('btn-install-cloudflared');
    assert.ok(btn.disabled === true || btn.style.display === 'none', 'install button must be disabled or hidden when cloudflared_installable is false');
    assert.ok(elements.get('ncshare-cloudflared-status').textContent.trim().length > 0, 'status text must still render safely');
});

await runTest('T2-F13-05_XSSPayloadInCapabilitiesUsesTextContentOnly', async () => {
    const xss = '<img src=x onerror=alert(1)>';
    const { elements } = setupMockEnvironment({
        NCGetTunnelCapabilities: async () => ({
            cloudflared_available: true,
            cloudflared_version: xss,
            cloudflared_path: xss,
            cloudflared_installable: true,
        }),
    });
    const { settingsMod } = await loadFrontendModules();
    settingsMod.setupSettingsUI();
    await elements.get('btn-open-settings').click();
    await new Promise((r) => setTimeout(r, 20));

    const status = elements.get('ncshare-cloudflared-status');
    assert.ok(status.textContent.includes(xss), 'XSS string must appear safely as literal textContent');
});

// ===========================================================================
// F14: 9-Language i18n Symmetry & Regression Suite (Tier 1 & Tier 2)
// ===========================================================================
console.log('\n--- F14: 9-Language i18n Symmetry & Regression ---');

const langDicts = new Map();
const rawLangTexts = new Map();
for (const code of LANG_CODES) {
    const raw = read(`lang/lang_${code}.json`);
    rawLangTexts.set(code, raw);
    langDicts.set(code, JSON.parse(raw));
}

await runTest('T1-F14-01_NineLanguageJSONKeySymmetry', () => {
    const baseKeys = Object.keys(langDicts.get('tr')).sort();
    for (const code of LANG_CODES) {
        const keys = Object.keys(langDicts.get(code)).sort();
        assert.deepEqual(keys, baseKeys, `lang_${code}.json keys must match lang_tr.json`);
    }
});

await runTest('T1-F14-02_AllNCShareUIAndJSKeysPresentInAllNineLanguages', () => {
    const ncKeys = extractNCShareI18nKeys(modalHtml, settingsSrc);
    assert.ok(ncKeys.length >= 6, 'expected NCShare i18n keys in #settings-modal / settings.js');
    for (const code of LANG_CODES) {
        const dict = langDicts.get(code);
        for (const k of ncKeys) {
            assert.ok(typeof dict[k] === 'string' && dict[k].trim().length > 0, `lang_${code}.json missing/empty key ${k}`);
        }
    }
});

await runTest('T1-F14-03_FallbackTranslationsTRCoversNCShareKeys', () => {
    const ncKeys = extractNCShareI18nKeys(modalHtml, settingsSrc);
    assert.ok(ncKeys.length >= 6, 'expected NCShare i18n keys');
    for (const k of ncKeys) {
        const re = new RegExp(`["']?${k}["']?\\s*:`);
        assert.ok(re.test(i18nSrc), `i18n.js fallbackTranslations must include ${k}`);
    }
});

await runTest('T1-F14-04_NonEmptyDistinctTranslationsAcrossLanguages', () => {
    const ncKeys = extractNCShareI18nKeys(modalHtml, settingsSrc);
    assert.ok(ncKeys.length >= 6, 'expected NCShare i18n keys');
    for (const k of ncKeys) {
        const vals = new Set();
        for (const code of LANG_CODES) {
            const v = langDicts.get(code)[k];
            assert.ok(typeof v === 'string' && v.trim().length > 0, `empty translation for ${k} in ${code}`);
            vals.add(v.trim());
        }
        assert.ok(vals.size >= 5, `key ${k} looks untranslated across languages (distinct=${vals.size})`);
    }
});

await runTest('T1-F14-05_ExistingPhase3RegressionSuitePasses', () => {
    execFileSync('node', ['test_phase3_regression.mjs'], {
        cwd: path.join(rootDir, 'frontend'),
        stdio: 'pipe',
    });
});

await runTest('T2-F14-01_PlaceholderTokenSymmetryAcrossAllNineLanguages', () => {
    const ph = (s) => (String(s).match(/\{\w+\}/g) || []).sort().join(',');
    const tr = langDicts.get('tr');
    for (const code of LANG_CODES) {
        const dict = langDicts.get(code);
        for (const k of Object.keys(tr)) {
            assert.equal(ph(dict[k]), ph(tr[k]), `lang_${code}.json key ${k} placeholder mismatch`);
        }
    }
});

await runTest('T2-F14-02_ZeroOrphanDataI18nKeysInSettingsModal', () => {
    const tr = langDicts.get('tr');
    for (const m of modalHtml.matchAll(/data-i18n(?:-[a-z]+)?=["']([^"']+)["']/g)) {
        assert.ok(typeof tr[m[1]] === 'string' && tr[m[1]].length > 0, `orphan i18n key ${m[1]} in #settings-modal`);
    }
});

await runTest('T2-F14-03_NoRawHTMLOrScriptInTranslations', () => {
    for (const code of LANG_CODES) {
        const dict = langDicts.get(code);
        for (const [k, v] of Object.entries(dict)) {
            assert.ok(!/<script\b|on\w+\s*=/i.test(String(v)), `unsafe HTML/script in lang_${code}.json key ${k}`);
        }
    }
});

await runTest('T2-F14-04_RuntimeLanguageSwitchAndRTLDirection', async () => {
    const { elements, bodyEl } = setupMockEnvironment();
    const labelEl = createMockElement('ncshare-test-label', 'span', {
        'data-i18n': 'settings_ncshare_network_title',
    });
    // Add dynamically to document.querySelectorAll via registered element
    elements.set('ncshare-test-label', labelEl);

    const { i18nMod } = await loadFrontendModules();
    await i18nMod.loadLanguage('tr');
    assert.equal(bodyEl.getAttribute('dir'), null);
    await i18nMod.loadLanguage('en');
    assert.equal(bodyEl.getAttribute('dir'), null);
    await i18nMod.loadLanguage('ar');
    assert.equal(bodyEl.getAttribute('dir'), 'rtl');
    await i18nMod.loadLanguage('fa');
    assert.equal(bodyEl.getAttribute('dir'), 'rtl');
    await i18nMod.loadLanguage('en');
    assert.equal(bodyEl.getAttribute('dir'), null);
});

await runTest('T2-F14-05_NoDuplicateJSONKeysInLangFiles', () => {
    for (const code of LANG_CODES) {
        const dups = findDuplicateJSONKeys(rawLangTexts.get(code));
        assert.deepEqual(dups, [], `duplicate JSON keys in lang_${code}.json: ${dups.join(', ')}`);
    }
});

// ===========================================================================
// Tier 3 Pairwise (T3-12..T3-16) & Tier 4 Real-World UI Tour (T4-S8)
// ===========================================================================
console.log('\n--- Tier 3 (T3-12..T3-16) & Tier 4 (T4-S8) ---');

await runTest('T3-12_GoAppToWailsJSContractParity', () => {
    const appGo = read('app.go');
    assert.ok(appGo.includes('func (a *App) NCGetTunnelCapabilities()'), 'app.go must define NCGetTunnelCapabilities');
    assert.ok(appGo.includes('func (a *App) NCInstallCloudflared()'), 'app.go must define NCInstallCloudflared');
    assert.ok(appJsSrc.includes('NCGetTunnelCapabilities'), 'App.js must export NCGetTunnelCapabilities');
    assert.ok(appJsSrc.includes('NCInstallCloudflared'), 'App.js must export NCInstallCloudflared');
});

await runTest('T3-13_SettingsHydrationToSaveJSONContract', async () => {
    const saved = [];
    const { elements } = setupMockEnvironment({
        SaveConfig: async (cfg) => saved.push(cfg),
    });
    const { settingsMod } = await loadFrontendModules();
    elements.get('ncshare-public-host-input').value = '  new.ddns  ';
    elements.get('ncshare-fixed-port-input').value = '18080';
    elements.get('ncshare-include-public-ip-checkbox').checked = false;
    elements.get('ncshare-enable-upnp-checkbox').checked = false;
    elements.get('ncshare-cloudflare-token-input').value = '  tok2  ';
    await settingsMod.autoSaveConfig(true);
    const payload = saved[0];
    assert.equal(payload.ncshare_public_host, 'new.ddns');
    assert.equal(payload.ncshare_fixed_port, 18080);
    assert.equal(payload.ncshare_include_public_ip, false);
    assert.equal(payload.ncshare_enable_upnp, false);
    assert.equal(payload.ncshare_cloudflare_token, 'tok2');
});

await runTest('T3-14_TunnelCapabilitiesAndInstallUIStateMachine', async () => {
    let available = false;
    const { elements } = setupMockEnvironment({
        NCGetTunnelCapabilities: async () => ({
            cloudflared_available: available,
            cloudflared_path: available ? '/tmp/bin/cloudflared' : '',
            cloudflared_version: available ? '2026.1.0' : '',
            cloudflared_installable: true,
        }),
        NCInstallCloudflared: async () => {
            available = true;
            return '/tmp/bin/cloudflared';
        },
    });
    const { settingsMod } = await loadFrontendModules();
    settingsMod.setupSettingsUI();
    await elements.get('btn-open-settings').click();
    await new Promise((r) => setTimeout(r, 20));
    const beforeTxt = elements.get('ncshare-cloudflared-status').textContent;
    assert.ok(beforeTxt.length > 0 && !beforeTxt.includes('2026.1.0'));

    await elements.get('btn-install-cloudflared').click();
    await new Promise((r) => setTimeout(r, 20));
    const afterTxt = elements.get('ncshare-cloudflared-status').textContent;
    assert.ok(afterTxt.includes('2026.1.0'));
});

await runTest('T3-15_NineLanguageSwitchingUpdatesSettingsAndStatus', async () => {
    const { elements, bodyEl } = setupMockEnvironment({
        NCGetTunnelCapabilities: async () => ({
            cloudflared_available: false,
            cloudflared_installable: true,
        }),
    });
    const ncKeys = extractNCShareI18nKeys(modalHtml, settingsSrc);
    assert.ok(ncKeys.length >= 6, 'expected NCShare i18n keys');

    const { i18nMod } = await loadFrontendModules();
    const { settingsMod } = await loadFrontendModules();
    settingsMod.setupSettingsUI();

    for (const code of LANG_CODES) {
        await i18nMod.loadLanguage(code);
        assert.equal(bodyEl.getAttribute('dir'), (code === 'ar' || code === 'fa') ? 'rtl' : null);
        await elements.get('btn-open-settings').click();
        await new Promise((r) => setTimeout(r, 10));
        assert.ok(elements.get('ncshare-cloudflared-status').textContent.trim().length > 0);
    }
});

await runTest('T3-16_ScrollableSettingsModalAndStrictCSPXSSAudit', async () => {
    assert.ok(!/javascript:|<script\b|\son[a-z]+\s*=/i.test(modalHtml));
    const { elements } = setupMockEnvironment({
        NCGetTunnelCapabilities: async () => ({
            cloudflared_available: true,
            cloudflared_version: '<img src=x onerror=alert(1)>',
            cloudflared_installable: true,
        }),
    });
    const { settingsMod } = await loadFrontendModules();
    settingsMod.setupSettingsUI();
    await elements.get('btn-open-settings').click();
    await new Promise((r) => setTimeout(r, 20));
    assert.equal(elements.get('ncshare-cloudflared-status').children.length, 0);
});

await runTest('T4-S8_FullNineLanguageTourPersistenceRoundTripAndXSSHardening', async () => {
    let persistedCfg = {
        ncshare_public_host: '',
        ncshare_fixed_port: 0,
        ncshare_include_public_ip: true,
        ncshare_enable_upnp: false,
        ncshare_cloudflare_token: '',
    };
    const { elements, bodyEl } = setupMockEnvironment({
        GetConfig: async () => ({ ...persistedCfg }),
        SaveConfig: async (cfg) => {
            persistedCfg = { ...cfg };
        },
        NCGetTunnelCapabilities: async () => ({
            cloudflared_available: true,
            cloudflared_version: '<svg onload=alert(1)>2026.5.0',
            cloudflared_installable: true,
        }),
    });
    const { i18nMod } = await loadFrontendModules();
    const { settingsMod } = await loadFrontendModules();
    settingsMod.setupSettingsUI();

    for (const code of LANG_CODES) {
        await i18nMod.loadLanguage(code);
        assert.equal(bodyEl.getAttribute('dir'), (code === 'ar' || code === 'fa') ? 'rtl' : null);
    }

    elements.get('ncshare-public-host-input').value = 'tour.ddns.example';
    elements.get('ncshare-fixed-port-input').value = '9443';
    elements.get('ncshare-include-public-ip-checkbox').checked = false;
    elements.get('ncshare-enable-upnp-checkbox').checked = true;
    elements.get('ncshare-cloudflare-token-input').value = 'cf-tour-secret';
    await settingsMod.autoSaveConfig(true);

    assert.equal(persistedCfg.ncshare_public_host, 'tour.ddns.example');
    assert.equal(persistedCfg.ncshare_fixed_port, 9443);
    assert.equal(persistedCfg.ncshare_include_public_ip, false);
    assert.equal(persistedCfg.ncshare_enable_upnp, true);
    assert.equal(persistedCfg.ncshare_cloudflare_token, 'cf-tour-secret');

    await elements.get('btn-open-settings').click();
    await new Promise((r) => setTimeout(r, 20));
    assert.ok(elements.get('ncshare-cloudflared-status').textContent.includes('<svg onload=alert(1)>2026.5.0'));
});

console.log(`\nSummary: ${passed} passed, ${failed} failed (total ${passed + failed}).`);
if (failed > 0) {
    console.error('\nFailed assertions:');
    for (const f of failures) {
        console.error(` - ${f.id}: ${f.err.message}`);
    }
    process.exit(1);
}
