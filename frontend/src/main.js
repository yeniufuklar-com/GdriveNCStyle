import {
    GetConfig,
    SaveConfig,
    SelectFolderDialog,
    EnsureAuthenticated,
    GetSubfolders,
    GetDriveItems,
    GetFolderDetails,
    CreateDriveFolder,
    RenameDriveFolder,
    StartSync,
    StartUpload,
    PauseDownload,
    ResumeDownload,
    StopDownload,
    PauseUpload,
    ResumeUpload,
    StopUpload,
    PauseSync,
    ResumeSync,
    StopSync,
    GetSyncState,
    StartGmailAttachmentSave,
    PauseGmailAttachmentSave,
    ResumeGmailAttachmentSave,
    StopGmailAttachmentSave,
    GetGmailSaveState,
    GetAllEngineStates,
    LogFromUI,
    GetLanguageFile,
    GetLocalDirectoryContents,
    CompareFolders,
    GetPathMetadata
} from '../wailsjs/go/main/App.js';

import { EventsOn, WindowSetTitle, OnFileDrop } from '../wailsjs/runtime/runtime.js';

// DOM Elements - Language & Navigation
const langSelector = document.getElementById('lang-selector');
const tabBtnDownload = document.getElementById('tab-btn-download');
const tabBtnUpload = document.getElementById('tab-btn-upload');
const tabPanelDownload = document.getElementById('tab-panel-download');
const tabPanelUpload = document.getElementById('tab-panel-upload');

// DOM Elements - Gmail Tab (Gmail -> Drive Attachment Saver)
const tabBtnGmail = document.getElementById('tab-btn-gmail');
const tabPanelGmail = document.getElementById('tab-panel-gmail');
const gmailTargetFolderInput = document.getElementById('gmail-target-folder-input');
const gmailTargetFolderIDInput = document.getElementById('gmail-target-folder-id');
const btnBrowseGmailDrive = document.getElementById('btn-browse-gmail-drive');
const gmailStartDate = document.getElementById('gmail-start-date');
const gmailEndDate = document.getElementById('gmail-end-date');
const gmailNDaysBefore = document.getElementById('gmail-ndays-before');
const gmailSenderFilter = document.getElementById('gmail-sender-filter');
const gmailAllowedExt = document.getElementById('gmail-allowed-ext');
const gmailProcessLabel = document.getElementById('gmail-process-label');
const gmailSaveBodyAsImage = document.getElementById('gmail-save-body-as-image');
const btnStartGmailSave = document.getElementById('btn-start-gmail-save');
const gmailDriveTreePanel = document.getElementById('gmail-drive-tree-panel');
const gmailDriveTreeContainer = document.getElementById('gmail-drive-tree-container');
const btnCloseGmailDriveTree = document.getElementById('btn-close-gmail-drive-tree');

// DOM Elements - Download Tab (GDrive -> Local)
const treeContainer = document.getElementById('tree-container');
const localPathInput = document.getElementById('local-path-input');
const treeStatus = document.getElementById('tree-status');
const btnChangeRoot = document.getElementById('btn-change-root');
const btnRefreshTree = document.getElementById('btn-refresh-tree');
const btnSelectAll = document.getElementById('btn-select-all');
const btnDeselectAll = document.getElementById('btn-deselect-all');
const btnBrowseLocal = document.getElementById('btn-browse-local');
const downloadConflictModeSelect = document.getElementById('download-conflict-mode-select');
const btnStartSync = document.getElementById('btn-start-sync');

// DOM Elements - Upload Tab (Local -> GDrive)
const uploadConflictModeSelect = document.getElementById('upload-conflict-mode-select');
const uploadTargetDriveIDInput = document.getElementById('upload-target-drive-id');
const uploadTargetDriveInput = document.getElementById('upload-target-drive-input');
const btnBrowseTargetDriveFolder = document.getElementById('btn-browse-target-drive-folder');
const targetDriveFolderStatus = document.getElementById('target-drive-folder-status');
const targetDriveTreePanel = document.getElementById('target-drive-tree-panel');
const targetTreeContainer = document.getElementById('target-tree-container');
const btnCloseTargetTree = document.getElementById('btn-close-target-tree');

const uploadLocalPathInput = document.getElementById('upload-local-path-input');
const btnBrowseUploadLocal = document.getElementById('btn-browse-upload-local');
const uploadDropZone = document.getElementById('upload-drop-zone');
const uploadPathsList = document.getElementById('upload-paths-list');
const btnClearUploadPaths = document.getElementById('btn-clear-upload-paths');
const btnStartUpload = document.getElementById('btn-start-upload');
let uploadPathMeta = {}; // path -> { is_dir: boolean, size: number, name: string }

// DOM Elements - Progress Bar
const syncProgressCard = document.getElementById('sync-progress-card');
const downloadProgressSection = document.getElementById('download-progress-section');
const downloadProgressPercent = document.getElementById('download-progress-percent');
const downloadProgressBarFill = document.getElementById('download-progress-bar-fill');
const downloadProgressCurrentFile = document.getElementById('download-progress-current-file');
const btnPauseDownload = document.getElementById('btn-pause-download');
const btnStopDownload = document.getElementById('btn-stop-download');

const uploadProgressSection = document.getElementById('upload-progress-section');
const uploadProgressPercent = document.getElementById('upload-progress-percent');
const uploadProgressBarFill = document.getElementById('upload-progress-bar-fill');
const uploadProgressCurrentFile = document.getElementById('upload-progress-current-file');
const btnPauseUpload = document.getElementById('btn-pause-upload');
const btnStopUpload = document.getElementById('btn-stop-upload');

const gmailProgressSection = document.getElementById('gmail-progress-section');
const gmailProgressPercent = document.getElementById('gmail-progress-percent');
const gmailProgressBarFill = document.getElementById('gmail-progress-bar-fill');
const gmailProgressCurrentMail = document.getElementById('gmail-progress-current-mail');
const btnPauseGmail = document.getElementById('btn-pause-gmail');
const btnStopGmail = document.getElementById('btn-stop-gmail');

// DOM Elements - Modal Inspector & Context Menu
const folderInspectorModal = document.getElementById('folder-inspector-modal');
const modalPathTitle = document.getElementById('modal-path-title');
const modalTreeContainer = document.getElementById('modal-tree-container');
const btnCloseModal = document.getElementById('btn-close-modal');
const btnApplyModalSelection = document.getElementById('btn-apply-modal-selection');
const modalSelectedSummary = document.getElementById('modal-selected-summary');

const modalContextMenu = document.getElementById('modal-context-menu');
const ctxSelectAll = document.getElementById('ctx-select-all');
const ctxDeselectAll = document.getElementById('ctx-deselect-all');
const ctxToggleSelect = document.getElementById('ctx-toggle-select');

const driveFolderContextMenu = document.getElementById('drive-folder-context-menu');
const ctxDriveNewFolder = document.getElementById('ctx-drive-new-folder');
const ctxDriveRenameFolder = document.getElementById('ctx-drive-rename-folder');

let currentContextDriveFolderID = '';
let currentContextDriveFolderName = '';
let currentContextDriveNode = null;
let currentContextRefreshFunc = null;

// DOM Elements - Shared Controls & Log Console
const concurrentWorkersSlider = document.getElementById('concurrent-workers-slider');
const concurrentWorkersVal = document.getElementById('concurrent-workers-val');
const maxSpeedSlider = document.getElementById('max-speed-slider');
const maxSpeedVal = document.getElementById('max-speed-val');
const minimizeToTrayCheckbox = document.getElementById('minimize-to-tray-checkbox');
const enableNotificationsCheckbox = document.getElementById('enable-notifications-checkbox');
const enableLoggingCheckbox = document.getElementById('enable-logging-checkbox');
const syncStatus = document.getElementById('sync-status');
const logConsole = document.getElementById('log-console');

const btnOpenSettings = document.getElementById('btn-open-settings');
const settingsModal = document.getElementById('settings-modal');
const btnCloseSettingsModal = document.getElementById('btn-close-settings-modal');
const btnSaveAndCloseSettings = document.getElementById('btn-save-and-close-settings');
const btnSaveSettings = document.getElementById('btn-save-settings');
const btnClearLog = document.getElementById('btn-clear-log');

// Versioning (Major.Minor)
const APP_VERSION = '1.0';

// State
let configuredRootID = 'root';
let isDownloadRunning = false;
let isUploadRunning = false;
let isDownloadPausedLocally = false;
let isUploadPausedLocally = false;
let isGmailPausedLocally = false;
let uploadLocalPaths = [];
let uploadPathSelections = {}; // path -> { files: count, folders: count }
let uploadItemCustomStates = {}; // rootPath -> { itemPath: boolean | 'partial' } Memory state
let uploadItemCustomDefaults = {}; // rootPath -> boolean (default state for new unrendered items)
let activeInspectPath = '';
let uploadTargetDriveName = 'Google Drive Kök (root)';
let activeTab = 'download';
let currentLang = 'tr';
let translations = {};

// Progress State
let totalFilesToProcess = 0;
let processedFilesCount = 0;

// Embedded Translation Fallback Map
const fallbackTranslations = {
    tr: {
        app_title: "Google Drive Senkronize Aracı",
        tab_download: "GDrive'dan Lokale",
        tab_upload: "Lokalden GDrive'a",
        btn_change_root: "Drive Kökünü Değiştir...",
        btn_refresh_tree: "Klasörleri Yenile",
        btn_select_all: "Tümünü Seç",
        btn_deselect_all: "Seçimleri Kaldır",
        btn_remove: "Kaldır",
        btn_inspect: "İçeriği Seç...",
        status_ready: "Hazır",
        status_loading_folders: "Klasörler yükleniyor...",
        status_folder_list_loaded: "Klasör listesi yüklendi.",
        status_folder_list_failed: "Klasörler yüklenemedi.",
        panel_header_drive_tree: "Google Drive Klasör Yapısı (İndirmek için kutucuğa tıklayın)",
        label_local_sync_path: "Yerel Hedef Senkronizasyon Yolu (Diskiniz):",
        btn_browse: "Gözat...",
        btn_start_sync: "Seçilenleri İndir (GDrive -> Lokal)",
        label_target_drive_folder: "Google Drive Hedef Klasörü:",
        btn_browse_target_drive: "Drive'dan Değiştir / Seç...",
        panel_header_target_tree: "Canlı Drive Klasör Ağacı (Yüklenecek hedef klasörün ismine tıklayın)",
        btn_close: "Kapat ✕",
        label_upload_local_folders: "Yüklenecek Klasörler ve Dosyalar:",
        btn_add_local_folder: "Yerel Klasör Ekle...",
        panel_header_upload_list: "Yüklenecek Klasörler ve Dosyalar Listesi",
        btn_clear_list: "Listeyi Temizle",
        msg_no_local_folders: "Henüz yerel klasör eklenmedi. \"Yerel Klasör Ekle\" butonuna basarak klasör seçin.",
        btn_start_upload: "Seçilenleri Drive'a Yükle (Lokal -> GDrive)",
        label_minimize_to_tray: "Simge Durumuna Küçültüldüğünde Sistem Tepsisine (Saatin Yanına) Gizle",
        label_enable_notifications: "Masaüstü Bildirimleri Göster (İşlem bitiminde bildirim balonu)",
        label_enable_file_logging: "Dosya Log Kaydı Tut (Çalışma dizinindeki logs/ klasörüne)",
        btn_settings: "⚙️ Ayarla",
        modal_title_settings: "⚙️ Uygulama Ayarları & Seçenekler",
        btn_save_and_close: "Tamam / Kaydet",
        settings_log_section_title: "İşlem Günlüğü Logları",
        settings_log_section_desc: "Ekranda görünen log konsolunu temizler",
        btn_save_settings: "Ayarları Kaydet",
        btn_pause: "Duraklat",
        btn_resume: "Devam Et",
        btn_stop: "Durdur",
        btn_clear_log: "Logları Temizle",
        panel_header_log_console: "İşlem Günlüğü (Live Console)",
        status_idle: "Durum: Beklemede",
        msg_app_started: "Uygulama başlatıldı.",
        msg_config_saved: "Tüm yapılandırma ayarları ve klasör seçimleri kaydedildi!",
        msg_select_at_least_one_folder: "Lütfen senkronize etmek için en az bir klasör seçin.",
        msg_specify_local_path: "Lütfen yerel senkronizasyon yolunu belirtin.",
        msg_confirm_stop: "İşlemi durdurmak istediğinize emin misiniz?",
        msg_sync_finished: "Senkronizasyon başarıyla tamamlandı!",
        msg_sync_stopped: "Senkronizasyon durduruldu.",
        msg_upload_finished: "Google Drive yükleme işlemi başarıyla tamamlandı!",
        msg_upload_stopped: "Yükleme işlemi durduruldu.",
        modal_title_inspector: "Klasör ve Dosya Seçici",
        btn_confirm_selection: "Seçimi Uygula",
        progress_title: "İşlem İlerlemesi",
        progress_processing: "İşleniyor:",
        ctx_select_all: "Hepsini Seç",
        ctx_deselect_all: "Seçimleri Kaldır",
        ctx_toggle_select: "Seçimleri Tersine Çevir",
        modal_shortcut_hint: "Kısayollar: Ctrl+A: Tümünü Seç | Shift+A: Seçimleri Kaldır",
        tab_gmail: "📧 Gmail Ek Kaydedici",
        label_gmail_target_folder: "📁 Hedef Google Drive Klasörü:",
        label_gmail_grouping_type: "📂 Klasörleme / Gruplama Şekli:",
        opt_gmail_group_by_subject: "Konu Başlığına Göre ([YYYY-MM-DD] Konu / Dosyalar)",
        opt_gmail_group_by_date: "Mail Tarihine Göre (YYYY-MM-DD / Konu / Dosyalar)",
        label_gmail_start_date: "📅 Başlangıç Tarihi (YYYY-MM-DD):",
        label_gmail_end_date: "📅 Bitiş Tarihi (YYYY-MM-DD):",
        label_gmail_ndays_before: "⏳ Son N Gün (Tarih boşsa):",
        label_gmail_sender_filter: "✉️ Gönderen Filtresi (Noktalı virgül ';' ile ayırın):",
        label_gmail_allowed_ext: "📎 İzin Verilen Ek Uzantıları:",
        label_gmail_process_label: "🏷️ İşlendi Gmail Etiketi (Tekrar işlenmemesi için eklenir):",
        btn_start_gmail_save: "🚀 Ekleri Drive'a Kaydetmeye Başla",
        panel_header_gmail_tree: "Drive Klasör Yapısı (Eklerin kaydedileceği hedef klasörü seçin)",
        label_gmail_save_body_as_image: "🖼️ Mail İçeriğini ve Tüm Yanıtları Görsel (Resim - PNG) Olarak da Kaydet",
        label_sort_by: "Sırala:",
        sort_name_desc: "📅 İsim (Z ➔ A / Yeni Tarih Üstte)",
        sort_name_asc: "📅 İsim (A ➔ Z / Eski Tarih Üstte)",
        sort_date_desc: "🕒 Değiştirilme (En Yeni Üstte)",
        sort_date_asc: "🕒 Değiştirilme (En Eski Üstte)",
        panel_header_compare_tree: "Drive Klasör Yapısı (Karşılaştırılacak hedef klasörü seçin)",
        label_concurrent_workers: "⚡ Eşzamanlı İş Parçacığı (Worker):",
        label_max_speed: "🚀 Maksimum Hız Limiti (MB/s):",
        unit_workers: "İş Parçacığı",
        speed_unlimited_badge: "Sınırsız (Maksimum)",
        opt_speed_unlimited: "0 (Sınırsız)"
    }
};

