// frontend/test_phase3_regression.mjs
// Comprehensive Regression Test Suite for Phase 3 UI/UX logic

import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { normalizeTr, matchWildcard } from './src/modules/filterUtils.js';
import {
    formatDisplayName,
    fitDisplayNameToWidth,
    setProgressFileText,
    formatFileSize,
    formatBytesProgress,
    escapeHtml,
    state
} from './src/modules/state.js';
import {
    formatCloudSourceLabel,
    getProviderIdForSource,
    getProviderMeta,
    isCloudProvider
} from './src/modules/sourceIdentity.js';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const rootDir = path.resolve(__dirname, '..');

console.log('🧪 Running Phase 3 Frontend Regression Tests...\n');

// =========================================================================
// TEST SUITE 1: filterUtils.js - Turkish Case-Insensitive Normalization
// =========================================================================
console.log('--- Suite 1: Turkish String Normalization ---');

assert.equal(normalizeTr('İSTANBUL'), 'istanbul', 'İ must convert to i in Turkish');
assert.equal(normalizeTr('IĞDIR'), 'ığdır', 'I must convert to ı and Ğ to ğ');
assert.equal(normalizeTr('Ömer Şentürk Çankaya'), 'ömer şentürk çankaya', 'Turkish special characters must lowercase properly');
assert.equal(normalizeTr('  Test String  '), 'test string', 'Trim and lowercase');
assert.equal(normalizeTr(''), '', 'Empty string returns empty');
assert.equal(normalizeTr(null), '', 'Null returns empty string');
assert.equal(normalizeTr(undefined), '', 'Undefined returns empty string');

console.log('✅ Suite 1 passed: Turkish string normalization verified.');

// =========================================================================
// TEST SUITE 2: state.js - Formatting Helpers
// =========================================================================
console.log('\n--- Suite 2: Display & File Formatting Helpers ---');

// formatDisplayName
const shortName = 'dosya.txt';
assert.equal(formatDisplayName(shortName, 20), 'dosya.txt', 'Short name must remain unchanged');

const longName = 'cok_uzun_bir_dosya_adi_raporu_2026_guncel_revize.pdf';
const formattedLong = formatDisplayName(longName, 25);
assert.ok(formattedLong.includes('...'), 'Long name must be truncated with ellipsis');
assert.ok(formattedLong.length <= 25, `Length ${formattedLong.length} must be <= 25`);

// fitDisplayNameToWidth (Node mock/fallback behavior)
assert.equal(fitDisplayNameToWidth('test.txt', 100), 'test.txt', 'fitDisplayNameToWidth returns original text when sufficient');

// setProgressFileText
const mockElement = { textContent: '', title: '', dataset: {} };
setProgressFileText(mockElement, 'belge_arsivi.zip');
assert.equal(mockElement.textContent, 'belge_arsivi.zip', 'Full text set correctly when space allows');
assert.equal(mockElement.title, 'belge_arsivi.zip', 'Title attribute set for tooltip');

setProgressFileText(mockElement, 'surucu_raporu.pdf', '🔍 Taranıyor:');
assert.equal(mockElement.textContent, '🔍 Taranıyor: surucu_raporu.pdf', 'Prefix included correctly');
assert.equal(mockElement.title, '🔍 Taranıyor: surucu_raporu.pdf', 'Title includes prefix and full name');

// formatFileSize
assert.equal(formatFileSize(0), '0 B', '0 bytes formatted as 0 B');
assert.equal(formatFileSize(1024), '1 KB', '1024 bytes formatted as 1 KB');
assert.equal(formatFileSize(1048576), '1 MB', '1048576 bytes formatted as 1 MB');
assert.equal(formatFileSize(1073741824), '1 GB', '1073741824 bytes formatted as 1 GB');

// formatBytesProgress
const progress = formatBytesProgress(52428800, 104857600); // 50MB / 100MB
assert.ok(progress.includes('50,00 MB'), 'Progress should contain 50,00 MB');
assert.ok(progress.includes('100,00 MB'), 'Progress should contain 100,00 MB');

console.log('✅ Suite 2 passed: Formatting helpers verified.');

// =========================================================================
// TEST SUITE 3: Download Target Basket State Management
// =========================================================================
console.log('\n--- Suite 3: Download Targets Basket State Logic ---');

// Verify state has downloadSelectedTargets initialized
assert.ok(typeof state.downloadSelectedTargets === 'object', 'downloadSelectedTargets must be an object');

// Test adding items to basket
state.downloadSelectedTargets['drive_id_1'] = {
    id: 'drive_id_1',
    name: 'Klasör A',
    is_folder: true,
    size: 0,
    mime_type: 'application/vnd.google-apps.folder'
};

state.downloadSelectedTargets['drive_id_2'] = {
    id: 'drive_id_2',
    name: 'dosya.pdf',
    is_folder: false,
    size: 2048,
    mime_type: 'application/pdf'
};

assert.equal(Object.keys(state.downloadSelectedTargets).length, 2, 'Should have 2 targets in basket');
assert.ok(state.downloadSelectedTargets['drive_id_1'].is_folder, 'Item 1 is folder');
assert.ok(!state.downloadSelectedTargets['drive_id_2'].is_folder, 'Item 2 is file');

// Test removal
delete state.downloadSelectedTargets['drive_id_1'];
assert.equal(Object.keys(state.downloadSelectedTargets).length, 1, 'Should have 1 target after deletion');
assert.equal(state.downloadSelectedTargets['drive_id_2'].name, 'dosya.pdf');

// Test hierarchical deduplication: if parent folder is selected, child should not be added as a separate target
state.downloadSelectedTargets = {};
state.downloadSelectedTargets['parent_folder_id'] = {
    id: 'parent_folder_id',
    name: 'Ana Klasor',
    is_folder: true,
    size: 0,
    mime_type: 'application/vnd.google-apps.folder'
};
// Simulating child node check logic: if an ancestor is selected, do not add child to targets
const isAncestorSelected = (childId, ancestorIds) => ancestorIds.some(aid => !!state.downloadSelectedTargets[aid]);
assert.ok(isAncestorSelected('child_id_1', ['parent_folder_id']), 'Ancestor should be detected as selected');
assert.equal(Object.keys(state.downloadSelectedTargets).length, 1, 'Only parent should be in targets');

// Test hierarchical multi-level nested deselection & topmost checked node logic
const treeNodes = [
    { id: 'root', parentId: null, checked: true, isRoot: true },
    { id: 'folder_a', parentId: 'root', checked: false, isFolder: true },
    { id: 'subfolder_b', parentId: 'folder_a', checked: false, isFolder: true },
    { id: 'file_1', parentId: 'subfolder_b', checked: false, isFolder: false },
    { id: 'file_2', parentId: 'subfolder_b', checked: true, isFolder: false },
    { id: 'file_3', parentId: 'folder_a', checked: true, isFolder: false }
];

function computeTopmostTargets(nodes) {
    const nodeMap = new Map(nodes.map(n => [n.id, n]));
    const targets = {};
    nodes.forEach(n => {
        if (n.isRoot || !n.checked) return;
        let p = nodeMap.get(n.parentId);
        let isParentChecked = false;
        while (p && !p.isRoot) {
            if (p.checked) {
                isParentChecked = true;
                break;
            }
            p = nodeMap.get(p.parentId);
        }
        if (!isParentChecked) {
            targets[n.id] = n;
        }
    });
    return targets;
}

const targetsAfterDeselectingFile1 = computeTopmostTargets(treeNodes);
assert.ok(targetsAfterDeselectingFile1['file_2'], 'file_2 must be promoted as topmost target');
assert.ok(targetsAfterDeselectingFile1['file_3'], 'file_3 must be promoted as topmost target');
assert.ok(!targetsAfterDeselectingFile1['folder_a'], 'folder_a must not be in targets when incomplete');
assert.ok(!targetsAfterDeselectingFile1['subfolder_b'], 'subfolder_b must not be in targets when incomplete');
assert.equal(Object.keys(targetsAfterDeselectingFile1).length, 2, 'Exactly 2 promoted targets');

// Test re-promotion when file_1 is checked back
treeNodes.find(n => n.id === 'file_1').checked = true;
treeNodes.find(n => n.id === 'subfolder_b').checked = true;
treeNodes.find(n => n.id === 'folder_a').checked = true;

const targetsAfterRechecking = computeTopmostTargets(treeNodes);
assert.ok(targetsAfterRechecking['folder_a'], 'folder_a must be the single re-promoted target');
assert.ok(!targetsAfterRechecking['file_1'], 'children must not be separate targets');
assert.ok(!targetsAfterRechecking['file_2'], 'children must not be separate targets');
assert.ok(!targetsAfterRechecking['file_3'], 'children must not be separate targets');
assert.ok(!targetsAfterRechecking['subfolder_b'], 'subfolder must be encompassed by folder_a');
assert.equal(Object.keys(targetsAfterRechecking).length, 1, 'Only parent folder_a is in targets');

// Clean up
state.downloadSelectedTargets = {};
assert.equal(Object.keys(state.downloadSelectedTargets).length, 0, 'Basket should be empty');

console.log('✅ Suite 3 passed: Basket state management, hierarchical and multi-level nested target logic verified.');

// =========================================================================
// TEST SUITE 4: i18n Localization Integrity & Parity
// =========================================================================
console.log('\n--- Suite 4: i18n Dictionary Parity Across All 9 Languages ---');

const supportedLangs = ['tr', 'en', 'de', 'es', 'fr', 'ru', 'ar', 'el', 'fa'];
const trPath = path.join(rootDir, 'lang', 'lang_tr.json');
assert.ok(fs.existsSync(trPath), 'lang_tr.json must exist');
const trDict = JSON.parse(fs.readFileSync(trPath, 'utf8'));
const trKeys = Object.keys(trDict);

for (const lang of supportedLangs) {
    const langPath = path.join(rootDir, 'lang', `lang_${lang}.json`);
    assert.ok(fs.existsSync(langPath), `lang_${lang}.json must exist`);
    const langDict = JSON.parse(fs.readFileSync(langPath, 'utf8'));
    const langKeys = Object.keys(langDict);

    // Phase 3 required keys
    const phase3RequiredKeys = [
        'panel_header_download_list',
        'msg_no_download_targets',
        'drop_zone_title',
        'drop_zone_subtitle',
        'log_items_dropped',
        'label_concurrent_workers',
        'label_max_speed',
        'panel_header_upload_list'
    ];

    for (const key of phase3RequiredKeys) {
        assert.ok(langKeys.includes(key), `Key '${key}' must exist in lang_${lang}.json`);
    }

    const missingInLang = trKeys.filter(k => !langKeys.includes(k));
    assert.deepEqual(missingInLang, [], `All TR keys must exist in lang_${lang}.json: missing [${missingInLang.join(', ')}]`);
}

console.log(`✅ Suite 4 passed: All ${supportedLangs.length} language dictionaries (${trKeys.length} keys each) are 100% symmetric.`);

// =========================================================================
// TEST SUITE 5: state.js - escapeHtml XSS Sanitization
// =========================================================================
console.log('\n--- Suite 5: HTML Escaping (XSS Prevention) ---');

assert.equal(escapeHtml('<script>alert(1)</script>'), '&lt;script&gt;alert(1)&lt;/script&gt;', 'Script tags must be escaped');
assert.equal(escapeHtml('<img src=x onerror=alert(1)>'), '&lt;img src=x onerror=alert(1)&gt;', 'Image onerror payload must be escaped');
assert.equal(escapeHtml('Normal File Name.txt'), 'Normal File Name.txt', 'Normal text must remain unchanged');
assert.equal(escapeHtml('"quoted" & \'single\''), '&quot;quoted&quot; &amp; &#39;single&#39;', 'Quotes and ampersands must be escaped');
assert.equal(escapeHtml(null), '', 'Null must return empty string');
assert.equal(escapeHtml(undefined), '', 'Undefined must return empty string');

console.log('✅ Suite 5 passed: escapeHtml correctly neutralizes HTML and quotes.');

// =========================================================================
// TEST SUITE 6: Responsive UI, Splitter & Log Resize Contract
// =========================================================================
console.log('\n--- Suite 6: Responsive UI, Splitter & Log Resize Contract ---');

const indexHtmlPath = path.join(__dirname, 'index.html');
assert.ok(fs.existsSync(indexHtmlPath), 'index.html must exist');
const indexHtml = fs.readFileSync(indexHtmlPath, 'utf8');

// 1. Top Splitter Drag Handle
assert.ok(indexHtml.includes('id="log-resizer-handle"'), 'log-resizer-handle element must exist in index.html');
assert.ok(indexHtml.includes('class="resizer-grip-line"'), 'resizer-grip-line must exist inside splitter');

// 2. Quick Resize Buttons
assert.ok(indexHtml.includes('id="btn-log-compact"'), 'btn-log-compact button must exist');
assert.ok(indexHtml.includes('id="btn-log-expand"'), 'btn-log-expand button must exist');
assert.ok(indexHtml.includes('id="btn-log-maximize"'), 'btn-log-maximize button must exist');

// 3. Compact Slider & Control Layout
assert.ok(indexHtml.includes('shared-controls-row'), 'shared-controls-row layout container must exist');
assert.ok(indexHtml.includes('slider-group-compact'), 'slider-group-compact must exist for workers & speed');

// 4. Compact Progress Rows (Buttons stacked on left)
assert.ok(indexHtml.includes('progress-section-row'), 'progress-section-row must exist for download & upload');
assert.ok(indexHtml.includes('progress-ctrl-col'), 'progress-ctrl-col must exist for stacked buttons');
assert.ok(indexHtml.includes('btn-compact'), 'btn-compact class must be applied to control buttons');

// 5. CSS Rules Verification
const styleCssPath = path.join(__dirname, 'src', 'style.css');
assert.ok(fs.existsSync(styleCssPath), 'style.css must exist');
const styleCss = fs.readFileSync(styleCssPath, 'utf8');

assert.ok(styleCss.includes('.log-resizer-handle'), '.log-resizer-handle CSS rule must exist');
assert.ok(styleCss.includes('cursor: ns-resize'), 'Splitter must have cursor: ns-resize');
assert.ok(styleCss.includes('.btn-log-size'), '.btn-log-size CSS rule must exist');
assert.ok(styleCss.includes('.progress-section-row'), '.progress-section-row CSS rule must exist');
assert.ok(styleCss.includes('.selected-paths-card'), '.selected-paths-card CSS rule must exist');
assert.ok(styleCss.includes('resize: vertical'), 'Target cards must have vertical resizability');

// 7. Progress Dismissibility Contract
assert.ok(indexHtml.includes('id="btn-close-download-progress"'), 'btn-close-download-progress must exist in index.html');
assert.ok(indexHtml.includes('id="btn-close-upload-progress"'), 'btn-close-upload-progress must exist in index.html');
assert.ok(indexHtml.includes('id="btn-close-gmail-progress"'), 'btn-close-gmail-progress must exist in index.html');
assert.ok(styleCss.includes('.btn-close-progress'), '.btn-close-progress CSS rule must exist');

const mainJsPath = path.join(__dirname, 'src', 'main.js');
assert.ok(fs.existsSync(mainJsPath), 'main.js must exist');
const mainJs = fs.readFileSync(mainJsPath, 'utf8');
assert.ok(mainJs.includes('checkAndHideProgressCard'), 'checkAndHideProgressCard function must exist in main.js');

console.log('✅ Suite 6 passed: All UI updates, splitter handle, sliders, resize and progress dismiss contracts verified.');

// =========================================================================
// TEST SUITE 7: Compare Tab on the Shared Diff Engine Contract (Task 12)
// =========================================================================
console.log('\n--- Suite 7: Compare Tab on the Shared Diff Engine Contract ---');

const tabCompareJsPath = path.join(__dirname, 'src', 'modules', 'tabCompare.js');
assert.ok(fs.existsSync(tabCompareJsPath), 'tabCompare.js must exist');
const tabCompareJs = fs.readFileSync(tabCompareJsPath, 'utf8');

// The old Local↔Drive engines are gone from the whole frontend (Go side: Task 14).
const srcDir = path.join(__dirname, 'src');
const walkJs = (dir) => fs.readdirSync(dir, { withFileTypes: true }).flatMap((d) => (
    d.isDirectory() ? walkJs(path.join(dir, d.name)) : (d.name.endsWith('.js') ? [path.join(dir, d.name)] : [])
));
for (const f of walkJs(srcDir)) {
    const src = fs.readFileSync(f, 'utf8');
    assert.ok(!/\b(SyncCompareUpload|SyncCompareDownload|CompareFolders)\b/.test(src),
        `${path.relative(__dirname, f)} must not call SyncCompareUpload / SyncCompareDownload / CompareFolders`);
}
assert.ok(!tabCompareJs.includes('btnStartUpload.click()'), 'tabCompare.js must NOT fake clicks on manual upload button');

