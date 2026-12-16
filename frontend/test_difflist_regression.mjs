// Pure-helper tests for the shared diff list module (no DOM, no Wails).
import assert from 'node:assert/strict';
import {
    defaultCategories, buildSummaryText, statusClass, panelSideForDiff, relPathInRoot, skipReasonText,
    migrateCompareHistoryEntry, compareHistoryKey, compareBadgeCounts, sourceKindClass,
    contentVerifyAllowed, driveDedupSide, diffStatusLabel, encodeCompareFavorite, compareFavoriteToDisk, categoryDefsFor, categoryCountFor,
    failedListRetryState
} from './src/modules/diffListCore.js';

assert.deepEqual(defaultCategories('delete'), ['only_here']);
assert.deepEqual(defaultCategories('copy'), ['only_here', 'modified_newer_here']);
assert.deepEqual(defaultCategories('move'), ['only_here', 'modified_newer_here']);
assert.deepEqual(defaultCategories('sync'), ['only_here', 'modified_newer_here']);
// Sync dialog: only the two categories the backend accepts, both directions
assert.deepEqual(categoryDefsFor('sync').map((d) => d[0]), ['only_here', 'modified_newer_here']);
assert.deepEqual(categoryDefsFor('sync').map((d) => d[2]), ['Yalnızca bir tarafta olanlar', 'Değişmiş — yeni olan taraf kazanır']);
assert.equal(categoryDefsFor('copy').length, 5);
const cnts = { left_only: 3, right_only: 2, modified: 4, conflict: 1 };
assert.equal(categoryCountFor('sync', 'left', 'only_here', cnts), 5);
assert.equal(categoryCountFor('sync', 'right', 'only_here', cnts), 5);
assert.equal(categoryCountFor('copy', 'left', 'only_here', cnts), 3);
assert.equal(categoryCountFor('delete', 'right', 'only_here', cnts), 2);
assert.equal(categoryCountFor('copy', 'left', 'modified', cnts), 4);
assert.equal(categoryCountFor('copy', 'left', 'conflict', cnts), 1);
assert.equal(categoryCountFor('copy', 'left', 'modified_newer_here', cnts), null);
assert.equal(categoryCountFor('sync', 'left', 'modified_newer_here', cnts), null);
// Newer-side counts come from the summary's modified_newer_left/right.
const sumN = { counts: cnts, modified_newer_left: 3, modified_newer_right: 1 };
assert.equal(categoryCountFor('copy', 'left', 'modified_newer_here', sumN.counts, sumN), 3);
assert.equal(categoryCountFor('copy', 'left', 'modified_newer_there', sumN.counts, sumN), 1);
assert.equal(categoryCountFor('delete', 'right', 'modified_newer_here', sumN.counts, sumN), 1);
assert.equal(categoryCountFor('move', 'right', 'modified_newer_there', sumN.counts, sumN), 3);
assert.equal(categoryCountFor('sync', 'left', 'modified_newer_here', sumN.counts, sumN), 4);
assert.equal(categoryCountFor('sync', 'left', 'only_here', null), 0);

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

// --- Task 12: Compare tab helpers ---
// History / favorites: old Local↔Drive entries become the new pair format.
assert.deepEqual(migrateCompareHistoryEntry({ localPath: '/a', drivePath: 'Drive', driveID: 'x' }),
    { left_kind: 'local', left_path: '/a', right_kind: 'gdrive', right_path: 'Drive', right_drive_id: 'x' });
assert.deepEqual(migrateCompareHistoryEntry({
    localPath: '/a', drivePath: 'Google Drive Kök (root) / Yedek / 2024', driveID: 'id9', timestamp: 7
}), { left_kind: 'local', left_path: '/a', right_kind: 'gdrive', right_path: '/Yedek/2024', right_drive_id: 'id9', timestamp: 7 });
assert.deepEqual(migrateCompareHistoryEntry({ localPath: 'C:\\v', drivePath: 'Google Drive Kök (root)', driveID: 'root' }),
    { left_kind: 'local', left_path: 'C:\\v', right_kind: 'gdrive', right_path: '/', right_drive_id: 'root' });
