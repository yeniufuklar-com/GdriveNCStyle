// frontend/src/modules/tabCompare.js
// Phase 3: Folder Comparison & Diff Engine module

import {
    SelectFolderDialog,
    CompareFolders,
    GetFolderDetails,
    GetSubfolders,
    StartSync,
    SyncCompareUpload,
    SyncCompareDownload,
    ScanDuplicateFolders,
    StartDeduplicateDriveFolders
} from '../../wailsjs/go/main/App.js';
import {
    state,
    formatDisplayName,
    formatBytesProgress,
    sortDriveItems,
    escapeHtml
} from './state.js';
import { t, tf } from './i18n.js';
import { showAppAlert, showAppConfirm } from './dialogs.js';
import { logAction } from './logger.js';
import { openDriveContextMenu } from './driveTreeContextMenu.js';
import { getTargetTreeNodeFullPath, resetUploadProgressBar, updateUploadButtonStates } from './tabUpload.js';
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
    const btnClearCompare = document.getElementById('btn-clear-compare');
    const btnRunCompare = document.getElementById('btn-run-compare');
    const btnCompareFavorites = document.getElementById('btn-compare-favorites');
    const btnCompareAddFavorite = document.getElementById('btn-compare-add-favorite');
    const btnCloseCompareHistory = document.getElementById('btn-close-compare-history');
    const btnCloseCompareFavorites = document.getElementById('btn-close-compare-favorites');
    const btnCompareFavoritesCloseFooter = document.getElementById('btn-compare-favorites-close-footer');
    const btnClearAllCompareFavorites = document.getElementById('btn-clear-all-compare-favorites');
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
                logAction('INFO', tf('log_ui_tabcompare_01', 'Karşılaştırma için yerel klasör seçildi: {p0}', { p0: path }));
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

    // Double-click on local or drive path inputs toggles last 10 history dropdown
    if (compareLocalPathInput) {
        compareLocalPathInput.addEventListener('dblclick', () => {
            toggleCompareHistoryDropdown();
        });
    }
    if (compareDrivePathInput) {
        compareDrivePathInput.addEventListener('dblclick', () => {
            toggleCompareHistoryDropdown();
        });
    }

    if (btnCloseCompareHistory) {
        btnCloseCompareHistory.addEventListener('click', () => {
            toggleCompareHistoryDropdown(false);
        });
    }

    // Close history dropdown on outside click
    document.addEventListener('click', (e) => {
        const dropdown = document.getElementById('compare-history-dropdown');
        if (!dropdown || dropdown.style.display === 'none') return;
        if (!dropdown.contains(e.target) && e.target !== compareLocalPathInput && e.target !== compareDrivePathInput) {
            dropdown.style.display = 'none';
        }
    });

    // Favorites buttons
    if (btnCompareAddFavorite) {
        btnCompareAddFavorite.addEventListener('click', async () => {
            await addCurrentToFavorites();
        });
    }

    if (btnCompareFavorites) {
        btnCompareFavorites.addEventListener('click', () => {
            openCompareFavoritesModal();
        });
    }

    if (btnCloseCompareFavorites) {
        btnCloseCompareFavorites.addEventListener('click', () => {
            closeCompareFavoritesModal();
        });
    }

    if (btnCompareFavoritesCloseFooter) {
        btnCompareFavoritesCloseFooter.addEventListener('click', () => {
            closeCompareFavoritesModal();
        });
    }

    const modalCompareFav = document.getElementById('compare-favorites-modal');
    if (modalCompareFav) {
        modalCompareFav.addEventListener('click', (e) => {
            if (e.target === modalCompareFav) {
                closeCompareFavoritesModal();
            }
        });
    }

    if (btnClearAllCompareFavorites) {
        btnClearAllCompareFavorites.addEventListener('click', async () => {
            const ok = await showAppConfirm(t('compare_fav_confirm_clear_all', 'Tüm favori karşılaştırmalar silinsin mi?'));
            if (ok) {
                saveCompareFavorites([]);
                renderCompareFavoritesList();
                logAction('INFO', t('log_ui_tabcompare_02', 'Tüm favori karşılaştırma çiftleri temizlendi.'));
            }
        });
    }

    if (btnClearCompare) {
        btnClearCompare.addEventListener('click', () => {
            const hadData = compareRawData !== null;
            clearCompareScreen();
            if (hadData) {
                logAction('INFO', t('log_ui_tabcompare_03', 'Karşılaştırma ekranı ve analiz sonuçları temizlendi.'));
            }
        });
    }

    if (btnRunCompare) {
        btnRunCompare.addEventListener('click', async () => {
            const localInput = document.getElementById('compare-local-path-input');
            const driveIdInput = document.getElementById('compare-drive-folder-id');
            const drivePathInput = document.getElementById('compare-drive-path-input');

            const localPath = localInput ? localInput.value.trim() : '';
            const driveID = (driveIdInput && driveIdInput.value.trim()) || 'root';
            const driveName = drivePathInput ? drivePathInput.value.trim() : '';

            if (!localPath) {
                await showAppAlert(t('compare_select_local_first', 'Lütfen karşılaştırılacak bir yerel klasör seçin.'));
                return;
            }

            // Save pair to history (last 10)
            saveCompareHistory(localPath, driveName, driveID);

            // Ekranda daha önceden kalan analiz sonuçları varsa temizle ve sıfırdan başla
            clearCompareScreen();

            btnRunCompare.disabled = true;
            btnRunCompare.textContent = t('cmp_running', '⏳ Karşılaştırılıyor...');
            logAction('INFO', tf('log_ui_tabcompare_04', 'Karşılaştırma başlatılıyor: \'{p0}\' ↔ Drive (\'{p1}\')', { p0: localPath, p1: driveName }));

            try {
                const res = await CompareFolders(localPath, driveID);
                compareRawData = res;
                renderCompareResults(res);
                logAction('INFO', tf('log_ui_tabcompare_05', 'Karşılaştırma tamamlandı. Toplam {p0} öğe analiz edildi.', { p0: res.summary.total_items }));
            } catch (err) {
                logAction('ERROR', tf('log_ui_tabcompare_06', 'Karşılaştırma hatası: {p0}', { p0: err }));
                await showAppAlert(`${t('cmp_error', 'Karşılaştırma hatası')}: ${err}`);
            } finally {
                btnRunCompare.disabled = false;
                btnRunCompare.textContent = t('btn_run_compare', '🔍 Karşılaştır & Fark Bul');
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

            const localRoot = localInput ? localInput.value.trim() : '';
            const targetDriveID = (driveIdInput && driveIdInput.value.trim()) || 'root';

            // Filter diff items that need to be uploaded to Drive (both files and folders)
            const uploadItems = compareRawData.items.filter(item => 
                item.status === 'local_only' || (item.status === 'modified' && item.newer_side === 'local')
            );

            if (uploadItems.length === 0) {
                await showAppAlert(t('cmp_nothing_to_upload', 'Yüklenecek farklı veya güncel yerel dosya/klasör bulunamadı.'));
                return;
            }

            const ok = await showAppConfirm(tf('cmp_confirm_upload', "{count} adet farklı yerel öğe (dosya ve klasör) doğrudan Google Drive'a yüklensin mi?", { count: uploadItems.length }));
            if (ok) {
                resetUploadProgressBar();
                updateUploadButtonStates(true, false);
                logAction('INFO', tf('log_ui_tabcompare_07', 'Karşılaştırma sonucundaki {p0} öğe için doğrudan Drive yüklemesi başlatılıyor... Hedef ID: \'{p1}\'', { p0: uploadItems.length, p1: targetDriveID }));
                const res = await SyncCompareUpload(localRoot, targetDriveID, uploadItems);
                if (res !== 'OK') {
                    updateUploadButtonStates(false, false);
                    await showAppAlert(res);
                }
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

            // Filter diff items that need to be downloaded from Drive (both files and folders)
            const downloadItems = compareRawData.items.filter(item =>
                item.status === 'drive_only' || (item.status === 'modified' && item.newer_side === 'drive')
            );

            if (downloadItems.length === 0) {
                await showAppAlert(t('cmp_nothing_to_download', 'İndirilecek farklı veya güncel Drive dosyası/klasörü bulunamadı.'));
                return;
            }

            const ok = await showAppConfirm(tf('cmp_confirm_download', '{count} adet farklı Drive öğesi (dosya ve klasör) doğrudan bilgisayarınıza indirilsin mi?', { count: downloadItems.length }));
            if (ok) {
                resetDownloadProgressBar();
                updateDownloadButtonStates(true, false);
                logAction('INFO', tf('log_ui_tabcompare_08', 'Karşılaştırma sonucundaki {p0} öğe için doğrudan Drive\'dan indirme başlatılıyor... Hedef: \'{p1}\'', { p0: downloadItems.length, p1: localRoot }));
                const res = await SyncCompareDownload(localRoot, targetDriveID, downloadItems);
                if (res !== 'OK') {
                    updateDownloadButtonStates(false, false);
                    await showAppAlert(res);
                }
            }
        });
    }

    if (btnCompareAutoSync) {
        btnCompareAutoSync.addEventListener('click', async () => {
            if (!compareRawData || !compareRawData.items) return;
            const localInput = document.getElementById('compare-local-path-input');
            const driveIdInput = document.getElementById('compare-drive-folder-id');

            const localRoot = localInput ? localInput.value.trim() : '';
            const targetDriveID = (driveIdInput && driveIdInput.value.trim()) || 'root';

            const uploadItems = compareRawData.items.filter(item => 
                item.status === 'local_only' || (item.status === 'modified' && item.newer_side === 'local')
            );
            const downloadItems = compareRawData.items.filter(item =>
                item.status === 'drive_only' || (item.status === 'modified' && item.newer_side === 'drive')
            );

            const totalDiffCount = uploadItems.length + downloadItems.length;
            if (totalDiffCount === 0) {
                await showAppAlert(t('cmp_all_synced', 'Tüm dosyalar zaten birebir güncel! Aksiyon gerekmiyor.'));
                return;
            }

            const ok = await showAppConfirm(tf('cmp_confirm_sync', "Akıllı İki Yönlü Eşitleme Başlatılsın mı?\n\n- {up} Yerel öğe Drive'a yüklenecek\n- {down} Drive öğesi Lokale indirilecek\n(Değişen dosyalarda her zaman yeni olan korunur)", { up: uploadItems.length, down: downloadItems.length }));
            if (ok) {
                if (uploadItems.length > 0) {
                    resetUploadProgressBar();
                    updateUploadButtonStates(true, false);
                    logAction('INFO', tf('log_ui_tabcompare_09', '[İki Yönlü Eşitleme] 1/2: {p0} öğe Drive\'a yükleniyor...', { p0: uploadItems.length }));
                    const res = await SyncCompareUpload(localRoot, targetDriveID, uploadItems);
                    if (res !== 'OK') {
                        updateUploadButtonStates(false, false);
                        await showAppAlert(`${t('err_upload', 'Yükleme hatası')}: ${res}`);
                        return;
                    }
                }
                if (downloadItems.length > 0) {
                    resetDownloadProgressBar();
                    updateDownloadButtonStates(true, false);
                    logAction('INFO', tf('log_ui_tabcompare_10', '[İki Yönlü Eşitleme] 2/2: {p0} öğe Drive\'dan indiriliyor...', { p0: downloadItems.length }));
                    const res = await SyncCompareDownload(localRoot, targetDriveID, downloadItems);
                    if (res !== 'OK') {
                        updateDownloadButtonStates(false, false);
                        await showAppAlert(`${t('err_download', 'İndirme hatası')}: ${res}`);
                        return;
                    }
                }
            }
        });
    }

    const btnCompareDedupDrive = document.getElementById('btn-compare-dedup-drive');
    if (btnCompareDedupDrive) {
        btnCompareDedupDrive.addEventListener('click', async () => {
            const driveIdInput = document.getElementById('compare-drive-folder-id');
            const targetDriveID = (driveIdInput && driveIdInput.value.trim()) || 'root';

            logAction('INFO', tf('log_ui_tabcompare_11', 'Hedef Drive klasöründe (\'{p0}\') mükerrer klasörler taranıyor...', { p0: targetDriveID }));
            btnCompareDedupDrive.disabled = true;
            btnCompareDedupDrive.textContent = t('scanning_hourglass', '⏳ Taranıyor...');

            try {
                const preview = await ScanDuplicateFolders(targetDriveID);
                if (!preview || preview.duplicate_groups === 0) {
                    await showAppAlert(t('cmp_dedup_none', 'Hedef Google Drive klasöründe aynı isimli hiçbir mükerrer klasör bulunamadı. Klasörleriniz zaten temiz!'), t('title_info', 'Bilgi'));
                    return;
                }

                let detailMsg = t('cmp_dedup_found_header', '🔍 Tespit Edilen Mükerrer Klasörler:') + '\n';
                for (const g of (preview.details || []).slice(0, 8)) {
                    detailMsg += `• ${g.folder_name} (${tf('cmp_dedup_copies', '{count} adet kopya', { count: g.total_duplicates })})\n`;
                }
                if ((preview.details || []).length > 8) {
                    detailMsg += tf('cmp_dedup_more', '... ve {count} klasör grubu daha.', { count: preview.details.length - 8 }) + '\n';
                }

                const confirmText = tf('cmp_dedup_summary', 'Hedef Drive klasöründe toplam {groups} adet mükerrer klasör grubu tespit edildi ({extra} adet fazla klasör).', { groups: preview.duplicate_groups, extra: preview.merged_folders })
                    + `\n\n${detailMsg}\n`
                    + t('cmp_dedup_question', 'Bu klasörlerin içindeki tüm dosyalar en eski ana klasöre taşınıp boş kalan mükerrer kopyalar Drive çöp kutusuna taşınsın mı?')
                    + '\n\n' + t('cmp_dedup_track_hint', '(İşlemi üstteki işlem çubuğundan canlı olarak takip edebilir, duraklatabilir veya durdurabilirsiniz)');
                const ok = await showAppConfirm(confirmText, t('cmp_dedup_confirm_title', 'Mükerrer Klasörleri Birleştir'));
                if (!ok) return;

                logAction('INFO', t('log_ui_tabcompare_12', 'Drive mükerrer klasör birleştirmesi arka planda başlatılıyor...'));
                const res = await StartDeduplicateDriveFolders(targetDriveID);
                if (res !== 'OK') {
                    await showAppAlert(`${t('err_start_failed', 'Başlatılamadı')}: ${res}`, t('title_error', 'Hata'));
                }
            } catch (err) {
                logAction('ERROR', tf('log_ui_tabcompare_13', 'Mükerrer klasör birleştirme hatası: {p0}', { p0: err.message || String(err) }));
                await showAppAlert(`${t('err_occurred', 'Hata oluştu')}: ${err.message || String(err)}`, t('title_error', 'Hata'));
            } finally {
                btnCompareDedupDrive.disabled = false;
                btnCompareDedupDrive.textContent = t('cmp_btn_dedup', '🧹 Mükerrer Klasörleri Birleştir & Temizle');
            }
        });
    }
}

export function clearCompareScreen() {
    compareRawData = null;
    compareCurrentFilter = 'all';

    const compareSummaryBar = document.getElementById('compare-summary-bar');
    const compareFilterBar = document.getElementById('compare-filter-bar');
    const compareActionBar = document.getElementById('compare-action-bar');
    const compareSplitView = document.getElementById('compare-split-view');
    const compareDriveTreePanel = document.getElementById('compare-drive-tree-panel');
    const compareLocalContainer = document.getElementById('compare-local-container');
    const compareDriveContainer = document.getElementById('compare-drive-container');
    const compareLocalSubtitle = document.getElementById('compare-local-subtitle');
    const compareDriveSubtitle = document.getElementById('compare-drive-subtitle');

    if (compareSummaryBar) compareSummaryBar.style.display = 'none';
    if (compareFilterBar) compareFilterBar.style.display = 'none';
    if (compareActionBar) compareActionBar.style.display = 'none';
    if (compareSplitView) compareSplitView.style.display = 'none';
    if (compareDriveTreePanel) compareDriveTreePanel.style.display = 'none';

    if (compareLocalContainer) compareLocalContainer.innerHTML = `<div class="tree-loading">${escapeHtml(t('cmp_not_yet', 'Henüz karşılaştırma yapılmadı.'))}</div>`;
    if (compareDriveContainer) compareDriveContainer.innerHTML = `<div class="tree-loading">${escapeHtml(t('cmp_not_yet', 'Henüz karşılaştırma yapılmadı.'))}</div>`;
    if (compareLocalSubtitle) compareLocalSubtitle.textContent = '-';
    if (compareDriveSubtitle) compareDriveSubtitle.textContent = '-';

    const radioAll = document.querySelector('input[name="compare-filter"][value="all"]');
    if (radioAll) radioAll.checked = true;
}

export function renderCompareResults(result) {
    if (!result || !result.summary) return;
    compareRawData = result;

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
    if (badgeSummaryTotal) badgeSummaryTotal.textContent = `${t('cmp_badge_total', 'Toplam:')} ${s.total_items}`;
    if (badgeSummarySynced) badgeSummarySynced.textContent = `${t('cmp_badge_synced', '🟢 Birebir Aynı:')} ${s.synced_count}`;
    if (badgeSummaryModified) badgeSummaryModified.textContent = `${t('cmp_badge_modified', '🟡 Değişmiş:')} ${s.modified_count}`;
    if (badgeSummaryLocal) badgeSummaryLocal.textContent = `${t('cmp_badge_local', '🔵 Sadece Lokalde:')} ${s.local_only_count}`;
    if (badgeSummaryDrive) badgeSummaryDrive.textContent = `${t('cmp_badge_drive', "🟠 Sadece Drive'da:")} ${s.drive_only_count}`;
    if (badgeSummaryConflict) badgeSummaryConflict.textContent = `${t('cmp_badge_conflict', '🔴 Çakışan:')} ${s.conflict_count}`;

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
        compareLocalContainer.innerHTML = `<div class="tree-loading">${escapeHtml(t('cmp_no_items', 'Hiç öğe bulunamadı.'))}</div>`;
        compareDriveContainer.innerHTML = `<div class="tree-loading">${escapeHtml(t('cmp_no_items', 'Hiç öğe bulunamadı.'))}</div>`;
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
        compareLocalContainer.innerHTML = `<div class="tree-loading">${escapeHtml(t('cmp_no_filter_match', 'Filtre kriterine uygun öğe yok.'))}</div>`;
        compareDriveContainer.innerHTML = `<div class="tree-loading">${escapeHtml(t('cmp_no_filter_match', 'Filtre kriterine uygun öğe yok.'))}</div>`;
        return;
    }

    const localFragment = document.createDocumentFragment();
    const driveFragment = document.createDocumentFragment();

    filtered.forEach(item => {
        const rowClass = `row-status-${item.status}`;
        const icon = item.is_dir ? '📁' : '📄';

        const localRow = document.createElement('div');
        localRow.className = `compare-row ${rowClass}`;
        if (item.status === 'drive_only') {
            localRow.innerHTML = `<span class="compare-row-info" style="color:var(--text-muted); font-style:italic;">- (Sadece Drive'da var) -</span>`;
        } else {
            const sizeStr = item.is_dir ? t('nc_type_folder', 'Klasör') : formatBytesProgress(item.local_size, item.local_size);
            const safeRelPath = escapeHtml(item.relative_path);
            const safeLocalPath = escapeHtml(item.local_path);
            localRow.innerHTML = `
                <span class="compare-row-info" title="${safeLocalPath}">${icon} ${safeRelPath}</span>
                <span class="compare-row-meta"><span>${sizeStr}</span></span>
            `;
        }
        localFragment.appendChild(localRow);

        const driveRow = document.createElement('div');
        driveRow.className = `compare-row ${rowClass}`;
        if (item.status === 'local_only') {
            driveRow.innerHTML = `<span class="compare-row-info" style="color:var(--text-muted); font-style:italic;">- (Sadece Lokalde var) -</span>`;
        } else {
            const sizeStr = item.is_dir ? t('nc_type_folder', 'Klasör') : formatBytesProgress(item.drive_size, item.drive_size);
            const safeRelPath = escapeHtml(item.relative_path);
            driveRow.innerHTML = `
                <span class="compare-row-info" title="${safeRelPath}">${icon} ${safeRelPath}</span>
                <span class="compare-row-meta"><span>${sizeStr}</span></span>
            `;
        }
        driveFragment.appendChild(driveRow);
    });

    compareLocalContainer.appendChild(localFragment);
    compareDriveContainer.appendChild(driveFragment);
}

