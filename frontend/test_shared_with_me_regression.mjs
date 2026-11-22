// frontend/test_shared_with_me_regression.mjs
// Behavioral Node ESM regression tests for "Benimle Paylaşılanlar" (__shared_with_me__)
// across Tabs 1, 2, 3, 4 (excluded), 5 (NCommander), driveTreeContextMenu, state, and i18n.

import assert from 'node:assert/strict';
import fs from 'node:fs';
import { register } from 'node:module';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));

register('data:text/javascript,' + encodeURIComponent(`
import fs from 'node:fs';
import { fileURLToPath } from 'node:url';
export async function load(url, context, nextLoad) {
    if (url.endsWith('/wailsjs/runtime/runtime.js')) {
        return {
            format: 'module',
            shortCircuit: true,
            source: fs.readFileSync(fileURLToPath(url), 'utf8'),
        };
    }
    return nextLoad(url, context);
}
`));

// ---------------------------------------------------------------------------
// Minimal In-Memory DOM + Wails IPC Harness for Real Module Execution
// ---------------------------------------------------------------------------
const elementsById = new Map();
const windowListeners = new Map();
const documentListeners = new Map();
const storageMap = new Map();

function makeClassList(el) {
    const set = new Set();
    return {
        add: (...cls) => cls.forEach((c) => { if (c) set.add(c); }),
        remove: (...cls) => cls.forEach((c) => set.delete(c)),
        contains: (c) => set.has(c),
        toggle: (c, force) => {
            if (force === undefined) {
                if (set.has(c)) { set.delete(c); return false; }
                set.add(c); return true;
            }
            if (force) set.add(c); else set.delete(c);
            return Boolean(force);
        },
        toString: () => [...set].join(' '),
        _set: set,
    };
}

function matchesSimpleSelector(el, sel) {
    if (!el || el.nodeType !== 1) return false;
    const s = sel.trim();
    if (!s) return false;
    if (s.startsWith('.')) {
        return el.classList.contains(s.slice(1));
    }
    if (s.startsWith('#')) {
        return el.id === s.slice(1);
    }
    return el.tagName === s.toUpperCase();
}

function createMockElement(tag = 'div', id = '') {
    let textVal = '';
    let innerHtmlVal = '';
    const listeners = new Map();
    const attributes = new Map();
    const el = {
        nodeType: 1,
        id,
        tagName: String(tag).toUpperCase(),
        type: '',
        value: '',
        checked: false,
        disabled: false,
        title: '',
        style: {},
        dataset: {},
        children: [],
        childNodes: [],
        parentElement: null,
        classList: null,
        get className() {
            return el.classList.toString();
        },
        set className(val) {
            el.classList._set.clear();
            String(val || '').split(/\s+/).filter(Boolean).forEach((c) => el.classList.add(c));
        },
        getAttribute: (k) => attributes.get(k) ?? null,
        setAttribute: (k, v) => attributes.set(k, String(v)),
        removeAttribute: (k) => attributes.delete(k),
        appendChild: (child) => {
            if (!child) return child;
            child.parentElement = el;
            el.childNodes.push(child);
            if (child.nodeType === 1) {
                el.children.push(child);
            }
            return child;
        },
        contains: (target) => {
            let cur = target;
            while (cur) {
                if (cur === el) return true;
                cur = cur.parentElement;
            }
            return false;
        },
        closest: (selector) => {
            const parts = selector.split(',').map((p) => p.trim());
            let cur = el;
            while (cur) {
                if (parts.some((p) => matchesSimpleSelector(cur, p))) return cur;
                cur = cur.parentElement;
            }
            return null;
        },
        querySelector: (selector) => {
            const all = el.querySelectorAll(selector);
            return all.length > 0 ? all[0] : null;
        },
        querySelectorAll: (selector) => {
            const s = selector.trim();
            // Support ':scope > .a > .b' chains
            if (s.startsWith(':scope >')) {
                const segs = s.replace(/^:scope\s*>\s*/, '').split(/\s*>\s*/);
                let level = [el];
                for (const seg of segs) {
                    const next = [];
                    for (const parent of level) {
                        for (const ch of parent.children) {
                            if (matchesSimpleSelector(ch, seg)) next.push(ch);
                        }
                    }
                    level = next;
                }
                return level;
            }
            const out = [];
            const walk = (node) => {
                for (const ch of node.children) {
                    if (matchesSimpleSelector(ch, s)) out.push(ch);
                    walk(ch);
                }
            };
            walk(el);
            return out;
        },
        addEventListener: (ev, cb) => {
            if (!listeners.has(ev)) listeners.set(ev, []);
            listeners.get(ev).push(cb);
        },
        removeEventListener: (ev, cb) => {
            const arr = listeners.get(ev) || [];
            listeners.set(ev, arr.filter((fn) => fn !== cb));
        },
        dispatchEvent: async (evObj) => {
            const ev = typeof evObj === 'string'
                ? { type: evObj, target: el, preventDefault() {}, stopPropagation() {} }
                : evObj;
            if (!ev.target) ev.target = el;
            if (!ev.preventDefault) ev.preventDefault = () => {};
            if (!ev.stopPropagation) ev.stopPropagation = () => {};
            for (const cb of [...(listeners.get(ev.type) || [])]) {
                await cb(ev);
            }
            if (ev.type === 'click' && typeof el.onclick === 'function') {
                await el.onclick(ev);
            }
        },
        click: async () => el.dispatchEvent('click'),
        focus: () => {},
        select: () => {},
        scrollIntoView: () => {},
        getBoundingClientRect: () => ({ left: 10, top: 10, right: 100, bottom: 50, width: 90, height: 40 }),
        get textContent() {
            if (el.childNodes.length > 0) {
                return el.childNodes.map((c) => c.textContent ?? '').join('');
            }
            return textVal;
        },
        set textContent(v) {
            el.childNodes = [];
            el.children = [];
            innerHtmlVal = '';
            textVal = String(v ?? '');
        },
        get innerHTML() {
            return innerHtmlVal;
        },
        set innerHTML(v) {
            el.childNodes = [];
            el.children = [];
            textVal = '';
            innerHtmlVal = String(v ?? '');
        },
    };
    el.classList = makeClassList(el);
    if (id) elementsById.set(id, el);
    return el;
}

function ensureEl(id, tag = 'div') {
    if (!elementsById.has(id)) {
        return createMockElement(tag, id);
    }
    return elementsById.get(id);
}

const appMock = {
    GetLanguageFile: async () => '',
    LogFromUI: async () => {},
    SaveConfig: async () => {},
    GetConfig: async () => ({}),
    GetFolderDetails: async (id) => ({ id, name: id === 'root' ? 'root' : id, is_folder: true, mime_type: 'application/vnd.google-apps.folder' }),
    GetDriveItems: async () => [],
    GetSubfolders: async () => [],
    SearchDrive: async () => [],
    CreateDriveFolder: async () => ({ id: 'new_id', name: 'New' }),
    RenameDriveFolder: async () => {},
    NCListEntries: async () => [],
    NCDeleteSummary: async () => ({ hasNonEmpty: false, totalFiles: 0, totalDirs: 0, totalBytes: 0, items: [] }),
    NCDelete: async () => {},
    NCRename: async () => {},
    NCCreateFolder: async () => {},
};

