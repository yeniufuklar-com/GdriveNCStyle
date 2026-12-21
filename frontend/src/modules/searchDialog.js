import {
    NCSearchStart,
    NCSearchCancel,
    NCSearchCurrent,
    NCSearchClear,
    NCSearchPage,
    NCSearchResolveIDs,
    NCSearchPreviewJob,
    NCSearchStartJob,
    NCSearchHashPreview,
    NCSearchFindDuplicates,
    NCSearchCancelDuplicates,
    NCSearchSelectAllButOne,
    NCSearchAliasesGet,
    NCSearchAliasesSave,
    NCCheckCloudRelay,
} from '../../wailsjs/go/main/App.js';
import { EventsOn } from '../../wailsjs/runtime/runtime.js';
import { showAppConfirm } from './dialogs.js';
import { t, tf } from './i18n.js';
import { getEffectiveMaxSpeedMBps } from './settings.js';
import { compileSearchQuery } from './filterUtils.js';
import { openRelayJobsModal } from './cloudRelayJobs.js';
import {
    setSearchTranslator,
    selectionReduce,
    formatSearchProgress,
    hashStateBadge,
    confirmSummaryText,
    needsHashConfirm,
    hashCostText,
    colFilterHint,
    formatSearchBytes,
    jobScopeFromPreview,
    resultsRootOf,
    searchColumnLayout,
} from './searchCore.js';
import { searchTargetChoices, resolveResultsPanel, targetIsSearchRoot } from './searchEntry.js';

setSearchTranslator(tf);

const ROW_HEIGHT = 24;
const BUFFER_ROWS = 50;
const PAGE_SIZE = 200;
const THROTTLE_MS = 250;
const FILTER_DEBOUNCE_MS = 300;
const MAX_FAILED_DIRS = 200;
const MAX_CONFIRM_ITEMS = 50;

const COLUMNS = [
    { key: 'name', labelKey: 'search_col_name', labelFallback: 'Ad', sortable: true, filterable: true },
    { key: 'path', labelKey: 'search_col_path', labelFallback: 'Tam yol', sortable: true, filterable: true },
    { key: 'size', labelKey: 'search_col_size', labelFallback: 'Boyut', sortable: true, filterable: true },
    { key: 'mtime', labelKey: 'search_col_date', labelFallback: 'Tarih', sortable: true, filterable: true },
    { key: 'ext', labelKey: 'search_col_ext', labelFallback: 'Uzantı', sortable: true, filterable: true },
    { key: 'same', labelKey: 'search_col_same', labelFallback: 'Aynı mı?', sortable: true, filterable: true },
    { key: 'op_state', labelKey: 'search_col_status', labelFallback: 'Durum', sortable: false, filterable: false },
];

const COLUMN_WIDTHS_KEY = 'nc_search_column_widths';

function loadColumnWidths() {
    try {
        const v = JSON.parse(localStorage.getItem(COLUMN_WIDTHS_KEY) || '{}');
        return v && typeof v === 'object' ? v : {};
    } catch {
        return {};
    }
}

function saveColumnWidths(widths) {
    try {
        localStorage.setItem(COLUMN_WIDTHS_KEY, JSON.stringify(widths));
    } catch { /* storage full or blocked: widths last for this session */ }
}

let columnWidths = loadColumnWidths();

// applyColumnLayout sets the grid tracks every header, filter and result
// row uses (CSS variables on the overlay).
function applyColumnLayout(overlay) {
    const el = overlay || (dom && dom.overlay);
    if (!el) {
        return;
    }
    const { template, minWidth } = searchColumnLayout(columnWidths);
    el.style.setProperty('--nc-search-cols', template);
    el.style.setProperty('--nc-search-min-width', `${minWidth}px`);
}

// addColumnResizer puts a drag handle on the header cell's right edge.
// Dragging sets that column's width; a double click restores the default.
function addColumnResizer(th, key, overlay) {
    const handle = document.createElement('div');
    handle.className = 'nc-search-col-resizer';
    handle.title = t('search_col_resize_hint', 'Genişletmek için sürükleyin, varsayılana dönmek için çift tıklayın');
    handle.addEventListener('click', (e) => e.stopPropagation());
    handle.addEventListener('dblclick', (e) => {
        e.stopPropagation();
        delete columnWidths[key];
        saveColumnWidths(columnWidths);
        applyColumnLayout(overlay);
    });
    handle.addEventListener('pointerdown', (e) => {
        if (e.button !== 0) {
            return;
        }
        e.preventDefault();
        e.stopPropagation();
        const startX = e.clientX;
        const startW = th.getBoundingClientRect().width;
        handle.setPointerCapture(e.pointerId);
        handle.classList.add('nc-search-col-resizing');
        const onMove = (ev) => {
            columnWidths[key] = startW + (ev.clientX - startX);
            applyColumnLayout(overlay);
        };
        const onUp = () => {
            handle.removeEventListener('pointermove', onMove);
            handle.removeEventListener('pointerup', onUp);
            handle.removeEventListener('pointercancel', onUp);
            handle.classList.remove('nc-search-col-resizing');
            if (typeof columnWidths[key] === 'number') {
                columnWidths[key] = Math.round(columnWidths[key]);
            }
            saveColumnWidths(columnWidths);
        };
        handle.addEventListener('pointermove', onMove);
        handle.addEventListener('pointerup', onUp);
        handle.addEventListener('pointercancel', onUp);
    });
    th.appendChild(handle);
}

const statusListeners = new Set();
let workerCountProvider = null;

let currentSearch = null;
let currentSource = {
    sourceKind: 'local',
    rootPath: '',
    driveFolderId: '',
    rootDisplay: '',
    panelId: 'left',
    getPanels: null,
    goToPath: null,
};

// Panel the kept results were searched from (null after a page reload).
let resultsPanel = null;

let viewState = {
    sort_col: 'path',
    sort_desc: false,
    col_filters: {
        name: '',
        path: '',
        ext: '',
        size: '',
        mtime: '',
        same: '',
    },
    group_id: 0,
};

let selection = { ids: new Set(), anchor: null };
let cursorIndex = -1;
let totalVisible = 0;
let totalAll = 0;
let visibleBytes = 0;

let pageCache = new Map();
let pendingPages = new Map();
let cacheGeneration = 0;

let cachedAliases = [];
let aliasesLoaded = false;
let windowKeysBound = false;

let hashState = {
    running: false,
    done: 0,
    total: 0,
    bytes: 0,
};

let refreshTimer = null;
let lastRefreshAt = 0;
let toastTimer = null;
let filterDebounceTimer = null;
let previewSeq = 0;

let dom = null;
let confirmState = null;
let aliasModalOpen = false;
let queryValid = false;

export function setSearchWorkerCountProvider(fn) {
    workerCountProvider = typeof fn === 'function' ? fn : null;
}

export function onSearchStatus(cb) {
    if (typeof cb !== 'function') {
        return () => {};
    }
    statusListeners.add(cb);
    // A search kept by the backend across a page reload shows up at once.
    let pending;
    try { pending = NCSearchCurrent(); } catch { pending = null; }
    if (pending) pending.then((v) => {
        if (v && statusListeners.has(cb)) {
            try { cb({ state: v.state || '', matched: Number(v.matched) || 0 }); } catch { /* ignore */ }
        }
    }).catch(() => {});
    return () => {
        statusListeners.delete(cb);
    };
}

function notifyStatus(state, matched) {
    const payload = { state: state || '', matched: Number(matched) || 0 };
    for (const cb of statusListeners) {
        try {
            cb(payload);
        } catch {
            // Ignore listener errors
        }
    }
}

// resetSearchDialogForLanguage drops a closed window's DOM after a language
// change: its labels were written once at build time, so the next open
// rebuilds it in the new language. An open window is left as it is.
export function resetSearchDialogForLanguage() {
    if (!dom || isSearchDialogOpen()) {
        return;
    }
    dom.overlay.remove();
    dom = null;
    // Cached pages are drawn only when fetched: refetch for the new rows.
    invalidatePageCache();
}

export function isSearchDialogOpen() {
    return Boolean(dom && dom.overlay && dom.overlay.style.display !== 'none');
}

function buildSearchView() {
    return {
        sort_col: viewState.sort_col || 'path',
        sort_desc: Boolean(viewState.sort_desc),
        col_filters: {
            name: viewState.col_filters.name || '',
            path: viewState.col_filters.path || '',
            ext: viewState.col_filters.ext || '',
            size: viewState.col_filters.size || '',
            mtime: viewState.col_filters.mtime || '',
            same: viewState.col_filters.same || '',
        },
        group_id: Number(viewState.group_id) || 0,
        only_selected_ids: [],
    };
}

function invalidatePageCache() {
    cacheGeneration += 1;
    pageCache.clear();
    pendingPages.clear();
}

function formatLocalDateTime(iso) {
    if (!iso) {
        return '';
    }
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) {
        return '';
    }
    const pad = (n) => String(n).padStart(2, '0');
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function opStateLabel(opState) {
    switch (opState) {
        case 'queued':
            return t('search_op_queued', 'Kuyrukta');
        case 'copied':
            return t('search_op_copied', 'Kopyalandı');
        case 'moved':
            return t('search_op_moved', 'Taşındı');
        case 'deleted':
            return t('search_op_deleted', 'Silindi');
        case 'failed':
            return t('search_op_failed', 'Hata');
        default:
            return '';
    }
}

function getParentDir(fullPath, kind) {
    if (!fullPath) {
        return currentSource.rootPath || '';
    }
    const sep = kind === 'local' && fullPath.includes('\\') ? '\\' : '/';
    let p = fullPath;
    if (p.length > 1 && p.endsWith(sep)) {
        p = p.slice(0, -1);
    }
    const idx = p.lastIndexOf(sep);
    if (idx < 0) {
        return currentSource.rootPath || '';
    }
    if (idx === 0) {
        return sep;
    }
    if (sep === '\\' && idx === 2 && p[1] === ':') {
        return p.slice(0, 3);
    }
    return p.slice(0, idx);
}

