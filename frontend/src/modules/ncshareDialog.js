// NCommander NCShare UI Module: Folder sharing via magnet link (ncshare://v1/...)
// Strictly CSP compliant: zero inline event handlers, safe DOM APIs (textContent, createElement).

import { showAppAlert, showAppConfirm } from './dialogs.js';
import { t } from './i18n.js';

// Safe wrapper for Wails App methods
const callApp = (method, ...args) => {
    if (typeof window !== 'undefined' && window?.go?.main?.App?.[method]) {
        return window.go.main.App[method](...args);
    }
    return Promise.reject(new Error(`Wails metodu bulunamadı: ${method}`));
};

// ---------------------------------------------------------------------------
// Toast Notification (distinctly named to avoid collision)
// ---------------------------------------------------------------------------
let ncshareToastTimer = null;

export function showNCShareToast(text, warn = false, ms = 2500) {
    if (typeof document === 'undefined') return;
    let el = document.getElementById('nc-share-toast');
    if (!el) {
        el = document.createElement('div');
        el.id = 'nc-share-toast';
        el.setAttribute('role', 'status');
        document.body.appendChild(el);
    }
    el.className = 'nc-share-toast' + (warn ? ' warn' : '');
    el.textContent = text;
    el.style.display = 'block';
    if (ncshareToastTimer) clearTimeout(ncshareToastTimer);
    ncshareToastTimer = setTimeout(() => {
        el.style.display = 'none';
        ncshareToastTimer = null;
    }, ms);
}

// ---------------------------------------------------------------------------
// Clipboard Utility
// ---------------------------------------------------------------------------
export async function copyTextToClipboard(text) {
    try {
        if (navigator?.clipboard?.writeText) {
            await navigator.clipboard.writeText(text);
            return true;
        }
    } catch (_) {
        // Fallback to Wails binding
    }
    try {
        await callApp('NCCopyToClipboard', text);
        return true;
    } catch (err) {
        console.error('[NCShare] Clipboard copy failed:', err);
        return false;
    }
}

// ---------------------------------------------------------------------------
// Module State & Callback Hooks
// ---------------------------------------------------------------------------
let activeMonitorShareID = null;
let activeMonitorPath = null;
let monitorPollTimer = null;
let onSharesChangedCallback = null;

export function setOnSharesChangedCallback(cb) {
    onSharesChangedCallback = cb;
}

// ---------------------------------------------------------------------------
// Share Creation Modal
// ---------------------------------------------------------------------------
export function openNCShareCreateModal(folderPath, folderName) {
    const modal = document.getElementById('nc-ncshare-create-modal');
    if (!modal) return;

    const domainInput = document.getElementById('nc-ncshare-create-domain');
    const pathInput = document.getElementById('nc-ncshare-create-path');
    const nameInput = document.getElementById('nc-ncshare-create-name');
    const permSelect = document.getElementById('nc-ncshare-create-perm');
    const tunnelSelect = document.getElementById('nc-ncshare-create-tunnel');
    const durSelect = document.getElementById('nc-ncshare-create-duration');
    const pinInput = document.getElementById('nc-ncshare-create-pin');
    const speedInput = document.getElementById('nc-ncshare-create-speed');
    const errBox = document.getElementById('nc-ncshare-create-error');

    if (domainInput) {
        domainInput.value = '';
        domainInput.dataset.userEdited = 'false';
        if (!domainInput.dataset.boundInput) {
            domainInput.dataset.boundInput = 'true';
            domainInput.addEventListener('input', () => {
                domainInput.dataset.userEdited = 'true';
            });
        }
        callApp('NCGetDefaultShareDomain').then((defDomain) => {
            if (domainInput && domainInput.dataset.userEdited !== 'true' && !domainInput.value) {
                domainInput.value = String(defDomain || '').trim();
            }
        }).catch(() => { /* fallback handled on backend */ });
    }
    if (pathInput) pathInput.value = folderPath || '';
    if (nameInput) {
        const defaultName = folderName || (folderPath ? folderPath.split(/[/\\]/).filter(Boolean).pop() : '') || 'SharedFolder';
        nameInput.value = defaultName;
    }
    if (permSelect) permSelect.value = 'ro';
    if (tunnelSelect) tunnelSelect.value = 'true';
    if (durSelect) durSelect.value = '0';
    if (pinInput) pinInput.value = '';
    if (speedInput) speedInput.value = '0';
    if (errBox) {
        errBox.textContent = '';
        errBox.style.display = 'none';
    }

    modal.style.display = 'flex';
    if (nameInput) nameInput.focus();
}

export function closeNCShareCreateModal() {
    const modal = document.getElementById('nc-ncshare-create-modal');
    if (modal) modal.style.display = 'none';
}

