// frontend/src/main.js
// Main entry point for Google Drive Aynalama Desktop Application

import { EventsOn } from '../wailsjs/runtime/runtime.js';
import {
    GetConfig,
    EnsureAuthenticated,
    GetFolderDetails,
    GetPathMetadata,
    PauseDedup,
    ResumeDedup,
    StopDedup
} from '../wailsjs/go/main/App.js';

import {
    state,
    formatDisplayName,
    setProgressFileText,
    formatBytesProgress,
    escapeHtml,
    APP_VERSION
} from './modules/state.js';
import { loadLanguage, setupLanguageSelector, t, tf } from './modules/i18n.js';
import { setFilterTranslator } from './modules/filterUtils.js';
import { scheduleAutoHide, cancelAutoHide, initProgressAutoHide, setAutoHideTranslator } from './modules/progressAutoHide.js';
import { isCleanFinish, normalizeAutoHideSec } from './modules/progressAutoHideCore.js';
setFilterTranslator(t);
setAutoHideTranslator(tf);
import { showAppAlert, showAppConfirm } from './modules/dialogs.js';
import { logAction, renderLogToConsole, setupLogPanelResize } from './modules/logger.js';
import { setupDriveContextMenuListeners } from './modules/driveTreeContextMenu.js';
import {
    setupSettingsUI,
    setupSortControls,
    autoSaveConfig,
    applyVisibleTabs,
    isTabVisible,
    updateConcurrentWorkersDisplay,
    updateMaxSpeedDisplay,
    checkAndShowInitialSetupGuide,
    showDataDirMigrationNotice,
    sliderPosToSpeedMBps,
    speedMBpsToSliderPos,
    getEffectiveMaxSpeedMBps,
    normalizeConcurrencyMode,
    formatConcurrencyStatus
} from './modules/settings.js';
import {
    applyShareServiceConfigToUI,
    refreshServiceToolbarBadge,
    renderServiceStatusInfo
} from './modules/serviceSettings.js';
import {
    applyCloudRelayConfigToUI,
    refreshCloudRelayBadgeTexts
} from './modules/cloudRelaySettings.js';
import {
    setupCloudRelayJobsUI
} from './modules/cloudRelayJobs.js';

import {
    setupDownloadTab,
    loadFolderTree,
    updateDownloadButtonStates,
    renderDownloadTargetsList
} from './modules/tabDownload.js';

import {
    setupUploadTab,
    renderUploadPathsList,
    updateUploadButtonStates
} from './modules/tabUpload.js';

import {
    setupCompareTabLogic
} from './modules/tabCompare.js';

import {
    setupGmailTabLogic,
    updateGmailButtonStates
} from './modules/tabGmail.js';

import {
    setupNCommanderTab,
    onNCommanderTabActivated,
    onNCommanderLanguageChanged,
    initTheme,
    initColumnConfig,
    initFavoritesFromFile,
    ncState,
    haltMessageFor
} from './modules/tabNCommander.js';

/**
 * Switch the active tab between download, upload, compare, gmail, and ncommander
 * @param {string} tabName 
 * @param {boolean} [skipSave=false]
 */
export function switchTab(tabName, skipSave = false) {
    if (!isTabVisible(tabName)) {
        tabName = 'ncommander';
    }
    state.activeTab = tabName;

    const tabBtnDownload = document.getElementById('tab-btn-download');
    const tabBtnUpload = document.getElementById('tab-btn-upload');
    const tabBtnCompare = document.getElementById('tab-btn-compare');
    const tabBtnGmail = document.getElementById('tab-btn-gmail');
    const tabBtnNCommander = document.getElementById('tab-btn-ncommander');

    const tabPanelDownload = document.getElementById('tab-panel-download');
    const tabPanelUpload = document.getElementById('tab-panel-upload');
    const tabPanelCompare = document.getElementById('tab-panel-compare');
    const tabPanelGmail = document.getElementById('tab-panel-gmail');
    const tabPanelNCommander = document.getElementById('tab-panel-ncommander');

    const tabs = [
        { name: 'download', btn: tabBtnDownload, panel: tabPanelDownload },
        { name: 'upload', btn: tabBtnUpload, panel: tabPanelUpload },
        { name: 'compare', btn: tabBtnCompare, panel: tabPanelCompare },
        { name: 'gmail', btn: tabBtnGmail, panel: tabPanelGmail },
        { name: 'ncommander', btn: tabBtnNCommander, panel: tabPanelNCommander }
    ];

    tabs.forEach(tItem => {
        if (tItem.name === tabName) {
            if (tItem.btn) tItem.btn.classList.add('active');
            if (tItem.panel) tItem.panel.classList.add('active');
        } else {
            if (tItem.btn) tItem.btn.classList.remove('active');
            if (tItem.panel) tItem.panel.classList.remove('active');
        }
    });

    if (!state.isDownloadRunning && !state.isUploadRunning && !state.isGmailRunning && !ncState?.isBusy) {
        const syncStatus = document.getElementById('sync-status');
        if (syncStatus) {
            const txt = (syncStatus.textContent || '').toLowerCase();
            if (txt.includes('durduruldu') || txt.includes('tamamlandı') || txt.includes('tamamlandi') || txt.includes('stopped') || txt.includes('completed')) {
                syncStatus.textContent = t('status_idle', 'Durum: Beklemede');
            }
        }
    }

    if (tabName === 'ncommander') {
        onNCommanderTabActivated();
    } else if (tabName === 'download' && state.isAuthenticated && !state.downloadTreeLoaded) {
        state.downloadTreeLoaded = true;
        Promise.resolve(loadFolderTree(state.configuredRootID || 'root')).catch(() => {});
    }

    if (!skipSave) {
        autoSaveConfig();
    }
}