function showStatusMessage(msg, isError = false, durationMs = 4000) {
    if (!dom) {
        return;
    }
    if (toastTimer) {
        clearTimeout(toastTimer);
        toastTimer = null;
    }
    dom.statusNotice.textContent = msg || '';
    dom.statusNotice.classList.toggle('nc-search-notice-error', Boolean(isError));
    dom.statusNotice.style.display = msg ? '' : 'none';
    if (msg && durationMs > 0) {
        toastTimer = setTimeout(() => {
            if (dom) {
                dom.statusNotice.textContent = '';
                dom.statusNotice.style.display = 'none';
            }
        }, durationMs);
    }
}

function queryErrorText(err) {
    if (!err) {
        return '';
    }
    switch (err.code) {
        case 'empty':
            return t('search_err_empty', 'Arama deseni girin');
        case 'alias_cycle':
            return t('search_err_alias_cycle', 'Rumuz döngüsü tespit edildi');
        case 'alias_depth':
            return t('search_err_alias_depth', 'Rumuz derinliği çok fazla');
        case 'unclosed_quote':
            return t('search_err_unclosed_quote', 'Kapatılmamış tırnak işareti');
        default:
            return err.message || t('search_err_invalid_query', 'Geçersiz arama sorgusu');
    }
}

function validateQueryInput() {
    if (!dom) {
        return false;
    }
    const raw = dom.queryInput.value || '';
    const trimmed = raw.trim();
    if (!trimmed) {
        queryValid = false;
        dom.queryInput.classList.remove('nc-search-input-error');
        dom.queryError.textContent = '';
        dom.startBtn.disabled = true;
        return false;
    }
    try {
        compileSearchQuery(raw, cachedAliases);
        queryValid = true;
        dom.queryInput.classList.remove('nc-search-input-error');
        dom.queryError.textContent = '';
        dom.startBtn.disabled = false;
        return true;
    } catch (err) {
        queryValid = false;
        dom.queryInput.classList.add('nc-search-input-error');
        dom.queryError.textContent = queryErrorText(err);
        dom.startBtn.disabled = true;
        return false;
    }
}

function getRowAt(index) {
    if (index < 0) {
        return null;
    }
    const offset = Math.floor(index / PAGE_SIZE) * PAGE_SIZE;
    const page = pageCache.get(offset);
    if (!page) {
        return null;
    }
    return page[index - offset] || null;
}

function findCachedIndexById(id) {
    if (id === null || id === undefined) {
        return -1;
    }
    for (const [offset, rows] of pageCache.entries()) {
        for (let i = 0; i < rows.length; i += 1) {
            if (rows[i] && rows[i].id === id) {
                return offset + i;
            }
        }
    }
    return -1;
}

function computeVisibleRange() {
    if (!dom) {
        return { start: 0, end: 0 };
    }
    const scrollEl = dom.tableWrap;
    const headHeight = dom.thead.offsetHeight || 0;
    const bodyHeight = Math.max(ROW_HEIGHT, scrollEl.clientHeight - headHeight);
    const scrollTop = Math.max(0, scrollEl.scrollTop);
    const firstVis = Math.floor(scrollTop / ROW_HEIGHT);
    const lastVis = Math.ceil((scrollTop + bodyHeight) / ROW_HEIGHT);
    const start = Math.max(0, firstVis - BUFFER_ROWS);
    const end = Math.min(totalVisible, lastVis + BUFFER_ROWS);
    return { start, end };
}

// markBadFilters outlines column filters the backend could not parse; such a
// view lists nothing, so the reason must be visible.
function markBadFilters(bad) {
    if (!dom || !dom.filterInputs) {
        return;
    }
    for (const [key, input] of Object.entries(dom.filterInputs)) {
        input.classList.toggle('nc-search-input-error', bad.includes(key));
    }
}

function ensurePage(offset) {
    if (!currentSearch || !currentSearch.id) {
        return Promise.resolve();
    }
    if (pageCache.has(offset)) {
        return Promise.resolve();
    }
    if (pendingPages.has(offset)) {
        return pendingPages.get(offset);
    }
    const gen = cacheGeneration;
    const reqView = buildSearchView();
    const p = NCSearchPage(reqView, offset, PAGE_SIZE)
        .then((res) => {
            if (gen !== cacheGeneration) {
                return;
            }
            const rows = Array.isArray(res?.rows) ? res.rows : [];
            pageCache.set(offset, rows);
            markBadFilters(Array.isArray(res?.bad_filters) ? res.bad_filters : []);
            const nextVisible = Number(res?.total_visible ?? 0);
            const nextAll = Number(res?.total_all ?? 0);
            const nextBytes = Number(res?.visible_bytes ?? 0);
            totalVisible = Number.isFinite(nextVisible) ? nextVisible : 0;
            totalAll = Number.isFinite(nextAll) ? nextAll : 0;
            visibleBytes = Number.isFinite(nextBytes) ? nextBytes : 0;
            if (cursorIndex >= totalVisible) {
                cursorIndex = totalVisible > 0 ? totalVisible - 1 : -1;
            }
        })
        .catch((err) => {
            if (gen === cacheGeneration) {
                showStatusMessage(String(err?.message || err || t('search_page_error', 'Sonuçlar yüklenemedi')), true);
            }
        })
        .finally(() => {
            pendingPages.delete(offset);
            if (gen === cacheGeneration && isSearchDialogOpen()) {
                renderStats();
                renderVirtualRows();
                updateToolbarStates();
            }
        });
    pendingPages.set(offset, p);
    return p;
}

function fetchVisiblePages() {
    if (!currentSearch || !currentSearch.id) {
        totalVisible = 0;
        totalAll = 0;
        visibleBytes = 0;
        renderStats();
        renderVirtualRows();
        updateToolbarStates();
        return Promise.resolve();
    }
    const { start, end } = computeVisibleRange();
    const firstPage = Math.floor(start / PAGE_SIZE) * PAGE_SIZE;
    const lastPage = Math.floor(Math.max(start, end - 1) / PAGE_SIZE) * PAGE_SIZE;
    const promises = [ensurePage(firstPage)];
    for (let off = firstPage + PAGE_SIZE; off <= lastPage; off += PAGE_SIZE) {
        promises.push(ensurePage(off));
    }
    return Promise.all(promises);
}

function reloadFromTop() {
    invalidatePageCache();
    if (dom) {
        dom.tableWrap.scrollTop = 0;
    }
    cursorIndex = -1;
    fetchVisiblePages();
}

function schedulePageRefresh() {
    if (!isSearchDialogOpen()) {
        return;
    }
    const now = Date.now();
    const elapsed = now - lastRefreshAt;
    const run = () => {
        refreshTimer = null;
        lastRefreshAt = Date.now();
        invalidatePageCache();
        fetchVisiblePages();
    };
    if (elapsed >= THROTTLE_MS && !refreshTimer) {
        run();
    } else if (!refreshTimer) {
        refreshTimer = setTimeout(run, Math.max(0, THROTTLE_MS - elapsed));
    }
}

function renderProgress() {
    if (!dom) {
        return;
    }
    const view = currentSearch;
    if (!view) {
        dom.progressText.textContent = '';
        dom.failedDetails.style.display = 'none';
        dom.failedList.textContent = '';
        dom.stopBtn.style.display = 'none';
        dom.stopBtn.disabled = true;
        return;
    }

    let text = formatSearchProgress(view);
    if (view.state === 'error' && view.error) {
        text = text ? `${text} (${view.error})` : String(view.error);
    }
    const res = resultsRootOf(view, currentSource);
    if (res && res.differs) {
        const note = tf('search_results_from', 'Listelenen sonuçlar: {root} (burada aramak için Ara)', { root: res.display });
        text = text ? `${text} · ${note}` : note;
    }
    dom.progressText.textContent = text;

    const isRunning = view.state === 'running';
    dom.stopBtn.style.display = isRunning ? '' : 'none';
    dom.stopBtn.disabled = !isRunning;

    const failedDirs = Array.isArray(view.failed_dirs) ? view.failed_dirs : [];
    if (failedDirs.length > 0) {
        dom.failedSummary.textContent = tf('search_failed_dirs_summary', 'okunamadı ({n})', { n: failedDirs.length });
        dom.failedList.textContent = '';
        const limit = Math.min(failedDirs.length, MAX_FAILED_DIRS);
        for (let i = 0; i < limit; i += 1) {
            const d = failedDirs[i];
            const li = document.createElement('li');
            li.textContent = `${d.rel_path || ''} — ${d.message || ''}`;
            dom.failedList.appendChild(li);
        }
        if (failedDirs.length > MAX_FAILED_DIRS) {
            const more = document.createElement('li');
            more.className = 'nc-search-failed-more';
            more.textContent = tf('search_failed_dirs_more', '… ve {n} klasör daha', {
                n: failedDirs.length - MAX_FAILED_DIRS,
            });
            dom.failedList.appendChild(more);
        }
        dom.failedDetails.style.display = '';
    } else {
        dom.failedDetails.style.display = 'none';
        dom.failedDetails.open = false;
        dom.failedList.textContent = '';
    }
}

function renderStats() {
    if (!dom) {
        return;
    }
    dom.statsText.textContent = tf('search_stats', 'Seçili: {selected} · Görünen: {visible} ({size})', {
        selected: selection.ids.size,
        visible: totalVisible,
        size: formatSearchBytes(visibleBytes),
    });
}

function updateToolbarStates() {
    if (!dom) {
        return;
    }
    const hasSearch = Boolean(currentSearch && currentSearch.id);
    const hasItems = hasSearch && (totalVisible > 0 || selection.ids.size > 0);
    const isRunning = currentSearch?.state === 'running';

    dom.clearBtn.disabled = !hasSearch;
    dom.copyBtn.disabled = !hasItems;
    dom.moveBtn.disabled = !hasItems;
    dom.deleteBtn.disabled = !hasItems;
    dom.selectDupsBtn.disabled = !hasSearch || totalAll === 0;

    if (hashState.running) {
        dom.findDupsBtn.disabled = false;
        dom.findDupsBtn.textContent = tf('search_btn_stop_dups', 'Durdur ({done}/{total})', {
            done: hashState.done,
            total: hashState.total,
        });
        dom.findDupsBtn.classList.add('nc-search-btn-active');
    } else {
        dom.findDupsBtn.disabled = !hasSearch || isRunning || totalAll === 0;
        dom.findDupsBtn.textContent = t('search_btn_find_dups', '🟰 Aynıları bul');
        dom.findDupsBtn.classList.remove('nc-search-btn-active');
    }

    if (viewState.group_id > 0) {
        dom.groupChip.style.display = '';
        dom.groupChip.textContent = tf('search_group_chip', 'Grup {id} ×', { id: viewState.group_id });
    } else {
        dom.groupChip.style.display = 'none';
        dom.groupChip.textContent = '';
    }
}

