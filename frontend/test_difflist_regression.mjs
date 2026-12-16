// Pure-helper tests for the shared diff list module (no DOM, no Wails).
import assert from 'node:assert/strict';
import {
    defaultCategories, buildSummaryText, statusClass, panelSideForDiff, relPathInRoot, skipReasonText
} from './src/modules/diffListCore.js';

assert.deepEqual(defaultCategories('delete'), ['only_here']);
assert.deepEqual(defaultCategories('copy'), ['only_here', 'modified_newer_here']);
assert.deepEqual(defaultCategories('move'), ['only_here', 'modified_newer_here']);
assert.deepEqual(defaultCategories('sync'), []);

const p = { files: 12, dirs: 3, same_files_untouched: 840 };
const del = buildSummaryText(p, 'delete');
assert.ok(del.includes('Sadece farklı olan 12 dosya ve 3 klasör silinecek.'), del);
assert.ok(del.includes('Her iki tarafta aynı olan 840 dosyaya dokunulmayacak.'), del);
assert.ok(buildSummaryText(p, 'copy').includes('kopyalanacak'));
assert.ok(buildSummaryText(p, 'move').includes('taşınacak'));
assert.ok(buildSummaryText(p, 'sync').includes('12 dosya ve 3 klasör'));
assert.ok(!buildSummaryText({ files: 1, dirs: 0, same_files_untouched: 0 }, 'delete').includes('dokunulmayacak'));
// custom translator (tf-style) is honoured
assert.equal(buildSummaryText(p, 'delete', (k, fb) => 'X' + k).startsWith('Xdiff_confirm_main_delete'), true);

for (const s of ['left_only', 'right_only']) assert.equal(statusClass(s), 'nc-diff-only');
assert.equal(statusClass('modified'), 'nc-diff-modified');
assert.equal(statusClass('conflict'), 'nc-diff-conflict');
assert.equal(statusClass('contains'), 'nc-diff-contains');
for (const s of ['name_conflict', 'unknown', 'uncomparable', 'duplicate']) assert.equal(statusClass(s), 'nc-diff-blocked');

// --- Task 11: panel ↔ DiffSet root mapping ---
const mkDiff = (lk, lp, rk, rp) => ({
    left: { source_kind: lk, root_path: lp, display: lp },
    right: { source_kind: rk, root_path: rp, display: rp }
});
const dLocal = mkDiff('local', '/v/a', 'gdrive', '/Yedek');
assert.equal(panelSideForDiff(dLocal, { source: 'local', currentPath: '/v/a/x' }), 'left');
assert.equal(panelSideForDiff(dLocal, { source: 'local', currentPath: '/v/a' }), 'left');
assert.equal(panelSideForDiff(dLocal, { source: 'local', currentPath: '/v/b' }), null);
assert.equal(panelSideForDiff(dLocal, { source: 'local', currentPath: '/v/ab' }), null); // sibling with shared prefix
assert.equal(panelSideForDiff(dLocal, { source: 'local', currentPath: '/v' }), null);    // parent of root
assert.equal(panelSideForDiff(dLocal, { source: 'gdrive', currentPath: '/Yedek/2024' }), 'right');
assert.equal(panelSideForDiff(dLocal, { source: 'GDrive', currentPath: '/Yedek' }), 'right'); // kind case-insensitive
assert.equal(panelSideForDiff(dLocal, { source: 'ftp:1', currentPath: '/v/a' }), null);      // other source
assert.equal(panelSideForDiff(dLocal, { source: 'gdrive', currentPath: '/v/a' }), null);     // path of the other kind
assert.equal(panelSideForDiff(null, { source: 'local', currentPath: '/v/a' }), null);
assert.equal(panelSideForDiff(dLocal, null), null);
// custom kind equality (e.g. gdrive ≡ gdrive:<default account>)
assert.equal(panelSideForDiff(dLocal, { source: 'gdrive:acc1', currentPath: '/Yedek' },
    { kindEquals: (a, b) => a.replace(/:.*$/, '') === b.replace(/:.*$/, '') }), 'right');