// ---------------------------------------------------------------------------
// Web Link (Browser Download Link) Creation Modal
// ---------------------------------------------------------------------------
export function openWebLinkCreateModal(localPath, itemName) {
    const modal = document.getElementById('nc-weblink-create-modal');
    if (!modal) return;

    const pathInput = document.getElementById('nc-weblink-create-path');
    const nameInput = document.getElementById('nc-weblink-create-name');
    const tunnelSelect = document.getElementById('nc-weblink-create-tunnel');
    const expirySelect = document.getElementById('nc-weblink-create-expiry');
    const maxDlSelect = document.getElementById('nc-weblink-create-maxdl');
    const pinInput = document.getElementById('nc-weblink-create-pin');
    const resultBox = document.getElementById('nc-weblink-create-result');
    const urlInput = document.getElementById('nc-weblink-create-url');
    const errBox = document.getElementById('nc-weblink-create-error');
    const submitBtn = document.getElementById('btn-submit-weblink-create');

    if (pathInput) pathInput.value = localPath || '';
    if (nameInput) {
        const defaultName = itemName || (localPath ? localPath.split(/[/\\]/).filter(Boolean).pop() : '') || 'Download';
        nameInput.value = defaultName;
    }
    if (tunnelSelect) tunnelSelect.value = 'true';
    if (expirySelect) expirySelect.value = '1440';
    if (maxDlSelect) maxDlSelect.value = '4';
    if (pinInput) pinInput.value = '';
    if (resultBox) resultBox.style.display = 'none';
    if (urlInput) urlInput.value = '';
    if (errBox) {
        errBox.textContent = '';
        errBox.style.display = 'none';
    }
    if (submitBtn) {
        submitBtn.disabled = false;
        submitBtn.style.display = '';
    }

    modal.style.display = 'flex';
    if (nameInput) nameInput.focus();
}

export function closeWebLinkCreateModal() {
    const modal = document.getElementById('nc-weblink-create-modal');
    if (modal) modal.style.display = 'none';
}

async function submitWebLinkCreate() {
    const pathInput = document.getElementById('nc-weblink-create-path');
    const nameInput = document.getElementById('nc-weblink-create-name');
    const tunnelSelect = document.getElementById('nc-weblink-create-tunnel');
    const expirySelect = document.getElementById('nc-weblink-create-expiry');
    const maxDlSelect = document.getElementById('nc-weblink-create-maxdl');
    const pinInput = document.getElementById('nc-weblink-create-pin');
    const resultBox = document.getElementById('nc-weblink-create-result');
    const urlInput = document.getElementById('nc-weblink-create-url');
    const errBox = document.getElementById('nc-weblink-create-error');
    const submitBtn = document.getElementById('btn-submit-weblink-create');

    const localPath = pathInput ? pathInput.value.trim() : '';
    if (!localPath) {
        if (errBox) {
            errBox.textContent = t('nc_weblink_err_no_path', 'Paylaşılacak yerel dosya veya klasör belirtilmedi.');
            errBox.style.display = 'block';
        }
        return;
    }

    const name = (nameInput && nameInput.value.trim()) || 'Download';
    const enableTunnel = tunnelSelect ? tunnelSelect.value === 'true' : true;
    const expiresInMin = expirySelect ? parseInt(expirySelect.value, 10) : 1440;
    const maxDownloads = maxDlSelect ? parseInt(maxDlSelect.value, 10) : 4;
    const pin = pinInput ? pinInput.value.trim() : '';

    const req = {
        local_path: localPath,
        name: name,
        share_kind: 'weblink',
        permission: 'ro',
        enable_tunnel: enableTunnel,
        persistent: true,
        expires_in_min: Number.isNaN(expiresInMin) ? 1440 : expiresInMin,
        max_downloads: Number.isNaN(maxDownloads) ? 4 : maxDownloads,
        pin: pin,
    };

    const origBtnText = submitBtn ? submitBtn.textContent : '';
    if (submitBtn) {
        submitBtn.disabled = true;
        submitBtn.textContent = '⏳ Oluşturuluyor...';
    }
    if (errBox) errBox.style.display = 'none';

    try {
        const info = await callApp('NCCreateLocalShare', req);
        const webUrl = info?.web_url || '';
        if (webUrl) {
            await copyTextToClipboard(webUrl).catch(() => {});
            if (urlInput) urlInput.value = webUrl;
            if (resultBox) resultBox.style.display = 'flex';
            if (submitBtn) submitBtn.style.display = 'none';
            showNCShareToast(`${t('nc_weblink_copied_toast', '🔗 Tarayıcı İndirme Linki Panoya Kopyalandı')}: ${info.name}`);
        } else {
            showNCShareToast(`${t('nc_share_badge_shared', 'Paylaşımda')}: ${info?.name || name}`);
            closeWebLinkCreateModal();
        }

        updateNCShareGlobalPill();
        if (typeof onSharesChangedCallback === 'function') {
            onSharesChangedCallback();
        }
    } catch (err) {
        if (errBox) {
            errBox.textContent = String(err?.message || err || 'Tarayıcı indirme linki oluşturulurken hata meydana geldi');
            errBox.style.display = 'block';
        }
    } finally {
        if (submitBtn) {
            submitBtn.disabled = false;
            if (origBtnText) submitBtn.textContent = origBtnText;
        }
    }
}