globalThis.window = {
    innerWidth: 1280,
    innerHeight: 800,
    go: { main: { App: appMock } },
    runtime: {
        EventsOn: () => () => {},
        OnFileDrop: () => {},
        WindowSetTitle: () => {},
    },
    addEventListener: (ev, cb) => {
        if (!windowListeners.has(ev)) windowListeners.set(ev, []);
        windowListeners.get(ev).push(cb);
    },
    removeEventListener: (ev, cb) => {
        const arr = windowListeners.get(ev) || [];
        windowListeners.set(ev, arr.filter((fn) => fn !== cb));
    },
};

globalThis.document = {
    title: '',
    body: createMockElement('body', '__body__'),
    activeElement: null,
    createElement: (tag) => createMockElement(tag),
    createTextNode: (text) => ({ nodeType: 3, textContent: String(text ?? ''), parentElement: null }),
    getElementById: (id) => elementsById.get(id) || null,
    querySelectorAll: () => [],
    querySelector: () => null,
    addEventListener: (ev, cb) => {
        if (!documentListeners.has(ev)) documentListeners.set(ev, []);
        documentListeners.get(ev).push(cb);
    },
    removeEventListener: (ev, cb) => {
        const arr = documentListeners.get(ev) || [];
        documentListeners.set(ev, arr.filter((fn) => fn !== cb));
    },
};

globalThis.localStorage = {
    getItem: (k) => (storageMap.has(k) ? storageMap.get(k) : null),
    setItem: (k, v) => storageMap.set(k, String(v)),
    removeItem: (k) => storageMap.delete(k),
};

// Pre-register UI elements needed by modules under test
for (const id of [
    'tree-container', 'tree-status', 'download-targets-list', 'download-targets-summary-badge',
    'target-tree-container', 'upload-target-drive-id', 'upload-target-drive-input',
    'target-drive-folder-status', 'target-drive-tree-panel',
    'compare-drive-tree-container', 'compare-drive-folder-id', 'compare-drive-path-input', 'compare-drive-tree-panel',
    'gmail-drive-tree-container',
    'drive-folder-context-menu', 'ctx-drive-new-folder', 'ctx-drive-rename-folder',
    'ctx-drive-share', 'ctx-drive-copy-link', 'ctx-drive-properties',
    'app-dialog-modal', 'app-dialog-title', 'app-dialog-header', 'app-dialog-message',
    'app-dialog-input-container', 'app-dialog-input', 'btn-dialog-cancel', 'btn-dialog-confirm', 'btn-close-app-dialog',
    'nc-panel-left', 'nc-panel-right', 'nc-left-tbody', 'nc-right-tbody',
    'nc-left-path-container', 'nc-left-path-input', 'nc-left-breadcrumbs', 'nc-left-status-text',
    'nc-right-path-container', 'nc-right-path-input', 'nc-right-breadcrumbs', 'nc-right-status-text',
    'nc-context-menu', 'nc-ctx-rename', 'nc-ctx-delete', 'nc-ctx-delete-permanent', 'nc-ctx-mkdir',
    'nc-ctx-share-menu', 'nc-ctx-share-submenu', 'nc-ctx-share', 'nc-ctx-copy-link',
    'nc-ctx-ncshare-create', 'nc-ctx-ncshare-copy', 'nc-ctx-ncshare-monitor', 'nc-ctx-ncshare-stop',
    'nc-delete-status-pill', 'nc-delete-status-text', 'btn-nc-cancel-delete', 'nc-share-toast',
    'nc-ctx-favorites-submenu', 'nc-rename-modal', 'nc-rename-input', 'nc-mkdir-modal', 'nc-mkdir-input',
]) {
    ensureEl(id);
}

const { state, sortDriveItems } = await import('./src/modules/state.js');
const { t } = await import('./src/modules/i18n.js');
const { loadFolderTree, createTreeNode } = await import('./src/modules/tabDownload.js');
const { loadTargetDriveFolderTree, createTargetTreeNode, getTargetTreeNodeFullPath } = await import('./src/modules/tabUpload.js');
const { loadCompareDriveFolderTree, createCompareTargetTreeNode } = await import('./src/modules/tabCompare.js');
const { expandGmailTargetFolderNode, createGmailTargetTreeNode } = await import('./src/modules/tabGmail.js');
const { openDriveContextMenu, setupDriveContextMenuListeners } = await import('./src/modules/driveTreeContextMenu.js');
const {
    ncState,
    loadPanel,
    setPanelSort,
    renderBreadcrumbs,
    showContextMenu,
    performDelete,
    openRenameModal,
    openMkDirModal,
    getSourceLabel,
    updateSourceSelects,
    updateRemoteModalProfileList,
    openRemoteModal,
    getRemoteFormData,
    clearSelection,
    deleteRemoteProfile,
    handleRowClick,
} = await import('./src/modules/tabNCommander.js');

setupDriveContextMenuListeners(getTargetTreeNodeFullPath);

console.log('🧪 Running Shared With Me Frontend Regression Tests...\n');

// =========================================================================
// 1. i18n fallback keys
// =========================================================================
console.log('--- Suite 1: i18n fallbackTranslations.tr keys ---');
assert.equal(t('shared_with_me_folder'), 'Benimle Paylaşılanlar');
assert.equal(t('shared_by_label'), 'Paylaşan: {email}');
assert.ok(t('shared_with_me_upload_root_warning').includes('Benimle Paylaşılanlar'));
assert.ok(t('shared_with_me_virtual_tooltip').length > 0);
assert.ok(t('shared_with_me_read_only_root').length > 0);
console.log('✅ Suite 1 passed.');

// =========================================================================
// 2. state.js: sortDriveItems pins virtual items at index 0
// =========================================================================
console.log('\n--- Suite 2: sortDriveItems virtual pinning ---');
const unsorted = [
    { id: 'f_aaa', name: 'AAA Folder', is_folder: true, modified_time: '2026-01-01T00:00:00Z' },
    { id: 'file_1', name: '00_file.txt', is_folder: false, modified_time: '2026-12-31T00:00:00Z' },
    { id: '__shared_with_me__', name: 'Benimle Paylaşılanlar', is_folder: true, is_virtual: true, modified_time: '2020-01-01T00:00:00Z' },
    { id: 'f_zzz', name: 'ZZZ Folder', is_folder: true, modified_time: '2026-06-01T00:00:00Z' },
];
for (const order of ['name_asc', 'name_desc', 'date_asc', 'date_desc']) {
    const sorted = sortDriveItems(unsorted, order);
    assert.equal(sorted[0].id, '__shared_with_me__', `Virtual folder must be pinned at index 0 for ${order}`);
}
console.log('✅ Suite 2 passed.');

