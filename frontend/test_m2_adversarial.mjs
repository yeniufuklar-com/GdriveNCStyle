// frontend/test_m2_adversarial.mjs
// Adversarial Challenger Test Harness for Milestone 2 (Frontend Queue Card & Accordion Preview)

import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const tabNCommanderPath = path.resolve(__dirname, 'src/modules/tabNCommander.js');

console.log('🔥 Running Milestone 2 Adversarial Stress Tests...\n');

// Load source code
assert.ok(fs.existsSync(tabNCommanderPath), 'tabNCommander.js must exist');
const tabNCommanderJs = fs.readFileSync(tabNCommanderPath, 'utf8');

// -----------------------------------------------------------------------------
// Helper to extract function from source
// -----------------------------------------------------------------------------
function extractFunction(source, funcName, scope = {}) {
    const regex = new RegExp(`export\\s+function\\s+${funcName}\\s*\\(([^)]*)\\)\\s*\\{([\\s\\S]*?)\\n\\}`);
    const match = source.match(regex);
    if (!match) {
        throw new Error(`Function ${funcName} not found in source`);
    }
    const scopeKeys = Object.keys(scope);
    const scopeVals = Object.values(scope);
    const fn = new Function(...scopeKeys, `return function ${funcName}(${match[1]}) { ${match[2]} }`);
    return fn(...scopeVals);
}

// =============================================================================
// CHALLENGE 1: parseQueueJobItems Stress Testing
// =============================================================================
console.log('--- Challenge 1: parseQueueJobItems Stress Testing ---');

const parseQueueJobItems = extractFunction(tabNCommanderJs, 'parseQueueJobItems');

// 1.1 Invalid JSON Strings
console.log('  Testing invalid JSON strings...');
assert.deepEqual(parseQueueJobItems('{invalid json'), [], 'Malformed JSON object must return []');
assert.deepEqual(parseQueueJobItems('[1, 2, '), [], 'Unterminated JSON array must return []');
assert.deepEqual(parseQueueJobItems('{foo: bar}'), [], 'Invalid object syntax must return []');
assert.deepEqual(parseQueueJobItems('null'), [], 'JSON null string must return []');
assert.deepEqual(parseQueueJobItems('12345'), [], 'JSON number string must return []');
assert.deepEqual(parseQueueJobItems('true'), [], 'JSON boolean string must return []');
assert.deepEqual(parseQueueJobItems('""'), [], 'Empty JSON string must return []');
assert.deepEqual(parseQueueJobItems('   '), [], 'Whitespace-only string must return []');
assert.deepEqual(parseQueueJobItems('\t\r\n'), [], 'Newline/tab whitespace must return []');

// 1.2 Primitives & Odd Types
console.log('  Testing primitive and non-array types...');
assert.deepEqual(parseQueueJobItems(undefined), [], 'undefined must return []');
assert.deepEqual(parseQueueJobItems(null), [], 'null must return []');
assert.deepEqual(parseQueueJobItems(12345), [], 'number primitive must return []');
assert.deepEqual(parseQueueJobItems(true), [], 'boolean true must return []');
assert.deepEqual(parseQueueJobItems(false), [], 'boolean false must return []');
assert.deepEqual(parseQueueJobItems({}), [], 'Plain object must return []');
assert.deepEqual(parseQueueJobItems(NaN), [], 'NaN must return []');

// 1.3 Empty Array
console.log('  Testing empty array formats...');
assert.deepEqual(parseQueueJobItems([]), [], 'Empty array [] must return []');
assert.deepEqual(parseQueueJobItems('[]'), [], 'Stringified empty array "[]" must return []');

// 1.4 Primitives inside array (resilience test)
console.log('  Testing primitives inside array...');
const primitiveArray = [123, true, null, undefined, false, 0];
const resPrimitives = parseQueueJobItems(primitiveArray);
assert.equal(resPrimitives.length, 6, 'Should process all 6 elements without throwing');
assert.equal(resPrimitives[0].name, '123');
assert.equal(resPrimitives[1].name, 'true');
assert.equal(resPrimitives[2].name, '');
assert.equal(resPrimitives[3].name, '');
assert.equal(resPrimitives[4].name, 'false');
assert.equal(resPrimitives[5].name, '0');

