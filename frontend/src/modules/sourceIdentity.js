// Shared source/provider identity helpers for NCommander, Compare and Settings.
// Provider glyphs are from Simple Icons (CC0); the marks themselves remain the
// property of their respective owners.

const GDRIVE_SVG = '<svg class="provider-svg" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M12.01 1.485c-2.082 0-3.754.02-3.743.047.01.02 1.708 3.001 3.774 6.62l3.76 6.574h3.76c2.081 0 3.753-.02 3.742-.047-.005-.02-1.708-3.001-3.775-6.62l-3.76-6.574zm-4.76 1.73a789.828 789.861 0 0 0-3.63 6.319L0 15.868l1.89 3.298 1.885 3.297 3.62-6.335 3.618-6.33-1.88-3.287C8.1 4.704 7.255 3.22 7.25 3.214zm2.259 12.653-.203.348c-.114.198-.96 1.672-1.88 3.287a423.93 423.948 0 0 1-1.698 2.97c-.01.026 3.24.042 7.222.042h7.244l1.796-3.157c.992-1.734 1.85-3.23 1.906-3.323l.104-.167h-7.249z"/></svg>';
const DROPBOX_SVG = '<svg class="provider-svg" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M6 1.807L0 5.629l6 3.822 6.001-3.822L6 1.807zM18 1.807l-6 3.822 6 3.822 6-3.822-6-3.822zM0 13.274l6 3.822 6.001-3.822L6 9.452l-6 3.822zM18 9.452l-6 3.822 6 3.822 6-3.822-6-3.822zM6 18.371l6.001 3.822 6-3.822-6-3.822L6 18.371z"/></svg>';

const PROVIDERS = {
    local: {
        id: 'local',
        name: 'Yerel Disk',
        iconHtml: '<span class="provider-emoji" aria-hidden="true">💻</span>',
        color: '#64748b'
    },
    gdrive: {
        id: 'gdrive',
        name: 'Google Drive',
        iconHtml: GDRIVE_SVG,
        color: '#4285F4'
    },
    dropbox: {
        id: 'dropbox',
        name: 'Dropbox',
        iconHtml: DROPBOX_SVG,
        color: '#0061FF'
    },
    ftp: {
        id: 'ftp',
        name: 'FTP',
        iconHtml: '<span class="provider-emoji" aria-hidden="true">🌐</span>',
        color: '#64748b'
    },
    sftp: {
        id: 'sftp',
        name: 'SFTP',
        iconHtml: '<span class="provider-emoji" aria-hidden="true">🔐</span>',
        color: '#64748b'
    },
    ncshare: {
        id: 'ncshare',
        name: 'NCShare',
        iconHtml: '<span class="provider-emoji" aria-hidden="true">🧲</span>',
        color: '#64748b'
    },
    unknown: {
        id: 'unknown',
        name: 'Uzak Kaynak',
        iconHtml: '<span class="provider-emoji" aria-hidden="true">🌐</span>',
        color: '#64748b'
    }
};

export function getProviderIdForSource(sourceKey, remoteProfiles = []) {
    const raw = String(sourceKey || '').trim();
    const lower = raw.toLowerCase();
    if (!raw) return 'unknown';
    if (lower === 'local') return 'local';
    if (lower === 'gdrive' || lower.startsWith('gdrive:')) return 'gdrive';
    if (lower === 'dropbox' || lower.startsWith('dropbox:')) return 'dropbox';
    if (lower === 'gdrive_link' || lower.startsWith('gdrive_link:')) return 'gdrive';
    if (lower === 'ncshare' || lower.startsWith('ncshare:')) return 'ncshare';
    if (lower === 'ftp' || lower.startsWith('ftp:')) return 'ftp';
    if (lower === 'sftp' || lower.startsWith('sftp:')) return 'sftp';
    if (Array.isArray(remoteProfiles)) {
        const profile = remoteProfiles.find(p => p && (p.id === raw || String(p.id || '').toLowerCase() === lower));
        if (profile) {
            const protocol = String(profile.protocol || 'ftp').toLowerCase();
            if (protocol === 'gdrive_link') return 'gdrive';
            if (protocol === 'ncshare' || String(profile.magnet_uri || '').trim().toLowerCase().startsWith('ncshare://')) return 'ncshare';
            if (protocol === 'sftp') return 'sftp';
            return 'ftp';
        }
    }
    return 'unknown';
}

export function getProviderMeta(providerId) {
    return PROVIDERS[providerId] || PROVIDERS.unknown;
}

export function getProviderForSource(sourceKey, remoteProfiles = []) {
    return getProviderMeta(getProviderIdForSource(sourceKey, remoteProfiles));
}

export function providerIconHtml(providerId) {
    return getProviderMeta(providerId).iconHtml;
}

export function isCloudProvider(providerId) {
    return providerId === 'gdrive' || providerId === 'dropbox';
}

// Formats a provider + account label. The select/breadcrumb style uses an em
// dash; job/queue/compare labels use a colon so source → target stays readable.
export function formatCloudSourceLabel(providerId, accountLabel, modeLabel = '', separator = '—') {
    const meta = getProviderMeta(providerId);
    const account = String(accountLabel || '').trim();
    if (!account) return meta.name;
    const sep = separator === ':' ? ': ' : ' — ';
    const mode = String(modeLabel || '').trim();
    return `${meta.name}${sep}${account}${mode ? ` (${mode})` : ''}`;
}
