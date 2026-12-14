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


import { state, formatDisplayName, setProgressFileText, formatFileSize, formatBytesProgress, getFileIconAndExt, sortDriveItems, escapeHtml } from './state.js';
import { t, tf } from './i18n.js';
import { showAppAlert, showAppConfirm } from './dialogs.js';
import { logAction } from './logger.js';
import { autoSaveConfig } from './settings.js';
import { filterTreeNodes, debounce } from './filterUtils.js';
import { openDriveContextMenu } from './driveTreeContextMenu.js';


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
    const btnCloseDownloadProgress = document.getElementById('btn-close-download-progress');

    if (syncProgressCard) syncProgressCard.style.display = 'block';
    if (downloadProgressSection) downloadProgressSection.style.display = 'block';
    if (downloadProgressBarFill) downloadProgressBarFill.style.width = '0%';
    if (downloadProgressPercent) downloadProgressPercent.textContent = `0% (0 / 0 ${t('unit_files', 'Dosya')})`;
    if (downloadProgressCurrentFile) setProgressFileText(downloadProgressCurrentFile, '-');
    if (btnCloseDownloadProgress) btnCloseDownloadProgress.style.display = 'none';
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
    if (downloadProgressPercent) downloadProgressPercent.textContent = `${percent}% (${processed} / ${total} ${t('unit_files', 'Dosya')})${bytesFormatted}`;
    if (currentFile && downloadProgressCurrentFile) setProgressFileText(downloadProgressCurrentFile, currentFile);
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
        const rootNode = createTreeNode(rootDetails.id, rootDetails.name, true, true, 0, '', rootDetails.shared_by || '', !!rootDetails.is_virtual);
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
        logAction('ERROR', tf('log_ui_tabdownload_01', 'Klasör ağacı hatası: {p0}', { p0: err }));
        treeContainer.innerHTML = `<div class="tree-loading" style="color:var(--danger)">${escapeHtml(t('title_error', 'Hata'))}: ${escapeHtml(err)}</div>`;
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

export function setDescendantsChecked(node, checked) {
    if (!node) return;
    const checkboxes = node.querySelectorAll('.tree-checkbox');
    checkboxes.forEach(cb => {
        cb.checked = checked;
    });
}

export function uncheckAncestors(node) {
    let curr = node ? (node.parentElement ? node.parentElement.closest('.tree-node') : null) : null;
    while (curr) {
        const cb = getNodeCheckbox(curr);
        if (cb) {
            cb.checked = false;
        }
        curr = curr.parentElement ? curr.parentElement.closest('.tree-node') : null;
    }
}

export function updateAncestorsOnChildCheck(node) {
    let curr = node ? (node.parentElement ? node.parentElement.closest('.tree-node') : null) : null;
    while (curr && !curr.classList.contains('tree-root-node') && curr.dataset.id !== 'root' && curr.dataset.id !== state.configuredRootID) {
        const siblings = curr.querySelectorAll(':scope > .tree-children > .tree-node');
        let allChecked = siblings.length > 0;
        siblings.forEach(sib => {
            const sibCb = getNodeCheckbox(sib);
            if (!sibCb || !sibCb.checked) {
                allChecked = false;
            }
        });

        const currCb = getNodeCheckbox(curr);
        if (currCb) {
            currCb.checked = allChecked;
        }
        if (!allChecked) {
            break;
        }
        curr = curr.parentElement ? curr.parentElement.closest('.tree-node') : null;
    }
}

export function syncDownloadTargetsFromTree() {
    const currentTree = document.getElementById('tree-container');
    if (!currentTree) return;

    state.downloadSelectedTargets = {};

    const allNodes = currentTree.querySelectorAll('.tree-node');
    allNodes.forEach(n => {
        // Root node is never a direct target
        if (n.classList.contains('tree-root-node') || n.dataset.id === 'root' || n.dataset.id === state.configuredRootID) {
            return;
        }

        const cb = getNodeCheckbox(n);
        if (!cb || !cb.checked) return;

        // Check if any non-root ancestor is checked
        let parentNode = n.parentElement ? n.parentElement.closest('.tree-node') : null;
        let isParentChecked = false;
        while (parentNode && !parentNode.classList.contains('tree-root-node') && parentNode.dataset.id !== 'root' && parentNode.dataset.id !== state.configuredRootID) {
            const pCb = getNodeCheckbox(parentNode);
            if (pCb && pCb.checked) {
                isParentChecked = true;
                break;
            }
            parentNode = parentNode.parentElement ? parentNode.parentElement.closest('.tree-node') : null;
        }

        if (!isParentChecked) {
            const id = n.dataset.id;
            if (id) {
                state.downloadSelectedTargets[id] = {
                    id: id,
                    name: n.dataset.name || '',
                    is_folder: n.dataset.isFolder === 'true',
                    size: Number(n.dataset.size || 0),
                    mime_type: n.dataset.mimeType || ''
                };
            }
        }
    });

    renderDownloadTargetsList();
    autoSaveConfig();
}

