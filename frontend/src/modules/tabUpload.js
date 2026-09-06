import {
    GetSubfolders,
    GetFolderDetails,
    StartUpload,
    PauseUpload,
    ResumeUpload,
    StopUpload,
    SelectFolderDialog,
    GetLocalDirectoryContents,
    GetPathMetadata
} from '../../wailsjs/go/main/App.js';

import { OnFileDrop, EventsOn } from '../../wailsjs/runtime/runtime.js';
import { state, formatDisplayName, formatFileSize, formatBytesProgress, isChildOf, sortDriveItems } from './state.js';
import { t } from './i18n.js';
import { showAppAlert, showAppConfirm } from './dialogs.js';
import { logAction } from './logger.js';
import { openDriveContextMenu } from './driveTreeContextMenu.js';
import { autoSaveConfig } from './settings.js';

// DOM Elements
export const tabBtnUpload = document.getElementById('tab-btn-upload');
export const uploadTargetDriveInput = document.getElementById('upload-target-drive-input');
export const uploadTargetDriveIDInput = document.getElementById('upload-target-drive-id');
export const btnBrowseUploadTargetDrive = document.getElementById('btn-browse-upload-target-drive');
export const targetDriveTreePanel = document.getElementById('target-drive-tree-panel');
export const targetDriveTreeContainer = document.getElementById('target-drive-tree-container');
export const btnCloseTargetDriveTree = document.getElementById('btn-close-target-drive-tree');
export const targetDriveFolderStatus = document.getElementById('target-drive-folder-status');
export const uploadPathsList = document.getElementById('upload-paths-list');
export const btnBrowseUploadLocal = document.getElementById('btn-browse-upload-local');
export const btnClearUploadPaths = document.getElementById('btn-clear-upload-paths');
export const uploadConflictModeSelect = document.getElementById('upload-conflict-mode');
export const btnStartUpload = document.getElementById('btn-start-upload');
export const btnPauseUpload = document.getElementById('btn-pause-upload');
export const btnStopUpload = document.getElementById('btn-stop-upload');
export const uploadProgressSection = document.getElementById('upload-progress-section');
export const uploadProgressBarFill = document.getElementById('upload-progress-bar-fill');
export const uploadProgressPercent = document.getElementById('upload-progress-percent');
export const uploadProgressCurrentFile = document.getElementById('upload-progress-current-file');
export const syncProgressCard = document.getElementById('sync-progress-card');

function togglerText(nodeElement, text) {
    const toggler = nodeElement.querySelector('.tree-toggler');
    if (toggler) toggler.textContent = text;
}

export function resetUploadProgressBar() {
    if (syncProgressCard) syncProgressCard.style.display = 'block';
    if (uploadProgressSection) uploadProgressSection.style.display = 'block';
    if (uploadProgressBarFill) uploadProgressBarFill.style.width = '0%';
    if (uploadProgressPercent) uploadProgressPercent.textContent = '0% (0 / 0 Dosya)';
    if (uploadProgressCurrentFile) uploadProgressCurrentFile.textContent = '-';
}

export function updateUploadProgressBar(processed, total, currentFile, processedBytes, totalBytes) {
    const syncProgressCard = document.getElementById('sync-progress-card');
    const uploadProgressSection = document.getElementById('upload-progress-section');
    const uploadProgressBarFill = document.getElementById('upload-progress-bar-fill');
    const uploadProgressPercent = document.getElementById('upload-progress-percent');
    const uploadProgressCurrentFile = document.getElementById('upload-progress-current-file');

    if (syncProgressCard) syncProgressCard.style.display = 'block';
    if (uploadProgressSection) uploadProgressSection.style.display = 'block';
    const percent = total > 0 ? Math.min(100, Math.round((processed / total) * 100)) : 0;
    if (uploadProgressBarFill) uploadProgressBarFill.style.width = `${percent}%`;
    const bytesFormatted = formatBytesProgress(processedBytes, totalBytes);
    if (uploadProgressPercent) uploadProgressPercent.textContent = `${percent}% (${processed} / ${total} Dosya)${bytesFormatted}`;
    if (currentFile && uploadProgressCurrentFile) uploadProgressCurrentFile.textContent = currentFile;
}

