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
        case 'move':
        // sync: the backend allows only these two (each side → the other).
        case 'sync': return ['only_here', 'modified_newer_here'];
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

// Two-way sync: only the two categories the backend accepts, worded for
// both directions.
export const DIFF_SYNC_CATEGORY_DEFS = [
    ['only_here', 'diff_cat_sync_only_one_side', 'Yalnızca bir tarafta olanlar'],
    ['modified_newer_here', 'diff_cat_sync_newer_wins', 'Değişmiş — yeni olan taraf kazanır']
];

// Category checkboxes of the confirm dialog for an operation.
export function categoryDefsFor(op) {
    return op === 'sync' ? DIFF_SYNC_CATEGORY_DEFS : DIFF_CATEGORY_DEFS;
}

// Count shown next to a category (null = not known from the summary).
// For sync, "only here" means only on either side. Newer-side counts come
// from the summary's modified_newer_left/right (absent → null).
export function categoryCountFor(op, side, key, counts, summary) {
    const c = counts || {};
    if (key === 'only_here') {
        if (op === 'sync') return (c.left_only || 0) + (c.right_only || 0);
        return c[side === 'right' ? 'right_only' : 'left_only'] || 0;
    }
    if (key === 'modified_newer_here' || key === 'modified_newer_there') {
        const s = summary || {};
        if (s.modified_newer_left === undefined || s.modified_newer_right === undefined) return null;
        const left = Number(s.modified_newer_left) || 0;
        const right = Number(s.modified_newer_right) || 0;
        if (op === 'sync') return key === 'modified_newer_here' ? left + right : null;
        const here = side === 'right' ? right : left;
        const there = side === 'right' ? left : right;
        return key === 'modified_newer_here' ? here : there;
    }
    if (op === 'sync') return null;
    if (key === 'modified') return c.modified || 0;
    if (key === 'conflict') return c.conflict || 0;
    return null;
}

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
    too_large_to_verify: ['diff_skip_too_large', 'doğrulanamayacak kadar büyük'],
    same_file: ['diff_skip_same_file', 'kaynak ve hedef aynı dosya'],
    same_path: ['diff_skip_same_path', 'aynı yolda birden fazla Drive dosyası']
};

// Short text of a queue item's SKIPPED reason code (tfn = t/tf-style).
export function skipReasonText(code, tfn = fallbackTf) {
    const c = String(code || '').trim();
    const def = SKIP_REASONS[c];
    return def ? tfn(def[0], def[1]) : c;
}

// Queue drawer "failed" list: counts of FAILED and SKIPPED rows and whether
// the job-wide retry is offered. A job-wide retry re-runs FAILED items only;
// SKIPPED items (changed since the compare, moved onto themselves) are never
// retried; for the changed ones the user compares again (F9). A list of SKIPPED rows only offers no retry.
export function failedListRetryState(items) {
    let failed = 0;
    let skipped = 0;
    for (const it of Array.isArray(items) ? items : []) {
        if (String((it && it.status) || '').toUpperCase() === 'SKIPPED') skipped++;
        else failed++;
    }
    return { failed, skipped, showRetry: failed > 0 };
}

// ---------------------------------------------------------------------------
// Compare tab helpers (Task 12)

// Root names the old compare tab wrote in front of Drive display paths: the
// tree root's name from GetFolderDetails('root') ("Google Drive Kök",
// pkg/gdrive/client.go), the default text of the Drive input and the tree's
// translated root label (passed by the caller as opts.rootLabels).
const LEGACY_DRIVE_ROOT_LABELS = ['Google Drive Kök', 'Google Drive Kök (root)', 'root'];
// The "shared with me" tree node's name and its NC virtual path segment
// (gdrive.SharedWithMeVirtualItem / ncommander.SharedWithMeVirtualPath).
const LEGACY_SHARED_WITH_ME_NAMES = ['Benimle Paylaşılanlar'];
const NC_SHARED_WITH_ME_SEGMENT = '__shared_with_me__';

// Old Drive display path ("Google Drive Kök / A / B") → NC Drive virtual path
// ("/A/B"); "Google Drive Kök / Benimle Paylaşılanlar / X" →
// "/__shared_with_me__/X". Paths that do not start with a known root label
// are kept as they are: entries made from a tree rooted at a non-root
// configuredRootID start with that folder's name and cannot be mapped to a
// path below My Drive (the user re-picks the folder).
function legacyDrivePathToVirtual(display, driveID, rootLabels, sharedLabels) {
    const id = String(driveID || '').trim();
    const d = String(display || '').trim();
    const clean = (arr) => arr.map((l) => String(l || '').trim()).filter(Boolean);
    const labels = clean(LEGACY_DRIVE_ROOT_LABELS.concat(Array.isArray(rootLabels) ? rootLabels : []));
    const shared = clean(LEGACY_SHARED_WITH_ME_NAMES.concat(Array.isArray(sharedLabels) ? sharedLabels : []));
    if (id === 'root' || d === '' || labels.includes(d)) return '/';
    // Longest label first ("Google Drive Kök (root)" before "Google Drive Kök").
    for (const l of labels.slice().sort((a, b) => b.length - a.length)) {
        const prefix = l + ' / ';
        if (d.startsWith(prefix)) {
            const segs = d.slice(prefix.length).split(' / ').map((s) => s.trim()).filter(Boolean);
            if (segs.length > 0 && shared.includes(segs[0])) segs[0] = NC_SHARED_WITH_ME_SEGMENT;
            return '/' + segs.join('/');
        }
    }
    return d;
}

