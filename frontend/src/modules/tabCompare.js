// frontend/src/modules/tabCompare.js
// Compare & Diff Analysis tab (Task 12): any two NC sources, the shared diff
// engine (diffList.js) and "fire and forget" jobs in the NCommander queue.
// The tab shows the single active DiffSet, whether it was made here or by F9
// in NCommander. Identical items are counts only; filters affect the view.

import {
    SelectFolderDialog,
    GetFolderDetails,
    GetSubfolders,
    NCDiffItems,
    NCGetItemProperties,
    ScanDuplicateFolders,
    StartDeduplicateDriveFolders
} from '../../wailsjs/go/main/App.js';
import { EventsOn } from '../../wailsjs/runtime/runtime.js';
import { sortDriveItems, escapeHtml, formatFileSize } from './state.js';
import { t, tf } from './i18n.js';
import { showAppAlert, showAppConfirm } from './dialogs.js';
import { logAction } from './logger.js';
import { openDriveContextMenu } from './driveTreeContextMenu.js';
import {
    diffState, onDiffChanged, runDiffCompare, cancelDiffCompare, clearDiff, openDiffJobDialog
} from './diffList.js';
import {
    statusClass, migrateCompareHistoryEntry, compareHistoryKey, compareBadgeCounts,
    sourceKindClass, contentVerifyAllowed, driveDedupSide, diffStatusLabel, encodeCompareFavorite
} from './diffListCore.js';
import { ncState, buildSourceOptionsHtml, getSourceLabel } from './tabNCommander.js';

const PAGE_SIZE = 500;
const SIDES = ['left', 'right'];
const STORAGE_KEY_HISTORY = 'compare_history_pairs';
const STORAGE_KEY_FAVORITES = 'compare_favorite_pairs';
const CONTENT_VERIFY_KEY = 'diff_content_verify'; // shared with NC F9

// Drive folder IDs picked in the tree, per side (for the duplicate cleanup).
const pickedDriveIds = { left: '', right: '' };
let treePickSide = 'right';

// Compare run started from this tab.
const run = { active: false, cancelRequested: false, progress: { left: null, right: null } };
// Paged list state; seq invalidates in-flight pages after a reset.
const list = { diffId: '', filter: 'all', loaded: 0, total: 0, seq: 0, inflight: 0 };
let lastSeenDiffId = '';
let refreshTimer = null;
let sourceSignature = '';

const el = (id) => document.getElementById(id);

// ---------------------------------------------------------------------------
// Side inputs
// ---------------------------------------------------------------------------

function sideKind(side) {
    const sel = el(`compare-${side}-source`);
    return sel ? String(sel.value || '').trim() : '';
}

function sidePath(side) {
    const input = el(`compare-${side}-path-input`);
    return input ? input.value.trim() : '';
}

function sideClass(side) {
    return sourceKindClass(sideKind(side), ncState.remoteProfiles);
}

function defaultDriveAccountId() {
    const accs = Array.isArray(ncState.gdriveAccounts) ? ncState.gdriveAccounts : [];
    const def = accs.find(a => a && a.is_default) || accs[0];
    return def ? String(def.id || '') : '';
}

// The Drive tree picker and the duplicate cleanup use the app's default
// Drive account; other accounts are typed by path.
function isDefaultDriveKind(kind) {
    const k = String(kind || '').trim();
    if (k === 'gdrive') return true;
    if (!k.toLowerCase().startsWith('gdrive:')) return false;
    const id = k.substring(7);
    const def = defaultDriveAccountId();
    if (!def) return false; // accounts not loaded yet: cannot tell
    return id.toLowerCase() === def.toLowerCase() || id.toLowerCase() === 'default';
}

function ensureOption(sel, value) {
    if (!value || Array.from(sel.options).some(o => o.value === value)) return;
    const opt = document.createElement('option');
    opt.value = value;
    opt.textContent = getSourceLabel(value) || value;
    sel.appendChild(opt);
}

function setSide(side, kind, path, driveId = '') {
    const sel = el(`compare-${side}-source`);
    const input = el(`compare-${side}-path-input`);
    if (sel && kind) {
        let k = kind;
        // Old entries say "gdrive"; with accounts the picker lists gdrive:<id>.
        if (k === 'gdrive' && !Array.from(sel.options).some(o => o.value === 'gdrive')) {
            const def = defaultDriveAccountId();
            if (def) k = `gdrive:${def}`;
        }
        ensureOption(sel, k);
        sel.value = k;
    }
    if (input) input.value = path || '';
    pickedDriveIds[side] = driveId || '';
    updateSideControls();
}

function currentPair() {
    const pair = {
        left_kind: sideKind('left'), left_path: sidePath('left'),
        right_kind: sideKind('right'), right_path: sidePath('right')
    };
    if (pickedDriveIds.right) pair.right_drive_id = pickedDriveIds.right;
    if (pickedDriveIds.left) pair.left_drive_id = pickedDriveIds.left;
    return pair;
}

function applyPair(entry) {
    setSide('left', entry.left_kind, entry.left_path, entry.left_drive_id || '');
    setSide('right', entry.right_kind, entry.right_path, entry.right_drive_id || '');
}

function sourcesSignature() {
    const accs = (ncState.gdriveAccounts || []).map(a => `${a && a.id}:${a && a.is_default ? 1 : 0}`);
    const dbx = (ncState.dropboxAccounts || []).map(a => `${a && a.id}:${a && a.access_mode}`);
    const profs = (ncState.remoteProfiles || []).map(p => `${p && p.id}:${p && p.protocol}:${p && p.name}`);
    return accs.join(',') + '|' + dbx.join(',') + '|' + profs.join(',');
}

// Fill both source pickers from the NC source list (keeps the selection).
export function refreshCompareSourceSelects(force = false) {
    const sig = sourcesSignature();
    if (!force && sig === sourceSignature) return;
    sourceSignature = sig;
    const html = buildSourceOptionsHtml({ includeAddNew: false });
    for (const side of SIDES) {
        const sel = el(`compare-${side}-source`);
        if (!sel) continue;
        const cur = sel.value || (side === 'left' ? 'local' : (defaultDriveAccountId() ? `gdrive:${defaultDriveAccountId()}` : 'gdrive'));
        sel.innerHTML = html;
        if (Array.from(sel.options).some(o => o.value === cur)) {
            sel.value = cur;
        } else if (cur === 'gdrive' && defaultDriveAccountId()) {
            sel.value = `gdrive:${defaultDriveAccountId()}`;
        } else {
            ensureOption(sel, cur);
            sel.value = cur;
        }
    }
    updateSideControls();
}