export function createTreeNode(id, name, isExpanded = false, isFolder = true, size = 0, mimeType = '', sharedBy = '', isVirtual = false) {
    const node = document.createElement('div');
    node.className = 'tree-node';
    node.dataset.id = id;
    node.dataset.name = name;
    node.dataset.isFolder = isFolder ? 'true' : 'false';
    node.dataset.size = size || 0;
    node.dataset.mimeType = mimeType || '';
    const isVirtualNode = id === '__shared_with_me__' || Boolean(isVirtual);
    if (isVirtualNode) {
        node.dataset.virtual = 'true';
        node.classList.add('shared-with-me-node');
    }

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
            setDescendantsChecked(node, isChecked);
            syncDownloadTargetsFromTree();
            return;
        }

        if (isChecked) {
            // 1. Visually check all loaded descendants
            setDescendantsChecked(node, true);
            // 2. Propagate upward if all siblings are now checked
            updateAncestorsOnChildCheck(node);
        } else {
            // 1. Visually uncheck all loaded descendants
            setDescendantsChecked(node, false);
            // 2. Uncheck all ancestors because this branch is no longer fully checked
            uncheckAncestors(node);
        }

        // 3. Deterministically recalculate topmost targets
        syncDownloadTargetsFromTree();
    });

    const label = document.createElement('span');
    label.className = 'tree-label';
    if (id === '__shared_with_me__') {
        const displayName = t('shared_with_me_folder', name);
        label.title = t('shared_with_me_virtual_tooltip', 'Sizinle paylaşılan Google Drive dosya ve klasörleri');
        label.appendChild(document.createTextNode(`👥 ${displayName}`));
        label.style.fontWeight = '600';
    } else if (isFolder) {
        label.title = name;
        label.appendChild(document.createTextNode(`📁 ${name}`));
        label.style.fontWeight = '600';
    } else {
        label.title = name;
        const { icon, ext } = getFileIconAndExt(name, mimeType);
        const fullName = name + ext;
        const sizeStr = size > 0 ? ` (${formatFileSize(size)})` : '';
        label.appendChild(document.createTextNode(`${icon} ${fullName}${sizeStr}`));
        label.style.fontWeight = '400';
    }

    content.appendChild(toggler);
    content.appendChild(checkbox);
    content.appendChild(label);

    content.addEventListener('click', () => {
        state.lastActiveDriveFolderID = id;
        state.lastActiveDriveFolderName = name;
    });

    content.addEventListener('contextmenu', (e) => {
        state.lastActiveDriveFolderID = id;
        state.lastActiveDriveFolderName = name;
        openDriveContextMenu(e, id, name, node, expandFolderNode);
    });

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
            const childNode = createTreeNode(item.id, item.name, false, item.is_folder, item.size, item.mime_type, item.shared_by || '', !!item.is_virtual);
            if (shouldCheck) {
                const childCb = getNodeCheckbox(childNode);
                if (childCb) childCb.checked = true;
            }
            childrenContainer.appendChild(childNode);
        });
    } catch (err) {
        togglerText(nodeElement, '▶');
        logAction('ERROR', tf('log_ui_tabdownload_02', 'Drive öğeleri alınamadı ({p0}): {p1}', { p0: parentID, p1: err }));
    }
}