// =========================================================================
// 3. Tab 1 (tabDownload.js): visibility, 👥 icon, shared_by badge, clean dataset.name
// =========================================================================
console.log('\n--- Suite 3: Tab 1 (tabDownload.js) ---');
appMock.GetFolderDetails = async (id) => ({ id, name: id === 'root' ? 'root' : id, is_folder: true });
appMock.GetDriveItems = async (parentID) => {
    if (parentID === 'root') {
        return [
            { id: 'f_alpha', name: 'Alpha', is_folder: true, mime_type: 'application/vnd.google-apps.folder' },
            { id: '__shared_with_me__', name: 'Benimle Paylaşılanlar', is_folder: true, is_virtual: true, mime_type: 'application/vnd.google-apps.folder' },
        ];
    }
    if (parentID === '__shared_with_me__') {
        return [
            { id: 'sh_dir_1', name: 'Team Docs', is_folder: true, shared_by: 'alice@example.com', mime_type: 'application/vnd.google-apps.folder' },
            { id: 'sh_file_1', name: 'Report.pdf', is_folder: false, size: 2048, shared_by: 'bob@example.com', mime_type: 'application/pdf' },
        ];
    }
    return [];
};

await loadFolderTree('root');
const dlTree = ensureEl('tree-container');
const dlRoot = dlTree.children[0];
const dlRootChildren = dlRoot.querySelector('.tree-children').children;
assert.equal(dlRootChildren.length, 2);
assert.equal(dlRootChildren[0].dataset.id, '__shared_with_me__', 'Tab 1 must pin __shared_with_me__ at index 0');
assert.equal(dlRootChildren[0].dataset.name, 'Benimle Paylaşılanlar');
assert.equal(dlRootChildren[0].dataset.virtual, 'true');
assert.ok(dlRootChildren[0].classList.contains('shared-with-me-node'));
assert.ok(dlRootChildren[0].querySelector('.tree-label').textContent.includes('👥'), 'Tab 1 must render 👥 icon');

// Expand __shared_with_me__ via toggler click
const dlSwmToggler = dlRootChildren[0].querySelector('.tree-toggler');
await dlSwmToggler.click();
const swmChildren = dlRootChildren[0].querySelector('.tree-children').children;
assert.equal(swmChildren.length, 2);
assert.equal(swmChildren[0].dataset.name, 'Team Docs', 'Tab 1 folder dataset.name must NOT contain shared_by email');
assert.equal(swmChildren[1].dataset.name, 'Report.pdf', 'Tab 1 file dataset.name must NOT contain shared_by email');
const dlFolderBadge = swmChildren[0].querySelector('.shared-by-badge');
const dlFileBadge = swmChildren[1].querySelector('.shared-by-badge');
assert.equal(dlFolderBadge, null, 'Tab 1 must NOT render email badge on shared folder');
assert.equal(dlFileBadge, null, 'Tab 1 must NOT render email badge on shared file');
assert.ok(!swmChildren[0].querySelector('.tree-label').textContent.includes('alice@example.com'), 'Tab 1 label must NOT contain sharer email');
assert.ok(!swmChildren[1].querySelector('.tree-label').textContent.includes('bob@example.com'), 'Tab 1 label must NOT contain sharer email');
console.log('✅ Suite 3 passed.');

// =========================================================================
// 4. Tab 2 (tabUpload.js): visibility, shared_by badge, block root selection + expand + alert
// =========================================================================
console.log('\n--- Suite 4: Tab 2 (tabUpload.js) ---');
appMock.GetSubfolders = async (parentID) => {
    if (parentID === 'root') {
        return [
            { id: 'f_work', name: 'Work', is_folder: true },
            { id: '__shared_with_me__', name: 'Benimle Paylaşılanlar', is_folder: true, is_virtual: true },
        ];
    }
    if (parentID === '__shared_with_me__') {
        return [
            { id: 'sh_sub_1', name: 'Shared Upload Target', is_folder: true, shared_by: 'carol@example.com' },
        ];
    }
    return [];
};

const targetPanel = ensureEl('target-drive-tree-panel');
targetPanel.style.display = 'block';
const targetIdInput = ensureEl('upload-target-drive-id');
targetIdInput.value = 'initial_id';
const alertModal = ensureEl('app-dialog-modal');
const alertMsg = ensureEl('app-dialog-message');
alertModal.style.display = 'none';
alertMsg.textContent = '';

await loadTargetDriveFolderTree('root');
const ulRoot = ensureEl('target-tree-container').children[0];
const ulRootChildren = ulRoot.querySelector('.tree-children').children;
assert.equal(ulRootChildren[0].dataset.id, '__shared_with_me__', 'Tab 2 must pin __shared_with_me__ at index 0');
assert.ok(ulRootChildren[0].querySelector('.tree-label').textContent.includes('👥'), 'Tab 2 must render 👥 icon');

// Click __shared_with_me__ row content — must NOT select, must expand, must alert!
const ulSwmContent = ulRootChildren[0].querySelector('.tree-node-content');
await ulSwmContent.click();
assert.equal(targetIdInput.value, 'initial_id', 'Tab 2 clicking __shared_with_me__ must NOT overwrite upload-target-drive-id');
assert.equal(targetPanel.style.display, 'block', 'Tab 2 clicking __shared_with_me__ must NOT close #target-drive-tree-panel');
assert.equal(ulRootChildren[0].querySelector('.tree-children').style.display, 'block', 'Tab 2 must expand __shared_with_me__ on click');
assert.equal(ulRootChildren[0].querySelector('.tree-toggler').textContent, '▼');
assert.equal(alertModal.style.display, 'flex', 'Tab 2 must show warning alert when clicking __shared_with_me__');
assert.equal(alertMsg.textContent, t('shared_with_me_upload_root_warning'));
// Dismiss dialog cleanly
await ensureEl('btn-dialog-confirm').click();

// Inspect child subfolder inside __shared_with_me__
const ulSubChildren = ulRootChildren[0].querySelector('.tree-children').children;
assert.equal(ulSubChildren.length, 1);
assert.equal(ulSubChildren[0].dataset.name, 'Shared Upload Target', 'Tab 2 subfolder dataset.name must stay clean');
const ulBadge = ulSubChildren[0].querySelector('.shared-by-badge');
assert.equal(ulBadge, null, 'Tab 2 must NOT render email badge');
assert.ok(!ulSubChildren[0].querySelector('.tree-label').textContent.includes('carol@example.com'), 'Tab 2 label must NOT contain sharer email');

// Selecting the shared subfolder DOES succeed and computes clean path
await ulSubChildren[0].querySelector('.tree-node-content').click();
assert.equal(targetIdInput.value, 'sh_sub_1');
assert.equal(ensureEl('upload-target-drive-input').value, 'Google Drive Kök (root) / Benimle Paylaşılanlar / Shared Upload Target');
assert.equal(targetPanel.style.display, 'none');
console.log('✅ Suite 4 passed.');