let driveTreeSortOrder = localStorage.getItem('drive_tree_sort_order') || 'name_desc';

function sortDriveItems(items, sortOrder = driveTreeSortOrder) {
    if (!items || !Array.isArray(items) || items.length === 0) return items || [];
    const copy = [...items];
    copy.sort((a, b) => {
        if (a.is_folder !== b.is_folder) {
            return a.is_folder ? -1 : 1;
        }
        const nameA = a.name || '';
        const nameB = b.name || '';
        if (sortOrder === 'name_asc') {
            return nameA.localeCompare(nameB, undefined, { numeric: true, sensitivity: 'base' });
        } else if (sortOrder === 'name_desc') {
            return nameB.localeCompare(nameA, undefined, { numeric: true, sensitivity: 'base' });
        } else if (sortOrder === 'date_desc') {
            const timeA = a.modified_time ? new Date(a.modified_time).getTime() : 0;
            const timeB = b.modified_time ? new Date(b.modified_time).getTime() : 0;
            if (timeB !== timeA) return timeB - timeA;
            return nameB.localeCompare(nameA, undefined, { numeric: true, sensitivity: 'base' });
        } else if (sortOrder === 'date_asc') {
            const timeA = a.modified_time ? new Date(a.modified_time).getTime() : 0;
            const timeB = b.modified_time ? new Date(b.modified_time).getTime() : 0;
            if (timeA !== timeB) return timeA - timeB;
            return nameA.localeCompare(nameB, undefined, { numeric: true, sensitivity: 'base' });
        }
        return 0;
    });
    return copy;
}

function setupSortControls() {
    const sortSelects = document.querySelectorAll('.drive-tree-sort-select');
    sortSelects.forEach(select => {
        select.value = driveTreeSortOrder;
        select.addEventListener('change', (e) => {
            driveTreeSortOrder = e.target.value;
            localStorage.setItem('drive_tree_sort_order', driveTreeSortOrder);
            sortSelects.forEach(s => s.value = driveTreeSortOrder);

            if (compareDriveTreePanel && compareDriveTreePanel.style.display !== 'none') {
                loadCompareDriveFolderTree(configuredRootID);
            }
            if (targetDriveTreePanel && targetDriveTreePanel.style.display !== 'none') {
                loadTargetDriveFolderTree(configuredRootID);
            }
            if (gmailDriveTreePanel && gmailDriveTreePanel.style.display !== 'none') {
                loadGmailDriveFolderTree('root');
            }
            if (currentActiveTab === 'download') {
                loadDriveTree(configuredRootID);
            }
        });
    });
}

function updateConcurrentWorkersDisplay(val) {
    if (!concurrentWorkersVal) return;
    const count = parseInt(val) || 6;
    const unit = t('unit_workers') || 'İş Parçacığı';
    concurrentWorkersVal.textContent = `${count} ${unit}`;
}

function updateMaxSpeedDisplay(val) {
    if (!maxSpeedVal) return;
    const speed = parseInt(val) || 0;
    if (speed <= 0) {
        maxSpeedVal.textContent = t('speed_unlimited_badge') || 'Sınırsız (Maksimum)';
        maxSpeedVal.style.color = '#0d9488';
    } else {
        maxSpeedVal.textContent = `${speed} MB/s`;
        maxSpeedVal.style.color = '#2563eb';
    }
}

// Format very long folder and file names by taking start and end characters with 5 dots '.....'
function formatDisplayName(name, maxLen = 42) {
    if (!name || name.length <= maxLen) return name;
    const startLen = 20;
    const endLen = 17;
    return `${name.substring(0, startLen)}.....${name.substring(name.length - endLen)}`;
}

// Helper function to safely check child relationships across Windows / POSIX paths
function isChildOf(parentPath, childPath) {
    if (!parentPath || !childPath) return false;
    const p1 = parentPath.replace(/\\/g, '/').replace(/\/$/, '') + '/';
    const p2 = childPath.replace(/\\/g, '/');
    return p2.toLowerCase().startsWith(p1.toLowerCase()) && p2.length > p1.length;
}

// Custom App In-Window Dialogs (Eliminates "wails.localhost" browser prompt)
function showAppConfirm(message, title = '') {
    return new Promise((resolve) => {
        const modal = document.getElementById('app-dialog-modal');
        const titleEl = document.getElementById('app-dialog-title');
        const headerEl = document.getElementById('app-dialog-header');
        const msgEl = document.getElementById('app-dialog-message');
        const btnCancel = document.getElementById('btn-dialog-cancel');
        const btnConfirm = document.getElementById('btn-dialog-confirm');
        const btnClose = document.getElementById('btn-close-app-dialog');

        if (titleEl) titleEl.textContent = title;
        if (headerEl) headerEl.style.display = title ? 'flex' : 'none';

        if (msgEl) msgEl.textContent = message;
        if (btnCancel) btnCancel.style.display = 'inline-block';
        if (modal) modal.style.display = 'flex';

        function cleanup() {
            if (modal) modal.style.display = 'none';
            if (btnConfirm) btnConfirm.removeEventListener('click', onConfirm);
            if (btnCancel) btnCancel.removeEventListener('click', onCancel);
            if (btnClose) btnClose.removeEventListener('click', onCancel);
            document.removeEventListener('keydown', onKeyDown);
        }

        function onConfirm() {
            cleanup();
            resolve(true);
        }

        function onCancel() {
            cleanup();
            resolve(false);
        }

        function onKeyDown(e) {
            if (e.key === 'Escape') onCancel();
            if (e.key === 'Enter') onConfirm();
        }

        if (btnConfirm) btnConfirm.addEventListener('click', onConfirm);
        if (btnCancel) btnCancel.addEventListener('click', onCancel);
        if (btnClose) btnClose.addEventListener('click', onCancel);
        document.addEventListener('keydown', onKeyDown);

        if (btnConfirm) setTimeout(() => btnConfirm.focus(), 50);
    });
}

function showAppAlert(message, title = '') {
    return new Promise((resolve) => {
        const modal = document.getElementById('app-dialog-modal');
        const titleEl = document.getElementById('app-dialog-title');
        const headerEl = document.getElementById('app-dialog-header');
        const msgEl = document.getElementById('app-dialog-message');
        const btnCancel = document.getElementById('btn-dialog-cancel');
        const btnConfirm = document.getElementById('btn-dialog-confirm');
        const btnClose = document.getElementById('btn-close-app-dialog');

        if (titleEl) titleEl.textContent = title;
        if (headerEl) headerEl.style.display = title ? 'flex' : 'none';

        if (msgEl) msgEl.textContent = message;
        if (btnCancel) btnCancel.style.display = 'none';
        if (modal) modal.style.display = 'flex';

        function cleanup() {
            if (modal) modal.style.display = 'none';
            if (btnConfirm) btnConfirm.removeEventListener('click', onConfirm);
            if (btnClose) btnClose.removeEventListener('click', onConfirm);
            document.removeEventListener('keydown', onKeyDown);
        }

        function onConfirm() {
            cleanup();
            resolve(true);
        }

        function onKeyDown(e) {
            if (e.key === 'Escape' || e.key === 'Enter') onConfirm();
        }

        if (btnConfirm) btnConfirm.addEventListener('click', onConfirm);
        if (btnClose) btnClose.addEventListener('click', onConfirm);
        document.addEventListener('keydown', onKeyDown);

        if (btnConfirm) setTimeout(() => btnConfirm.focus(), 50);
    });
}

function showAppPrompt(message, defaultValue = '', title = '') {
    return new Promise((resolve) => {
        const modal = document.getElementById('app-dialog-modal');
        const titleEl = document.getElementById('app-dialog-title');
        const headerEl = document.getElementById('app-dialog-header');
        const msgEl = document.getElementById('app-dialog-message');
        const inputContainer = document.getElementById('app-dialog-input-container');
        const inputEl = document.getElementById('app-dialog-input');
        const btnCancel = document.getElementById('btn-dialog-cancel');
        const btnConfirm = document.getElementById('btn-dialog-confirm');
        const btnClose = document.getElementById('btn-close-app-dialog');

        if (titleEl) titleEl.textContent = title;
        if (headerEl) headerEl.style.display = title ? 'flex' : 'none';

        if (msgEl) msgEl.textContent = message;
        if (inputContainer) inputContainer.style.display = 'block';
        if (inputEl) {
            inputEl.value = defaultValue;
        }
        if (btnCancel) btnCancel.style.display = 'inline-block';
        if (modal) modal.style.display = 'flex';

        function cleanup() {
            if (modal) modal.style.display = 'none';
            if (inputContainer) inputContainer.style.display = 'none';
            if (btnConfirm) btnConfirm.removeEventListener('click', onConfirm);
            if (btnCancel) btnCancel.removeEventListener('click', onCancel);
            if (btnClose) btnClose.removeEventListener('click', onCancel);
            document.removeEventListener('keydown', onKeyDown);
        }

        function onConfirm() {
            const val = inputEl ? inputEl.value.trim() : '';
            cleanup();
            resolve(val);
        }

        function onCancel() {
            cleanup();
            resolve(null);
        }

        function onKeyDown(e) {
            if (e.key === 'Escape') onCancel();
            if (e.key === 'Enter') onConfirm();
        }

        if (btnConfirm) btnConfirm.addEventListener('click', onConfirm);
        if (btnCancel) btnCancel.addEventListener('click', onCancel);
        if (btnClose) btnClose.addEventListener('click', onCancel);
        document.addEventListener('keydown', onKeyDown);

        if (inputEl) {
            setTimeout(() => {
                inputEl.focus();
                inputEl.select();
            }, 50);
        }
    });
}

function openDriveContextMenu(e, folderID, folderName, nodeElement, refreshFunc) {
    e.preventDefault();
    e.stopPropagation();

    currentContextDriveFolderID = folderID;
    currentContextDriveFolderName = folderName;
    currentContextDriveNode = nodeElement;
    currentContextRefreshFunc = refreshFunc;

    if (!driveFolderContextMenu) return;

    let x = e.clientX;
    let y = e.clientY;

    driveFolderContextMenu.style.display = 'block';
    const menuWidth = driveFolderContextMenu.offsetWidth || 180;
    const menuHeight = driveFolderContextMenu.offsetHeight || 80;

    if (x + menuWidth > window.innerWidth) {
        x = window.innerWidth - menuWidth - 10;
    }
    if (y + menuHeight > window.innerHeight) {
        y = window.innerHeight - menuHeight - 10;
    }

    driveFolderContextMenu.style.left = `${x}px`;
    driveFolderContextMenu.style.top = `${y}px`;

    if (folderID === 'root' || (folderID === configuredRootID && folderName.includes('Kök'))) {
        if (ctxDriveRenameFolder) ctxDriveRenameFolder.style.display = 'none';
    } else {
        if (ctxDriveRenameFolder) ctxDriveRenameFolder.style.display = 'block';
    }
}

function hideDriveContextMenu() {
    if (driveFolderContextMenu) {
        driveFolderContextMenu.style.display = 'none';
    }
}

function setupDriveContextMenuListeners() {
    if (ctxDriveNewFolder) {
        ctxDriveNewFolder.addEventListener('click', async (e) => {
            e.stopPropagation();
            hideDriveContextMenu();
            const targetID = currentContextDriveFolderID || 'root';
            const targetNode = currentContextDriveNode;

            const newName = await showAppPrompt(
                `"${currentContextDriveFolderName || 'Drive'}" altında yeni bir klasör adı girin:`,
                '',
                '📁 Yeni Drive Klasörü Oluştur'
            );

            if (newName && newName.trim()) {
                try {
                    logAction('INFO', `Yeni Drive Klasörü oluşturuluyor: "${newName}"...`);
                    const created = await CreateDriveFolder(targetID, newName.trim());
                    showAppAlert(`"${created.name}" klasörü başarıyla oluşturuldu!`, 'Başarılı');

                    if (targetNode) {
                        const childrenContainer = targetNode.querySelector('.tree-children');
                        const toggler = targetNode.querySelector('.tree-toggler');
                        if (childrenContainer) {
                            childrenContainer.style.display = 'block';
                            if (toggler && toggler.textContent === '▶') toggler.textContent = '▼';
                        }
                        if (currentContextRefreshFunc) {
                            await currentContextRefreshFunc(targetNode, targetID);
                        }
                    }
                } catch (err) {
                    showAppAlert(`Klasör oluşturulurken hata oluştu: ${err}`, 'Hata');
                    logAction('ERROR', `Yeni klasör oluşturulamadı: ${err}`);
                }
            }
        });
    }

    if (ctxDriveRenameFolder) {
        ctxDriveRenameFolder.addEventListener('click', async (e) => {
            e.stopPropagation();
            hideDriveContextMenu();
            const folderID = currentContextDriveFolderID;
            const currentName = currentContextDriveFolderName;
            const targetNode = currentContextDriveNode;

            if (!folderID || folderID === 'root') {
                showAppAlert('Kök klasör yeniden adlandırılamaz.', 'Uyarı');
                return;
            }

            const newName = await showAppPrompt(
                `"${currentName}" için yeni ismi girin:`,
                currentName,
                '✏️ Drive Klasörünü Yeniden Adlandır'
            );

            if (newName && newName.trim() && newName.trim() !== currentName) {
                try {
                    logAction('INFO', `Drive Klasörü yeniden adlandırılıyor: "${currentName}" -> "${newName.trim()}"...`);
                    await RenameDriveFolder(folderID, newName.trim());
                    showAppAlert(`Klasör başarıyla "${newName.trim()}" olarak yeniden adlandırıldı!`, 'Başarılı');

                    if (targetNode) {
                        targetNode.dataset.name = newName.trim();
                        const label = targetNode.querySelector('.tree-label');
                        if (label) {
                            label.title = newName.trim();
                            label.textContent = `📁 ${formatDisplayName(newName.trim())}`;
                        }

                        if (uploadTargetDriveIDInput && uploadTargetDriveIDInput.value === folderID) {
                            const fullDrivePath = getTargetTreeNodeFullPath(targetNode);
                            uploadTargetDriveName = fullDrivePath;
                            if (uploadTargetDriveInput) {
                                uploadTargetDriveInput.value = uploadTargetDriveName;
                                uploadTargetDriveInput.title = uploadTargetDriveName;
                            }
                        }
                    }
                } catch (err) {
                    showAppAlert(`Klasör yeniden adlandırılırken hata oluştu: ${err}`, 'Hata');
                    logAction('ERROR', `Klasör yeniden adlandırılamadı: ${err}`);
                }
            }
        });
    }

    // Dismiss context menu on click/mousedown anywhere outside the menu (using capture phase)
    window.addEventListener('mousedown', (e) => {
        if (driveFolderContextMenu && driveFolderContextMenu.style.display !== 'none') {
            if (!driveFolderContextMenu.contains(e.target)) {
                hideDriveContextMenu();
            }
        }
    }, true);

    // Dismiss context menu on Escape key
    window.addEventListener('keydown', (e) => {
        if (e.key === 'Escape') {
            hideDriveContextMenu();
        }
    });

    // Dismiss context menu on scroll inside tree containers
    window.addEventListener('scroll', () => hideDriveContextMenu(), true);
}

