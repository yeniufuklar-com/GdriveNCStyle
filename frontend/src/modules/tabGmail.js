// frontend/src/modules/tabGmail.js
// Phase 4: Gmail Attachment Saver module

import {
    StartGmailAttachmentSave,
    PauseGmailAttachmentSave,
    ResumeGmailAttachmentSave,
    StopGmailAttachmentSave,
    GetFolderDetails,
    GetSubfolders
} from '../../wailsjs/go/main/App.js';
import {
    state,
    formatDisplayName,
    setProgressFileText,
    sortDriveItems,
    escapeHtml
} from './state.js';
import { t, tf } from './i18n.js';
import { showAppAlert, showAppConfirm } from './dialogs.js';
import { logAction } from './logger.js';
import { autoSaveConfig } from './settings.js';
import { openDriveContextMenu } from './driveTreeContextMenu.js';
import { getTargetTreeNodeFullPath } from './tabUpload.js';

function togglerText(nodeElement, text) {
    const toggler = nodeElement.querySelector('.tree-toggler');
    if (toggler) toggler.textContent = text;
}

export function resetGmailProgressBar() {
    const syncProgressCard = document.getElementById('sync-progress-card');
    const gmailProgressBarFill = document.getElementById('gmail-progress-bar-fill');
    const gmailProgressPercent = document.getElementById('gmail-progress-percent');
    const gmailProgressCurrentMail = document.getElementById('gmail-progress-current-mail');
    const gmailProgressSection = document.getElementById('gmail-progress-section');
    const btnCloseGmailProgress = document.getElementById('btn-close-gmail-progress');

    if (syncProgressCard) syncProgressCard.style.display = 'block';
    if (gmailProgressBarFill) gmailProgressBarFill.style.width = '0%';
    if (gmailProgressPercent) gmailProgressPercent.textContent = '0%';
    if (gmailProgressCurrentMail) setProgressFileText(gmailProgressCurrentMail, t('prog_preparing', 'Hazırlanıyor...'));
    if (gmailProgressSection) gmailProgressSection.style.display = 'block';
    if (btnCloseGmailProgress) btnCloseGmailProgress.style.display = 'none';
}

export function updateGmailButtonStates(isRunning, isPaused) {
    state.isGmailRunning = isRunning;
    state.isGmailPausedLocally = isPaused;
    const btnStartGmailSave = document.getElementById('btn-start-gmail-save');
    const btnPauseGmail = document.getElementById('btn-pause-gmail');
    const btnStopGmail = document.getElementById('btn-stop-gmail');

    if (btnStartGmailSave) btnStartGmailSave.disabled = isRunning;

    if (btnPauseGmail) {
        btnPauseGmail.disabled = !isRunning;
        btnPauseGmail.textContent = isPaused ? t('btn_resume') : t('btn_pause');
    }
    if (btnStopGmail) {
        btnStopGmail.disabled = !isRunning;
    }
}