// Same backend as NC F9; jobs go to the NC queue through the shared confirm dialog.
assert.ok(/from '\.\/diffList\.js'/.test(tabCompareJs), 'tabCompare.js must use the shared diff list module');
assert.ok(tabCompareJs.includes('runDiffCompare('), 'Compare must run the shared diff compare');
assert.ok(tabCompareJs.includes('onDiffChanged('), 'Compare must follow the active DiffSet (also from NC F9)');
assert.ok(/openDiffJobDialog\(\{[\s\S]*?allowLegacy:\s*false/.test(tabCompareJs), 'Compare actions must open the shared dialog without the legacy option');
assert.ok(/NCDiffItems\(/.test(tabCompareJs) && /PAGE_SIZE\s*=\s*500\b/.test(tabCompareJs), 'Compare list must page NCDiffItems by 500');
assert.ok(!/innerHTML[^;\n]*rel_path/.test(tabCompareJs), 'Diff rows must not put item names into innerHTML');
assert.ok(tabCompareJs.includes("'diff_content_verify'"), 'Content verify must share localStorage diff_content_verify with NC F9');
assert.ok(/buildSourceOptionsHtml\(\{\s*includeAddNew:\s*false\s*\}\)/.test(tabCompareJs), 'Compare must fill its source pickers from the NC source list');
for (const [id, op, side] of [
    ['btn-cmp-copy-lr', 'copy', 'left'], ['btn-cmp-copy-rl', 'copy', 'right'],
    ['btn-cmp-move-lr', 'move', 'left'], ['btn-cmp-move-rl', 'move', 'right'],
    ['btn-cmp-delete-left', 'delete', 'left'], ['btn-cmp-delete-right', 'delete', 'right'],
    ['btn-cmp-sync', 'sync', 'left']
]) {
    const tag = (indexHtml.match(new RegExp(`<button[^>]*\\bid="${id}"[^>]*>`)) || [])[0] || '';
    assert.ok(tag, `index.html must have compare action button #${id}`);
    assert.ok(tag.includes(`data-op="${op}"`) && tag.includes(`data-side="${side}"`), `#${id} must carry data-op="${op}" data-side="${side}"`);
}
for (const id of ['compare-left-source', 'compare-right-source', 'compare-left-path-input', 'compare-right-path-input',
    'btn-compare-swap', 'compare-content-verify', 'btn-compare-load-more', 'btn-compare-dedup-drive', 'btn-clear-compare', 'btn-run-compare']) {
    assert.ok(indexHtml.includes(`id="${id}"`), `index.html must include ${id}`);
}
assert.ok(tabCompareJs.includes('export function clearCompareScreen()'), 'tabCompare.js must export clearCompareScreen');
assert.ok(tabCompareJs.includes('clearCompareScreen();'), 'btnClearCompare must call clearCompareScreen');

console.log('✅ Suite 7 passed: Compare tab shared diff engine contract verified.');

// =========================================================================
// TEST SUITE 8: NCommander F9 Deep Comparison & Compare Tab Alignment Contract
// =========================================================================
console.log('\n--- Suite 8: NCommander F9 Deep Comparison & Alignment Contract ---');

const tabNCommanderJsPath = path.join(__dirname, 'src', 'modules', 'tabNCommander.js');
assert.ok(fs.existsSync(tabNCommanderJsPath), 'tabNCommander.js must exist');
const tabNCommanderJs = fs.readFileSync(tabNCommanderJsPath, 'utf8');

// Task 11: F9 compares recursively into the shared diff list (diffList.js);
// the Compare tab follows that DiffSet itself (no hand-off from NC).
assert.ok(/from '\.\/diffList\.js'/.test(tabNCommanderJs), 'tabNCommander.js must use the shared diff list module');
assert.ok(tabNCommanderJs.includes('runDiffCompare('), 'F9 must run the shared recursive diff compare');
assert.ok(tabNCommanderJs.includes('cancelDiffCompare('), 'F9 / Esc must be able to cancel a running compare');
assert.ok(!/callApp\('NCCompare(Panels)?'/.test(tabNCommanderJs), 'tabNCommander.js must not call the old NCComparePanels / NCCompare');
assert.ok(!tabNCommanderJs.includes('renderCompareResults'), 'NC must not push results into the Compare tab by hand');
assert.ok(tabNCommanderJs.includes('isComparing'), 'tabNCommander.js must guard against concurrent comparison runs with isComparing');
for (const fn of ['performCopy', 'performMove', 'performDelete']) {
    const fm = tabNCommanderJs.match(new RegExp(`export async function ${fn}\\([^)]*\\)\\s*\\{([\\s\\S]*?)\\n\\}`));
    assert.ok(fm && fm[1].includes('tryDiffOperation('), `${fn} must offer the diff list confirm dialog inside a DiffSet root`);
}
// Shift+Del stays legacy (not diff-aware) but warns first inside a ready
// compared root: identical files are deleted permanently too.
{
    const fm = tabNCommanderJs.match(/export async function performDelete\([^)]*\)\s*\{([\s\S]*?)\n\}/);
    const body = fm ? fm[1] : '';
    const warnAt = body.indexOf("t('diff_shiftdel_warn'");
    assert.ok(warnAt >= 0, 'performDelete must warn before a Shift+Del inside a compared root (diff_shiftdel_warn)');
    assert.ok(/if \(requestedPermanent && diffOperationSide\(\)\)/.test(body), 'the Shift+Del warning is gated on a permanent delete inside a ready DiffSet root');
    assert.ok(warnAt < body.indexOf("callApp('NCDeleteSummary'"), 'the Shift+Del warning comes before the delete scan');
}

console.log('✅ Suite 8 passed: NCommander F9 deep comparison and alignment contract verified.');

// =========================================================================
// TEST SUITE 9: Compare History & Favorites Management Contract
// =========================================================================
console.log('\n--- Suite 9: Compare History & Favorites Management Contract ---');

assert.ok(indexHtml.includes('id="btn-compare-favorites"'), 'index.html must contain btn-compare-favorites');
assert.ok(indexHtml.includes('id="btn-compare-add-favorite"'), 'index.html must contain btn-compare-add-favorite');
assert.ok(indexHtml.includes('id="compare-history-dropdown"'), 'index.html must contain compare-history-dropdown');
assert.ok(indexHtml.includes('id="compare-favorites-modal"'), 'index.html must contain compare-favorites-modal');

assert.ok(tabCompareJs.includes('compare_history_pairs'), 'tabCompare.js must persist history in compare_history_pairs');
assert.ok(tabCompareJs.includes('compare_favorite_pairs'), 'tabCompare.js must persist favorites in compare_favorite_pairs');
assert.ok(tabCompareJs.includes('toggleCompareHistoryDropdown'), 'tabCompare.js must implement toggleCompareHistoryDropdown');
assert.ok(tabCompareJs.includes('openCompareFavoritesModal'), 'tabCompare.js must implement openCompareFavoritesModal');
assert.ok(tabCompareJs.includes('dblclick'), 'tabCompare.js must listen for dblclick events on compare path inputs');

console.log('✅ Suite 9 passed: Compare history & favorites management contract verified.');

// =========================================================================
// TEST SUITE 10: NCommander Smart Wildcard & Glob Matching
// =========================================================================
console.log('\n--- Suite 10: Smart Wildcard & Glob Matching ---');

// 1. Plain string (contains anywhere, no wildcard)
assert.equal(matchWildcard('mrb.txt', 'mrb'), true, 'mrb matches mrb.txt');
assert.equal(matchWildcard('ahmet_mrb_dosya.docx', 'mrb'), true, 'mrb matches substring in middle');
assert.equal(matchWildcard('proje_mrb.pdf', 'mrb'), true, 'mrb matches substring at end');
assert.equal(matchWildcard('fatura.xlsx', 'mrb'), false, 'mrb does not match fatura.xlsx');

// 2. Starts with wildcard: mrb*
assert.equal(matchWildcard('mrb.txt', 'mrb*'), true, 'mrb* matches mrb.txt');
assert.equal(matchWildcard('mrb_dosya.docx', 'mrb*'), true, 'mrb* matches mrb_dosya.docx');
assert.equal(matchWildcard('mrba.pdf', 'mrb*'), true, 'mrb* matches mrba.pdf');
assert.equal(matchWildcard('eski_mrb.txt', 'mrb*'), false, 'mrb* fails when mrb is not at start');

// 3. Ends with wildcard: *mrb
assert.equal(matchWildcard('eski_mrb', '*mrb'), true, '*mrb matches eski_mrb');
assert.equal(matchWildcard('test_mrb', '*mrb'), true, '*mrb matches test_mrb');
assert.equal(matchWildcard('mrb_yeni', '*mrb'), false, '*mrb fails when not at end');

// 4. Starts with and ends with: mrb*drm (matches basename or full name)
assert.equal(matchWildcard('mrb_drm.txt', 'mrb*drm'), true, 'mrb*drm matches mrb_drm.txt via basename');
assert.equal(matchWildcard('mrb_2024_haziran_drm.xlsx', 'mrb*drm'), true, 'mrb*drm matches mrb_2024_haziran_drm.xlsx via basename');
assert.equal(matchWildcard('mrb_drm', 'mrb*drm'), true, 'mrb*drm matches without extension');
assert.equal(matchWildcard('mrb_dosya.txt', 'mrb*drm'), false, 'mrb*drm fails when drm is missing');
assert.equal(matchWildcard('eski_mrb_drm.txt', 'mrb*drm'), false, 'mrb*drm fails when mrb is not at start');

// 5. Pattern with extension: mrb*.do*
assert.equal(matchWildcard('mrb.doc', 'mrb*.do*'), true, 'mrb*.do* matches mrb.doc');
assert.equal(matchWildcard('mrb_rapor.docx', 'mrb*.do*'), true, 'mrb*.do* matches mrb_rapor.docx');
assert.equal(matchWildcard('mrb_test.dotm', 'mrb*.do*'), true, 'mrb*.do* matches mrb_test.dotm');
assert.equal(matchWildcard('mrb.pdf', 'mrb*.do*'), false, 'mrb*.do* fails on .pdf');
assert.equal(matchWildcard('rapor.docx', 'mrb*.do*'), false, 'mrb*.do* fails when not starting with mrb');

// 6. Single character wildcard: ?
assert.equal(matchWildcard('mrb1.txt', 'mrb?'), true, 'mrb? matches mrb1 via basename');
assert.equal(matchWildcard('mrba.doc', 'mrb?'), true, 'mrb? matches mrba via basename');
assert.equal(matchWildcard('mrb.txt', 'mrb?'), false, 'mrb? fails on mrb (0 chars)');
assert.equal(matchWildcard('mrb12.txt', 'mrb?'), false, 'mrb? fails on mrb12 (2 chars)');

// 7. Turkish case-insensitivity
assert.equal(matchWildcard('İSTANBUL_RAPOR.TXT', 'istanbul*'), true, 'Turkish İ matches i');
assert.equal(matchWildcard('ığdır_belge.pdf', 'IĞDIR*'), true, 'Turkish I/ı matches');

console.log('✅ Suite 10 passed: Smart Wildcard & Glob Matching verified.');

// =========================================================================
// TEST SUITE 11: NCommander Single Unified Favorites & Frecency Contract
// =========================================================================
console.log('\n--- Suite 11: NCommander Single Unified Favorites & Frecency Contract ---');

// UI DOM Contract
assert.ok(indexHtml.includes('id="nc-favorites-quickpick"'), 'index.html must contain nc-favorites-quickpick modal');
assert.ok(indexHtml.includes('id="nc-favorites-manage-modal"'), 'index.html must contain nc-favorites-manage-modal');
assert.ok(indexHtml.includes('id="nc-fav-add-modal"'), 'index.html must contain nc-fav-add-modal');
assert.ok(indexHtml.includes('id="nc-ctx-favorites-menu"'), 'index.html must contain nc-ctx-favorites-menu');
assert.ok(!indexHtml.includes('id="nc-fav-tab-btn-left"'), 'index.html must NOT contain nc-fav-tab-btn-left (unified single list)');
assert.ok(!indexHtml.includes('id="nc-fav-tab-btn-right"'), 'index.html must NOT contain nc-fav-tab-btn-right (unified single list)');
assert.ok(indexHtml.includes('Ctrl+D'), 'index.html must display Ctrl+D shortcut badge for favorites');
assert.ok(indexHtml.includes('Ctrl+Shift+D'), 'index.html must display Ctrl+Shift+D shortcut badge on Favorilere Ekle');

// tabNCommander.js Logic Contract
assert.ok(tabNCommanderJs.includes('nc_favorites'), 'tabNCommander.js must use single unified nc_favorites localStorage key');
assert.ok(tabNCommanderJs.includes('getFavorites'), 'tabNCommander.js must export getFavorites');
assert.ok(tabNCommanderJs.includes('saveFavorites'), 'tabNCommander.js must export saveFavorites');
assert.ok(tabNCommanderJs.includes('sortFavorites'), 'tabNCommander.js must implement sortFavorites');
assert.ok(tabNCommanderJs.includes('openFavoritesQuickPick'), 'tabNCommander.js must export openFavoritesQuickPick');
assert.ok(tabNCommanderJs.includes('renderFavoritesSubmenu'), 'tabNCommander.js must export renderFavoritesSubmenu');
assert.ok(tabNCommanderJs.includes("e.shiftKey && (e.key === 'd' || e.key === 'D')"), 'tabNCommander.js must handle Ctrl+Shift+D for promptAddFavorite');

// Frecency Sorting Verification
function testSortFavorites(favList) {
    if (!Array.isArray(favList)) return [];
    return [...favList].sort((a, b) => {
        const hitA = Number(a.hitCount) || 0;
        const hitB = Number(b.hitCount) || 0;
        if (hitB !== hitA) return hitB - hitA;
        if (hitA === 0) return (Number(a.addedAt) || 0) - (Number(b.addedAt) || 0);
        return (Number(b.lastUsedAt) || 0) - (Number(a.lastUsedAt) || 0);
    });
}

const mockFavs = [
    { id: 'fav_old_unused', title: 'Old Unused', addedAt: 100, hitCount: 0 },
    { id: 'fav_new_unused', title: 'New Unused', addedAt: 500, hitCount: 0 },
    { id: 'fav_frequent', title: 'Frequently Used', addedAt: 200, hitCount: 10, lastUsedAt: 300 },
    { id: 'fav_recent_once', title: 'Used once recently', addedAt: 150, hitCount: 1, lastUsedAt: 800 },
    { id: 'fav_older_once', title: 'Used once earlier', addedAt: 120, hitCount: 1, lastUsedAt: 600 }
];

const sortedFavs = testSortFavorites(mockFavs);
// 1st: Frequently Used (hitCount = 10)
assert.equal(sortedFavs[0].id, 'fav_frequent', 'Most clicked favorite must be at top (hitCount: 10)');
// 2nd: Used once recently (lastUsedAt = 800)
assert.equal(sortedFavs[1].id, 'fav_recent_once', 'Recent used favorite must be above older used favorite with same hits');
// 3rd: Used once earlier (lastUsedAt = 600)
assert.equal(sortedFavs[2].id, 'fav_older_once', 'Older used favorite comes next');
// 4th: Oldest unused (addedAt = 100)
assert.equal(sortedFavs[3].id, 'fav_old_unused', 'Oldest unused favorite stays above newer unused');
// 5th: Newest unused stays at bottom (addedAt = 500)
assert.equal(sortedFavs[4].id, 'fav_new_unused', 'Newly added unclicked favorite must stay at the bottom');

console.log('✅ Suite 11 passed: NCommander single unified favorites & frecency contract verified.');

// =========================================================================
// TEST SUITE 12: NCommander Drive Buttons & getSourceDisplayName Contract
// =========================================================================
console.log('\n--- Suite 12: Drive Buttons Formatting & Source Display Names ---');

const tabNCJsPath = path.join(__dirname, 'src', 'modules', 'tabNCommander.js');
assert.ok(fs.existsSync(tabNCJsPath), 'tabNCommander.js must exist');
const tabNCCode = fs.readFileSync(tabNCJsPath, 'utf8');

const formatDriveButtonMatch = tabNCCode.match(/export function formatDriveButton\(drv\)\s*\{([\s\S]*?)\n\}/);
assert.ok(formatDriveButtonMatch, 'formatDriveButton function must be defined and exported in tabNCommander.js');
// The real module localizes drive names via i18n; here the Turkish fallback text is kept as-is.
const formatDriveButtonRaw = new Function('drv', 't', 'localizeDriveName', formatDriveButtonMatch[1]);
const formatDriveButton = (drv) => formatDriveButtonRaw(drv, (key, fallback) => fallback, (name) => name);

// 1. Windows drive
const winDrive = formatDriveButton({ full_path: 'C:\\Users\\test', name: 'C:\\' });
assert.equal(winDrive.btnText, 'C:', 'Windows drive letter must be 2 chars like C:');
assert.equal(winDrive.btnTitle, 'C:\\ (C:\\Users\\test)');

// 2. Linux root micro-label
const rootDrive = formatDriveButton({ full_path: '/', name: 'Kök Dizin (/)' });
assert.equal(rootDrive.btnText, '/', 'Linux root must display micro-label /');
assert.ok(rootDrive.btnTitle.includes('Kök Dizin'), 'Linux root tooltip must contain full name');

// 3. Linux home micro-label
const homeDrive = formatDriveButton({ full_path: '/home/user', name: 'Ev Dizini (user)', type_label: 'Kullanıcı Alanı' });
assert.equal(homeDrive.btnText, '~', 'Linux home must display micro-label ~');
assert.ok(homeDrive.btnTitle.includes('Ev Dizini') && homeDrive.btnTitle.includes('/home/user'), 'Linux home tooltip must contain full name and path');

// 4. Linux media / mnt (short, <= 8 chars)
const mediaDrive = formatDriveButton({ full_path: '/media/user/DATA', name: 'DATA (Bağlı Disk)' });
assert.equal(mediaDrive.btnText, 'DATA', 'Linux media drive short name must be kept as-is');

const mntDrive = formatDriveButton({ full_path: '/mnt/backup', name: 'backup (Bağlı Disk)' });
assert.equal(mntDrive.btnText, 'backup', 'Linux mnt drive short name must be kept as-is');

// 5. Linux media long name (> 8 chars) truncation to max 8 chars
const longMediaDrive = formatDriveButton({ full_path: '/media/user/MyPassportUltra', name: 'MyPassportUltra (Bağlı Disk)' });
assert.equal(longMediaDrive.btnText, 'MyPassp…', 'Linux media drive with > 8 chars must be truncated to max 8 chars with ellipsis');
assert.equal(longMediaDrive.btnText.length, 8, 'Truncated label must be exactly 8 chars');
assert.ok(longMediaDrive.btnTitle.includes('MyPassportUltra (Bağlı Disk)'), 'Tooltip must preserve full disk name');

// 5. Test Source Display Name logic
function testGetSourceDisplayName(sourceKey, gdriveAccounts = [], remoteProfiles = []) {
    if (!sourceKey) return '';
    const lower = sourceKey.toLowerCase();
    if (lower === 'local') return 'Yerel Disk';
    if (lower === 'gdrive') {
        if (Array.isArray(gdriveAccounts) && gdriveAccounts.length > 0) {
            const defAcc = gdriveAccounts.find(a => a.is_default) || gdriveAccounts[0];
            const label = defAcc.email || defAcc.display_name;
            return label ? `Google Drive: ${label}` : 'Google Drive';
        }
        return 'Google Drive';
    }
    if (lower.startsWith('gdrive:')) {
        const accId = sourceKey.substring(7);
        if (Array.isArray(gdriveAccounts)) {
            const found = gdriveAccounts.find(a => String(a?.id || '').toLowerCase() === accId.toLowerCase());
            if (found) {
                const label = found.email || found.display_name;
                if (label) return `Google Drive: ${label}`;
            }
        }
        return `Google Drive (${accId})`;
    }
    if (Array.isArray(remoteProfiles)) {
        const found = remoteProfiles.find(p => p && (p.id === sourceKey || String(p.id || '').toLowerCase() === sourceKey.toLowerCase()));
        if (found) return `[${(found.protocol || 'FTP').toUpperCase()}] ${found.name || found.host}`;
    }
    return sourceKey.toUpperCase();
}

const accounts = [
    { email: 'no_id@example.com' }, // malformed entry without id
    { id: 'ACC_1789258000000', email: 'user@example.com', display_name: 'Test User', is_default: true }
];
assert.equal(testGetSourceDisplayName('gdrive:ACC_1789258000000', accounts), 'Google Drive: user@example.com', 'gdrive:ACC_... must include provider and account');
assert.equal(testGetSourceDisplayName('GDRIVE:ACC_1789258000000', accounts), 'Google Drive: user@example.com', 'GDRIVE:ACC_... (uppercase) must include provider and account');
assert.equal(testGetSourceDisplayName('gdrive', accounts), 'Google Drive: user@example.com', 'gdrive generic must include provider and default account');
assert.equal(testGetSourceDisplayName('local', accounts), 'Yerel Disk', 'local must resolve to Yerel Disk');
assert.equal(testGetSourceDisplayName('gdrive:nonexistent', accounts), 'Google Drive (nonexistent)', 'missing account fallback');

// 6. Test sync-status reset regex / case normalization
const staleStatuses = [
    'Durum: Yükleme işlemi durduruldu.',
    'Durum: NCommander aktarımı tamamlandı',
    'DURUM: İŞLEM TAMAMLANDI',
    'Status: Sync stopped',
    'Durum: NCommander işlemi durduruldu'
];
staleStatuses.forEach(st => {
    const txt = st.toLowerCase();
    const shouldReset = txt.includes('durduruldu') || txt.includes('tamamlandı') || txt.includes('tamamlandi') || txt.includes('stopped') || txt.includes('completed');
    assert.ok(shouldReset, `Stale status '${st}' must be recognized as reset-eligible`);
});

// 7. Verify CSS Compactness & Header Rules
const currentStyleCss = fs.readFileSync(styleCssPath, 'utf8');

assert.ok(/\.nc-header-row-1\s*\{[^}]*height:\s*32px;/s.test(currentStyleCss), '.nc-header-row-1 must have fixed height: 32px');
assert.ok(/\.nc-header-row-1\s*\{[^}]*overflow:\s*hidden;/s.test(currentStyleCss), '.nc-header-row-1 must have overflow: hidden');
assert.ok(/\.nc-drive-buttons\s*\{[^}]*flex-wrap:\s*nowrap;/s.test(currentStyleCss), '.nc-drive-buttons must have flex-wrap: nowrap');
assert.ok(/\.nc-drive-buttons\s*\{[^}]*scrollbar-width:\s*none;/s.test(currentStyleCss), '.nc-drive-buttons must have scrollbar-width: none');
assert.ok(/\.nc-btn-drive\s*\{[^}]*max-width:\s*80px;/s.test(currentStyleCss), '.nc-btn-drive must have max-width: 80px');
assert.ok(/\.nc-source-select\s*\{[^}]*max-width:\s*190px;/s.test(currentStyleCss), '.nc-source-select must have max-width: 190px');
assert.ok(/\.nc-header-row-1\s*>\s*button\s*\{[^}]*flex-shrink:\s*0;/s.test(currentStyleCss), '.nc-header-row-1 > button must have flex-shrink: 0');
assert.ok(/@media\s*\(max-width:\s*1024px\)\s*\{[^}]*\.nc-source-select\s*\{[^}]*max-width:\s*110px;/s.test(currentStyleCss), '@media (max-width: 1024px) must limit .nc-source-select to max-width: 110px');

console.log('✅ Suite 12 passed: Drive buttons formatting and source display name contract verified.');

// =========================================================================
// TEST SUITE 13: High-Bandwidth Scaling, Piecewise Speed Sliders & 32-Worker Cap
// =========================================================================
console.log('\n--- Suite 13: High-Bandwidth Piecewise Sliders, Formatting & 32-Worker Cap ---');

const settingsJsPath = path.join(__dirname, 'src', 'modules', 'settings.js');
assert.ok(fs.existsSync(settingsJsPath), 'settings.js must exist');
const settingsCode = fs.readFileSync(settingsJsPath, 'utf8');

const sliderPosToSpeedMatch = settingsCode.match(/export function sliderPosToSpeedMBps\(pos\)\s*\{([\s\S]*?)\n\}/);
assert.ok(sliderPosToSpeedMatch, 'sliderPosToSpeedMBps function must be defined and exported in settings.js');
const sliderPosToSpeedMBps = new Function('pos', sliderPosToSpeedMatch[1]);

const speedMBpsToSliderMatch = settingsCode.match(/export function speedMBpsToSliderPos\(mbps\)\s*\{([\s\S]*?)\n\}/);
assert.ok(speedMBpsToSliderMatch, 'speedMBpsToSliderPos function must be defined and exported in settings.js');
const speedMBpsToSliderPos = new Function('mbps', speedMBpsToSliderMatch[1]);

const updateMaxSpeedDisplayMatch = settingsCode.match(/export function updateMaxSpeedDisplay\(mbps\)\s*\{([\s\S]*?)\n\}/);
assert.ok(updateMaxSpeedDisplayMatch, 'updateMaxSpeedDisplay function must be defined and exported in settings.js');
const updateMaxSpeedDisplay = new Function('mbps', 'document', 't', updateMaxSpeedDisplayMatch[1]);

// 1. Exact Piecewise Boundaries
assert.equal(sliderPosToSpeedMBps(0), 0, 'Slider pos 0 must be 0 MB/s (Unlimited)');
assert.equal(speedMBpsToSliderPos(0), 0, 'Speed 0 MB/s must be slider pos 0');

assert.equal(sliderPosToSpeedMBps(40), 100, 'Slider pos 40 must be 100 MB/s (Tier 1 upper boundary)');
assert.equal(speedMBpsToSliderPos(100), 40, 'Speed 100 MB/s must map back to slider pos 40');

assert.equal(sliderPosToSpeedMBps(76), 1000, 'Slider pos 76 must be 1000 MB/s (Tier 2 upper boundary)');
assert.equal(speedMBpsToSliderPos(1000), 76, 'Speed 1000 MB/s must map back to slider pos 76');

assert.equal(sliderPosToSpeedMBps(100), 10000, 'Slider pos 100 must be 10000 MB/s (Tier 3 upper boundary / 10 GB/s)');
assert.equal(speedMBpsToSliderPos(10000), 100, 'Speed 10000 MB/s must map back to slider pos 100');

// Clamping of out-of-range inputs
assert.equal(sliderPosToSpeedMBps(-10), 0, 'Negative slider pos clamps to 0');
assert.equal(speedMBpsToSliderPos(-50), 0, 'Negative speed clamps to pos 0');
assert.equal(speedMBpsToSliderPos(15000), 100, 'Speed > 10000 clamps to pos 100');

// 2. Full 100% Round-Trip Reversibility Across All Slider Positions (0..100)
for (let p = 0; p <= 100; p++) {
    const mbps = sliderPosToSpeedMBps(p);
    const roundTrip = speedMBpsToSliderPos(mbps);
    assert.equal(roundTrip, p, `Round-trip mismatch for pos ${p} (mapped to ${mbps} MB/s, got back ${roundTrip})`);
}

// 3. Intermediate Speed Verification in all three Tiers
// Tier 1: 1..40 -> 1..100 MB/s
assert.equal(sliderPosToSpeedMBps(20), 50, 'Pos 20 should yield 50 MB/s');
assert.equal(speedMBpsToSliderPos(50), 20, '50 MB/s should yield pos 20');

// Tier 2: 41..76 -> 125..1000 MB/s in 25 MB/s steps
assert.equal(sliderPosToSpeedMBps(44), 200, 'Pos 44 should yield 200 MB/s');
assert.equal(speedMBpsToSliderPos(200), 44, '200 MB/s should yield pos 44');
assert.equal(sliderPosToSpeedMBps(56), 500, 'Pos 56 should yield 500 MB/s');
assert.equal(speedMBpsToSliderPos(500), 56, '500 MB/s should yield pos 56');

// Tier 3: 77..100 -> 1000..10000 MB/s in 250 MB/s steps
assert.equal(sliderPosToSpeedMBps(84), 4000, 'Pos 84 should yield 4000 MB/s');
assert.equal(speedMBpsToSliderPos(4000), 84, '4000 MB/s should yield pos 84');
assert.equal(sliderPosToSpeedMBps(87), 5250, 'Pos 87 should yield 5250 MB/s');
assert.equal(speedMBpsToSliderPos(5250), 87, '5250 MB/s should yield pos 87');

// 4. updateMaxSpeedDisplay Formatting Checks
const mockSpeedEl = { textContent: '', style: {} };
const mockDoc = { getElementById: (id) => id === 'max-speed-val' ? mockSpeedEl : null };
const mockT = (k) => k === 'opt_speed_unlimited' ? 'Sınırsız' : '';

// 0 MB/s -> Sınırsız
updateMaxSpeedDisplay(0, mockDoc, mockT);
assert.equal(mockSpeedEl.textContent, 'Sınırsız', '0 MB/s displays Sınırsız');
assert.equal(mockSpeedEl.style.color, '#0d9488');

// Sub-1000 MB/s
updateMaxSpeedDisplay(50, mockDoc, mockT);
assert.equal(mockSpeedEl.textContent, '50 MB/s');

// 1000 MB/s -> 1000 MB/s (1 GB/s)
updateMaxSpeedDisplay(1000, mockDoc, mockT);
assert.equal(mockSpeedEl.textContent, '1000 MB/s (1 GB/s)', '1000 MB/s must format as 1000 MB/s (1 GB/s)');
assert.equal(mockSpeedEl.style.color, '#2563eb');

// 1500 MB/s -> 1500 MB/s (1.5 GB/s)
updateMaxSpeedDisplay(1500, mockDoc, mockT);
assert.equal(mockSpeedEl.textContent, '1500 MB/s (1.5 GB/s)', '1500 MB/s must format as 1500 MB/s (1.5 GB/s)');

// 10000 MB/s -> 10000 MB/s (10 GB/s)
updateMaxSpeedDisplay(10000, mockDoc, mockT);
assert.equal(mockSpeedEl.textContent, '10000 MB/s (10 GB/s)', '10000 MB/s must format as 10000 MB/s (10 GB/s)');

// 5. 32-Worker Upper Bound Verification
// In HTML input
assert.ok(indexHtml.includes('id="concurrent-workers-slider"'), 'concurrent-workers-slider must exist in index.html');
const workerSliderMatch = indexHtml.match(/<input[^>]*id="concurrent-workers-slider"[^>]*>/);
assert.ok(workerSliderMatch, 'concurrent-workers-slider tag found');
assert.ok(workerSliderMatch[0].includes('max="32"'), 'concurrent-workers-slider max attribute must be 32');
assert.ok(workerSliderMatch[0].includes('min="1"'), 'concurrent-workers-slider min attribute must be 1');

// In tabNCommander.js getWorkerCount logic
assert.ok(tabNCommanderJs.includes('val <= 32'), 'tabNCommander.js getWorkerCount must clamp workerCount to max 32');

// 6. getEffectiveMaxSpeedMBps Contract Verification
const getEffectiveMaxSpeedMatch = settingsCode.match(/export function getEffectiveMaxSpeedMBps\(\)\s*\{([\s\S]*?)\n\}/);
assert.ok(getEffectiveMaxSpeedMatch, 'getEffectiveMaxSpeedMBps function must be defined and exported in settings.js');
const getEffectiveMaxSpeedMBps = new Function('document', 'sliderPosToSpeedMBps', getEffectiveMaxSpeedMatch[1]);

// 6a. Element missing -> returns 0
const docNoEl = { getElementById: () => null };
assert.equal(getEffectiveMaxSpeedMBps(docNoEl, sliderPosToSpeedMBps), 0, 'Missing slider element must return 0 MB/s');

// 6b. Dataset mbps present and valid
const docWithDataset = {
    getElementById: (id) => id === 'max-speed-slider' ? {
        dataset: { mbps: '7500' },
        value: '93'
    } : null
};
assert.equal(getEffectiveMaxSpeedMBps(docWithDataset, sliderPosToSpeedMBps), 7500, 'dataset.mbps must take precedence when present');

// 6c. Dataset mbps > 10000 clamps to 10000
const docOver10000 = {
    getElementById: (id) => id === 'max-speed-slider' ? {
        dataset: { mbps: '15000' },
        value: '100'
    } : null
};
assert.equal(getEffectiveMaxSpeedMBps(docOver10000, sliderPosToSpeedMBps), 10000, 'dataset.mbps > 10000 must clamp to 10000 MB/s');

// 6d. Dataset mbps undefined -> falls back to sliderPosToSpeedMBps(slider.value)
const docFallback = {
    getElementById: (id) => id === 'max-speed-slider' ? {
        dataset: {},
        value: '40'
    } : null
};
assert.equal(getEffectiveMaxSpeedMBps(docFallback, sliderPosToSpeedMBps), 100, 'Undefined dataset.mbps must fall back to slider pos (pos 40 -> 100 MB/s)');

console.log('✅ Suite 13 passed: High-bandwidth piecewise sliders, formatting (1GB/s & 10GB/s) and 32-worker cap verified.');

// =========================================================================
// TEST SUITE 14: NCommander Persistent Queue Drawer, Circuit Breaker & Recovery Contract
// =========================================================================
console.log('\n--- Suite 14: NCommander Persistent Queue Drawer, Circuit Breaker & Recovery Contract ---');

// 1. DOM Elements Verification in frontend/index.html
const requiredDrawerElements = [
    'id="nc-queue-drawer"',
    'id="nc-queue-drawer-toggle"',
    'id="nc-queue-counter"',
    'id="nc-recovery-card"',
    'id="nc-circuit-breaker-banner"',
    'id="nc-circuit-breaker-resume-btn"',
    'id="nc-retry-failed-btn"'
];

for (const elId of requiredDrawerElements) {
    assert.ok(indexHtml.includes(elId), `frontend/index.html must contain element ${elId}`);
}

// 2. Keyboard Shortcut Contract
// Ctrl+J and Alt+Q must be mapped to queue drawer toggle
const hasCtrlJ = tabNCommanderJs.includes("e.key === 'j'") || tabNCommanderJs.includes("e.key === 'J'");
const hasAltQ = tabNCommanderJs.includes("e.key === 'q'") || tabNCommanderJs.includes("e.key === 'Q'");
assert.ok(hasCtrlJ && hasAltQ, 'tabNCommander.js must recognize Ctrl+J and Alt+Q for queue drawer');
assert.ok(tabNCommanderJs.includes('toggleQueueDrawer()'), 'tabNCommander.js must call toggleQueueDrawer on Ctrl+J / Alt+Q');

// F10 must strictly belong to theme modal, never drawer
const f10Case = tabNCommanderJs.match(/case\s+['"]F10['"]:[\s\S]*?break;/);
assert.ok(f10Case, 'F10 case block must exist in key handler');
assert.ok(f10Case[0].includes('openThemeModal'), 'F10 must open theme modal');
assert.ok(!f10Case[0].includes('toggleQueueDrawer'), 'F10 must NOT toggle queue drawer (reserved for theme switcher)');

// 3. Wails IPC Contract between tabNCommander.js and app.go
const appGoPath = path.join(rootDir, 'app.go');
assert.ok(fs.existsSync(appGoPath), 'app.go must exist at root directory');
const appGo = fs.readFileSync(appGoPath, 'utf8');

const requiredQueueApis = [
    'NCGetPendingJobs',
    'NCGetJobPreview',
    'NCCancelQueueJob',
    'NCCancelActiveJob',
    'NCCancelAllJobs',
    'NCReorderQueue',
    'NCClearUnfinishedJobs',
    'NCResumeUnfinishedJobs',
    'NCResumeCircuitBreaker',
    'NCGetFailedItems',
    'NCRetryFailedItems'
];

for (const api of requiredQueueApis) {
    assert.ok(
        appGo.includes(`func (a *App) ${api}`),
        `app.go must implement Wails IPC method func (a *App) ${api}`
    );
    assert.ok(
        tabNCommanderJs.includes(api),
        `tabNCommander.js must connect to and invoke IPC method ${api}`
    );
}

// 4. Conflict Policy Label Contract (formatConflictPolicy)
const formatConflictPolicyMatch = tabNCommanderJs.match(/export function formatConflictPolicy\(policy\)\s*\{([\s\S]*?)\n\}/);
assert.ok(formatConflictPolicyMatch, 'formatConflictPolicy must be exported from tabNCommander.js');
const formatConflictPolicy = new Function('policy', formatConflictPolicyMatch[1]);

// Test required values: 'smart_skip', 'overwrite', 'newer_only', 'resume', 'rename', 'cancel', 'skip'
const expectedPolicyMappings = [
    { key: 'smart_skip', match: 'Akıllı Atla' },
    { key: 'overwrite', match: 'Üzerine Yaz' },
    { key: 'newer_only', match: 'Yalnızca Yeni' },
    { key: 'resume', match: 'Devam Et' },
    { key: 'rename', match: 'İkisini Sakla' },
    { key: 'cancel', match: 'İptal' },
    { key: 'skip', match: 'Atla' }
];

for (const p of expectedPolicyMappings) {
    const formatted = formatConflictPolicy(p.key);
    assert.ok(
        formatted && formatted.includes(p.match),
        `formatConflictPolicy('${p.key}') must include '${p.match}', got: '${formatted}'`
    );
}

// 5. Per-Job Conflict Rule Contract
const operationsGoPath = path.join(rootDir, 'pkg', 'ncommander', 'operations.go');
assert.ok(fs.existsSync(operationsGoPath), 'operations.go must exist');
const operationsGo = fs.readFileSync(operationsGoPath, 'utf8');

const transferJobMatch = operationsGo.match(/type\s+TransferJob\s+struct\s*\{([\s\S]*?)\}/);
assert.ok(transferJobMatch, 'TransferJob struct must exist in operations.go');
assert.ok(
    transferJobMatch[1].includes('ConflictPolicy'),
    'TransferJob in operations.go must retain ConflictPolicy field'
);

const queueDbGoPath = path.join(rootDir, 'pkg', 'ncommander', 'queue_db.go');
assert.ok(fs.existsSync(queueDbGoPath), 'queue_db.go must exist');
const queueDbGo = fs.readFileSync(queueDbGoPath, 'utf8');

const transferJobRecordMatch = queueDbGo.match(/type\s+TransferJobRecord\s+struct\s*\{([\s\S]*?)\}/);
assert.ok(transferJobRecordMatch, 'TransferJobRecord struct must exist in queue_db.go');
assert.ok(
    transferJobRecordMatch[1].includes('ConflictPolicy'),
    'TransferJobRecord in queue_db.go must retain ConflictPolicy field'
);

// 6. Dual-Format Item Parsing & Summary Formatting Contract (parseQueueJobItems & formatQueueItemSummary)
const parseQueueJobItemsMatch = tabNCommanderJs.match(/export function parseQueueJobItems\(([^)]*)\)\s*\{([\s\S]*?)\n\}/);
assert.ok(parseQueueJobItemsMatch, 'parseQueueJobItems must be exported from tabNCommander.js');
const parseQueueJobItems = new Function(parseQueueJobItemsMatch[1], parseQueueJobItemsMatch[2]);

const formatQueueItemSummaryMatch = tabNCommanderJs.match(/export function formatQueueItemSummary\(([^)]*)\)\s*\{([\s\S]*?)\n\}/);
assert.ok(formatQueueItemSummaryMatch, 'formatQueueItemSummary must be exported from tabNCommander.js');
const formatQueueItemSummary = new Function(formatQueueItemSummaryMatch[1], formatQueueItemSummaryMatch[2]);

// A. Dual-format parsing assertions
const legacyParsed = parseQueueJobItems(JSON.stringify(['/home/user/document.pdf', '/home/user/pics/']));
assert.equal(legacyParsed.length, 2, 'Legacy string array must parse 2 items');
assert.equal(legacyParsed[0].name, 'document.pdf', 'Legacy item 0 must extract filename');
assert.equal(legacyParsed[0].is_dir, undefined, 'Legacy item 0 is_dir must be undefined');
assert.equal(legacyParsed[1].name, 'pics', 'Legacy item 1 must extract dirname');

const modernParsed = parseQueueJobItems(JSON.stringify([
    { path: '/home/user/document.pdf', name: 'document.pdf', is_dir: false },
    { path: '/home/user/photos', name: 'photos', is_dir: true }
]));
assert.equal(modernParsed.length, 2, 'Modern object array must parse 2 items');
assert.equal(modernParsed[0].is_dir, false, 'Modern file item must retain is_dir: false');
assert.equal(modernParsed[1].is_dir, true, 'Modern folder item must retain is_dir: true');

const stringifiedItemParsed = parseQueueJobItems(JSON.stringify([
    JSON.stringify({ path: '/remote/file.zip', name: 'file.zip', is_dir: false })
]));
assert.equal(stringifiedItemParsed.length, 1, 'Array of stringified JSON objects must parse properly');
assert.equal(stringifiedItemParsed[0].name, 'file.zip');
assert.equal(stringifiedItemParsed[0].is_dir, false);

assert.deepEqual(parseQueueJobItems(''), [], 'Empty string must return empty array');
assert.deepEqual(parseQueueJobItems(null), [], 'Null input must return empty array');

// B. Summary formatting assertions
// Single folder
const singleFolder = formatQueueItemSummary([{ path: '/data/my_dir', name: 'my_dir', is_dir: true }]);
assert.ok(singleFolder.text.includes('📁 Klasör: my_dir'), `Single folder must format as 📁 Klasör: my_dir, got: ${singleFolder.text}`);
assert.equal(singleFolder.canPreview, true, 'Single folder must allow preview');
assert.equal(singleFolder.hasFolder, true);

// Single file
const singleFile = formatQueueItemSummary([{ path: '/data/file.txt', name: 'file.txt', is_dir: false }]);
assert.ok(singleFile.text.includes('📄 Dosya: file.txt'), `Single file must format as 📄 Dosya: file.txt, got: ${singleFile.text}`);
assert.equal(singleFile.canPreview, false, 'Single file must not show preview toggle');
assert.equal(singleFile.hasFolder, false);

// Legacy single item
const singleLegacy = formatQueueItemSummary([{ path: '/data/unknown_item', name: 'unknown_item', is_dir: undefined }]);
assert.ok(singleLegacy.text.includes('📦 Öğe: unknown_item'), `Legacy item without is_dir must format with fallback 📦 Öğe:, got: ${singleLegacy.text}`);
assert.equal(singleLegacy.canPreview, true, 'Legacy unknown item must allow preview fallback');

// Multi-item with folders and files
const mixedMulti = formatQueueItemSummary([
    { path: '/d/f1', name: 'f1', is_dir: true },
    { path: '/d/f2', name: 'f2', is_dir: true },
    { path: '/d/doc.pdf', name: 'doc.pdf', is_dir: false }
]);
assert.ok(mixedMulti.text.includes('📁 2 klasör, 📄 1 dosya'), `Mixed multi-item must format as '📁 2 klasör, 📄 1 dosya', got: ${mixedMulti.text}`);
assert.equal(mixedMulti.canPreview, true);

// Multi-item with only files
const filesOnlyMulti = formatQueueItemSummary([
    { path: '/d/a.txt', name: 'a.txt', is_dir: false },
    { path: '/d/b.txt', name: 'b.txt', is_dir: false }
]);
assert.ok(filesOnlyMulti.text.includes('📄 2 dosya'), `Files only must format as '📄 2 dosya', got: ${filesOnlyMulti.text}`);

// Multi-item with legacy fallback
const legacyMulti = formatQueueItemSummary([
    { path: '/d/a', name: 'a', is_dir: undefined },
    { path: '/d/b', name: 'b', is_dir: undefined }
]);
assert.ok(legacyMulti.text.includes('📦 2 öğe'), `Legacy multi-item must fallback to '📦 2 öğe', got: ${legacyMulti.text}`);

// Selection stamping export contract
assert.ok(tabNCommanderJs.includes('getEffectiveSelectedEntries'), 'tabNCommander.js must export getEffectiveSelectedEntries');

console.log('✅ Suite 14 passed: NCommander Persistent Queue Drawer, Circuit Breaker & Recovery Contract verified.');

// =========================================================================
// TEST SUITE 15: Permanent-error job halt (WP1: nc:job_halted + upload/sync halt_code)
// =========================================================================
console.log('\n--- Suite 15: Permanent-Error Job Halt Event & 9-Language Messages ---');

const haltKeys = ['nc_halt_title', 'nc_halt_storage_full', 'nc_halt_daily_limit', 'nc_halt_permission', 'nc_halt_auth', 'nc_halt_permission_source'];

// 1. Backend contract: the engine emits nc:job_halted with code + message_key,
//    and the finish events carry halt_code / halt_message_key.
const modelsGo = fs.readFileSync(path.join(rootDir, 'pkg', 'ncommander', 'models.go'), 'utf8');
assert.ok(operationsGo.includes("e.emit(\"nc:job_halted\""), 'operations.go must emit nc:job_halted');
assert.ok(modelsGo.includes('json:"message_key"') && modelsGo.includes('json:"code"'), 'JobHaltedEvent must carry code and message_key');
assert.ok(modelsGo.includes('json:"halt_code,omitempty"'), 'TransferFinishEvent must carry halt_code');
const syncGo = fs.readFileSync(path.join(rootDir, 'pkg', 'gdrive', 'sync.go'), 'utf8');
assert.ok(syncGo.includes('json:"halt_message_key,omitempty"'), 'SyncFinishEvent must carry halt_message_key');
const errclassGo = fs.readFileSync(path.join(rootDir, 'pkg', 'gdrive', 'errclass.go'), 'utf8');
for (const key of ['nc_halt_storage_full', 'nc_halt_daily_limit', 'nc_halt_permission', 'nc_halt_auth']) {
    assert.ok(errclassGo.includes(`"${key}"`), `errclass.go must map a class to ${key}`);
}

// 2. Event handler registered next to nc:circuit_breaker
assert.ok(tabNCommanderJs.includes("EventsOn('nc:job_halted'"), 'tabNCommander.js must listen to nc:job_halted');
const cbIdx = tabNCommanderJs.indexOf("EventsOn('nc:circuit_breaker'");
const haltIdx = tabNCommanderJs.indexOf("EventsOn('nc:job_halted'");
assert.ok(cbIdx >= 0 && haltIdx > cbIdx && haltIdx - cbIdx < 400, 'nc:job_halted handler must sit right after nc:circuit_breaker');

// 3. Handler behaviour (extracted and run with stubs)
const haltFnMatch = tabNCommanderJs.match(/export function haltMessageFor\(([^)]*)\)\s*\{([\s\S]*?)\n\}/);
assert.ok(haltFnMatch, 'haltMessageFor must be exported from tabNCommander.js');
const haltMessageFor = new Function('t', haltFnMatch[1], haltFnMatch[2]);
const fakeT = (k, def) => `T(${k})`;
const storageMsg = haltMessageFor(fakeT, { code: 'storage_full', message_key: 'nc_halt_storage_full', failed: 3, error: '<img src=x onerror=alert(1)>' });
assert.ok(storageMsg.includes('T(nc_halt_storage_full)'), 'storage_full must use nc_halt_storage_full');
assert.ok(storageMsg.includes('<img src=x onerror=alert(1)>'), 'raw error text is kept as plain text (rendered with textContent)');
// Unknown / injected message keys never reach t(): whitelist by code
const evilMsg = haltMessageFor(fakeT, { code: 'storage_full', message_key: 'app_title' });
assert.ok(evilMsg.includes('T(nc_halt_storage_full)') && !evilMsg.includes('T(app_title)'), 'message key must come from the code whitelist');
const unknownMsg = haltMessageFor(fakeT, { code: 'weird' });
assert.ok(unknownMsg.includes('T(nc_halt_title)'), 'unknown code falls back to the generic title');
assert.equal(haltMessageFor(fakeT, null), '', 'null payload returns empty string');
assert.ok(haltMessageFor(fakeT, { code: 'permission_denied_source' }).includes('T(nc_halt_permission_source)'),
    'source-side permission halt must use nc_halt_permission_source');
assert.ok(operationsGo.includes('"nc_halt_permission_source"'), 'operations.go must emit nc_halt_permission_source for source delete denials');

// 3b. Finish presentation of a halted job (nc:finished arrives with stopped=false + halt_code)
const finishFnMatch = tabNCommanderJs.match(/export function describeTransferFinish\(([^)]*)\)\s*\{([\s\S]*?)\n\}/);
assert.ok(finishFnMatch, 'describeTransferFinish must be exported from tabNCommander.js');
const describeTransferFinish = new Function('t', 'haltMessageFor', finishFnMatch[1], finishFnMatch[2]);
const hm = (d) => haltMessageFor(fakeT, d);
const haltedView = describeTransferFinish(fakeT, hm, { stopped: false, halt_code: 'storage_full', processed: 4, total: 10, errors: ['a: x'] });
assert.equal(haltedView.halted, true, 'halt_code marks the job as halted');
assert.equal(haltedView.percent, 40, 'halted job keeps the real progress ratio, not 100%');
assert.ok(haltedView.fileText.includes('T(nc_halt_storage_full)'), 'halted job shows the halt reason');
assert.ok(!haltedView.fileText.includes('nc_op_completed_success') && !haltedView.percentText.startsWith('100%'), 'halted job must not say completed/100%');
assert.equal(haltedView.showErrorsAlert, false, 'halt message must stay the single, last alert');
const zeroView = describeTransferFinish(fakeT, hm, { halt_code: 'daily_limit', processed: 0, total: 10 });
assert.equal(zeroView.percent, 0, 'halted with nothing processed shows 0%');
const okView = describeTransferFinish(fakeT, hm, { stopped: false, processed: 10, total: 10, errors: [] });
assert.equal(okView.percent, 100);
assert.ok(okView.fileText.includes('nc_op_completed_success'), 'normal completion still says success');
const skipView = describeTransferFinish(fakeT, hm, { stopped: false, processed: 3, total: 3, errors: [], skipped: 2 });
assert.ok(skipView.fileText.includes('nc_op_completed_skipped') && !skipView.fileText.includes('nc_op_completed_success'),
    'a diff job with skipped (changed since compare) items must say so, not plain success');
for (const lang of supportedLangs) {
    const dict = JSON.parse(fs.readFileSync(path.join(rootDir, 'lang', `lang_${lang}.json`), 'utf8'));
    assert.ok(String(dict.nc_op_completed_skipped || '').includes('{n}'), `lang_${lang}.json nc_op_completed_skipped must carry {n}`);
}
assert.equal(skipView.showErrorsAlert, false, 'skipped items are not errors');

// F6 with both panels in one folder starts nothing.
const sameFn = tabNCommanderJs.match(/export function isSamePanelFolder\(([^)]*)\)\s*\{([\s\S]*?)\n\}/);
assert.ok(sameFn, 'isSamePanelFolder must be exported from tabNCommander.js');
const isSameFolder = new Function('isSharedWithMeVirtualPath', 'diffKindEquals', `return (${sameFn[1]}) => {${sameFn[2]}};`)(
    (p) => p === '/__shared_with_me__', (a, b) => a === b);
