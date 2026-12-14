// frontend/src/modules/tabUpload.js
// Phase 1 & 2: Local to Drive Upload Tab module

import {
    GetSubfolders,
    GetFolderDetails,
    SearchDrive,
    SearchLocalPaths,
    StartUpload,
    PauseUpload,
    ResumeUpload,
    StopUpload,
    SelectFolderDialog,
    GetLocalDirectoryContents,
    GetPathMetadata,
    NCPreflightDriveQuota
} from '../../wailsjs/go/main/App.js';


import { OnFileDrop, EventsOn } from '../../wailsjs/runtime/runtime.js';
import { state, formatDisplayName, setProgressFileText, formatFileSize, formatBytesProgress, isChildOf, sortDriveItems, getFileIconAndExt, escapeHtml } from './state.js';
import { t, tf } from './i18n.js';
import { showAppAlert, showAppConfirm } from './dialogs.js';
import { logAction } from './logger.js';
import { openDriveContextMenu } from './driveTreeContextMenu.js';
import { autoSaveConfig } from './settings.js';
import { filterTreeNodes, filterListItems, debounce } from './filterUtils.js';
import { quotaPreflightWarning } from './quota.js';


function togglerText(nodeElement, text) {
    const toggler = nodeElement.querySelector('.tree-toggler');
    if (toggler) toggler.textContent = text;
}

export function resetUploadProgressBar() {
    const syncProgressCard = document.getElementById('sync-progress-card');
    const uploadProgressSection = document.getElementById('upload-progress-section');
    const uploadProgressBarFill = document.getElementById('upload-progress-bar-fill');
    const uploadProgressPercent = document.getElementById('upload-progress-percent');
    const uploadProgressCurrentFile = document.getElementById('upload-progress-current-file');
    const btnCloseUploadProgress = document.getElementById('btn-close-upload-progress');

    if (syncProgressCard) syncProgressCard.style.display = 'block';
    if (uploadProgressSection) uploadProgressSection.style.display = 'block';
    if (uploadProgressBarFill) uploadProgressBarFill.style.width = '0%';
    if (uploadProgressPercent) uploadProgressPercent.textContent = `0% (0 / 0 ${t('unit_files', 'Dosya')})`;
    if (uploadProgressCurrentFile) setProgressFileText(uploadProgressCurrentFile, '-');
    if (btnCloseUploadProgress) btnCloseUploadProgress.style.display = 'none';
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
    if (uploadProgressPercent) uploadProgressPercent.textContent = `${percent}% (${processed} / ${total} ${t('unit_files', 'Dosya')})${bytesFormatted}`;
    if (currentFile && uploadProgressCurrentFile) setProgressFileText(uploadProgressCurrentFile, currentFile);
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

        let badgeText = escapeHtml(t('ul_badge_all', '📂 Tüm Dosya & Klasörler'));
        let icon = '📂';

        if (isFile) {
            icon = '📄';
            const sizeStr = meta.size > 0 ? ` (${formatFileSize(meta.size)})` : '';
            badgeText = `${escapeHtml(t('dl_badge_single_file', '📄 Tekil Dosya'))}${sizeStr}`;
        } else if (selInfo) {
            badgeText = escapeHtml(tf('ul_selected_summary', '🎯 {files} Dosya, {folders} Klasör Seçildi', { files: selInfo.selectedFiles, folders: selInfo.selectedFolders }));
        }

        const safePath = escapeHtml(path);
        li.innerHTML = `
            <div class="path-info">
                <span class="path-text" title="${safePath}">${icon} ${safePath}</span>
                <span class="selection-badge">${badgeText}</span>
            </div>
            <div class="path-actions">
                ${!isFile ? `<button class="btn btn-secondary btn-sm btn-inspect-path" data-path="${safePath}" title="${escapeHtml(t('ul_inspect_title', 'Bu klasörün içinden yüklenecek alt klasör ve dosyaları seçin'))}">${inspectBtnLabel}</button>` : ''}
                <button class="btn btn-danger btn-sm btn-remove-path" data-index="${index}">${removeBtnLabel}</button>
            </div>
        `;
        uploadPathsList.appendChild(li);
    });

    const removeBtns = uploadPathsList.querySelectorAll('.btn-remove-path');
    removeBtns.forEach(btn => {
        btn.addEventListener('click', (e) => {
            const idx = parseInt(e.target.dataset.index);
            const removedPath = state.uploadLocalPaths[idx];
            state.uploadLocalPaths.splice(idx, 1);
            if (removedPath) {
                delete state.uploadPathSelections[removedPath];
                delete state.uploadItemCustomStates[removedPath];
                delete state.uploadItemCustomDefaults[removedPath];
                delete state.uploadPathMeta[removedPath];
            }
            renderUploadPathsList();
            const msg = (t('log_local_folder_removed') || 'Yüklenecek klasör listeden çıkarıldı: {path}').replace('{path}', removedPath);
            logAction('INFO', msg);
            autoSaveConfig();
        });
    });

    const inspectBtns = uploadPathsList.querySelectorAll('.btn-inspect-path');
    inspectBtns.forEach(btn => {
        btn.addEventListener('click', (e) => {
            const path = e.target.dataset.path;
            openFolderInspectorModal(path);
        });
    });

    const uploadPathsSearch = document.getElementById('upload-paths-search');
    const uploadPathsMatchBadge = document.getElementById('upload-paths-match-badge');
    if (uploadPathsSearch && uploadPathsSearch.value.trim() !== '') {
        filterListItems(uploadPathsList, uploadPathsSearch.value, uploadPathsMatchBadge);
    }
}

