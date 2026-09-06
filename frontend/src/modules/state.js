// Global Shared Application State & Utility Functions

export const APP_VERSION = '1.2.041';

export const state = {
    configuredRootID: 'root',
    downloadSelectedTargets: {}, // id -> { id, name, is_folder, size, mime_type }
    isDownloadRunning: false,
    isUploadRunning: false,
    isDownloadPausedLocally: false,
    isUploadPausedLocally: false,
    isGmailPausedLocally: false,
    uploadLocalPaths: [],
    uploadPathSelections: {}, // path -> { files: count, folders: count }
    uploadItemCustomStates: {}, // rootPath -> { itemPath: boolean | 'partial' }
    uploadItemCustomDefaults: {}, // rootPath -> boolean
    activeInspectPath: '',
    uploadTargetDriveName: 'Google Drive Kök (root)',
    activeTab: 'download',
    currentLang: 'tr',
    translations: {},
    totalFilesToProcess: 0,
    processedFilesCount: 0,
    driveTreeSortOrder: (typeof localStorage !== 'undefined' ? localStorage.getItem('drive_tree_sort_order') : null) || 'name_desc',
    uploadPathMeta: {} // path -> { is_dir: boolean, size: number, name: string }
};

export function formatDisplayName(name, maxLen = 42) {
    if (!name || name.length <= maxLen) return name;
    if (maxLen <= 5) return name.substring(0, maxLen);
    const sep = '...';
    const remaining = maxLen - sep.length;
    const startLen = Math.ceil(remaining * 0.55);
    const endLen = remaining - startLen;
    return `${name.substring(0, startLen)}${sep}${name.substring(name.length - endLen)}`;
}

export function isChildOf(parentPath, childPath) {
    if (!parentPath || !childPath) return false;
    const p1 = parentPath.replace(/\\/g, '/').replace(/\/$/, '') + '/';
    const p2 = childPath.replace(/\\/g, '/');
    return p2.toLowerCase().startsWith(p1.toLowerCase()) && p2.length > p1.length;
}

export function formatFileSize(bytes) {
    if (!bytes || bytes <= 0) return '0 B';
    const k = 1024;
    const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
    const i = Math.floor(Math.log(bytes) / Math.log(k));
    return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i];
}

export function formatBytesProgress(processedBytes, totalBytes) {
    if (!totalBytes || totalBytes <= 0) return '';
    const proc = Math.max(0, processedBytes || 0);
    const tot = totalBytes;

    const k = 1024;
    if (tot >= k * k * k) { // GB
        const divisor = k * k * k;
        const procGB = (proc / divisor).toFixed(2).replace('.', ',');
        const totGB = (tot / divisor).toFixed(2).replace('.', ',');
        return ` (${procGB} GB / ${totGB} GB)`;
    } else if (tot >= k * k) { // MB
        const divisor = k * k;
        const procMB = (proc / divisor).toFixed(2).replace('.', ',');
        const totMB = (tot / divisor).toFixed(2).replace('.', ',');
        return ` (${procMB} MB / ${totMB} MB)`;
    } else if (tot >= k) { // KB
        const divisor = k;
        const procKB = (proc / divisor).toFixed(2).replace('.', ',');
        const totKB = (tot / divisor).toFixed(2).replace('.', ',');
        return ` (${procKB} KB / ${totKB} KB)`;
    } else { // Bytes
        return ` (${proc} B / ${tot} B)`;
    }
}

export function getFileIconAndExt(name, mimeType = '') {
    const n = (name || '').toLowerCase();
    if (mimeType === 'application/vnd.google-apps.spreadsheet' || n.endsWith('.xlsx') || n.endsWith('.xls') || n.endsWith('.csv')) {
        return { icon: '📊', ext: (n.endsWith('.xlsx') || n.endsWith('.xls') || n.endsWith('.csv')) ? '' : '.xlsx' };
    }
    if (mimeType === 'application/vnd.google-apps.document' || n.endsWith('.docx') || n.endsWith('.doc')) {
        return { icon: '📝', ext: (n.endsWith('.docx') || n.endsWith('.doc')) ? '' : '.docx' };
    }
    if (mimeType === 'application/vnd.google-apps.presentation' || n.endsWith('.pptx') || n.endsWith('.ppt')) {
        return { icon: '📽️', ext: (n.endsWith('.pptx') || n.endsWith('.ppt')) ? '' : '.pptx' };
    }
    if (mimeType === 'application/vnd.google-apps.drawing' || n.endsWith('.png') || n.endsWith('.jpg') || n.endsWith('.jpeg')) {
        return { icon: '🎨', ext: (n.endsWith('.png') || n.endsWith('.jpg') || n.endsWith('.jpeg')) ? '' : '.png' };
    }
    if (n.endsWith('.pdf')) return { icon: '📕', ext: '' };
    if (n.endsWith('.zip') || n.endsWith('.rar') || n.endsWith('.7z')) return { icon: '📦', ext: '' };
    if (n.endsWith('.exe') || n.endsWith('.msi')) return { icon: '⚙️', ext: '' };
    return { icon: '📄', ext: '' };
}

export function sortDriveItems(items, sortOrder = state.driveTreeSortOrder) {
    if (!items || !Array.isArray(items) || items.length === 0) return items || [];
    const copy = [...items];
    copy.sort((a, b) => {
        if (a.is_folder !== b.is_folder) {
            return a.is_folder ? -1 : 1;
        }
        const nameA = a.name || '';
        const nameB = b.name || '';
        if (sortOrder === 'name_asc') {
            return nameA.localeCompare(nameB, undefined, { numeric: true, sensitivity: 'base' });
        } else if (sortOrder === 'name_desc') {
            return nameB.localeCompare(nameA, undefined, { numeric: true, sensitivity: 'base' });
        } else if (sortOrder === 'date_desc') {
            const timeA = a.modified_time ? new Date(a.modified_time).getTime() : 0;
            const timeB = b.modified_time ? new Date(b.modified_time).getTime() : 0;
            if (timeB !== timeA) return timeB - timeA;
            return nameB.localeCompare(nameA, undefined, { numeric: true, sensitivity: 'base' });
        } else if (sortOrder === 'date_asc') {
            const timeA = a.modified_time ? new Date(a.modified_time).getTime() : 0;
            const timeB = b.modified_time ? new Date(b.modified_time).getTime() : 0;
            if (timeA !== timeB) return timeA - timeB;
            return nameA.localeCompare(nameB, undefined, { numeric: true, sensitivity: 'base' });
        }
        return 0;
    });
    return copy;
}

/**
 * Escapes unsafe HTML characters to prevent XSS injection
 * @param {any} str 
 * @returns {string} Safe HTML escaped string
 */
export function escapeHtml(str) {
    if (str === null || str === undefined) return '';
    return String(str).replace(/[&<>"']/g, c => ({
        '&': '&amp;',
        '<': '&lt;',
        '>': '&gt;',
        '"': '&quot;',
        "'": '&#39;'
    }[c]));
}