async function submitNCShareCreate() {
    const domainInput = document.getElementById('nc-ncshare-create-domain');
    const pathInput = document.getElementById('nc-ncshare-create-path');
    const nameInput = document.getElementById('nc-ncshare-create-name');
    const permSelect = document.getElementById('nc-ncshare-create-perm');
    const tunnelSelect = document.getElementById('nc-ncshare-create-tunnel');
    const durSelect = document.getElementById('nc-ncshare-create-duration');
    const pinInput = document.getElementById('nc-ncshare-create-pin');
    const speedInput = document.getElementById('nc-ncshare-create-speed');
    const errBox = document.getElementById('nc-ncshare-create-error');
    const submitBtn = document.getElementById('btn-submit-ncshare-create');

    const localPath = pathInput ? pathInput.value.trim() : '';
    if (!localPath) {
        if (errBox) {
            errBox.textContent = 'Paylaşılacak yerel klasör belirtilmedi.';
            errBox.style.display = 'block';
        }
        return;
    }

    const name = (nameInput && nameInput.value.trim()) || 'SharedFolder';
    const hostName = domainInput ? domainInput.value.trim() : '';
    const permission = (permSelect && permSelect.value) || 'ro';
    const enableTunnel = tunnelSelect ? tunnelSelect.value === 'true' : true;
    const durVal = durSelect ? parseInt(durSelect.value, 10) : 0;
    const persistent = durVal === 0;
    const pin = pinInput ? pinInput.value.trim() : '';
    const maxUploadMB = speedInput ? parseInt(speedInput.value, 10) || 0 : 0;

    const req = {
        local_path: localPath,
        name: name,
        host_name: hostName,
        permission: permission,
        enable_tunnel: enableTunnel,
        persistent: persistent,
        pin: pin,
        max_upload_mb: maxUploadMB,
    };

    if (durVal > 0) {
        const expireTime = new Date(Date.now() + durVal * 1000).toISOString();
        req.expires_at = expireTime;
    }

    const origBtnText = submitBtn ? submitBtn.textContent : '';
    if (submitBtn) {
        submitBtn.disabled = true;
        submitBtn.textContent = '⏳ Oluşturuluyor...';
    }
    if (errBox) errBox.style.display = 'none';

    try {
        const info = await callApp('NCCreateLocalShare', req);
        closeNCShareCreateModal();

        if (info?.magnet_uri) {
            await copyTextToClipboard(info.magnet_uri).catch(() => {});
            showNCShareToast(`${t('nc_ctx_ncshare_copy', '📋 Magnet Bağlantısı Panoya Kopyalandı')}: ${info.name}`);
            // Open the monitor modal so the user can also see/copy the generated magnet link directly
            await openNCShareMonitorModal(info.share_id || localPath);
        } else {
            showNCShareToast(`${t('nc_share_badge_shared', 'Paylaşımda')}: ${info.name}`);
        }

        updateNCShareGlobalPill();
        if (typeof onSharesChangedCallback === 'function') {
            onSharesChangedCallback();
        }
    } catch (err) {
        if (errBox) {
            errBox.textContent = String(err?.message || err || 'Paylaşım oluşturulurken hata meydana geldi');
            errBox.style.display = 'block';
        }
    } finally {
        if (submitBtn) {
            submitBtn.disabled = false;
            if (origBtnText) submitBtn.textContent = origBtnText;
        }
    }
}

// ---------------------------------------------------------------------------
// Share Live Monitor & Guest Manager Modal
// ---------------------------------------------------------------------------
export async function openNCShareMonitorModal(shareIdOrPath) {
    const modal = document.getElementById('nc-ncshare-monitor-modal');
    if (!modal) return;

    activeMonitorShareID = shareIdOrPath || null;
    activeMonitorPath = null;
    modal.style.display = 'flex';

    // Set default tab to guests
    switchMonitorTab('guests');

    await refreshNCShareMonitor();

    if (monitorPollTimer) clearInterval(monitorPollTimer);
    monitorPollTimer = setInterval(refreshNCShareMonitor, 2000);
}