let lastDropTimestamp = 0;
let lastDropKey = '';

export async function addLocalPathToUpload(path) {
    if (!path) return false;
    const cleanPath = path.trim();
    if (!cleanPath) return false;

    if (state.uploadLocalPaths.includes(cleanPath)) {
        logAction('WARNING', tf('log_ui_tabupload_01', 'Bu yol zaten yükleme listesinde mevcut: {p0}', { p0: cleanPath }));
        return false;
    }

    // Immediately push synchronously to prevent race conditions from concurrent calls
    state.uploadLocalPaths.push(cleanPath);
    if (!state.uploadItemCustomStates[cleanPath]) {
        state.uploadItemCustomStates[cleanPath] = {};
    }

    // Retrieve file/directory metadata asynchronously
    GetPathMetadata(cleanPath).then(meta => {
        if (meta) {
            state.uploadPathMeta[cleanPath] = meta;
            renderUploadPathsList();
        }
    }).catch(() => {});

    return true;
}

export async function handleDroppedPaths(paths, switchTabFunc) {
    if (!paths) return;
    const pathList = Array.isArray(paths) ? paths : [paths];
    if (pathList.length === 0) return;

    const now = Date.now();
    const dropKey = pathList.join('|');
    if (now - lastDropTimestamp < 400 && dropKey === lastDropKey) {
        return;
    }
    lastDropTimestamp = now;
    lastDropKey = dropKey;

    let addedCount = 0;
    for (const p of pathList) {
        if (p && typeof p === 'string') {
            const added = await addLocalPathToUpload(p);
            if (added) addedCount++;
        }
    }

    if (addedCount > 0) {
        renderUploadPathsList();
        if (typeof switchTabFunc === 'function') {
            switchTabFunc('upload');
        }
        const msg = tf('ul_dropped_added', '{count} adet dosya/klasör sürükle-bırak ile yükleme listesine eklendi.', { count: addedCount });
        logAction('INFO', msg);
        autoSaveConfig();
    }
}

export async function openFolderInspectorModal(rootPath) {
    state.modalCurrentRootPath = rootPath;
    const modalPathTitle = document.getElementById('modal-path-title');
    const folderInspectorModal = document.getElementById('folder-inspector-modal');
    const modalTreeContainer = document.getElementById('modal-tree-container');
    const modalTreeSearch = document.getElementById('modal-tree-search');
    const btnClearModalSearch = document.getElementById('btn-clear-modal-search');
    const modalTreeMatchBadge = document.getElementById('modal-tree-match-badge');

    if (modalPathTitle) modalPathTitle.textContent = `📂 ${rootPath}`;
    if (modalTreeSearch) modalTreeSearch.value = '';
    if (btnClearModalSearch) btnClearModalSearch.style.display = 'none';
    if (modalTreeMatchBadge) {
        modalTreeMatchBadge.style.display = 'none';
        modalTreeMatchBadge.textContent = '';
    }
    if (folderInspectorModal) folderInspectorModal.style.display = 'flex';
    if (modalTreeContainer) modalTreeContainer.innerHTML = `<div class="tree-loading">${escapeHtml(t('modal_scanning', 'Klasör içeriği taranıyor...'))}</div>`;

    if (!state.uploadItemCustomStates[rootPath]) {
        state.uploadItemCustomStates[rootPath] = {};
    }

    try {
        const contents = await GetLocalDirectoryContents(rootPath);
        if (!modalTreeContainer) return;
        modalTreeContainer.innerHTML = '';

        if (!contents || contents.length === 0) {
            modalTreeContainer.innerHTML = `<div class="tree-loading">${escapeHtml(t('modal_empty_folder', 'Bu klasörün içi boş.'))}</div>`;
            updateModalSelectedSummary();
            return;
        }

        contents.forEach(item => {
            const node = createLocalInspectorNode(item, rootPath);
            modalTreeContainer.appendChild(node);
        });

        updateIndeterminateStates(modalTreeContainer);
        updateModalSelectedSummary();
    } catch (err) {
        if (modalTreeContainer) {
            modalTreeContainer.innerHTML = `<div class="tree-loading" style="color:var(--danger)">${escapeHtml(t('modal_read_failed', 'İçerik okunamadı'))}: ${escapeHtml(err)}</div>`;
        }
        logAction('ERROR', tf('log_ui_tabupload_02', 'Klasör taranırken hata ({p0}): {p1}', { p0: rootPath, p1: err }));
    }
}