export function setupGmailTabLogic(switchTabCallback) {
    const tabBtnGmail = document.getElementById('tab-btn-gmail');
    const btnBrowseGmailDrive = document.getElementById('btn-browse-gmail-drive');
    const btnCloseGmailDriveTree = document.getElementById('btn-close-gmail-drive-tree');
    const btnStartGmailSave = document.getElementById('btn-start-gmail-save');
    const btnPauseGmail = document.getElementById('btn-pause-gmail');
    const btnStopGmail = document.getElementById('btn-stop-gmail');
    const gmailSaveBodyAsImage = document.getElementById('gmail-save-body-as-image');

    if (tabBtnGmail) {
        tabBtnGmail.addEventListener('click', () => {
            if (typeof switchTabCallback === 'function') {
                switchTabCallback('gmail');
            }
        });
    }

    if (btnBrowseGmailDrive) {
        btnBrowseGmailDrive.addEventListener('click', () => {
            const panel = document.getElementById('gmail-drive-tree-panel');
            if (panel) {
                if (panel.style.display === 'none' || !panel.style.display) {
                    panel.style.display = 'flex';
                    loadGmailDriveFolderTree(state.configuredRootID || 'root');
                } else {
                    panel.style.display = 'none';
                }
            }
        });
    }

    if (btnCloseGmailDriveTree) {
        btnCloseGmailDriveTree.addEventListener('click', () => {
            const panel = document.getElementById('gmail-drive-tree-panel');
            if (panel) panel.style.display = 'none';
        });
    }

    if (btnStartGmailSave) {
        btnStartGmailSave.addEventListener('click', async () => {
            const groupingRadio = document.querySelector('input[name="gmail-grouping-type"]:checked');
            const groupingType = groupingRadio ? groupingRadio.value : 'subject_grouped';
            const gmailTargetFolderIDInput = document.getElementById('gmail-target-folder-id');
            const gmailTargetFolderInput = document.getElementById('gmail-target-folder-input');
            const gmailAllowedExt = document.getElementById('gmail-allowed-ext');
            const gmailStartDate = document.getElementById('gmail-start-date');
            const gmailEndDate = document.getElementById('gmail-end-date');
            const gmailNDaysBefore = document.getElementById('gmail-ndays-before');
            const gmailSenderFilter = document.getElementById('gmail-sender-filter');
            const gmailProcessLabel = document.getElementById('gmail-process-label');
            const gmailSaveBodyAsImage = document.getElementById('gmail-save-body-as-image');

            const cfg = {
                target_drive_folder_id: gmailTargetFolderIDInput ? gmailTargetFolderIDInput.value.trim() : '',
                target_drive_folder_name: (gmailTargetFolderInput && gmailTargetFolderInput.value.trim()) || 'Gelen Maillerim',
                grouping_type: groupingType,
                allowed_extensions: gmailAllowedExt ? gmailAllowedExt.value.trim() : '',
                start_date: gmailStartDate ? gmailStartDate.value.trim() : '',
                end_date: gmailEndDate ? gmailEndDate.value.trim() : '',
                n_days_before: (gmailNDaysBefore && parseInt(gmailNDaysBefore.value)) || 30,
                email_filter: gmailSenderFilter ? gmailSenderFilter.value.trim() : '',
                process_label_name: (gmailProcessLabel && gmailProcessLabel.value.trim()) || "Drive'a Kaydedildi",
                save_body_as_image: gmailSaveBodyAsImage ? gmailSaveBodyAsImage.checked : false
            };

            autoSaveConfig();
            resetGmailProgressBar();
            logAction('INFO', tf('log_ui_tabgmail_01', 'Gmail ek kaydetme işlemi başlatılıyor (Hedef Klasör: {p0}, Gruplama: {p1})...', { p0: cfg.target_drive_folder_name, p1: cfg.grouping_type }));

            try {
                await StartGmailAttachmentSave(cfg);
                updateGmailButtonStates(true, false);
            } catch (err) {
                await showAppAlert(`${t('title_error', 'Hata')}: ${err}`);
                logAction('ERROR', tf('log_ui_tabgmail_02', 'Gmail kaydetme başlatılamadı: {p0}', { p0: err }));
            }
        });
    }

    if (btnPauseGmail) {
        btnPauseGmail.addEventListener('click', () => {
            state.isGmailPausedLocally = !state.isGmailPausedLocally;
            updateGmailButtonStates(true, state.isGmailPausedLocally);
            if (state.isGmailPausedLocally) {
                logAction('INFO', t('log_ui_tabgmail_03', 'Gmail ek kaydetme işlemi duraklatıldı.'));
                PauseGmailAttachmentSave().catch(err => logAction('ERROR', tf('log_ui_tabgmail_04', 'Gmail duraklatılamadı: {p0}', { p0: err })));
            } else {
                logAction('INFO', t('log_ui_tabgmail_05', 'Gmail ek kaydetme işlemi devam ettiriliyor.'));
                ResumeGmailAttachmentSave().catch(err => logAction('ERROR', tf('log_ui_tabgmail_06', 'Gmail devam ettirilemedi: {p0}', { p0: err })));
            }
        });
    }

    if (btnStopGmail) {
        btnStopGmail.addEventListener('click', async () => {
            const confirmed = await showAppConfirm(t('msg_confirm_stop'));
            if (confirmed) {
                btnStopGmail.disabled = true;
                const pauseBtn = document.getElementById('btn-pause-gmail');
                if (pauseBtn) pauseBtn.disabled = true;
                logAction('WARNING', t('log_ui_tabgmail_07', 'Gmail ek kaydetme durduruluyor...'));
                StopGmailAttachmentSave().then(() => {
                    updateGmailButtonStates(false, false);
                }).catch(err => {
                    logAction('ERROR', tf('log_ui_tabgmail_08', 'Gmail durdurulamadı: {p0}', { p0: err }));
                    updateGmailButtonStates(false, false);
                });
            }
        });
    }

    if (gmailSaveBodyAsImage) {
        gmailSaveBodyAsImage.addEventListener('change', autoSaveConfig);
    }
}