// Initialize App
document.addEventListener('DOMContentLoaded', () => {
    setupTabNavigation();
    setupEventListeners();
    setupContextMenuAndShortcuts();
    setupWailsEvents();
    setupSortControls();
    setupDriveContextMenuListeners();
    loadInitialData();
    setupCompareTabLogic();
    setupGmailTabLogic();
});

function t(key, fallback = '') {
    if (translations && translations[key]) return translations[key];
    if (fallbackTranslations[currentLang] && fallbackTranslations[currentLang][key]) return fallbackTranslations[currentLang][key];
    if (fallbackTranslations['tr'] && fallbackTranslations['tr'][key]) return fallbackTranslations['tr'][key];
    return fallback || key;
}

async function loadLanguage(langCode) {
    currentLang = langCode || 'tr';
    langSelector.value = currentLang;

    if (currentLang === 'ar' || currentLang === 'fa') {
        document.body.setAttribute('dir', 'rtl');
    } else {
        document.body.removeAttribute('dir');
    }

    try {
        const jsonStr = await GetLanguageFile(currentLang);
        if (jsonStr) {
            translations = JSON.parse(jsonStr);
        } else {
            translations = fallbackTranslations[currentLang] || fallbackTranslations['tr'];
        }
    } catch (err) {
        translations = fallbackTranslations[currentLang] || fallbackTranslations['tr'];
    }

    applyTranslations();
}

function applyTranslations() {
    const elements = document.querySelectorAll('[data-i18n]');
    const langFallback = fallbackTranslations[currentLang] || {};
    const trFallback = fallbackTranslations['tr'] || {};

    elements.forEach(el => {
        const key = el.getAttribute('data-i18n');
        if (key) {
            const val = (translations && translations[key]) || langFallback[key] || trFallback[key];
            if (val) {
                if (key === 'app_title') {
                    el.textContent = `${val} v${APP_VERSION}`;
                } else {
                    el.textContent = val;
                }
            }
        }
    });

    const newTitle = `${t('app_title', 'Google Drive Senkronize Aracı')} v${APP_VERSION}`;
    document.title = newTitle;
    try {
        WindowSetTitle(newTitle);
    } catch (e) {}

    if (uploadTargetDriveInput) {
        uploadTargetDriveInput.value = uploadTargetDriveName;
        uploadTargetDriveInput.title = uploadTargetDriveName;
    }

    if (concurrentWorkersSlider) {
        updateConcurrentWorkersDisplay(concurrentWorkersSlider.value);
    }
    if (maxSpeedSlider) {
        updateMaxSpeedDisplay(maxSpeedSlider.value);
    }
    if (targetDriveFolderStatus) {
        targetDriveFolderStatus.innerHTML = `Seçilen Hedef Klasör: <strong>📂 ${uploadTargetDriveName}</strong>`;
        targetDriveFolderStatus.title = uploadTargetDriveName;
    }
    renderUploadPathsList();
}

function switchTab(tabName) {
    activeTab = tabName;

    // Reset active state for all tab buttons
    tabBtnDownload.classList.remove('active');
    tabBtnUpload.classList.remove('active');
    if (tabBtnCompare) tabBtnCompare.classList.remove('active');
    if (tabBtnGmail) tabBtnGmail.classList.remove('active');

    // Reset active state for all tab panels
    tabPanelDownload.classList.remove('active');
    tabPanelUpload.classList.remove('active');
    if (tabPanelCompare) tabPanelCompare.classList.remove('active');
    if (tabPanelGmail) tabPanelGmail.classList.remove('active');

    // Activate selected tab
    if (tabName === 'download') {
        tabBtnDownload.classList.add('active');
        tabPanelDownload.classList.add('active');
    } else if (tabName === 'upload') {
        tabBtnUpload.classList.add('active');
        tabPanelUpload.classList.add('active');
    } else if (tabName === 'compare') {
        if (tabBtnCompare) tabBtnCompare.classList.add('active');
        if (tabPanelCompare) tabPanelCompare.classList.add('active');
    } else if (tabName === 'gmail') {
        if (tabBtnGmail) tabBtnGmail.classList.add('active');
        if (tabPanelGmail) tabPanelGmail.classList.add('active');
    }

    const modeTitle = tabName === 'download' ? t('tab_download') : (tabName === 'upload' ? t('tab_upload') : (tabName === 'gmail' ? t('tab_gmail') : t('tab_compare')));
    const msg = (t('log_mode_changed') || 'Ekran moduna geçildi: {mode}').replace('{mode}', modeTitle);
    logAction('INFO', msg);
    autoSaveConfig();
}

function setupTabNavigation() {
    tabBtnDownload.addEventListener('click', () => switchTab('download'));
    tabBtnUpload.addEventListener('click', () => switchTab('upload'));
    if (tabBtnCompare) {
        tabBtnCompare.addEventListener('click', () => switchTab('compare'));
    }
    if (tabBtnGmail) {
        tabBtnGmail.addEventListener('click', () => switchTab('gmail'));
    }
}

function setupEventListeners() {
    langSelector.addEventListener('change', async (e) => {
        const selected = e.target.value;
        await loadLanguage(selected);
        const msg = (t('log_lang_changed') || 'Dil değiştirildi: {lang}').replace('{lang}', selected.toUpperCase());
        logAction('INFO', msg);
        autoSaveConfig();
    });

    btnBrowseLocal.addEventListener('click', async () => {
        const path = await SelectFolderDialog();
        if (path) {
            localPathInput.value = path;
            logAction('INFO', `Yerel hedef yol seçildi: ${path}`);
            autoSaveConfig();
        }
    });

    btnRefreshTree.addEventListener('click', () => {
        logAction('INFO', t('log_tree_refreshing'));
        loadFolderTree(configuredRootID);
    });

    btnChangeRoot.addEventListener('click', async () => {
        const newID = prompt("Yeni Google Drive Kök Klasör ID'sini girin (Kök dizin için 'root' yazın):", configuredRootID);
        if (newID !== null && newID.trim() !== '') {
            configuredRootID = newID.trim();
            const msg = (t('log_root_changed') || 'Yeni başlangıç klasör ID belirlendi: {id}').replace('{id}', configuredRootID);
            logAction('INFO', msg);
            loadFolderTree(configuredRootID);
            autoSaveConfig();
        }
    });

    btnSelectAll.addEventListener('click', () => {
        const checkboxes = treeContainer.querySelectorAll('.tree-checkbox');
        checkboxes.forEach(cb => cb.checked = true);
        logAction('INFO', t('log_all_selected'));
    });

    btnDeselectAll.addEventListener('click', () => {
        const checkboxes = treeContainer.querySelectorAll('.tree-checkbox');
        checkboxes.forEach(cb => cb.checked = false);
        logAction('INFO', t('log_all_deselected'));
    });

    btnStartSync.addEventListener('click', async () => {
        const localPath = localPathInput.value.trim();
        const targets = getSelectedFolderTargets();

        if (targets.length === 0) {
            await showAppAlert(t('msg_select_at_least_one_folder'));
            return;
        }
        if (!localPath) {
            await showAppAlert(t('msg_specify_local_path'));
            return;
        }

        autoSaveConfig();
        resetDownloadProgressBar();
        const msg = (t('log_download_starting') || '{count} klasör hedefli indirme başlatılıyor...').replace('{count}', targets.length);
        logAction('INFO', msg);
        const res = await StartSync(targets, localPath);
        if (res !== 'OK') {
            await showAppAlert(res);
        } else {
            updateDownloadButtonStates(true, false);
        }
    });

    btnBrowseTargetDriveFolder.addEventListener('click', () => {
        if (targetDriveTreePanel.style.display === 'none') {
            targetDriveTreePanel.style.display = 'flex';
            loadTargetDriveFolderTree(configuredRootID);
        } else {
            targetDriveTreePanel.style.display = 'none';
        }
    });

    btnCloseTargetTree.addEventListener('click', () => {
        targetDriveTreePanel.style.display = 'none';
    });

    async function addLocalPathToUpload(path) {
        if (!path) return false;
        const cleanPath = path.trim();
        if (!cleanPath || uploadLocalPaths.includes(cleanPath)) return false;

        uploadLocalPaths.push(cleanPath);
        if (!uploadItemCustomStates[cleanPath]) {
            uploadItemCustomStates[cleanPath] = {};
        }

        try {
            const meta = await GetPathMetadata(cleanPath);
            if (meta) {
                uploadPathMeta[cleanPath] = meta;
            }
        } catch (_) {}

        return true;
    }

    async function handleDroppedPaths(paths) {
        if (!paths) return;
        const pathList = Array.isArray(paths) ? paths : [paths];
        if (pathList.length === 0) return;

        // Auto-switch to upload tab so user immediately sees the dropped items
        switchTab('upload');

        let addedCount = 0;
        for (const p of pathList) {
            const added = await addLocalPathToUpload(p);
            if (added) addedCount++;
        }

        if (addedCount > 0) {
            renderUploadPathsList();
            const logTmpl = t('log_items_dropped') || 'Sürükle & Bırak ile {count} adet öğe listeye eklendi.';
            logAction('INFO', logTmpl.replace('{count}', addedCount));
            autoSaveConfig();
        }
    }

    btnBrowseUploadLocal.addEventListener('click', async () => {
        const path = await SelectFolderDialog();
        if (path) {
            const added = await addLocalPathToUpload(path);
            if (added) {
                renderUploadPathsList();
                const msg = (t('log_local_folder_added') || 'Yüklenecek yerel klasör eklendi: {path}').replace('{path}', path);
                logAction('INFO', msg);
                autoSaveConfig();
            }
        }
    });

    if (uploadDropZone) {
        uploadDropZone.addEventListener('click', () => {
            btnBrowseUploadLocal.click();
        });

        ['dragenter', 'dragover'].forEach(evt => {
            uploadDropZone.addEventListener(evt, (e) => {
                uploadDropZone.classList.add('drag-over');
            });
        });

        ['dragleave', 'dragend'].forEach(evt => {
            uploadDropZone.addEventListener(evt, (e) => {
                uploadDropZone.classList.remove('drag-over');
            });
        });

        uploadDropZone.addEventListener('drop', (e) => {
            uploadDropZone.classList.remove('drag-over');
            // Try extracting paths directly from HTML5 dataTransfer on Chromium/WebView2
            if (e.dataTransfer) {
                const paths = [];
                if (e.dataTransfer.files && e.dataTransfer.files.length > 0) {
                    for (let i = 0; i < e.dataTransfer.files.length; i++) {
                        const f = e.dataTransfer.files[i];
                        if (f.path) paths.push(f.path);
                    }
                }
                if (paths.length > 0) {
                    handleDroppedPaths(paths);
                }
            }
        });
    }

    // Register Wails OnFileDrop runtime handler
    if (typeof OnFileDrop === 'function') {
        try {
            OnFileDrop((x, y, paths) => {
                handleDroppedPaths(paths);
            }, false);
        } catch (err) {
            console.warn("OnFileDrop kayıt hatası:", err);
        }
    }

    // Listen to wails internal event directly
    EventsOn('wails:file-drop', (x, y, paths) => {
        if (Array.isArray(paths) && paths.length > 0) {
            handleDroppedPaths(paths);
        } else if (Array.isArray(x) && x.length > 0) {
            handleDroppedPaths(x);
        }
    });

    // Listen to backend startup event
    EventsOn('file:drop', (data) => {
        const paths = (data && data.paths) ? data.paths : data;
        handleDroppedPaths(paths);
    });

    btnClearUploadPaths.addEventListener('click', () => {
        uploadLocalPaths = [];
        uploadPathSelections = {};
        uploadItemCustomStates = {};
        uploadItemCustomDefaults = {};
        uploadPathMeta = {};
        renderUploadPathsList();
        logAction('INFO', t('log_list_cleared'));
        autoSaveConfig();
    });

    btnStartUpload.addEventListener('click', async () => {
        const targetDriveID = uploadTargetDriveIDInput.value.trim() || 'root';

        if (uploadLocalPaths.length === 0) {
            await showAppAlert(t('msg_no_local_folders'));
            return;
        }

        autoSaveConfig();
        resetUploadProgressBar();
        updateUploadProgressBar(0, 0, 'Yerel dosyalar ve alt klasör yapısı taranıyor...');
        syncStatus.textContent = 'Durum: Yerel dosyalar taranıyor ve analiz ediliyor...';
        const msg = (t('log_upload_starting') || '{count} yerel klasör için yükleme başlatılıyor...').replace('{count}', uploadLocalPaths.length);
        logAction('INFO', msg);

        // Sanitize uploadItemCustomStates map for backend Go engine (convert 'partial' to false)
        const sanitizedSelections = {};
        for (let rootPath in uploadItemCustomStates) {
            sanitizedSelections[rootPath] = {};
            for (let itemPath in uploadItemCustomStates[rootPath]) {
                const val = uploadItemCustomStates[rootPath][itemPath];
                sanitizedSelections[rootPath][itemPath] = (val === true);
            }
        }

        const res = await StartUpload(uploadLocalPaths, targetDriveID, sanitizedSelections);
        if (res !== 'OK') {
            await showAppAlert(res);
        } else {
            updateUploadButtonStates(true, false);
        }
    });

    btnCloseModal.addEventListener('click', () => {
        folderInspectorModal.style.display = 'none';
        modalContextMenu.style.display = 'none';
    });

    btnApplyModalSelection.addEventListener('click', () => {
        folderInspectorModal.style.display = 'none';
        modalContextMenu.style.display = 'none';
        calculateAndApplyModalSelections();
    });

    if (btnOpenSettings && settingsModal) {
        btnOpenSettings.addEventListener('click', () => {
            settingsModal.style.display = 'flex';
        });
    }

    if (btnCloseSettingsModal && settingsModal) {
        btnCloseSettingsModal.addEventListener('click', () => {
            settingsModal.style.display = 'none';
        });
    }

    if (btnSaveAndCloseSettings && settingsModal) {
        btnSaveAndCloseSettings.addEventListener('click', async () => {
            try {
                await autoSaveConfig();
                settingsModal.style.display = 'none';
                await showAppAlert(t('msg_config_saved'));
            } catch (err) {
                logAction('ERROR', `Ayarlar kaydedilemedi: ${err}`);
            }
        });
    }

    if (settingsModal) {
        settingsModal.addEventListener('click', (e) => {
            if (e.target === settingsModal) {
                settingsModal.style.display = 'none';
            }
        });
    }

    btnSaveSettings.addEventListener('click', async () => {
        try {
            await autoSaveConfig();
            await showAppAlert(t('msg_config_saved'));
        } catch (err) {
            logAction('ERROR', `Ayarlar kaydedilemedi: ${err}`);
        }
    });

    if (btnPauseDownload) {
        btnPauseDownload.addEventListener('click', () => {
            isDownloadPausedLocally = !isDownloadPausedLocally;
            updateDownloadButtonStates(true, isDownloadPausedLocally);
            if (isDownloadPausedLocally) {
                logAction('INFO', 'GDrive İndirme işlemi duraklatıldı.');
                PauseDownload().catch(err => logAction('ERROR', `İndirme duraklatılamadı: ${err}`));
            } else {
                logAction('INFO', 'GDrive İndirme işlemi devam ettiriliyor.');
                ResumeDownload().catch(err => logAction('ERROR', `İndirme devam ettirilemedi: ${err}`));
            }
        });
    }

    if (btnStopDownload) {
        btnStopDownload.addEventListener('click', async () => {
            const ok = await showAppConfirm(t('msg_confirm_stop'));
            if (ok) {
                btnStopDownload.disabled = true;
                if (btnPauseDownload) btnPauseDownload.disabled = true;
                logAction('WARNING', 'GDrive İndirme işlemi durduruluyor...');
                StopDownload().then(() => {
                    updateDownloadButtonStates(false, false);
                }).catch(err => {
                    logAction('ERROR', `İndirme durdurulamadı: ${err}`);
                    updateDownloadButtonStates(false, false);
                });
            }
        });
    }

    if (btnPauseUpload) {
        btnPauseUpload.addEventListener('click', () => {
            isUploadPausedLocally = !isUploadPausedLocally;
            updateUploadButtonStates(true, isUploadPausedLocally);
            if (isUploadPausedLocally) {
                logAction('INFO', 'Lokal Yükleme işlemi duraklatıldı.');
                PauseUpload().catch(err => logAction('ERROR', `Yükleme duraklatılamadı: ${err}`));
            } else {
                logAction('INFO', 'Lokal Yükleme işlemi devam ettiriliyor.');
                ResumeUpload().catch(err => logAction('ERROR', `Yükleme devam ettirilemedi: ${err}`));
            }
        });
    }

    if (btnStopUpload) {
        btnStopUpload.addEventListener('click', async () => {
            const ok = await showAppConfirm(t('msg_confirm_stop'));
            if (ok) {
                btnStopUpload.disabled = true;
                if (btnPauseUpload) btnPauseUpload.disabled = true;
                logAction('WARNING', 'Lokal Yükleme işlemi durduruluyor...');
                StopUpload().then(() => {
                    updateUploadButtonStates(false, false);
                }).catch(err => {
                    logAction('ERROR', `Yükleme durdurulamadı: ${err}`);
                    updateUploadButtonStates(false, false);
                });
            }
        });
    }

    btnClearLog.addEventListener('click', () => {
        logConsole.innerHTML = '';
        logAction('INFO', t('log_log_cleared'));
    });
}