export async function loadCompareDriveFolderTree(rootID) {
    const compareDriveTreeContainer = document.getElementById('compare-drive-tree-container');
    if (!compareDriveTreeContainer) return;

    compareDriveTreeContainer.innerHTML = `<div class="tree-loading">${t('status_loading_folders')}</div>`;
    try {
        const rootDetails = await GetFolderDetails(rootID);
        const rootNode = createCompareTargetTreeNode(rootDetails.id, rootDetails.name, true, rootDetails.shared_by || '', !!rootDetails.is_virtual);
        compareDriveTreeContainer.innerHTML = '';
        compareDriveTreeContainer.appendChild(rootNode);
        await expandCompareTargetFolderNode(rootNode, rootDetails.id);
    } catch (err) {
        compareDriveTreeContainer.innerHTML = `<div class="tree-loading" style="color:var(--danger)">${escapeHtml(t('tree_load_failed', 'Klasörler yüklenemedi'))}: ${escapeHtml(err)}</div>`;
    }
}

export function createCompareTargetTreeNode(id, name, isExpanded = false, sharedBy = '', isVirtual = false) {
    const node = document.createElement('div');
    node.className = 'tree-node';
    node.dataset.id = id;
    node.dataset.name = name;
    const isVirtualNode = id === '__shared_with_me__' || Boolean(isVirtual);
    if (isVirtualNode) {
        node.dataset.virtual = 'true';
        node.classList.add('shared-with-me-node');
    }

    const content = document.createElement('div');
    content.className = 'tree-node-content';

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
    content.addEventListener('click', (e) => {
        e.stopPropagation();
        const compareDriveFolderId = document.getElementById('compare-drive-folder-id');
        const compareDrivePathInput = document.getElementById('compare-drive-path-input');
        const compareDriveTreePanel = document.getElementById('compare-drive-tree-panel');

        if (compareDriveFolderId) compareDriveFolderId.value = id;
        const fullDrivePath = getTargetTreeNodeFullPath(node);
        if (compareDrivePathInput) compareDrivePathInput.value = fullDrivePath;
        if (compareDriveTreePanel) compareDriveTreePanel.style.display = 'none';
        logAction('INFO', tf('log_ui_tabcompare_14', 'Karşılaştırma için Drive klasörü seçildi: {p0}', { p0: fullDrivePath }));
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
                const childNode = createCompareTargetTreeNode(item.id, item.name, false, item.shared_by || '', !!item.is_virtual);
                childrenContainer.appendChild(childNode);
            });
        }
    } catch (err) {
        togglerText(nodeElement, '▶');
        logAction('ERROR', tf('log_ui_tabgmail_10', 'Alt klasörler alınamadı ({p0}): {p1}', { p0: parentID, p1: err }));
    }
}