// =========================================================================
// 5. Tab 3 (tabCompare.js): visibility, 👥 icon, shared_by badge, clean dataset.name
// =========================================================================
console.log('\n--- Suite 5: Tab 3 (tabCompare.js) ---');
await loadCompareDriveFolderTree('root');
const cmpRoot = ensureEl('compare-drive-tree-container').children[0];
const cmpRootChildren = cmpRoot.querySelector('.tree-children').children;
assert.equal(cmpRootChildren[0].dataset.id, '__shared_with_me__', 'Tab 3 must pin __shared_with_me__ at index 0');
assert.ok(cmpRootChildren[0].querySelector('.tree-label').textContent.includes('👥'), 'Tab 3 must render 👥 icon');
await cmpRootChildren[0].querySelector('.tree-toggler').click();
const cmpSubChildren = cmpRootChildren[0].querySelector('.tree-children').children;
assert.equal(cmpSubChildren.length, 1);
assert.equal(cmpSubChildren[0].dataset.name, 'Shared Upload Target', 'Tab 3 dataset.name must stay clean');
assert.equal(cmpSubChildren[0].querySelector('.shared-by-badge'), null, 'Tab 3 must NOT render email badge');
assert.ok(!cmpSubChildren[0].querySelector('.tree-label').textContent.includes('carol@example.com'), 'Tab 3 label must NOT contain sharer email');

// Direct factory backward compatibility (without optional sharedBy/isVirtual) & with optional args
const legacyDl = createTreeNode('id1', 'LegacyFolder', false, true, 0, '');
assert.equal(legacyDl.dataset.name, 'LegacyFolder');
assert.equal(legacyDl.querySelector('.shared-by-badge'), null);
const legacyUl = createTargetTreeNode('id2', 'LegacyUpload', false);
assert.equal(legacyUl.dataset.name, 'LegacyUpload');
assert.equal(legacyUl.querySelector('.shared-by-badge'), null);
const legacyCmp = createCompareTargetTreeNode('id3', 'LegacyCmp', false);
assert.equal(legacyCmp.dataset.name, 'LegacyCmp');
assert.equal(legacyCmp.querySelector('.shared-by-badge'), null);
console.log('✅ Suite 5 passed.');

// =========================================================================
// 6. Tab 4 (tabGmail.js): strictly EXCLUDES __shared_with_me__ & is_virtual
// =========================================================================
console.log('\n--- Suite 6: Tab 4 (tabGmail.js) exclusion ---');
appMock.GetSubfolders = async () => [
    { id: '__shared_with_me__', name: 'Benimle Paylaşılanlar', is_folder: true, is_virtual: true },
    { id: 'virt_extra', name: 'Other Virtual', is_folder: true, is_virtual: true },
    { id: 'real_mail_dir', name: 'Faturalar', is_folder: true },
];
const gmailRootNode = createGmailTargetTreeNode('root', 'root', true);
await expandGmailTargetFolderNode(gmailRootNode, 'root');
const gmailChildren = gmailRootNode.querySelector('.tree-children').children;
assert.equal(gmailChildren.length, 1, 'Tab 4 must filter out __shared_with_me__ and is_virtual items');
assert.equal(gmailChildren[0].dataset.id, 'real_mail_dir');

// When ONLY virtual items are returned, toggler becomes '•' and 0 children rendered
appMock.GetSubfolders = async () => [
    { id: '__shared_with_me__', name: 'Benimle Paylaşılanlar', is_folder: true, is_virtual: true },
];
const gmailOnlyVirtualRoot = createGmailTargetTreeNode('root', 'root', true);
await expandGmailTargetFolderNode(gmailOnlyVirtualRoot, 'root');
assert.equal(gmailOnlyVirtualRoot.querySelector('.tree-children').children.length, 0);
assert.equal(gmailOnlyVirtualRoot.querySelector('.tree-toggler').textContent, '•', 'Tab 4 toggler must become • when empty after filtering virtual items');
console.log('✅ Suite 6 passed.');

// =========================================================================
// 7. driveTreeContextMenu.js: hides mutating/share items on __shared_with_me__
// =========================================================================
console.log('\n--- Suite 7: driveTreeContextMenu.js restrictions ---');
const fakeMouseEv = { clientX: 50, clientY: 50, preventDefault() {}, stopPropagation() {} };
openDriveContextMenu(fakeMouseEv, '__shared_with_me__', 'Benimle Paylaşılanlar', dlRootChildren[0], () => {});
assert.equal(ensureEl('ctx-drive-new-folder').style.display, 'none');
assert.equal(ensureEl('ctx-drive-rename-folder').style.display, 'none');
assert.equal(ensureEl('ctx-drive-share').style.display, 'none');
assert.equal(ensureEl('ctx-drive-copy-link').style.display, 'none');
assert.equal(ensureEl('ctx-drive-properties').style.display, 'block');

let createCalled = false;
let renameCalled = false;
appMock.CreateDriveFolder = async () => { createCalled = true; return { name: 'X' }; };
appMock.RenameDriveFolder = async () => { renameCalled = true; };
await ensureEl('ctx-drive-new-folder').click();
assert.equal(createCalled, false, 'Clicking ctx-drive-new-folder on __shared_with_me__ must not call CreateDriveFolder');
await ensureEl('btn-dialog-confirm').click();
await ensureEl('ctx-drive-rename-folder').click();
assert.equal(renameCalled, false, 'Clicking ctx-drive-rename-folder on __shared_with_me__ must not call RenameDriveFolder');
await ensureEl('btn-dialog-confirm').click();

// Normal folder restores menu items
openDriveContextMenu(fakeMouseEv, 'f_alpha', 'Alpha', dlRootChildren[1], () => {});
assert.equal(ensureEl('ctx-drive-new-folder').style.display, 'block');
assert.equal(ensureEl('ctx-drive-rename-folder').style.display, 'block');
assert.equal(ensureEl('ctx-drive-share').style.display, 'block');
assert.equal(ensureEl('ctx-drive-copy-link').style.display, 'block');
assert.equal(ensureEl('ctx-drive-properties').style.display, 'block');
console.log('✅ Suite 7 passed.');

// =========================================================================
// 8. Tab 5 (tabNCommander.js): pinning, 👥 icon, shared_by badge, breadcrumbs, context menu & guards
// =========================================================================
console.log('\n--- Suite 8: Tab 5 (tabNCommander.js) ---');
ncState.panels.left.source = 'gdrive';
ncState.panels.left.sortField = 'name';
ncState.panels.left.sortAsc = true;
ncState.gdriveAccounts = [{ id: 'acc1', email: 'me@example.com', is_default: true }];

appMock.NCListEntries = async (_source, targetPath) => {
    if (targetPath === '/') {
        return [
            { name: 'AAA', full_path: '/AAA', is_dir: true, drive_id: 'dir_aaa', size_display: '' },
            { name: 'Benimle Paylaşılanlar', full_path: '/__shared_with_me__', is_dir: true, drive_id: '__shared_with_me__', is_virtual: true, size_display: '' },
            { name: 'ZZZ', full_path: '/ZZZ', is_dir: true, drive_id: 'dir_zzz', size_display: '' },
        ];
    }
    if (targetPath === '/__shared_with_me__' || targetPath === '/__shared_with_me__/SharedProj') {
        return [
            { name: 'SharedProj', full_path: '/__shared_with_me__/SharedProj', is_dir: true, drive_id: 'sh_dir_1', shared_by: 'dana@example.com' },
            { name: 'XSS<img src=x>.txt', full_path: '/__shared_with_me__/XSS', is_dir: false, drive_id: 'sh_f_1', shared_by: '<script>evil@x.com', size: 10, size_display: '10 B' },
        ];
    }
    return [];
};

