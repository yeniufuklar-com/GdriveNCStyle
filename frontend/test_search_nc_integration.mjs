// NCommander search entry points: shortcut mapping and search root choice.
import assert from 'node:assert/strict';
import { ncSearchShortcut, searchRootFor, searchPillText, parentDirOf, searchRootFromView, searchTargetFromPanels } from './src/modules/searchEntry.js';

let passed = 0, total = 0;
function check(name, fn) {
    total++;
    try { fn(); passed++; } catch (e) { console.error('FAIL', name, e.message); process.exitCode = 1; }
}

check('Alt+F7 opens search', () => {
    assert.equal(ncSearchShortcut({ code: 'F7', key: 'F7', altKey: true }), true);
});
check('plain F7 stays MkDir', () => {
    assert.equal(ncSearchShortcut({ code: 'F7', key: 'F7', altKey: false }), false);
});
check('Alt+F6 is not search', () => {
    assert.equal(ncSearchShortcut({ code: 'F6', key: 'F6', altKey: true }), false);
});
check('Ctrl+Alt+F7 is not search', () => {
    assert.equal(ncSearchShortcut({ code: 'F7', key: 'F7', altKey: true, ctrlKey: true }), false);
});

const panel = { source: 'local', currentPath: '/home/u/Foto' };
check('toolbar: current folder', () => {
    assert.deepEqual(searchRootFor(panel, null), { kind: 'local', path: '/home/u/Foto' });
});
check('context menu on a folder: that folder', () => {
    assert.deepEqual(searchRootFor(panel, { name: 'Tatil', full_path: '/home/u/Foto/Tatil', is_dir: true }, true),
        { kind: 'local', path: '/home/u/Foto/Tatil' });
});
check('context menu on a file: current folder', () => {
    assert.deepEqual(searchRootFor(panel, { name: 'a.jpg', full_path: '/home/u/Foto/a.jpg', is_dir: false }, true),
        { kind: 'local', path: '/home/u/Foto' });
});
check('context menu on ..: current folder', () => {
    assert.deepEqual(searchRootFor(panel, { name: '..', full_path: '/home/u', is_dir: true }, true),
        { kind: 'local', path: '/home/u/Foto' });
});
check('local computer root cannot be searched', () => {
    assert.equal(searchRootFor({ source: 'local', currentPath: '' }, null), null);
});
check('drive panel root', () => {
    assert.deepEqual(searchRootFor({ source: 'gdrive:acc1', currentPath: '/' }, null), { kind: 'gdrive:acc1', path: '/' });
});

check('pill hidden without search', () => {
    assert.equal(searchPillText(null), '');
    assert.equal(searchPillText({ state: 'cleared', matched: 0 }), '');
});
check('pill running', () => {
    assert.equal(searchPillText({ state: 'running', matched: 12 }), '🔍 Arama sürüyor… (12)');
});
check('pill done', () => {
    assert.equal(searchPillText({ state: 'done', matched: 3 }), '🔍 3 sonuç');
});

check('parent of posix path', () => {
    assert.deepEqual(parentDirOf('local', '/a/b/c.jpg'), { dir: '/a/b', name: 'c.jpg' });
    assert.deepEqual(parentDirOf('gdrive', '/c.jpg'), { dir: '/', name: 'c.jpg' });
});
check('parent of windows path', () => {
    assert.deepEqual(parentDirOf('local', 'C:\\Users\\u\\a.jpg'), { dir: 'C:\\Users\\u', name: 'a.jpg' });
    assert.deepEqual(parentDirOf('local', 'C:\\a.jpg'), { dir: 'C:\\', name: 'a.jpg' });
});

check('reopen after reload uses the kept search root', () => {
    assert.deepEqual(searchRootFromView({ state: 'done', root: { source_kind: 'local', root_path: '/a', display: '/a' } }),
        { kind: 'local', path: '/a', display: '/a' });
    assert.deepEqual(searchRootFromView({ state: 'done', root: { source_kind: 'gdrive:x', root_path: '/F', display: '' } }),
        { kind: 'gdrive:x', path: '/F', display: '/F' });
});
check('no kept search root', () => {
    assert.equal(searchRootFromView(null), null);
    assert.equal(searchRootFromView({ state: 'cleared', root: { source_kind: 'local', root_path: '/a' } }), null);
    assert.equal(searchRootFromView({ state: 'done', root: { source_kind: '', root_path: '' } }), null);
});

// Copy/move target: the folder open in the panel facing the one the search
// was opened from. With no folder open there (drive list), the result names
// that panel so the message can say where to open one.
check('target is the other panel folder', () => {
    const panels = { left: { source: 'local', currentPath: 'D:\\' }, right: { source: 'local', currentPath: 'E:\\Yedek' } };
    assert.deepEqual(searchTargetFromPanels(panels, 'left'), { kind: 'local', path: 'E:\\Yedek', driveFolderId: '', display: 'E:\\Yedek' });
    assert.deepEqual(searchTargetFromPanels(panels, 'right'), { kind: 'local', path: 'D:\\', driveFolderId: '', display: 'D:\\' });
});
check('no folder open in the other panel', () => {
    const panels = { left: { source: 'local', currentPath: 'D:\\' }, right: { source: 'local', currentPath: '' } };
    assert.deepEqual(searchTargetFromPanels(panels, 'left'), { missing: true, panel: 'right' });
    assert.deepEqual(searchTargetFromPanels({ left: panels.left }, 'left'), { missing: true, panel: 'right' });
});
check('remote other panel at its root is a target', () => {
    const panels = { left: { source: 'local', currentPath: '/a' }, right: { source: 'gdrive', currentPath: '' } };
    assert.deepEqual(searchTargetFromPanels(panels, 'left'), { kind: 'gdrive', path: '/', driveFolderId: '', display: '/' });
});

console.log(`search nc integration: ${passed}/${total} passed`);
