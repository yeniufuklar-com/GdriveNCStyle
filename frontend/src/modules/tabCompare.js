// frontend/src/modules/tabCompare.js
// Phase 3: Folder Comparison & Diff Engine module

import {
    SelectFolderDialog,
    CompareFolders,
    GetFolderDetails,
    GetSubfolders,
    StartSync
} from '../../wailsjs/go/main/App';
import {
    state,
    formatDisplayName,
    formatBytesProgress,
    sortDriveItems,
    escapeHtml
} from './state.js';
import { t } from './i18n.js';
import { showAppAlert, showAppConfirm } from './dialogs.js';
import { logAction } from './logger.js';
import { openDriveContextMenu } from './driveTreeContextMenu.js';
import { getTargetTreeNodeFullPath, renderUploadPathsList } from './tabUpload.js';
import { resetDownloadProgressBar, updateDownloadButtonStates } from './tabDownload.js';

let compareRawData = null;
let compareCurrentFilter = 'all';

function togglerText(nodeElement, text) {
    const toggler = nodeElement.querySelector('.tree-toggler');
    if (toggler) toggler.textContent = text;
}

export function setupCompareTabLogic(switchTabCallback) {
    const tabBtnCompare = document.getElementById('tab-btn-compare');
    const btnBrowseCompareLocal = document.getElementById('btn-browse-compare-local');
    const compareLocalPathInput = document.getElementById('compare-local-path-input');
    const btnBrowseCompareDrive = document.getElementById('btn-browse-compare-drive');
    const compareDrivePathInput = document.getElementById('compare-drive-path-input');
    const compareDriveFolderId = document.getElementById('compare-drive-folder-id');
    const compareDriveTreePanel = document.getElementById('compare-drive-tree-panel');
    const btnCloseCompareDriveTree = document.getElementById('btn-close-compare-drive-tree');
    const btnRunCompare = document.getElementById('btn-run-compare');
    const btnCompareUploadSelected = document.getElementById('btn-compare-upload-selected');
    const btnCompareDownloadSelected = document.getElementById('btn-compare-download-selected');
    const btnCompareAutoSync = document.getElementById('btn-compare-auto-sync');
    const compareLocalContainer = document.getElementById('compare-local-container');
    const compareDriveContainer = document.getElementById('compare-drive-container');

    if (tabBtnCompare) {
        tabBtnCompare.addEventListener('click', () => {
            if (typeof switchTabCallback === 'function') {
                switchTabCallback('compare');
            }
        });
    }

    if (btnBrowseCompareLocal) {
        btnBrowseCompareLocal.addEventListener('click', async () => {
            const path = await SelectFolderDialog();
            if (path) {
                const input = document.getElementById('compare-local-path-input');
                if (input) input.value = path;
                logAction('INFO', `Karşılaştırma için yerel klasör seçildi: ${path}`);
            }
        });
    }

    if (btnBrowseCompareDrive) {
        btnBrowseCompareDrive.addEventListener('click', async () => {
            const panel = document.getElementById('compare-drive-tree-panel');
            if (panel) {
                if (panel.style.display === 'none' || !panel.style.display) {
                    panel.style.display = 'flex';
                    loadCompareDriveFolderTree(state.configuredRootID || 'root');
                } else {
                    panel.style.display = 'none';
                }
            }
        });
    }

    if (btnCloseCompareDriveTree) {
        btnCloseCompareDriveTree.addEventListener('click', () => {
            const panel = document.getElementById('compare-drive-tree-panel');
            if (panel) panel.style.display = 'none';
        });
    }

    if (btnRunCompare) {
        btnRunCompare.addEventListener('click', async () => {
            const localInput = document.getElementById('compare-local-path-input');
            const driveIdInput = document.getElementById('compare-drive-folder-id');
            const drivePathInput = document.getElementById('compare-drive-path-input');

            const localPath = localInput ? localInput.value.trim() : '';
            const driveID = (driveIdInput && driveIdInput.value.trim()) || 'root';

            if (!localPath) {
                await showAppAlert('Lütfen karşılaştırılacak bir yerel klasör seçin.');
                return;
            }

            btnRunCompare.disabled = true;
            btnRunCompare.textContent = '⏳ Karşılaştırılıyor...';
            const driveName = drivePathInput ? drivePathInput.value : '';
            logAction('INFO', `Karşılaştırma başlatılıyor: '${localPath}' ↔ Drive ('${driveName}')`);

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
    }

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
    if (compareLocalContainer && compareDriveContainer) {
        compareLocalContainer.addEventListener('scroll', () => {
            if (!isSyncingScroll) {
                isSyncingScroll = true;
                const driveC = document.getElementById('compare-drive-container');
                if (driveC) driveC.scrollTop = compareLocalContainer.scrollTop;
                setTimeout(() => { isSyncingScroll = false; }, 20);
            }
        });
        compareDriveContainer.addEventListener('scroll', () => {
            if (!isSyncingScroll) {
                isSyncingScroll = true;
                const localC = document.getElementById('compare-local-container');
                if (localC) localC.scrollTop = compareDriveContainer.scrollTop;
                setTimeout(() => { isSyncingScroll = false; }, 20);
            }
        });
    }

    if (btnCompareUploadSelected) {
        btnCompareUploadSelected.addEventListener('click', async () => {
            if (!compareRawData || !compareRawData.items) return;
            const localInput = document.getElementById('compare-local-path-input');
            const driveIdInput = document.getElementById('compare-drive-folder-id');
            const drivePathInput = document.getElementById('compare-drive-path-input');

            const localRoot = localInput ? localInput.value.trim() : '';
            const targetDriveID = (driveIdInput && driveIdInput.value.trim()) || 'root';

            const uploadItems = compareRawData.items.filter(item => 
                item.status === 'local_only' || (item.status === 'modified' && item.newer_side === 'local')
            );

            if (uploadItems.length === 0) {
                await showAppAlert('Yüklenecek farklı veya güncel yerel dosya bulunamadı.');
                return;
            }

            const ok = await showAppConfirm(`${uploadItems.length} adet farklı yerel dosya Google Drive'a yüklensin mi?`);
            if (ok) {
                state.uploadLocalPaths = [localRoot];
                const uploadTargetDriveIDInput = document.getElementById('upload-target-drive-id');
                if (uploadTargetDriveIDInput) {
                    uploadTargetDriveIDInput.value = targetDriveID;
                }
                state.uploadTargetDriveName = drivePathInput ? drivePathInput.value : '';

                // Build precise selection map so ONLY selected diff items are scanned/uploaded
                const selMap = {};
                selMap[localRoot] = false;
                uploadItems.forEach(item => {
                    if (item.local_path) {
                        selMap[item.local_path] = true;
                    }
                });
                state.uploadItemCustomStates[localRoot] = selMap;

                renderUploadPathsList();
                if (typeof switchTabCallback === 'function') {
                    switchTabCallback('upload');
                }
                const btnStartUpload = document.getElementById('btn-start-upload');
                if (btnStartUpload) btnStartUpload.click();
            }
        });
    }

    if (btnCompareDownloadSelected) {
        btnCompareDownloadSelected.addEventListener('click', async () => {
            if (!compareRawData || !compareRawData.items) return;
            const localInput = document.getElementById('compare-local-path-input');
            const driveIdInput = document.getElementById('compare-drive-folder-id');

            const localRoot = localInput ? localInput.value.trim() : '';
            const targetDriveID = (driveIdInput && driveIdInput.value.trim()) || 'root';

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
                const localPathInput = document.getElementById('local-path-input');
                if (localPathInput) localPathInput.value = localRoot;
                resetDownloadProgressBar();
                logAction('INFO', `Karşılaştırma sonucundaki ${downloadItems.length} dosya için Drive'dan indirme başlatılıyor... Hedef: '${localRoot}'`);
                const res = await StartSync(targets, localRoot);
                if (res !== 'OK') {
                    await showAppAlert(res);
                } else {
                    updateDownloadButtonStates(true, false);
                }
            }
        });
    }

    if (btnCompareAutoSync) {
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
                    const uploadBtn = document.getElementById('btn-compare-upload-selected');
                    if (uploadBtn) uploadBtn.click();
                } else if (downloadItems.length > 0) {
                    const downloadBtn = document.getElementById('btn-compare-download-selected');
                    if (downloadBtn) downloadBtn.click();
                }
            }
        });
    }
}