await loadPanel('left', '/');
assert.equal(ncState.panels.left.filteredEntries[0].drive_id, '__shared_with_me__', 'NC root must pin __shared_with_me__ at index 0');
setPanelSort('left', 'name', true); // reverse sort
assert.equal(ncState.panels.left.filteredEntries[0].drive_id, '__shared_with_me__', 'NC reverse sort must still keep __shared_with_me__ at index 0');
const leftTbody = ensureEl('nc-left-tbody');
assert.ok(leftTbody.children[0].classList.contains('nc-row-virtual'));
assert.ok(leftTbody.children[0].innerHTML.includes('👥'), 'NC row must render 👥 icon for __shared_with_me__');

// Context menu on __shared_with_me__ at / hides delete, rename, share
ncState.activePanelId = 'left';
ncState.panels.left.selectedIndex = 0;
ncState.panels.left.selectedItems.clear();
showContextMenu(100, 100);
assert.equal(ensureEl('nc-ctx-delete').style.display, 'none');
assert.equal(ensureEl('nc-ctx-rename').style.display, 'none');
assert.equal(ensureEl('nc-ctx-share-menu').style.display, 'none');

// Guarded delete/rename on virtual root
let ncDeleteCalled = false;
appMock.NCDeleteSummary = async () => { ncDeleteCalled = true; return {}; };
await performDelete();
assert.equal(ncDeleteCalled, false, 'performDelete must block virtual root without calling backend');
await ensureEl('btn-dialog-confirm').click();

ensureEl('nc-rename-modal').style.display = 'none';
openRenameModal();
assert.equal(ensureEl('nc-rename-modal').style.display, 'none', 'openRenameModal must not open modal for virtual root');
await ensureEl('btn-dialog-confirm').click();

// Context menu on normal folder restores delete, rename, share
ncState.panels.left.selectedIndex = 1;
showContextMenu(100, 100);
assert.equal(ensureEl('nc-ctx-delete').style.display, '');
assert.equal(ensureEl('nc-ctx-rename').style.display, '');
assert.equal(ensureEl('nc-ctx-share-menu').style.display, '');

// Enter /__shared_with_me__/SharedProj and verify breadcrumbs & shared_by badge + XSS escaping
await loadPanel('left', '/__shared_with_me__/SharedProj');
const bcInner = ensureEl('nc-left-breadcrumbs').children[0];
const bcButtons = bcInner.querySelectorAll('.nc-breadcrumb-segment');
assert.equal(bcButtons.length, 3);
assert.ok(bcButtons[1].textContent.includes('👥 Benimle Paylaşılanlar'), 'Breadcrumb must display friendly 👥 label instead of __shared_with_me__');
assert.equal(bcButtons[1].title, '/__shared_with_me__', 'Breadcrumb title/targetPath must remain /__shared_with_me__');
assert.equal(bcButtons[2].textContent, 'SharedProj');

// Verify col-owner column (not badge in col-name), empty for owned/virtual items, HTML escaping in table rows (row 0 is '..')
const sharedDirRow = leftTbody.children[1];
const sharedFileRow = leftTbody.children[2];
assert.ok(!sharedDirRow.innerHTML.includes('nc-shared-by-badge'), 'col-name must NOT contain nc-shared-by-badge');
assert.ok(sharedDirRow.innerHTML.includes('<td class="col-owner" title="dana@example.com">dana@example.com</td>'), 'col-owner must show sharer email');
assert.ok(!sharedFileRow.innerHTML.includes('<script>'), 'shared_by must be HTML-escaped in NCommander row');
assert.ok(sharedFileRow.innerHTML.includes('<td class="col-owner" title="&lt;script&gt;evil@x.com">&lt;script&gt;evil@x.com</td>'));

// Verify sorting by owner field
setPanelSort('left', 'owner');
assert.equal(ncState.panels.left.sortField, 'owner', 'sortField must support owner');

// Verify nc-hide-col-owner on non-GDrive (local) source vs visible on gdrive source
ensureEl('nc-left-table').classList.remove('nc-hide-col-owner');
ncState.panels.left.source = 'local';
await loadPanel('left', '');
assert.ok(ensureEl('nc-left-table').classList.contains('nc-hide-col-owner'), 'local panel must hide col-owner');
ncState.panels.left.source = 'gdrive';
await loadPanel('left', '/');
assert.ok(!ensureEl('nc-left-table').classList.contains('nc-hide-col-owner'), 'gdrive panel must show col-owner when enabled');
// Virtual root and owned items have empty col-owner cell
assert.ok(leftTbody.children[0].innerHTML.includes('<td class="col-owner" title=""></td>'), 'virtual root col-owner must be empty');
assert.ok(leftTbody.children[1].innerHTML.includes('<td class="col-owner" title=""></td>'), 'owned item col-owner must be empty');

// MkDir blocked directly on /__shared_with_me__, allowed inside /__shared_with_me__/SharedProj
await loadPanel('left', '/__shared_with_me__');
showContextMenu(100, 100);
assert.equal(ensureEl('nc-ctx-mkdir').style.display, 'none', 'nc-ctx-mkdir hidden directly inside /__shared_with_me__');
ensureEl('nc-mkdir-modal').style.display = 'none';
openMkDirModal();
assert.equal(ensureEl('nc-mkdir-modal').style.display, 'none', 'openMkDirModal blocked directly inside /__shared_with_me__');
await ensureEl('btn-dialog-confirm').click();

await loadPanel('left', '/__shared_with_me__/SharedProj');
showContextMenu(100, 100);
assert.equal(ensureEl('nc-ctx-mkdir').style.display, '', 'nc-ctx-mkdir restored inside shared subfolder');
console.log('✅ Suite 8 passed.');

console.log('\n--- Suite 9: Google Drive Share Link Source (gdrive_link) ---');
const indexHtmlContent = fs.readFileSync(path.join(__dirname, 'index.html'), 'utf8');
assert.ok(indexHtmlContent.includes('value="gdrive_link"'), 'index.html must include gdrive_link protocol option');
assert.ok(indexHtmlContent.includes('id="nc-remote-gdrivelink-group"'), 'index.html must include gdrive_link group');
assert.ok(indexHtmlContent.includes('id="nc-remote-gdrive-url"'), 'index.html must include gdrive_link URL input');
assert.ok(indexHtmlContent.includes('id="nc-remote-gdrive-account"'), 'index.html must include gdrive_link account selector');
assert.ok(indexHtmlContent.includes('id="nc-remote-gdrivelink-preview-card"'), 'index.html must include gdrive_link preview card');
assert.ok(indexHtmlContent.includes('id="nc-ncshare-create-domain"'), 'index.html must include NCShare domain input');
assert.ok(
    indexHtmlContent.indexOf('id="nc-ncshare-create-domain"') < indexHtmlContent.indexOf('id="nc-ncshare-create-path"'),
    'nc-ncshare-create-domain must appear above nc-ncshare-create-path'
);

