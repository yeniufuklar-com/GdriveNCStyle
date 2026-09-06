// frontend/src/modules/tabDownload.js
// Phase 1 & 2: Download / Sync Tab module

import {
    GetDriveItems,
    GetFolderDetails,
    SearchDrive,
    StartSync,
    PauseDownload,
    ResumeDownload,
    StopDownload,
    SelectFolderDialog
} from '../../wailsjs/go/main/App.js';


import { state, formatDisplayName, formatFileSize, formatBytesProgress, getFileIconAndExt, sortDriveItems, escapeHtml } from './state.js';
import { t } from './i18n.js';
import { showAppAlert, showAppConfirm } from './dialogs.js';
import { logAction } from './logger.js';
import { autoSaveConfig } from './settings.js';
import { filterTreeNodes, debounce } from './filterUtils.js';


function togglerText(nodeElement, text) {
    const toggler = nodeElement.querySelector('.tree-toggler');
    if (toggler) toggler.textContent = text;
}

export function resetDownloadProgressBar() {
    const syncProgressCard = document.getElementById('sync-progress-card');
    const downloadProgressSection = document.getElementById('download-progress-section');
    const downloadProgressBarFill = document.getElementById('download-progress-bar-fill');
    const downloadProgressPercent = document.getElementById('download-progress-percent');
    const downloadProgressCurrentFile = document.getElementById('download-progress-current-file');

    if (syncProgressCard) syncProgressCard.style.display = 'block';
    if (downloadProgressSection) downloadProgressSection.style.display = 'block';
    if (downloadProgressBarFill) downloadProgressBarFill.style.width = '0%';
    if (downloadProgressPercent) downloadProgressPercent.textContent = '0% (0 / 0 Dosya)';
    if (downloadProgressCurrentFile) downloadProgressCurrentFile.textContent = '-';
}

export function updateDownloadProgressBar(processed, total, currentFile, processedBytes, totalBytes) {
    const syncProgressCard = document.getElementById('sync-progress-card');
    const downloadProgressSection = document.getElementById('download-progress-section');
    const downloadProgressBarFill = document.getElementById('download-progress-bar-fill');
    const downloadProgressPercent = document.getElementById('download-progress-percent');
    const downloadProgressCurrentFile = document.getElementById('download-progress-current-file');

    if (syncProgressCard) syncProgressCard.style.display = 'block';
    if (downloadProgressSection) downloadProgressSection.style.display = 'block';
    const percent = total > 0 ? Math.min(100, Math.round((processed / total) * 100)) : 0;
    if (downloadProgressBarFill) downloadProgressBarFill.style.width = `${percent}%`;
    const bytesFormatted = formatBytesProgress(processedBytes, totalBytes);
    if (downloadProgressPercent) downloadProgressPercent.textContent = `${percent}% (${processed} / ${total} Dosya)${bytesFormatted}`;
    if (currentFile && downloadProgressCurrentFile) downloadProgressCurrentFile.textContent = currentFile;
}

