// frontend/src/modules/cloudRelayJobs.js
// 24/7 Cloud Relay Server Jobs panel + Supervisor controls + live event listener

import { EventsOn } from '../../wailsjs/runtime/runtime';
import { t } from './i18n.js';
import { escapeHtml, formatBytesProgress } from './state.js';
import { showAppAlert, showAppConfirm } from './dialogs.js';
import { isRelaySupervisorActive, updateSupervisorUI } from './cloudRelaySettings.js';

let modalRefreshTimer = null;

function statusBadgeHTML(status) {
    const map = {
        PENDING: ['#f59e0b', '⏳ PENDING'],
        SCANNING: ['#3b82f6', '🔎 SCANNING'],
        RUNNING: ['#2563eb', '▶️ RUNNING'],
        PAUSED: ['#64748b', '⏸ PAUSED'],
        PAUSED_QUOTA: ['#d97706', '⚠️ QUOTA'],
        COMPLETED: ['#16a34a', '✅ COMPLETED'],
        FAILED: ['#dc2626', '❌ FAILED'],
        CANCELLED: ['#6b7280', '⛔ CANCELLED']
    };
    const [color, label] = map[status] || ['#64748b', escapeHtml(status || '?')];
    return `<span style="background:${color};color:#fff;padding:2px 7px;border-radius:999px;font-size:10.5px;font-weight:600;">${label}</span>`;
}

async function loadClientsIntoFilter() {
    const sel = document.getElementById('relay-jobs-client-filter');
    const supBadge = document.getElementById('relay-jobs-sup-indicator');
    if (!sel) return;
    const isSup = isRelaySupervisorActive();
    if (supBadge) supBadge.style.display = isSup ? 'inline-flex' : 'none';
    if (!isSup) {
        sel.style.display = 'none';
        sel.value = '';
        return;
    }
    sel.style.display = '';
    const prev = sel.value;
    let html = `<option value="">${escapeHtml(t('relay_jobs_filter_own', 'Sadece bu cihaz'))}</option>`;
    html += `<option value="__ALL__">${escapeHtml(t('relay_jobs_filter_all', 'Tüm cihazlar'))}</option>`;
    try {
        const clients = await window.go.main.App.RelayGetClients();
        (clients || []).forEach(c => {
            const label = c.client_name ? `${c.client_name} (${c.client_id.slice(0, 10)})` : c.client_id;
            html += `<option value="${escapeHtml(c.client_id)}">${escapeHtml(label)}</option>`;
        });
    } catch {
        // Ignore; error handled on job fetch.
    }
    sel.innerHTML = html;
    if ([...sel.options].some(o => o.value === prev)) {
        sel.value = prev;
    } else {
        sel.value = '__ALL__';
    }
}