ncState.gdriveAccounts = [
    { id: 'acc_default', email: 'me@example.com', is_default: true },
    { id: 'acc_work', email: 'work@example.com', is_default: false }
];
ncState.remoteProfiles = [
    {
        id: 'gdlink_1',
        name: 'Shared Folder',
        protocol: 'gdrive_link',
        share_url: 'https://drive.google.com/drive/folders/1SharedFolderABC123',
        drive_item_id: '1SharedFolderABC123',
        drive_account_id: 'acc_default',
        drive_item_is_file: false
    },
    {
        id: 'gdlink_2',
        name: 'Project Docs',
        protocol: 'gdrive_link',
        share_url: 'https://drive.google.com/drive/folders/1ProjDocsXYZ',
        drive_item_id: '1ProjDocsXYZ',
        drive_account_id: 'acc_default',
        drive_owner_email: 'ali@firma.com',
        drive_item_is_file: false
    }
];

assert.equal(getSourceLabel('gdlink_1'), '🔗 [DRIVE-LINK] me@example.com\\Shared Folder', 'getSourceLabel must format gdrive_link profile with account email fallback');
assert.equal(getSourceLabel('gdlink_2'), '🔗 [DRIVE-LINK] ali@firma.com\\Project Docs', 'getSourceLabel must prioritize drive_owner_email');

const leftSel = ensureEl('nc-left-source-select', 'select');
leftSel.options = [
    { value: 'local' },
    { value: 'gdrive:acc_default' },
    { value: 'gdlink_1' },
    { value: 'gdrive_link:add_new' }
];
updateSourceSelects();
assert.ok(leftSel.innerHTML.includes('Google Drive Paylaşım Bağlantıları'), 'Source selector must have dedicated gdrive_link optgroup');
assert.ok(leftSel.innerHTML.includes('value="gdlink_1"'), 'Source selector must include saved gdrive_link profile');
assert.ok(leftSel.innerHTML.includes('>🔗 me@example.com\\Shared Folder</option>'), 'Source selector must show owner\\name for Drive Link');
assert.ok(leftSel.innerHTML.includes('>🔗 ali@firma.com\\Project Docs</option>'), 'Source selector must show explicit owner_email\\name for Drive Link');
assert.ok(leftSel.innerHTML.includes('value="gdrive_link:add_new"'), 'Source selector must include add_new gdrive_link option');

appMock.NCListEntries = async (source, p) => {
    if (source === 'gdlink_1' && p === '/') {
        return [{
            name: 'Lecture.pdf',
            full_path: '/Lecture.pdf',
            is_dir: false,
            size: 1024,
            shared_by: 'prof@example.com'
        }];
    }
    return [];
};
ensureEl('nc-left-table').classList.add('nc-hide-col-owner');
ncState.panels.left.source = 'gdlink_1';
await loadPanel('left', '/');
assert.ok(!ensureEl('nc-left-table').classList.contains('nc-hide-col-owner'), 'gdrive_link panel must keep col-owner visible');
const linkBc = ensureEl('nc-left-breadcrumbs').children[0]?.querySelectorAll('.nc-breadcrumb-segment') || [];
assert.ok(linkBc[0]?.textContent.includes('🔗 [DRIVE-LINK] me@example.com\\Shared Folder'), 'Breadcrumb root must show [DRIVE-LINK] owner\\name label');

ensureEl('nc-remote-modal');
ensureEl('nc-remote-proto', 'select');
ensureEl('nc-remote-gdrivelink-group');
ensureEl('nc-remote-standard-fields');
ensureEl('nc-remote-gdrive-account', 'select');
ensureEl('nc-remote-gdrive-url', 'input');
ensureEl('nc-remote-name', 'input');

openRemoteModal('left', { defaultProtocol: 'gdrive_link' });
assert.equal(ensureEl('nc-remote-proto', 'select').value, 'gdrive_link', 'openRemoteModal defaultProtocol=gdrive_link must select protocol');
assert.equal(ensureEl('nc-remote-gdrivelink-group').style.display, 'flex', 'gdrive_link field group must be visible');
assert.equal(ensureEl('nc-remote-standard-fields').style.display, 'none', 'standard fields must be hidden for gdrive_link');
assert.ok(ensureEl('nc-remote-gdrive-account').innerHTML.includes('acc_work'), 'account dropdown must populate connected Google accounts');

ensureEl('nc-remote-gdrive-url', 'input').value = 'https://drive.google.com/drive/folders/1TestFolderXYZ987';
ensureEl('nc-remote-gdrive-account', 'select').value = 'acc_work';
ensureEl('nc-remote-name', 'input').value = 'Team Assets';
const formProf = getRemoteFormData();
assert.equal(formProf.protocol, 'gdrive_link');
assert.equal(formProf.share_url, 'https://drive.google.com/drive/folders/1TestFolderXYZ987');
assert.equal(formProf.drive_account_id, 'acc_work');
assert.equal(formProf.name, 'Team Assets');
assert.ok(t('nc_remote_proto_gdrive_link', '') !== '', 'i18n must include nc_remote_proto_gdrive_link');
assert.ok(t('nc_err_gdrive_single_file_write', '') !== '', 'i18n must include nc_err_gdrive_single_file_write');
assert.ok(t('nc_ncshare_links_group', '') !== '', 'i18n must include nc_ncshare_links_group');
assert.ok(t('nc_ncshare_add_new', '') !== '', 'i18n must include nc_ncshare_add_new');
assert.ok(t('nc_remote_server_add_new', '') !== '', 'i18n must include nc_remote_server_add_new');

// Verify 0-profile visibility of all 3 remote optgroups and add-new options
ncState.remoteProfiles = [];
updateSourceSelects();
assert.ok(leftSel.innerHTML.includes('Google Drive Paylaşım Bağlantıları'), 'Empty state must still render Drive Link optgroup');
assert.ok(leftSel.innerHTML.includes('Magnet Paylaşımları (NCShare)'), 'Empty state must still render NCShare optgroup');
assert.ok(leftSel.innerHTML.includes('🌐 Uzak Sunucular (FTP / SFTP)'), 'Empty state must still render 🌐 FTP/SFTP optgroup');
assert.ok(leftSel.innerHTML.includes('value="gdrive_link:add_new"'), 'Empty state must render gdrive_link:add_new');
assert.ok(leftSel.innerHTML.includes('value="ncshare:add_new"'), 'Empty state must render ncshare:add_new');
assert.ok(leftSel.innerHTML.includes('value="remote:add_new"'), 'Empty state must render remote:add_new');