function renderSortIndicators() {
    if (!dom) {
        return;
    }
    const activeCol = viewState.sort_col || 'path';
    for (const col of COLUMNS) {
        const ind = dom.sortIndicators[col.key];
        if (!ind) {
            continue;
        }
        if (col.sortable && activeCol === col.key) {
            ind.textContent = viewState.sort_desc ? ' ▼' : ' ▲';
        } else {
            ind.textContent = '';
        }
    }
}

function createRowElement(idx, item) {
    const row = document.createElement('div');
    row.className = 'nc-search-row';
    row.style.top = `${idx * ROW_HEIGHT}px`;
    row.dataset.index = String(idx);
    row.dataset.id = String(item.id);

    if (item.op_state === 'moved' || item.op_state === 'deleted') {
        row.classList.add('nc-search-row-done');
    }
    if (selection.ids.has(item.id)) {
        row.classList.add('nc-search-row-selected');
    }
    if (idx === cursorIndex) {
        row.classList.add('nc-search-row-cursor');
    }

    const nameCell = document.createElement('div');
    nameCell.className = 'nc-search-cell nc-search-col-name';
    const displayName = item.is_dir ? `📁 ${item.name || ''}` : (item.name || '');
    nameCell.textContent = displayName;
    nameCell.title = item.name || '';

    const pathCell = document.createElement('div');
    pathCell.className = 'nc-search-cell nc-search-col-path';
    pathCell.textContent = item.full_path || '';
    pathCell.title = item.full_path || '';

    const sizeCell = document.createElement('div');
    sizeCell.className = 'nc-search-cell nc-search-col-size';
    sizeCell.textContent = item.is_dir ? '' : formatSearchBytes(item.size);

    const dateCell = document.createElement('div');
    dateCell.className = 'nc-search-cell nc-search-col-mtime';
    dateCell.textContent = formatLocalDateTime(item.mtime);

    const extCell = document.createElement('div');
    extCell.className = 'nc-search-cell nc-search-col-ext';
    extCell.textContent = item.ext || '';

    const sameCell = document.createElement('div');
    sameCell.className = 'nc-search-cell nc-search-col-same';
    const badge = hashStateBadge(item);
    if (badge.text) {
        const span = document.createElement('span');
        span.className = badge.cls;
        if (item.hash_state === 'same' && item.group_id > 0) {
            span.classList.add('nc-search-group-badge');
        }
        span.title = badge.title || '';
        span.textContent = badge.text;
        span.addEventListener('click', (e) => {
            if (item.hash_state === 'same' && item.group_id > 0) {
                e.stopPropagation();
                viewState.group_id = viewState.group_id === item.group_id ? 0 : item.group_id;
                updateToolbarStates();
                reloadFromTop();
            }
        });
        sameCell.appendChild(span);
    }

    const opCell = document.createElement('div');
    opCell.className = 'nc-search-cell nc-search-col-op';
    opCell.textContent = opStateLabel(item.op_state);

    row.append(nameCell, pathCell, sizeCell, dateCell, extCell, sameCell, opCell);

    row.addEventListener('click', (e) => handleRowClick(e, idx, item));
    row.addEventListener('dblclick', (e) => {
        e.preventDefault();
        e.stopPropagation();
        navigateToItem(item);
    });

    return row;
}

function renderVirtualRows() {
    if (!dom) {
        return;
    }
    dom.viewport.style.height = `${totalVisible * ROW_HEIGHT}px`;
    dom.viewport.textContent = '';

    if (totalVisible === 0) {
        return;
    }

    const { start, end } = computeVisibleRange();
    const frag = document.createDocumentFragment();
    for (let idx = start; idx < end; idx += 1) {
        const item = getRowAt(idx);
        if (!item) {
            continue;
        }
        frag.appendChild(createRowElement(idx, item));
    }
    dom.viewport.appendChild(frag);
}

function handleRowClick(e, idx, item) {
    cursorIndex = idx;
    if (dom.viewportWrap) {
        dom.viewportWrap.focus({ preventScroll: true });
    }
    if (e.shiftKey) {
        let rangeIds = [item.id];
        if (selection.anchor !== null) {
            const anchorIdx = findCachedIndexById(selection.anchor);
            if (anchorIdx !== -1) {
                const lo = Math.min(anchorIdx, idx);
                const hi = Math.max(anchorIdx, idx);
                const collected = [];
                for (let i = lo; i <= hi; i += 1) {
                    const row = getRowAt(i);
                    if (row) {
                        collected.push(row.id);
                    }
                }
                if (!collected.includes(item.id)) {
                    collected.push(item.id);
                }
                rangeIds = collected;
            }
        }
        selection = selectionReduce(selection, { type: 'shiftClick', id: item.id, rangeIds });
    } else if (e.ctrlKey || e.metaKey) {
        selection = selectionReduce(selection, { type: 'ctrlClick', id: item.id });
    } else {
        selection = selectionReduce(selection, { type: 'click', id: item.id });
    }
    renderStats();
    renderVirtualRows();
}

function navigateToItem(item) {
    if (!item || typeof currentSource.goToPath !== 'function') {
        return;
    }
    // The row belongs to the kept search, which may be on another source
    // than the panel the window was last opened from.
    const res = resultsRootOf(currentSearch, currentSource);
    const kind = res ? res.kind : currentSource.sourceKind;
    const dirPath = getParentDir(item.full_path, kind);
    currentSource.goToPath(kind, dirPath, item.name || '');
    closeSearchDialog();
}

function ensureRowVisible(idx) {
    if (!dom || idx < 0) {
        return;
    }
    const scrollEl = dom.tableWrap;
    const headHeight = dom.thead.offsetHeight || 0;
    const bodyHeight = Math.max(ROW_HEIGHT, scrollEl.clientHeight - headHeight);
    const rowTop = idx * ROW_HEIGHT;
    const rowBottom = rowTop + ROW_HEIGHT;
    if (rowTop < scrollEl.scrollTop) {
        scrollEl.scrollTop = rowTop;
    } else if (rowBottom > scrollEl.scrollTop + bodyHeight) {
        scrollEl.scrollTop = rowBottom - bodyHeight;
    }
}

function moveCursor(nextIdx) {
    if (totalVisible <= 0) {
        return;
    }
    const clamped = Math.max(0, Math.min(totalVisible - 1, nextIdx));
    cursorIndex = clamped;
    ensureRowVisible(clamped);
    fetchVisiblePages();
    renderVirtualRows();
}

async function loadAliases() {
    try {
        const list = await NCSearchAliasesGet();
        cachedAliases = Array.isArray(list) ? list : [];
        aliasesLoaded = true;
    } catch (err) {
        cachedAliases = [];
        showStatusMessage(String(err?.message || err || t('search_aliases_load_err', 'Rumuzlar yüklenemedi')), true);
    }
    renderAliasMenu();
    validateQueryInput();
}

function renderAliasMenu() {
    if (!dom) {
        return;
    }
    dom.aliasMenu.textContent = '';
    for (const alias of cachedAliases) {
        if (!alias || !alias.name) {
            continue;
        }
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'nc-search-dropdown-item';
        const pats = Array.isArray(alias.patterns) ? alias.patterns.join(', ') : '';
        const preview = pats.length > 36 ? `${pats.slice(0, 35)}…` : pats;
        btn.textContent = preview ? `${alias.name} — ${preview}` : alias.name;
        btn.addEventListener('click', (e) => {
            e.stopPropagation();
            const cur = dom.queryInput.value || '';
            const trimmed = cur.trim();
            if (!trimmed) {
                dom.queryInput.value = alias.name;
            } else if (trimmed.endsWith(',')) {
                dom.queryInput.value = `${cur} ${alias.name}`;
            } else {
                dom.queryInput.value = `${cur}, ${alias.name}`;
            }
            closeDropdowns();
            validateQueryInput();
            dom.queryInput.focus();
        });
        dom.aliasMenu.appendChild(btn);
    }

    const sep = document.createElement('div');
    sep.className = 'nc-search-dropdown-sep';
    dom.aliasMenu.appendChild(sep);

    const editBtn = document.createElement('button');
    editBtn.type = 'button';
    editBtn.className = 'nc-search-dropdown-item nc-search-dropdown-edit';
    editBtn.textContent = t('search_aliases_edit', 'Rumuzları düzenle…');
    editBtn.addEventListener('click', (e) => {
        e.stopPropagation();
        closeDropdowns();
        openAliasModal();
    });
    dom.aliasMenu.appendChild(editBtn);
}

function closeDropdowns() {
    if (!dom) {
        return;
    }
    dom.aliasMenu.style.display = 'none';
    dom.selectDupsMenu.style.display = 'none';
}

async function startSearch() {
    if (!validateQueryInput()) {
        return;
    }
    const query = dom.queryInput.value.trim();
    const includeDirs = Boolean(dom.includeDirsCheck.checked);

    selection = selectionReduce(selection, { type: 'clear' });
    viewState.group_id = 0;
    hashState = { running: false, done: 0, total: 0, bytes: 0 };
    cursorIndex = -1;
    totalVisible = 0;
    totalAll = 0;
    visibleBytes = 0;
    invalidatePageCache();
    renderStats();
    renderVirtualRows();
    updateToolbarStates();
    showStatusMessage('');

    try {
        const view = await NCSearchStart({
            source_kind: currentSource.sourceKind || 'local',
            root_path: currentSource.rootPath || '',
            drive_folder_id: currentSource.driveFolderId || '',
            query,
            aliases: [],
            include_dirs: includeDirs,
        });
        currentSearch = view;
        resultsPanel = currentSource.panelId;
        renderProgress();
        updateToolbarStates();
        notifyStatus(view?.state || 'running', view?.matched ?? 0);
        fetchVisiblePages();
    } catch (err) {
        showStatusMessage(String(err?.message || err || t('search_start_error', 'Arama başlatılamadı')), true);
    }
}