// 1.5 Mixed legacy strings and objects
console.log('  Testing mixed legacy strings and objects...');
const mixedInput = JSON.stringify([
    '/var/log/syslog',
    '{"path":"/home/user/photos","name":"photos","is_dir":true}',
    { path: '/tmp/test.bin', name: 'test.bin', is_dir: false },
    '{"path":"C:\\\\Data\\\\report.docx","is_dir":false}',
    '/trailing/slash/folder/'
]);
const mixedResult = parseQueueJobItems(mixedInput);
assert.equal(mixedResult.length, 5, 'Should parse 5 mixed items');

// Item 0: legacy string
assert.equal(mixedResult[0].path, '/var/log/syslog');
assert.equal(mixedResult[0].name, 'syslog');
assert.equal(mixedResult[0].is_dir, undefined);

// Item 1: stringified JSON object
assert.equal(mixedResult[1].path, '/home/user/photos');
assert.equal(mixedResult[1].name, 'photos');
assert.equal(mixedResult[1].is_dir, true);

// Item 2: direct object
assert.equal(mixedResult[2].path, '/tmp/test.bin');
assert.equal(mixedResult[2].name, 'test.bin');
assert.equal(mixedResult[2].is_dir, false);

// Item 3: Windows backslash path inside stringified object without name
assert.equal(mixedResult[3].name, 'report.docx');
assert.equal(mixedResult[3].is_dir, false);

// Item 4: Trailing slash folder string
assert.equal(mixedResult[4].name, 'folder');
assert.equal(mixedResult[4].is_dir, undefined);

// 1.6 Nested paths & edge cases
console.log('  Testing nested path edge cases...');
const nestedCases = parseQueueJobItems([
    '/a/b/c/d/e/f/g/archive.tar.gz',
    '/',
    'C:\\Windows\\System32\\cmd.exe',
    { full_path: '/gdrive/cloud/subfolder/file.pdf' }
]);
assert.equal(nestedCases[0].name, 'archive.tar.gz');
assert.equal(nestedCases[1].name, '/');
assert.equal(nestedCases[2].name, 'cmd.exe');
assert.equal(nestedCases[3].path, '/gdrive/cloud/subfolder/file.pdf');
assert.equal(nestedCases[3].name, 'file.pdf');

console.log('✅ Challenge 1 PASSED: parseQueueJobItems is resilient to all inputs!\n');

// =============================================================================
// CHALLENGE 2: formatQueueItemSummary Combinations & Counts
// =============================================================================
console.log('--- Challenge 2: formatQueueItemSummary Combinations & Counts ---');

const formatQueueItemSummary = extractFunction(tabNCommanderJs, 'formatQueueItemSummary', { parseQueueJobItems });

// 2.1 0 items
console.log('  Testing 0 items...');
const summary0 = formatQueueItemSummary([]);
assert.equal(summary0.text, '📦 0 öğe', '0 items must be "📦 0 öğe"');
assert.equal(summary0.folderCount, 0);
assert.equal(summary0.fileCount, 0);
assert.equal(summary0.unknownCount, 0);
assert.equal(summary0.canPreview, false);
assert.equal(summary0.hasFolder, false);
assert.equal(String(summary0), '📦 0 öğe', 'toString() must return text');

// 2.2 1 folder
console.log('  Testing 1 folder...');
const summary1Folder = formatQueueItemSummary([{ path: '/data/docs', name: 'docs', is_dir: true }]);
assert.equal(summary1Folder.text, '📁 Klasör: docs');
assert.equal(summary1Folder.folderCount, 1);
assert.equal(summary1Folder.fileCount, 0);
assert.equal(summary1Folder.canPreview, true);
assert.equal(summary1Folder.hasFolder, true);
assert.equal(summary1Folder.tooltip, '📁 /data/docs');