function setupContextMenuAndShortcuts() {
    modalTreeContainer.addEventListener('contextmenu', (e) => {
        e.preventDefault();
        modalContextMenu.style.left = `${e.clientX}px`;
        modalContextMenu.style.top = `${e.clientY}px`;
        modalContextMenu.style.display = 'block';
    });

    document.addEventListener('click', (e) => {
        if (!modalContextMenu.contains(e.target)) {
            modalContextMenu.style.display = 'none';
        }
    });

    ctxSelectAll.addEventListener('click', () => {
        selectAllModalItems();
        modalContextMenu.style.display = 'none';
    });

    ctxDeselectAll.addEventListener('click', () => {
        deselectAllModalItems();
        modalContextMenu.style.display = 'none';
    });

    ctxToggleSelect.addEventListener('click', () => {
        toggleSelectModalItems();
        modalContextMenu.style.display = 'none';
    });

    document.addEventListener('keydown', (e) => {
        if (folderInspectorModal.style.display === 'flex') {
            if (e.ctrlKey && (e.key === 'a' || e.key === 'A')) {
                e.preventDefault();
                selectAllModalItems();
            } else if (e.shiftKey && (e.key === 'a' || e.key === 'A')) {
                e.preventDefault();
                deselectAllModalItems();
            }
        }
    });
}

function selectAllModalItems() {
    if (!activeInspectPath) return;
    uploadItemCustomDefaults[activeInspectPath] = true;
    
    const checkboxes = modalTreeContainer.querySelectorAll('.modal-checkbox');
    checkboxes.forEach(cb => {
        cb.checked = true;
        cb.indeterminate = false;
        const node = cb.closest('.tree-node');
        if (node && node.dataset.path) {
            uploadItemCustomStates[activeInspectPath][node.dataset.path] = true;
        }
    });

    if (uploadItemCustomStates[activeInspectPath]) {
        for (let key in uploadItemCustomStates[activeInspectPath]) {
            uploadItemCustomStates[activeInspectPath][key] = true;
        }
    }
    updateModalSelectedSummary();
}

function deselectAllModalItems() {
    if (!activeInspectPath) return;
    uploadItemCustomDefaults[activeInspectPath] = false;

    const checkboxes = modalTreeContainer.querySelectorAll('.modal-checkbox');
    checkboxes.forEach(cb => {
        cb.checked = false;
        cb.indeterminate = false;
        const node = cb.closest('.tree-node');
        if (node && node.dataset.path) {
            uploadItemCustomStates[activeInspectPath][node.dataset.path] = false;
        }
    });

    if (uploadItemCustomStates[activeInspectPath]) {
        for (let key in uploadItemCustomStates[activeInspectPath]) {
            uploadItemCustomStates[activeInspectPath][key] = false;
        }
    }
    updateModalSelectedSummary();
}

function toggleSelectModalItems() {
    if (!activeInspectPath) return;
    const checkboxes = modalTreeContainer.querySelectorAll('.modal-checkbox');
    checkboxes.forEach(cb => {
        cb.checked = !cb.checked;
        cb.indeterminate = false;
        const node = cb.closest('.tree-node');
        if (node && node.dataset.path) {
            uploadItemCustomStates[activeInspectPath][node.dataset.path] = cb.checked;
        }
    });
    updateModalSelectedSummary();
}

function recordModalItemState(checkbox) {
    if (!activeInspectPath) return;
    const node = checkbox.closest('.tree-node');
    if (!node || !node.dataset.path) return;

    const currentPath = node.dataset.path;
    const isChecked = checkbox.checked;
    checkbox.indeterminate = false;

    if (!uploadItemCustomStates[activeInspectPath]) {
        uploadItemCustomStates[activeInspectPath] = {};
    }
    const rootMap = uploadItemCustomStates[activeInspectPath];

    // Record user choice for this item
    rootMap[currentPath] = isChecked;

    // If it's a directory, cascade choice to all child nodes in DOM and memory
    if (node.dataset.isDir === 'true') {
        const childCheckboxes = node.querySelectorAll('.modal-checkbox');
        childCheckboxes.forEach(childCb => {
            childCb.checked = isChecked;
            childCb.indeterminate = false;
            const childNode = childCb.closest('.tree-node');
            if (childNode && childNode.dataset.path) {
                rootMap[childNode.dataset.path] = isChecked;
            }
        });

        // Also update memory for any deeper paths
        for (let key in rootMap) {
            if (isChildOf(currentPath, key)) {
                rootMap[key] = isChecked;
            }
        }
    }

    // Update indeterminate states upwards
    updateIndeterminateStates();
}

async function autoSaveConfig() {
    const localSyncPath = localPathInput.value.trim();
    const enableLogging = enableLoggingCheckbox.checked;
    const uploadTargetDriveID = uploadTargetDriveIDInput.value.trim() || 'root';

    const groupingRadio = document.querySelector('input[name="gmail-grouping-type"]:checked');
    const groupingType = groupingRadio ? groupingRadio.value : 'subject_grouped';

    const minimizeToTray = minimizeToTrayCheckbox ? minimizeToTrayCheckbox.checked : true;
    const enableNotifications = enableNotificationsCheckbox ? enableNotificationsCheckbox.checked : true;

    const cfgObj = {
        drive_folder_id: configuredRootID,
        local_sync_path: localSyncPath,
        enable_file_logging: enableLogging,
        minimize_to_tray: minimizeToTray,
        enable_notifications: enableNotifications,
        upload_target_drive_id: uploadTargetDriveID,
        upload_target_drive_name: uploadTargetDriveName,
        upload_local_paths: uploadLocalPaths,
        active_tab: activeTab,
        selected_language: currentLang,
        download_conflict_mode: downloadConflictModeSelect ? downloadConflictModeSelect.value : 'smart_skip',
        upload_conflict_mode: uploadConflictModeSelect ? uploadConflictModeSelect.value : 'smart_skip',
        concurrent_workers: concurrentWorkersSlider ? parseInt(concurrentWorkersSlider.value) || 6 : 6,
        max_speed_mbps: maxSpeedSlider ? parseInt(maxSpeedSlider.value) || 0 : 0,
        gmail_target_drive_folder_id: gmailTargetFolderIDInput ? gmailTargetFolderIDInput.value.trim() : '',
        gmail_target_drive_folder_name: gmailTargetFolderInput ? gmailTargetFolderInput.value.trim() : 'Gelen Maillerim',
        gmail_grouping_type: groupingType,
        gmail_allowed_extensions: gmailAllowedExt ? gmailAllowedExt.value.trim() : '',
        gmail_start_date: gmailStartDate ? gmailStartDate.value.trim() : '',
        gmail_end_date: gmailEndDate ? gmailEndDate.value.trim() : '',
        gmail_ndays_before: gmailNDaysBefore ? parseInt(gmailNDaysBefore.value) || 30 : 30,
        gmail_email_filter: gmailSenderFilter ? gmailSenderFilter.value.trim() : '',
        gmail_process_label_name: gmailProcessLabel ? gmailProcessLabel.value.trim() : "Drive'a Kaydedildi",
        gmail_save_body_as_image: gmailSaveBodyAsImage ? gmailSaveBodyAsImage.checked : false
    };

    try {
        await SaveConfig(cfgObj);
    } catch (err) {
        console.error("AutoSaveConfig hatası:", err);
    }
}

function renderUploadPathsList() {
    uploadPathsList.innerHTML = '';
    if (uploadLocalPaths.length === 0) {
        uploadPathsList.innerHTML = `<li class="empty-list-msg">${t('msg_no_local_folders')}</li>`;
        uploadLocalPathInput.value = '';
        return;
    }

    uploadLocalPathInput.value = uploadLocalPaths.join('; ');
    const removeBtnLabel = t('btn_remove', 'Kaldır');
    const inspectBtnLabel = t('btn_inspect', 'İçeriği Seç...');

    uploadLocalPaths.forEach((path, index) => {
        const li = document.createElement('li');
        const selInfo = uploadPathSelections[path];
        const meta = uploadPathMeta[path];
        const isFile = meta && !meta.is_dir;

        let badgeText = '📂 Tüm Dosya & Klasörler';
        let icon = '📂';

        if (isFile) {
            icon = '📄';
            const sizeStr = meta.size > 0 ? ` (${formatFileSize(meta.size)})` : '';
            badgeText = `📄 Tekil Dosya${sizeStr}`;
        } else if (selInfo && (selInfo.files >= 0 || selInfo.folders >= 0)) {
            badgeText = `📂 ${selInfo.files} Dosya, ${selInfo.folders} Alt Klasör Seçildi`;
        }

        const displayPath = formatDisplayName(path, 48);

        li.innerHTML = `
            <div class="path-info-group">
                <span class="path-text" title="${path}">${icon} ${displayPath}</span>
                <span class="path-count-badge">${badgeText}</span>
            </div>
            <div class="path-action-btns">
                ${!isFile ? `<button class="btn btn-outline btn-sm btn-inspect-path" data-path="${path}">${inspectBtnLabel}</button>` : ''}
                <button class="btn btn-outline-danger btn-sm btn-remove-path" data-index="${index}">${removeBtnLabel}</button>
            </div>
        `;

        if (!isFile) {
            const inspectBtn = li.querySelector('.btn-inspect-path');
            if (inspectBtn) {
                inspectBtn.addEventListener('click', () => {
                    openFolderInspectorModal(path);
                });
            }
        }

        li.querySelector('.btn-remove-path').addEventListener('click', (e) => {
            const idx = parseInt(e.target.dataset.index);
            const rmPath = uploadLocalPaths[idx];
            delete uploadPathSelections[rmPath];
            delete uploadItemCustomStates[rmPath];
            delete uploadItemCustomDefaults[rmPath];
            delete uploadPathMeta[rmPath];
            uploadLocalPaths.splice(idx, 1);
            renderUploadPathsList();
            autoSaveConfig();
        });

        uploadPathsList.appendChild(li);
    });
}

// Local Directory & File Inspector Modal Popup
async function openFolderInspectorModal(dirPath) {
    activeInspectPath = dirPath;
    modalPathTitle.textContent = `📂 ${dirPath}`;
    modalPathTitle.title = dirPath;
    modalTreeContainer.innerHTML = `<div class="tree-loading">${t('status_loading_folders')}</div>`;
    folderInspectorModal.style.display = 'flex';

    if (!uploadItemCustomStates[dirPath]) {
        uploadItemCustomStates[dirPath] = {};
    }

    try {
        const items = await GetLocalDirectoryContents(dirPath);
        modalTreeContainer.innerHTML = '';
        if (!items || items.length === 0) {
            modalTreeContainer.innerHTML = '<div class="tree-loading">Bu klasörün içi boş.</div>';
            return;
        }

        items.forEach(item => {
            const node = createLocalInspectorNode(item);
            modalTreeContainer.appendChild(node);
        });

        updateModalSelectedSummary();
    } catch (err) {
        modalTreeContainer.innerHTML = `<div class="tree-loading" style="color:var(--danger)">Hata: ${err}</div>`;
    }
}

