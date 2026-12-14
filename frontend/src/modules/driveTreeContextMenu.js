import { CreateDriveFolder, RenameDriveFolder } from '../../wailsjs/go/main/App.js';
import { state, formatDisplayName } from './state.js';
import { t, tf } from './i18n.js';
import { showAppAlert, showAppPrompt } from './dialogs.js';
import { logAction } from './logger.js';
import { openPropertiesModal } from './tabNCommander.js';
import { openShareDialog, copyShareLinks } from './shareDialog.js';

let currentContextDriveFolderID = '';
let currentContextDriveFolderName = '';
let currentContextDriveNode = null;
let currentContextRefreshFunc = null;
let lastDriveContextMenuOpenTime = 0;

export function openDriveContextMenu(e, folderID, folderName, nodeElement, refreshFunc) {
    e.preventDefault();
    e.stopPropagation();

    currentContextDriveFolderID = folderID;
    currentContextDriveFolderName = folderName;
    currentContextDriveNode = nodeElement;
    currentContextRefreshFunc = refreshFunc;
    lastDriveContextMenuOpenTime = Date.now();
    state.lastActiveDriveFolderID = folderID;
    state.lastActiveDriveFolderName = folderName;

    const driveFolderContextMenu = document.getElementById('drive-folder-context-menu');
    const ctxDriveNewFolder = document.getElementById('ctx-drive-new-folder');
    const ctxDriveRenameFolder = document.getElementById('ctx-drive-rename-folder');
    if (!driveFolderContextMenu) return;

    let x = e.clientX;
    let y = e.clientY;

    driveFolderContextMenu.style.display = 'block';
    const menuWidth = driveFolderContextMenu.offsetWidth || 180;
    const menuHeight = driveFolderContextMenu.offsetHeight || 120;

    if (x + menuWidth > window.innerWidth) {
        x = window.innerWidth - menuWidth - 10;
    }
    if (y + menuHeight > window.innerHeight) {
        y = window.innerHeight - menuHeight - 10;
    }

    driveFolderContextMenu.style.left = `${x}px`;
    driveFolderContextMenu.style.top = `${y}px`;

    const isRootFolder = folderID === 'root' || (folderID === state.configuredRootID && folderName && folderName.includes('Kök'));
    const isSharedWithMeRoot = folderID === '__shared_with_me__';
    if (ctxDriveNewFolder) ctxDriveNewFolder.style.display = isSharedWithMeRoot ? 'none' : 'block';

    const hideMutateAndShare = isRootFolder || isSharedWithMeRoot;
    const rootDisplay = hideMutateAndShare ? 'none' : 'block';
    if (ctxDriveRenameFolder) ctxDriveRenameFolder.style.display = rootDisplay;
    // The root folder and virtual Shared With Me root cannot be shared or renamed
    const ctxDriveShare = document.getElementById('ctx-drive-share');
    const ctxDriveCopyLink = document.getElementById('ctx-drive-copy-link');
    if (ctxDriveShare) ctxDriveShare.style.display = rootDisplay;
    if (ctxDriveCopyLink) ctxDriveCopyLink.style.display = rootDisplay;
    const ctxDriveProperties = document.getElementById('ctx-drive-properties');
    if (ctxDriveProperties) ctxDriveProperties.style.display = 'block';
}

export function hideDriveContextMenu() {
    const driveFolderContextMenu = document.getElementById('drive-folder-context-menu');
    if (driveFolderContextMenu) {
        driveFolderContextMenu.style.display = 'none';
    }
}