export async function loadGmailDriveFolderTree(rootID) {
    const gmailDriveTreeContainer = document.getElementById('gmail-drive-tree-container');
    if (!gmailDriveTreeContainer) return;

    gmailDriveTreeContainer.innerHTML = `<div class="tree-loading">${escapeHtml(t('tree_scanning_drive', 'Drive klasörleri taranıyor...'))}</div>`;
    try {
        const rootDetails = await GetFolderDetails(rootID);
        const rootNode = createGmailTargetTreeNode(rootDetails.id, rootDetails.name, true);
        gmailDriveTreeContainer.innerHTML = '';
        gmailDriveTreeContainer.appendChild(rootNode);
        await expandGmailTargetFolderNode(rootNode, rootDetails.id);
    } catch (err) {
        gmailDriveTreeContainer.innerHTML = `<div class="tree-loading" style="color:var(--danger)">${escapeHtml(t('tree_load_failed', 'Klasörler yüklenemedi'))}: ${escapeHtml(err)}</div>`;
    }
}

export function createGmailTargetTreeNode(id, name, isExpanded = false) {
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
    label.textContent = `📁 ${name}`;

    content.addEventListener('click', (e) => {
        e.stopPropagation();
        const gmailTargetFolderIDInput = document.getElementById('gmail-target-folder-id');
        const gmailTargetFolderInput = document.getElementById('gmail-target-folder-input');
        const gmailDriveTreePanel = document.getElementById('gmail-drive-tree-panel');

        if (gmailTargetFolderIDInput) gmailTargetFolderIDInput.value = id;
        const fullDrivePath = getTargetTreeNodeFullPath(node);
        if (gmailTargetFolderInput) gmailTargetFolderInput.value = fullDrivePath;
        if (gmailDriveTreePanel) gmailDriveTreePanel.style.display = 'none';
        logAction('INFO', tf('log_ui_tabgmail_09', 'Gmail ekleri için hedef Drive klasörü seçildi: {p0}', { p0: fullDrivePath }));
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

export async function expandGmailTargetFolderNode(nodeElement, parentID) {
    const childrenContainer = nodeElement.querySelector('.tree-children');
    togglerText(nodeElement, '⏳');

    try {
        const subfolders = await GetSubfolders(parentID);
        nodeElement.dataset.loaded = 'true';

        const visibleSubfolders = Array.isArray(subfolders)
            ? subfolders.filter(item => item && item.id !== '__shared_with_me__' && item.is_virtual !== true)
            : [];

        if (visibleSubfolders.length === 0) {
            togglerText(nodeElement, '•');
            return;
        }

        togglerText(nodeElement, '▼');
        if (childrenContainer) {
            childrenContainer.style.display = 'block';
            const sorted = sortDriveItems(visibleSubfolders);
            sorted.forEach(item => {
                const childNode = createGmailTargetTreeNode(item.id, item.name, false);
                childrenContainer.appendChild(childNode);
            });
        }
    } catch (err) {
        togglerText(nodeElement, '▶');
        logAction('ERROR', tf('log_ui_tabgmail_10', 'Alt klasörler alınamadı ({p0}): {p1}', { p0: parentID, p1: err }));
    }
}
