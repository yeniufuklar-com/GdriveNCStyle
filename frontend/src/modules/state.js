// Global Shared Application State & Utility Functions

export const APP_VERSION = '3.11.12';

export const state = {
    configuredRootID: 'root',
    downloadSelectedTargets: {}, // id -> { id, name, is_folder, size, mime_type }
    isDownloadRunning: false,
    isUploadRunning: false,
    isGmailRunning: false,
    isDownloadPausedLocally: false,
    isUploadPausedLocally: false,
    isGmailPausedLocally: false,
    uploadLocalPaths: [],
    uploadPathSelections: {}, // path -> { files: count, folders: count }
    uploadItemCustomStates: {}, // rootPath -> { itemPath: boolean | 'partial' }
    uploadItemCustomDefaults: {}, // rootPath -> boolean
    activeInspectPath: '',
    uploadTargetDriveName: 'Google Drive Kök (root)',
    activeTab: 'ncommander',
    visibleTabs: { download: false, upload: false, compare: false, gmail: false },
    downloadTreeLoaded: false,
    isAuthenticated: false,
    currentLang: 'tr',
    translations: {},
    totalFilesToProcess: 0,
    processedFilesCount: 0,
    driveTreeSortOrder: (typeof localStorage !== 'undefined' ? localStorage.getItem('drive_tree_sort_order') : null) || 'name_desc',
    uploadPathMeta: {}, // path -> { is_dir: boolean, size: number, name: string }
    lastActiveDriveFolderID: 'root',
    lastActiveDriveFolderName: 'Google Drive Kök (root)'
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

let _measureCanvas = null;

/**
 * Fits a display name into a given pixel width using middle truncation (...) if needed.
 * If text fits completely, returns text unchanged without any truncation.
 */
export function fitDisplayNameToWidth(text, maxPixelWidth, fontStyle = '12px system-ui, sans-serif') {
    if (!text) return '';
    if (!maxPixelWidth || maxPixelWidth <= 0) return text;
    if (typeof document === 'undefined' || typeof document.createElement !== 'function') {
        return text;
    }

    try {
        if (!_measureCanvas) {
            _measureCanvas = document.createElement('canvas');
        }
        const ctx = _measureCanvas.getContext ? _measureCanvas.getContext('2d') : null;
        if (!ctx || typeof ctx.measureText !== 'function') {
            return text;
        }
        if (fontStyle) ctx.font = fontStyle;

        // Check if full text fits without truncation
        if (ctx.measureText(text).width <= maxPixelWidth) {
            return text;
        }

        const sep = '...';
        const sepWidth = ctx.measureText(sep).width;
        if (sepWidth >= maxPixelWidth) {
            return sep;
        }

        let low = 4;
        let high = text.length - 1;
        let best = formatDisplayName(text, 10);

        while (low <= high) {
            const mid = Math.floor((low + high) / 2);
            const candidate = formatDisplayName(text, mid);
            const w = ctx.measureText(candidate).width;
            if (w <= maxPixelWidth) {
                best = candidate;
                low = mid + 1; // Try longer candidate
            } else {
                high = mid - 1; // Candidate is too wide
            }
        }
        return best;
    } catch (e) {
        return text;
    }
}

/**
 * Sets text on a progress bar current file/folder element.
 * If there is sufficient space in the container, displays the full name.
 * If space is constrained, truncates the filename in the middle with '...'
 * Always sets the title attribute for full hover visibility.
 */
export function setProgressFileText(element, fullText, prefix = '', suffix = '') {
    if (!element) return;
    if (element.classList) element.classList.remove('nc-op-halt-text');
    if (!fullText || fullText === '-') {
        element.textContent = '-';
        element.title = '';
        if (element.dataset) {
            delete element.dataset.rawText;
            delete element.dataset.rawPrefix;
            delete element.dataset.rawSuffix;
        }
        return;
    }

    const cleanFullText = String(fullText);
    const fullCombined = `${prefix ? prefix + ' ' : ''}${cleanFullText}${suffix ? ' ' + suffix : ''}`;

    if (element.dataset) {
        element.dataset.rawText = cleanFullText;
        element.dataset.rawPrefix = prefix || '';
        element.dataset.rawSuffix = suffix || '';
    }
    element.title = fullCombined;

    // Non-browser / Node.js test environment or disconnected element
    if (typeof window === 'undefined' || !element.parentElement) {
        element.textContent = fullCombined;
        return;
    }

    const parent = element.parentElement;
    let availWidth = 0;
    if (parent && parent.clientWidth > 0) {
        let siblingWidth = 0;
        for (const child of parent.children) {
            if (child !== element) {
                siblingWidth += (child.offsetWidth || child.clientWidth || 0);
            }
        }
        availWidth = Math.max(0, parent.clientWidth - siblingWidth - 16);
    }

    let fontStyle = '12px system-ui, sans-serif';
    try {
        const style = window.getComputedStyle(element);
        if (style && style.fontSize && style.fontFamily) {
            fontStyle = `${style.fontWeight || 'normal'} ${style.fontSize} ${style.fontFamily}`;
        }
    } catch (e) {}

    if (availWidth > 40) {
        let prefixSuffixWidth = 0;
        try {
            if (!_measureCanvas) _measureCanvas = document.createElement('canvas');
            const ctx = _measureCanvas.getContext ? _measureCanvas.getContext('2d') : null;
            if (ctx && typeof ctx.measureText === 'function') {
                ctx.font = fontStyle;
                const pfx = prefix ? prefix + ' ' : '';
                const sfx = suffix ? ' ' + suffix : '';
                prefixSuffixWidth = ctx.measureText(pfx + sfx).width;
            }
        } catch (e) {}

        const availForFile = Math.max(20, availWidth - prefixSuffixWidth);
        const fittedFile = fitDisplayNameToWidth(cleanFullText, availForFile, fontStyle);
        const finalText = `${prefix ? prefix + ' ' : ''}${fittedFile}${suffix ? ' ' + suffix : ''}`;
        element.textContent = finalText;
    } else {
        const winWidth = window.innerWidth || 800;
        const estChars = Math.max(35, Math.floor(winWidth / 14));
        const formattedFile = cleanFullText.length > estChars ? formatDisplayName(cleanFullText, estChars) : cleanFullText;
        element.textContent = `${prefix ? prefix + ' ' : ''}${formattedFile}${suffix ? ' ' + suffix : ''}`;
    }
}

// Automatically recalculate all active progress texts on window resize
if (typeof window !== 'undefined') {
    let _resizeTimer = null;
    window.addEventListener('resize', () => {
        clearTimeout(_resizeTimer);
        _resizeTimer = setTimeout(() => {
            const elements = document.querySelectorAll('[data-raw-text]');
            elements.forEach(el => {
                if (el.dataset && el.dataset.rawText) {
                    setProgressFileText(el, el.dataset.rawText, el.dataset.rawPrefix || '', el.dataset.rawSuffix || '');
                }
            });
        }, 100);
    });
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
    const isVirtualItem = (item) => Boolean(item && (item.id === '__shared_with_me__' || item.is_virtual === true));
    copy.sort((a, b) => {
        const aVirtual = isVirtualItem(a);
        const bVirtual = isVirtualItem(b);
        if (aVirtual !== bVirtual) {
            return aVirtual ? -1 : 1;
        }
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