export function setupDriveContextMenuListeners(getTargetTreeNodeFullPath) {
    const ctxDriveNewFolder = document.getElementById('ctx-drive-new-folder');
    const ctxDriveRenameFolder = document.getElementById('ctx-drive-rename-folder');
    const driveFolderContextMenu = document.getElementById('drive-folder-context-menu');
    const uploadTargetDriveIDInput = document.getElementById('upload-target-drive-id');
    const uploadTargetDriveInput = document.getElementById('upload-target-drive-input');

    if (ctxDriveNewFolder) {
        ctxDriveNewFolder.addEventListener('click', async (e) => {
            e.stopPropagation();
            hideDriveContextMenu();
            const targetID = currentContextDriveFolderID || 'root';
            const targetNode = currentContextDriveNode;

            if (targetID === '__shared_with_me__') {
                showAppAlert(t('shared_with_me_read_only_root', "'Benimle Paylaşılanlar' sanal kökü üzerinde bu işlem yapılamaz."), t('dialog_warning', 'Uyarı'));
                return;
            }

            const newName = await showAppPrompt(
                tf('drv_new_folder_prompt', '"{parent}" altında yeni bir klasör adı girin:', { parent: currentContextDriveFolderName || 'Drive' }),
                '',
                t('drv_new_folder_title', '📁 Yeni Drive Klasörü Oluştur')
            );

            if (newName && newName.trim()) {
                try {
                    logAction('INFO', tf('log_ui_drivetreecontextmenu_01', 'Yeni Drive Klasörü oluşturuluyor: "{p0}"...', { p0: newName }));
                    const created = await CreateDriveFolder(targetID, newName.trim());
                    showAppAlert(tf('drv_folder_created', '"{name}" klasörü başarıyla oluşturuldu!', { name: created.name }), t('title_success', 'Başarılı'));

                    if (targetNode) {
                        const childrenContainer = targetNode.querySelector('.tree-children');
                        const toggler = targetNode.querySelector('.tree-toggler');
                        if (childrenContainer) {
                            childrenContainer.style.display = 'block';
                            if (toggler && toggler.textContent === '▶') toggler.textContent = '▼';
                        }
                        if (currentContextRefreshFunc) {
                            await currentContextRefreshFunc(targetNode, targetID);
                        }
                    }
                } catch (err) {
                    showAppAlert(`${t('drv_folder_create_failed', 'Klasör oluşturulurken hata oluştu')}: ${err}`, t('title_error', 'Hata'));
                    logAction('ERROR', tf('log_ui_drivetreecontextmenu_02', 'Yeni klasör oluşturulamadı: {p0}', { p0: err }));
                }
            }
        });
    }

    if (ctxDriveRenameFolder) {
        ctxDriveRenameFolder.addEventListener('click', async (e) => {
            e.stopPropagation();
            hideDriveContextMenu();
            const folderID = currentContextDriveFolderID;
            const currentName = currentContextDriveFolderName;
            const targetNode = currentContextDriveNode;

            if (!folderID || folderID === 'root' || folderID === '__shared_with_me__') {
                showAppAlert(
                    folderID === '__shared_with_me__'
                        ? t('shared_with_me_read_only_root', "'Benimle Paylaşılanlar' sanal kökü üzerinde bu işlem yapılamaz.")
                        : t('drv_root_no_rename', 'Kök klasör yeniden adlandırılamaz.'),
                    t('dialog_warning', 'Uyarı')
                );
                return;
            }

            const newName = await showAppPrompt(
                tf('drv_rename_prompt', '"{name}" için yeni ismi girin:', { name: currentName }),
                currentName,
                t('drv_rename_title', '✏️ Drive Klasörünü Yeniden Adlandır')
            );

            if (newName && newName.trim() && newName.trim() !== currentName) {
                try {
                    logAction('INFO', tf('log_ui_drivetreecontextmenu_03', 'Drive Klasörü yeniden adlandırılıyor: "{p0}" -> "{p1}"...', { p0: currentName, p1: newName.trim() }));
                    await RenameDriveFolder(folderID, newName.trim());
                    showAppAlert(tf('drv_folder_renamed', 'Klasör başarıyla "{name}" olarak yeniden adlandırıldı!', { name: newName.trim() }), t('title_success', 'Başarılı'));

                    if (targetNode) {
                        targetNode.dataset.name = newName.trim();
                        const label = targetNode.querySelector('.tree-label');
                        if (label) {
                            label.title = newName.trim();
                            label.textContent = `📁 ${newName.trim()}`;
                        }

                        if (uploadTargetDriveIDInput && uploadTargetDriveIDInput.value === folderID && typeof getTargetTreeNodeFullPath === 'function') {
                            const fullDrivePath = getTargetTreeNodeFullPath(targetNode);
                            state.uploadTargetDriveName = fullDrivePath;
                            if (uploadTargetDriveInput) {
                                uploadTargetDriveInput.value = state.uploadTargetDriveName;
                                uploadTargetDriveInput.title = state.uploadTargetDriveName;
                            }
                        }
                    }
                } catch (err) {
                    showAppAlert(`${t('drv_folder_rename_failed', 'Klasör yeniden adlandırılırken hata oluştu')}: ${err}`, t('title_error', 'Hata'));
                    logAction('ERROR', tf('log_ui_drivetreecontextmenu_04', 'Klasör yeniden adlandırılamadı: {p0}', { p0: err }));
                }
            }
        });
    }

    const shareItemForContextFolder = () => [{
        path: `id:${currentContextDriveFolderID}`,
        name: currentContextDriveFolderName || '',
        is_dir: true
    }];
    document.getElementById('ctx-drive-share')?.addEventListener('click', (e) => {
        e.stopPropagation();
        hideDriveContextMenu();
        if (!currentContextDriveFolderID || currentContextDriveFolderID === 'root' || currentContextDriveFolderID === '__shared_with_me__') return;
        openShareDialog('gdrive', shareItemForContextFolder());
    });
    document.getElementById('ctx-drive-copy-link')?.addEventListener('click', (e) => {
        e.stopPropagation();
        hideDriveContextMenu();
        if (!currentContextDriveFolderID || currentContextDriveFolderID === 'root' || currentContextDriveFolderID === '__shared_with_me__') return;
        copyShareLinks('gdrive', shareItemForContextFolder());
    });

    const ctxDriveProperties = document.getElementById('ctx-drive-properties');

    if (ctxDriveProperties) {
        ctxDriveProperties.addEventListener('click', (e) => {
            e.stopPropagation();
            hideDriveContextMenu();
            const targetID = currentContextDriveFolderID || 'root';
            openPropertiesModal('gdrive', [targetID]);
        });
    }

    // Dismiss context menu on click/mousedown anywhere outside the menu
    window.addEventListener('mousedown', (e) => {
        if (Date.now() - lastDriveContextMenuOpenTime < 150) return;
        if (driveFolderContextMenu && driveFolderContextMenu.style.display !== 'none') {
            if (!driveFolderContextMenu.contains(e.target)) {
                hideDriveContextMenu();
            }
        }
    }, true);

    // Dismiss context menu on Escape key
    window.addEventListener('keydown', (e) => {
        if (e.key === 'Escape') {
            hideDriveContextMenu();
        }
    });

    // Alt + Enter on Google Drive Tree (when active tab is not ncommander)
    window.addEventListener('keydown', (e) => {
        if (e.altKey && (e.key === 'Enter' || e.code === 'Enter' || e.keyCode === 13)) {
            if (state.activeTab !== 'ncommander') {
                const targetID = currentContextDriveFolderID || state.lastActiveDriveFolderID || 'root';
                e.preventDefault();
                e.stopPropagation();
                hideDriveContextMenu();
                openPropertiesModal('gdrive', [targetID]);
            }
        }
    });

    // Dismiss context menu on scroll inside tree containers
    window.addEventListener('scroll', () => {
        if (Date.now() - lastDriveContextMenuOpenTime < 150) return;
        hideDriveContextMenu();
    }, true);
}