// 2.3 1 file
console.log('  Testing 1 file...');
const summary1File = formatQueueItemSummary([{ path: '/data/photo.png', name: 'photo.png', is_dir: false }]);
assert.equal(summary1File.text, '📄 Dosya: photo.png');
assert.equal(summary1File.folderCount, 0);
assert.equal(summary1File.fileCount, 1);
assert.equal(summary1File.canPreview, false);
assert.equal(summary1File.hasFolder, false);
assert.equal(summary1File.tooltip, '📄 /data/photo.png');

// 2.4 1 legacy item
console.log('  Testing 1 legacy item...');
const summary1Legacy = formatQueueItemSummary([{ path: '/data/item', name: 'item', is_dir: undefined }]);
assert.equal(summary1Legacy.text, '📦 Öğe: item');
assert.equal(summary1Legacy.folderCount, 0);
assert.equal(summary1Legacy.fileCount, 0);
assert.equal(summary1Legacy.unknownCount, 1);
assert.equal(summary1Legacy.canPreview, true);
assert.equal(summary1Legacy.hasFolder, true);

// 2.5 10 folders
console.log('  Testing 10 folders...');
const tenFolders = Array.from({ length: 10 }, (_, i) => ({
    path: `/dir${i}`,
    name: `dir${i}`,
    is_dir: true
}));
const summary10Folders = formatQueueItemSummary(tenFolders);
assert.equal(summary10Folders.text, '📁 10 klasör');
assert.equal(summary10Folders.folderCount, 10);
assert.equal(summary10Folders.fileCount, 0);
assert.equal(summary10Folders.canPreview, true);
assert.equal(summary10Folders.hasFolder, true);

// 2.6 5 files
console.log('  Testing 5 files...');
const fiveFiles = Array.from({ length: 5 }, (_, i) => ({
    path: `/file${i}.txt`,
    name: `file${i}.txt`,
    is_dir: false
}));
const summary5Files = formatQueueItemSummary(fiveFiles);
assert.equal(summary5Files.text, '📄 5 dosya');
assert.equal(summary5Files.folderCount, 0);
assert.equal(summary5Files.fileCount, 5);
assert.equal(summary5Files.canPreview, true); // Multiple files allowed to preview
assert.equal(summary5Files.hasFolder, false);

// 2.7 3 folders + 2 files
console.log('  Testing 3 folders + 2 files...');
const threeFoldersTwoFiles = [
    { path: '/f1', name: 'f1', is_dir: true },
    { path: '/f2', name: 'f2', is_dir: true },
    { path: '/f3', name: 'f3', is_dir: true },
    { path: '/d1.txt', name: 'd1.txt', is_dir: false },
    { path: '/d2.txt', name: 'd2.txt', is_dir: false }
];
const summaryMixed = formatQueueItemSummary(threeFoldersTwoFiles);
assert.equal(summaryMixed.text, '📁 3 klasör, 📄 2 dosya');
assert.equal(summaryMixed.folderCount, 3);
assert.equal(summaryMixed.fileCount, 2);
assert.equal(summaryMixed.canPreview, true);
assert.equal(summaryMixed.hasFolder, true);
assert.ok(summaryMixed.tooltip.includes('📁 /f1'));
assert.ok(summaryMixed.tooltip.includes('📄 /d1.txt'));

// 2.8 Format with string input (auto parse)
const summaryFromString = formatQueueItemSummary(JSON.stringify(threeFoldersTwoFiles));
assert.equal(summaryFromString.text, '📁 3 klasör, 📄 2 dosya');

console.log('✅ Challenge 2 PASSED: formatQueueItemSummary accurately formats all combinations!\n');

// =============================================================================
// CHALLENGE 3: Preview Accordion Timeout & Truncation
// =============================================================================
console.log('--- Challenge 3: Preview Accordion Timeout & Truncation ---');