export function closeNCShareMonitorModal() {
    const modal = document.getElementById('nc-ncshare-monitor-modal');
    if (modal) modal.style.display = 'none';

    if (monitorPollTimer) {
        clearInterval(monitorPollTimer);
        monitorPollTimer = null;
    }
    activeMonitorShareID = null;
    activeMonitorPath = null;
}

function switchMonitorTab(tabName) {
    const tabGuests = document.getElementById('btn-ncshare-tab-guests');
    const tabActivity = document.getElementById('btn-ncshare-tab-activity');
    const viewGuests = document.getElementById('nc-ncshare-view-guests');
    const viewActivity = document.getElementById('nc-ncshare-view-activity');

    if (tabName === 'guests') {
        if (tabGuests) tabGuests.classList.add('active');
        if (tabActivity) tabActivity.classList.remove('active');
        if (viewGuests) viewGuests.style.display = 'block';
        if (viewActivity) viewActivity.style.display = 'none';
    } else {
        if (tabGuests) tabGuests.classList.remove('active');
        if (tabActivity) tabActivity.classList.add('active');
        if (viewGuests) viewGuests.style.display = 'none';
        if (viewActivity) viewActivity.style.display = 'block';
    }
}

async function renderMonitorShareSwitcher(currentShareID) {
    const switcher = document.getElementById('nc-ncshare-monitor-switcher');
    if (!switcher) return;

    const shares = await callApp('NCGetLocalShares').catch(() => []);
    if (!Array.isArray(shares) || shares.length <= 1) {
        switcher.style.display = 'none';
        switcher.innerHTML = '';
        return;
    }

    switcher.innerHTML = '';
    shares.forEach((s) => {
        const btn = document.createElement('button');
        btn.type = 'button';
        const isActive = s.share_id === currentShareID;
        btn.className = isActive ? 'btn btn-sm btn-primary' : 'btn btn-sm btn-outline';
        btn.style.cssText = 'font-size: 11.5px; padding: 4px 10px; display: inline-flex; align-items: center; gap: 5px;';
        if (s.share_kind === 'weblink') {
            const dlCount = s.download_count || 0;
            const dlStatus = s.max_downloads > 0 ? `${dlCount}/${s.max_downloads}` : `${dlCount}/∞`;
            const itemIcon = s.is_file ? '📄' : '📁';
            btn.textContent = `🔗 ${itemIcon} ${s.name || s.local_path} (${dlStatus})`;
        } else {
            const online = s.active_guests || 0;
            btn.textContent = `📁 ${s.name || s.local_path} (${online > 0 ? `🟢 ${online}` : '🧲'})`;
        }
        btn.title = s.local_path || '';
        btn.addEventListener('click', () => {
            activeMonitorShareID = s.share_id;
            activeMonitorPath = s.local_path || '';
            refreshNCShareMonitor();
        });
        switcher.appendChild(btn);
    });
    switcher.style.display = 'flex';
}

function formatMonitorRemainingTime(expiresAtStr) {
    if (!expiresAtStr) return t('nc_weblink_exp_unlimited', 'Süresiz');
    const expMs = Date.parse(expiresAtStr);
    if (Number.isNaN(expMs)) return '-';
    const diffSec = Math.floor((expMs - Date.now()) / 1000);
    if (diffSec <= 0) return t('nc_weblink_expired_short', 'Süresi Doldu');
    const hrs = Math.floor(diffSec / 3600);
    const mins = Math.floor((diffSec % 3600) / 60);
    if (hrs >= 24) {
        const days = Math.floor(hrs / 24);
        return `${days}g ${hrs % 24}s`;
    }
    if (hrs > 0) return `${hrs}s ${mins}dk`;
    return `${Math.max(1, mins)}dk`;
}