/**
 * Register Wails real-time backend event listeners
 */
function setupWailsEvents() {
    EventsOn('log:message', (data) => {
        if (data && data.level && data.message) {
            renderLogToConsole(data.level, data.message);
        }
    });

    // --- DOWNLOAD EVENTS ---
    EventsOn('sync:start', (data) => {
        cancelAutoHide('download');
        const syncProgressCard = document.getElementById('sync-progress-card');
        const downloadProgressSection = document.getElementById('download-progress-section');
        const downloadProgressBarFill = document.getElementById('download-progress-bar-fill');
        const downloadProgressPercent = document.getElementById('download-progress-percent');
        const downloadProgressCurrentFile = document.getElementById('download-progress-current-file');
        const btnCloseDownloadProgress = document.getElementById('btn-close-download-progress');
        const syncStatus = document.getElementById('sync-status');

        if (syncProgressCard) syncProgressCard.style.display = 'block';
        if (downloadProgressSection) downloadProgressSection.style.display = 'block';
        if (downloadProgressBarFill) downloadProgressBarFill.style.width = '0%';
        if (downloadProgressPercent) downloadProgressPercent.textContent = `0% (0 / ${data.total || 0})`;
        if (downloadProgressCurrentFile) setProgressFileText(downloadProgressCurrentFile, t('prog_download_starting', 'İndirme başlatılıyor...'));
        if (btnCloseDownloadProgress) btnCloseDownloadProgress.style.display = 'none';
        if (syncStatus) syncStatus.textContent = t('status_downloading', 'Durum: İndiriliyor...');
        updateDownloadButtonStates(true, false);
    });

    EventsOn('sync:scan_progress', (data) => {
        cancelAutoHide('download');
        const downloadProgressSection = document.getElementById('download-progress-section');
        const downloadProgressCurrentFile = document.getElementById('download-progress-current-file');
        const syncStatus = document.getElementById('sync-status');

        if (downloadProgressSection) downloadProgressSection.style.display = 'block';
        if (data && data.current_file && downloadProgressCurrentFile) {
            setProgressFileText(downloadProgressCurrentFile, data.current_file, t('prog_scanning_drive', '🔍 Drive Taranıyor:'));
            if (syncStatus) syncStatus.textContent = t('status_scanning_drive', 'Durum: Drive Taranıyor...');
        }
    });

    EventsOn('sync:progress', (data) => {
        cancelAutoHide('download');
        const downloadProgressSection = document.getElementById('download-progress-section');
        const downloadProgressBarFill = document.getElementById('download-progress-bar-fill');
        const downloadProgressPercent = document.getElementById('download-progress-percent');
        const downloadProgressCurrentFile = document.getElementById('download-progress-current-file');
        const syncStatus = document.getElementById('sync-status');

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
            const concText = formatConcurrencyStatus(data); // WP3: auto mode only
            const concSuffix = concText ? ` | ⚙️ ${concText}` : '';
            if (downloadProgressPercent) downloadProgressPercent.textContent = `${percent}% (${processed} / ${total} ${t('unit_files', 'Dosya')})${bytesFormatted}${concSuffix}`;
            if (currentFile && downloadProgressCurrentFile) {
                setProgressFileText(downloadProgressCurrentFile, currentFile);
            }
        }
        if (syncStatus) syncStatus.textContent = t('status_downloading', 'Durum: İndiriliyor...');
    });

    EventsOn('sync:finished', (data) => {
        const downloadProgressBarFill = document.getElementById('download-progress-bar-fill');
        const downloadProgressPercent = document.getElementById('download-progress-percent');
        const btnCloseDownloadProgress = document.getElementById('btn-close-download-progress');
        const syncStatus = document.getElementById('sync-status');

        updateDownloadButtonStates(false, false);
        const msg = data.stopped ? t('msg_sync_stopped') : t('msg_sync_finished');
        const total = data.total || 0;
        const procBytes = data.processed_bytes || 0;
        const totBytes = data.total_bytes || 0;
        const bytesFormatted = formatBytesProgress(procBytes, totBytes);
        if (syncStatus) syncStatus.textContent = `${t('status_prefix', 'Durum:')} ${msg}`;
        if (downloadProgressBarFill) downloadProgressBarFill.style.width = '100%';
        if (downloadProgressPercent) downloadProgressPercent.textContent = `100% (${data.processed || total} / ${total} ${t('unit_files', 'Dosya')})${bytesFormatted}`;
        if (btnCloseDownloadProgress) btnCloseDownloadProgress.style.display = 'inline-flex';
        if (isCleanFinish('download', data)) scheduleAutoHide('download', { container: document.getElementById('download-progress-section'), closeBtn: btnCloseDownloadProgress });
        if (data.halt_code && !data.stopped) {
            // WP1: stopped by a permanent error (Drive full, daily limit...): show why (textContent only).
            showAppAlert(haltMessageFor({ code: data.halt_code, message_key: data.halt_message_key }), t('nc_halt_title'));
        } else {
            showAppAlert(data.stopped ? t('msg_sync_stopped') : t('msg_sync_finished'));
        }
    });

    // --- UPLOAD EVENTS ---
    EventsOn('upload:start', (data) => {
        cancelAutoHide('upload');
        const syncProgressCard = document.getElementById('sync-progress-card');
        const uploadProgressSection = document.getElementById('upload-progress-section');
        const uploadProgressBarFill = document.getElementById('upload-progress-bar-fill');
        const uploadProgressPercent = document.getElementById('upload-progress-percent');
        const uploadProgressCurrentFile = document.getElementById('upload-progress-current-file');
        const btnCloseUploadProgress = document.getElementById('btn-close-upload-progress');
        const syncStatus = document.getElementById('sync-status');

        if (syncProgressCard) syncProgressCard.style.display = 'block';
        if (uploadProgressSection) uploadProgressSection.style.display = 'block';
        if (uploadProgressBarFill) uploadProgressBarFill.style.width = '0%';
        if (uploadProgressPercent) uploadProgressPercent.textContent = `0% (0 / ${data && data.total ? data.total : 0})`;
        if (uploadProgressCurrentFile) setProgressFileText(uploadProgressCurrentFile, t('prog_upload_starting', 'Yükleme başlatılıyor...'));
        if (btnCloseUploadProgress) btnCloseUploadProgress.style.display = 'none';
        if (syncStatus) syncStatus.textContent = t('status_uploading', 'Durum: Yükleniyor...');
        updateUploadButtonStates(true, false);
    });

    EventsOn('upload:scan_progress', (data) => {
        cancelAutoHide('upload');
        const uploadProgressSection = document.getElementById('upload-progress-section');
        const uploadProgressCurrentFile = document.getElementById('upload-progress-current-file');
        const syncStatus = document.getElementById('sync-status');

        if (uploadProgressSection) uploadProgressSection.style.display = 'block';
        if (data && data.current_file && uploadProgressCurrentFile) {
            setProgressFileText(uploadProgressCurrentFile, data.current_file, t('prog_scanning', '🔍 Taranıyor:'));
            if (syncStatus) syncStatus.textContent = t('status_scanning_local', 'Durum: Yerel Klasör Taranıyor...');
        }
    });

    EventsOn('upload:progress', (data) => {
        cancelAutoHide('upload');
        const uploadProgressSection = document.getElementById('upload-progress-section');
        const uploadProgressBarFill = document.getElementById('upload-progress-bar-fill');
        const uploadProgressPercent = document.getElementById('upload-progress-percent');
        const uploadProgressCurrentFile = document.getElementById('upload-progress-current-file');
        const syncStatus = document.getElementById('sync-status');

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
            const concText = formatConcurrencyStatus(data); // WP3: auto mode only
            const concSuffix = concText ? ` | ⚙️ ${concText}` : '';
            if (uploadProgressPercent) uploadProgressPercent.textContent = `${percent}% (${processed} / ${total} ${t('unit_files', 'Dosya')})${bytesFormatted}${concSuffix}`;
            if (currentFile && uploadProgressCurrentFile) {
                setProgressFileText(uploadProgressCurrentFile, currentFile);
            }
        }
        if (syncStatus) syncStatus.textContent = t('status_uploading', 'Durum: Yükleniyor...');
    });

    EventsOn('upload:finished', (data) => {
        const uploadProgressBarFill = document.getElementById('upload-progress-bar-fill');
        const uploadProgressPercent = document.getElementById('upload-progress-percent');
        const btnCloseUploadProgress = document.getElementById('btn-close-upload-progress');
        const syncStatus = document.getElementById('sync-status');

        updateUploadButtonStates(false, false);
        const msg = data.stopped ? t('msg_upload_stopped') : t('msg_upload_finished');
        const total = data.total || 0;
        const procBytes = data.processed_bytes || 0;
        const totBytes = data.total_bytes || 0;
        const bytesFormatted = formatBytesProgress(procBytes, totBytes);
        if (syncStatus) syncStatus.textContent = `${t('status_prefix', 'Durum:')} ${msg}`;
        if (uploadProgressBarFill) uploadProgressBarFill.style.width = '100%';
        if (uploadProgressPercent) uploadProgressPercent.textContent = `100% (${data.processed || total} / ${total} ${t('unit_files', 'Dosya')})${bytesFormatted}`;
        if (btnCloseUploadProgress) btnCloseUploadProgress.style.display = 'inline-flex';
        if (isCleanFinish('upload', data)) scheduleAutoHide('upload', { container: document.getElementById('upload-progress-section'), closeBtn: btnCloseUploadProgress });
        if (data.halt_code && !data.stopped) {
            // WP1: stopped by a permanent error (Drive full, daily limit...): show why (textContent only).
            showAppAlert(haltMessageFor({ code: data.halt_code, message_key: data.halt_message_key }), t('nc_halt_title'));
        } else {
            showAppAlert(data.stopped ? t('msg_upload_stopped') : t('msg_upload_finished'));
        }
    });

    // --- GMAIL EVENTS ---
    EventsOn('gmail:start', (data) => {
        cancelAutoHide('gmail');
        const syncProgressCard = document.getElementById('sync-progress-card');
        const gmailProgressSection = document.getElementById('gmail-progress-section');
        const gmailProgressBarFill = document.getElementById('gmail-progress-bar-fill');
        const gmailProgressPercent = document.getElementById('gmail-progress-percent');
        const gmailProgressCurrentMail = document.getElementById('gmail-progress-current-mail');
        const btnCloseGmailProgress = document.getElementById('btn-close-gmail-progress');
        const syncStatus = document.getElementById('sync-status');

        const total = data && data.total_mails ? data.total_mails : 0;
        if (syncProgressCard) syncProgressCard.style.display = 'block';
        if (gmailProgressSection) gmailProgressSection.style.display = 'block';
        if (gmailProgressBarFill) gmailProgressBarFill.style.width = '0%';
        if (gmailProgressPercent) gmailProgressPercent.textContent = `0% (0 / ${total} E-Posta)`;
        if (gmailProgressCurrentMail) setProgressFileText(gmailProgressCurrentMail, t('prog_gmail_scanning', 'Gmail taranıyor...'));
        if (btnCloseGmailProgress) btnCloseGmailProgress.style.display = 'none';
        if (syncStatus) syncStatus.textContent = t('status_gmail_scanning', 'Durum: Gmail E-postaları Taranıyor...');
        updateGmailButtonStates(true, false);
    });

    EventsOn('gmail:progress', (data) => {
        cancelAutoHide('gmail');
        if (data) {
            const gmailProgressSection = document.getElementById('gmail-progress-section');
            const gmailProgressBarFill = document.getElementById('gmail-progress-bar-fill');
            const gmailProgressPercent = document.getElementById('gmail-progress-percent');
            const gmailProgressCurrentMail = document.getElementById('gmail-progress-current-mail');
            const syncStatus = document.getElementById('sync-status');

            if (gmailProgressSection) gmailProgressSection.style.display = 'block';
            const processed = data.processed_mails || 0;
            const total = data.total_mails || 1;
            const saved = data.saved_files || 0;
            const subj = data.current_subject || '';
            const percent = Math.min(100, Math.round((processed / total) * 100));
            if (gmailProgressBarFill) gmailProgressBarFill.style.width = `${percent}%`;
            if (gmailProgressPercent) gmailProgressPercent.textContent = `${percent}% (${processed} / ${total} E-Posta, ${saved} Ek Kaydedildi)`;
            if (subj && gmailProgressCurrentMail) {
                setProgressFileText(gmailProgressCurrentMail, subj, '✉️');
            }
            if (syncStatus) syncStatus.textContent = t('status_gmail_saving', "Durum: Ekler Drive'a Kaydediliyor...");
        }
    });

    EventsOn('gmail:finished', (data) => {
        const gmailProgressBarFill = document.getElementById('gmail-progress-bar-fill');
        const gmailProgressPercent = document.getElementById('gmail-progress-percent');
        const btnCloseGmailProgress = document.getElementById('btn-close-gmail-progress');
        const syncStatus = document.getElementById('sync-status');

        updateGmailButtonStates(false, false);
        const processed = data.processed_mails || 0;
        const saved = data.saved_files || 0;
        const msg = data.stopped ? t('gm_msg_stopped', 'Gmail ek kaydetme işlemi durduruldu.') : tf('gm_msg_done', "Gmail ek kaydetme tamamlandı! {processed} e-posta işlendi, {saved} ek Drive'a kaydedildi.", { processed, saved });
        if (syncStatus) syncStatus.textContent = `${t('status_prefix', 'Durum:')} ${msg}`;
        if (gmailProgressBarFill) gmailProgressBarFill.style.width = '100%';
        if (gmailProgressPercent) gmailProgressPercent.textContent = `100% (${processed} E-Posta, ${saved} Ek Kaydedildi)`;
        if (btnCloseGmailProgress) btnCloseGmailProgress.style.display = 'inline-flex';
        if (isCleanFinish('gmail', data)) scheduleAutoHide('gmail', { container: document.getElementById('gmail-progress-section'), closeBtn: btnCloseGmailProgress });
        showAppAlert(msg);
    });

    // --- DEDUP (MÜKERRER KLASÖR BİRLEŞTİRME) EVENTS ---
    EventsOn('dedup:start', (data) => {
        cancelAutoHide('dedup');
        const syncProgressCard = document.getElementById('sync-progress-card');
        const dedupProgressSection = document.getElementById('dedup-progress-section');
        const dedupProgressBarFill = document.getElementById('dedup-progress-bar-fill');
        const dedupProgressPercent = document.getElementById('dedup-progress-percent');
        const dedupProgressCurrentFolder = document.getElementById('dedup-progress-current-folder');
        const btnCloseDedupProgress = document.getElementById('btn-close-dedup-progress');
        const btnPauseDedup = document.getElementById('btn-pause-dedup');
        const btnStopDedup = document.getElementById('btn-stop-dedup');

        const total = data && data.total_groups ? data.total_groups : 0;
        if (syncProgressCard) syncProgressCard.style.display = 'block';
        if (dedupProgressSection) dedupProgressSection.style.display = 'block';
        if (dedupProgressBarFill) dedupProgressBarFill.style.width = '0%';
        if (dedupProgressPercent) dedupProgressPercent.textContent = tf('dedup_prog_zero', '0% (0 / {total} Klasör Grubu)', { total });
        if (dedupProgressCurrentFolder) dedupProgressCurrentFolder.textContent = t('dedup_scanning', 'Mükerrer klasörler taranıyor...');
        if (btnCloseDedupProgress) btnCloseDedupProgress.style.display = 'none';
        if (btnPauseDedup) {
            btnPauseDedup.disabled = false;
            btnPauseDedup.textContent = 'Duraklat';
        }
        if (btnStopDedup) btnStopDedup.disabled = false;
    });

    EventsOn('dedup:progress', (data) => {
        cancelAutoHide('dedup');
        if (data) {
            const dedupProgressSection = document.getElementById('dedup-progress-section');
            const dedupProgressBarFill = document.getElementById('dedup-progress-bar-fill');
            const dedupProgressPercent = document.getElementById('dedup-progress-percent');
            const dedupProgressCurrentFolder = document.getElementById('dedup-progress-current-folder');

            if (dedupProgressSection) dedupProgressSection.style.display = 'block';
            const processed = data.processed_groups || 0;
            const total = data.total_groups || 1;
            const moved = data.moved_items || 0;
            const folder = data.current_folder || '';
            const percent = Math.min(100, Math.max(0, data.percent || Math.round((processed / total) * 100)));

            if (dedupProgressBarFill) dedupProgressBarFill.style.width = `${percent}%`;
            if (dedupProgressPercent) dedupProgressPercent.textContent = tf('dedup_prog', '{percent}% ({processed} / {total} Grup - {moved} Dosya Taşındı)', { percent, processed, total, moved });
            if (folder && dedupProgressCurrentFolder) {
                dedupProgressCurrentFolder.textContent = folder;
            }
        }
    });

    EventsOn('dedup:finished', (data) => {
        const dedupProgressBarFill = document.getElementById('dedup-progress-bar-fill');
        const dedupProgressPercent = document.getElementById('dedup-progress-percent');
        const dedupProgressCurrentFolder = document.getElementById('dedup-progress-current-folder');
        const btnCloseDedupProgress = document.getElementById('btn-close-dedup-progress');
        const btnPauseDedup = document.getElementById('btn-pause-dedup');
        const btnStopDedup = document.getElementById('btn-stop-dedup');

        if (btnPauseDedup) {
            btnPauseDedup.disabled = true;
            btnPauseDedup.textContent = 'Duraklat';
        }
        if (btnStopDedup) btnStopDedup.disabled = true;

        const groups = data.duplicate_groups || 0;
        const moved = data.moved_items || 0;
        const trashed = data.trashed_folders || 0;
        const msg = data.stopped ? t('dedup_msg_stopped', 'Drive mükerrer klasör birleştirme işlemi durduruldu.') : data.message || tf('dedup_msg_done', 'Birleştirme tamamlandı! {groups} grup işlendi, {moved} dosya taşındı, {trashed} kopya temizlendi.', { groups, moved, trashed });

        if (dedupProgressBarFill) dedupProgressBarFill.style.width = '100%';
        if (dedupProgressPercent) dedupProgressPercent.textContent = data.stopped ? t('status_stopped_short', 'Durduruldu') : tf('dedup_prog_done', '100% ({groups} Grup, {moved} Dosya Taşındı)', { groups, moved });
        if (dedupProgressCurrentFolder) dedupProgressCurrentFolder.textContent = data.stopped ? t('op_stopped', 'İşlem durduruldu') : t('op_completed', 'İşlem Tamamlandı');
        if (btnCloseDedupProgress) btnCloseDedupProgress.style.display = 'inline-flex';
        if (isCleanFinish('dedup', data)) scheduleAutoHide('dedup', { container: document.getElementById('dedup-progress-section'), closeBtn: btnCloseDedupProgress });

        showAppAlert(msg, data.stopped ? t('dialog_warning', 'Uyarı') : t('title_op_success', 'İşlem Başarılı'));

        // Automatically refresh comparison tree if compare tab is active
        const btnStartCompare = document.getElementById('btn-start-compare');
        if (btnStartCompare) {
            btnStartCompare.click();
        }
    });

    // Close buttons for progress bars
    const btnCloseDownloadProgress = document.getElementById('btn-close-download-progress');
    if (btnCloseDownloadProgress) {
        btnCloseDownloadProgress.addEventListener('click', () => {
            const dlSection = document.getElementById('download-progress-section');
            if (dlSection) dlSection.style.display = 'none';
            checkAndHideProgressCard();
        });
    }

    const btnCloseUploadProgress = document.getElementById('btn-close-upload-progress');
    if (btnCloseUploadProgress) {
        btnCloseUploadProgress.addEventListener('click', () => {
            const upSection = document.getElementById('upload-progress-section');
            if (upSection) upSection.style.display = 'none';
            checkAndHideProgressCard();
        });
    }

    const btnCloseGmailProgress = document.getElementById('btn-close-gmail-progress');
    if (btnCloseGmailProgress) {
        btnCloseGmailProgress.addEventListener('click', () => {
            const gmSection = document.getElementById('gmail-progress-section');
            if (gmSection) gmSection.style.display = 'none';
            checkAndHideProgressCard();
        });
    }

    const btnCloseDedupProgress = document.getElementById('btn-close-dedup-progress');
    if (btnCloseDedupProgress) {
        btnCloseDedupProgress.addEventListener('click', () => {
            const dedupSection = document.getElementById('dedup-progress-section');
            if (dedupSection) dedupSection.style.display = 'none';
            checkAndHideProgressCard();
        });
    }

    // Dedup Pause and Stop Controls
    const btnPauseDedup = document.getElementById('btn-pause-dedup');
    if (btnPauseDedup) {
        btnPauseDedup.addEventListener('click', async () => {
            if (btnPauseDedup.textContent === 'Duraklat') {
                btnPauseDedup.textContent = 'Devam Et';
                await PauseDedup();
            } else {
                btnPauseDedup.textContent = 'Duraklat';
                await ResumeDedup();
            }
        });
    }

    const btnStopDedup = document.getElementById('btn-stop-dedup');
    if (btnStopDedup) {
        btnStopDedup.addEventListener('click', async () => {
            const ok = await showAppConfirm(t('dedup_confirm_stop', 'Mükerrer klasör birleştirme işlemini durdurmak istediğinize emin misiniz?'));
            if (ok) {
                btnStopDedup.disabled = true;
                if (btnPauseDedup) btnPauseDedup.disabled = true;
                await StopDedup();
            }
        });
    }

    EventsOn('service:status-changed', (st) => {
        if (st && typeof st === 'object') {
            renderServiceStatusInfo(st);
        } else {
            refreshServiceToolbarBadge();
        }
    });
}

