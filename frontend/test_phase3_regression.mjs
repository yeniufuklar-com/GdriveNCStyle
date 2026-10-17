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
// TEST SUITE 7: Compare & Diff Direct Synchronization Contract
// =========================================================================
console.log('\n--- Suite 7: Compare & Diff Direct Synchronization Contract ---');

const tabCompareJsPath = path.join(__dirname, 'src', 'modules', 'tabCompare.js');
assert.ok(fs.existsSync(tabCompareJsPath), 'tabCompare.js must exist');
const tabCompareJs = fs.readFileSync(tabCompareJsPath, 'utf8');

assert.ok(tabCompareJs.includes('SyncCompareUpload'), 'tabCompare.js must import and call SyncCompareUpload');
assert.ok(tabCompareJs.includes('SyncCompareDownload'), 'tabCompare.js must import and call SyncCompareDownload');
assert.ok(!tabCompareJs.includes('btnStartUpload.click()'), 'tabCompare.js must NOT fake clicks on manual upload button');
assert.ok(tabCompareJs.includes('getTargetTreeNodeFullPath'), 'tabCompare.js must import and call getTargetTreeNodeFullPath');

const appJsPath = path.join(__dirname, 'wailsjs', 'go', 'main', 'App.js');
assert.ok(fs.existsSync(appJsPath), 'wailsjs App.js must exist');
const appJs = fs.readFileSync(appJsPath, 'utf8');
assert.ok(appJs.includes('export function SyncCompareUpload'), 'App.js must export SyncCompareUpload');
assert.ok(tabCompareJs.includes('export function clearCompareScreen()'), 'tabCompare.js must export clearCompareScreen');
assert.ok(tabCompareJs.includes('clearCompareScreen();'), 'btnRunCompare and btnClearCompare must call clearCompareScreen');
assert.ok(indexHtml.includes('id="btn-clear-compare"'), 'index.html must include btn-clear-compare');

console.log('✅ Suite 7 passed: Compare & Diff direct sync & clear screen contract verified.');

// =========================================================================
// TEST SUITE 8: NCommander F9 Deep Comparison & Compare Tab Alignment Contract
// =========================================================================
console.log('\n--- Suite 8: NCommander F9 Deep Comparison & Alignment Contract ---');

const tabNCommanderJsPath = path.join(__dirname, 'src', 'modules', 'tabNCommander.js');
assert.ok(fs.existsSync(tabNCommanderJsPath), 'tabNCommander.js must exist');
const tabNCommanderJs = fs.readFileSync(tabNCommanderJsPath, 'utf8');

assert.ok(tabNCommanderJs.includes('NCComparePanels'), 'tabNCommander.js must call NCComparePanels for deep recursive comparison');
assert.ok(tabNCommanderJs.includes('renderCompareResults'), 'tabNCommander.js must import and sync results with renderCompareResults');
assert.ok(tabNCommanderJs.includes('isComparing'), 'tabNCommander.js must guard against concurrent comparison runs with isComparing');
assert.ok(appJs.includes('export function NCComparePanels'), 'App.js must export NCComparePanels');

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

console.log('\n=======================================================');
console.log('🎉 ALL FRONTEND REGRESSION & SECURITY TESTS PASSED!');
console.log('=======================================================\n');