async function refreshNCShareMonitor(allowFallback = true) {
    if (!activeMonitorShareID) return;

    try {
        const [status] = await Promise.all([
            callApp('NCGetLocalShareStatus', activeMonitorShareID),
            renderMonitorShareSwitcher(activeMonitorShareID)
        ]);
        if (!status || !status.share_info) {
            if (allowFallback) {
                const remaining = await callApp('NCGetLocalShares').catch(() => []);
                if (Array.isArray(remaining) && remaining.length > 0) {
                    activeMonitorShareID = remaining[0].share_id;
                    activeMonitorPath = remaining[0].local_path || '';
                    return refreshNCShareMonitor(false);
                }
            }
            closeNCShareMonitorModal();
            updateNCShareGlobalPill();
            return;
        }

        const info = status.share_info;
        activeMonitorShareID = info.share_id;
        activeMonitorPath = info.local_path;

        // Header info
        const titleEl = document.getElementById('nc-ncshare-monitor-title');
        const badgeEl = document.getElementById('nc-ncshare-monitor-badge');
        const pathEl = document.getElementById('nc-ncshare-monitor-path');
        const iconEl = document.getElementById('nc-ncshare-monitor-icon');
        const metaEl = document.getElementById('nc-ncshare-monitor-meta');
        const copyBtnEl = document.getElementById('btn-ncshare-monitor-copy-magnet');

        const isWebLink = info.share_kind === 'weblink';
        if (titleEl) {
            titleEl.textContent = isWebLink
                ? `🔗 ${info.name || 'Web Link'} [Web Link]`
                : `📡 ${info.name || 'Paylaşım'} [${String(info.permission || 'ro').toUpperCase()}]`;
        }
        if (badgeEl) {
            if (isWebLink) {
                const dlCount = info.download_count || 0;
                const exhausted = info.max_downloads > 0 && dlCount >= info.max_downloads;
                badgeEl.className = exhausted ? 'nc-share-badge' : 'nc-share-badge online';
                badgeEl.textContent = exhausted
                    ? `⛔ ${t('nc_weblink_limit_reached', 'Limit Doldu')}`
                    : `🔗 ${t('nc_weblink_active_badge', 'Web Link Aktif')}`;
            } else {
                const hasGuests = (info.active_guests || 0) > 0;
                badgeEl.className = hasGuests ? 'nc-share-badge online' : 'nc-share-badge idle';
                badgeEl.textContent = hasGuests
                    ? `🌐 ${info.active_guests} ${t('nc_share_active_users', 'Canlı')}`
                    : `📡 ${t('nc_share_badge_shared', 'Paylaşımda')}`;
            }
        }
        if (iconEl) {
            iconEl.textContent = (isWebLink && info.is_file) ? '📄' : '📁';
        }
        if (pathEl) {
            pathEl.textContent = info.local_path || '-';
        }
        if (metaEl) {
            if (isWebLink) {
                const dlCount = info.download_count || 0;
                const dlLabel = info.max_downloads > 0
                    ? `${dlCount} / ${info.max_downloads}`
                    : `${dlCount} / ∞`;
                const remLabel = formatMonitorRemainingTime(info.expires_at);
                metaEl.textContent = `⬇️ ${t('nc_weblink_downloads_short', 'İndirme')}: ${dlLabel}   •   ⏳ ${t('nc_weblink_remaining_short', 'Kalan')}: ${remLabel}${info.has_pin ? '   •   🔒 PIN' : ''}`;
                metaEl.style.display = 'flex';
            } else {
                metaEl.textContent = '';
                metaEl.style.display = 'none';
            }
        }
        if (copyBtnEl) {
            copyBtnEl.textContent = isWebLink
                ? t('nc_weblink_copy_link', '📋 Tarayıcı Linkini Kopyala')
                : t('nc_ctx_ncshare_copy', '📋 Magnet Bağlantısını Kopyala');
        }

        // Render Online Guests Table
        renderGuestsTable(info.share_id, status.sessions || []);

        // Render Activity Table
        renderActivityTable(status.recent_events || []);
    } catch (err) {
        if (allowFallback) {
            const remaining = await callApp('NCGetLocalShares').catch(() => []);
            if (Array.isArray(remaining) && remaining.length > 0) {
                activeMonitorShareID = remaining[0].share_id;
                activeMonitorPath = remaining[0].local_path || '';
                return refreshNCShareMonitor(false);
            }
            closeNCShareMonitorModal();
            updateNCShareGlobalPill();
            return;
        }
        console.error('[NCShare] Monitor refresh error:', err);
    }
}

function renderGuestsTable(shareID, sessions) {
    const tbody = document.getElementById('nc-ncshare-guests-tbody');
    const noGuestsEl = document.getElementById('nc-ncshare-no-guests');
    if (!tbody) return;

    while (tbody.firstChild) tbody.removeChild(tbody.firstChild);

    if (!sessions || sessions.length === 0) {
        if (noGuestsEl) noGuestsEl.style.display = 'block';
        return;
    }

    if (noGuestsEl) noGuestsEl.style.display = 'none';

    sessions.forEach((s) => {
        const tr = document.createElement('tr');

        const tdGuest = document.createElement('td');
        tdGuest.textContent = s.client_name || s.client_id || 'Misafir';

        const tdIP = document.createElement('td');
        tdIP.textContent = s.remote_ip || '-';

        const tdPath = document.createElement('td');
        tdPath.textContent = s.current_path || '/';

        const tdAction = document.createElement('td');
        tdAction.textContent = s.current_action || '-';

        const tdBtn = document.createElement('td');
        tdBtn.style.textAlign = 'right';

        const kickBtn = document.createElement('button');
        kickBtn.type = 'button';
        kickBtn.className = 'btn btn-sm btn-danger';
        kickBtn.textContent = t('nc_share_btn_kick', 'Bağlantıyı Kes (Kick)');
        kickBtn.addEventListener('click', async () => {
            const guestName = s.client_name || s.client_id || 'Misafir';
            const confirmMsg = t('nc_share_kick_confirm', "'{name}' misafirinin bağlantısını kesmek istediğinize emin misiniz?").replace('{name}', guestName);
            const confirmed = await showAppConfirm(confirmMsg, t('nc_share_btn_kick', 'Bağlantıyı Kes'));
            if (!confirmed) return;

            try {
                await callApp('NCKickShareSession', shareID, s.session_id);
                showNCShareToast(`Misafir bağlantısı kesildi: ${guestName}`);
                refreshNCShareMonitor();
            } catch (err) {
                showNCShareToast(`Hata: ${err?.message || err}`, true);
            }
        });

        tdBtn.appendChild(kickBtn);

        tr.appendChild(tdGuest);
        tr.appendChild(tdIP);
        tr.appendChild(tdPath);
        tr.appendChild(tdAction);
        tr.appendChild(tdBtn);

        tbody.appendChild(tr);
    });
}