export function renderDownloadTargetsList() {
    const listContainer = document.getElementById('download-targets-list');
    const badge = document.getElementById('download-targets-summary-badge');
    if (!listContainer) return;

    listContainer.innerHTML = '';
    const targetKeys = Object.keys(state.downloadSelectedTargets || {});

    if (targetKeys.length === 0) {
        listContainer.innerHTML = `<li class="empty-list-msg" data-i18n="msg_no_download_targets">${escapeHtml(t('msg_no_download_targets', 'Henüz indirmek için bir klasör veya dosya seçilmedi. Yukarıdaki Drive ağacından veya arama kutusundan istediğiniz öğeleri işaretleyin.'))}</li>`;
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
        const typeBadge = item.is_folder ? escapeHtml(t('dl_badge_drive_folder', '📁 Drive Klasörü')) : `${escapeHtml(t('dl_badge_single_file', '📄 Tekil Dosya'))}${sizeStr}`;

        const safeName = escapeHtml(item.name);
        const safeId = escapeHtml(item.id);
        li.innerHTML = `
            <div class="path-info">
                <span class="path-text" title="${safeName}">${icon} ${safeName}</span>
                <span class="selection-badge">${typeBadge}</span>
            </div>
            <div class="path-actions">
                <button class="btn btn-danger btn-sm btn-remove-download-target" data-id="${safeId}">${escapeHtml(t('btn_remove', 'Kaldır'))}</button>
            </div>
        `;
        listContainer.appendChild(li);
    });

    const removeBtns = listContainer.querySelectorAll('.btn-remove-download-target');
    removeBtns.forEach(btn => {
        btn.addEventListener('click', (e) => {
            const targetID = e.target.dataset.id;
            if (targetID) {
                const treeCb = document.querySelector(`#tree-container .tree-checkbox[data-id="${targetID}"]`);
                if (treeCb) {
                    const node = treeCb.closest('.tree-node');
                    if (node) {
                        setDescendantsChecked(node, false);
                        uncheckAncestors(node);
                    } else {
                        treeCb.checked = false;
                    }
                    syncDownloadTargetsFromTree();
                } else {
                    delete state.downloadSelectedTargets[targetID];
                    renderDownloadTargetsList();
                    autoSaveConfig();
                }
            }
        });
    });

    if (badge) {
        badge.style.display = 'inline-block';
        badge.textContent = tf('dl_selected_summary', '🎯 {folders} Klasör, {files} Dosya Seçildi', { folders: folderCount, files: fileCount });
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
                downloadTreeMatchBadge.textContent = t('searching', 'Aranıyor...');
                downloadTreeMatchBadge.className = 'search-match-badge badge-found';
            }

            try {
                const results = await SearchDrive(val, false);
                if (currentSeq !== searchAbortSeq) return;

                treeContainer.innerHTML = '';
                if (!results || results.length === 0) {
                    treeContainer.innerHTML = `<div class="tree-loading" style="color:var(--text-muted)">${escapeHtml(t('search_no_match', 'Aramanıza uygun dosya veya alt klasör bulunamadı.'))}</div>`;
                    if (downloadTreeMatchBadge) {
                        downloadTreeMatchBadge.textContent = t('filter_no_results_short', 'Sonuç yok');
                        downloadTreeMatchBadge.className = 'search-match-badge badge-empty';
                    }
                    return;
                }

                if (downloadTreeMatchBadge) {
                    downloadTreeMatchBadge.textContent = `${results.length} bulundu`;
                    downloadTreeMatchBadge.className = 'search-match-badge badge-found';
                }

                results.forEach(item => {
                    const node = createTreeNode(item.id, item.name, false, item.is_folder, item.size, item.mime_type, item.shared_by || '', !!item.is_virtual);
                    treeContainer.appendChild(node);
                });
            } catch (err) {
                if (currentSeq !== searchAbortSeq) return;
                console.error("SearchDrive error:", err);
                if (downloadTreeMatchBadge) {
                    downloadTreeMatchBadge.textContent = t('title_error', 'Hata');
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
                logAction('INFO', tf('log_ui_tabdownload_03', 'Yerel hedef yol seçildi: {p0}', { p0: path }));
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
            const newID = prompt(t('dl_root_id_prompt', "Yeni Google Drive Kök Klasör ID'sini girin (Kök dizin için 'root' yazın):"), state.configuredRootID);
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
                setDescendantsChecked(currentTree, true);
                syncDownloadTargetsFromTree();
                logAction('INFO', t('log_all_selected'));
            }
        });
    }

    if (btnDeselectAll && treeContainer) {
        btnDeselectAll.addEventListener('click', () => {
            const currentTree = document.getElementById('tree-container');
            if (currentTree) {
                setDescendantsChecked(currentTree, false);
                syncDownloadTargetsFromTree();
                logAction('INFO', t('log_all_deselected'));
            }
        });
    }

    if (btnClearDownloadTargets) {
        btnClearDownloadTargets.addEventListener('click', () => {
            const currentTree = document.getElementById('tree-container');
            if (currentTree) {
                setDescendantsChecked(currentTree, false);
            }
            syncDownloadTargetsFromTree();
            logAction('INFO', t('log_ui_tabdownload_04', 'İndirilecekler listesi temizlendi.'));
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
                logAction('INFO', t('log_ui_tabdownload_05', 'GDrive İndirme işlemi duraklatıldı.'));
                PauseDownload().catch(err => logAction('ERROR', tf('log_ui_tabdownload_06', 'İndirme duraklatılamadı: {p0}', { p0: err })));
            } else {
                logAction('INFO', t('log_ui_tabdownload_07', 'GDrive İndirme işlemi devam ettiriliyor.'));
                ResumeDownload().catch(err => logAction('ERROR', tf('log_ui_tabdownload_08', 'İndirme devam ettirilemedi: {p0}', { p0: err })));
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
                logAction('WARNING', t('log_ui_tabdownload_09', 'GDrive İndirme işlemi durduruluyor...'));
                StopDownload().then(() => {
                    updateDownloadButtonStates(false, false);
                }).catch(err => {
                    logAction('ERROR', tf('log_ui_tabdownload_10', 'İndirme durdurulamadı: {p0}', { p0: err }));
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
