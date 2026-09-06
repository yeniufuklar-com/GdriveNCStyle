// frontend/src/modules/tabGmail.js
// Phase 4: Gmail Attachment Saver module

import {
    StartGmailAttachmentSave,
    PauseGmailAttachmentSave,
    ResumeGmailAttachmentSave,
    StopGmailAttachmentSave,
    GetFolderDetails,
    GetSubfolders
} from '../../wailsjs/go/main/App';
import {
    state,
    formatDisplayName,
    sortDriveItems
} from './state.js';
import { t } from './i18n.js';
import { showAppAlert, showAppConfirm } from './dialogs.js';
import { logAction } from './logger.js';
import { autoSaveConfig } from './settings.js';
import { openDriveContextMenu } from './driveTreeContextMenu.js';
import { getTargetTreeNodeFullPath } from './tabUpload.js';

// DOM Elements
export const tabBtnGmail = document.getElementById('tab-btn-gmail');
export const tabPanelGmail = document.getElementById('tab-panel-gmail');
export const gmailTargetFolderInput = document.getElementById('gmail-target-folder-input');
export const gmailTargetFolderIDInput = document.getElementById('gmail-target-folder-id');
export const btnBrowseGmailDrive = document.getElementById('btn-browse-gmail-drive');
export const gmailDriveTreePanel = document.getElementById('gmail-drive-tree-panel');
export const gmailDriveTreeContainer = document.getElementById('gmail-drive-tree-container');
export const btnCloseGmailDriveTree = document.getElementById('btn-close-gmail-drive-tree');
export const gmailAllowedExt = document.getElementById('gmail-allowed-ext');
export const gmailStartDate = document.getElementById('gmail-start-date');
export const gmailEndDate = document.getElementById('gmail-end-date');
export const gmailNDaysBefore = document.getElementById('gmail-ndays-before');
export const gmailSenderFilter = document.getElementById('gmail-sender-filter');
export const gmailProcessLabel = document.getElementById('gmail-process-label');
export const gmailSaveBodyAsImage = document.getElementById('gmail-save-body-as-image');
export const btnStartGmailSave = document.getElementById('btn-start-gmail-save');
export const btnPauseGmail = document.getElementById('btn-pause-gmail');
export const btnStopGmail = document.getElementById('btn-stop-gmail');

export const gmailProgressSection = document.getElementById('gmail-progress-section');
export const gmailProgressBarFill = document.getElementById('gmail-progress-bar-fill');
export const gmailProgressPercent = document.getElementById('gmail-progress-percent');
export const gmailProgressCurrentMail = document.getElementById('gmail-progress-current-mail');

function togglerText(nodeElement, text) {
    const toggler = nodeElement.querySelector('.tree-toggler');
    if (toggler) toggler.textContent = text;
}

export function resetGmailProgressBar() {
    if (gmailProgressBarFill) gmailProgressBarFill.style.width = '0%';
    if (gmailProgressPercent) gmailProgressPercent.textContent = '0%';
    if (gmailProgressCurrentMail) gmailProgressCurrentMail.textContent = 'Hazırlanıyor...';
    if (gmailProgressSection) gmailProgressSection.style.display = 'block';
}

export function updateGmailButtonStates(isRunning, isPaused) {
    state.isGmailPausedLocally = isPaused;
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
    if (tabBtnGmail) {
        tabBtnGmail.addEventListener('click', () => {
            if (typeof switchTabCallback === 'function') {
                switchTabCallback('gmail');
            }
        });
    }

    if (btnBrowseGmailDrive) {
        btnBrowseGmailDrive.addEventListener('click', () => {
            if (gmailDriveTreePanel.style.display === 'none' || !gmailDriveTreePanel.style.display) {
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
            state.isGmailPausedLocally = !state.isGmailPausedLocally;
            updateGmailButtonStates(true, state.isGmailPausedLocally);
            if (state.isGmailPausedLocally) {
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
}

export async function loadGmailDriveFolderTree(rootID) {
    if (!gmailDriveTreeContainer) return;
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
    label.textContent = `📁 ${formatDisplayName(name)}`;

    content.addEventListener('click', (e) => {
        e.stopPropagation();
        if (gmailTargetFolderIDInput) gmailTargetFolderIDInput.value = id;
        const fullDrivePath = getTargetTreeNodeFullPath(node);
        if (gmailTargetFolderInput) gmailTargetFolderInput.value = fullDrivePath;
        if (gmailDriveTreePanel) gmailDriveTreePanel.style.display = 'none';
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

export async function expandGmailTargetFolderNode(nodeElement, parentID) {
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
                const childNode = createGmailTargetTreeNode(item.id, item.name, false);
                childrenContainer.appendChild(childNode);
            });
        }
    } catch (err) {
        togglerText(nodeElement, '▶');
        logAction('ERROR', `Alt klasörler alınamadı (${parentID}): ${err}`);
    }
}