export function renderCompareResults(result) {
    if (!result || !result.summary) return;

    const compareSummaryBar = document.getElementById('compare-summary-bar');
    const compareFilterBar = document.getElementById('compare-filter-bar');
    const compareActionBar = document.getElementById('compare-action-bar');
    const compareSplitView = document.getElementById('compare-split-view');

    const badgeSummaryTotal = document.getElementById('badge-summary-total');
    const badgeSummarySynced = document.getElementById('badge-summary-synced');
    const badgeSummaryModified = document.getElementById('badge-summary-modified');
    const badgeSummaryLocal = document.getElementById('badge-summary-local');
    const badgeSummaryDrive = document.getElementById('badge-summary-drive');
    const badgeSummaryConflict = document.getElementById('badge-summary-conflict');

    const compareLocalSubtitle = document.getElementById('compare-local-subtitle');
    const compareDriveSubtitle = document.getElementById('compare-drive-subtitle');
    const compareLocalPathInput = document.getElementById('compare-local-path-input');
    const compareDrivePathInput = document.getElementById('compare-drive-path-input');

    if (compareSummaryBar) compareSummaryBar.style.display = 'flex';
    if (compareFilterBar) compareFilterBar.style.display = 'flex';
    if (compareActionBar) compareActionBar.style.display = 'flex';
    if (compareSplitView) compareSplitView.style.display = 'flex';

    const s = result.summary;
    if (badgeSummaryTotal) badgeSummaryTotal.textContent = `Toplam: ${s.total_items}`;
    if (badgeSummarySynced) badgeSummarySynced.textContent = `🟢 Birebir Aynı: ${s.synced_count}`;
    if (badgeSummaryModified) badgeSummaryModified.textContent = `🟡 Değişmiş: ${s.modified_count}`;
    if (badgeSummaryLocal) badgeSummaryLocal.textContent = `🔵 Sadece Lokalde: ${s.local_only_count}`;
    if (badgeSummaryDrive) badgeSummaryDrive.textContent = `🟠 Sadece Drive'da: ${s.drive_only_count}`;
    if (badgeSummaryConflict) badgeSummaryConflict.textContent = `🔴 Çakışan: ${s.conflict_count}`;

    if (compareLocalSubtitle) compareLocalSubtitle.textContent = `${compareLocalPathInput ? compareLocalPathInput.value : ''} (${formatBytesProgress(s.total_local_bytes, s.total_local_bytes)})`;
    if (compareDriveSubtitle) compareDriveSubtitle.textContent = `${compareDrivePathInput ? compareDrivePathInput.value : ''} (${formatBytesProgress(s.total_drive_bytes, s.total_drive_bytes)})`;

    renderCompareTrees(result.items);
}