function createLocalInspectorNode(item) {
    const node = document.createElement('div');
    node.className = `tree-node ${item.is_dir ? 'dir-node' : 'file-node'}`;
    node.dataset.path = item.path;
    node.dataset.isDir = item.is_dir;

    const content = document.createElement('div');
    content.className = 'tree-node-content';

    const toggler = document.createElement('span');
    toggler.className = 'tree-toggler';
    toggler.textContent = item.is_dir ? '▶' : '•';

    const checkbox = document.createElement('input');
    checkbox.type = 'checkbox';
    checkbox.className = 'tree-checkbox modal-checkbox';

    const rootStateMap = uploadItemCustomStates[activeInspectPath] || {};
    const savedState = rootStateMap[item.path];
    const defaultState = uploadItemCustomDefaults[activeInspectPath];

    if (savedState === 'partial') {
        checkbox.checked = false;
        checkbox.indeterminate = true;
        content.classList.add('partial-selected');
        const badge = document.createElement('span');
        badge.className = 'partial-badge';
        badge.textContent = `(Kısmi Seçim)`;
        content.appendChild(badge);
    } else if (typeof savedState !== 'undefined') {
        checkbox.checked = (savedState === true);
        checkbox.indeterminate = false;
    } else if (typeof defaultState !== 'undefined') {
        checkbox.checked = defaultState;
        checkbox.indeterminate = false;
    } else {
        const parentNode = node.parentElement ? node.parentElement.closest('.tree-node') : null;
        if (parentNode && parentNode.dataset.path && typeof rootStateMap[parentNode.dataset.path] !== 'undefined') {
            const parentState = rootStateMap[parentNode.dataset.path];
            if (parentState === 'partial') {
                checkbox.checked = false;
            } else {
                checkbox.checked = (parentState === true);
            }
        } else {
            checkbox.checked = true;
        }
        checkbox.indeterminate = false;
    }

    checkbox.addEventListener('change', () => {
        recordModalItemState(checkbox);
        updateModalSelectedSummary();
    });

    const label = document.createElement('span');
    label.className = 'tree-label';
    label.title = item.name;
    label.textContent = `${item.is_dir ? '📁' : '📄'} ${formatDisplayName(item.name)}`;

    content.appendChild(toggler);
    content.appendChild(checkbox);
    content.appendChild(label);
    node.appendChild(content);

    if (item.is_dir) {
        const childrenContainer = document.createElement('div');
        childrenContainer.className = 'tree-children';
        childrenContainer.style.display = 'none';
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
                    node.dataset.loaded = 'true';
                    try {
                        const subItems = await GetLocalDirectoryContents(item.path);
                        subItems.forEach(sub => {
                            const subNode = createLocalInspectorNode(sub);
                            childrenContainer.appendChild(subNode);
                        });
                        updateModalSelectedSummary();
                    } catch (err) {}
                }
            }
        });
    }

    return node;
}

function updateIndeterminateStates() {
    if (!activeInspectPath) return;
    const rootMap = uploadItemCustomStates[activeInspectPath] || {};

    const dirNodes = Array.from(modalTreeContainer.querySelectorAll('.tree-node.dir-node'));
    // Process from deepest to shallowest
    dirNodes.reverse().forEach(node => {
        const checkbox = node.querySelector('.modal-checkbox');
        const content = node.querySelector('.tree-node-content');
        const folderPath = node.dataset.path;
        if (!checkbox || !content || !folderPath) return;

        const childrenContainer = node.querySelector('.tree-children');
        const childNodes = childrenContainer ? Array.from(childrenContainer.children).filter(el => el.classList.contains('tree-node')) : [];

        let existingBadge = content.querySelector('.partial-badge');
        if (existingBadge) existingBadge.remove();

        if (childNodes.length > 0) {
            // Rendered DOM children (expanded folder)
            let totalChildren = 0;
            let checkedChildren = 0;
            let hasPartial = false;

            childNodes.forEach(childNode => {
                const childCb = childNode.querySelector('.modal-checkbox');
                if (!childCb) return;
                totalChildren++;
                if (childCb.indeterminate) {
                    hasPartial = true;
                } else if (childCb.checked) {
                    checkedChildren++;
                }
            });

            if (hasPartial || (checkedChildren > 0 && checkedChildren < totalChildren)) {
                checkbox.checked = false;
                checkbox.indeterminate = true;
                content.classList.add('partial-selected');
                rootMap[folderPath] = 'partial';

                const badge = document.createElement('span');
                badge.className = 'partial-badge';
                badge.textContent = `(Kısmi: ${checkedChildren}/${totalChildren})`;
                content.appendChild(badge);
            } else if (checkedChildren === totalChildren && totalChildren > 0) {
                checkbox.checked = true;
                checkbox.indeterminate = false;
                content.classList.remove('partial-selected');
                rootMap[folderPath] = true;
            } else {
                checkbox.checked = false;
                checkbox.indeterminate = false;
                content.classList.remove('partial-selected');
                rootMap[folderPath] = false;
            }
        } else {
            // Unrendered / Collapsed folder: TRUST rootMap[folderPath] without resetting!
            const saved = rootMap[folderPath];
            if (saved === 'partial') {
                checkbox.checked = false;
                checkbox.indeterminate = true;
                content.classList.add('partial-selected');
                const badge = document.createElement('span');
                badge.className = 'partial-badge';
                badge.textContent = `(Kısmi Seçim)`;
                content.appendChild(badge);
            } else if (saved === true) {
                checkbox.checked = true;
                checkbox.indeterminate = false;
                content.classList.remove('partial-selected');
            } else if (saved === false) {
                checkbox.checked = false;
                checkbox.indeterminate = false;
                content.classList.remove('partial-selected');
            }
        }
    });
}

function updateModalSelectedSummary() {
    updateIndeterminateStates();

    const checkedCheckboxes = modalTreeContainer.querySelectorAll('.modal-checkbox:checked');
    let fileCount = 0;
    let folderCount = 0;

    checkedCheckboxes.forEach(cb => {
        const node = cb.closest('.tree-node');
        if (node) {
            if (node.dataset.isDir === 'true') {
                folderCount++;
            } else {
                fileCount++;
            }
        }
    });

    modalSelectedSummary.textContent = `${fileCount} Dosya, ${folderCount} Klasör Seçildi`;
}

function calculateAndApplyModalSelections() {
    if (!activeInspectPath) return;

    const rootStateMap = uploadItemCustomStates[activeInspectPath] || {};
    let fileCount = 0;
    let folderCount = 0;

    const checkedCheckboxes = modalTreeContainer.querySelectorAll('.modal-checkbox:checked');
    checkedCheckboxes.forEach(cb => {
        const node = cb.closest('.tree-node');
        if (node) {
            if (node.dataset.isDir === 'true') {
                folderCount++;
            } else {
                fileCount++;
            }
        }
    });

    uploadPathSelections[activeInspectPath] = { files: fileCount, folders: folderCount };
    renderUploadPathsList();
    autoSaveConfig();
}

// Target Drive Folder Tree Generator
async function loadTargetDriveFolderTree(rootID) {
    targetTreeContainer.innerHTML = `<div class="tree-loading">${t('status_loading_folders')}</div>`;
    try {
        const rootDetails = await GetFolderDetails(rootID);
        const rootNode = createTargetTreeNode(rootDetails.id, rootDetails.name, true);
        targetTreeContainer.innerHTML = '';
        targetTreeContainer.appendChild(rootNode);

        await expandTargetFolderNode(rootNode, rootDetails.id);
    } catch (err) {
        targetTreeContainer.innerHTML = `<div class="tree-loading" style="color:var(--danger)">Klasörler yüklenemedi: ${err}</div>`;
    }
}

function getTargetTreeNodeFullPath(nodeElement) {
    const parts = [];
    let curr = nodeElement;
    while (curr && curr.classList && curr.classList.contains('tree-node')) {
        if (curr.dataset && curr.dataset.name) {
            parts.unshift(curr.dataset.name);
        }
        curr = curr.parentElement ? curr.parentElement.closest('.tree-node') : null;
    }
    if (parts.length === 0) return 'Google Drive Kök (root)';
    if (parts[0] === 'root') {
        parts[0] = 'Google Drive Kök (root)';
    }
    return parts.join(' / ');
}

function createTargetTreeNode(id, name, isExpanded = false) {
    const node = document.createElement('div');
    node.className = 'tree-node';
    node.dataset.id = id;
    node.dataset.name = name;

    const content = document.createElement('div');
    content.className = 'tree-node-content';

    const toggler = document.createElement('span');
    toggler.className = 'tree-toggler';
    toggler.textContent = isExpanded ? '▼' : '▶';

    const label = document.createElement('span');
    label.className = 'tree-label';
    label.style.fontWeight = '600';
    label.style.color = 'var(--primary)';
    label.title = name;
    label.textContent = `📁 ${formatDisplayName(name)}`;

    content.addEventListener('click', (e) => {
        e.stopPropagation();
        uploadTargetDriveIDInput.value = id;
        const fullDrivePath = getTargetTreeNodeFullPath(node);
        uploadTargetDriveName = fullDrivePath;
        if (uploadTargetDriveInput) {
            uploadTargetDriveInput.value = uploadTargetDriveName;
            uploadTargetDriveInput.title = uploadTargetDriveName;
        }
        if (targetDriveFolderStatus) {
            targetDriveFolderStatus.innerHTML = `Seçilen Hedef Klasör: <strong>📂 ${uploadTargetDriveName}</strong>`;
            targetDriveFolderStatus.title = uploadTargetDriveName;
        }
        const msg = (t('log_target_folder_selected') || 'Hedef Drive yükleme klasörü seçildi: {name}').replace('{name}', uploadTargetDriveName);
        logAction('INFO', msg);
        autoSaveConfig();
    });

    content.addEventListener('contextmenu', (e) => {
        openDriveContextMenu(e, id, name, node, expandTargetFolderNode);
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
                await expandTargetFolderNode(node, id);
            }
        }
    });

    return node;
}

async function expandTargetFolderNode(nodeElement, parentID) {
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
        childrenContainer.style.display = 'block';

        const sorted = sortDriveItems(subfolders);
        sorted.forEach(item => {
            const childNode = createTargetTreeNode(item.id, item.name, false);
            childrenContainer.appendChild(childNode);
        });
    } catch (err) {
        togglerText(nodeElement, '▶');
        logAction('ERROR', `Hedef alt klasörler alınamadı (${parentID}): ${err}`);
    }
}

let processedBytesCount = 0;
let totalBytesToProcess = 0;

function formatBytesProgress(processedBytes, totalBytes) {
    if (!totalBytes || totalBytes <= 0) return '';
    const proc = Math.max(0, processedBytes || 0);
    const tot = totalBytes;

    const k = 1024;
    if (tot >= k * k * k) { // GB
        const divisor = k * k * k;
        const procGB = (proc / divisor).toFixed(2).replace('.', ',');
        const totGB = (tot / divisor).toFixed(2).replace('.', ',');
        return ` (${procGB} GB / ${totGB} GB)`;
    } else if (tot >= k * k) { // MB
        const divisor = k * k;
        const procMB = (proc / divisor).toFixed(2).replace('.', ',');
        const totMB = (tot / divisor).toFixed(2).replace('.', ',');
        return ` (${procMB} MB / ${totMB} MB)`;
    } else if (tot >= k) { // KB
        const divisor = k;
        const procKB = (proc / divisor).toFixed(2).replace('.', ',');
        const totKB = (tot / divisor).toFixed(2).replace('.', ',');
        return ` (${procKB} KB / ${totKB} KB)`;
    } else { // Bytes
        return ` (${proc} B / ${tot} B)`;
    }
}

function resetDownloadProgressBar() {
    if (syncProgressCard) syncProgressCard.style.display = 'block';
    if (downloadProgressSection) downloadProgressSection.style.display = 'block';
    if (downloadProgressBarFill) downloadProgressBarFill.style.width = '0%';
    if (downloadProgressPercent) downloadProgressPercent.textContent = '0% (0 / 0 Dosya)';
    if (downloadProgressCurrentFile) downloadProgressCurrentFile.textContent = '-';
}

function updateDownloadProgressBar(processed, total, currentFile, processedBytes, totalBytes) {
    if (syncProgressCard) syncProgressCard.style.display = 'block';
    if (downloadProgressSection) downloadProgressSection.style.display = 'block';
    const percent = total > 0 ? Math.min(100, Math.round((processed / total) * 100)) : 0;
    if (downloadProgressBarFill) downloadProgressBarFill.style.width = `${percent}%`;
    const bytesFormatted = formatBytesProgress(processedBytes, totalBytes);
    if (downloadProgressPercent) downloadProgressPercent.textContent = `${percent}% (${processed} / ${total} Dosya)${bytesFormatted}`;
    if (currentFile && downloadProgressCurrentFile) downloadProgressCurrentFile.textContent = currentFile;
}

function resetUploadProgressBar() {
    if (syncProgressCard) syncProgressCard.style.display = 'block';
    if (uploadProgressSection) uploadProgressSection.style.display = 'block';
    if (uploadProgressBarFill) uploadProgressBarFill.style.width = '0%';
    if (uploadProgressPercent) uploadProgressPercent.textContent = '0% (0 / 0 Dosya)';
    if (uploadProgressCurrentFile) uploadProgressCurrentFile.textContent = '-';
}

function updateUploadProgressBar(processed, total, currentFile, processedBytes, totalBytes) {
    if (syncProgressCard) syncProgressCard.style.display = 'block';
    if (uploadProgressSection) uploadProgressSection.style.display = 'block';
    const percent = total > 0 ? Math.min(100, Math.round((processed / total) * 100)) : 0;
    if (uploadProgressBarFill) uploadProgressBarFill.style.width = `${percent}%`;
    const bytesFormatted = formatBytesProgress(processedBytes, totalBytes);
    if (uploadProgressPercent) uploadProgressPercent.textContent = `${percent}% (${processed} / ${total} Dosya)${bytesFormatted}`;
    if (currentFile && uploadProgressCurrentFile) uploadProgressCurrentFile.textContent = currentFile;
}

function resetGmailProgressBar() {
    if (syncProgressCard) syncProgressCard.style.display = 'block';
    if (gmailProgressSection) gmailProgressSection.style.display = 'block';
    if (gmailProgressBarFill) gmailProgressBarFill.style.width = '0%';
    if (gmailProgressPercent) gmailProgressPercent.textContent = '0% (0 / 0 Mail)';
    if (gmailProgressCurrentMail) gmailProgressCurrentMail.textContent = '-';
}

function updateGmailProgressBar(processed, total, currentMail) {
    if (syncProgressCard) syncProgressCard.style.display = 'block';
    if (gmailProgressSection) gmailProgressSection.style.display = 'block';
    const percent = total > 0 ? Math.min(100, Math.round((processed / total) * 100)) : 0;
    if (gmailProgressBarFill) gmailProgressBarFill.style.width = `${percent}%`;
    if (gmailProgressPercent) gmailProgressPercent.textContent = `${percent}% (${processed} / ${total} Mail)`;
    if (currentMail && gmailProgressCurrentMail) gmailProgressCurrentMail.textContent = currentMail;
}

function resetProgressBar() {
    resetDownloadProgressBar();
    resetUploadProgressBar();
    resetGmailProgressBar();
}

function updateProgressBar(processed, total, currentFile, processedBytes, totalBytes) {
    updateUploadProgressBar(processed, total, currentFile, processedBytes, totalBytes);
}