function renderActivityTable(events) {
    const tbody = document.getElementById('nc-ncshare-activity-tbody');
    const noActEl = document.getElementById('nc-ncshare-no-activity');
    if (!tbody) return;

    while (tbody.firstChild) tbody.removeChild(tbody.firstChild);

    if (!events || events.length === 0) {
        if (noActEl) noActEl.style.display = 'block';
        return;
    }

    if (noActEl) noActEl.style.display = 'none';

    events.forEach((ev) => {
        const tr = document.createElement('tr');

        const tdTime = document.createElement('td');
        const dt = ev.timestamp ? new Date(ev.timestamp) : new Date();
        tdTime.textContent = dt.toLocaleTimeString();

        const tdGuest = document.createElement('td');
        tdGuest.textContent = ev.client_name || ev.client_id || ev.remote_ip || '-';

        const tdAction = document.createElement('td');
        tdAction.textContent = ev.action || '-';

        const tdPath = document.createElement('td');
        tdPath.textContent = ev.path || ev.target_path || '-';

        const tdSize = document.createElement('td');
        tdSize.style.textAlign = 'right';
        const transferSize = ev.bytes_transferred || ev.bytes_xfer || ev.size || 0;
        if (transferSize > 0) {
            tdSize.textContent = formatBytes(transferSize);
        } else {
            tdSize.textContent = '-';
        }

        tr.appendChild(tdTime);
        tr.appendChild(tdGuest);
        tr.appendChild(tdAction);
        tr.appendChild(tdPath);
        tr.appendChild(tdSize);

        tbody.appendChild(tr);
    });
}

function formatBytes(bytes) {
    if (!bytes || bytes <= 0) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB', 'TB'];
    const i = Math.floor(Math.log(bytes) / Math.log(1024));
    return (bytes / Math.pow(1024, i)).toFixed(1) + ' ' + units[i];
}

// ---------------------------------------------------------------------------
// Share Actions (Copy, Stop, StopAll)
// ---------------------------------------------------------------------------
export async function copyNCShareMagnet(folderPathOrShareID) {
    try {
        const shares = await callApp('NCGetLocalShares').catch(() => []);
        let targetShare = null;

        if (shares && shares.length > 0) {
            targetShare = shares.find((s) => s.share_id === folderPathOrShareID || s.local_path === folderPathOrShareID);
        }

        if (!targetShare && folderPathOrShareID) {
            const status = await callApp('NCGetLocalShareStatus', folderPathOrShareID).catch(() => null);
            if (status && status.share_info) {
                targetShare = status.share_info;
            }
        }

        if (targetShare?.share_kind === 'weblink' && targetShare?.web_url) {
            await copyTextToClipboard(targetShare.web_url);
            showNCShareToast(`${t('nc_weblink_copied_toast', '🔗 Tarayıcı İndirme Linki Panoya Kopyalandı')}: ${targetShare.name}`);
        } else if (targetShare?.magnet_uri) {
            await copyTextToClipboard(targetShare.magnet_uri);
            showNCShareToast(`${t('nc_ctx_ncshare_copy', '📋 Magnet Bağlantısını Kopyala')}: ${targetShare.name}`);
        } else {
            showNCShareToast('Aktif paylaşım bağlantısı bulunamadı.', true);
        }
    } catch (err) {
        showNCShareToast(`Magnet kopyalanamadı: ${err?.message || err}`, true);
    }
}