const STORAGE_KEY_HISTORY = 'compare_history_pairs';
const STORAGE_KEY_FAVORITES = 'compare_favorite_pairs';

export function getCompareHistory() {
    try {
        const data = localStorage.getItem(STORAGE_KEY_HISTORY);
        return data ? JSON.parse(data) : [];
    } catch (e) {
        return [];
    }
}

export function saveCompareHistory(localPath, drivePath, driveID) {
    if (!localPath) return;
    try {
        let history = getCompareHistory();
        history = history.filter(item => !(item.localPath === localPath && item.drivePath === drivePath));
        history.unshift({
            localPath,
            drivePath: drivePath || 'Google Drive Kök (root)',
            driveID: driveID || 'root',
            timestamp: Date.now()
        });
        if (history.length > 10) {
            history = history.slice(0, 10);
        }
        localStorage.setItem(STORAGE_KEY_HISTORY, JSON.stringify(history));
    } catch (e) {
        console.error('Failed to save compare history:', e);
    }
}

export function getCompareFavorites() {
    try {
        const data = localStorage.getItem(STORAGE_KEY_FAVORITES);
        if (!data) return [];
        const parsed = JSON.parse(data);
        if (Array.isArray(parsed)) {
            let modified = false;
            parsed.forEach((item, idx) => {
                if (!item.id) {
                    item.id = 'fav_comp_' + (item.createdAt || Date.now()) + '_' + idx + '_' + Math.random().toString(36).substring(2, 7);
                    modified = true;
                }
                if (!item.drivePath && item.driveFolderName) {
                    item.drivePath = item.driveFolderName;
                    modified = true;
                }
                if (!item.driveID && item.driveFolderId) {
                    item.driveID = item.driveFolderId;
                    modified = true;
                }
            });
            if (modified) {
                localStorage.setItem(STORAGE_KEY_FAVORITES, JSON.stringify(parsed));
            }
            return parsed;
        }
        return [];
    } catch (e) {
        return [];
    }
}

