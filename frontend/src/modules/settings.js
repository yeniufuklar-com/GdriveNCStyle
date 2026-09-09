// frontend/src/modules/settings.js
// Settings, Configuration, Modals and Speed/Worker sliders module

import { GetConfig, SaveConfig } from '../../wailsjs/go/main/App.js';
import { state } from './state.js';
import { t } from './i18n.js';
import { showAppAlert } from './dialogs.js';
import { logAction } from './logger.js';

let autoSaveTimer = null;

export function autoSaveConfig(immediate = false) {
    if (autoSaveTimer) {
        clearTimeout(autoSaveTimer);
        autoSaveTimer = null;
    }

    if (immediate) {
        return executeSaveConfig();
    }

    return new Promise((resolve) => {
        autoSaveTimer = setTimeout(async () => {
            await executeSaveConfig();
            resolve();
        }, 300);
    });
}

async function executeSaveConfig() {
    const localPathInput = document.getElementById('local-path-input');
    const enableLoggingCheckbox = document.getElementById('enable-logging-checkbox');
    const logLevelSelect = document.getElementById('log-level-select');
    const minimizeToTrayCheckbox = document.getElementById('minimize-to-tray-checkbox');
    const enableNotificationsCheckbox = document.getElementById('enable-notifications-checkbox');
    const uploadTargetDriveIDInput = document.getElementById('upload-target-drive-id');
    const downloadConflictModeSelect = document.getElementById('download-conflict-mode-select');
    const uploadConflictModeSelect = document.getElementById('upload-conflict-mode-select');
    const concurrentWorkersSlider = document.getElementById('concurrent-workers-slider');
    const maxSpeedSlider = document.getElementById('max-speed-slider');
    const gmailTargetFolderIDInput = document.getElementById('gmail-target-folder-id');
    const gmailTargetFolderInput = document.getElementById('gmail-target-folder-input');
    const gmailAllowedExt = document.getElementById('gmail-allowed-ext');
    const gmailStartDate = document.getElementById('gmail-start-date');
    const gmailEndDate = document.getElementById('gmail-end-date');
    const gmailNDaysBefore = document.getElementById('gmail-ndays-before');
    const gmailSenderFilter = document.getElementById('gmail-sender-filter');
    const gmailProcessLabel = document.getElementById('gmail-process-label');
    const gmailSaveBodyAsImage = document.getElementById('gmail-save-body-as-image');

    const localSyncPath = localPathInput ? localPathInput.value.trim() : '';
    const enableLogging = enableLoggingCheckbox ? enableLoggingCheckbox.checked : true;
    const minimizeToTray = minimizeToTrayCheckbox ? minimizeToTrayCheckbox.checked : true;
    const enableNotifications = enableNotificationsCheckbox ? enableNotificationsCheckbox.checked : true;
    const uploadTargetDriveID = (uploadTargetDriveIDInput && uploadTargetDriveIDInput.value.trim()) || 'root';

    const groupingRadio = document.querySelector('input[name="gmail-grouping-type"]:checked');
    const groupingType = groupingRadio ? groupingRadio.value : 'subject_grouped';

    const cfgObj = {
        drive_folder_id: state.configuredRootID || 'root',
        local_sync_path: localSyncPath,
        download_selected_targets: state.downloadSelectedTargets || {},
        enable_file_logging: enableLogging,
        log_level: logLevelSelect ? logLevelSelect.value : 'normal',
        minimize_to_tray: minimizeToTray,
        enable_notifications: enableNotifications,
        upload_target_drive_id: uploadTargetDriveID,
        upload_target_drive_name: state.uploadTargetDriveName || 'Google Drive Kök (root)',
        upload_local_paths: state.uploadLocalPaths || [],
        upload_item_custom_states: state.uploadItemCustomStates || {},
        upload_path_selections: state.uploadPathSelections || {},
        active_tab: state.activeTab || 'download',
        selected_language: state.currentLang || 'tr',
        download_conflict_mode: downloadConflictModeSelect ? downloadConflictModeSelect.value : 'smart_skip',
        upload_conflict_mode: uploadConflictModeSelect ? uploadConflictModeSelect.value : 'smart_skip',
        concurrent_workers: concurrentWorkersSlider ? parseInt(concurrentWorkersSlider.value) || 6 : 6,
        max_speed_mbps: maxSpeedSlider ? parseInt(maxSpeedSlider.value) || 0 : 0,
        gmail_target_drive_folder_id: gmailTargetFolderIDInput ? gmailTargetFolderIDInput.value.trim() : '',
        gmail_target_drive_folder_name: (gmailTargetFolderInput && gmailTargetFolderInput.value.trim()) || 'Gelen Maillerim',
        gmail_grouping_type: groupingType,
        gmail_allowed_extensions: gmailAllowedExt ? gmailAllowedExt.value.trim() : '',
        gmail_start_date: gmailStartDate ? gmailStartDate.value.trim() : '',
        gmail_end_date: gmailEndDate ? gmailEndDate.value.trim() : '',
        gmail_ndays_before: gmailNDaysBefore ? parseInt(gmailNDaysBefore.value) || 30 : 30,
        gmail_email_filter: gmailSenderFilter ? gmailSenderFilter.value.trim() : '',
        gmail_process_label_name: (gmailProcessLabel && gmailProcessLabel.value.trim()) || "Drive'a Kaydedildi",
        gmail_save_body_as_image: gmailSaveBodyAsImage ? gmailSaveBodyAsImage.checked : false
    };

    try {
        await SaveConfig(cfgObj);
    } catch (err) {
        console.error("AutoSaveConfig hatası:", err);
    }
}