// Windows paths: separator and case-insensitive drive/dir names
const dWin = mkDiff('local', 'C:\\v\\a', 'gdrive', '/');
assert.equal(relPathInRoot(dWin, 'left', 'C:\\v\\a\\x\\y.txt'), 'x/y.txt');
assert.equal(relPathInRoot(dWin, 'left', 'C:\\v\\a'), '');
assert.equal(relPathInRoot(dWin, 'left', 'C:\\v\\a\\'), '');
assert.equal(relPathInRoot(dWin, 'left', 'C:\\v\\ab\\x'), null);
assert.equal(panelSideForDiff(dWin, { source: 'local', currentPath: 'c:\\V\\A\\x' }), 'left');
assert.equal(panelSideForDiff(dWin, { source: 'local', currentPath: 'C:\\v\\ab' }), null);
// POSIX paths stay case-sensitive
assert.equal(relPathInRoot(dLocal, 'left', '/V/A/x'), null);
assert.equal(relPathInRoot(dLocal, 'left', '/v/a/x/y.txt'), 'x/y.txt');
assert.equal(relPathInRoot(dLocal, 'left', '/v/a//x/./y.txt'), 'x/y.txt');
assert.equal(relPathInRoot(dLocal, 'left', '/v/a/x/../../b'), null);
// Drive root and NFC normalization
assert.equal(relPathInRoot(dWin, 'right', '/Belgeler/a.txt'), 'Belgeler/a.txt');
assert.equal(relPathInRoot(dWin, 'right', '/'), '');
assert.equal(relPathInRoot(dLocal, 'right', '/Yedek/cafe\u0301.txt'), 'caf\u00e9.txt');
assert.equal(relPathInRoot(dLocal, 'middle', '/v/a/x'), null);
assert.equal(relPathInRoot(dLocal, 'left', ''), null);

// Nested / overlapping roots: the most specific root wins, ties → preferred side
const dNest = mkDiff('local', '/a', 'local', '/a/b');
assert.equal(panelSideForDiff(dNest, { source: 'local', currentPath: '/a/b' }), 'right');
assert.equal(panelSideForDiff(dNest, { source: 'local', currentPath: '/a/b/c' }), 'right');
assert.equal(panelSideForDiff(dNest, { source: 'local', currentPath: '/a/x' }), 'left');
assert.equal(panelSideForDiff(dNest, { source: 'local', currentPath: '/a' }), 'left');
const dNestRev = mkDiff('local', '/a/b', 'local', '/a');
assert.equal(panelSideForDiff(dNestRev, { source: 'local', currentPath: '/a/b/c' }, { preferredSide: 'right' }), 'left');
const dSame = mkDiff('gdrive', '/X', 'gdrive:acc', '/X');
const anyDrive = { kindEquals: (a, b) => a.replace(/:.*$/, '') === b.replace(/:.*$/, '') };
assert.equal(panelSideForDiff(dSame, { source: 'gdrive', currentPath: '/X/y' }, { ...anyDrive, preferredSide: 'right' }), 'right');
assert.equal(panelSideForDiff(dSame, { source: 'gdrive', currentPath: '/X/y' }, { ...anyDrive, preferredSide: 'left' }), 'left');
assert.equal(panelSideForDiff(dSame, { source: 'gdrive', currentPath: '/X/y' }, anyDrive), 'left');
const dWinNest = mkDiff('local', 'C:\\v', 'local', 'c:\\V\\a');
assert.equal(panelSideForDiff(dWinNest, { source: 'local', currentPath: 'C:\\v\\a\\x' }), 'right');

// Queue SKIPPED reason codes → short texts
assert.equal(skipReasonText('changed_since_compare'), 'karşılaştırmadan sonra değişmiş');
assert.equal(skipReasonText('not_found'), 'bulunamadı');
assert.equal(skipReasonText('too_large_to_verify'), 'doğrulanamayacak kadar büyük');
assert.equal(skipReasonText('something_else'), 'something_else');
assert.equal(skipReasonText('not_found', (k, fb) => 'T:' + k), 'T:diff_skip_not_found');

console.log('✅ diffList regression passed.');