function updateSideControls() {
    for (const side of SIDES) {
        const btn = el(`btn-browse-compare-${side}`);
        if (!btn) continue;
        const cls = sideClass(side);
        const tree = cls === 'gdrive' && isDefaultDriveKind(sideKind(side));
        const ok = cls === 'local' || tree;
        btn.disabled = !ok;
        btn.title = ok ? '' : t('cmp_browse_manual', 'Bu kaynakta klasör yolunu elle yazın (ör. /klasör/alt).');
    }
    const cb = el('compare-content-verify');
    if (cb) {
        const allowed = contentVerifyAllowed(sideClass('left'), sideClass('right'));
        cb.disabled = !allowed;
        cb.checked = allowed && localStorage.getItem(CONTENT_VERIFY_KEY) === '1';
        const label = el('compare-content-verify-label');
        if (label) label.classList.toggle('is-disabled', !allowed);
    }
    const dedup = el('btn-compare-dedup-drive');
    if (dedup && !dedup.dataset.busy) {
        dedup.disabled = driveDedupSide(sideClass('left'), sideClass('right')) === null;
    }
}

function contentVerifyRequested() {
    return contentVerifyAllowed(sideClass('left'), sideClass('right')) &&
        localStorage.getItem(CONTENT_VERIFY_KEY) === '1';
}

// ---------------------------------------------------------------------------
// Setup
// ---------------------------------------------------------------------------

export function setupCompareTabLogic(switchTabCallback) {
    const tabBtnCompare = el('tab-btn-compare');
    if (tabBtnCompare) {
        tabBtnCompare.addEventListener('click', () => {
            if (typeof switchTabCallback === 'function') switchTabCallback('compare');
        });
    }

    // Refresh sources and the view whenever the tab becomes active.
    const panel = el('tab-panel-compare');
    if (panel && typeof MutationObserver !== 'undefined') {
        new MutationObserver(() => {
            if (panel.classList.contains('active')) {
                refreshCompareSourceSelects();
                scheduleRefresh(0);
            }
        }).observe(panel, { attributes: true, attributeFilter: ['class'] });
    }

    refreshCompareSourceSelects(true);

    for (const side of SIDES) {
        const sel = el(`compare-${side}-source`);
        const input = el(`compare-${side}-path-input`);
        const btn = el(`btn-browse-compare-${side}`);
        if (sel) {
            // Profiles and accounts load asynchronously in the NC tab.
            sel.addEventListener('mouseenter', () => refreshCompareSourceSelects());
            sel.addEventListener('focus', () => refreshCompareSourceSelects());
            sel.addEventListener('change', () => {
                pickedDriveIds[side] = '';
                const input2 = el(`compare-${side}-path-input`);
                if (input2 && sideClass(side) !== 'local' && !input2.value.trim()) input2.value = '/';
                hideDriveTree();
                updateSideControls();
            });
        }
        if (input) {
            input.addEventListener('input', () => { pickedDriveIds[side] = ''; });
            input.addEventListener('dblclick', () => toggleCompareHistoryDropdown());
            input.addEventListener('keydown', (e) => {
                if (e.key === 'Enter' && !scanningNow()) { e.preventDefault(); startCompareFromInputs(); }
            });
        }
        if (btn) btn.addEventListener('click', () => browseSide(side));
    }

    const btnSwap = el('btn-compare-swap');
    if (btnSwap) {
        btnSwap.addEventListener('click', () => {
            const l = { kind: sideKind('left'), path: sidePath('left'), id: pickedDriveIds.left };
            const r = { kind: sideKind('right'), path: sidePath('right'), id: pickedDriveIds.right };
            setSide('left', r.kind, r.path, r.id);
            setSide('right', l.kind, l.path, l.id);
            hideDriveTree();
        });
    }

    const cb = el('compare-content-verify');
    if (cb) {
        cb.addEventListener('change', () => {
            localStorage.setItem(CONTENT_VERIFY_KEY, cb.checked ? '1' : '0');
        });
    }

    const btnCloseTree = el('btn-close-compare-drive-tree');
    if (btnCloseTree) btnCloseTree.addEventListener('click', hideDriveTree);

    const btnCloseHistory = el('btn-close-compare-history');
    if (btnCloseHistory) btnCloseHistory.addEventListener('click', () => toggleCompareHistoryDropdown(false));

    // Close history dropdown on outside click
    document.addEventListener('click', (e) => {
        const dropdown = el('compare-history-dropdown');
        if (!dropdown || dropdown.style.display === 'none') return;
        const inputs = SIDES.map(s => el(`compare-${s}-path-input`));
        if (!dropdown.contains(e.target) && !inputs.includes(e.target)) dropdown.style.display = 'none';
    });

    // Favorites
    const btnAddFav = el('btn-compare-add-favorite');
    if (btnAddFav) btnAddFav.addEventListener('click', () => addCurrentToFavorites());
    const btnFavs = el('btn-compare-favorites');
    if (btnFavs) btnFavs.addEventListener('click', () => openCompareFavoritesModal());
    for (const id of ['btn-close-compare-favorites', 'btn-compare-favorites-close-footer']) {
        const b = el(id);
        if (b) b.addEventListener('click', () => closeCompareFavoritesModal());
    }
    const modalCompareFav = el('compare-favorites-modal');
    if (modalCompareFav) {
        modalCompareFav.addEventListener('click', (e) => {
            if (e.target === modalCompareFav) closeCompareFavoritesModal();
        });
    }
    const btnClearAllFavs = el('btn-clear-all-compare-favorites');
    if (btnClearAllFavs) {
        btnClearAllFavs.addEventListener('click', async () => {
            const ok = await showAppConfirm(t('compare_fav_confirm_clear_all', 'Tüm favori karşılaştırmalar silinsin mi?'));
            if (ok) {
                saveCompareFavorites([]);
                renderCompareFavoritesList();
                logAction('INFO', t('log_ui_tabcompare_02', 'Tüm favori karşılaştırma çiftleri temizlendi.'));
            }
        });
    }

    // Clear = remove the shared diff list (NC marks go too).
    const btnClear = el('btn-clear-compare');
    if (btnClear) {
        btnClear.addEventListener('click', async () => {
            if (run.active || (diffState.current && diffState.current.state === 'scanning')) return;
            const had = !!diffState.current;
            try { await clearDiff(); } catch (_) { /* event will resync */ }
            clearCompareScreen();
            if (had) logAction('INFO', t('log_ui_tabcompare_03', 'Karşılaştırma ekranı ve analiz sonuçları temizlendi.'));
        });
    }

    const btnRun = el('btn-run-compare');
    if (btnRun) btnRun.addEventListener('click', () => startCompareFromInputs());

    document.querySelectorAll('input[name="compare-filter"]').forEach(radio => {
        radio.addEventListener('change', (e) => {
            if (!e.target.checked) return;
            list.filter = e.target.value;
            reloadList();
        });
    });
    // Badges are shortcuts for the filters.
    const badgeFilters = {
        'badge-cmp-total': 'all', 'badge-cmp-left': 'left_only', 'badge-cmp-right': 'right_only',
        'badge-cmp-modified': 'modified', 'badge-cmp-conflict': 'conflict', 'badge-cmp-blocked': 'blocked'
    };
    for (const [id, f] of Object.entries(badgeFilters)) {
        const b = el(id);
        if (b) b.addEventListener('click', () => setFilter(f));
    }

    const btnMore = el('btn-compare-load-more');
    if (btnMore) btnMore.addEventListener('click', () => loadMore());

    document.querySelectorAll('#compare-action-bar button[data-op]').forEach(btn => {
        btn.addEventListener('click', () => runAction(btn.dataset.op, btn.dataset.side));
    });

    const btnDedup = el('btn-compare-dedup-drive');
    if (btnDedup) btnDedup.addEventListener('click', () => runDriveDedup(btnDedup));

    try {
        EventsOn('nc:diff_progress', (data) => {
            if (!data || (data.side !== 'left' && data.side !== 'right')) return;
            run.progress[data.side] = { files: Number(data.files) || 0, dirs: Number(data.dirs) || 0 };
            renderStatusLine();
            renderRunButton();
        });
    } catch (e) { console.warn('tabCompare: nc:diff_progress subscription failed', e); }

    onDiffChanged((cur, data) => {
        // A compare started in NC (F9): forget the previous run's numbers.
        if (data && data.state === 'scanning' && !run.active) run.progress = { left: null, right: null };
        scheduleRefresh();
    });

    updateSideControls();
    renderView();
}