export function updateConcurrentWorkersDisplay(val) {
    const concurrentWorkersVal = document.getElementById('concurrent-workers-val');
    if (!concurrentWorkersVal) return;
    const count = parseInt(val) || 6;
    const unit = t('unit_workers') || 'İş Parçacığı';
    concurrentWorkersVal.textContent = `${count} ${unit}`;
}

export function updateMaxSpeedDisplay(val) {
    const maxSpeedVal = document.getElementById('max-speed-val');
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

export function setupSortControls(onSortChanged) {
    const sortSelects = document.querySelectorAll('.drive-tree-sort-select');
    sortSelects.forEach(select => {
        select.value = state.driveTreeSortOrder;
        select.addEventListener('change', (e) => {
            state.driveTreeSortOrder = e.target.value;
            localStorage.setItem('drive_tree_sort_order', state.driveTreeSortOrder);
            sortSelects.forEach(s => s.value = state.driveTreeSortOrder);
            if (typeof onSortChanged === 'function') {
                onSortChanged();
            }
        });
    });
}

export function setupSettingsUI() {
    const btnOpenSettings = document.getElementById('btn-open-settings');
    const settingsModal = document.getElementById('settings-modal');
    const btnCloseSettingsModal = document.getElementById('btn-close-settings-modal');
    const btnSaveAndCloseSettings = document.getElementById('btn-save-and-close-settings');
    const btnSaveSettings = document.getElementById('btn-save-settings');
    const btnClearLog = document.getElementById('btn-clear-log');
    const logConsole = document.getElementById('log-console');

    const concurrentWorkersSlider = document.getElementById('concurrent-workers-slider');
    const maxSpeedSlider = document.getElementById('max-speed-slider');
    const minimizeToTrayCheckbox = document.getElementById('minimize-to-tray-checkbox');
    const enableNotificationsCheckbox = document.getElementById('enable-notifications-checkbox');
    const enableLoggingCheckbox = document.getElementById('enable-logging-checkbox');
    const downloadConflictModeSelect = document.getElementById('download-conflict-mode-select');
    const uploadConflictModeSelect = document.getElementById('upload-conflict-mode-select');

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
                logAction('INFO', t('msg_config_saved') || 'Ayarlar kaydedildi.');
                await showAppAlert(t('msg_config_saved') || 'Ayarlar başarıyla kaydedildi!');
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

    if (btnSaveSettings) {
        btnSaveSettings.addEventListener('click', async () => {
            try {
                await autoSaveConfig();
                logAction('INFO', t('msg_config_saved') || 'Ayarlar kaydedildi.');
                await showAppAlert(t('msg_config_saved') || 'Ayarlar başarıyla kaydedildi!');
            } catch (err) {
                logAction('ERROR', `Ayarlar kaydedilemedi: ${err}`);
            }
        });
    }

    if (btnClearLog && logConsole) {
        btnClearLog.addEventListener('click', () => {
            const consoleEl = document.getElementById('log-console');
            if (consoleEl) consoleEl.innerHTML = '';
            logAction('INFO', t('log_log_cleared'));
        });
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

    if (minimizeToTrayCheckbox) {
        minimizeToTrayCheckbox.addEventListener('change', autoSaveConfig);
    }
    if (enableNotificationsCheckbox) {
        enableNotificationsCheckbox.addEventListener('change', autoSaveConfig);
    }
    if (enableLoggingCheckbox) {
        enableLoggingCheckbox.addEventListener('change', autoSaveConfig);
    }
    const logLevelSelect = document.getElementById('log-level-select');
    if (logLevelSelect) {
        logLevelSelect.addEventListener('change', autoSaveConfig);
    }
    if (downloadConflictModeSelect) {
        downloadConflictModeSelect.addEventListener('change', autoSaveConfig);
    }
    if (uploadConflictModeSelect) {
        uploadConflictModeSelect.addEventListener('change', autoSaveConfig);
    }
}