async function cancelSearch() {
    try {
        await NCSearchCancel();
    } catch (err) {
        showStatusMessage(String(err?.message || err || t('search_cancel_error', 'Arama durdurulamadı')), true);
    }
}

function getOperationScope() {
    if (selection.ids.size > 0) {
        return { ids: Array.from(selection.ids), view: null };
    }
    return { ids: [], view: buildSearchView() };
}

async function handleFindDuplicates() {
    if (!currentSearch || !currentSearch.id) {
        return;
    }
    if (hashState.running) {
        try {
            await NCSearchCancelDuplicates();
        } catch (err) {
            showStatusMessage(String(err?.message || err || t('search_hash_cancel_error', 'Karşılaştırma durdurulamadı')), true);
        }
        return;
    }
    if (currentSearch.state === 'running') {
        return;
    }
    const { ids, view } = getOperationScope();
    try {
        const preview = await NCSearchHashPreview(currentSearch.id, ids, view);
        if (!preview || (preview.candidates ?? 0) === 0) {
            showStatusMessage(t('search_no_dup_candidates', 'Karşılaştırılacak aynı ad ve boyutta dosya yok'));
            return;
        }
        if (needsHashConfirm(preview)) {
            const ok = await showAppConfirm(
                hashCostText(preview),
                t('search_find_dups_title', 'Aynıları bul')
            );
            if (!ok) {
                return;
            }
        }
        hashState = {
            running: true,
            done: 0,
            total: preview.candidates || 0,
            bytes: 0,
        };
        updateToolbarStates();
        await NCSearchFindDuplicates(currentSearch.id, ids, view);
    } catch (err) {
        hashState.running = false;
        updateToolbarStates();
        showStatusMessage(String(err?.message || err || t('search_hash_error', 'Aynıları bulma başlatılamadı')), true);
    }
}

async function handleSelectAllButOne(keep) {
    closeDropdowns();
    if (!currentSearch || !currentSearch.id) {
        return;
    }
    const groupIds = viewState.group_id ? [viewState.group_id] : [];
    try {
        const ids = await NCSearchSelectAllButOne(currentSearch.id, groupIds, keep);
        if (!Array.isArray(ids) || ids.length === 0) {
            showStatusMessage(t('search_run_dups_first', 'Önce Aynıları bul'));
            return;
        }
        selection = selectionReduce(selection, { type: 'setAll', ids });
        renderStats();
        renderVirtualRows();
    } catch (err) {
        showStatusMessage(String(err?.message || err || t('search_select_dups_error', 'Grup seçimi yapılamadı')), true);
    }
}

function buildJobRequest(op, target, layout, conflict, scope = null, forceLocal = false) {
    const { ids, view } = scope || getOperationScope();
    const workers = workerCountProvider ? (Number(workerCountProvider()) || 6) : 6;
    const maxSpeed = Number(getEffectiveMaxSpeedMBps?.()) || 0;
    return {
        search_id: currentSearch.id,
        op,
        ids,
        view,
        layout: op === 'delete' ? 'keep_tree' : layout,
        conflict: op === 'delete' ? 'skip' : conflict,
        target_kind: target?.kind || '',
        target_path: target?.path || '',
        target_drive_folder_id: target?.driveFolderId || '',
        worker_count: workers,
        max_speed_mbps: maxSpeed,
        force_local: Boolean(forceLocal),
    };
}

function closeConfirmDialog() {
    if (!dom) {
        return;
    }
    previewSeq += 1;
    confirmState = null;
    dom.confirmOverlay.style.display = 'none';
}

async function refreshConfirmPreview() {
    if (!confirmState || !dom) {
        return;
    }
    const seq = ++previewSeq;
    const { op, target, layout, conflict } = confirmState;
    dom.confirmBtn.disabled = true;
    dom.confirmError.textContent = '';
    dom.confirmSummary.textContent = t('search_preview_loading', 'Önizleme hazırlanıyor…');
    dom.confirmList.textContent = '';

    try {
        const req = buildJobRequest(op, target, layout, conflict);
        const preview = await NCSearchPreviewJob(req);
        if (seq !== previewSeq || !confirmState) {
            return;
        }
        confirmState.preview = preview;
        renderConfirmPreview(preview, op, layout);
    } catch (err) {
        if (seq !== previewSeq || !confirmState) {
            return;
        }
        dom.confirmSummary.textContent = '';
        dom.confirmError.textContent = String(err?.message || err || t('search_preview_error', 'Önizleme alınamadı'));
        dom.confirmBtn.disabled = true;
    }
}

function renderConfirmPreview(preview, op, layout) {
    if (!dom || !preview) {
        return;
    }
    dom.confirmSummary.textContent = '';
    if (op !== 'delete' && layout === 'keep_tree' && confirmState
        && targetIsSearchRoot(confirmState.target, currentSearch && currentSearch.root)) {
        const warn = document.createElement('div');
        warn.className = 'nc-search-confirm-warning';
        warn.textContent = t('search_target_is_root', 'Hedef, arama klasörünün kendisi; klasör yapısı korunurken dosyalar zaten orada.');
        dom.confirmSummary.appendChild(warn);
    }
    const summaryText = confirmSummaryText(preview, op, layout);
    const lines = summaryText.split('\n').filter(Boolean);
    for (const line of lines) {
        const div = document.createElement('div');
        div.textContent = line;
        dom.confirmSummary.appendChild(div);
    }

    dom.confirmList.textContent = '';
    const items = Array.isArray(preview.items) ? preview.items : [];
    const shown = items.slice(0, MAX_CONFIRM_ITEMS);
    for (const item of shown) {
        const row = document.createElement('div');
        row.className = 'nc-diff-dlg-row';
        row.textContent = item.rel_path || item.full_path || item.name || '';
        row.title = row.textContent;
        dom.confirmList.appendChild(row);
    }

    const totalCount = Math.max(items.length, (preview.files ?? 0) + (preview.dirs ?? 0));
    const remaining = totalCount - shown.length;
    if (remaining > 0) {
        const more = document.createElement('div');
        more.className = 'nc-diff-dlg-more';
        more.textContent = tf('search_confirm_more', 've {n} öğe daha', { n: remaining });
        dom.confirmList.appendChild(more);
    }

    const hasWork = (preview.files ?? 0) + (preview.dirs ?? 0) > 0 || items.length > 0;
    dom.confirmBtn.disabled = !hasWork;
    if (op === 'delete' && preview.permanent_delete) {
        dom.confirmBtn.classList.add('btn-danger');
    } else {
        dom.confirmBtn.classList.remove('btn-danger');
    }
}

// renderTargetChoices offers both panels' folders as the copy/move target;
// a panel with no folder open is shown but cannot be picked.
function renderTargetChoices(choices) {
    dom.confirmTarget.textContent = '';
    if (!choices) {
        return;
    }
    const label = document.createElement('span');
    label.className = 'nc-search-target-label';
    label.textContent = t('search_target_label', 'Hedef:');
    dom.confirmTarget.appendChild(label);
    for (const opt of choices.options) {
        const row = document.createElement('label');
        row.className = 'nc-diff-dlg-cat nc-search-target-choice';
        const radio = document.createElement('input');
        radio.type = 'radio';
        radio.name = 'nc-search-target';
        radio.value = opt.panel;
        radio.checked = opt.panel === choices.defaultPanel;
        radio.disabled = !opt.target;
        radio.addEventListener('change', () => {
            if (!confirmState || !radio.checked) {
                return;
            }
            confirmState.target = opt.target;
            refreshConfirmRelayCheck();
            refreshConfirmPreview();
        });
        const text = document.createElement('span');
        const where = opt.target
            ? (opt.target.display || opt.target.path || '')
            : t('search_target_no_folder', '(klasör açık değil)');
        text.textContent = opt.panel === 'left'
            ? tf('search_target_left', 'Sol panel: {path}', { path: where })
            : tf('search_target_right', 'Sağ panel: {path}', { path: where });
        text.title = text.textContent;
        row.append(radio, text);
        dom.confirmTarget.appendChild(row);
    }
}

function openConfirmJobDialog(op) {
    if (!currentSearch || !currentSearch.id) {
        return;
    }
    if (totalVisible === 0 && selection.ids.size === 0) {
        return;
    }
    let target = null;
    let targetChoices = null;
    if (op !== 'delete') {
        const panels = typeof currentSource.getPanels === 'function' ? currentSource.getPanels() : null;
        const fromPanel = resolveResultsPanel(resultsPanel, panels, currentSearch.root, currentSource.panelId);
        targetChoices = searchTargetChoices(panels, fromPanel);
        if (!targetChoices.defaultPanel) {
            const msg = fromPanel === 'right'
                ? t('search_no_target_left', 'Kopyalamak veya taşımak için sol panelde bir hedef klasör açın.')
                : t('search_no_target_right', 'Kopyalamak veya taşımak için sağ panelde bir hedef klasör açın.');
            showStatusMessage(msg, true);
            return;
        }
        target = targetChoices.options.find(o => o.panel === targetChoices.defaultPanel).target;
    }

    confirmState = {
        op,
        target,
        layout: 'keep_tree',
        conflict: 'smart_skip',
        preview: null,
        relayUnavailableForceLocal: false,
    };

    if (op === 'copy') {
        dom.confirmTitle.textContent = t('search_op_copy_title', 'Kopyala');
    } else if (op === 'move') {
        dom.confirmTitle.textContent = t('search_op_move_title', 'Taşı');
    } else {
        dom.confirmTitle.textContent = t('search_op_delete_title', 'Sil');
    }

    renderTargetChoices(targetChoices);

    dom.confirmOptions.style.display = op === 'delete' ? 'none' : '';
    dom.layoutKeepRadio.checked = true;
    dom.layoutFlattenRadio.checked = false;
    dom.conflictSelect.value = 'smart_skip';
    dom.confirmBtn.classList.remove('btn-danger');
    dom.confirmError.textContent = '';
    dom.confirmRelayBox.style.display = 'none';
    dom.confirmRelayLocalCb.checked = false;
    dom.confirmOverlay.style.display = 'flex';

    refreshConfirmRelayCheck();
    refreshConfirmPreview();
}