assert.deepEqual(migrateCompareHistoryEntry({ localPath: '/a', driveID: 'root' }),
    { left_kind: 'local', left_path: '/a', right_kind: 'gdrive', right_path: '/', right_drive_id: 'root' });
// Real old format: the tree root's name from GetFolderDetails('root') is "Google Drive Kök"
assert.deepEqual(migrateCompareHistoryEntry({ localPath: '/a', drivePath: 'Google Drive Kök / A / B', driveID: 'idB', timestamp: 1 }),
    { left_kind: 'local', left_path: '/a', right_kind: 'gdrive', right_path: '/A/B', right_drive_id: 'idB', timestamp: 1 });
assert.equal(migrateCompareHistoryEntry({ localPath: '/a', drivePath: 'Google Drive Kök', driveID: 'whatever' }).right_path, '/');
assert.equal(migrateCompareHistoryEntry({ localPath: '/a', drivePath: 'Google Drive Kök / Yedek', driveID: 'q' }).right_path, '/Yedek');
// "shared with me" node → NC virtual /__shared_with_me__
assert.equal(migrateCompareHistoryEntry({ localPath: '/a', drivePath: 'Google Drive Kök / Benimle Paylaşılanlar / Proje / X', driveID: 's1' }).right_path,
    '/__shared_with_me__/Proje/X');
assert.equal(migrateCompareHistoryEntry({ localPath: '/a', drivePath: 'Google Drive Kök / Shared with me / P', driveID: 's2' },
    { sharedLabels: ['Shared with me'] }).right_path, '/__shared_with_me__/P');
// a folder merely named like the shared node deeper in the tree is not mapped
assert.equal(migrateCompareHistoryEntry({ localPath: '/a', drivePath: 'Google Drive Kök / A / Benimle Paylaşılanlar', driveID: 's3' }).right_path,
    '/A/Benimle Paylaşılanlar');
// tree rooted at a non-root configuredRootID: cannot be mapped, kept as is
assert.equal(migrateCompareHistoryEntry({ localPath: '/a', drivePath: 'Arşiv / 2024', driveID: 'c1' }).right_path, 'Arşiv / 2024');
// translated root label passed by the caller
assert.equal(migrateCompareHistoryEntry({ localPath: '/a', drivePath: 'Drive Root / X', driveID: 'q' },
    { rootLabels: ['Drive Root'] }).right_path, '/X');
// old favorites (driveFolderName / driveFolderId, id, createdAt)
assert.deepEqual(migrateCompareHistoryEntry({ id: 'fav_1', localPath: '/a', driveFolderName: 'X', driveFolderId: 'y', createdAt: 3 }),
    { left_kind: 'local', left_path: '/a', right_kind: 'gdrive', right_path: 'X', right_drive_id: 'y', id: 'fav_1', createdAt: 3 });