function isNonEmptyString(v) {
    return typeof v === 'string' && v.trim() !== '';
}

const PAIR_LABEL_PREFIX = 'pair:';

function validNewPair(e) {
    return isNonEmptyString(e.left_kind) && isNonEmptyString(e.right_kind) &&
        typeof e.left_path === 'string' && typeof e.right_path === 'string';
}

function copyMeta(from, to) {
    for (const k of ['id', 'timestamp', 'createdAt']) {
        if (from[k] !== undefined) to[k] = from[k];
    }
    return to;
}

// History / favourite entry → new pair format
// {left_kind, left_path, right_kind, right_path[, right_drive_id]} plus its
// id / timestamp / createdAt. New-format entries pass through unchanged; a
// favourite that went through favorites.json (old fixed struct, the pair is
// kept in its label, see encodeCompareFavorite) is decoded; the old
// Local↔Drive format ({localPath, drivePath, driveID}) is converted;
// anything else → null. opts.rootLabels / opts.sharedLabels: extra
// (translated) Drive root and "shared with me" names.
export function migrateCompareHistoryEntry(entry, opts = {}) {
    if (!entry || typeof entry !== 'object' || Array.isArray(entry)) return null;
    if ('left_kind' in entry || 'right_kind' in entry) {
        return validNewPair(entry) ? entry : null;
    }
    if (typeof entry.label === 'string' && entry.label.startsWith(PAIR_LABEL_PREFIX)) {
        try {
            const p = JSON.parse(entry.label.slice(PAIR_LABEL_PREFIX.length));
            if (p && typeof p === 'object' && validNewPair(p)) {
                const out = {
                    left_kind: p.left_kind, left_path: p.left_path,
                    right_kind: p.right_kind, right_path: p.right_path
                };
                if (isNonEmptyString(p.left_drive_id)) out.left_drive_id = p.left_drive_id;
                if (isNonEmptyString(p.right_drive_id)) out.right_drive_id = p.right_drive_id;
                return copyMeta(entry, out);
            }
        } catch (_) { /* fall through to the legacy format */ }
    }
    if (!isNonEmptyString(entry.localPath)) return null;
    const driveID = entry.driveID || entry.driveFolderId || '';
    const drivePath = entry.drivePath || entry.driveFolderName || '';
    const out = {
        left_kind: 'local',
        left_path: entry.localPath,
        right_kind: 'gdrive',
        right_path: legacyDrivePathToVirtual(drivePath, driveID, (opts || {}).rootLabels, (opts || {}).sharedLabels)
    };
    if (isNonEmptyString(driveID)) out.right_drive_id = driveID;
    return copyMeta(entry, out);
}

// A favourite in the new pair format plus the old fields (localPath /
// drivePath / driveID) kept for older readers. favorites.json (Go struct
// config.CompareFavoritePair) has first-class left_kind/left_path/right_kind/
// right_path/left_drive_id/right_drive_id fields, so the pair no longer rides
// in `label`; decoding the old `label: "pair:{json}"` form stays in
// migrateCompareHistoryEntry as a read fallback.
const PAIR_FIELDS = ['left_kind', 'left_path', 'right_kind', 'right_path', 'left_drive_id', 'right_drive_id'];

export function encodeCompareFavorite(pair) {
    const p = pair || {};
    const out = {
        left_kind: p.left_kind, left_path: p.left_path,
        right_kind: p.right_kind, right_path: p.right_path
    };
    if (isNonEmptyString(p.left_drive_id)) out.left_drive_id = p.left_drive_id;
    if (isNonEmptyString(p.right_drive_id)) out.right_drive_id = p.right_drive_id;
    copyMeta(p, out);
    out.localPath = String(p.left_path || '');
    out.drivePath = String(p.right_path || '');
    if (out.right_drive_id) out.driveID = out.right_drive_id;
    if (typeof p.label === 'string' && p.label !== '' && !p.label.startsWith(PAIR_LABEL_PREFIX)) out.label = p.label;
    return out;
}