export function updateDownloadButtonStates(isRunning, isPaused) {
    state.isDownloadRunning = isRunning;
    state.isDownloadPausedLocally = isPaused;

    const btnStartSync = document.getElementById('btn-start-sync');
    const btnRefreshTree = document.getElementById('btn-refresh-tree');
    const btnChangeRoot = document.getElementById('btn-change-root');
    const btnSelectAll = document.getElementById('btn-select-all');
    const btnDeselectAll = document.getElementById('btn-deselect-all');
    const btnPauseDownload = document.getElementById('btn-pause-download');
    const btnStopDownload = document.getElementById('btn-stop-download');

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

export async function loadFolderTree(rootID) {
    const treeContainer = document.getElementById('tree-container');
    const treeStatus = document.getElementById('tree-status');
    if (!treeContainer) return;

    if (treeStatus) treeStatus.textContent = t('status_loading_folders');
    treeContainer.innerHTML = `<div class="tree-loading">${t('status_loading_folders')}</div>`;

    try {
        const targetID = rootID || state.configuredRootID || 'root';
        const rootDetails = await GetFolderDetails(targetID);
        const rootNode = createTreeNode(rootDetails.id, rootDetails.name, true);
        rootNode.classList.add('tree-root-node');
        treeContainer.innerHTML = '';
        treeContainer.appendChild(rootNode);

        await expandFolderNode(rootNode, rootDetails.id);
        if (treeStatus) treeStatus.textContent = t('status_folder_list_loaded');

        const downloadTreeSearch = document.getElementById('download-tree-search');
        const downloadTreeMatchBadge = document.getElementById('download-tree-match-badge');
        if (downloadTreeSearch && downloadTreeSearch.value.trim() !== '') {
            filterTreeNodes(treeContainer, downloadTreeSearch.value, downloadTreeMatchBadge);
        }
    } catch (err) {
        if (treeStatus) treeStatus.textContent = t('status_folder_list_failed');
        logAction('ERROR', `Klasör ağacı hatası: ${err}`);
        treeContainer.innerHTML = `<div class="tree-loading" style="color:var(--danger)">Hata: ${escapeHtml(err)}</div>`;
    }
}

export function getNodeCheckbox(node) {
    return node ? node.querySelector(':scope > .tree-node-content > .tree-checkbox') : null;
}

export function isNodeOrAncestorChecked(node) {
    let curr = node;
    while (curr && curr.classList && curr.classList.contains('tree-node')) {
        const cb = getNodeCheckbox(curr);
        if (cb && cb.checked) {
            return true;
        }
        curr = curr.parentElement ? curr.parentElement.closest('.tree-node') : null;
    }
    return false;
}

export function createTreeNode(id, name, isExpanded = false, isFolder = true, size = 0, mimeType = '') {
    const node = document.createElement('div');
    node.className = 'tree-node';
    node.dataset.id = id;
    node.dataset.name = name;
    node.dataset.isFolder = isFolder ? 'true' : 'false';
    node.dataset.size = size || 0;
    node.dataset.mimeType = mimeType || '';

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
    if (state.downloadSelectedTargets && state.downloadSelectedTargets[id]) {
        checkbox.checked = true;
    }

    checkbox.addEventListener('change', (e) => {
        const isChecked = e.target.checked;
        const isRoot = node.classList.contains('tree-root-node') || id === 'root' || id === state.configuredRootID;

        if (isRoot) {
            // Root node acts as master toggle for direct children; root itself is never added to download targets
            const directChildren = node.querySelectorAll(':scope > .tree-children > .tree-node');
            const allCheckboxes = node.querySelectorAll('.tree-checkbox');
            allCheckboxes.forEach(cb => { cb.checked = isChecked; });

            state.downloadSelectedTargets = {};
            if (isChecked) {
                directChildren.forEach(child => {
                    const cID = child.dataset.id;
                    if (cID) {
                        state.downloadSelectedTargets[cID] = {
                            id: cID,
                            name: child.dataset.name || '',
                            is_folder: child.dataset.isFolder === 'true',
                            size: Number(child.dataset.size || 0),
                            mime_type: child.dataset.mimeType || ''
                        };
                    }
                });
            }
            renderDownloadTargetsList();
            autoSaveConfig();
            return;
        }

        if (isChecked) {
            // 1. Check if an ancestor folder is already selected in downloadSelectedTargets
            let ancestorNode = node.parentElement ? node.parentElement.closest('.tree-node') : null;
            let ancestorSelected = false;
            while (ancestorNode && !ancestorNode.classList.contains('tree-root-node')) {
                const ancID = ancestorNode.dataset.id;
                if (ancID && state.downloadSelectedTargets[ancID]) {
                    ancestorSelected = true;
                    break;
                }
                ancestorNode = ancestorNode.parentElement ? ancestorNode.parentElement.closest('.tree-node') : null;
            }

            if (!ancestorSelected) {
                state.downloadSelectedTargets[id] = {
                    id: id,
                    name: name,
                    is_folder: isFolder,
                    size: size,
                    mime_type: mimeType
                };
            }

            // 2. If this is a folder, check all child checkboxes visually in DOM,
            // and remove any descendants from downloadSelectedTargets (parent encompasses them)
            if (isFolder) {
                const childNodes = node.querySelectorAll('.tree-node');
                childNodes.forEach(cn => {
                    const cID = cn.dataset.id;
                    if (cID && state.downloadSelectedTargets[cID]) {
                        delete state.downloadSelectedTargets[cID];
                    }
                    const cb = getNodeCheckbox(cn);
                    if (cb) cb.checked = true;
                });
            }

            // 3. Check if all siblings under immediate non-root parent are now checked
            let parentNode = node.parentElement ? node.parentElement.closest('.tree-node') : null;
            if (parentNode && !parentNode.classList.contains('tree-root-node')) {
                const siblings = parentNode.querySelectorAll(':scope > .tree-children > .tree-node');
                let allSiblingsChecked = true;
                siblings.forEach(sib => {
                    const sibCb = getNodeCheckbox(sib);
                    if (!sibCb || !sibCb.checked) allSiblingsChecked = false;
                });

                if (allSiblingsChecked && siblings.length > 0) {
                    const parentID = parentNode.dataset.id;
                    if (parentID) {
                        siblings.forEach(sib => {
                            const sibID = sib.dataset.id;
                            if (sibID) delete state.downloadSelectedTargets[sibID];
                        });
                        const parentCb = getNodeCheckbox(parentNode);
                        if (parentCb) parentCb.checked = true;

                        state.downloadSelectedTargets[parentID] = {
                            id: parentID,
                            name: parentNode.dataset.name || '',
                            is_folder: parentNode.dataset.isFolder === 'true',
                            size: Number(parentNode.dataset.size || 0),
                            mime_type: parentNode.dataset.mimeType || ''
                        };
                    }
                }
            }
        } else {
            // Unchecked
            delete state.downloadSelectedTargets[id];

            // 1. If this is a folder, uncheck all child checkboxes and remove them from targets
            if (isFolder) {
                const childNodes = node.querySelectorAll('.tree-node');
                childNodes.forEach(cn => {
                    const cID = cn.dataset.id;
                    if (cID && state.downloadSelectedTargets[cID]) {
                        delete state.downloadSelectedTargets[cID];
                    }
                    const cb = getNodeCheckbox(cn);
                    if (cb) cb.checked = false;
                });
            }

            // 2. If an ancestor folder was selected, deselecting this child means ancestor is no longer fully selected!
            let ancestorNode = node.parentElement ? node.parentElement.closest('.tree-node') : null;
            while (ancestorNode) {
                const ancCb = getNodeCheckbox(ancestorNode);
                const ancID = ancestorNode.dataset.id;

                if (ancCb && ancCb.checked) {
                    ancCb.checked = false;
                }

                if (ancID && state.downloadSelectedTargets[ancID]) {
                    delete state.downloadSelectedTargets[ancID];

                    // Promote other checked siblings to targets so their selection isn't lost
                    const siblingNodes = ancestorNode.querySelectorAll(':scope > .tree-children > .tree-node');
                    siblingNodes.forEach(sib => {
                        const sibCb = getNodeCheckbox(sib);
                        const sibID = sib.dataset.id;
                        if (sibCb && sibCb.checked && sibID && sibID !== id) {
                            state.downloadSelectedTargets[sibID] = {
                                id: sibID,
                                name: sib.dataset.name || '',
                                is_folder: sib.dataset.isFolder === 'true',
                                size: Number(sib.dataset.size || 0),
                                mime_type: sib.dataset.mimeType || ''
                            };
                        }
                    });
                }
                ancestorNode = ancestorNode.parentElement ? ancestorNode.parentElement.closest('.tree-node') : null;
            }
        }

        renderDownloadTargetsList();
        autoSaveConfig();
    });

    const label = document.createElement('span');
    label.className = 'tree-label';
    label.title = name;
    if (isFolder) {
        label.textContent = `📁 ${name}`;
        label.style.fontWeight = '600';
    } else {
        const { icon, ext } = getFileIconAndExt(name, mimeType);
        const fullName = name + ext;
        const sizeStr = size > 0 ? ` (${formatFileSize(size)})` : '';
        label.textContent = `${icon} ${fullName}${sizeStr}`;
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

export async function expandFolderNode(nodeElement, parentID) {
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

        // Check if parent node or any ancestor is currently checked
        const shouldCheck = isNodeOrAncestorChecked(nodeElement);

        const sorted = sortDriveItems(items);
        sorted.forEach(item => {
            const childNode = createTreeNode(item.id, item.name, false, item.is_folder, item.size, item.mime_type);
            if (shouldCheck) {
                const childCb = getNodeCheckbox(childNode);
                if (childCb) childCb.checked = true;
            }
            childrenContainer.appendChild(childNode);
        });
    } catch (err) {
        togglerText(nodeElement, '▶');
        logAction('ERROR', `Drive öğeleri alınamadı (${parentID}): ${err}`);
    }
}

export function renderDownloadTargetsList() {
    const listContainer = document.getElementById('download-targets-list');
    const badge = document.getElementById('download-targets-summary-badge');
    if (!listContainer) return;

    listContainer.innerHTML = '';
    const targetKeys = Object.keys(state.downloadSelectedTargets || {});

    if (targetKeys.length === 0) {
        listContainer.innerHTML = `<li class="empty-list-msg" data-i18n="msg_no_download_targets">Henüz indirmek için bir klasör veya dosya seçilmedi. Yukarıdaki Drive ağacından veya arama kutusundan istediğiniz öğeleri işaretleyin.</li>`;
        if (badge) {
            badge.style.display = 'none';
            badge.textContent = '';
        }
        return;
    }

    let folderCount = 0;
    let fileCount = 0;

    targetKeys.forEach(id => {
        const item = state.downloadSelectedTargets[id];
        if (!item) return;

        if (item.is_folder) folderCount++;
        else fileCount++;

        const li = document.createElement('li');
        const icon = item.is_folder ? '📁' : getFileIconAndExt(item.name, item.mime_type).icon;
        const sizeStr = item.size > 0 ? ` (${formatFileSize(item.size)})` : '';
        const typeBadge = item.is_folder ? '📁 Drive Klasörü' : `📄 Tekil Dosya${sizeStr}`;

        const safeName = escapeHtml(item.name);
        const safeId = escapeHtml(item.id);
        li.innerHTML = `
            <div class="path-info">
                <span class="path-text" title="${safeName}">${icon} ${safeName}</span>
                <span class="selection-badge">${typeBadge}</span>
            </div>
            <div class="path-actions">
                <button class="btn btn-danger btn-sm btn-remove-download-target" data-id="${safeId}">Kaldır</button>
            </div>
        `;
        listContainer.appendChild(li);
    });

    const removeBtns = listContainer.querySelectorAll('.btn-remove-download-target');
    removeBtns.forEach(btn => {
        btn.addEventListener('click', (e) => {
            const targetID = e.target.dataset.id;
            if (targetID) {
                delete state.downloadSelectedTargets[targetID];

                const treeCb = document.querySelector(`#tree-container .tree-checkbox[data-id="${targetID}"]`);
                if (treeCb) {
                    treeCb.checked = false;
                    const node = treeCb.closest('.tree-node');
                    if (node) {
                        const childCbs = node.querySelectorAll('.tree-checkbox');
                        childCbs.forEach(cb => { cb.checked = false; });

                        const childNodes = node.querySelectorAll('.tree-node');
                        childNodes.forEach(cn => {
                            const cID = cn.dataset.id;
                            if (cID && state.downloadSelectedTargets[cID]) {
                                delete state.downloadSelectedTargets[cID];
                            }
                        });

                        let ancestorNode = node.parentElement ? node.parentElement.closest('.tree-node') : null;
                        while (ancestorNode) {
                            const ancCb = getNodeCheckbox(ancestorNode);
                            if (ancCb) ancCb.checked = false;
                            const ancID = ancestorNode.dataset.id;
                            if (ancID && state.downloadSelectedTargets[ancID]) {
                                delete state.downloadSelectedTargets[ancID];
                            }
                            ancestorNode = ancestorNode.parentElement ? ancestorNode.parentElement.closest('.tree-node') : null;
                        }
                    }
                }

                renderDownloadTargetsList();
                autoSaveConfig();
            }
        });
    });

    if (badge) {
        badge.style.display = 'inline-block';
        badge.textContent = `🎯 ${folderCount} Klasör, ${fileCount} Dosya Seçildi`;
    }
}

export function getSelectedFolderTargets() {
    const targets = [];
    const targetKeys = Object.keys(state.downloadSelectedTargets || {});

    targetKeys.forEach(id => {
        const item = state.downloadSelectedTargets[id];
        if (!item) return;

        let relativePath = '';
        if (id === 'root' || id === state.configuredRootID) {
            relativePath = '';
        } else {
            relativePath = item.name;
        }

        targets.push({ id: item.id, relative_path: relativePath });
    });

    return targets;
}

export function setupDownloadTab(switchTabCallback) {
    const tabBtnDownload = document.getElementById('tab-btn-download');
    const localPathInput = document.getElementById('local-path-input');
    const btnBrowseLocal = document.getElementById('btn-browse-local');
    const btnRefreshTree = document.getElementById('btn-refresh-tree');
    const btnChangeRoot = document.getElementById('btn-change-root');
    const btnSelectAll = document.getElementById('btn-select-all');
    const btnDeselectAll = document.getElementById('btn-deselect-all');
    const btnStartSync = document.getElementById('btn-start-sync');
    const btnPauseDownload = document.getElementById('btn-pause-download');
    const btnStopDownload = document.getElementById('btn-stop-download');
    const treeContainer = document.getElementById('tree-container');
    const downloadConflictModeSelect = document.getElementById('download-conflict-mode-select');
    const downloadTreeSearch = document.getElementById('download-tree-search');
    const btnClearDownloadSearch = document.getElementById('btn-clear-download-search');
    const downloadTreeMatchBadge = document.getElementById('download-tree-match-badge');
    const btnClearDownloadTargets = document.getElementById('btn-clear-download-targets');

    let searchAbortSeq = 0;
    if (downloadTreeSearch) {
        downloadTreeSearch.addEventListener('input', debounce(async (e) => {
            const currentSeq = ++searchAbortSeq;
            const val = e.target.value.trim();
            if (btnClearDownloadSearch) {
                btnClearDownloadSearch.style.display = val !== '' ? 'inline-flex' : 'none';
            }

            if (!val) {
                if (downloadTreeMatchBadge) {
                    downloadTreeMatchBadge.style.display = 'none';
                    downloadTreeMatchBadge.textContent = '';
                }
                loadFolderTree(state.configuredRootID || 'root');
                return;
            }

            if (downloadTreeMatchBadge) {
                downloadTreeMatchBadge.style.display = 'inline-flex';
                downloadTreeMatchBadge.textContent = 'Aranıyor...';
                downloadTreeMatchBadge.className = 'search-match-badge badge-found';
            }

            try {
                const results = await SearchDrive(val, false);
                if (currentSeq !== searchAbortSeq) return;

                treeContainer.innerHTML = '';
                if (!results || results.length === 0) {
                    treeContainer.innerHTML = '<div class="tree-loading" style="color:var(--text-muted)">Aramanıza uygun dosya veya alt klasör bulunamadı.</div>';
                    if (downloadTreeMatchBadge) {
                        downloadTreeMatchBadge.textContent = 'Sonuç yok';
                        downloadTreeMatchBadge.className = 'search-match-badge badge-empty';
                    }
                    return;
                }

                if (downloadTreeMatchBadge) {
                    downloadTreeMatchBadge.textContent = `${results.length} bulundu`;
                    downloadTreeMatchBadge.className = 'search-match-badge badge-found';
                }

                results.forEach(item => {
                    const node = createTreeNode(item.id, item.name, false, item.is_folder, item.size, item.mime_type);
                    treeContainer.appendChild(node);
                });
            } catch (err) {
                if (currentSeq !== searchAbortSeq) return;
                console.error("SearchDrive error:", err);
                if (downloadTreeMatchBadge) {
                    downloadTreeMatchBadge.textContent = 'Hata';
                    downloadTreeMatchBadge.className = 'search-match-badge badge-empty';
                }
            }
        }, 300));

        downloadTreeSearch.addEventListener('keydown', (e) => {
            if (e.key === 'Escape') {
                searchAbortSeq++;
                downloadTreeSearch.value = '';
                if (btnClearDownloadSearch) btnClearDownloadSearch.style.display = 'none';
                if (downloadTreeMatchBadge) downloadTreeMatchBadge.style.display = 'none';
                loadFolderTree(state.configuredRootID || 'root');
            }
        });
    }

    if (btnClearDownloadSearch) {
        btnClearDownloadSearch.addEventListener('click', () => {
            searchAbortSeq++;
            if (downloadTreeSearch) {
                downloadTreeSearch.value = '';
                downloadTreeSearch.focus();
            }
            btnClearDownloadSearch.style.display = 'none';
            if (downloadTreeMatchBadge) downloadTreeMatchBadge.style.display = 'none';
            loadFolderTree(state.configuredRootID || 'root');
        });
    }

    if (tabBtnDownload) {
        tabBtnDownload.addEventListener('click', () => {
            if (typeof switchTabCallback === 'function') {
                switchTabCallback('download');
            }
        });
    }

    if (btnBrowseLocal) {
        btnBrowseLocal.addEventListener('click', async () => {
            const path = await SelectFolderDialog();
            if (path) {
                const input = document.getElementById('local-path-input');
                if (input) input.value = path;
                logAction('INFO', `Yerel hedef yol seçildi: ${path}`);
                autoSaveConfig();
            }
        });
    }

    if (btnRefreshTree) {
        btnRefreshTree.addEventListener('click', () => {
            logAction('INFO', t('log_tree_refreshing'));
            loadFolderTree(state.configuredRootID);
        });
    }

    if (btnChangeRoot) {
        btnChangeRoot.addEventListener('click', async () => {
            const newID = prompt("Yeni Google Drive Kök Klasör ID'sini girin (Kök dizin için 'root' yazın):", state.configuredRootID);
            if (newID !== null && newID.trim() !== '') {
                state.configuredRootID = newID.trim();
                const msg = (t('log_root_changed') || 'Yeni başlangıç klasör ID belirlendi: {id}').replace('{id}', state.configuredRootID);
                logAction('INFO', msg);
                loadFolderTree(state.configuredRootID);
                autoSaveConfig();
            }
        });
    }

    if (btnSelectAll && treeContainer) {
        btnSelectAll.addEventListener('click', () => {
            const currentTree = document.getElementById('tree-container');
            if (currentTree) {
                // Visually check all checkboxes in the tree
                const checkboxes = currentTree.querySelectorAll('.tree-checkbox');
                checkboxes.forEach(cb => { cb.checked = true; });

                state.downloadSelectedTargets = {};
                // Target direct children under root, NOT the monolithic root itself
                const directChildren = currentTree.querySelectorAll('.tree-root-node > .tree-children > .tree-node');
                const targetNodes = directChildren.length > 0
                    ? directChildren
                    : currentTree.querySelectorAll(':scope > .tree-node > .tree-children > .tree-node');

                targetNodes.forEach(node => {
                    const id = node.dataset.id;
                    if (id) {
                        state.downloadSelectedTargets[id] = {
                            id: id,
                            name: node.dataset.name || '',
                            is_folder: node.dataset.isFolder === 'true',
                            size: Number(node.dataset.size || 0),
                            mime_type: node.dataset.mimeType || ''
                        };
                    }
                });

                renderDownloadTargetsList();
                autoSaveConfig();
                logAction('INFO', t('log_all_selected'));
            }
        });
    }

    if (btnDeselectAll && treeContainer) {
        btnDeselectAll.addEventListener('click', () => {
            const currentTree = document.getElementById('tree-container');
            if (currentTree) {
                const checkboxes = currentTree.querySelectorAll('.tree-checkbox');
                checkboxes.forEach(cb => { cb.checked = false; });
                state.downloadSelectedTargets = {};
                renderDownloadTargetsList();
                autoSaveConfig();
                logAction('INFO', t('log_all_deselected'));
            }
        });
    }

    if (btnClearDownloadTargets) {
        btnClearDownloadTargets.addEventListener('click', () => {
            state.downloadSelectedTargets = {};
            const currentTree = document.getElementById('tree-container');
            if (currentTree) {
                const checkboxes = currentTree.querySelectorAll('.tree-checkbox');
                checkboxes.forEach(cb => cb.checked = false);
            }
            renderDownloadTargetsList();
            autoSaveConfig();
            logAction('INFO', 'İndirilecekler listesi temizlendi.');
        });
    }

    if (btnStartSync) {
        btnStartSync.addEventListener('click', async () => {
            const input = document.getElementById('local-path-input');
            const localPath = input ? input.value.trim() : '';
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
    }

    if (btnPauseDownload) {
        btnPauseDownload.addEventListener('click', () => {
            state.isDownloadPausedLocally = !state.isDownloadPausedLocally;
            updateDownloadButtonStates(true, state.isDownloadPausedLocally);
            if (state.isDownloadPausedLocally) {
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
                const pauseBtn = document.getElementById('btn-pause-download');
                if (pauseBtn) pauseBtn.disabled = true;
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

    if (downloadConflictModeSelect) {
        downloadConflictModeSelect.addEventListener('change', autoSaveConfig);
    }

    renderDownloadTargetsList();
}
