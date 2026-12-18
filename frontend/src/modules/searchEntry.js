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

// panelTarget is the copy/move target a panel offers: its open folder, or
// null for a local panel with no folder open (the drive list).
function panelTarget(panel) {
    if (!panel || (panel.source === 'local' && !panel.currentPath)) return null;
    const path = panel.currentPath || '/';
    return { kind: panel.source, path, driveFolderId: '', display: path };
}

// searchPathKey compares folder paths: trailing separators ignored; local
// Windows paths (drive letter or "\") compare case-insensitively with "\"
// and "/" alike.
function searchPathKey(kind, p) {
    let s = String(p || '');
    const windows = kind === 'local' && (/^[A-Za-z]:/.test(s) || s.includes('\\'));
    if (windows) s = s.replace(/\\/g, '/').toLowerCase();
    while (s.length > 1 && s.endsWith('/') && !/^[a-z]:\/$/.test(s)) s = s.slice(0, -1);
    if (windows && /^[a-z]:$/.test(s)) s += '/';
    return s;
}

// searchTargetChoices lists both panels as copy/move targets and picks the
// default: the panel opposite the one the results were searched from, or
// the other one when that panel has no folder open.
export function searchTargetChoices(panels, resultsPanelId) {
    const options = ['left', 'right'].map(panel => ({ panel, target: panelTarget(panels && panels[panel]) }));
    const opposite = resultsPanelId === 'right' ? 'left' : 'right';
    const byPanel = Object.fromEntries(options.map(o => [o.panel, o]));
    let defaultPanel = null;
    if (byPanel[opposite].target) defaultPanel = opposite;
    else {
        const other = opposite === 'left' ? 'right' : 'left';
        if (byPanel[other].target) defaultPanel = other;
    }
    return { options, defaultPanel };
}

// inferResultsPanel finds the panel showing the kept search's root folder
// (used after a reload, when the panel the search ran from is unknown).
export function inferResultsPanel(panels, root) {
    if (!root || !root.source_kind) return null;
    for (const id of ['left', 'right']) {
        const p = panels && panels[id];
        if (p && p.source === root.source_kind && p.currentPath
            && searchPathKey(root.source_kind, p.currentPath) === searchPathKey(root.source_kind, root.root_path)) {
            return id;
        }
    }
    return null;
}

// targetIsSearchRoot: the target folder is the kept search's root folder,
// so with the folder tree kept every file is already in place.
export function targetIsSearchRoot(target, root) {
    if (!target || !root || target.kind !== root.source_kind) return false;
    return searchPathKey(target.kind, target.path) === searchPathKey(root.source_kind, root.root_path);
}

// resolveResultsPanel: the panel the kept results were searched from. The
// one remembered at search start wins; after a reload it is the panel
// showing the search folder; failing both, the panel the window was opened
// from.
export function resolveResultsPanel(known, panels, root, openedFrom) {
    if (known === 'left' || known === 'right') return known;
    return inferResultsPanel(panels, root) || (openedFrom === 'right' ? 'right' : 'left');
}