function setupWailsEvents() {
    EventsOn('log:message', (data) => {
        renderLogToConsole(data.level, data.message);
    });

    EventsOn('upload:start', (data) => {
        if (uploadProgressSection) uploadProgressSection.style.display = 'block';
        if (uploadProgressBarFill) uploadProgressBarFill.style.width = '0%';
        if (uploadProgressPercent) uploadProgressPercent.textContent = `0% (0 / ${data.total || 0})`;
        if (uploadProgressCurrentFile) uploadProgressCurrentFile.textContent = 'Yükleme başlatılıyor...';
        syncStatus.textContent = 'Durum: Yükleniyor...';
        updateUploadButtonStates(true, false);
    });

    EventsOn('sync:start', (data) => {
        if (downloadProgressSection) downloadProgressSection.style.display = 'block';
        if (downloadProgressBarFill) downloadProgressBarFill.style.width = '0%';
        if (downloadProgressPercent) downloadProgressPercent.textContent = `0% (0 / ${data.total || 0})`;
        if (downloadProgressCurrentFile) downloadProgressCurrentFile.textContent = 'İndirme başlatılıyor...';
        syncStatus.textContent = 'Durum: İndiriliyor...';
        updateDownloadButtonStates(true, false);
    });

    EventsOn('upload:progress', (data) => {
        if (uploadProgressSection) uploadProgressSection.style.display = 'block';
        if (typeof data === 'object' && data !== null) {
            const processed = data.processed || 0;
            const total = data.total || 1;
            const currentFile = data.current_file || '';
            const procBytes = data.processed_bytes || 0;
            const totBytes = data.total_bytes || 0;
            const percent = Math.min(100, Math.round((processed / total) * 100));
            const bytesFormatted = formatBytesProgress(procBytes, totBytes);
            if (uploadProgressBarFill) uploadProgressBarFill.style.width = `${percent}%`;
            if (uploadProgressPercent) uploadProgressPercent.textContent = `${percent}% (${processed} / ${total} Dosya)${bytesFormatted}`;
            if (currentFile && uploadProgressCurrentFile) {
                uploadProgressCurrentFile.textContent = formatDisplayName(currentFile, 55);
                uploadProgressCurrentFile.title = currentFile;
            }
        }
        syncStatus.textContent = 'Durum: Yükleniyor...';
    });

    EventsOn('upload:scan_progress', (data) => {
        if (uploadProgressSection) uploadProgressSection.style.display = 'block';
        if (data && data.current_file && uploadProgressCurrentFile) {
            uploadProgressCurrentFile.textContent = `🔍 Taranıyor: ${formatDisplayName(data.current_file, 55)}`;
            uploadProgressCurrentFile.title = data.current_file;
            syncStatus.textContent = 'Durum: Yerel Klasör Taranıyor...';
        }
    });

    EventsOn('sync:scan_progress', (data) => {
        if (downloadProgressSection) downloadProgressSection.style.display = 'block';
        if (data && data.current_file && downloadProgressCurrentFile) {
            downloadProgressCurrentFile.textContent = `🔍 Drive Taranıyor: ${formatDisplayName(data.current_file, 55)}`;
            downloadProgressCurrentFile.title = data.current_file;
            syncStatus.textContent = 'Durum: Drive Taranıyor...';
        }
    });

    EventsOn('sync:progress', (data) => {
        if (downloadProgressSection) downloadProgressSection.style.display = 'block';
        if (typeof data === 'object' && data !== null) {
            const processed = data.processed || 0;
            const total = data.total || 1;
            const currentFile = data.current_file || '';
            const procBytes = data.processed_bytes || 0;
            const totBytes = data.total_bytes || 0;
            const percent = Math.min(100, Math.round((processed / total) * 100));
            const bytesFormatted = formatBytesProgress(procBytes, totBytes);
            if (downloadProgressBarFill) downloadProgressBarFill.style.width = `${percent}%`;
            if (downloadProgressPercent) downloadProgressPercent.textContent = `${percent}% (${processed} / ${total} Dosya)${bytesFormatted}`;
            if (currentFile && downloadProgressCurrentFile) {
                downloadProgressCurrentFile.textContent = formatDisplayName(currentFile, 55);
                downloadProgressCurrentFile.title = currentFile;
            }
        }
        syncStatus.textContent = 'Durum: İndiriliyor...';
    });

    EventsOn('sync:finished', (data) => {
        updateDownloadButtonStates(false, false);
        const msg = data.stopped ? t('msg_sync_stopped') : t('msg_sync_finished');
        const total = data.total || 0;
        const procBytes = data.processed_bytes || 0;
        const totBytes = data.total_bytes || 0;
        const bytesFormatted = formatBytesProgress(procBytes, totBytes);
        syncStatus.textContent = `Durum: ${msg}`;
        if (downloadProgressBarFill) downloadProgressBarFill.style.width = '100%';
        if (downloadProgressPercent) downloadProgressPercent.textContent = `100% (${data.processed || total} / ${total} Dosya)${bytesFormatted}`;
        showAppAlert(data.stopped ? t('msg_sync_stopped') : t('msg_sync_finished'));
    });

    EventsOn('upload:finished', (data) => {
        updateUploadButtonStates(false, false);
        const msg = data.stopped ? t('msg_upload_stopped') : t('msg_upload_finished');
        const total = data.total || 0;
        const procBytes = data.processed_bytes || 0;
        const totBytes = data.total_bytes || 0;
        const bytesFormatted = formatBytesProgress(procBytes, totBytes);
        syncStatus.textContent = `Durum: ${msg}`;
        if (uploadProgressBarFill) uploadProgressBarFill.style.width = '100%';
        if (uploadProgressPercent) uploadProgressPercent.textContent = `100% (${data.processed || total} / ${total} Dosya)${bytesFormatted}`;
        showAppAlert(data.stopped ? t('msg_upload_stopped') : t('msg_upload_finished'));
    });

    EventsOn('gmail:start', (data) => {
        const total = data && data.total_mails ? data.total_mails : 0;
        if (gmailProgressSection) gmailProgressSection.style.display = 'block';
        if (gmailProgressBarFill) gmailProgressBarFill.style.width = '0%';
        if (gmailProgressPercent) gmailProgressPercent.textContent = `0% (0 / ${total} E-Posta)`;
        if (gmailProgressCurrentMail) gmailProgressCurrentMail.textContent = 'Gmail taranıyor...';
        syncStatus.textContent = 'Durum: Gmail E-postaları Taranıyor...';
        updateGmailButtonStates(true, false);
    });

    EventsOn('gmail:progress', (data) => {
        if (data) {
            if (gmailProgressSection) gmailProgressSection.style.display = 'block';
            const processed = data.processed_mails || 0;
            const total = data.total_mails || 1;
            const saved = data.saved_files || 0;
            const subj = data.current_subject || '';
            const percent = Math.min(100, Math.round((processed / total) * 100));
            if (gmailProgressBarFill) gmailProgressBarFill.style.width = `${percent}%`;
            if (gmailProgressPercent) gmailProgressPercent.textContent = `${percent}% (${processed} / ${total} E-Posta, ${saved} Ek Kaydedildi)`;
            if (subj && gmailProgressCurrentMail) {
                gmailProgressCurrentMail.textContent = `✉️ ${formatDisplayName(subj, 50)}`;
                gmailProgressCurrentMail.title = subj;
            }
            syncStatus.textContent = "Durum: Ekler Drive'a Kaydediliyor...";
        }
    });

    EventsOn('gmail:finished', (data) => {
        updateGmailButtonStates(false, false);
        const processed = data.processed_mails || 0;
        const saved = data.saved_files || 0;
        const msg = data.stopped ? 'Gmail ek kaydetme işlemi durduruldu.' : `Gmail ek kaydetme tamamlandı! ${processed} e-posta işlendi, ${saved} ek Drive'a kaydedildi.`;
        syncStatus.textContent = `Durum: ${msg}`;
        if (gmailProgressBarFill) gmailProgressBarFill.style.width = '100%';
        if (gmailProgressPercent) gmailProgressPercent.textContent = `100% (${processed} E-Posta, ${saved} Ek Kaydedildi)`;
        showAppAlert(msg);
    });
}

async function loadInitialData() {
    try {
        document.title = `Google Drive Senkronize Aracı v${APP_VERSION}`;

        const cfg = await GetConfig();
        if (cfg) {
            if (cfg.selected_language) {
                currentLang = cfg.selected_language;
            }
            if (cfg.drive_folder_id) configuredRootID = cfg.drive_folder_id;
            if (cfg.local_sync_path) localPathInput.value = cfg.local_sync_path;
            if (cfg.download_conflict_mode && downloadConflictModeSelect) {
                downloadConflictModeSelect.value = cfg.download_conflict_mode;
            }
            if (cfg.upload_conflict_mode && uploadConflictModeSelect) {
                uploadConflictModeSelect.value = cfg.upload_conflict_mode;
            }
            if (typeof cfg.enable_file_logging !== 'undefined') {
                enableLoggingCheckbox.checked = cfg.enable_file_logging;
            }
            if (typeof cfg.minimize_to_tray !== 'undefined' && minimizeToTrayCheckbox) {
                minimizeToTrayCheckbox.checked = cfg.minimize_to_tray;
            }
            if (typeof cfg.enable_notifications !== 'undefined' && enableNotificationsCheckbox) {
                enableNotificationsCheckbox.checked = cfg.enable_notifications;
            }
            if (cfg.concurrent_workers && concurrentWorkersSlider) {
                concurrentWorkersSlider.value = cfg.concurrent_workers;
                updateConcurrentWorkersDisplay(cfg.concurrent_workers);
            } else if (concurrentWorkersSlider) {
                updateConcurrentWorkersDisplay(concurrentWorkersSlider.value);
            }
            if (typeof cfg.max_speed_mbps !== 'undefined' && maxSpeedSlider) {
                maxSpeedSlider.value = cfg.max_speed_mbps;
                updateMaxSpeedDisplay(cfg.max_speed_mbps);
            } else if (maxSpeedSlider) {
                updateMaxSpeedDisplay(maxSpeedSlider.value);
            }
            if (cfg.upload_target_drive_id) {
                uploadTargetDriveIDInput.value = cfg.upload_target_drive_id;
            }
            if (cfg.upload_target_drive_name) {
                uploadTargetDriveName = cfg.upload_target_drive_name;
            }
            if (cfg.upload_local_paths && Array.isArray(cfg.upload_local_paths)) {
                uploadLocalPaths = cfg.upload_local_paths;
                uploadLocalPaths.forEach(p => {
                    if (!uploadItemCustomStates[p]) {
                        uploadItemCustomStates[p] = {};
                    }
                });
                renderUploadPathsList();
                Promise.all(uploadLocalPaths.map(async (p) => {
                    try {
                        const meta = await GetPathMetadata(p);
                        if (meta) uploadPathMeta[p] = meta;
                    } catch (_) {}
                })).then(() => {
                    renderUploadPathsList();
                });
            }
            if (cfg.gmail_target_drive_folder_id && gmailTargetFolderIDInput) {
                gmailTargetFolderIDInput.value = cfg.gmail_target_drive_folder_id;
            }
            if (cfg.gmail_target_drive_folder_name && gmailTargetFolderInput) {
                gmailTargetFolderInput.value = cfg.gmail_target_drive_folder_name;
            }
            if (cfg.gmail_grouping_type) {
                const radio = document.querySelector(`input[name="gmail-grouping-type"][value="${cfg.gmail_grouping_type}"]`);
                if (radio) radio.checked = true;
            }
            if (cfg.gmail_allowed_extensions && gmailAllowedExt) {
                gmailAllowedExt.value = cfg.gmail_allowed_extensions;
            }
            if (cfg.gmail_start_date && gmailStartDate) {
                gmailStartDate.value = cfg.gmail_start_date;
            }
            if (cfg.gmail_end_date && gmailEndDate) {
                gmailEndDate.value = cfg.gmail_end_date;
            }
            if (cfg.gmail_ndays_before && gmailNDaysBefore) {
                gmailNDaysBefore.value = cfg.gmail_ndays_before;
            }
            if (cfg.gmail_email_filter && gmailSenderFilter) {
                gmailSenderFilter.value = cfg.gmail_email_filter;
            }
            if (cfg.gmail_process_label_name && gmailProcessLabel) {
                gmailProcessLabel.value = cfg.gmail_process_label_name;
            }
            if (typeof cfg.gmail_save_body_as_image !== 'undefined' && gmailSaveBodyAsImage) {
                gmailSaveBodyAsImage.checked = cfg.gmail_save_body_as_image;
            }
            if (cfg.active_tab) {
                switchTab(cfg.active_tab);
            } else {
                switchTab('download');
            }
        }

        await loadLanguage(currentLang);

        const isAuth = await EnsureAuthenticated();
        if (isAuth) {
            loadFolderTree(configuredRootID);

            if (!cfg || !cfg.upload_target_drive_name) {
                const uploadTargetID = uploadTargetDriveIDInput.value.trim() || 'root';
                try {
                    const details = await GetFolderDetails(uploadTargetID);
                    uploadTargetDriveName = details.name;
                    if (uploadTargetDriveInput) {
                        uploadTargetDriveInput.value = uploadTargetDriveName;
                        uploadTargetDriveInput.title = uploadTargetDriveName;
                    }
                    if (targetDriveFolderStatus) {
                        targetDriveFolderStatus.innerHTML = `Seçilen Hedef Klasör: <strong>📂 ${uploadTargetDriveName}</strong>`;
                        targetDriveFolderStatus.title = uploadTargetDriveName;
                    }
                } catch (e) {}
            }
        } else {
            treeContainer.innerHTML = `<div class="tree-loading">${t('status_folder_list_failed')}</div>`;
        }
    } catch (err) {
        logAction('ERROR', `Açılış hatası: ${err}`);
    }
}

async function loadFolderTree(rootID) {
    treeStatus.textContent = t('status_loading_folders');
    treeContainer.innerHTML = `<div class="tree-loading">${t('status_loading_folders')}</div>`;

    try {
        const rootDetails = await GetFolderDetails(rootID);
        const rootNode = createTreeNode(rootDetails.id, rootDetails.name, true);
        treeContainer.innerHTML = '';
        treeContainer.appendChild(rootNode);

        await expandFolderNode(rootNode, rootDetails.id);
        treeStatus.textContent = t('status_folder_list_loaded');
    } catch (err) {
        treeStatus.textContent = t('status_folder_list_failed');
        logAction('ERROR', `Klasör ağacı hatası: ${err}`);
        treeContainer.innerHTML = `<div class="tree-loading" style="color:var(--danger)">Hata: ${err}</div>`;
    }
}

function formatFileSize(bytes) {
    if (!bytes || bytes <= 0) return '0 B';
    const k = 1024;
    const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
    const i = Math.floor(Math.log(bytes) / Math.log(k));
    return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i];
}

function getFileIconAndExt(name, mimeType = '') {
    const n = (name || '').toLowerCase();
    if (mimeType === 'application/vnd.google-apps.spreadsheet' || n.endsWith('.xlsx') || n.endsWith('.xls') || n.endsWith('.csv')) {
        return { icon: '📊', ext: (n.endsWith('.xlsx') || n.endsWith('.xls') || n.endsWith('.csv')) ? '' : '.xlsx' };
    }
    if (mimeType === 'application/vnd.google-apps.document' || n.endsWith('.docx') || n.endsWith('.doc')) {
        return { icon: '📝', ext: (n.endsWith('.docx') || n.endsWith('.doc')) ? '' : '.docx' };
    }
    if (mimeType === 'application/vnd.google-apps.presentation' || n.endsWith('.pptx') || n.endsWith('.ppt')) {
        return { icon: '📽️', ext: (n.endsWith('.pptx') || n.endsWith('.ppt')) ? '' : '.pptx' };
    }
    if (mimeType === 'application/vnd.google-apps.drawing' || n.endsWith('.png') || n.endsWith('.jpg') || n.endsWith('.jpeg')) {
        return { icon: '🎨', ext: (n.endsWith('.png') || n.endsWith('.jpg') || n.endsWith('.jpeg')) ? '' : '.png' };
    }
    if (n.endsWith('.pdf')) return { icon: '📕', ext: '' };
    if (n.endsWith('.zip') || n.endsWith('.rar') || n.endsWith('.7z')) return { icon: '📦', ext: '' };
    if (n.endsWith('.exe') || n.endsWith('.msi')) return { icon: '⚙️', ext: '' };
    return { icon: '📄', ext: '' };
}

