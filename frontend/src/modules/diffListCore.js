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

// ---------------------------------------------------------------------------
// Panel ↔ DiffSet root mapping (mirrors Go relPathFor in diff_scan.go)

function isWindowsStylePath(p) {
    const s = String(p || '');
    if (s.startsWith('\\\\')) return true;
    return s.length >= 2 && s[1] === ':' && /[A-Za-z]/.test(s[0]);
}

// path.Clean for '/'-separated paths.
function cleanSlashPath(p) {
    const abs = p.startsWith('/');
    const out = [];
    for (const seg of p.split('/')) {
        if (seg === '' || seg === '.') continue;
        if (seg === '..') {
            if (out.length > 0 && out[out.length - 1] !== '..') out.pop();
            else if (!abs) out.push('..');
            continue;
        }
        out.push(seg);
    }
    const body = out.join('/');
    if (abs) return '/' + body;
    return body || '.';
}

function diffRootOf(diff, side) {
    if (!diff || (side !== 'left' && side !== 'right')) return null;
    return diff[side] || null;
}

// Path of fullPath relative to the DiffSet root of `side`: '' for the root
// itself, 'a/b' ('/'-separated, NFC) below it, null when outside the root.
// Local Windows-style paths compare case-insensitively.
export function relPathInRoot(diff, side, fullPath) {
    const root = diffRootOf(diff, side);
    if (!root || fullPath === undefined || fullPath === null || String(fullPath) === '') return null;
    let rootPath = String(root.root_path || '');
    let full = String(fullPath);
    const kind = String(root.source_kind || '').trim().toLowerCase();
    const windows = kind === 'local' && (isWindowsStylePath(rootPath) || isWindowsStylePath(full));
    if (windows) {
        rootPath = rootPath.replace(/\\/g, '/');
        full = full.replace(/\\/g, '/');
    }
    if (rootPath === '') rootPath = '/';
    rootPath = cleanSlashPath(rootPath);
    full = cleanSlashPath(full);
    const eq = (a, b) => (windows ? a.toLowerCase() === b.toLowerCase() : a === b);
    if (eq(rootPath, full)) return '';
    const prefix = rootPath.endsWith('/') ? rootPath : rootPath + '/';
    if (full.length <= prefix.length) return null;
    if (!eq(full.slice(0, prefix.length), prefix)) return null;
    const rel = full.slice(prefix.length).replace(/^\/+|\/+$/g, '');
    if (rel === '' || rel === '..' || rel.startsWith('../')) return null;
    return rel.normalize('NFC');
}

function defaultKindEquals(a, b) {
    return String(a || '').trim().toLowerCase() === String(b || '').trim().toLowerCase();
}

// Which DiffSet side ('left' | 'right') the panel ({source, currentPath}) is
// under, by source kind and path (not by panel id); null when neither.
// When both roots contain the path (nested roots, or kind strings the backend
// did not see as equal), the most specific (longest) root wins; on a tie
// opts.preferredSide (the panel's own id) wins, else 'left'.
// opts.kindEquals(panelKind, rootKind) overrides the kind comparison.
export function panelSideForDiff(diff, panel, opts = {}) {
    if (!diff || !panel) return null;
    const o = opts || {};
    const kindEquals = typeof o.kindEquals === 'function' ? o.kindEquals : defaultKindEquals;
    let best = null;
    let bestLen = -1;
    for (const side of ['left', 'right']) {
        const root = diffRootOf(diff, side);
        if (!root || !kindEquals(String(panel.source || ''), String(root.source_kind || ''))) continue;
        if (relPathInRoot(diff, side, panel.currentPath) === null) continue;
        const len = rootSpecificity(root);
        if (len > bestLen || (len === bestLen && side === o.preferredSide)) {
            best = side;
            bestLen = len;
        }
    }
    return best;
}

// Length of the cleaned root path (a nested root is always longer).
function rootSpecificity(root) {
    let p = String(root.root_path || '').replace(/\\/g, '/');
    if (p === '') p = '/';
    return cleanSlashPath(p).length;
}

const SKIP_REASONS = {
    changed_since_compare: ['diff_skip_changed', 'karşılaştırmadan sonra değişmiş'],
    not_found: ['diff_skip_not_found', 'bulunamadı'],
    too_large_to_verify: ['diff_skip_too_large', 'doğrulanamayacak kadar büyük']
};

// Short text of a queue item's SKIPPED reason code (tfn = t/tf-style).
export function skipReasonText(code, tfn = fallbackTf) {
    const c = String(code || '').trim();
    const def = SKIP_REASONS[c];
    return def ? tfn(def[0], def[1]) : c;
}