const panel = (source, currentPath) => ({ source, currentPath });
assert.equal(isSameFolder(panel('local', '/a/b'), panel('local', '/a/b/')), true);
assert.equal(isSameFolder(panel('local', 'C:\\x\\'), panel('local', 'C:\\x')), true);
assert.equal(isSameFolder(panel('dropbox', '/'), panel('dropbox', '/')), true);
assert.equal(isSameFolder(panel('local', '/a/b'), panel('local', '/a/c')), false);
assert.equal(isSameFolder(panel('ftp:1', '/a'), panel('ftp:2', '/a')), false);
assert.equal(isSameFolder(panel('gdrive', '/__shared_with_me__'), panel('gdrive', '/__shared_with_me__')), false);
{
    const body = tabNCommanderJs.match(/export async function performMove\(\)\s*\{([\s\S]*?)\n\}/)[1];
    const at = body.indexOf('isSamePanelFolder(');
    assert.ok(at > body.indexOf('tryDiffOperation(') && at < body.indexOf("callApp('NC"),
        'performMove must stop before starting anything, after the diff list path');
}
for (const lang of supportedLangs) {
    const dict = JSON.parse(fs.readFileSync(path.join(rootDir, 'lang', `lang_${lang}.json`), 'utf8'));
    for (const key of ['nc_move_same_folder', 'diff_skip_same_file']) {
        assert.ok(String(dict[key] || '').trim().length > 0, `lang_${lang}.json must define ${key}`);
    }
}
assert.equal(skipView.warning, true, 'skipped items are a warning: the card must not auto-hide');
assert.equal(okView.warning, false, 'a clean finish is no warning');
const errView = describeTransferFinish(fakeT, hm, { stopped: false, processed: 10, total: 10, errors: ['x'] });
assert.equal(errView.showErrorsAlert, true, 'a normal job with errors still shows the errors alert');
const stopView = describeTransferFinish(fakeT, hm, { stopped: true, halt_code: 'storage_full', processed: 2, total: 10 });
assert.equal(stopView.halted, false, 'user stop wins over halt');
assert.equal(stopView.percent, 20);

