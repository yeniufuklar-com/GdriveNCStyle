// frontend/src/modules/tabNCommander.js
// NCommander: Dual-Panel Norton Commander Module for GDriveAynalama

import { EventsOn } from '../../wailsjs/runtime/runtime';
import { showAppAlert, showAppConfirm } from './dialogs.js';
import { state } from './state.js';
import { t } from './i18n.js';

// Safe wrapper for Wails App methods
const callApp = (method, ...args) => {
    if (window?.go?.main?.App?.[method]) {
        return window.go.main.App[method](...args);
    }
    return Promise.reject(new Error(`Wails metodu bulunamadı: ${method}`));
};

export const ncState = {
    activePanelId: 'left',
    theme: 'retro',
    currentTheme: null,
    themeSlots: [null, null, null, null, null],
    isBusy: false,
    drives: [],
    panels: {
        left: {
            id: 'left',
            source: 'local',
            currentPath: '',
            entries: [],
            filteredEntries: [],
            selectedIndex: 0,
            lastAnchorIndex: 0,
            selectedItems: new Set(), // Set of full_path
            sortField: 'name',
            sortAsc: true,
            filterText: '',
            isLoading: false
        },
        right: {
            id: 'right',
            source: 'gdrive',
            currentPath: '/',
            entries: [],
            filteredEntries: [],
            selectedIndex: 0,
            lastAnchorIndex: 0,
            selectedItems: new Set(),
            sortField: 'name',
            sortAsc: true,
            filterText: '',
            isLoading: false
        }
    },
    columnConfig: {
        widths: { name: 50, ext: 18, size: 14, date: 18 },
        visible: { name: true, ext: true, size: true, date: true }
    }
};

export const DEFAULT_COLUMN_CONFIG = {
    widths: { name: 50, ext: 18, size: 14, date: 18 },
    visible: { name: true, ext: true, size: true, date: true }
};

export function initColumnConfig() {
    try {
        const saved = localStorage.getItem('nc_column_config');
        if (saved) {
            const parsed = JSON.parse(saved);
            ncState.columnConfig = {
                widths: Object.assign({}, DEFAULT_COLUMN_CONFIG.widths, parsed.widths || {}),
                visible: Object.assign({}, DEFAULT_COLUMN_CONFIG.visible, parsed.visible || {})
            };
            return;
        }
    } catch (e) {
        console.warn('Kolon ayarları yüklenemedi:', e);
    }
    ncState.columnConfig = JSON.parse(JSON.stringify(DEFAULT_COLUMN_CONFIG));
}

export function saveColumnConfig() {
    try {
        localStorage.setItem('nc_column_config', JSON.stringify(ncState.columnConfig));
    } catch (e) {
        console.warn('Kolon ayarları kaydedilemedi:', e);
    }
}

export function applyColumnConfig() {
    const cfg = ncState.columnConfig;
    ['left', 'right'].forEach(panelId => {
        const table = document.getElementById(`nc-${panelId}-table`);
        if (!table) return;

        const colName = table.querySelector('col.nc-col-name');
        const colExt = table.querySelector('col.nc-col-ext');
        const colSize = table.querySelector('col.nc-col-size');
        const colDate = table.querySelector('col.nc-col-date');

        if (colName) colName.style.width = `${cfg.widths.name}%`;
        if (colExt) colExt.style.width = `${cfg.widths.ext}%`;
        if (colSize) colSize.style.width = `${cfg.widths.size}%`;
        if (colDate) colDate.style.width = `${cfg.widths.date}%`;

        table.classList.toggle('nc-hide-col-ext', !cfg.visible.ext);
        table.classList.toggle('nc-hide-col-size', !cfg.visible.size);
        table.classList.toggle('nc-hide-col-date', !cfg.visible.date);
    });

    const chkName = document.getElementById('nc-col-chk-name');
    const chkExt = document.getElementById('nc-col-chk-ext');
    const chkSize = document.getElementById('nc-col-chk-size');
    const chkDate = document.getElementById('nc-col-chk-date');

    if (chkName) chkName.checked = true;
    if (chkExt) chkExt.checked = !!cfg.visible.ext;
    if (chkSize) chkSize.checked = !!cfg.visible.size;
    if (chkDate) chkDate.checked = !!cfg.visible.date;
}

export function resetColumnWidths() {
    ncState.columnConfig.widths = JSON.parse(JSON.stringify(DEFAULT_COLUMN_CONFIG.widths));
    applyColumnConfig();
    saveColumnConfig();
}

