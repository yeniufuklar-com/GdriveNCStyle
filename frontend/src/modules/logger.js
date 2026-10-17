import { LogFromUI } from '../../wailsjs/go/main/App.js';
import { state } from './state.js';
import { autoSaveConfig } from './settings.js';

export function stripDriveIDsFromMessage(msg) {
    if (!msg) return '';
    let clean = msg
        .replace(/\s*\((?:Folder |Parent |Hedef Drive |Hedef |İndirme |Klasör )?ID:\s*[^)]+\)/gi, '')
        .replace(/,\s*(?:Folder |Parent |Hedef Drive |Hedef |İndirme |Klasör )?ID:\s*['"]?[a-zA-Z0-9_\-]{20,60}['"]?/gi, '')
        .replace(/(?:Hedef|Hedef ID|İndirme ID|Folder ID|Parent ID|Klasör ID):\s*['"]?[a-zA-Z0-9_\-]{20,60}['"]?\s*,?/gi, '')
        .replace(/\(\s*\)/g, '')
        .replace(/\s{2,}/g, ' ')
        .replace(/\s+,/g, ',')
        .trim();
    return clean;
}

export function renderLogToConsole(level, message) {
    const logConsole = document.getElementById('log-console');
    if (!logConsole) return;

    const line = document.createElement('div');
    line.className = `log-line log-${(level || 'info').toLowerCase()}`;
    const timestamp = new Date().toLocaleTimeString();
    const cleanMessage = stripDriveIDsFromMessage(message);
    line.textContent = `[${timestamp}] ${cleanMessage}`;
    logConsole.appendChild(line);
    logConsole.scrollTop = logConsole.scrollHeight;
}

export function logAction(level, message) {
    LogFromUI(level, message).catch(() => {
        renderLogToConsole(level, message);
    });
}

/**
 * Setup 3-way user-friendly log panel resizing:
 * 1. Top splitter drag bar (drag up/down anywhere along the top edge)
 * 2. Quick size buttons (Compact 105px, Expand 260px, Maximize 420px)
 * 3. Double-click on header to toggle between compact and expanded
 */
export function setupLogPanelResize() {
    const logCard = document.getElementById('log-card');
    const resizer = document.getElementById('log-resizer-handle');
    const header = document.getElementById('log-header');
    const btnCompact = document.getElementById('btn-log-compact');
    const btnExpand = document.getElementById('btn-log-expand');
    const btnMaximize = document.getElementById('btn-log-maximize');

    if (!logCard) return;

    const DEFAULT_COMPACT = 105;
    const DEFAULT_EXPAND = 260;
    const DEFAULT_MAX = 420;
    const MIN_HEIGHT = 65;
    const MAX_HEIGHT = 500;

    const configHeight = state.config?.log_height;
    const savedHeight = (typeof configHeight === 'number' && configHeight >= MIN_HEIGHT && configHeight <= MAX_HEIGHT)
        ? configHeight
        : parseInt(localStorage.getItem('gdrive_log_height'), 10);
    if (!isNaN(savedHeight) && savedHeight >= MIN_HEIGHT && savedHeight <= MAX_HEIGHT) {
        logCard.style.height = `${savedHeight}px`;
        state.logHeight = savedHeight;
    }

    const setLogHeight = (height, save = true) => {
        const clamped = Math.max(MIN_HEIGHT, Math.min(MAX_HEIGHT, height));
        logCard.style.height = `${clamped}px`;
        state.logHeight = clamped;
        if (save) {
            if (state.config) state.config.log_height = clamped;
            localStorage.setItem('gdrive_log_height', clamped);
            autoSaveConfig();
        }
    };

    // 1. Top Splitter Drag Handle
    if (resizer) {
        let startY = 0;
        let startHeight = 0;
        let isDragging = false;

        const onMouseMove = (e) => {
            if (!isDragging) return;
            const deltaY = startY - e.clientY; // pulling up increases height
            setLogHeight(startHeight + deltaY, false);
        };

        const onMouseUp = () => {
            if (!isDragging) return;
            isDragging = false;
            logCard.classList.remove('is-dragging');
            resizer.classList.remove('is-dragging');
            document.body.style.cursor = '';
            document.body.style.userSelect = '';
            window.removeEventListener('mousemove', onMouseMove);
            window.removeEventListener('mouseup', onMouseUp);
            const finalHeight = parseInt(logCard.style.height, 10);
            if (!isNaN(finalHeight)) {
                state.logHeight = finalHeight;
                if (state.config) state.config.log_height = finalHeight;
                localStorage.setItem('gdrive_log_height', finalHeight);
                autoSaveConfig();
            }
        };

        resizer.addEventListener('mousedown', (e) => {
            e.preventDefault();
            isDragging = true;
            startY = e.clientY;
            startHeight = logCard.getBoundingClientRect().height;
            logCard.classList.add('is-dragging');
            resizer.classList.add('is-dragging');
            document.body.style.cursor = 'ns-resize';
            document.body.style.userSelect = 'none';
            window.addEventListener('mousemove', onMouseMove);
            window.addEventListener('mouseup', onMouseUp);
        });
    }

    // 2. Quick Size Buttons
    btnCompact?.addEventListener('click', (e) => {
        e.stopPropagation();
        setLogHeight(DEFAULT_COMPACT);
    });

    btnExpand?.addEventListener('click', (e) => {
        e.stopPropagation();
        setLogHeight(DEFAULT_EXPAND);
    });

    btnMaximize?.addEventListener('click', (e) => {
        e.stopPropagation();
        setLogHeight(DEFAULT_MAX);
    });

    // 3. Double-Click on Header to toggle Compact / Expanded
    header?.addEventListener('dblclick', (e) => {
        if (e.target.closest('.btn-log-size')) return;
        const currentH = logCard.getBoundingClientRect().height;
        if (currentH <= 160) {
            setLogHeight(DEFAULT_EXPAND);
        } else {
            setLogHeight(DEFAULT_COMPACT);
        }
    });

    // 4. Copy logs to clipboard
    const btnCopy = document.getElementById('btn-copy-logs');
    btnCopy?.addEventListener('click', (e) => {
        e.stopPropagation();
        const logConsole = document.getElementById('log-console');
        if (!logConsole) return;

        const selection = window.getSelection();
        let textToCopy = '';
        if (selection && selection.toString() && logConsole.contains(selection.anchorNode)) {
            textToCopy = selection.toString();
        } else {
            textToCopy = Array.from(logConsole.querySelectorAll('.log-line'))
                .map(line => line.textContent)
                .join('\n');
        }

        if (textToCopy) {
            navigator.clipboard.writeText(textToCopy).then(() => {
                const origHtml = btnCopy.innerHTML;
                btnCopy.innerHTML = '✅ Kopyalandı';
                setTimeout(() => {
                    btnCopy.innerHTML = origHtml;
                }, 1800);
            }).catch(err => {
                console.error('Copy failed:', err);
            });
        }
    });
}