export function createLocalInspectorNode(item, rootPath) {
    const node = document.createElement('div');
    node.className = 'tree-node';
    node.dataset.path = item.path;
    node.dataset.name = item.name;
    node.dataset.isDir = item.is_dir ? 'true' : 'false';

    const content = document.createElement('div');
    content.className = 'tree-node-content';

    const toggler = document.createElement('span');
    toggler.className = 'tree-toggler';
    if (item.is_dir) {
        toggler.textContent = '▶';
    } else {
        toggler.textContent = '•';
        toggler.style.visibility = 'hidden';
    }

    const checkbox = document.createElement('input');
    checkbox.type = 'checkbox';
    checkbox.className = 'tree-checkbox';
    checkbox.dataset.path = item.path;

    const savedState = state.uploadItemCustomStates[rootPath][item.path];
    if (savedState !== undefined) {
        checkbox.checked = savedState;
    } else {
        checkbox.checked = true;
    }

    checkbox.addEventListener('change', (e) => {
        const isChecked = e.target.checked;
        checkbox.indeterminate = false;
        recordModalItemState(item.path, isChecked);

        const childCheckboxes = node.querySelectorAll('.tree-checkbox');
        childCheckboxes.forEach(cb => {
            cb.checked = isChecked;
            cb.indeterminate = false;
            recordModalItemState(cb.dataset.path, isChecked);
        });

        const modalTreeContainer = document.getElementById('modal-tree-container');
        if (modalTreeContainer) updateIndeterminateStates(modalTreeContainer);
        updateModalSelectedSummary();
    });

    const label = document.createElement('span');
    label.className = 'tree-label';
    label.title = item.path;
    if (item.is_dir) {
        label.textContent = `📁 ${item.name}`;
        label.style.fontWeight = '600';
    } else {
        const { icon } = getFileIconAndExt(item.name);
        const sizeStr = item.size > 0 ? ` (${formatFileSize(item.size)})` : '';
        label.textContent = `${icon} ${item.name}${sizeStr}`;
        label.style.fontWeight = '400';
    }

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
                    togglerText(node, '⏳');
                    try {
                        const subContents = await GetLocalDirectoryContents(item.path);
                        node.dataset.loaded = 'true';
                        togglerText(node, '▼');

                        if (subContents && subContents.length > 0) {
                            subContents.forEach(subItem => {
                                const subNode = createLocalInspectorNode(subItem, rootPath);
                                const subCb = subNode.querySelector(':scope > .tree-node-content > .tree-checkbox');
                                if (subCb && state.uploadItemCustomStates[rootPath][subItem.path] === undefined) {
                                    subCb.checked = checkbox.checked;
                                    recordModalItemState(subItem.path, checkbox.checked);
                                }
                                childrenContainer.appendChild(subNode);
                            });
                            const modalTreeContainer = document.getElementById('modal-tree-container');
                            if (modalTreeContainer) updateIndeterminateStates(modalTreeContainer);
                            updateModalSelectedSummary();
                        } else {
                            togglerText(node, '•');
                        }
                    } catch (err) {
                        togglerText(node, '▶');
                        logAction('ERROR', tf('log_ui_tabupload_03', 'Alt dizin okunamadı ({p0}): {p1}', { p0: item.path, p1: err }));
                    }
                }
            }
        });
    }

    return node;
}

export function recordModalItemState(path, isChecked) {
    if (!state.modalCurrentRootPath) return;
    if (!state.uploadItemCustomStates[state.modalCurrentRootPath]) {
        state.uploadItemCustomStates[state.modalCurrentRootPath] = {};
    }
    state.uploadItemCustomStates[state.modalCurrentRootPath][path] = isChecked;
}

export function updateIndeterminateStates(container) {
    if (!container) return;
    const folderNodes = Array.from(container.querySelectorAll('.tree-node[data-is-dir="true"]')).reverse();

    folderNodes.forEach(node => {
        const ownCb = node.querySelector(':scope > .tree-node-content > .tree-checkbox');
        const children = node.querySelectorAll(':scope > .tree-children > .tree-node > .tree-node-content > .tree-checkbox');
        if (!ownCb || children.length === 0) return;

        let allChecked = true;
        let noneChecked = true;
        let hasIndeterminate = false;

        children.forEach(cb => {
            if (cb.indeterminate) {
                hasIndeterminate = true;
                allChecked = false;
                noneChecked = false;
            } else if (cb.checked) {
                noneChecked = false;
            } else {
                allChecked = false;
            }
        });

        if (hasIndeterminate || (!allChecked && !noneChecked)) {
            ownCb.indeterminate = true;
            ownCb.checked = false;
        } else if (allChecked) {
            ownCb.indeterminate = false;
            ownCb.checked = true;
        } else if (noneChecked) {
            ownCb.indeterminate = false;
            ownCb.checked = false;
        }
    });
}

export function updateModalSelectedSummary() {
    const modalSelectedSummary = document.getElementById('modal-selected-summary');
    const modalTreeContainer = document.getElementById('modal-tree-container');
    if (!modalSelectedSummary || !modalTreeContainer) return;

    let totalCheckedFiles = 0;
    let totalCheckedFolders = 0;

    const allCheckedBoxes = modalTreeContainer.querySelectorAll('.tree-checkbox:checked');
    allCheckedBoxes.forEach(cb => {
        const node = cb.closest('.tree-node');
        if (node) {
            if (node.dataset.isDir === 'true') {
                totalCheckedFolders++;
            } else {
                totalCheckedFiles++;
            }
        }
    });

    modalSelectedSummary.textContent = tf('modal_sel_summary', '{files} Dosya, {folders} Klasör Seçildi', { files: totalCheckedFiles, folders: totalCheckedFolders });
}

export function calculateAndApplyModalSelections() {
    if (!state.modalCurrentRootPath) return;
    const modalTreeContainer = document.getElementById('modal-tree-container');
    if (!modalTreeContainer) return;

    let selectedFiles = 0;
    let selectedFolders = 0;

    const allBoxes = modalTreeContainer.querySelectorAll('.tree-checkbox');
    allBoxes.forEach(cb => {
        if (cb.checked) {
            const node = cb.closest('.tree-node');
            if (node) {
                if (node.dataset.isDir === 'true') selectedFolders++;
                else selectedFiles++;
            }
        }
    });

    state.uploadPathSelections[state.modalCurrentRootPath] = {
        selectedFiles,
        selectedFolders
    };

    renderUploadPathsList();
    logAction('INFO', tf('log_ui_tabupload_04', 'Klasör içerik seçimi güncellendi ({p0}): {p1} dosya, {p2} alt klasör seçildi.', { p0: state.modalCurrentRootPath, p1: selectedFiles, p2: selectedFolders }));
    autoSaveConfig();
}