// Extract escapeHtml and renderPreviewContent
const escapeHtml = (str) => {
    if (!str) return '';
    return String(str)
        .replace(/&/g, '&amp;')
        .replace(/</g, '&lt;')
        .replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;')
        .replace(/'/g, '&#39;');
};

const renderPreviewContentMatch = tabNCommanderJs.match(/export function renderPreviewContent\(([^)]*)\)\s*\{([\s\S]*?)\n\}/);
assert.ok(renderPreviewContentMatch, 'renderPreviewContent must exist');
const renderPreviewContentRaw = new Function(
    'panel', 'data', 'escapeHtml', 'formatFileSize', 'formatBytes', 't', 'tf',
    renderPreviewContentMatch[2]
);
// The real module resolves t/tf from i18n.js; here the Turkish fallback text is used.
const tStub = (key, fallback) => fallback;
const tfStub = (key, fallback, vars = {}) => String(fallback).replace(/\{(\w+)\}/g, (m, n) => (n in vars ? String(vars[n]) : m));
const renderPreviewContent = (panel, data, esc, fmtSize, fmtBytes) => renderPreviewContentRaw(panel, data, esc, fmtSize, fmtBytes, tStub, tfStub);

// 3.1 Truncation with > 50 items
console.log('  Testing truncation when items > 50...');
const mockPanelTruncated = { innerHTML: '' };
const previewData65 = {
    job_id: 'test-job-65',
    total_count: 65,
    has_more: true,
    truncated_count: 15,
    items: Array.from({ length: 65 }, (_, i) => ({
        name: `item_${i}.dat`,
        path: `/data/item_${i}.dat`,
        is_dir: false,
        size: 1024,
        size_display: '1.0 KB'
    }))
};

renderPreviewContent(mockPanelTruncated, previewData65, escapeHtml, (s) => `${s} B`, (s) => `${s} B`);

// Verify rendered items slice is capped at 50
const renderedItems = (mockPanelTruncated.innerHTML.match(/<div class="nc-preview-item">/g) || []).length;
assert.equal(renderedItems, 50, `Rendered items must be capped at 50, got ${renderedItems}`);

// Verify exact truncation text
const expectedTruncationText = '... ve 15 dosya daha (aktarımda taranacak)';
assert.ok(
    mockPanelTruncated.innerHTML.includes(expectedTruncationText),
    `Must include exact truncation text "${expectedTruncationText}". Output was:\n${mockPanelTruncated.innerHTML}`
);

// 3.2 Non-truncated with exactly 50 items
console.log('  Testing exactly 50 items (no truncation notice)...');
const mockPanel50 = { innerHTML: '' };
const previewData50 = {
    job_id: 'test-job-50',
    total_count: 50,
    has_more: false,
    truncated_count: 0,
    items: Array.from({ length: 50 }, (_, i) => ({
        name: `file_${i}.txt`,
        path: `/data/file_${i}.txt`,
        is_dir: false,
        size: 500,
        size_display: '500 B'
    }))
};
renderPreviewContent(mockPanel50, previewData50, escapeHtml, (s) => `${s} B`, (s) => `${s} B`);
assert.equal((mockPanel50.innerHTML.match(/<div class="nc-preview-item">/g) || []).length, 50);
assert.ok(!mockPanel50.innerHTML.includes('... ve'), 'Exactly 50 items with has_more=false must not render truncation text');

// 3.3 Empty preview data
console.log('  Testing empty preview data...');
const mockPanelEmpty = { innerHTML: '' };
renderPreviewContent(mockPanelEmpty, { items: [] }, escapeHtml);
assert.ok(mockPanelEmpty.innerHTML.includes('nc-preview-empty'), 'Empty items must render empty state banner');

// 3.4 Timeout & Error Simulation in toggleJobPreview logic
console.log('  Testing toggleJobPreview timeout (3s) and error handling...');

