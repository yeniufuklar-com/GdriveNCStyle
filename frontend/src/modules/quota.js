// frontend/src/modules/quota.js
// WP4: Drive quota pre-flight warning, paused (PAUSED_QUOTA) job status text
// and their small formatting helpers. Shared by the NCommander and upload
// tabs. Every function returns plain text (callers use textContent /
// showAppConfirm, never innerHTML).

import { t } from './i18n.js';

/** Human-readable bytes; anything that is not a finite number is 0. */
export function formatQuotaBytes(bytes) {
    const n = Number(bytes);
    if (!Number.isFinite(n) || n <= 0) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];
    const i = Math.min(units.length - 1, Math.floor(Math.log(n) / Math.log(1024)));
    return parseFloat((n / Math.pow(1024, i)).toFixed(1)) + ' ' + units[i];
}

/** Local date/time of an RFC3339 string; '' when missing or invalid. */
export function formatQuotaTime(iso) {
    if (!iso) return '';
    const d = new Date(String(iso));
    if (Number.isNaN(d.getTime())) return '';
    try {
        return d.toLocaleString([], { day: '2-digit', month: '2-digit', year: 'numeric', hour: '2-digit', minute: '2-digit' });
    } catch (_) {
        return d.toISOString();
    }
}

/**
 * Estimated size of a selection: files are summed from the panel entries; a
 * selected folder (or an entry without a known size) makes the total unknown
 * (the backend then never warns about the total; the in-job guard stops the
 * job before the Drive is full).
 */
export function estimateSelectionBytes(selected, panelEntries) {
    const sizes = new Map();
    (Array.isArray(panelEntries) ? panelEntries : []).forEach(e => {
        if (e && typeof e.full_path === 'string') sizes.set(e.full_path, e);
        if (e && e.drive_id) sizes.set(`id:${e.drive_id}`, e);
    });
    let bytes = 0;
    let known = true;
    (Array.isArray(selected) ? selected : []).forEach(s => {
        if (!s || s.is_dir) {
            known = false;
            return;
        }
        const entry = sizes.get(s.drive_id ? `id:${s.drive_id}` : s.path);
        const n = entry ? Number(entry.size) : NaN;
        if (!entry || entry.is_dir || !Number.isFinite(n) || n < 0) {
            known = false;
            return;
        }
        bytes += n;
    });
    return { bytes, known };
}

/** Continue/cancel text for a pre-flight result with warn set ('' otherwise). */
export function quotaPreflightWarning(r) {
    if (!r || !r.warn) return '';
    const lines = [];
    if (r.storage_insufficient) {
        if (r.size_known) {
            lines.push(t('nc_quota_preflight_storage', 'Hedef Google Drive\'da yeterli boş alan yok: boş {free}, gereken yaklaşık {required}. İş, alan dolmadan önce duraklatılacak.')
                .replace('{free}', () => formatQuotaBytes(r.free))
                .replace('{required}', () => formatQuotaBytes(r.required)));
        } else {
            lines.push(t('nc_quota_preflight_full', 'Hedef Google Drive neredeyse dolu (boş {free}). İş, alan dolmadan önce duraklatılacak.')
                .replace('{free}', () => formatQuotaBytes(r.free)));
        }
    }
    if (r.daily_would_exceed) {
        lines.push(t('nc_quota_preflight_daily', 'Bu hesabın son 24 saatteki yüklemesi {used} (günlük yumuşak limit {limit}). Limite ulaşınca iş duraklatılacak ve daha sonra kaldığı yerden devam ettirilebilecek.')
            .replace('{used}', () => formatQuotaBytes(r.daily_used))
            .replace('{limit}', () => formatQuotaBytes(r.daily_limit)));
    }
    lines.push(t('nc_quota_preflight_continue', 'Yine de başlatılsın mı?'));
    return lines.join('\n\n');
}

/** Queue drawer status line of a PAUSED_QUOTA job ('' for other jobs). */
export function formatPausedJobStatus(job) {
    if (!job || job.status !== 'PAUSED_QUOTA') return '';
    const when = formatQuotaTime(job.resume_after);
    if (when) {
        return t('nc_queue_paused_until', '⏸ Kota nedeniyle duraklatıldı — {time} sonrasında devam edilebilir').replace('{time}', () => when);
    }
    return t('nc_queue_paused_full', '⏸ Drive dolu — yer açtıktan sonra elle devam edin');
}
