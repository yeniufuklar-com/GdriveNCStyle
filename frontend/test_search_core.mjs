import assert from 'node:assert/strict';
import {
    fallbackTf,
    setSearchTranslator,
    formatSearchBytes,
    selectionReduce,
    formatSearchProgress,
    hashStateBadge,
    confirmSummaryText,
    needsHashConfirm,
    hashCostText,
    colFilterHint,
    jobScopeFromPreview,
    resultsRootOf,
    searchColumnLayout,
} from './src/modules/searchCore.js';

let passed = 0;
let total = 0;

function test(name, fn) {
    total += 1;
    try {
        fn();
        passed += 1;
    } catch (err) {
        console.error(`FAIL: ${name}`);
        console.error(err);
    }
}

// 1. formatSearchBytes
const bytesCases = [
    [0, '0 B'],
    [512, '512 B'],
    [1023, '1023 B'],
    [1536, '1.5 KB'],
    [15 * 1024, '15 KB'],
    [2 * 1024 * 1024, '2.0 MB'],
    [3.25 * 1024 * 1024 * 1024, '3.3 GB'],
    [2 * 1024 * 1024 * 1024 * 1024, '2.0 TB'],
    [-1, '0 B'],
    [Number.NaN, '0 B'],
    [undefined, '0 B'],
    [null, '0 B'],
];
for (const [input, expected] of bytesCases) {
    test(`formatSearchBytes(${String(input)})`, () => {
        assert.equal(formatSearchBytes(input), expected);
    });
}

// 2. selectionReduce
test('selectionReduce: click sets single id and anchor', () => {
    const initial = { ids: new Set([1, 2]), anchor: 2 };
    const next = selectionReduce(initial, { type: 'click', id: 5 });
    assert.deepEqual([...next.ids], [5]);
    assert.equal(next.anchor, 5);
    assert.deepEqual([...initial.ids], [1, 2]);
});

test('selectionReduce: ctrlClick toggles id and updates anchor without mutating input', () => {
    const initial = { ids: new Set([1, 2]), anchor: 1 };
    const added = selectionReduce(initial, { type: 'ctrlClick', id: 3 });
    assert.deepEqual([...added.ids].sort(), [1, 2, 3]);
    assert.equal(added.anchor, 3);
    assert.deepEqual([...initial.ids], [1, 2]);

    const removed = selectionReduce(added, { type: 'ctrlClick', id: 2 });
    assert.deepEqual([...removed.ids].sort(), [1, 3]);
    assert.equal(removed.anchor, 2);
});

test('selectionReduce: shiftClick unions rangeIds and preserves anchor', () => {
    const initial = { ids: new Set([1]), anchor: 2 };
    const next = selectionReduce(initial, { type: 'shiftClick', id: 5, rangeIds: [2, 3, 4, 5] });
    assert.deepEqual([...next.ids].sort(), [1, 2, 3, 4, 5]);
    assert.equal(next.anchor, 2);
    assert.deepEqual([...initial.ids], [1]);
});

test('selectionReduce: shiftClick with null anchor sets anchor to id', () => {
    const initial = { ids: new Set(), anchor: null };
    const next = selectionReduce(initial, { type: 'shiftClick', id: 4, rangeIds: [4] });
    assert.deepEqual([...next.ids], [4]);
    assert.equal(next.anchor, 4);
});

test('selectionReduce: toggle updates ids without changing anchor', () => {
    const initial = { ids: new Set([1, 2]), anchor: 1 };
    const next = selectionReduce(initial, { type: 'toggle', id: 2 });
    assert.deepEqual([...next.ids], [1]);
    assert.equal(next.anchor, 1);
    assert.deepEqual([...initial.ids], [1, 2]);
});

test('selectionReduce: setAll replaces ids and preserves anchor', () => {
    const initial = { ids: new Set([1]), anchor: 1 };
    const next = selectionReduce(initial, { type: 'setAll', ids: [10, 20] });
    assert.deepEqual([...next.ids], [10, 20]);
    assert.equal(next.anchor, 1);
});

test('selectionReduce: clear empties ids and resets anchor', () => {
    const initial = { ids: new Set([1, 2]), anchor: 2 };
    const next = selectionReduce(initial, { type: 'clear' });
    assert.equal(next.ids.size, 0);
    assert.equal(next.anchor, null);
});

test('selectionReduce: removeMissing drops missing ids and drops missing anchor', () => {
    const initial = { ids: new Set([1, 2, 3]), anchor: 2 };
    const next = selectionReduce(initial, { type: 'removeMissing', existingIds: new Set([1, 3]) });
    assert.deepEqual([...next.ids].sort(), [1, 3]);
    assert.equal(next.anchor, null);

    const keptAnchor = selectionReduce(initial, { type: 'removeMissing', existingIds: [2, 3] });
    assert.deepEqual([...keptAnchor.ids].sort(), [2, 3]);
    assert.equal(keptAnchor.anchor, 2);
});