export function checkAndHideProgressCard() {
    const syncProgressCard = document.getElementById('sync-progress-card');
    const dlSection = document.getElementById('download-progress-section');
    const upSection = document.getElementById('upload-progress-section');
    const gmSection = document.getElementById('gmail-progress-section');
    const dedupSection = document.getElementById('dedup-progress-section');

    const dlVisible = dlSection && dlSection.style.display !== 'none';
    const upVisible = upSection && upSection.style.display !== 'none';
    const gmVisible = gmSection && gmSection.style.display !== 'none';
    const dedupVisible = dedupSection && dedupSection.style.display !== 'none';

    if (syncProgressCard) {
        syncProgressCard.style.display = (dlVisible || upVisible || gmVisible || dedupVisible) ? 'block' : 'none';
    }
}

/**
 * Load initial configuration, check authentication and populate UI state
 */
async function loadInitialData() {
    try {
        document.title = `GDrive Araçları v${APP_VERSION}`;

        const localPathInput = document.getElementById('local-path-input');
        const downloadConflictModeSelect = document.getElementById('download-conflict-mode-select');
        const uploadConflictModeSelect = document.getElementById('upload-conflict-mode-select');
        const enableLoggingCheckbox = document.getElementById('enable-logging-checkbox');
        const logLevelSelect = document.getElementById('log-level-select');
        const minimizeToTrayCheckbox = document.getElementById('minimize-to-tray-checkbox');
        const enableNotificationsCheckbox = document.getElementById('enable-notifications-checkbox');
        const concurrentWorkersSlider = document.getElementById('concurrent-workers-slider');
        const maxSpeedSlider = document.getElementById('max-speed-slider');
        const uploadTargetDriveIDInput = document.getElementById('upload-target-drive-id');
        const uploadTargetDriveInput = document.getElementById('upload-target-drive-input');
        const targetDriveFolderStatus = document.getElementById('target-drive-folder-status');
        const gmailTargetFolderIDInput = document.getElementById('gmail-target-folder-id');
        const gmailTargetFolderInput = document.getElementById('gmail-target-folder-input');
        const gmailAllowedExt = document.getElementById('gmail-allowed-ext');
        const gmailStartDate = document.getElementById('gmail-start-date');
        const gmailEndDate = document.getElementById('gmail-end-date');
        const gmailNDaysBefore = document.getElementById('gmail-ndays-before');
        const gmailSenderFilter = document.getElementById('gmail-sender-filter');
        const gmailProcessLabel = document.getElementById('gmail-process-label');
        const gmailSaveBodyAsImage = document.getElementById('gmail-save-body-as-image');
        const treeContainer = document.getElementById('tree-container');

        const cfg = await GetConfig();
        if (cfg) {
            state.config = cfg;
            if (cfg.drive_tree_sort_order) {
                state.driveTreeSortOrder = cfg.drive_tree_sort_order;
            }
            try { initTheme(); } catch (_) {}
            try { initColumnConfig(); } catch (_) {}
            try { await initFavoritesFromFile(); } catch (_) {}

            if (cfg.selected_language) {
                state.currentLang = cfg.selected_language;
            }
            if (cfg.drive_folder_id) state.configuredRootID = cfg.drive_folder_id;
            if (cfg.download_selected_targets && typeof cfg.download_selected_targets === 'object') {
                state.downloadSelectedTargets = cfg.download_selected_targets;
                renderDownloadTargetsList();
            }
            if (cfg.local_sync_path && localPathInput) localPathInput.value = cfg.local_sync_path;
            if (cfg.download_conflict_mode && downloadConflictModeSelect) {
                downloadConflictModeSelect.value = cfg.download_conflict_mode;
            }
            if (cfg.upload_conflict_mode && uploadConflictModeSelect) {
                uploadConflictModeSelect.value = cfg.upload_conflict_mode;
            }
            if (typeof cfg.enable_file_logging !== 'undefined' && enableLoggingCheckbox) {
                enableLoggingCheckbox.checked = cfg.enable_file_logging;
            }
            if (cfg.log_level && logLevelSelect) {
                logLevelSelect.value = cfg.log_level;
            } else if (logLevelSelect) {
                logLevelSelect.value = 'normal';
            }
            if (typeof cfg.minimize_to_tray !== 'undefined' && minimizeToTrayCheckbox) {
                minimizeToTrayCheckbox.checked = cfg.minimize_to_tray;
            }
            if (typeof cfg.enable_notifications !== 'undefined' && enableNotificationsCheckbox) {
                enableNotificationsCheckbox.checked = cfg.enable_notifications;
            }
            const autoHideInput = document.getElementById('progress-autohide-sec-input');
            if (autoHideInput) autoHideInput.value = String(normalizeAutoHideSec(cfg.progress_auto_hide_sec));
            const ncPublicHostInp = document.getElementById('ncshare-public-host');
            if (ncPublicHostInp) ncPublicHostInp.value = cfg.ncshare_public_host || '';
            const ncFixedPortInp = document.getElementById('ncshare-fixed-port');
            if (ncFixedPortInp) {
                const fp = (typeof cfg.ncshare_fixed_port === 'number') ? cfg.ncshare_fixed_port : 49821;
                ncFixedPortInp.value = String(fp);
            }
            const ncIncludePublicIpChk = document.getElementById('ncshare-include-public-ip');
            if (ncIncludePublicIpChk) ncIncludePublicIpChk.checked = (cfg.ncshare_include_public_ip !== false);
            const ncEnableUpnpChk = document.getElementById('ncshare-enable-upnp');
            if (ncEnableUpnpChk) ncEnableUpnpChk.checked = (cfg.ncshare_enable_upnp !== false);
            const ncTunnelProvSel = document.getElementById('ncshare-tunnel-provider');
            if (ncTunnelProvSel) ncTunnelProvSel.value = cfg.ncshare_tunnel_provider || 'auto';
            const ncTsAuthKeyInp = document.getElementById('ncshare-tailscale-auth-key');
            if (ncTsAuthKeyInp) ncTsAuthKeyInp.value = cfg.ncshare_tailscale_auth_key || '';
            const ncCfTokenInp = document.getElementById('ncshare-cloudflare-token');
            if (ncCfTokenInp) ncCfTokenInp.value = cfg.ncshare_cloudflare_token || '';
            applyShareServiceConfigToUI(cfg.share_service);
            applyCloudRelayConfigToUI(cfg.cloud_relay);
            const concurrencyModeSelect = document.getElementById('concurrency-mode-select');
            if (concurrencyModeSelect) {
                // WP3: absent in an old config.json -> "fixed"
                concurrencyModeSelect.value = normalizeConcurrencyMode(cfg.concurrency_mode);
            }
            if (cfg.concurrent_workers && concurrentWorkersSlider) {
                concurrentWorkersSlider.value = cfg.concurrent_workers;
                updateConcurrentWorkersDisplay(cfg.concurrent_workers);
            } else if (concurrentWorkersSlider) {
                updateConcurrentWorkersDisplay(concurrentWorkersSlider.value);
            }
            if (typeof cfg.max_speed_mbps !== 'undefined' && maxSpeedSlider) {
                const savedMBps = Math.max(0, Math.min(10000, parseInt(cfg.max_speed_mbps, 10) || 0));
                maxSpeedSlider.dataset.mbps = String(savedMBps);
                maxSpeedSlider.value = String(speedMBpsToSliderPos(savedMBps));
                updateMaxSpeedDisplay(savedMBps);
            } else if (maxSpeedSlider) {
                const initialMBps = sliderPosToSpeedMBps(maxSpeedSlider.value);
                maxSpeedSlider.dataset.mbps = String(initialMBps);
                updateMaxSpeedDisplay(initialMBps);
            }
            if (cfg.upload_target_drive_id && uploadTargetDriveIDInput) {
                uploadTargetDriveIDInput.value = cfg.upload_target_drive_id;
            }
            if (cfg.upload_target_drive_name) {
                state.uploadTargetDriveName = cfg.upload_target_drive_name;
                if (uploadTargetDriveInput) {
                    uploadTargetDriveInput.value = state.uploadTargetDriveName;
                    uploadTargetDriveInput.title = state.uploadTargetDriveName;
                }
                if (targetDriveFolderStatus) {
                    targetDriveFolderStatus.innerHTML = `${escapeHtml(t('ul_selected_target', 'Seçilen Hedef Klasör:'))} <strong>📂 ${escapeHtml(state.uploadTargetDriveName)}</strong>`;
                    targetDriveFolderStatus.title = state.uploadTargetDriveName;
                }
            }
            if (cfg.upload_item_custom_states && typeof cfg.upload_item_custom_states === 'object') {
                state.uploadItemCustomStates = cfg.upload_item_custom_states;
            }
            if (cfg.upload_path_selections && typeof cfg.upload_path_selections === 'object') {
                state.uploadPathSelections = cfg.upload_path_selections;
            }
            if (cfg.upload_local_paths && Array.isArray(cfg.upload_local_paths)) {
                state.uploadLocalPaths = cfg.upload_local_paths;
                state.uploadLocalPaths.forEach(p => {
                    if (!state.uploadItemCustomStates[p]) {
                        state.uploadItemCustomStates[p] = {};
                    }
                });
                renderUploadPathsList();
                Promise.all(state.uploadLocalPaths.map(async (p) => {
                    try {
                        const meta = await GetPathMetadata(p);
                        if (meta) state.uploadPathMeta[p] = meta;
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

            applyVisibleTabs({
                download: Boolean(cfg.show_tab_download),
                upload: Boolean(cfg.show_tab_upload),
                compare: Boolean(cfg.show_tab_compare),
                gmail: Boolean(cfg.show_tab_gmail)
            }, switchTab);

            const desiredTab = cfg.active_tab || 'ncommander';
            switchTab(isTabVisible(desiredTab) ? desiredTab : 'ncommander', true);
        } else {
            applyVisibleTabs({ download: false, upload: false, compare: false, gmail: false }, switchTab);
            switchTab('ncommander', true);
        }

        await loadLanguage(state.currentLang);
        document.title = `${t('app_name', 'GDrive Araçları')} v${APP_VERSION}`;
        // Source selects, footers and type labels may have rendered before the translations arrived.
        try { onNCommanderLanguageChanged(); } catch (e) { console.warn('NCommander i18n refresh failed:', e); }
        refreshServiceToolbarBadge();
        const workersSliderAfterLang = document.getElementById('concurrent-workers-slider');
        if (workersSliderAfterLang) updateConcurrentWorkersDisplay(workersSliderAfterLang.value);
        const speedSliderAfterLang = document.getElementById('max-speed-slider');
        if (speedSliderAfterLang) updateMaxSpeedDisplay(getEffectiveMaxSpeedMBps());
        // Not awaited: the notice must not hold up the initial data load.
        showDataDirMigrationNotice();

        const isAuth = await EnsureAuthenticated();
        state.isAuthenticated = Boolean(isAuth);
        if (isAuth) {
            if (isTabVisible('download')) {
                state.downloadTreeLoaded = true;
                await loadFolderTree(state.configuredRootID || 'root');
            }

            if (!cfg || !cfg.upload_target_drive_name) {
                const uploadTargetID = (uploadTargetDriveIDInput && uploadTargetDriveIDInput.value.trim()) || 'root';
                try {
                    const details = await GetFolderDetails(uploadTargetID);
                    state.uploadTargetDriveName = details.name;
                    if (uploadTargetDriveInput) {
                        uploadTargetDriveInput.value = state.uploadTargetDriveName;
                        uploadTargetDriveInput.title = state.uploadTargetDriveName;
                    }
                    if (targetDriveFolderStatus) {
                        targetDriveFolderStatus.innerHTML = `${escapeHtml(t('ul_selected_target', 'Seçilen Hedef Klasör:'))} <strong>📂 ${escapeHtml(state.uploadTargetDriveName)}</strong>`;
                        targetDriveFolderStatus.title = state.uploadTargetDriveName;
                    }
                } catch (e) {}
            }
        } else {
            if (treeContainer) {
                treeContainer.innerHTML = `<div class="tree-loading">${t('status_folder_list_failed')}</div>`;
            }
            await checkAndShowInitialSetupGuide();
        }
    } catch (err) {
        logAction('ERROR', tf('log_ui_main_01', 'Açılış hatası: {p0}', { p0: err }));
    }
}

// Bootstrap application safely
function initApp() {
    // Setup context menus
    setupDriveContextMenuListeners();
    setupCloudRelayJobsUI();

    // Setup tabs logic
    setupDownloadTab(switchTab);
    setupUploadTab(switchTab);
    setupCompareTabLogic(switchTab);
    setupGmailTabLogic(switchTab);
    setupNCommanderTab(switchTab);

    // Setup settings, speed slider controls, and sort controls
    setupSettingsUI(switchTab);
    setupSpeedSliderControls();
    setupLogPanelResize();
    setupSortControls(() => {
        loadFolderTree(state.configuredRootID || 'root');
    });

    // Setup language dropdown change listener
    setupLanguageSelector(() => {
        autoSaveConfig();
        renderDownloadTargetsList();
        renderUploadPathsList();
        updateDownloadButtonStates();
        updateUploadButtonStates();
        const workersSlider = document.getElementById('concurrent-workers-slider');
        if (workersSlider) updateConcurrentWorkersDisplay(workersSlider.value);
        const speedSlider = document.getElementById('max-speed-slider');
        if (speedSlider) updateMaxSpeedDisplay(getEffectiveMaxSpeedMBps());
        onNCommanderLanguageChanged();
        document.title = `${t('app_name', 'GDrive Araçları')} v${APP_VERSION}`;
        refreshServiceToolbarBadge();
        refreshCloudRelayBadgeTexts();
    });

    // Setup Wails backend push events
    setupWailsEvents();
    initProgressAutoHide();

    // Load initial data and configuration
    loadInitialData();
}

function setupSpeedSliderControls() {
    const maxSpeedSlider = document.getElementById('max-speed-slider');
    const maxSpeedVal = document.getElementById('max-speed-val');

    if (maxSpeedSlider) {
        maxSpeedSlider.addEventListener('input', (e) => {
            const mbps = sliderPosToSpeedMBps(e.target.value);
            e.target.dataset.mbps = String(mbps);
            updateMaxSpeedDisplay(mbps);
            if (window.go?.main?.App?.SetMaxSpeedMBps) {
                try {
                    const res = window.go.main.App.SetMaxSpeedMBps(mbps);
                    if (res && typeof res.catch === 'function') {
                        res.catch(err => console.error('SetMaxSpeedMBps error:', err));
                    }
                } catch (err) {
                    console.error('SetMaxSpeedMBps error:', err);
                }
            }
            autoSaveConfig();
        });
        maxSpeedSlider.addEventListener('change', autoSaveConfig);
    }

    if (maxSpeedVal && maxSpeedSlider) {
        maxSpeedVal.addEventListener('click', () => {
            if (maxSpeedVal.querySelector('input')) return;

            const currentMBps = getEffectiveMaxSpeedMBps();
            const input = document.createElement('input');
            input.type = 'number';
            input.min = '0';
            input.max = '10000';
            input.step = '1';
            input.value = String(currentMBps);
            input.style.cssText = 'width:64px;height:18px;font-size:11px;padding:0 2px;margin:0;border:1px solid #2563eb;border-radius:3px;text-align:center;background:#ffffff;color:#1e293b;outline:none;';

            maxSpeedVal.textContent = '';
            maxSpeedVal.appendChild(input);

            let finished = false;
            const finishEdit = (valStr) => {
                if (finished) return;
                finished = true;
                let val = parseInt(valStr, 10);
                if (isNaN(val) || val < 0) val = 0;
                if (val > 10000) val = 10000;

                maxSpeedSlider.dataset.mbps = String(val);
                maxSpeedSlider.value = String(speedMBpsToSliderPos(val));
                updateMaxSpeedDisplay(val);
                if (window.go?.main?.App?.SetMaxSpeedMBps) {
                    try {
                        const res = window.go.main.App.SetMaxSpeedMBps(val);
                        if (res && typeof res.catch === 'function') {
                            res.catch(err => console.error('SetMaxSpeedMBps error:', err));
                        }
                    } catch (err) {
                        console.error('SetMaxSpeedMBps error:', err);
                    }
                }
                autoSaveConfig();
            };

            input.addEventListener('click', (e) => {
                e.stopPropagation();
            });

            input.addEventListener('blur', () => {
                finishEdit(input.value);
            });

            input.addEventListener('keydown', (ke) => {
                ke.stopPropagation();
                if (ke.key === 'Enter') {
                    ke.preventDefault();
                    finishEdit(input.value);
                } else if (ke.key === 'Escape') {
                    ke.preventDefault();
                    finished = true;
                    updateMaxSpeedDisplay(currentMBps);
                }
            });

            setTimeout(() => {
                input.focus();
                input.select();
            }, 30);
        });
    }
}

if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', initApp);
} else {
    initApp();
}