const onFinishedMatch = tabNCommanderJs.match(/export function onTransferFinished\([^)]*\)\s*\{([\s\S]*?)\n\}/);
assert.ok(onFinishedMatch && onFinishedMatch[1].includes('describeTransferFinish('), 'onTransferFinished must use describeTransferFinish');
assert.ok(/view\.showErrorsAlert/.test(onFinishedMatch[1]), 'errors alert must be gated by showErrorsAlert');
const jobCompletedIdx = tabNCommanderJs.indexOf("EventsOn('nc:job_completed'");
assert.ok(jobCompletedIdx >= 0 && tabNCommanderJs.slice(jobCompletedIdx, jobCompletedIdx + 600).includes('halt_code'),
    'nc:job_completed handler must handle halt_code (halted job with more jobs queued)');

// 4. No innerHTML for the dynamic halt text (XSS)
const handlerMatch = tabNCommanderJs.match(/export function handleJobHaltedEvent\([^)]*\)\s*\{([\s\S]*?)\n\}/);
assert.ok(handlerMatch, 'handleJobHaltedEvent must be exported');
assert.ok(!handlerMatch[1].includes('innerHTML'), 'handleJobHaltedEvent must not write innerHTML');
assert.ok(handlerMatch[1].includes('showAppAlert'), 'handleJobHaltedEvent must tell the user (showAppAlert, textContent based)');

// 5. Upload / download tabs show the halt reason from their finished events
assert.ok(mainJs.includes('halt_message_key'), 'main.js must use halt_message_key from upload:finished / sync:finished');

// 6. Keys exist, non-empty and translated in all 9 languages
const haltSeen = {};
for (const lang of supportedLangs) {
    const dict = JSON.parse(fs.readFileSync(path.join(rootDir, 'lang', `lang_${lang}.json`), 'utf8'));
    for (const key of haltKeys) {
        assert.ok(typeof dict[key] === 'string' && dict[key].trim().length > 0, `lang_${lang}.json must define ${key}`);
        haltSeen[key] = haltSeen[key] || new Set();
        haltSeen[key].add(dict[key]);
    }
}
for (const key of haltKeys) {
    assert.ok(haltSeen[key].size >= 8, `${key} must be translated (not copied) across languages`);
}

console.log('✅ Suite 15 passed: Permanent-error job halt event, handler and 9-language messages verified.');

// =========================================================================
// TEST SUITE 16: Per-account circuit breaker banner (WP2)
// =========================================================================
console.log('\n--- Suite 16: Per-Account Circuit Breaker Banner ---');

// 1. Backend contract: event name kept, optional account field added.
const cbGo = fs.readFileSync(path.join(rootDir, 'pkg', 'ncommander', 'circuit_breaker.go'), 'utf8');
assert.ok(cbGo.includes('json:"account,omitempty"'), 'CircuitBreakerEvent must carry an optional account field');
for (const field of ['json:"state"', 'json:"remaining_seconds"', 'json:"backoff_seconds"', 'json:"reason"']) {
    assert.ok(cbGo.includes(field), `CircuitBreakerEvent must keep ${field}`);
}
assert.ok(operationsGo.includes('e.emit("nc:circuit_breaker"'), 'operations.go must still emit nc:circuit_breaker');

// 2. Handler behaviour (extracted and run with DOM stubs)
const cbFnMatch = tabNCommanderJs.match(/export function handleCircuitBreakerEvent\(([^)]*)\)\s*\{([\s\S]*?)\n\}/);
const cbLabelMatch = tabNCommanderJs.match(/export function circuitBreakerAccountLabel\(([^)]*)\)\s*\{([\s\S]*?)\n\}/);
assert.ok(cbFnMatch && cbLabelMatch, 'handleCircuitBreakerEvent and circuitBreakerAccountLabel must be exported');
assert.ok(!cbFnMatch[2].includes('innerHTML'), 'circuit breaker banner must not write innerHTML');
const cbEls = {};
const fakeDoc = { getElementById: (id) => (cbEls[id] = cbEls[id] || { style: { display: 'none' }, textContent: '' }) };
const fakeNcState = { gdriveAccounts: [{ id: 'acc_A', email: 'a@example.com' }] };
const cbLabel = new Function('ncState', cbLabelMatch[1], cbLabelMatch[2]).bind(null, fakeNcState);
const cbT = (key, fallback) => fallback;
const cbTf = (key, fallback, vars = {}) => String(fallback).replace(/\{(\w+)\}/g, (m, n) => (n in vars ? String(vars[n]) : m));
const cbHandler = new Function('document', 'circuitBreakerStates', 'circuitBreakerAccountLabel', 't', 'tf', cbFnMatch[1], cbFnMatch[2])
    .bind(null, fakeDoc, new Map(), cbLabel, cbT, cbTf);
const banner = () => fakeDoc.getElementById('nc-circuit-breaker-banner').style.display;
const cbText = () => fakeDoc.getElementById('nc-cb-message').textContent;

cbHandler({ state: 'OPEN', remaining_seconds: 15, reason: 'rate', account: 'acc_A' });
assert.equal(banner(), 'flex', 'OPEN shows the banner');
assert.ok(cbText().includes('[a@example.com]') && cbText().includes('15'), `banner names the waiting account by e-mail: ${cbText()}`);
cbHandler({ state: 'OPEN', remaining_seconds: 30, reason: 'rate', account: 'acc_B' });
assert.ok(cbText().includes('[acc_B]') && cbText().includes('(+1)'), `unknown account falls back to its id, count of others: ${cbText()}`);
cbHandler({ state: 'CLOSED', account: 'acc_B' });
assert.equal(banner(), 'flex', 'another account recovering must not hide a still-open breaker');
assert.ok(cbText().includes('[a@example.com]'), 'banner falls back to the remaining account');
cbHandler({ state: 'CLOSED', account: 'acc_A' });
assert.equal(banner(), 'none', 'banner hides when no account is waiting');
cbHandler({ state: 'HALF_OPEN', account: 'acc_A' });
assert.ok(banner() === 'flex' && cbText().includes('Canary'), 'HALF_OPEN shows canary text');
cbHandler({ state: 'CLOSED' });
assert.equal(banner(), 'none', 'CLOSED without account (job finished/halted) clears every banner');
cbHandler({ state: 'OPEN', remaining_seconds: 5, reason: '<img src=x onerror=alert(1)>' });
assert.ok(banner() === 'flex' && !cbText().includes('[]'), 'legacy event without account still works');
cbHandler({ state: 'CLOSED' });

console.log('✅ Suite 16 passed: Per-account circuit breaker banner verified.');

// =========================================================================
// TEST SUITE 17: Adaptive concurrency mode (WP3: fixed / auto AIMD)
// =========================================================================
console.log('\n--- Suite 17: Adaptive Concurrency Mode (fixed / auto) ---');

const concKeys = ['opt_concurrency_fixed', 'opt_concurrency_auto', 'hint_concurrency_mode', 'concurrency_auto_status', 'concurrency_upto'];

