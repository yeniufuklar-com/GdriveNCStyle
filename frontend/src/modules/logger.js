import { LogFromUI } from '../../wailsjs/go/main/App.js';

export function stripDriveIDsFromMessage(msg) {
    if (!msg) return '';
    let clean = msg
        .replace(/\s*\((?:Folder |Parent |Hedef Drive |Hedef |İndirme )?ID:\s*[^)]+\)/gi, '')
        .replace(/(?:Hedef|Hedef ID|İndirme ID):\s*['"]?[a-zA-Z0-9_\-]{20,50}['"]?\s*,?/gi, '')
        .replace(/\b[a-zA-Z0-9_\-]{25,50}\b/g, '')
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