function createTreeNode(id, name, isExpanded = false, isFolder = true, size = 0, mimeType = '') {
    const node = document.createElement('div');
    node.className = 'tree-node';
    node.dataset.id = id;
    node.dataset.name = name;
    node.dataset.isFolder = isFolder ? 'true' : 'false';

    const content = document.createElement('div');
    content.className = 'tree-node-content';

    const toggler = document.createElement('span');
    toggler.className = 'tree-toggler';
    if (isFolder) {
        toggler.textContent = isExpanded ? '▼' : '▶';
    } else {
        toggler.textContent = '•';
        toggler.style.visibility = 'hidden';
    }

    const checkbox = document.createElement('input');
    checkbox.type = 'checkbox';
    checkbox.className = 'tree-checkbox';
    checkbox.dataset.id = id;

    checkbox.addEventListener('change', (e) => {
        const childCheckboxes = node.querySelectorAll('.tree-checkbox');
        childCheckboxes.forEach(cb => {
            cb.checked = e.target.checked;
        });
    });

    const label = document.createElement('span');
    label.className = 'tree-label';
    label.title = name;
    if (isFolder) {
        label.textContent = `📁 ${formatDisplayName(name)}`;
        label.style.fontWeight = '600';
    } else {
        const { icon, ext } = getFileIconAndExt(name, mimeType);
        const displayName = formatDisplayName(name + ext);
        const sizeStr = size > 0 ? ` (${formatFileSize(size)})` : '';
        label.textContent = `${icon} ${displayName}${sizeStr}`;
        label.style.fontWeight = '400';
    }

    content.appendChild(toggler);
    content.appendChild(checkbox);
    content.appendChild(label);
    node.appendChild(content);

    if (isFolder) {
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
                    await expandFolderNode(node, id);
                }
            }
        });
    }

    return node;
}

async function expandFolderNode(nodeElement, parentID) {
    const childrenContainer = nodeElement.querySelector('.tree-children');
    if (!childrenContainer) return;
    togglerText(nodeElement, '⏳');

    try {
        const items = await GetDriveItems(parentID);
        nodeElement.dataset.loaded = 'true';

        if (!items || items.length === 0) {
            togglerText(nodeElement, '•');
            return;
        }

        togglerText(nodeElement, '▼');
        childrenContainer.style.display = 'block';

        const sorted = sortDriveItems(items);
        sorted.forEach(item => {
            const childNode = createTreeNode(item.id, item.name, false, item.is_folder, item.size, item.mime_type);
            childrenContainer.appendChild(childNode);
        });
    } catch (err) {
        togglerText(nodeElement, '▶');
        logAction('ERROR', `Drive öğeleri alınamadı (${parentID}): ${err}`);
    }
}

function togglerText(nodeElement, text) {
    const toggler = nodeElement.querySelector('.tree-toggler');
    if (toggler) toggler.textContent = text;
}

function getSelectedFolderTargets() {
    const targets = [];
    const checkedCheckboxes = treeContainer.querySelectorAll('.tree-checkbox:checked');

    checkedCheckboxes.forEach(cb => {
        const folderID = cb.dataset.id;
        if (!folderID) return;

        const nodeElement = cb.closest('.tree-node');
        if (!nodeElement) return;

        // If an ancestor folder of this node is ALREADY checked, skip this child so we don't duplicate
        let parent = nodeElement.parentElement ? nodeElement.parentElement.closest('.tree-node') : null;
        let isAncestorChecked = false;
        while (parent) {
            const parentCb = parent.querySelector(':scope > .tree-node-content > .tree-checkbox');
            if (parentCb && parentCb.checked) {
                isAncestorChecked = true;
                break;
            }
            parent = parent.parentElement ? parent.parentElement.closest('.tree-node') : null;
        }
        if (isAncestorChecked) {
            return;
        }

        const labelEl = nodeElement.querySelector(':scope > .tree-node-content > .tree-label');
        const folderName = nodeElement.dataset.name || (labelEl ? labelEl.title : '');

        let relativePath = '';
        if (folderID === 'root' || folderID === configuredRootID) {
            relativePath = '';
        } else {
            relativePath = folderName;
        }

        targets.push({ id: folderID, relative_path: relativePath });
    });

    return targets;
}

function updateDownloadButtonStates(isRunning, isPaused) {
    isDownloadRunning = isRunning;
    isDownloadPausedLocally = isPaused;
    if (btnStartSync) btnStartSync.disabled = isRunning;
    if (btnRefreshTree) btnRefreshTree.disabled = isRunning;
    if (btnChangeRoot) btnChangeRoot.disabled = isRunning;
    if (btnSelectAll) btnSelectAll.disabled = isRunning;
    if (btnDeselectAll) btnDeselectAll.disabled = isRunning;

    if (btnPauseDownload) {
        btnPauseDownload.disabled = !isRunning;
        btnPauseDownload.textContent = isPaused ? t('btn_resume') : t('btn_pause');
    }
    if (btnStopDownload) {
        btnStopDownload.disabled = !isRunning;
    }
}

function updateUploadButtonStates(isRunning, isPaused) {
    isUploadRunning = isRunning;
    isUploadPausedLocally = isPaused;
    if (btnStartUpload) btnStartUpload.disabled = isRunning;
    if (btnBrowseUploadLocal) btnBrowseUploadLocal.disabled = isRunning;

    if (btnPauseUpload) {
        btnPauseUpload.disabled = !isRunning;
        btnPauseUpload.textContent = isPaused ? t('btn_resume') : t('btn_pause');
    }
    if (btnStopUpload) {
        btnStopUpload.disabled = !isRunning;
    }
}

function updateDriveButtonStates(isRunning, isPaused) {
    updateDownloadButtonStates(isRunning, isPaused);
    updateUploadButtonStates(isRunning, isPaused);
}

function updateGmailButtonStates(isRunning, isPaused) {
    isGmailPausedLocally = isPaused;
    if (btnStartGmailSave) btnStartGmailSave.disabled = isRunning;

    if (btnPauseGmail) {
        btnPauseGmail.disabled = !isRunning;
        btnPauseGmail.textContent = isPaused ? t('btn_resume') : t('btn_pause');
    }
    if (btnStopGmail) {
        btnStopGmail.disabled = !isRunning;
    }
}

function updateButtonStates(isRunning, isPaused) {
    updateDriveButtonStates(isRunning, isPaused);
}

function logAction(level, message) {
    LogFromUI(level, message).catch(() => {
        renderLogToConsole(level, message);
    });
}