test('selectionReduce: unknown action returns exact same state reference', () => {
    const initial = { ids: new Set([1]), anchor: 1 };
    const next = selectionReduce(initial, { type: 'unknown' });
    assert.equal(next, initial);
});

// 3. formatSearchProgress
const progressCases = [
    [null, ''],
    [
        { state: 'running', dirs: 3, files: 10, matched: 2, failed_dirs: [] },
        '3 klasör, 10 dosya tarandı · 2 eşleşme',
    ],
    [
        { state: 'done', dirs: 5, files: 20, matched: 4, failed_dirs: ['a', 'b'] },
        '4 sonuç (5 klasör, 20 dosya tarandı) · 2 klasör okunamadı',
    ],
    [
        { state: 'cancelled', dirs: 1, files: 2, matched: 1, failed: 1 },
        'Durduruldu · 1 sonuç · 1 klasör okunamadı',
    ],
    [
        { state: 'limit', dirs: 1, files: 100, matched: 500, failed_dirs: [] },
        'Sonuç sınırına ulaşıldı · 500 sonuç',
    ],
    [
        { state: 'error', dirs: 0, files: 0, matched: 0, failed_dirs: [] },
        'Hata · 0 sonuç',
    ],
];
for (const [view, expected] of progressCases) {
    test(`formatSearchProgress(${view?.state ?? 'null'})`, () => {
        assert.equal(formatSearchProgress(view), expected);
    });
}

// 4. hashStateBadge
const badgeCases = [
    [{ hash_state: 'same', group_id: 3 }, { text: '🟰 3', cls: 'search-hash-same', title: 'Aynı içerik (grup 3)' }],
    [{ hash_state: 'different' }, { text: '≠', cls: 'search-hash-diff', title: 'Aynı ad ve boyutta eşi yok ya da içerik farklı' }],
    [{ hash_state: 'unhashable' }, { text: '—', cls: 'search-hash-na', title: 'Karşılaştırılamaz (klasör ya da Google dokümanı)' }],
    [{ hash_state: 'error' }, { text: '⚠', cls: 'search-hash-error', title: 'Okunamadı ya da aramadan beri değişti' }],
    [{ hash_state: 'none' }, { text: '', cls: '', title: '' }],
    [null, { text: '', cls: '', title: '' }],
];
for (const [item, expected] of badgeCases) {
    test(`hashStateBadge(${item?.hash_state ?? 'null'})`, () => {
        assert.deepEqual(hashStateBadge(item), expected);
    });
}

// 5. confirmSummaryText
const confirmCases = [
    [
        'copy keep_tree with dirs=2',
        { files: 3, dirs: 2, bytes: 1536, renamed: 0, skipped_self: 0, excluded_ambiguous: 0, excluded_done: 0, running_search: false },
        'copy',
        'keep_tree',
        [
            '3 dosya (1.5 KB) kopyalanacak.',
            'Seçili 2 klasör tüm içeriğiyle kopyalanacak.',
            'Klasör yapısı korunacak.',
        ].join('\n'),
    ],
    [
        'move flatten with warnings',
        { files: 1, dirs: 0, bytes: 15 * 1024, renamed: 2, skipped_self: 1, excluded_ambiguous: 3, excluded_done: 4, running_search: true },
        'move',
        'flatten',
        [
            '1 dosya (15 KB) taşınacak.',
            'Dosyalar tek klasöre toplanacak.',
            '2 dosya ad çakışması nedeniyle yeniden adlandırılacak (ör. "a (2).jpg").',
            '1 öğe zaten hedefte olduğu için atlanacak.',
            '3 öğe aynı klasörde aynı adla birden fazla olduğu için işlenmeyecek.',
            '4 öğe zaten işlendi ya da kuyrukta.',
            'Arama sürüyor: yalnızca şu ana kadar bulunanlar işlenecek.',
        ].join('\n'),
    ],
    [
        'delete trash with dirs=1',
        { files: 2, dirs: 1, bytes: 512, permanent_delete: false },
        'delete',
        'keep_tree',
        [
            '2 dosya (512 B) çöp kutusuna taşınacak.',
            'Seçili 1 klasör tüm içeriğiyle silinecek.',
        ].join('\n'),
    ],
    [
        'delete permanent',
        { files: 4, dirs: 0, bytes: 0, permanent_delete: true },
        'delete',
        'flatten',
        '4 dosya (0 B) KALICI olarak silinecek.',
    ],
];
for (const [label, preview, op, layout, expected] of confirmCases) {
    test(`confirmSummaryText: ${label}`, () => {
        assert.equal(confirmSummaryText(preview, op, layout), expected);
    });
}

// 6. needsHashConfirm
const hashConfirmCases = [
    [{ download_bytes: 0 }, false],
    [{ download_bytes: 5 }, true],
    [null, false],
    [{}, false],
];
for (const [input, expected] of hashConfirmCases) {
    test(`needsHashConfirm(${JSON.stringify(input)})`, () => {
        assert.equal(needsHashConfirm(input), expected);
    });
}

