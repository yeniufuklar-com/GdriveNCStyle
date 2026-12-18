export function fallbackTf(key, fallback, vars = {}) {
    return String(fallback).replace(/\{(\w+)\}/g, (m, name) => (
        Object.prototype.hasOwnProperty.call(vars, name) ? String(vars[name]) : m
    ));
}

let tfn = fallbackTf;

export function setSearchTranslator(fn) {
    tfn = typeof fn === 'function' ? fn : fallbackTf;
}

function tf(key, fallback, vars = {}) {
    return tfn(key, fallback, vars);
}

export function formatSearchBytes(n) {
    if (n === null || n === undefined || typeof n === 'boolean') {
        return '0 B';
    }
    const num = Number(n);
    if (!Number.isFinite(num) || num < 0) {
        return '0 B';
    }
    if (num < 1024) {
        return `${Math.round(num)} B`;
    }
    const units = ['B', 'KB', 'MB', 'GB', 'TB'];
    let val = num;
    let idx = 0;
    while (val >= 1024 && idx < units.length - 1) {
        val /= 1024;
        idx += 1;
    }
    const formatted = val < 10 ? val.toFixed(1) : String(Math.round(val));
    return `${formatted} ${units[idx]}`;
}

export function selectionReduce(state, action) {
    if (!action || typeof action.type !== 'string') {
        return state;
    }
    const prevIds = state?.ids instanceof Set ? state.ids : new Set();
    const prevAnchor = state?.anchor ?? null;

    switch (action.type) {
        case 'click':
            return {
                ids: new Set([action.id]),
                anchor: action.id,
            };
        case 'ctrlClick': {
            const nextIds = new Set(prevIds);
            if (nextIds.has(action.id)) {
                nextIds.delete(action.id);
            } else {
                nextIds.add(action.id);
            }
            return {
                ids: nextIds,
                anchor: action.id,
            };
        }
        case 'shiftClick': {
            const nextIds = new Set(prevIds);
            if (Array.isArray(action.rangeIds)) {
                for (const rid of action.rangeIds) {
                    nextIds.add(rid);
                }
            }
            return {
                ids: nextIds,
                anchor: prevAnchor === null ? action.id : prevAnchor,
            };
        }
        case 'toggle': {
            const nextIds = new Set(prevIds);
            if (nextIds.has(action.id)) {
                nextIds.delete(action.id);
            } else {
                nextIds.add(action.id);
            }
            return {
                ids: nextIds,
                anchor: prevAnchor,
            };
        }
        case 'setAll':
            return {
                ids: new Set(action.ids || []),
                anchor: prevAnchor,
            };
        case 'clear':
            return {
                ids: new Set(),
                anchor: null,
            };
        case 'removeMissing': {
            const existing = action.existingIds instanceof Set
                ? action.existingIds
                : new Set(action.existingIds || []);
            const nextIds = new Set();
            for (const id of prevIds) {
                if (existing.has(id)) {
                    nextIds.add(id);
                }
            }
            const nextAnchor = prevAnchor !== null && existing.has(prevAnchor) ? prevAnchor : null;
            return {
                ids: nextIds,
                anchor: nextAnchor,
            };
        }
        default:
            return state;
    }
}

export function formatSearchProgress(view) {
    if (!view) {
        return '';
    }
    const dirs = view.dirs ?? 0;
    const files = view.files ?? 0;
    const matched = view.matched ?? 0;
    const failed = typeof view.failed === 'number'
        ? view.failed
        : (Array.isArray(view.failed_dirs) ? view.failed_dirs.length : 0);

    let base = '';
    switch (view.state) {
        case 'running':
            base = tf('search_progress_running', '{dirs} klasör, {files} dosya tarandı · {matched} eşleşme', {
                dirs,
                files,
                matched,
            });
            break;
        case 'done':
            base = tf('search_progress_done', '{matched} sonuç ({dirs} klasör, {files} dosya tarandı)', {
                matched,
                dirs,
                files,
            });
            break;
        case 'cancelled':
            base = tf('search_progress_cancelled', 'Durduruldu · {matched} sonuç', { matched });
            break;
        case 'limit':
            base = tf('search_progress_limit', 'Sonuç sınırına ulaşıldı · {matched} sonuç', { matched });
            break;
        case 'error':
            base = tf('search_progress_error', 'Hata · {matched} sonuç', { matched });
            break;
        default:
            return '';
    }

    if (failed > 0) {
        return `${base} · ${tf('search_progress_failed', '{failed} klasör okunamadı', { failed })}`;
    }
    return base;
}