export function updateUploadButtonStates(isRunning, isPaused) {
    state.isUploadRunning = isRunning;
    state.isUploadPausedLocally = isPaused;

    const btnStartUpload = document.getElementById('btn-start-upload');
    const btnBrowseUploadLocal = document.getElementById('btn-browse-upload-local');
    const btnPauseUpload = document.getElementById('btn-pause-upload');
    const btnStopUpload = document.getElementById('btn-stop-upload');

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

export function renderUploadPathsList() {
    const uploadPathsList = document.getElementById('upload-paths-list');
    const uploadLocalPathInput = document.getElementById('upload-local-path-input');
    if (!uploadPathsList) return;

    uploadPathsList.innerHTML = '';
    if (state.uploadLocalPaths.length === 0) {
        uploadPathsList.innerHTML = `<li class="empty-list-msg">${t('msg_no_local_folders')}</li>`;
        if (uploadLocalPathInput) uploadLocalPathInput.value = '';
        return;
    }

    if (uploadLocalPathInput) uploadLocalPathInput.value = state.uploadLocalPaths.join('; ');
    const removeBtnLabel = t('btn_remove', 'Kaldır');
    const inspectBtnLabel = t('btn_inspect', 'İçeriği Seç...');

    state.uploadLocalPaths.forEach((path, index) => {
        const li = document.createElement('li');
        const selInfo = state.uploadPathSelections[path];
        const meta = state.uploadPathMeta[path];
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
            const rmPath = state.uploadLocalPaths[idx];
            delete state.uploadPathSelections[rmPath];
            delete state.uploadItemCustomStates[rmPath];
            delete state.uploadItemCustomDefaults[rmPath];
            delete state.uploadPathMeta[rmPath];
            state.uploadLocalPaths.splice(idx, 1);
            renderUploadPathsList();
            autoSaveConfig();
        });

        uploadPathsList.appendChild(li);
    });
}

export async function addLocalPathToUpload(path) {
    if (!path) return false;
    const cleanPath = path.trim();
    if (!cleanPath || state.uploadLocalPaths.includes(cleanPath)) return false;

    state.uploadLocalPaths.push(cleanPath);
    if (!state.uploadItemCustomStates[cleanPath]) {
        state.uploadItemCustomStates[cleanPath] = {};
    }

    try {
        const meta = await GetPathMetadata(cleanPath);
        if (meta) {
            state.uploadPathMeta[cleanPath] = meta;
        }
    } catch (_) {}

    return true;
}