// already-new entries pass through unchanged
const newEntry = { left_kind: 'ftp:1', left_path: '/pub', right_kind: 'gdrive:acc', right_path: '/Yedek', timestamp: 5 };
assert.deepEqual(migrateCompareHistoryEntry(newEntry), newEntry);
const newFav = { id: 'f2', left_kind: 'local', left_path: '/x', right_kind: 'local', right_path: '/y', createdAt: 1 };
assert.deepEqual(migrateCompareHistoryEntry(newFav), newFav);
// garbage → null
for (const g of [null, undefined, 42, 'x', [], {}, { localPath: '' }, { localPath: 5 },
    { left_kind: 'local' }, { left_kind: '', left_path: '/a', right_kind: 'gdrive', right_path: '/' },
    { left_kind: 'local', left_path: '/a', right_kind: 'gdrive', right_path: 7 }]) {
    assert.equal(migrateCompareHistoryEntry(g), null, JSON.stringify(g));
}
assert.equal(compareHistoryKey(newEntry), compareHistoryKey({ ...newEntry, timestamp: 9 }));
// Favourites survive favorites.json: first-class pair fields (Go CompareFavoritePair), no label trick
const favPair = { id: 'f9', left_kind: 'p_sftp', left_path: '/srv', right_kind: 'gdrive:acc', right_path: '/Yedek', right_drive_id: 'd1', left_drive_id: 'l1', createdAt: 4 };
const enc = encodeCompareFavorite(favPair);
assert.equal(enc.label, undefined);
assert.deepEqual(migrateCompareHistoryEntry(enc), enc); // new format in localStorage
const onDisk = compareFavoriteToDisk(enc); // what tabNCommander.syncFavoritesToFile writes
for (const k of ['left_kind', 'left_path', 'right_kind', 'right_path', 'left_drive_id', 'right_drive_id']) assert.equal(onDisk[k], favPair[k], k);
assert.equal(onDisk.label, '');
const back = migrateCompareHistoryEntry(JSON.parse(JSON.stringify(onDisk))); // round trip via JSON (Go omitempty drops empties)
assert.deepEqual(Object.fromEntries(Object.keys(favPair).map((k) => [k, back[k]])), favPair);
const noDrive = encodeCompareFavorite({ left_kind: 'local', left_path: '/a', right_kind: 'local', right_path: '/b' });
const backNoDrive = migrateCompareHistoryEntry(compareFavoriteToDisk(noDrive));
assert.deepEqual([backNoDrive.left_kind, backNoDrive.left_path, backNoDrive.right_kind, backNoDrive.right_path, backNoDrive.left_drive_id, backNoDrive.right_drive_id],
    ['local', '/a', 'local', '/b', undefined, undefined]);
// user label is kept, never mistaken for the pair
assert.equal(encodeCompareFavorite({ ...favPair, label: 'Yedek çifti' }).label, 'Yedek çifti');
// OLD favourites.json form: pair rides in label "pair:{json}" -> still decoded (read fallback)
const oldEnc = 'pair:' + JSON.stringify({ left_kind: 'p_sftp', left_path: '/srv', right_kind: 'gdrive:acc', right_path: '/Yedek', right_drive_id: 'd1' });
const oldOnDisk = { id: 'f9', localPath: '/srv', driveFolderId: 'd1', driveFolderName: '/Yedek', driveID: 'd1', drivePath: '/Yedek', label: oldEnc, createdAt: 4 };
assert.deepEqual(migrateCompareHistoryEntry(oldOnDisk), { left_kind: 'p_sftp', left_path: '/srv', right_kind: 'gdrive:acc', right_path: '/Yedek', right_drive_id: 'd1', id: 'f9', createdAt: 4 });
assert.deepEqual(migrateCompareHistoryEntry({ localPath: '/a', driveID: 'root', label: noDrive.label || 'pair:' + JSON.stringify({ left_kind: 'local', left_path: '/a', right_kind: 'local', right_path: '/b' }) }),
    { left_kind: 'local', left_path: '/a', right_kind: 'local', right_path: '/b' });
// broken label → legacy conversion
assert.equal(migrateCompareHistoryEntry({ localPath: '/a', driveID: 'root', label: 'pair:{oops' }).right_kind, 'gdrive');
assert.notEqual(compareHistoryKey(newEntry), compareHistoryKey({ ...newEntry, right_path: '/Other' }));