function setMonitorStopButtonsBusy(activeBtnId, busyText) {
    const stopBtn = document.getElementById('btn-ncshare-monitor-stop');
    const stopAllBtn = document.getElementById('btn-ncshare-monitor-stop-all');
    const origStopText = stopBtn ? stopBtn.textContent : '';
    const origStopAllText = stopAllBtn ? stopAllBtn.textContent : '';
    if (stopBtn) stopBtn.disabled = true;
    if (stopAllBtn) stopAllBtn.disabled = true;
    const targetBtn = activeBtnId === 'all' ? stopAllBtn : stopBtn;
    if (targetBtn && busyText) targetBtn.textContent = busyText;
    return () => {
        if (stopBtn) {
            stopBtn.disabled = false;
            if (origStopText) stopBtn.textContent = origStopText;
        }
        if (stopAllBtn) {
            stopAllBtn.disabled = false;
            if (origStopAllText) stopAllBtn.textContent = origStopAllText;
        }
    };
}

export async function stopNCShare(shareID) {
    const confirmMsg = t('nc_share_stop_confirm', 'Bu klasörün paylaşımını durdurmak istediğinize emin misiniz? Bağlı kullanıcıların erişimi kesilecektir.');
    const confirmed = await showAppConfirm(confirmMsg, t('nc_ctx_ncshare_stop', '🛑 Paylaşımı Durdur'));
    if (!confirmed) return;

    if (monitorPollTimer) {
        clearInterval(monitorPollTimer);
        monitorPollTimer = null;
    }
    const restoreBtns = setMonitorStopButtonsBusy('one', '⏳ Durduruluyor...');

    try {
        await callApp('NCStopLocalShare', shareID);
        const modal = document.getElementById('nc-ncshare-monitor-modal');
        const isModalOpen = Boolean(modal && modal.style.display && modal.style.display !== 'none');
        const remaining = await callApp('NCGetLocalShares').catch(() => []);
        if (isModalOpen && Array.isArray(remaining) && remaining.length > 0) {
            activeMonitorShareID = remaining[0].share_id;
            activeMonitorPath = remaining[0].local_path || '';
            await refreshNCShareMonitor(false);
            monitorPollTimer = setInterval(refreshNCShareMonitor, 2000);
        } else {
            closeNCShareMonitorModal();
        }
        await updateNCShareGlobalPill();
        showNCShareToast(t('nc_ctx_ncshare_stop', '🛑 Paylaşımı Durdur'));

        if (typeof onSharesChangedCallback === 'function') {
            onSharesChangedCallback();
        }
    } catch (err) {
        const modal = document.getElementById('nc-ncshare-monitor-modal');
        if (modal && modal.style.display && modal.style.display !== 'none' && activeMonitorShareID) {
            monitorPollTimer = setInterval(refreshNCShareMonitor, 2000);
        }
        showNCShareToast(`Paylaşım durdurulamadı: ${err?.message || err}`, true);
    } finally {
        restoreBtns();
    }
}

export async function stopAllNCShares() {
    const confirmMsg = t('nc_share_stop_all_confirm', 'Tüm aktif paylaşımları durdurmak istediğinize emin misiniz?');
    const confirmed = await showAppConfirm(confirmMsg, t('nc_share_btn_stop_all', '🛑 Tüm Paylaşımları Durdur'));
    if (!confirmed) return;

    if (monitorPollTimer) {
        clearInterval(monitorPollTimer);
        monitorPollTimer = null;
    }
    const restoreBtns = setMonitorStopButtonsBusy('all', '⏳ Durduruluyor...');

    try {
        await callApp('NCStopAllLocalShares');
        closeNCShareMonitorModal();
        await updateNCShareGlobalPill();
        showNCShareToast(t('nc_share_btn_stop_all', '🛑 Tüm Paylaşımları Durdur'));

        if (typeof onSharesChangedCallback === 'function') {
            onSharesChangedCallback();
        }
    } catch (err) {
        const modal = document.getElementById('nc-ncshare-monitor-modal');
        if (modal && modal.style.display && modal.style.display !== 'none' && activeMonitorShareID) {
            monitorPollTimer = setInterval(refreshNCShareMonitor, 2000);
        }
        showNCShareToast(`Paylaşımlar durdurulamadı: ${err?.message || err}`, true);
    } finally {
        restoreBtns();
    }
}

// ---------------------------------------------------------------------------
// Global Status Bar Pill
// ---------------------------------------------------------------------------
export async function updateNCShareGlobalPill() {
    const pill = document.getElementById('nc-share-global-pill');
    const pillText = document.getElementById('nc-share-global-pill-text');
    if (!pill) return;

    try {
        const shares = await callApp('NCGetLocalShares').catch(() => []);
        if (shares && shares.length > 0) {
            let totalOnline = 0;
            shares.forEach((s) => {
                totalOnline += (s.active_guests || 0);
            });

            const template = t('nc_share_global_pill', '📡 {shares} Paylaşım ({online} Online)');
            const text = template.replace('{shares}', String(shares.length)).replace('{online}', String(totalOnline));
            if (pillText) pillText.textContent = text;
            pill.style.display = 'inline-flex';
        } else {
            pill.style.display = 'none';
        }
    } catch (_) {
        pill.style.display = 'none';
    }
}