// ---------------------------------------------------------------------------
// Browse
// ---------------------------------------------------------------------------

async function browseSide(side) {
    const cls = sideClass(side);
    if (cls === 'local') {
        hideDriveTree();
        const p = await SelectFolderDialog();
        if (p) {
            setSide(side, sideKind(side), p);
            logAction('INFO', tf('log_ui_tabcompare_01', 'Karşılaştırma için yerel klasör seçildi: {p0}', { p0: p }));
        }
        return;
    }
    if (cls === 'gdrive' && isDefaultDriveKind(sideKind(side))) {
        const panel = el('compare-drive-tree-panel');
        if (!panel) return;
        if (panel.style.display === 'flex' && treePickSide === side) {
            hideDriveTree();
            return;
        }
        treePickSide = side;
        panel.style.display = 'flex';
        // NC Drive paths start at My Drive ('/'), so the picker does too.
        loadCompareDriveFolderTree('root');
    }
}

function hideDriveTree() {
    const panel = el('compare-drive-tree-panel');
    if (panel) panel.style.display = 'none';
}

// NC virtual path of a node of the Drive tree: names below the tree root,
// '/'-joined ("Benimle Paylaşılanlar" is the virtual /__shared_with_me__).
export function compareTreeNodeVirtualPath(node) {
    const segs = [];
    let cur = node;
    while (cur && cur.classList && cur.classList.contains('tree-node')) {
        const parentChildren = cur.parentElement;
        const isRoot = !(parentChildren && parentChildren.classList && parentChildren.classList.contains('tree-children'));
        if (isRoot) break;
        segs.unshift(cur.dataset.id === '__shared_with_me__' ? '__shared_with_me__' : (cur.dataset.name || ''));
        cur = parentChildren.parentElement;
    }
    return '/' + segs.filter(Boolean).join('/');
}

function onDriveTreePick(node, id) {
    const side = treePickSide;
    const vpath = compareTreeNodeVirtualPath(node);
    setSide(side, sideKind(side), vpath, id);
    hideDriveTree();
    logAction('INFO', tf('log_ui_tabcompare_14', 'Karşılaştırma için Drive klasörü seçildi: {p0}', { p0: vpath }));
}

// ---------------------------------------------------------------------------
// Compare
// ---------------------------------------------------------------------------

function isCancelError(err) {
    const msg = String((err && err.message) || err || '');
    return /(^|:\s*)context canceled$/.test(msg);
}

function scanningNow() {
    return run.active || (diffState.current && diffState.current.state === 'scanning');
}

async function startCompareFromInputs() {
    if (scanningNow()) {
        run.cancelRequested = true;
        renderRunButton();
        Promise.resolve(cancelDiffCompare()).catch(() => {});
        return;
    }
    const pair = currentPair();
    for (const side of SIDES) {
        const kind = pair[`${side}_kind`];
        if (!kind || kind.endsWith(':add_new')) {
            await showAppAlert(t('cmp_pick_source', 'Lütfen her iki taraf için bir kaynak seçin.'));
            return;
        }
        if (!pair[`${side}_path`]) {
            await showAppAlert(t('cmp_pick_paths', 'Lütfen her iki taraf için karşılaştırılacak klasörü seçin veya yazın.'));
            return;
        }
    }
    saveCompareHistory(pair);
    hideDriveTree();

    run.active = true;
    run.cancelRequested = false;
    run.progress = { left: null, right: null };
    renderRunButton();
    renderStatusLine();
    logAction('INFO', tf('cmp_log_start', 'Karşılaştırma başlatılıyor: {left} ↔ {right}', {
        left: `${getSourceLabel(pair.left_kind)} › ${pair.left_path}`,
        right: `${getSourceLabel(pair.right_kind)} › ${pair.right_path}`
    }));
    try {
        const view = await runDiffCompare({
            left_kind: pair.left_kind, left_path: pair.left_path,
            right_kind: pair.right_kind, right_path: pair.right_path,
            content_verify: contentVerifyRequested()
        });
        lastSeenDiffId = view ? view.id : '';
        const c = compareBadgeCounts(view && view.summary);
        logAction('INFO', tf('cmp_log_done', 'Karşılaştırma tamamlandı: {diffs} fark, {same} aynı dosya.', {
            diffs: c.left_only + c.right_only + c.modified + c.conflict + c.blocked, same: c.same_files
        }));
    } catch (err) {
        if (run.cancelRequested || isCancelError(err)) {
            logAction('INFO', t('cmp_log_cancelled', 'Karşılaştırma iptal edildi.'));
        } else {
            const msg = String((err && err.message) || err);
            logAction('ERROR', tf('log_ui_tabcompare_06', 'Karşılaştırma hatası: {p0}', { p0: msg }));
            await showAppAlert(`${t('cmp_error', 'Karşılaştırma hatası')}: ${msg}`);
        }
    } finally {
        run.active = false;
        run.cancelRequested = false;
        renderRunButton();
        scheduleRefresh(0);
    }
}