// 1. Control next to the worker slider, default "fixed" first (§8-D1)
const modeSelMatch = indexHtml.match(/<select id="concurrency-mode-select"[^>]*>([\s\S]*?)<\/select>/);
assert.ok(modeSelMatch, 'index.html must have #concurrency-mode-select');
assert.ok(/data-i18n-title="hint_concurrency_mode"/.test(modeSelMatch[0]), 'mode select must carry the translated hint');
const modeOpts = [...modeSelMatch[1].matchAll(/<option value="([^"]+)"[^>]*data-i18n="([^"]+)"/g)].map(m => [m[1], m[2]]);
assert.deepEqual(modeOpts, [['fixed', 'opt_concurrency_fixed'], ['auto', 'opt_concurrency_auto']], `mode options: ${JSON.stringify(modeOpts)}`);
const sliderIdx = indexHtml.indexOf('id="concurrent-workers-slider"');
const selIdx = indexHtml.indexOf('id="concurrency-mode-select"');
assert.ok(selIdx > 0 && sliderIdx > selIdx && sliderIdx - selIdx < 1200, 'mode select must sit in the worker slider header');
assert.ok(indexHtml.includes('max="32"') && indexHtml.match(/id="concurrent-workers-slider"[^>]*max="32"/), 'slider cap stays 32 (§8-D4)');

// 2. Save: the auto-save payload carries concurrency_mode (normalized)
assert.ok(/concurrency_mode:\s*normalizeConcurrencyMode\(/.test(settingsCode), 'executeSaveConfig must send concurrency_mode');
assert.ok(/concurrencyModeSelect\.addEventListener\('change'/.test(settingsCode), 'mode change must auto-save');
const normMatch = settingsCode.match(/export function normalizeConcurrencyMode\(([^)]*)\)\s*\{([\s\S]*?)\n\}/);
assert.ok(normMatch, 'normalizeConcurrencyMode must be exported from settings.js');
const normalizeMode = new Function(normMatch[1], normMatch[2]);
assert.equal(normalizeMode('auto'), 'auto');
assert.equal(normalizeMode(' AUTO '), 'auto');
assert.equal(normalizeMode('fixed'), 'fixed');
assert.equal(normalizeMode(undefined), 'fixed', 'missing value (old config.json) is fixed');
assert.equal(normalizeMode('<img src=x>'), 'fixed', 'unknown value is fixed');

// 3. Load: main.js puts the stored mode into the control, normalized
assert.ok(/concurrencyModeSelect\.value\s*=\s*normalizeConcurrencyMode\(cfg\.concurrency_mode\)/.test(mainJs), 'main.js must load cfg.concurrency_mode into the select');

// 4. Live status "Otomatik: 5/12" (textContent only, integers only)
const statusMatch = settingsCode.match(/export function formatConcurrencyStatus\(([^)]*)\)\s*\{([\s\S]*?)\n\}/);
assert.ok(statusMatch, 'formatConcurrencyStatus must be exported from settings.js');
assert.ok(!statusMatch[2].includes('innerHTML'), 'formatConcurrencyStatus must not touch innerHTML');
const fmtStatus = new Function('t', statusMatch[1], statusMatch[2]).bind(null, (k) => (k === 'concurrency_auto_status' ? 'Auto: {current}/{max}' : k));
assert.equal(fmtStatus({ concurrency_mode: 'auto', concurrency_limit: 5, concurrency_max: 12 }), 'Auto: 5/12');
assert.equal(fmtStatus({ concurrency_limit: 5, concurrency_max: 12 }), '', 'fixed mode (no fields) shows nothing');
assert.equal(fmtStatus({ concurrency_mode: 'fixed', concurrency_limit: 5, concurrency_max: 12 }), '');
assert.equal(fmtStatus(null), '');
assert.equal(fmtStatus({ concurrency_mode: 'auto', concurrency_limit: '<b>5</b>', concurrency_max: 12 }), '', 'non-numeric limit is dropped');
assert.equal(fmtStatus({ concurrency_mode: 'auto', concurrency_limit: 0, concurrency_max: 12 }), '', 'limit below 1 is dropped');
assert.ok(!/<|>/.test(fmtStatus({ concurrency_mode: 'auto', concurrency_limit: '7abc', concurrency_max: '9<x>' })), 'only integers reach the text');

