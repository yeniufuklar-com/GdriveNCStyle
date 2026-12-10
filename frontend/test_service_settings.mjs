import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const rootDir = path.resolve(__dirname, '..');

function readText(rel) {
    return fs.readFileSync(path.join(rootDir, rel), 'utf8');
}

// 1. HTML elements, tabs, controls, and strict CSP compliance (no inline handlers)
const indexHtml = readText('frontend/index.html');
const requiredIDs = [
    'nc-service-status-pill',
    'settings-tab-general',
    'settings-tab-network',
    'settings-tab-service',
    'settings-pane-general',
    'settings-pane-network',
    'settings-pane-service',
    'svc-status-badge',
    'btn-svc-install',
    'btn-svc-uninstall',
    'btn-svc-start',
    'btn-svc-stop',
    'btn-svc-restart',
    'btn-svc-refresh',
    'svc-autostart-checkbox',
    'svc-autorestart-checkbox',
    'svc-restart-delay-input',
    'svc-drain-sec-input',
    'svc-rate-limit-input',
    'svc-bf-threshold-input',
    'svc-bf-ban-min-input',
    'svc-watchdog-sec-input',
    'svc-ip-allowlist-textarea',
    'svc-ip-blocklist-textarea',
    'svc-log-level-select',
    'svc-log-retention-input',
    'svc-log-max-size-input',
    'btn-open-svc-logs-folder',
    'svc-logs-level-filter',
    'svc-logs-search-input',
    'btn-svc-logs-refresh',
    'svc-logs-viewer',
    'svc-mail-enabled-checkbox',
    'svc-smtp-host-input',
    'svc-smtp-port-input',
    'svc-smtp-security-select',
    'svc-smtp-user-input',
    'svc-smtp-pass-input',
    'btn-svc-smtp-pass-clear',
    'svc-mail-from-input',
    'svc-mail-recipients-input',
    'svc-report-schedule-select',
    'svc-report-time-input',
    'svc-report-weekday-select',
    'svc-report-interval-input',
    'svc-alert-security-checkbox',
    'svc-alert-lifecycle-checkbox',
    'svc-alert-tunnel-checkbox',
    'svc-alert-exhausted-checkbox',
    'svc-alert-cooldown-input',
    'svc-attach-log-checkbox',
    'svc-attach-log-maxkb-input',
    'btn-svc-mail-test',
    'btn-svc-mail-send-now'
];

for (const id of requiredIDs) {
    assert(indexHtml.includes(`id="${id}"`), `index.html missing id="${id}"`);
}
assert(!/\son(click|change|input|submit)\s*=/i.test(indexHtml), 'index.html must not contain inline event handlers (CSP)');

// 2. Wails JS/TS bindings check
const appJS = readText('frontend/wailsjs/go/main/App.js');
const appDTS = readText('frontend/wailsjs/go/main/App.d.ts');
const boundMethods = [
    'GetShareServiceStatus',
    'InstallShareService',
    'UninstallShareService',
    'StartShareService',
    'StopShareService',
    'RestartShareService',
    'GetShareServiceLogs',
    'OpenShareServiceLogsFolder',
    'TestShareServiceMail',
    'SendShareServiceReportNow'
];
for (const m of boundMethods) {
    assert(appJS.includes(`export function ${m}(`), `App.js missing binding ${m}`);
    assert(appDTS.includes(`export function ${m}(`), `App.d.ts missing declaration ${m}`);
}

// 3. 9-language JSON symmetry & non-empty values
const langs = ['tr', 'en', 'de', 'fr', 'es', 'ru', 'ar', 'fa', 'el'];
const trKeys = Object.keys(JSON.parse(readText('lang/lang_tr.json'))).sort();
assert(trKeys.length >= 812, `expected >= 812 i18n keys in lang_tr.json, got ${trKeys.length}`);

for (const l of langs) {
    const obj = JSON.parse(readText(`lang/lang_${l}.json`));
    const keys = Object.keys(obj).sort();
    assert.deepEqual(keys, trKeys, `key mismatch in lang_${l}.json`);
    for (const k of keys) {
        assert(typeof obj[k] === 'string' && obj[k].trim().length > 0, `empty translation for ${l}.${k}`);
    }
}

console.log(`PASS test_service_settings.mjs (${requiredIDs.length} UI IDs, ${boundMethods.length} Wails bindings, 9 languages x ${trKeys.length} keys)`);