export async function handleDroppedPaths(paths, switchTabFunc) {
    if (!paths) return;
    const pathList = Array.isArray(paths) ? paths : [paths];
    if (pathList.length === 0) return;

    if (typeof switchTabFunc === 'function') {
        switchTabFunc('upload');
    }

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

export async function openFolderInspectorModal(dirPath) {
    const folderInspectorModal = document.getElementById('folder-inspector-modal');
    const modalPathTitle = document.getElementById('modal-path-title');
    const modalTreeContainer = document.getElementById('modal-tree-container');
    if (!folderInspectorModal || !modalPathTitle || !modalTreeContainer) return;

    state.activeInspectPath = dirPath;
    modalPathTitle.textContent = `📂 ${dirPath}`;
    modalPathTitle.title = dirPath;
    modalTreeContainer.innerHTML = `<div class="tree-loading">${t('status_loading_folders')}</div>`;
    folderInspectorModal.style.display = 'flex';

    if (!state.uploadItemCustomStates[dirPath]) {
        state.uploadItemCustomStates[dirPath] = {};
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

export function createLocalInspectorNode(item) {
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

    const rootStateMap = state.uploadItemCustomStates[state.activeInspectPath] || {};
    const savedState = rootStateMap[item.path];
    const defaultState = state.uploadItemCustomDefaults[state.activeInspectPath];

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

export function recordModalItemState(checkbox) {
    if (!state.activeInspectPath) return;
    const node = checkbox.closest('.tree-node');
    if (!node || !node.dataset.path) return;

    const currentPath = node.dataset.path;
    const isChecked = checkbox.checked;
    checkbox.indeterminate = false;

    if (!state.uploadItemCustomStates[state.activeInspectPath]) {
        state.uploadItemCustomStates[state.activeInspectPath] = {};
    }
    const rootMap = state.uploadItemCustomStates[state.activeInspectPath];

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

export function updateIndeterminateStates() {
    if (!state.activeInspectPath) return;
    const rootMap = state.uploadItemCustomStates[state.activeInspectPath] || {};
    const modalTreeContainer = document.getElementById('modal-tree-container');
    if (!modalTreeContainer) return;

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

export function updateModalSelectedSummary() {
    updateIndeterminateStates();
    const modalTreeContainer = document.getElementById('modal-tree-container');
    const modalSelectedSummary = document.getElementById('modal-selected-summary');
    if (!modalTreeContainer || !modalSelectedSummary) return;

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

export function calculateAndApplyModalSelections() {
    if (!state.activeInspectPath) return;
    const modalTreeContainer = document.getElementById('modal-tree-container');
    if (!modalTreeContainer) return;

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

    state.uploadPathSelections[state.activeInspectPath] = { files: fileCount, folders: folderCount };
    renderUploadPathsList();
    autoSaveConfig();
}

export function selectAllModalItems() {
    if (!state.activeInspectPath) return;
    state.uploadItemCustomDefaults[state.activeInspectPath] = true;
    const modalTreeContainer = document.getElementById('modal-tree-container');
    if (!modalTreeContainer) return;
    
    const checkboxes = modalTreeContainer.querySelectorAll('.modal-checkbox');
    checkboxes.forEach(cb => {
        cb.checked = true;
        cb.indeterminate = false;
        const node = cb.closest('.tree-node');
        if (node && node.dataset.path) {
            state.uploadItemCustomStates[state.activeInspectPath][node.dataset.path] = true;
        }
    });

    if (state.uploadItemCustomStates[state.activeInspectPath]) {
        for (let key in state.uploadItemCustomStates[state.activeInspectPath]) {
            state.uploadItemCustomStates[state.activeInspectPath][key] = true;
        }
    }
    updateModalSelectedSummary();
}

export function deselectAllModalItems() {
    if (!state.activeInspectPath) return;
    state.uploadItemCustomDefaults[state.activeInspectPath] = false;
    const modalTreeContainer = document.getElementById('modal-tree-container');
    if (!modalTreeContainer) return;

    const checkboxes = modalTreeContainer.querySelectorAll('.modal-checkbox');
    checkboxes.forEach(cb => {
        cb.checked = false;
        cb.indeterminate = false;
        const node = cb.closest('.tree-node');
        if (node && node.dataset.path) {
            state.uploadItemCustomStates[state.activeInspectPath][node.dataset.path] = false;
        }
    });

    if (state.uploadItemCustomStates[state.activeInspectPath]) {
        for (let key in state.uploadItemCustomStates[state.activeInspectPath]) {
            state.uploadItemCustomStates[state.activeInspectPath][key] = false;
        }
    }
    updateModalSelectedSummary();
}

export function toggleSelectModalItems() {
    if (!state.activeInspectPath) return;
    const modalTreeContainer = document.getElementById('modal-tree-container');
    if (!modalTreeContainer) return;

    const checkboxes = modalTreeContainer.querySelectorAll('.modal-checkbox');
    checkboxes.forEach(cb => {
        cb.checked = !cb.checked;
        cb.indeterminate = false;
        const node = cb.closest('.tree-node');
        if (node && node.dataset.path) {
            state.uploadItemCustomStates[state.activeInspectPath][node.dataset.path] = cb.checked;
        }
    });
    updateModalSelectedSummary();
}

export function getTargetTreeNodeFullPath(nodeElement) {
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

export function createTargetTreeNode(id, name, isExpanded = false) {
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
        const uploadTargetDriveIDInput = document.getElementById('upload-target-drive-id');
        const uploadTargetDriveInput = document.getElementById('upload-target-drive-input');
        const targetDriveFolderStatus = document.getElementById('target-drive-folder-status');

        if (uploadTargetDriveIDInput) uploadTargetDriveIDInput.value = id;
        const fullDrivePath = getTargetTreeNodeFullPath(node);
        state.uploadTargetDriveName = fullDrivePath;
        if (uploadTargetDriveInput) {
            uploadTargetDriveInput.value = state.uploadTargetDriveName;
            uploadTargetDriveInput.title = state.uploadTargetDriveName;
        }
        if (targetDriveFolderStatus) {
            targetDriveFolderStatus.innerHTML = `Seçilen Hedef Klasör: <strong>📂 ${state.uploadTargetDriveName}</strong>`;
            targetDriveFolderStatus.title = state.uploadTargetDriveName;
        }
        const msg = (t('log_target_folder_selected') || 'Hedef Drive yükleme klasörü seçildi: {name}').replace('{name}', state.uploadTargetDriveName);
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

export async function expandTargetFolderNode(nodeElement, parentID) {
    const childrenContainer = nodeElement.querySelector('.tree-children');
    if (!childrenContainer) return;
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

export async function loadTargetDriveFolderTree(rootID) {
    const targetTreeContainer = document.getElementById('target-tree-container');
    if (!targetTreeContainer) return;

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

export function setupUploadTab(switchTabFunc) {
    const btnBrowseUploadLocal = document.getElementById('btn-browse-upload-local');
    const uploadDropZone = document.getElementById('upload-drop-zone');
    const btnClearUploadPaths = document.getElementById('btn-clear-upload-paths');
    const btnStartUpload = document.getElementById('btn-start-upload');
    const btnBrowseTargetDriveFolder = document.getElementById('btn-browse-target-drive-folder');
    const btnCloseTargetTree = document.getElementById('btn-close-target-tree');
    const targetDriveTreePanel = document.getElementById('target-drive-tree-panel');
    const uploadTargetDriveIDInput = document.getElementById('upload-target-drive-id');
    const btnPauseUpload = document.getElementById('btn-pause-upload');
    const btnStopUpload = document.getElementById('btn-stop-upload');

    const folderInspectorModal = document.getElementById('folder-inspector-modal');
    const btnCloseModal = document.getElementById('btn-close-modal');
    const btnApplyModalSelection = document.getElementById('btn-apply-modal-selection');
    const modalContextMenu = document.getElementById('modal-context-menu');
    const modalTreeContainer = document.getElementById('modal-tree-container');
    const ctxSelectAll = document.getElementById('ctx-select-all');
    const ctxDeselectAll = document.getElementById('ctx-deselect-all');
    const tabBtnUpload = document.getElementById('tab-btn-upload');
    if (tabBtnUpload) {
        tabBtnUpload.addEventListener('click', () => {
            if (typeof switchTabFunc === 'function') {
                switchTabFunc('upload');
            }
        });
    }

    if (btnBrowseUploadLocal) {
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
    }

    if (uploadDropZone) {
        uploadDropZone.addEventListener('click', () => {
            if (btnBrowseUploadLocal) btnBrowseUploadLocal.click();
        });

        ['dragenter', 'dragover'].forEach(evt => {
            uploadDropZone.addEventListener(evt, () => {
                uploadDropZone.classList.add('drag-over');
            });
        });

        ['dragleave', 'dragend'].forEach(evt => {
            uploadDropZone.addEventListener(evt, () => {
                uploadDropZone.classList.remove('drag-over');
            });
        });

        uploadDropZone.addEventListener('drop', (e) => {
            uploadDropZone.classList.remove('drag-over');
            if (e.dataTransfer) {
                const paths = [];
                if (e.dataTransfer.files && e.dataTransfer.files.length > 0) {
                    for (let i = 0; i < e.dataTransfer.files.length; i++) {
                        const f = e.dataTransfer.files[i];
                        if (f.path) paths.push(f.path);
                    }
                }
                if (paths.length > 0) {
                    handleDroppedPaths(paths, switchTabFunc);
                }
            }
        });
    }

    // Register Wails OnFileDrop runtime handler
    if (typeof OnFileDrop === 'function') {
        try {
            OnFileDrop((x, y, paths) => {
                handleDroppedPaths(paths, switchTabFunc);
            }, false);
        } catch (err) {
            console.warn("OnFileDrop kayıt hatası:", err);
        }
    }

    EventsOn('wails:file-drop', (x, y, paths) => {
        if (Array.isArray(paths) && paths.length > 0) {
            handleDroppedPaths(paths, switchTabFunc);
        } else if (Array.isArray(x) && x.length > 0) {
            handleDroppedPaths(x, switchTabFunc);
        }
    });

    EventsOn('file:drop', (data) => {
        const paths = (data && data.paths) ? data.paths : data;
        handleDroppedPaths(paths, switchTabFunc);
    });

    if (btnClearUploadPaths) {
        btnClearUploadPaths.addEventListener('click', () => {
            state.uploadLocalPaths = [];
            state.uploadPathSelections = {};
            state.uploadItemCustomStates = {};
            state.uploadItemCustomDefaults = {};
            state.uploadPathMeta = {};
            renderUploadPathsList();
            logAction('INFO', t('log_list_cleared'));
            autoSaveConfig();
        });
    }

    if (btnBrowseTargetDriveFolder && targetDriveTreePanel) {
        btnBrowseTargetDriveFolder.addEventListener('click', () => {
            if (targetDriveTreePanel.style.display === 'none') {
                targetDriveTreePanel.style.display = 'flex';
                loadTargetDriveFolderTree(state.configuredRootID);
            } else {
                targetDriveTreePanel.style.display = 'none';
            }
        });
    }

    if (btnCloseTargetTree && targetDriveTreePanel) {
        btnCloseTargetTree.addEventListener('click', () => {
            targetDriveTreePanel.style.display = 'none';
        });
    }

    if (btnStartUpload) {
        btnStartUpload.addEventListener('click', async () => {
            const targetDriveID = (uploadTargetDriveIDInput && uploadTargetDriveIDInput.value.trim()) || 'root';

            if (state.uploadLocalPaths.length === 0) {
                await showAppAlert(t('msg_no_local_folders'));
                return;
            }

            autoSaveConfig();
            resetUploadProgressBar();
            updateUploadProgressBar(0, 0, 'Yerel dosyalar ve alt klasör yapısı taranıyor...');
            if (syncStatus) syncStatus.textContent = 'Durum: Yerel dosyalar taranıyor ve analiz ediliyor...';
            const msg = (t('log_upload_starting') || '{count} yerel klasör için yükleme başlatılıyor...').replace('{count}', state.uploadLocalPaths.length);
            logAction('INFO', msg);

            const sanitizedSelections = {};
            for (let rootPath in state.uploadItemCustomStates) {
                sanitizedSelections[rootPath] = {};
                for (let itemPath in state.uploadItemCustomStates[rootPath]) {
                    const val = state.uploadItemCustomStates[rootPath][itemPath];
                    sanitizedSelections[rootPath][itemPath] = (val === true);
                }
            }

            const res = await StartUpload(state.uploadLocalPaths, targetDriveID, sanitizedSelections);
            if (res !== 'OK') {
                await showAppAlert(res);
            } else {
                updateUploadButtonStates(true, false);
            }
        });
    }

    if (btnCloseModal && folderInspectorModal) {
        btnCloseModal.addEventListener('click', () => {
            folderInspectorModal.style.display = 'none';
            if (modalContextMenu) modalContextMenu.style.display = 'none';
        });
    }

    if (btnApplyModalSelection && folderInspectorModal) {
        btnApplyModalSelection.addEventListener('click', () => {
            folderInspectorModal.style.display = 'none';
            if (modalContextMenu) modalContextMenu.style.display = 'none';
            calculateAndApplyModalSelections();
        });
    }

    if (btnPauseUpload) {
        btnPauseUpload.addEventListener('click', () => {
            state.isUploadPausedLocally = !state.isUploadPausedLocally;
            updateUploadButtonStates(true, state.isUploadPausedLocally);
            if (state.isUploadPausedLocally) {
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

    // Modal Context Menu
    if (modalTreeContainer && modalContextMenu) {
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
    }

    if (ctxSelectAll && modalContextMenu) {
        ctxSelectAll.addEventListener('click', () => {
            selectAllModalItems();
            modalContextMenu.style.display = 'none';
        });
    }

    if (ctxDeselectAll && modalContextMenu) {
        ctxDeselectAll.addEventListener('click', () => {
            deselectAllModalItems();
            modalContextMenu.style.display = 'none';
        });
    }

    if (ctxToggleSelect && modalContextMenu) {
        ctxToggleSelect.addEventListener('click', () => {
            toggleSelectModalItems();
            modalContextMenu.style.display = 'none';
        });
    }

    document.addEventListener('keydown', (e) => {
        if (folderInspectorModal && folderInspectorModal.style.display === 'flex') {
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