// The NCommander speed badge and the upload/download progress lines use it via textContent
const updOpMatch = tabNCommanderJs.match(/export function updateOperationProgress\(p\)\s*\{([\s\S]*?)\n\}/);
assert.ok(updOpMatch && updOpMatch[1].includes('formatConcurrencyStatus(p)'), 'NCommander progress must show the auto concurrency status');
assert.ok(/sBadge\.textContent\s*=\s*\([^;]*\+\s*concSuffix/.test(updOpMatch[1]), 'badge must append the status with textContent');
assert.ok(!/innerHTML[^;]*conc/.test(tabNCommanderJs) && !/innerHTML[^;]*conc/.test(mainJs), 'concurrency status must never go through innerHTML');
assert.equal((mainJs.match(/formatConcurrencyStatus\(data\)/g) || []).length, 2, 'upload and download progress must show the status');

// 5. Backend contract
const configGo = fs.readFileSync(path.join(rootDir, 'pkg', 'config', 'config.go'), 'utf8');
assert.ok(configGo.includes('json:"concurrency_mode"'), 'AppConfig must carry concurrency_mode');
assert.ok(modelsGo.includes('json:"concurrency_limit,omitempty"') && modelsGo.includes('json:"concurrency_max,omitempty"') && modelsGo.includes('json:"concurrency_mode,omitempty"'),
    'TransferProgress must carry the optional concurrency fields (omitted in fixed mode)');
const modelsTs = fs.readFileSync(path.join(rootDir, 'frontend', 'wailsjs', 'go', 'models.ts'), 'utf8');
assert.ok(modelsTs.includes('this.concurrency_mode = source["concurrency_mode"]'), 'wailsjs models.ts must know concurrency_mode');
assert.ok(appGo.includes('SetConcurrencyMode('), 'app.go must apply the mode to the engines');

// 6. Keys exist, non-empty and translated in all 9 languages; placeholders kept
const concSeen = {};
for (const lang of supportedLangs) {
    const dict = JSON.parse(fs.readFileSync(path.join(rootDir, 'lang', `lang_${lang}.json`), 'utf8'));
    for (const key of concKeys) {
        assert.ok(typeof dict[key] === 'string' && dict[key].trim().length > 0, `lang_${lang}.json must define ${key}`);
        concSeen[key] = concSeen[key] || new Set();
        concSeen[key].add(dict[key]);
    }
    assert.ok(dict.concurrency_auto_status.includes('{current}') && dict.concurrency_auto_status.includes('{max}'),
        `lang_${lang}.json concurrency_auto_status must keep {current} and {max}`);
}
for (const key of concKeys) {
    assert.ok(concSeen[key].size >= 8, `${key} must be translated (not copied) across languages`);
}

console.log('✅ Suite 17 passed: Adaptive concurrency mode control, save/load, live status and 9-language keys verified.');

// =========================================================================
// TEST SUITE 18: Quota pre-flight, PAUSED_QUOTA queue cards & resume prompt (WP4)
// =========================================================================
console.log('\n--- Suite 18: Drive Quota Pre-flight, Paused Jobs & Resume Prompt ---');

const quotaKeys = ['nc_queue_paused_until', 'nc_queue_paused_full', 'nc_queue_resume_now', 'nc_quota_paused_until',
    'nc_quota_paused_manual', 'nc_quota_resume_title', 'nc_quota_resume_prompt', 'nc_quota_resume_later',
    'nc_quota_preflight_title', 'nc_quota_preflight_storage', 'nc_quota_preflight_full', 'nc_quota_preflight_daily',
    'nc_quota_preflight_continue'];
const quotaPlaceholders = {
    nc_queue_paused_until: ['{time}'], nc_quota_paused_until: ['{time}'], nc_quota_resume_prompt: ['{count}'],
    nc_quota_preflight_storage: ['{free}', '{required}'], nc_quota_preflight_full: ['{free}'],
    nc_quota_preflight_daily: ['{used}', '{limit}']
};

// 1. Backend contract: bound methods, wailsjs bindings, models, events
const quotaJsPath = path.join(__dirname, 'src', 'modules', 'quota.js');
assert.ok(fs.existsSync(quotaJsPath), 'src/modules/quota.js must exist');
const quotaJs = fs.readFileSync(quotaJsPath, 'utf8');
const appJsBind = fs.readFileSync(path.join(__dirname, 'wailsjs', 'go', 'main', 'App.js'), 'utf8');
const appDts = fs.readFileSync(path.join(__dirname, 'wailsjs', 'go', 'main', 'App.d.ts'), 'utf8');
const modelsTs18 = fs.readFileSync(path.join(__dirname, 'wailsjs', 'go', 'models.ts'), 'utf8');
for (const m of ['NCResumeQueueJob', 'NCPreflightDriveQuota']) {
    assert.ok(appGo.includes(`func (a *App) ${m}(`), `app.go must bind ${m}`);
    assert.ok(appJsBind.includes(`export function ${m}(`) && appJsBind.includes(`['${m}']`), `wailsjs App.js must export ${m}`);
    assert.ok(appDts.includes(`export function ${m}(`), `wailsjs App.d.ts must declare ${m}`);
}
assert.ok(/export function NCPreflightDriveQuota\(arg1:string,arg2:string,arg3:string,arg4:string,arg5:number,arg6:boolean\):Promise<gdrive\.QuotaPreflightResult>/.test(appDts),
    'NCPreflightDriveQuota typing must match the Go signature (src, target kind, target dir, op, bytes, size known)');
assert.ok(appJsBind.includes("['NCPreflightDriveQuota'](arg1, arg2, arg3, arg4, arg5, arg6)"), 'App.js must pass all 6 pre-flight arguments');
assert.ok(modelsTs18.includes('this.shared_drive = source["shared_drive"]'), 'models.ts QuotaPreflightResult must know shared_drive');
// Review 4: the target folder goes to the pre-flight (Shared Drive detection)
assert.ok(/callApp\('NCPreflightDriveQuota', srcPanel\.source, tgtPanel\.source, tgtPanel\.currentPath,/.test(tabNCommanderJs),
    'NCommander pre-flight must pass the target folder');
assert.ok(fs.readFileSync(path.join(__dirname, 'src', 'modules', 'tabUpload.js'), 'utf8').includes("NCPreflightDriveQuota('local', 'gdrive', 'id:' + targetDriveID,"), 'upload pre-flight must pass the target folder id');
const jobRecTs = modelsTs18.slice(modelsTs18.indexOf('export class TransferJobRecord'), modelsTs18.indexOf('export class TransferStatusSummary'));
for (const f of ['worker_count', 'max_speed_mbps', 'pause_reason', 'resume_after']) {
    assert.ok(new RegExp(`this\\.${f} = (this\\.convertValues\\()?source\\["${f}"\\]`).test(jobRecTs), `models.ts TransferJobRecord must know ${f}`);
}
assert.ok(modelsTs18.includes('export class QuotaPreflightResult') && modelsTs18.includes('this.storage_insufficient = source["storage_insufficient"]'),
    'models.ts must define gdrive.QuotaPreflightResult');
assert.ok(appGo.includes('a.emit("nc:quota_resume_due"'), 'app.go must emit nc:quota_resume_due');
assert.ok(modelsGo.includes('json:"resume_after,omitempty"') && modelsGo.includes('json:"paused,omitempty"'), 'JobHaltedEvent must carry paused / resume_after');
// Existing bound signatures unchanged (no break of the Wails API)
assert.ok(appDts.includes('export function NCStartCopy(arg1:string,arg2:Array<string>,arg3:string,arg4:string,arg5:string,arg6:number,arg7:number):Promise<void>;'), 'NCStartCopy signature unchanged');
assert.ok(appDts.includes('export function StartUpload(arg1:Array<string>,arg2:string,arg3:Record<string, Record<string, boolean>>):Promise<string>;'), 'StartUpload signature unchanged');

// 2. Pure helpers (extracted and run with stubs)
function extractFn(src, name) {
    const mm = src.match(new RegExp(`export function ${name}\\(([^)]*)\\)\\s*\\{([\\s\\S]*?)\\n\\}`));
    assert.ok(mm, `${name} must be exported`);
    return mm;
}
const fakeT18 = (k, def) => `T(${k})${def && def.includes('{') ? ' ' + (def.match(/\{[a-z]+\}/g) || []).join(' ') : ''}`;
const fmtBytesM = extractFn(quotaJs, 'formatQuotaBytes');
const formatQuotaBytes = new Function(fmtBytesM[1], fmtBytesM[2]);
assert.equal(formatQuotaBytes(0), '0 B');
assert.equal(formatQuotaBytes(5 * 1024 ** 3), '5 GB');
assert.equal(formatQuotaBytes('<b>'), '0 B', 'non-numbers are 0');
const fmtTimeM = extractFn(quotaJs, 'formatQuotaTime');
const formatQuotaTime = new Function(fmtTimeM[1], fmtTimeM[2]);
assert.equal(formatQuotaTime(''), '');
assert.equal(formatQuotaTime('<img src=x onerror=alert(1)>'), '', 'invalid date gives empty text');
assert.ok(formatQuotaTime('2026-11-12T08:30:00Z').length > 0, 'valid RFC3339 is formatted');

const warnM = extractFn(quotaJs, 'quotaPreflightWarning');
assert.ok(!warnM[2].includes('innerHTML'), 'quotaPreflightWarning must not touch innerHTML');
const quotaPreflightWarning = new Function('t', 'formatQuotaBytes', warnM[1], warnM[2]).bind(null, fakeT18, formatQuotaBytes);
assert.equal(quotaPreflightWarning(null), '');
assert.equal(quotaPreflightWarning({ warn: false, storage_insufficient: true }), '', 'no warning flag, no text');
const stWarn = quotaPreflightWarning({ warn: true, storage_insufficient: true, size_known: true, free: 5 * 1024 ** 3, required: 10 * 1024 ** 3 });
assert.ok(stWarn.includes('T(nc_quota_preflight_storage)') && stWarn.includes('5 GB') && stWarn.includes('10 GB') && stWarn.includes('T(nc_quota_preflight_continue)'),
    `storage warning: ${stWarn}`);
const fullWarn = quotaPreflightWarning({ warn: true, storage_insufficient: true, size_known: false, free: 0 });
assert.ok(fullWarn.includes('T(nc_quota_preflight_full)') && !fullWarn.includes('nc_quota_preflight_storage'), `unknown total, full Drive: ${fullWarn}`);
const dWarn = quotaPreflightWarning({ warn: true, daily_would_exceed: true, daily_used: 695 * 1024 ** 3, daily_limit: 700 * 1024 ** 3 });
assert.ok(dWarn.includes('T(nc_quota_preflight_daily)') && dWarn.includes('695 GB') && dWarn.includes('700 GB'), `daily warning: ${dWarn}`);
const evilWarn = quotaPreflightWarning({ warn: true, storage_insufficient: true, size_known: true, free: '$&<script>', required: 1 });
assert.ok(!evilWarn.includes('<script>'), 'only formatted numbers reach the text');

const estM = extractFn(quotaJs, 'estimateSelectionBytes');
const estimateSelectionBytes = new Function(estM[1], estM[2]);
const panelEntries = [{ full_path: '/a', size: 100, is_dir: false }, { full_path: '/b', size: 50, is_dir: false }, { full_path: '/d', size: 0, is_dir: true }];
assert.deepEqual(estimateSelectionBytes([{ path: '/a', is_dir: false }, { path: '/b', is_dir: false }], panelEntries), { bytes: 150, known: true });
assert.deepEqual(estimateSelectionBytes([{ path: '/a', is_dir: false }, { path: '/d', is_dir: true }], panelEntries), { bytes: 100, known: false },
    'a selected folder makes the total unknown (streaming scan): no blocking pre-flight');
assert.deepEqual(estimateSelectionBytes([{ path: '/zz', is_dir: false }], panelEntries), { bytes: 0, known: false }, 'unknown entry: unknown total');
const twinEntries = [{ full_path: '/t', drive_id: 'one', size: 10, is_dir: false }, { full_path: '/t', drive_id: 'two', size: 7, is_dir: false }];
assert.deepEqual(estimateSelectionBytes([{ path: '/t', is_dir: false, drive_id: 'one' }], twinEntries), { bytes: 10, known: true }, 'two Drive files with one path keep their own size');

// A picked Drive entry is sent with its ID; other entries stay plain paths.
const pickFns = ['selectionItem', 'getEffectiveSelection', 'getEffectiveSelectedEntries'].map(n => {
    const m = tabNCommanderJs.match(new RegExp(`(?:export )?(function ${n}\\([^)]*\\)\\s*\\{[\\s\\S]*?\\n\\})`));
    assert.ok(m, `${n} must exist`);
    return m[1];
}).join('\n');
const pickState = { panels: { left: { filteredEntries: [], selectedItems: new Set(), selectedIndex: 0 } } };
const pickApi = new Function('ncState', 'getEntryKey', `${pickFns}\nreturn { getEffectiveSelection, getEffectiveSelectedEntries };`)(
    pickState, e => e.drive_id || e.full_path);
const pickPanel = pickState.panels.left;
pickPanel.filteredEntries = [{ full_path: '/t', name: 't', drive_id: 'one', is_dir: false }, { full_path: '/t', name: 't', drive_id: 'two', is_dir: false }];
pickPanel.selectedItems = new Set(['two']);
assert.deepEqual(pickApi.getEffectiveSelection('left').map(s => JSON.parse(s)), [{ path: '/t', name: 't', is_dir: false, drive_id: 'two' }]);
assert.deepEqual(pickApi.getEffectiveSelectedEntries('left'), [{ path: '/t', name: 't', is_dir: false, drive_id: 'two' }]);
pickPanel.selectedItems = new Set(['one', 'two']);
assert.deepEqual(pickApi.getEffectiveSelection('left').map(s => JSON.parse(s).drive_id), ['one', 'two'], 'both picked = both');
pickPanel.filteredEntries = [{ full_path: 'C:\\\\x', name: 'x', is_dir: false }];
pickPanel.selectedItems = new Set();
assert.deepEqual(pickApi.getEffectiveSelection('left'), ['C:\\\\x'], 'entries without a Drive ID stay plain paths');
assert.deepEqual(pickApi.getEffectiveSelectedEntries('left'), [{ path: 'C:\\\\x', name: 'x', is_dir: false }]);

const pausedM = extractFn(quotaJs, 'formatPausedJobStatus');
const formatPausedJobStatus = new Function('t', 'formatQuotaTime', pausedM[1], pausedM[2]).bind(null, fakeT18, formatQuotaTime);
assert.equal(formatPausedJobStatus({ status: 'PENDING' }), '', 'pending jobs have no paused text');
assert.ok(formatPausedJobStatus({ status: 'PAUSED_QUOTA', resume_after: '2026-11-12T08:30:00Z' }).includes('T(nc_queue_paused_until)'));
assert.ok(formatPausedJobStatus({ status: 'PAUSED_QUOTA' }).includes('T(nc_queue_paused_full)'), 'no resume time: manual (Drive full)');

// 3. Halt message mentions the pause / resume time
const haltM18 = extractFn(tabNCommanderJs, 'haltMessageFor');
const haltMessageFor18 = new Function('t', 'formatQuotaTime', haltM18[1], haltM18[2]).bind(null, fakeT18, formatQuotaTime);
assert.ok(haltMessageFor18({ code: 'daily_limit', paused: true, resume_after: '2026-11-12T08:30:00Z' }).includes('T(nc_quota_paused_until)'));
assert.ok(haltMessageFor18({ code: 'storage_full', paused: true }).includes('T(nc_quota_paused_manual)'));
assert.ok(!haltMessageFor18({ code: 'permission_denied' }).includes('nc_quota_paused'), 'non-quota halts are not "paused"');

// 4. Queue drawer: paused cards are distinguishable, not draggable, resumable; text via textContent
const renderM = tabNCommanderJs.match(/export function renderPendingQueue\(([^)]*)\)\s*\{([\s\S]*?)\n\}/);
assert.ok(renderM, 'renderPendingQueue must exist');
const renderBody = renderM[2];
assert.ok(renderBody.includes("'PAUSED_QUOTA'") && renderBody.includes('nc-queue-item-paused'), 'paused jobs get their own card style');
assert.ok(/card\.draggable\s*=\s*!isPaused/.test(renderBody), 'paused cards are not draggable (not part of the queue order)');
assert.ok(/statusEl\.textContent\s*=\s*formatPausedJobStatus\(job\)/.test(renderBody), 'paused status is written with textContent');
assert.ok(/resumeQueueJob\(job\.id\)/.test(renderBody), 'paused card resumes through resumeQueueJob');
assert.ok(!/innerHTML[^;]*formatPausedJobStatus/.test(tabNCommanderJs), 'paused text never goes through innerHTML');
assert.ok(/callApp\('NCResumeQueueJob'/.test(tabNCommanderJs), 'resume calls NCResumeQueueJob');
const styleCss18 = fs.readFileSync(path.join(__dirname, 'src', 'style.css'), 'utf8');
assert.ok(styleCss18.includes('.nc-queue-item-paused'), 'style.css must style paused cards');

// 5. Resume prompt: listens to nc:quota_resume_due, asks (no silent start)
assert.ok(tabNCommanderJs.includes("EventsOn('nc:quota_resume_due'"), 'tabNCommander.js must listen to nc:quota_resume_due');
const dueM = tabNCommanderJs.match(/export async function handleQuotaResumeDue\(([^)]*)\)\s*\{([\s\S]*?)\n\}/);
assert.ok(dueM, 'handleQuotaResumeDue must be exported');
assert.ok(dueM[2].indexOf('showAppConfirm') >= 0 && dueM[2].indexOf('showAppConfirm') < dueM[2].indexOf("callApp('NCResumeQueueJob'"),
    'the user is asked before any job is resumed');
assert.ok(!dueM[2].includes('innerHTML'), 'resume prompt must not write innerHTML');

// 6. Pre-flight wired into copy / move / upload, never through innerHTML
for (const fn of ['performCopy', 'performMove']) {
    const fm = tabNCommanderJs.match(new RegExp(`export async function ${fn}\\(\\)\\s*\\{([\\s\\S]*?)\\n\\}`));
    assert.ok(fm && fm[1].includes('confirmDriveQuota(') && fm[1].indexOf('confirmDriveQuota(') < fm[1].indexOf("callApp('NCStart"),
        `${fn} must run the quota pre-flight before starting`);
}
const tabUploadJs = fs.readFileSync(path.join(__dirname, 'src', 'modules', 'tabUpload.js'), 'utf8');
assert.ok(tabUploadJs.includes('NCPreflightDriveQuota') && tabUploadJs.indexOf('NCPreflightDriveQuota(') < tabUploadJs.indexOf('await StartUpload('),
    'upload tab must run the pre-flight before StartUpload');
assert.ok(/confirmDriveQuota[\s\S]*?catch/.test(tabNCommanderJs), 'a failing pre-flight must not block the job');

// 7. Keys exist, non-empty, translated, placeholders kept in all 9 languages
const quotaSeen = {};
for (const lang of supportedLangs) {
    const dict = JSON.parse(fs.readFileSync(path.join(rootDir, 'lang', `lang_${lang}.json`), 'utf8'));
    for (const key of quotaKeys) {
        assert.ok(typeof dict[key] === 'string' && dict[key].trim().length > 0, `lang_${lang}.json must define ${key}`);
        quotaSeen[key] = quotaSeen[key] || new Set();
        quotaSeen[key].add(dict[key]);
        for (const ph of (quotaPlaceholders[key] || [])) {
            assert.ok(dict[key].includes(ph), `lang_${lang}.json ${key} must keep ${ph}`);
        }
    }
}
for (const key of quotaKeys) {
    assert.ok(quotaSeen[key].size >= 8, `${key} must be translated (not copied) across languages`);
}

// Review 7: no undefined toast helper (ReferenceError on "retry failed items")
const ncCodeOnly = tabNCommanderJs.replace(/\/\/[^\n]*/g, '');
assert.ok(!/\bshowToast\s*\(/.test(ncCodeOnly) || /function\s+showToast\b|import\s*\{[^}]*\bshowToast\b/.test(ncCodeOnly),
    'tabNCommander.js must not call an undefined showToast');

console.log('✅ Suite 18 passed: Quota pre-flight, paused queue cards, resume prompt and 9-language keys verified.');

// ---------------------------------------------------------------------------
console.log('\n--- Suite 19: Google Rate-Limit Wait Visibility (drive:throttle) ---');

const throttleKey = 'drive_throttle_waiting';
const bridgeGo = fs.readFileSync(path.join(rootDir, 'throttle_bridge.go'), 'utf8');

// 1. Backend contract: the event and its fields
assert.ok(bridgeGo.includes('"drive:throttle"'), 'throttle_bridge.go must emit drive:throttle');
for (const f of ['account', 'state', 'paused_until', 'wait_seconds', 'reason']) {
    assert.ok(bridgeGo.includes(`"${f}"`), `drive:throttle payload must carry ${f}`);
}

// 2. The event is listened to and handled without innerHTML
const ncJs19 = fs.readFileSync(path.join(__dirname, 'src', 'modules', 'tabNCommander.js'), 'utf8');
assert.ok(ncJs19.includes("EventsOn('drive:throttle'"), 'tabNCommander.js must listen to drive:throttle');
const thrM = ncJs19.match(/\/\/ WP10-BEGIN([\s\S]*?)\/\/ WP10-END/);
assert.ok(thrM, 'WP10 throttle block must be delimited by WP10-BEGIN / WP10-END');
const thrBlock = thrM[1];
assert.ok(/export function handleDriveThrottleEvent\(/.test(thrBlock), 'handleDriveThrottleEvent must be exported');
assert.ok(!thrBlock.includes('innerHTML'), 'rate-limit text must never go through innerHTML');
assert.ok(thrBlock.includes('textContent'), 'rate-limit text is written with textContent');
assert.ok(thrBlock.includes(`t('${throttleKey}'`), `the text comes from the ${throttleKey} i18n key`);
assert.ok(thrBlock.includes('nc-cb-message') && thrBlock.includes('sync-status'),
    'text is shown in the account banner and in the upload/download status line');
assert.ok(/resumed/.test(thrBlock) && /\.delete\(/.test(thrBlock), 'a "resumed" event removes the notice');
assert.ok(/setInterval|setTimeout/.test(thrBlock) && /clearInterval|clearTimeout/.test(thrBlock),
    'countdown timer must start and stop');
assert.ok(/circuitBreakerStates\.size/.test(thrBlock) && /handleCircuitBreakerEvent\(cbData\);\s*(\/\/[^\n]*\n\s*)*renderDriveThrottleNotice\(\)/.test(ncJs19),
    'banner must stay consistent with the circuit-breaker states (re-rendered after every breaker event)');

// 3. Key exists in all 9 languages, placeholders kept, translated
const thrSeen = new Set();
for (const lang of supportedLangs) {
    const dict = JSON.parse(fs.readFileSync(path.join(rootDir, 'lang', `lang_${lang}.json`), 'utf8'));
    assert.ok(typeof dict[throttleKey] === 'string' && dict[throttleKey].trim().length > 0, `lang_${lang}.json must define ${throttleKey}`);
    assert.ok(dict[throttleKey].includes('{account}') && dict[throttleKey].includes('{n}'), `lang_${lang}.json ${throttleKey} must keep {account} and {n}`);
    thrSeen.add(dict[throttleKey]);
}
assert.ok(thrSeen.size >= 8, `${throttleKey} must be translated (not copied) across languages`);

console.log('✅ Suite 19 passed: drive:throttle event, textContent-only notice and 9-language key verified.');

// ---------------------------------------------------------------------------
// TEST SUITE 20: v2.6.0 field report: paused queue card layout, pause vs
// permanent-halt wording, no empty "AKTİF İŞLEM" card
// ---------------------------------------------------------------------------
console.log('\n--- Suite 20: Paused Card Layout, Pause Wording & Idle Active Card ---');

// 1. Layout cause: the resume button carries .btn-compact (width: 100%). In
//    the .nc-queue-item-main flex row that width became the button's flex
//    basis and squeezed .nc-queue-item-info (flex: 1, min-width: 0) to 0 px:
//    the paused text rendered one character per line and the route / button
//    went out of view. The paused card must size the button to its content.
const css20 = fs.readFileSync(path.join(__dirname, 'src', 'style.css'), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '');
const cssRule20 = (selector) => {
    const esc = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&').replace(/\s+/g, '\\s+');
    const re = new RegExp(`(^|[}\\s])${esc}\\s*\\{([^}]*)\\}`, 'g');
    const bodies = [];
    let mm;
    while ((mm = re.exec(css20)) !== null) bodies.push(mm[2]);
    return bodies.join(';');
};
const decl20 = (body, prop) => {
    const all = [...body.matchAll(new RegExp(`(?:^|[;{\\s])${prop}\\s*:\\s*([^;]+)`, 'g'))];
    return all.length ? all[all.length - 1][1].trim() : null;
};
const renderBody20 = tabNCommanderJs.match(/export function renderPendingQueue\(([^)]*)\)\s*\{([\s\S]*?)\n\}/)[2];
const resumeBtnMarkup = renderBody20.match(/<button[^>]*nc-resume-job-btn[^>]*>/);
assert.ok(resumeBtnMarkup, 'paused card renders a resume button');
const compactWidth = decl20(cssRule20('.btn-compact'), 'width');
if (resumeBtnMarkup[0].includes('btn-compact') && compactWidth && compactWidth !== 'auto') {
    const resumeRule = cssRule20('.nc-queue-item-paused .nc-resume-job-btn');
    assert.equal(decl20(resumeRule, 'width'), 'auto',
        `.btn-compact sets width: ${compactWidth}; the paused card resume button must override it with width: auto (else the info column collapses to 0 px)`);
    assert.ok(/^0\s+0\s+auto$/.test(decl20(resumeRule, 'flex') || ''), 'resume button must not grow or shrink in the card row (flex: 0 0 auto)');
}
// 2b. Normal queue card: the "Göz At" preview button also carries .btn-compact
//     (width: 100%) and must size to its content in the meta row.
const previewRule20 = cssRule20('.nc-queue-btn-preview');
assert.equal(decl20(previewRule20, 'width'), 'auto', 'preview button must override .btn-compact width with auto');
assert.ok(/^0\s+0\s+auto$/.test(decl20(previewRule20, 'flex') || ''), 'preview button must be flex: 0 0 auto');
// 2c. Halt/pause status text: full text in title, visible part clamped to 2 lines.
const haltRule20 = cssRule20('.nc-op-file-info strong.nc-op-halt-text');
assert.equal(decl20(haltRule20, '-webkit-line-clamp'), '2', 'halt status text is clamped to two lines');
assert.equal(decl20(haltRule20, 'white-space'), 'normal', 'halt status text may wrap');
assert.ok(/setNcStatusText\(fEl, view\.fileText, view\.halted\)/.test(tabNCommanderJs), 'finish view sets halt text via setNcStatusText');
assert.ok(/el\.title = halt \? text/.test(tabNCommanderJs), 'halt text is also exposed in the title tooltip');

const mainRule20 = cssRule20('.nc-queue-item-main');
assert.equal(decl20(mainRule20, 'display'), 'flex', 'card row is a flex row');
const infoRule20 = cssRule20('.nc-queue-item-info');
assert.ok(/^1/.test(decl20(infoRule20, 'flex') || '') && decl20(infoRule20, 'min-width') === '0',
    'info column takes the free width of the row');
assert.ok(decl20(cssRule20('.nc-queue-item-paused .nc-cancel-job-btn'), 'flex') === '0 0 auto', 'cancel button is never squeezed out');
const pausedStatusRule = cssRule20('.nc-queue-paused-status');
assert.notEqual(decl20(pausedStatusRule, 'overflow-wrap'), 'anywhere', 'paused status wraps by words, not per character');
assert.ok(!/word-break\s*:\s*break-all/.test(pausedStatusRule), 'paused status must not break inside words');
// No other paused-card rule may give a row child a full-row basis again.
for (const sel of ['.nc-queue-item-paused .nc-resume-job-btn', '.nc-queue-item-paused .nc-cancel-job-btn', '.nc-queue-item-paused .nc-paused-icon']) {
    assert.ok(!/(^|;)\s*width\s*:\s*100%/.test(cssRule20(sel)), `${sel} must not be width: 100%`);
}

// 2. Idle drawer: NCGetTransferStatus says is_running=false after a pause /
//    halt (total > processed). No empty "AKTİF İŞLEM" card then.
const activeM20 = tabNCommanderJs.match(/export function renderActiveJobCard\(([^)]*)\)\s*\{([\s\S]*?)\n\}/);
assert.ok(activeM20, 'renderActiveJobCard must exist');
const fakeEls20 = {};
const fakeDoc20 = { getElementById: (id) => (fakeEls20[id] = fakeEls20[id] || { style: {}, textContent: '', className: '' }) };
const renderActive20 = new Function('document', 't', 'getSourceLabel', 'ensureActiveCardLiveStreamUI', 'ncState', activeM20[1], activeM20[2])
    .bind(null, fakeDoc20, (k, d) => d || k, (k) => String(k), () => {}, { panels: { left: { source: 'local' }, right: { source: 'gdrive' } } });
renderActive20({ is_running: false, is_paused: false, processed: 0, total: 1, processed_bytes: 0, total_bytes: 1632087572, op_type: 'copy' });
assert.equal(fakeEls20['nc-queue-active-card'].style.display, 'none', 'idle status summary (paused job) must hide the active card');
renderActive20({ is_running: true, processed: 0, total: 1, op_type: 'copy' });
assert.equal(fakeEls20['nc-queue-active-card'].style.display, 'flex', 'a running job shows the active card');
renderActive20({ total_files: 3, total: 3, processed: 1, op_type: 'copy', current_file: 'a.txt' });
assert.equal(fakeEls20['nc-queue-active-card'].style.display, 'flex', 'progress events (no is_running field) still show the card');
renderActive20(null);
assert.equal(fakeEls20['nc-queue-active-card'].style.display, 'none', 'no status: hidden');

// 3. Pause wording: soft limit (app) vs Google daily limit vs permanent halt.
const haltM20 = tabNCommanderJs.match(/export function haltMessageFor\(([^)]*)\)\s*\{([\s\S]*?)\n\}/);
const fmtBytes20 = (n) => `${n}B`;
const haltMsg20 = new Function('t', 'formatQuotaTime', 'formatQuotaBytes', haltM20[1], haltM20[2])
    .bind(null, (k, d) => `T(${k})${d && d.includes('{') ? ' ' + (d.match(/\{[a-z]+\}/g) || []).join(' ') : ''}`, (iso) => (iso ? '12.11.2026 08:30' : ''), fmtBytes20);
const soft = haltMsg20({ code: 'daily_limit', reason: 'daily_soft_limit', paused: true, resume_after: '2026-11-12T08:30:00Z',
    daily_used: 700, daily_limit: 750, error: 'günlük yükleme yumuşak limitine ulaşıldı (son 24 saat: x, limit: y)' });
assert.ok(soft.includes('T(nc_halt_daily_soft_limit)') && soft.includes('700B') && soft.includes('750B'), `soft limit text with usage: ${soft}`);
assert.ok(!soft.includes('T(nc_halt_daily_limit)') && !soft.includes('nc_halt_title'), 'soft limit must not use the Google / permanent text');
assert.ok(soft.includes('T(nc_quota_paused_until)') && soft.includes('T(nc_quota_soft_limit_hint)'), 'soft limit says resumable after {time} or after raising the limit');
assert.ok(!soft.includes('yumuşak limitine'), 'the raw backend error is not repeated under the soft-limit text');
const softNoUsage = haltMsg20({ code: 'daily_limit', reason: 'daily_soft_limit', paused: true });
assert.ok(softNoUsage.includes('T(nc_halt_daily_soft_limit_nousage)') && !softNoUsage.includes('{used}'), 'no usage numbers: text without placeholders');
const google = haltMsg20({ code: 'daily_limit', reason: 'dailyLimitExceeded', paused: true, resume_after: '2026-11-12T08:30:00Z' });
assert.ok(google.includes('T(nc_halt_daily_limit_paused)') && google.includes('T(nc_quota_paused_until)'), `Google limit pause: ${google}`);
assert.ok(!google.includes('T(nc_quota_soft_limit_hint)') && !google.includes('T(nc_halt_daily_limit)'), 'Google limit pause is not the soft limit / permanent text');
const fullPaused = haltMsg20({ code: 'storage_full', paused: true });
assert.ok(fullPaused.includes('T(nc_halt_storage_full_paused)') && fullPaused.includes('T(nc_quota_paused_manual)'), `Drive full pause: ${fullPaused}`);
assert.ok(haltMsg20({ code: 'auth_invalid' }).includes('T(nc_halt_auth)'), 'permanent halts keep their text');
assert.ok(haltMsg20({ code: 'daily_limit' }).includes('T(nc_halt_daily_limit)'), 'a non-paused daily limit (upload tab) keeps its text');
const softEvil = haltMsg20({ code: 'daily_limit', reason: 'daily_soft_limit', paused: true, daily_used: '<img src=x>', daily_limit: 5 });
assert.ok(!softEvil.includes('<img'), 'only numbers reach the soft-limit text');

// Titles: "İş duraklatıldı" for a pause, "kalıcı" only for permanent halts.
const haltedHandler20 = tabNCommanderJs.match(/export function handleJobHaltedEvent\(([^)]*)\)\s*\{([\s\S]*?)\n\}/)[2];
assert.ok(/data\.paused\s*\?\s*t\('nc_pause_title'/.test(haltedHandler20), 'nc:job_halted alert title is nc_pause_title for a pause');
const finishM20 = tabNCommanderJs.match(/export function describeTransferFinish\(([^)]*)\)\s*\{([\s\S]*?)\n\}/);
const describe20 = new Function('t', 'haltMessageFor', finishM20[1], finishM20[2]).bind(null, (k) => `T(${k})`, haltMsg20);
const pausedView = describe20({ stopped: false, halt_code: 'daily_limit', halt_reason: 'daily_soft_limit', halt_paused: true,
    halt_resume_after: '2026-11-12T08:30:00Z', halt_daily_used: 700, halt_daily_limit: 750, processed: 0, total: 1 });