export async function refreshRelayJobsModal() {
    const listEl = document.getElementById('relay-jobs-list');
    const syncEl = document.getElementById('relay-jobs-sync-info');
    const sel = document.getElementById('relay-jobs-client-filter');
    if (!listEl || !window.go?.main?.App?.RelayGetJobs) return;

    const filterVal = sel?.value || '';
    const includeAll = isRelaySupervisorActive() && filterVal !== '';
    const clientFilter = (filterVal && filterVal !== '__ALL__') ? filterVal : '';

    try {
        const [jobs, st] = await Promise.all([
            window.go.main.App.RelayGetJobs(includeAll, clientFilter),
            window.go.main.App.RelayGetSyncStatus ? window.go.main.App.RelayGetSyncStatus() : Promise.resolve(null)
        ]);
        if (syncEl && st) {
            syncEl.textContent = st.connected
                ? `🟢 seq=${st.last_seq ?? 0}`
                : `⚪ ${t('relay_jobs_offline_mirror', 'Yerel önbellek')} (seq=${st.last_seq ?? 0})`;
        }
        if (!jobs || jobs.length === 0) {
            listEl.innerHTML = `<div style="padding:24px;text-align:center;color:var(--text-muted);font-size:13px;">${escapeHtml(t('relay_jobs_empty', 'Gösterilecek bulut aktarım işi yok.'))}</div>`;
            return;
        }
        listEl.innerHTML = jobs.map(j => {
            const pct = j.total_bytes > 0
                ? Math.min(100, Math.round((j.transferred_bytes || 0) * 100 / j.total_bytes))
                : (j.total_items > 0 ? Math.min(100, Math.round(((j.completed_items || 0) + (j.skipped_items || 0)) * 100 / j.total_items)) : 0);
            const deviceLabel = j.client_name || j.client_id || '?';
            const opLabel = j.op_type === 'move' ? 'F6 Move' : 'F5 Copy';
            const canPause = ['PENDING', 'SCANNING', 'RUNNING'].includes(j.status);
            const canResume = ['PAUSED', 'PAUSED_QUOTA'].includes(j.status);
            const canRetry = ['FAILED', 'PAUSED_QUOTA'].includes(j.status) && (j.failed_items || 0) > 0;
            const canCancel = ['PENDING', 'SCANNING', 'RUNNING', 'PAUSED', 'PAUSED_QUOTA'].includes(j.status);
            const progText = j.total_bytes > 0 ? formatBytesProgress(j.transferred_bytes || 0, j.total_bytes) : '';
            const errLine = j.last_error ? `<div style="font-size:11px;color:#dc2626;margin-top:4px;overflow-wrap:anywhere;">${escapeHtml(j.last_error)}</div>` : '';
            return `
            <div style="border:1px solid var(--border-color);border-radius:8px;padding:10px 12px;background:var(--bg-card,#fff);">
                <div style="display:flex;justify-content:space-between;align-items:center;gap:8px;flex-wrap:wrap;">
                    <div style="display:flex;align-items:center;gap:8px;min-width:0;">
                        ${statusBadgeHTML(j.status)}
                        <strong style="font-size:12.5px;">${escapeHtml(opLabel)} → ${escapeHtml(j.target_dir || '/')}</strong>
                        <span style="font-size:11px;color:var(--text-muted);">💻 ${escapeHtml(deviceLabel)}</span>
                    </div>
                    <div style="display:flex;gap:5px;flex-wrap:wrap;">
                        ${canPause ? `<button type="button" class="btn btn-outline btn-sm relay-job-act" data-id="${escapeHtml(j.id)}" data-act="pause">⏸</button>` : ''}
                        ${canResume ? `<button type="button" class="btn btn-outline btn-sm relay-job-act" data-id="${escapeHtml(j.id)}" data-act="resume">▶️</button>` : ''}
                        ${canRetry ? `<button type="button" class="btn btn-outline btn-sm relay-job-act" data-id="${escapeHtml(j.id)}" data-act="retry">🔁</button>` : ''}
                        ${canCancel ? `<button type="button" class="btn btn-outline btn-sm relay-job-act" data-id="${escapeHtml(j.id)}" data-act="cancel">⛔</button>` : ''}
                        <button type="button" class="btn btn-outline btn-sm relay-job-act" data-id="${escapeHtml(j.id)}" data-act="delete" style="color:#dc2626;">🗑️</button>
                    </div>
                </div>
                <div style="margin-top:6px;display:flex;align-items:center;gap:10px;font-size:11px;color:var(--text-muted);">
                    <div style="flex:1;height:6px;background:rgba(100,116,139,0.2);border-radius:999px;overflow:hidden;">
                        <div style="width:${pct}%;height:100%;background:#2563eb;transition:width 0.2s;"></div>
                    </div>
                    <span>${pct}% (${j.completed_items || 0}/${j.total_items || 0}${j.failed_items ? `, ❌${j.failed_items}` : ''}${j.skipped_items ? `, ⏭${j.skipped_items}` : ''})</span>
                    ${progText ? `<span>${escapeHtml(progText)}</span>` : ''}
                </div>
                ${errLine}
            </div>`;
        }).join('');

        listEl.querySelectorAll('.relay-job-act').forEach(btn => {
            btn.addEventListener('click', async () => {
                const jobId = btn.dataset.id;
                const act = btn.dataset.act;
                if (act === 'delete') {
                    const ok = await showAppConfirm(
                        t('relay_jobs_confirm_delete', 'Bu bulut aktarım işi sunucudan silinecek. Devam edilsin mi?'),
                        t('relay_jobs_title', 'Bulut Röle İşleri'),
                        { dangerous: true }
                    );
                    if (!ok) return;
                }
                btn.disabled = true;
                try {
                    await window.go.main.App.RelayJobAction(jobId, act, 0);
                    await refreshRelayJobsModal();
                } catch (err) {
                    showAppAlert(err?.message || String(err), t('title_error', 'Hata'), { type: 'error' });
                } finally {
                    btn.disabled = false;
                }
            });
        });
    } catch (err) {
        listEl.innerHTML = `<div style="padding:16px;color:#dc2626;font-size:12.5px;">❌ ${escapeHtml(err?.message || String(err))}</div>`;
    }
}

export async function openRelayJobsModal() {
    const modal = document.getElementById('modal-cloudrelay-jobs');
    if (!modal) return;
    modal.style.display = 'flex';
    await loadClientsIntoFilter();
    await refreshRelayJobsModal();
    if (modalRefreshTimer) clearInterval(modalRefreshTimer);
    modalRefreshTimer = setInterval(() => {
        if (modal.style.display !== 'none') refreshRelayJobsModal();
    }, 3000);
}

export function closeRelayJobsModal() {
    const modal = document.getElementById('modal-cloudrelay-jobs');
    if (modal) modal.style.display = 'none';
    if (modalRefreshTimer) {
        clearInterval(modalRefreshTimer);
        modalRefreshTimer = null;
    }
}

export function setupCloudRelayJobsUI() {
    const openBtn = document.getElementById('nc-relay-jobs-pill');
    if (openBtn) openBtn.addEventListener('click', openRelayJobsModal);
    const closeBtn = document.getElementById('btn-close-relay-jobs');
    if (closeBtn) closeBtn.addEventListener('click', closeRelayJobsModal);
    const refreshBtn = document.getElementById('btn-relay-jobs-refresh');
    if (refreshBtn) refreshBtn.addEventListener('click', refreshRelayJobsModal);
    const filterSel = document.getElementById('relay-jobs-client-filter');
    if (filterSel) filterSel.addEventListener('change', refreshRelayJobsModal);

    EventsOn('cloudrelay:jobs-changed', () => {
        const modal = document.getElementById('modal-cloudrelay-jobs');
        if (modal && modal.style.display !== 'none') refreshRelayJobsModal();
    });
    EventsOn('cloudrelay:supervisor-invalidated', () => {
        updateSupervisorUI(false, t('settings_cloudrelay_sup_invalidated', '⚠️ Supervisor parolası değiştirildi; oturum kapatıldı.'), true);
        loadClientsIntoFilter();
        showAppAlert(
            t('settings_cloudrelay_sup_invalidated', 'Supervisor parolası başka bir cihazda değiştirildiği için bu cihazdaki Supervisor oturumu kapatıldı.'),
            t('settings_cloudrelay_sup_title', 'Supervisor Yetkisi'),
            { type: 'warning' }
        );
    });
}