function stripDriveIDsFromMessage(msg) {
    if (!msg) return '';
    let clean = msg
        .replace(/\s*\((?:Folder |Parent |Hedef Drive |Hedef |İndirme )?ID:\s*[^)]+\)/gi, '')
        .replace(/(?:Hedef|Hedef ID|İndirme ID):\s*['"]?[a-zA-Z0-9_\-]{20,50}['"]?\s*,?/gi, '')
        .replace(/\b[a-zA-Z0-9_\-]{25,50}\b/g, '')
        .replace(/\(\s*\)/g, '')
        .replace(/\s{2,}/g, ' ')
        .replace(/\s+,/g, ',')
        .trim();
    return clean;
}

function renderLogToConsole(level, message) {
    const line = document.createElement('div');
    line.className = `log-line log-${level.toLowerCase()}`;
    const timestamp = new Date().toLocaleTimeString();
    const cleanMessage = stripDriveIDsFromMessage(message);
    line.textContent = `[${timestamp}] ${cleanMessage}`;
    logConsole.appendChild(line);
    logConsole.scrollTop = logConsole.scrollHeight;
}

// ==========================================
// PHASE 3: COMPARE & DIFF ENGINE HANDLERS
// ==========================================
const tabBtnCompare = document.getElementById('tab-btn-compare');
const tabPanelCompare = document.getElementById('tab-panel-compare');
const compareLocalPathInput = document.getElementById('compare-local-path-input');
const btnBrowseCompareLocal = document.getElementById('btn-browse-compare-local');
const compareDrivePathInput = document.getElementById('compare-drive-path-input');
const compareDriveFolderId = document.getElementById('compare-drive-folder-id');
const btnBrowseCompareDrive = document.getElementById('btn-browse-compare-drive');
const compareDriveTreePanel = document.getElementById('compare-drive-tree-panel');
const compareDriveTreeContainer = document.getElementById('compare-drive-tree-container');
const btnCloseCompareDriveTree = document.getElementById('btn-close-compare-drive-tree');
const btnRunCompare = document.getElementById('btn-run-compare');

const compareSummaryBar = document.getElementById('compare-summary-bar');
const badgeSummaryTotal = document.getElementById('badge-summary-total');
const badgeSummarySynced = document.getElementById('badge-summary-synced');
const badgeSummaryModified = document.getElementById('badge-summary-modified');
const badgeSummaryLocal = document.getElementById('badge-summary-local');
const badgeSummaryDrive = document.getElementById('badge-summary-drive');
const badgeSummaryConflict = document.getElementById('badge-summary-conflict');

const compareFilterBar = document.getElementById('compare-filter-bar');
const compareActionBar = document.getElementById('compare-action-bar');
const btnCompareUploadSelected = document.getElementById('btn-compare-upload-selected');
const btnCompareDownloadSelected = document.getElementById('btn-compare-download-selected');
const btnCompareAutoSync = document.getElementById('btn-compare-auto-sync');

const compareSplitView = document.getElementById('compare-split-view');
const compareLocalContainer = document.getElementById('compare-local-container');
const compareDriveContainer = document.getElementById('compare-drive-container');
const compareLocalSubtitle = document.getElementById('compare-local-subtitle');
const compareDriveSubtitle = document.getElementById('compare-drive-subtitle');

let compareRawData = null;
let compareCurrentFilter = 'all';

function setupCompareTabLogic() {
    if (!tabBtnCompare) return;

    tabBtnCompare.addEventListener('click', () => {
        switchTab('compare');
    });

    btnBrowseCompareLocal.addEventListener('click', async () => {
        const path = await SelectFolderDialog();
        if (path) {
            compareLocalPathInput.value = path;
            logAction('INFO', `Karşılaştırma için yerel klasör seçildi: ${path}`);
        }
    });

    btnBrowseCompareDrive.addEventListener('click', async () => {
        if (compareDriveTreePanel.style.display === 'none' || !compareDriveTreePanel.style.display) {
            compareDriveTreePanel.style.display = 'flex';
            loadCompareDriveFolderTree(configuredRootID);
        } else {
            compareDriveTreePanel.style.display = 'none';
        }
    });

    btnCloseCompareDriveTree.addEventListener('click', () => {
        compareDriveTreePanel.style.display = 'none';
    });

    btnRunCompare.addEventListener('click', async () => {
        const localPath = compareLocalPathInput.value.trim();
        const driveID = compareDriveFolderId.value.trim() || 'root';

        if (!localPath) {
            await showAppAlert('Lütfen karşılaştırılacak bir yerel klasör seçin.');
            return;
        }

        btnRunCompare.disabled = true;
        btnRunCompare.textContent = '⏳ Karşılaştırılıyor...';
        logAction('INFO', `Karşılaştırma başlatılıyor: '${localPath}' ↔ Drive ('${compareDrivePathInput.value}')`);

        try {
            const res = await CompareFolders(localPath, driveID);
            compareRawData = res;
            renderCompareResults(res);
            logAction('INFO', `Karşılaştırma tamamlandı. Toplam ${res.summary.total_items} öğe analiz edildi.`);
        } catch (err) {
            logAction('ERROR', `Karşılaştırma hatası: ${err}`);
            await showAppAlert(`Karşılaştırma hatası: ${err}`);
        } finally {
            btnRunCompare.disabled = false;
            btnRunCompare.textContent = '🔍 Karşılaştır & Fark Bul';
        }
    });

    const filterRadios = document.querySelectorAll('input[name="compare-filter"]');
    filterRadios.forEach(radio => {
        radio.addEventListener('change', (e) => {
            compareCurrentFilter = e.target.value;
            if (compareRawData) {
                renderCompareTrees(compareRawData.items);
            }
        });
    });

    // Synchronized scroll between Local and Drive compare columns
    let isSyncingScroll = false;
    compareLocalContainer.addEventListener('scroll', () => {
        if (!isSyncingScroll) {
            isSyncingScroll = true;
            compareDriveContainer.scrollTop = compareLocalContainer.scrollTop;
            setTimeout(() => { isSyncingScroll = false; }, 20);
        }
    });
    compareDriveContainer.addEventListener('scroll', () => {
        if (!isSyncingScroll) {
            isSyncingScroll = true;
            compareLocalContainer.scrollTop = compareDriveContainer.scrollTop;
            setTimeout(() => { isSyncingScroll = false; }, 20);
        }
    });

    btnCompareUploadSelected.addEventListener('click', async () => {
        if (!compareRawData || !compareRawData.items) return;
        const localRoot = compareLocalPathInput.value.trim();
        const targetDriveID = compareDriveFolderId.value.trim() || 'root';

        const uploadItems = compareRawData.items.filter(item => 
            item.status === 'local_only' || (item.status === 'modified' && item.newer_side === 'local')
        );

        if (uploadItems.length === 0) {
            await showAppAlert('Yüklenecek farklı veya güncel yerel dosya bulunamadı.');
            return;
        }

        const ok = await showAppConfirm(`${uploadItems.length} adet farklı yerel dosya Google Drive'a yüklensin mi?`);
        if (ok) {
            uploadLocalPaths = [localRoot];
            uploadTargetDriveIDInput.value = targetDriveID;
            uploadTargetDriveName = compareDrivePathInput.value;

            // Build precise selection map so ONLY selected diff items are scanned/uploaded
            const selMap = {};
            selMap[localRoot] = false;
            uploadItems.forEach(item => {
                if (item.local_path) {
                    selMap[item.local_path] = true;
                }
            });
            uploadItemCustomStates[localRoot] = selMap;

            renderUploadPathsList();
            switchTab('upload');
            btnStartUpload.click();
        }
    });

    btnCompareDownloadSelected.addEventListener('click', async () => {
        if (!compareRawData || !compareRawData.items) return;
        const localRoot = compareLocalPathInput.value.trim();
        const targetDriveID = compareDriveFolderId.value.trim() || 'root';

        const downloadItems = compareRawData.items.filter(item =>
            item.status === 'drive_only' || (item.status === 'modified' && item.newer_side === 'drive')
        );

        if (downloadItems.length === 0) {
            await showAppAlert('İndirilecek farklı veya güncel Drive dosyası bulunamadı.');
            return;
        }

        const ok = await showAppConfirm(`${downloadItems.length} adet farklı Drive dosyası bilgisayarınıza indirilsin mi?`);
        if (ok) {
            const targets = [{
                id: targetDriveID,
                relative_path: ""
            }];
            localPathInput.value = localRoot;
            resetDownloadProgressBar();
            logAction('INFO', `Karşılaştırma sonucundaki ${downloadItems.length} dosya için Drive'dan indirme başlatılıyor... Hedef: '${localRoot}'`);
            const res = await StartSync(targets, localRoot);
            if (res !== 'OK') {
                await showAppAlert(res);
            } else {
                updateButtonStates(true, false);
            }
        }
    });

    btnCompareAutoSync.addEventListener('click', async () => {
        if (!compareRawData || !compareRawData.items) return;
        const summary = compareRawData.summary;
        const diffCount = summary.modified_count + summary.local_only_count + summary.drive_only_count;

        if (diffCount === 0) {
            await showAppAlert('Tüm dosyalar zaten birebir güncel! Aksiyon gerekmiyor.');
            return;
        }

        const ok = await showAppConfirm(`Akıllı İki Yönlü Eşitleme Başlatılsın mı?\n\n- ${summary.local_only_count} Yerel dosya Drive'a yüklenecek\n- ${summary.drive_only_count} Drive dosyası Lokale indirilecek\n- ${summary.modified_count} Değişen dosyada YENİ OLAN eskisinin üzerine yazılacak`);
        if (ok) {
            const uploadItems = compareRawData.items.filter(item => 
                item.status === 'local_only' || (item.status === 'modified' && item.newer_side === 'local')
            );
            const downloadItems = compareRawData.items.filter(item =>
                item.status === 'drive_only' || (item.status === 'modified' && item.newer_side === 'drive')
            );

            if (uploadItems.length > 0) {
                btnCompareUploadSelected.click();
            } else if (downloadItems.length > 0) {
                btnCompareDownloadSelected.click();
            }
        }
    });
}

function renderCompareResults(result) {
    if (!result || !result.summary) return;

    compareSummaryBar.style.display = 'flex';
    compareFilterBar.style.display = 'flex';
    compareActionBar.style.display = 'flex';
    compareSplitView.style.display = 'flex';

    const s = result.summary;
    badgeSummaryTotal.textContent = `Toplam: ${s.total_items}`;
    badgeSummarySynced.textContent = `🟢 Birebir Aynı: ${s.synced_count}`;
    badgeSummaryModified.textContent = `🟡 Değişmiş: ${s.modified_count}`;
    badgeSummaryLocal.textContent = `🔵 Sadece Lokalde: ${s.local_only_count}`;
    badgeSummaryDrive.textContent = `🟠 Sadece Drive'da: ${s.drive_only_count}`;
    badgeSummaryConflict.textContent = `🔴 Çakışan: ${s.conflict_count}`;

    compareLocalSubtitle.textContent = `${compareLocalPathInput.value} (${formatBytesProgress(s.total_local_bytes, s.total_local_bytes)})`;
    compareDriveSubtitle.textContent = `${compareDrivePathInput.value} (${formatBytesProgress(s.total_drive_bytes, s.total_drive_bytes)})`;

    renderCompareTrees(result.items);
}

function renderCompareTrees(items) {
    compareLocalContainer.innerHTML = '';
    compareDriveContainer.innerHTML = '';

    if (!items || items.length === 0) {
        compareLocalContainer.innerHTML = '<div class="tree-loading">Hiç öğe bulunamadı.</div>';
        compareDriveContainer.innerHTML = '<div class="tree-loading">Hiç öğe bulunamadı.</div>';
        return;
    }

    const filtered = items.filter(item => {
        if (compareCurrentFilter === 'all') return true;
        if (compareCurrentFilter === 'diffs_only') return item.status !== 'synced';
        if (compareCurrentFilter === 'local_only') return item.status === 'local_only';
        if (compareCurrentFilter === 'drive_only') return item.status === 'drive_only';
        if (compareCurrentFilter === 'modified') return item.status === 'modified';
        return true;
    });

    if (filtered.length === 0) {
        compareLocalContainer.innerHTML = '<div class="tree-loading">Filtre kriterine uygun öğe yok.</div>';
        compareDriveContainer.innerHTML = '<div class="tree-loading">Filtre kriterine uygun öğe yok.</div>';
        return;
    }

    filtered.forEach(item => {
        const rowClass = `row-status-${item.status}`;
        const icon = item.is_dir ? '📁' : '📄';

        const localRow = document.createElement('div');
        localRow.className = `compare-row ${rowClass}`;
        if (item.status === 'drive_only') {
            localRow.innerHTML = `<span class="compare-row-info" style="color:var(--text-muted); font-style:italic;">- (Sadece Drive'da var) -</span>`;
        } else {
            const sizeStr = item.is_dir ? 'Klasör' : formatBytesProgress(item.local_size, item.local_size);
            localRow.innerHTML = `
                <span class="compare-row-info" title="${item.local_path}">${icon} ${formatDisplayName(item.relative_path, 38)}</span>
                <span class="compare-row-meta"><span>${sizeStr}</span></span>
            `;
        }
        compareLocalContainer.appendChild(localRow);

        const driveRow = document.createElement('div');
        driveRow.className = `compare-row ${rowClass}`;
        if (item.status === 'local_only') {
            driveRow.innerHTML = `<span class="compare-row-info" style="color:var(--text-muted); font-style:italic;">- (Sadece Lokalde var) -</span>`;
        } else {
            const sizeStr = item.is_dir ? 'Klasör' : formatBytesProgress(item.drive_size, item.drive_size);
            driveRow.innerHTML = `
                <span class="compare-row-info" title="${item.relative_path}">${icon} ${formatDisplayName(item.relative_path, 38)}</span>
                <span class="compare-row-meta"><span>${sizeStr}</span></span>
            `;
        }
        compareDriveContainer.appendChild(driveRow);
    });
}

async function loadCompareDriveFolderTree(rootID) {
    compareDriveTreeContainer.innerHTML = `<div class="tree-loading">${t('status_loading_folders')}</div>`;
    try {
        const rootDetails = await GetFolderDetails(rootID);
        const rootNode = createCompareTargetTreeNode(rootDetails.id, rootDetails.name, true);
        compareDriveTreeContainer.innerHTML = '';
        compareDriveTreeContainer.appendChild(rootNode);
        await expandCompareTargetFolderNode(rootNode, rootDetails.id);
    } catch (err) {
        compareDriveTreeContainer.innerHTML = `<div class="tree-loading" style="color:var(--danger)">Klasörler yüklenemedi: ${err}</div>`;
    }
}

function createCompareTargetTreeNode(id, name, isExpanded = false) {
    const node = document.createElement('div');
    node.className = 'tree-node';
    node.dataset.id = id;
    node.dataset.name = name;

    const content = document.createElement('div');
    content.className = 'tree-node-content';

    const toggler = document.createElement('span');
    toggler.className = 'tree-toggler';
    toggler.textContent = isExpanded ? '▼' : '▶';

    const label = document.createElement('span');
    label.className = 'tree-label';
    label.style.fontWeight = '600';
    label.style.color = 'var(--primary)';
    label.title = name;
    label.textContent = `📁 ${formatDisplayName(name)}`;

    content.addEventListener('click', (e) => {
        e.stopPropagation();
        compareDriveFolderId.value = id;
        const fullDrivePath = getTargetTreeNodeFullPath(node);
        compareDrivePathInput.value = fullDrivePath;
        compareDriveTreePanel.style.display = 'none';
        logAction('INFO', `Karşılaştırma için Drive klasörü seçildi: ${fullDrivePath}`);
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

async function expandCompareTargetFolderNode(nodeElement, parentID) {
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
        childrenContainer.style.display = 'block';

        const sorted = sortDriveItems(subfolders);
        sorted.forEach(item => {
            const childNode = createCompareTargetTreeNode(item.id, item.name, false);
            childrenContainer.appendChild(childNode);
        });
    } catch (err) {
        togglerText(nodeElement, '▶');
        logAction('ERROR', `Alt klasörler alınamadı (${parentID}): ${err}`);
    }
}

// ==========================================
// PHASE 4: GMAIL ATTACHMENT SAVER HANDLERS
// ==========================================
function setupGmailTabLogic() {
    if (btnBrowseGmailDrive) {
        btnBrowseGmailDrive.addEventListener('click', () => {
            if (gmailDriveTreePanel.style.display === 'none') {
                gmailDriveTreePanel.style.display = 'flex';
                loadGmailDriveFolderTree('root');
            } else {
                gmailDriveTreePanel.style.display = 'none';
            }
        });
    }

    if (btnCloseGmailDriveTree) {
        btnCloseGmailDriveTree.addEventListener('click', () => {
            gmailDriveTreePanel.style.display = 'none';
        });
    }

    if (btnStartGmailSave) {
        btnStartGmailSave.addEventListener('click', async () => {
            const groupingRadio = document.querySelector('input[name="gmail-grouping-type"]:checked');
            const groupingType = groupingRadio ? groupingRadio.value : 'subject_grouped';

            const cfg = {
                target_drive_folder_id: gmailTargetFolderIDInput.value.trim(),
                target_drive_folder_name: gmailTargetFolderInput.value.trim() || 'Gelen Maillerim',
                grouping_type: groupingType,
                allowed_extensions: gmailAllowedExt.value.trim(),
                start_date: gmailStartDate.value.trim(),
                end_date: gmailEndDate.value.trim(),
                n_days_before: parseInt(gmailNDaysBefore.value) || 30,
                email_filter: gmailSenderFilter.value.trim(),
                process_label_name: gmailProcessLabel.value.trim() || "Drive'a Kaydedildi",
                save_body_as_image: gmailSaveBodyAsImage ? gmailSaveBodyAsImage.checked : false
            };

            autoSaveConfig();
            resetGmailProgressBar();
            logAction('INFO', `Gmail ek kaydetme işlemi başlatılıyor (Hedef Klasör: ${cfg.target_drive_folder_name}, Gruplama: ${cfg.grouping_type})...`);

            try {
                await StartGmailAttachmentSave(cfg);
                updateGmailButtonStates(true, false);
            } catch (err) {
                await showAppAlert(`Hata: ${err}`);
                logAction('ERROR', `Gmail kaydetme başlatılamadı: ${err}`);
            }
        });
    }

    if (btnPauseGmail) {
        btnPauseGmail.addEventListener('click', () => {
            isGmailPausedLocally = !isGmailPausedLocally;
            updateGmailButtonStates(true, isGmailPausedLocally);
            if (isGmailPausedLocally) {
                logAction('INFO', 'Gmail ek kaydetme işlemi duraklatıldı.');
                PauseGmailAttachmentSave().catch(err => logAction('ERROR', `Gmail duraklatılamadı: ${err}`));
            } else {
                logAction('INFO', 'Gmail ek kaydetme işlemi devam ettiriliyor.');
                ResumeGmailAttachmentSave().catch(err => logAction('ERROR', `Gmail devam ettirilemedi: ${err}`));
            }
        });
    }

    if (btnStopGmail) {
        btnStopGmail.addEventListener('click', async () => {
            const confirmed = await showAppConfirm(t('msg_confirm_stop'));
            if (confirmed) {
                btnStopGmail.disabled = true;
                if (btnPauseGmail) btnPauseGmail.disabled = true;
                logAction('WARNING', 'Gmail ek kaydetme durduruluyor...');
                StopGmailAttachmentSave().then(() => {
                    updateGmailButtonStates(false, false);
                }).catch(err => {
                    logAction('ERROR', `Gmail durdurulamadı: ${err}`);
                    updateGmailButtonStates(false, false);
                });
            }
        });
    }

    if (gmailSaveBodyAsImage) {
        gmailSaveBodyAsImage.addEventListener('change', autoSaveConfig);
    }
    if (downloadConflictModeSelect) {
        downloadConflictModeSelect.addEventListener('change', autoSaveConfig);
    }
    if (uploadConflictModeSelect) {
        uploadConflictModeSelect.addEventListener('change', autoSaveConfig);
    }
    if (minimizeToTrayCheckbox) {
        minimizeToTrayCheckbox.addEventListener('change', autoSaveConfig);
    }
    if (enableNotificationsCheckbox) {
        enableNotificationsCheckbox.addEventListener('change', autoSaveConfig);
    }
    if (enableLoggingCheckbox) {
        enableLoggingCheckbox.addEventListener('change', autoSaveConfig);
    }
    if (concurrentWorkersSlider) {
        concurrentWorkersSlider.addEventListener('input', (e) => {
            updateConcurrentWorkersDisplay(e.target.value);
        });
        concurrentWorkersSlider.addEventListener('change', autoSaveConfig);
    }
    if (maxSpeedSlider) {
        maxSpeedSlider.addEventListener('input', (e) => {
            updateMaxSpeedDisplay(e.target.value);
        });
        maxSpeedSlider.addEventListener('change', autoSaveConfig);
    }
}

async function loadGmailDriveFolderTree(rootID) {
    gmailDriveTreeContainer.innerHTML = `<div class="tree-loading">Drive klasörleri taranıyor...</div>`;
    try {
        const rootDetails = await GetFolderDetails(rootID);
        const rootNode = createGmailTargetTreeNode(rootDetails.id, rootDetails.name, true);
        gmailDriveTreeContainer.innerHTML = '';
        gmailDriveTreeContainer.appendChild(rootNode);
        await expandGmailTargetFolderNode(rootNode, rootDetails.id);
    } catch (err) {
        gmailDriveTreeContainer.innerHTML = `<div class="tree-loading" style="color:var(--danger)">Klasörler yüklenemedi: ${err}</div>`;
    }
}

function createGmailTargetTreeNode(id, name, isExpanded = false) {
    const node = document.createElement('div');
    node.className = 'tree-node target-tree-node';
    node.dataset.id = id;
    node.dataset.name = name;

    const content = document.createElement('div');
    content.className = 'tree-node-content target-tree-node-content';

    const toggler = document.createElement('span');
    toggler.className = 'tree-toggler';
    toggler.textContent = isExpanded ? '▼' : '▶';

    const label = document.createElement('span');
    label.className = 'tree-label';
    label.style.fontWeight = '600';
    label.style.color = 'var(--primary)';
    label.title = name;
    label.textContent = `📁 ${formatDisplayName(name)}`;

    content.addEventListener('click', (e) => {
        e.stopPropagation();
        gmailTargetFolderIDInput.value = id;
        const fullDrivePath = getTargetTreeNodeFullPath(node);
        gmailTargetFolderInput.value = fullDrivePath;
        gmailDriveTreePanel.style.display = 'none';
        logAction('INFO', `Gmail ekleri için hedef Drive klasörü seçildi: ${fullDrivePath}`);
        autoSaveConfig();
    });

    content.addEventListener('contextmenu', (e) => {
        openDriveContextMenu(e, id, name, node, expandGmailTargetFolderNode);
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
                await expandGmailTargetFolderNode(node, id);
            }
        }
    });

    return node;
}

async function expandGmailTargetFolderNode(nodeElement, parentID) {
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
        childrenContainer.style.display = 'block';

        const sorted = sortDriveItems(subfolders);
        sorted.forEach(item => {
            const childNode = createGmailTargetTreeNode(item.id, item.name, false);
            childrenContainer.appendChild(childNode);
        });
    } catch (err) {
        togglerText(nodeElement, '▶');
        logAction('ERROR', `Alt klasörler alınamadı (${parentID}): ${err}`);
    }
}