export function selectAllModalItems() {
    const modalTreeContainer = document.getElementById('modal-tree-container');
    if (!modalTreeContainer) return;
    const allBoxes = modalTreeContainer.querySelectorAll('.tree-checkbox');
    allBoxes.forEach(cb => {
        cb.checked = true;
        cb.indeterminate = false;
        recordModalItemState(cb.dataset.path, true);
    });
    updateIndeterminateStates(modalTreeContainer);
    updateModalSelectedSummary();
}

export function deselectAllModalItems() {
    const modalTreeContainer = document.getElementById('modal-tree-container');
    if (!modalTreeContainer) return;
    const allBoxes = modalTreeContainer.querySelectorAll('.tree-checkbox');
    allBoxes.forEach(cb => {
        cb.checked = false;
        cb.indeterminate = false;
        recordModalItemState(cb.dataset.path, false);
    });
    updateIndeterminateStates(modalTreeContainer);
    updateModalSelectedSummary();
}

export function toggleSelectModalItems() {
    const modalTreeContainer = document.getElementById('modal-tree-container');
    if (!modalTreeContainer) return;
    const allBoxes = modalTreeContainer.querySelectorAll('.tree-checkbox');
    allBoxes.forEach(cb => {
        cb.checked = !cb.checked;
        cb.indeterminate = false;
        recordModalItemState(cb.dataset.path, cb.checked);
    });
    updateIndeterminateStates(modalTreeContainer);
    updateModalSelectedSummary();
}

export function getTargetTreeNodeFullPath(nodeElement) {
    const pathParts = [];
    let current = nodeElement;

    while (current && current.classList.contains('tree-node')) {
        const name = current.dataset.name;
        if (name) {
            pathParts.unshift(name);
        }
        const parentTreeChildren = current.parentElement;
        if (parentTreeChildren && parentTreeChildren.classList.contains('tree-children')) {
            current = parentTreeChildren.parentElement;
        } else {
            current = null;
        }
    }

    if (pathParts.length > 0 && pathParts[0] === 'root') {
        pathParts[0] = t('drive_root_name', 'Google Drive Kök (root)');
    }

    return pathParts.join(' / ');
}

export function createTargetTreeNode(id, name, isExpanded = false, sharedBy = '', isVirtual = false) {
    const node = document.createElement('div');
    node.className = 'tree-node target-tree-node';
    node.dataset.id = id;
    node.dataset.name = name;
    const isVirtualNode = id === '__shared_with_me__' || Boolean(isVirtual);
    if (isVirtualNode) {
        node.dataset.virtual = 'true';
        node.classList.add('shared-with-me-node');
    }

    const content = document.createElement('div');
    content.className = 'tree-node-content target-tree-node-content';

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
    const childrenContainer = document.createElement('div');
    childrenContainer.className = 'tree-children';
    childrenContainer.style.display = isExpanded ? 'block' : 'none';

    content.addEventListener('click', async (e) => {
        e.stopPropagation();
        if (id === '__shared_with_me__') {
            childrenContainer.style.display = 'block';
            toggler.textContent = '▼';
            if (!node.dataset.loaded) {
                await expandTargetFolderNode(node, id);
            }
            showAppAlert(
                t('shared_with_me_upload_root_warning', "Doğrudan 'Benimle Paylaşılanlar' köküne yükleme yapılamaz. Lütfen içindeki paylaşılan bir alt klasörü seçin."),
                t('dialog_warning', 'Uyarı')
            );
            return;
        }
        state.lastActiveDriveFolderID = id;
        state.lastActiveDriveFolderName = name;
        const uploadTargetDriveIDInput = document.getElementById('upload-target-drive-id');
        const uploadTargetDriveInput = document.getElementById('upload-target-drive-input');
        const targetDriveFolderStatus = document.getElementById('target-drive-folder-status');
        const targetDriveTreePanel = document.getElementById('target-drive-tree-panel');

        if (uploadTargetDriveIDInput) uploadTargetDriveIDInput.value = id;
        const fullDrivePath = getTargetTreeNodeFullPath(node);
        state.uploadTargetDriveName = fullDrivePath;
        if (uploadTargetDriveInput) {
            uploadTargetDriveInput.value = state.uploadTargetDriveName;
            uploadTargetDriveInput.title = state.uploadTargetDriveName;
        }
        if (targetDriveFolderStatus) {
            targetDriveFolderStatus.innerHTML = `${escapeHtml(t('ul_selected_target', 'Seçilen Hedef Klasör:'))} <strong>📂 ${escapeHtml(state.uploadTargetDriveName)}</strong>`;
            targetDriveFolderStatus.title = state.uploadTargetDriveName;
        }
        if (targetDriveTreePanel) targetDriveTreePanel.style.display = 'none';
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
            const childNode = createTargetTreeNode(item.id, item.name, false, item.shared_by || '', !!item.is_virtual);
            childrenContainer.appendChild(childNode);
        });
    } catch (err) {
        togglerText(nodeElement, '▶');
        logAction('ERROR', tf('log_ui_tabupload_05', 'Hedef alt klasörler alınamadı ({p0}): {p1}', { p0: parentID, p1: err }));
    }
}