// Verify mixed saved profiles grouping, domain\name NCShare labels, FTP prefix preservation, and modal dropdown grouping
const encodedHostMagnet = 'ncshare://v1/' + Buffer.from(JSON.stringify({ sid: 'nc-1', tok: 't', ep: [], name: 'Docs', host: 'Laptop-X', perm: 'ro' })).toString('base64url') + '#Docs';
ncState.remoteProfiles = [
    { id: 'gdlink_1', name: 'Shared Folder', protocol: 'gdrive_link', share_url: 'https://drive.google.com/drive/folders/1SharedFolderABC123', drive_item_id: '1SharedFolderABC123', drive_account_id: 'acc_default' },
    { id: 'ncs_1', name: 'MyShare', protocol: 'ncshare', magnet_uri: 'ncshare://v1/abc' },
    { id: 'ncs_2', name: 'WorkShare', protocol: 'ncshare', host: 'Ofis-PC', magnet_uri: 'ncshare://v1/def' },
    { id: 'ncs_3', name: 'Docs', protocol: 'ncshare', magnet_uri: encodedHostMagnet },
    { id: 'ftp_1', name: 'Logo', protocol: 'ftp', host: 'ftp.example.com', port: 21 }
];
updateSourceSelects();
const idxGDLink = leftSel.innerHTML.indexOf('Google Drive Paylaşım Bağlantıları');
const idxNCShare = leftSel.innerHTML.indexOf('Magnet Paylaşımları (NCShare)');
const idxFTP = leftSel.innerHTML.indexOf('🌐 Uzak Sunucular (FTP / SFTP)');
assert.ok(idxGDLink !== -1 && idxNCShare !== -1 && idxFTP !== -1 && idxGDLink < idxNCShare && idxNCShare < idxFTP, 'Source dropdown groups must follow order: Drive Links -> NCShare -> FTP/SFTP');
assert.ok(leftSel.innerHTML.includes('>🧲 MyShare</option>'), 'Legacy NCShare without host must remain clean');
assert.ok(leftSel.innerHTML.includes('>🧲 Ofis-PC\\WorkShare</option>'), 'NCShare with host must show Domain\\ShareName');
assert.ok(leftSel.innerHTML.includes('>🧲 Laptop-X\\Docs</option>'), 'NCShare without profile.host must fall back to magnet payload host');
assert.equal(getSourceLabel('ncs_2'), '[NCSHARE] Ofis-PC\\WorkShare', 'getSourceLabel must format NCShare with Domain\\ShareName');
assert.ok(leftSel.innerHTML.includes('>🌐 [FTP] Logo</option>'), 'FTP item label must keep [FTP] prefix');

ncState.panels.left.source = 'ncs_2';
renderBreadcrumbs('left', '/');
const ncsBc = ensureEl('nc-left-breadcrumbs').children[0]?.querySelectorAll('.nc-breadcrumb-segment') || [];
assert.ok(ncsBc[0]?.textContent.includes('🧲 [NCSHARE] Ofis-PC\\WorkShare'), 'NCShare breadcrumb root must show [NCSHARE] Domain\\ShareName');

const modalSavedSel = ensureEl('nc-remote-saved-select', 'select');
updateRemoteModalProfileList();
assert.ok(modalSavedSel.innerHTML.includes('<optgroup label="🔗 Google Drive Paylaşım Bağlantıları">'), 'Modal saved select must group Drive Links');
assert.ok(modalSavedSel.innerHTML.includes('<optgroup label="🧲 Magnet Paylaşımları (NCShare)">'), 'Modal saved select must group NCShare');
assert.ok(modalSavedSel.innerHTML.includes('>🧲 Ofis-PC\\WorkShare</option>'), 'Modal saved select must show Domain\\ShareName for NCShare');
assert.ok(modalSavedSel.innerHTML.includes('<optgroup label="🌐 Uzak Sunucular (FTP / SFTP)">'), 'Modal saved select must group FTP/SFTP');

ensureEl('nc-remote-ncshare-group');
openRemoteModal('left', { defaultProtocol: 'ncshare' });
assert.equal(ensureEl('nc-remote-proto', 'select').value, 'ncshare', 'openRemoteModal defaultProtocol=ncshare must select ncshare');
assert.equal(ensureEl('nc-remote-ncshare-group').style.display, 'flex', 'ncshare field group must be visible');
assert.equal(ensureEl('nc-remote-standard-fields').style.display, 'none', 'standard fields must be hidden for ncshare');

openRemoteModal('left', { defaultProtocol: 'ftp' });
assert.equal(ensureEl('nc-remote-proto', 'select').value, 'ftp', 'openRemoteModal defaultProtocol=ftp must select ftp');
assert.equal(ensureEl('nc-remote-standard-fields').style.display, 'flex', 'standard fields must be visible for ftp');
assert.equal(ensureEl('nc-remote-ncshare-group').style.display, 'none', 'ncshare field group must be hidden for ftp');
assert.equal(ensureEl('nc-remote-gdrivelink-group').style.display, 'none', 'gdrive_link field group must be hidden for ftp');
console.log('✅ Suite 9 passed.');

// =========================================================================
// 10. NCommander Panel Selection Clearing & Magnet Profile Delete Refresh
// =========================================================================
console.log('\n--- Suite 10: Row Selection Clearing & Remote Profile Delete Refresh ---');

const panelLeftEl = ensureEl('nc-panel-left');
const leftTableContainer = createMockElement('div');
leftTableContainer.classList.add('nc-table-container');
panelLeftEl.appendChild(leftTableContainer);

appMock.NCListEntries = async (source, path) => {
    if (source === 'local') {
        return [
            { name: 'alpha.txt', full_path: '/tmp/alpha.txt', is_dir: false, size: 10, size_display: '10 B', mod_time_str: '-' },
            { name: 'beta_dir', full_path: '/tmp/beta_dir', is_dir: true, size: 0, size_display: '<DIR>', mod_time_str: '-' },
        ];
    }
    return [];
};

ncState.panels.left.source = 'local';
await loadPanel('left', '/tmp');
assert.equal(ncState.panels.left.selectedIndex, -1, 'loadPanel(!keepSelection) must start with selectedIndex = -1');
assert.equal(ncState.panels.left.selectedItems.size, 0, 'loadPanel(!keepSelection) must start with empty selectedItems');

const entryRows = leftTbody.children.filter((r) => !r.classList.contains('nc-row-up'));
const alphaRow = entryRows[0];
assert.ok(alphaRow, 'alpha.txt row must exist');
assert.ok(!alphaRow.classList.contains('nc-row-cursor') && !alphaRow.classList.contains('nc-row-selected'), 'Initial row must not be selected/coursored');

// 1st single click selects row
await alphaRow.onclick({ target: alphaRow, detail: 1, preventDefault() {}, stopPropagation() {} });
assert.equal(ncState.panels.left.selectedIndex, 0);
assert.equal(ncState.panels.left.selectedItems.size, 1);
assert.ok(alphaRow.classList.contains('nc-row-cursor') && alphaRow.classList.contains('nc-row-selected'), 'First single click selects row');

// Double-click (detail >= 2) keeps row selected and preserves DOM node
await alphaRow.onclick({ target: alphaRow, detail: 2, preventDefault() {}, stopPropagation() {} });
assert.equal(ncState.panels.left.selectedIndex, 0, 'Double-click must keep row cursor');
assert.equal(ncState.panels.left.selectedItems.size, 1, 'Double-click must keep row selected');
assert.equal(leftTbody.children.filter((r) => !r.classList.contains('nc-row-up'))[0], alphaRow, 'Row DOM node must stay intact across selection clicks');

// 2nd single click on same sole selected row deselects it
await alphaRow.onclick({ target: alphaRow, detail: 1, preventDefault() {}, stopPropagation() {} });
assert.equal(ncState.panels.left.selectedIndex, -1, 'Second single click on sole selected row clears selectedIndex');
assert.equal(ncState.panels.left.selectedItems.size, 0, 'Second single click on sole selected row clears selectedItems');
assert.ok(!alphaRow.classList.contains('nc-row-cursor') && !alphaRow.classList.contains('nc-row-selected'), 'Second single click removes CSS selection classes');