let relayCheckSeq = 0;

async function refreshConfirmRelayCheck() {
    if (!dom || !confirmState || confirmState.op === 'delete' || !currentSearch || !currentSearch.root) {
        if (dom && dom.confirmRelayBox) {
            dom.confirmRelayBox.style.display = 'none';
        }
        return;
    }
    const seq = ++relayCheckSeq;
    const srcKind = currentSearch.root.source_kind || '';
    const tgtKind = confirmState.target?.kind || '';
    dom.confirmRelayBox.style.display = 'none';
    dom.confirmRelayLocalCb.checked = false;
    confirmState.relayUnavailableForceLocal = false;
    if (!srcKind || !tgtKind) {
        return;
    }
    try {
        const rc = await NCCheckCloudRelay(srcKind, tgtKind);
        if (seq !== relayCheckSeq || !confirmState) {
            return;
        }
        if (!rc || !rc.enabled || !rc.eligible || rc.provider !== 'relay_server') {
            return;
        }
        dom.confirmRelayBox.style.display = '';
        if (rc.available) {
            confirmState.relayUnavailableForceLocal = false;
            dom.confirmRelayBox.style.background = 'rgba(37,99,235,0.08)';
            dom.confirmRelayBox.style.borderColor = 'rgba(37,99,235,0.35)';
            dom.confirmRelayMsg.textContent = `⚡ ${t('settings_cloudrelay_provider_relay_server', 'GDriveTools Cloud Relay Server (24/7)')}${rc.version ? ' — ' + rc.version : ''}`;
            dom.confirmRelayLocalLabel.style.display = 'flex';
            dom.confirmRelayLocalCb.checked = false;
        } else {
            confirmState.relayUnavailableForceLocal = true;
            dom.confirmRelayBox.style.background = 'rgba(217,119,6,0.10)';
            dom.confirmRelayBox.style.borderColor = 'rgba(217,119,6,0.45)';
            const reason = rc.error || t('nc_relay_err_unknown', 'Bilinmeyen bağlantı hatası');
            dom.confirmRelayMsg.textContent = `⚠️ ${t('settings_cloudrelay_badge_err', 'Bağlantı Hatası')}: ${reason}`;
            dom.confirmRelayLocalLabel.style.display = 'none';
            dom.confirmRelayLocalCb.checked = true;
        }
    } catch {
        // Ignore precheck failure; backend handles normal path.
    }
}

async function submitConfirmJob() {
    if (!confirmState || !currentSearch || !currentSearch.id) {
        return;
    }
    const { op, target, layout, conflict, relayUnavailableForceLocal } = confirmState;
    const forceLocal = Boolean(relayUnavailableForceLocal || (dom.confirmRelayLocalCb && dom.confirmRelayLocalCb.checked));
    dom.confirmBtn.disabled = true;
    dom.confirmError.textContent = '';
    try {
        // Start with exactly what the preview showed (see jobScopeFromPreview).
        const scope = jobScopeFromPreview(confirmState.preview);
        if (!scope) {
            throw new Error(t('search_job_start_error', 'İş başlatılamadı'));
        }
        const req = buildJobRequest(op, target, layout, conflict, scope, forceLocal);
        const ids = await NCSearchStartJob(req);
        closeConfirmDialog();
        showStatusMessage(t('search_job_queued', 'İş kuyruğa eklendi'));
        if (Array.isArray(ids) && ids.some((id) => typeof id === 'string' && id.startsWith('relay:'))) {
            openRelayJobsModal();
        }
    } catch (err) {
        dom.confirmError.textContent = String(err?.message || err || t('search_job_start_error', 'İş başlatılamadı'));
        dom.confirmBtn.disabled = false;
    }
}

function addAliasRow(name = '', patterns = '') {
    const tr = document.createElement('tr');
    const tdName = document.createElement('td');
    const nameIn = document.createElement('input');
    nameIn.type = 'text';
    nameIn.className = 'nc-search-alias-name';
    nameIn.placeholder = t('search_alias_name_ph', 'Rumuz adı');
    nameIn.value = name;
    tdName.appendChild(nameIn);

    const tdPat = document.createElement('td');
    const patIn = document.createElement('input');
    patIn.type = 'text';
    patIn.className = 'nc-search-alias-patterns';
    patIn.placeholder = t('search_alias_patterns_ph', '*.jpg, *.png');
    patIn.value = patterns;
    tdPat.appendChild(patIn);

    const tdDel = document.createElement('td');
    const delBtn = document.createElement('button');
    delBtn.type = 'button';
    delBtn.className = 'nc-search-alias-del';
    delBtn.title = t('search_alias_delete', 'Sil');
    delBtn.textContent = '🗑';
    delBtn.addEventListener('click', () => {
        tr.remove();
    });
    tdDel.appendChild(delBtn);

    tr.append(tdName, tdPat, tdDel);
    dom.aliasTableBody.appendChild(tr);
    return nameIn;
}

async function openAliasModal() {
    if (!dom) {
        return;
    }
    aliasModalOpen = true;
    dom.aliasError.textContent = '';
    dom.aliasTableBody.textContent = '';
    if (!aliasesLoaded) {
        await loadAliases();
    }
    for (const a of cachedAliases) {
        const pats = Array.isArray(a.patterns) ? a.patterns.join(', ') : '';
        addAliasRow(a.name || '', pats);
    }
    if (cachedAliases.length === 0) {
        addAliasRow('', '');
    }
    dom.aliasOverlay.style.display = 'flex';
}

function closeAliasModal() {
    if (!dom) {
        return;
    }
    aliasModalOpen = false;
    dom.aliasOverlay.style.display = 'none';
}

async function saveAliasModal() {
    if (!dom) {
        return;
    }
    const rows = Array.from(dom.aliasTableBody.querySelectorAll('tr'));
    const list = [];
    for (const tr of rows) {
        const name = (tr.querySelector('.nc-search-alias-name')?.value || '').trim();
        const rawPats = tr.querySelector('.nc-search-alias-patterns')?.value || '';
        const patterns = rawPats
            .split(',')
            .map((s) => s.trim())
            .filter(Boolean);
        if (!name && patterns.length === 0) {
            continue;
        }
        list.push({ name, patterns });
    }
    dom.aliasError.textContent = '';
    dom.aliasSaveBtn.disabled = true;
    try {
        await NCSearchAliasesSave(list);
        await loadAliases();
        closeAliasModal();
    } catch (err) {
        dom.aliasError.textContent = String(err?.message || err || t('search_aliases_save_err', 'Rumuzlar kaydedilemedi'));
    } finally {
        dom.aliasSaveBtn.disabled = false;
    }
}

export function closeSearchDialog() {
    if (!dom) {
        return;
    }
    closeDropdowns();
    closeConfirmDialog();
    closeAliasModal();
    dom.overlay.style.display = 'none';
}

function isEditableTarget(el) {
    if (!el || !el.tagName) {
        return false;
    }
    const tag = el.tagName.toUpperCase();
    return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT';
}

async function handleOverlayKeydown(e) {
    if (!isSearchDialogOpen()) {
        return;
    }
    // An app dialog (showAppConfirm) above the window owns the keyboard.
    const appDlg = document.getElementById('app-dialog-modal');
    if (appDlg && appDlg.style.display && appDlg.style.display !== 'none') {
        return;
    }

    if (e.key === 'F5' || e.key === 'F6' || e.key === 'F8') {
        if (!e.ctrlKey && !e.altKey && !e.metaKey) {
            e.preventDefault();
            e.stopPropagation();
            if (aliasModalOpen || confirmState) {
                return;
            }
            if (e.key === 'F5') {
                openConfirmJobDialog('copy');
            } else if (e.key === 'F6') {
                openConfirmJobDialog('move');
            } else if (e.key === 'F8') {
                openConfirmJobDialog('delete');
            }
        }
        return;
    }

    if (e.key === 'Escape') {
        e.preventDefault();
        e.stopPropagation();
        if (aliasModalOpen) {
            closeAliasModal();
            return;
        }
        if (confirmState) {
            closeConfirmDialog();
            return;
        }
        if (dom.aliasMenu.style.display !== 'none' || dom.selectDupsMenu.style.display !== 'none') {
            closeDropdowns();
            return;
        }
        if (selection.ids.size > 0) {
            selection = selectionReduce(selection, { type: 'clear' });
            renderStats();
            renderVirtualRows();
            return;
        }
        closeSearchDialog();
        return;
    }

    if (aliasModalOpen || confirmState) {
        return;
    }

    if ((e.ctrlKey || e.metaKey) && !e.altKey && e.key.toLowerCase() === 'a') {
        if (isEditableTarget(e.target)) {
            return;
        }
        e.preventDefault();
        e.stopPropagation();
        if (!currentSearch || !currentSearch.id) {
            return;
        }
        try {
            const ids = await NCSearchResolveIDs(buildSearchView());
            selection = selectionReduce(selection, {
                type: 'setAll',
                ids: Array.isArray(ids) ? ids : [],
            });
            renderStats();
            renderVirtualRows();
        } catch (err) {
            showStatusMessage(String(err?.message || err || t('search_select_all_error', 'Tümü seçilemedi')), true);
        }
        return;
    }

    if (isEditableTarget(e.target)) {
        if (e.key === 'Enter' && e.target === dom.queryInput) {
            e.preventDefault();
            e.stopPropagation();
            startSearch();
        }
        return;
    }

    if (e.key === 'Enter') {
        const tag = e.target?.tagName?.toUpperCase() || '';
        if (tag === 'BUTTON' || tag === 'A' || tag === 'SUMMARY') {
            return;
        }
        e.preventDefault();
        e.stopPropagation();
        let targetItem = getRowAt(cursorIndex);
        if (!targetItem && selection.ids.size === 1) {
            const [onlyId] = Array.from(selection.ids);
            const idx = findCachedIndexById(onlyId);
            if (idx !== -1) {
                targetItem = getRowAt(idx);
            }
        }
        if (targetItem) {
            navigateToItem(targetItem);
        }
        return;
    }

    if (e.key === ' ') {
        const tag = e.target?.tagName?.toUpperCase() || '';
        if (tag === 'BUTTON' || tag === 'A' || tag === 'SUMMARY') {
            return;
        }
        e.preventDefault();
        e.stopPropagation();
        const item = getRowAt(cursorIndex);
        if (item) {
            selection = selectionReduce(selection, { type: 'toggle', id: item.id });
            renderStats();
            renderVirtualRows();
        }
        return;
    }

    const headHeight = dom.thead.offsetHeight || 0;
    const bodyHeight = Math.max(ROW_HEIGHT, dom.tableWrap.clientHeight - headHeight);
    const pageStep = Math.max(1, Math.floor(bodyHeight / ROW_HEIGHT) - 1);

    switch (e.key) {
        case 'ArrowDown':
            e.preventDefault();
            e.stopPropagation();
            moveCursor(cursorIndex < 0 ? 0 : cursorIndex + 1);
            break;
        case 'ArrowUp':
            e.preventDefault();
            e.stopPropagation();
            moveCursor(cursorIndex <= 0 ? 0 : cursorIndex - 1);
            break;
        case 'PageDown':
            e.preventDefault();
            e.stopPropagation();
            moveCursor((cursorIndex < 0 ? 0 : cursorIndex) + pageStep);
            break;
        case 'PageUp':
            e.preventDefault();
            e.stopPropagation();
            moveCursor((cursorIndex < 0 ? 0 : cursorIndex) - pageStep);
            break;
        case 'Home':
            e.preventDefault();
            e.stopPropagation();
            moveCursor(0);
            break;
        case 'End':
            e.preventDefault();
            e.stopPropagation();
            moveCursor(totalVisible - 1);
            break;
        default:
            break;
    }
}