// ---------------------------------------------------------------------------
// Wails Event Handler
// ---------------------------------------------------------------------------
export function handleNCShareActivityEvent(eventData) {
    updateNCShareGlobalPill();

    // If monitor is open and matches this share, refresh immediately
    const modal = document.getElementById('nc-ncshare-monitor-modal');
    if (modal && modal.style.display !== 'none' && activeMonitorShareID) {
        if (!eventData?.share_id || eventData.share_id === activeMonitorShareID) {
            refreshNCShareMonitor();
        }
    }
}

// ---------------------------------------------------------------------------
// UI Initialization
// ---------------------------------------------------------------------------
export function initNCShareUI() {
    // 1. Create Modal Buttons
    const btnCloseCreate = document.getElementById('btn-close-ncshare-create');
    if (btnCloseCreate) btnCloseCreate.addEventListener('click', closeNCShareCreateModal);

    const btnCancelCreate = document.getElementById('btn-cancel-ncshare-create');
    if (btnCancelCreate) btnCancelCreate.addEventListener('click', closeNCShareCreateModal);

    const btnSubmitCreate = document.getElementById('btn-submit-ncshare-create');
    if (btnSubmitCreate) btnSubmitCreate.addEventListener('click', submitNCShareCreate);

    // 1b. Web Link Create Modal Buttons
    const btnCloseWebLink = document.getElementById('btn-close-weblink-create');
    if (btnCloseWebLink) btnCloseWebLink.addEventListener('click', closeWebLinkCreateModal);

    const btnCancelWebLink = document.getElementById('btn-cancel-weblink-create');
    if (btnCancelWebLink) btnCancelWebLink.addEventListener('click', closeWebLinkCreateModal);

    const btnSubmitWebLink = document.getElementById('btn-submit-weblink-create');
    if (btnSubmitWebLink) btnSubmitWebLink.addEventListener('click', submitWebLinkCreate);

    const btnCopyWebLinkResult = document.getElementById('btn-copy-weblink-result');
    if (btnCopyWebLinkResult) {
        btnCopyWebLinkResult.addEventListener('click', async () => {
            const urlInput = document.getElementById('nc-weblink-create-url');
            if (urlInput && urlInput.value) {
                await copyTextToClipboard(urlInput.value);
                showNCShareToast(t('nc_weblink_copied_toast', '🔗 Tarayıcı İndirme Linki Panoya Kopyalandı'));
            }
        });
    }

    // 2. Monitor Modal Buttons & Tabs
    const btnCloseMonitor = document.getElementById('btn-close-ncshare-monitor');
    if (btnCloseMonitor) btnCloseMonitor.addEventListener('click', closeNCShareMonitorModal);

    const btnFooterCloseMonitor = document.getElementById('btn-ncshare-monitor-close');
    if (btnFooterCloseMonitor) btnFooterCloseMonitor.addEventListener('click', closeNCShareMonitorModal);

    const btnCopyMonitor = document.getElementById('btn-ncshare-monitor-copy-magnet');
    if (btnCopyMonitor) {
        btnCopyMonitor.addEventListener('click', () => {
            if (activeMonitorShareID) copyNCShareMagnet(activeMonitorShareID);
        });
    }

    const btnStopMonitor = document.getElementById('btn-ncshare-monitor-stop');
    if (btnStopMonitor) {
        btnStopMonitor.addEventListener('click', () => {
            if (activeMonitorShareID) stopNCShare(activeMonitorShareID);
        });
    }

    const btnStopAllMonitor = document.getElementById('btn-ncshare-monitor-stop-all');
    if (btnStopAllMonitor) btnStopAllMonitor.addEventListener('click', stopAllNCShares);

    const tabGuests = document.getElementById('btn-ncshare-tab-guests');
    if (tabGuests) tabGuests.addEventListener('click', () => switchMonitorTab('guests'));

    const tabActivity = document.getElementById('btn-ncshare-tab-activity');
    if (tabActivity) tabActivity.addEventListener('click', () => switchMonitorTab('activity'));

    // 3. Global Pill Click
    const pill = document.getElementById('nc-share-global-pill');
    if (pill) {
        pill.addEventListener('click', async () => {
            const shares = await callApp('NCGetLocalShares').catch(() => []);
            if (shares && shares.length > 0) {
                openNCShareMonitorModal(shares[0].share_id);
            }
        });
    }

    // Initial pill status update
    updateNCShareGlobalPill();
}