// 7. hashCostText
const hashCostCases = [
    [
        { candidates: 4, download_bytes: 1024, local_bytes: 0, download_by_kind: {} },
        '4 dosya karşılaştırılacak; 1.0 KB indirilecek.',
    ],
    [
        { candidates: 6, download_bytes: 2 * 1024 * 1024, local_bytes: 1536, download_by_kind: { sftp: 2 * 1024 * 1024, ftp: 1024 } },
        '6 dosya karşılaştırılacak; 2.0 MB indirilecek. Yerelde 1.5 KB okunacak. (ftp: 1.0 KB, sftp: 2.0 MB)',
    ],
];
for (const [input, expected] of hashCostCases) {
    test(`hashCostText(${input.candidates})`, () => {
        assert.equal(hashCostText(input), expected);
    });
}

// 8. colFilterHint
const hintCases = [
    ['name', 'Joker: * ? %, virgülle birden fazla, ! ile hariç'],
    ['path', 'Joker: * ? %, virgülle birden fazla, ! ile hariç'],
    ['ext', 'Joker: * ? %, virgülle birden fazla, ! ile hariç'],
    ['size', 'Örn: >10MB, <1GB, 1MB-5MB'],
    ['mtime', 'Örn: 2024, >2024-01-01, 2023-01..2023-06'],
    ['same', 'same, different, none, unhashable'],
    ['other', ''],
];
for (const [col, expected] of hintCases) {
    test(`colFilterHint(${col})`, () => {
        assert.equal(colFilterHint(col), expected);
    });
}

// 9. setSearchTranslator & fallbackTf
test('setSearchTranslator uses custom translator returning key and restores fallback', () => {
    try {
        setSearchTranslator((key) => key);
        assert.equal(colFilterHint('size'), 'search_hint_size');
        assert.equal(hashStateBadge({ hash_state: 'same', group_id: 3 }).title, 'search_hash_same_title');
        assert.equal(formatSearchProgress({ state: 'done', dirs: 1, files: 2, matched: 3 }), 'search_progress_done');
    } finally {
        setSearchTranslator(null);
    }
    assert.equal(colFilterHint('size'), 'Örn: >10MB, <1GB, 1MB-5MB');
    assert.equal(fallbackTf('k', 'Merhaba {ad}', { ad: 'Dünya' }), 'Merhaba Dünya');
});

// jobScopeFromPreview: the confirmed job runs on exactly the previewed IDs.
test('job scope is the previewed ids, never the view', () => {
    assert.deepEqual(jobScopeFromPreview({ ids: [3, 1, 2] }), { ids: [3, 1, 2], view: null });
});
test('empty or missing preview gives no scope (empty ids would mean the whole set)', () => {
    assert.equal(jobScopeFromPreview({ ids: [] }), null);
    assert.equal(jobScopeFromPreview({}), null);
    assert.equal(jobScopeFromPreview(null), null);
});

// resultsRootOf: where the listed results come from, when it is not the
// folder the window was opened on (another panel, another source).
test('results root shown when the window opened elsewhere', () => {
    const view = { root: { source_kind: 'local', root_path: '/home/u/Foto', display: '/home/u/Foto' } };
    assert.deepEqual(resultsRootOf(view, { sourceKind: 'gdrive', rootPath: '/' }),
        { kind: 'local', path: '/home/u/Foto', display: '/home/u/Foto', differs: true });
    assert.equal(resultsRootOf(view, { sourceKind: 'local', rootPath: '/home/u/Foto' }).differs, false);
});
test('no results root without a kept search', () => {
    assert.equal(resultsRootOf(null, { sourceKind: 'local', rootPath: '/' }), null);
    assert.equal(resultsRootOf({ root: null }, { sourceKind: 'local', rootPath: '/' }), null);
});

// Column widths the user dragged: saved widths become fixed px tracks, the
// rest keep their defaults; the table's min-width follows the tracks.
test('default column layout', () => {
    const l = searchColumnLayout({});
    assert.equal(l.template, 'minmax(150px, 1.4fr) minmax(220px, 2.4fr) 85px 135px 75px 95px 90px');
    assert.equal(l.minWidth, 850);
});
test('dragged widths become px tracks', () => {
    const l = searchColumnLayout({ path: 600, size: 120 });
    assert.equal(l.template, 'minmax(150px, 1.4fr) 600px 120px 135px 75px 95px 90px');
    assert.equal(l.minWidth, 150 + 600 + 120 + 135 + 75 + 95 + 90);
});
test('widths are clamped and junk ignored', () => {
    const l = searchColumnLayout({ name: 10, path: 99999, ext: 'x', bogus: 300 });
    assert.equal(l.template, '40px 2000px 85px 135px 75px 95px 90px');
});

if (passed !== total) {
    process.exitCode = 1;
}
console.log(`search core: ${passed}/${total} passed`);