function buildDom() {
    if (dom) {
        return dom;
    }

    const overlay = document.createElement('div');
    overlay.id = 'nc-search-modal';
    overlay.className = 'modal-overlay nc-search-overlay';
    overlay.tabIndex = -1;
    overlay.style.display = 'none';

    const win = document.createElement('div');
    win.className = 'nc-search-window';

    // 1. Header
    const header = document.createElement('div');
    header.className = 'nc-search-header';
    const title = document.createElement('h3');
    title.className = 'nc-search-title';
    title.textContent = t('search_title', '🔍 Dosya Ara');
    const closeBtn = document.createElement('button');
    closeBtn.type = 'button';
    closeBtn.className = 'nc-search-close-btn';
    closeBtn.textContent = '×';
    closeBtn.title = t('search_close', 'Kapat');
    closeBtn.addEventListener('click', closeSearchDialog);
    header.append(title, closeBtn);

    // 2. Top query form
    const topBar = document.createElement('div');
    topBar.className = 'nc-search-topbar';

    const whereRow = document.createElement('div');
    whereRow.className = 'nc-search-where-row';
    const whereLabel = document.createElement('span');
    whereLabel.className = 'nc-search-label';
    whereLabel.textContent = t('search_where', 'Nerede:');
    const whereText = document.createElement('span');
    whereText.className = 'nc-search-where-text';
    whereRow.append(whereLabel, whereText);

    const queryRow = document.createElement('div');
    queryRow.className = 'nc-search-query-row';

    const whatLabel = document.createElement('label');
    whatLabel.className = 'nc-search-label';
    whatLabel.textContent = t('search_what', 'Ne:');

    const queryBoxWrap = document.createElement('div');
    queryBoxWrap.className = 'nc-search-query-box-wrap';
    const queryInput = document.createElement('input');
    queryInput.type = 'text';
    queryInput.className = 'nc-search-query-input';
    queryInput.placeholder = t('search_query_placeholder', '*.jpg, *.png, medya');
    queryInput.addEventListener('input', validateQueryInput);
    const queryError = document.createElement('div');
    queryError.className = 'nc-search-query-error';
    queryBoxWrap.append(queryInput, queryError);
    whatLabel.htmlFor = 'nc-search-query-input';
    queryInput.id = 'nc-search-query-input';

    const aliasWrap = document.createElement('div');
    aliasWrap.className = 'nc-search-dropdown-wrap';
    const aliasBtn = document.createElement('button');
    aliasBtn.type = 'button';
    aliasBtn.className = 'nc-search-btn';
    aliasBtn.textContent = t('search_aliases_btn', 'Rumuzlar ▾');
    const aliasMenu = document.createElement('div');
    aliasMenu.className = 'nc-search-dropdown-menu';
    aliasMenu.style.display = 'none';
    aliasBtn.addEventListener('click', (e) => {
        e.stopPropagation();
        const open = aliasMenu.style.display !== 'none';
        closeDropdowns();
        if (!open) {
            if (!aliasesLoaded) {
                loadAliases();
            }
            aliasMenu.style.display = 'flex';
        }
    });
    aliasWrap.append(aliasBtn, aliasMenu);

    const startBtn = document.createElement('button');
    startBtn.type = 'button';
    startBtn.className = 'nc-search-btn nc-search-btn-primary';
    startBtn.textContent = t('search_start', 'Ara');
    startBtn.disabled = true;
    startBtn.addEventListener('click', startSearch);

    const clearBtn = document.createElement('button');
    clearBtn.type = 'button';
    clearBtn.className = 'nc-search-btn';
    clearBtn.textContent = t('search_clear', 'Temizle');
    clearBtn.title = t('search_clear_hint', 'Sonuçları, kolon filtrelerini ve seçimi sıfırlar');
    clearBtn.disabled = true;
    clearBtn.addEventListener('click', clearSearchResults);

    const stopBtn = document.createElement('button');
    stopBtn.type = 'button';
    stopBtn.className = 'nc-search-btn nc-search-btn-danger';
    stopBtn.textContent = t('search_stop', 'Durdur');
    stopBtn.style.display = 'none';
    stopBtn.disabled = true;
    stopBtn.addEventListener('click', cancelSearch);

    const includeDirsLabel = document.createElement('label');
    includeDirsLabel.className = 'nc-search-checkbox-label';
    const includeDirsCheck = document.createElement('input');
    includeDirsCheck.type = 'checkbox';
    const includeDirsSpan = document.createElement('span');
    includeDirsSpan.textContent = t('search_include_dirs', 'Klasörleri de listele');
    includeDirsLabel.append(includeDirsCheck, includeDirsSpan);

    queryRow.append(whatLabel, queryBoxWrap, aliasWrap, startBtn, stopBtn, clearBtn, includeDirsLabel);
    topBar.append(whereRow, queryRow);

    // 3. Progress row
    const progressRow = document.createElement('div');
    progressRow.className = 'nc-search-progress-row';
    const progressText = document.createElement('span');
    progressText.className = 'nc-search-progress-text';

    const failedDetails = document.createElement('details');
    failedDetails.className = 'nc-search-failed-details';
    failedDetails.style.display = 'none';
    const failedSummary = document.createElement('summary');
    const failedList = document.createElement('ul');
    failedList.className = 'nc-search-failed-list';
    failedDetails.append(failedSummary, failedList);

    const statusNotice = document.createElement('span');
    statusNotice.className = 'nc-search-notice';
    statusNotice.style.display = 'none';

    progressRow.append(progressText, failedDetails, statusNotice);

    // 4. Toolbar row
    const toolbar = document.createElement('div');
    toolbar.className = 'nc-search-toolbar';
    const toolbarLeft = document.createElement('div');
    toolbarLeft.className = 'nc-search-toolbar-left';

    const copyBtn = document.createElement('button');
    copyBtn.type = 'button';
    copyBtn.className = 'nc-search-btn';
    copyBtn.textContent = t('search_btn_copy', 'Kopyala (F5)');
    copyBtn.addEventListener('click', () => openConfirmJobDialog('copy'));

    const moveBtn = document.createElement('button');
    moveBtn.type = 'button';
    moveBtn.className = 'nc-search-btn';
    moveBtn.textContent = t('search_btn_move', 'Taşı (F6)');
    moveBtn.addEventListener('click', () => openConfirmJobDialog('move'));

    const deleteBtn = document.createElement('button');
    deleteBtn.type = 'button';
    deleteBtn.className = 'nc-search-btn';
    deleteBtn.textContent = t('search_btn_delete', 'Sil (F8)');
    deleteBtn.addEventListener('click', () => openConfirmJobDialog('delete'));

    const findDupsBtn = document.createElement('button');
    findDupsBtn.type = 'button';
    findDupsBtn.className = 'nc-search-btn';
    findDupsBtn.textContent = t('search_btn_find_dups', '🟰 Aynıları bul');
    findDupsBtn.addEventListener('click', handleFindDuplicates);

    const selectDupsWrap = document.createElement('div');
    selectDupsWrap.className = 'nc-search-dropdown-wrap';
    const selectDupsBtn = document.createElement('button');
    selectDupsBtn.type = 'button';
    selectDupsBtn.className = 'nc-search-btn';
    selectDupsBtn.textContent = t('search_btn_select_dups', 'Gruptan biri hariç seç ▾');
    const selectDupsMenu = document.createElement('div');
    selectDupsMenu.className = 'nc-search-dropdown-menu';
    selectDupsMenu.style.display = 'none';

    const keepOptions = [
        { keep: 'shortest_path', label: t('search_keep_shortest', 'En kısa yol') },
        { keep: 'oldest', label: t('search_keep_oldest', 'En eski') },
        { keep: 'newest', label: t('search_keep_newest', 'En yeni') },
    ];
    for (const opt of keepOptions) {
        const itemBtn = document.createElement('button');
        itemBtn.type = 'button';
        itemBtn.className = 'nc-search-dropdown-item';
        itemBtn.textContent = opt.label;
        itemBtn.addEventListener('click', (e) => {
            e.stopPropagation();
            handleSelectAllButOne(opt.keep);
        });
        selectDupsMenu.appendChild(itemBtn);
    }

    selectDupsBtn.addEventListener('click', (e) => {
        e.stopPropagation();
        const open = selectDupsMenu.style.display !== 'none';
        closeDropdowns();
        if (!open) {
            selectDupsMenu.style.display = 'flex';
        }
    });
    selectDupsWrap.append(selectDupsBtn, selectDupsMenu);

    const groupChip = document.createElement('button');
    groupChip.type = 'button';
    groupChip.className = 'nc-search-group-chip';
    groupChip.style.display = 'none';
    groupChip.addEventListener('click', () => {
        viewState.group_id = 0;
        updateToolbarStates();
        reloadFromTop();
    });

    toolbarLeft.append(copyBtn, moveBtn, deleteBtn, findDupsBtn, selectDupsWrap, groupChip);

    const statsText = document.createElement('div');
    statsText.className = 'nc-search-stats';

    toolbar.append(toolbarLeft, statsText);

    // 5. Table with virtual scroll
    const tableWrap = document.createElement('div');
    tableWrap.className = 'nc-search-table-wrap';
    tableWrap.tabIndex = 0;

    const thead = document.createElement('div');
    thead.className = 'nc-search-thead';

    const headerRow = document.createElement('div');
    headerRow.className = 'nc-search-header-row';
    const filterRow = document.createElement('div');
    filterRow.className = 'nc-search-filter-row';

    const sortIndicators = {};
    const filterInputs = {};

    for (const col of COLUMNS) {
        const th = document.createElement('div');
        th.className = `nc-search-th nc-search-col-${col.key === 'op_state' ? 'op' : col.key}`;
        if (col.sortable) {
            th.classList.add('nc-search-th-sortable');
            th.addEventListener('click', () => {
                const activeCol = viewState.sort_col || 'path';
                if (activeCol === col.key) {
                    viewState.sort_desc = !viewState.sort_desc;
                } else {
                    viewState.sort_col = col.key;
                    viewState.sort_desc = false;
                }
                renderSortIndicators();
                reloadFromTop();
            });
        }
        const labelSpan = document.createElement('span');
        labelSpan.textContent = t(col.labelKey, col.labelFallback);
        const sortSpan = document.createElement('span');
        sortSpan.className = 'nc-search-sort-ind';
        sortIndicators[col.key] = sortSpan;
        th.append(labelSpan, sortSpan);
        addColumnResizer(th, col.key, overlay);
        headerRow.appendChild(th);

        const fCell = document.createElement('div');
        fCell.className = `nc-search-fcell nc-search-col-${col.key === 'op_state' ? 'op' : col.key}`;
        if (col.filterable) {
            const fInput = document.createElement('input');
            fInput.type = 'text';
            fInput.className = 'nc-search-col-filter';
            fInput.title = colFilterHint(col.key);
            // A rebuilt window (language change) shows the filters still applied.
            fInput.value = viewState.col_filters[col.key] || '';
            fInput.addEventListener('input', () => {
                if (filterDebounceTimer) {
                    clearTimeout(filterDebounceTimer);
                }
                filterDebounceTimer = setTimeout(() => {
                    filterDebounceTimer = null;
                    viewState.col_filters[col.key] = fInput.value.trim();
                    reloadFromTop();
                }, FILTER_DEBOUNCE_MS);
            });
            filterInputs[col.key] = fInput;
            fCell.appendChild(fInput);
        }
        filterRow.appendChild(fCell);
    }

    thead.append(headerRow, filterRow);

    const viewport = document.createElement('div');
    viewport.className = 'nc-search-viewport';

    tableWrap.append(thead, viewport);
    tableWrap.addEventListener('scroll', () => {
        fetchVisiblePages();
        renderVirtualRows();
    });

    win.append(header, topBar, progressRow, toolbar, tableWrap);

    // Confirm overlay (diff_list pattern)
    const confirmOverlay = document.createElement('div');
    confirmOverlay.className = 'modal-overlay nc-search-confirm-overlay';
    confirmOverlay.style.display = 'none';

    const confirmDialog = document.createElement('div');
    confirmDialog.className = 'nc-search-dialog';

    const confirmTitle = document.createElement('h3');
    confirmTitle.className = 'nc-diff-dlg-title';

    const confirmTarget = document.createElement('div');
    confirmTarget.className = 'nc-diff-dlg-target';

    const confirmOptions = document.createElement('div');
    confirmOptions.className = 'nc-search-confirm-options';

    const layoutGroup = document.createElement('div');
    layoutGroup.className = 'nc-diff-dlg-cats';

    const layoutKeepLabel = document.createElement('label');
    layoutKeepLabel.className = 'nc-diff-dlg-cat';
    const layoutKeepRadio = document.createElement('input');
    layoutKeepRadio.type = 'radio';
    layoutKeepRadio.name = 'nc-search-layout';
    layoutKeepRadio.value = 'keep_tree';
    layoutKeepRadio.checked = true;
    const layoutKeepText = document.createElement('span');
    layoutKeepText.textContent = t('search_layout_keep_tree', 'Klasör yapısını koru');
    layoutKeepLabel.append(layoutKeepRadio, layoutKeepText);

    const layoutFlattenLabel = document.createElement('label');
    layoutFlattenLabel.className = 'nc-diff-dlg-cat';
    const layoutFlattenRadio = document.createElement('input');
    layoutFlattenRadio.type = 'radio';
    layoutFlattenRadio.name = 'nc-search-layout';
    layoutFlattenRadio.value = 'flatten';
    const layoutFlattenText = document.createElement('span');
    layoutFlattenText.textContent = t('search_layout_flatten', 'Tek klasöre düzleştir');
    layoutFlattenLabel.append(layoutFlattenRadio, layoutFlattenText);

    const onLayoutChange = () => {
        if (!confirmState) {
            return;
        }
        confirmState.layout = layoutFlattenRadio.checked ? 'flatten' : 'keep_tree';
        refreshConfirmPreview();
    };
    layoutKeepRadio.addEventListener('change', onLayoutChange);
    layoutFlattenRadio.addEventListener('change', onLayoutChange);

    layoutGroup.append(layoutKeepLabel, layoutFlattenLabel);

    const conflictRow = document.createElement('div');
    conflictRow.className = 'nc-search-conflict-row';
    const conflictLabel = document.createElement('label');
    conflictLabel.textContent = t('search_conflict_label', 'Çakışma:');
    const conflictSelect = document.createElement('select');
    conflictSelect.className = 'nc-search-conflict-select';
    const conflictOptions = [
        { value: 'smart_skip', label: t('search_conflict_smart_skip', 'Akıllı atla') },
        { value: 'overwrite', label: t('search_conflict_overwrite', 'Üzerine yaz') },
        { value: 'skip', label: t('search_conflict_skip', 'Atla') },
        { value: 'newer_only', label: t('search_conflict_newer_only', 'Yalnız yeniyse') },
        { value: 'keep_both', label: t('search_conflict_keep_both', 'İkisini de tut') },
    ];
    for (const c of conflictOptions) {
        const opt = document.createElement('option');
        opt.value = c.value;
        opt.textContent = c.label;
        conflictSelect.appendChild(opt);
    }
    conflictSelect.addEventListener('change', () => {
        if (!confirmState) {
            return;
        }
        confirmState.conflict = conflictSelect.value;
        refreshConfirmPreview();
    });
    conflictRow.append(conflictLabel, conflictSelect);

    confirmOptions.append(layoutGroup, conflictRow);

    const confirmSummary = document.createElement('div');
    confirmSummary.className = 'nc-diff-dlg-summary nc-search-confirm-summary';

    const confirmList = document.createElement('div');
    confirmList.className = 'nc-diff-dlg-list';

    const confirmRelayBox = document.createElement('div');
    confirmRelayBox.className = 'nc-search-dlg-relay';
    confirmRelayBox.style.display = 'none';
    confirmRelayBox.style.margin = '8px 0';
    confirmRelayBox.style.padding = '8px 10px';
    confirmRelayBox.style.borderRadius = '6px';
    confirmRelayBox.style.border = '1px solid var(--border-color)';
    confirmRelayBox.style.fontSize = '12px';
    const confirmRelayMsg = document.createElement('div');
    const confirmRelayLocalLabel = document.createElement('label');
    confirmRelayLocalLabel.style.display = 'none';
    confirmRelayLocalLabel.style.marginTop = '6px';
    confirmRelayLocalLabel.style.gap = '6px';
    confirmRelayLocalLabel.style.alignItems = 'center';
    confirmRelayLocalLabel.style.cursor = 'pointer';
    const confirmRelayLocalCb = document.createElement('input');
    confirmRelayLocalCb.type = 'checkbox';
    const confirmRelayLocalText = document.createElement('span');
    confirmRelayLocalText.textContent = t('nc_relay_use_local_instead', 'Bu işlemde Rclone yerine yerel bilgisayar üzerinden aktar');
    confirmRelayLocalLabel.append(confirmRelayLocalCb, confirmRelayLocalText);
    confirmRelayBox.append(confirmRelayMsg, confirmRelayLocalLabel);

    const confirmError = document.createElement('div');
    confirmError.className = 'nc-diff-dlg-error';

    const confirmButtons = document.createElement('div');
    confirmButtons.className = 'nc-diff-dlg-buttons';
    const confirmCancelBtn = document.createElement('button');
    confirmCancelBtn.type = 'button';
    confirmCancelBtn.className = 'nc-search-btn';
    confirmCancelBtn.textContent = t('search_cancel', 'İptal');
    confirmCancelBtn.addEventListener('click', closeConfirmDialog);

    const confirmBtn = document.createElement('button');
    confirmBtn.type = 'button';
    confirmBtn.className = 'nc-search-btn nc-search-btn-primary';
    confirmBtn.textContent = t('search_confirm', 'Onayla');
    confirmBtn.addEventListener('click', submitConfirmJob);
    confirmButtons.append(confirmCancelBtn, confirmBtn);

    confirmDialog.append(
        confirmTitle,
        confirmTarget,
        confirmOptions,
        confirmSummary,
        confirmList,
        confirmRelayBox,
        confirmError,
        confirmButtons
    );
    confirmOverlay.appendChild(confirmDialog);

    // Alias editor modal
    const aliasOverlay = document.createElement('div');
    aliasOverlay.id = 'nc-search-alias-modal';
    aliasOverlay.className = 'modal-overlay nc-search-alias-overlay';
    aliasOverlay.style.display = 'none';

    const aliasDialog = document.createElement('div');
    aliasDialog.className = 'nc-search-alias-dialog';

    const aliasTitle = document.createElement('h3');
    aliasTitle.className = 'nc-diff-dlg-title';
    aliasTitle.textContent = t('search_aliases_title', 'Rumuzları Düzenle');

    const aliasTableWrap = document.createElement('div');
    aliasTableWrap.className = 'nc-search-alias-table-wrap';
    const aliasTable = document.createElement('table');
    aliasTable.className = 'nc-search-alias-table';
    const aliasHead = document.createElement('thead');
    const aliasHeadRow = document.createElement('tr');
    const thName = document.createElement('th');
    thName.textContent = t('search_alias_col_name', 'Rumuz');
    const thPats = document.createElement('th');
    thPats.textContent = t('search_alias_col_patterns', 'Desenler (virgülle)');
    const thAct = document.createElement('th');
    aliasHeadRow.append(thName, thPats, thAct);
    aliasHead.appendChild(aliasHeadRow);
    const aliasTableBody = document.createElement('tbody');
    aliasTable.append(aliasHead, aliasTableBody);
    aliasTableWrap.appendChild(aliasTable);

    const aliasError = document.createElement('div');
    aliasError.className = 'nc-diff-dlg-error';

    const aliasButtons = document.createElement('div');
    aliasButtons.className = 'nc-search-alias-buttons';
    const aliasAddBtn = document.createElement('button');
    aliasAddBtn.type = 'button';
    aliasAddBtn.className = 'nc-search-btn';
    aliasAddBtn.textContent = t('search_alias_add', '+ Yeni');
    aliasAddBtn.addEventListener('click', () => {
        const input = addAliasRow('', '');
        input.focus();
    });

    const aliasRightBtns = document.createElement('div');
    aliasRightBtns.className = 'nc-diff-dlg-buttons';
    const aliasCancelBtn = document.createElement('button');
    aliasCancelBtn.type = 'button';
    aliasCancelBtn.className = 'nc-search-btn';
    aliasCancelBtn.textContent = t('search_cancel', 'İptal');
    aliasCancelBtn.addEventListener('click', closeAliasModal);

    const aliasSaveBtn = document.createElement('button');
    aliasSaveBtn.type = 'button';
    aliasSaveBtn.className = 'nc-search-btn nc-search-btn-primary';
    aliasSaveBtn.textContent = t('search_save', 'Kaydet');
    aliasSaveBtn.addEventListener('click', saveAliasModal);
    aliasRightBtns.append(aliasCancelBtn, aliasSaveBtn);

    aliasButtons.append(aliasAddBtn, aliasRightBtns);
    aliasDialog.append(aliasTitle, aliasTableWrap, aliasError, aliasButtons);
    aliasOverlay.appendChild(aliasDialog);

    overlay.append(win, confirmOverlay, aliasOverlay);

    overlay.addEventListener('click', () => {
        closeDropdowns();
    });
    overlay.addEventListener('keydown', handleOverlayKeydown);
    // After a menu closes or a row re-renders, focus falls to <body> and keys
    // no longer pass through the overlay: pick those up at the window.
    if (!windowKeysBound) {
        windowKeysBound = true;
        window.addEventListener('keydown', (e) => {
            if (e.target === document.body || e.target === document.documentElement) {
                handleOverlayKeydown(e);
            }
        });
    }

    const host = document.getElementById('tab-panel-ncommander') || document.body;
    host.appendChild(overlay);
    applyColumnLayout(overlay);

    dom = {
        overlay,
        win,
        whereText,
        queryInput,
        queryError,
        aliasMenu,
        startBtn,
        stopBtn,
        clearBtn,
        includeDirsCheck,
        progressText,
        failedDetails,
        failedSummary,
        failedList,
        statusNotice,
        copyBtn,
        moveBtn,
        deleteBtn,
        findDupsBtn,
        selectDupsBtn,
        selectDupsMenu,
        groupChip,
        statsText,
        tableWrap,
        viewportWrap: tableWrap,
        thead,
        viewport,
        sortIndicators,
        filterInputs,
        confirmOverlay,
        confirmTitle,
        confirmTarget,
        confirmOptions,
        layoutKeepRadio,
        layoutFlattenRadio,
        conflictSelect,
        confirmSummary,
        confirmList,
        confirmRelayBox,
        confirmRelayMsg,
        confirmRelayLocalLabel,
        confirmRelayLocalCb,
        confirmError,
        confirmBtn,
        aliasOverlay,
        aliasTableBody,
        aliasError,
        aliasSaveBtn,
    };

    renderSortIndicators();
    return dom;
}

