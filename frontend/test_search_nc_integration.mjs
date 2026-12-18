// NCommander search entry points: shortcut mapping and search root choice.
import assert from 'node:assert/strict';
import { ncSearchShortcut, searchRootFor, searchPillText, parentDirOf, searchRootFromView, searchTargetChoices, inferResultsPanel, targetIsSearchRoot, resolveResultsPanel } from './src/modules/searchEntry.js';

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

check('panel targets: open folder, drive list, remote root', () => {
    const panels = { left: { source: 'local', currentPath: '' }, right: { source: 'gdrive', currentPath: '' } };
    const c = searchTargetChoices(panels, 'left');
    assert.equal(c.options[0].target, null);
    assert.deepEqual(c.options[1].target, { kind: 'gdrive', path: '/', driveFolderId: '', display: '/' });
    assert.equal(c.defaultPanel, 'right');
    assert.equal(searchTargetChoices({ left: { source: 'local', currentPath: 'D:\\' } }, 'left').defaultPanel, 'left');
});

// Target choice follows the panel the results were searched from, not the
// panel the window was reopened from (left C:\\klasör, right D:\\, search
// run on the right: target stays left even when reopened from the left).
const twoPanels = { left: { source: 'local', currentPath: 'C:\\klasör' }, right: { source: 'local', currentPath: 'D:\\' } };
check('default target is opposite the results panel', () => {
    const c = searchTargetChoices(twoPanels, 'right');
    assert.equal(c.defaultPanel, 'left');
    assert.deepEqual(c.options.map(o => [o.panel, o.target && o.target.path]), [['left', 'C:\\klasör'], ['right', 'D:\\']]);
    assert.equal(searchTargetChoices(twoPanels, 'left').defaultPanel, 'right');
});
check('unavailable default falls back to the other panel', () => {
    const p = { left: { source: 'local', currentPath: '' }, right: { source: 'local', currentPath: 'D:\\' } };
    const c = searchTargetChoices(p, 'right');
    assert.equal(c.options[0].target, null);
    assert.equal(c.defaultPanel, 'right');
    assert.equal(searchTargetChoices({ left: { source: 'local', currentPath: '' }, right: { source: 'local', currentPath: '' } }, 'left').defaultPanel, null);
});
check('results panel inferred from the kept root', () => {
    assert.equal(inferResultsPanel(twoPanels, { source_kind: 'local', root_path: 'd:\\' }), 'right');
    assert.equal(inferResultsPanel(twoPanels, { source_kind: 'local', root_path: 'C:\\Klasör\\' }), 'left');
    assert.equal(inferResultsPanel(twoPanels, { source_kind: 'local', root_path: 'E:\\' }), null);
    assert.equal(inferResultsPanel(twoPanels, { source_kind: 'gdrive', root_path: 'D:\\' }), null);
    assert.equal(inferResultsPanel(twoPanels, null), null);
});
check('target is the search root', () => {
    const root = { source_kind: 'local', root_path: 'D:\\' };
    assert.equal(targetIsSearchRoot({ kind: 'local', path: 'd:\\' }, root), true);
    assert.equal(targetIsSearchRoot({ kind: 'local', path: 'D:\\yol' }, root), false);
    assert.equal(targetIsSearchRoot({ kind: 'local', path: '/home/u/Foto/' }, { source_kind: 'local', root_path: '/home/u/Foto' }), true);
    assert.equal(targetIsSearchRoot({ kind: 'local', path: '/home/u/foto' }, { source_kind: 'local', root_path: '/home/u/Foto' }), false);
    assert.equal(targetIsSearchRoot({ kind: 'gdrive', path: '/' }, { source_kind: 'local', root_path: '/' }), false);
    assert.equal(targetIsSearchRoot(null, root), false);
});

check('results panel: remembered, else inferred, else opened-from', () => {
    const root = { source_kind: 'local', root_path: 'D:\\' };
    assert.equal(resolveResultsPanel('right', twoPanels, root, 'left'), 'right');
    assert.equal(resolveResultsPanel(null, twoPanels, root, 'left'), 'right');
    assert.equal(resolveResultsPanel(null, twoPanels, { source_kind: 'local', root_path: 'E:\\' }, 'left'), 'left');
    assert.equal(resolveResultsPanel(null, twoPanels, null, undefined), 'left');
});

console.log(`search nc integration: ${passed}/${total} passed`);