// Badge counts: identical items only as numbers; blocked = the four non-actionable kinds
const bc = compareBadgeCounts({
    counts: { left_only: 3, right_only: 2, modified: 4, conflict: 1, name_conflict: 1, unknown: 2, uncomparable: 1, duplicate: 1 },
    same_files: 10, same_dirs: 2, unreadable_dirs: 3
});
assert.deepEqual(bc, { total: 27, same_files: 10, same_dirs: 2, left_only: 3, right_only: 2, modified: 4, conflict: 1, blocked: 5, unreadable: 3 });
assert.deepEqual(compareBadgeCounts(null), { total: 0, same_files: 0, same_dirs: 0, left_only: 0, right_only: 0, modified: 0, conflict: 0, blocked: 0, unreadable: 0 });

// Source kinds → class (content verify, dedup button)
const profiles = [
    { id: 'p_ftp', protocol: 'ftp' }, { id: 'p_sftp', protocol: 'SFTP' }, { id: 'p_old' },
    { id: 'p_nc', protocol: 'ncshare' }, { id: 'p_mag', protocol: '', magnet_uri: 'ncshare://abc' },
    { id: 'p_link', protocol: 'gdrive_link' }
];
assert.equal(sourceKindClass('local', profiles), 'local');
assert.equal(sourceKindClass('gdrive', profiles), 'gdrive');
assert.equal(sourceKindClass('gdrive:acc1', profiles), 'gdrive');
assert.equal(sourceKindClass('gdrive_link:p_link', profiles), 'gdrive_link');
assert.equal(sourceKindClass('p_link', profiles), 'gdrive_link');
assert.equal(sourceKindClass('p_ftp', profiles), 'ftp');
assert.equal(sourceKindClass('p_old', profiles), 'ftp');
assert.equal(sourceKindClass('p_sftp', profiles), 'sftp');
assert.equal(sourceKindClass('p_nc', profiles), 'ncshare');
assert.equal(sourceKindClass('p_mag', profiles), 'ncshare');
assert.equal(sourceKindClass('nope', profiles), 'unknown');
assert.equal(sourceKindClass('', profiles), 'unknown');
assert.equal(contentVerifyAllowed('local', 'gdrive'), true);
assert.equal(contentVerifyAllowed('local', 'gdrive_link'), true);
for (const k of ['ftp', 'sftp', 'ncshare', 'unknown']) {
    assert.equal(contentVerifyAllowed('local', k), false, k);
    assert.equal(contentVerifyAllowed(k, 'local'), false, k);
}
assert.equal(driveDedupSide('local', 'gdrive'), 'right');
assert.equal(driveDedupSide('gdrive', 'sftp'), 'left');
assert.equal(driveDedupSide('gdrive', 'gdrive'), null);
assert.equal(driveDedupSide('local', 'local'), null);
assert.equal(driveDedupSide('local', 'gdrive_link'), null);

// Row status texts
assert.equal(diffStatusLabel('left_only'), 'Yalnızca solda');
assert.equal(diffStatusLabel('right_only'), 'Yalnızca sağda');
assert.equal(diffStatusLabel('name_conflict'), 'Ad çakışması (elle çözülmeli)');
assert.equal(diffStatusLabel('weird'), 'weird');
assert.equal(diffStatusLabel('modified', (k, fb) => 'T:' + k), 'T:diff_st_modified');

// Queue drawer: SKIPPED items are never retried by a job-wide retry.
assert.deepEqual(failedListRetryState([]), { failed: 0, skipped: 0, showRetry: false });
assert.deepEqual(failedListRetryState([{ status: 'SKIPPED' }, { status: 'skipped' }]), { failed: 0, skipped: 2, showRetry: false });
assert.deepEqual(failedListRetryState([{ status: 'FAILED' }, { status: 'SKIPPED' }]), { failed: 1, skipped: 1, showRetry: true });
assert.deepEqual(failedListRetryState([{ status: 'FAILED' }, {}]), { failed: 2, skipped: 0, showRetry: true }); // unknown status counts as failed
assert.deepEqual(failedListRetryState(null), { failed: 0, skipped: 0, showRetry: false });

console.log('✅ diffList regression passed.');
