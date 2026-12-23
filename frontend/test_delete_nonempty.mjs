// frontend/test_delete_nonempty.mjs
// Verification suite for NCommander folder deletion, non-empty warnings, Wails bindings & i18n.

import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const rootDir = path.resolve(__dirname, '..');

// CRLF is normalized: Windows checkouts convert line endings.
const read = (p) => fs.readFileSync(path.join(rootDir, p), 'utf8').replace(/\r\n/g, '\n');

const appJs = read('frontend/wailsjs/go/main/App.js');
const appDts = read('frontend/wailsjs/go/main/App.d.ts');
const modelsTs = read('frontend/wailsjs/go/models.ts');
const tabNCJs = read('frontend/src/modules/tabNCommander.js');
const i18nJs = read('frontend/src/modules/i18n.js');
const langTr = JSON.parse(read('lang/lang_tr.json'));

console.log('🧪 Running NCommander Folder Delete & Non-Empty Warning Tests...\n');

// =========================================================================
// SUITE 1: Wails JS/TS Bindings & Models Contract
// =========================================================================
console.log('--- Suite 1: Wails JS/TS Bindings & Models ---');

// App.js must export NCDeleteSummary
assert.ok(
    /export function NCDeleteSummary\(arg1, arg2\)\s*\{[\s\S]*?NCDeleteSummary/.test(appJs),
    'App.js must export NCDeleteSummary function calling window.go.main.App.NCDeleteSummary'
);

// App.d.ts must export NCDeleteSummary
assert.ok(
    /export function NCDeleteSummary\(arg1:string,arg2:Array<string>\):Promise<ncommander\.DeleteSummary>;/.test(appDts),
    'App.d.ts must export NCDeleteSummary returning Promise<ncommander.DeleteSummary>'
);

// models.ts must define DeleteSummary and DeleteItemSummary in ncommander namespace
assert.ok(modelsTs.includes('export class DeleteItemSummary'), 'models.ts must define DeleteItemSummary class');
assert.ok(modelsTs.includes('export class DeleteSummary'), 'models.ts must define DeleteSummary class');

const deleteSummaryMatch = modelsTs.match(/export class DeleteSummary\s*\{([\s\S]*?)\n\t\}/);
assert.ok(deleteSummaryMatch, 'DeleteSummary class definition must be found');
const dsBody = deleteSummaryMatch[1];
assert.ok(dsBody.includes('items: DeleteItemSummary[];'), 'DeleteSummary must have items array');
assert.ok(dsBody.includes('totalFiles: number;'), 'DeleteSummary must have totalFiles');
assert.ok(dsBody.includes('totalDirs: number;'), 'DeleteSummary must have totalDirs');
assert.ok(dsBody.includes('totalBytes: number;'), 'DeleteSummary must have totalBytes');
assert.ok(dsBody.includes('truncated: boolean;'), 'DeleteSummary must have truncated');
assert.ok(dsBody.includes('hasNonEmpty: boolean;'), 'DeleteSummary must have hasNonEmpty');

console.log('✅ Suite 1 passed: Wails bindings and TypeScript models verified.');

// =========================================================================
// SUITE 2: i18n Translation Keys Contract
// =========================================================================
console.log('\n--- Suite 2: i18n Translation Keys ---');

const requiredKeys = [
    'nc_confirm_delete',
    'nc_confirm_delete_trash',
    'nc_confirm_delete_nonempty_single',
    'nc_confirm_delete_nonempty_single_trash',
    'nc_confirm_delete_nonempty_multi',
    'nc_confirm_delete_nonempty_multi_trash',
    'nc_delete_scanning',
    'nc_delete_summary_failed',
    'nc_delete_protected_path',
];

for (const k of requiredKeys) {
    assert.ok(typeof langTr[k] === 'string' && langTr[k].length > 0, `lang_tr.json must contain non-empty key ${k}`);
    assert.ok(i18nJs.includes(`${k}:`), `frontend/src/modules/i18n.js fallback must contain key ${k}`);
}

// Check placeholders in translations
assert.ok(langTr.nc_confirm_delete.includes('{count}'), 'nc_confirm_delete must have {count}');
assert.ok(langTr.nc_confirm_delete_trash.includes('{count}'), 'nc_confirm_delete_trash must have {count}');
for (const k of ['nc_confirm_delete_nonempty_single', 'nc_confirm_delete_nonempty_single_trash']) {
    for (const ph of ['{name}', '{files}', '{dirs}', '{size}']) {
        assert.ok(langTr[k].includes(ph), `${k} must include placeholder ${ph}`);
    }
}
for (const k of ['nc_confirm_delete_nonempty_multi', 'nc_confirm_delete_nonempty_multi_trash']) {
    for (const ph of ['{count}', '{nonEmpty}', '{files}', '{dirs}', '{size}']) {
        assert.ok(langTr[k].includes(ph), `${k} must include placeholder ${ph}`);
    }
}
assert.ok(langTr.nc_delete_summary_failed.includes('{count}'), 'nc_delete_summary_failed must have {count}');
assert.ok(langTr.nc_delete_protected_path.includes('{path}'), 'nc_delete_protected_path must have {path}');

console.log('✅ Suite 2 passed: All required i18n keys and placeholders verified.');

// =========================================================================
// SETUP TEST HARNESS FOR performDelete
// =========================================================================
const performDeleteMatch = tabNCJs.match(/export async function performDelete\(options = \{\}\)\s*\{([\s\S]*?\n)\}\n\n\/\*\*/);
assert.ok(performDeleteMatch, 'performDelete function must be exported and extractable from tabNCommander.js');
const performDeleteBody = performDeleteMatch[1];

const fmtBytesMatch = tabNCJs.match(/function formatBytes\(bytes\)\s*\{([\s\S]*?\n)\}/);
assert.ok(fmtBytesMatch, 'formatBytes function must be found in tabNCommander.js');
const formatBytes = new Function('bytes', fmtBytesMatch[1]);

const AsyncFunction = Object.getPrototypeOf(async function () {}).constructor;
const createPerformDelete = () => {
    const fn = new AsyncFunction(
        'ncState',
        'getEffectiveSelection',
        'showAppAlert',
        'showAppConfirm',
        'logAction',
        'callApp',
        'formatBytes',
        't',
        'loadPanel',
        'isGDrivePanelSource',
        'isSharedWithMeVirtualEntry',
        'getEntryKey',
        'deleteOpUiState',
        'showNCDeleteToast',
        'scheduleDeletePill',
        'hideDeletePill',
        'formatNCErrorDetails',
        'diffOperationSide',
        'tryDiffOperation',
        'options',
        performDeleteBody
    );
    return (
        ncState,
        getEffectiveSelection,
        showAppAlert,
        showAppConfirm,
        logAction,
        callApp,
        formatBytesFn,
        tFn,
        loadPanel,
        options = {},
        extra = {}
    ) => {
        const isGDriveFn = extra.isGDrivePanelSource || ((src) => String(src || '').startsWith('gdrive'));
        const isVirtualFn = extra.isSharedWithMeVirtualEntry || (() => false);
        const getKeyFn = extra.getEntryKey || ((e) => e?.full_path || '');
        const uiState = extra.deleteOpUiState || { timer: null, toastTimer: null, visible: false, cancelled: false, label: '', phase: '', count: 0 };
        const toastFn = extra.showNCDeleteToast || (() => {});
        const schedFn = extra.scheduleDeletePill || (() => {});
        const hideFn = extra.hideDeletePill || (() => {});
        const fmtErrFn = extra.formatNCErrorDetails || ((err) => ({ message: err?.message || String(err), details: '' }));
        // No ready F9 diff list unless a case says otherwise: legacy delete flow.
        const diffSideFn = extra.diffOperationSide || (() => null);
        const tryDiffFn = extra.tryDiffOperation || (async () => false);
        return fn(
            ncState,
            getEffectiveSelection,
            showAppAlert,
            showAppConfirm,
            logAction,
            callApp,
            formatBytesFn,
            tFn,
            loadPanel,
            isGDriveFn,
            isVirtualFn,
            getKeyFn,
            uiState,
            toastFn,
            schedFn,
            hideFn,
            fmtErrFn,
            diffSideFn,
            tryDiffFn,
            options
        );
    };
};

const fakeT = (key, fallback) => {
    return langTr[key] || fallback || key;
};

// =========================================================================
// SUITE 3: Concurrency Guard (isDeleting)
// =========================================================================
console.log('\n--- Suite 3: Concurrency Guard ---');
{
    const performDeleteFn = createPerformDelete();
    let callAppCalled = 0;
    let busyToast = '';
    const ncState = {
        activePanelId: 'left',
        isDeleting: true, // Already deleting!
        panels: {
            left: {
                source: 'local',
                currentPath: '/home/user',
                selectedItems: new Set(['/home/user/dir']),
            },
        },
    };
    const getEffectiveSelection = () => ['/home/user/dir'];
    const showAppAlert = () => {};
    const showAppConfirm = async () => true;
    const logAction = () => {};
    const callApp = async () => { callAppCalled++; };
    const loadPanel = () => {};

    await performDeleteFn(
        ncState,
        getEffectiveSelection,
        showAppAlert,
        showAppConfirm,
        logAction,
        callApp,
        formatBytes,
        fakeT,
        loadPanel,
        {},
        {
            deleteOpUiState: { label: 'big_dir', visible: true, cancelled: false },
            showNCDeleteToast: (msg) => { busyToast = msg; },
        }
    );

    assert.equal(callAppCalled, 0, 'performDelete must return immediately when ncState.isDeleting is true');
    assert.equal(ncState.isDeleting, true, 'ncState.isDeleting should remain unchanged if aborted early');
    assert.ok(busyToast.includes('Devam eden bir silme işlemi var'), `Busy toast must warn user: ${busyToast}`);
}
console.log('✅ Suite 3 passed: Concurrency guard verified.');

// =========================================================================
// SUITE 4: Scenario 1 - Empty Folder / Files Only (hasNonEmpty: false)
// =========================================================================
console.log('\n--- Suite 4: Scenario 1 - Empty Folder or Files Only (hasNonEmpty: false) ---');
{
    const performDeleteFn = createPerformDelete();

    // 4A: Local source default (Trash) & permanent ({ permanent: true })
    {
        let confirmedMessage = '';
        let confirmedOptions = null;
        let deleteCalled = false;
        let permDeleteCalled = false;
        const ncState = {
            activePanelId: 'left',
            isDeleting: false,
            panels: {
                left: {
                    source: 'local',
                    currentPath: '/home/user',
                    selectedItems: new Set(['/home/user/file1.txt', '/home/user/emptyDir']),
                },
            },
        };
        const getEffectiveSelection = () => ['/home/user/file1.txt', '/home/user/emptyDir'];
        const showAppAlert = () => {};
        const showAppConfirm = async (msg, title, options) => {
            confirmedMessage = msg;
            confirmedOptions = options;
            return true;
        };
        const logAction = () => {};
        const callApp = async (cmd, source, items) => {
            if (cmd === 'NCDeleteSummary') {
                return {
                    hasNonEmpty: false,
                    totalFiles: 1,
                    totalDirs: 1,
                    totalBytes: 100,
                    truncated: false,
                    items: [
                        { name: 'file1.txt', isDir: false, files: 0, dirs: 0, bytes: 100, nonEmpty: false },
                        { name: 'emptyDir', isDir: true, files: 0, dirs: 0, bytes: 0, nonEmpty: false },
                    ],
                };
            }
            if (cmd === 'NCDelete') {
                deleteCalled = true;
                return;
            }
            if (cmd === 'NCDeletePermanent') {
                permDeleteCalled = true;
                return;
            }
        };
        let panelReloaded = false;
        const loadPanel = () => { panelReloaded = true; };

        await performDeleteFn(
            ncState,
            getEffectiveSelection,
            showAppAlert,
            showAppConfirm,
            logAction,
            callApp,
            formatBytes,
            fakeT,
            loadPanel
        );

        assert.ok(confirmedMessage.includes('çöp kutusuna taşımak'), `Expected trash confirm message for local default, got: ${confirmedMessage}`);
        assert.ok(!confirmedOptions || !confirmedOptions.dangerous, 'Regular local trash delete must NOT be marked as dangerous');
        assert.equal(deleteCalled, true, 'NCDelete must be called for local default');
        assert.equal(permDeleteCalled, false, 'NCDeletePermanent must NOT be called for local default');
        assert.equal(panelReloaded, true, 'Panel must be reloaded');
        assert.equal(ncState.isDeleting, false, 'isDeleting must be reset to false in finally');

        // Local permanent delete
        confirmedMessage = '';
        confirmedOptions = null;
        deleteCalled = false;
        await performDeleteFn(
            ncState,
            getEffectiveSelection,
            showAppAlert,
            showAppConfirm,
            logAction,
            callApp,
            formatBytes,
            fakeT,
            loadPanel,
            { permanent: true }
        );
        assert.ok(confirmedMessage.includes('KALICI olarak'), `Expected permanent confirm message, got: ${confirmedMessage}`);
        assert.ok(confirmedOptions && confirmedOptions.dangerous === true, 'Permanent local delete MUST be marked dangerous: true');
        assert.equal(permDeleteCalled, true, 'NCDeletePermanent must be called when permanent: true');
        assert.equal(deleteCalled, false, 'NCDelete must NOT be called when permanent: true');
    }

    // 4A2: picked Drive entries reach the backend with their ID; texts show the path
    {
        const item = JSON.stringify({ path: '/F/dup.txt', name: 'dup.txt', is_dir: false, drive_id: 'two' });
        const uiState = { timer: null, toastTimer: null, visible: false, cancelled: false, label: '', phase: '', count: 0 };
        const sent = [];
        const alerts = [];
        await performDeleteFn(
            { activePanelId: 'left', isDeleting: false, panels: { left: { source: 'gdrive', currentPath: '/F', filteredEntries: [], selectedItems: new Set() } } },
            () => [item],
            (msg) => alerts.push(msg),
            async () => true,
            () => {},
            async (cmd, source, items) => {
                sent.push([cmd, items]);
                if (cmd === 'NCDelete') throw new Error('korunan sistem klasörü silinemez: x');
                return { hasNonEmpty: false, totalFiles: 1, totalDirs: 0, totalBytes: 1, truncated: false, items: [{ name: 'dup.txt' }] };
            },
            formatBytes,
            fakeT,
            () => {},
            {},
            { deleteOpUiState: uiState }
        );
        assert.deepEqual(sent, [['NCDeleteSummary', [item]], ['NCDelete', [item]]]);
        assert.ok(alerts.length === 1 && alerts[0].includes('/F/dup.txt') && !alerts[0].includes('{'), `alert shows the path: ${alerts}`);
        assert.ok(!uiState.label.includes('{') && !uiState.label.includes('drive_id'), `label: ${uiState.label}`);
    }

    // 4B: Drive source (trash confirmation)
    {
        let confirmedMessage = '';
        let confirmedOptions = null;
        const ncState = {
            activePanelId: 'right',
            isDeleting: false,
            panels: {
                right: {
                    source: 'gdrive',
                    currentPath: 'root',
                    selectedItems: new Set(['file1']),
                },
            },
        };
        const getEffectiveSelection = () => ['file1'];
        const showAppAlert = () => {};
        const showAppConfirm = async (msg, title, options) => {
            confirmedMessage = msg;
            confirmedOptions = options;
            return true;
        };
        const logAction = () => {};
        const callApp = async (cmd) => {
            if (cmd === 'NCDeleteSummary') {
                return { hasNonEmpty: false, totalFiles: 1, totalDirs: 0, totalBytes: 50, truncated: false };
            }
            if (cmd === 'NCDelete') return;
        };
        const loadPanel = () => {};

        await performDeleteFn(
            ncState,
            getEffectiveSelection,
            showAppAlert,
            showAppConfirm,
            logAction,
            callApp,
            formatBytes,
            fakeT,
            loadPanel
        );

        assert.ok(confirmedMessage.includes('çöp kutusuna taşımak'), `Expected trash confirm message for gdrive, got: ${confirmedMessage}`);
        assert.ok(!confirmedOptions || !confirmedOptions.dangerous, 'Trash confirm must NOT be marked as dangerous');
        assert.equal(ncState.isDeleting, false, 'isDeleting must be reset to false');
    }
}
console.log('✅ Suite 4 passed: Scenario 1 verified.');

// =========================================================================
// SUITE 5: Scenario 2 - Single Non-Empty Folder (hasNonEmpty: true, items.length === 1)
// =========================================================================
console.log('\n--- Suite 5: Scenario 2 - Single Non-Empty Folder ---');
{
    const performDeleteFn = createPerformDelete();

    // 5A: Local source (permanent delete warning, dangerous: true)
    {
        let confirmedMessage = '';
        let confirmedOptions = null;
        const ncState = {
            activePanelId: 'left',
            isDeleting: false,
            panels: {
                left: {
                    source: 'local',
                    currentPath: '/home/user',
                    selectedItems: new Set(['/home/user/project']),
                },
            },
        };
        const getEffectiveSelection = () => ['/home/user/project'];
        const showAppAlert = () => {};
        const showAppConfirm = async (msg, title, options) => {
            confirmedMessage = msg;
            confirmedOptions = options;
            return true;
        };
        const logAction = () => {};
        const callApp = async (cmd) => {
            if (cmd === 'NCDeleteSummary') {
                return {
                    hasNonEmpty: true,
                    totalFiles: 42,
                    totalDirs: 5,
                    totalBytes: 15728640, // 15 MB
                    truncated: false,
                    items: [
                        { name: 'project', path: '/home/user/project', isDir: true, files: 42, dirs: 5, bytes: 15728640, nonEmpty: true },
                    ],
                };
            }
            if (cmd === 'NCDelete') return;
        };
        const loadPanel = () => {};

        await performDeleteFn(
            ncState,
            getEffectiveSelection,
            showAppAlert,
            showAppConfirm,
            logAction,
            callApp,
            formatBytes,
            fakeT,
            loadPanel,
            { permanent: true }
        );

        assert.ok(confirmedOptions && confirmedOptions.dangerous === true, 'Non-empty folder deletion MUST have dangerous: true');
        assert.ok(confirmedMessage.includes('project'), `Message must include folder name 'project': ${confirmedMessage}`);
        assert.ok(confirmedMessage.includes('42 dosya'), `Message must include file count: ${confirmedMessage}`);
        assert.ok(confirmedMessage.includes('5 alt klasör'), `Message must include dir count: ${confirmedMessage}`);
        assert.ok(confirmedMessage.includes('15 MB'), `Message must include formatted size: ${confirmedMessage}`);
        assert.ok(confirmedMessage.includes('KALICI olarak silinecek'), `Local permanent delete must state KALICI olarak silinecek: ${confirmedMessage}`);

        // Local default non-empty folder goes to Trash with warning
        confirmedMessage = '';
        await performDeleteFn(
            ncState,
            getEffectiveSelection,
            showAppAlert,
            showAppConfirm,
            logAction,
            callApp,
            formatBytes,
            fakeT,
            loadPanel
        );
        assert.ok(confirmedMessage.includes('çöp kutusuna taşınacak'), `Local default delete must state çöp kutusuna taşınacak: ${confirmedMessage}`);
    }

    // 5B: GDrive source (trash warning, dangerous: true)
    {
        let confirmedMessage = '';
        let confirmedOptions = null;
        const ncState = {
            activePanelId: 'right',
            isDeleting: false,
            panels: {
                right: {
                    source: 'gdrive',
                    currentPath: 'root',
                    selectedItems: new Set(['folder123']),
                },
            },
        };
        const getEffectiveSelection = () => ['folder123'];
        const showAppAlert = () => {};
        const showAppConfirm = async (msg, title, options) => {
            confirmedMessage = msg;
            confirmedOptions = options;
            return true;
        };
        const logAction = () => {};
        const callApp = async (cmd) => {
            if (cmd === 'NCDeleteSummary') {
                return {
                    hasNonEmpty: true,
                    totalFiles: 8,
                    totalDirs: 2,
                    totalBytes: 2048,
                    truncated: false,
                    items: [
                        { name: 'Belgeler', path: 'folder123', isDir: true, files: 8, dirs: 2, bytes: 2048, nonEmpty: true },
                    ],
                };
            }
            if (cmd === 'NCDelete') return;
        };
        const loadPanel = () => {};

        await performDeleteFn(
            ncState,
            getEffectiveSelection,
            showAppAlert,
            showAppConfirm,
            logAction,
            callApp,
            formatBytes,
            fakeT,
            loadPanel
        );

        assert.ok(confirmedOptions && confirmedOptions.dangerous === true, 'GDrive non-empty folder deletion MUST have dangerous: true');
        assert.ok(confirmedMessage.includes('Belgeler'), `Message must include folder name 'Belgeler': ${confirmedMessage}`);
        assert.ok(confirmedMessage.includes('8 dosya'), `Message must include file count: ${confirmedMessage}`);
        assert.ok(confirmedMessage.includes('çöp kutusuna taşınacak'), `GDrive delete must state çöp kutusuna taşınacak: ${confirmedMessage}`);
    }
}
console.log('✅ Suite 5 passed: Scenario 2 verified.');

// =========================================================================
// SUITE 6: Scenario 3 - Multi Selection + Truncated
// =========================================================================
console.log('\n--- Suite 6: Scenario 3 - Multi Selection + Truncated ---');
{
    const performDeleteFn = createPerformDelete();

    let confirmedMessage = '';
    let confirmedOptions = null;
    const ncState = {
        activePanelId: 'left',
        isDeleting: false,
        panels: {
            left: {
                source: 'local',
                currentPath: '/home/user',
                selectedItems: new Set(['/home/user/dirA', '/home/user/dirB', '/home/user/notes.txt']),
            },
        },
    };
    const getEffectiveSelection = () => ['/home/user/dirA', '/home/user/dirB', '/home/user/notes.txt'];
    const showAppAlert = () => {};
    const showAppConfirm = async (msg, title, options) => {
        confirmedMessage = msg;
        confirmedOptions = options;
        return true;
    };
    const logAction = () => {};
    const callApp = async (cmd) => {
        if (cmd === 'NCDeleteSummary') {
            return {
                hasNonEmpty: true,
                totalFiles: 10000,
                totalDirs: 500,
                totalBytes: 5368709120, // 5 GB
                truncated: true, // Truncated!
                items: [
                    { name: 'dirA', path: '/home/user/dirA', isDir: true, files: 8000, dirs: 400, bytes: 4000000000, nonEmpty: true },
                    { name: 'dirB', path: '/home/user/dirB', isDir: true, files: 2000, dirs: 100, bytes: 1368709120, nonEmpty: true },
                    { name: 'notes.txt', path: '/home/user/notes.txt', isDir: false, files: 0, dirs: 0, bytes: 0, nonEmpty: false },
                ],
            };
        }
        if (cmd === 'NCDelete') return;
    };
    const loadPanel = () => {};

    await performDeleteFn(
        ncState,
        getEffectiveSelection,
        showAppAlert,
        showAppConfirm,
        logAction,
        callApp,
        formatBytes,
        fakeT,
        loadPanel,
        { permanent: true }
    );

    assert.ok(confirmedOptions && confirmedOptions.dangerous === true, 'Multi non-empty selection MUST have dangerous: true');
    assert.ok(confirmedMessage.includes('3 öğe seçildi'), `Must include 3 items selected: ${confirmedMessage}`);
    assert.ok(confirmedMessage.includes('2 klasör dolu'), `Must include 2 non-empty folders: ${confirmedMessage}`);
    assert.ok(confirmedMessage.includes('10000+ dosya'), `Truncated files must have + sign: ${confirmedMessage}`);
    assert.ok(confirmedMessage.includes('500+ alt klasör'), `Truncated dirs must have + sign: ${confirmedMessage}`);
    assert.ok(confirmedMessage.includes('5 GB+'), `Truncated size must have + sign: ${confirmedMessage}`);
    assert.ok(confirmedMessage.includes('KALICI olarak silinecek'), `Must mention KALICI: ${confirmedMessage}`);
}
console.log('✅ Suite 6 passed: Scenario 3 verified.');

// =========================================================================
// SUITE 7: Scenario 4 - NCDeleteSummary Failure (Safe Fallback)
// =========================================================================
console.log('\n--- Suite 7: Scenario 4 - NCDeleteSummary Failure ---');
{
    const performDeleteFn = createPerformDelete();

    let confirmedMessage = '';
    let confirmedOptions = null;
    let logActionCalls = [];
    const ncState = {
        activePanelId: 'left',
        isDeleting: false,
        panels: {
            left: {
                source: 'local',
                currentPath: '/home/user',
                selectedItems: new Set(['/home/user/mysteriousDir']),
            },
        },
    };
    const getEffectiveSelection = () => ['/home/user/mysteriousDir'];
    const showAppAlert = () => {};
    const showAppConfirm = async (msg, title, options) => {
        confirmedMessage = msg;
        confirmedOptions = options;
        return true;
    };
    const logAction = (level, msg) => { logActionCalls.push({ level, msg }); };
    const callApp = async (cmd) => {
        if (cmd === 'NCDeleteSummary') {
            throw new Error('Permission denied scanning directory');
        }
        if (cmd === 'NCDelete') return;
    };
    const loadPanel = () => {};

    await performDeleteFn(
        ncState,
        getEffectiveSelection,
        showAppAlert,
        showAppConfirm,
        logAction,
        callApp,
        formatBytes,
        fakeT,
        loadPanel
    );

    // Verified scanning indicator logged
    assert.ok(logActionCalls.some(l => l.msg.includes('Klasör içeriği denetleniyor')), 'Must log scanning action');

    // Verified safe fallback message and dangerous styling
    assert.ok(confirmedOptions && confirmedOptions.dangerous === true, 'Summary failure MUST fallback to dangerous: true');
    assert.ok(confirmedMessage.includes('tam olarak denetlenemedi'), `Must use fallback summary failed text: ${confirmedMessage}`);
    assert.ok(confirmedMessage.includes('1 öğe'), `Must report item count: ${confirmedMessage}`);
    assert.equal(ncState.isDeleting, false, 'isDeleting must be reset to false');
}
console.log('✅ Suite 7 passed: Scenario 4 verified.');

// =========================================================================
// SUITE 8: Protected System Path Error Handling
// =========================================================================
console.log('\n--- Suite 8: Protected System Path Error ---');
{
    const performDeleteFn = createPerformDelete();

    let alertMessage = '';
    let alertTitle = '';
    const ncState = {
        activePanelId: 'left',
        isDeleting: false,
        panels: {
            left: {
                source: 'local',
                currentPath: '/',
                selectedItems: new Set(['/etc']),
            },
        },
    };
    const getEffectiveSelection = () => ['/etc'];
    const showAppAlert = (msg, title) => {
        alertMessage = msg;
        alertTitle = title;
    };
    const showAppConfirm = async () => true;
    const logAction = () => {};
    const callApp = async (cmd) => {
        if (cmd === 'NCDeleteSummary') {
            return { hasNonEmpty: true, totalFiles: 50, totalDirs: 10, totalBytes: 50000, truncated: false };
        }
        if (cmd === 'NCDelete') {
            throw new Error('korunan sistem klasörü silinemez: /etc');
        }
    };
    const loadPanel = () => {};

    await performDeleteFn(
        ncState,
        getEffectiveSelection,
        showAppAlert,
        showAppConfirm,
        logAction,
        callApp,
        formatBytes,
        fakeT,
        loadPanel
    );

    assert.ok(alertMessage.includes('Korunan sistem klasörü silinemez'), `Alert must use nc_delete_protected_path translation: ${alertMessage}`);
    assert.ok(alertMessage.includes('/etc'), `Alert must display the protected path: ${alertMessage}`);
    assert.equal(ncState.isDeleting, false, 'isDeleting must be reset');
}
console.log('✅ Suite 8 passed: Protected system path handling verified.');

// =========================================================================
// SUITE 9: Ready F9 diff list takes over / warns
// =========================================================================
console.log('\n--- Suite 9: Diff List Mode ---');
{
    const performDeleteFn = createPerformDelete();
    const run = async (options, confirmAnswer) => {
        const calls = { backend: [], diff: [], confirms: [] };
        const ncState = {
            activePanelId: 'left',
            isDeleting: false,
            panels: { left: { source: 'local', currentPath: '/home/user', selectedItems: new Set(['/home/user/dir']) } },
        };
        await performDeleteFn(
            ncState,
            () => ['/home/user/dir'],
            () => {},
            async (msg) => { calls.confirms.push(msg); return confirmAnswer; },
            () => {},
            async (cmd) => { calls.backend.push(cmd); return { hasNonEmpty: false }; },
            formatBytes,
            fakeT,
            () => {},
            options,
            {
                diffOperationSide: () => 'left',
                tryDiffOperation: async (op) => { calls.diff.push(op); return true; },
            }
        );
        return calls;
    };

    // Plain delete is handled by the diff list: no legacy backend call.
    const queued = await run({}, true);
    assert.deepEqual(queued.diff, ['delete']);
    assert.deepEqual(queued.backend, [], 'diff-list delete must not fall through to the legacy delete');

    // Shift+Del ignores the diff list, so declining its warning deletes nothing.
    const declined = await run({ permanent: true }, false);
    assert.equal(declined.confirms.length, 1);
    assert.deepEqual(declined.diff, []);
    assert.deepEqual(declined.backend, [], 'declined Shift+Del warning must not delete');

    // Accepted Shift+Del stays on the legacy permanent delete.
    const accepted = await run({ permanent: true }, true);
    assert.deepEqual(accepted.diff, [], 'Shift+Del must not be queued through the diff list');
    assert.ok(accepted.backend.includes('NCDeletePermanent'), `Shift+Del must call the backend: ${accepted.backend}`);
}
console.log('✅ Suite 9 passed: Diff list mode verified.');

console.log('\n=======================================================');
console.log('🎉 ALL NON-EMPTY DELETE FRONTEND TESTS PASSED (9/9)!');
console.log('=======================================================');
