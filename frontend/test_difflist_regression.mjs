// Pure-helper tests for the shared diff list module (no DOM, no Wails).
import assert from 'node:assert/strict';
import { defaultCategories, buildSummaryText, statusClass } from './src/modules/diffListCore.js';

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

console.log('✅ diffList regression passed.');