export async function openSearchDialog({ sourceKind, rootPath, driveFolderId, rootDisplay, panelId, getPanels, goToPath }) {
    currentSource = {
        sourceKind: sourceKind || 'local',
        rootPath: rootPath || '',
        driveFolderId: driveFolderId || '',
        rootDisplay: rootDisplay || rootPath || '',
        panelId: panelId === 'right' ? 'right' : 'left',
        getPanels: typeof getPanels === 'function' ? getPanels : null,
        goToPath: typeof goToPath === 'function' ? goToPath : null,
    };

    buildDom();
    dom.whereText.textContent = currentSource.rootDisplay || currentSource.rootPath || '';
    dom.overlay.style.display = 'flex';
    closeDropdowns();

    if (!aliasesLoaded) {
        loadAliases();
    } else {
        renderAliasMenu();
        validateQueryInput();
    }

    if (!currentSearch) {
        try {
            const existing = await NCSearchCurrent();
            if (existing) {
                currentSearch = existing;
            }
        } catch {
            // Ignore initial lookup error
        }
    }
    // A fresh DOM (first open, or rebuilt after a language change) shows the
    // kept search's query again.
    if (currentSearch && !dom.queryInput.value && currentSearch.query) {
        dom.queryInput.value = currentSearch.query;
        dom.includeDirsCheck.checked = Boolean(currentSearch.include_dirs);
        validateQueryInput();
    }

    renderProgress();
    renderStats();
    updateToolbarStates();
    fetchVisiblePages();

    dom.overlay.focus({ preventScroll: true });
    dom.queryInput.focus();
}