assert.ok(pausedView.percentText.startsWith('T(nc_pause_title)') && !pausedView.percentText.includes('nc_halt_title'), `paused status bar title: ${pausedView.percentText}`);
assert.ok(pausedView.fileText.includes('T(nc_halt_daily_soft_limit)') && pausedView.fileText.includes('700B') && !pausedView.fileText.includes('\n'),
    `paused status bar text: ${pausedView.fileText}`);
const permView = describe20({ stopped: false, halt_code: 'auth_invalid', processed: 0, total: 1 });
assert.ok(permView.percentText.startsWith('T(nc_halt_title)'), 'permanent halt keeps the "kalıcı" title');

// 4. Backend contract: the fields the UI reads.
for (const f of ['halt_reason', 'halt_paused', 'halt_daily_used', 'halt_daily_limit', 'daily_used', 'daily_limit']) {
    assert.ok(modelsGo.includes(`json:"${f},omitempty"`), `models.go must carry ${f}`);
}

// 5. New keys: all 9 languages, translated, placeholders kept; identical key sets.
const pauseKeys20 = ['nc_pause_title', 'nc_halt_daily_soft_limit', 'nc_halt_daily_soft_limit_nousage', 'nc_halt_daily_limit_paused',
    'nc_halt_storage_full_paused', 'nc_quota_soft_limit_hint'];
const seen20 = {};
let keySet20 = null;
for (const lang of supportedLangs) {
    const dict = JSON.parse(fs.readFileSync(path.join(rootDir, 'lang', `lang_${lang}.json`), 'utf8'));
    const keys = Object.keys(dict).sort().join('\n');
    if (keySet20 === null) keySet20 = keys;
    assert.equal(keys, keySet20, `lang_${lang}.json must have the same key set as lang_${supportedLangs[0]}.json`);
    for (const key of pauseKeys20) {
        assert.ok(typeof dict[key] === 'string' && dict[key].trim().length > 0, `lang_${lang}.json must define ${key}`);
        (seen20[key] = seen20[key] || new Set()).add(dict[key]);
    }
    assert.ok(dict.nc_halt_daily_soft_limit.includes('{used}') && dict.nc_halt_daily_soft_limit.includes('{limit}'),
        `lang_${lang}.json nc_halt_daily_soft_limit must keep {used} and {limit}`);
    assert.ok(!/kalıcı hata nedeniyle/.test(dict.nc_pause_title), 'pause title is not the permanent-error title');
}
for (const key of pauseKeys20) {
    assert.ok(seen20[key].size >= 8, `${key} must be translated (not copied) across languages`);
}

// 6. Archive truncation hint: element, JS wiring, backend JSON names, 9-language keys.
{
    const idx = fs.readFileSync(path.join(rootDir, 'frontend', 'index.html'), 'utf8');
    assert.ok(idx.includes('id="nc-prop-archive-more-indicator"'), 'index.html must define nc-prop-archive-more-indicator');
    const ncSrc = fs.readFileSync(path.join(rootDir, 'frontend', 'src', 'modules', 'tabNCommander.js'), 'utf8');
    for (const f of ['archive_partial', 'archive_has_more_files', 'archive_more_files_count', 'nc_prop_archive_more', 'nc_prop_archive_partial']) {
        assert.ok(ncSrc.includes(f), `tabNCommander.js must use ${f}`);
    }
    const propsGo = fs.readFileSync(path.join(rootDir, 'pkg', 'ncommander', 'properties.go'), 'utf8');
    for (const f of ['archive_partial', 'archive_has_more_files', 'archive_more_files_count']) {
        assert.ok(propsGo.includes(`json:"${f},omitempty"`), `properties.go must carry ${f}`);
    }
    for (const lang of supportedLangs) {
        const dict = JSON.parse(fs.readFileSync(path.join(rootDir, 'lang', `lang_${lang}.json`), 'utf8'));
        for (const k of ['nc_prop_archive_more', 'nc_prop_archive_partial']) {
            assert.ok(typeof dict[k] === 'string' && dict[k].includes('{n}'), `lang_${lang}.json ${k} must keep {n}`);
        }
    }
}

// 7. Windows data folder migration notice: literal placeholder filling
//    (function replacer), statuses, no setup guide over a pending migration,
//    9-language keys with their placeholders.
{
    const settingsSrc = fs.readFileSync(path.join(rootDir, 'frontend', 'src', 'modules', 'settings.js'), 'utf8');
    const fillMatch = settingsSrc.match(/export function fillMigrationPlaceholders\(([^)]*)\)\s*\{([\s\S]*?)\n\}/);
    assert.ok(fillMatch, 'fillMigrationPlaceholders must be exported from settings.js');
    const fill = new Function(...fillMatch[1].split(',').map((x) => x.trim()), fillMatch[2]);
    const st = { migration_source: "C:\\Program Files\\GDriveTools$&$1$'$`", base_dir: 'C:\\Users\\u$$\\AppData', migration_error: 'x $& y' };
    assert.equal(fill('{source}|{target}|{error}|{source}', st),
        "C:\\Program Files\\GDriveTools$&$1$'$`|C:\\Users\\u$$\\AppData|x $& y|C:\\Program Files\\GDriveTools$&$1$'$`",
        'placeholders must be filled literally, every occurrence');
    assert.equal(fill('no placeholders', st), 'no placeholders');
    assert.equal(fill('{source}', {}), '');
    assert.ok(fillMatch[2].includes('(_, key) => values[key])'), 'a function replacer must be used');
    for (const s of ['failed', 'cleanup_failed', 'elevated', 'datadir_unusable', 'other_instance', 'datadir_roaming', 'shelved']) {
        assert.ok(settingsSrc.includes(`${s}: [`), `notice for status ${s} must exist`);
    }
    const guide = settingsSrc.match(/export async function checkAndShowInitialSetupGuide\(\)\s*\{([\s\S]*?)\n\}/);
    assert.ok(guide && guide[1].includes('await migrationNoticePromise') && guide[1].includes('MIGRATION_BLOCKING_STATUSES'),
        'the setup guide must wait for the migration notice and skip while a migration is pending');
    assert.ok(/const MIGRATION_BLOCKING_STATUSES = \['failed', 'elevated', 'datadir_unusable', 'other_instance'\]/.test(settingsSrc));
    assert.ok(/const MIGRATION_QUIT_STATUSES = \['other_instance'\]/.test(settingsSrc) && /MIGRATION_QUIT_STATUSES\.includes\(kind\)[\s\S]{0,80}Quit\(\)/.test(settingsSrc),
        'a second instance blocked by the session guard must close after the notice');
    const appGo = fs.readFileSync(path.join(rootDir, 'app.go'), 'utf8');
    for (const f of ['migration_status', 'migration_source', 'migration_error']) {
        assert.ok(appGo.includes(`json:"${f}"`), `SetupStatus must carry ${f}`);
    }
    const keys = { datadir_migration_title: [], datadir_migration_failed: ['{source}', '{target}', '{error}'],
        datadir_migration_cleanup_failed: ['{source}', '{target}', '{error}'], datadir_migration_elevated: ['{source}'], datadir_unusable: ['{source}'],
        datadir_other_instance: [], datadir_roaming: ['{target}'], datadir_migration_shelved: ['{target}', '{error}'] };
    for (const lang of supportedLangs) {
        const dict = JSON.parse(fs.readFileSync(path.join(rootDir, 'lang', `lang_${lang}.json`), 'utf8'));
        for (const [k, ph] of Object.entries(keys)) {
            assert.ok(typeof dict[k] === 'string' && dict[k].length > 0, `lang_${lang}.json must define ${k}`);
            for (const p of ph) assert.ok(dict[k].includes(p), `lang_${lang}.json ${k} must keep ${p}`);
        }
    }
}

console.log('✅ Suite 20 passed: paused card layout, pause vs permanent wording, idle active card, data folder notice and 9-language keys verified.');

