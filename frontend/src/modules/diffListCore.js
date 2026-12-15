// Pure, DOM-free and Wails-free helpers of the shared diff list module.
// diffList.js re-exports everything here; the node regression test imports
// this file only.

// Default translator: Turkish fallback with {placeholder} substitution.
// diffList.js passes the real i18n tf() instead.
export function fallbackTf(key, fallback, vars = {}) {
    return String(fallback).replace(/\{(\w+)\}/g, (m, name) => (
        Object.prototype.hasOwnProperty.call(vars, name) ? String(vars[name]) : m
    ));
}

// Categories pre-checked in the confirm dialog for each operation.
export function defaultCategories(op) {
    switch (op) {
        case 'delete': return ['only_here'];
        case 'copy':
        case 'move': return ['only_here', 'modified_newer_here'];
        default: return [];
    }
}

const SUMMARY_TEXTS = {
    delete: ['diff_confirm_main_delete', 'Sadece farklı olan {files} dosya ve {dirs} klasör silinecek.'],
    move: ['diff_confirm_main_move', 'Sadece farklı olan {files} dosya ve {dirs} klasör taşınacak.'],
    copy: ['diff_confirm_main_copy', 'Sadece farklı olan {files} dosya ve {dirs} klasör kopyalanacak.'],
    sync: ['diff_confirm_main_sync', 'Sadece farklı olan {files} dosya ve {dirs} klasör eşitlenecek.']
};

// Summary sentence of the confirm dialog (pure; tfn = tf-style translator).
export function buildSummaryText(preview, op, tfn = fallbackTf) {
    const p = preview || {};
    const [key, fb] = SUMMARY_TEXTS[op] || SUMMARY_TEXTS.sync;
    const vars = { files: p.files || 0, dirs: p.dirs || 0 };
    let text = tfn(key, fb, vars);
    const same = p.same_files_untouched || 0;
    if (same > 0) {
        text += ' ' + tfn('diff_confirm_untouched',
            'Her iki tarafta aynı olan {n} dosyaya dokunulmayacak.', { n: same });
    }
    return text;
}

export function statusClass(status) {
    switch (status) {
        case 'left_only':
        case 'right_only': return 'nc-diff-only';
        case 'modified': return 'nc-diff-modified';
        case 'conflict': return 'nc-diff-conflict';
        case 'contains': return 'nc-diff-contains';
        default: return 'nc-diff-blocked';
    }
}

// Category checkbox definitions (key, Turkish label, count source).
export const DIFF_CATEGORY_DEFS = [
    ['only_here', 'diff_cat_only_here', 'Sadece burada olanlar'],
    ['modified_newer_here', 'diff_cat_modified_newer_here', 'Değişmiş, burada daha yeni'],
    ['modified_newer_there', 'diff_cat_modified_newer_there', 'Değişmiş, karşıda daha yeni'],
    ['modified', 'diff_cat_modified', 'Değişmiş (tarih fark etmeksizin)'],
    ['conflict', 'diff_cat_conflict', 'Çakışma (iki tarafta da değişmiş)']
];

// Last-writer-wins guard: a response is current only if its sequence number
// is still the latest issued.
export function makeSeq() {
    let n = 0;
    return { next: () => ++n, isCurrent: (v) => v === n };
}