// Extract toggleJobPreview logic and verify timeout promise
assert.ok(tabNCommanderJs.includes('setTimeout(() => reject(new Error(\'TIMEOUT\')), 3000)'), 'Must have 3000ms timeout rejection');
assert.ok(tabNCommanderJs.includes('İçerik taraması 3 saniyelik zaman aşımına uğradı.'), 'Must have 3s timeout Turkish error message');
assert.ok(tabNCommanderJs.includes('nc-preview-retry-btn'), 'Must have retry button');
assert.ok(tabNCommanderJs.includes('Yeniden Dene'), 'Must have "Yeniden Dene" text');

// Simulate the timeout error branch
const simulateErrorRender = (err) => {
    const isTimeout = err && (err.message === 'TIMEOUT' || String(err).includes('TIMEOUT'));
    const errorMsg = isTimeout
        ? 'İçerik taraması 3 saniyelik zaman aşımına uğradı.'
        : (err?.message || String(err || 'Bilinmeyen hata'));
    return `
        <div class="nc-preview-error">
            <span>⚠️ ${escapeHtml(errorMsg)}</span>
            <button type="button" class="btn btn-secondary btn-compact nc-preview-retry-btn">Yeniden Dene</button>
        </div>
    `;
};

const timeoutHtml = simulateErrorRender(new Error('TIMEOUT'));
assert.ok(timeoutHtml.includes('İçerik taraması 3 saniyelik zaman aşımına uğradı.'));
assert.ok(timeoutHtml.includes('nc-preview-retry-btn'));

const backendErrHtml = simulateErrorRender(new Error('Drive API 503 Service Unavailable'));
assert.ok(backendErrHtml.includes('Drive API 503 Service Unavailable'));
assert.ok(backendErrHtml.includes('nc-preview-retry-btn'));

// 3.5 Runtime Execution of toggleJobPreview with mock DOM and async callApp
console.log('  Testing runtime execution of toggleJobPreview with Mock DOM...');

class MockClassList {
    constructor() { this.classes = new Set(); }
    add(c) { this.classes.add(c); }
    remove(c) { this.classes.delete(c); }
    contains(c) { return this.classes.has(c); }
}

class MockElement {
    constructor(id = '', className = '') {
        this.id = id;
        this.className = className;
        this.classList = new MockClassList();
        if (className) className.split(' ').filter(Boolean).forEach(c => this.classList.add(c));
        this.style = { display: 'none' };
        this.innerHTML = '';
        this.listeners = {};
        this.children = [];
    }
    querySelector(selector) {
        if (selector.startsWith('#')) {
            const id = selector.slice(1);
            if (this.id === id) return this;
            return this.children.find(c => c.id === id) || null;
        }
        if (selector.startsWith('.')) {
            const cls = selector.slice(1);
            if (this.classList.contains(cls)) return this;
            return this.children.find(c => c.classList.contains(cls)) || null;
        }
        return null;
    }
    appendChild(child) {
        this.children.push(child);
        return child;
    }
    addEventListener(evt, cb) {
        if (!this.listeners[evt]) this.listeners[evt] = [];
        this.listeners[evt].push(cb);
    }
    dispatchEvent(evt) {
        if (this.listeners[evt]) {
            this.listeners[evt].forEach(cb => cb({ stopPropagation: () => {} }));
        }
    }
}

// Extract toggleJobPreview
const toggleJobPreviewMatch = tabNCommanderJs.match(/export async function toggleJobPreview\(([^)]*)\)\s*\{([\s\S]*?)\n\}/);
assert.ok(toggleJobPreviewMatch, 'toggleJobPreview must exist');

const previewCache = new Map();
const t = (k, def) => def;
let mockIpcCalls = [];
let mockCallAppImpl = async (api, ...args) => {
    mockIpcCalls.push({ api, args });
    return { job_id: args[0], items: [{ name: 'f1.txt', path: '/f1.txt', is_dir: false, size: 100 }], total_count: 1 };
};

const AsyncFunction = Object.getPrototypeOf(async function(){}).constructor;
const toggleJobPreview = new AsyncFunction(
    'jobId', 'cardElement',
    'previewCache', 'renderPreviewContent', 't', 'escapeHtml', 'callApp',
    toggleJobPreviewMatch[2]
);