// =========================================================================
// TEST SUITE 21: Content-Security-Policy (hardening plan 2, phase F3)
// =========================================================================
console.log('\n--- Suite 21: Content-Security-Policy Meta Tag & CSP-Safe Sources ---');
{
    const indexHtml = fs.readFileSync(path.join(__dirname, 'index.html'), 'utf8');
    // Comments explain the policy and quote directive names; judge markup only.
    const markup = indexHtml.replace(/<!--[\s\S]*?-->/g, '');

    // 1. Exactly one CSP meta tag, inside <head>, before the first script/stylesheet.
    const metaRe = /<meta\s+http-equiv="Content-Security-Policy"\s+content="([^"]+)"\s*\/?>/gi;
    const metas = [...markup.matchAll(metaRe)];
    assert.equal(metas.length, 1, 'index.html must carry exactly one CSP <meta http-equiv> tag');
    const metaPos = metas[0].index;
    assert.ok(metaPos < markup.indexOf('</head>'), 'CSP meta must be inside <head>');
    const firstScript = markup.search(/<script\b/i);
    const firstStyle = markup.search(/<link\b[^>]*rel="stylesheet"/i);
    assert.ok(firstScript === -1 || metaPos < firstScript, 'CSP meta must precede every <script> of the page');
    assert.ok(firstStyle === -1 || metaPos < firstStyle, 'CSP meta must precede the stylesheet link');

    // 2. Directive content.
    const policy = metas[0][1];
    const directives = new Map(policy.split(';').map((d) => d.trim()).filter(Boolean).map((d) => {
        const [name, ...values] = d.split(/\s+/);
        return [name.toLowerCase(), values];
    }));
    assert.deepEqual(directives.get('default-src'), ["'self'"], "default-src must be 'self'");
    assert.deepEqual(directives.get('script-src'), ["'self'"], "script-src must be exactly 'self'");
    assert.deepEqual(directives.get('object-src'), ["'none'"], "object-src must be 'none'");
    assert.deepEqual(directives.get('base-uri'), ["'none'"], "base-uri must be 'none'");
    assert.deepEqual(directives.get('form-action'), ["'none'"], "form-action must be 'none'");
    assert.deepEqual(directives.get('connect-src'), ["'self'"], "connect-src must be 'self' (IPC is postMessage, not network)");
    assert.deepEqual(directives.get('frame-src'), ["'none'"], "frame-src must be 'none' (no iframe previews)");
    assert.deepEqual(directives.get('img-src'), ["'self'", 'data:'], "img-src must be 'self' data: (F3 image preview uses data: URIs)");
    for (const name of ['script-src-elem', 'script-src-attr', 'worker-src']) {
        const v = directives.get(name);
        assert.ok(!v || !v.some((x) => x !== "'self'" && x !== "'none'"), `${name} must not widen script sources`);
    }
    assert.ok(!/unsafe-eval|wasm-unsafe-eval|unsafe-hashes|strict-dynamic/i.test(policy), 'policy must not allow eval-like execution');
    for (const [name, values] of directives) {
        if (name.startsWith('script-src') || name === 'default-src') {
            assert.ok(!values.includes("'unsafe-inline'"), `${name} must not contain 'unsafe-inline'`);
        }
        for (const v of values) {
            assert.ok(!/^(https?:|wss?:|\*|blob:|filesystem:)/i.test(v) && !/[a-z0-9-]+\.[a-z]{2,}/i.test(v),
                `${name} must not list a remote origin, wildcard or blob: (found ${v})`);
        }
    }
    assert.ok(!/frame-ancestors/i.test(policy), 'frame-ancestors is ignored in <meta>; do not pretend it protects anything');

    // 3. index.html: no inline script bodies and no inline event handlers.
    const scripts = [...markup.matchAll(/<script\b([^>]*)>([\s\S]*?)<\/script>/gi)];
    assert.ok(scripts.length >= 1, 'index.html must still load the module entry script');
    for (const [, attrs, body] of scripts) {
        assert.ok(/\bsrc="/.test(attrs), `every <script> must be external (found <script${attrs}>)`);
        assert.equal(body.trim(), '', 'external <script> tags must have an empty body');
    }
    const onAttr = markup.match(/<[a-z][^>]*\son[a-z]+\s*=/i);
    assert.equal(onAttr, null, `index.html must not use inline on* event handler attributes (found ${onAttr && onAttr[0].slice(0, 80)})`);
    assert.ok(!/javascript:/i.test(markup), 'index.html must not contain javascript: URLs');

    // 4. Frontend JS: nothing the policy would refuse at runtime.
    const jsFiles = [];
    const walk = (dir) => {
        for (const ent of fs.readdirSync(dir, { withFileTypes: true })) {
            const p = path.join(dir, ent.name);
            if (ent.isDirectory()) walk(p);
            else if (ent.name.endsWith('.js')) jsFiles.push(p);
        }
    };
    walk(path.join(__dirname, 'src'));
    walk(path.join(__dirname, 'wailsjs'));
    assert.ok(jsFiles.length >= 15, `expected the frontend sources to be scanned (found ${jsFiles.length})`);
    const forbidden = [
        [/(^|[^.\w$])eval\s*\(/, 'eval('],
        [/new\s+Function\s*\(/, 'new Function('],
        [/document\.write(ln)?\s*\(/, 'document.write('],
        [/\bset(Timeout|Interval)\s*\(\s*['"`]/, 'string-argument setTimeout/setInterval'],
        [/\.setAttribute\s*\(\s*['"]on[a-z]+['"]/i, "setAttribute('on…')"],
        [/javascript:/i, 'javascript: URL'],
        [/\bimport\s*\(\s*['"`]https?:/, 'remote dynamic import'],
    ];
    for (const file of jsFiles) {
        const code = fs.readFileSync(file, 'utf8').replace(/\/\*[\s\S]*?\*\//g, '').replace(/(^|[^:'"`])\/\/.*$/gm, '$1');
        const rel = path.relative(__dirname, file);
        for (const [re, label] of forbidden) {
            assert.ok(!re.test(code), `${rel} must not use ${label} (blocked by the CSP)`);
        }
        // Inline handlers inside JS-built markup would be dropped by script-src 'self'.
        const inlineHandler = code.match(/<[a-z][^<>]*\son(click|change|input|error|load|mouse\w*|key\w*|submit|focus|blur)\s*=\s*["'\\]/i);
        assert.equal(inlineHandler, null, `${rel} must not build markup with inline on* handlers (found ${inlineHandler && inlineHandler[0].slice(0, 80)})`);
        assert.ok(!/<script\b/i.test(code), `${rel} must not build <script> markup`);
        assert.ok(!/https?:\/\/[^'"`\s]+\.(js|css|woff2?|png|jpe?g|svg)\b/i.test(code), `${rel} must not reference remote scripts, styles, fonts or images`);
    }
}
console.log('✅ Suite 21 passed: CSP meta present and strict, no inline scripts/handlers, no eval-like or remote sources in frontend JS.');

// =========================================================================
// TEST SUITE 22: Configurable Tab Visibility in Settings (v3.5.0)
// =========================================================================
console.log('\n--- Suite 22: Configurable Tab Visibility & NCommander Default ---');
{
    const indexHtml = fs.readFileSync(path.join(__dirname, 'index.html'), 'utf8');
    const navMatch = indexHtml.match(/<nav\s+id="main-tab-nav"[\s\S]*?<\/nav>/);
    assert.ok(navMatch, 'index.html must define <nav id="main-tab-nav">');
    assert.ok(navMatch[0].includes('style="display: none;"'), '#main-tab-nav must default to hidden on startup');
    const ncPos = navMatch[0].indexOf('id="tab-btn-ncommander"');
    const dlPos = navMatch[0].indexOf('id="tab-btn-download"');
    const upPos = navMatch[0].indexOf('id="tab-btn-upload"');
    const cmpPos = navMatch[0].indexOf('id="tab-btn-compare"');
    const gmPos = navMatch[0].indexOf('id="tab-btn-gmail"');
    assert.ok(ncPos > 0 && dlPos > ncPos && upPos > dlPos && cmpPos > upPos && gmPos > cmpPos,
        'tab-btn-ncommander must appear first (leftmost) before optional tabs');

    const tabsBoxMatch = indexHtml.match(/<div\s+id="settings-visible-tabs-list"[\s\S]*?<\/div>\s*<\/div>/);
    assert.ok(tabsBoxMatch, 'index.html must define #settings-visible-tabs-list');
    for (const id of ['show-tab-download-checkbox', 'show-tab-upload-checkbox', 'show-tab-compare-checkbox', 'show-tab-gmail-checkbox']) {
        assert.ok(tabsBoxMatch[0].includes(`id="${id}"`), `settings visible tabs must include ${id}`);
        assert.ok(!tabsBoxMatch[0].includes(`id="${id}" checked`), `${id} must be unchecked by default`);
    }
    assert.ok(!tabsBoxMatch[0].includes('ncommander'), 'settings visible tabs must NOT include NCommander');
    assert.ok(indexHtml.includes('id="nc-toolbar-app-badge"'), 'NCommander toolbar badge must have id="nc-toolbar-app-badge"');
    const settingsJs = fs.readFileSync(path.join(__dirname, 'src', 'modules', 'settings.js'), 'utf8');
    assert.ok(settingsJs.includes('nc-toolbar-app-badge') && settingsJs.includes("anyOptionalVisible ? 'none' : ''"),
        'settings.js must hide nc-toolbar-app-badge whenever optional tabs are shown');
    assert.ok(indexHtml.includes('id="tab-header-context-menu"') && indexHtml.includes('id="ctx-tab-hide"'),
        'index.html must define tab-header-context-menu and ctx-tab-hide');
    assert.ok(settingsJs.includes('tab-header-context-menu') && settingsJs.includes('ctx-tab-hide'),
        'settings.js must wire right-click hide menu for optional tab headers');

    for (const langFile of fs.readdirSync(path.join(rootDir, 'lang')).filter((f) => f.endsWith('.json'))) {
        const dict = JSON.parse(fs.readFileSync(path.join(rootDir, 'lang', langFile), 'utf8'));
        assert.ok(dict.settings_visible_tabs_title, `${langFile} missing settings_visible_tabs_title`);
        assert.ok(dict.settings_visible_tabs_desc, `${langFile} missing settings_visible_tabs_desc`);
        assert.ok(dict.tab_ctx_hide, `${langFile} missing tab_ctx_hide`);
    }
}
console.log('✅ Suite 22 passed: Configurable tab visibility markup, NCommander leftmost default & 9-language keys verified.');

// Suite 22b: NCommander column width normalization when columns are hidden/resized
{
    assert.ok(tabNCommanderJs.includes('export function computeEffectiveColumnWidths('),
        'tabNCommander.js must export computeEffectiveColumnWidths');
    assert.ok(/applyColumnConfig[\s\S]*?computeEffectiveColumnWidths\(cfg\.widths,\s*visibleCols\)/.test(tabNCommanderJs),
        'applyColumnConfig must normalize visible column widths to 100%');
    assert.ok(/setupColumnResizers[\s\S]*?startWidths = computeEffectiveColumnWidths\(/.test(tabNCommanderJs),
        'setupColumnResizers must initialize dragging from effective widths');

    // Evaluate computeEffectiveColumnWidths with default config directly
    const fnMatch = tabNCommanderJs.match(/export function computeEffectiveColumnWidths\(widths, visibleCols\) \{[\s\S]*?\n\}/);
    assert.ok(fnMatch, 'computeEffectiveColumnWidths body must be extractable');
    const DEFAULT_COLUMN_CONFIG = { widths: { name: 38, owner: 20, ext: 14, size: 12, date: 16 } };
    const compute = new Function('DEFAULT_COLUMN_CONFIG', fnMatch[0].replace(/^export /, '') + '\nreturn computeEffectiveColumnWidths;')(DEFAULT_COLUMN_CONFIG);

    const w1 = compute(DEFAULT_COLUMN_CONFIG.widths, ['name', 'date']);
    assert.strictEqual(w1.name, 84);
    assert.strictEqual(w1.date, 16);
    assert.strictEqual(Math.round((w1.name + w1.date) * 10) / 10, 100);

    const w2 = compute(DEFAULT_COLUMN_CONFIG.widths, ['name', 'size', 'date']);
    assert.strictEqual(w2.name, 72);
    assert.strictEqual(w2.size, 12);
    assert.strictEqual(w2.date, 16);
    assert.strictEqual(Math.round((w2.name + w2.size + w2.date) * 10) / 10, 100);

    const w3 = compute({ name: 5, owner: 20, ext: 14, size: 12, date: 90 }, ['name', 'date']);
    assert.ok(w3.name >= 25, `name width must stay >= 25%, got ${w3.name}`);
    assert.strictEqual(Math.round((w3.name + w3.date) * 10) / 10, 100);
}
console.log('✅ Column width normalization checks passed.');

// =========================================================================
console.log('\n--- Suite 23: Admin verification gate, badges and language refresh ---');
{
    const indexHtml = fs.readFileSync(path.join(__dirname, 'index.html'), 'utf8');
    const cloudRelaySettingsJs = fs.readFileSync(path.join(__dirname, 'src', 'modules', 'cloudRelaySettings.js'), 'utf8');
    const settingsJs = fs.readFileSync(path.join(__dirname, 'src', 'modules', 'settings.js'), 'utf8');
    const mainJs = fs.readFileSync(path.join(__dirname, 'src', 'main.js'), 'utf8');

    assert.ok(/<fieldset id="cloudrelay-admin-protected" disabled/.test(indexHtml),
        'Admin-only fields must be inside a default-disabled fieldset');
    const verifyPos = indexHtml.indexOf('id="btn-cloudrelay-admin-verify"');
    const adminPassPos = indexHtml.indexOf('id="cloudrelay-admin-password"');
    const protectedPos = indexHtml.indexOf('id="cloudrelay-admin-protected"');
    assert.ok(verifyPos > 0 && adminPassPos > 0 && verifyPos > adminPassPos && verifyPos < protectedPos,
        'Current Admin password and its Verify button must remain outside the protected fieldset');
    assert.ok(indexHtml.includes('id="cloudrelay-admin-same-hint"'),
        'index.html must include the admin_same_as_supervisor warning');
    assert.ok(indexHtml.includes('id="cloudrelay-admin-gate-hint"'),
        'index.html must include the verify-first hint');

    assert.ok(cloudRelaySettingsJs.includes('RelayVerifyAdminPassword'),
        'cloudRelaySettings.js must call RelayVerifyAdminPassword');
    assert.ok(cloudRelaySettingsJs.includes('resetCloudRelayAdminGate(') &&
        cloudRelaySettingsJs.includes('setCloudRelayAdminLocked('),
        'cloudRelaySettings.js must implement the admin gate state');
    assert.ok(/resetCloudRelayAdminGate\(\{ keepResult: true \}\)/.test(cloudRelaySettingsJs),
        'Admin password change must clear and relock the gate while keeping the result message');
    assert.ok(cloudRelaySettingsJs.includes('admin_same_as_supervisor'),
        'cloudRelaySettings.js must consume admin_same_as_supervisor');
    assert.ok(cloudRelaySettingsJs.includes('settings_cloudrelay_sup_badge_relay_off'),
        'cloudRelaySettings.js must render the Active (Relay Off) badge state');
    assert.ok(settingsJs.includes('resetCloudRelayAdminGate()'),
        'settings.js must reset the admin gate on settings open/close');
    assert.ok(mainJs.includes('refreshCloudRelayBadgeTexts()'),
        'main.js must refresh dynamic relay badge text on language change');

    for (const badgeId of ['cloudrelay-supervisor-badge', 'cloudrelay-status-badge']) {
        const tag = indexHtml.match(new RegExp(`<span[^>]*id="${badgeId}"[^>]*>`));
        assert.ok(tag, `index.html must define ${badgeId}`);
        assert.ok(!tag[0].includes('data-i18n'),
            `${badgeId} must not carry a static data-i18n label (it overwrites live state)`);
    }

    const newKeys = [
        'settings_cloudrelay_sup_badge_relay_off',
        'settings_cloudrelay_admin_btn_verify',
        'settings_cloudrelay_admin_verifying',
        'settings_cloudrelay_admin_verify_required',
        'settings_cloudrelay_admin_verify_ok',
        'settings_cloudrelay_admin_verify_bad',
        'settings_cloudrelay_admin_same_hint'
    ];
    for (const lang of supportedLangs) {
        const dict = JSON.parse(fs.readFileSync(path.join(rootDir, 'lang', `lang_${lang}.json`), 'utf8'));
        for (const key of newKeys) {
            assert.ok(typeof dict[key] === 'string' && dict[key].trim().length > 0,
                `lang_${lang}.json must define ${key}`);
        }
        assert.ok(!/parolayı değiştirmek|rotate the supervisor password|Supervisor-Passwort zu ändern/i.test(dict.settings_cloudrelay_sup_desc),
            `lang_${lang}.json supervisor description must not claim password rotation`);
    }
}
console.log('✅ Suite 23 passed: Admin verify gate, dynamic badges and 9-language keys verified.');

// =========================================================================
console.log('\n--- Suite 24: NCommander USB drive detection/refresh ---');
{
    const fnMatch = tabNCommanderJs.match(/export function driveListSignature\(drives\) \{[\s\S]*?\n\}/);
    assert.ok(fnMatch, 'driveListSignature must be extractable from tabNCommander.js');
    const driveListSignature = new Function(fnMatch[0].replace(/^export /, '') + '\nreturn driveListSignature;')();

    const drives = [
        { full_path: 'C:\\', name: 'C: (Sürücü)', type_label: 'Yerel Disk' },
        { full_path: 'D:\\', name: 'D: (Sürücü)', type_label: 'Yerel Disk' },
    ];
    assert.equal(driveListSignature(drives), driveListSignature(drives.map(d => ({ ...d }))),
        'unchanged drive lists must have the same signature');
    assert.notEqual(driveListSignature(drives), driveListSignature([...drives, { full_path: 'E:\\', name: 'E: (Sürücü)', type_label: 'Yerel Disk' }]),
        'a newly attached USB drive must change the signature');
    assert.notEqual(driveListSignature(drives), driveListSignature([drives[0]]),
        'a removed drive must change the signature');

    assert.ok(/refreshBtn\.onclick = async \(\) => \{[\s\S]*?await loadDrives\(\)/.test(tabNCommanderJs),
        'the local panel Refresh button must reload the drive list');
    assert.ok(tabNCommanderJs.includes('startDriveAutoRefresh()') &&
        tabNCommanderJs.includes('setInterval(') &&
        tabNCommanderJs.includes("addEventListener('visibilitychange'") &&
        tabNCommanderJs.includes("addEventListener('focus'"),
        'NCommander must poll and focus-refresh the drive list');
    assert.ok(/if \(hadDrivesSnapshot\)[\s\S]*?isComputerRoot\(panel\)[\s\S]*?loadPanel\(panelId/.test(tabNCommanderJs),
        'a drive-list change must refresh local panels at the computer root');
}
console.log('✅ Suite 24 passed: USB drive list refresh, polling and add/remove-signature checks verified.');

// =========================================================================
console.log('\n--- Suite 25: Dropbox cloud accounts and NCommander integration ---');
{
    assert.ok(indexHtml.includes('id="btn-add-gdrive-account"'), 'Google account add button must remain');
    assert.ok(indexHtml.includes('id="btn-add-dropbox-full"'), 'Full Dropbox add button must exist');
    assert.ok(indexHtml.includes('id="btn-add-dropbox-appfolder"'), 'App Folder add button must exist');
    assert.ok(indexHtml.includes('id="dropbox-accounts-list"'), 'Dropbox account list must exist');
    assert.ok(indexHtml.includes('id="dropbox-integration-hint"'), 'Dropbox configuration hint must exist');
    assert.ok(indexHtml.includes('data-i18n="acc_section_title"') &&
        indexHtml.includes('data-i18n="acc_dropbox_group"'), 'cloud account section translations must be wired');

    const settingsSrc = fs.readFileSync(path.join(__dirname, 'src', 'modules', 'settings.js'), 'utf8');
    assert.ok(settingsSrc.includes('export async function loadAndRenderDropboxAccounts()'),
        'settings.js must export the Dropbox account renderer');
    assert.ok(settingsSrc.includes("loadAndRenderDropboxAccounts();"),
        'opening settings must load Dropbox accounts');
    assert.ok(settingsSrc.includes("AddNewDropboxAccount(mode)") &&
        settingsSrc.includes("RemoveDropboxAccount(btn.dataset.id)") &&
        settingsSrc.includes("RefreshDropboxAccountQuota(btn.dataset.id)"),
        'settings.js must call all Dropbox account lifecycle methods');
    assert.ok(settingsSrc.includes('GetDropboxIntegrationStatus'),
        'settings.js must query the Dropbox integration status');
    assert.ok(settingsSrc.includes('window.ncReloadDropboxAccounts'),
        'settings.js must refresh NCommander after Dropbox account changes');

    assert.ok(tabNCommanderJs.includes('dropboxAccounts: []'), 'NCommander state must hold Dropbox accounts');
    assert.ok(tabNCommanderJs.includes('dropboxIntegrationStatus'),
        'NCommander state must hold Dropbox integration modes');
    assert.ok(tabNCommanderJs.includes('export async function loadDropboxAccounts()'),
        'NCommander must load Dropbox accounts');
    assert.ok(tabNCommanderJs.includes('window.ncReloadDropboxAccounts = loadDropboxAccounts'),
        'NCommander must expose the Dropbox account reload hook');
    assert.ok(tabNCommanderJs.includes('export async function handleAddNewDropboxAccountFromNC'),
        'NCommander must add Dropbox accounts from its source picker');
    assert.ok(tabNCommanderJs.includes('dropbox:add_new_full') &&
        tabNCommanderJs.includes('dropbox:add_new_app_folder'),
        'NCommander must offer separate Full Dropbox and App Folder add options');
    assert.ok(tabNCommanderJs.includes('nc_source_dropbox') &&
        tabNCommanderJs.includes('nc_dropbox_accounts_group'),
        'NCommander must render the Dropbox source group');
    assert.ok(/isDropboxPanel[\s\S]*?ncCtxMerge\.style\.display[\s\S]*?ncCtxDedup\.style\.display/.test(tabNCommanderJs),
        'Drive-only merge/dedup menu items must be hidden for Dropbox panels');
    assert.ok(/function getSourceBadgeLabel[\s\S]*?getProviderMeta\('dropbox'\)/.test(tabNCommanderJs),
        'Dropbox must have a source badge');
    assert.ok(/if \(source\.startsWith\('dropbox:'\)\) \{[\s\S]*?Dropbox/.test(tabNCommanderJs),
        'Dropbox must have breadcrumb support');
    assert.ok(tabCompareJs.includes('ncState.dropboxAccounts'),
        'Compare tab source signature must include Dropbox accounts');

    const diffListCoreJs = fs.readFileSync(path.join(__dirname, 'src', 'modules', 'diffListCore.js'), 'utf8');
    const fnMatch = diffListCoreJs.match(/export function sourceKindClass\(kind, profiles\) \{[\s\S]*?\n\}/);
    assert.ok(fnMatch, 'sourceKindClass must be extractable from diffListCore.js');
    const sourceKindClass = new Function(fnMatch[0].replace(/^export /, '') + '\nreturn sourceKindClass;')();
    assert.equal(sourceKindClass('dropbox:acc-1', []), 'dropbox');
    assert.equal(sourceKindClass('DROPBOX:ACC-1', []), 'dropbox');
    assert.equal(sourceKindClass('gdrive:acc-1', []), 'gdrive');
    assert.notEqual(sourceKindClass('dropbox:acc-1', []), 'gdrive',
        'Dropbox must be a distinct compare source class');

    const newKeys = [
        'acc_section_title',
        'acc_section_desc',
        'acc_google_group',
        'acc_add_google',
        'acc_google_none',
        'acc_dropbox_group',
        'acc_dropbox_generic',
        'acc_add_dropbox_full',
        'acc_add_dropbox_appfolder',
        'acc_dropbox_access_full',
        'acc_dropbox_access_appfolder',
        'acc_dropbox_none',
        'acc_dropbox_not_configured',
        'acc_dropbox_browser_opening',
        'acc_dropbox_login_title',
        'acc_dropbox_added',
        'acc_dropbox_remove_confirm',
        'nc_source_dropbox',
        'nc_dropbox_accounts_group',
        'nc_add_dropbox_full',
        'nc_add_dropbox_app_folder',
        'log_ui_tabncommander_dropbox_add',
    ];
    for (const lang of supportedLangs) {
        const dict = JSON.parse(fs.readFileSync(path.join(rootDir, 'lang', `lang_${lang}.json`), 'utf8'));
        for (const key of newKeys) {
            assert.ok(typeof dict[key] === 'string' && dict[key].trim().length > 0,
                `lang_${lang}.json must define ${key}`);
        }
        assert.ok(dict.nc_dropbox_accounts_group.includes('{count}'),
            `lang_${lang}.json nc_dropbox_accounts_group must keep {count}`);
        assert.ok(dict.acc_dropbox_remove_confirm.includes('{email}'),
            `lang_${lang}.json acc_dropbox_remove_confirm must keep {email}`);
    }
}
console.log('✅ Suite 25 passed: Dropbox account UI, NCommander source picker, compare classification and 9-language keys verified.');

// =========================================================================
console.log('\n--- Suite 26: Provider identity, labels and panel badges ---');
{
    assert.equal(getProviderIdForSource('local', []), 'local');
    assert.equal(getProviderIdForSource('gdrive:acc-1', []), 'gdrive');
    assert.equal(getProviderIdForSource('GDRIVE:ACC-1', []), 'gdrive');
    assert.equal(getProviderIdForSource('dropbox:acc-1', []), 'dropbox');
    assert.equal(getProviderIdForSource('DROPBOX:ACC-1', []), 'dropbox');
    assert.equal(getProviderIdForSource('gdrive_link:profile-1', []), 'gdrive');
    assert.equal(getProviderIdForSource('link-profile', [{ id: 'link-profile', protocol: 'gdrive_link' }]), 'gdrive');
    assert.equal(getProviderIdForSource('sftp-profile', [{ id: 'sftp-profile', protocol: 'sftp' }]), 'sftp');
    assert.equal(getProviderIdForSource('nc-profile', [{ id: 'nc-profile', protocol: 'ncshare' }]), 'ncshare');
    assert.equal(getProviderIdForSource('ftp-profile', [{ id: 'ftp-profile', protocol: 'ftp' }]), 'ftp');

    const gdriveMeta = getProviderMeta('gdrive');
    const dropboxMeta = getProviderMeta('dropbox');
    assert.equal(gdriveMeta.name, 'Google Drive');
    assert.equal(dropboxMeta.name, 'Dropbox');
    assert.ok(gdriveMeta.iconHtml.includes('<svg') && gdriveMeta.iconHtml.includes('provider-svg'),
        'Google Drive must have an SVG provider glyph');
    assert.ok(dropboxMeta.iconHtml.includes('<svg') && dropboxMeta.iconHtml.includes('provider-svg'),
        'Dropbox must have an SVG provider glyph');
    assert.ok(isCloudProvider('gdrive') && isCloudProvider('dropbox'));
    assert.ok(!isCloudProvider('local') && !isCloudProvider('ftp'));

    assert.equal(formatCloudSourceLabel('gdrive', 'user@example.com'),
        'Google Drive — user@example.com');
    assert.equal(formatCloudSourceLabel('gdrive', 'user@example.com', '', ':'),
        'Google Drive: user@example.com');
    assert.equal(formatCloudSourceLabel('dropbox', 'user@example.com', 'Full Dropbox'),
        'Dropbox — user@example.com (Full Dropbox)');
    assert.equal(formatCloudSourceLabel('dropbox', 'user@example.com', 'App Folder', ':'),
        'Dropbox: user@example.com (App Folder)');
    assert.equal(formatCloudSourceLabel('gdrive', ''), 'Google Drive');

    assert.ok(indexHtml.includes('id="nc-left-provider-badge"') &&
        indexHtml.includes('id="nc-right-provider-badge"'),
        'both NCommander panels must have provider badges');
    assert.ok(tabNCommanderJs.includes('function updateProviderBadge') &&
        tabNCommanderJs.includes('updateProviderBadge(panelId)'),
        'NCommander must update the panel provider badge');
    assert.ok(tabNCommanderJs.includes('formatCloudSourceLabel'),
        'NCommander labels must use the shared provider formatter');
    assert.ok(tabNCommanderJs.includes('${gdriveName} — ${email}${isDef}') &&
        tabNCommanderJs.includes('${dropboxName} — ${email} (${mode})'),
        'source options must include provider name and account');
    assert.ok(!tabNCommanderJs.includes('☁️ ${email} (${mode})'),
        'Dropbox source options must not reuse the generic cloud icon');
    assert.ok(tabNCommanderJs.includes("getProviderMeta('gdrive').name") &&
        tabNCommanderJs.includes("getProviderMeta('dropbox').name"),
        'source labels must use provider names');

    assert.ok(styleCss.includes('.nc-provider-badge') &&
        styleCss.includes('.nc-provider-badge:empty') &&
        styleCss.includes('.nc-provider-badge__name') &&
        styleCss.includes('.provider-gdrive .provider-svg') &&
        styleCss.includes('.provider-dropbox .provider-svg'),
        'provider badge and provider icon styles must exist');

    const providerTranslationKeys = [
        'nc_source_gdrive',
        'nc_source_dropbox',
        'nc_gdrive_accounts_group',
        'nc_dropbox_accounts_group'
    ];
    for (const lang of supportedLangs) {
        const dict = JSON.parse(fs.readFileSync(path.join(rootDir, 'lang', `lang_${lang}.json`), 'utf8'));
        for (const key of providerTranslationKeys) {
            assert.ok(typeof dict[key] === 'string' && dict[key].trim().length > 0,
                `lang_${lang}.json must define ${key}`);
            assert.ok(!dict[key].includes('☁️'),
                `lang_${lang}.json ${key} must not use the ambiguous cloud icon`);
        }
        assert.ok(dict.nc_gdrive_accounts_group.includes('{count}'),
            `lang_${lang}.json nc_gdrive_accounts_group must keep {count}`);
        assert.ok(dict.nc_dropbox_accounts_group.includes('{count}'),
            `lang_${lang}.json nc_dropbox_accounts_group must keep {count}`);
    }
}
console.log('✅ Suite 26 passed: Provider glyphs, labels, panel badges, source options and 9-language labels verified.');

console.log('\n=======================================================');
console.log('🎉 ALL FRONTEND REGRESSION & SECURITY TESTS PASSED (26/26)!');
console.log('=======================================================\n');