// ---------------------------------------------------------------------------
// Rendering
// ---------------------------------------------------------------------------

function scheduleRefresh(ms = 120) {
    if (refreshTimer) clearTimeout(refreshTimer);
    refreshTimer = setTimeout(() => { refreshTimer = null; renderView(); }, ms);
}

function show(id, on, display = 'flex') {
    const e = el(id);
    if (e) e.style.display = on ? display : 'none';
}

function progressText() {
    const p = run.progress;
    const files = (p.left ? p.left.files : 0) + (p.right ? p.right.files : 0);
    const dirs = (p.left ? p.left.dirs : 0) + (p.right ? p.right.dirs : 0);
    return tf('cmp_scanning_progress', '{files} dosya, {dirs} klasör tarandı', { files, dirs });
}

function renderRunButton() {
    const btn = el('btn-run-compare');
    if (!btn) return;
    if (scanningNow()) {
        btn.classList.add('is-running');
        btn.textContent = run.cancelRequested
            ? t('cmp_cancelling', '⏳ İptal ediliyor...')
            : `⏳ ${progressText()} — ${t('cmp_click_to_cancel', 'iptal için tıklayın')}`;
    } else {
        btn.classList.remove('is-running');
        btn.textContent = t('btn_run_compare', '🔍 Karşılaştır & Fark Bul');
    }
}

function renderStatusLine() {
    const line = el('compare-status-line');
    if (!line) return;
    const cur = diffState.current;
    line.className = 'compare-status-line';
    line.textContent = '';
    let text = '';
    if (scanningNow()) {
        text = `⏳ ${t('cmp_status_scanning', 'Karşılaştırılıyor…')} ${progressText()}`;
    } else if (cur && cur.state === 'cancelled') {
        text = t('cmp_status_cancelled', 'Karşılaştırma iptal edildi.');
        line.classList.add('is-warning');
    } else if (cur && cur.state === 'failed') {
        text = t('cmp_status_failed', 'Karşılaştırma başarısız oldu. Ayrıntılar log panelinde.');
        line.classList.add('is-error');
    } else if (cur && cur.state === 'stale') {
        line.classList.add('is-warning');
        const span = document.createElement('span');
        span.textContent = t('cmp_status_stale', '⚠️ Karşılaştırma eski: karşılaştırılan klasörlerde liste dışında değişiklik yapıldı. İşlem yapmadan önce yeniden karşılaştırın.');
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'btn btn-sm btn-secondary';
        btn.textContent = t('cmp_recompare', 'Yeniden karşılaştır');
        btn.addEventListener('click', () => {
            const d = diffState.current;
            if (!d) return;
            setSide('left', d.left.source_kind, d.left.root_path);
            setSide('right', d.right.source_kind, d.right.root_path);
            startCompareFromInputs();
        });
        line.append(span, btn);
        line.style.display = 'flex';
        return;
    }
    line.textContent = text;
    line.style.display = text ? 'flex' : 'none';
}

function rootLabel(root) {
    if (!root) return '-';
    const src = getSourceLabel(root.source_kind) || root.source_kind || '';
    return `${src} › ${root.display || root.root_path || '/'}`;
}

function renderBadges(cur) {
    const c = compareBadgeCounts(cur.summary);
    const set = (id, text, title = '') => {
        const b = el(id);
        if (!b) return;
        b.textContent = text;
        b.title = title;
    };
    set('badge-cmp-total', tf('cmp_badge_total_n', 'Toplam: {n}', { n: c.total }));
    set('badge-cmp-same', tf('cmp_badge_same_n', '🟢 Aynı: {n}', { n: c.same_files }),
        tf('cmp_badge_same_title', 'İki tarafta aynı olan {files} dosya ve {dirs} klasör (listede gösterilmez).', { files: c.same_files, dirs: c.same_dirs }));
    set('badge-cmp-left', tf('cmp_badge_left_n', '🔵 Yalnızca solda: {n}', { n: c.left_only }));
    set('badge-cmp-right', tf('cmp_badge_right_n', '🟠 Yalnızca sağda: {n}', { n: c.right_only }));
    set('badge-cmp-modified', tf('cmp_badge_modified_n', '🟡 Değişmiş: {n}', { n: c.modified }));
    set('badge-cmp-conflict', tf('cmp_badge_conflict_n', '🔴 Çakışan: {n}', { n: c.conflict }));
    set('badge-cmp-blocked', tf('cmp_badge_blocked_n', '⚪ İşlem dışı: {n}', { n: c.blocked }),
        t('cmp_badge_blocked_title', 'Ad çakışması, bilinmiyor, karşılaştırılamaz ve mükerrer öğeler hiçbir işleme girmez.'));
    const errs = Array.isArray(cur.scan_errors) ? cur.scan_errors : [];
    const errTitle = errs.slice(0, 10).map(e => `${e.side}: ${e.rel_path || '/'} — ${e.message}`).join('\n');
    set('badge-cmp-unreadable', tf('cmp_badge_unreadable_n', '⚠️ Okunamayan klasör: {n}', { n: c.unreadable }), errTitle);
    const unreadable = el('badge-cmp-unreadable');
    if (unreadable) unreadable.style.display = c.unreadable > 0 ? '' : 'none';
}

function renderActions(cur) {
    const ready = !!cur && cur.state === 'ready' && !scanningNow();
    document.querySelectorAll('#compare-action-bar button[data-op]').forEach(btn => {
        btn.disabled = !ready;
    });
    updateSideControls();
}