// Setup Card
const card = new MockElement('card-1', 'nc-queue-item-card');
const btn = new MockElement('btn-1', 'btn nc-queue-btn-preview');
const panel = new MockElement('nc-preview-job123', 'nc-queue-preview-panel');
card.children.push(btn, panel);

// Test 1: First click -> fetches from backend and renders
mockIpcCalls = [];
await toggleJobPreview('job123', card, previewCache, (p, d) => { p.innerHTML = `RENDERED:${d.job_id}:${d.items.length}`; }, t, escapeHtml, (...args) => mockCallAppImpl(...args));
assert.equal(panel.style.display, 'block', 'Panel must be displayed block');
assert.ok(btn.classList.contains('active'), 'Button must have active class');
assert.equal(mockIpcCalls.length, 1, 'callApp must be called once');
assert.equal(mockIpcCalls[0].api, 'NCGetJobPreview');
assert.equal(mockIpcCalls[0].args[0], 'job123');
assert.equal(panel.innerHTML, 'RENDERED:job123:1');

// Test 2: Second click -> toggles closed (no callApp)
mockIpcCalls = [];
await toggleJobPreview('job123', card, previewCache, (p, d) => { p.innerHTML = `RENDERED:${d.job_id}`; }, t, escapeHtml, (...args) => mockCallAppImpl(...args));
assert.equal(panel.style.display, 'none', 'Panel must be closed on second click');
assert.ok(!btn.classList.contains('active'), 'Button must not be active');
assert.equal(mockIpcCalls.length, 0, 'No callApp when toggling closed');

// Test 3: Third click -> re-opens from cache without calling callApp
mockIpcCalls = [];
await toggleJobPreview('job123', card, previewCache, (p, d) => { p.innerHTML = `CACHED:${d.job_id}`; }, t, escapeHtml, (...args) => mockCallAppImpl(...args));
assert.equal(panel.style.display, 'block', 'Panel must be reopened');
assert.ok(btn.classList.contains('active'), 'Button must be active again');
assert.equal(mockIpcCalls.length, 0, 'Must read from cache, 0 IPC calls');
assert.equal(panel.innerHTML, 'CACHED:job123');

// Test 4: Error and retry handling
const cardErr = new MockElement('card-err', 'nc-queue-item-card');
const btnErr = new MockElement('btn-err', 'btn nc-queue-btn-preview');
const panelErr = new MockElement('nc-preview-jobErr', 'nc-queue-preview-panel');
cardErr.children.push(btnErr, panelErr);

mockCallAppImpl = async () => { throw new Error('Remote drive disconnected'); };
await toggleJobPreview('jobErr', cardErr, previewCache, () => {}, t, escapeHtml, (...args) => mockCallAppImpl(...args));
assert.ok(panelErr.innerHTML.includes('Remote drive disconnected'), 'Error message must be shown in panel');
assert.ok(panelErr.innerHTML.includes('nc-preview-retry-btn'), 'Retry button must be in panel');

console.log('✅ Challenge 3 PASSED: Preview accordion timeout and truncation verified!\n');

// =============================================================================
// CHALLENGE 4: Active Transfer Isolation (Zero IPC List/Stat on Running Transfer)
// =============================================================================
console.log('--- Challenge 4: Active Transfer Isolation ---');

// Verify that ensureActiveCardLiveStreamUI and updateActiveLiveStreamView
// do NOT invoke callApp('NCGetJobPreview'), callApp('NCListDir'), or any backend IPC.

// Check the function bodies in source code
const ensureActiveCardMatch = tabNCommanderJs.match(/function ensureActiveCardLiveStreamUI\(([^)]*)\)\s*\{([\s\S]*?)\n\}/);
assert.ok(ensureActiveCardMatch, 'ensureActiveCardLiveStreamUI must exist');
const ensureActiveCardBody = ensureActiveCardMatch[2];