// A localStorage favourite → the object written to favorites.json
// (config.CompareFavoritePair, JSON names as in the Go struct).
export function compareFavoriteToDisk(item) {
    const it = item || {};
    const out = {
        id: it.id,
        localPath: it.localPath || it.left_path || '',
        driveFolderId: it.driveID || it.driveFolderId || it.right_drive_id || 'root',
        driveFolderName: it.drivePath || it.driveFolderName || it.right_path || '',
        driveID: it.driveID || it.driveFolderId || it.right_drive_id || 'root',
        drivePath: it.drivePath || it.driveFolderName || it.right_path || '',
        label: (typeof it.label === 'string' && !it.label.startsWith(PAIR_LABEL_PREFIX)) ? it.label : '',
        createdAt: it.createdAt || 0
    };
    for (const k of PAIR_FIELDS) {
        if (isNonEmptyString(it[k]) || (typeof it[k] === 'string' && (k === 'left_path' || k === 'right_path'))) out[k] = it[k];
    }
    return out;
}

// Identity of a pair (for de-duplicating history / favourites).
export function compareHistoryKey(e) {
    const x = e || {};
    return [x.left_kind, x.left_path, x.right_kind, x.right_path].map((v) => String(v || '')).join('\u0000');
}

const ACTIONABLE_STATUSES = ['left_only', 'right_only', 'modified', 'conflict'];

// Badge numbers of a DiffSummary. Identical items are counts only (they are
// not list rows); blocked = every non-actionable status.
export function compareBadgeCounts(summary) {
    const s = summary || {};
    const counts = s.counts || {};
    const out = {
        total: 0,
        same_files: Number(s.same_files) || 0,
        same_dirs: Number(s.same_dirs) || 0,
        left_only: 0, right_only: 0, modified: 0, conflict: 0, blocked: 0,
        unreadable: Number(s.unreadable_dirs) || 0
    };
    for (const [st, n] of Object.entries(counts)) {
        const v = Number(n) || 0;
        if (ACTIONABLE_STATUSES.includes(st)) out[st] += v;
        else out.blocked += v;
    }
    out.total = out.left_only + out.right_only + out.modified + out.conflict + out.blocked +
        out.same_files + out.same_dirs;
    return out;
}

// NC source key → 'local' | 'gdrive' | 'gdrive_link' | 'dropbox' | 'ftp' | 'sftp' |
// 'ncshare' | 'unknown' (profiles = ncState.remoteProfiles).
export function sourceKindClass(kind, profiles) {
    const k = String(kind || '').trim();
    const lower = k.toLowerCase();
    if (!k) return 'unknown';
    if (lower === 'local') return 'local';
    if (lower === 'gdrive' || lower.startsWith('gdrive:')) return 'gdrive';
    if (lower === 'dropbox' || lower.startsWith('dropbox:')) return 'dropbox';
    if (lower.startsWith('gdrive_link:')) return 'gdrive_link';
    const list = Array.isArray(profiles) ? profiles : [];
    const p = list.find((x) => x && (x.id === k || String(x.id || '').toLowerCase() === lower));
    if (!p) return 'unknown';
    const proto = String(p.protocol || '').trim().toLowerCase();
    if (proto === 'gdrive_link') return 'gdrive_link';
    if (proto === 'ncshare' || String(p.magnet_uri || '').trim().toLowerCase().startsWith('ncshare://')) return 'ncshare';
    if (proto === 'sftp') return 'sftp';
    return 'ftp';
}

// Content verification (MD5) is only offered when both sides can give it.
export function contentVerifyAllowed(leftClass, rightClass) {
    const ok = (c) => c === 'local' || c === 'gdrive' || c === 'gdrive_link';
    return ok(leftClass) && ok(rightClass);
}

// The Drive duplicate-folder cleanup works on exactly one Drive account side.
export function driveDedupSide(leftClass, rightClass) {
    const l = leftClass === 'gdrive';
    const r = rightClass === 'gdrive';
    if (l === r) return null;
    return l ? 'left' : 'right';
}

// Same keys and Turkish texts as the NC row titles (tabNCommander.js).
const STATUS_LABELS = {
    left_only: ['diff_st_left_only', 'Yalnızca solda'],
    right_only: ['diff_st_right_only', 'Yalnızca sağda'],
    modified: ['diff_st_modified', 'Değişmiş'],
    conflict: ['diff_st_conflict', 'Çakışma'],
    contains: ['diff_st_contains', 'İçinde fark var'],
    name_conflict: ['diff_st_name_conflict', 'Ad çakışması (elle çözülmeli)'],
    unknown: ['diff_st_unknown', 'Bilinmiyor (okunamadı)'],
    uncomparable: ['diff_st_uncomparable', 'Karşılaştırılamaz'],
    duplicate: ['diff_st_duplicate', 'Mükerrer ad']
};

// Short status text of a diff item (tfn = t/tf-style translator).
export function diffStatusLabel(status, tfn = fallbackTf) {
    const def = STATUS_LABELS[String(status || '')];
    return def ? tfn(def[0], def[1]) : String(status || '');
}