export function saveCompareFavorites(favs) {
    try {
        localStorage.setItem(STORAGE_KEY_FAVORITES, JSON.stringify(favs));
        if (typeof window !== 'undefined' && typeof window.ncSyncFavoritesToFile === 'function') {
            window.ncSyncFavoritesToFile();
        }
    } catch (e) {
        console.error('Failed to save compare favorites:', e);
    }
}

export function toggleCompareHistoryDropdown(forceShow = null) {
    const dropdown = document.getElementById('compare-history-dropdown');
    if (!dropdown) return;
    const isCurrentlyOpen = dropdown.style.display !== 'none' && dropdown.style.display !== '';
    const shouldShow = forceShow !== null ? forceShow : !isCurrentlyOpen;
    if (shouldShow) {
        renderCompareHistoryDropdown();
        dropdown.style.display = 'flex';
    } else {
        dropdown.style.display = 'none';
    }
}

export function renderCompareHistoryDropdown() {
    const list = document.getElementById('compare-history-list');
    if (!list) return;
    list.innerHTML = '';

    const history = getCompareHistory();
    if (history.length === 0) {
        list.innerHTML = `<div style="padding: 12px; font-size: 12px; color: var(--text-muted); text-align: center;">${escapeHtml(t('compare_history_empty', 'Henüz karşılaştırma geçmişi kaydedilmedi.'))}</div>`;
        return;
    }

    history.forEach(item => {
        const row = document.createElement('div');
        row.className = 'compare-history-item';
        
        const dateStr = item.timestamp ? new Date(item.timestamp).toLocaleDateString(undefined, { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' }) : '';
        
        row.innerHTML = `
            <div class="compare-history-paths">
                <div class="compare-history-path-row">
                    <span class="compare-path-badge compare-path-badge-local">${escapeHtml(t('badge_local', 'Lokal'))}</span>
                    <span class="compare-history-text" title="${escapeHtml(item.localPath)}">${escapeHtml(item.localPath)}</span>
                </div>
                <div class="compare-history-path-row">
                    <span class="compare-path-badge compare-path-badge-drive">Drive</span>
                    <span class="compare-history-text" title="${escapeHtml(item.drivePath)}">${escapeHtml(item.drivePath)}</span>
                </div>
            </div>
            ${dateStr ? `<span class="compare-history-time">${escapeHtml(dateStr)}</span>` : ''}
        `;

        row.addEventListener('click', () => {
            const localInput = document.getElementById('compare-local-path-input');
            const driveInput = document.getElementById('compare-drive-path-input');
            const driveIdInput = document.getElementById('compare-drive-folder-id');

            if (localInput) localInput.value = item.localPath;
            if (driveInput) driveInput.value = item.drivePath;
            if (driveIdInput) driveIdInput.value = item.driveID || 'root';

            toggleCompareHistoryDropdown(false);
            logAction('INFO', tf('log_ui_tabcompare_15', 'Geçmişten klasör çifti yüklendi: {p0} ↔ {p1}', { p0: item.localPath, p1: item.drivePath }));
        });

        list.appendChild(row);
    });
}

export function openCompareFavoritesModal() {
    const modal = document.getElementById('compare-favorites-modal');
    if (!modal) return;
    renderCompareFavoritesList();
    modal.style.display = 'flex';
}

export function closeCompareFavoritesModal() {
    const modal = document.getElementById('compare-favorites-modal');
    if (modal) modal.style.display = 'none';
}

export function renderCompareFavoritesList() {
    const list = document.getElementById('compare-favorites-list');
    const emptyMsg = document.getElementById('compare-favorites-empty');
    if (!list) return;
    list.innerHTML = '';

    const favs = getCompareFavorites();
    if (favs.length === 0) {
        if (emptyMsg) emptyMsg.style.display = 'block';
        return;
    }
    if (emptyMsg) emptyMsg.style.display = 'none';

    favs.forEach((fav) => {
        const item = document.createElement('div');
        item.className = 'compare-fav-item';

        item.innerHTML = `
            <div class="compare-history-paths" style="flex: 1;">
                <div class="compare-history-path-row">
                    <span class="compare-path-badge compare-path-badge-local">${escapeHtml(t('badge_local', 'Lokal'))}</span>
                    <span class="compare-history-text" style="font-weight: 600;" title="${escapeHtml(fav.localPath)}">${escapeHtml(fav.localPath)}</span>
                </div>
                <div class="compare-history-path-row">
                    <span class="compare-path-badge compare-path-badge-drive">Drive</span>
                    <span class="compare-history-text" style="font-weight: 600;" title="${escapeHtml(fav.drivePath)}">${escapeHtml(fav.drivePath)}</span>
                </div>
            </div>
            <button type="button" class="compare-fav-delete-btn" title="${escapeHtml(t('cmp_fav_delete_title', 'Favorilerden Sil'))}">🗑️</button>
        `;

        // Left click to select and apply
        item.addEventListener('click', (e) => {
            if (e.target.closest('.compare-fav-delete-btn')) return;
            const localInput = document.getElementById('compare-local-path-input');
            const driveInput = document.getElementById('compare-drive-path-input');
            const driveIdInput = document.getElementById('compare-drive-folder-id');

            if (localInput) localInput.value = fav.localPath;
            if (driveInput) driveInput.value = fav.drivePath;
            if (driveIdInput) driveIdInput.value = fav.driveID || 'root';

            closeCompareFavoritesModal();
            logAction('INFO', tf('log_ui_tabcompare_16', 'Favorilerden klasör çifti yüklendi: {p0} ↔ {p1}', { p0: fav.localPath, p1: fav.drivePath }));
        });

        // Right click to delete from favorites
        item.addEventListener('contextmenu', async (e) => {
            e.preventDefault();
            e.stopPropagation();
            const ok = await showAppConfirm(`${t('compare_fav_confirm_delete', 'Bu favori karşılaştırma çifti silinsin mi?')}\n\n📁 Lokal: ${fav.localPath}\n☁️ Drive: ${fav.drivePath}`);
            if (ok) {
                removeCompareFavorite(fav.id);
            }
        });

        // Delete button click
        const delBtn = item.querySelector('.compare-fav-delete-btn');
        if (delBtn) {
            delBtn.addEventListener('click', async (e) => {
                e.stopPropagation();
                const ok = await showAppConfirm(`${t('compare_fav_confirm_delete', 'Bu favori karşılaştırma çifti silinsin mi?')}\n\n📁 Lokal: ${fav.localPath}\n☁️ Drive: ${fav.drivePath}`);
                if (ok) {
                    removeCompareFavorite(fav.id);
                }
            });
        }

        list.appendChild(item);
    });
}

export function removeCompareFavorite(favId) {
    let favs = getCompareFavorites();
    favs = favs.filter(f => f.id !== favId);
    saveCompareFavorites(favs);
    renderCompareFavoritesList();
    logAction('INFO', t('log_ui_tabcompare_17', 'Favori karşılaştırma çifti silindi.'));
}

export async function addCurrentToFavorites() {
    const localInput = document.getElementById('compare-local-path-input');
    const driveInput = document.getElementById('compare-drive-path-input');
    const driveIdInput = document.getElementById('compare-drive-folder-id');

    const localPath = localInput ? localInput.value.trim() : '';
    const drivePath = (driveInput && driveInput.value.trim()) || 'Google Drive Kök (root)';
    const driveID = (driveIdInput && driveIdInput.value.trim()) || 'root';

    if (!localPath) {
        await showAppAlert(t('compare_select_local_first', 'Lütfen önce bir yerel klasör seçin.'));
        return;
    }

    const favs = getCompareFavorites();
    const exists = favs.some(f => f.localPath === localPath && f.drivePath === drivePath && f.driveID === driveID);
    if (exists) {
        await showAppAlert(t('compare_fav_already_exists', 'Bu klasör çifti zaten favorilerinizde ekli.'));
        return;
    }

    favs.unshift({
        id: 'fav_' + Date.now() + '_' + Math.random().toString(36).substring(2, 7),
        localPath,
        drivePath,
        driveID,
        createdAt: Date.now()
    });

    saveCompareFavorites(favs);
    logAction('INFO', tf('log_ui_tabcompare_18', 'Klasör çifti favorilere eklendi: {p0} ↔ {p1}', { p0: localPath, p1: drivePath }));
    await showAppAlert(t('compare_fav_added_success', '⭐ Klasör çifti favorilere eklendi.'));
}