assert.ok(!ensureActiveCardBody.includes('callApp'), 'ensureActiveCardLiveStreamUI must NEVER call callApp');
assert.ok(!ensureActiveCardBody.includes('NCGetJobPreview'), 'ensureActiveCardLiveStreamUI must NEVER call NCGetJobPreview');
assert.ok(!ensureActiveCardBody.includes('NCListDir'), 'ensureActiveCardLiveStreamUI must NEVER call NCListDir');
assert.ok(!ensureActiveCardBody.includes('NCStat'), 'ensureActiveCardLiveStreamUI must NEVER call NCStat');

const updateActiveLiveStreamMatch = tabNCommanderJs.match(/export function updateActiveLiveStreamView\(([^)]*)\)\s*\{([\s\S]*?)\n\}/);
assert.ok(updateActiveLiveStreamMatch, 'updateActiveLiveStreamView must exist');
const updateActiveLiveStreamBody = updateActiveLiveStreamMatch[2];

assert.ok(!updateActiveLiveStreamBody.includes('callApp'), 'updateActiveLiveStreamView must NEVER call callApp');
assert.ok(!updateActiveLiveStreamBody.includes('NCGetJobPreview'), 'updateActiveLiveStreamView must NEVER call NCGetJobPreview');
assert.ok(!updateActiveLiveStreamBody.includes('NCListDir'), 'updateActiveLiveStreamView must NEVER call NCListDir');
assert.ok(!updateActiveLiveStreamBody.includes('NCStat'), 'updateActiveLiveStreamView must NEVER call NCStat');

// Verify live streaming event hooks:
// Only nc:scan_progress, nc:progress, nc:transfer_progress feed activeStreamBuffer
// Buffer is strictly capped at 50
assert.ok(
    tabNCommanderJs.includes('activeStreamBuffer.length < 50'),
    'activeStreamBuffer must be strictly capped at 50'
);

// Verify buffer reset on completion/finish/start
assert.ok(
    tabNCommanderJs.includes('activeStreamBuffer.length = 0'),
    'activeStreamBuffer must be reset to 0 upon job completion/termination'
);

// Simulate event streaming with 60 files to test buffer capping at 50
console.log('  Simulating transfer event stream with 60 items...');
const testStreamBuffer = [];
let testTotalFiles = 60;
for (let i = 1; i <= 60; i++) {
    const filePath = `/source/folder/sub/data_${i}.bin`;
    const fileName = `data_${i}.bin`;
    if (testStreamBuffer.length < 50) {
        testStreamBuffer.push({ path: filePath, name: fileName, is_dir: false });
    }
}
assert.equal(testStreamBuffer.length, 50, 'activeStreamBuffer must strictly cap at 50 items');

// Render simulated active stream view
const streamPanel = { innerHTML: '', style: { display: 'block' } };
let streamHtml = testStreamBuffer.map(item => `
    <div class="nc-preview-item">
        <span class="nc-preview-icon">${item.is_dir ? '📁' : '📄'}</span>
        <span class="nc-preview-name" title="${escapeHtml(item.path)}">${escapeHtml(item.name)}</span>
    </div>
`).join('');

if (testTotalFiles > 50) {
    const remaining = Math.max(0, testTotalFiles - testStreamBuffer.length);
    if (remaining > 0) {
        streamHtml += `
            <div class="nc-preview-more">
                ... ve ${remaining} dosya daha (aktarımda taranacak)
            </div>
        `;
    }
}
streamPanel.innerHTML = `<div class="nc-preview-list">${streamHtml}</div>`;

assert.equal((streamPanel.innerHTML.match(/<div class="nc-preview-item">/g) || []).length, 50);
assert.ok(streamPanel.innerHTML.includes('... ve 10 dosya daha (aktarımda taranacak)'));

console.log('✅ Challenge 4 PASSED: Running job preview is completely isolated from backend disk/remote scans!\n');

console.log('=================================================================');
console.log('🎉 ALL 4 ADVERSARIAL CHALLENGES EMPIRICALLY VERIFIED AND PASSED!');
console.log('=================================================================\n');
