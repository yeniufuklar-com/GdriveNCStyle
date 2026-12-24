// frontend/src/modules/tabNCommander.js
// NCommander: Dual-Panel Norton Commander Module for GdriveNCStyle

import { EventsOn } from '../../wailsjs/runtime/runtime.js';
import { showAppAlert, showAppConfirm, showAppConfirmWithOption } from './dialogs.js';
import { state, formatBytesProgress, setProgressFileText, formatFileSize } from './state.js';
import { t, tf } from './i18n.js';
import { formatCloudSourceLabel, getProviderForSource, getProviderMeta, isCloudProvider } from './sourceIdentity.js';
import { autoSaveConfig, getEffectiveMaxSpeedMBps, formatConcurrencyStatus } from './settings.js';
import {
    diffState, onDiffChanged, runDiffCompare, cancelDiffCompare, clearDiff, getDirMarks,
    openDiffJobDialog, statusClass, setDiffWorkerCountProvider, panelSideForDiff, relPathInRoot,
    skipReasonText, compareFavoriteToDisk, failedListRetryState
} from './diffList.js';
import { logAction } from './logger.js';
import { scheduleAutoHide, cancelAutoHide } from './progressAutoHide.js';
import { isCleanFinish } from './progressAutoHideCore.js';
import { progressFileLine, requestStop } from './ncProgressCore.js';
import { matchWildcard } from './filterUtils.js';
import { openSearchDialog, isSearchDialogOpen, onSearchStatus, setSearchWorkerCountProvider, resetSearchDialogForLanguage } from './searchDialog.js';
import { ncSearchShortcut, searchRootFor, searchPillText, searchRootFromView } from './searchEntry.js';
import { NCSearchCurrent } from '../../wailsjs/go/main/App.js';
import { openShareDialog, copyShareLinks } from './shareDialog.js';
import { openRelayJobsModal } from './cloudRelayJobs.js';
import { formatQuotaTime, formatQuotaBytes, formatPausedJobStatus, quotaPreflightWarning, estimateSelectionBytes } from './quota.js';
import {
    openNCShareCreateModal,
    closeNCShareCreateModal,
    openWebLinkCreateModal,
    openWebLinkManagerModal,
    openNCShareMonitorModal,
    closeNCShareMonitorModal,
    copyNCShareMagnet,
    stopNCShare,
    stopAllNCShares,
    initNCShareUI,
    updateNCShareGlobalPill,
    handleNCShareActivityEvent
} from './ncshareDialog.js';

function isSharedWithMeVirtualEntry(entry) {
    return Boolean(entry && (entry.drive_id === '__shared_with_me__' || entry.is_virtual === true || entry.full_path === '/__shared_with_me__'));
}

function isSharedWithMeVirtualPath(p) {
    const clean = String(p || '').replace(/\/+$/, '');
    return clean === '/__shared_with_me__';
}

// Safe wrapper for Wails App methods
const callApp = (method, ...args) => {
    if (window?.go?.main?.App?.[method]) {
        return window.go.main.App[method](...args);
    }
    return Promise.reject(new Error(`Wails metodu bulunamadı: ${method}`));
};

// The shared diff list's confirm dialog reads the NC worker slider.
setDiffWorkerCountProvider(() => getWorkerCount());
setSearchWorkerCountProvider(() => getWorkerCount());

// ---------------------------------------------------------------------------
// File search entry points (Alt+F7, toolbar, context menu, status pill)
// ---------------------------------------------------------------------------
let lastSearchOpenArgs = null;

let drivesRefreshTimer = null;
let drivesRefreshInFlight = false;
let lastDrivesSignature = null;
let drivesRefreshListenersWired = false;

function openSearchFromPanel(fromContext = false) {
    const panelId = ncState.activePanelId || 'left';
    const panel = ncState.panels[panelId];
    const entry = panel && panel.selectedIndex >= 0 ? panel.filteredEntries[panel.selectedIndex] : null;
    const root = searchRootFor(panel, entry, fromContext);
    if (!root) {
        showAppAlert(t('search_need_folder', 'Aramak için önce bir klasör açın.'), t('title_info', 'Bilgi'));
        return;
    }
    openSearchAt(panelId, root);
}

function openSearchAt(panelId, root) {
    lastSearchOpenArgs = {
        sourceKind: root.kind,
        rootPath: root.path,
        driveFolderId: '',
        rootDisplay: root.display || root.path,
        panelId,
        getPanels: () => ncState.panels,
        goToPath: (kind, dirPath, selectName) => ncGoToPath(panelId, kind, dirPath, selectName)
    };
    openSearchDialog(lastSearchOpenArgs);
}

// reopenSearchDialog brings back the last search window. After a page reload
// only the backend still knows the search, so its root is used.
async function reopenSearchDialog() {
    if (lastSearchOpenArgs) { openSearchDialog(lastSearchOpenArgs); return; }
    let kept = null;
    try { kept = searchRootFromView(await NCSearchCurrent()); } catch { /* none */ }
    if (kept) openSearchAt(ncState.activePanelId || 'left', kept);
    else openSearchFromPanel(false);
}

onSearchStatus((st) => {
    const pill = document.getElementById('nc-search-status-pill');
    const txt = document.getElementById('nc-search-status-pill-text');
    if (!pill || !txt) return;
    const text = searchPillText(st, tf);
    txt.textContent = text;
    pill.style.display = text ? '' : 'none';
});

// ncGoToPath opens dirPath of source kind in a panel (switching the panel's
// source first when it differs) and puts the cursor on selectName.
export async function ncGoToPath(panelId, kind, dirPath, selectName) {
    const pid = panelId || ncState.activePanelId || 'left';
    const panel = ncState.panels[pid];
    if (!panel) return;
    setActivePanel(pid);
    if (kind && panel.source !== kind) {
        panel.source = kind;
        const sel = document.getElementById(`nc-${pid}-source-select`);
        if (sel) {
            if (!Array.from(sel.options).some(o => o.value === kind)) updateSourceSelects();
            sel.value = kind;
        }
    }
    await loadPanel(pid, dirPath);
    if (!selectName) return;
    const want = String(selectName).normalize('NFC');
    const idx = panel.filteredEntries.findIndex(e => String(e.name || '').normalize('NFC') === want);
    if (idx >= 0) {
        setCursorIndex(pid, idx);
        panel.lastAnchorIndex = idx;
    }
}

function getSavedFilterFolders(panelId) {
    try {
        return localStorage.getItem(`nc_filter_folders_${panelId}`) === 'true';
    } catch (_) {
        return false;
    }
}

export const ncState = {
    activePanelId: 'left',
    theme: 'retro',
    currentTheme: null,
    themeSlots: [null, null, null, null, null],
    remoteProfiles: [],
    dropboxAccounts: [],
    dropboxIntegrationStatus: { full_configured: false, app_folder_configured: false },
    activeJobId: '',
    isBusy: false,
    isComparing: false,
    isDeleting: false,
    drives: [],
    panels: {
        left: {
            id: 'left',
            source: 'local',
            currentPath: '',
            entries: [],
            filteredEntries: [],
            selectedIndex: -1,
            lastAnchorIndex: -1,
            selectedItems: new Set(), // Set of full_path
            sortField: 'name',
            sortAsc: true,
            filterText: '',
            filterFolders: getSavedFilterFolders('left'),
            isLoading: false
        },
        right: {
            id: 'right',
            source: 'gdrive',
            currentPath: '/',
            entries: [],
            filteredEntries: [],
            selectedIndex: -1,
            lastAnchorIndex: -1,
            selectedItems: new Set(),
            sortField: 'name',
            sortAsc: true,
            filterText: '',
            filterFolders: getSavedFilterFolders('right'),
            isLoading: false
        }
    },
    columnConfig: {
        widths: { name: 38, owner: 20, ext: 14, size: 12, date: 16 },
        visible: { name: true, owner: true, ext: true, size: true, date: true }
    },
    gdriveAccounts: []
};

export const DEFAULT_COLUMN_CONFIG = {
    widths: { name: 38, owner: 20, ext: 14, size: 12, date: 16 },
    visible: { name: true, owner: true, ext: true, size: true, date: true }
};

function isGDriveLinkProfile(p) {
    return !!p && String(p.protocol || '').toLowerCase() === 'gdrive_link';
}

function isNCShareProfile(p) {
    return !!p && (String(p.protocol || '').toLowerCase() === 'ncshare' || String(p.magnet_uri || '').trim().toLowerCase().startsWith('ncshare://'));
}

function partitionRemoteProfiles(profiles) {
    const list = Array.isArray(profiles) ? profiles : [];
    const gdriveLinkProfiles = [];
    const ncshareProfiles = [];
    const ftpServerProfiles = [];
    list.forEach(p => {
        if (!p) return;
        if (isGDriveLinkProfile(p)) gdriveLinkProfiles.push(p);
        else if (isNCShareProfile(p)) ncshareProfiles.push(p);
        else ftpServerProfiles.push(p);
    });
    return { gdriveLinkProfiles, ncshareProfiles, ftpServerProfiles };
}

function extractMagnetHostName(magnetURI) {
    try {
        const raw = String(magnetURI || '').trim();
        if (!raw.toLowerCase().startsWith('ncshare://v1/')) return '';
        const body = raw.slice('ncshare://v1/'.length).split('#')[0].trim();
        if (!body) return '';
        let b64 = body.replace(/-/g, '+').replace(/_/g, '/');
        while (b64.length % 4 !== 0) b64 += '=';
        const bin = atob(b64);
        const bytes = Uint8Array.from(bin, c => c.charCodeAt(0));
        const jsonStr = new TextDecoder().decode(bytes);
        const parsed = JSON.parse(jsonStr);
        return String(parsed?.host || '').trim();
    } catch (_) {
        return '';
    }
}

function formatNCShareDisplayName(profile) {
    if (!profile) return 'NCShare';
    const name = String(profile.name || '').trim() || 'NCShare';
    const domain = String(profile.host || extractMagnetHostName(profile.magnet_uri) || '').trim();
    if (!domain) return name;
    if (name.startsWith(`${domain}\\`)) return name;
    return `${domain}\\${name}`;
}

function formatGDriveLinkDisplayName(profile) {
    if (!profile) return 'Google Drive Link';
    const name = String(profile.name || profile.drive_item_id || '').trim() || 'Google Drive Link';
    let owner = String(profile.drive_owner_email || '').trim();
    if (!owner && profile.drive_account_id && Array.isArray(ncState.gdriveAccounts)) {
        const acc = ncState.gdriveAccounts.find(a => a && String(a.id || '').toLowerCase() === String(profile.drive_account_id).toLowerCase());
        if (acc && acc.email) owner = String(acc.email).trim();
    }
    if (!owner) return name;
    if (name.startsWith(`${owner}\\`)) return name;
    return `${owner}\\${name}`;
}

function getGDriveLinkProfile(source) {
    const src = String(source || '');
    if (!src) return null;
    return (ncState.remoteProfiles || []).find(p => isGDriveLinkProfile(p) && (p.id === src || `gdrive_link:${p.id}` === src)) || null;
}

function isGDrivePanelSource(source) {
    const src = String(source || '');
    return src === 'gdrive' || src.startsWith('gdrive:') || Boolean(getGDriveLinkProfile(src));
}

function getEffectiveGDriveAccountId(source) {
    const src = String(source || '');
    const accounts = Array.isArray(ncState.gdriveAccounts) ? ncState.gdriveAccounts : [];
    const defAcc = accounts.find(a => a && a.is_default) || accounts[0];
    const defId = defAcc?.id || 'default';
    if (src === 'gdrive') return defId;
    if (src.startsWith('gdrive:')) return src.substring(7) || defId;
    const linkProf = getGDriveLinkProfile(src);
    if (linkProf) return linkProf.drive_account_id || defId;
    return '';
}

export function initColumnConfig() {
    try {
        const savedConfig = state.config?.nc_column_config;
        const savedRaw = localStorage.getItem('nc_column_config');
        const parsed = (savedConfig && typeof savedConfig === 'object')
            ? savedConfig
            : (savedRaw ? JSON.parse(savedRaw) : null);
        if (parsed) {
            const hasOwnerWidth = parsed.widths && typeof parsed.widths.owner === 'number' && parsed.widths.owner > 0;
            const widths = hasOwnerWidth
                ? Object.assign({}, DEFAULT_COLUMN_CONFIG.widths, parsed.widths)
                : JSON.parse(JSON.stringify(DEFAULT_COLUMN_CONFIG.widths));
            const visible = Object.assign({}, DEFAULT_COLUMN_CONFIG.visible, parsed.visible || {});
            ncState.columnConfig = { widths, visible };
            return;
        }
    } catch (e) {
        console.warn('Kolon ayarları yüklenemedi:', e);
    }
    ncState.columnConfig = JSON.parse(JSON.stringify(DEFAULT_COLUMN_CONFIG));
}

export function saveColumnConfig() {
    try {
        if (state.config) {
            state.config.nc_column_config = JSON.parse(JSON.stringify(ncState.columnConfig));
        }
        localStorage.setItem('nc_column_config', JSON.stringify(ncState.columnConfig));
        autoSaveConfig();
    } catch (e) {
        console.warn('Kolon ayarları kaydedilemedi:', e);
    }
}

export function computeEffectiveColumnWidths(widths, visibleCols) {
    const src = widths || {};
    const cols = Array.isArray(visibleCols) && visibleCols.length > 0 ? visibleCols : ['name'];
    const others = cols.filter(c => c !== 'name');
    const out = {};

    let rawSum = 0;
    const rawMap = {};
    for (const c of others) {
        const defVal = Number(DEFAULT_COLUMN_CONFIG.widths[c]) || 12;
        const val = Number(src[c]);
        const clamped = Math.max(8, Number.isFinite(val) && val > 0 ? val : defVal);
        rawMap[c] = clamped;
        rawSum += clamped;
    }

    const maxOtherSum = 75;
    if (rawSum > maxOtherSum && rawSum > 0) {
        const scale = maxOtherSum / rawSum;
        let scaledSum = 0;
        let largestKey = others[0];
        for (const c of others) {
            const v = Math.max(8, Math.round(rawMap[c] * scale * 10) / 10);
            out[c] = v;
            scaledSum += v;
            if (out[c] > out[largestKey]) largestKey = c;
        }
        // Absorb any rounding/clamp overflow on the largest non-name column.
        const diff = Math.round((scaledSum - maxOtherSum) * 10) / 10;
        if (diff > 0 && largestKey) {
            out[largestKey] = Math.max(8, Math.round((out[largestKey] - diff) * 10) / 10);
        }
    } else {
        for (const c of others) {
            out[c] = Math.round(rawMap[c] * 10) / 10;
        }
    }

    let finalOtherSum = 0;
    for (const c of others) {
        finalOtherSum += out[c];
    }
    out.name = Math.round((100 - finalOtherSum) * 10) / 10;
    return out;
}

export function applyColumnConfig() {
    const cfg = ncState.columnConfig;
    if (!cfg || !cfg.widths || !cfg.visible) return;

    ['left', 'right'].forEach(panelId => {
        const table = document.getElementById(`nc-${panelId}-table`);
        if (!table) return;

        const showOwner = Boolean(cfg.visible.owner && isGDrivePanelSource(ncState.panels[panelId]?.source));
        const visibleCols = ['name', 'owner', 'ext', 'size', 'date'].filter(c => {
            if (c === 'name') return true;
            if (c === 'owner') return showOwner;
            return Boolean(cfg.visible[c]);
        });
        const effective = computeEffectiveColumnWidths(cfg.widths, visibleCols);

        visibleCols.forEach(colKey => {
            const col = table.querySelector(`col.nc-col-${colKey}`);
            const th = table.querySelector(`th.col-${colKey}`);
            const w = `${effective[colKey]}%`;
            if (col) col.style.width = w;
            if (th) th.style.width = w;
        });

        table.classList.toggle('nc-hide-col-owner', !showOwner);
        table.classList.toggle('nc-hide-col-ext', !cfg.visible.ext);
        table.classList.toggle('nc-hide-col-size', !cfg.visible.size);
        table.classList.toggle('nc-hide-col-date', !cfg.visible.date);
    });

    const chkName = document.getElementById('nc-col-chk-name');
    const chkOwner = document.getElementById('nc-col-chk-owner');
    const chkExt = document.getElementById('nc-col-chk-ext');
    const chkSize = document.getElementById('nc-col-chk-size');
    const chkDate = document.getElementById('nc-col-chk-date');

    if (chkName) chkName.checked = true;
    if (chkOwner) chkOwner.checked = !!cfg.visible.owner;
    if (chkExt) chkExt.checked = !!cfg.visible.ext;
    if (chkSize) chkSize.checked = !!cfg.visible.size;
    if (chkDate) chkDate.checked = !!cfg.visible.date;
}

export function resetColumnWidths() {
    ncState.columnConfig.widths = JSON.parse(JSON.stringify(DEFAULT_COLUMN_CONFIG.widths));
    applyColumnConfig();
    saveColumnConfig();
}

export function getVisibleColumnCount(panelId = null) {
    let count = 1; // name is always visible
    const isGDrive = panelId ? isGDrivePanelSource(ncState.panels[panelId]?.source) : true;
    if (isGDrive && ncState.columnConfig?.visible?.owner) count++;
    if (ncState.columnConfig?.visible?.ext) count++;
    if (ncState.columnConfig?.visible?.size) count++;
    if (ncState.columnConfig?.visible?.date) count++;
    return count;
}

export function setPanelSort(panelId, field, toggleDir = false) {
    const panel = ncState.panels[panelId];
    if (toggleDir || panel.sortField === field) {
        panel.sortAsc = !panel.sortAsc;
    } else {
        panel.sortField = field;
        panel.sortAsc = true;
    }
    sortEntries(panelId);
    renderTable(panelId);
    updateSortIndicators(panelId);
}

export function updateSortIndicators(panelId) {
    const panel = ncState.panels[panelId];
    ['name', 'owner', 'ext', 'size', 'date'].forEach(f => {
        const arrow = document.getElementById(`nc-${panelId}-sort-${f}`);
        if (arrow) {
            arrow.textContent = panel.sortField === f ? (panel.sortAsc ? ' ▲' : ' ▼') : '';
        }
    });

    if (panelId === ncState.activePanelId) {
        ['name', 'owner', 'ext', 'size', 'date'].forEach(f => {
            const chk = document.getElementById(`nc-chk-sort-${f}`);
            if (chk) {
                chk.textContent = panel.sortField === f ? '✓' : '';
            }
        });
        const dirLabel = document.getElementById('nc-sort-dir-label');
        const dirChk = document.getElementById('nc-chk-sort-dir');
        if (dirLabel) {
            dirLabel.textContent = panel.sortAsc 
                ? t('nc_col_menu_sort_asc', 'Artan Sıralama (A-Z, Küçük-Büyük)') 
                : t('nc_col_menu_sort_desc', 'Azalan Sıralama (Z-A, Büyük-Küçük)');
        }
        if (dirChk) {
            dirChk.textContent = panel.sortAsc ? '▲' : '▼';
        }
    }
}

/**
 * Initialize NCommander Tab
 */
export function setupNCommanderTab(switchTabCallback) {
    const tabBtn = document.getElementById('tab-btn-ncommander');
    if (tabBtn) {
        tabBtn.onclick = (e) => {
            e.preventDefault();
            if (typeof switchTabCallback === 'function') {
                switchTabCallback('ncommander');
            }
        };
    }

    try { initTheme(); } catch (err) { console.error('[NCommander] initTheme error:', err); }
    try { initColumnConfig(); } catch (err) { console.error('[NCommander] initColumnConfig error:', err); }
    try { applyColumnConfig(); } catch (err) { console.error('[NCommander] applyColumnConfig error:', err); }
    try { loadDrives(); } catch (err) { console.error('[NCommander] loadDrives error:', err); }
    try { startDriveAutoRefresh(); } catch (err) { console.error('[NCommander] drive auto-refresh error:', err); }
    try { loadRemoteProfiles(); } catch (err) { console.error('[NCommander] loadRemoteProfiles error:', err); }
    try { loadGDriveAccounts(); } catch (err) { console.error('[NCommander] loadGDriveAccounts error:', err); }
    try { loadDropboxAccounts(); } catch (err) { console.error('[NCommander] loadDropboxAccounts error:', err); }
    try { setupDOMListeners(); } catch (err) { console.error('[NCommander] setupDOMListeners error:', err); }
    try { setupHeaderClickSorting(); } catch (err) { console.error('[NCommander] setupHeaderClickSorting error:', err); }
    try { setupColumnResizers(); } catch (err) { console.error('[NCommander] setupColumnResizers error:', err); }
    try { setupHeaderContextMenu(); } catch (err) { console.error('[NCommander] setupHeaderContextMenu error:', err); }
    try { setupWailsEventListeners(); } catch (err) { console.error('[NCommander] setupWailsEventListeners error:', err); }
    try { initNCShareUI(); } catch (err) { console.error('[NCommander] initNCShareUI error:', err); }
    try { setActivePanel('left'); } catch (err) { console.error('[NCommander] setActivePanel error:', err); }
    try { refreshQueueDrawer(); } catch (err) { console.error('[NCommander] refreshQueueDrawer error:', err); }

    // Initial load for both panels
    try {
        loadPanel('left', '');
        loadPanel('right', '/');
    } catch (err) {
        console.error('[NCommander] loadPanel error:', err);
    }
}

/**
 * Handle when NCommander tab becomes active
 */
export function onNCommanderTabActivated() {
    try {
        applyThemeColors(ncState.currentTheme, false);
        applyColumnConfig();
        loadDrives();
        loadRemoteProfiles();
        loadGDriveAccounts();
        loadDropboxAccounts();
        updateNCShareGlobalPill();
        setupHeaderClickSorting();
        setupColumnResizers();
        setupHeaderContextMenu();
        setActivePanel(ncState.activePanelId || 'left');
        refreshQueueDrawer();

        if (!ncState.panels.left.entries || ncState.panels.left.entries.length === 0) {
            loadPanel('left', ncState.panels.left.currentPath || '');
        }
        if (!ncState.panels.right.entries || ncState.panels.right.entries.length === 0) {
            loadPanel('right', ncState.panels.right.currentPath || '/');
        }
    } catch (err) {
        console.warn('[NCommander] tab activated hook error:', err);
    }
}

/**
 * Check if a panel is currently at local computer root
 */
export function isComputerRoot(panel) {
    if (!panel || panel.source !== 'local') return false;
    const p = (panel.currentPath || '').trim().toLowerCase();
    const myCompNames = [
        '', 'bilgisayarım', 'bu bilgisayar', 'this pc', 'my computer', 'arbeitsplatz', 
        'dieser pc', 'ce pc', 'este equipo', 'mi pc', 'этот компьютер', 'мой компьютер', 
        'هذا الكمبيوتر', 'این رایانه', 'αυτός ο υπολογιστής'
    ];
    return myCompNames.includes(p);
}

/**
 * Returns a unique key for selection tracking:
 * Prefers drive_id for Google Drive items to prevent collisions when multiple items have identical names.
 */
export function getEntryKey(entry) {
    if (!entry) return '';
    if (entry.drive_id) {
        return `gdrive:${entry.drive_id}`;
    }
    return entry.full_path || '';
}

/**
 * Handle language switch across NCommander UI
 */
export function onNCommanderLanguageChanged() {
    resetSearchDialogForLanguage();
    updateSourceSelects();
    updateRemoteModalProfileList();
    populateRemoteGDriveAccountSelect(document.getElementById('nc-remote-gdrive-account')?.value || '');
    ['left', 'right'].forEach(panelId => {
        const panel = ncState.panels[panelId];
        const pathInput = document.getElementById(`nc-${panelId}-path-input`);
        if (pathInput) {
            if (isComputerRoot(panel)) {
                pathInput.value = t('nc_my_computer', 'Bu Bilgisayar');
            } else if (!panel.currentPath && panel.source === 'gdrive') {
                pathInput.value = '/';
            }
        }
        renderDriveButtons(panelId);
        renderBreadcrumbs(panelId);
        updateSortIndicators(panelId);
    });
    applyColumnConfig();
    setActivePanel(ncState.activePanelId);
    updatePanelFooter('left');
    updatePanelFooter('right');
    renderTable('left');
    renderTable('right');
    const themeModal = document.getElementById('nc-theme-modal');
    if (themeModal && themeModal.style.display !== 'none') {
        renderColorRows();
        renderThemeSlots();
    }
}

/**
 * Theme initialization and toggle
 */
export const DEFAULT_THEMES = {
    classic: {
        id: 'classic',
        name: 'Klasik NC',
        panel_bg: '#0000a8',
        panel_fg: '#ffffff',
        selected_bg: '#ffff55',
        selected_fg: '#000000',
        active_border: '#ffff55',
        inactive_border: '#00aaaa',
        window_bg: '#000080',
        window_fg: '#00ffff'
    },
    default: {
        id: 'default',
        name: 'Varsayılan (Açık)',
        panel_bg: '#ffffff',
        panel_fg: '#0f172a',
        selected_bg: '#2563eb',
        selected_fg: '#ffffff',
        active_border: '#2563eb',
        inactive_border: '#cbd5e1',
        window_bg: '#f8fafc',
        window_fg: '#334155'
    },
    dark: {
        id: 'dark',
        name: 'Koyu (Dark)',
        panel_bg: '#1e1e2e',
        panel_fg: '#cdd6f4',
        selected_bg: '#89b4fa',
        selected_fg: '#11111b',
        active_border: '#89b4fa',
        inactive_border: '#45475a',
        window_bg: '#181825',
        window_fg: '#bac2de'
    },
    midnight: {
        id: 'midnight',
        name: 'Gece Mavisi',
        panel_bg: '#0f172a',
        panel_fg: '#e2e8f0',
        selected_bg: '#38bdf8',
        selected_fg: '#0f172a',
        active_border: '#38bdf8',
        inactive_border: '#334155',
        window_bg: '#020617',
        window_fg: '#94a3b8'
    }
};

const COLOR_ROLES = [
    { key: 'panel_bg', labelKey: 'nc_role_panel_bg', label: 'Panel Arka Planı' },
    { key: 'panel_fg', labelKey: 'nc_role_panel_fg', label: 'Panel Yazı Rengi' },
    { key: 'selected_bg', labelKey: 'nc_role_selected_bg', label: 'Seçili Öğe Arka Planı' },
    { key: 'selected_fg', labelKey: 'nc_role_selected_fg', label: 'Seçili Öğe Yazı Rengi' },
    { key: 'active_border', labelKey: 'nc_role_active_border', label: 'Aktif Panel Çerçevesi' },
    { key: 'inactive_border', labelKey: 'nc_role_inactive_border', label: 'Pasif Panel Çerçevesi' },
    { key: 'window_bg', labelKey: 'nc_role_window_bg', label: 'Genel / Dış Arka Plan' },
    { key: 'window_fg', labelKey: 'nc_role_window_fg', label: 'Genel Yazı Rengi' }
];

function normalizeHex(hex) {
    if (!hex || typeof hex !== 'string') return '#000080';
    let h = hex.trim();
    if (h.startsWith('#')) h = h.substring(1);
    if (h.length === 8) {
        // ARGB from WPF -> drop Alpha channel prefix
        h = h.substring(2);
    }
    if (h.length === 3) {
        h = h.split('').map(c => c + c).join('');
    }
    if (!/^[0-9a-fA-F]{6}$/.test(h)) {
        return '#000080';
    }
    return '#' + h.toLowerCase();
}

export function initTheme() {
    let saved = null;
    try {
        if (state.config?.nc_theme && typeof state.config.nc_theme === 'object' && Object.keys(state.config.nc_theme).length > 0) {
            saved = state.config.nc_theme;
        } else {
            const raw = localStorage.getItem('nc_current_theme');
            if (raw) {
                const parsed = JSON.parse(raw);
                if (parsed && typeof parsed === 'object' && Object.keys(parsed).length > 0) {
                    saved = parsed;
                }
            }
        }
    } catch (_) {}

    ncState.currentTheme = saved ? { ...DEFAULT_THEMES.classic, ...saved } : { ...DEFAULT_THEMES.classic };
    COLOR_ROLES.forEach(r => {
        ncState.currentTheme[r.key] = normalizeHex(ncState.currentTheme[r.key] || DEFAULT_THEMES.classic[r.key]);
    });

    if (state.config) {
        state.config.nc_theme = { ...ncState.currentTheme };
    }
    localStorage.setItem('nc_current_theme', JSON.stringify(ncState.currentTheme));

    try {
        if (Array.isArray(state.config?.nc_theme_slots) && state.config.nc_theme_slots.length > 0) {
            ncState.themeSlots = state.config.nc_theme_slots.slice(0, 5);
        } else {
            const rawSlots = localStorage.getItem('nc_theme_slots');
            if (rawSlots) {
                const parsed = JSON.parse(rawSlots);
                if (Array.isArray(parsed)) {
                    ncState.themeSlots = parsed.slice(0, 5);
                }
            }
        }
    } catch (_) {}

    while (ncState.themeSlots.length < 5) {
        ncState.themeSlots.push(null);
    }
    if (state.config) {
        state.config.nc_theme_slots = [...ncState.themeSlots];
    }
    localStorage.setItem('nc_theme_slots', JSON.stringify(ncState.themeSlots));

    applyThemeColors(ncState.currentTheme, false);
}

export function applyThemeColors(colors, persist = true) {
    if (!colors || typeof colors !== 'object') {
        colors = { ...DEFAULT_THEMES.classic };
    }
    ncState.currentTheme = { ...colors };
    const container = document.getElementById('tab-panel-ncommander');
    if (container) {
        container.style.setProperty('--nc-panel-bg', normalizeHex(colors.panel_bg));
        container.style.setProperty('--nc-panel-fg', normalizeHex(colors.panel_fg));
        container.style.setProperty('--nc-selected-bg', normalizeHex(colors.selected_bg));
        container.style.setProperty('--nc-selected-fg', normalizeHex(colors.selected_fg));
        container.style.setProperty('--nc-active-border', normalizeHex(colors.active_border));
        container.style.setProperty('--nc-inactive-border', normalizeHex(colors.inactive_border));
        container.style.setProperty('--nc-window-bg', normalizeHex(colors.window_bg));
        container.style.setProperty('--nc-window-fg', normalizeHex(colors.window_fg));
    }

    const ctxMenu = document.getElementById('nc-context-menu');
    const hdrMenu = document.getElementById('nc-header-context-menu');
    [ctxMenu, hdrMenu].forEach(m => {
        if (!m) return;
        m.style.setProperty('--nc-menu-bg', normalizeHex(colors.window_bg || '#000080'));
        m.style.setProperty('--nc-menu-fg', normalizeHex(colors.window_fg || '#00ffff'));
        m.style.setProperty('--nc-menu-border', normalizeHex(colors.active_border || '#00aaaa'));
        m.style.setProperty('--nc-menu-hover-bg', normalizeHex(colors.selected_bg || '#00aaaa'));
        m.style.setProperty('--nc-menu-hover-fg', normalizeHex(colors.selected_fg || '#000000'));
    });

    if (persist) {
        if (!state.config) {
            state.config = {};
        }
        state.config.nc_theme = { ...ncState.currentTheme };
        localStorage.setItem('nc_current_theme', JSON.stringify(ncState.currentTheme));
        autoSaveConfig();
    }
}

export function openThemeModal() {
    const modal = document.getElementById('nc-theme-modal');
    if (modal) {
        modal.style.display = 'flex';
    }

    try {
        if (!ncState.currentTheme || typeof ncState.currentTheme !== 'object') {
            ncState.currentTheme = { ...DEFAULT_THEMES.classic };
        }
        COLOR_ROLES.forEach(r => {
            ncState.currentTheme[r.key] = normalizeHex(ncState.currentTheme[r.key] || DEFAULT_THEMES.classic[r.key]);
        });
        renderColorRows();
        renderThemeSlots();
    } catch (err) {
        console.error('[NCommander] openThemeModal render error:', err);
    }
}

export function closeThemeModal() {
    const modal = document.getElementById('nc-theme-modal');
    if (modal) modal.style.display = 'none';
}

export function applyPreset(presetKey) {
    const preset = DEFAULT_THEMES[presetKey] || DEFAULT_THEMES.classic;
    applyThemeColors(preset, true);
    renderColorRows();
}

function renderColorRows() {
    const container = document.getElementById('nc-theme-color-rows');
    if (!container) return;
    container.innerHTML = '';

    COLOR_ROLES.forEach(role => {
        const val = normalizeHex(ncState.currentTheme[role.key] || DEFAULT_THEMES.classic[role.key]);
        const roleLabel = t(role.labelKey, role.label);
        const row = document.createElement('div');
        row.className = 'nc-color-row';
        row.innerHTML = `
            <span class="nc-color-label">${escapeHtml(roleLabel)}</span>
            <div class="nc-color-picker-wrapper">
                <input type="color" class="nc-color-picker" data-role="${role.key}" value="${val}">
                <span class="nc-hex-badge">${val.toUpperCase()}</span>
            </div>
        `;

        const picker = row.querySelector('.nc-color-picker');
        const badge = row.querySelector('.nc-hex-badge');
        picker.oninput = (e) => {
            const hex = normalizeHex(e.target.value);
            ncState.currentTheme[role.key] = hex;
            badge.textContent = hex.toUpperCase();
            applyThemeColors(ncState.currentTheme, true);
        };

        container.appendChild(row);
    });
}

function renderThemeSlots() {
    const container = document.getElementById('nc-theme-slots-container');
    if (!container) return;
    container.innerHTML = '';

    const slotPrefix = t('nc_slot', 'Slot');
    const emptyWord = t('nc_slot_empty', 'Boş');

    for (let i = 0; i < 5; i++) {
        const slotIndex = i;
        const slot = ncState.themeSlots[i];

        const row = document.createElement('div');
        row.className = 'nc-slot-row';

        const nameSpan = document.createElement('span');
        nameSpan.className = 'nc-slot-name' + (slot ? '' : ' empty');
        nameSpan.textContent = slot && slot.name ? `${slotPrefix} ${slotIndex + 1}: ${slot.name}` : `${slotPrefix} ${slotIndex + 1}: (${emptyWord})`;
        row.appendChild(nameSpan);

        if (slot && slot.colors && typeof slot.colors === 'object') {
            const swatches = document.createElement('div');
            swatches.className = 'nc-mini-swatches';
            ['panel_bg', 'window_bg', 'selected_bg', 'active_border'].forEach(k => {
                const sw = document.createElement('div');
                sw.className = 'nc-mini-swatch';
                sw.style.backgroundColor = normalizeHex(slot.colors[k]);
                sw.title = k;
                swatches.appendChild(sw);
            });
            row.appendChild(swatches);

            const btnGroup = document.createElement('div');
            btnGroup.style.display = 'flex';
            btnGroup.style.gap = '4px';

            const loadBtn = document.createElement('button');
            loadBtn.className = 'btn btn-sm btn-primary';
            loadBtn.textContent = t('nc_slot_load', 'Yükle');
            loadBtn.onclick = (e) => {
                e.stopPropagation();
                applyThemeColors(slot.colors, true);
                renderColorRows();
            };
            btnGroup.appendChild(loadBtn);

            const updateBtn = document.createElement('button');
            updateBtn.className = 'btn btn-sm btn-outline';
            updateBtn.textContent = '💾';
            updateBtn.title = t('nc_slot_update_title', 'Mevcut ayarları bu slota güncelle');
            updateBtn.onclick = (e) => {
                e.stopPropagation();
                const name = prompt(tf('nc_slot_name_prompt', '{slot} için tema adı girin:', { slot: slotPrefix }), slot.name || tf('nc_theme_n', 'Tema {n}', { n: slotIndex + 1 }));
                if (name && name.trim()) {
                    ncState.themeSlots[slotIndex] = {
                        name: name.trim(),
                        colors: { ...ncState.currentTheme }
                    };
                    saveSlotsToStorage();
                    renderThemeSlots();
                }
            };
            btnGroup.appendChild(updateBtn);

            const delBtn = document.createElement('button');
            delBtn.className = 'btn btn-sm btn-outline-danger';
            delBtn.textContent = '🗑️';
            delBtn.title = t('nc_slot_del_title', 'Slotu temizle');
            delBtn.onclick = (e) => {
                e.stopPropagation();
                ncState.themeSlots[slotIndex] = null;
                saveSlotsToStorage();
                renderThemeSlots();
            };
            btnGroup.appendChild(delBtn);

            row.appendChild(btnGroup);
        } else {
            const saveBtn = document.createElement('button');
            saveBtn.className = 'btn btn-sm btn-outline';
            saveBtn.textContent = `💾 ${t('nc_slot_save', 'Kaydet')}`;
            saveBtn.onclick = (e) => {
                e.stopPropagation();
                const name = prompt(tf('nc_slot_name_prompt', '{slot} için tema adı girin:', { slot: slotPrefix }), tf('nc_theme_n', 'Tema {n}', { n: slotIndex + 1 }));
                if (name && name.trim()) {
                    ncState.themeSlots[slotIndex] = {
                        name: name.trim(),
                        colors: { ...ncState.currentTheme }
                    };
                    saveSlotsToStorage();
                    renderThemeSlots();
                }
            };
            row.appendChild(saveBtn);
        }

        container.appendChild(row);
    }
}

function saveSlotsToStorage() {
    if (!state.config) {
        state.config = {};
    }
    state.config.nc_theme_slots = [...ncState.themeSlots];
    localStorage.setItem('nc_theme_slots', JSON.stringify(ncState.themeSlots));
    autoSaveConfig();
}

/**
 * Fetch available Windows drives
 */
export function driveListSignature(drives) {
    return (Array.isArray(drives) ? drives : [])
        .map(drv => `${drv?.full_path || ''}|${drv?.name || ''}|${drv?.type_label || ''}`)
        .join('||');
}

function isNCommanderVisible() {
    if (typeof document === 'undefined') return false;
    if (document.visibilityState === 'hidden') return false;
    const tabPanel = document.getElementById('tab-panel-ncommander');
    if (!tabPanel) return false;
    // Tab switching uses the .active class; getComputedStyle also reflects
    // any inline display override.
    try {
        if (typeof window !== 'undefined' && typeof window.getComputedStyle === 'function') {
            return window.getComputedStyle(tabPanel).display !== 'none';
        }
    } catch (_) {}
    return tabPanel.style.display !== 'none';
}

function startDriveAutoRefresh() {
    if (!drivesRefreshTimer) {
        drivesRefreshTimer = setInterval(() => {
            if (isNCommanderVisible()) loadDrives();
        }, 2500);
    }
    if (!drivesRefreshListenersWired) {
        drivesRefreshListenersWired = true;
        window.addEventListener('focus', () => {
            if (isNCommanderVisible()) loadDrives();
        });
        document.addEventListener('visibilitychange', () => {
            if (isNCommanderVisible()) loadDrives();
        });
    }
}

async function loadDrives() {
    if (drivesRefreshInFlight) return;
    drivesRefreshInFlight = true;
    try {
        const drives = await callApp('NCGetDrives');
        if (!Array.isArray(drives)) return;
        const signature = driveListSignature(drives);
        if (signature === lastDrivesSignature) return;
        const hadDrivesSnapshot = lastDrivesSignature !== null;
        lastDrivesSignature = signature;
        ncState.drives = drives;
        renderDriveButtons('left');
        renderDriveButtons('right');
        // If a local panel is showing the computer root, refresh its listing
        // so a newly attached/removed drive appears without another click.
        if (hadDrivesSnapshot) {
            ['left', 'right'].forEach(panelId => {
                const panel = ncState.panels[panelId];
                if (panel && panel.source === 'local' && isComputerRoot(panel)) {
                    loadPanel(panelId, panel.currentPath, true);
                }
            });
        }
    } catch (err) {
        console.warn('Sürücüler alınırken hata:', err);
    } finally {
        drivesRefreshInFlight = false;
    }
}

/**
 * Format drive entry into micro-label and informative tooltip
 * @param {Object} drv - FileEntry from NCGetDrives
 * @returns {{ btnText: string, btnTitle: string }}
 */
export function formatDriveButton(drv) {
    const fullPath = drv?.full_path || '';
    if (!fullPath) return { btnText: '', btnTitle: '' };
    let btnText = '';
    let btnTitle = '';

    if (/^[A-Za-z]:/.test(fullPath)) {
        const letter = fullPath.substring(0, 2);
        btnText = letter;
        btnTitle = `${localizeDriveName(drv.name) || letter} (${fullPath})`;
    } else if (fullPath === '/') {
        btnText = '/';
        btnTitle = `${localizeDriveName(drv.name) || t('drv_root_dir', 'Kök Dizin')} (/)`;
    } else if (fullPath.startsWith('/home/') || drv.type_label === 'Kullanıcı Alanı') {
        btnText = '~';
        btnTitle = `${localizeDriveName(drv.name) || t('drv_home_dir_short', 'Ev Dizini')} (${fullPath})`;
    } else {
        const base = fullPath.split('/').filter(Boolean).pop() || fullPath;
        // Truncate to max 8 chars (7 chars + ellipsis) if longer than 8 chars
        const truncated = base.length > 8 ? base.slice(0, 7) + '…' : base;
        btnText = truncated;
        btnTitle = `${localizeDriveName(drv.name) || base} (${fullPath})`;
    }
    return { btnText, btnTitle };
}

function renderDriveButtons(panelId) {
    const container = document.getElementById(`nc-${panelId}-drive-btns`);
    if (!container) return;
    container.innerHTML = '';

    ncState.drives.forEach(drv => {
        const { btnText, btnTitle } = formatDriveButton(drv);
        if (!btnText) return;

        const btn = document.createElement('button');
        btn.className = 'btn btn-sm nc-btn-drive';
        btn.textContent = btnText;
        btn.title = btnTitle;
        btn.onclick = (e) => {
            e.stopPropagation();
            setActivePanel(panelId);
            const panel = ncState.panels[panelId];
            panel.source = 'local';
            const select = document.getElementById(`nc-${panelId}-source-select`);
            if (select) select.value = 'local';
            loadPanel(panelId, drv.full_path);
        };
        container.appendChild(btn);
    });
}

/**
 * Breadcrumb Navigation for NCommander Address Bar
 */
export function enablePathEditMode(panelId) {
    const container = document.getElementById(`nc-${panelId}-path-container`);
    const pathInput = document.getElementById(`nc-${panelId}-path-input`);
    if (!container || !pathInput) return;

    container.classList.add('is-editing');
    pathInput.focus();
    pathInput.select();
}

export function disablePathEditMode(panelId) {
    const container = document.getElementById(`nc-${panelId}-path-container`);
    if (container) {
        container.classList.remove('is-editing');
    }
}

export function renderBreadcrumbs(panelId) {
    const panel = ncState.panels[panelId];
    if (!panel) return;

    const container = document.getElementById(`nc-${panelId}-path-container`);
    const breadcrumbsBar = document.getElementById(`nc-${panelId}-breadcrumbs`);
    if (!breadcrumbsBar) return;

    // Reset editing mode
    if (container) {
        container.classList.remove('is-editing');
    }

    const currentPath = panel.currentPath || '';
    const source = panel.source || 'local';

    const segments = []; // { label, targetPath, isRoot }

    if (source === 'local') {
        if (isComputerRoot(panel) || !currentPath) {
            segments.push({
                label: `💻 ${t('nc_my_computer', 'Bu Bilgisayar')}`,
                targetPath: '',
                isRoot: true
            });
        } else {
            // Check for Windows drive letter (e.g. C:\... or D:/...)
            const winMatch = currentPath.match(/^([a-zA-Z]:)[\\/]*(.*)$/);
            if (winMatch) {
                const driveLetter = winMatch[1].toUpperCase() + '\\';
                segments.push({
                    label: driveLetter,
                    targetPath: driveLetter,
                    isRoot: true
                });

                const rest = winMatch[2].replace(/[\\/]+$/, '');
                if (rest) {
                    const parts = rest.split(/[\\/]+/).filter(Boolean);
                    let accPath = driveLetter;
                    parts.forEach(part => {
                        accPath = accPath.endsWith('\\') ? (accPath + part) : (accPath + '\\' + part);
                        segments.push({
                            label: part,
                            targetPath: accPath
                        });
                    });
                }
            } else if (currentPath.startsWith('\\\\')) {
                // Windows UNC share: \\server\share\folder
                const parts = currentPath.replace(/^\\\\/, '').split(/[\\/]+/).filter(Boolean);
                let acc = '\\\\' + (parts[0] || '');
                segments.push({ label: acc, targetPath: acc, isRoot: true });
                for (let i = 1; i < parts.length; i++) {
                    acc += '\\' + parts[i];
                    segments.push({ label: parts[i], targetPath: acc });
                }
            } else {
                // POSIX / Linux local path (e.g. /home/user/...)
                segments.push({
                    label: '🐧 /',
                    targetPath: '/',
                    isRoot: true
                });
                const clean = currentPath.replace(/^\/+/, '').replace(/\/+$/, '');
                if (clean) {
                    const parts = clean.split(/\/+/).filter(Boolean);
                    let acc = '';
                    parts.forEach(part => {
                        acc += '/' + part;
                        segments.push({
                            label: part,
                            targetPath: acc
                        });
                    });
                }
            }
        }
    } else if (source === 'gdrive' || source.startsWith('gdrive:')) {
        let driveLabel = getProviderMeta('gdrive').name;
        if (ncState.gdriveAccounts && ncState.gdriveAccounts.length > 0) {
            const accId = source.startsWith('gdrive:') ? source.substring(7) : null;
            const acc = accId ? ncState.gdriveAccounts.find(a => a.id === accId) : (ncState.gdriveAccounts.find(a => a.is_default) || ncState.gdriveAccounts[0]);
            if (acc) {
                const mail = acc.email || acc.display_name;
                if (mail) driveLabel = formatCloudSourceLabel('gdrive', mail);
            }
        }
        segments.push({
            label: driveLabel,
            targetPath: '/',
            isRoot: true
        });

        const clean = (currentPath || '').replace(/^\/+/, '').replace(/\/+$/, '');
        if (clean) {
            const parts = clean.split(/\/+/).filter(Boolean);
            let acc = '';
            parts.forEach((part, idx) => {
                acc += '/' + part;
                const segLabel = (idx === 0 && part === '__shared_with_me__')
                    ? `👥 ${t('shared_with_me_folder', 'Benimle Paylaşılanlar')}`
                    : part;
                segments.push({
                    label: segLabel,
                    targetPath: acc
                });
            });
        }
    } else if (source.startsWith('dropbox:')) {
        let dropboxLabel = getProviderMeta('dropbox').name;
        const accId = source.substring(8);
        const acc = (ncState.dropboxAccounts || []).find(a => String(a?.id || '').toLowerCase() === accId.toLowerCase());
        if (acc) {
            const email = acc.email || acc.display_name;
            if (email) {
                const mode = String(acc.access_mode || '').toLowerCase() === 'app_folder'
                    ? t('acc_dropbox_access_appfolder', 'App Folder')
                    : t('acc_dropbox_access_full', 'Full Dropbox');
                dropboxLabel = formatCloudSourceLabel('dropbox', email, mode);
            }
        }
        segments.push({
            label: dropboxLabel,
            targetPath: '/',
            isRoot: true
        });
        const clean = (currentPath || '').replace(/^\/+/, '').replace(/\/+$/, '');
        if (clean) {
            const parts = clean.split(/\/+/).filter(Boolean);
            let accPath = '';
            parts.forEach(part => {
                accPath += '/' + part;
                segments.push({
                    label: part,
                    targetPath: accPath
                });
            });
        }
    } else {
        // Remote server (FTP / SFTP / NCShare / Google Drive Share Link)
        const profile = (ncState.remoteProfiles || []).find(p => p.id === source);
        let serverLabel = '🌐 /';
        if (profile && isGDriveLinkProfile(profile)) {
            serverLabel = `🔗 [DRIVE-LINK] ${formatGDriveLinkDisplayName(profile)}`;
        } else if (profile && String(profile.protocol || '').toLowerCase() === 'ncshare') {
            serverLabel = `🧲 [NCSHARE] ${formatNCShareDisplayName(profile)}`;
        } else {
            const isSFTP = (profile?.protocol || 'ftp').toLowerCase() === 'sftp';
            const protoIcon = isSFTP ? '🔐' : '🌐';
            const protoName = (profile?.protocol || 'FTP').toUpperCase();
            serverLabel = profile ? `${protoIcon} [${protoName}] ${profile.name || profile.host}` : `${protoIcon} /`;
        }

        segments.push({
            label: serverLabel,
            targetPath: '/',
            isRoot: true
        });

        const clean = (currentPath || '').replace(/^\/+/, '').replace(/\/+$/, '');
        if (clean) {
            const parts = clean.split(/\/+/).filter(Boolean);
            let acc = '';
            parts.forEach(part => {
                acc += '/' + part;
                segments.push({
                    label: part,
                    targetPath: acc
                });
            });
        }
    }

    breadcrumbsBar.innerHTML = '';
    const breadcrumbList = document.createElement('div');
    breadcrumbList.className = 'nc-breadcrumb-inner';

    segments.forEach((seg, idx) => {
        if (idx > 0) {
            const sep = document.createElement('span');
            sep.className = 'nc-breadcrumb-separator';
            sep.textContent = '›';
            breadcrumbList.appendChild(sep);
        }

        const segBtn = document.createElement('button');
        segBtn.type = 'button';
        segBtn.className = 'nc-breadcrumb-segment';
        segBtn.textContent = seg.label;
        segBtn.title = seg.targetPath || seg.label;
        if (idx === segments.length - 1) {
            segBtn.classList.add('is-current');
        }

        segBtn.addEventListener('click', (e) => {
            e.stopPropagation();
            setActivePanel(panelId);
            loadPanel(panelId, seg.targetPath);
        });

        breadcrumbList.appendChild(segBtn);
    });

    const spacer = document.createElement('div');
    spacer.className = 'nc-breadcrumb-space';
    spacer.title = t('nc_click_to_edit_path', 'Adresi düzenlemek için tıklayın');
    spacer.addEventListener('click', (e) => {
        e.stopPropagation();
        setActivePanel(panelId);
        enablePathEditMode(panelId);
    });
    breadcrumbList.appendChild(spacer);

    breadcrumbsBar.appendChild(breadcrumbList);

    // Click anywhere on breadcrumbsBar background to switch to edit mode
    breadcrumbsBar.onclick = (e) => {
        if (e.target === breadcrumbsBar || e.target === breadcrumbList) {
            setActivePanel(panelId);
            enablePathEditMode(panelId);
        }
    };

    // Scroll to right end so active child folder is immediately visible
    setTimeout(() => {
        breadcrumbsBar.scrollLeft = breadcrumbsBar.scrollWidth;
    }, 10);
}

/**
 * Remote Server (FTP / FTPS / SFTP) Management
 */
let selectedRemoteProfileId = null;
let currentRemoteTargetPanelId = 'left';
let parsedNCShareMeta = { magnet: '', host_name: '' };
let parsedGDriveLinkMeta = { url: '', accountId: '', item_id: '', resource_key: '', owner_email: '', is_file: false };
let gdriveLinkPreviewTimer = null;

function applyRemoteProtocolUI(protoVal) {
    const proto = String(protoVal || 'ftp').toLowerCase();
    const standardFields = document.getElementById('nc-remote-standard-fields');
    const ncshareGroup = document.getElementById('nc-remote-ncshare-group');
    const gdriveLinkGroup = document.getElementById('nc-remote-gdrivelink-group');
    const portInp = document.getElementById('nc-remote-port');
    const keyRow = document.getElementById('nc-remote-keypath-row');

    const isNCShare = proto === 'ncshare';
    const isGDriveLink = proto === 'gdrive_link';
    const isStandard = !isNCShare && !isGDriveLink;

    if (standardFields) standardFields.style.display = isStandard ? 'flex' : 'none';
    if (ncshareGroup) ncshareGroup.style.display = isNCShare ? 'flex' : 'none';
    if (gdriveLinkGroup) gdriveLinkGroup.style.display = isGDriveLink ? 'flex' : 'none';

    if (isStandard) {
        if (proto === 'sftp') {
            if (keyRow) keyRow.style.display = 'block';
            if (portInp && (portInp.value === '21' || !portInp.value)) portInp.value = '22';
        } else {
            if (keyRow) keyRow.style.display = 'none';
            if (portInp && (portInp.value === '22' || !portInp.value)) portInp.value = '21';
        }
    }
}

function populateRemoteGDriveAccountSelect(selectedAccountId = '') {
    const sel = document.getElementById('nc-remote-gdrive-account');
    if (!sel) return;
    const accounts = Array.isArray(ncState.gdriveAccounts) ? ncState.gdriveAccounts : [];
    const defAcc = accounts.find(a => a && a.is_default) || accounts[0];
    const defLabel = defAcc
        ? `${t('nc_remote_gdrive_account_default', 'Varsayılan Hesap')} (${defAcc.email || defAcc.display_name || defAcc.id})`
        : t('nc_remote_gdrive_account_default', 'Varsayılan Hesap');

    let html = `<option value="">${escapeHtml(defLabel)}</option>`;
    accounts.forEach(acc => {
        if (!acc || !acc.id) return;
        const label = `☁️ ${acc.email || acc.display_name || acc.id}${acc.is_default ? ' ★' : ''}`;
        html += `<option value="${escapeHtml(acc.id)}">${escapeHtml(label)}</option>`;
    });
    sel.innerHTML = html;
    if (selectedAccountId && accounts.some(a => a && a.id === selectedAccountId)) {
        sel.value = selectedAccountId;
    } else {
        sel.value = '';
    }
}

function renderGDriveLinkPreviewCard(state, payload = null) {
    const card = document.getElementById('nc-remote-gdrivelink-preview-card');
    if (!card) return;
    card.textContent = '';

    if (state === 'hidden') {
        card.style.display = 'none';
        return;
    }
    card.style.display = 'block';

    if (state === 'loading') {
        card.style.background = 'rgba(59, 130, 246, 0.08)';
        card.style.color = 'var(--text-color)';
        card.style.borderColor = '#93c5fd';
        card.textContent = `⏳ ${t('nc_remote_gdrive_checking', 'Google Drive bağlantısı doğrulanıyor...')}`;
        return;
    }

    if (state === 'error') {
        card.style.background = '#fee2e2';
        card.style.color = '#b91c1c';
        card.style.borderColor = '#fca5a5';
        card.textContent = `❌ ${payload || t('nc_invalid_gdrive_link', 'Geçersiz Google Drive bağlantısı')}`;
        return;
    }

    if (state === 'ok' && payload) {
        card.style.background = 'rgba(34, 197, 94, 0.08)';
        card.style.color = 'var(--text-color)';
        card.style.borderColor = '#86efac';

        const icon = payload.is_folder ? '📁' : '📄';
        const typeLabel = payload.is_folder
            ? t('nc_remote_gdrive_type_folder', 'Klasör')
            : t('nc_remote_gdrive_type_file', 'Dosya');
        const permLabel = payload.permission === 'rw'
            ? `✏️ ${t('nc_remote_gdrive_perm_rw', 'Okuma ve Yazma')}`
            : `👁️ ${t('nc_remote_gdrive_perm_ro', 'Salt Okunur')}`;

        const titleLine = document.createElement('div');
        titleLine.style.fontWeight = '700';
        titleLine.textContent = `${icon} ${payload.name || payload.item_id} (${typeLabel})`;
        card.appendChild(titleLine);

        const metaLine = document.createElement('div');
        metaLine.style.fontSize = '11.5px';
        metaLine.style.marginTop = '2px';
        const metaParts = [permLabel];
        if (payload.owner_email) metaParts.push(payload.owner_email);
        if (payload.account_email) metaParts.push(`via ${payload.account_email}`);
        metaLine.textContent = metaParts.join(' • ');
        card.appendChild(metaLine);
    }
}

async function handleGDriveLinkInput(rawURL) {
    const nameInp = document.getElementById('nc-remote-name');
    const accountId = (document.getElementById('nc-remote-gdrive-account')?.value || '').trim();
    const trimmed = (rawURL || '').trim();

    if (!trimmed) {
        parsedGDriveLinkMeta = { url: '', accountId: '', item_id: '', resource_key: '', owner_email: '', is_file: false };
        renderGDriveLinkPreviewCard('hidden');
        return null;
    }

    renderGDriveLinkPreviewCard('loading');
    try {
        const preview = await callApp('NCParseGDriveLink', trimmed, accountId);
        // Ignore stale response if input changed while request was in flight
        const curURL = (document.getElementById('nc-remote-gdrive-url')?.value || '').trim();
        if (curURL !== trimmed) return null;

        if (preview && preview.item_id) {
            parsedGDriveLinkMeta = {
                url: trimmed,
                accountId: accountId,
                item_id: preview.item_id,
                resource_key: preview.resource_key || '',
                owner_email: preview.owner_email || preview.account_email || '',
                is_file: !preview.is_folder
            };
            renderGDriveLinkPreviewCard('ok', preview);
            if (nameInp && preview.name && (!nameInp.value || nameInp.value === 'Google Drive Link' || nameInp.value === 'NCShare' || nameInp.value === 'Remote Server')) {
                nameInp.value = preview.name;
            }
            return preview;
        }
    } catch (err) {
        const curURL = (document.getElementById('nc-remote-gdrive-url')?.value || '').trim();
        if (curURL === trimmed) {
            parsedGDriveLinkMeta = { url: '', accountId: '', item_id: '', resource_key: '', owner_email: '', is_file: false };
            renderGDriveLinkPreviewCard('error', err?.message || String(err));
        }
    }
    return null;
}

export async function loadRemoteProfiles() {
    try {
        const profiles = await callApp('NCGetRemoteProfiles');
        ncState.remoteProfiles = Array.isArray(profiles) ? profiles : [];
        updateSourceSelects();
        updateRemoteModalProfileList();
    } catch (err) {
        console.warn('Uzak sunucu profilleri alınamadı:', err);
    }
}

export async function loadGDriveAccounts() {
    try {
        if (window.go?.main?.App?.GetGDriveAccounts) {
            const accs = await window.go.main.App.GetGDriveAccounts();
            ncState.gdriveAccounts = Array.isArray(accs) ? accs : [];
            updateSourceSelects();
            populateRemoteGDriveAccountSelect(document.getElementById('nc-remote-gdrive-account')?.value || '');
        }
    } catch (err) {
        console.warn('Google Drive hesapları alınamadı:', err);
    }
}
window.ncReloadGDriveAccounts = loadGDriveAccounts;

export async function loadDropboxAccounts() {
    try {
        if (window.go?.main?.App?.GetDropboxAccounts) {
            const accs = await window.go.main.App.GetDropboxAccounts();
            ncState.dropboxAccounts = Array.isArray(accs) ? accs : [];
        }
        if (window.go?.main?.App?.GetDropboxIntegrationStatus) {
            const status = await window.go.main.App.GetDropboxIntegrationStatus();
            ncState.dropboxIntegrationStatus = {
                full_configured: Boolean(status && status.full_configured),
                app_folder_configured: Boolean(status && status.app_folder_configured)
            };
        }
        updateSourceSelects();
    } catch (err) {
        console.warn('Dropbox hesapları alınamadı:', err);
    }
}
window.ncReloadDropboxAccounts = loadDropboxAccounts;

function updateProviderBadge(panelId) {
    const badge = document.getElementById(`nc-${panelId}-provider-badge`);
    if (!badge) return;
    const panel = ncState.panels[panelId];
    const sourceKey = panel?.source || 'local';
    const provider = getProviderForSource(sourceKey, ncState.remoteProfiles || []);
    if (!isCloudProvider(provider.id)) {
        badge.className = 'nc-provider-badge';
        badge.innerHTML = '';
        badge.title = '';
        return;
    }
    badge.className = `nc-provider-badge provider-${provider.id}`;
    badge.innerHTML = `${provider.iconHtml}<span class="nc-provider-badge__name"></span>`;
    const nameEl = badge.querySelector('.nc-provider-badge__name');
    if (nameEl) nameEl.textContent = provider.name;
    const fullLabel = getSourceLabel(sourceKey) || provider.name;
    badge.title = fullLabel;
}

export function getSourceLabel(sourceKey) {
    if (!sourceKey) return '';
    const lower = sourceKey.toLowerCase();
    const gdriveName = getProviderMeta('gdrive').name;
    const dropboxName = getProviderMeta('dropbox').name;
    if (lower === 'local') return t('nc_source_local', 'Yerel Disk');
    if (lower === 'gdrive') {
        if (ncState.gdriveAccounts && ncState.gdriveAccounts.length > 0) {
            const defAcc = ncState.gdriveAccounts.find(a => a.is_default) || ncState.gdriveAccounts[0];
            const account = defAcc.email || defAcc.display_name;
            if (account) return formatCloudSourceLabel('gdrive', account, '', ':');
        }
        return gdriveName;
    }
    if (lower === 'dropbox') return dropboxName;
    if (lower.startsWith('dropbox:')) {
        const accId = sourceKey.substring(8);
        if (Array.isArray(ncState.dropboxAccounts)) {
            const found = ncState.dropboxAccounts.find(a => String(a?.id || '').toLowerCase() === accId.toLowerCase());
            if (found) {
                const email = found.email || found.display_name || t('acc_dropbox_generic', 'Dropbox Hesabı');
                const mode = String(found.access_mode || '').toLowerCase() === 'app_folder'
                    ? t('acc_dropbox_access_appfolder', 'App Folder')
                    : t('acc_dropbox_access_full', 'Full Dropbox');
                return formatCloudSourceLabel('dropbox', email, mode, ':');
            }
        }
        return `${dropboxName} (${accId})`;
    }
    if (lower.startsWith('gdrive:')) {
        const accId = sourceKey.substring(7);
        if (Array.isArray(ncState.gdriveAccounts)) {
            const found = ncState.gdriveAccounts.find(a => String(a?.id || '').toLowerCase() === accId.toLowerCase());
            if (found) {
                const account = found.email || found.display_name;
                if (account) return formatCloudSourceLabel('gdrive', account, '', ':');
            }
        }
        return `${gdriveName} (${accId})`;
    }
    if (Array.isArray(ncState.remoteProfiles)) {
        const found = ncState.remoteProfiles.find(p => p && (p.id === sourceKey || String(p.id || '').toLowerCase() === sourceKey.toLowerCase()));
        if (found) {
            if (isGDriveLinkProfile(found)) {
                return `🔗 [DRIVE-LINK] ${formatGDriveLinkDisplayName(found)}`;
            }
            if (isNCShareProfile(found)) {
                return `[NCSHARE] ${formatNCShareDisplayName(found)}`;
            }
            return `[${(found.protocol || 'FTP').toUpperCase()}] ${found.name || found.host}`;
        }
    }
    return sourceKey.toUpperCase();
}

export const getSourceDisplayName = getSourceLabel;

export async function handleAddNewGDriveAccountFromNC(panelId) {
    try {
        logAction('INFO', t('log_ui_tabncommander_01', 'NCommander: Yeni Google Drive hesabı ekleniyor...'));
        showAppAlert(t('acc_add_browser_opening', 'Tarayıcı açılıyor. Lütfen eklemek istediğiniz Google hesabına giriş yapıp izin verin...'), t('google_login_title', 'Google Girişi'));
        if (window.go?.main?.App?.AddNewGDriveAccount) {
            const newAcc = await window.go.main.App.AddNewGDriveAccount();
            if (newAcc) {
                await loadGDriveAccounts();
                ncState.panels[panelId].source = `gdrive:${newAcc.id}`;
                const sel = document.getElementById(`nc-${panelId}-source-select`);
                if (sel) sel.value = `gdrive:${newAcc.id}`;
                loadPanel(panelId, '/');
                showAppAlert(`${t('acc_added', 'Yeni hesap başarıyla eklendi')}: ${newAcc.email || newAcc.display_name}`, t('title_success', 'Başarılı'));
            }
        }
    } catch (err) {
        showAppAlert(`${t('acc_add_failed', 'Hesap eklenemedi')}: ${err.message || String(err)}`, t('title_error', 'Hata'));
        updateSourceSelects();
    }
}

export async function handleAddNewDropboxAccountFromNC(panelId, mode) {
    const accessMode = mode === 'app_folder' ? 'app_folder' : 'full';
    const status = ncState.dropboxIntegrationStatus || {};
    // Without an app key there is nothing to sign in with: open the setup guide.
    if (!(accessMode === 'app_folder' ? status.app_folder_configured : status.full_configured)) {
        if (window.openDropboxSetupGuide) await window.openDropboxSetupGuide();
        return;
    }
    try {
        logAction('INFO', t('log_ui_tabncommander_dropbox_add', 'NCommander: Yeni Dropbox hesabı ekleniyor...'));
        showAppAlert(t('acc_dropbox_browser_opening', 'Tarayıcı açılıyor. Lütfen eklemek istediğiniz Dropbox hesabına giriş yapıp izin verin...'), t('acc_dropbox_login_title', 'Dropbox Girişi'));
        if (window.go?.main?.App?.AddNewDropboxAccount) {
            const newAcc = await window.go.main.App.AddNewDropboxAccount(accessMode);
            if (newAcc) {
                await loadDropboxAccounts();
                ncState.panels[panelId].source = `dropbox:${newAcc.id}`;
                const sel = document.getElementById(`nc-${panelId}-source-select`);
                if (sel) sel.value = `dropbox:${newAcc.id}`;
                loadPanel(panelId, '/');
                showAppAlert(`${t('acc_dropbox_added', 'Dropbox hesabı başarıyla bağlandı')}: ${newAcc.email || newAcc.display_name}`, t('title_success', 'Başarılı'));
            }
        }
    } catch (err) {
        showAppAlert(`${t('acc_add_failed', 'Hesap eklenemedi')}: ${err.message || String(err)}`, t('title_error', 'Hata'));
        updateSourceSelects();
    }
}

// Options of the NC source picker (local, Drive accounts, Drive links, NCShare,
// FTP/SFTP profiles). Also used by the Compare tab with includeAddNew=false.
export function buildSourceOptionsHtml({ includeAddNew = true } = {}) {
    const rawLocal = t('nc_source_local', '💻 Yerel Disk / Bu Bilgisayar');
    const localLabel = rawLocal.replace(/^(?:💻\s*)+/, '💻 ').trim();
    const gdriveName = getProviderMeta('gdrive').name;
    const dropboxName = getProviderMeta('dropbox').name;
    const gdriveLabel = t('nc_source_gdrive', gdriveName).replace(/^(?:☁️\s*)+/, '').trim();

    let html = `
        <option value="local">${escapeHtml(localLabel)}</option>
    `;

    if (ncState.gdriveAccounts && ncState.gdriveAccounts.length > 0) {
        html += `<optgroup label="${escapeHtml(tf('nc_gdrive_accounts_group', 'Google Drive ({count} Hesap)', { count: ncState.gdriveAccounts.length }))}">`;
        ncState.gdriveAccounts.forEach(acc => {
            const isDef = acc.is_default ? ' ★' : '';
            const email = acc.email || acc.display_name || t('acc_google_generic', 'Google Hesabı');
            const label = `${gdriveName} — ${email}${isDef}`;
            html += `<option value="gdrive:${escapeHtml(acc.id)}">${escapeHtml(label)}</option>`;
        });
        if (includeAddNew) html += `<option value="gdrive:add_new">${escapeHtml(t('nc_add_gdrive_account', '➕ Yeni Google Hesabı Ekle...'))}</option>`;
        html += `</optgroup>`;
    } else {
        html += `<option value="gdrive">${escapeHtml(gdriveLabel)}</option>`;
        if (includeAddNew) html += `<option value="gdrive:add_new">${escapeHtml(t('nc_add_gdrive_account', '➕ Yeni Google Hesabı Ekle...'))}</option>`;
    }

    const dbxAccounts = Array.isArray(ncState.dropboxAccounts) ? ncState.dropboxAccounts : [];
    let dbxAddOptions = '';
    if (includeAddNew) {
        // Offered without an app key too: choosing one then opens the setup guide.
        dbxAddOptions += `<option value="dropbox:add_new_full">${escapeHtml(t('nc_add_dropbox_full', '➕ Yeni Full Dropbox Hesabı Ekle...'))}</option>`;
        dbxAddOptions += `<option value="dropbox:add_new_app_folder">${escapeHtml(t('nc_add_dropbox_app_folder', '➕ Yeni App Folder Hesabı Ekle...'))}</option>`;
    }
    if (dbxAccounts.length > 0 || dbxAddOptions) {
        const dbxGroupLabel = dbxAccounts.length > 0
            ? tf('nc_dropbox_accounts_group', 'Dropbox ({count} Hesap)', { count: dbxAccounts.length })
            : t('nc_source_dropbox', dropboxName);
        html += `<optgroup label="${escapeHtml(dbxGroupLabel)}">`;
        dbxAccounts.forEach(acc => {
            const email = acc.email || acc.display_name || t('acc_dropbox_generic', 'Dropbox Hesabı');
            const mode = String(acc.access_mode || '').toLowerCase() === 'app_folder'
                ? t('acc_dropbox_access_appfolder', 'App Folder')
                : t('acc_dropbox_access_full', 'Full Dropbox');
            const label = `${dropboxName} — ${email} (${mode})`;
            html += `<option value="dropbox:${escapeHtml(acc.id)}">${escapeHtml(label)}</option>`;
        });
        html += dbxAddOptions;
        html += `</optgroup>`;
    }

    const { gdriveLinkProfiles, ncshareProfiles, ftpServerProfiles } = partitionRemoteProfiles(ncState.remoteProfiles);

    if (includeAddNew || gdriveLinkProfiles.length > 0) {
        html += `<optgroup label="🔗 ${escapeHtml(t('nc_gdrive_links_group', 'Google Drive Paylaşım Bağlantıları'))}">`;
        gdriveLinkProfiles.forEach(p => {
            const label = `🔗 ${formatGDriveLinkDisplayName(p)}`;
            html += `<option value="${escapeHtml(p.id)}">${escapeHtml(label)}</option>`;
        });
        if (includeAddNew) html += `<option value="gdrive_link:add_new">➕ ${escapeHtml(t('nc_gdrive_link_add_new', 'Drive Paylaşım Bağlantısı Ekle...'))}</option>`;
        html += `</optgroup>`;
    }

    if (includeAddNew || ncshareProfiles.length > 0) {
        html += `<optgroup label="🧲 ${escapeHtml(t('nc_ncshare_links_group', 'Magnet Paylaşımları (NCShare)'))}">`;
        ncshareProfiles.forEach(p => {
            const label = `🧲 ${formatNCShareDisplayName(p)}`;
            html += `<option value="${escapeHtml(p.id)}">${escapeHtml(label)}</option>`;
        });
        if (includeAddNew) html += `<option value="ncshare:add_new">➕ ${escapeHtml(t('nc_ncshare_add_new', 'Magnet Paylaşımı Ekle...'))}</option>`;
        html += `</optgroup>`;
    }

    if (includeAddNew || ftpServerProfiles.length > 0) {
        html += `<optgroup label="🌐 ${escapeHtml(t('nc_remote_servers', 'Uzak Sunucular (FTP / SFTP)'))}">`;
        ftpServerProfiles.forEach(p => {
            const protoLower = (p.protocol || 'ftp').toLowerCase();
            const protoIcon = protoLower === 'sftp' ? '🔐' : '🌐';
            const protoName = (p.protocol || 'FTP').toUpperCase();
            const label = `${protoIcon} [${protoName}] ${p.name || p.host}`;
            html += `<option value="${escapeHtml(p.id)}">${escapeHtml(label)}</option>`;
        });
        if (includeAddNew) html += `<option value="remote:add_new">➕ ${escapeHtml(t('nc_remote_server_add_new', 'Uzak Sunucu (FTP / SFTP) Ekle...'))}</option>`;
        html += `</optgroup>`;
    }
    return html;
}

export function updateSourceSelects() {
    ['left', 'right'].forEach(panelId => {
        const sel = document.getElementById(`nc-${panelId}-source-select`);
        if (!sel) return;
        const curVal = sel.value || ncState.panels[panelId].source || 'local';
        const html = buildSourceOptionsHtml();

        sel.innerHTML = html;
        const hasOption = Array.from(sel.options).some(opt => opt.value === curVal);
        if (hasOption) {
            sel.value = curVal;
        } else if (curVal === 'gdrive' && ncState.gdriveAccounts && ncState.gdriveAccounts.length > 0) {
            const defAcc = ncState.gdriveAccounts.find(a => a.is_default) || ncState.gdriveAccounts[0];
            sel.value = `gdrive:${defAcc.id}`;
            ncState.panels[panelId].source = sel.value;
        } else {
            sel.value = 'local';
            ncState.panels[panelId].source = 'local';
        }
        sel.title = getSourceLabel(ncState.panels[panelId].source || sel.value);
        updateProviderBadge(panelId);
    });
}

export function updateRemoteModalProfileList() {
    const sel = document.getElementById('nc-remote-saved-select');
    if (!sel) return;

    const { gdriveLinkProfiles, ncshareProfiles, ftpServerProfiles } = partitionRemoteProfiles(ncState.remoteProfiles);
    let html = `<option value="new">${t('nc_remote_new_profile', '➕ Yeni Bağlantı Ekle...')}</option>`;

    if (gdriveLinkProfiles.length > 0) {
        html += `<optgroup label="🔗 ${escapeHtml(t('nc_gdrive_links_group', 'Google Drive Paylaşım Bağlantıları'))}">`;
        gdriveLinkProfiles.forEach(p => {
            html += `<option value="${escapeHtml(p.id)}">🔗 ${escapeHtml(formatGDriveLinkDisplayName(p))}</option>`;
        });
        html += `</optgroup>`;
    }

    if (ncshareProfiles.length > 0) {
        html += `<optgroup label="🧲 ${escapeHtml(t('nc_ncshare_links_group', 'Magnet Paylaşımları (NCShare)'))}">`;
        ncshareProfiles.forEach(p => {
            html += `<option value="${escapeHtml(p.id)}">🧲 ${escapeHtml(formatNCShareDisplayName(p))}</option>`;
        });
        html += `</optgroup>`;
    }

    if (ftpServerProfiles.length > 0) {
        html += `<optgroup label="🌐 ${escapeHtml(t('nc_remote_servers', 'Uzak Sunucular (FTP / SFTP)'))}">`;
        ftpServerProfiles.forEach(p => {
            const isSFTP = (p.protocol || 'ftp').toLowerCase() === 'sftp';
            const protoIcon = isSFTP ? '🔐' : '🌐';
            const protoName = (p.protocol || 'FTP').toUpperCase();
            html += `<option value="${escapeHtml(p.id)}">${protoIcon} [${protoName}] ${escapeHtml(p.name || p.host)} (${escapeHtml(p.host)}:${p.port})</option>`;
        });
        html += `</optgroup>`;
    }

    sel.innerHTML = html;
    if (selectedRemoteProfileId && ncState.remoteProfiles.some(p => p.id === selectedRemoteProfileId)) {
        sel.value = selectedRemoteProfileId;
    } else {
        sel.value = 'new';
    }
    toggleDeleteProfileBtn();
}

function toggleDeleteProfileBtn() {
    const btnDel = document.getElementById('btn-nc-remote-delete-profile');
    const sel = document.getElementById('nc-remote-saved-select');
    if (btnDel && sel) {
        btnDel.style.display = (sel.value && sel.value !== 'new') ? 'inline-flex' : 'none';
    }
}

export function openRemoteModal(panelId = 'left', options = {}) {
    currentRemoteTargetPanelId = panelId;
    const modal = document.getElementById('nc-remote-modal');
    if (!modal) return;

    // Reset status box
    const statusEl = document.getElementById('nc-remote-status');
    if (statusEl) {
        statusEl.style.display = 'none';
        statusEl.textContent = '';
    }

    populateRemoteGDriveAccountSelect('');
    updateRemoteModalProfileList();
    const sel = document.getElementById('nc-remote-saved-select');

    const wantNewDefault = Boolean(options && options.defaultProtocol);
    if (typeof window?.go?.main?.App?.NCGetRemoteProfiles === 'function') {
        loadRemoteProfiles().then(() => {
            if (wantNewDefault && sel) {
                sel.value = 'new';
                toggleDeleteProfileBtn();
            }
        }).catch(() => {});
    }

    if (wantNewDefault) {
        const defaultProto = String(options.defaultProtocol).toLowerCase();
        if (sel) sel.value = 'new';
        clearRemoteForm();
        const protoSel = document.getElementById('nc-remote-proto');
        if (protoSel) protoSel.value = defaultProto;
        applyRemoteProtocolUI(defaultProto);
        modal.style.display = 'flex';
        const focusTargetId = defaultProto === 'gdrive_link'
            ? 'nc-remote-gdrive-url'
            : (defaultProto === 'ncshare' ? 'nc-remote-magnet' : 'nc-remote-name');
        setTimeout(() => document.getElementById(focusTargetId)?.focus(), 50);
        return;
    }

    if (sel && sel.value && sel.value !== 'new') {
        const found = ncState.remoteProfiles.find(p => p.id === sel.value);
        if (found) populateRemoteForm(found);
    } else {
        clearRemoteForm();
    }

    modal.style.display = 'flex';
}

export function closeRemoteModal() {
    const modal = document.getElementById('nc-remote-modal');
    if (modal) modal.style.display = 'none';
}

export function clearRemoteForm() {
    selectedRemoteProfileId = null;
    parsedNCShareMeta = { magnet: '', host_name: '' };
    parsedGDriveLinkMeta = { url: '', accountId: '', item_id: '', resource_key: '', owner_email: '', is_file: false };
    const nameInp = document.getElementById('nc-remote-name');
    const protoSel = document.getElementById('nc-remote-proto');
    const hostInp = document.getElementById('nc-remote-host');
    const portInp = document.getElementById('nc-remote-port');
    const userInp = document.getElementById('nc-remote-user');
    const passInp = document.getElementById('nc-remote-pass');
    const keyRow = document.getElementById('nc-remote-keypath-row');
    const keyInp = document.getElementById('nc-remote-keypath');
    const rootInp = document.getElementById('nc-remote-root');
    const passiveChk = document.getElementById('nc-remote-passive');
    const magnetInp = document.getElementById('nc-remote-magnet');
    const guestAliasInp = document.getElementById('nc-remote-guest-alias');
    const pinInp = document.getElementById('nc-remote-pin');
    const previewCard = document.getElementById('nc-remote-magnet-preview-card');
    const gdriveUrlInp = document.getElementById('nc-remote-gdrive-url');

    if (nameInp) nameInp.value = '';
    if (protoSel) protoSel.value = 'ftp';
    if (hostInp) hostInp.value = '';
    if (portInp) portInp.value = '21';
    if (userInp) userInp.value = 'anonymous';
    if (passInp) passInp.value = '';
    if (keyRow) keyRow.style.display = 'none';
    if (keyInp) keyInp.value = '';
    if (rootInp) rootInp.value = '/';
    if (passiveChk) passiveChk.checked = true;

    if (magnetInp) magnetInp.value = '';
    if (guestAliasInp) guestAliasInp.value = '';
    if (pinInp) pinInp.value = '';
    if (previewCard) {
        previewCard.textContent = '';
        previewCard.style.display = 'none';
    }
    if (gdriveUrlInp) gdriveUrlInp.value = '';
    populateRemoteGDriveAccountSelect('');
    renderGDriveLinkPreviewCard('hidden');
    applyRemoteProtocolUI('ftp');

    toggleDeleteProfileBtn();
}

export function populateRemoteForm(profile) {
    if (!profile) return;
    selectedRemoteProfileId = profile.id || null;

    const nameInp = document.getElementById('nc-remote-name');
    const protoSel = document.getElementById('nc-remote-proto');
    const hostInp = document.getElementById('nc-remote-host');
    const portInp = document.getElementById('nc-remote-port');
    const userInp = document.getElementById('nc-remote-user');
    const passInp = document.getElementById('nc-remote-pass');
    const keyInp = document.getElementById('nc-remote-keypath');
    const rootInp = document.getElementById('nc-remote-root');
    const passiveChk = document.getElementById('nc-remote-passive');
    const magnetInp = document.getElementById('nc-remote-magnet');
    const guestAliasInp = document.getElementById('nc-remote-guest-alias');
    const pinInp = document.getElementById('nc-remote-pin');
    const previewCard = document.getElementById('nc-remote-magnet-preview-card');
    const gdriveUrlInp = document.getElementById('nc-remote-gdrive-url');

    if (nameInp) nameInp.value = profile.name || '';
    const proto = (profile.protocol || 'ftp').toLowerCase();
    if (protoSel) protoSel.value = proto;

    applyRemoteProtocolUI(proto);

    if (proto === 'ncshare') {
        parsedNCShareMeta = {
            magnet: profile.magnet_uri || '',
            host_name: profile.host || extractMagnetHostName(profile.magnet_uri) || ''
        };
        parsedGDriveLinkMeta = { url: '', accountId: '', item_id: '', resource_key: '', owner_email: '', is_file: false };
        if (magnetInp) magnetInp.value = profile.magnet_uri || '';
        if (guestAliasInp) guestAliasInp.value = profile.client_alias || '';
        if (pinInp) pinInp.value = profile.pin || profile.password || '';
        if (previewCard) {
            previewCard.textContent = '';
            previewCard.style.display = 'none';
        }
        renderGDriveLinkPreviewCard('hidden');
    } else if (proto === 'gdrive_link') {
        const shareUrl = profile.share_url || (profile.drive_item_id ? `https://drive.google.com/drive/folders/${profile.drive_item_id}` : '');
        const accId = profile.drive_account_id || '';
        parsedNCShareMeta = { magnet: '', host_name: '' };
        parsedGDriveLinkMeta = {
            url: shareUrl,
            accountId: accId,
            item_id: profile.drive_item_id || '',
            resource_key: profile.drive_resource_key || '',
            owner_email: profile.drive_owner_email || '',
            is_file: Boolean(profile.drive_item_is_file)
        };
        if (gdriveUrlInp) gdriveUrlInp.value = shareUrl;
        populateRemoteGDriveAccountSelect(accId);
        renderGDriveLinkPreviewCard('hidden');
    } else {
        parsedNCShareMeta = { magnet: '', host_name: '' };
        parsedGDriveLinkMeta = { url: '', accountId: '', item_id: '', resource_key: '', owner_email: '', is_file: false };
        if (hostInp) hostInp.value = profile.host || '';
        if (portInp) portInp.value = profile.port || (proto === 'sftp' ? 22 : 21);
        if (userInp) userInp.value = profile.username || profile.user || '';
        if (passInp) passInp.value = profile.password || '';
        if (keyInp) keyInp.value = profile.key_path || profile.private_key_path || '';
        if (rootInp) rootInp.value = profile.root_path || '/';
        if (passiveChk) passiveChk.checked = (profile.passive !== undefined ? profile.passive : profile.passive_mode !== false);
        renderGDriveLinkPreviewCard('hidden');
    }

    toggleDeleteProfileBtn();
}

export function getRemoteFormData() {
    const protoSel = document.getElementById('nc-remote-proto');
    const proto = (protoSel ? protoSel.value : 'ftp').toLowerCase();
    const portVal = parseInt(document.getElementById('nc-remote-port')?.value || '0', 10);
    const defPort = proto === 'sftp' ? 22 : 21;

    let id = selectedRemoteProfileId;
    if (!id || id === 'new') {
        id = `remote_${Date.now()}`;
    }

    const savedProf = (selectedRemoteProfileId && selectedRemoteProfileId !== 'new')
        ? (ncState.remoteProfiles || []).find(p => p && p.id === selectedRemoteProfileId)
        : null;

    if (proto === 'ncshare') {
        const magnetVal = (document.getElementById('nc-remote-magnet')?.value || '').trim();
        const aliasVal = (document.getElementById('nc-remote-guest-alias')?.value || '').trim();
        const pinVal = (document.getElementById('nc-remote-pin')?.value || '').trim();
        const nameVal = (document.getElementById('nc-remote-name')?.value || '').trim() || 'NCShare';
        const resolvedHost = (parsedNCShareMeta.magnet === magnetVal && parsedNCShareMeta.host_name)
            ? parsedNCShareMeta.host_name
            : (extractMagnetHostName(magnetVal) || (savedProf && savedProf.magnet_uri === magnetVal ? (savedProf.host || '') : ''));

        return {
            id: id,
            name: nameVal,
            protocol: 'ncshare',
            magnet_uri: magnetVal,
            client_alias: aliasVal,
            pin: pinVal,
            password: pinVal,
            host: resolvedHost,
            port: 0,
            username: aliasVal,
            user: aliasVal,
            root_path: '/',
            passive: false,
            passive_mode: false,
            tls: false
        };
    }

    if (proto === 'gdrive_link') {
        const shareUrl = (document.getElementById('nc-remote-gdrive-url')?.value || '').trim();
        const accId = (document.getElementById('nc-remote-gdrive-account')?.value || '').trim();
        const nameVal = (document.getElementById('nc-remote-name')?.value || '').trim() || 'Google Drive Link';
        const sameParsedUrl = parsedGDriveLinkMeta.url === shareUrl;
        const resolvedOwnerEmail = sameParsedUrl
            ? (parsedGDriveLinkMeta.owner_email || '')
            : ((savedProf && savedProf.share_url === shareUrl) ? (savedProf.drive_owner_email || '') : '');

        return {
            id: id,
            name: nameVal,
            protocol: 'gdrive_link',
            share_url: shareUrl,
            drive_account_id: accId,
            drive_item_id: sameParsedUrl ? parsedGDriveLinkMeta.item_id : '',
            drive_resource_key: sameParsedUrl ? parsedGDriveLinkMeta.resource_key : '',
            drive_owner_email: resolvedOwnerEmail,
            drive_item_is_file: sameParsedUrl ? Boolean(parsedGDriveLinkMeta.is_file) : false,
            host: '',
            port: 0,
            username: '',
            user: '',
            password: '',
            root_path: '/',
            passive: false,
            passive_mode: false,
            tls: false
        };
    }

    const userVal = (document.getElementById('nc-remote-user')?.value || '').trim();
    const keyPathVal = (document.getElementById('nc-remote-keypath')?.value || '').trim();
    const isPassive = document.getElementById('nc-remote-passive')?.checked ?? true;

    return {
        id: id,
        name: (document.getElementById('nc-remote-name')?.value || '').trim() || (document.getElementById('nc-remote-host')?.value || '').trim() || 'Remote Server',
        protocol: proto,
        host: (document.getElementById('nc-remote-host')?.value || '').trim(),
        port: (portVal > 0) ? portVal : defPort,
        username: userVal,
        user: userVal,
        password: document.getElementById('nc-remote-pass')?.value || '',
        key_path: keyPathVal,
        private_key_path: keyPathVal,
        root_path: (document.getElementById('nc-remote-root')?.value || '').trim() || '/',
        passive: isPassive,
        passive_mode: isPassive,
        tls: proto === 'ftps'
    };
}

function showRemoteStatus(msg, isSuccess = true) {
    const statusEl = document.getElementById('nc-remote-status');
    if (!statusEl) return;
    statusEl.style.display = 'block';
    statusEl.style.background = isSuccess ? 'rgba(34, 197, 94, 0.15)' : 'rgba(239, 68, 68, 0.15)';
    statusEl.style.color = isSuccess ? '#16a34a' : '#dc2626';
    statusEl.style.border = isSuccess ? '1px solid #86efac' : '1px solid #fca5a5';
    statusEl.textContent = (isSuccess ? '✅ ' : '❌ ') + msg;
}

/**
 * SFTP host key / FTPS certificate pinning (TOFU) — mismatch handling.
 * The backend rejects a server whose identity differs from the one recorded on
 * first connection; its error contains HOSTKEY_MISMATCH_MARKER and
 * "target=<proto>|<host:port> stored_alg=.. stored_fp=.. new_alg=.. new_fp=..".
 */
const HOSTKEY_MISMATCH_MARKER = '[HOSTKEY_MISMATCH]';
const hostKeyPrompts = new Map(); // profileId -> Promise<boolean> (one dialog per profile)

function ncErrorText(err) {
    if (err && typeof err === 'object' && err.message) return String(err.message);
    return String(err ?? '');
}

export function isHostKeyMismatchError(err) {
    return ncErrorText(err).includes(HOSTKEY_MISMATCH_MARKER);
}

export function parseHostKeyMismatch(err) {
    const msg = ncErrorText(err);
    const pick = (name) => {
        const m = msg.match(new RegExp(`(?:^|\\s)${name}=(\\S+)`));
        return m ? m[1] : '';
    };
    const target = pick('target');
    const sep = target.indexOf('|');
    return {
        protocol: sep >= 0 ? target.slice(0, sep) : '',
        hostPort: sep >= 0 ? target.slice(sep + 1) : target,
        storedAlg: pick('stored_alg'),
        storedFp: pick('stored_fp'),
        newAlg: pick('new_alg'),
        newFp: pick('new_fp')
    };
}

/**
 * Shows the "server identity changed" warning. Only if the user explicitly
 * confirms, exactly the fingerprint shown in the dialog is pinned
 * (NCTrustKnownHost) and true is returned so the caller retries. If the retry
 * meets yet another key, the backend refuses it and this dialog appears again
 * (no automatic second trust). Cancel changes nothing. The dialog sets the message with textContent, so the
 * dynamic values (host, fingerprints) are never interpreted as HTML.
 */
function promptHostKeyMismatch(err, profileId) {
    const key = profileId || '__unsaved__';
    if (hostKeyPrompts.has(key)) return hostKeyPrompts.get(key);
    const p = runHostKeyMismatchDialog(err, profileId).finally(() => hostKeyPrompts.delete(key));
    hostKeyPrompts.set(key, p);
    return p;
}

async function runHostKeyMismatchDialog(err, profileId) {
    const info = parseHostKeyMismatch(err);
    const profile = profileId ? (ncState.remoteProfiles || []).find(p => p && p.id === profileId) : null;
    const serverName = profile
        ? `${profile.name || profile.host} (${info.hostPort || `${profile.host}:${profile.port}`})`
        : (info.hostPort || '?');
    const proto = (info.protocol || (profile && profile.protocol) || '').toUpperCase();
    const title = t('nc_hostkey_mismatch_title', '⚠️ Sunucu Kimliği Değişti');

    const lines = [
        t('nc_hostkey_mismatch_intro', 'UYARI: Sunucunun kimliği (anahtar/sertifika) ilk bağlantıda kaydedilenden farklı! Bağlantı güvenlik nedeniyle reddedildi.'),
        '',
        `${t('nc_hostkey_server', 'Sunucu')}: ${serverName}${proto ? ` [${proto}]` : ''}`,
        `${t('nc_hostkey_stored_fp', 'Kayıtlı parmak izi')}: ${info.storedAlg} ${info.storedFp}`.trim(),
        `${t('nc_hostkey_new_fp', 'Yeni parmak izi')}: ${info.newAlg} ${info.newFp}`.trim(),
        '',
        t('nc_hostkey_attack_warning', 'Sunucu yeniden kurulmuş veya anahtarı/sertifikası yenilenmiş olabilir; ancak bu durum bağlantınızı dinleyen bir ortadaki adam (MITM) saldırısının da işareti olabilir. Değişikliği sunucu yöneticisiyle doğrulamadan devam etmeyin.')
    ];

    if (!profileId) {
        lines.push('', t('nc_hostkey_save_profile_first', 'Yeni anahtarı kabul edebilmek için önce profili kaydedin ve ardından tekrar deneyin.'));
        await showAppAlert(lines.join('\n'), title);
        return false;
    }

    if (!info.newAlg || !info.newFp) {
        // Without the presented fingerprint there is nothing the user could verify and trust.
        lines.push('', t('nc_hostkey_trust_failed', 'Yeni sunucu anahtarı kaydedilemedi'));
        await showAppAlert(lines.join('\n'), title);
        return false;
    }

    lines.push('', t('nc_hostkey_confirm_question', 'Yukarıda gösterilen yeni parmak izini kaydedip bu sunucuya güvenmek ve yeniden bağlanmak istiyor musunuz?'));
    const accepted = await showAppConfirm(lines.join('\n'), title, { dangerous: true });
    if (!accepted) return false;

    try {
        await callApp('NCTrustKnownHost', profileId, info.newAlg, info.newFp);
        logAction('WARNING', tf('log_ui_tabncommander_02', 'NCommander: {p0} için yeni sunucu anahtarı kullanıcı onayıyla kaydedildi: {p1} {p2}', { p0: serverName, p1: info.newAlg, p2: info.newFp }));
        return true;
    } catch (trustErr) {
        await showAppAlert(`${t('nc_hostkey_trust_failed', 'Yeni sunucu anahtarı kaydedilemedi')}: ${ncErrorText(trustErr)}`, title);
        return false;
    }
}

function isRemoteProfileSource(source) {
    return !!source && (ncState.remoteProfiles || []).some(p => p && p.id === source);
}

async function retryPanelAfterHostKeyMismatch(panelId, source, targetPath, keepSelection, err) {
    const accepted = await promptHostKeyMismatch(err, source);
    // Retry only if the panel still shows the same source (user may have navigated away).
    if (accepted && ncState.panels[panelId]?.source === source) {
        loadPanel(panelId, targetPath, keepSelection);
    }
}

async function hydrateGDriveLinkProfile(profile) {
    if (!profile || profile.protocol !== 'gdrive_link') return profile;
    const rawUrl = String(profile.share_url || '').trim();
    if (!rawUrl || (profile.drive_item_id && profile.drive_owner_email)) return profile;
    try {
        const preview = await callApp('NCParseGDriveLink', rawUrl, profile.drive_account_id || '');
        if (preview && preview.item_id) {
            profile.drive_item_id = preview.item_id;
            profile.drive_resource_key = preview.resource_key || '';
            profile.drive_item_is_file = !preview.is_folder;
            if (!profile.drive_owner_email && (preview.owner_email || preview.account_email)) {
                profile.drive_owner_email = preview.owner_email || preview.account_email;
            }
            if ((!profile.name || profile.name === 'Google Drive Link' || profile.name === 'Remote Server') && preview.name) {
                profile.name = preview.name;
            }
            parsedGDriveLinkMeta = {
                url: rawUrl,
                accountId: profile.drive_account_id || '',
                item_id: preview.item_id,
                resource_key: preview.resource_key || '',
                owner_email: profile.drive_owner_email || '',
                is_file: !preview.is_folder
            };
        }
    } catch (_) { /* connect/save backend validation handles parse errors cleanly */ }
    return profile;
}

export async function testRemoteConnection() {
    const profile = getRemoteFormData();
    if (profile.protocol === 'ncshare') {
        if (!profile.magnet_uri) {
            showRemoteStatus(t('nc_remote_err_no_magnet', 'Lütfen geçerli bir NCShare magnet bağlantısı (ncshare://...) girin.'), false);
            return;
        }
        showRemoteStatus(t('nc_remote_testing', 'Bağlantı test ediliyor...'), true);
        try {
            const preview = await callApp('NCParseMagnetURI', profile.magnet_uri);
            if (preview) {
                showRemoteStatus(t('nc_remote_test_ok', 'Bağlantı başarılı! Sunucu ve dizin doğrulandı.'), true);
            }
        } catch (err) {
            showRemoteStatus(`${t('nc_remote_test_failed', 'Bağlantı başarısız')}: ${err?.message || err}`, false);
        }
        return;
    }

    if (profile.protocol === 'gdrive_link') {
        if (!profile.share_url && !profile.drive_item_id) {
            showRemoteStatus(t('nc_remote_err_no_gdrive_link', 'Lütfen geçerli bir Google Drive paylaşım bağlantısı girin.'), false);
            return;
        }
        showRemoteStatus(t('nc_remote_testing', 'Bağlantı test ediliyor...'), true);
        try {
            await handleGDriveLinkInput(profile.share_url);
            const ok = await callApp('NCTestRemoteConnection', getRemoteFormData());
            if (ok) {
                showRemoteStatus(t('nc_remote_test_ok', 'Bağlantı başarılı! Sunucu ve dizin doğrulandı.'), true);
            } else {
                showRemoteStatus(t('nc_remote_test_failed', 'Bağlantı başarısız! Lütfen bilgileri kontrol edin.'), false);
            }
        } catch (err) {
            showRemoteStatus(`${t('nc_remote_test_failed', 'Bağlantı başarısız')}: ${err?.message || err}`, false);
        }
        return;
    }

    if (!profile.host) {
        showRemoteStatus(t('nc_remote_err_no_host', 'Lütfen geçerli bir sunucu adresi (Host) girin.'), false);
        return;
    }

    showRemoteStatus(t('nc_remote_testing', 'Bağlantı test ediliyor...'), true);

    try {
        const ok = await callApp('NCTestRemoteConnection', profile);
        if (ok) {
            showRemoteStatus(t('nc_remote_test_ok', 'Bağlantı başarılı! Sunucu ve dizin doğrulandı.'), true);
        } else {
            showRemoteStatus(t('nc_remote_test_failed', 'Bağlantı başarısız! Lütfen bilgileri kontrol edin.'), false);
        }
    } catch (err) {
        showRemoteStatus(`${t('nc_remote_test_failed', 'Bağlantı başarısız')}: ${err.message || String(err)}`, false);
        if (isHostKeyMismatchError(err)) {
            // Trusting works on the saved profile, so it is offered only when the
            // form still targets the saved server (same protocol/host/port).
            const saved = (selectedRemoteProfileId && selectedRemoteProfileId !== 'new')
                ? (ncState.remoteProfiles || []).find(p => p && p.id === selectedRemoteProfileId) : null;
            const savedProto = String(saved?.protocol || '').toLowerCase();
            const savedPort = Number(saved?.port) || (savedProto === 'sftp' ? 22 : 21);
            const sameTarget = !!saved
                && String(saved.host || '').trim().toLowerCase() === String(profile.host || '').toLowerCase()
                && savedPort === Number(profile.port)
                && savedProto === profile.protocol;
            const savedId = sameTarget ? saved.id : '';
            // Each retry needs a fresh explicit confirmation if the key changes again.
            if (await promptHostKeyMismatch(err, savedId)) {
                return testRemoteConnection();
            }
        }
    }
}

export async function saveRemoteProfile() {
    const profile = getRemoteFormData();
    if (profile.protocol === 'ncshare') {
        if (!profile.magnet_uri) {
            showRemoteStatus(t('nc_remote_err_no_magnet', 'Lütfen geçerli bir NCShare magnet bağlantısı (ncshare://...) girin.'), false);
            return;
        }
    } else if (profile.protocol === 'gdrive_link') {
        if (!profile.share_url && !profile.drive_item_id) {
            showRemoteStatus(t('nc_remote_err_no_gdrive_link', 'Lütfen geçerli bir Google Drive paylaşım bağlantısı girin.'), false);
            return;
        }
        await hydrateGDriveLinkProfile(profile);
    } else if (!profile.host) {
        showRemoteStatus(t('nc_remote_err_no_host', 'Lütfen geçerli bir sunucu adresi (Host) girin.'), false);
        return;
    }

    try {
        await callApp('NCSaveRemoteProfile', profile);
        selectedRemoteProfileId = profile.id;
        await loadRemoteProfiles();
        const sel = document.getElementById('nc-remote-saved-select');
        if (sel) sel.value = profile.id;
        toggleDeleteProfileBtn();
        showRemoteStatus(t('nc_remote_saved_msg', 'Uzak sunucu profili başarıyla kaydedildi.'), true);
    } catch (err) {
        showRemoteStatus(`${t('err_save', 'Kaydetme hatası')}: ${err.message || String(err)}`, false);
    }
}

export async function deleteRemoteProfile() {
    const sel = document.getElementById('nc-remote-saved-select');
    const id = (sel && sel.value && sel.value !== 'new') ? sel.value : selectedRemoteProfileId;
    if (!id || id === 'new') return;

    const confirmed = await showAppConfirm(
        t('nc_remote_confirm_delete', 'Bu kayıtlı uzak sunucu profilini silmek istediğinize emin misiniz?'),
        t('btn_delete', 'Sil')
    );
    if (!confirmed) return;

    const btnDel = document.getElementById('btn-nc-remote-delete-profile');
    if (btnDel) btnDel.disabled = true;

    try {
        await callApp('NCDeleteRemoteProfile', id);
        const affectedPanels = ['left', 'right'].filter(pid => ncState.panels[pid]?.source === id);
        selectedRemoteProfileId = null;
        ncState.remoteProfiles = (ncState.remoteProfiles || []).filter(p => p && p.id !== id);
        updateSourceSelects();
        updateRemoteModalProfileList();
        await loadRemoteProfiles();
        clearRemoteForm();
        if (sel) sel.value = 'new';
        toggleDeleteProfileBtn();

        const defLocalPath = ncState.drives?.[0]?.full_path || (window.runtime?.Environment?.()?.platform === 'windows' ? 'C:\\' : '/');
        for (const pid of affectedPanels) {
            ncState.panels[pid].source = 'local';
            const srcSel = document.getElementById(`nc-${pid}-source-select`);
            if (srcSel) srcSel.value = 'local';
            loadPanel(pid, defLocalPath);
        }

        showRemoteStatus(t('nc_remote_deleted_msg', 'Profil başarıyla silindi.'), true);
    } catch (err) {
        showRemoteStatus(`${t('err_delete', 'Silme hatası')}: ${err.message || String(err)}`, false);
    } finally {
        if (btnDel) btnDel.disabled = false;
    }
}

export async function connectRemoteProfile() {
    const profile = getRemoteFormData();
    if (profile.protocol === 'ncshare') {
        if (!profile.magnet_uri) {
            showRemoteStatus(t('nc_remote_err_no_magnet', 'Lütfen geçerli bir NCShare magnet bağlantısı (ncshare://...) girin.'), false);
            return;
        }
    } else if (profile.protocol === 'gdrive_link') {
        if (!profile.share_url && !profile.drive_item_id) {
            showRemoteStatus(t('nc_remote_err_no_gdrive_link', 'Lütfen geçerli bir Google Drive paylaşım bağlantısı girin.'), false);
            return;
        }
        await hydrateGDriveLinkProfile(profile);
    } else if (!profile.host) {
        showRemoteStatus(t('nc_remote_err_no_host', 'Lütfen geçerli bir sunucu adresi (Host) girin.'), false);
        return;
    }

    showRemoteStatus(t('nc_remote_connecting', 'Bağlanılıyor...'), true);

    try {
        // Automatically save/update profile in settings
        await callApp('NCSaveRemoteProfile', profile);
        selectedRemoteProfileId = profile.id;
        await loadRemoteProfiles();

        const rootPath = await callApp('NCConnectRemote', profile);
        const panelId = currentRemoteTargetPanelId || 'left';
        
        ncState.panels[panelId].source = profile.id;
        const sourceSel = document.getElementById(`nc-${panelId}-source-select`);
        if (sourceSel) {
            sourceSel.value = profile.id;
        }

        closeRemoteModal();
        loadPanel(panelId, rootPath || profile.root_path || '/');
    } catch (err) {
        showRemoteStatus(`${t('err_connection', 'Bağlantı hatası')}: ${err.message || String(err)}`, false);
    }
}

/**
 * Switch active panel
 */
export function setActivePanel(panelId) {
    ncState.activePanelId = panelId;
    const leftEl = document.getElementById('nc-panel-left');
    const rightEl = document.getElementById('nc-panel-right');
    const indicator = document.getElementById('nc-active-panel-indicator');
    const btnMobileLeft = document.getElementById('btn-nc-mobile-left');
    const btnMobileRight = document.getElementById('btn-nc-mobile-right');

    if (panelId === 'left') {
        leftEl?.classList.add('nc-panel-active', 'nc-mobile-active');
        rightEl?.classList.remove('nc-panel-active', 'nc-mobile-active');
        btnMobileLeft?.classList.add('active');
        btnMobileRight?.classList.remove('active');
        if (indicator) indicator.textContent = t('nc_active_left', 'Aktif: Sol Panel');
    } else {
        rightEl?.classList.add('nc-panel-active', 'nc-mobile-active');
        leftEl?.classList.remove('nc-panel-active', 'nc-mobile-active');
        btnMobileRight?.classList.add('active');
        btnMobileLeft?.classList.remove('active');
        if (indicator) indicator.textContent = t('nc_active_right', 'Aktif: Sağ Panel');
    }
    updateSortIndicators(panelId);
}

// Set by App.NCListEntries for a Dropbox account without a usable app key.
const DROPBOX_KEY_MISSING_MARKER = '[DROPBOX_APP_KEY_MISSING]';

/**
 * Load directory contents for a panel
 */
export async function loadPanel(panelId, targetPath, keepSelection = false) {
    const panel = ncState.panels[panelId];
    updateProviderBadge(panelId);
    const sourceSelect = document.getElementById(`nc-${panelId}-source-select`);
    if (sourceSelect) sourceSelect.title = getSourceLabel(panel.source);
    panel.isLoading = true;
    if (!keepSelection) {
        panel.selectedItems.clear();
        panel.selectedIndex = -1;
        panel.lastAnchorIndex = -1;
    }

    if (panel.source === 'local') {
        const myCompNames = [
            'bilgisayarım', 'bu bilgisayar', 'this pc', 'my computer', 'arbeitsplatz', 
            'dieser pc', 'ce pc', 'este equipo', 'mi pc', 'этот компьютер', 'мой компьютер', 
            'هذا الكمبيوتر', 'این رایانه', 'αυτός ο υπολογιστής', 
            (t('nc_my_computer', 'Bu Bilgisayar') || '').toLowerCase()
        ];
        if (myCompNames.includes((targetPath || '').trim().toLowerCase())) {
            targetPath = '';
        }
    } else {
        if (!targetPath || targetPath === '.' || targetPath === '..') {
            targetPath = '/';
        }
    }
    panel.currentPath = targetPath || (panel.source === 'local' ? '' : '/');

    const pathInput = document.getElementById(`nc-${panelId}-path-input`);
    if (pathInput) {
        pathInput.value = isComputerRoot(panel) 
            ? t('nc_my_computer', 'Bu Bilgisayar') 
            : (panel.currentPath || (panel.source === 'local' ? t('nc_my_computer', 'Bu Bilgisayar') : '/'));
    }
    renderBreadcrumbs(panelId);
    applyColumnConfig();

    const tbody = document.getElementById(`nc-${panelId}-tbody`);
    if (tbody) {
        tbody.innerHTML = `<tr><td colspan="${getVisibleColumnCount(panelId)}" class="nc-loading-cell">⏳ ${escapeHtml(t('loading', 'Yükleniyor...'))}</td></tr>`;
    }

    try {
        const entries = await callApp('NCListEntries', panel.source, targetPath);
        panel.entries = Array.isArray(entries) ? entries : [];
        applyFilter(panelId);
        refreshPanelDiffMarks(panelId);
    } catch (err) {
        console.error(`Panel (${panelId}) listeleme hatası:`, err);
        panel.entries = [];
        panel.filteredEntries = [];
        if (tbody) {
            const keyMissing = ncErrorText(err).includes(DROPBOX_KEY_MISSING_MARKER);
            const detail = keyMissing
                ? `${escapeHtml(t('nc_dbx_key_missing', 'Dropbox anahtarı eksik. Kurulum ekranından anahtarınızı girin veya içe aktarın.'))}<br><button type="button" class="btn btn-primary btn-compact nc-dbx-setup-btn">${escapeHtml(t('nc_dbx_open_setup', 'Kurulumu Aç'))}</button>`
                : `${escapeHtml(t('title_error', 'Hata'))}: ${escapeHtml(err.message || String(err))}`;
            tbody.innerHTML = `<tr><td colspan="${getVisibleColumnCount(panelId)}" class="nc-error-cell">⚠️ ${detail}</td></tr>`;
            tbody.querySelector?.('.nc-dbx-setup-btn')?.addEventListener('click', () => window.openDropboxSetupGuide?.());
        }
        updatePanelFooter(panelId);
        panel.diffMarks = null;
        updateDiffBanner(panelId);
        // Changed SFTP host key / FTPS certificate: ask the user (not awaited, so
        // the panel leaves its loading state); retry after an explicit trust.
        if (isHostKeyMismatchError(err) && isRemoteProfileSource(panel.source)) {
            retryPanelAfterHostKeyMismatch(panelId, panel.source, targetPath, keepSelection, err);
        }
    } finally {
        panel.isLoading = false;
    }
}

/**
 * Filter entries
 */
function applyFilter(panelId) {
    const panel = ncState.panels[panelId];
    let q = (panel.filterText || '').trim();

    if (!q) {
        panel.filteredEntries = [...panel.entries];
    } else {
        // Smart keyboard prefixes:
        // d:term or /term -> Directory only
        // f:term -> File only
        let mode = 'default';
        const lowerQ = q.toLocaleLowerCase('tr');
        if (lowerQ.startsWith('d:') || lowerQ.startsWith('/')) {
            mode = 'dir_only';
            q = lowerQ.startsWith('d:') ? q.slice(2).trim() : q.slice(1).trim();
        } else if (lowerQ.startsWith('f:')) {
            mode = 'file_only';
            q = q.slice(2).trim();
        }

        const terms = q.split(/[;,|]/).map(t => t.trim()).filter(Boolean);

        panel.filteredEntries = panel.entries.filter(e => {
            // Guarantee: '..' (parent directory link) is NEVER filtered out
            if (e.name === '..' || e.full_path === '..') return true;

            const isMatch = terms.length === 0 || terms.some(t => matchWildcard(e.name, t));

            if (mode === 'dir_only') {
                if (!e.is_dir) return false;
                return isMatch;
            }

            if (mode === 'file_only') {
                if (e.is_dir) return false;
                return isMatch;
            }

            // Default mode: check checkbox state (filterFolders)
            if (e.is_dir) {
                // If checkbox is checked, filter folders too
                if (panel.filterFolders) {
                    return isMatch;
                }
                // If unchecked (normal status), keep folders always visible
                return true;
            }

            // Regular files
            return isMatch;
        });
    }

    sortEntries(panelId);
    renderTable(panelId);
}

/**
 * Sort entries
 */
function sortEntries(panelId) {
    const panel = ncState.panels[panelId];
    const { sortField, sortAsc } = panel;

    panel.filteredEntries.sort((a, b) => {
        const aVirtual = isSharedWithMeVirtualEntry(a);
        const bVirtual = isSharedWithMeVirtualEntry(b);
        if (aVirtual !== bVirtual) {
            return aVirtual ? -1 : 1;
        }
        // Directories always on top
        if (a.is_dir !== b.is_dir) {
            return a.is_dir ? -1 : 1;
        }

        let res = 0;
        if (sortField === 'size') {
            res = (a.size || 0) - (b.size || 0);
        } else if (sortField === 'date') {
            const da = a.modified_utc ? new Date(a.modified_utc).getTime() : 0;
            const db = b.modified_utc ? new Date(b.modified_utc).getTime() : 0;
            res = da - db;
        } else if (sortField === 'ext') {
            res = (a.extension || '').localeCompare(b.extension || '');
        } else if (sortField === 'owner') {
            res = (a.shared_by || '').localeCompare(b.shared_by || '');
        } else {
            res = (a.name || '').localeCompare(b.name || '');
        }

        return sortAsc ? res : -res;
    });
}

/**
 * Render panel table
 */
function renderTable(panelId) {
    const panel = ncState.panels[panelId];
    const tbody = document.getElementById(`nc-${panelId}-tbody`);
    if (!tbody) return;

    tbody.innerHTML = '';

    // Container context menu (empty space click)
    const panelEl = document.getElementById(`nc-panel-${panelId}`);
    const tableContainer = panelEl ? panelEl.querySelector('.nc-table-container') : null;
    const handleEmptySpaceContextMenu = (e) => {
        if (e.target.closest('.nc-row, thead, input, select, button, .nc-col-resizer')) return;
        e.preventDefault();
        e.stopPropagation();
        setActivePanel(panelId);
        showContextMenu(e.clientX, e.clientY);
    };

    tbody.oncontextmenu = handleEmptySpaceContextMenu;
    const handleEmptySpaceClick = (e) => {
        if (e?.target?.closest?.('.nc-row, thead, input, select, button, .nc-col-resizer, .nc-share-badge')) return;
        if (e?.stopPropagation) e.stopPropagation();
        setActivePanel(panelId);
        clearSelection(panelId);
    };
    tbody.onclick = handleEmptySpaceClick;
    if (tableContainer) {
        tableContainer.oncontextmenu = handleEmptySpaceContextMenu;
        tableContainer.onclick = handleEmptySpaceClick;
    }

    // Add ".." parent folder entry if not at root
    const showParent = canGoUp(panel);
    if (showParent) {
        const upTr = document.createElement('tr');
        upTr.className = 'nc-row nc-row-up';
        upTr.innerHTML = `
            <td class="col-name"><span class="nc-icon">📁</span> <strong>..</strong></td>
            <td class="col-owner"></td>
            <td class="col-ext">${escapeHtml(t('nc_btn_up_title', 'Üst Klasör'))}</td>
            <td class="col-size">&lt;UP&gt;</td>
            <td class="col-date">-</td>
        `;
        upTr.onclick = (e) => {
            if (e?.stopPropagation) e.stopPropagation();
            setActivePanel(panelId);
            panel.selectedItems.clear();
            panel.selectedIndex = -1;
            panel.lastAnchorIndex = -1;
            syncRowSelectionUI(panelId);
        };
        upTr.ondblclick = () => navigateUp(panelId);
        tbody.appendChild(upTr);
    }

    if (panel.filteredEntries.length === 0 && !showParent) {
        tbody.innerHTML = `<tr><td colspan="${getVisibleColumnCount(panelId)}" class="nc-empty-cell">${escapeHtml(t('nc_empty_folder', 'Klasör boş.'))}</td></tr>`;
        updatePanelFooter(panelId);
        updateSortIndicators(panelId);
        return;
    }

    panel.filteredEntries.forEach((entry, idx) => {
        const tr = document.createElement('tr');
        tr.className = 'nc-row';
        tr.dataset.index = idx;
        tr.dataset.path = entry.full_path;
        if (entry.drive_id) {
            tr.dataset.driveId = entry.drive_id;
        }

        const isVirtualSharedRoot = isSharedWithMeVirtualEntry(entry);
        if (isVirtualSharedRoot) {
            tr.classList.add('nc-row-virtual');
        }

        if (idx === panel.selectedIndex) {
            tr.classList.add('nc-row-cursor');
        }
        if (panel.selectedItems.has(getEntryKey(entry))) {
            tr.classList.add('nc-row-selected');
        }
        applyDiffMarkToRow(tr, diffMarkForEntry(panel, entry));

        const isDrive = entry.full_path && /^[A-Za-z]:\\?$/.test(entry.full_path);
        const icon = isVirtualSharedRoot ? '👥' : (isDrive ? '💽' : (entry.is_dir ? '📁' : getFileIcon(entry.extension)));

        let displayName = entry.name;
        if (isVirtualSharedRoot) {
            displayName = t('shared_with_me_folder', entry.name || 'Benimle Paylaşılanlar');
        } else if (['Sistem Kökü', 'Kullanıcı Alanı', 'Harici / Bağlı Disk'].includes(entry.type_label)) {
            displayName = localizeDriveName(entry.name);
        } else if (isDrive) {
            const driveLetter = entry.full_path.substring(0, 2) + '\\';
            displayName = `${driveLetter} (${t('nc_drive_suffix', 'Sürücü')})`;
        }

        let typeLabel = entry.type_label;
        if (isDrive || entry.type_label === 'Yerel Disk' || entry.type_label === 'Local Disk') {
            typeLabel = t('nc_local_disk', 'Yerel Disk');
        } else if (entry.is_dir) {
            typeLabel = t('nc_type_folder', 'Klasör');
        } else {
            typeLabel = entry.type_label ? localizeTypeLabel(entry.type_label) : t('ftype_file', 'Dosya');
        }

        let badgeHtml = '';
        if (entry.is_dir && entry.is_shared) {
            const isOnline = (entry.share_active_count || 0) > 0;
            const badgeCls = isOnline ? 'nc-share-badge nc-share-badge-icon online' : 'nc-share-badge nc-share-badge-icon idle';
            const badgeTitle = isOnline
                ? `${t('nc_share_badge_online_hint', 'Aktif bağlı kullanıcı var')} (${entry.share_active_count} ${t('nc_share_active_users', 'Canlı')})`
                : t('nc_share_badge_idle_hint', 'Paylaşımda (Bağlantı bekleniyor)');
            badgeHtml += ` <span class="${badgeCls}" data-badge-kind="magnet" data-share-id="${escapeHtml(entry.share_id || '')}" data-full-path="${escapeHtml(entry.full_path || '')}" title="${escapeHtml(badgeTitle)}" aria-label="${escapeHtml(badgeTitle)}">🧲</span>`;
        }
        if (entry.weblink_shared) {
            const wlCount = entry.weblink_count || 1;
            const wlBaseTitle = t('nc_weblink_badge_hint', 'Tarayıcı indirme linki (Web Link) aktif — yönetmek için tıklayın');
            const wlTitle = wlCount > 1 ? `${wlBaseTitle} (${wlCount})` : wlBaseTitle;
            badgeHtml += ` <span class="nc-share-badge nc-share-badge-icon weblink" data-badge-kind="weblink" data-share-id="${escapeHtml(entry.weblink_share_id || '')}" data-full-path="${escapeHtml(entry.full_path || '')}" title="${escapeHtml(wlTitle)}" aria-label="${escapeHtml(wlTitle)}">🔗</span>`;
        }
        const ownerEmail = isVirtualSharedRoot ? '' : (entry.shared_by || '');

        tr.innerHTML = `
            <td class="col-name"><span class="nc-icon">${icon}</span> <span class="nc-name-text">${escapeHtml(displayName)}</span>${badgeHtml}</td>
            <td class="col-owner" title="${escapeHtml(ownerEmail)}">${escapeHtml(ownerEmail)}</td>
            <td class="col-ext">${escapeHtml(typeLabel)}</td>
            <td class="col-size">${entry.is_dir ? '&lt;DIR&gt;' : escapeHtml(entry.size_display || '0 B')}</td>
            <td class="col-date">${escapeHtml(entry.mod_time_str || '-')}</td>
        `;

        tr.onclick = (e) => {
            const badge = e.target.closest('.nc-share-badge');
            if (badge) {
                e.stopPropagation();
                if (badge.dataset.badgeKind === 'weblink') {
                    openWebLinkManagerModal('live');
                } else {
                    openNCShareMonitorModal(badge.dataset.shareId || badge.dataset.fullPath);
                }
                return;
            }
            setActivePanel(panelId);
            handleRowClick(panelId, idx, e);
        };

        tr.oncontextmenu = (e) => {
            handleRowContextMenu(panelId, idx, entry, e);
        };

        tr.ondblclick = () => {
            setActivePanel(panelId);
            openEntry(panelId, entry);
        };

        tbody.appendChild(tr);
    });

    // Ensure selected row is visible
    ensureRowVisible(panelId);
    updatePanelFooter(panelId);
    updateSortIndicators(panelId);
}

function ensureRowVisible(panelId) {
    const tbody = document.getElementById(`nc-${panelId}-tbody`);
    if (!tbody) return;
    const row = tbody.querySelector(`.nc-row-cursor`);
    if (row) {
        row.scrollIntoView({ block: 'nearest' });
    }
}

function updatePanelFooter(panelId) {
    const panel = ncState.panels[panelId];
    const footer = document.getElementById(`nc-${panelId}-status-text`);
    if (!footer) return;

    let dirCount = 0;
    let fileCount = 0;
    let totalSize = 0;

    panel.filteredEntries.forEach(e => {
        if (e.is_dir) dirCount++;
        else {
            fileCount++;
            totalSize += (e.size || 0);
        }
    });

    const selectedCount = panel.selectedItems.size;
    const itemsUnit = t('nc_footer_items_unit', 'öğe');
    const selectedUnit = t('nc_footer_selected_unit', 'seçili');

    let statusText = `${tf('nc_footer_counts', '{files} dosya, {dirs} klasör', { files: fileCount, dirs: dirCount })} (${formatBytes(totalSize)})`;
    if (selectedCount > 0) {
        statusText += ` | 🌟 ${selectedCount} ${itemsUnit} ${selectedUnit}`;
    }
    footer.textContent = statusText;
}

function canGoUp(panel) {
    if (panel.source === 'local') {
        if (panel.currentPath.includes('::')) return true;
        return !isComputerRoot(panel);
    }
    return panel.currentPath !== '/' && panel.currentPath !== '';
}

function navigateUp(panelId) {
    const panel = ncState.panels[panelId];
    if (panel.source === 'local') {
        if (panel.currentPath.includes('::')) {
            const parts = panel.currentPath.split('::');
            const archivePath = parts[0];
            const inner = (parts[1] || '').replace(/^\/+|\/+$/g, '');
            const lastSlash = inner.lastIndexOf('/');
            if (lastSlash < 0 || !inner) {
                // Exit archive back to parent directory of the zip
                const dir = archivePath.substring(0, Math.max(archivePath.lastIndexOf('/'), archivePath.lastIndexOf('\\')));
                loadPanel(panelId, dir || '');
            } else {
                loadPanel(panelId, `${archivePath}::/${inner.substring(0, lastSlash)}`);
            }
            return;
        }

        const cur = panel.currentPath.replace(/[/\\]+$/, '');
        const lastSlash = Math.max(cur.lastIndexOf('/'), cur.lastIndexOf('\\'));
        if (lastSlash < 0 || cur.endsWith(':')) {
            loadPanel(panelId, ''); // Go to Computer root
        } else {
            let parent = cur.substring(0, lastSlash);
            if (parent.endsWith(':')) parent += '\\';
            loadPanel(panelId, parent || '');
        }
    } else {
        const cur = (panel.currentPath || '').replace(/\/+$/, '');
        const lastSlash = cur.lastIndexOf('/');
        if (lastSlash <= 0) {
            loadPanel(panelId, '/');
        } else {
            const parent = cur.substring(0, lastSlash);
            loadPanel(panelId, parent || '/');
        }
    }
}

/**
 * Open/Execute entry (double-click or Enter)
 */
async function openEntry(panelId, entry) {
    if (!entry) return;
    if (entry.name === '..' || entry.name === '.') {
        navigateUp(panelId);
        return;
    }
    const panel = ncState.panels[panelId];
    if (entry.is_dir) {
        const dest = (!entry.full_path || entry.full_path === '.' || entry.full_path === '..') ? '/' : entry.full_path;
        loadPanel(panelId, dest);
        return;
    }

    // If local .zip file -> enter inside archive as a virtual folder!
    const ext = (entry.extension || '').toLowerCase();
    if (panel.source === 'local' && (ext === '.zip' || entry.name.toLowerCase().endsWith('.zip'))) {
        loadPanel(panelId, `${entry.full_path}::/`);
        return;
    }

    // Launch with system default application (Word, Excel, Photo Viewer, etc.)
    try {
        await callApp('NCOpenFile', panel.source, entry.full_path);
    } catch (err) {
        const formatted = formatNCErrorDetails(err, 'open');
        showAppAlert(`${t('nc_err_open_failed', 'Dosya açılamadı')}: ${formatted.message}`, t('dialog_title_error', 'Hata'), { type: 'error', details: formatted.details });
    }
}

function getPanelEntryRows(panelId) {
    const tbody = document.getElementById(`nc-${panelId}-tbody`);
    if (!tbody) return [];
    return Array.from(tbody.children || []).filter(
        r => r && r.classList && r.classList.contains('nc-row') && !r.classList.contains('nc-row-up')
    );
}

function syncRowSelectionUI(panelId) {
    const panel = ncState.panels[panelId];
    if (!panel) return;
    const rows = getPanelEntryRows(panelId);
    rows.forEach((r, i) => {
        const entry = panel.filteredEntries[i];
        const isCursor = i === panel.selectedIndex;
        const isSelected = Boolean(entry && panel.selectedItems.has(getEntryKey(entry)));
        r.classList.toggle('nc-row-cursor', isCursor);
        r.classList.toggle('nc-row-selected', isSelected);
    });
    updatePanelFooter(panelId);
}

/**
 * Move cursor up/down
 */
function moveCursor(panelId, delta) {
    const panel = ncState.panels[panelId];
    const total = panel.filteredEntries.length;
    if (total === 0) return;

    let newIdx;
    if (typeof panel.selectedIndex !== 'number' || panel.selectedIndex < 0) {
        newIdx = delta < 0 ? total - 1 : 0;
    } else {
        newIdx = panel.selectedIndex + delta;
        if (newIdx < 0) newIdx = 0;
        if (newIdx >= total) newIdx = total - 1;
    }

    setCursorIndex(panelId, newIdx);
    panel.lastAnchorIndex = newIdx;
}

function setCursorIndex(panelId, idx) {
    const panel = ncState.panels[panelId];
    const total = panel.filteredEntries.length;
    const rows = getPanelEntryRows(panelId);
    if (total === 0 || idx < 0) {
        panel.selectedIndex = -1;
        rows.forEach((r) => r.classList.remove('nc-row-cursor'));
        return;
    }
    const clamped = Math.max(0, Math.min(idx, total - 1));
    panel.selectedIndex = clamped;
    rows.forEach((r, i) => {
        if (i === clamped) {
            r.classList.add('nc-row-cursor');
            r.scrollIntoView({ block: 'nearest' });
        } else {
            r.classList.remove('nc-row-cursor');
        }
    });
}

/**
 * Toggle selection with Space or Insert key
 */
function toggleItemSelection(panelId) {
    const panel = ncState.panels[panelId];
    if (panel.filteredEntries.length === 0) return;

    if (typeof panel.selectedIndex !== 'number' || panel.selectedIndex < 0) {
        panel.selectedIndex = 0;
    }
    const currentEntry = panel.filteredEntries[panel.selectedIndex];
    if (!currentEntry) return;

    const key = getEntryKey(currentEntry);
    if (panel.selectedItems.has(key)) {
        panel.selectedItems.delete(key);
    } else {
        panel.selectedItems.add(key);
    }

    // Move cursor down one row (classic NC behavior)
    moveCursor(panelId, 1);
    syncRowSelectionUI(panelId);
}

/**
 * Row Click Handler (Shift, Ctrl, Standard click)
 */
export function handleRowClick(panelId, idx, e) {
    const panel = ncState.panels[panelId];
    const entry = panel.filteredEntries[idx];
    if (!entry) return;

    const key = getEntryKey(entry);
    if (e?.shiftKey) {
        // Shift + Click: Range selection between anchor and clicked item
        const anchor = (typeof panel.lastAnchorIndex === 'number' && panel.lastAnchorIndex >= 0)
            ? panel.lastAnchorIndex
            : (panel.selectedIndex >= 0 ? panel.selectedIndex : idx);
        const start = Math.min(anchor, idx);
        const end = Math.max(anchor, idx);

        panel.selectedItems.clear();
        for (let i = start; i <= end; i++) {
            const ent = panel.filteredEntries[i];
            if (ent) {
                panel.selectedItems.add(getEntryKey(ent));
            }
        }
        panel.selectedIndex = idx;
        panel.lastAnchorIndex = anchor;
        syncRowSelectionUI(panelId);
    } else if (e?.ctrlKey || e?.metaKey) {
        // Ctrl + Click: Toggle individual entry selection
        if (panel.selectedItems.has(key)) {
            panel.selectedItems.delete(key);
        } else {
            panel.selectedItems.add(key);
        }
        if (panel.selectedItems.size === 0) {
            panel.selectedIndex = -1;
            panel.lastAnchorIndex = -1;
        } else {
            panel.selectedIndex = idx;
            panel.lastAnchorIndex = idx;
        }
        syncRowSelectionUI(panelId);
    } else {
        // Standard Click: Clicking the sole already-selected row on a single click deselects it;
        // on double-click (detail >= 2), keep it selected so dblclick navigates/opens cleanly.
        const isSingleClick = !e || typeof e.detail !== 'number' || e.detail <= 1;
        const isSoleSelected = (panel.selectedItems.size === 1 && panel.selectedItems.has(key) && panel.selectedIndex === idx)
            || (panel.selectedItems.size === 0 && panel.selectedIndex === idx);
        if (isSingleClick && isSoleSelected) {
            panel.selectedItems.clear();
            panel.selectedIndex = -1;
            panel.lastAnchorIndex = -1;
            syncRowSelectionUI(panelId);
            return;
        }
        panel.selectedItems.clear();
        panel.selectedItems.add(key);
        panel.selectedIndex = idx;
        panel.lastAnchorIndex = idx;
        syncRowSelectionUI(panelId);
    }
}

/**
 * Row Context Menu Handler (Right Click)
 */
function handleRowContextMenu(panelId, idx, entry, e) {
    e.preventDefault();
    e.stopPropagation();
    setActivePanel(panelId);

    const panel = ncState.panels[panelId];
    const key = getEntryKey(entry);
    // If right clicked item is NOT already in selectedItems, select it exclusively
    if (!panel.selectedItems.has(key)) {
        panel.selectedItems.clear();
        panel.selectedItems.add(key);
        panel.lastAnchorIndex = idx;
        panel.selectedIndex = idx;
        syncRowSelectionUI(panelId);
    } else {
        // Keep existing multi-selection, but move cursor to this item
        setCursorIndex(panelId, idx);
    }

    showContextMenu(e.clientX, e.clientY);
}

/**
 * Selection Helpers
 */
export function selectAll(panelId) {
    const panel = ncState.panels[panelId];
    panel.selectedItems.clear();
    panel.filteredEntries.forEach(entry => {
        panel.selectedItems.add(getEntryKey(entry));
    });
    if (panel.filteredEntries.length === 0) {
        panel.selectedIndex = -1;
        panel.lastAnchorIndex = -1;
    }
    syncRowSelectionUI(panelId);
}

export function clearSelection(panelId) {
    const panel = ncState.panels[panelId];
    panel.selectedItems.clear();
    panel.selectedIndex = -1;
    panel.lastAnchorIndex = -1;
    syncRowSelectionUI(panelId);
}

export function invertSelection(panelId) {
    const panel = ncState.panels[panelId];
    panel.filteredEntries.forEach(entry => {
        const key = getEntryKey(entry);
        if (panel.selectedItems.has(key)) {
            panel.selectedItems.delete(key);
        } else {
            panel.selectedItems.add(key);
        }
    });
    if (panel.selectedItems.size === 0) {
        panel.selectedIndex = -1;
        panel.lastAnchorIndex = -1;
    }
    syncRowSelectionUI(panelId);
}

/**
 * Wire hover open/position/close behaviour of a context submenu (shared by
 * favorites and share): flips left / up and clamps height near screen edges.
 */
function wireNCContextSubmenu(parentEl, subEl, beforeOpen) {
    if (!parentEl || !subEl) return;
    parentEl.addEventListener('mouseenter', () => {
        if (beforeOpen) beforeOpen();
        subEl.style.display = 'block';
        subEl.classList.remove('open-left', 'open-up');
        subEl.style.maxHeight = '';
        subEl.style.top = '';
        subEl.style.bottom = '';

        const rect = subEl.getBoundingClientRect();
        const winW = window.innerWidth;
        const winH = window.innerHeight;

        // 1. Yatay akıllı taşma kontrolü (Sağ / Sol)
        if (rect.right > winW - 10) {
            subEl.classList.add('open-left');
        } else {
            subEl.classList.remove('open-left');
        }

        // 2. Dikey akıllı taşma ve yukarı açılma kontrolü (Yukarı / Aşağı)
        if (rect.bottom > winH - 10) {
            subEl.classList.add('open-up');

            // Yukarı açıldığında ekranın üst sınırını aşıyor mu kontrol et
            const flippedRect = subEl.getBoundingClientRect();
            if (flippedRect.top < 10) {
                const availableH = Math.max(160, winH - 20);
                subEl.style.maxHeight = `${availableH}px`;
                subEl.style.bottom = 'auto';
                const parentRect = parentEl.getBoundingClientRect();
                subEl.style.top = `${Math.max(-parentRect.top + 10, -parentRect.top + (winH - availableH) / 2)}px`;
            }
        } else {
            // Aşağı açılırken pencere alt sınırına sıkışıyorsa max-height sınırla
            const availableBelow = winH - rect.top - 15;
            if (availableBelow < rect.height) {
                subEl.style.maxHeight = `${Math.max(160, availableBelow)}px`;
            }
        }
    });
    parentEl.addEventListener('mouseleave', (e) => {
        if (!e.relatedTarget || !subEl.contains(e.relatedTarget)) {
            subEl.style.display = 'none';
            subEl.classList.remove('open-up');
            subEl.style.maxHeight = '';
        }
    });
    subEl.addEventListener('mouseleave', (e) => {
        if (!e.relatedTarget || !parentEl.contains(e.relatedTarget)) {
            subEl.style.display = 'none';
            subEl.classList.remove('open-up');
            subEl.style.maxHeight = '';
        }
    });
}

let lastNCContextMenuOpenTime = 0;

/**
 * Show and position context menu
 */
export function showContextMenu(clientX, clientY) {
    const menu = document.getElementById('nc-context-menu');
    if (!menu) return;

    // Render favorites submenu for the active panel
    try {
        renderFavoritesSubmenu(ncState.activePanelId);
    } catch (err) {
        console.error('[NCommander] renderFavoritesSubmenu error:', err);
    }

    ['nc-ctx-favorites-submenu', 'nc-ctx-share-submenu'].forEach((subId) => {
        const sub = document.getElementById(subId);
        if (sub) {
            sub.style.display = 'none';
            sub.classList.remove('open-left', 'open-up');
            sub.style.maxHeight = '';
            sub.style.top = '';
            sub.style.bottom = '';
        }
    });

    // Share submenu: Google Drive panels or Local directory/file (NCShare / Web Link)
    const shareMenu = document.getElementById('nc-ctx-share-menu');
    const gdriveShareItem = document.getElementById('nc-ctx-share');
    const gdriveCopyLinkItem = document.getElementById('nc-ctx-copy-link');
    const ncshareCreateItem = document.getElementById('nc-ctx-ncshare-create');
    const weblinkCreateItem = document.getElementById('nc-ctx-weblink-create');
    const ncshareCopyItem = document.getElementById('nc-ctx-ncshare-copy');
    const ncshareMonitorItem = document.getElementById('nc-ctx-ncshare-monitor');
    const ncshareStopItem = document.getElementById('nc-ctx-ncshare-stop');

    const panel = ncState.panels[ncState.activePanelId];
    const isGDrive = panel && isShareableSource(panel);
    const localDir = getSelectedLocalDirEntry(ncState.activePanelId);
    const localWebItem = getSelectedLocalWebLinkEntry(ncState.activePanelId);

    let targetEntries = [];
    if (panel) {
        if (panel.selectedItems && panel.selectedItems.size > 0) {
            targetEntries = panel.filteredEntries.filter(e => panel.selectedItems.has(getEntryKey(e)));
        } else {
            const cur = panel.filteredEntries[panel.selectedIndex];
            if (cur) targetEntries = [cur];
        }
    }
    const includesVirtualRoot = targetEntries.some(e => isSharedWithMeVirtualEntry(e));
    const isVirtualCurrentDir = Boolean(panel && isSharedWithMeVirtualPath(panel.currentPath));

    const ncCtxRename = document.getElementById('nc-ctx-rename');
    const ncCtxDelete = document.getElementById('nc-ctx-delete');
    const ncCtxDeletePerm = document.getElementById('nc-ctx-delete-permanent');
    const ncCtxMkdir = document.getElementById('nc-ctx-mkdir');
    const isLocalPanel = Boolean(panel && String(panel.source || '').toLowerCase() === 'local');
    if (ncCtxRename) ncCtxRename.style.display = includesVirtualRoot ? 'none' : '';
    if (ncCtxDelete) ncCtxDelete.style.display = includesVirtualRoot ? 'none' : '';
    if (ncCtxDeletePerm) ncCtxDeletePerm.style.display = (isLocalPanel && !includesVirtualRoot && !isVirtualCurrentDir) ? '' : 'none';
    if (ncCtxMkdir) ncCtxMkdir.style.display = (isVirtualCurrentDir || includesVirtualRoot) ? 'none' : '';
    // Merge/dedup actions are Drive-oriented and may need Drive IDs/MD5;
    // keep them out of the Dropbox context menu for this release.
    const isDropboxPanel = Boolean(panel && String(panel.source || '').toLowerCase().startsWith('dropbox:'));
    const ncCtxMerge = document.getElementById('nc-ctx-merge-folders');
    const ncCtxDedup = document.getElementById('nc-ctx-dedup-files');
    if (ncCtxMerge) ncCtxMerge.style.display = isDropboxPanel ? 'none' : '';
    if (ncCtxDedup) ncCtxDedup.style.display = isDropboxPanel ? 'none' : '';
    const ncCtxDiffClear = document.getElementById('nc-ctx-diff-clear');
    if (ncCtxDiffClear) ncCtxDiffClear.style.display = (diffState.current && !ncState.isComparing) ? '' : 'none';

    if (isGDrive && canShareSelection(ncState.activePanelId)) {
        if (shareMenu) shareMenu.style.display = '';
        if (gdriveShareItem) gdriveShareItem.style.display = '';
        if (gdriveCopyLinkItem) gdriveCopyLinkItem.style.display = '';
        if (ncshareCreateItem) ncshareCreateItem.style.display = 'none';
        if (weblinkCreateItem) weblinkCreateItem.style.display = 'none';
        if (ncshareCopyItem) ncshareCopyItem.style.display = 'none';
        if (ncshareMonitorItem) ncshareMonitorItem.style.display = 'none';
        if (ncshareStopItem) ncshareStopItem.style.display = 'none';
    } else if (localDir || localWebItem) {
        if (shareMenu) shareMenu.style.display = '';
        if (gdriveShareItem) gdriveShareItem.style.display = 'none';
        if (gdriveCopyLinkItem) gdriveCopyLinkItem.style.display = 'none';
        if (weblinkCreateItem) weblinkCreateItem.style.display = localWebItem ? '' : 'none';
        if (localDir) {
            if (localDir.is_shared) {
                if (ncshareCreateItem) ncshareCreateItem.style.display = 'none';
                if (ncshareCopyItem) ncshareCopyItem.style.display = '';
                if (ncshareMonitorItem) ncshareMonitorItem.style.display = '';
                if (ncshareStopItem) ncshareStopItem.style.display = '';
            } else {
                if (ncshareCreateItem) ncshareCreateItem.style.display = '';
                if (ncshareCopyItem) ncshareCopyItem.style.display = 'none';
                if (ncshareMonitorItem) ncshareMonitorItem.style.display = 'none';
                if (ncshareStopItem) ncshareStopItem.style.display = 'none';
            }
        } else {
            if (ncshareCreateItem) ncshareCreateItem.style.display = 'none';
            if (ncshareCopyItem) ncshareCopyItem.style.display = 'none';
            if (ncshareMonitorItem) ncshareMonitorItem.style.display = 'none';
            if (ncshareStopItem) ncshareStopItem.style.display = 'none';
        }
    } else {
        if (weblinkCreateItem) weblinkCreateItem.style.display = 'none';
        if (shareMenu) shareMenu.style.display = 'none';
    }

    lastNCContextMenuOpenTime = Date.now();
    menu.style.display = 'block';
    menu.style.visibility = 'hidden';

    const rect = menu.getBoundingClientRect();
    const winW = window.innerWidth;
    const winH = window.innerHeight;

    let left = clientX;
    let top = clientY;

    if (left + rect.width > winW - 10) {
        left = winW - rect.width - 10;
    }
    if (top + rect.height > winH - 10) {
        top = winH - rect.height - 10;
    }

    menu.style.left = `${Math.max(10, left)}px`;
    menu.style.top = `${Math.max(10, top)}px`;
    menu.style.visibility = 'visible';
}

/**
 * Hide context menu
 */
export function hideContextMenu() {
    const menu = document.getElementById('nc-context-menu');
    if (menu) {
        menu.style.display = 'none';
    }
    ['nc-ctx-favorites-submenu', 'nc-ctx-share-submenu'].forEach((subId) => {
        const sub = document.getElementById(subId);
        if (sub) {
            sub.style.display = 'none';
        }
    });
}

/**
 * Build share items ({path, name, is_dir}) for the effective selection of a
 * panel, skipping the ".." entry. Path rule: id:<drive_id> when known.
 */
function getShareItems(panelId) {
    const panel = ncState.panels[panelId];
    if (!panel) return [];
    let entries = [];
    if (panel.selectedItems && panel.selectedItems.size > 0) {
        entries = panel.filteredEntries.filter(e => panel.selectedItems.has(getEntryKey(e)));
    }
    if (entries.length === 0) {
        const cur = panel.filteredEntries[panel.selectedIndex];
        if (cur) entries = [cur];
    }
    return entries
        .filter(e => e && e.name !== '..' && !isSharedWithMeVirtualEntry(e))
        .map(e => ({
            path: e.drive_id ? `id:${e.drive_id}` : e.full_path,
            name: e.name,
            is_dir: Boolean(e.is_dir)
        }));
}

function isShareableSource(panel) {
    const src = String((panel && panel.source) || '');
    if (src !== 'gdrive' && !src.startsWith('gdrive:')) return false;
    if (String(panel.currentPath || '').includes('::')) return false;
    return true;
}

function canShareSelection(panelId) {
    const panel = ncState.panels[panelId];
    if (!panel || !isShareableSource(panel)) return false;
    return getShareItems(panelId).length > 0;
}

function getSelectedLocalDirEntry(panelId) {
    const panel = ncState.panels[panelId];
    if (!panel) return null;
    const src = String(panel.source || '');
    if (src !== 'local' && !src.startsWith('local')) return null;
    if (String(panel.currentPath || '').includes('::')) return null;

    const cur = panel.filteredEntries[panel.selectedIndex];
    if (cur && cur.is_dir && cur.name !== '..') {
        return cur;
    }
    return null;
}

function getSelectedLocalWebLinkEntry(panelId) {
    const panel = ncState.panels[panelId];
    if (!panel) return null;
    const src = String(panel.source || '');
    if (src !== 'local' && !src.startsWith('local')) return null;
    if (String(panel.currentPath || '').includes('::')) return null;

    if (panel.selectedItems && panel.selectedItems.size > 0) {
        const selected = panel.filteredEntries.filter((e) => e && e.name !== '..' && panel.selectedItems.has(getEntryKey(e)));
        return selected.length === 1 ? selected[0] : null;
    }

    const cur = panel.filteredEntries[panel.selectedIndex];
    if (cur && cur.name !== '..') {
        return cur;
    }
    return null;
}

/**
 * Backend form of one picked entry: its path, or for a Google Drive entry a
 * JSON detail with its drive_id (two Drive files can share one path).
 */
function selectionItem(entry) {
    if (!entry.drive_id) return entry.full_path;
    return JSON.stringify({ path: entry.full_path, name: entry.name, is_dir: Boolean(entry.is_dir), drive_id: entry.drive_id });
}

/**
 * Get active selected items (or cursor item if none selected)
 */
function getEffectiveSelection(panelId) {
    const panel = ncState.panels[panelId];
    if (panel.selectedItems.size > 0) {
        const selectedPaths = [];
        panel.filteredEntries.forEach(entry => {
            if (panel.selectedItems.has(getEntryKey(entry))) {
                selectedPaths.push(selectionItem(entry));
            }
        });
        if (selectedPaths.length > 0) {
            return selectedPaths;
        }
    }
    const current = panel.filteredEntries[panel.selectedIndex];
    if (current) {
        return [selectionItem(current)];
    }
    return [];
}

/**
 * Extract selected entries with O(1) top-level is_dir tagging from panel.filteredEntries
 */
export function getEffectiveSelectedEntries(panelId) {
    const panel = ncState.panels[panelId];
    if (!panel) return [];

    if (panel.selectedItems && panel.selectedItems.size > 0) {
        const results = [];
        panel.filteredEntries.forEach(entry => {
            if (panel.selectedItems.has(getEntryKey(entry))) {
                results.push({
                    path: entry.full_path,
                    name: entry.name,
                    is_dir: Boolean(entry.is_dir),
                    ...(entry.drive_id ? { drive_id: entry.drive_id } : {})
                });
            }
        });
        if (results.length > 0) {
            return results;
        }
    }

    const current = panel.filteredEntries[panel.selectedIndex];
    if (current) {
        return [{
            path: current.full_path,
            name: current.name,
            is_dir: Boolean(current.is_dir),
            ...(current.drive_id ? { drive_id: current.drive_id } : {})
        }];
    }
    return [];
}

function getWorkerCount() {
    const slider = document.getElementById('concurrent-workers-slider');
    if (slider && slider.value) {
        const val = parseInt(slider.value, 10);
        if (!isNaN(val) && val >= 1 && val <= 32) {
            return val;
        }
    }
    return 6;
}

function getMaxSpeedMBps() {
    return getEffectiveMaxSpeedMBps();
}

export function getConflictMode() {
    const sel = document.getElementById('nc-conflict-mode-select');
    if (sel && sel.value) {
        return sel.value;
    }
    return localStorage.getItem('nc_conflict_mode') || state.config?.download_conflict_mode || 'smart_skip';
}

/**
 * WP4: Drive quota pre-flight before a copy/move to Google Drive. Warns
 * (continue/cancel) when the selection does not fit the free space or the
 * daily soft limit; returns true to go on. Any failure goes on (never blocks:
 * the in-job guard still pauses the job before the Drive is full).
 */
export async function confirmDriveQuota(srcPanel, tgtPanel, opType, selectedEntries) {
    if (!tgtPanel || !isGDrivePanelSource(tgtPanel.source)) return true;
    try {
        const est = estimateSelectionBytes(selectedEntries, srcPanel && srcPanel.filteredEntries);
        const r = await callApp('NCPreflightDriveQuota', srcPanel.source, tgtPanel.source, tgtPanel.currentPath, opType, est.bytes, est.known);
        const text = quotaPreflightWarning(r);
        if (!text) return true;
        return await showAppConfirm(text, t('nc_quota_preflight_title', 'Drive kotası uyarısı'));
    } catch (err) {
        console.warn('[NCommander] quota pre-flight failed (ignored):', err);
        return true;
    }
}

/**
 * Operations: F5 Copy, F6 Move, F7 MkDir, F8 Delete
 */
export async function performCopy() {
    // Inside a ready DiffSet root: act on the diff list (target = the
    // DiffSet's opposite root); {legacy:true} falls through to today's flow.
    if (diffOperationSide() && await tryDiffOperation('copy')) return;
    const srcPanel = ncState.panels[ncState.activePanelId];
    const tgtPanelId = ncState.activePanelId === 'left' ? 'right' : 'left';
    const tgtPanel = ncState.panels[tgtPanelId];

    const selectedEntries = getEffectiveSelectedEntries(ncState.activePanelId);
    if (selectedEntries.length === 0) {
        showAppAlert(t('msg_select_at_least_one_folder', 'Seçim yapılmadı.'), t('title_info', 'Bilgi'));
        return;
    }
    const items = selectedEntries.map(e => JSON.stringify(e));

    const srcLabel = getSourceLabel(srcPanel.source);
    const tgtLabel = getSourceLabel(tgtPanel.source);
    let confirmMsg = '';

    const isCrossGDrive = isGDrivePanelSource(srcPanel.source) && isGDrivePanelSource(tgtPanel.source)
        && getEffectiveGDriveAccountId(srcPanel.source) !== getEffectiveGDriveAccountId(tgtPanel.source);
    let forceLocal = false;
    let relayCheck = null;
    if (!isCrossGDrive && window.go?.main?.App?.NCCheckCloudRelay) {
        try {
            relayCheck = await callApp('NCCheckCloudRelay', srcPanel.source, tgtPanel.source);
        } catch (_) {
            relayCheck = null;
        }
    }

    if (isCrossGDrive) {
        confirmMsg = tf('nc_cross_copy_confirm', '🚀 [HESAPLAR ARASI KOPYALAMA]\n\nSeçilen {count} öğe [{target}] hesabına kopyalanacaktır.\n(Bulut içi aktarım denenir, 0 KB internet kotası harcar).\n\nHedef: {path}\n\nOnaylıyor musunuz?', { count: items.length, target: tgtLabel, path: tgtPanel.currentPath });
        const confirmed = await showAppConfirm(confirmMsg, `${t('nc_f5', 'Kopyala')} (F5)`);
        if (!confirmed) return;
    } else if (relayCheck && relayCheck.eligible && relayCheck.enabled) {
        if (relayCheck.available) {
            confirmMsg = tf('nc_relay_copy_confirm', '⚡ [RCLONE BULUT RÖLESİ AKTİF — {ver}]\n\nSeçilen {count} öğe bilgisayarınıza uğramadan bulut üzerinden kopyalanacaktır (0 KB yerel internet kullanımı).\n\nKaynak: [{source}]\nHedef: [{target}] {path}\n\nOnaylıyor musunuz?', {
                ver: relayCheck.version || 'Rclone',
                count: items.length,
                source: srcLabel,
                target: tgtLabel,
                path: tgtPanel.currentPath
            });
            const res = await showAppConfirmWithOption(confirmMsg, `${t('nc_f5', 'Kopyala')} (F5)`, {
                type: 'info',
                checkboxLabel: t('nc_relay_use_local_instead', 'Bu işlemde Rclone yerine yerel bilgisayar üzerinden aktar'),
                checked: false
            });
            if (!res.confirmed) return;
            forceLocal = Boolean(res.checked);
        } else {
            confirmMsg = tf('nc_relay_unavailable_confirm', '⚠️ [RCLONE BULUT RÖLESİ ERİŞİLEMEDİ]\n\nSebep: {err}\n\nSeçilen {count} öğeyi bilgisayarınız üzerinden normal kopyalamayla devam etmek istiyor musunuz?\n\nHedef: [{target}] {path}', {
                err: relayCheck.error || t('nc_relay_err_unknown', 'Bilinmeyen bağlantı hatası'),
                count: items.length,
                target: tgtLabel,
                path: tgtPanel.currentPath
            });
            const confirmed = await showAppConfirm(confirmMsg, `${t('nc_f5', 'Kopyala')} (F5)`, { type: 'warning' });
            if (!confirmed) return;
            forceLocal = true;
        }
    } else {
        confirmMsg = t('nc_confirm_copy', 'Seçilen {count} öğeyi karşı panele kopyalamak istiyor musunuz?').replace('{count}', items.length) + `\n\n[${tgtLabel}] ${tgtPanel.currentPath}`;
        const confirmed = await showAppConfirm(confirmMsg, `${t('nc_f5', 'Kopyala')} (F5)`);
        if (!confirmed) return;
    }
    if (!(await confirmDriveQuota(srcPanel, tgtPanel, 'copy', selectedEntries))) return;

    const workers = getWorkerCount();
    const maxSpeed = getMaxSpeedMBps();
    const conflict = getConflictMode();

    const isAsyncRelayServer = Boolean(!forceLocal && relayCheck && relayCheck.eligible && relayCheck.enabled && relayCheck.available && relayCheck.provider === 'relay_server');
    const wasBusy = ncState.isBusy;
    if (!ncState.isBusy && !isAsyncRelayServer) {
        showOperationProgress('copy', srcPanel.source, tgtPanel.source, workers, items.length, 0);
    }
    try {
        if (window.go?.main?.App?.NCStartCopyWithOptions) {
            await callApp('NCStartCopyWithOptions', srcPanel.source, items, tgtPanel.source, tgtPanel.currentPath, conflict, workers, maxSpeed, forceLocal);
        } else {
            await callApp('NCStartCopy', srcPanel.source, items, tgtPanel.source, tgtPanel.currentPath, conflict, workers, maxSpeed);
        }
        if (isAsyncRelayServer) {
            openRelayJobsModal();
        }
    } catch (err) {
        if (!wasBusy && !isAsyncRelayServer) {
            hideOperationProgress();
        }
        const formatted = formatNCErrorDetails(err, 'copy');
        showAppAlert(`${t('nc_err_copy_failed', 'Kopyalama başlatılamadı')}: ${formatted.message}`, t('dialog_title_error', 'Hata'), { type: 'error', details: formatted.details });
    }
}

// Both panels show the same folder of the same source: a move there would be a
// move of every file onto itself. The "Shared with me" list is virtual (its
// items live elsewhere), so the engine decides there per item.
export function isSamePanelFolder(srcPanel, tgtPanel) {
    const clean = (p) => String(p || '').replace(/(?!^)[\\/]+$/, '');
    const dir = clean(srcPanel.currentPath);
    return !isSharedWithMeVirtualPath(dir) && dir === clean(tgtPanel.currentPath)
        && diffKindEquals(srcPanel.source, tgtPanel.source);
}

export async function performMove() {
    // Inside a ready DiffSet root: act on the diff list (target = the
    // DiffSet's opposite root); {legacy:true} falls through to today's flow.
    if (diffOperationSide() && await tryDiffOperation('move')) return;
    const srcPanel = ncState.panels[ncState.activePanelId];
    const tgtPanelId = ncState.activePanelId === 'left' ? 'right' : 'left';
    const tgtPanel = ncState.panels[tgtPanelId];

    const selectedEntries = getEffectiveSelectedEntries(ncState.activePanelId);
    if (selectedEntries.length === 0) {
        showAppAlert(t('msg_select_at_least_one_folder', 'Seçim yapılmadı.'), t('dialog_title_info', 'Bilgi'), { type: 'info' });
        return;
    }
    if (isSamePanelFolder(srcPanel, tgtPanel)) {
        showAppAlert(t('nc_move_same_folder', 'Dosyalar zaten bu klasörde; taşınacak bir şey yok.'), t('dialog_title_info', 'Bilgi'), { type: 'info' });
        return;
    }
    const items = selectedEntries.map(e => JSON.stringify(e));

    const srcLabel = getSourceLabel(srcPanel.source);
    const tgtLabel = getSourceLabel(tgtPanel.source);
    let confirmMsg = '';

    const isCrossGDrive = isGDrivePanelSource(srcPanel.source) && isGDrivePanelSource(tgtPanel.source)
        && getEffectiveGDriveAccountId(srcPanel.source) !== getEffectiveGDriveAccountId(tgtPanel.source);
    let forceLocal = false;
    let relayCheck = null;
    if (!isCrossGDrive && window.go?.main?.App?.NCCheckCloudRelay) {
        try {
            relayCheck = await callApp('NCCheckCloudRelay', srcPanel.source, tgtPanel.source);
        } catch (_) {
            relayCheck = null;
        }
    }

    if (isCrossGDrive) {
        confirmMsg = tf('nc_cross_move_confirm', '⚠️ [HESAPLAR ARASI TAŞIMA - MOVE]\n\nSeçilen {count} öğe [{target}] hesabına TAŞINACAK ve [{source}] hesabından silinecektir (Depolama kotası hedef hesaba geçecektir).\n\nHedef: {path}\n\nOnaylıyor musunuz?', { count: items.length, target: tgtLabel, source: srcLabel, path: tgtPanel.currentPath });
        const confirmed = await showAppConfirm(confirmMsg, `${t('nc_f6', 'Taşı')} (F6)`);
        if (!confirmed) return;
    } else if (relayCheck && relayCheck.eligible && relayCheck.enabled) {
        if (relayCheck.available) {
            confirmMsg = tf('nc_relay_move_confirm', '⚡ [RCLONE BULUT RÖLESİ AKTİF — {ver}]\n\nSeçilen {count} öğe bilgisayarınıza uğramadan bulut üzerinden TAŞINACAK ve hedef doğrulandıktan sonra [{source}] kaynağından silinecektir (0 KB yerel internet kullanımı).\n\nHedef: [{target}] {path}\n\nOnaylıyor musunuz?', {
                ver: relayCheck.version || 'Rclone',
                count: items.length,
                source: srcLabel,
                target: tgtLabel,
                path: tgtPanel.currentPath
            });
            const res = await showAppConfirmWithOption(confirmMsg, `${t('nc_f6', 'Taşı')} (F6)`, {
                type: 'info',
                checkboxLabel: t('nc_relay_use_local_instead', 'Bu işlemde Rclone yerine yerel bilgisayar üzerinden aktar'),
                checked: false
            });
            if (!res.confirmed) return;
            forceLocal = Boolean(res.checked);
        } else {
            confirmMsg = tf('nc_relay_unavailable_confirm_move', '⚠️ [RCLONE BULUT RÖLESİ ERİŞİLEMEDİ]\n\nSebep: {err}\n\nSeçilen {count} öğeyi bilgisayarınız üzerinden normal taşımayla devam etmek istiyor musunuz?\n\nHedef: [{target}] {path}', {
                err: relayCheck.error || t('nc_relay_err_unknown', 'Bilinmeyen bağlantı hatası'),
                count: items.length,
                target: tgtLabel,
                path: tgtPanel.currentPath
            });
            const confirmed = await showAppConfirm(confirmMsg, `${t('nc_f6', 'Taşı')} (F6)`, { type: 'warning' });
            if (!confirmed) return;
            forceLocal = true;
        }
    } else {
        confirmMsg = t('nc_confirm_move', 'Seçilen {count} öğeyi karşı panele taşımak istiyor musunuz?').replace('{count}', items.length) + `\n\n[${tgtLabel}] ${tgtPanel.currentPath}`;
        const confirmed = await showAppConfirm(confirmMsg, `${t('nc_f6', 'Taşı')} (F6)`);
        if (!confirmed) return;
    }
    if (!(await confirmDriveQuota(srcPanel, tgtPanel, 'move', selectedEntries))) return;

    const workers = getWorkerCount();
    const maxSpeed = getMaxSpeedMBps();
    const conflict = getConflictMode();

    const isAsyncRelayServer = Boolean(!forceLocal && relayCheck && relayCheck.eligible && relayCheck.enabled && relayCheck.available && relayCheck.provider === 'relay_server');
    const wasBusy = ncState.isBusy;
    if (!ncState.isBusy && !isAsyncRelayServer) {
        showOperationProgress('move', srcPanel.source, tgtPanel.source, workers, items.length, 0);
    }
    try {
        if (window.go?.main?.App?.NCStartMoveWithOptions) {
            await callApp('NCStartMoveWithOptions', srcPanel.source, items, tgtPanel.source, tgtPanel.currentPath, conflict, workers, maxSpeed, forceLocal);
        } else {
            await callApp('NCStartMove', srcPanel.source, items, tgtPanel.source, tgtPanel.currentPath, conflict, workers, maxSpeed);
        }
        if (isAsyncRelayServer) {
            openRelayJobsModal();
        }
    } catch (err) {
        if (!wasBusy && !isAsyncRelayServer) {
            hideOperationProgress();
        }
        const formatted = formatNCErrorDetails(err, 'move');
        showAppAlert(`${t('nc_err_move_failed', 'Taşıma başlatılamadı')}: ${formatted.message}`, t('dialog_title_error', 'Hata'), { type: 'error', details: formatted.details });
    }
}

const deleteOpUiState = {
    timer: null,
    toastTimer: null,
    visible: false,
    cancelled: false,
    label: '',
    phase: '',
    count: 0
};

function showNCDeleteToast(text, warn = false, ms = 2600) {
    if (typeof document === 'undefined' || !document.body) return;
    let el = document.getElementById('nc-share-toast');
    if (!el) {
        el = document.createElement('div');
        el.id = 'nc-share-toast';
        el.setAttribute('role', 'status');
        document.body.appendChild(el);
    }
    el.className = 'nc-share-toast' + (warn ? ' warn' : '');
    el.textContent = String(text || '');
    el.style.display = 'block';
    if (deleteOpUiState.toastTimer) clearTimeout(deleteOpUiState.toastTimer);
    deleteOpUiState.toastTimer = setTimeout(() => {
        el.style.display = 'none';
        deleteOpUiState.toastTimer = null;
    }, ms);
}

function renderDeletePillText() {
    if (typeof document === 'undefined') return;
    const textEl = document.getElementById('nc-delete-status-text');
    if (!textEl) return;
    const name = deleteOpUiState.label || '...';
    const count = Number(deleteOpUiState.count) || 0;
    if (deleteOpUiState.phase === 'scanning') {
        textEl.textContent = t('nc_delete_pill_scanning', '🔍 Sayılıyor: {name}').replace('{name}', name);
    } else if (deleteOpUiState.phase === 'trashing') {
        textEl.textContent = t('nc_delete_pill_trashing', '🗑️ Çöp kutusuna taşınıyor: {name}').replace('{name}', name);
    } else {
        const countLabel = count > 0 ? String(count) : '0';
        textEl.textContent = t('nc_delete_pill_deleting', '🗑️ Siliniyor: {name} ({count})')
            .replace('{name}', name)
            .replace('{count}', countLabel);
    }
}

function scheduleDeletePill(phase, label, count = 0) {
    deleteOpUiState.phase = phase;
    deleteOpUiState.label = label;
    deleteOpUiState.count = count;

    const showNow = () => {
        deleteOpUiState.visible = true;
        if (typeof document === 'undefined') return;
        const pill = document.getElementById('nc-delete-status-pill');
        const cancelBtn = document.getElementById('btn-nc-cancel-delete');
        if (cancelBtn) cancelBtn.disabled = false;
        renderDeletePillText();
        if (pill) pill.style.display = 'inline-flex';
    };

    if (deleteOpUiState.visible || count >= 50) {
        if (deleteOpUiState.timer) {
            clearTimeout(deleteOpUiState.timer);
            deleteOpUiState.timer = null;
        }
        showNow();
        return;
    }

    if (!deleteOpUiState.timer) {
        deleteOpUiState.timer = setTimeout(() => {
            deleteOpUiState.timer = null;
            if (ncState.isDeleting) {
                showNow();
            }
        }, 700);
    }
}

function hideDeletePill() {
    if (deleteOpUiState.timer) {
        clearTimeout(deleteOpUiState.timer);
        deleteOpUiState.timer = null;
    }
    deleteOpUiState.visible = false;
    deleteOpUiState.phase = '';
    deleteOpUiState.count = 0;
    if (typeof document === 'undefined') return;
    const pill = document.getElementById('nc-delete-status-pill');
    const cancelBtn = document.getElementById('btn-nc-cancel-delete');
    if (pill) pill.style.display = 'none';
    if (cancelBtn) cancelBtn.disabled = false;
}

export async function performDelete(options = {}) {
    const requestedPermanent = Boolean(options && options.permanent === true);
    if (ncState.isDeleting) {
        showNCDeleteToast(
            t('nc_delete_busy_warn', '⏳ Devam eden bir silme işlemi var ({name}). Bitmesini bekleyin veya [✕] ile durdurun.')
                .replace('{name}', deleteOpUiState.label || '...'),
            true,
            3000
        );
        return;
    }
    const panel = ncState.panels[ncState.activePanelId];
    if (!panel) return;

    const isLocal = String(panel.source || '').toLowerCase() === 'local';
    const isDrive = isGDrivePanelSource(panel.source);
    if (requestedPermanent && !isLocal) {
        if (isDrive) {
            showNCDeleteToast(
                t('nc_delete_permanent_drive_blocked', 'Google Drive ve paylaşımlı Drive bağlantılarında kalıcı silme kapalıdır; öğeler yalnızca çöp kutusuna taşınabilir.'),
                true,
                3200
            );
        }
        return;
    }

    const selectedVirtual = (panel.filteredEntries || []).some(entry => {
        const key = getEntryKey(entry);
        const isTargeted = panel.selectedItems && panel.selectedItems.size > 0
            ? panel.selectedItems.has(key)
            : panel.filteredEntries[panel.selectedIndex] === entry;
        return isTargeted && isSharedWithMeVirtualEntry(entry);
    });
    if (selectedVirtual) {
        showAppAlert(t('shared_with_me_read_only_root', "'Benimle Paylaşılanlar' sanal kökü üzerinde bu işlem yapılamaz."), t('dialog_title_warning', 'Uyarı'), { type: 'warning' });
        return;
    }
    // Diff list mode (queued delete, local → trash); Shift+Del stays legacy
    // but warns first inside a ready compared root: it ignores the diff list.
    if (requestedPermanent && diffOperationSide()) {
        const ok = await showAppConfirm(
            t('diff_shiftdel_warn', 'Bu işlem fark listesini dikkate almaz: seçili klasörlerdeki her iki tarafta da aynı olan dosyalar dahil hepsi KALICI olarak silinir. Yalnızca farkları silmek için F8 kullanın.'),
            t('dialog_title_warning', 'Uyarı'),
            { dangerous: true }
        );
        if (!ok) return;
    }
    if (!requestedPermanent && diffOperationSide() && await tryDiffOperation('delete')) return;
    const items = getEffectiveSelection(ncState.activePanelId);
    if (!items || items.length === 0) {
        showAppAlert(t('msg_select_at_least_one_folder', 'Seçim yapılmadı.'), t('dialog_title_info', 'Bilgi'), { type: 'info' });
        return;
    }

    // Drive entries are JSON details (see selectionItem): show their path.
    const paths = items.map(it => (String(it).startsWith('{') ? JSON.parse(it).path : it));
    const firstRaw = String(paths[0] || '');
    const firstBase = firstRaw.split(/[\\/]+/).filter(Boolean).pop() || firstRaw;
    const opLabel = items.length === 1
        ? firstBase
        : `${items.length} ${t('nc_footer_items_unit', 'öğe')}`;

    ncState.isDeleting = true;
    deleteOpUiState.cancelled = false;
    deleteOpUiState.label = opLabel;
    try {
        logAction('INFO', t('nc_delete_scanning', 'Klasör içeriği denetleniyor…'));
        scheduleDeletePill('scanning', opLabel, 0);

        let summary = null;
        let summaryFailed = false;
        let scanCancelled = false;
        try {
            summary = await callApp('NCDeleteSummary', panel.source, items);
        } catch (e) {
            const scanErrStr = String(e?.message || e || '').toLowerCase();
            if (deleteOpUiState.cancelled || scanErrStr.includes('context canceled') || scanErrStr.includes('iptal')) {
                scanCancelled = true;
            } else {
                summaryFailed = true;
            }
        } finally {
            hideDeletePill();
        }

        if (scanCancelled || deleteOpUiState.cancelled) {
            showNCDeleteToast(t('nc_delete_cancelled', '🛑 Silme işlemi durduruldu.'), true, 2600);
            return;
        }

        const isPermanentLocal = isLocal && requestedPermanent;
        const useTrash = (isLocal && !isPermanentLocal) || isDrive;
        const title = isPermanentLocal
            ? `🔥 ${t('nc_ctx_delete_permanent', 'Kalıcı Olarak Sil').replace(/^🔥\s*/, '')} (Shift+Del)`
            : `${t('nc_f8', 'Sil')} (F8)`;
        let confirmMsg = '';
        let confirmOptions = {};

        if (summaryFailed || !summary) {
            confirmMsg = t(
                'nc_delete_summary_failed',
                'Seçilen klasörlerin içeriği tam olarak denetlenemedi ({count} öğe). Klasörler dolu olabilir ve içindekilerle birlikte silinecektir. Devam edilsin mi?'
            ).replace('{count}', items.length);
            confirmOptions = { dangerous: true };
        } else if (summary.hasNonEmpty === true) {
            const filesStr = summary.truncated ? `${summary.totalFiles}+` : String(summary.totalFiles);
            const dirsStr = summary.truncated ? `${summary.totalDirs}+` : String(summary.totalDirs);
            const sizeStr = summary.truncated ? `${formatBytes(summary.totalBytes)}+` : formatBytes(summary.totalBytes);
            const nonEmptyItems = (summary.items || []).filter(it => it.nonEmpty);

            if (items.length === 1 && (nonEmptyItems.length === 1 || nonEmptyItems.length === 0)) {
                const key = useTrash ? 'nc_confirm_delete_nonempty_single_trash' : 'nc_confirm_delete_nonempty_single';
                const defaultMsg = useTrash
                    ? "'{name}' klasörü dolu: {files} dosya, {dirs} alt klasör ({size}). İçindekilerle birlikte çöp kutusuna taşınacak. Devam edilsin mi?"
                    : "'{name}' klasörü dolu: {files} dosya, {dirs} alt klasör ({size}). İçindekilerle birlikte KALICI olarak silinecek. Devam edilsin mi?";
                const name = (nonEmptyItems[0] && nonEmptyItems[0].name) ? nonEmptyItems[0].name : paths[0];
                confirmMsg = t(key, defaultMsg)
                    .replace('{name}', name)
                    .replace('{files}', filesStr)
                    .replace('{dirs}', dirsStr)
                    .replace('{size}', sizeStr);
            } else {
                const key = useTrash ? 'nc_confirm_delete_nonempty_multi_trash' : 'nc_confirm_delete_nonempty_multi';
                const defaultMsg = useTrash
                    ? '{count} öğe seçildi; bunlardan {nonEmpty} klasör dolu. Toplam {files} dosya, {dirs} alt klasör ({size}) çöp kutusuna taşınacak. Devam edilsin mi?'
                    : '{count} öğe seçildi; bunlardan {nonEmpty} klasör dolu. Toplam {files} dosya, {dirs} alt klasör ({size}) KALICI olarak silinecek. Devam edilsin mi?';
                confirmMsg = t(key, defaultMsg)
                    .replace('{count}', items.length)
                    .replace('{nonEmpty}', nonEmptyItems.length || 1)
                    .replace('{files}', filesStr)
                    .replace('{dirs}', dirsStr)
                    .replace('{size}', sizeStr);
            }
            confirmOptions = { dangerous: true };
        } else {
            if (useTrash) {
                confirmMsg = t('nc_confirm_delete_trash', 'Seçilen {count} öğeyi çöp kutusuna taşımak istediğinize emin misiniz?')
                    .replace('{count}', items.length);
                confirmOptions = {};
            } else if (isPermanentLocal) {
                confirmMsg = t('nc_confirm_delete_permanent', 'Seçilen {count} öğe çöp kutusuna taşınmadan KALICI olarak silinecek. Devam edilsin mi?')
                    .replace('{count}', items.length);
                confirmOptions = { dangerous: true };
            } else {
                confirmMsg = t('nc_confirm_delete', 'Seçilen {count} öğeyi silmek istediğinize emin misiniz?')
                    .replace('{count}', items.length);
                confirmOptions = {};
            }
        }

        const confirmed = await showAppConfirm(confirmMsg, title, confirmOptions);
        if (!confirmed) return;

        deleteOpUiState.cancelled = false;
        const deleteStartMs = Date.now();
        const opPhase = (isLocal && !isPermanentLocal) ? 'trashing' : 'deleting';
        scheduleDeletePill(opPhase, opLabel, 0);

        try {
            if (isPermanentLocal) {
                await callApp('NCDeletePermanent', panel.source, items);
            } else {
                await callApp('NCDelete', panel.source, items);
            }
            hideDeletePill();
            panel.selectedItems.clear();
            panel.selectedIndex = -1;
            panel.lastAnchorIndex = -1;
            loadPanel(ncState.activePanelId, panel.currentPath);
            if (Date.now() - deleteStartMs >= 2000) {
                showNCDeleteToast(
                    t('nc_delete_done_toast', '✅ Silme tamamlandı: {name}').replace('{name}', opLabel),
                    false,
                    2600
                );
            }
        } catch (err) {
            hideDeletePill();
            const errStr = err?.message || String(err);
            const lowerErr = errStr.toLowerCase();
            if (deleteOpUiState.cancelled || lowerErr.includes('context canceled') || lowerErr.includes('iptal edildi')) {
                loadPanel(ncState.activePanelId, panel.currentPath);
                showNCDeleteToast(t('nc_delete_cancelled', '🛑 Silme işlemi durduruldu.'), true, 2600);
            } else if (errStr.includes('korunan sistem klasörü')) {
                const protMsg = t('nc_delete_protected_path', 'Korunan sistem klasörü silinemez: {path}')
                    .replace('{path}', items.length === 1 ? paths[0] : (errStr.split(':').slice(1).join(':').trim() || paths.join(', ')));
                showAppAlert(protMsg, t('dialog_title_error', 'Hata'), { type: 'error' });
            } else {
                const formatted = formatNCErrorDetails(err, 'delete');
                showAppAlert(formatted.message, t('dialog_title_error', 'Hata'), { type: 'error', details: formatted.details });
            }
        }
    } finally {
        hideDeletePill();
        ncState.isDeleting = false;
        deleteOpUiState.label = '';
        deleteOpUiState.cancelled = false;
    }
}

/**
 * Merge duplicate folders into the oldest folder in current path or selection
 */
export async function performMergeDuplicateFolders() {
    const panel = ncState.panels[ncState.activePanelId];
    if (!panel) return;

    let selectedPaths = [];
    if (panel.selectedItems.size > 1) {
        panel.filteredEntries.forEach(entry => {
            if (panel.selectedItems.has(getEntryKey(entry)) && entry.is_dir && entry.name !== '..') {
                selectedPaths.push(entry.full_path);
            }
        });
    }
    if (selectedPaths.length < 2) {
        selectedPaths = [];
    }

    const confirmMsg = t(
        'nc_merge_folders_confirm',
        'Aynı isimdeki mükerrer klasörler en eski klasörde birleştirilecek ve diğer boşalan klasörler silinecektir. Devam etmek istiyor musunuz?'
    );

    const confirmed = await showAppConfirm(confirmMsg, t('nc_ctx_merge_folders', '🗂️ Klasörleri Birleştir'));
    if (!confirmed) return;

    ncState.isBusy = true;
    try {
        logAction('INFO', tf('log_ui_tabncommander_03', 'NCommander: Klasörleri birleştirme başlatıldı ({p0})...', { p0: panel.source }));
        const result = await callApp('NCMergeDuplicateFolders', panel.source, panel.currentPath, selectedPaths);
        if (result) {
            let msg = t('nc_merge_folders_done', 'Klasör birleştirme tamamlandı. Birleştirilen klasör: {merged}, Taşınan dosya: {moved}')
                .replace('{merged}', result.merged_folders_count || 0)
                .replace('{moved}', result.moved_files_count || 0);
            if (result.errors && result.errors.length > 0) {
                msg += `\n\n${t('nc_warnings_errors', 'Uyarılar/Hatalar')} (${result.errors.length}):\n` + result.errors.slice(0, 3).join('\n');
            }
            showAppAlert(msg, t('nc_ctx_merge_folders', '🗂️ Klasörleri Birleştir'));
        }
    } catch (err) {
        logAction('ERROR', tf('log_ui_tabncommander_04', 'NCommander Klasörleri birleştirme hatası: {p0}', { p0: err?.message || err }));
        showAppAlert(`${t('err_during_op', 'İşlem sırasında hata oluştu')}: ${err?.message || err}`, t('title_error', 'Hata'));
    } finally {
        ncState.isBusy = false;
        panel.selectedItems.clear();
        await loadPanel(ncState.activePanelId, panel.currentPath, true);
    }
}

/**
 * Deduplicate duplicate files sharing name and size
 */
export async function performDeduplicateFiles() {
    const panel = ncState.panels[ncState.activePanelId];
    if (!panel) return;

    let selectedPaths = [];
    if (panel.selectedItems.size > 1) {
        panel.filteredEntries.forEach(entry => {
            if (panel.selectedItems.has(getEntryKey(entry)) && !entry.is_dir && entry.name !== '..') {
                selectedPaths.push(selectionItem(entry));
            }
        });
    }
    if (selectedPaths.length < 2) {
        selectedPaths = [];
    }

    const confirmMsg = t(
        'nc_dedup_files_confirm',
        'Aynı isim ve boyuttaki mükerrer dosyalar taranacak; tarihi yeni olan korunacak, tarihleri aynı ise MD5 kontrolü ile birebir aynı olanlar temizlenecektir. Devam etmek istiyor musunuz?'
    );

    const confirmed = await showAppConfirm(confirmMsg, t('nc_ctx_dedup_files', '📑 Mükerrer Dosyaları Birleştir'));
    if (!confirmed) return;

    ncState.isBusy = true;
    try {
        logAction('INFO', tf('log_ui_tabncommander_05', 'NCommander: Mükerrer dosyaları birleştirme/temizleme başlatıldı ({p0})...', { p0: panel.source }));
        const result = await callApp('NCDeduplicateFiles', panel.source, panel.currentPath, selectedPaths);
        if (result) {
            let msg = t('nc_dedup_files_done', 'Mükerrer dosya temizleme tamamlandı. Silinen: {deleted}, Yeniden adlandırılan: {renamed}')
                .replace('{deleted}', result.deleted_files_count || 0)
                .replace('{renamed}', result.renamed_files_count || 0);
            if (result.errors && result.errors.length > 0) {
                msg += `\n\n${t('nc_warnings_errors', 'Uyarılar/Hatalar')} (${result.errors.length}):\n` + result.errors.slice(0, 3).join('\n');
            }
            showAppAlert(msg, t('nc_ctx_dedup_files', '📑 Mükerrer Dosyaları Birleştir'));
        }
    } catch (err) {
        logAction('ERROR', tf('log_ui_tabncommander_06', 'NCommander Mükerrer dosyaları temizleme hatası: {p0}', { p0: err?.message || err }));
        showAppAlert(`${t('err_during_op', 'İşlem sırasında hata oluştu')}: ${err?.message || err}`, t('title_error', 'Hata'));
    } finally {
        ncState.isBusy = false;
        panel.selectedItems.clear();
        await loadPanel(ncState.activePanelId, panel.currentPath, true);
    }
}

export function openRenameModal() {
    const panel = ncState.panels[ncState.activePanelId];
    const current = panel.filteredEntries[panel.selectedIndex];
    if (!current || current.name === '..') {
        showAppAlert(t('nc_select_item_to_rename', 'İsim değiştirmek için geçerli bir dosya veya klasör seçin.'), t('title_info', 'Bilgi'));
        return;
    }
    if (isSharedWithMeVirtualEntry(current)) {
        showAppAlert(t('shared_with_me_read_only_root', "'Benimle Paylaşılanlar' sanal kökü üzerinde bu işlem yapılamaz."), t('dialog_warning', 'Uyarı'));
        return;
    }

    const modal = document.getElementById('nc-rename-modal');
    const input = document.getElementById('nc-rename-input');
    if (modal && input) {
        input.value = current.name;
        modal.style.display = 'flex';
        input.focus();
        input.select();
    }
}

async function submitRename() {
    const input = document.getElementById('nc-rename-input');
    const modal = document.getElementById('nc-rename-modal');
    const newName = (input?.value || '').trim();
    if (!newName) return;

    const panel = ncState.panels[ncState.activePanelId];
    const current = panel.filteredEntries[panel.selectedIndex];
    if (!current || current.name === '..') return;

    if (newName === current.name) {
        if (modal) modal.style.display = 'none';
        return;
    }

    try {
        await callApp('NCRename', panel.source, current.full_path, newName);
        if (modal) modal.style.display = 'none';
        loadPanel(ncState.activePanelId, panel.currentPath);
    } catch (err) {
        const formatted = formatNCErrorDetails(err, 'rename');
        showAppAlert(`${t('nc_err_rename_failed', 'İsim değiştirilemedi')}: ${formatted.message}`, t('dialog_title_error', 'Hata'), { type: 'error', details: formatted.details });
    }
}

function formatNCErrorDetails(err, op = '') {
    const raw = (err && err.message) ? err.message : String(err || '');
    const lower = raw.toLowerCase();

    const translate = (friendly) => ({ message: friendly, details: raw && raw !== friendly ? raw : '' });

    if (raw.includes('userRateLimitExceeded') || raw.includes('rateLimitExceeded') || (raw.includes('403') && lower.includes('rate limit'))) {
        return translate(t('nc_err_gdrive_rate_limit', 'Google Drive istek hız sınırı aşıldı (Geçici sunucu yoğunluğu). Lütfen birkaç saniye bekleyip tekrar deneyin.'));
    }
    if (raw.includes('quotaExceeded') || raw.includes('storageQuotaExceeded') || raw.includes('dailyLimitExceeded')) {
        return translate(t('nc_err_gdrive_quota_exceeded', 'Google Drive depolama veya API kotası aşıldı.'));
    }
    if (lower.includes('cannot delete root shared directory') || lower.includes('cannot remove root shared directory') || lower.includes('cannot rename root shared directory')) {
        return translate(t('nc_err_root_protected', 'Paylaşılan ana klasörün kendisi silinemez veya yeniden adlandırılamaz; yalnızca içindeki öğelerde işlem yapabilirsiniz.'));
    }
    if (lower.includes('single-file shared link')) {
        return translate(t('nc_err_gdrive_single_file_write', 'Bu paylaşım bağlantısı tek bir dosyaya ait olduğu için içine yeni dosya yüklenemez veya klasör oluşturulamaz.'));
    }
    if (lower.includes('uploads not allowed under read-only') || lower.includes('read-only permission')) {
        return translate(t('nc_err_readonly_write', 'Bu paylaşılan klasör yalnızca okunabilir (Salt Okunur) olarak paylaşılmış. Buraya dosya yükleyemez veya değişiklik yapamazsınız.'));
    }
    if (lower.includes('drop-only permission')) {
        return translate(t('nc_err_drop_only_modify', 'Bu paylaşımda silme veya mevcut dosyaları değiştirme yetkiniz bulunmuyor. Yalnızca yeni dosya ve klasör ekleyebilirsiniz.'));
    }
    if (
        lower.includes('insufficientfilepermissions') ||
        lower.includes('does not have sufficient permissions') ||
        lower.includes('cannotdeletefile') ||
        lower.includes('cannottrashfile') ||
        lower.includes('cannotmodifyinheritedpermission') ||
        lower.includes('permission denied') ||
        (lower.includes('error 403') && lower.includes('permission'))
    ) {
        if (op === 'delete') {
            return translate(t('nc_err_gdrive_insufficient_delete', 'Bu paylaşılan dosya veya klasörü silme yetkiniz bulunmuyor. Paylaşım sahibi size yalnızca görüntüleme veya ekleme izni vermiş olabilir.'));
        }
        if (op === 'rename' || op === 'mkdir' || op === 'write' || op === 'copy' || op === 'move') {
            return translate(t('nc_err_gdrive_insufficient_write', 'Bu paylaşılan öğe üzerinde değişiklik yapma (yazma, yeniden adlandırma veya oluşturma) yetkiniz bulunmuyor.'));
        }
        return translate(t('nc_err_permission_denied', 'Bu işlem için gerekli paylaşım yetkiniz bulunmuyor. Lütfen paylaşım sahibinden izinleri kontrol etmesini isteyin.'));
    }
    if (lower.includes('error 404') || lower.includes('filenotfound') || (lower.includes('notfound') && lower.includes('googleapi'))) {
        return translate(t('nc_err_gdrive_not_found', 'İlgili dosya veya klasör Google Drive üzerinde bulunamadı. Silinmiş veya erişim izniniz kaldırılmış olabilir.'));
    }
    if (lower.includes('error 401') || lower.includes('invalidcredentials') || lower.includes('autherror')) {
        return translate(t('nc_err_gdrive_unauthorized', 'Google Drive oturum veya yetkilendirme süresi dolmuş. Lütfen hesabınızı yeniden bağlayın.'));
    }
    return { message: raw, details: '' };
}

function formatNCError(err, op = '') {
    return formatNCErrorDetails(err, op).message;
}

export function openMkDirModal() {
    const panel = ncState.panels[ncState.activePanelId];
    if (panel && isSharedWithMeVirtualPath(panel.currentPath)) {
        showAppAlert(t('shared_with_me_read_only_root', "'Benimle Paylaşılanlar' sanal kökü üzerinde bu işlem yapılamaz."), t('dialog_title_warning', 'Uyarı'), { type: 'warning' });
        return;
    }
    const modal = document.getElementById('nc-mkdir-modal');
    const input = document.getElementById('nc-mkdir-input');
    if (modal && input) {
        input.value = t('nc_new_folder_default', 'Yeni Klasör');
        modal.style.display = 'flex';
        input.focus();
        input.select();
    }
}

async function submitMkDir() {
    const input = document.getElementById('nc-mkdir-input');
    const modal = document.getElementById('nc-mkdir-modal');
    const name = (input?.value || '').trim();
    if (!name) return;

    const panel = ncState.panels[ncState.activePanelId];
    try {
        await callApp('NCCreateFolder', panel.source, panel.currentPath, name);
        if (modal) modal.style.display = 'none';
        loadPanel(ncState.activePanelId, panel.currentPath);
    } catch (err) {
        const formatted = formatNCErrorDetails(err, 'mkdir');
        showAppAlert(`${t('nc_err_mkdir_failed', 'Klasör oluşturulamadı')}: ${formatted.message}`, t('dialog_title_error', 'Hata'), { type: 'error', details: formatted.details });
    }
}

let viewingEntry = null;
let viewingSource = 'local';

/**
 * F3 Viewer Modal
 */
export async function openViewModal() {
    const panel = ncState.panels[ncState.activePanelId];
    const current = panel.filteredEntries[panel.selectedIndex];
    if (!current || current.is_dir) {
        showAppAlert(t('nc_select_file_to_view', 'Görüntülemek için bir dosya seçin.'), t('title_info', 'Bilgi'));
        return;
    }

    viewingEntry = current;
    viewingSource = panel.source;

    const modal = document.getElementById('nc-view-modal');
    const title = document.getElementById('nc-view-title');
    const body = document.getElementById('nc-view-body');
    const info = document.getElementById('nc-view-info');

    if (title) title.textContent = `👁️ ${t('nc_f3', 'Görüntüle')} (F3): ${current.name}`;
    if (info) info.textContent = `${current.size_display || ''} | ${current.mod_time_str || ''}`;
    if (body) {
        body.innerHTML = `<div class="nc-loading-cell">⏳ ${t('progress_processing', 'Önizleme hazırlanıyor...')}</div>`;
    }
    if (modal) modal.style.display = 'flex';

    try {
        const preview = await callApp('NCGetPreview', panel.source, current.full_path);
        if (info && preview?.info) info.textContent = preview.info;

        if (!body) return;

        if (preview?.type === 'image') {
            body.innerHTML = `
                <div style="display: flex; flex-direction: column; align-items: center; justify-content: center; min-height: 200px; padding: 10px;">
                    <img src="data:${preview.mime_type};base64,${preview.content}" 
                         alt="${escapeHtml(current.name)}"
                         style="max-width: 100%; max-height: calc(80vh - 150px); object-fit: contain; border-radius: 6px; box-shadow: 0 4px 16px rgba(0,0,0,0.25);" />
                </div>
            `;
        } else {
            // Text, Docx, or Hex
            body.innerHTML = `<pre id="nc-view-content" style="font-family: 'Consolas', monospace; font-size: 12.5px; white-space: pre-wrap; margin: 0; user-select: text; padding: 10px;"></pre>`;
            const preEl = document.getElementById('nc-view-content');
            if (preEl) preEl.textContent = preview?.content || t('nc_empty_file', 'Boş dosya.');
        }
    } catch (err) {
        if (body) {
            body.innerHTML = `<div class="nc-error-cell">⚠️ ${escapeHtml(t('nc_preview_failed', 'Önizleme açılamadı'))}: ${escapeHtml(err.message || String(err))}</div>`;
        }
    }
}

/**
 * F4 Editor Modal
 */
let editingFilePath = '';
export async function openEditModal() {
    const panel = ncState.panels[ncState.activePanelId];
    const current = panel.filteredEntries[panel.selectedIndex];
    if (!current || current.is_dir) {
        showAppAlert(t('nc_select_file_to_edit', 'Düzenlemek için bir metin dosyası seçin.'), t('title_info', 'Bilgi'));
        return;
    }

    editingFilePath = current.full_path;
    const modal = document.getElementById('nc-edit-modal');
    const title = document.getElementById('nc-edit-title');
    const textarea = document.getElementById('nc-edit-textarea');
    const status = document.getElementById('nc-edit-status');

    if (title) title.textContent = `✏️ ${t('nc_f4', 'Düzenle')} (F4): ${current.name}`;
    if (textarea) textarea.value = t('loading', 'Yükleniyor...');
    if (status) status.textContent = t('nc_edit_loading', 'Dosya içeriği yükleniyor...');
    if (modal) modal.style.display = 'flex';

    try {
        const text = await callApp('NCGetContent', panel.source, current.full_path);
        if (textarea) {
            textarea.value = text;
            textarea.focus();
        }
        if (status) status.textContent = tf('nc_edit_loaded', 'Yüklendi ({count} karakter).', { count: text.length });
    } catch (err) {
        if (textarea) textarea.value = '';
        if (status) status.textContent = `⚠️ ${t('title_error', 'Hata')}: ${err.message || String(err)}`;
    }
}

async function saveEditedFile() {
    if (!editingFilePath) return;
    const textarea = document.getElementById('nc-edit-textarea');
    const status = document.getElementById('nc-edit-status');
    const modal = document.getElementById('nc-edit-modal');
    const content = textarea?.value || '';

    const panel = ncState.panels[ncState.activePanelId];
    if (status) status.textContent = t('saving', 'Kaydediliyor...');

    try {
        await callApp('NCSaveContent', panel.source, editingFilePath, content);
        if (status) status.textContent = t('nc_edit_saved', '✅ Başarıyla kaydedildi.');
        setTimeout(() => {
            if (modal) modal.style.display = 'none';
            loadPanel(ncState.activePanelId, panel.currentPath, true);
        }, 600);
    } catch (err) {
        if (status) status.textContent = `⚠️ ${formatNCError(err)}`;
    }
}

/**
 * Open Item Properties Modal (Alt+Enter / Context Menu)
 */
export async function openPropertiesModal(customSource, customPaths) {
    let source = customSource;
    let targetPaths = customPaths;

    if (!source || !targetPaths || !Array.isArray(targetPaths) || targetPaths.length === 0) {
        const panel = ncState.panels[ncState.activePanelId];
        if (!panel) return;
        source = panel.source;
        targetPaths = [];
        if (panel.selectedItems && panel.selectedItems.size > 0) {
            panel.filteredEntries.forEach(entry => {
                if (panel.selectedItems.has(getEntryKey(entry))) {
                    targetPaths.push(entry.drive_id ? `id:${entry.drive_id}` : entry.full_path);
                }
            });
        } else {
            const cur = panel.filteredEntries[panel.selectedIndex];
            if (cur && cur.name !== '..') {
                targetPaths.push(cur.drive_id ? `id:${cur.drive_id}` : cur.full_path);
            } else if (panel.currentPath) {
                targetPaths.push(panel.currentPath);
            }
        }
    }

    if (!targetPaths || targetPaths.length === 0) return;

    try {
        const props = await callApp('NCGetItemProperties', source, targetPaths);
        if (!props) return;

        const modal = document.getElementById('nc-properties-modal');
        if (!modal) return;

        // Reset active tab to General
        switchPropertiesTab('general');

        const isDir = Boolean(props.is_dir || props.is_folder);
        const isMulti = Boolean(props.is_multi_select || props.is_multi || targetPaths.length > 1);
        const isCloud = Boolean(
            (props.source_kind && props.source_kind.startsWith('gdrive')) ||
            props.is_cloud ||
            isGDrivePanelSource(source)
        );

        // Sizes
        const rawSize = Number(props.size || 0);
        const sizeDisp = props.size_display || formatFileSize(rawSize);
        const sizeBytesFmt = rawSize.toLocaleString('tr-TR');
        const sizeFullText = `${sizeDisp} (${sizeBytesFmt} bayt)`;

        const rawDiskSize = Number(props.size_on_disk || 0);
        const diskDisp = props.size_on_disk_display || formatFileSize(rawDiskSize);
        const diskBytesFmt = rawDiskSize.toLocaleString('tr-TR');
        const diskFullText = `${diskDisp} (${diskBytesFmt} bayt)`;

        const typeLabel = localizeTypeLabel(props.type_label || props.item_type || (isDir ? (isCloud ? 'Google Drive Klasörü' : 'Dosya Klasörü') : 'Dosya'));
        const locStr = props.location || props.full_path || '-';
        const createdStr = props.created_time_str || props.created_at || props.modified_time_str || '-';
        const modifiedStr = props.modified_time_str || props.modified_at || '-';
        const accessedStr = props.accessed_time_str || props.accessed_at || props.modified_time_str || '-';
        const permsStr = props.permissions || '-';
        const attrsStr = props.attributes || '-';
        const ownerStr = props.owner_group || '-';

        // Set Header Title & Icon
        const iconEl = document.getElementById('nc-prop-icon');
        const titleTextEl = document.getElementById('nc-prop-title-text');
        const bigIconEl = document.getElementById('nc-prop-big-icon');
        const nameEl = document.getElementById('nc-prop-name');
        const typeDescEl = document.getElementById('nc-prop-item-type-desc');

        const itemIcon = isMulti ? '📑' : (isDir ? '📁' : getFileIcon(props.extension));
        if (iconEl) iconEl.textContent = itemIcon;
        if (bigIconEl) bigIconEl.textContent = itemIcon;

        const displayName = isMulti ? (props.name || tf('nc_items_selected', '{count} Öğe Seçildi', { count: targetPaths.length })) : props.name;
        const titleTemplate = t('nc_prop_title', 'Özellikler: {name}');
        if (titleTextEl) titleTextEl.textContent = titleTemplate.replace('{name}', displayName);
        if (nameEl) nameEl.textContent = displayName;
        if (typeDescEl) typeDescEl.textContent = typeLabel;

        // General Tab Elements
        const typeVal = document.getElementById('nc-prop-type-val');
        const locVal = document.getElementById('nc-prop-location-val');
        const sizeVal = document.getElementById('nc-prop-size-val');
        const sizeOnDiskRow = document.getElementById('nc-prop-row-size-on-disk');
        const sizeOnDiskVal = document.getElementById('nc-prop-size-on-disk-val');
        const containsRow = document.getElementById('nc-prop-row-contains');
        const containsText = document.getElementById('nc-prop-contains-text');
        const containsSpinner = document.getElementById('nc-prop-contains-spinner');

        const createdRow = document.getElementById('nc-prop-row-created');
        const createdVal = document.getElementById('nc-prop-created-val');
        const modifiedRow = document.getElementById('nc-prop-row-modified');
        const modifiedVal = document.getElementById('nc-prop-modified-val');
        const accessedRow = document.getElementById('nc-prop-row-accessed');
        const accessedVal = document.getElementById('nc-prop-accessed-val');

        const attrsDivider = document.getElementById('nc-prop-local-attrs-divider');
        const attrsTable = document.getElementById('nc-prop-table-attrs');
        const attrsVal = document.getElementById('nc-prop-attributes-val');
        const permsVal = document.getElementById('nc-prop-permissions-val');
        const ownerVal = document.getElementById('nc-prop-owner-val');

        if (typeVal) typeVal.textContent = typeLabel;
        if (locVal) locVal.textContent = locStr;

        const calcFolderBtn = document.getElementById('btn-nc-prop-calc-folder-stats');

        if (isDir) {
            if (isCloud) {
                if (sizeVal) sizeVal.textContent = '-';
                if (sizeOnDiskRow) sizeOnDiskRow.style.display = 'none';
            } else {
                if (sizeVal) sizeVal.textContent = t('nc_prop_counting', 'Hesaplanıyor...');
                if (sizeOnDiskRow) {
                    sizeOnDiskRow.style.display = '';
                    if (sizeOnDiskVal) sizeOnDiskVal.textContent = t('nc_prop_counting', 'Hesaplanıyor...');
                }
            }
        } else {
            if (sizeVal) sizeVal.textContent = sizeFullText;
            if (sizeOnDiskRow) {
                if (rawDiskSize > 0 && !isCloud && !isMulti) {
                    sizeOnDiskRow.style.display = '';
                    if (sizeOnDiskVal) sizeOnDiskVal.textContent = diskFullText;
                } else {
                    sizeOnDiskRow.style.display = 'none';
                }
            }
        }

        // Folder & Multi Contains
        if (containsRow) {
            if (isMulti) {
                containsRow.style.display = '';
                if (containsSpinner) containsSpinner.style.display = 'none';
                if (calcFolderBtn) calcFolderBtn.style.display = 'none';
                const fileCnt = props.total_selected_files ?? props.file_count ?? 0;
                const folderCnt = props.total_selected_folders ?? props.folder_count ?? 0;
                const summaryTemplate = t('nc_prop_files_folders_summary', '{files} Dosya, {folders} Klasör');
                if (containsText) containsText.textContent = summaryTemplate
                    .replace('{files}', String(fileCnt))
                    .replace('{folders}', String(folderCnt));
            } else if (isDir) {
                containsRow.style.display = '';
                const calcPath = props.drive_id ? `id:${props.drive_id}` : (props.full_path || props.drive_id);

                const executeCalcFolderStats = () => {
                    if (containsSpinner) containsSpinner.style.display = 'inline-block';
                    if (calcFolderBtn) calcFolderBtn.style.display = 'none';
                    if (containsText) containsText.textContent = t('nc_prop_counting', 'Hesaplanıyor...');
                    if (sizeVal) sizeVal.textContent = t('nc_prop_counting', 'Hesaplanıyor...');
                    if (sizeOnDiskVal && !isCloud) sizeOnDiskVal.textContent = t('nc_prop_counting', 'Hesaplanıyor...');

                    callApp('NCCalculateFolderStats', source, calcPath)
                        .then(stats => {
                            if (stats && modal.style.display !== 'none') {
                                if (containsSpinner) containsSpinner.style.display = 'none';
                                if (calcFolderBtn) calcFolderBtn.style.display = 'none';
                                const sFiles = stats.file_count || 0;
                                const sFolders = stats.folder_count || 0;
                                const sBytes = Number(stats.total_bytes || 0);
                                const sBytesFmt = stats.size_display || formatFileSize(sBytes);
                                const sBytesWithDots = sBytes.toLocaleString('tr-TR');
                                const summaryTemplate = t('nc_prop_files_folders_summary', '{files} Dosya, {folders} Klasör');
                                const cntStr = summaryTemplate
                                    .replace('{files}', String(sFiles))
                                    .replace('{folders}', String(sFolders));
                                if (containsText) containsText.textContent = `${cntStr}`;
                                if (sizeVal) sizeVal.textContent = `${sBytesFmt} (${sBytesWithDots} bayt)`;
                                if (sizeOnDiskVal && !isCloud) {
                                    const sDisk = Number(stats.size_on_disk || 0);
                                    const sDiskFmt = stats.size_on_disk_display || stats.size_on_disk_formatted || formatFileSize(sDisk);
                                    const sDiskWithDots = sDisk.toLocaleString('tr-TR');
                                    sizeOnDiskVal.textContent = `${sDiskFmt} (${sDiskWithDots} bayt)`;
                                }
                            }
                        })
                        .catch(() => {
                            if (containsSpinner) containsSpinner.style.display = 'none';
                            if (calcFolderBtn) calcFolderBtn.style.display = isCloud ? 'inline-block' : 'none';
                            if (containsText) containsText.textContent = '-';
                            if (sizeVal) sizeVal.textContent = '-';
                        });
                };

                if (isCloud) {
                    // For Cloud / Google Drive: Do NOT auto-scan recursively to preserve API rate limits. Offer on-demand button.
                    if (containsSpinner) containsSpinner.style.display = 'none';
                    if (calcFolderBtn) {
                        calcFolderBtn.style.display = 'inline-block';
                        calcFolderBtn.onclick = (e) => {
                            e.preventDefault();
                            executeCalcFolderStats();
                        };
                    }
                    if (containsText) containsText.textContent = '-';
                } else {
                    // For local filesystem: fast & free, calculate immediately
                    if (calcFolderBtn) calcFolderBtn.style.display = 'none';
                    executeCalcFolderStats();
                }
            } else {
                containsRow.style.display = 'none';
                if (calcFolderBtn) calcFolderBtn.style.display = 'none';
            }
        }

        // Dates
        if (createdRow) createdRow.style.display = isMulti ? 'none' : '';
        if (modifiedRow) modifiedRow.style.display = isMulti ? 'none' : '';
        if (accessedRow) accessedRow.style.display = isMulti ? 'none' : '';
        if (createdVal) createdVal.textContent = createdStr;
        if (modifiedVal) modifiedVal.textContent = modifiedStr;
        if (accessedVal) accessedVal.textContent = accessedStr;

        // Attributes & Permissions (Local)
        if (attrsDivider) attrsDivider.style.display = (isCloud || isMulti) ? 'none' : '';
        if (attrsTable) attrsTable.style.display = (isCloud || isMulti) ? 'none' : '';
        if (attrsVal) attrsVal.textContent = attrsStr;
        if (permsVal) permsVal.textContent = permsStr;
        if (ownerVal) ownerVal.textContent = ownerStr;

        // Details Tab
        const dimRow = document.getElementById('nc-prop-row-dimensions');
        const dimVal = document.getElementById('nc-prop-dimensions-val');
        const imageDims = props.image_dimensions || props.dimensions;
        if (dimRow) {
            if (imageDims && !isMulti) {
                dimRow.style.display = '';
                if (dimVal) dimVal.textContent = imageDims;
            } else {
                dimRow.style.display = 'none';
            }
        }

        // Multimedia Details
        const durRow = document.getElementById('nc-prop-row-duration');
        const durVal = document.getElementById('nc-prop-duration-val');
        const resRow = document.getElementById('nc-prop-row-resolution');
        const resVal = document.getElementById('nc-prop-resolution-val');
        const audBitRow = document.getElementById('nc-prop-row-audio-bitrate');
        const audBitVal = document.getElementById('nc-prop-audio-bitrate-val');
        const audChRow = document.getElementById('nc-prop-row-audio-channels');
        const audChVal = document.getElementById('nc-prop-audio-channels-val');
        const audTitleRow = document.getElementById('nc-prop-row-audio-title');
        const audTitleVal = document.getElementById('nc-prop-audio-title-val');
        const audArtRow = document.getElementById('nc-prop-row-audio-artist');
        const audArtVal = document.getElementById('nc-prop-audio-artist-val');
        const audAlbRow = document.getElementById('nc-prop-row-audio-album');
        const audAlbVal = document.getElementById('nc-prop-audio-album-val');
        const audYearGenreRow = document.getElementById('nc-prop-row-audio-year-genre');
        const audYearGenreVal = document.getElementById('nc-prop-audio-year-genre-val');

        if (durRow) {
            durRow.style.display = (props.media_duration && !isMulti) ? '' : 'none';
            if (durVal) durVal.textContent = props.media_duration || '-';
        }
        if (resRow) {
            resRow.style.display = (props.media_resolution && !isMulti) ? '' : 'none';
            if (resVal) resVal.textContent = props.media_resolution || '-';
        }
        if (audBitRow) {
            const bitRateStr = [props.media_bitrate, props.media_sample_rate].filter(Boolean).join(' / ');
            audBitRow.style.display = (bitRateStr && !isMulti) ? '' : 'none';
            if (audBitVal) audBitVal.textContent = bitRateStr || '-';
        }
        if (audChRow) {
            audChRow.style.display = (props.media_channels && !isMulti) ? '' : 'none';
            if (audChVal) audChVal.textContent = props.media_channels || '-';
        }
        if (audTitleRow) {
            audTitleRow.style.display = (props.audio_title && !isMulti) ? '' : 'none';
            if (audTitleVal) audTitleVal.textContent = props.audio_title || '-';
        }
        if (audArtRow) {
            audArtRow.style.display = (props.audio_artist && !isMulti) ? '' : 'none';
            if (audArtVal) audArtVal.textContent = props.audio_artist || '-';
        }
        if (audAlbRow) {
            audAlbRow.style.display = (props.audio_album && !isMulti) ? '' : 'none';
            if (audAlbVal) audAlbVal.textContent = props.audio_album || '-';
        }
        if (audYearGenreRow) {
            const yearGenreStr = [props.audio_year, props.audio_genre].filter(Boolean).join(' • ');
            audYearGenreRow.style.display = (yearGenreStr && !isMulti) ? '' : 'none';
            if (audYearGenreVal) audYearGenreVal.textContent = yearGenreStr || '-';
        }

        // Document Details
        const docSumRow = document.getElementById('nc-prop-row-doc-summary');
        const docSumVal = document.getElementById('nc-prop-doc-summary-val');
        const docAutRow = document.getElementById('nc-prop-row-doc-author');
        const docAutVal = document.getElementById('nc-prop-doc-author-val');

        if (docSumRow) {
            docSumRow.style.display = (props.doc_summary_text && !isMulti) ? '' : 'none';
            if (docSumVal) docSumVal.textContent = props.doc_summary_text || '-';
        }
        if (docAutRow) {
            const autTitleStr = [props.doc_author, props.doc_title ? `"${props.doc_title}"` : ''].filter(Boolean).join(' - ');
            docAutRow.style.display = (autTitleStr && !isMulti) ? '' : 'none';
            if (docAutVal) docAutVal.textContent = autTitleStr || '-';
        }

        // Archive Details & Preview List
        const arcSumRow = document.getElementById('nc-prop-row-archive-summary');
        const arcSumVal = document.getElementById('nc-prop-archive-summary-val');
        const arcBox = document.getElementById('nc-prop-archive-box');
        const arcList = document.getElementById('nc-prop-archive-files-list');
        const arcRatioBadge = document.getElementById('nc-prop-archive-ratio-badge');
        const arcMoreInd = document.getElementById('nc-prop-archive-more-indicator');

        const hasArchiveData = (props.archive_file_count > 0 || props.archive_folder_count > 0) && !isMulti;
        if (arcSumRow) {
            arcSumRow.style.display = hasArchiveData ? '' : 'none';
            if (arcSumVal) {
                const fCnt = props.archive_file_count || 0;
                const dCnt = props.archive_folder_count || 0;
                const uSize = props.archive_uncompressed_size_display || formatFileSize(props.archive_uncompressed_size || 0);
                arcSumVal.textContent = tf('nc_archive_summary', '{files} Dosya, {dirs} Klasör (Açılmış: {size})', { files: fCnt, dirs: dCnt, size: uSize });
            }
        }

        if (arcBox) {
            if (hasArchiveData && Array.isArray(props.archive_sample_files) && props.archive_sample_files.length > 0) {
                arcBox.style.display = 'block';
                if (arcRatioBadge) {
                    arcRatioBadge.textContent = props.archive_ratio ? tf('nc_archive_ratio', '{ratio} Sıkıştırma', { ratio: props.archive_ratio }) : t('nc_archive_contents', 'Arşiv İçeriği');
                }
                if (arcList) {
                    arcList.innerHTML = props.archive_sample_files.map(f => `
                        <div style="display: flex; justify-content: space-between; align-items: center; padding: 2px 4px; border-bottom: 1px dotted var(--border-color);">
                            <span style="overflow: hidden; text-overflow: ellipsis; white-space: nowrap; max-width: 72%;" title="${escapeHtml(f.name)}">${f.is_dir ? '📁 ' : '📄 '}${escapeHtml(f.name)}</span>
                            <span style="color: var(--text-muted); font-size: 11px; flex-shrink: 0; font-family: monospace;">${escapeHtml(f.size_display || (f.is_dir ? '<DIR>' : formatFileSize(f.size)))}</span>
                        </div>
                    `).join('');
                }
                if (arcMoreInd) {
                    let hint = '';
                    if (props.archive_partial) {
                        hint = t('nc_prop_archive_partial', 'Tarama erken durduruldu; arşivde en az {n} dosya var.')
                            .replace('{n}', () => String(props.archive_file_count || 0));
                    } else if (props.archive_has_more_files && (props.archive_more_files_count || 0) > 0) {
                        hint = t('nc_prop_archive_more', '… ve {n} dosya daha')
                            .replace('{n}', () => String(props.archive_more_files_count));
                    }
                    arcMoreInd.textContent = hint;
                    arcMoreInd.style.display = hint ? 'block' : 'none';
                }
            } else {
                arcBox.style.display = 'none';
            }
        }

        const symRow = document.getElementById('nc-prop-row-symlink');
        const symVal = document.getElementById('nc-prop-symlink-val');
        if (symRow) {
            if (props.is_symlink && props.symlink_target && !isMulti) {
                symRow.style.display = '';
                if (symVal) symVal.textContent = props.symlink_target;
            } else {
                symRow.style.display = 'none';
            }
        }

        // SHA-256 Checksum Calculation & Copy
        const sha256Row = document.getElementById('nc-prop-row-sha256');
        const sha256Val = document.getElementById('nc-prop-sha256-val');
        const calcSha256Btn = document.getElementById('btn-nc-prop-calc-sha256');
        const copySha256Btn = document.getElementById('btn-nc-prop-copy-sha256');
        const initialSha256 = props.sha256_checksum || '';

        if (sha256Row) {
            if (isDir || isMulti) {
                sha256Row.style.display = 'none';
            } else {
                sha256Row.style.display = '';
                if (initialSha256) {
                    if (sha256Val) sha256Val.textContent = initialSha256;
                    if (calcSha256Btn) calcSha256Btn.style.display = 'none';
                    if (copySha256Btn) copySha256Btn.style.display = '';
                } else {
                    if (sha256Val) sha256Val.textContent = '-';
                    if (calcSha256Btn) {
                        calcSha256Btn.style.display = '';
                        calcSha256Btn.disabled = false;
                        calcSha256Btn.textContent = t('nc_prop_btn_calculate_hash', 'Hesapla');
                        calcSha256Btn.onclick = async () => {
                            calcSha256Btn.disabled = true;
                            calcSha256Btn.textContent = '⏳ ...';
                            try {
                                const hash = await callApp('NCCalculateFileHash', source, props.full_path, 'sha256');
                                if (sha256Val) sha256Val.textContent = hash || '-';
                                calcSha256Btn.style.display = 'none';
                                if (copySha256Btn) copySha256Btn.style.display = '';
                            } catch (hErr) {
                                calcSha256Btn.textContent = `⚠️ ${t('title_error', 'Hata')}`;
                            }
                        };
                    }
                    if (copySha256Btn) copySha256Btn.style.display = 'none';
                }
            }
        }

        // Cloud Tab
        const cloudTabBtn = document.getElementById('nc-prop-tab-cloud-btn');
        const driveIdVal = document.getElementById('nc-prop-drive-id-val');
        const mimeVal = document.getElementById('nc-prop-mime-val');
        const ownerCloudVal = document.getElementById('nc-prop-drive-owner-val');
        const versionVal = document.getElementById('nc-prop-drive-version-val');
        const trashVal = document.getElementById('nc-prop-in-trash-val');
        const webLinkSection = document.getElementById('nc-prop-web-link-section');
        const btnOpenWeb = document.getElementById('btn-nc-prop-open-web');

        if (isCloud && !isMulti) {
            if (cloudTabBtn) cloudTabBtn.style.display = '';
            if (driveIdVal) driveIdVal.textContent = props.drive_id || '-';
            if (mimeVal) mimeVal.textContent = props.mime_type || '-';
            const ownerEmail = props.owner_email || props.drive_owner || '-';
            if (ownerCloudVal) ownerCloudVal.textContent = ownerEmail;
            const ver = props.version || props.drive_version;
            if (versionVal) versionVal.textContent = ver ? String(ver) : '-';
            if (trashVal) trashVal.textContent = props.in_trash ? t('yes', 'Evet') : t('no', 'Hayır');

            if (webLinkSection && btnOpenWeb) {
                if (props.web_view_link) {
                    webLinkSection.style.display = '';
                    btnOpenWeb.onclick = () => {
                        window.open(props.web_view_link, '_blank');
                    };
                } else {
                    webLinkSection.style.display = 'none';
                }
            }
        } else {
            if (cloudTabBtn) cloudTabBtn.style.display = 'none';
        }

        // Setup Copy Buttons
        const setupCopyBtn = (btnId, getTextFn) => {
            const btn = document.getElementById(btnId);
            if (!btn) return;
            btn.onclick = async () => {
                const text = getTextFn();
                if (!text || text === '-') return;
                try {
                    await navigator.clipboard.writeText(text);
                    const orig = btn.textContent;
                    btn.textContent = '✓';
                    setTimeout(() => { btn.textContent = orig; }, 1200);
                } catch (e) {
                    console.error('Clipboard copy error:', e);
                }
            };
        };

        setupCopyBtn('btn-nc-prop-copy-location', () => locStr);
        setupCopyBtn('btn-nc-prop-copy-sha256', () => sha256Val ? sha256Val.textContent : '');
        setupCopyBtn('btn-nc-prop-copy-drive-id', () => props.drive_id || '');

        modal.style.display = 'flex';
    } catch (err) {
        console.error('[NCommander] openPropertiesModal error:', err);
        showAppAlert(t('nc_prop_load_error', 'Özellikler yüklenemedi: ') + (err.message || String(err)), t('title_error', 'Hata'));
    }
}

/**
 * Switch tabs in Properties Modal
 */
function switchPropertiesTab(tabName) {
    document.querySelectorAll('.nc-prop-tab-btn').forEach(b => {
        if (b.dataset.tab === tabName) {
            b.classList.add('active');
        } else {
            b.classList.remove('active');
        }
    });

    ['general', 'details', 'cloud'].forEach(tName => {
        const content = document.getElementById(`nc-prop-tab-${tName}`);
        if (content) {
            content.style.display = tName === tabName ? 'block' : 'none';
        }
    });
}

/**
 * F9 Compare Directories (Deep Recursive Comparison matching Compare Tab)
 */
// ---------------------------------------------------------------------------
// Shared diff list (F9) integration: panel marks, stale banner, diff-aware
// F5/F6/F8. The DiffSet lives in the backend; diffList.js mirrors it.

// Statuses whose entries F9 selects in the displayed directories.
const DIFF_SELECT_STATUSES = new Set(['left_only', 'right_only', 'modified', 'conflict', 'contains']);
const DIFF_ROW_CLASSES = ['nc-diff-row', 'nc-diff-only', 'nc-diff-modified', 'nc-diff-conflict', 'nc-diff-contains', 'nc-diff-blocked'];

// Panel source vs DiffRoot kind. "gdrive" and "gdrive:<default account>" are
// the same My Drive; other kinds compare case-insensitively.
function diffKindEquals(panelKind, rootKind) {
    const a = String(panelKind || '').trim();
    const b = String(rootKind || '').trim();
    if (a.toLowerCase() === b.toLowerCase()) return true;
    const isMyDrive = (k) => k === 'gdrive' || k.startsWith('gdrive:');
    return isMyDrive(a) && isMyDrive(b) && getEffectiveGDriveAccountId(a) === getEffectiveGDriveAccountId(b);
}

// DiffSet side ('left' | 'right') the panel's current directory is under, or
// null (no DiffSet, outside both roots, computer root, inside an archive).
function diffSideForPanel(panelId) {
    const panel = ncState.panels[panelId];
    const cur = diffState.current;
    if (!panel || !cur) return null;
    if (panel.source === 'local' && (isComputerRoot(panel) || String(panel.currentPath || '').includes('::'))) return null;
    return panelSideForDiff(cur, panel, { kindEquals: diffKindEquals, preferredSide: panelId });
}

function diffMarkForEntry(panel, entry) {
    const dm = panel && panel.diffMarks;
    const cur = diffState.current;
    if (!dm || !entry || !cur || dm.diffId !== cur.id || dm.source !== panel.source || dm.path !== panel.currentPath) return '';
    return dm.marks[String(entry.name || '').normalize('NFC')] || '';
}

function diffStatusLabel(status) {
    switch (status) {
        case 'left_only': return t('diff_st_left_only', 'Yalnızca solda');
        case 'right_only': return t('diff_st_right_only', 'Yalnızca sağda');
        case 'modified': return t('diff_st_modified', 'Değişmiş');
        case 'conflict': return t('diff_st_conflict', 'Çakışma');
        case 'contains': return t('diff_st_contains', 'İçinde fark var');
        case 'name_conflict': return t('diff_st_name_conflict', 'Ad çakışması (elle çözülmeli)');
        case 'unknown': return t('diff_st_unknown', 'Bilinmiyor (okunamadı)');
        case 'uncomparable': return t('diff_st_uncomparable', 'Karşılaştırılamaz');
        case 'duplicate': return t('diff_st_duplicate', 'Mükerrer ad');
        default: return status;
    }
}

function applyDiffMarkToRow(tr, status) {
    if (!tr) return;
    tr.classList.remove(...DIFF_ROW_CLASSES);
    if (!status) {
        if (tr.dataset.diffStatus) {
            delete tr.dataset.diffStatus;
            tr.removeAttribute('title');
        }
        return;
    }
    tr.classList.add('nc-diff-row', statusClass(status));
    tr.dataset.diffStatus = status;
    tr.title = diffStatusLabel(status);
}

function applyDiffMarksToRows(panelId) {
    const panel = ncState.panels[panelId];
    if (!panel) return;
    getPanelEntryRows(panelId).forEach((r, i) => {
        applyDiffMarkToRow(r, diffMarkForEntry(panel, panel.filteredEntries[i]));
    });
}

// Requests the marks of the displayed directory only; never blocks
// rendering (rows are updated when the answer arrives, and an answer for a
// directory no longer shown is dropped). Resolves with {path, source, marks}
// of the fetched directory, or null.
function refreshPanelDiffMarks(panelId) {
    const panel = ncState.panels[panelId];
    if (!panel) return Promise.resolve(null);
    updateDiffBanner(panelId);
    const cur = diffState.current;
    const side = diffSideForPanel(panelId);
    panel.diffMarksSeq = (panel.diffMarksSeq || 0) + 1;
    const seq = panel.diffMarksSeq;
    if (!side || !cur || ['scanning', 'cancelled', 'failed'].includes(cur.state)) {
        if (panel.diffMarks) {
            panel.diffMarks = null;
            applyDiffMarksToRows(panelId);
        }
        return Promise.resolve(null);
    }
    const want = { diffId: cur.id, source: panel.source, path: panel.currentPath };
    return getDirMarks(side, panel.currentPath).then((marks) => {
        const got = { ...want, marks: marks || {} };
        if (seq === panel.diffMarksSeq && panel.source === want.source && panel.currentPath === want.path) {
            panel.diffMarks = got;
            applyDiffMarksToRows(panelId);
        }
        return got;
    }).catch((err) => {
        if (seq === panel.diffMarksSeq) {
            console.warn(`[NCommander] diff marks (${panelId}) failed:`, err);
            panel.diffMarks = null;
            applyDiffMarksToRows(panelId);
        }
        return null;
    });
}

// "Comparison is stale" strip above the table of a panel inside a stale
// DiffSet's root: the text re-compares the DiffSet's own roots, the ✕ at its
// end clears the diff list (same as the toolbar's Clear button).
function updateDiffBanner(panelId) {
    const panelEl = document.getElementById(`nc-panel-${panelId}`);
    if (!panelEl) return;
    const cur = diffState.current;
    const show = Boolean(cur && cur.state === 'stale' && diffSideForPanel(panelId));
    let el = panelEl.querySelector('.nc-diff-stale-banner');
    if (!show) {
        if (el) el.style.display = 'none';
        return;
    }
    if (!el) {
        el = document.createElement('div');
        el.className = 'nc-diff-stale-banner';
        const action = document.createElement('button');
        action.type = 'button';
        action.className = 'nc-diff-stale-action';
        action.addEventListener('click', (e) => {
            e.stopPropagation();
            const c = diffState.current;
            if (c && c.left && c.right) comparePanels({ left: c.left, right: c.right });
        });
        const clear = document.createElement('button');
        clear.type = 'button';
        clear.className = 'nc-diff-stale-clear';
        clear.textContent = '✕';
        clear.addEventListener('click', (e) => {
            e.stopPropagation();
            clearDiffList();
        });
        el.append(action, clear);
        const container = panelEl.querySelector('.nc-table-container');
        panelEl.insertBefore(el, container || null);
    }
    el.querySelector('.nc-diff-stale-action').textContent = `⚠️ ${t('diff_nc_stale_banner', 'Karşılaştırma eski — yeniden karşılaştır (F9)')}`;
    const clearLabel = t('diff_nc_ctx_clear', '🧹 Karşılaştırmayı temizle');
    const clearBtn = el.querySelector('.nc-diff-stale-clear');
    clearBtn.title = clearLabel;
    clearBtn.setAttribute('aria-label', clearLabel);
    el.style.display = '';
}

// Toolbar "Clear comparison" button: shown while a diff list exists and no
// scan runs (a scan's own cancel lives on the F9 button).
function updateDiffClearButton() {
    const btn = document.getElementById('btn-nc-diff-clear');
    if (!btn) return;
    const cur = diffState.current;
    btn.style.display = (cur && cur.state !== 'scanning' && !ncState.isComparing) ? '' : 'none';
}

function refreshAllDiffMarks() {
    updateDiffClearButton();
    return Promise.all(['left', 'right'].map(id => refreshPanelDiffMarks(id)));
}

// Scope of a diff job: the selected (or cursor) entries' paths relative to
// the DiffSet root of that side; nothing selected → the current directory
// ("" at the root = whole set → []). null when a selected entry cannot be
// mapped (never widen a selection).
function diffScopeForPanel(panelId, cur, side) {
    const panel = ncState.panels[panelId];
    const entries = getEffectiveSelectedEntries(panelId);
    if (entries.length > 0) {
        const rels = [];
        for (const e of entries) {
            const rel = relPathInRoot(cur, side, e.path);
            if (rel === null || rel === '') return null;
            rels.push(rel);
        }
        return Array.from(new Set(rels));
    }
    const dirRel = relPathInRoot(cur, side, panel.currentPath);
    if (dirRel === null) return null;
    return dirRel === '' ? [] : [dirRel];
}

// Dialog line for a narrowed scope: the selected entry's name, the number of
// selected entries, or the sub-folder ('' = whole list, no line).
function diffScopeLabel(panelId, scopePaths) {
    if (!scopePaths || scopePaths.length === 0) return '';
    const entries = getEffectiveSelectedEntries(panelId);
    if (entries.length === 1) {
        return tf('diff_dlg_scope_one', 'Kapsam: yalnızca seçili öğe ({name})', { name: entries[0].name });
    }
    if (entries.length > 1) {
        return tf('diff_dlg_scope_many', 'Kapsam: seçili {n} öğe', { n: entries.length });
    }
    return tf('diff_dlg_scope_dir', 'Kapsam: yalnızca bu klasör ({path})', { path: scopePaths[0] });
}

// Side of the active panel when F5/F6/F8 work on the diff list: a ready
// DiffSet and the panel inside one of its roots; null → legacy flow. Kept
// synchronous so the legacy flow starts without an extra await.
function diffOperationSide() {
    const cur = diffState.current;
    if (!cur || cur.state !== 'ready') return null;
    return diffSideForPanel(ncState.activePanelId);
}

// F5/F6/F8 inside a ready DiffSet root: opens the shared confirm dialog.
// Returns true when handled (queued or cancelled), false to run the legacy
// flow (no/stale/scanning DiffSet, outside the roots, or {legacy:true}).
async function tryDiffOperation(op) {
    const panelId = ncState.activePanelId;
    const cur = diffState.current;
    const side = diffOperationSide();
    if (!side) return false;
    const scopePaths = diffScopeForPanel(panelId, cur, side);
    if (scopePaths === null) return false;
    const scopeLabel = diffScopeLabel(panelId, scopePaths);
    let res;
    try {
        res = await openDiffJobDialog({ op, side, scopePaths, scopeLabel });
    } catch (err) {
        showAppAlert(String((err && err.message) || err), t('dialog_title_error', 'Hata'), { type: 'error' });
        return true;
    }
    if (res && res.legacy) return false;
    if (Array.isArray(res) && res.length > 0) {
        logAction('INFO', tf('diff_nc_jobs_queued', '[NCommander] Fark listesinden {n} iş kuyruğa eklendi.', { n: res.length }));
        refreshQueueDrawer();
    }
    return true;
}

export async function clearDiffList() {
    try {
        await clearDiff();
    } catch (err) {
        showAppAlert(String((err && err.message) || err), t('dialog_title_error', 'Hata'), { type: 'error' });
    }
    ['left', 'right'].forEach(id => {
        ncState.panels[id].diffMarks = null;
        applyDiffMarksToRows(id);
        updateDiffBanner(id);
    });    updateDiffClearButton();
}

const diffCompareProgress = { left: null, right: null, cancelRequested: false };

function renderDiffCompareProgress() {
    const btnCompare = document.getElementById('btn-nc-compare');
    if (!btnCompare || !ncState.isComparing) return;
    if (diffCompareProgress.cancelRequested) {
        btnCompare.textContent = t('diff_nc_cancelling', '⏳ İptal ediliyor...');
        return;
    }
    let files = 0, dirs = 0;
    ['left', 'right'].forEach(s => {
        const p = diffCompareProgress[s];
        if (p) { files += Number(p.files) || 0; dirs += Number(p.dirs) || 0; }
    });
    btnCompare.textContent = tf('diff_nc_progress', '⏳ {files} dosya, {dirs} klasör tarandı (F9/Esc: iptal)', { files, dirs });
}

function onDiffCompareProgress(data) {
    if (!ncState.isComparing || !data || (data.side !== 'left' && data.side !== 'right')) return;
    diffCompareProgress[data.side] = { files: data.files, dirs: data.dirs };
    renderDiffCompareProgress();
}

function cancelRunningCompare() {
    if (!ncState.isComparing) return;
    diffCompareProgress.cancelRequested = true;
    renderDiffCompareProgress();
    Promise.resolve(cancelDiffCompare()).catch(() => {});
}

// Selects the entries with a diff mark in each displayed directory under a
// root (old F9 habit), using the marks fetched by this F9 run (fetched[i]
// for ['left', 'right'][i]) so that a concurrent refresh cannot drop them.
// Returns the number of selected entries.
function selectDiffEntriesInPanels(fetched) {
    let count = 0;
    ['left', 'right'].forEach((id, i) => {
        const panel = ncState.panels[id];
        const got = fetched && fetched[i];
        if (!got || panel.source !== got.source || panel.currentPath !== got.path) return;
        panel.selectedItems.clear();
        (panel.filteredEntries || []).forEach(e => {
            const mark = got.marks[String(e.name || '').normalize('NFC')] || '';
            if (DIFF_SELECT_STATUSES.has(mark)) {
                panel.selectedItems.add(getEntryKey(e));
                count++;
            }
        });
        renderTable(id);
    });
    return count;
}

function showDiffCompareSummary(view, selectedCount) {
    const title = `${t('nc_f9', 'Karşılaştır')} (F9)`;
    const s = (view && view.summary) || {};
    const c = s.counts || {};
    const n = (k) => Number(c[k]) || 0;
    const actionable = n('left_only') + n('right_only') + n('modified') + n('conflict');
    const blocked = n('name_conflict') + n('unknown') + n('uncomparable') + n('duplicate');
    const sameLine = tf('diff_sum_same', '🟢 Birebir aynı: {files} dosya, {dirs} klasör', { files: s.same_files || 0, dirs: s.same_dirs || 0 });
    if (actionable + blocked === 0 && !(s.unreadable_dirs > 0)) {
        showAppAlert(`${t('nc_alert_compare_equal', 'Her iki panel de tamamen aynı içeriğe sahip!')}\n\n${sameLine}`, title);
        return;
    }
    const lines = [
        tf('diff_sum_left_only', '🔵 Yalnızca solda: {n}', { n: n('left_only') }),
        tf('diff_sum_right_only', '🟠 Yalnızca sağda: {n}', { n: n('right_only') }),
        tf('diff_sum_modified', '🟡 Değişmiş: {n}', { n: n('modified') }),
        tf('diff_sum_conflict', '🔴 Çakışan: {n}', { n: n('conflict') })
    ];
    if (n('name_conflict') > 0) lines.push(tf('diff_sum_name_conflict', '⛔ Ad çakışması (elle çözülmeli): {n}', { n: n('name_conflict') }));
    if (n('unknown') > 0) lines.push(tf('diff_sum_unknown', '❔ Bilinmiyor (okunamadı): {n}', { n: n('unknown') }));
    if (n('uncomparable') > 0) lines.push(tf('diff_sum_uncomparable', '📄 Karşılaştırılamaz (Google Dokümanlar): {n}', { n: n('uncomparable') }));
    if (n('duplicate') > 0) lines.push(tf('diff_sum_duplicate', '👥 Mükerrer ad: {n}', { n: n('duplicate') }));
    if (s.unreadable_dirs > 0) lines.push(tf('diff_sum_unreadable', '⚠️ Okunamayan klasör: {n}', { n: s.unreadable_dirs }));
    if (s.skipped > 0) lines.push(tf('diff_sum_skipped', '↪️ Atlanan (bağlantı/kısayol): {n}', { n: s.skipped }));
    lines.push(sameLine);
    let msg = `📊 ${title} & ${t('nc_cmp_diff_analysis', 'Fark Analizi')} — ${t('diff_sum_subtrees', 'alt klasörler dahil')}:\n\n` +
        lines.map(l => `• ${l}`).join('\n');
    if (view && view.state === 'stale') {
        msg += `\n\n⚠️ ${t('diff_nc_stale_banner', 'Karşılaştırma eski — yeniden karşılaştır (F9)')}`;
    }
    msg += `\n\n➡️ ${tf('nc_cmp_selected_diffs', '{count} farklı dosya ve klasör panellerde seçildi.', { count: selectedCount })}`;
    msg += `\n${t('diff_sum_hint', 'F5/F6/F8 artık yalnızca fark listesindeki öğelere uygulanır.')}`;
    showAppAlert(msg, title);
}

/**
 * F9: compare both panels' directories recursively into the shared diff list
 * (one active DiffSet; see diffList.js). F9 or Esc again cancels. `roots`
 * ({left, right} DiffRoots) re-compares a DiffSet's own roots (stale banner).
 */
export async function comparePanels(roots = null) {
    if (ncState.isComparing) {
        cancelRunningCompare();
        return;
    }

    let req;
    if (roots && roots.left && roots.right) {
        req = {
            left_kind: roots.left.source_kind, left_path: roots.left.root_path,
            right_kind: roots.right.source_kind, right_path: roots.right.root_path
        };
    } else {
        const leftPanel = ncState.panels.left;
        const rightPanel = ncState.panels.right;
        if (leftPanel.source === 'local' && (!leftPanel.currentPath || leftPanel.currentPath === '')) {
            showAppAlert(t('nc_cmp_open_left_local', 'Lütfen sol panelde geçerli bir yerel klasör açın.'), t('title_info', 'Bilgi'));
            return;
        }
        if (rightPanel.source === 'local' && (!rightPanel.currentPath || rightPanel.currentPath === '')) {
            showAppAlert(t('nc_cmp_open_right_local', 'Lütfen sağ panelde geçerli bir yerel klasör açın.'), t('title_info', 'Bilgi'));
            return;
        }
        if ((leftPanel.entries || []).length === 0 && (rightPanel.entries || []).length === 0) {
            showAppAlert(t('nc_cmp_nothing', 'Karşılaştırılacak dosya bulunamadı.'), t('title_info', 'Bilgi'));
            return;
        }
        req = {
            left_kind: leftPanel.source, left_path: leftPanel.currentPath,
            right_kind: rightPanel.source, right_path: rightPanel.currentPath
        };
    }
    let contentVerify = false;
    try { contentVerify = localStorage.getItem('diff_content_verify') === '1'; } catch (_) { /* ignore */ }
    req.content_verify = contentVerify;

    ncState.isComparing = true;
    updateDiffClearButton();
    diffCompareProgress.left = null;
    diffCompareProgress.right = null;
    diffCompareProgress.cancelRequested = false;

    const btnCompare = document.getElementById('btn-nc-compare');
    const btnF9 = document.getElementById('btn-nc-f9');
    const originalText = btnCompare ? btnCompare.textContent : '';
    if (btnCompare) {
        btnCompare.classList.add('nc-compare-running');
        btnCompare.title = t('diff_nc_cancel_hint', 'Karşılaştırmayı iptal et (F9 / Esc)');
        btnCompare.textContent = t('cmp_running', '⏳ Karşılaştırılıyor...');
    }
    if (btnF9) {
        btnF9.classList.add('nc-fkey-busy');
    }

    // The old flow also pushed Local↔Drive results into the Compare tab by
    // hand; that tab now follows the shared DiffSet (diffList.js) itself.
    try {
        const view = await runDiffCompare(req);
        const fetched = await refreshAllDiffMarks();
        const selected = selectDiffEntriesInPanels(fetched);
        showDiffCompareSummary(view, selected);
    } catch (err) {
        const msg = String((err && err.message) || err || '');
        // RunDiffCompare returns ctx.Err() as is on cancel: "context canceled".
        if (diffCompareProgress.cancelRequested || /(^|:\s*)context canceled$/.test(msg.trim())) {
            showAppAlert(t('diff_nc_cancelled', 'Karşılaştırma iptal edildi.'), `${t('nc_f9', 'Karşılaştır')} (F9)`);
        } else {
            showAppAlert(`${t('cmp_error', 'Karşılaştırma hatası')}: ${msg}`, t('title_error', 'Hata'));
        }
        refreshAllDiffMarks();
    } finally {
        ncState.isComparing = false;
        diffCompareProgress.cancelRequested = false;
        updateDiffClearButton();
        if (btnCompare) {
            btnCompare.classList.remove('nc-compare-running');
            btnCompare.title = t('nc_compare_btn', 'İki Paneli Karşılaştır ve Farkları Seç (F9)');
            btnCompare.textContent = originalText || `🔍 ${t('nc_f9', 'Karşılaştır')} (F9)`;
        }
        if (btnF9) {
            btnF9.classList.remove('nc-fkey-busy');
        }
    }
}

/**
 * Unified Function Key Dispatcher (F1 - F10)
 */
export function executeNCFunction(fKey) {
    const key = String(fKey || '').toUpperCase();
    switch (key) {
        case 'F1': {
            const helpModal = document.getElementById('nc-help-modal');
            if (helpModal) helpModal.style.display = 'flex';
            break;
        }
        case 'F2': {
            openRenameModal();
            break;
        }
        case 'F3':
            openViewModal();
            break;
        case 'F4':
            openEditModal();
            break;
        case 'F5':
            performCopy();
            break;
        case 'F6':
            performMove();
            break;
        case 'F7':
            openMkDirModal();
            break;
        case 'F8':
            performDelete();
            break;
        case 'F9':
            comparePanels();
            break;
        case 'F10':
            openThemeModal();
            break;
    }
}

/**
 * Progress Bar UI helpers
 */
let ncSyncStatusTimeout = null;
// Progress card of the running job: stop pending, and its start time.
const ncRun = { stopping: false, startedAt: 0 };

// Operation label of a progress card / queue job (diff list jobs add 'delete').
function ncOpLabel(opType, fkeyStyle = false) {
    if (opType === 'delete') return t('diff_op_delete', 'Silme');
    if (opType === 'move') return fkeyStyle ? t('nc_f6', 'Taşı') : t('nc_op_move', 'Taşı');
    return fkeyStyle ? t('nc_f5', 'Kopyala') : t('nc_op_copy', 'Kopyala');
}

function formatNCOperationTitle(meta) {
    if (!meta) return `📁 NCommander`;
    const opLabel = ncOpLabel(meta.opType, true);
    const srcName = getSourceDisplayName(meta.srcKind);
    const tgtName = getSourceDisplayName(meta.tgtKind);
    const workers = meta.workers || getWorkerCount();
    const qCount = Number(meta.queuedJobs) || 0;
    const queueSuffix = qCount > 0 ? ` [📋 ${t('nc_in_queue', 'Kuyrukta')}: +${qCount}]` : '';
    return `📁 NCommander: ${opLabel} (${srcName} ➔ ${tgtName}) [${workers} ${t('label_concurrent_workers', 'İş Parçacığı').replace(':', '')}]${queueSuffix}`;
}

export function showOperationProgress(opType, srcKind, tgtKind, workers, totalFiles, queuedJobs = 0) {
    ncState.isBusy = true;
    cancelAutoHide('nc');
    ncRun.stopping = false;
    ncRun.startedAt = Date.now();
    ncState.activeOpMeta = {
        opType: opType || 'copy',
        srcKind: srcKind || 'local',
        tgtKind: tgtKind || 'local',
        workers: workers || getWorkerCount(),
        queuedJobs: Number(queuedJobs) || 0
    };
    if (ncSyncStatusTimeout) {
        clearTimeout(ncSyncStatusTimeout);
        ncSyncStatusTimeout = null;
    }
    const card = document.getElementById('nc-operation-progress-card');
    const tEl = document.getElementById('nc-op-title');
    const fEl = document.getElementById('nc-op-current-filename');
    const pEl = document.getElementById('nc-op-percent');
    const bEl = document.getElementById('nc-op-progress-bar-fill');
    const sBadge = document.getElementById('nc-op-speed-badge');
    const btnPause = document.getElementById('btn-nc-pause-op');
    const btnResume = document.getElementById('btn-nc-resume-op');
    const btnStop = document.getElementById('btn-nc-stop-op');
    const btnClose = document.getElementById('btn-nc-close-op');

    const opLabel = ncOpLabel(opType, true);
    const qCount = Number(queuedJobs) || 0;
    const queueSuffix = qCount > 0 ? ` [📋 ${t('nc_in_queue', 'Kuyrukta')}: +${qCount}]` : '';

    const syncStatus = document.getElementById('sync-status');
    if (syncStatus) {
        syncStatus.textContent = tf('status_nc_running', 'Durum: NCommander {op} işlemi çalışıyor...', { op: opLabel }) + queueSuffix;
    }

    if (tEl) tEl.textContent = formatNCOperationTitle(ncState.activeOpMeta);
    if (fEl) setProgressFileText(fEl, t('nc_status_loading', 'Taranıyor ve hazırlanıyor...'));
    if (pEl) pEl.textContent = `0% (0 / ${totalFiles || 0})`;
    if (bEl) bEl.style.width = '0%';
    if (sBadge) {
        sBadge.style.display = 'inline-block';
        sBadge.textContent = qCount > 0 ? `⚡ 0 KB/s | 📋 Kuyrukta: +${qCount}` : '⚡ 0 KB/s';
    }
    if (btnPause) {
        btnPause.style.display = 'inline-flex';
        btnPause.disabled = false;
    }
    if (btnResume) btnResume.style.display = 'none';
    if (btnStop) {
        btnStop.style.display = 'inline-flex';
        btnStop.disabled = false;
    }
    if (btnClose) btnClose.style.display = 'none';
    if (card) card.style.display = 'block';
}

export function updateOperationProgress(p) {
    if (!p) return;
    cancelAutoHide('nc'); // a job is running: never close its card
    const tEl = document.getElementById('nc-op-title');
    const fEl = document.getElementById('nc-op-current-filename');
    const pEl = document.getElementById('nc-op-percent');
    const bEl = document.getElementById('nc-op-progress-bar-fill');
    const sBadge = document.getElementById('nc-op-speed-badge');

    const percent = Math.min(100, Math.max(0, p.percent || 0)).toFixed(0);
    const bytesFormatted = formatBytesProgress(p.bytes_transferred, p.total_bytes);
    const qCount = Number(p.queued_jobs) || 0;

    if (!ncState.activeOpMeta) {
        ncState.activeOpMeta = {
            opType: p.op_type || 'copy',
            srcKind: p.src_kind || ncState.panels.left.source,
            tgtKind: p.tgt_kind || ncState.panels.right.source,
            workers: getWorkerCount(),
            queuedJobs: qCount
        };
    } else {
        if (p.op_type) ncState.activeOpMeta.opType = p.op_type;
        if (p.src_kind) ncState.activeOpMeta.srcKind = p.src_kind;
        if (p.tgt_kind) ncState.activeOpMeta.tgtKind = p.tgt_kind;
        ncState.activeOpMeta.queuedJobs = qCount;
    }

    if (tEl) {
        tEl.textContent = formatNCOperationTitle(ncState.activeOpMeta);
    }

    const queueSuffix = qCount > 0 ? ` [📋 ${t('nc_in_queue', 'Kuyrukta')}: +${qCount}]` : '';
    const syncStatus = document.getElementById('sync-status');
    if (syncStatus) {
        syncStatus.textContent = tf('status_nc_transferring', 'Durum: NCommander Aktarılıyor... %{percent} ({cur}/{total})', { percent, cur: p.current_index || 0, total: p.total_files || 0 }) + queueSuffix;
    }

    if (pEl) pEl.textContent = `${percent}% (${p.current_index || 0} / ${p.total_files || 0})${bytesFormatted}`;
    if (bEl) bEl.style.width = `${percent}%`;
    if (!ncRun.startedAt) ncRun.startedAt = Date.now();
    const fileLine = progressFileLine(p, { stopping: ncRun.stopping, elapsedMs: Date.now() - ncRun.startedAt }, tf);
    if (fileLine && fEl) {
        setProgressFileText(fEl, fileLine);
    }
    if (sBadge && p.speed_str) {
        sBadge.style.display = 'inline-block';
        // WP3: auto concurrency shows the live limit, e.g. "Otomatik: 5/12" (textContent only).
        const concText = formatConcurrencyStatus(p);
        const concSuffix = concText ? ` | ⚙️ ${concText}` : '';
        sBadge.textContent = (qCount > 0 ? `⚡ ${p.speed_str} | 📋 Kuyrukta: +${qCount}` : `⚡ ${p.speed_str}`) + concSuffix;
    }
    renderActiveJobCard(p);
    updateQueueBadges(qCount);
}

export function onTransferFinished(finishData) {
    ncState.isBusy = false;
    ncRun.stopping = false;
    ncRun.startedAt = 0;
    if (ncState.activeOpMeta) {
        ncState.activeOpMeta.queuedJobs = 0;
        const tEl = document.getElementById('nc-op-title');
        if (tEl) tEl.textContent = formatNCOperationTitle(ncState.activeOpMeta);
    }
    const fEl = document.getElementById('nc-op-current-filename');
    const pEl = document.getElementById('nc-op-percent');
    const bEl = document.getElementById('nc-op-progress-bar-fill');
    const btnPause = document.getElementById('btn-nc-pause-op');
    const btnResume = document.getElementById('btn-nc-resume-op');
    const btnStop = document.getElementById('btn-nc-stop-op');
    const btnClose = document.getElementById('btn-nc-close-op');

    if (btnPause) {
        btnPause.style.display = 'inline-flex';
        btnPause.disabled = true;
    }
    if (btnResume) btnResume.style.display = 'none';
    if (btnStop) {
        btnStop.style.display = 'inline-flex';
        btnStop.disabled = true;
    }
    if (btnClose) btnClose.style.display = 'inline-flex';

    const view = describeTransferFinish(finishData);
    const stopped = view.stopped || view.halted;
    const bytesFormatted = formatBytesProgress(finishData?.processed_bytes, finishData?.total_bytes);

    const syncStatus = document.getElementById('sync-status');
    if (syncStatus) {
        const hasOtherRunningOp = !!(state.isDownloadRunning || state.isUploadRunning || state.isGmailRunning);
        if (!hasOtherRunningOp) {
            syncStatus.textContent = stopped ? t('status_nc_stopped', 'Durum: NCommander işlemi durduruldu') : t('status_nc_done', 'Durum: NCommander aktarımı tamamlandı');
        }
        if (ncSyncStatusTimeout) {
            clearTimeout(ncSyncStatusTimeout);
            ncSyncStatusTimeout = null;
        }
        ncSyncStatusTimeout = setTimeout(() => {
            if (!ncState.isBusy) {
                const cur = document.getElementById('sync-status');
                const hasOtherOp = !!(state.isDownloadRunning || state.isUploadRunning || state.isGmailRunning);
                if (!hasOtherOp && cur && (cur.textContent === t('status_nc_stopped', 'Durum: NCommander işlemi durduruldu') || cur.textContent === t('status_nc_done', 'Durum: NCommander aktarımı tamamlandı'))) {
                    cur.textContent = t('status_idle', 'Durum: Beklemede');
                }
            }
            ncSyncStatusTimeout = null;
        }, 5000);
    }

    if (bEl) bEl.style.width = `${view.percent}%`;
    if (pEl) pEl.textContent = `${view.percentText}${bytesFormatted}`;
    if (fEl) setNcStatusText(fEl, view.fileText, view.halted);

    // A cleanly finished job's card closes by itself (see progressAutoHide.js);
    // a halted job or one with errors keeps it until ✕.
    if (isCleanFinish('nc', { view })) {
        scheduleAutoHide('nc', { container: document.getElementById('nc-operation-progress-card'), closeBtn: btnClose });
    }

    // Refresh both panels
    ['left', 'right'].forEach(pId => {
        loadPanel(pId, ncState.panels[pId].currentPath, true);
    });

    renderActiveJobCard(null);
    refreshQueueDrawer();

    // A halted job already got its explanation (nc:job_halted): that stays the
    // single, last message instead of a generic "completed with errors".
    if (view.showErrorsAlert) {
        showAppAlert(`${t('nc_op_completed_with_errors', 'İşlem tamamlandı ancak bazı hatalar oluştu')}:\n\n${finishData.errors.slice(0, 5).join('\n')}`, t('nc_transfer_warning_title', 'Aktarım Uyarısı'));
    }
}

/**
 * WP1: how the progress card presents a finished job. A halted job arrives
 * with stopped=false and halt_code set: keep the real progress ratio, show the
 * halt reason and suppress the generic errors alert. Pure (uses only t and
 * haltMessageFor) so the regression suite can run it.
 */
/**
 * Status-bar text for a finished/halted transfer. A halt/pause message is long
 * (usage, limit, resume time, hint): keep it whole in the tooltip and let CSS
 * clamp the visible part to two lines (.nc-op-halt-text) instead of a one-line
 * mid-word cut. setProgressFileText removes the class again for normal text.
 */
export function setNcStatusText(el, text, halt) {
    if (!el) return;
    el.textContent = text;
    if (el.dataset) {
        delete el.dataset.rawText;
        delete el.dataset.rawPrefix;
        delete el.dataset.rawSuffix;
    }
    el.title = halt ? text : '';
    if (el.classList) el.classList.toggle('nc-op-halt-text', !!halt);
}

export function describeTransferFinish(finishData) {
    const d = finishData || {};
    const stopped = !!d.stopped;
    const halted = !stopped && !!d.halt_code;
    const total = d.total || 0;
    const processed = (stopped || halted) ? (d.processed || 0) : (d.processed || total);
    const percent = (stopped || halted) ? Math.round((processed / (total || 1)) * 100) : 100;
    let label;
    let fileText;
    // Skipped items (diff list, moves onto themselves): a warning the card must keep showing.
    let warning = false;
    if (halted) {
        // WP4: a paused job (daily limit / Drive full) is resumable: "İş
        // duraklatıldı" with the pause reason, not "kalıcı hata".
        const paused = !!d.halt_paused;
        label = paused
            ? t('nc_pause_title', 'İş duraklatıldı')
            : t('nc_halt_title', 'İşlem kalıcı bir hata nedeniyle durduruldu');
        fileText = `${paused ? '⏸' : '⛔'} ${haltMessageFor({
            code: d.halt_code,
            reason: d.halt_reason,
            paused,
            resume_after: d.halt_resume_after,
            daily_used: d.halt_daily_used,
            daily_limit: d.halt_daily_limit
        }).split('\n').join(' ')}`;
    } else if (stopped) {
        label = t('msg_sync_stopped', 'Durduruldu');
        fileText = t('msg_sync_stopped', 'İşlem kullanıcı tarafından durduruldu.');
    } else if ((Number(d.skipped) || 0) > 0) {
        // Diff-list job: items that changed since the compare were left
        // untouched (SKIPPED); they are listed under "Hatalı Aktarımlar".
        warning = true;
        label = '100%';
        fileText = `⚠️ ${t('nc_op_completed_skipped', 'İşlem tamamlandı; {n} öğe atlandı (Kuyruk → Hatalı Aktarımlar).')
            .split('{n}').join(String(Number(d.skipped)))}`;
    } else {
        label = '100%';
        fileText = `✅ ${t('nc_op_completed_success', 'İşlem başarıyla tamamlandı.')}`;
    }
    const errors = Array.isArray(d.errors) ? d.errors : [];
    return {
        stopped,
        halted,
        processed,
        total,
        percent,
        percentText: `${label} (${processed} / ${total})`,
        fileText,
        showErrorsAlert: !halted && errors.length > 0,
        warning
    };
}

export function hideOperationProgress() {
    ncState.isBusy = false;
    const card = document.getElementById('nc-operation-progress-card');
    if (card) card.style.display = 'none';
}

// =========================================================================
// NCOMMANDER COLLAPSIBLE QUEUE DRAWER & CRASH RECOVERY (Phase 2)
// =========================================================================

export function isQueueDrawerOpen() {
    const drawer = document.getElementById('nc-queue-drawer');
    return drawer ? drawer.classList.contains('open') : false;
}

export function openQueueDrawer() {
    const drawer = document.getElementById('nc-queue-drawer');
    if (drawer) {
        drawer.classList.add('open');
        refreshQueueDrawer();
    }
}

export function closeQueueDrawer() {
    const drawer = document.getElementById('nc-queue-drawer');
    if (drawer) {
        drawer.classList.remove('open');
    }
}

export function toggleQueueDrawer() {
    if (isQueueDrawerOpen()) {
        closeQueueDrawer();
    } else {
        openQueueDrawer();
    }
}

export function updateQueueBadges(count = 0) {
    const qCount = Math.max(0, Number(count) || 0);
    const counterBadge = document.getElementById('nc-queue-counter');
    const counterVal = document.getElementById('nc-queue-counter-val');
    const toolbarBadge = document.getElementById('nc-queue-badge');
    const toolbarVal = document.getElementById('nc-queue-badge-val');

    if (counterVal) counterVal.textContent = qCount;
    if (toolbarVal) toolbarVal.textContent = qCount;

    if (counterBadge) {
        if (qCount > 0) {
            counterBadge.classList.add('nc-queue-has-items');
        } else {
            counterBadge.classList.remove('nc-queue-has-items');
        }
    }
    if (toolbarBadge) {
        if (qCount > 0) {
            toolbarBadge.classList.add('nc-queue-has-items');
        } else {
            toolbarBadge.classList.remove('nc-queue-has-items');
        }
    }

    const pendingCount = document.getElementById('nc-queue-pending-count');
    if (pendingCount) pendingCount.textContent = qCount;
}

export async function refreshQueueDrawer() {
    try {
        let pendingJobs = [];
        try {
            pendingJobs = (await callApp('NCGetPendingJobs')) || [];
        } catch (e) {
            pendingJobs = [];
        }

        updateQueueBadges(pendingJobs.length);
        renderPendingQueue(pendingJobs);

        try {
            const status = await callApp('NCGetTransferStatus');
            renderActiveJobCard(status);
        } catch (_) {
            if (ncState.activeOpMeta) {
                renderActiveJobCard(ncState.activeOpMeta);
            } else {
                renderActiveJobCard(null);
            }
        }

        const failedView = document.getElementById('nc-queue-view-failed');
        if (failedView && failedView.style.display !== 'none') {
            await refreshFailedItems();
        }
    } catch (err) {
        console.error('[QueueDrawer] refreshQueueDrawer failed:', err);
    }
}

export function renderActiveJobCard(status) {
    const activeCard = document.getElementById('nc-queue-active-card');
    if (!activeCard) return;

    // The NCGetTransferStatus summary carries is_running: it is authoritative.
    // A paused (PAUSED_QUOTA) or halted job leaves total > processed behind
    // with is_running=false; the progress heuristic below would then show an
    // empty "AKTİF İŞLEM" card although nothing runs. The heuristic is only
    // for progress events / op metadata, which have no is_running field.
    const isRunning = Boolean(
        status && (typeof status.is_running === 'boolean'
            ? status.is_running
            : ((status.total && !status.stopped && (status.processed < status.total || status.processed_bytes < status.total_bytes)) ||
                (status.opType && !status.isFinished)))
    );

    if (!isRunning) {
        activeCard.style.display = 'none';
        return;
    }

    activeCard.style.display = 'flex';
    const opBadge = document.getElementById('nc-queue-active-op-badge');
    const routeEl = document.getElementById('nc-queue-active-route');
    const speedEl = document.getElementById('nc-queue-active-speed');
    const fillEl = document.getElementById('nc-queue-active-progress-fill');
    const fileEl = document.getElementById('nc-queue-active-file');
    const percentEl = document.getElementById('nc-queue-active-percent');

    const opType = status.op_type || status.opType || 'copy';
    // (inlined, not ncOpLabel: the regression suite runs this body alone)
    const opLabel = opType === 'delete' ? t('diff_op_delete', 'Silme')
        : (opType === 'move' ? t('nc_op_move', 'Taşı') : t('nc_op_copy', 'Kopyala'));

    if (opBadge) {
        opBadge.textContent = opLabel;
        opBadge.className = `nc-queue-op-badge ${opType}`;
    }

    if (routeEl) {
        const src = getSourceLabel(status.src_kind || status.srcKind || ncState.panels.left.source);
        if (opType === 'delete') {
            routeEl.textContent = src;
        } else {
            const tgt = getSourceLabel(status.tgt_kind || status.tgtKind || ncState.panels.right.source);
            routeEl.textContent = `${src} ➔ ${tgt}`;
        }
    }

    if (speedEl) {
        speedEl.textContent = status.speed_str || status.speedStr || '⚡ 0 KB/s';
    }

    let pct = 0;
    if (typeof status.percent === 'number') {
        pct = Math.round(status.percent);
    } else if (status.total > 0 && status.processed >= 0) {
        pct = Math.round((status.processed / status.total) * 100);
    } else if (status.total_bytes > 0 && status.processed_bytes >= 0) {
        pct = Math.round((status.processed_bytes / status.total_bytes) * 100);
    }
    pct = Math.min(100, Math.max(0, pct));

    if (fillEl) fillEl.style.width = `${pct}%`;
    if (percentEl) percentEl.textContent = `${pct}%`;

    if (fileEl) {
        const curFile = status.current_file || status.currentFile || '-';
        fileEl.textContent = curFile;
        fileEl.title = curFile;
    }

    // Live in-memory stream preview UI wiring for RUNNING job
    ensureActiveCardLiveStreamUI(activeCard);
}

// In-memory buffer of running transfer items (capped at 50, zero disk/remote scan)
const activeStreamBuffer = [];
let activeStreamTotalFiles = 0;

function ensureActiveCardLiveStreamUI(activeCard) {
    if (!activeCard) return;
    let streamToggle = document.getElementById('nc-queue-active-stream-toggle');
    if (!streamToggle) {
        const metaContainer = activeCard.querySelector('.nc-active-card-meta');
        if (metaContainer) {
            streamToggle = document.createElement('button');
            streamToggle.type = 'button';
            streamToggle.id = 'nc-queue-active-stream-toggle';
            streamToggle.className = 'btn btn-secondary btn-compact nc-queue-btn-preview';
            streamToggle.title = t('nc_stream_toggle_title', 'Aktif aktarım akışına göz at');
            streamToggle.textContent = t('nc_peek', '🔍 Göz At');
            streamToggle.style.marginRight = '6px';
            metaContainer.insertBefore(streamToggle, metaContainer.firstChild);

            streamToggle.addEventListener('click', (e) => {
                e.stopPropagation();
                const panel = document.getElementById('nc-queue-active-live-stream');
                if (!panel) return;
                if (panel.style.display !== 'none') {
                    panel.style.display = 'none';
                    streamToggle.classList.remove('active');
                } else {
                    panel.style.display = 'block';
                    streamToggle.classList.add('active');
                    updateActiveLiveStreamView();
                }
            });
        }
    }

    let streamPanel = document.getElementById('nc-queue-active-live-stream');
    if (!streamPanel) {
        streamPanel = document.createElement('div');
        streamPanel.id = 'nc-queue-active-live-stream';
        streamPanel.className = 'nc-queue-preview-panel';
        streamPanel.style.display = 'none';
        activeCard.appendChild(streamPanel);
    }
}

export function updateActiveLiveStreamView() {
    const streamPanel = document.getElementById('nc-queue-active-live-stream');
    if (!streamPanel || streamPanel.style.display === 'none') return;

    if (activeStreamBuffer.length === 0) {
        streamPanel.innerHTML = `<div class="nc-preview-empty">${escapeHtml(t('nc_stream_waiting', 'Aktarım akışı bekleniyor...'))}</div>`;
        return;
    }

    let itemsHtml = activeStreamBuffer.map(item => `
        <div class="nc-preview-item">
            <span class="nc-preview-icon">${item.is_dir ? '📁' : '📄'}</span>
            <span class="nc-preview-name" title="${escapeHtml(item.path)}">${escapeHtml(item.name)}</span>
        </div>
    `).join('');

    if (activeStreamTotalFiles > 50) {
        const remaining = Math.max(0, activeStreamTotalFiles - activeStreamBuffer.length);
        if (remaining > 0) {
            itemsHtml += `
                <div class="nc-preview-more">
                    ${escapeHtml(tf('nc_preview_more_files', '... ve {count} dosya daha (aktarımda taranacak)', { count: remaining }))}
                </div>
            `;
        }
    }

    streamPanel.innerHTML = `<div class="nc-preview-list">${itemsHtml}</div>`;
}

export function parseQueueJobItems(itemsJson) {
    if (!itemsJson) return [];
    let raw = [];
    if (typeof itemsJson === 'string') {
        const trimmed = itemsJson.trim();
        if (!trimmed) return [];
        try {
            raw = JSON.parse(trimmed);
        } catch (_) {
            return [];
        }
    } else if (Array.isArray(itemsJson)) {
        raw = itemsJson;
    }
    if (!Array.isArray(raw)) return [];

    return raw.map(item => {
        if (typeof item === 'string') {
            const str = item.trim();
            if (str.startsWith('{') && str.endsWith('}')) {
                try {
                    const parsedObj = JSON.parse(str);
                    if (parsedObj && typeof parsedObj === 'object') {
                        const p = parsedObj.path || parsedObj.full_path || str;
                        let n = parsedObj.name;
                        if (!n) {
                            const parts = String(p).replace(/\\/g, '/').split('/').filter(Boolean);
                            n = parts.length > 0 ? parts[parts.length - 1] : String(p);
                        }
                        return {
                            path: String(p),
                            name: String(n),
                            is_dir: typeof parsedObj.is_dir === 'boolean' ? parsedObj.is_dir : undefined
                        };
                    }
                } catch (_) {}
            }
            const normalized = str.replace(/\\/g, '/');
            const parts = normalized.split('/').filter(Boolean);
            const name = parts.length > 0 ? parts[parts.length - 1] : str;
            return {
                path: str,
                name: name,
                is_dir: undefined
            };
        } else if (item && typeof item === 'object') {
            const p = item.path || item.full_path || '';
            let n = item.name;
            if (!n) {
                const parts = String(p).replace(/\\/g, '/').split('/').filter(Boolean);
                n = parts.length > 0 ? parts[parts.length - 1] : String(p);
            }
            return {
                path: String(p),
                name: String(n),
                is_dir: typeof item.is_dir === 'boolean' ? item.is_dir : undefined
            };
        }
        const s = String(item ?? '');
        return { path: s, name: s, is_dir: undefined };
    });
}

export function formatQueueItemSummary(parsedItems, translate) {
    const _t = (k, def) => {
        if (typeof translate === 'function') return translate(k, def);
        try {
            if (typeof t === 'function') return t(k, def);
        } catch (_) {}
        return def;
    };

    if (typeof parsedItems === 'string') {
        parsedItems = parseQueueJobItems(parsedItems);
    }

    if (!parsedItems || !Array.isArray(parsedItems) || parsedItems.length === 0) {
        return {
            text: '📦 0 ' + _t('nc_footer_items_unit', 'öğe'),
            tooltip: '',
            hasFolder: false,
            canPreview: false,
            folderCount: 0,
            fileCount: 0,
            unknownCount: 0,
            toString() { return this.text; }
        };
    }

    if (parsedItems.length === 1) {
        const item = parsedItems[0];
        const name = item.name || item.path || '';
        if (item.is_dir === true) {
            return {
                text: `📁 ${_t('nc_type_folder', 'Klasör')}: ${name}`,
                tooltip: `📁 ${item.path || name}`,
                hasFolder: true,
                canPreview: true,
                folderCount: 1,
                fileCount: 0,
                unknownCount: 0,
                toString() { return this.text; }
            };
        } else if (item.is_dir === false) {
            return {
                text: `📄 ${_t('nc_op_file', 'Dosya').replace(':', '')}: ${name}`,
                tooltip: `📄 ${item.path || name}`,
                hasFolder: false,
                canPreview: false,
                folderCount: 0,
                fileCount: 1,
                unknownCount: 0,
                toString() { return this.text; }
            };
        } else {
            return {
                text: `📦 ${_t('nc_op_item', 'Öğe')}: ${name}`,
                tooltip: `📦 ${item.path || name}`,
                hasFolder: true,
                canPreview: true,
                folderCount: 0,
                fileCount: 0,
                unknownCount: 1,
                toString() { return this.text; }
            };
        }
    }

    const folderCount = parsedItems.filter(i => i && i.is_dir === true).length;
    const fileCount = parsedItems.filter(i => i && i.is_dir === false).length;
    const unknownCount = parsedItems.filter(i => i && i.is_dir === undefined).length;

    let text = '';
    if (unknownCount === 0) {
        if (folderCount > 0 && fileCount > 0) {
            text = `📁 ${folderCount} ${_t('nc_folders', 'klasör')}, 📄 ${fileCount} ${_t('nc_files', 'dosya')}`;
        } else if (folderCount > 0) {
            text = `📁 ${folderCount} ${_t('nc_folders', 'klasör')}`;
        } else {
            text = `📄 ${fileCount} ${_t('nc_files', 'dosya')}`;
        }
    } else {
        text = `📦 ${parsedItems.length} ${_t('nc_footer_items_unit', 'öğe')}`;
    }

    const tooltip = parsedItems.map(i => `${i.is_dir === true ? '📁' : (i.is_dir === false ? '📄' : '📦')} ${i.path || i.name}`).join('\n');

    return {
        text,
        tooltip,
        hasFolder: folderCount > 0 || unknownCount > 0,
        canPreview: folderCount > 0 || unknownCount > 0 || parsedItems.length > 1,
        folderCount,
        fileCount,
        unknownCount,
        toString() { return this.text; }
    };
}

const previewCache = new Map(); // jobId -> previewData

export function clearPreviewCache(jobId) {
    if (jobId) {
        previewCache.delete(jobId);
    } else {
        previewCache.clear();
    }
}

export async function toggleJobPreview(jobId, cardElement) {
    const panel = cardElement.querySelector(`#nc-preview-${jobId}`) || cardElement.querySelector('.nc-queue-preview-panel');
    const btn = cardElement.querySelector('.nc-queue-btn-preview');
    if (!panel) return;

    if (panel.style.display !== 'none') {
        panel.style.display = 'none';
        if (btn) btn.classList.remove('active');
        return;
    }

    panel.style.display = 'block';
    if (btn) btn.classList.add('active');

    // Return cached preview if available
    if (previewCache.has(jobId)) {
        renderPreviewContent(panel, previewCache.get(jobId));
        return;
    }

    panel.innerHTML = `<div class="nc-preview-loading"><span class="nc-preview-spinner">⏳</span> ${t('nc_preview_loading', 'Klasör içeriği taranıyor...')}</div>`;

    try {
        const timeoutPromise = new Promise((_, reject) => {
            setTimeout(() => reject(new Error('TIMEOUT')), 3000);
        });

        const data = await Promise.race([
            callApp('NCGetJobPreview', jobId),
            timeoutPromise
        ]);

        previewCache.set(jobId, data);
        renderPreviewContent(panel, data);
    } catch (err) {
        const isTimeout = err && (err.message === 'TIMEOUT' || String(err).includes('TIMEOUT'));
        const errorMsg = isTimeout
            ? t('nc_preview_timeout', 'İçerik taraması 3 saniyelik zaman aşımına uğradı.')
            : (err?.message || String(err || t('err_unknown', 'Bilinmeyen hata')));
        panel.innerHTML = `
            <div class="nc-preview-error">
                <span>⚠️ ${escapeHtml(errorMsg)}</span>
                <button type="button" class="btn btn-secondary btn-compact nc-preview-retry-btn">Yeniden Dene</button>
            </div>
        `;
        const retryBtn = panel.querySelector('.nc-preview-retry-btn');
        if (retryBtn) {
            retryBtn.addEventListener('click', (e) => {
                e.stopPropagation();
                previewCache.delete(jobId);
                panel.style.display = 'none';
                toggleJobPreview(jobId, cardElement);
            });
        }
    }
}

export function renderPreviewContent(panel, data) {
    if (!panel) return;
    if (!data || !data.items || data.items.length === 0) {
        panel.innerHTML = `<div class="nc-preview-empty">${escapeHtml(t('nc_preview_empty', 'Klasör boş veya taranabilir öğe bulunamadı.'))}</div>`;
        return;
    }

    const items = data.items.slice(0, 50);
    let itemsHtml = items.map(item => `
        <div class="nc-preview-item">
            <span class="nc-preview-icon">${item.is_dir ? '📁' : '📄'}</span>
            <span class="nc-preview-name" title="${escapeHtml(item.path || item.name)}">${escapeHtml(item.name || item.path)}</span>
            <span class="nc-preview-size">${escapeHtml(item.size_display || (item.is_dir ? '<DIR>' : (typeof formatFileSize === 'function' ? formatFileSize(item.size) : formatBytes(item.size))))}</span>
        </div>
    `).join('');

    const truncated = Boolean(data.has_more || (data.total_count && data.total_count > 50) || (data.truncated_count && data.truncated_count > 0));
    const remainingCount = data.truncated_count || (data.total_count > 50 ? data.total_count - 50 : 0);

    if (truncated && remainingCount > 0) {
        itemsHtml += `
            <div class="nc-preview-more">
                ${escapeHtml(tf('nc_preview_more_files', '... ve {count} dosya daha (aktarımda taranacak)', { count: remainingCount }))}
            </div>
        `;
    } else if (truncated) {
        itemsHtml += `
            <div class="nc-preview-more">
                ${escapeHtml(t('nc_preview_more_items', '... ve daha fazla öğe (aktarımda taranacak)'))}
            </div>
        `;
    }

    panel.innerHTML = `<div class="nc-preview-list">${itemsHtml}</div>`;
}

export function formatConflictPolicy(policy) {
    switch (policy) {
        case 'smart_skip': return '🧠 Akıllı Atla';
        case 'newer_only': return '📅 Yalnızca Yeni';
        case 'always_overwrite':
        case 'overwrite': return '🔄 Üzerine Yaz';
        case 'keep_both':
        case 'rename': return '📑 İkisini Sakla';
        case 'md5_verify': return '🔒 MD5 Doğrula';
        case 'resume': return '⏯️ Devam Et';
        case 'skip': return '⏭️ Atla';
        case 'cancel': return '❌ İptal';
        default: return policy || 'Akıllı Atla';
    }
}

export function renderPendingQueue(jobs = []) {
    const listEl = document.getElementById('nc-queue-pending-list');
    const emptyMsg = document.getElementById('nc-queue-empty-msg');
    if (!listEl) return;

    listEl.innerHTML = '';

    if (!jobs || jobs.length === 0) {
        if (emptyMsg) emptyMsg.style.display = 'block';
        return;
    }

    if (emptyMsg) emptyMsg.style.display = 'none';

    jobs.forEach((job, index) => {
        const parsedItems = parseQueueJobItems(job.items_json);
        const summary = formatQueueItemSummary(parsedItems);

        const card = document.createElement('div');
        // WP4: a PAUSED_QUOTA job is not part of the queue order (not
        // draggable); it shows why it waits and can be resumed.
        const isPaused = job.status === 'PAUSED_QUOTA';
        card.className = 'nc-queue-item-card';
        if (isPaused) card.classList.add('nc-queue-item-paused');
        card.draggable = !isPaused;
        card.dataset.jobId = job.id;
        card.dataset.index = String(index);

        const opType = job.op_type || 'copy';
        const opLabel = ncOpLabel(opType);
        const srcLabel = getSourceLabel(job.src_kind);
        const tgtLabel = getSourceLabel(job.tgt_kind);
        const conflictLabel = localizeConflictPolicy(job.conflict_policy);

        let timeStr = '';
        if (job.created_at) {
            try {
                const d = new Date(job.created_at);
                timeStr = d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
            } catch (_) {}
        }

        card.innerHTML = `
            <div class="nc-queue-item-main">
                ${isPaused ? '<span class="nc-drag-handle nc-paused-icon">⏸</span>' : `<span class="nc-drag-handle" title="${escapeHtml(t('nc_drag_to_sort', 'Sıralamak için sürükleyin'))}">≡</span>`}
                <div class="nc-queue-item-info">
                    <div class="nc-queue-item-route">
                        <span class="nc-queue-op-pill ${opType}">${opLabel}</span>
                        <span class="nc-queue-source">${srcLabel}</span>
                        ${opType === 'delete' ? '' : `<span class="nc-queue-arrow">➔</span>
                        <span class="nc-queue-target">${tgtLabel} (${escapeHtml(job.target_dir || '/')})</span>`}
                    </div>
                    <div class="nc-queue-item-meta">
                        <span class="nc-queue-item-count" title="${escapeHtml(summary.tooltip || summary.text)}">${escapeHtml(summary.text)}</span>
                        ${summary.canPreview ? `
                            <button type="button" class="btn btn-secondary btn-compact nc-queue-btn-preview" data-job-id="${job.id}" title="${escapeHtml(t('nc_peek_title', 'İçeriğe göz at (İlk 50 öğe)'))}">${escapeHtml(t('nc_peek', '🔍 Göz At'))}</button>
                        ` : ''}
                        <span class="nc-queue-conflict-badge">${conflictLabel}</span>
                        ${timeStr ? `<span class="nc-queue-item-time">🕒 ${timeStr}</span>` : ''}
                    </div>
                    ${isPaused ? '<div class="nc-queue-paused-status"></div>' : ''}
                </div>
                ${isPaused ? '<button type="button" class="btn btn-primary btn-compact nc-resume-job-btn"></button>' : ''}
                <button type="button" class="btn-cancel-single nc-cancel-job-btn" data-job-id="${job.id}" title="Bu işlemi iptal et">✕</button>
            </div>
            <div class="nc-queue-preview-panel" id="nc-preview-${job.id}" style="display: none;"></div>
        `;

        const previewBtn = card.querySelector('.nc-queue-btn-preview');
        if (previewBtn) {
            previewBtn.addEventListener('click', async (e) => {
                e.stopPropagation();
                await toggleJobPreview(job.id, card);
            });
        }

        const cancelBtn = card.querySelector('.nc-cancel-job-btn');
        if (cancelBtn) {
            cancelBtn.addEventListener('click', async (e) => {
                e.stopPropagation();
                await cancelQueueJob(job.id);
            });
        }

        if (isPaused) {
            const statusEl = card.querySelector('.nc-queue-paused-status');
            if (statusEl) statusEl.textContent = formatPausedJobStatus(job);
            const resumeBtn = card.querySelector('.nc-resume-job-btn');
            if (resumeBtn) {
                resumeBtn.textContent = t('nc_queue_resume_now', '▶ Devam et');
                resumeBtn.addEventListener('click', async (e) => {
                    e.stopPropagation();
                    resumeBtn.disabled = true;
                    await resumeQueueJob(job.id);
                });
            }
        } else {
            setupCardDragAndDrop(card, listEl);
        }
        listEl.appendChild(card);
    });
}

let activeDraggedCard = null;

function setupCardDragAndDrop(card, container) {
    card.addEventListener('dragstart', (e) => {
        activeDraggedCard = card;
        card.classList.add('is-dragging');
        e.dataTransfer.effectAllowed = 'move';
        e.dataTransfer.setData('text/plain', card.dataset.jobId || '');
    });

    card.addEventListener('dragover', (e) => {
        e.preventDefault();
        e.dataTransfer.dropEffect = 'move';

        if (!activeDraggedCard || activeDraggedCard === card) return;

        const rect = card.getBoundingClientRect();
        const midY = rect.top + rect.height / 2;
        if (e.clientY < midY) {
            container.insertBefore(activeDraggedCard, card);
        } else {
            container.insertBefore(activeDraggedCard, card.nextSibling);
        }
    });

    card.addEventListener('drop', async (e) => {
        e.preventDefault();
        if (!activeDraggedCard) return;

        const jobId = activeDraggedCard.dataset.jobId;
        const cards = [...container.querySelectorAll('.nc-queue-item-card')];
        const newIndex = cards.indexOf(activeDraggedCard);

        activeDraggedCard.classList.remove('is-dragging');
        activeDraggedCard = null;

        if (jobId && newIndex >= 0) {
            await reorderQueue(jobId, newIndex);
        }
    });

    card.addEventListener('dragend', () => {
        card.classList.remove('is-dragging');
        activeDraggedCard = null;
    });
}

export async function reorderQueue(jobId, newIndex) {
    try {
        await callApp('NCReorderQueue', jobId, newIndex);
    } catch (err) {
        console.error('[QueueDrawer] NCReorderQueue failed, refreshing queue:', err);
        await refreshQueueDrawer();
    }
}

export async function cancelQueueJob(jobId) {
    try {
        clearPreviewCache(jobId);
        const card = document.querySelector(`.nc-queue-item-card[data-job-id="${jobId}"]`);
        if (card) card.remove();

        const remainingCards = document.querySelectorAll('.nc-queue-item-card');
        updateQueueBadges(remainingCards.length);
        if (remainingCards.length === 0) {
            const emptyMsg = document.getElementById('nc-queue-empty-msg');
            if (emptyMsg) emptyMsg.style.display = 'block';
        }

        await callApp('NCCancelQueueJob', jobId);
        await refreshQueueDrawer();
    } catch (err) {
        console.error('[QueueDrawer] NCCancelQueueJob error:', err);
        await refreshQueueDrawer();
    }
}

export async function cancelActiveJob() {
    try {
        await callApp('NCCancelActiveJob');
        const activeCard = document.getElementById('nc-queue-active-card');
        if (activeCard) activeCard.style.display = 'none';
        await refreshQueueDrawer();
    } catch (err) {
        console.error('[QueueDrawer] NCCancelActiveJob error:', err);
    }
}

export async function cancelAllQueueJobs() {
    try {
        await callApp('NCCancelAllJobs');
        const activeCard = document.getElementById('nc-queue-active-card');
        if (activeCard) activeCard.style.display = 'none';
        const listEl = document.getElementById('nc-queue-pending-list');
        if (listEl) listEl.innerHTML = '';
        const emptyMsg = document.getElementById('nc-queue-empty-msg');
        if (emptyMsg) emptyMsg.style.display = 'block';
        updateQueueBadges(0);
        await refreshQueueDrawer();
    } catch (err) {
        console.error('[QueueDrawer] NCCancelAllJobs error:', err);
    }
}

// Rows of the last refreshFailedItems listing (for the retry confirm).
let lastFailedItems = [];

export async function refreshFailedItems(activeJobId) {
    const listEl = document.getElementById('nc-queue-failed-list');
    const emptyMsg = document.getElementById('nc-queue-failed-empty-msg');
    const actionsEl = document.getElementById('nc-queue-failed-actions');
    if (!listEl) return;

    listEl.innerHTML = '';
    const targetJobId = activeJobId || ncState.activeJobId || '';
    let items = [];
    try {
        items = (await callApp('NCGetFailedItems', targetJobId)) || [];
    } catch (err) {
        items = [];
    }

    lastFailedItems = Array.isArray(items) ? items : [];
    if (!items || items.length === 0) {
        if (emptyMsg) emptyMsg.style.display = 'block';
        if (actionsEl) actionsEl.style.display = 'none';
        return;
    }

    if (emptyMsg) emptyMsg.style.display = 'none';
    // The job-wide retry re-runs FAILED items only; a list of SKIPPED items
    // only (diff items changed since the compare) offers no retry.
    if (actionsEl) actionsEl.style.display = failedListRetryState(items).showRetry ? 'flex' : 'none';

    items.forEach(item => {
        const card = document.createElement('div');
        card.className = 'nc-queue-failed-card';
        const itemJobId = item.job_id || targetJobId;
        // Items left untouched (diff re-verification, move onto itself) are
        // SKIPPED with a reason code in error_msg (not an error).
        const isSkipped = String(item.status || '').toUpperCase() === 'SKIPPED';
        if (isSkipped) card.classList.add('nc-queue-skipped-card');
        const errText = isSkipped
            ? tf('diff_skipped_item', 'atlandı ({reason})', { reason: skipReasonText(item.error_msg, t) })
            : (item.error_msg || 'Bilinmeyen hata');
        const badgeText = isSkipped ? t('diff_skipped_badge', 'ATLANDI') : 'HATA';
        // A SKIPPED item is never retried: no retry button, and for a diff
        // item a hint to compare again.
        const skippedHint = isSkipped && item.error_msg !== 'same_file'
            ? `<span class="nc-failed-hint" style="font-size: 0.7rem; opacity: 0.8;">${escapeHtml(t('diff_skipped_hint', 'Yeniden karşılaştırın (F9)'))}</span>`
            : '';
        const retryBtn = isSkipped
            ? ''
            : `<button type="button" class="btn btn-warning btn-compact nc-card-retry-btn" data-job-id="${itemJobId}" title="${escapeHtml(t('diff_retry_failed_only_title', 'Bu işin yalnızca başarısız öğelerini tekrar sıraya al'))}" style="padding: 2px 8px; font-size: 0.7rem; font-weight: 700;">Tekrar Sıraya Al</button>`;
        card.innerHTML = `
            <div class="nc-failed-info">
                <span class="nc-failed-path" title="${escapeHtml(item.src_path || '')}">${escapeHtml(item.src_path || '-')}</span>
                <span class="nc-failed-error" title="${escapeHtml(errText)}">${isSkipped ? '↪️' : '⚠️'} ${escapeHtml(errText)}</span>
                ${skippedHint}
            </div>
            <div style="display: flex; align-items: center; gap: 8px;">
                <span style="font-size: 0.72rem; color: ${isSkipped ? '#d97706' : '#ef4444'}; font-weight: 700;">${escapeHtml(badgeText)}</span>
                ${retryBtn}
            </div>
        `;

        const cardRetryBtn = card.querySelector('.nc-card-retry-btn');
        if (cardRetryBtn) {
            cardRetryBtn.addEventListener('click', async (e) => {
                e.stopPropagation();
                await retryFailedItems(itemJobId);
            });
        }
        listEl.appendChild(card);
    });
}

export async function retryFailedItems(jobId) {
    try {
        const targetId = jobId || ncState.activeJobId || '';
        // Only FAILED items are retried; say so when SKIPPED ones are listed.
        const rows = targetId ? lastFailedItems.filter((it) => !it.job_id || it.job_id === targetId) : lastFailedItems;
        const st = failedListRetryState(rows);
        if (st.skipped > 0) {
            const ok = await showAppConfirm(
                tf('diff_retry_failed_only_confirm', 'Yalnızca başarısız {failed} öğe yeniden denenecek. Atlanan {skipped} öğe yeniden denenmez; karşılaştırmadan sonra değişenler için yeniden karşılaştırın (F9).', { failed: st.failed, skipped: st.skipped }),
                t('nc_queue_retry_failed', '⚠️ Sadece Başarısız Olanları Tekrar Sıraya Al')
            );
            if (!ok) return;
        }
        await callApp('NCRetryFailedItems', targetId);
        // (was showToast, which is not defined in this module: ReferenceError)
        logAction('INFO', t('nc_retry_success', 'Başarısız dosyalar yeniden aktarım kuyruğuna alındı.'));
        await refreshQueueDrawer();
        await refreshFailedItems(targetId);
    } catch (err) {
        console.error('[FailedTransfers] NCRetryFailedItems error:', err);
        showAppAlert(`${t('nc_retry_error', 'Hatalı dosyalar sıraya alınamadı')}: ${String((err && err.message) || err)}`, t('title_error', 'Hata'));
    }
}

// WP2: circuit breakers are per Google account / source. Remember the last
// non-CLOSED event of each account so that one account recovering does not
// hide the banner of another account that is still waiting.
const circuitBreakerStates = new Map();

/**
 * WP2: display label of a breaker's account: the account e-mail when the
 * account is known, else the raw label ("acc_…", "local", "ftp"…).
 */
export function circuitBreakerAccountLabel(account) {
    if (!account) return '';
    const accs = (ncState && Array.isArray(ncState.gdriveAccounts)) ? ncState.gdriveAccounts : [];
    const hit = accs.find(a => a && a.id === account);
    return (hit && (hit.email || hit.display_name)) || String(account);
}

export function handleCircuitBreakerEvent(data) {
    if (!data) return;
    const key = data.account || '';
    if (data.state === 'CLOSED') {
        // Without an account (job finished / halted) every banner goes away.
        if (key) circuitBreakerStates.delete(key); else circuitBreakerStates.clear();
    } else if (data.state === 'OPEN' || data.state === 'HALF_OPEN') {
        circuitBreakerStates.delete(key);
        circuitBreakerStates.set(key, data); // most recent last
    }
    const banners = [
        document.getElementById('nc-circuit-breaker-banner'),
        document.getElementById('nc-drawer-cb-banner')
    ];
    const msgEls = [
        document.getElementById('nc-cb-message'),
        document.getElementById('nc-drawer-cb-message')
    ];

    const waiting = Array.from(circuitBreakerStates.values());
    if (waiting.length === 0) {
        banners.forEach(b => { if (b) b.style.display = 'none'; });
        return;
    }
    const shown = waiting[waiting.length - 1];
    const label = circuitBreakerAccountLabel(shown.account);
    const prefix = label ? `[${label}] ` : '';
    let text;
    if (shown.state === 'OPEN') {
        const remaining = shown.remaining_seconds != null ? shown.remaining_seconds : 0;
        const reason = shown.reason || t('nc_cb_default_reason', 'Google Drive kota aşımı (veya ağ hatası)');
        text = `⚠️ ${prefix}${reason}. ${tf('nc_cb_retry_in', '{sec} sn sonra yeniden denenecek...', { sec: remaining })}`;
    } else {
        text = `🔍 ${prefix}${t('nc_cb_canary', 'Canary (sonda) aktarımı deneniyor... Lütfen bekleyin.')}`;
    }
    if (waiting.length > 1) {
        text += ` (+${waiting.length - 1})`;
    }
    msgEls.forEach(el => { if (el) el.textContent = text; });
    banners.forEach(b => { if (b) b.style.display = 'flex'; });
}

// WP10-BEGIN
// Google rate-limit wait visibility: "drive:throttle" {account, state:
// "paused"|"resumed", paused_until (RFC3339), wait_seconds, reason}. The
// notice reuses the circuit-breaker banner (when no breaker wait is showing)
// and the upload/download status line; the countdown ticks once a second.
// Dynamic values are only ever written with textContent.
const driveThrottleStates = new Map(); // account -> { endMs }
let driveThrottleTimer = null;
let driveThrottleStatus = null;   // { prev, written } while this notice owns #sync-status
let driveThrottleYielded = false; // another writer took #sync-status: leave it alone

function driveThrottleText() {
    const now = Date.now();
    for (const [k, st] of Array.from(driveThrottleStates.entries())) {
        if (st.endMs <= now) driveThrottleStates.delete(k);
    }
    if (driveThrottleStates.size === 0) return '';
    const entries = Array.from(driveThrottleStates.entries()); // most recent last
    const [account, st] = entries[entries.length - 1];
    const n = Math.max(1, Math.ceil((st.endMs - now) / 1000));
    const label = circuitBreakerAccountLabel(account) || 'Google';
    let text = '⏳ ' + t('drive_throttle_waiting', '{account}: Google hız sınırı, {n} sn bekleniyor')
        .replace('{account}', () => label)
        .replace('{n}', () => String(n));
    if (entries.length > 1) text += ` (+${entries.length - 1})`;
    return text;
}

function writeDriveThrottleStatus(text) {
    const el = document.getElementById('sync-status');
    if (!el) return;
    if (text) {
        if (driveThrottleYielded) return;
        if (!driveThrottleStatus) {
            driveThrottleStatus = { prev: el.textContent, written: '' };
        } else if (el.textContent !== driveThrottleStatus.written) {
            driveThrottleStatus = null;
            driveThrottleYielded = true;
            return;
        }
        el.textContent = text;
        driveThrottleStatus.written = text;
    } else {
        if (driveThrottleStatus && el.textContent === driveThrottleStatus.written) {
            el.textContent = driveThrottleStatus.prev;
        }
        driveThrottleStatus = null;
        driveThrottleYielded = false;
    }
}

function renderDriveThrottleNotice() {
    const text = driveThrottleText();
    if (!text && driveThrottleTimer) {
        clearInterval(driveThrottleTimer);
        driveThrottleTimer = null;
    } else if (text && !driveThrottleTimer) {
        driveThrottleTimer = setInterval(renderDriveThrottleNotice, 1000);
    }
    writeDriveThrottleStatus(text);
    // A circuit-breaker wait owns the banner; its event handler re-renders us when it ends.
    if (circuitBreakerStates.size > 0) return;
    const banners = [document.getElementById('nc-circuit-breaker-banner'), document.getElementById('nc-drawer-cb-banner')];
    const msgEls = [document.getElementById('nc-cb-message'), document.getElementById('nc-drawer-cb-message')];
    if (text) msgEls.forEach(el => { if (el) el.textContent = text; });
    banners.forEach(b => { if (b) b.style.display = text ? 'flex' : 'none'; });
}

export function handleDriveThrottleEvent(data) {
    if (!data) return;
    const key = String(data.account || '');
    if (data.state === 'paused') {
        let endMs = Date.parse(data.paused_until);
        if (!Number.isFinite(endMs)) endMs = Date.now() + (Number(data.wait_seconds) || 0) * 1000;
        driveThrottleStates.delete(key);
        driveThrottleStates.set(key, { endMs });
    } else if (data.state === 'resumed') {
        driveThrottleStates.delete(key);
    } else {
        return;
    }
    renderDriveThrottleNotice();
}
// WP10-END

/**
 * WP1: builds the plain-text message for a job halted by a permanent error
 * (Drive full, daily limit, permission, revoked auth). The i18n key is chosen
 * from a whitelist by `code`; the payload's message_key is never passed to t().
 * Shared by nc:job_halted and the upload/download finished events.
 */
export function haltMessageFor(data) {
    if (!data) return '';
    const keyByCode = {
        storage_full: ['nc_halt_storage_full', 'Google Drive depolama alanı dolu. İşlem durduruldu; başlamamış dosyalar başarısız sayılmadı. Drive\'da yer açtıktan sonra işi yeniden başlatın.'],
        daily_limit: ['nc_halt_daily_limit', 'Google Drive günlük yükleme/istek sınırına ulaşıldı. İşlem durduruldu; başlamamış dosyalar başarısız sayılmadı. Sınır sıfırlandıktan sonra yeniden deneyin.'],
        permission_denied_source: ['nc_halt_permission_source', 'Taşımada kaynak dosyaları silme yetkiniz yok (ör. sahibi olmadığınız paylaşılan dosyalar). İşlem durduruldu; denenen dosyalar hedefe kopyalandı ve kaynakta bırakıldı, başlamamış dosyalar başarısız sayılmadı.'],
        permission_denied: ['nc_halt_permission', 'Google Drive erişim izni art arda reddedildi. İşlem durduruldu; başlamamış dosyalar başarısız sayılmadı. Hedef klasördeki yetkilerinizi kontrol edin.'],
        auth_invalid: ['nc_halt_auth', 'Google hesabının oturumu geçersiz veya iptal edilmiş. İşlem durduruldu; hesabı yeniden bağladıktan sonra işi yeniden başlatın.']
    };
    // WP4: a paused (PAUSED_QUOTA, resumable) job is not a permanent error.
    // The app's own daily soft limit (reason daily_soft_limit) is told apart
    // from a limit Google reported: Google refused nothing in that case.
    const paused = !!data.paused;
    const softLimit = paused && String(data.code || '') === 'daily_limit' && String(data.reason || '') === 'daily_soft_limit';
    const pausedByCode = {
        storage_full: ['nc_halt_storage_full_paused', 'Hedef Google Drive\'da bir sonraki dosya için yeterli boş alan yok. İş duraklatıldı (kalıcı bir hata değil); başlamamış dosyalar başarısız sayılmadı.'],
        daily_limit: ['nc_halt_daily_limit_paused', 'Google Drive, bu hesabın günlük yükleme sınırına ulaşıldığını bildirdi. İş duraklatıldı (kalıcı bir hata değil); başlamamış dosyalar başarısız sayılmadı.']
    };
    let first;
    if (softLimit) {
        const used = Number(data.daily_used);
        const limit = Number(data.daily_limit);
        first = (limit > 0 && Number.isFinite(used) && used >= 0)
            ? t('nc_halt_daily_soft_limit', 'Uygulamanın bu hesap için ayarlı günlük yükleme limitine ulaşıldı (son 24 saat: {used}, limit: {limit}). Google hiçbir yüklemeyi reddetmedi; başlamamış dosyalar başarısız sayılmadı.')
                .replace('{used}', () => formatQuotaBytes(used))
                .replace('{limit}', () => formatQuotaBytes(limit))
            : t('nc_halt_daily_soft_limit_nousage', 'Uygulamanın bu hesap için ayarlı günlük yükleme limitine ulaşıldı. Google hiçbir yüklemeyi reddetmedi; başlamamış dosyalar başarısız sayılmadı.');
    } else {
        const entry = (paused && pausedByCode[String(data.code || '')]) || keyByCode[String(data.code || '')];
        first = entry ? t(entry[0], entry[1]) : t('nc_halt_title', 'İşlem kalıcı bir hata nedeniyle durduruldu');
    }
    const lines = [first];
    const failed = Number(data.failed);
    if (Number.isFinite(failed) && failed > 0) {
        lines.push(`✖ ${failed}`);
    }
    if (data.error && !softLimit) {
        lines.push(String(data.error));
    }
    // WP4: Drive full / daily limit pause the job; it can be resumed later.
    if (paused) {
        const when = formatQuotaTime(data.resume_after);
        lines.push(when
            ? t('nc_quota_paused_until', 'İş duraklatıldı ve kaldığı yerden devam ettirilebilir. {time} sonrasında devam etmek isteyip istemediğiniz sorulacak.').replace('{time}', () => when)
            : t('nc_quota_paused_manual', 'İş duraklatıldı. Drive\'da yer açtıktan sonra kuyruk panelinden "Devam et" ile kaldığı yerden sürdürebilirsiniz.'));
        if (softLimit) {
            lines.push(t('nc_quota_soft_limit_hint', 'Beklemek istemiyorsanız programı kapatıp config.json dosyasındaki daily_upload_soft_limit_gb değerini yükseltin (0 = limit kapalı), ardından kuyruk panelinden "Devam et" ile sürdürün.'));
        }
    }
    return lines.join('\n');
}

/**
 * WP1: nc:job_halted handler. Hides the circuit-breaker banner (the job is no
 * longer waiting) and tells the user why the job stopped. Dynamic values only
 * go through textContent (showAppAlert), never innerHTML.
 */
export function handleJobHaltedEvent(data) {
    if (!data) return;
    handleCircuitBreakerEvent({ state: 'CLOSED' });
    const text = haltMessageFor(data);
    console.warn('[NCommander] job halted:', data.code, data.reason || '');
    showAppAlert(text, data.paused
        ? t('nc_pause_title', 'İş duraklatıldı')
        : t('nc_halt_title', 'İşlem kalıcı bir hata nedeniyle durduruldu'));
}

/** WP4: resume one paused job from where it stopped (user's request). */
export async function resumeQueueJob(jobId) {
    try {
        await callApp('NCResumeQueueJob', String(jobId || ''));
    } catch (err) {
        console.error('[QueueDrawer] NCResumeQueueJob error:', err);
        showAppAlert(String((err && err.message) || err), t('nc_quota_resume_title', 'Duraklatılan aktarımlar'));
    }
    await refreshQueueDrawer();
}

/**
 * WP4 (§8-D2): paused jobs whose resume time has come. The user is asked
 * first; nothing starts without a "yes". "No" leaves them paused in the
 * queue drawer (resumable there at any time).
 */
export async function handleQuotaResumeDue(jobs) {
    if (!Array.isArray(jobs) || jobs.length === 0) return;
    const msg = t('nc_quota_resume_prompt', 'Kota nedeniyle duraklatılan {count} aktarım işinin bekleme süresi doldu. Kaldığı yerden devam edilsin mi?')
        .replace('{count}', () => String(jobs.length));
    const ok = await showAppConfirm(msg, t('nc_quota_resume_title', 'Duraklatılan aktarımlar'));
    if (!ok) {
        logAction('INFO', t('nc_quota_resume_later', 'Duraklatılan işler kuyruk panelinde bekliyor; istediğiniz zaman "Devam et" ile sürdürebilirsiniz.'));
        await refreshQueueDrawer();
        return;
    }
    for (const job of jobs) {
        if (!job || !job.id) continue;
        try {
            await callApp('NCResumeQueueJob', String(job.id));
        } catch (err) {
            console.error('[QuotaResume] NCResumeQueueJob error:', err);
            showAppAlert(String((err && err.message) || err), t('nc_quota_resume_title', 'Duraklatılan aktarımlar'));
        }
    }
    await refreshQueueDrawer();
}

export async function resumeUnfinishedJobs() {
    try {
        const recoveryCard = document.getElementById('nc-recovery-card');
        if (recoveryCard) recoveryCard.style.display = 'none';
        await callApp('NCResumeUnfinishedJobs');
        await refreshQueueDrawer();
    } catch (err) {
        console.error('[CrashRecovery] NCResumeUnfinishedJobs error:', err);
    }
}

export async function clearUnfinishedJobs() {
    try {
        const recoveryCard = document.getElementById('nc-recovery-card');
        if (recoveryCard) recoveryCard.style.display = 'none';
        await callApp('NCClearUnfinishedJobs');
        updateQueueBadges(0);
        await refreshQueueDrawer();
    } catch (err) {
        console.error('[CrashRecovery] NCClearUnfinishedJobs error:', err);
    }
}

/**
 * Setup DOM listeners & Keyboard controls
 */
function setupDOMListeners() {
    // Source selects
    ['left', 'right'].forEach(panelId => {
        const sel = document.getElementById(`nc-${panelId}-source-select`);
        if (sel) {
            sel.onchange = async () => {
                const val = sel.value;
                if (val === 'gdrive:add_new') {
                    await handleAddNewGDriveAccountFromNC(panelId);
                    return;
                }
                if (val === 'dropbox:add_new_full' || val === 'dropbox:add_new_app_folder') {
                    sel.value = ncState.panels[panelId].source || 'local';
                    await handleAddNewDropboxAccountFromNC(panelId, val === 'dropbox:add_new_app_folder' ? 'app_folder' : 'full');
                    return;
                }
                if (val === 'gdrive_link:add_new') {
                    sel.value = ncState.panels[panelId].source || 'local';
                    openRemoteModal(panelId, { defaultProtocol: 'gdrive_link' });
                    return;
                }
                if (val === 'ncshare:add_new') {
                    sel.value = ncState.panels[panelId].source || 'local';
                    openRemoteModal(panelId, { defaultProtocol: 'ncshare' });
                    return;
                }
                if (val === 'remote:add_new') {
                    sel.value = ncState.panels[panelId].source || 'local';
                    openRemoteModal(panelId, { defaultProtocol: 'ftp' });
                    return;
                }
                ncState.panels[panelId].source = val;
                const defPath = val === 'local' ? (ncState.drives[0]?.full_path || (window.runtime?.Environment?.()?.platform === 'windows' ? 'C:\\' : '/')) : '/';
                loadPanel(panelId, defPath);
            };
        }

        const refreshBtn = document.getElementById(`nc-${panelId}-btn-refresh`);
        if (refreshBtn) {
            refreshBtn.onclick = async () => {
                if (ncState.panels[panelId].source === 'local') {
                    await loadDrives();
                }
                loadPanel(panelId, ncState.panels[panelId].currentPath, true);
            };
        }

        const upBtn = document.getElementById(`nc-${panelId}-btn-up`);
        if (upBtn) {
            upBtn.onclick = () => navigateUp(panelId);
        }

        const goBtn = document.getElementById(`nc-${panelId}-btn-go`);
        const pathInp = document.getElementById(`nc-${panelId}-path-input`);
        const breadcrumbsBar = document.getElementById(`nc-${panelId}-breadcrumbs`);

        if (goBtn && pathInp) {
            const doGo = () => {
                const p = (pathInp.value || '').trim();
                disablePathEditMode(panelId);
                loadPanel(panelId, p);
            };
            goBtn.onclick = doGo;
            pathInp.onkeydown = (e) => {
                if (e.key === 'Enter') {
                    e.preventDefault();
                    doGo();
                } else if (e.key === 'Escape') {
                    e.preventDefault();
                    disablePathEditMode(panelId);
                }
            };
            pathInp.onblur = () => {
                setTimeout(() => {
                    if (document.activeElement !== goBtn && document.activeElement !== pathInp) {
                        disablePathEditMode(panelId);
                    }
                }, 180);
            };
        }

        if (breadcrumbsBar) {
            breadcrumbsBar.ondblclick = () => {
                setActivePanel(panelId);
                enablePathEditMode(panelId);
            };
            breadcrumbsBar.onkeydown = (e) => {
                if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault();
                    setActivePanel(panelId);
                    enablePathEditMode(panelId);
                }
            };
        }

        const filterInp = document.getElementById(`nc-${panelId}-filter-input`);
        const clearBtn = document.getElementById(`nc-${panelId}-btn-clear-filter`);
        if (filterInp) {
            filterInp.oninput = () => {
                ncState.panels[panelId].filterText = filterInp.value;
                if (clearBtn) clearBtn.style.display = filterInp.value ? 'block' : 'none';
                applyFilter(panelId);
            };
        }
        if (clearBtn) {
            clearBtn.onclick = () => {
                if (filterInp) filterInp.value = '';
                ncState.panels[panelId].filterText = '';
                clearBtn.style.display = 'none';
                applyFilter(panelId);
            };
        }

        const filterFoldersCb = document.getElementById(`nc-${panelId}-filter-folders`);
        if (filterFoldersCb) {
            filterFoldersCb.checked = !!ncState.panels[panelId].filterFolders;
            filterFoldersCb.onchange = () => {
                ncState.panels[panelId].filterFolders = filterFoldersCb.checked;
                try {
                    localStorage.setItem(`nc_filter_folders_${panelId}`, filterFoldersCb.checked ? 'true' : 'false');
                } catch (_) { /* ignore */ }
                applyFilter(panelId);
            };
        }

        // Panel focus click & empty space selection clear / context menu
        const panelEl = document.getElementById(`nc-panel-${panelId}`);
        if (panelEl) {
            panelEl.onclick = () => setActivePanel(panelId);
            const tableContainer = panelEl.querySelector('.nc-table-container');
            if (tableContainer) {
                tableContainer.onclick = (e) => {
                    if (e?.target?.closest?.('.nc-row, thead, input, select, button, .nc-col-resizer, .nc-share-badge')) return;
                    if (e?.stopPropagation) e.stopPropagation();
                    setActivePanel(panelId);
                    clearSelection(panelId);
                };
                tableContainer.oncontextmenu = (e) => {
                    if (e.target.closest('.nc-row, thead, input, select, button, .nc-col-resizer')) return;
                    e.preventDefault();
                    e.stopPropagation();
                    setActivePanel(panelId);
                    showContextMenu(e.clientX, e.clientY);
                };
            }
        }
    });

    // Top buttons
    const btnThemeToggle = document.getElementById('btn-nc-theme-toggle');
    if (btnThemeToggle) {
        btnThemeToggle.onclick = (e) => {
            e.preventDefault();
            e.stopPropagation();
            openThemeModal();
        };
    }
    document.getElementById('btn-nc-compare')?.addEventListener('click', () => comparePanels());
    document.getElementById('nc-toolbar-search-btn')?.addEventListener('click', () => openSearchFromPanel(false));
    document.getElementById('nc-search-status-pill')?.addEventListener('click', () => reopenSearchDialog());
    document.getElementById('btn-nc-diff-clear')?.addEventListener('click', () => clearDiffList());

    // Mobile dual-panel switcher
    document.getElementById('btn-nc-mobile-left')?.addEventListener('click', () => setActivePanel('left'));
    document.getElementById('btn-nc-mobile-right')?.addEventListener('click', () => setActivePanel('right'));
    
    // Operation card controls (Multi-Worker)
    document.getElementById('btn-nc-pause-op')?.addEventListener('click', async () => {
        try {
            await callApp('NCPauseTransfer');
            const btnPause = document.getElementById('btn-nc-pause-op');
            const btnResume = document.getElementById('btn-nc-resume-op');
            if (btnPause) btnPause.style.display = 'none';
            if (btnResume) btnResume.style.display = 'inline-flex';
            const fEl = document.getElementById('nc-op-current-filename');
            if (fEl) setProgressFileText(fEl, '⏸️ ' + t('msg_sync_paused', 'İşlem duraklatıldı...'));
        } catch (err) {
            console.error('Pause error:', err);
        }
    });

    document.getElementById('btn-nc-resume-op')?.addEventListener('click', async () => {
        try {
            await callApp('NCResumeTransfer');
            const btnPause = document.getElementById('btn-nc-pause-op');
            const btnResume = document.getElementById('btn-nc-resume-op');
            if (btnPause) btnPause.style.display = 'inline-flex';
            if (btnResume) btnResume.style.display = 'none';
        } catch (err) {
            console.error('Resume error:', err);
        }
    });

    document.getElementById('btn-nc-stop-op')?.addEventListener('click', () => {
        const btnStop = document.getElementById('btn-nc-stop-op');
        const fEl = document.getElementById('nc-op-current-filename');
        const before = fEl ? fEl.textContent : '';
        requestStop(ncRun, {
            call: () => callApp('NCStopTransfer'),
            showStopping: () => {
                if (btnStop) btnStop.disabled = true;
                if (fEl) setProgressFileText(fEl, '🛑 ' + t('nc_status_stopping', 'Durduruluyor…'));
            },
            showFailed: (err) => {
                if (btnStop) btnStop.disabled = false;
                if (fEl) setProgressFileText(fEl, before);
                console.error('Stop error:', err);
            }
        });
    });

    document.getElementById('btn-nc-close-op')?.addEventListener('click', () => {
        hideOperationProgress();
    });

    // Queue Drawer & Badge Listeners (Phase 2)
    document.getElementById('nc-queue-counter')?.addEventListener('click', (e) => {
        e.preventDefault();
        toggleQueueDrawer();
    });
    document.getElementById('nc-queue-drawer-toggle')?.addEventListener('click', (e) => {
        e.preventDefault();
        toggleQueueDrawer();
    });
    document.getElementById('nc-queue-badge')?.addEventListener('click', (e) => {
        e.preventDefault();
        toggleQueueDrawer();
    });
    document.getElementById('nc-queue-close-btn')?.addEventListener('click', (e) => {
        e.preventDefault();
        closeQueueDrawer();
    });
    document.getElementById('nc-queue-cancel-all-btn')?.addEventListener('click', async (e) => {
        e.preventDefault();
        await cancelAllQueueJobs();
    });
    document.getElementById('nc-queue-active-cancel-btn')?.addEventListener('click', async (e) => {
        e.preventDefault();
        await cancelActiveJob();
    });

    // Queue Drawer Tabs (Active vs Failed)
    const tabQueueActive = document.getElementById('nc-tab-queue-active');
    const tabQueueFailed = document.getElementById('nc-tab-queue-failed');
    const viewQueueActive = document.getElementById('nc-queue-view-active');
    const viewQueueFailed = document.getElementById('nc-queue-view-failed');

    tabQueueActive?.addEventListener('click', () => {
        tabQueueActive.classList.add('active');
        tabQueueFailed?.classList.remove('active');
        if (viewQueueActive) viewQueueActive.style.display = 'block';
        if (viewQueueFailed) viewQueueFailed.style.display = 'none';
    });

    tabQueueFailed?.addEventListener('click', async () => {
        tabQueueFailed.classList.add('active');
        tabQueueActive?.classList.remove('active');
        if (viewQueueFailed) viewQueueFailed.style.display = 'block';
        if (viewQueueActive) viewQueueActive.style.display = 'none';
        await refreshFailedItems(ncState.activeJobId || '');
    });

    // Circuit Breaker Resume Buttons ([⚡ Şimdi Dene])
    ['nc-cb-resume-btn', 'nc-circuit-breaker-resume-btn', 'nc-drawer-cb-resume-btn'].forEach(id => {
        document.getElementById(id)?.addEventListener('click', async () => {
            try {
                await callApp('NCResumeCircuitBreaker');
            } catch (err) {
                console.error('[CircuitBreaker] NCResumeCircuitBreaker error:', err);
            }
        });
    });

    // Retry Failed Items Action Button
    document.getElementById('nc-retry-failed-btn')?.addEventListener('click', async () => {
        await retryFailedItems(ncState.activeJobId || '');
    });

    // Crash Recovery Banner Actions
    document.getElementById('nc-recovery-resume-btn')?.addEventListener('click', async () => {
        await resumeUnfinishedJobs();
    });
    document.getElementById('nc-recovery-clear-btn')?.addEventListener('click', async () => {
        await clearUnfinishedJobs();
    });

    // Conflict mode selector initialization and persistence
    const conflictSel = document.getElementById('nc-conflict-mode-select');
    if (conflictSel) {
        const savedMode = state.config?.nc_conflict_mode || localStorage.getItem('nc_conflict_mode') || state.config?.download_conflict_mode || 'smart_skip';
        conflictSel.value = savedMode;
        conflictSel.addEventListener('change', () => {
            if (state.config) {
                state.config.nc_conflict_mode = conflictSel.value;
            }
            localStorage.setItem('nc_conflict_mode', conflictSel.value);
            autoSaveConfig();
        });
    }

    // F-key buttons (F1 - F10)
    for (let i = 1; i <= 10; i++) {
        const btn = document.getElementById(`btn-nc-f${i}`);
        if (btn) {
            btn.onclick = (e) => {
                e.preventDefault();
                e.stopPropagation();
                executeNCFunction(`F${i}`);
            };
        }
    }

    // Remote connection modal buttons & handlers
    document.getElementById('nc-left-btn-remote')?.addEventListener('click', (e) => {
        e.preventDefault();
        e.stopPropagation();
        openRemoteModal('left');
    });
    document.getElementById('nc-right-btn-remote')?.addEventListener('click', (e) => {
        e.preventDefault();
        e.stopPropagation();
        openRemoteModal('right');
    });

    const remoteModal = document.getElementById('nc-remote-modal');
    if (remoteModal) {
        remoteModal.addEventListener('click', (e) => {
            if (e.target === remoteModal) closeRemoteModal();
        });
    }

    document.getElementById('btn-close-nc-remote')?.addEventListener('click', closeRemoteModal);
    document.getElementById('btn-nc-remote-cancel')?.addEventListener('click', closeRemoteModal);
    document.getElementById('btn-nc-remote-test')?.addEventListener('click', testRemoteConnection);
    document.getElementById('btn-nc-remote-save')?.addEventListener('click', saveRemoteProfile);
    document.getElementById('btn-nc-remote-delete-profile')?.addEventListener('click', deleteRemoteProfile);
    document.getElementById('btn-nc-remote-connect')?.addEventListener('click', connectRemoteProfile);

    document.getElementById('nc-remote-saved-select')?.addEventListener('change', (e) => {
        const val = e.target.value;
        if (!val || val === 'new') {
            clearRemoteForm();
        } else {
            const prof = ncState.remoteProfiles.find(p => p.id === val);
            if (prof) populateRemoteForm(prof);
        }
    });

    document.getElementById('nc-remote-proto')?.addEventListener('change', (e) => {
        applyRemoteProtocolUI(e.target.value);
    });

    document.getElementById('btn-nc-remote-paste-gdrive-url')?.addEventListener('click', async () => {
        let text = '';
        try {
            if (navigator?.clipboard?.readText) {
                text = await navigator.clipboard.readText();
            } else if (window.runtime?.ClipboardGetText) {
                text = await window.runtime.ClipboardGetText();
            }
        } catch (_) { /* ignore */ }
        const urlInp = document.getElementById('nc-remote-gdrive-url');
        if (urlInp && text) {
            urlInp.value = text.trim();
            handleGDriveLinkInput(text.trim());
        }
    });

    document.getElementById('nc-remote-gdrive-url')?.addEventListener('input', (e) => {
        const val = e.target.value;
        if (gdriveLinkPreviewTimer) clearTimeout(gdriveLinkPreviewTimer);
        gdriveLinkPreviewTimer = setTimeout(() => {
            handleGDriveLinkInput(val);
        }, 350);
    });

    document.getElementById('nc-remote-gdrive-account')?.addEventListener('change', () => {
        const val = document.getElementById('nc-remote-gdrive-url')?.value || '';
        if (val.trim()) {
            handleGDriveLinkInput(val);
        }
    });

    async function handleMagnetInput(rawMagnet) {
        const previewCard = document.getElementById('nc-remote-magnet-preview-card');
        const nameInp = document.getElementById('nc-remote-name');
        if (!previewCard) return;

        const magnet = (rawMagnet || '').trim();
        if (!magnet || !magnet.toLowerCase().startsWith('ncshare://')) {
            previewCard.textContent = '';
            previewCard.style.display = 'none';
            return;
        }

        try {
            const preview = await callApp('NCParseMagnetURI', magnet);
            if (preview) {
                parsedNCShareMeta = { magnet: magnet, host_name: preview.host_name || '' };
                const previewName = preview.host_name
                    ? `${preview.host_name}\\${preview.name || 'Share'}`
                    : (preview.name || 'Share');
                previewCard.style.display = 'block';
                previewCard.style.background = 'rgba(59, 130, 246, 0.08)';
                previewCard.style.color = 'var(--text-color)';
                previewCard.style.borderColor = '#93c5fd';
                const parsedMsg = t('nc_remote_magnet_parsed', 'Bağlantı doğrulandı: {name} ({perm})')
                    .replace('{name}', previewName)
                    .replace('{perm}', String(preview.permission || 'ro').toUpperCase());
                previewCard.textContent = `✅ ${parsedMsg}`;

                if (nameInp && (!nameInp.value || nameInp.value === 'NCShare' || nameInp.value === 'Remote Server')) {
                    nameInp.value = preview.name || 'NCShare';
                }
            }
        } catch (err) {
            parsedNCShareMeta = { magnet: '', host_name: '' };
            previewCard.style.display = 'block';
            previewCard.style.background = '#fee2e2';
            previewCard.style.color = '#b91c1c';
            previewCard.style.borderColor = '#fca5a5';
            previewCard.textContent = `❌ ${err?.message || err || 'Geçersiz magnet bağlantısı'}`;
        }
    }

    document.getElementById('btn-nc-remote-paste-magnet')?.addEventListener('click', async () => {
        let text = '';
        try {
            if (navigator?.clipboard?.readText) {
                text = await navigator.clipboard.readText();
            }
        } catch (_) { /* ignore */ }
        const magnetInp = document.getElementById('nc-remote-magnet');
        if (magnetInp && text) {
            magnetInp.value = text.trim();
            handleMagnetInput(text.trim());
        }
    });

    document.getElementById('nc-remote-magnet')?.addEventListener('input', (e) => {
        handleMagnetInput(e.target.value);
    });
    document.getElementById('nc-remote-magnet')?.addEventListener('blur', (e) => {
        handleMagnetInput(e.target.value);
    });

    // Modal backdrop clicks
    const themeModal = document.getElementById('nc-theme-modal');
    if (themeModal) {
        themeModal.addEventListener('click', (e) => {
            if (e.target === themeModal) closeThemeModal();
        });
    }

    // Modal close buttons
    document.getElementById('btn-close-nc-help')?.addEventListener('click', () => {
        document.getElementById('nc-help-modal').style.display = 'none';
    });
    document.getElementById('btn-nc-help-ok')?.addEventListener('click', () => {
        document.getElementById('nc-help-modal').style.display = 'none';
    });
    document.getElementById('btn-close-nc-theme')?.addEventListener('click', closeThemeModal);
    document.getElementById('btn-nc-theme-ok')?.addEventListener('click', closeThemeModal);
    document.getElementById('btn-nc-preset-classic')?.addEventListener('click', () => applyPreset('classic'));
    document.getElementById('btn-nc-preset-default')?.addEventListener('click', () => applyPreset('default'));
    document.getElementById('btn-nc-preset-dark')?.addEventListener('click', () => applyPreset('dark'));
    document.getElementById('btn-nc-preset-midnight')?.addEventListener('click', () => applyPreset('midnight'));
    document.getElementById('btn-nc-theme-reset')?.addEventListener('click', () => applyPreset('classic'));
    document.getElementById('btn-close-nc-view')?.addEventListener('click', () => {
        document.getElementById('nc-view-modal').style.display = 'none';
    });
    document.getElementById('btn-nc-view-close')?.addEventListener('click', () => {
        document.getElementById('nc-view-modal').style.display = 'none';
    });
    document.getElementById('btn-nc-view-external')?.addEventListener('click', async () => {
        if (viewingEntry) {
            try {
                await callApp('NCOpenFile', viewingSource, viewingEntry.full_path);
            } catch (err) {
                showAppAlert(`Harici program açılamadı: ${err.message || String(err)}`, 'Hata');
            }
        }
    });
    document.getElementById('btn-close-nc-edit')?.addEventListener('click', () => {
        document.getElementById('nc-edit-modal').style.display = 'none';
    });
    document.getElementById('btn-nc-edit-cancel')?.addEventListener('click', () => {
        document.getElementById('nc-edit-modal').style.display = 'none';
    });
    document.getElementById('btn-nc-edit-save')?.addEventListener('click', saveEditedFile);
    document.getElementById('btn-close-nc-rename')?.addEventListener('click', () => {
        document.getElementById('nc-rename-modal').style.display = 'none';
    });
    document.getElementById('btn-nc-rename-cancel')?.addEventListener('click', () => {
        document.getElementById('nc-rename-modal').style.display = 'none';
    });
    document.getElementById('btn-nc-rename-ok')?.addEventListener('click', submitRename);
    const renameModal = document.getElementById('nc-rename-modal');
    if (renameModal) {
        renameModal.addEventListener('click', (e) => {
            if (e.target === renameModal) renameModal.style.display = 'none';
        });
    }

    document.getElementById('btn-close-nc-mkdir')?.addEventListener('click', () => {
        document.getElementById('nc-mkdir-modal').style.display = 'none';
    });
    document.getElementById('btn-nc-mkdir-cancel')?.addEventListener('click', () => {
        document.getElementById('nc-mkdir-modal').style.display = 'none';
    });
    document.getElementById('btn-nc-mkdir-ok')?.addEventListener('click', submitMkDir);

    // Properties Modal Listeners
    document.getElementById('btn-nc-properties-close')?.addEventListener('click', () => {
        document.getElementById('nc-properties-modal').style.display = 'none';
    });
    document.getElementById('btn-nc-properties-close-footer')?.addEventListener('click', () => {
        document.getElementById('nc-properties-modal').style.display = 'none';
    });
    const propModal = document.getElementById('nc-properties-modal');
    if (propModal) {
        propModal.addEventListener('click', (e) => {
            if (e.target === propModal) propModal.style.display = 'none';
        });
    }
    document.querySelectorAll('.nc-prop-tab-btn').forEach(b => {
        b.addEventListener('click', () => {
            switchPropertiesTab(b.dataset.tab);
        });
    });

    // Context Menu item click handlers
    document.getElementById('nc-ctx-open')?.addEventListener('click', () => {
        hideContextMenu();
        const panel = ncState.panels[ncState.activePanelId];
        const cur = panel.filteredEntries[panel.selectedIndex];
        if (cur) openEntry(ncState.activePanelId, cur);
    });
    document.getElementById('nc-ctx-properties')?.addEventListener('click', () => {
        hideContextMenu();
        openPropertiesModal();
    });
    document.getElementById('nc-ctx-view')?.addEventListener('click', () => {
        hideContextMenu();
        openViewModal();
    });
    document.getElementById('nc-ctx-edit')?.addEventListener('click', () => {
        hideContextMenu();
        openEditModal();
    });
    document.getElementById('nc-ctx-rename')?.addEventListener('click', () => {
        hideContextMenu();
        openRenameModal();
    });
    document.getElementById('nc-ctx-copy')?.addEventListener('click', () => {
        hideContextMenu();
        performCopy();
    });
    document.getElementById('nc-ctx-move')?.addEventListener('click', () => {
        hideContextMenu();
        performMove();
    });
    document.getElementById('nc-ctx-mkdir')?.addEventListener('click', () => {
        hideContextMenu();
        openMkDirModal();
    });
    document.getElementById('nc-ctx-delete')?.addEventListener('click', () => {
        hideContextMenu();
        performDelete();
    });
    document.getElementById('nc-ctx-delete-permanent')?.addEventListener('click', () => {
        hideContextMenu();
        performDelete({ permanent: true });
    });
    document.getElementById('btn-nc-cancel-delete')?.addEventListener('click', (e) => {
        e.stopPropagation();
        deleteOpUiState.cancelled = true;
        const cancelBtn = document.getElementById('btn-nc-cancel-delete');
        if (cancelBtn) cancelBtn.disabled = true;
        callApp('NCCancelDelete').catch(() => {});
    });
    document.getElementById('nc-ctx-compare')?.addEventListener('click', () => {
        hideContextMenu();
        comparePanels();
    });
    document.getElementById('nc-ctx-search-here')?.addEventListener('click', () => {
        hideContextMenu();
        openSearchFromPanel(true);
    });
    document.getElementById('nc-ctx-diff-clear')?.addEventListener('click', () => {
        hideContextMenu();
        clearDiffList();
    });
    document.getElementById('nc-ctx-merge-folders')?.addEventListener('click', () => {
        hideContextMenu();
        performMergeDuplicateFolders();
    });
    document.getElementById('nc-ctx-dedup-files')?.addEventListener('click', () => {
        hideContextMenu();
        performDeduplicateFiles();
    });
    document.getElementById('nc-ctx-refresh')?.addEventListener('click', () => {
        hideContextMenu();
        loadPanel(ncState.activePanelId, ncState.panels[ncState.activePanelId].currentPath, true);
    });

    // Favorites Context Menu Handlers
    document.getElementById('nc-ctx-add-favorite')?.addEventListener('click', () => {
        hideContextMenu();
        promptAddFavorite(ncState.activePanelId);
    });

    wireNCContextSubmenu(
        document.getElementById('nc-ctx-favorites-menu'),
        document.getElementById('nc-ctx-favorites-submenu'),
        () => renderFavoritesSubmenu(ncState.activePanelId)
    );
    wireNCContextSubmenu(
        document.getElementById('nc-ctx-share-menu'),
        document.getElementById('nc-ctx-share-submenu')
    );

    // Share (Google Drive) Context Menu Handlers
    document.getElementById('nc-ctx-share')?.addEventListener('click', () => {
        hideContextMenu();
        const panel = ncState.panels[ncState.activePanelId];
        if (!panel || !isShareableSource(panel)) return;
        const items = getShareItems(ncState.activePanelId);
        if (items.length) openShareDialog(panel.source, items);
    });
    document.getElementById('nc-ctx-copy-link')?.addEventListener('click', () => {
        hideContextMenu();
        const panel = ncState.panels[ncState.activePanelId];
        if (!panel || !isShareableSource(panel)) return;
        const items = getShareItems(ncState.activePanelId);
        if (items.length) copyShareLinks(panel.source, items);
    });

    // NCShare (Local Folder Sharing via Magnet) Context Menu Handlers
    document.getElementById('nc-ctx-ncshare-create')?.addEventListener('click', () => {
        hideContextMenu();
        const localDir = getSelectedLocalDirEntry(ncState.activePanelId);
        if (localDir) openNCShareCreateModal(localDir.full_path, localDir.name);
    });
    document.getElementById('nc-ctx-weblink-create')?.addEventListener('click', () => {
        hideContextMenu();
        const entry = getSelectedLocalWebLinkEntry(ncState.activePanelId);
        if (entry) openWebLinkCreateModal(entry.full_path, entry.name);
    });
    document.getElementById('nc-ctx-ncshare-copy')?.addEventListener('click', () => {
        hideContextMenu();
        const localDir = getSelectedLocalDirEntry(ncState.activePanelId);
        if (localDir) copyNCShareMagnet(localDir.share_id || localDir.full_path);
    });
    document.getElementById('nc-ctx-ncshare-monitor')?.addEventListener('click', () => {
        hideContextMenu();
        const localDir = getSelectedLocalDirEntry(ncState.activePanelId);
        if (localDir) openNCShareMonitorModal(localDir.share_id || localDir.full_path);
    });
    document.getElementById('nc-ctx-ncshare-stop')?.addEventListener('click', () => {
        hideContextMenu();
        const localDir = getSelectedLocalDirEntry(ncState.activePanelId);
        if (localDir) stopNCShare(localDir.share_id || localDir.full_path);
    });

    document.getElementById('nc-ctx-select-all')?.addEventListener('click', () => {
        hideContextMenu();
        selectAll(ncState.activePanelId);
    });
    document.getElementById('nc-ctx-clear-selection')?.addEventListener('click', () => {
        hideContextMenu();
        clearSelection(ncState.activePanelId);
    });
    document.getElementById('nc-ctx-invert-selection')?.addEventListener('click', () => {
        hideContextMenu();
        invertSelection(ncState.activePanelId);
    });
    document.getElementById('nc-ctx-theme')?.addEventListener('click', () => {
        hideContextMenu();
        openThemeModal();
    });
    document.getElementById('nc-ctx-help')?.addEventListener('click', () => {
        hideContextMenu();
        document.getElementById('nc-help-modal').style.display = 'flex';
    });

    // Favorites Quick-Pick listeners
    document.getElementById('btn-close-nc-fav-qp')?.addEventListener('click', closeFavoritesQuickPick);
    document.getElementById('btn-nc-fav-qp-manage')?.addEventListener('click', () => {
        closeFavoritesQuickPick();
        openFavoritesManageModal(activeQpPanelId);
    });
    document.getElementById('btn-nc-fav-qp-add-current')?.addEventListener('click', () => {
        closeFavoritesQuickPick();
        promptAddFavorite(activeQpPanelId);
    });

    const favQpSearch = document.getElementById('nc-fav-qp-search');
    if (favQpSearch) {
        favQpSearch.addEventListener('input', () => {
            qpSelectedIndex = 0;
            renderQuickPickList();
        });
        favQpSearch.addEventListener('keydown', (e) => {
            const rawFavs = getPanelFavorites(activeQpPanelId);
            const query = (favQpSearch.value || '').trim().toLowerCase();
            let favs = sortFavorites(rawFavs);
            if (query) {
                favs = favs.filter(f =>
                    (f.title && f.title.toLowerCase().includes(query)) ||
                    (f.path && f.path.toLowerCase().includes(query))
                );
            }

            if ((e.ctrlKey || e.metaKey) && e.shiftKey && (e.key === 'd' || e.key === 'D')) {
                e.preventDefault();
                closeFavoritesQuickPick();
                promptAddFavorite(activeQpPanelId);
                return;
            }

            if (e.key === 'ArrowDown') {
                e.preventDefault();
                if (favs.length > 0) {
                    qpSelectedIndex = (qpSelectedIndex + 1) % favs.length;
                    updateQuickPickActiveItem();
                    scrollActiveQuickPickItemIntoView();
                }
            } else if (e.key === 'ArrowUp') {
                e.preventDefault();
                if (favs.length > 0) {
                    qpSelectedIndex = (qpSelectedIndex - 1 + favs.length) % favs.length;
                    updateQuickPickActiveItem();
                    scrollActiveQuickPickItemIntoView();
                }
            } else if (e.key === 'Enter') {
                e.preventDefault();
                if (favs.length > 0 && favs[qpSelectedIndex]) {
                    openFavorite(activeQpPanelId, favs[qpSelectedIndex]);
                }
            } else if (e.key === 'Escape') {
                e.preventDefault();
                closeFavoritesQuickPick();
            }
        });
    }

    // Favorites Management modal listeners
    document.getElementById('btn-close-nc-fav-manage')?.addEventListener('click', closeFavoritesManageModal);
    document.getElementById('btn-close-nc-fav-manage-footer')?.addEventListener('click', closeFavoritesManageModal);

    // Add Favorite Prompt Modal listeners
    document.getElementById('btn-close-nc-fav-add')?.addEventListener('click', closeAddFavoriteModal);
    document.getElementById('btn-nc-fav-add-cancel')?.addEventListener('click', closeAddFavoriteModal);
    document.getElementById('btn-nc-fav-add-confirm')?.addEventListener('click', confirmAddFavorite);
    document.getElementById('nc-fav-add-title-input')?.addEventListener('keydown', (e) => {
        if (e.key === 'Enter') {
            e.preventDefault();
            confirmAddFavorite();
        } else if (e.key === 'Escape') {
            e.preventDefault();
            closeAddFavoriteModal();
        }
    });

    // Close context menu on outside click, window blur, resize
    window.addEventListener('click', (e) => {
        if (Date.now() - lastNCContextMenuOpenTime < 150) return;
        if (e.button !== 0) return;
        if (!e.target.closest('#nc-context-menu')) {
            hideContextMenu();
        }
        if (!e.target.closest('#nc-header-context-menu')) {
            hideHeaderContextMenu();
        }
    });
    window.addEventListener('mousedown', (e) => {
        if (Date.now() - lastNCContextMenuOpenTime < 150) return;
        if (!e.target.closest('#nc-context-menu')) {
            hideContextMenu();
        }
        if (!e.target.closest('#nc-header-context-menu')) {
            hideHeaderContextMenu();
        }
    });
    window.addEventListener('blur', () => {
        hideContextMenu();
        hideHeaderContextMenu();
    });
    window.addEventListener('resize', () => {
        hideContextMenu();
        hideHeaderContextMenu();
    });

    // Global keyboard listener for Norton Commander
    window.addEventListener('keydown', handleGlobalKeydown);
}

/**
 * Hide header context menu
 */
export function hideHeaderContextMenu() {
    const menu = document.getElementById('nc-header-context-menu');
    if (menu) {
        menu.style.display = 'none';
    }
}

/**
 * Setup Header Click Sorting
 */
function setupHeaderClickSorting() {
    ['left', 'right'].forEach(panelId => {
        const table = document.getElementById(`nc-${panelId}-table`);
        if (!table) return;
        const ths = table.querySelectorAll('thead th[data-sort]');
        ths.forEach(th => {
            th.onclick = (e) => {
                if (e.target.closest('.nc-col-resizer')) return;
                const field = th.dataset.sort;
                if (!field) return;
                setActivePanel(panelId);
                setPanelSort(panelId, field);
            };
        });
    });
}

/**
 * Setup Column Drag Resizing
 */
function setupColumnResizers() {
    let startX = 0;
    let startWidths = null;
    let resizingCol = null;
    let resizingTable = null;
    let tableWidth = 0;

    const getVisibleColsForTable = (table) => {
        const panelId = table?.id === 'nc-right-table' ? 'right' : 'left';
        const showOwner = isGDrivePanelSource(ncState.panels[panelId]?.source);
        return ['name', 'owner', 'ext', 'size', 'date'].filter(c => {
            if (c === 'owner' && !showOwner) return false;
            return Boolean(ncState.columnConfig?.visible?.[c]);
        });
    };

    const onMouseMove = (e) => {
        if (!resizingCol || !resizingTable) return;
        const deltaX = e.clientX - startX;
        const deltaPercent = (deltaX / tableWidth) * 100;

        const visibleCols = getVisibleColsForTable(resizingTable);
        const colIdx = visibleCols.indexOf(resizingCol);
        if (colIdx < 0 || colIdx >= visibleCols.length - 1) return;

        const nextCol = visibleCols[colIdx + 1];
        const minCurrent = resizingCol === 'name' ? 20 : 8;
        const minNext = nextCol === 'name' ? 20 : 8;
        const pairTotal = startWidths[resizingCol] + startWidths[nextCol];

        let newCurrentWidth = startWidths[resizingCol] + deltaPercent;
        if (newCurrentWidth < minCurrent) newCurrentWidth = minCurrent;
        if (newCurrentWidth > pairTotal - minNext) newCurrentWidth = pairTotal - minNext;
        const newNextWidth = pairTotal - newCurrentWidth;

        ncState.columnConfig.widths[resizingCol] = Math.round(newCurrentWidth * 10) / 10;
        ncState.columnConfig.widths[nextCol] = Math.round(newNextWidth * 10) / 10;

        applyColumnConfig();
    };

    const onMouseUp = () => {
        if (resizingCol) {
            document.querySelectorAll('.nc-col-resizer').forEach(r => r.classList.remove('nc-col-resizing'));
            document.body.style.cursor = '';
            document.body.style.userSelect = '';
            resizingCol = null;
            resizingTable = null;
            saveColumnConfig();
        }
        window.removeEventListener('mousemove', onMouseMove);
        window.removeEventListener('mouseup', onMouseUp);
    };

    document.querySelectorAll('.nc-col-resizer').forEach(resizer => {
        resizer.onmousedown = (e) => {
            e.preventDefault();
            e.stopPropagation();

            const col = resizer.dataset.col;
            const table = resizer.closest('.nc-file-table');
            if (!table) return;

            const visibleCols = getVisibleColsForTable(table);
            const colIdx = visibleCols.indexOf(col);
            if (colIdx < 0 || colIdx >= visibleCols.length - 1) return;

            startX = e.clientX;
            resizingCol = col;
            resizingTable = table;
            tableWidth = table.getBoundingClientRect().width || 600;
            startWidths = computeEffectiveColumnWidths(ncState.columnConfig.widths, visibleCols);

            resizer.classList.add('nc-col-resizing');
            document.body.style.cursor = 'col-resize';
            document.body.style.userSelect = 'none';

            window.addEventListener('mousemove', onMouseMove);
            window.addEventListener('mouseup', onMouseUp);
        };

        resizer.ondblclick = (e) => {
            e.preventDefault();
            e.stopPropagation();
            resetColumnWidths();
        };
    });
}

/**
 * Setup Header Right-Click Context Menu
 */
function setupHeaderContextMenu() {
    const headerMenu = document.getElementById('nc-header-context-menu');
    if (!headerMenu) return;

    ['left', 'right'].forEach(panelId => {
        const thead = document.querySelector(`#nc-${panelId}-table thead`);
        if (!thead) return;

        thead.oncontextmenu = (e) => {
            e.preventDefault();
            e.stopPropagation();
            hideContextMenu();

            setActivePanel(panelId);
            updateSortIndicators(panelId);

            headerMenu.style.display = 'block';
            headerMenu.style.visibility = 'hidden';

            const rect = headerMenu.getBoundingClientRect();
            const winW = window.innerWidth;
            const winH = window.innerHeight;

            let posX = e.clientX;
            let posY = e.clientY;
            if (posX + rect.width > winW - 8) {
                posX = Math.max(8, winW - rect.width - 8);
            }
            if (posY + rect.height > winH - 8) {
                posY = Math.max(8, winH - rect.height - 8);
            }

            headerMenu.style.left = `${posX}px`;
            headerMenu.style.top = `${posY}px`;
            headerMenu.style.visibility = 'visible';
        };
    });

    ['owner', 'ext', 'size', 'date'].forEach(col => {
        const chk = document.getElementById(`nc-col-chk-${col}`);
        if (!chk) return;
        chk.onchange = () => {
            ncState.columnConfig.visible[col] = chk.checked;
            applyColumnConfig();
            saveColumnConfig();
            renderTable('left');
            renderTable('right');
        };
    });

    // Support clicking anywhere on the item row to toggle checkbox
    document.querySelectorAll('.nc-col-toggle-item').forEach(item => {
        item.onclick = (e) => {
            const col = item.dataset.col;
            if (!col || col === 'name') return;
            const chk = document.getElementById(`nc-col-chk-${col}`);
            if (chk && e.target !== chk) {
                chk.checked = !chk.checked;
                chk.dispatchEvent(new Event('change'));
            }
        };
    });

    const sortItems = [
        { id: 'nc-sort-by-name', field: 'name' },
        { id: 'nc-sort-by-owner', field: 'owner' },
        { id: 'nc-sort-by-ext', field: 'ext' },
        { id: 'nc-sort-by-date', field: 'date' },
        { id: 'nc-sort-by-size', field: 'size' }
    ];

    sortItems.forEach(item => {
        const el = document.getElementById(item.id);
        if (el) {
            el.onclick = () => {
                setPanelSort(ncState.activePanelId, item.field);
                hideHeaderContextMenu();
            };
        }
    });

    const dirToggle = document.getElementById('nc-sort-toggle-dir');
    if (dirToggle) {
        dirToggle.onclick = () => {
            const panel = ncState.panels[ncState.activePanelId];
            panel.sortAsc = !panel.sortAsc;
            sortEntries(ncState.activePanelId);
            renderTable(ncState.activePanelId);
            updateSortIndicators(ncState.activePanelId);
            hideHeaderContextMenu();
        };
    }

    const resetBtn = document.getElementById('nc-col-reset-widths');
    if (resetBtn) {
        resetBtn.onclick = () => {
            resetColumnWidths();
            hideHeaderContextMenu();
        };
    }
}

/**
 * Pattern Selection (NC Clone +/- support)
 */
function promptSelectPattern(panelId, select) {
    const title = select ? t('nc_prompt_select_pattern', 'Dosya Seç (Desen)') : t('nc_prompt_deselect_pattern', 'Seçimi Kaldır (Desen)');
    const desc = t('nc_prompt_pattern_desc', 'Desen belirtin (ör. *.txt, *.jpg, dosya*):');
    const pattern = prompt(`${title}\n${desc}`, '*.*');
    if (!pattern) return;

    const panel = ncState.panels[panelId];
    const regexPattern = '^' + pattern
        .replace(/[.+^${}()|[\]\\]/g, '\\$&')
        .replace(/\*/g, '.*')
        .replace(/\?/g, '.') + '$';
    const regex = new RegExp(regexPattern, 'i');

    panel.filteredEntries.forEach(entry => {
        if (regex.test(entry.name)) {
            const key = getEntryKey(entry);
            if (select) {
                panel.selectedItems.add(key);
            } else {
                panel.selectedItems.delete(key);
            }
        }
    });
    renderTable(panelId);
}

/**
 * Keyboard Navigation Handler
 */
function isNCOverlayOpen() {
    const shown = (el) => Boolean(el && el.style.display && el.style.display !== 'none');
    // App dialogs (showAppAlert / showAppConfirm) and the share modal own Esc.
    if (shown(document.getElementById('app-dialog-modal')) || shown(document.getElementById('nc-share-modal'))) return true;
    if (shown(document.getElementById('nc-context-menu')) || shown(document.getElementById('nc-header-context-menu'))) return true;
    if (isQueueDrawerOpen()) return true;
    const modals = ['nc-help-modal', 'nc-view-modal', 'nc-edit-modal', 'nc-rename-modal', 'nc-mkdir-modal', 'nc-theme-modal', 'nc-remote-modal', 'nc-properties-modal', 'nc-ncshare-create-modal', 'nc-ncshare-monitor-modal'];
    return modals.some(id => shown(document.getElementById(id)));
}

function handleGlobalKeydown(e) {
    if (state.activeTab !== 'ncommander') return;

    // The search window owns the keyboard (its own F5/F6/F8, Enter, Esc).
    if (isSearchDialogOpen()) return;

    // The diff list confirm dialog owns the keyboard (its own Esc handler).
    if (document.querySelector('.nc-diff-dialog-overlay')) return;

    // The share dialog owns the keyboard while open (its own Esc handler closes it);
    // no NC shortcut (F-keys, Delete, Tab, Ctrl+A, quick search...) may fire behind it.
    const shareModalEl = document.getElementById('nc-share-modal');
    if (shareModalEl && shareModalEl.style.display && shareModalEl.style.display !== 'none') return;
    const ncshareCreateEl = document.getElementById('nc-ncshare-create-modal');
    if (ncshareCreateEl && ncshareCreateEl.style.display && ncshareCreateEl.style.display !== 'none' && e.key !== 'Escape') return;
    const ncshareMonitorEl = document.getElementById('nc-ncshare-monitor-modal');
    if (ncshareMonitorEl && ncshareMonitorEl.style.display && ncshareMonitorEl.style.display !== 'none' && e.key !== 'Escape') return;

    if (e.key === 'Escape') {
        // Esc cancels a running F9 compare unless it is closing something.
        if (ncState.isComparing && !isNCOverlayOpen()) {
            cancelRunningCompare();
        }
        hideContextMenu();
        hideHeaderContextMenu();
        if (isQueueDrawerOpen()) {
            closeQueueDrawer();
        }
        closeNCShareCreateModal();
        closeNCShareMonitorModal();
        const modals = ['nc-help-modal', 'nc-view-modal', 'nc-edit-modal', 'nc-rename-modal', 'nc-mkdir-modal', 'nc-theme-modal', 'nc-remote-modal', 'nc-properties-modal', 'nc-ncshare-create-modal', 'nc-ncshare-monitor-modal'];
        modals.forEach(mId => {
            const m = document.getElementById(mId);
            if (m && m.style.display !== 'none') {
                m.style.display = 'none';
            }
        });
        return;
    }

    // Ctrl + J or Alt + Q: Toggle Queue Drawer
    if (((e.ctrlKey || e.metaKey) && (e.key === 'j' || e.key === 'J' || e.code === 'KeyJ')) ||
        (e.altKey && (e.key === 'q' || e.key === 'Q' || e.code === 'KeyQ'))) {
        e.preventDefault();
        e.stopPropagation();
        toggleQueueDrawer();
        return;
    }

    // Alt + Enter (Item Properties Modal)
    if (e.altKey && (e.key === 'Enter' || e.code === 'Enter' || e.keyCode === 13)) {
        e.preventDefault();
        e.stopPropagation();
        openPropertiesModal();
        return;
    }

    // Alt + F7: file search from the active panel's folder (F7 stays MkDir)
    if (ncSearchShortcut(e)) {
        e.preventDefault();
        e.stopPropagation();
        if (!isNCOverlayOpen()) openSearchFromPanel(false);
        return;
    }

    const panelId = ncState.activePanelId;
    const panel = ncState.panels[panelId];

    // Detect F1 through F10 (support both e.key and e.code)
    let fMatch = null;
    if (e.key && /^F([1-9]|10)$/i.test(e.key)) {
        fMatch = e.key.toUpperCase();
    } else if (e.code && /^F([1-9]|10)$/i.test(e.code)) {
        fMatch = e.code.toUpperCase();
    }

    // Shift + F6 (Standard Norton Commander rename shortcut)
    if (e.shiftKey && (fMatch === 'F6' || e.key === 'F6' || e.code === 'F6')) {
        e.preventDefault();
        e.stopPropagation();
        openRenameModal();
        return;
    }

    // Shift + F8 (Permanent local delete shortcut)
    if (e.shiftKey && (fMatch === 'F8' || e.key === 'F8' || e.code === 'F8')) {
        e.preventDefault();
        e.stopPropagation();
        performDelete({ permanent: true });
        return;
    }

    // Ctrl + F3..F6 Sorting shortcuts
    if ((e.ctrlKey || e.metaKey) && fMatch) {
        e.preventDefault();
        e.stopPropagation();
        if (fMatch === 'F3') setPanelSort(panelId, 'name');
        else if (fMatch === 'F4') setPanelSort(panelId, 'ext');
        else if (fMatch === 'F5') setPanelSort(panelId, 'date');
        else if (fMatch === 'F6') setPanelSort(panelId, 'size');
        return;
    }

    // Intercept physical F1..F10 keys globally in NCommander
    if (fMatch) {
        e.preventDefault();
        e.stopPropagation();
        executeNCFunction(fMatch);
        return;
    }

    // Check if an interactive control (input, textarea, select, or editable element) is focused
    const activeEl = document.activeElement;
    const isEditing = activeEl && (
        activeEl.tagName === 'INPUT' || 
        activeEl.tagName === 'TEXTAREA' || 
        activeEl.tagName === 'SELECT' || 
        activeEl.isContentEditable
    );

    // Check if any modal or dialog is currently open or focused
    const activeModals = [
        'nc-help-modal', 'nc-view-modal', 'nc-edit-modal', 
        'nc-rename-modal', 'nc-mkdir-modal', 'nc-theme-modal', 
        'nc-remote-modal', 'nc-conflict-modal', 'nc-properties-modal',
        'nc-favorites-quickpick', 'nc-favorites-manage-modal', 'nc-fav-add-modal'
    ];
    const isInsideModal = Boolean(activeEl && activeEl.closest && activeEl.closest('.modal, .nc-modal, .modal-backdrop, .modal-dialog'));
    const isAnyModalOpen = isInsideModal || activeModals.some(mId => {
        const m = document.getElementById(mId);
        return m && m.style.display && m.style.display !== 'none';
    });

    if (isAnyModalOpen) {
        // When a modal is open, let native keyboard navigation (Tab, Shift+Tab, Arrows, typing) work seamlessly
        if (isEditing) {
            if (e.key === 'Enter' && activeEl.id === 'nc-rename-input') {
                submitRename();
            } else if (e.key === 'Enter' && activeEl.id === 'nc-mkdir-input') {
                submitMkDir();
            }
        }
        // Never allow modal keypresses to navigate or trigger actions in the background panel
        return;
    }

    if (isEditing) {
        return;
    }

    // Ctrl shortcuts
    if (e.ctrlKey || e.metaKey) {
        if (e.shiftKey && (e.key === 'a' || e.key === 'A')) {
            e.preventDefault();
            clearSelection(panelId);
            return;
        }
        if (e.shiftKey && (e.key === 'd' || e.key === 'D')) {
            e.preventDefault();
            promptAddFavorite(panelId);
            return;
        }
        if (e.key === 'a' || e.key === 'A') {
            e.preventDefault();
            selectAll(panelId);
            return;
        }
        if (e.key === 'd' || e.key === 'D') {
            e.preventDefault();
            openFavoritesQuickPick(panelId);
            return;
        }
    }

    // Shift + Arrow keys (Range selection)
    if (e.shiftKey && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
        e.preventDefault();
        const delta = e.key === 'ArrowDown' ? 1 : -1;
        const total = panel.filteredEntries.length;
        if (total === 0) return;

        let newIdx;
        let anchor;
        if (typeof panel.selectedIndex !== 'number' || panel.selectedIndex < 0) {
            newIdx = delta > 0 ? 0 : total - 1;
            anchor = newIdx;
            panel.lastAnchorIndex = anchor;
        } else {
            anchor = (typeof panel.lastAnchorIndex === 'number' && panel.lastAnchorIndex >= 0)
                ? panel.lastAnchorIndex
                : panel.selectedIndex;
            newIdx = panel.selectedIndex + delta;
            if (newIdx < 0) newIdx = 0;
            if (newIdx >= total) newIdx = total - 1;
        }

        panel.selectedIndex = newIdx;
        panel.selectedItems.clear();

        const start = Math.min(anchor, newIdx);
        const end = Math.max(anchor, newIdx);
        for (let i = start; i <= end; i++) {
            const ent = panel.filteredEntries[i];
            if (ent) panel.selectedItems.add(getEntryKey(ent));
        }

        syncRowSelectionUI(panelId);
        ensureRowVisible(panelId);
        return;
    }

    // Invert selection with Asterisk (*)
    if (e.key === '*' || e.code === 'NumpadMultiply') {
        e.preventDefault();
        invertSelection(panelId);
        return;
    }

    // Numpad +/- pattern selection
    if (e.code === 'NumpadAdd' || e.key === '+') {
        e.preventDefault();
        promptSelectPattern(panelId, true);
        return;
    }
    if (e.code === 'NumpadSubtract' || (e.key === '-' && !e.shiftKey)) {
        e.preventDefault();
        promptSelectPattern(panelId, false);
        return;
    }

    switch (e.key) {
        case 'Tab':
            e.preventDefault();
            setActivePanel(panelId === 'left' ? 'right' : 'left');
            break;
        case 'ArrowDown':
            e.preventDefault();
            moveCursor(panelId, 1);
            break;
        case 'ArrowUp':
            e.preventDefault();
            moveCursor(panelId, -1);
            break;
        case 'PageDown':
            e.preventDefault();
            moveCursor(panelId, 10);
            break;
        case 'PageUp':
            e.preventDefault();
            moveCursor(panelId, -10);
            break;
        case 'Home':
            e.preventDefault();
            setCursorIndex(panelId, 0);
            break;
        case 'End':
            e.preventDefault();
            setCursorIndex(panelId, ncState.panels[panelId].filteredEntries.length - 1);
            break;
        case 'Backspace':
            e.preventDefault();
            navigateUp(panelId);
            break;
        case 'Enter':
            e.preventDefault();
            const curEntry = panel.filteredEntries[panel.selectedIndex];
            if (curEntry) {
                openEntry(panelId, curEntry);
            }
            break;
        case ' ':
        case 'Insert':
            e.preventDefault();
            toggleItemSelection(panelId);
            break;
        case 'Delete':
            e.preventDefault();
            performDelete({ permanent: Boolean(e.shiftKey) });
            break;
    }
}

/**
 * Wails Events
 */
function setupWailsEventListeners() {
    let activeTransferFile = '';
    let chainJobStartedCount = 0;

    // Shared diff list: re-request the displayed directories' marks (and the
    // stale banner) on every DiffSet change; scan progress on the F9 button.
    onDiffChanged(() => { refreshAllDiffMarks(); });
    EventsOn('nc:diff_progress', onDiffCompareProgress);

    EventsOn('nc:queued', (data) => {
        if (data) {
            const qCount = Number(data.queued_jobs) || 0;
            if (!ncState.activeOpMeta) {
                ncState.activeOpMeta = {
                    opType: data.op_type || 'copy',
                    srcKind: ncState.panels.left.source,
                    tgtKind: ncState.panels.right.source,
                    workers: getWorkerCount(),
                    queuedJobs: qCount
                };
            } else {
                ncState.activeOpMeta.queuedJobs = qCount;
            }
            const tEl = document.getElementById('nc-op-title');
            if (tEl) {
                tEl.textContent = formatNCOperationTitle(ncState.activeOpMeta);
            }
            updateQueueBadges(qCount);
            refreshQueueDrawer();
        }
    });

    EventsOn('nc:job_completed', (data) => {
        if (data && data.halt_code && !data.stopped) {
            // Halted job with more jobs queued: never present it as completed;
            // the nc:job_halted alert already explained why it stopped.
            const fEl = document.getElementById('nc-op-current-filename');
            if (fEl) setNcStatusText(fEl, describeTransferFinish(data).fileText, true);
        }
        activeTransferFile = '';
        activeStreamBuffer.length = 0;
        activeStreamTotalFiles = 0;
        updateActiveLiveStreamView();
        ['left', 'right'].forEach(pId => {
            loadPanel(pId, ncState.panels[pId].currentPath, true);
        });
        refreshQueueDrawer();
    });

    EventsOn('nc:start', (data) => {
        activeTransferFile = '';
        activeStreamBuffer.length = 0;
        activeStreamTotalFiles = (data && data.total_files) || 0;
        if (data) {
            if (data.job_id) {
                ncState.activeJobId = data.job_id;
                clearPreviewCache(data.job_id);
            }
            chainJobStartedCount++;
            showOperationProgress(
                data.op_type,
                data.src_kind,
                data.tgt_kind,
                data.worker_count,
                data.total_files,
                data.queued_jobs || 0
            );
            if (data.queued_jobs !== undefined) {
                updateQueueBadges(data.queued_jobs);
            }
            updateActiveLiveStreamView();
            refreshQueueDrawer();
            if (chainJobStartedCount > 1) {
                ['left', 'right'].forEach(pId => {
                    loadPanel(pId, ncState.panels[pId].currentPath, true);
                });
            }
        }
    });

    EventsOn('nc:scan_progress', (data) => {
        if (data && data.current_folder) {
            const folderName = data.current_folder.replace(/\\/g, '/').split('/').filter(Boolean).pop() || data.current_folder;
            const exists = activeStreamBuffer.some(it => it.path === data.current_folder);
            if (!exists && activeStreamBuffer.length < 50) {
                activeStreamBuffer.push({
                    path: data.current_folder,
                    name: folderName,
                    is_dir: true
                });
                updateActiveLiveStreamView();
            }
        }
        const fEl = document.getElementById('nc-op-current-filename');
        if (fEl && data) {
            // Avoid flickering: only show scanning folder if no file is currently transferring
            if (!activeTransferFile && !ncRun.stopping) {
                const found = data.found_files || 0;
                const bytesFmt = formatBytes(data.found_bytes || 0);
                const scanPrefix = `🔍 ${t('progress_processing', 'Taranıyor')}:`;
                const scanSuffix = `(${found} ${t('nc_op_file', 'dosya')}, ${bytesFmt})`;
                setProgressFileText(fEl, data.current_folder || '', scanPrefix, scanSuffix);
            }
        }
    });

    EventsOn('nc:progress', (p) => {
        if (p) {
            if (p.active_job_id) {
                ncState.activeJobId = p.active_job_id;
            }
            if (p.total_files) activeStreamTotalFiles = p.total_files;
            if (p.total && !activeStreamTotalFiles) activeStreamTotalFiles = p.total;
            if (p.current_file) {
                const fileName = p.current_file.replace(/\\/g, '/').split('/').filter(Boolean).pop() || p.current_file;
                const exists = activeStreamBuffer.some(it => it.path === p.current_file);
                if (!exists && activeStreamBuffer.length < 50) {
                    activeStreamBuffer.push({
                        path: p.current_file,
                        name: fileName,
                        is_dir: false
                    });
                    updateActiveLiveStreamView();
                }
            }
            activeTransferFile = p.current_file || '';
            updateOperationProgress(p);
        }
    });

    EventsOn('nc:transfer_progress', (p) => {
        if (p) {
            if (p.active_job_id) {
                ncState.activeJobId = p.active_job_id;
            }
            if (p.total_files) activeStreamTotalFiles = p.total_files;
            if (p.total && !activeStreamTotalFiles) activeStreamTotalFiles = p.total;
            if (p.current_file) {
                const fileName = p.current_file.replace(/\\/g, '/').split('/').filter(Boolean).pop() || p.current_file;
                const exists = activeStreamBuffer.some(it => it.path === p.current_file);
                if (!exists && activeStreamBuffer.length < 50) {
                    activeStreamBuffer.push({
                        path: p.current_file,
                        name: fileName,
                        is_dir: false
                    });
                    updateActiveLiveStreamView();
                }
            }
            activeTransferFile = p.current_file || '';
            updateOperationProgress(p);
        }
    });

    EventsOn('nc:circuit_breaker', (cbData) => {
        handleCircuitBreakerEvent(cbData);
        // WP10: the breaker may just have hidden the banner while a Google
        // rate-limit notice is still active: show it again.
        renderDriveThrottleNotice();
    });

    EventsOn('drive:throttle', (thData) => {
        handleDriveThrottleEvent(thData);
    });

    EventsOn('nc:job_halted', (haltData) => {
        handleJobHaltedEvent(haltData);
    });

    EventsOn('nc:quota_resume_due', (jobs) => {
        handleQuotaResumeDue(jobs);
    });

    EventsOn('nc:unrecovered_jobs', (jobs) => {
        if (Array.isArray(jobs) && jobs.length > 0) {
            const recoveryCard = document.getElementById('nc-recovery-card');
            const recoveryCount = document.getElementById('nc-recovery-count');
            if (recoveryCount) recoveryCount.textContent = jobs.length;
            if (recoveryCard) recoveryCard.style.display = 'flex';
            updateQueueBadges(jobs.length);
            refreshQueueDrawer();
        }
    });

    EventsOn('nc:finished', (finishData) => {
        activeTransferFile = '';
        chainJobStartedCount = 0;
        activeStreamBuffer.length = 0;
        activeStreamTotalFiles = 0;
        updateActiveLiveStreamView();
        handleCircuitBreakerEvent({ state: 'CLOSED' });
        onTransferFinished(finishData);
        refreshQueueDrawer();
    });

    EventsOn('nc:completed', (d) => {
        activeTransferFile = '';
        chainJobStartedCount = 0;
        activeStreamBuffer.length = 0;
        activeStreamTotalFiles = 0;
        updateActiveLiveStreamView();
        handleCircuitBreakerEvent({ state: 'CLOSED' });
        onTransferFinished(d);
        refreshQueueDrawer();
    });

    EventsOn('nc:share-activity', (data) => {
        handleNCShareActivityEvent(data);
    });

    EventsOn('nc:shares-changed', () => {
        updateNCShareGlobalPill();
        ['left', 'right'].forEach((pid) => {
            const p = ncState.panels[pid];
            if (p && p.source === 'local') {
                loadPanel(pid, p.currentPath, true);
            }
        });
    });

    EventsOn('nc:delete-progress', (ev) => {
        if (!ev) return;
        if (ev.phase === 'done' || ev.phase === 'cancelled' || ev.phase === 'error') {
            hideDeletePill();
            return;
        }
        if (!ncState.isDeleting) return;
        const name = ev.item_name || deleteOpUiState.label || '...';
        const count = Number(ev.deleted_count) || 0;
        scheduleDeletePill(ev.phase || 'deleting', name, count);
    });
}

// Backend (Go) type labels and drive names are produced in Turkish; translate them for display.
const TYPE_LABEL_KEYS = {
    'Dosya Klasörü': 'ftype_folder', 'Dosya': 'ftype_file', 'Klasör': 'nc_type_folder',
    'Google Drive Klasörü': 'ftype_gdrive_folder', 'Google Drive Sanal Klasörü': 'ftype_gdrive_virtual',
    'Çoklu Seçim': 'ftype_multi', 'FTP Klasörü': 'ftype_ftp_folder', 'SFTP Klasörü': 'ftype_sftp_folder',
    'Arşiv Klasörü': 'ftype_archive_folder', 'Yerel Disk': 'nc_local_disk', 'Kullanıcı Alanı': 'ftype_user_area',
    'Sistem Kökü': 'ftype_system_root', 'Harici / Bağlı Disk': 'ftype_external_disk',
    'Metin Belgesi': 'ftype_txt', 'ZIP Arşivi': 'ftype_zip', 'RAR Arşivi': 'ftype_rar', '7-Zip Arşivi': 'ftype_7z',
    'Sıkıştırılmış Arşiv': 'ftype_compressed', 'Adobe Acrobat Belgesi': 'ftype_pdf',
    'Microsoft Word Belgesi': 'ftype_word', 'Microsoft Excel Çalışma Sayfası': 'ftype_excel',
    'Microsoft PowerPoint Sunusu': 'ftype_ppt', 'PNG Resmi': 'ftype_png', 'JPEG Resmi': 'ftype_jpeg',
    'GIF Resmi': 'ftype_gif', 'WebP Resmi': 'ftype_webp', 'SVG Vektör Grafiği': 'ftype_svg',
    'Bitmap Resmi': 'ftype_bmp', 'MP3 Ses Dosyası': 'ftype_mp3', 'Ses Dosyası': 'ftype_audio',
    'Video Dosyası': 'ftype_video', 'Uygulama': 'ftype_exe', 'Dinamik Bağlantı Kitaplığı': 'ftype_dll',
    'Disk Görüntüsü': 'ftype_iso', 'JSON Kaynak Dosyası': 'ftype_json', 'XML Belgesi': 'ftype_xml',
    'HTML Belgesi': 'ftype_html', 'CSS Stil Sayfası': 'ftype_css', 'JavaScript Dosyası': 'ftype_js',
    'TypeScript Dosyası': 'ftype_ts', 'Go Kaynak Dosyası': 'ftype_go', 'Python Kaynak Dosyası': 'ftype_py',
    'Kabuk Betiği': 'ftype_sh', 'Windows Komut Dosyası': 'ftype_bat'
};

export function localizeTypeLabel(label) {
    if (!label) return label;
    const m = /^(.*?)(\s*\(\.[^()]+\))?$/.exec(String(label));
    const base = m[1];
    const suffix = m[2] || '';
    if (TYPE_LABEL_KEYS[base]) return t(TYPE_LABEL_KEYS[base], base) + suffix;
    const generic = /^(\S+) Dosyası$/.exec(base);
    if (generic) return tf('ftype_generic', '{ext} Dosyası', { ext: generic[1] }) + suffix;
    return label;
}

export function localizeDriveName(name) {
    if (!name) return name;
    if (name === 'Kök Dizin (/)') return `${t('drv_root_dir', 'Kök Dizin')} (/)`;
    let m = /^Ev Dizini \((.*)\)$/.exec(name);
    if (m) return tf('drv_home_dir', 'Ev Dizini ({name})', { name: m[1] });
    m = /^(.*) \(Bağlı Disk\)$/.exec(name);
    if (m) return tf('drv_mounted_disk', '{name} (Bağlı Disk)', { name: m[1] });
    return name;
}

function localizeConflictPolicy(policy) {
    return t(`conflict_short_${policy || 'smart_skip'}`, formatConflictPolicy(policy));
}

function getFileIcon(ext) {
    if (!ext) return '📄';
    const lower = ext.toLowerCase();
    if (['.jpg', '.jpeg', '.png', '.gif', '.bmp', '.webp', '.svg'].includes(lower)) return '🖼️';
    if (['.mp4', '.mkv', '.avi', '.mov'].includes(lower)) return '🎬';
    if (['.mp3', '.wav', '.flac', '.ogg'].includes(lower)) return '🎵';
    if (['.zip', '.rar', '.7z', '.tar', '.gz'].includes(lower)) return '📦';
    if (['.pdf'].includes(lower)) return '📕';
    if (['.doc', '.docx'].includes(lower)) return '📝';
    if (['.xls', '.xlsx'].includes(lower)) return '📊';
    if (['.txt', '.md', '.log', '.json', '.xml', '.html', '.css', '.js', '.go', '.cs'].includes(lower)) return '📄';
    return '📄';
}

function escapeHtml(str) {
    if (!str) return '';
    return String(str)
        .replace(/&/g, '&amp;')
        .replace(/</g, '&lt;')
        .replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;');
}

function formatBytes(bytes) {
    if (bytes <= 0) return '0 B';
    const k = 1024;
    const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
    const i = Math.floor(Math.log(bytes) / Math.log(k));
    return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i];
}

/* =========================================================================
   NCOMMANDER FAVORITES (BOOKMARKS / DIRECTORY HOTLIST) - SHARED SINGLE LIST
   ========================================================================= */

let activeQpPanelId = 'left';
let qpSelectedIndex = 0;
let currentAddFavPanelId = 'left';
let currentAddFavTarget = null;

/**
 * Retrieve saved shared favorites. Migrates old left/right panel favorites if existing.
 */
export function getFavorites() {
    try {
        const raw = localStorage.getItem('nc_favorites');
        if (raw) {
            const parsed = JSON.parse(raw);
            if (Array.isArray(parsed)) {
                let modified = false;
                parsed.forEach((item, idx) => {
                    if (!item.id) {
                        item.id = 'fav_' + (item.addedAt || Date.now()) + '_' + idx + '_' + Math.random().toString(36).substring(2, 7);
                        modified = true;
                    }
                    if (item.hitCount === undefined && item.useCount !== undefined) {
                        item.hitCount = item.useCount;
                        modified = true;
                    }
                    if (item.lastUsedAt === undefined && item.lastUsed !== undefined) {
                        item.lastUsedAt = item.lastUsed;
                        modified = true;
                    }
                });
                if (modified) {
                    localStorage.setItem('nc_favorites', JSON.stringify(parsed));
                }
                return parsed;
            }
        }

        // Migration from previous separate panel favorites
        const leftRaw = localStorage.getItem('nc_favorites_left');
        const rightRaw = localStorage.getItem('nc_favorites_right');
        const combined = [];
        const seen = new Set();

        const addItems = (rawStr) => {
            if (!rawStr) return;
            try {
                const list = JSON.parse(rawStr);
                if (Array.isArray(list)) {
                    list.forEach((item, idx) => {
                        const key = `${item.source || 'local'}:${item.path}`;
                        if (!seen.has(key)) {
                            seen.add(key);
                            if (!item.id) {
                                item.id = 'fav_' + Date.now() + '_' + idx + '_' + Math.random().toString(36).substring(2, 7);
                            }
                            combined.push(item);
                        }
                    });
                }
            } catch (_) {}
        };

        addItems(leftRaw);
        addItems(rightRaw);

        if (combined.length > 0) {
            localStorage.setItem('nc_favorites', JSON.stringify(combined));
            return combined;
        }

        return [];
    } catch (e) {
        console.error('[NCommander] getFavorites error:', e);
        return [];
    }
}

/**
 * Save shared favorites list
 */
export function saveFavorites(favorites) {
    try {
        localStorage.setItem('nc_favorites', JSON.stringify(favorites || []));
        syncFavoritesToFile();
    } catch (e) {
        console.error('[NCommander] saveFavorites error:', e);
    }
}

/**
 * Persist favorites to favorites.json in application working directory
 */
export async function syncFavoritesToFile() {
    try {
        if (!window.go?.main?.App?.SaveFavorites) return;
        const ncFavs = getFavorites();
        let compareFavs = [];
        try {
            const rawComp = localStorage.getItem('compare_favorite_pairs');
            if (rawComp) {
                const list = JSON.parse(rawComp);
                if (Array.isArray(list)) {
                    compareFavs = list.map(compareFavoriteToDisk);
                }
            }
        } catch (_) {}

        await window.go.main.App.SaveFavorites({
            nc_favorites: ncFavs || [],
            compare_favorites: compareFavs || []
        });
    } catch (e) {
        console.error('[Favorites] Failed to sync favorites to file:', e);
    }
}
if (typeof window !== 'undefined') {
    window.ncSyncFavoritesToFile = syncFavoritesToFile;
}

/**
 * Load favorites from favorites.json in working directory on app startup
 */
export async function initFavoritesFromFile() {
    try {
        if (!window.go?.main?.App?.GetFavorites) return;
        const diskData = await window.go.main.App.GetFavorites();
        
        const hasDiskNC = Array.isArray(diskData?.nc_favorites) && diskData.nc_favorites.length > 0;
        const hasDiskCompare = Array.isArray(diskData?.compare_favorites) && diskData.compare_favorites.length > 0;

        if (hasDiskNC) {
            diskData.nc_favorites.forEach((item, idx) => {
                if (!item.id) {
                    item.id = 'fav_' + (item.addedAt || Date.now()) + '_' + idx + '_' + Math.random().toString(36).substring(2, 7);
                }
                if (item.hitCount === undefined && item.useCount !== undefined) {
                    item.hitCount = item.useCount;
                }
                if (item.lastUsedAt === undefined && item.lastUsed !== undefined) {
                    item.lastUsedAt = item.lastUsed;
                }
            });
            localStorage.setItem('nc_favorites', JSON.stringify(diskData.nc_favorites));
        }
        if (hasDiskCompare) {
            diskData.compare_favorites.forEach((item, idx) => {
                if (!item.id) {
                    item.id = 'fav_comp_' + (item.createdAt || Date.now()) + '_' + idx + '_' + Math.random().toString(36).substring(2, 7);
                }
                if (!item.drivePath && item.driveFolderName) item.drivePath = item.driveFolderName;
                if (!item.driveID && item.driveFolderId) item.driveID = item.driveFolderId;
            });
            localStorage.setItem('compare_favorite_pairs', JSON.stringify(diskData.compare_favorites));
        }

        // Automatic migration: If disk has nothing yet but localStorage has favorites, write them to disk
        if (!hasDiskNC && !hasDiskCompare) {
            syncFavoritesToFile();
        }
    } catch (e) {
        console.error('[Favorites] Failed to load favorites from file:', e);
    }
}

// Backward-compat aliases
export const getPanelFavorites = () => getFavorites();
export const savePanelFavorites = (_, favs) => saveFavorites(favs);

/**
 * Sort favorites according to user specification:
 * "Favoriler en son giren en alta yerleşsin, ama zamanla en çok kullanılan yukarıya tırmansın."
 * 1. Higher hitCount comes first (frequently used climbs to top)
 * 2. When hitCount is 0 (never used yet): sort by addedAt ASCENDING so newest stays at bottom
 * 3. When hitCount > 0 and equal: sort by lastUsedAt DESCENDING (most recently used higher)
 */
export function sortFavorites(favList) {
    if (!Array.isArray(favList)) return [];
    return [...favList].sort((a, b) => {
        const hitA = Number(a.hitCount) || 0;
        const hitB = Number(b.hitCount) || 0;
        if (hitB !== hitA) {
            return hitB - hitA;
        }
        if (hitA === 0) {
            // Unused favorites: oldest on top, newest at bottom
            return (Number(a.addedAt) || 0) - (Number(b.addedAt) || 0);
        }
        return (Number(b.lastUsedAt) || 0) - (Number(a.lastUsedAt) || 0);
    });
}

function getDefaultFavoriteTitle(path, source) {
    if (!path || path === '/' || path === '\\') {
        if (source === 'gdrive' || source?.startsWith('gdrive:')) return 'Google Drive Kök';
        if (source?.startsWith('dropbox:')) return 'Dropbox Kök';
        if (source === 'local') return 'Kök Dizin';
        return 'Uzak Sunucu Kök';
    }
    const clean = path.replace(/[\\/]+$/, '');
    const parts = clean.split(/[\\/]/);
    return parts[parts.length - 1] || path;
}

function getSourceBadgeLabel(source) {
    if (!source || source === 'local') return '💻 LOKAL';
    if (source === 'gdrive' || source.startsWith('gdrive:')) return getProviderMeta('gdrive').name;
    if (source === 'dropbox' || source.startsWith('dropbox:')) return getProviderMeta('dropbox').name;
    const profile = (ncState.remoteProfiles || []).find(p => p.id === source);
    if (profile) {
        if (isGDriveLinkProfile(profile)) return '🔗 DRIVE-LINK';
        const proto = (profile.protocol || 'ftp').toUpperCase();
        return `${proto === 'SFTP' ? '🔐' : '🌐'} ${proto}`;
    }
    return '🌐 UZAK';
}

/**
 * Prompt to add current folder or selected directory to shared favorites
 */
export function promptAddFavorite(panelId) {
    const targetPanelId = panelId || ncState.activePanelId || 'left';
    currentAddFavPanelId = targetPanelId;
    const panel = ncState.panels[targetPanelId];
    if (!panel) return;

    // Always add active directory of the panel (not the hovered/selected item)
    const targetPath = panel.currentPath || '/';
    const defaultTitle = getDefaultFavoriteTitle(targetPath, panel.source);

    currentAddFavTarget = {
        path: targetPath,
        source: panel.source || 'local',
        title: defaultTitle
    };

    const modal = document.getElementById('nc-fav-add-modal');
    const badgeEl = document.getElementById('nc-fav-add-source-badge');
    const pathEl = document.getElementById('nc-fav-add-path-preview');
    const titleInp = document.getElementById('nc-fav-add-title-input');

    if (badgeEl) badgeEl.textContent = getSourceBadgeLabel(panel.source);
    if (pathEl) pathEl.textContent = targetPath;
    if (titleInp) {
        titleInp.value = defaultTitle;
    }

    if (modal) {
        modal.style.display = 'flex';
        setTimeout(() => {
            titleInp?.focus();
            titleInp?.select();
        }, 50);
    }
}

/**
 * Confirm and save favorite from prompt modal into shared favorites
 */
export function confirmAddFavorite() {
    if (!currentAddFavTarget) return;
    const titleInp = document.getElementById('nc-fav-add-title-input');
    const customTitle = titleInp ? titleInp.value.trim() : '';
    const finalTitle = customTitle || currentAddFavTarget.title || getDefaultFavoriteTitle(currentAddFavTarget.path, currentAddFavTarget.source);

    const favs = getFavorites();
    const existingIdx = favs.findIndex(f => f.path === currentAddFavTarget.path && f.source === currentAddFavTarget.source);

    if (existingIdx >= 0) {
        favs[existingIdx].title = finalTitle;
    } else {
        favs.push({
            id: 'fav_' + Date.now() + '_' + Math.random().toString(36).substring(2, 7),
            title: finalTitle,
            path: currentAddFavTarget.path,
            source: currentAddFavTarget.source,
            addedAt: Date.now(),
            hitCount: 0,
            lastUsedAt: null
        });
    }

    saveFavorites(favs);
    closeAddFavoriteModal();

    // If QuickPick or Manage modal is open, refresh it
    renderQuickPickList();
    renderManageFavoritesList();
}

export function closeAddFavoriteModal() {
    const modal = document.getElementById('nc-fav-add-modal');
    if (modal) modal.style.display = 'none';
    currentAddFavTarget = null;
}

/**
 * Open a favorite in the active/target panel
 */
export async function openFavorite(panelId, fav) {
    const targetPanelId = panelId || ncState.activePanelId || 'left';
    if (!fav || !targetPanelId) return;

    setActivePanel(targetPanelId);

    // Increment hit counter and record usage timestamp
    const favs = getFavorites();
    const item = favs.find(f => (fav.id && f.id === fav.id) || (f.path === fav.path && f.source === fav.source));
    if (item) {
        item.hitCount = (Number(item.hitCount) || 0) + 1;
        item.lastUsedAt = Date.now();
        saveFavorites(favs);
    }

    // Switch source if different
    let targetSource = fav.source || 'local';
    if (targetSource === 'gdrive' && ncState.gdriveAccounts && ncState.gdriveAccounts.length > 0) {
        const defAcc = ncState.gdriveAccounts.find(a => a.is_default) || ncState.gdriveAccounts[0];
        targetSource = `gdrive:${defAcc.id}`;
    }

    if (ncState.panels[targetPanelId].source !== targetSource) {
        ncState.panels[targetPanelId].source = targetSource;
        const sel = document.getElementById(`nc-${targetPanelId}-source-select`);
        if (sel) {
            const hasOpt = Array.from(sel.options).some(o => o.value === targetSource);
            if (hasOpt) {
                sel.value = targetSource;
            } else {
                updateSourceSelects();
                sel.value = targetSource;
            }
        }
    }

    // Close any open menus/modals first
    hideContextMenu();
    closeFavoritesQuickPick();
    closeFavoritesManageModal();

    // Load directory in the target panel
    await loadPanel(targetPanelId, fav.path);
}

/**
 * Render context menu submenu for favorites (shared list, loads into right-clicked panel)
 */
export function renderFavoritesSubmenu(panelId) {
    const targetPanelId = panelId || ncState.activePanelId || 'left';
    const submenu = document.getElementById('nc-ctx-favorites-submenu');
    if (!submenu) return;

    const rawFavs = getFavorites();
    const sorted = sortFavorites(rawFavs);

    let html = '';
    if (sorted.length === 0) {
        html += `<div class="context-menu-item" style="opacity: 0.7; cursor: default;">
            <span data-i18n="nc_fav_empty">${t('nc_fav_empty', '(Henüz favori eklenmedi)')}</span>
        </div>`;
    } else {
        sorted.forEach(fav => {
            const badge = getSourceBadgeLabel(fav.source);
            html += `
                <div class="context-menu-item nc-fav-ctx-item" data-favid="${escapeHtml(fav.id)}" title="${escapeHtml(fav.path)}">
                    <span style="overflow: hidden; text-overflow: ellipsis; white-space: nowrap; max-width: 220px;">
                        ⭐ ${escapeHtml(fav.title)}
                    </span>
                    <span class="nc-fav-source-tag">${escapeHtml(badge)}</span>
                </div>
            `;
        });
    }

    html += `
        <div class="context-menu-separator"></div>
        <div class="context-menu-item" id="nc-fav-ctx-manage">
            <span data-i18n="nc_fav_manage">${t('nc_fav_manage', '⚙️ Favorileri Düzenle...')}</span>
        </div>
    `;

    submenu.innerHTML = html;

    // Attach click listeners to submenu items
    submenu.querySelectorAll('.nc-fav-ctx-item').forEach(el => {
        el.addEventListener('click', (e) => {
            e.stopPropagation();
            hideContextMenu();
            const favId = el.getAttribute('data-favid');
            const targetPath = el.getAttribute('title');
            const targetFav = rawFavs.find(f => f.id === favId) || sorted.find(f => f.id === favId) || rawFavs.find(f => f.path === targetPath);
            if (targetFav) {
                openFavorite(targetPanelId, targetFav);
            }
        });
    });

    submenu.querySelector('#nc-fav-ctx-manage')?.addEventListener('click', (e) => {
        e.stopPropagation();
        hideContextMenu();
        openFavoritesManageModal();
    });
}

/**
 * Quick-Pick Dropdown / Modal (Unified Ctrl+D for both panels)
 */
export function openFavoritesQuickPick(panelId) {
    const targetPanelId = panelId || ncState.activePanelId || 'left';
    activeQpPanelId = targetPanelId;
    setActivePanel(targetPanelId);

    const modal = document.getElementById('nc-favorites-quickpick');
    if (!modal) return;

    const titleEl = document.getElementById('nc-fav-qp-panel-title');
    const shortcutEl = document.getElementById('nc-fav-qp-shortcut');
    const searchInp = document.getElementById('nc-fav-qp-search');

    if (titleEl) {
        const panelName = targetPanelId === 'left' ? t('nc_fav_tab_left', 'Sol Panel') : t('nc_fav_tab_right', 'Sağ Panel');
        titleEl.textContent = `${t('nc_ctx_favorites', '⭐ Favoriler')} (${panelName})`;
    }
    if (shortcutEl) {
        shortcutEl.textContent = 'Ctrl+D';
    }
    if (searchInp) {
        searchInp.value = '';
    }

    qpSelectedIndex = 0;
    renderQuickPickList();

    modal.style.display = 'flex';
    setTimeout(() => {
        searchInp?.focus();
    }, 50);
}

export function closeFavoritesQuickPick() {
    const modal = document.getElementById('nc-favorites-quickpick');
    if (modal) modal.style.display = 'none';
}

function renderQuickPickList() {
    const listEl = document.getElementById('nc-fav-qp-list');
    if (!listEl) return;

    const searchInp = document.getElementById('nc-fav-qp-search');
    const query = (searchInp?.value || '').trim().toLowerCase();

    const rawFavs = getFavorites();
    let favs = sortFavorites(rawFavs);

    if (query) {
        favs = favs.filter(f =>
            (f.title && f.title.toLowerCase().includes(query)) ||
            (f.path && f.path.toLowerCase().includes(query))
        );
    }

    if (favs.length === 0) {
        listEl.innerHTML = `
            <div style="text-align: center; padding: 24px 10px; color: var(--text-muted); font-size: 13px;">
                ${query ? 'Eşleşen favori bulunamadı.' : t('nc_fav_empty', '(Henüz favori eklenmedi)')}
            </div>
        `;
        qpSelectedIndex = 0;
        return;
    }

    if (qpSelectedIndex >= favs.length) qpSelectedIndex = favs.length - 1;
    if (qpSelectedIndex < 0) qpSelectedIndex = 0;

    let html = '';
    favs.forEach((fav, idx) => {
        const isAct = idx === qpSelectedIndex ? 'active' : '';
        const badge = getSourceBadgeLabel(fav.source);
        html += `
            <div class="nc-fav-qp-item ${isAct}" data-index="${idx}" data-favid="${escapeHtml(fav.id)}">
                <div class="nc-fav-qp-item-main">
                    <div class="nc-fav-qp-item-title">
                        <span>⭐</span>
                        <span>${escapeHtml(fav.title)}</span>
                    </div>
                    <div class="nc-fav-qp-item-path">${escapeHtml(fav.path)}</div>
                </div>
                <div class="nc-fav-qp-meta">
                    <span class="nc-fav-source-tag">${escapeHtml(badge)}</span>
                </div>
            </div>
        `;
    });

    listEl.innerHTML = html;

    listEl.querySelectorAll('.nc-fav-qp-item').forEach(el => {
        el.addEventListener('click', () => {
            const favId = el.getAttribute('data-favid');
            const idxStr = el.getAttribute('data-index');
            const idx = parseInt(idxStr, 10);
            let targetFav = null;
            if (favId && favId !== 'undefined') {
                targetFav = rawFavs.find(f => f.id === favId) || favs.find(f => f.id === favId);
            }
            if (!targetFav && !isNaN(idx) && favs[idx]) {
                targetFav = favs[idx];
            }
            if (targetFav) {
                openFavorite(activeQpPanelId, targetFav);
            }
        });
        el.addEventListener('mouseenter', () => {
            const idx = parseInt(el.getAttribute('data-index'), 10);
            if (!isNaN(idx)) {
                qpSelectedIndex = idx;
                updateQuickPickActiveItem();
            }
        });
    });

    scrollActiveQuickPickItemIntoView();
}

function updateQuickPickActiveItem() {
    const listEl = document.getElementById('nc-fav-qp-list');
    if (!listEl) return;
    const items = listEl.querySelectorAll('.nc-fav-qp-item');
    items.forEach((item, idx) => {
        if (idx === qpSelectedIndex) {
            item.classList.add('active');
        } else {
            item.classList.remove('active');
        }
    });
}

function scrollActiveQuickPickItemIntoView() {
    const listEl = document.getElementById('nc-fav-qp-list');
    if (!listEl) return;
    const activeEl = listEl.querySelector('.nc-fav-qp-item.active');
    if (activeEl) {
        activeEl.scrollIntoView({ block: 'nearest' });
    }
}

/**
 * Manage Favorites Modal (Unified Single List)
 */
export function openFavoritesManageModal() {
    const modal = document.getElementById('nc-favorites-manage-modal');
    if (!modal) return;

    renderManageFavoritesList();
    modal.style.display = 'flex';
}

export function closeFavoritesManageModal() {
    const modal = document.getElementById('nc-favorites-manage-modal');
    if (modal) modal.style.display = 'none';
}

function renderManageFavoritesList() {
    const listEl = document.getElementById('nc-fav-manage-list');
    const emptyEl = document.getElementById('nc-fav-manage-empty');
    if (!listEl || !emptyEl) return;

    const rawFavs = getFavorites();
    const sorted = sortFavorites(rawFavs);

    if (sorted.length === 0) {
        listEl.innerHTML = '';
        emptyEl.style.display = 'block';
        return;
    }

    emptyEl.style.display = 'none';
    let html = '';

    sorted.forEach((fav) => {
        const badge = getSourceBadgeLabel(fav.source);
        const hits = Number(fav.hitCount) || 0;
        html += `
            <div class="nc-fav-manage-row" data-favid="${escapeHtml(fav.id)}">
                <div class="nc-fav-manage-row-info">
                    <div style="display: flex; align-items: center; gap: 8px;">
                        <input type="text" class="nc-fav-manage-row-alias-input" value="${escapeHtml(fav.title)}" title="İsmi değiştirmek için yazın" />
                        <span class="nc-fav-source-tag">${escapeHtml(badge)}</span>
                        <span style="font-size: 11.5px; color: var(--text-muted);">${hits} ${t('nc_fav_hits', 'kullanım')}</span>
                    </div>
                    <div class="nc-fav-manage-row-path" title="${escapeHtml(fav.path)}">${escapeHtml(fav.path)}</div>
                </div>
                <div style="display: flex; align-items: center; gap: 6px;">
                    <button class="btn btn-sm btn-outline btn-nc-fav-open" title="Aktif panele git">📂</button>
                    <button class="btn btn-sm btn-danger btn-nc-fav-delete" title="Favoriyi Sil">🗑️</button>
                </div>
            </div>
        `;
    });

    listEl.innerHTML = html;

    // Attach listeners
    listEl.querySelectorAll('.nc-fav-manage-row').forEach(row => {
        const favId = row.getAttribute('data-favid');
        const input = row.querySelector('.nc-fav-manage-row-alias-input');
        const btnOpen = row.querySelector('.btn-nc-fav-open');
        const btnDelete = row.querySelector('.btn-nc-fav-delete');

        input?.addEventListener('change', () => {
            const newTitle = input.value.trim();
            if (newTitle) {
                const favs = getFavorites();
                const item = favs.find(f => f.id === favId);
                if (item) {
                    item.title = newTitle;
                    saveFavorites(favs);
                }
            }
        });

        btnOpen?.addEventListener('click', () => {
            const favs = getFavorites();
            const targetFav = favs.find(f => f.id === favId) || sorted.find(f => f.id === favId);
            if (targetFav) {
                openFavorite(ncState.activePanelId, targetFav);
            }
        });

        btnDelete?.addEventListener('click', async () => {
            const confirmed = await showAppConfirm(
                t('nc_fav_delete_confirm', 'Bu favoriyi kaldırmak istediğinize emin misiniz?'),
                t('btn_delete', 'Sil')
            );
            if (!confirmed) return;
            const targetFav = sorted.find(f => f && f.id === favId);
            let favs = getFavorites();
            favs = favs.filter(f => f && f.id !== favId && !(targetFav && !f.id && f.path === targetFav.path));
            saveFavorites(favs);
            renderManageFavoritesList();
        });
    });
}