export async function loadTargetDriveFolderTree(rootID) {
    const targetTreeContainer = document.getElementById('target-tree-container');
    if (!targetTreeContainer) return;

    targetTreeContainer.innerHTML = `<div class="tree-loading">${t('status_loading_folders')}</div>`;
    try {
        const rootDetails = await GetFolderDetails(rootID);
        const rootNode = createTargetTreeNode(rootDetails.id, rootDetails.name, true, rootDetails.shared_by || '', !!rootDetails.is_virtual);
        targetTreeContainer.innerHTML = '';
        targetTreeContainer.appendChild(rootNode);

        await expandTargetFolderNode(rootNode, rootDetails.id);

        const targetTreeSearch = document.getElementById('target-tree-search');
        const targetTreeMatchBadge = document.getElementById('target-tree-match-badge');
        if (targetTreeSearch && targetTreeSearch.value.trim() !== '') {
            filterTreeNodes(targetTreeContainer, targetTreeSearch.value, targetTreeMatchBadge);
        }
    } catch (err) {
        targetTreeContainer.innerHTML = `<div class="tree-loading" style="color:var(--danger)">${escapeHtml(t('tree_load_failed', 'Klasörler yüklenemedi'))}: ${escapeHtml(err)}</div>`;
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
    const ctxToggleSelect = document.getElementById('ctx-toggle-select');
    const syncStatus = document.getElementById('sync-status');
    const uploadConflictModeSelect = document.getElementById('upload-conflict-mode-select');

    // Quick Search & Filter in Upload paths list (Recursive search inside local folders)
    const uploadPathsSearch = document.getElementById('upload-paths-search');
    const btnClearUploadSearch = document.getElementById('btn-clear-upload-search');
    const uploadPathsMatchBadge = document.getElementById('upload-paths-match-badge');
    const uploadPathsList = document.getElementById('upload-paths-list');

    let uploadSearchSeq = 0;
    if (uploadPathsSearch) {
        uploadPathsSearch.addEventListener('input', debounce(async (e) => {
            const currentSeq = ++uploadSearchSeq;
            const val = e.target.value.trim();
            if (btnClearUploadSearch) {
                btnClearUploadSearch.style.display = val !== '' ? 'inline-flex' : 'none';
            }

            if (!val) {
                renderUploadPathsList();
                if (uploadPathsMatchBadge) {
                    uploadPathsMatchBadge.style.display = 'none';
                    uploadPathsMatchBadge.textContent = '';
                }
                return;
            }

            if (state.uploadLocalPaths.length === 0) {
                if (uploadPathsMatchBadge) {
                    uploadPathsMatchBadge.style.display = 'inline-flex';
                    uploadPathsMatchBadge.textContent = t('list_empty', 'Liste boş');
                    uploadPathsMatchBadge.className = 'search-match-badge badge-empty';
                }
                return;
            }

            if (uploadPathsMatchBadge) {
                uploadPathsMatchBadge.style.display = 'inline-flex';
                uploadPathsMatchBadge.textContent = t('searching', 'Aranıyor...');
                uploadPathsMatchBadge.className = 'search-match-badge badge-found';
            }

            try {
                const subResults = await SearchLocalPaths(state.uploadLocalPaths, val, 200);
                if (currentSeq !== uploadSearchSeq) return;

                const qLower = val.toLowerCase();
                let totalMatchingItems = 0;
                let visibleCards = 0;

                const listItems = uploadPathsList.querySelectorAll('li:not(.empty-list-msg)');
                listItems.forEach(li => {
                    const removeBtn = li.querySelector('.btn-remove-path');
                    const idx = removeBtn ? parseInt(removeBtn.dataset.index) : -1;
                    if (idx < 0 || idx >= state.uploadLocalPaths.length) return;

                    const rootPath = state.uploadLocalPaths[idx];
                    const rootLower = rootPath.toLowerCase();
                    const rootMatches = rootLower.includes(qLower);

                    // Find sub-items belonging to this rootPath
                    const matchesForThisRoot = (subResults || []).filter(item => {
                        const itemPath = item.path.replace(/\\/g, '/');
                        const rPath = rootPath.replace(/\\/g, '/');
                        return itemPath.toLowerCase().startsWith(rPath.toLowerCase() + '/');
                    });

                    // Remove existing preview container if any
                    const existingPreview = li.querySelector('.path-search-matches');
                    if (existingPreview) existingPreview.remove();

                    if (rootMatches || matchesForThisRoot.length > 0) {
                        li.style.display = '';
                        visibleCards++;
                        totalMatchingItems += matchesForThisRoot.length;

                        // Add matching sub-items preview
                        if (matchesForThisRoot.length > 0) {
                            const previewDiv = document.createElement('div');
                            previewDiv.className = 'path-search-matches';

                            const showCount = Math.min(5, matchesForThisRoot.length);
                            for (let i = 0; i < showCount; i++) {
                                const m = matchesForThisRoot[i];
                                const relPath = m.path.substring(rootPath.length).replace(/^[\\\/]+/, '');
                                const itemDiv = document.createElement('div');
                                itemDiv.className = 'path-search-match-item';
                                const icon = m.is_dir ? '📁' : '📄';
                                const sizeStr = m.size > 0 ? ` (${formatFileSize(m.size)})` : '';
                                itemDiv.innerHTML = `${icon} <span class="match-rel-path">${escapeHtml(relPath)}</span>${sizeStr}`;
                                previewDiv.appendChild(itemDiv);
                            }

                            if (matchesForThisRoot.length > showCount) {
                                const moreDiv = document.createElement('div');
                                moreDiv.className = 'path-search-match-more';
                                moreDiv.textContent = tf('ul_more_matches', '... ve {count} eşleşen dosya/alt klasör daha', { count: matchesForThisRoot.length - showCount });
                                previewDiv.appendChild(moreDiv);
                            }

                            li.appendChild(previewDiv);
                        }

                        const badge = li.querySelector('.selection-badge');
                        if (badge) {
                            badge.textContent = tf('ul_sub_matches', '🎯 {count} alt öğe eşleşti', { count: matchesForThisRoot.length });
                        }
                    } else {
                        li.style.display = 'none';
                    }
                });

                if (uploadPathsMatchBadge) {
                    if (visibleCards > 0) {
                        uploadPathsMatchBadge.textContent = tf('ul_match_summary', '{items} dosya/alt klasör ({cards} klasörde)', { items: totalMatchingItems, cards: visibleCards });
                        uploadPathsMatchBadge.className = 'search-match-badge badge-found';
                    } else {
                        uploadPathsMatchBadge.textContent = t('filter_no_results_short', 'Sonuç yok');
                        uploadPathsMatchBadge.className = 'search-match-badge badge-empty';
                    }
                }
            } catch (err) {
                if (currentSeq !== uploadSearchSeq) return;
                console.error("SearchLocalPaths error:", err);
            }
        }, 200));

        uploadPathsSearch.addEventListener('keydown', (e) => {
            if (e.key === 'Escape') {
                uploadSearchSeq++;
                uploadPathsSearch.value = '';
                if (btnClearUploadSearch) btnClearUploadSearch.style.display = 'none';
                if (uploadPathsMatchBadge) uploadPathsMatchBadge.style.display = 'none';
                renderUploadPathsList();
            }
        });
    }

    if (btnClearUploadSearch) {
        btnClearUploadSearch.addEventListener('click', () => {
            uploadSearchSeq++;
            if (uploadPathsSearch) {
                uploadPathsSearch.value = '';
                uploadPathsSearch.focus();
            }
            btnClearUploadSearch.style.display = 'none';
            if (uploadPathsMatchBadge) uploadPathsMatchBadge.style.display = 'none';
            renderUploadPathsList();
        });
    }

    // Quick Search & Filter in Target Drive Tree (Deep Drive search)
    const targetTreeSearch = document.getElementById('target-tree-search');
    const btnClearTargetSearch = document.getElementById('btn-clear-target-search');
    const targetTreeMatchBadge = document.getElementById('target-tree-match-badge');
    const targetTreeContainer = document.getElementById('target-tree-container');

    let targetSearchSeq = 0;
    if (targetTreeSearch) {
        targetTreeSearch.addEventListener('input', debounce(async (e) => {
            const currentSeq = ++targetSearchSeq;
            const val = e.target.value.trim();
            if (btnClearTargetSearch) {
                btnClearTargetSearch.style.display = val !== '' ? 'inline-flex' : 'none';
            }

            if (!val) {
                if (targetTreeMatchBadge) {
                    targetTreeMatchBadge.style.display = 'none';
                    targetTreeMatchBadge.textContent = '';
                }
                loadTargetDriveFolderTree(state.configuredRootID || 'root');
                return;
            }

            if (targetTreeMatchBadge) {
                targetTreeMatchBadge.style.display = 'inline-flex';
                targetTreeMatchBadge.textContent = t('searching', 'Aranıyor...');
                targetTreeMatchBadge.className = 'search-match-badge badge-found';
            }

            try {
                const results = await SearchDrive(val, true);
                if (currentSeq !== targetSearchSeq) return;

                targetTreeContainer.innerHTML = '';
                if (!results || results.length === 0) {
                    targetTreeContainer.innerHTML = `<div class="tree-loading" style="color:var(--text-muted)">${escapeHtml(t('ul_target_no_match', 'Aramanıza uygun hedef klasör bulunamadı.'))}</div>`;
                    if (targetTreeMatchBadge) {
                        targetTreeMatchBadge.textContent = t('filter_no_results_short', 'Sonuç yok');
                        targetTreeMatchBadge.className = 'search-match-badge badge-empty';
                    }
                    return;
                }

                if (targetTreeMatchBadge) {
                    targetTreeMatchBadge.textContent = tf('folders_found', '{count} klasör bulundu', { count: results.length });
                    targetTreeMatchBadge.className = 'search-match-badge badge-found';
                }

                results.forEach(item => {
                    const node = createTargetTreeNode(item.id, item.name, false, item.shared_by || '', !!item.is_virtual);
                    targetTreeContainer.appendChild(node);
                });
            } catch (err) {
                if (currentSeq !== targetSearchSeq) return;
                console.error("Target SearchDrive error:", err);
                if (targetTreeMatchBadge) {
                    targetTreeMatchBadge.textContent = t('title_error', 'Hata');
                    targetTreeMatchBadge.className = 'search-match-badge badge-empty';
                }
            }
        }, 300));

        targetTreeSearch.addEventListener('keydown', (e) => {
            if (e.key === 'Escape') {
                targetSearchSeq++;
                targetTreeSearch.value = '';
                if (btnClearTargetSearch) btnClearTargetSearch.style.display = 'none';
                if (targetTreeMatchBadge) targetTreeMatchBadge.style.display = 'none';
                loadTargetDriveFolderTree(state.configuredRootID || 'root');
            }
        });
    }

    if (btnClearTargetSearch) {
        btnClearTargetSearch.addEventListener('click', () => {
            targetSearchSeq++;
            if (targetTreeSearch) {
                targetTreeSearch.value = '';
                targetTreeSearch.focus();
            }
            btnClearTargetSearch.style.display = 'none';
            if (targetTreeMatchBadge) targetTreeMatchBadge.style.display = 'none';
            loadTargetDriveFolderTree(state.configuredRootID || 'root');
        });
    }

    // Quick Search & Filter in Folder Inspector Modal (Deep search across all subfolders)
    const modalTreeSearch = document.getElementById('modal-tree-search');
    const btnClearModalSearch = document.getElementById('btn-clear-modal-search');
    const modalTreeMatchBadge = document.getElementById('modal-tree-match-badge');

    let modalSearchSeq = 0;
    if (modalTreeSearch) {
        modalTreeSearch.addEventListener('input', debounce(async (e) => {
            const currentSeq = ++modalSearchSeq;
            const val = e.target.value.trim();
            if (btnClearModalSearch) {
                btnClearModalSearch.style.display = val !== '' ? 'inline-flex' : 'none';
            }

            if (!val) {
                if (modalTreeMatchBadge) {
                    modalTreeMatchBadge.style.display = 'none';
                    modalTreeMatchBadge.textContent = '';
                }
                if (state.modalCurrentRootPath) {
                    openFolderInspectorModal(state.modalCurrentRootPath);
                }
                return;
            }

            if (!state.modalCurrentRootPath) return;

            if (modalTreeMatchBadge) {
                modalTreeMatchBadge.style.display = 'inline-flex';
                modalTreeMatchBadge.textContent = t('scanning', 'Taranıyor...');
                modalTreeMatchBadge.className = 'search-match-badge badge-found';
            }

            try {
                const results = await SearchLocalPaths([state.modalCurrentRootPath], val, 300);
                if (currentSeq !== modalSearchSeq) return;

                modalTreeContainer.innerHTML = '';
                if (!results || results.length === 0) {
                    modalTreeContainer.innerHTML = `<div class="tree-loading" style="color:var(--text-muted)">${escapeHtml(t('modal_no_match', 'Bu klasörde aranan dosya veya alt klasör bulunamadı.'))}</div>`;
                    if (modalTreeMatchBadge) {
                        modalTreeMatchBadge.textContent = t('filter_no_results_short', 'Sonuç yok');
                        modalTreeMatchBadge.className = 'search-match-badge badge-empty';
                    }
                    return;
                }

                if (modalTreeMatchBadge) {
                    modalTreeMatchBadge.textContent = `${results.length} bulundu`;
                    modalTreeMatchBadge.className = 'search-match-badge badge-found';
                }

                const rootPath = state.modalCurrentRootPath;
                results.forEach(item => {
                    const node = createLocalInspectorNode(item, rootPath);
                    const labelElem = node.querySelector('.tree-label');
                    if (labelElem) {
                        const relPath = item.path.substring(rootPath.length).replace(/^[\\\/]+/, '');
                        const icon = item.is_dir ? '📁' : getFileIconAndExt(item.name).icon;
                        const sizeStr = item.size > 0 ? ` (${formatFileSize(item.size)})` : '';
                        labelElem.textContent = `${icon} ${relPath}${sizeStr}`;
                        labelElem.title = item.path;
                    }
                    modalTreeContainer.appendChild(node);
                });

                updateIndeterminateStates(modalTreeContainer);
                updateModalSelectedSummary();
            } catch (err) {
                if (currentSeq !== modalSearchSeq) return;
                console.error("Modal SearchLocalPaths error:", err);
            }
        }, 250));

        modalTreeSearch.addEventListener('keydown', (e) => {
            if (e.key === 'Escape') {
                modalSearchSeq++;
                modalTreeSearch.value = '';
                if (btnClearModalSearch) btnClearModalSearch.style.display = 'none';
                if (modalTreeMatchBadge) modalTreeMatchBadge.style.display = 'none';
                if (state.modalCurrentRootPath) {
                    openFolderInspectorModal(state.modalCurrentRootPath);
                }
            }
        });
    }

    if (btnClearModalSearch) {
        btnClearModalSearch.addEventListener('click', () => {
            modalSearchSeq++;
            if (modalTreeSearch) {
                modalTreeSearch.value = '';
                modalTreeSearch.focus();
            }
            btnClearModalSearch.style.display = 'none';
            if (modalTreeMatchBadge) modalTreeMatchBadge.style.display = 'none';
            if (state.modalCurrentRootPath) {
                openFolderInspectorModal(state.modalCurrentRootPath);
            }
        });
    }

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
            if (e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files.length > 0) {
                const paths = [];
                for (let i = 0; i < e.dataTransfer.files.length; i++) {
                    const f = e.dataTransfer.files[i];
                    if (f.path) paths.push(f.path);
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

    // Listen to wails internal drop events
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

    if (btnBrowseTargetDriveFolder) {
        btnBrowseTargetDriveFolder.addEventListener('click', () => {
            const panel = document.getElementById('target-drive-tree-panel');
            if (panel) {
                if (panel.style.display === 'none' || !panel.style.display) {
                    panel.style.display = 'flex';
                    loadTargetDriveFolderTree(state.configuredRootID || 'root');
                } else {
                    panel.style.display = 'none';
                }
            }
        });
    }

    if (btnCloseTargetTree) {
        btnCloseTargetTree.addEventListener('click', () => {
            const panel = document.getElementById('target-drive-tree-panel');
            if (panel) panel.style.display = 'none';
        });
    }

    if (btnStartUpload) {
        btnStartUpload.addEventListener('click', async () => {
            const uploadTargetDriveIDInput = document.getElementById('upload-target-drive-id');
            const targetDriveID = (uploadTargetDriveIDInput && uploadTargetDriveIDInput.value.trim()) || 'root';

            if (state.uploadLocalPaths.length === 0) {
                await showAppAlert(t('msg_no_local_folders'));
                return;
            }

            // WP4: quota pre-flight (total unknown before the scan: warns only
            // for an (almost) full Drive or an exhausted daily soft limit; the
            // run itself stops before the Drive is full). Never blocks on error.
            try {
                // The target folder by ID: a Shared Drive folder is not
                // judged by the My Drive quota.
                const quota = await NCPreflightDriveQuota('local', 'gdrive', 'id:' + targetDriveID, 'copy', 0, false);
                const warnText = quotaPreflightWarning(quota);
                if (warnText && !(await showAppConfirm(warnText, t('nc_quota_preflight_title', 'Drive kotası uyarısı')))) {
                    return;
                }
            } catch (err) {
                console.warn('[Upload] quota pre-flight failed (ignored):', err);
            }

            autoSaveConfig();
            resetUploadProgressBar();
            updateUploadProgressBar(0, 0, t('ul_scanning_local', 'Yerel dosyalar ve alt klasör yapısı taranıyor...'));
            const syncStatus = document.getElementById('sync-status');
            if (syncStatus) syncStatus.textContent = t('status_ul_analyzing', 'Durum: Yerel dosyalar taranıyor ve analiz ediliyor...');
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

    if (btnCloseModal) {
        btnCloseModal.addEventListener('click', () => {
            const modal = document.getElementById('folder-inspector-modal');
            const menu = document.getElementById('modal-context-menu');
            if (modal) modal.style.display = 'none';
            if (menu) menu.style.display = 'none';
        });
    }

    if (btnApplyModalSelection) {
        btnApplyModalSelection.addEventListener('click', () => {
            const modal = document.getElementById('folder-inspector-modal');
            const menu = document.getElementById('modal-context-menu');
            if (modal) modal.style.display = 'none';
            if (menu) menu.style.display = 'none';
            calculateAndApplyModalSelections();
        });
    }

    if (btnPauseUpload) {
        btnPauseUpload.addEventListener('click', () => {
            state.isUploadPausedLocally = !state.isUploadPausedLocally;
            updateUploadButtonStates(true, state.isUploadPausedLocally);
            if (state.isUploadPausedLocally) {
                logAction('INFO', t('log_ui_tabupload_06', 'Lokal Yükleme işlemi duraklatıldı.'));
                PauseUpload().catch(err => logAction('ERROR', tf('log_ui_tabupload_07', 'Yükleme duraklatılamadı: {p0}', { p0: err })));
            } else {
                logAction('INFO', t('log_ui_tabupload_08', 'Lokal Yükleme işlemi devam ettiriliyor.'));
                ResumeUpload().catch(err => logAction('ERROR', tf('log_ui_tabupload_09', 'Yükleme devam ettirilemedi: {p0}', { p0: err })));
            }
        });
    }

    if (btnStopUpload) {
        btnStopUpload.addEventListener('click', async () => {
            const ok = await showAppConfirm(t('msg_confirm_stop'));
            if (ok) {
                btnStopUpload.disabled = true;
                const pauseBtn = document.getElementById('btn-pause-upload');
                if (pauseBtn) pauseBtn.disabled = true;
                logAction('WARNING', t('log_ui_tabupload_10', 'Lokal Yükleme işlemi durduruluyor...'));
                StopUpload().then(() => {
                    updateUploadButtonStates(false, false);
                }).catch(err => {
                    logAction('ERROR', tf('log_ui_tabupload_11', 'Yükleme durdurulamadı: {p0}', { p0: err }));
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

    if (ctxSelectAll) {
        ctxSelectAll.addEventListener('click', () => {
            selectAllModalItems();
            const menu = document.getElementById('modal-context-menu');
            if (menu) menu.style.display = 'none';
        });
    }

    if (ctxDeselectAll) {
        ctxDeselectAll.addEventListener('click', () => {
            deselectAllModalItems();
            const menu = document.getElementById('modal-context-menu');
            if (menu) menu.style.display = 'none';
        });
    }

    if (ctxToggleSelect) {
        ctxToggleSelect.addEventListener('click', () => {
            toggleSelectModalItems();
            const menu = document.getElementById('modal-context-menu');
            if (menu) menu.style.display = 'none';
        });
    }

    document.addEventListener('keydown', (e) => {
        const modal = document.getElementById('folder-inspector-modal');
        if (modal && modal.style.display === 'flex') {
            if (e.ctrlKey && (e.key === 'a' || e.key === 'A')) {
                e.preventDefault();
                selectAllModalItems();
            } else if (e.shiftKey && (e.key === 'a' || e.key === 'A')) {
                e.preventDefault();
                deselectAllModalItems();
            }
        }
    });

    if (uploadConflictModeSelect) {
        uploadConflictModeSelect.addEventListener('change', autoSaveConfig);
    }
}