export function renderCompareTrees(items) {
    const compareLocalContainer = document.getElementById('compare-local-container');
    const compareDriveContainer = document.getElementById('compare-drive-container');
    if (!compareLocalContainer || !compareDriveContainer) return;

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
            const safeRelPath = escapeHtml(item.relative_path);
            const safeLocalPath = escapeHtml(item.local_path);
            localRow.innerHTML = `
                <span class="compare-row-info" title="${safeLocalPath}">${icon} ${safeRelPath}</span>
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
            const safeRelPath = escapeHtml(item.relative_path);
            driveRow.innerHTML = `
                <span class="compare-row-info" title="${safeRelPath}">${icon} ${safeRelPath}</span>
                <span class="compare-row-meta"><span>${sizeStr}</span></span>
            `;
        }
        compareDriveContainer.appendChild(driveRow);
    });
}

export async function loadCompareDriveFolderTree(rootID) {
    const compareDriveTreeContainer = document.getElementById('compare-drive-tree-container');
    if (!compareDriveTreeContainer) return;

    compareDriveTreeContainer.innerHTML = `<div class="tree-loading">${t('status_loading_folders')}</div>`;
    try {
        const rootDetails = await GetFolderDetails(rootID);
        const rootNode = createCompareTargetTreeNode(rootDetails.id, rootDetails.name, true);
        compareDriveTreeContainer.innerHTML = '';
        compareDriveTreeContainer.appendChild(rootNode);
        await expandCompareTargetFolderNode(rootNode, rootDetails.id);
    } catch (err) {
        compareDriveTreeContainer.innerHTML = `<div class="tree-loading" style="color:var(--danger)">Klasörler yüklenemedi: ${escapeHtml(err)}</div>`;
    }
}

export function createCompareTargetTreeNode(id, name, isExpanded = false) {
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
    label.textContent = `📁 ${name}`;

    content.addEventListener('click', (e) => {
        e.stopPropagation();
        const compareDriveFolderId = document.getElementById('compare-drive-folder-id');
        const compareDrivePathInput = document.getElementById('compare-drive-path-input');
        const compareDriveTreePanel = document.getElementById('compare-drive-tree-panel');

        if (compareDriveFolderId) compareDriveFolderId.value = id;
        const fullDrivePath = getTargetTreeNodeFullPath(node);
        if (compareDrivePathInput) compareDrivePathInput.value = fullDrivePath;
        if (compareDriveTreePanel) compareDriveTreePanel.style.display = 'none';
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

export async function expandCompareTargetFolderNode(nodeElement, parentID) {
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
                const childNode = createCompareTargetTreeNode(item.id, item.name, false);
                childrenContainer.appendChild(childNode);
            });
        }
    } catch (err) {
        togglerText(nodeElement, '▶');
        logAction('ERROR', `Alt klasörler alınamadı (${parentID}): ${err}`);
    }
}