async function refreshCurrentSummary() {
    try {
        const view = await NCSearchCurrent();
        currentSearch = view || null;
        if (isSearchDialogOpen()) {
            renderProgress();
            updateToolbarStates();
        }
        if (currentSearch) {
            notifyStatus(currentSearch.state, currentSearch.matched);
        }
    } catch {
        // Ignore refresh error
    }
}

// Outside the app (node tests) there is no Wails runtime: skip the events.
function safeEventsOn(name, cb) {
    try {
        EventsOn(name, cb);
    } catch (e) {
        console.warn('searchDialog: subscription failed', name, e);
    }
}

safeEventsOn('nc:search_progress', (view) => {
    currentSearch = view || null;
    notifyStatus(view?.state || '', view?.matched ?? 0);
    if (isSearchDialogOpen()) {
        renderProgress();
        updateToolbarStates();
    }
});

// resetClearedResults empties the window after the kept search is gone.
function resetClearedResults() {
    currentSearch = null;
    resultsPanel = null;
    totalVisible = 0;
    totalAll = 0;
    visibleBytes = 0;
    hashState = { running: false, done: 0, total: 0, bytes: 0 };
    selection = selectionReduce(selection, { type: 'clear' });
    cursorIndex = -1;
    invalidatePageCache();
    notifyStatus('cleared', 0);
    if (isSearchDialogOpen()) {
        renderProgress();
        renderStats();
        renderVirtualRows();
        updateToolbarStates();
    }
}

// clearSearchResults drops the kept search (results, selection, duplicate
// groups) and the column and group filters. The query text stays so the
// same search can be run again.
async function clearSearchResults() {
    try {
        await NCSearchClear();
    } catch (err) {
        showStatusMessage(String(err?.message || err || t('search_clear_error', 'Sonuçlar temizlenemedi')), true);
        return;
    }
    for (const key of Object.keys(viewState.col_filters)) {
        viewState.col_filters[key] = '';
    }
    viewState.group_id = 0;
    if (dom) {
        for (const input of Object.values(dom.filterInputs || {})) {
            input.value = '';
            input.classList.remove('nc-search-input-error');
        }
        showStatusMessage('');
    }
    resetClearedResults();
}

safeEventsOn('nc:search_changed', (ev) => {
    const state = ev?.state || '';
    if (state === 'cleared') {
        resetClearedResults();
        return;
    }

    if (state === 'hash_done' || state === 'hash_cancelled') {
        hashState.running = false;
        if (isSearchDialogOpen()) {
            updateToolbarStates();
        }
    }

    if (currentSearch && ev?.id === currentSearch.id) {
        if (typeof ev?.version === 'number') {
            currentSearch.version = ev.version;
        }
        if (state === 'done' || state === 'cancelled' || state === 'error' || state === 'limit' || state === 'running') {
            currentSearch.state = state;
        }
    }

    notifyStatus(state || currentSearch?.state || '', currentSearch?.matched ?? 0);

    if (state === 'done' || state === 'cancelled' || state === 'error' || state === 'limit') {
        refreshCurrentSummary();
    }

    if (isSearchDialogOpen()) {
        schedulePageRefresh();
    }
});

safeEventsOn('nc:search_hash_progress', (ev) => {
    hashState = {
        running: true,
        done: Number(ev?.done ?? 0),
        total: Number(ev?.total ?? 0),
        bytes: Number(ev?.bytes ?? 0),
    };
    if (isSearchDialogOpen()) {
        updateToolbarStates();
    }
});