export function getVisibleColumnCount() {
    let count = 1; // name is always visible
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
    ['name', 'ext', 'size', 'date'].forEach(f => {
        const arrow = document.getElementById(`nc-${panelId}-sort-${f}`);
        if (arrow) {
            arrow.textContent = panel.sortField === f ? (panel.sortAsc ? ' ▲' : ' ▼') : '';
        }
    });

    if (panelId === ncState.activePanelId) {
        ['name', 'ext', 'size', 'date'].forEach(f => {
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
export function setupNCommanderTab() {
    initTheme();
    initColumnConfig();
    applyColumnConfig();
    loadDrives();
    setupDOMListeners();
    setupHeaderClickSorting();
    setupColumnResizers();
    setupHeaderContextMenu();
    setupWailsEventListeners();
    setActivePanel('left');

    // Initial load for both panels
    loadPanel('left', '');
    loadPanel('right', '/');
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
 * Handle language switch across NCommander UI
 */
export function onNCommanderLanguageChanged() {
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
        const raw = localStorage.getItem('nc_current_theme');
        if (raw) {
            const parsed = JSON.parse(raw);
            if (parsed && typeof parsed === 'object') {
                saved = parsed;
            }
        }
    } catch (_) {}

    ncState.currentTheme = saved ? { ...DEFAULT_THEMES.classic, ...saved } : { ...DEFAULT_THEMES.classic };
    COLOR_ROLES.forEach(r => {
        ncState.currentTheme[r.key] = normalizeHex(ncState.currentTheme[r.key] || DEFAULT_THEMES.classic[r.key]);
    });

    try {
        const rawSlots = localStorage.getItem('nc_theme_slots');
        if (rawSlots) {
            const parsed = JSON.parse(rawSlots);
            if (Array.isArray(parsed)) {
                ncState.themeSlots = parsed.slice(0, 5);
            }
        }
    } catch (_) {}

    while (ncState.themeSlots.length < 5) {
        ncState.themeSlots.push(null);
    }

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

    if (persist) {
        localStorage.setItem('nc_current_theme', JSON.stringify(ncState.currentTheme));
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
                const name = prompt(`${slotPrefix} için tema adı girin:`, slot.name || `Tema ${slotIndex + 1}`);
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
                const name = prompt(`${slotPrefix} için tema adı girin:`, `Tema ${slotIndex + 1}`);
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
    localStorage.setItem('nc_theme_slots', JSON.stringify(ncState.themeSlots));
}

/**
 * Fetch available Windows drives
 */
async function loadDrives() {
    try {
        const drives = await callApp('NCGetDrives');
        if (Array.isArray(drives) && drives.length > 0) {
            ncState.drives = drives;
            renderDriveButtons('left');
            renderDriveButtons('right');
        }
    } catch (err) {
        console.warn('Sürücüler alınırken hata:', err);
    }
}

function renderDriveButtons(panelId) {
    const container = document.getElementById(`nc-${panelId}-drive-btns`);
    if (!container) return;
    container.innerHTML = '';

    ncState.drives.forEach(drv => {
        const letter = (drv.full_path || '').substring(0, 2);
        const btn = document.createElement('button');
        btn.className = 'btn btn-sm nc-btn-drive';
        btn.textContent = letter;
        btn.title = `${letter}\\ (${t('nc_drive_suffix', 'Sürücü')})`;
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
 * Switch active panel
 */
export function setActivePanel(panelId) {
    ncState.activePanelId = panelId;
    const leftEl = document.getElementById('nc-panel-left');
    const rightEl = document.getElementById('nc-panel-right');
    const indicator = document.getElementById('nc-active-panel-indicator');

    if (panelId === 'left') {
        leftEl?.classList.add('nc-panel-active');
        rightEl?.classList.remove('nc-panel-active');
        if (indicator) indicator.textContent = t('nc_active_left', 'Aktif: Sol Panel');
    } else {
        rightEl?.classList.add('nc-panel-active');
        leftEl?.classList.remove('nc-panel-active');
        if (indicator) indicator.textContent = t('nc_active_right', 'Aktif: Sağ Panel');
    }
    updateSortIndicators(panelId);
}

/**
 * Load directory contents for a panel
 */
export async function loadPanel(panelId, targetPath, keepSelection = false) {
    const panel = ncState.panels[panelId];
    panel.isLoading = true;
    if (!keepSelection) {
        panel.selectedItems.clear();
        panel.lastAnchorIndex = 0;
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
    }
    panel.currentPath = targetPath || '';

    const pathInput = document.getElementById(`nc-${panelId}-path-input`);
    if (pathInput) {
        pathInput.value = isComputerRoot(panel) 
            ? t('nc_my_computer', 'Bu Bilgisayar') 
            : (panel.currentPath || (panel.source === 'local' ? t('nc_my_computer', 'Bu Bilgisayar') : '/'));
    }

    const tbody = document.getElementById(`nc-${panelId}-tbody`);
    if (tbody) {
        tbody.innerHTML = `<tr><td colspan="${getVisibleColumnCount()}" class="nc-loading-cell">⏳ Yükleniyor...</td></tr>`;
    }

    try {
        const entries = await callApp('NCListEntries', panel.source, targetPath);
        panel.entries = Array.isArray(entries) ? entries : [];
        applyFilter(panelId);
    } catch (err) {
        console.error(`Panel (${panelId}) listeleme hatası:`, err);
        panel.entries = [];
        panel.filteredEntries = [];
        if (tbody) {
            tbody.innerHTML = `<tr><td colspan="${getVisibleColumnCount()}" class="nc-error-cell">⚠️ Hata: ${escapeHtml(err.message || String(err))}</td></tr>`;
        }
        updatePanelFooter(panelId);
    } finally {
        panel.isLoading = false;
    }
}

/**
 * Filter entries
 */
function applyFilter(panelId) {
    const panel = ncState.panels[panelId];
    const q = (panel.filterText || '').trim().toLowerCase();

    if (!q) {
        panel.filteredEntries = [...panel.entries];
    } else {
        const terms = q.split(/[;,|/]/).map(t => t.trim().replace(/\*/g, '')).filter(Boolean);
        panel.filteredEntries = panel.entries.filter(e => {
            if (e.is_dir) return true; // Keep folders visible
            const lower = e.name.toLowerCase();
            return terms.some(t => lower.includes(t));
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
    tbody.oncontextmenu = (e) => {
        if (e.target.closest('.nc-row')) return;
        e.preventDefault();
        setActivePanel(panelId);
        showContextMenu(e.clientX, e.clientY);
    };

    // Add ".." parent folder entry if not at root
    const showParent = canGoUp(panel);
    if (showParent) {
        const upTr = document.createElement('tr');
        upTr.className = 'nc-row nc-row-up';
        upTr.innerHTML = `
            <td class="col-name"><span class="nc-icon">📁</span> <strong>..</strong></td>
            <td class="col-ext">${escapeHtml(t('nc_btn_up_title', 'Üst Klasör'))}</td>
            <td class="col-size">&lt;UP&gt;</td>
            <td class="col-date">-</td>
        `;
        upTr.onclick = () => {
            setActivePanel(panelId);
            panel.selectedItems.clear();
            renderTable(panelId);
        };
        upTr.ondblclick = () => navigateUp(panelId);
        tbody.appendChild(upTr);
    }

    if (panel.filteredEntries.length === 0 && !showParent) {
        tbody.innerHTML = `<tr><td colspan="${getVisibleColumnCount()}" class="nc-empty-cell">${escapeHtml(t('nc_empty_folder', 'Klasör boş.'))}</td></tr>`;
        updatePanelFooter(panelId);
        updateSortIndicators(panelId);
        return;
    }

    panel.filteredEntries.forEach((entry, idx) => {
        const tr = document.createElement('tr');
        tr.className = 'nc-row';
        tr.dataset.index = idx;
        tr.dataset.path = entry.full_path;

        if (idx === panel.selectedIndex) {
            tr.classList.add('nc-row-cursor');
        }
        if (panel.selectedItems.has(entry.full_path)) {
            tr.classList.add('nc-row-selected');
        }

        const isDrive = entry.full_path && /^[A-Za-z]:\\?$/.test(entry.full_path);
        const icon = isDrive ? '💽' : (entry.is_dir ? '📁' : getFileIcon(entry.extension));

        let displayName = entry.name;
        if (isDrive) {
            const driveLetter = entry.full_path.substring(0, 2) + '\\';
            displayName = `${driveLetter} (${t('nc_drive_suffix', 'Sürücü')})`;
        }

        let typeLabel = entry.type_label;
        if (isDrive || entry.type_label === 'Yerel Disk' || entry.type_label === 'Local Disk') {
            typeLabel = t('nc_local_disk', 'Yerel Disk');
        } else if (entry.is_dir) {
            typeLabel = t('nc_f7', 'Klasör');
        } else {
            typeLabel = entry.type_label || t('nc_op_file', 'Dosya').replace(':', '');
        }

        tr.innerHTML = `
            <td class="col-name"><span class="nc-icon">${icon}</span> <span class="nc-name-text">${escapeHtml(displayName)}</span></td>
            <td class="col-ext">${escapeHtml(typeLabel)}</td>
            <td class="col-size">${entry.is_dir ? '&lt;DIR&gt;' : escapeHtml(entry.size_display || '0 B')}</td>
            <td class="col-date">${escapeHtml(entry.mod_time_str || '-')}</td>
        `;

        tr.onclick = (e) => {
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
    const fileWord = t('nc_op_file', 'Dosya').replace(':', '').toLowerCase();
    const folderWord = t('nc_f7', 'Klasör').toLowerCase();
    const itemsUnit = t('nc_footer_items_unit', 'öğe');
    const selectedUnit = t('nc_footer_selected_unit', 'seçili');

    let statusText = `${fileCount} ${fileWord}, ${dirCount} ${folderWord} (${formatBytes(totalSize)})`;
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
        const cur = panel.currentPath.replace(/\/+$/, '');
        const lastSlash = cur.lastIndexOf('/');
        if (lastSlash <= 0) {
            loadPanel(panelId, '/');
        } else {
            loadPanel(panelId, cur.substring(0, lastSlash));
        }
    }
}

/**
 * Open/Execute entry (double-click or Enter)
 */
async function openEntry(panelId, entry) {
    const panel = ncState.panels[panelId];
    if (entry.is_dir) {
        loadPanel(panelId, entry.full_path);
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
        showAppAlert(`Dosya açılamadı: ${err.message || String(err)}`, 'Hata');
    }
}

/**
 * Move cursor up/down
 */
function moveCursor(panelId, delta) {
    const panel = ncState.panels[panelId];
    const total = panel.filteredEntries.length;
    if (total === 0) return;

    let newIdx = panel.selectedIndex + delta;
    if (newIdx < 0) newIdx = 0;
    if (newIdx >= total) newIdx = total - 1;

    setCursorIndex(panelId, newIdx);
    panel.lastAnchorIndex = newIdx;
}

function setCursorIndex(panelId, idx) {
    const panel = ncState.panels[panelId];
    panel.selectedIndex = idx;
    const tbody = document.getElementById(`nc-${panelId}-tbody`);
    if (!tbody) return;

    const rows = tbody.querySelectorAll('.nc-row:not(.nc-row-up)');
    rows.forEach((r, i) => {
        if (i === idx) {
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

    const currentEntry = panel.filteredEntries[panel.selectedIndex];
    if (!currentEntry) return;

    if (panel.selectedItems.has(currentEntry.full_path)) {
        panel.selectedItems.delete(currentEntry.full_path);
    } else {
        panel.selectedItems.add(currentEntry.full_path);
    }

    // Move cursor down one row (classic NC behavior)
    moveCursor(panelId, 1);
    renderTable(panelId);
}

/**
 * Row Click Handler (Shift, Ctrl, Standard click)
 */
function handleRowClick(panelId, idx, e) {
    const panel = ncState.panels[panelId];
    const entry = panel.filteredEntries[idx];
    if (!entry) return;

    if (e.shiftKey) {
        // Shift + Click: Range selection between anchor and clicked item
        const anchor = (typeof panel.lastAnchorIndex === 'number' && panel.lastAnchorIndex >= 0)
            ? panel.lastAnchorIndex
            : panel.selectedIndex;
        const start = Math.min(anchor, idx);
        const end = Math.max(anchor, idx);

        panel.selectedItems.clear();
        for (let i = start; i <= end; i++) {
            const ent = panel.filteredEntries[i];
            if (ent) {
                panel.selectedItems.add(ent.full_path);
            }
        }
        panel.selectedIndex = idx;
        renderTable(panelId);
    } else if (e.ctrlKey || e.metaKey) {
        // Ctrl + Click: Toggle individual entry selection
        if (panel.selectedItems.has(entry.full_path)) {
            panel.selectedItems.delete(entry.full_path);
        } else {
            panel.selectedItems.add(entry.full_path);
        }
        panel.selectedIndex = idx;
        panel.lastAnchorIndex = idx;
        renderTable(panelId);
    } else {
        // Standard Click: Clear multiple selections and select only this item
        panel.selectedItems.clear();
        panel.selectedItems.add(entry.full_path);
        panel.selectedIndex = idx;
        panel.lastAnchorIndex = idx;
        renderTable(panelId);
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
    // If right clicked item is NOT already in selectedItems, select it exclusively
    if (!panel.selectedItems.has(entry.full_path)) {
        panel.selectedItems.clear();
        panel.selectedItems.add(entry.full_path);
        panel.lastAnchorIndex = idx;
        panel.selectedIndex = idx;
        renderTable(panelId);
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
        panel.selectedItems.add(entry.full_path);
    });
    renderTable(panelId);
}

export function clearSelection(panelId) {
    const panel = ncState.panels[panelId];
    panel.selectedItems.clear();
    renderTable(panelId);
}

export function invertSelection(panelId) {
    const panel = ncState.panels[panelId];
    panel.filteredEntries.forEach(entry => {
        if (panel.selectedItems.has(entry.full_path)) {
            panel.selectedItems.delete(entry.full_path);
        } else {
            panel.selectedItems.add(entry.full_path);
        }
    });
    renderTable(panelId);
}

/**
 * Show and position context menu
 */
export function showContextMenu(clientX, clientY) {
    const menu = document.getElementById('nc-context-menu');
    if (!menu) return;

    menu.style.display = 'block';
    menu.style.visibility = 'hidden';

    const rect = menu.getBoundingClientRect();
    const winW = window.innerWidth;
    const winH = window.innerHeight;

    let left = clientX;
    let top = clientY;

    if (left + rect.width > winW - 8) {
        left = Math.max(8, winW - rect.width - 8);
    }
    if (top + rect.height > winH - 8) {
        top = Math.max(8, winH - rect.height - 8);
    }

    menu.style.left = `${left}px`;
    menu.style.top = `${top}px`;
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
}

/**
 * Get active selected items (or cursor item if none selected)
 */
function getEffectiveSelection(panelId) {
    const panel = ncState.panels[panelId];
    if (panel.selectedItems.size > 0) {
        return Array.from(panel.selectedItems);
    }
    const current = panel.filteredEntries[panel.selectedIndex];
    if (current) {
        return [current.full_path];
    }
    return [];
}

/**
 * Operations: F5 Copy, F6 Move, F7 MkDir, F8 Delete
 */
export async function performCopy() {
    const srcPanel = ncState.panels[ncState.activePanelId];
    const tgtPanelId = ncState.activePanelId === 'left' ? 'right' : 'left';
    const tgtPanel = ncState.panels[tgtPanelId];

    const items = getEffectiveSelection(ncState.activePanelId);
    if (items.length === 0) {
        showAppAlert(t('msg_select_at_least_one_folder', 'Seçim yapılmadı.'), 'Bilgi');
        return;
    }

    const confirmMsg = t('nc_confirm_copy', 'Seçilen {count} öğeyi karşı panele kopyalamak istiyor musunuz?').replace('{count}', items.length) + `\n\n[${tgtPanel.source.toUpperCase()}] ${tgtPanel.currentPath}`;
    const confirmed = await showAppConfirm(confirmMsg, `${t('nc_f5', 'Kopyala')} (F5)`);
    if (!confirmed) return;

    showOperationProgress(t('nc_f5', 'Kopyala') + '...', items[0]);
    try {
        await callApp('NCCopy', srcPanel.source, items, tgtPanel.source, tgtPanel.currentPath, 'overwrite');
        loadPanel(tgtPanelId, tgtPanel.currentPath);
    } catch (err) {
        showAppAlert(`Kopyalama sırasında hata: ${err.message || String(err)}`, 'Hata');
    } finally {
        hideOperationProgress();
    }
}

export async function performMove() {
    const srcPanel = ncState.panels[ncState.activePanelId];
    const tgtPanelId = ncState.activePanelId === 'left' ? 'right' : 'left';
    const tgtPanel = ncState.panels[tgtPanelId];

    const items = getEffectiveSelection(ncState.activePanelId);
    if (items.length === 0) {
        showAppAlert(t('msg_select_at_least_one_folder', 'Seçim yapılmadı.'), 'Bilgi');
        return;
    }

    const confirmMsg = t('nc_confirm_move', 'Seçilen {count} öğeyi karşı panele taşımak istiyor musunuz?').replace('{count}', items.length) + `\n\n[${tgtPanel.source.toUpperCase()}] ${tgtPanel.currentPath}`;
    const confirmed = await showAppConfirm(confirmMsg, `${t('nc_f6', 'Taşı')} (F6)`);
    if (!confirmed) return;

    showOperationProgress(t('nc_f6', 'Taşı') + '...', items[0]);
    try {
        await callApp('NCMove', srcPanel.source, items, tgtPanel.source, tgtPanel.currentPath, 'overwrite');
        srcPanel.selectedItems.clear();
        loadPanel(ncState.activePanelId, srcPanel.currentPath);
        loadPanel(tgtPanelId, tgtPanel.currentPath);
    } catch (err) {
        showAppAlert(`Taşıma sırasında hata: ${err.message || String(err)}`, 'Hata');
    } finally {
        hideOperationProgress();
    }
}

export async function performDelete() {
    const panel = ncState.panels[ncState.activePanelId];
    const items = getEffectiveSelection(ncState.activePanelId);
    if (items.length === 0) {
        showAppAlert(t('msg_select_at_least_one_folder', 'Seçim yapılmadı.'), 'Bilgi');
        return;
    }

    const confirmMsg = t('nc_confirm_delete', 'Seçilen {count} öğeyi silmek istediğinize emin misiniz?').replace('{count}', items.length);
    const confirmed = await showAppConfirm(confirmMsg, `${t('nc_f8', 'Sil')} (F8)`);
    if (!confirmed) return;

    try {
        await callApp('NCDelete', panel.source, items);
        panel.selectedItems.clear();
        loadPanel(ncState.activePanelId, panel.currentPath);
    } catch (err) {
        showAppAlert(`Silme sırasında hata: ${err.message || String(err)}`, 'Hata');
    }
}

export function openMkDirModal() {
    const modal = document.getElementById('nc-mkdir-modal');
    const input = document.getElementById('nc-mkdir-input');
    if (modal && input) {
        input.value = 'Yeni Klasör';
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
        showAppAlert(`Klasör oluşturulamadı: ${err.message || String(err)}`, 'Hata');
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
        showAppAlert('Görüntülemek için bir dosya seçin.', 'Bilgi');
        return;
    }

    viewingEntry = current;
    viewingSource = panel.source;

    const modal = document.getElementById('nc-view-modal');
    const title = document.getElementById('nc-view-title');
    const body = document.getElementById('nc-view-body');
    const info = document.getElementById('nc-view-info');

    if (title) title.textContent = `👁️ Görüntüleyici (F3): ${current.name}`;
    if (info) info.textContent = `${current.size_display || ''} | ${current.mod_time_str || ''}`;
    if (body) {
        body.innerHTML = `<div class="nc-loading-cell">⏳ Önizleme hazırlanıyor...</div>`;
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
            if (preEl) preEl.textContent = preview?.content || 'Boş dosya.';
        }
    } catch (err) {
        if (body) {
            body.innerHTML = `<div class="nc-error-cell">⚠️ Önizleme açılamadı: ${escapeHtml(err.message || String(err))}</div>`;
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
        showAppAlert('Düzenlemek için bir metin dosyası seçin.', 'Bilgi');
        return;
    }

    editingFilePath = current.full_path;
    const modal = document.getElementById('nc-edit-modal');
    const title = document.getElementById('nc-edit-title');
    const textarea = document.getElementById('nc-edit-textarea');
    const status = document.getElementById('nc-edit-status');

    if (title) title.textContent = `✏️ Düzenleyici (F4): ${current.name}`;
    if (textarea) textarea.value = 'Yükleniyor...';
    if (status) status.textContent = 'Dosya içeriği yükleniyor...';
    if (modal) modal.style.display = 'flex';

    try {
        const text = await callApp('NCGetContent', panel.source, current.full_path);
        if (textarea) {
            textarea.value = text;
            textarea.focus();
        }
        if (status) status.textContent = `Yüklendi (${text.length} karakter).`;
    } catch (err) {
        if (textarea) textarea.value = '';
        if (status) status.textContent = `⚠️ Hata: ${err.message || String(err)}`;
    }
}

async function saveEditedFile() {
    if (!editingFilePath) return;
    const textarea = document.getElementById('nc-edit-textarea');
    const status = document.getElementById('nc-edit-status');
    const modal = document.getElementById('nc-edit-modal');
    const content = textarea?.value || '';

    const panel = ncState.panels[ncState.activePanelId];
    if (status) status.textContent = 'Kaydediliyor...';

    try {
        await callApp('NCSaveContent', panel.source, editingFilePath, content);
        if (status) status.textContent = '✅ Başarıyla kaydedildi.';
        setTimeout(() => {
            if (modal) modal.style.display = 'none';
            loadPanel(ncState.activePanelId, panel.currentPath, true);
        }, 600);
    } catch (err) {
        if (status) status.textContent = `⚠️ Kaydetme hatası: ${err.message || String(err)}`;
    }
}

/**
 * F9 Compare Directories
 */
export async function comparePanels() {
    const leftEntries = ncState.panels.left.filteredEntries;
    const rightEntries = ncState.panels.right.filteredEntries;

    if (leftEntries.length === 0 && rightEntries.length === 0) {
        showAppAlert(t('msg_select_at_least_one_folder', 'Karşılaştırılacak dosya bulunamadı.'), 'Bilgi');
        return;
    }

    try {
        const res = await callApp('NCCompare', leftEntries, rightEntries);
        const leftDiff = res.left_differing || [];
        const rightDiff = res.right_differing || [];

        ncState.panels.left.selectedItems.clear();
        leftDiff.forEach(e => ncState.panels.left.selectedItems.add(e.full_path));

        ncState.panels.right.selectedItems.clear();
        rightDiff.forEach(e => ncState.panels.right.selectedItems.add(e.full_path));

        renderTable('left');
        renderTable('right');

        const totalDiff = leftDiff.length + rightDiff.length;
        if (totalDiff === 0) {
            showAppAlert(t('nc_alert_compare_equal', 'Her iki panel de tamamen aynı içeriğe sahip!'), `${t('nc_f9', 'Karşılaştır')} (F9)`);
        } else {
            const msg = t('nc_alert_compare_diff', 'Karşılaştırma tamamlandı: {diffCount} farklı dosya tespit edildi ve seçildi.').replace('{diffCount}', totalDiff);
            showAppAlert(msg, `${t('nc_f9', 'Karşılaştır')} (F9)`);
        }
    } catch (err) {
        showAppAlert(`Karşılaştırma hatası: ${err.message || String(err)}`, 'Hata');
    }
}

/**
 * Progress Bar UI helpers
 */
function showOperationProgress(title, filename) {
    ncState.isBusy = true;
    const card = document.getElementById('nc-operation-progress-card');
    const tEl = document.getElementById('nc-op-title');
    const fEl = document.getElementById('nc-op-current-filename');
    const pEl = document.getElementById('nc-op-percent');
    const bEl = document.getElementById('nc-op-progress-bar-fill');

    if (tEl) tEl.textContent = title;
    if (fEl) fEl.textContent = filename || '-';
    if (pEl) pEl.textContent = '0%';
    if (bEl) bEl.style.width = '0%';
    if (card) card.style.display = 'block';
}

function updateOperationProgress(percent, filename) {
    const fEl = document.getElementById('nc-op-current-filename');
    const pEl = document.getElementById('nc-op-percent');
    const bEl = document.getElementById('nc-op-progress-bar-fill');

    const pFixed = Math.min(100, Math.max(0, percent)).toFixed(0);
    if (pEl) pEl.textContent = `${pFixed}%`;
    if (bEl) bEl.style.width = `${pFixed}%`;
    if (filename && fEl) fEl.textContent = filename;
}

function hideOperationProgress() {
    ncState.isBusy = false;
    const card = document.getElementById('nc-operation-progress-card');
    if (card) card.style.display = 'none';
}

/**
 * Setup DOM listeners & Keyboard controls
 */
function setupDOMListeners() {
    // Source selects
    ['left', 'right'].forEach(panelId => {
        const sel = document.getElementById(`nc-${panelId}-source-select`);
        if (sel) {
            sel.onchange = () => {
                const val = sel.value;
                ncState.panels[panelId].source = val;
                const defPath = val === 'local' ? (ncState.drives[0]?.full_path || 'C:\\') : '/';
                loadPanel(panelId, defPath);
            };
        }

        const refreshBtn = document.getElementById(`nc-${panelId}-btn-refresh`);
        if (refreshBtn) {
            refreshBtn.onclick = () => loadPanel(panelId, ncState.panels[panelId].currentPath, true);
        }

        const upBtn = document.getElementById(`nc-${panelId}-btn-up`);
        if (upBtn) {
            upBtn.onclick = () => navigateUp(panelId);
        }

        const goBtn = document.getElementById(`nc-${panelId}-btn-go`);
        const pathInp = document.getElementById(`nc-${panelId}-path-input`);
        if (goBtn && pathInp) {
            const doGo = () => {
                const p = (pathInp.value || '').trim();
                loadPanel(panelId, p);
            };
            goBtn.onclick = doGo;
            pathInp.onkeydown = (e) => {
                if (e.key === 'Enter') doGo();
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

        // Panel focus click
        const panelEl = document.getElementById(`nc-panel-${panelId}`);
        if (panelEl) {
            panelEl.onclick = () => setActivePanel(panelId);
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
    document.getElementById('btn-nc-compare')?.addEventListener('click', comparePanels);
    document.getElementById('btn-nc-cancel-op')?.addEventListener('click', () => callApp('NCCancelOperation'));

    // F-key buttons
    document.getElementById('btn-nc-f1')?.addEventListener('click', () => {
        document.getElementById('nc-help-modal').style.display = 'flex';
    });
    document.getElementById('btn-nc-f2')?.addEventListener('click', () => {
        showAppAlert('Kullanıcı Menüsü: Hızlı komutlar ve araçlar bu menüden tetiklenecektir.', 'Menü (F2)');
    });
    document.getElementById('btn-nc-f3')?.addEventListener('click', openViewModal);
    document.getElementById('btn-nc-f4')?.addEventListener('click', openEditModal);
    document.getElementById('btn-nc-f5')?.addEventListener('click', performCopy);
    document.getElementById('btn-nc-f6')?.addEventListener('click', performMove);
    document.getElementById('btn-nc-f7')?.addEventListener('click', openMkDirModal);
    document.getElementById('btn-nc-f8')?.addEventListener('click', performDelete);
    document.getElementById('btn-nc-f9')?.addEventListener('click', comparePanels);
    const btnF10 = document.getElementById('btn-nc-f10');
    if (btnF10) {
        btnF10.onclick = (e) => {
            e.preventDefault();
            e.stopPropagation();
            openThemeModal();
        };
    }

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
    document.getElementById('btn-close-nc-mkdir')?.addEventListener('click', () => {
        document.getElementById('nc-mkdir-modal').style.display = 'none';
    });
    document.getElementById('btn-nc-mkdir-cancel')?.addEventListener('click', () => {
        document.getElementById('nc-mkdir-modal').style.display = 'none';
    });
    document.getElementById('btn-nc-mkdir-ok')?.addEventListener('click', submitMkDir);

    // Context Menu item click handlers
    document.getElementById('nc-ctx-open')?.addEventListener('click', () => {
        hideContextMenu();
        const panel = ncState.panels[ncState.activePanelId];
        const cur = panel.filteredEntries[panel.selectedIndex];
        if (cur) openEntry(ncState.activePanelId, cur);
    });
    document.getElementById('nc-ctx-view')?.addEventListener('click', () => {
        hideContextMenu();
        openViewModal();
    });
    document.getElementById('nc-ctx-edit')?.addEventListener('click', () => {
        hideContextMenu();
        openEditModal();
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
    document.getElementById('nc-ctx-compare')?.addEventListener('click', () => {
        hideContextMenu();
        comparePanels();
    });
    document.getElementById('nc-ctx-refresh')?.addEventListener('click', () => {
        hideContextMenu();
        loadPanel(ncState.activePanelId, ncState.panels[ncState.activePanelId].currentPath, true);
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

    // Close context menu on outside click, window blur, resize
    window.addEventListener('click', (e) => {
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
        const ths = document.querySelectorAll(`#nc-${panelId}-table th[data-sort]`);
        ths.forEach(th => {
            th.addEventListener('click', (e) => {
                if (e.target.closest('.nc-col-resizer')) return;
                const field = th.dataset.sort;
                setActivePanel(panelId);
                setPanelSort(panelId, field);
            });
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

    const onMouseMove = (e) => {
        if (!resizingCol || !resizingTable) return;
        const deltaX = e.clientX - startX;
        const deltaPercent = (deltaX / tableWidth) * 100;

        const visibleCols = ['name', 'ext', 'size', 'date'].filter(c => ncState.columnConfig.visible[c]);
        const colIdx = visibleCols.indexOf(resizingCol);
        if (colIdx < 0 || colIdx >= visibleCols.length - 1) return;

        const nextCol = visibleCols[colIdx + 1];
        const minPercent = 8; // min 8% width

        let newCurrentWidth = startWidths[resizingCol] + deltaPercent;
        let newNextWidth = startWidths[nextCol] - deltaPercent;

        if (newCurrentWidth < minPercent) {
            const diff = minPercent - newCurrentWidth;
            newCurrentWidth = minPercent;
            newNextWidth -= diff;
        }
        if (newNextWidth < minPercent) {
            const diff = minPercent - newNextWidth;
            newNextWidth = minPercent;
            newCurrentWidth -= diff;
        }

        ncState.columnConfig.widths[resizingCol] = Math.round(newCurrentWidth * 10) / 10;
        ncState.columnConfig.widths[nextCol] = Math.round(newNextWidth * 10) / 10;

        applyColumnConfig();
    };

    const onMouseUp = () => {
        if (resizingCol) {
            document.querySelectorAll('.nc-col-resizer').forEach(r => r.classList.remove('nc-col-resizing'));
            resizingCol = null;
            resizingTable = null;
            saveColumnConfig();
        }
        window.removeEventListener('mousemove', onMouseMove);
        window.removeEventListener('mouseup', onMouseUp);
    };

    document.querySelectorAll('.nc-col-resizer').forEach(resizer => {
        resizer.addEventListener('mousedown', (e) => {
            e.preventDefault();
            e.stopPropagation();

            const col = resizer.dataset.col;
            const table = resizer.closest('.nc-file-table');
            if (!table) return;

            const visibleCols = ['name', 'ext', 'size', 'date'].filter(c => ncState.columnConfig.visible[c]);
            const colIdx = visibleCols.indexOf(col);
            if (colIdx < 0 || colIdx >= visibleCols.length - 1) return;

            startX = e.clientX;
            resizingCol = col;
            resizingTable = table;
            tableWidth = table.getBoundingClientRect().width || 600;
            startWidths = Object.assign({}, ncState.columnConfig.widths);

            resizer.classList.add('nc-col-resizing');

            window.addEventListener('mousemove', onMouseMove);
            window.addEventListener('mouseup', onMouseUp);
        });

        resizer.addEventListener('dblclick', (e) => {
            e.preventDefault();
            e.stopPropagation();
            resetColumnWidths();
        });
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

        thead.addEventListener('contextmenu', (e) => {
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
        });
    });

    ['ext', 'size', 'date'].forEach(col => {
        const chk = document.getElementById(`nc-col-chk-${col}`);
        if (!chk) return;
        chk.addEventListener('change', () => {
            ncState.columnConfig.visible[col] = chk.checked;
            applyColumnConfig();
            saveColumnConfig();
            renderTable('left');
            renderTable('right');
        });
    });

    const sortItems = [
        { id: 'nc-sort-by-name', field: 'name' },
        { id: 'nc-sort-by-ext', field: 'ext' },
        { id: 'nc-sort-by-date', field: 'date' },
        { id: 'nc-sort-by-size', field: 'size' }
    ];

    sortItems.forEach(item => {
        document.getElementById(item.id)?.addEventListener('click', () => {
            setPanelSort(ncState.activePanelId, item.field);
            hideHeaderContextMenu();
        });
    });

    document.getElementById('nc-sort-toggle-dir')?.addEventListener('click', () => {
        const panel = ncState.panels[ncState.activePanelId];
        panel.sortAsc = !panel.sortAsc;
        sortEntries(ncState.activePanelId);
        renderTable(ncState.activePanelId);
        updateSortIndicators(ncState.activePanelId);
        hideHeaderContextMenu();
    });

    document.getElementById('nc-col-reset-widths')?.addEventListener('click', () => {
        resetColumnWidths();
        hideHeaderContextMenu();
    });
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
            if (select) {
                panel.selectedItems.add(entry.full_path);
            } else {
                panel.selectedItems.delete(entry.full_path);
            }
        }
    });
    renderTable(panelId);
}

/**
 * Keyboard Navigation Handler
 */
function handleGlobalKeydown(e) {
    if (state.activeTab !== 'ncommander') return;

    // If an input/textarea inside a modal is focused, let it handle standard typing
    const activeEl = document.activeElement;
    const isEditing = activeEl && (activeEl.tagName === 'INPUT' || activeEl.tagName === 'TEXTAREA');

    if (e.key === 'Escape') {
        hideContextMenu();
        hideHeaderContextMenu();
        const modals = ['nc-help-modal', 'nc-view-modal', 'nc-edit-modal', 'nc-mkdir-modal', 'nc-theme-modal'];
        modals.forEach(mId => {
            const m = document.getElementById(mId);
            if (m && m.style.display !== 'none') {
                m.style.display = 'none';
            }
        });
        return;
    }

    if (e.key === 'F10' || e.code === 'F10') {
        e.preventDefault();
        e.stopPropagation();
        openThemeModal();
        return;
    }

    if (isEditing) {
        if (e.key === 'Enter' && activeEl.id === 'nc-mkdir-input') {
            submitMkDir();
        }
        return;
    }

    const panelId = ncState.activePanelId;
    const panel = ncState.panels[panelId];

    // Ctrl shortcuts
    if (e.ctrlKey || e.metaKey) {
        if (e.key === 'F3' || e.code === 'F3') {
            e.preventDefault();
            setPanelSort(panelId, 'name');
            return;
        }
        if (e.key === 'F4' || e.code === 'F4') {
            e.preventDefault();
            setPanelSort(panelId, 'ext');
            return;
        }
        if (e.key === 'F5' || e.code === 'F5') {
            e.preventDefault();
            setPanelSort(panelId, 'date');
            return;
        }
        if (e.key === 'F6' || e.code === 'F6') {
            e.preventDefault();
            setPanelSort(panelId, 'size');
            return;
        }
        if (e.key === 'a' || e.key === 'A') {
            e.preventDefault();
            selectAll(panelId);
            return;
        }
        if (e.key === 'd' || e.key === 'D') {
            e.preventDefault();
            clearSelection(panelId);
            return;
        }
    }

    // Shift + Arrow keys (Range selection)
    if (e.shiftKey && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
        e.preventDefault();
        const delta = e.key === 'ArrowDown' ? 1 : -1;
        const total = panel.filteredEntries.length;
        if (total === 0) return;

        const anchor = (typeof panel.lastAnchorIndex === 'number' && panel.lastAnchorIndex >= 0)
            ? panel.lastAnchorIndex
            : panel.selectedIndex;

        let newIdx = panel.selectedIndex + delta;
        if (newIdx < 0) newIdx = 0;
        if (newIdx >= total) newIdx = total - 1;

        panel.selectedIndex = newIdx;
        panel.selectedItems.clear();

        const start = Math.min(anchor, newIdx);
        const end = Math.max(anchor, newIdx);
        for (let i = start; i <= end; i++) {
            const ent = panel.filteredEntries[i];
            if (ent) panel.selectedItems.add(ent.full_path);
        }

        renderTable(panelId);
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
            const panel = ncState.panels[panelId];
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
        case 'F1':
            e.preventDefault();
            document.getElementById('nc-help-modal').style.display = 'flex';
            break;
        case 'F3':
            e.preventDefault();
            openViewModal();
            break;
        case 'F4':
            e.preventDefault();
            openEditModal();
            break;
        case 'F5':
            e.preventDefault();
            performCopy();
            break;
        case 'F6':
            e.preventDefault();
            performMove();
            break;
        case 'F7':
            e.preventDefault();
            openMkDirModal();
            break;
        case 'F8':
        case 'Delete':
            e.preventDefault();
            performDelete();
            break;
        case 'F9':
            e.preventDefault();
            comparePanels();
            break;
        case 'F10':
            e.preventDefault();
            openThemeModal();
            break;
    }
}

/**
 * Wails Events
 */
function setupWailsEventListeners() {
    EventsOn('nc:progress', (p) => {
        if (p) {
            updateOperationProgress(p.percent || 0, p.current_file || '');
        }
    });

    EventsOn('nc:completed', (d) => {
        hideOperationProgress();
    });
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
