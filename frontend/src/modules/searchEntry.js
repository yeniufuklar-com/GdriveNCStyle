// Pure helpers of the NCommander search entry points (Alt+F7, toolbar,
// context menu, status pill). DOM-free so the node regression test can
// import them; tabNCommander.js wires them up.

function fallbackTf(key, fallback, vars = {}) {
    return String(fallback).replace(/\{(\w+)\}/g, (m, name) => (
        Object.prototype.hasOwnProperty.call(vars, name) ? String(vars[name]) : m
    ));
}

// Alt+F7 (and only Alt): plain F7 stays "new folder".
export function ncSearchShortcut(e) {
    if (!e) return false;
    const isF7 = e.code === 'F7' || e.key === 'F7';
    return isF7 && !!e.altKey && !e.ctrlKey && !e.metaKey && !e.shiftKey;
}

// Root of a search started from a panel: the right-clicked folder (fromContext
// and entry is a real folder), else the panel's current folder. null when the
// panel shows the local "This PC" list, which is not a folder.
export function searchRootFor(panel, entry, fromContext = false) {
    if (!panel) return null;
    const kind = panel.source || 'local';
    if (fromContext && entry && entry.is_dir && entry.name !== '..' && entry.full_path) {
        return { kind, path: entry.full_path };
    }
    const path = panel.currentPath || '';
    if (kind === 'local' && path === '') return null;
    return { kind, path: path || '/' };
}

// Text of the toolbar pill; '' hides it.
export function searchPillText(status, tfn = fallbackTf) {
    if (!status || status.state === 'cleared') return '';
    const n = status.matched || 0;
    if (status.state === 'running') {
        return tfn('search_pill_running', '🔍 Arama sürüyor… ({n})', { n });
    }
    return tfn('search_pill_done', '🔍 {n} sonuç', { n });
}

// Parent folder and base name of a result path (Windows paths on a local
// source keep their separator; a drive root keeps its trailing "\").
export function parentDirOf(kind, fullPath) {
    const p = String(fullPath || '');
    const win = kind === 'local' && p.includes('\\');
    const sep = win ? '\\' : '/';
    const i = p.lastIndexOf(sep);
    if (i < 0) return { dir: win ? '' : '/', name: p };
    let dir = p.slice(0, i);
    const name = p.slice(i + 1);
    if (win && /^[A-Za-z]:$/.test(dir)) dir += '\\';
    if (!win && dir === '') dir = '/';
    return { dir, name };
}

// searchRootFromView turns the search the backend kept (NCSearchCurrent) into
// a search-window root, so the window can reopen after a page reload. A
// cleared search, or one without a root, gives null.
export function searchRootFromView(view) {
    if (!view || view.state === 'cleared' || !view.root) return null;
    const kind = view.root.source_kind || '';
    const path = view.root.root_path || '';
    if (!kind || !path) return null;
    return { kind, path, display: view.root.display || path };
}

// searchTargetFromPanels gives the copy/move target for a search opened from
// panelId: the folder open in the other panel. A local panel with no folder
// open (the drive list) yields { missing: true, panel } naming that panel,
// so the message can say where to open one.
export function searchTargetFromPanels(panels, panelId) {
    const otherId = panelId === 'right' ? 'left' : 'right';
    const other = panels && panels[otherId];
    if (!other || (other.source === 'local' && !other.currentPath)) {
        return { missing: true, panel: otherId };
    }
    const path = other.currentPath || '/';
    return { kind: other.source, path, driveFolderId: '', display: path };
}