// Selecting again then clicking empty tableContainer space clears selection
await alphaRow.onclick({ target: alphaRow, detail: 1, preventDefault() {}, stopPropagation() {} });
assert.equal(ncState.panels.left.selectedItems.size, 1);
await leftTableContainer.onclick({ target: leftTableContainer, preventDefault() {}, stopPropagation() {} });
assert.equal(ncState.panels.left.selectedIndex, -1, 'Clicking empty table container space must clear selectedIndex');
assert.equal(ncState.panels.left.selectedItems.size, 0, 'Clicking empty table container space must clear selectedItems');

// clearSelection clears both selectedItems and selectedIndex
handleRowClick('left', 1, { detail: 1 });
assert.equal(ncState.panels.left.selectedIndex, 1);
clearSelection('left');
assert.equal(ncState.panels.left.selectedIndex, -1);
assert.equal(ncState.panels.left.selectedItems.size, 0);

// deleteRemoteProfile updates list, dropdowns, modal select, and switches active panel off deleted magnet share
let backendProfiles = [
    { id: 'ncs_old', name: 'OldMagnet', protocol: 'ncshare', host: 'PC-1', magnet_uri: 'ncshare://v1/old' },
    { id: 'ftp_keep', name: 'KeepFTP', protocol: 'ftp', host: 'ftp.example.com', port: 21 },
];
appMock.NCGetRemoteProfiles = async () => backendProfiles;
appMock.NCDeleteRemoteProfile = async (delId) => {
    backendProfiles = backendProfiles.filter((p) => p.id !== delId);
};
ncState.drives = [{ full_path: '/tmp' }];
ncState.remoteProfiles = [...backendProfiles];
ncState.panels.left.source = 'ncs_old';
updateSourceSelects();
updateRemoteModalProfileList();
modalSavedSel.value = 'ncs_old';

const delPromise = deleteRemoteProfile();
await Promise.resolve();
await ensureEl('btn-dialog-confirm').click();
await delPromise;

assert.ok(!ncState.remoteProfiles.some((p) => p.id === 'ncs_old'), 'Deleted profile must be gone from ncState.remoteProfiles');
assert.ok(!leftSel.innerHTML.includes('ncs_old'), 'Deleted profile must be removed from panel source dropdown');
assert.ok(!modalSavedSel.innerHTML.includes('ncs_old'), 'Deleted profile must be removed from modal saved dropdown');
assert.equal(modalSavedSel.value, 'new', 'Modal select must reset to new after deleting profile');
assert.equal(ncState.panels.left.source, 'local', 'Panel displaying deleted magnet profile must switch back to local');
console.log('✅ Suite 10 passed.');

// =========================================================================
// 11. Local Trash vs Permanent Delete Scope & Option B Busy Warning
// =========================================================================
console.log('\n--- Suite 11: Local Trash vs Permanent Delete Scope & Busy Warning ---');

// Context menu permanent delete visibility: ONLY on local
ncState.activePanelId = 'left';
ncState.panels.left.currentPath = '/tmp';
ncState.panels.left.filteredEntries = [{ name: 'alpha.txt', full_path: '/tmp/alpha.txt', is_dir: false }];
ncState.panels.left.selectedIndex = 0;
ncState.panels.left.selectedItems = new Set(['/tmp/alpha.txt']);

ncState.panels.left.source = 'local';
showContextMenu(50, 50);
assert.equal(ensureEl('nc-ctx-delete-permanent').style.display, '', '#nc-ctx-delete-permanent must be visible on local');

ncState.remoteProfiles = [
    { id: 'gdlink_1', name: 'Shared Folder', protocol: 'gdrive_link', share_url: 'https://drive.google.com/drive/folders/1SharedFolderABC123', drive_item_id: '1SharedFolderABC123' },
    { id: 'ncs_2', name: 'WorkShare', protocol: 'ncshare', host: 'Ofis-PC', magnet_uri: 'ncshare://v1/def' },
];
for (const nonLocalSource of ['gdrive', 'gdrive:acc_default', 'gdlink_1', 'ncs_2']) {
    ncState.panels.left.source = nonLocalSource;
    showContextMenu(50, 50);
    assert.equal(ensureEl('nc-ctx-delete-permanent').style.display, 'none', `#nc-ctx-delete-permanent must be hidden on ${nonLocalSource}`);
}

// Local default delete calls NCDelete (Trash), permanent delete calls NCDeletePermanent
let deleteCalls = [];
let permDeleteCalls = [];
appMock.NCDeleteSummary = async () => ({ hasNonEmpty: false, totalFiles: 1, totalDirs: 0, totalBytes: 10, truncated: false });
appMock.NCDelete = async (src, items) => { deleteCalls.push({ src, items }); };
appMock.NCDeletePermanent = async (src, items) => { permDeleteCalls.push({ src, items }); };

ncState.panels.left.source = 'local';
ncState.panels.left.selectedIndex = 0;
ncState.panels.left.selectedItems = new Set(['/tmp/alpha.txt']);

let trashPromise = performDelete();
await Promise.resolve();
await ensureEl('btn-dialog-confirm').click();
await trashPromise;
assert.equal(deleteCalls.length, 1, 'Default performDelete on local must call NCDelete (Trash)');
assert.equal(permDeleteCalls.length, 0, 'Default performDelete on local must NOT call NCDeletePermanent');

ncState.panels.left.selectedIndex = 0;
ncState.panels.left.selectedItems = new Set(['/tmp/alpha.txt']);
let permPromise = performDelete({ permanent: true });
await Promise.resolve();
await ensureEl('btn-dialog-confirm').click();
await permPromise;
assert.equal(permDeleteCalls.length, 1, 'performDelete({ permanent: true }) on local must call NCDeletePermanent');

// Permanent delete blocked on gdrive & gdrive_link even if invoked via keyboard shortcut
deleteCalls = [];
permDeleteCalls = [];
for (const driveSrc of ['gdrive', 'gdrive:acc_default', 'gdlink_1']) {
    ncState.panels.left.source = driveSrc;
    ncState.panels.left.selectedIndex = 0;
    ncState.panels.left.selectedItems = new Set(['/Item']);
    await performDelete({ permanent: true });
    assert.equal(deleteCalls.length, 0, `Blocked permanent delete on ${driveSrc} must not call NCDelete`);
    assert.equal(permDeleteCalls.length, 0, `Blocked permanent delete on ${driveSrc} must not call NCDeletePermanent`);
    assert.ok(ensureEl('nc-share-toast').textContent.includes('kalıcı silme kapalıdır'), `Must show permanent-delete blocked toast for ${driveSrc}`);
}

// Option B: Busy warning toast without queueing when isDeleting is true
ncState.panels.left.source = 'local';
ncState.isDeleting = true;
await performDelete();
assert.equal(deleteCalls.length, 0, 'Concurrent delete must not invoke backend while isDeleting is true');
assert.ok(ensureEl('nc-share-toast').textContent.includes('Devam eden bir silme işlemi var'), 'Must display Option B busy toast instead of silently ignoring');
ncState.isDeleting = false;

console.log('✅ Suite 11 passed.');

console.log('\n🎉 ALL SHARED WITH ME FRONTEND REGRESSION TESTS PASSED (11/11)!');
process.exit(0);