export function hashStateBadge(item) {
    if (!item) {
        return { text: '', cls: '', title: '' };
    }
    switch (item.hash_state) {
        case 'same': {
            const group = item.group_id ?? 0;
            return {
                text: `🟰 ${group}`,
                cls: 'search-hash-same',
                title: tf('search_hash_same_title', 'Aynı içerik (grup {group})', { group }),
            };
        }
        case 'different':
            return {
                text: '≠',
                cls: 'search-hash-diff',
                title: tf('search_hash_diff_title', 'Aynı ad ve boyutta eşi yok ya da içerik farklı'),
            };
        case 'unhashable':
            return {
                text: '—',
                cls: 'search-hash-na',
                title: tf('search_hash_na_title', 'Karşılaştırılamaz (klasör ya da Google dokümanı)'),
            };
        case 'error':
            return {
                text: '⚠',
                cls: 'search-hash-error',
                title: tf('search_hash_error_title', 'Okunamadı ya da aramadan beri değişti'),
            };
        case 'none':
        default:
            return { text: '', cls: '', title: '' };
    }
}

export function confirmSummaryText(preview, op, layout) {
    if (!preview) {
        return '';
    }
    const files = preview.files ?? 0;
    const dirs = preview.dirs ?? 0;
    const size = formatSearchBytes(preview.bytes ?? 0);
    const lines = [];

    if (op === 'copy') {
        lines.push(tf('search_confirm_copy', '{files} dosya ({size}) kopyalanacak.', { files, size }));
    } else if (op === 'move') {
        lines.push(tf('search_confirm_move', '{files} dosya ({size}) taşınacak.', { files, size }));
    } else if (op === 'delete') {
        if (preview.permanent_delete) {
            lines.push(tf('search_confirm_delete_permanent', '{files} dosya ({size}) KALICI olarak silinecek.', { files, size }));
        } else {
            lines.push(tf('search_confirm_delete', '{files} dosya ({size}) çöp kutusuna taşınacak.', { files, size }));
        }
    }

    if (dirs > 0) {
        if (op === 'copy') {
            lines.push(tf('search_confirm_dirs_copy', 'Seçili {dirs} klasör tüm içeriğiyle kopyalanacak.', { dirs }));
        } else if (op === 'move') {
            lines.push(tf('search_confirm_dirs_move', 'Seçili {dirs} klasör tüm içeriğiyle taşınacak.', { dirs }));
        } else if (op === 'delete') {
            lines.push(tf('search_confirm_dirs_delete', 'Seçili {dirs} klasör tüm içeriğiyle silinecek.', { dirs }));
        }
    }

    if (op !== 'delete') {
        if (layout === 'keep_tree') {
            lines.push(tf('search_confirm_keep_tree', 'Klasör yapısı korunacak.'));
        } else if (layout === 'flatten') {
            lines.push(tf('search_confirm_flatten', 'Dosyalar tek klasöre toplanacak.'));
        }
    }

    if ((preview.renamed ?? 0) > 0) {
        lines.push(tf('search_confirm_renamed', '{n} dosya ad çakışması nedeniyle yeniden adlandırılacak (ör. "a (2).jpg").', {
            n: preview.renamed,
        }));
    }
    if ((preview.skipped_self ?? 0) > 0) {
        lines.push(tf('search_confirm_skipped_self', '{n} öğe zaten hedefte olduğu için atlanacak.', {
            n: preview.skipped_self,
        }));
    }
    if ((preview.excluded_ambiguous ?? 0) > 0) {
        lines.push(tf('search_confirm_ambiguous', '{n} öğe aynı klasörde aynı adla birden fazla olduğu için işlenmeyecek.', {
            n: preview.excluded_ambiguous,
        }));
    }
    if ((preview.excluded_done ?? 0) > 0) {
        lines.push(tf('search_confirm_excluded_done', '{n} öğe zaten işlendi ya da kuyrukta.', {
            n: preview.excluded_done,
        }));
    }
    if (preview.running_search) {
        lines.push(tf('search_confirm_running', 'Arama sürüyor: yalnızca şu ana kadar bulunanlar işlenecek.'));
    }

    return lines.join('\n');
}