// Re-render everything from diffState.current (also for DiffSets made by F9).
export function renderView() {
    const cur = diffState.current;
    renderRunButton();
    renderStatusLine();
    const hasResult = !!cur && (cur.state === 'ready' || cur.state === 'stale');
    show('compare-summary-bar', hasResult);
    show('compare-filter-bar', hasResult);
    show('compare-action-bar', hasResult || !!cur);
    show('compare-list-view', hasResult);
    renderActions(cur);
    if (!hasResult) {
        if (!cur) resetListDom();
        return;
    }
    // A DiffSet made elsewhere (NC F9): show its roots in the inputs.
    if (cur.id !== lastSeenDiffId) {
        lastSeenDiffId = cur.id;
        if (!run.active) {
            const sameInputs = sideKind('left') === cur.left.source_kind && sidePath('left') === cur.left.root_path &&
                sideKind('right') === cur.right.source_kind && sidePath('right') === cur.right.root_path;
            if (!sameInputs) {
                setSide('left', cur.left.source_kind, cur.left.root_path);
                setSide('right', cur.right.source_kind, cur.right.root_path);
            }
        }
    }
    renderBadges(cur);
    const colL = el('compare-col-left');
    const colR = el('compare-col-right');
    if (colL) { colL.textContent = rootLabel(cur.left); colL.title = colL.textContent; }
    if (colR) { colR.textContent = rootLabel(cur.right); colR.title = colR.textContent; }
    reloadList();
}

export function clearCompareScreen() {
    resetListDom();
    list.filter = 'all';
    const radioAll = document.querySelector('input[name="compare-filter"][value="all"]');
    if (radioAll) radioAll.checked = true;
    hideDriveTree();
    renderView();
}

function setFilter(f) {
    const radio = document.querySelector(`input[name="compare-filter"][value="${f}"]`);
    if (radio) radio.checked = true;
    list.filter = f;
    reloadList();
}

// ---------------------------------------------------------------------------
// Paged list (NCDiffItems, 500 per page; only loaded pages are rendered)
// ---------------------------------------------------------------------------

function resetListDom() {
    list.seq++;
    list.inflight = 0;
    list.loaded = 0;
    list.total = 0;
    const body = el('compare-list-body');
    if (body) body.textContent = '';
    updateListFooter();
}

function reloadList() {
    resetListDom();
    const cur = diffState.current;
    list.diffId = cur ? cur.id : '';
    if (!cur || (cur.state !== 'ready' && cur.state !== 'stale')) return;
    loadMore();
}

async function loadMore() {
    const my = list.seq;
    if (list.inflight === my) return;
    list.inflight = my;
    updateListFooter();
    try {
        const page = await NCDiffItems(list.filter, list.loaded, PAGE_SIZE);
        if (my !== list.seq) return; // reset meanwhile
        const items = (page && page.items) || [];
        appendRows(items);
        list.loaded += items.length;
        list.total = Number(page && page.total) || 0;
        if (items.length === 0) list.total = Math.min(list.total, list.loaded);
    } catch (err) {
        if (my !== list.seq) return;
        logAction('ERROR', tf('cmp_log_list_failed', 'Fark listesi okunamadı: {err}', { err: String((err && err.message) || err) }));
    } finally {
        if (list.inflight === my) list.inflight = 0;
        if (my === list.seq) updateListFooter();
    }
}

function updateListFooter() {
    const more = el('btn-compare-load-more');
    const count = el('compare-list-count');
    const loading = list.inflight !== 0 && list.inflight === list.seq;
    if (more) {
        more.style.display = list.loaded < list.total ? '' : 'none';
        more.disabled = loading;
        more.textContent = loading ? t('diff_dlg_loading', 'Yükleniyor...') : t('cmp_load_more', 'Daha fazla yükle');
    }
    if (count) {
        if (loading && list.loaded === 0) count.textContent = t('diff_dlg_loading', 'Yükleniyor...');
        else if (list.total === 0) count.textContent = t('cmp_no_filter_match', 'Filtre kriterine uygun öğe yok.');
        else count.textContent = tf('cmp_list_count', '{shown} / {total} fark gösteriliyor', { shown: list.loaded, total: list.total });
    }
}