export function needsHashConfirm(p) {
    return typeof p?.download_bytes === 'number' && p.download_bytes > 0;
}

export function hashCostText(p) {
    if (!p) {
        return '';
    }
    const candidates = p.candidates ?? 0;
    const downloadBytes = p.download_bytes ?? 0;
    let out = tf('search_hash_cost', '{candidates} dosya karşılaştırılacak; {size} indirilecek.', {
        candidates,
        size: formatSearchBytes(downloadBytes),
    });

    if ((p.local_bytes ?? 0) > 0) {
        out += ` ${tf('search_hash_cost_local', 'Yerelde {size} okunacak.', {
            size: formatSearchBytes(p.local_bytes),
        })}`;
    }

    if (p.download_by_kind && typeof p.download_by_kind === 'object') {
        const keys = Object.keys(p.download_by_kind).sort();
        if (keys.length > 0) {
            const parts = keys.map((k) => `${k}: ${formatSearchBytes(p.download_by_kind[k])}`);
            out += ` (${parts.join(', ')})`;
        }
    }

    return out;
}

export function colFilterHint(col) {
    switch (col) {
        case 'name':
        case 'path':
        case 'ext':
            return tf('search_hint_text', 'Joker: * ? %, virgülle birden fazla, ! ile hariç');
        case 'size':
            return tf('search_hint_size', 'Örn: >10MB, <1GB, 1MB-5MB');
        case 'mtime':
            return tf('search_hint_date', 'Örn: 2024, >2024-01-01, 2023-01..2023-06');
        case 'same':
            return tf('search_hint_same', 'same, different, none, unhashable');
        default:
            return '';
    }
}

// jobScopeFromPreview gives the scope a confirmed job starts with: exactly
// the result IDs its preview resolved (NCSearchPreviewJob → ids), so results
// a running search finds after the preview are not included. No IDs gives
// null: an empty ID list with no view would mean the whole result set.
export function jobScopeFromPreview(preview) {
    const ids = preview && Array.isArray(preview.ids) ? preview.ids : [];
    if (ids.length === 0) return null;
    return { ids: ids.slice(), view: null };
}

// resultsRootOf tells where the listed results come from (the kept search's
// root) and whether that differs from the folder the window was opened on
// (source: { sourceKind, rootPath }). Go-to-location must use this root's
// source kind, not the opening panel's. No kept search gives null.
export function resultsRootOf(view, source) {
    const r = view && view.root;
    if (!r || !r.source_kind) return null;
    const path = r.root_path || '';
    const differs = !source || source.sourceKind !== r.source_kind || (source.rootPath || '') !== path;
    return { kind: r.source_kind, path, display: r.display || path, differs };
}

// Result table columns in display order, with their default grid tracks
// (min px, and fr share for the two text columns).
export const SEARCH_COLUMN_TRACKS = [
    { key: 'name', min: 150, fr: 1.4 },
    { key: 'path', min: 220, fr: 2.4 },
    { key: 'size', min: 85 },
    { key: 'mtime', min: 135 },
    { key: 'ext', min: 75 },
    { key: 'same', min: 95 },
    { key: 'op_state', min: 90 },
];
export const SEARCH_COLUMN_MIN_PX = 40;
export const SEARCH_COLUMN_MAX_PX = 2000;

// searchColumnLayout turns the widths the user dragged ({key: px}) into the
// grid-template-columns value and the table's min-width. Columns without a
// saved width keep their default track.
export function searchColumnLayout(widths) {
    const parts = [];
    let minWidth = 0;
    for (const c of SEARCH_COLUMN_TRACKS) {
        const w = widths ? Number(widths[c.key]) : NaN;
        if (widths && typeof widths[c.key] === 'number' && Number.isFinite(w)) {
            const px = Math.round(Math.min(SEARCH_COLUMN_MAX_PX, Math.max(SEARCH_COLUMN_MIN_PX, w)));
            parts.push(`${px}px`);
            minWidth += px;
        } else {
            parts.push(c.fr ? `minmax(${c.min}px, ${c.fr}fr)` : `${c.min}px`);
            minWidth += c.min;
        }
    }
    return { template: parts.join(' '), minWidth };
}