function fmtTime(v) {
    if (!v) return '';
    const d = new Date(v);
    if (isNaN(d.getTime()) || d.getFullYear() < 1971) return '';
    return d.toLocaleString(undefined, { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' });
}

function metaText(it, m) {
    if (!m) return '—';
    if (m.is_dir) {
        const oneSided = it.status === 'left_only' || it.status === 'right_only';
        if (oneSided && (it.subtree_files || it.subtree_dirs)) {
            return tf('cmp_dir_subtree', 'Klasör · {files} dosya, {size}', {
                files: it.subtree_files || 0, size: formatFileSize(it.subtree_bytes || 0)
            });
        }
        return t('nc_type_folder', 'Klasör');
    }
    const parts = [formatFileSize(m.size || 0)];
    const ts = fmtTime(m.mtime);
    if (ts) parts.push(ts);
    return parts.join(' · ');
}

function appendRows(items) {
    const body = el('compare-list-body');
    if (!body || !items.length) return;
    const frag = document.createDocumentFragment();
    for (const it of items) {
        const row = document.createElement('div');
        row.className = `compare-list-row compare-item ${statusClass(it.status)} cmp-st-${String(it.status || '').replace(/[^a-z_]/g, '')}`;

        const pathEl = document.createElement('span');
        pathEl.className = 'cmp-col-path';
        pathEl.textContent = `${it.is_dir ? '📁' : '📄'} ${it.rel_path}`;
        pathEl.title = it.rel_path;

        const stEl = document.createElement('span');
        stEl.className = 'cmp-col-status';
        let st = diffStatusLabel(it.status, tf);
        if (it.locked_by) st += ' 🔒';
        stEl.textContent = st;
        if (it.locked_by) stEl.title = t('cmp_locked_title', 'Kuyruktaki bir işte; o iş bitene kadar başka işe girmez.');

        const mk = (side) => {
            const s = document.createElement('span');
            s.className = 'cmp-col-side';
            s.textContent = metaText(it, it[side]);
            if (it.status === 'modified' && it.newer_side === side) {
                s.classList.add('cmp-newer');
                s.textContent += ` ${t('cmp_newer_mark', '(daha yeni)')}`;
            }
            if (it[side] && it[side].full_path) s.title = it[side].full_path;
            return s;
        };
        row.append(pathEl, stEl, mk('left'), mk('right'));
        frag.appendChild(row);
    }
    body.appendChild(frag);
}

// ---------------------------------------------------------------------------
// Actions (all go to the NC queue through the shared confirm dialog)
// ---------------------------------------------------------------------------

async function runAction(op, side) {
    const cur = diffState.current;
    if (!cur || cur.state !== 'ready') {
        await showAppAlert(cur && cur.state === 'stale'
            ? t('cmp_action_stale', 'Karşılaştırma eski. Lütfen önce yeniden karşılaştırın.')
            : t('cmp_action_no_diff', 'Önce bir karşılaştırma yapın.'));
        return;
    }
    const res = await openDiffJobDialog({
        op, side: side === 'right' ? 'right' : 'left', scopePaths: [], allowLegacy: false,
        queuedText: t('cmp_job_queued', "İş kuyruğa eklendi. NCommander'da çalışmaya devam edebilirsiniz; ilerleme kuyruk panelinde.")
    });
    if (res && res.legacy) {
        // allowLegacy:false hides the option; keep a guard anyway.
        await showAppAlert(t('cmp_legacy_nc_only', 'Bu seçenek yalnızca NCommander\'da kullanılabilir.'));
        return;
    }
    if (Array.isArray(res) && res.length > 0) {
        logAction('INFO', tf('cmp_log_jobs_queued', 'Karşılaştırma sekmesinden {n} iş NCommander kuyruğuna eklendi ({op}).', { n: res.length, op }));
    }
}

async function resolveDedupFolderId(side) {
    if (pickedDriveIds[side]) return pickedDriveIds[side];
    const p = sidePath(side);
    if (p === '' || p === '/') return 'root';
    try {
        const props = await NCGetItemProperties(sideKind(side), [p]);
        if (props && props.drive_id) return props.drive_id;
    } catch (_) { /* reported below */ }
    return '';
}

async function runDriveDedup(btn) {
    const side = driveDedupSide(sideClass('left'), sideClass('right'));
    if (!side) return;
    if (!isDefaultDriveKind(sideKind(side))) {
        await showAppAlert(t('cmp_dedup_default_only', 'Mükerrer klasör temizleme yalnızca varsayılan Google Drive hesabında çalışır.'), t('title_info', 'Bilgi'));
        return;
    }
    btn.dataset.busy = '1';
    btn.disabled = true;
    btn.textContent = t('scanning_hourglass', '⏳ Taranıyor...');
    try {
        const targetDriveID = await resolveDedupFolderId(side);
        if (!targetDriveID) {
            await showAppAlert(t('cmp_dedup_no_id', 'Drive klasörü bulunamadı. Klasörü "Gözat" ile seçin.'), t('title_error', 'Hata'));
            return;
        }
        logAction('INFO', tf('log_ui_tabcompare_11', 'Hedef Drive klasöründe (\'{p0}\') mükerrer klasörler taranıyor...', { p0: targetDriveID }));
        const preview = await ScanDuplicateFolders(targetDriveID);
        if (!preview || preview.duplicate_groups === 0) {
            await showAppAlert(t('cmp_dedup_none', 'Hedef Google Drive klasöründe aynı isimli hiçbir mükerrer klasör bulunamadı. Klasörleriniz zaten temiz!'), t('title_info', 'Bilgi'));
            return;
        }

        let detailMsg = t('cmp_dedup_found_header', '🔍 Tespit Edilen Mükerrer Klasörler:') + '\n';
        for (const g of (preview.details || []).slice(0, 8)) {
            detailMsg += `• ${g.folder_name} (${tf('cmp_dedup_copies', '{count} adet kopya', { count: g.total_duplicates })})\n`;
        }
        if ((preview.details || []).length > 8) {
            detailMsg += tf('cmp_dedup_more', '... ve {count} klasör grubu daha.', { count: preview.details.length - 8 }) + '\n';
        }

        const confirmText = tf('cmp_dedup_summary', 'Hedef Drive klasöründe toplam {groups} adet mükerrer klasör grubu tespit edildi ({extra} adet fazla klasör).', { groups: preview.duplicate_groups, extra: preview.merged_folders })
            + `\n\n${detailMsg}\n`
            + t('cmp_dedup_question', 'Bu klasörlerin içindeki tüm dosyalar en eski ana klasöre taşınıp boş kalan mükerrer kopyalar Drive çöp kutusuna taşınsın mı?')
            + '\n\n' + t('cmp_dedup_track_hint', '(İşlemi üstteki işlem çubuğundan canlı olarak takip edebilir, duraklatabilir veya durdurabilirsiniz)');
        const ok = await showAppConfirm(confirmText, t('cmp_dedup_confirm_title', 'Mükerrer Klasörleri Birleştir'));
        if (!ok) return;

        logAction('INFO', t('log_ui_tabcompare_12', 'Drive mükerrer klasör birleştirmesi arka planda başlatılıyor...'));
        const res = await StartDeduplicateDriveFolders(targetDriveID);
        if (res !== 'OK') {
            await showAppAlert(`${t('err_start_failed', 'Başlatılamadı')}: ${res}`, t('title_error', 'Hata'));
        }
    } catch (err) {
        logAction('ERROR', tf('log_ui_tabcompare_13', 'Mükerrer klasör birleştirme hatası: {p0}', { p0: err.message || String(err) }));
        await showAppAlert(`${t('err_occurred', 'Hata oluştu')}: ${err.message || String(err)}`, t('title_error', 'Hata'));
    } finally {
        delete btn.dataset.busy;
        btn.textContent = t('cmp_btn_dedup', '🧹 Mükerrer Klasörleri Birleştir & Temizle');
        updateSideControls();
    }
}

// ---------------------------------------------------------------------------
// Drive folder tree picker (default account, rooted at My Drive)
// ---------------------------------------------------------------------------

function togglerText(nodeElement, text) {
    const toggler = nodeElement.querySelector('.tree-toggler');
    if (toggler) toggler.textContent = text;
}

export async function loadCompareDriveFolderTree(rootID) {
    const container = el('compare-drive-tree-container');
    if (!container) return;

    container.innerHTML = `<div class="tree-loading">${escapeHtml(t('status_loading_folders', 'Klasörler yükleniyor...'))}</div>`;
    try {
        const rootDetails = await GetFolderDetails(rootID);
        const rootNode = createCompareTargetTreeNode(rootDetails.id, rootDetails.name, true, rootDetails.shared_by || '', !!rootDetails.is_virtual);
        container.innerHTML = '';
        container.appendChild(rootNode);
        await expandCompareTargetFolderNode(rootNode, rootDetails.id);
    } catch (err) {
        container.innerHTML = `<div class="tree-loading" style="color:var(--danger)">${escapeHtml(t('tree_load_failed', 'Klasörler yüklenemedi'))}: ${escapeHtml(err)}</div>`;
    }
}

export function createCompareTargetTreeNode(id, name, isExpanded = false, sharedBy = '', isVirtual = false) {
    const node = document.createElement('div');
    node.className = 'tree-node';
    node.dataset.id = id;
    node.dataset.name = name;
    const isVirtualNode = id === '__shared_with_me__' || Boolean(isVirtual);
    if (isVirtualNode) {
        node.dataset.virtual = 'true';
        node.classList.add('shared-with-me-node');
    }

    const content = document.createElement('div');
    content.className = 'tree-node-content';

    const toggler = document.createElement('span');
    toggler.className = 'tree-toggler';
    toggler.textContent = isExpanded ? '▼' : '▶';

    const label = document.createElement('span');
    label.className = 'tree-label';
    label.style.fontWeight = '600';
    label.style.color = 'var(--primary)';
    if (id === '__shared_with_me__') {
        label.title = t('shared_with_me_virtual_tooltip', 'Sizinle paylaşılan Google Drive dosya ve klasörleri');
        label.appendChild(document.createTextNode(`👥 ${t('shared_with_me_folder', name)}`));
    } else {
        label.title = name;
        label.appendChild(document.createTextNode(`📁 ${name}`));
    }
    content.addEventListener('click', (e) => {
        e.stopPropagation();
        onDriveTreePick(node, id);
    });

    content.addEventListener('contextmenu', (e) => {
        openDriveContextMenu(e, id, name, node, expandCompareTargetFolderNode);
    });

    content.appendChild(toggler);
    content.appendChild(label);
    node.appendChild(content);

    const childrenContainer = document.createElement('div');
    childrenContainer.className = 'tree-children';
    childrenContainer.style.display = isExpanded ? 'block' : 'none';
    node.appendChild(childrenContainer);

    toggler.addEventListener('click', async (e) => {
        e.stopPropagation();
        const isOpen = childrenContainer.style.display === 'block';
        if (isOpen) {
            childrenContainer.style.display = 'none';
            toggler.textContent = '▶';
        } else {
            childrenContainer.style.display = 'block';
            toggler.textContent = '▼';
            if (!node.dataset.loaded) {
                await expandCompareTargetFolderNode(node, id);
            }
        }
    });

    return node;
}

export async function expandCompareTargetFolderNode(nodeElement, parentID) {
    const childrenContainer = nodeElement.querySelector('.tree-children');
    togglerText(nodeElement, '⏳');

    try {
        const subfolders = await GetSubfolders(parentID);
        nodeElement.dataset.loaded = 'true';

        if (!subfolders || subfolders.length === 0) {
            togglerText(nodeElement, '•');
            return;
        }

        togglerText(nodeElement, '▼');
        if (childrenContainer) {
            childrenContainer.style.display = 'block';
            const sorted = sortDriveItems(subfolders);
            sorted.forEach(item => {
                const childNode = createCompareTargetTreeNode(item.id, item.name, false, item.shared_by || '', !!item.is_virtual);
                childrenContainer.appendChild(childNode);
            });
        }
    } catch (err) {
        togglerText(nodeElement, '▶');
        logAction('ERROR', tf('log_ui_tabgmail_10', 'Alt klasörler alınamadı ({p0}): {p1}', { p0: parentID, p1: err }));
    }
}

// ---------------------------------------------------------------------------
// History (last 10 pairs) and favorites — pair format
// {left_kind, left_path, right_kind, right_path[, right_drive_id]}; old
// Local↔Drive entries are converted on read.
// ---------------------------------------------------------------------------

function driveRootLabels() {
    return [t('drive_root_name', 'Google Drive Kök (root)')];
}

function sharedWithMeLabels() {
    return [t('shared_with_me_folder', 'Benimle Paylaşılanlar')];
}

function readPairs(key) {
    try {
        const raw = localStorage.getItem(key);
        const parsed = raw ? JSON.parse(raw) : [];
        if (!Array.isArray(parsed)) return { list: [], changed: true };
        let changed = false;
        const out = [];
        for (const e of parsed) {
            const m = migrateCompareHistoryEntry(e, { rootLabels: driveRootLabels(), sharedLabels: sharedWithMeLabels() });
            if (m !== e) changed = true;
            if (m) out.push(m);
        }
        return { list: out, changed };
    } catch (e) {
        return { list: [], changed: false };
    }
}

export function getCompareHistory() {
    const { list: hist, changed } = readPairs(STORAGE_KEY_HISTORY);
    if (changed) {
        try { localStorage.setItem(STORAGE_KEY_HISTORY, JSON.stringify(hist)); } catch (_) { /* ignore */ }
    }
    return hist;
}

export function saveCompareHistory(pair) {
    if (!pair || !pair.left_kind || !pair.right_kind) return;
    try {
        const entry = {
            left_kind: pair.left_kind, left_path: pair.left_path || '',
            right_kind: pair.right_kind, right_path: pair.right_path || '',
            timestamp: Date.now()
        };
        if (pair.left_drive_id) entry.left_drive_id = pair.left_drive_id;
        if (pair.right_drive_id) entry.right_drive_id = pair.right_drive_id;
        const key = compareHistoryKey(entry);
        let history = getCompareHistory().filter(h => compareHistoryKey(h) !== key);
        history.unshift(entry);
        if (history.length > 10) history = history.slice(0, 10);
        localStorage.setItem(STORAGE_KEY_HISTORY, JSON.stringify(history));
    } catch (e) {
        console.error('Failed to save compare history:', e);
    }
}

export function getCompareFavorites() {
    const { list: favs, changed } = readPairs(STORAGE_KEY_FAVORITES);
    let dirty = changed;
    const out = favs.map((f, idx) => {
        let x = f;
        if (!x.id) {
            x = { ...x, id: 'fav_comp_' + (x.createdAt || Date.now()) + '_' + idx + '_' + Math.random().toString(36).substring(2, 7) };
            dirty = true;
        }
        if (typeof x.localPath !== 'string') {
            x = encodeCompareFavorite(x);
            dirty = true;
        }
        return x;
    });
    if (dirty) {
        try { localStorage.setItem(STORAGE_KEY_FAVORITES, JSON.stringify(out)); } catch (_) { /* ignore */ }
    }
    return out;
}

export function saveCompareFavorites(favs) {
    try {
        localStorage.setItem(STORAGE_KEY_FAVORITES, JSON.stringify((favs || []).map(encodeCompareFavorite)));
        if (typeof window !== 'undefined' && typeof window.ncSyncFavoritesToFile === 'function') {
            window.ncSyncFavoritesToFile();
        }
    } catch (e) {
        console.error('Failed to save compare favorites:', e);
    }
}

export function toggleCompareHistoryDropdown(forceShow = null) {
    const dropdown = el('compare-history-dropdown');
    if (!dropdown) return;
    const isCurrentlyOpen = dropdown.style.display !== 'none' && dropdown.style.display !== '';
    const shouldShow = forceShow !== null ? forceShow : !isCurrentlyOpen;
    if (shouldShow) {
        renderCompareHistoryDropdown();
        dropdown.style.display = 'flex';
    } else {
        dropdown.style.display = 'none';
    }
}

// Two "badge + path" lines of a pair (textContent only).
function buildPairPaths(entry, bold = false) {
    const box = document.createElement('div');
    box.className = 'compare-history-paths';
    for (const side of SIDES) {
        const kind = entry[`${side}_kind`];
        const p = entry[`${side}_path`];
        const row = document.createElement('div');
        row.className = 'compare-history-path-row';
        const badge = document.createElement('span');
        const cls = sourceKindClass(kind, ncState.remoteProfiles);
        badge.className = `compare-path-badge ${cls === 'local' ? 'compare-path-badge-local' : 'compare-path-badge-drive'}`;
        badge.textContent = side === 'left' ? t('cmp_side_left_short', 'Sol') : t('cmp_side_right_short', 'Sağ');
        const text = document.createElement('span');
        text.className = 'compare-history-text';
        if (bold) text.style.fontWeight = '600';
        text.textContent = `${getSourceLabel(kind) || kind} › ${p || '/'}`;
        text.title = text.textContent;
        row.append(badge, text);
        box.appendChild(row);
    }
    return box;
}

function pairSummary(entry) {
    return `${getSourceLabel(entry.left_kind)} › ${entry.left_path} ↔ ${getSourceLabel(entry.right_kind)} › ${entry.right_path}`;
}

export function renderCompareHistoryDropdown() {
    const listEl = el('compare-history-list');
    if (!listEl) return;
    listEl.textContent = '';

    const history = getCompareHistory();
    if (history.length === 0) {
        const empty = document.createElement('div');
        empty.style.cssText = 'padding: 12px; font-size: 12px; color: var(--text-muted); text-align: center;';
        empty.textContent = t('compare_history_empty', 'Henüz karşılaştırma geçmişi kaydedilmedi.');
        listEl.appendChild(empty);
        return;
    }

    history.forEach(item => {
        const row = document.createElement('div');
        row.className = 'compare-history-item';
        row.appendChild(buildPairPaths(item));
        if (item.timestamp) {
            const time = document.createElement('span');
            time.className = 'compare-history-time';
            time.textContent = new Date(item.timestamp).toLocaleDateString(undefined, { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' });
            row.appendChild(time);
        }
        row.addEventListener('click', () => {
            applyPair(item);
            toggleCompareHistoryDropdown(false);
            logAction('INFO', tf('log_ui_tabcompare_15', 'Geçmişten klasör çifti yüklendi: {p0} ↔ {p1}', { p0: item.left_path, p1: item.right_path }));
        });
        listEl.appendChild(row);
    });
}

export function openCompareFavoritesModal() {
    const modal = el('compare-favorites-modal');
    if (!modal) return;
    renderCompareFavoritesList();
    modal.style.display = 'flex';
}

export function closeCompareFavoritesModal() {
    const modal = el('compare-favorites-modal');
    if (modal) modal.style.display = 'none';
}

export function renderCompareFavoritesList() {
    const listEl = el('compare-favorites-list');
    const emptyMsg = el('compare-favorites-empty');
    if (!listEl) return;
    listEl.textContent = '';

    const favs = getCompareFavorites();
    if (favs.length === 0) {
        if (emptyMsg) emptyMsg.style.display = 'block';
        return;
    }
    if (emptyMsg) emptyMsg.style.display = 'none';

    favs.forEach((fav) => {
        const item = document.createElement('div');
        item.className = 'compare-fav-item';
        const paths = buildPairPaths(fav, true);
        paths.style.flex = '1';
        const del = document.createElement('button');
        del.type = 'button';
        del.className = 'compare-fav-delete-btn';
        del.title = t('cmp_fav_delete_title', 'Favorilerden Sil');
        del.textContent = '🗑️';
        item.append(paths, del);

        const confirmDelete = async () => {
            const ok = await showAppConfirm(`${t('compare_fav_confirm_delete', 'Bu favori karşılaştırma çifti silinsin mi?')}\n\n${pairSummary(fav)}`);
            if (ok) removeCompareFavorite(fav.id);
        };

        item.addEventListener('click', (e) => {
            if (e.target.closest && e.target.closest('.compare-fav-delete-btn')) return;
            applyPair(fav);
            closeCompareFavoritesModal();
            logAction('INFO', tf('log_ui_tabcompare_16', 'Favorilerden klasör çifti yüklendi: {p0} ↔ {p1}', { p0: fav.left_path, p1: fav.right_path }));
        });
        item.addEventListener('contextmenu', (e) => {
            e.preventDefault();
            e.stopPropagation();
            confirmDelete();
        });
        del.addEventListener('click', (e) => {
            e.stopPropagation();
            confirmDelete();
        });

        listEl.appendChild(item);
    });
}

export function removeCompareFavorite(favId) {
    saveCompareFavorites(getCompareFavorites().filter(f => f.id !== favId));
    renderCompareFavoritesList();
    logAction('INFO', t('log_ui_tabcompare_17', 'Favori karşılaştırma çifti silindi.'));
}

export async function addCurrentToFavorites() {
    const pair = currentPair();
    if (!pair.left_kind || !pair.right_kind || !pair.left_path || !pair.right_path) {
        await showAppAlert(t('cmp_pick_paths', 'Lütfen her iki taraf için karşılaştırılacak klasörü seçin veya yazın.'));
        return;
    }
    const favs = getCompareFavorites();
    const key = compareHistoryKey(pair);
    if (favs.some(f => compareHistoryKey(f) === key)) {
        await showAppAlert(t('compare_fav_already_exists', 'Bu klasör çifti zaten favorilerinizde ekli.'));
        return;
    }
    favs.unshift({
        ...pair,
        id: 'fav_' + Date.now() + '_' + Math.random().toString(36).substring(2, 7),
        createdAt: Date.now()
    });
    saveCompareFavorites(favs);
    logAction('INFO', tf('log_ui_tabcompare_18', 'Klasör çifti favorilere eklendi: {p0} ↔ {p1}', { p0: pair.left_path, p1: pair.right_path }));
    await showAppAlert(t('compare_fav_added_success', '⭐ Klasör çifti favorilere eklendi.'));
}
