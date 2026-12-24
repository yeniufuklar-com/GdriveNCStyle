// frontend/src/modules/cloudRelayJobs.js
// 24/7 Cloud Relay Hub panel + Supervisor controls + live file progress + expandable summary drawer

import { EventsOn } from '../../wailsjs/runtime/runtime.js';
import { t, tf } from './i18n.js';
import { escapeHtml, formatBytesProgress } from './state.js';
import { showAppAlert, showAppConfirm } from './dialogs.js';
import { isRelaySupervisorActive, updateSupervisorUI } from './cloudRelaySettings.js';

let modalRefreshTimer = null;
let expandedJobId = null;
let summaryCache = new Map();
let jobSpeedMap = new Map();

function statusBadgeHTML(job) {
    const status = job.status;
    const map = {
        PENDING: ['#f59e0b', `⏳ ${escapeHtml(t('relay_status_pending', 'BEKLİYOR'))}`],
        SCANNING: ['#3b82f6', `🔎 ${escapeHtml(t('relay_status_scanning', 'TARANIYOR'))}`],
        RUNNING: ['#2563eb', `▶️ ${escapeHtml(t('relay_status_running', 'ÇALIŞIYOR'))}`],
        PAUSED: ['#64748b', `⏸ ${escapeHtml(t('relay_status_paused', 'DURAKLATILDI'))}`],
        PAUSED_QUOTA: ['#d97706', `⚠️ ${escapeHtml(t('relay_status_paused_quota', 'KOTA'))}`],
        COMPLETED: ['#16a34a', `✅ ${escapeHtml(t('relay_status_completed', 'TAMAMLANDI'))}`],
        FAILED: ['#dc2626', `❌ ${escapeHtml(t('relay_status_failed', 'HATALI'))}`],
        CANCELLED: ['#6b7280', `⛔ ${escapeHtml(t('relay_status_cancelled', 'İPTAL'))}`]
    };
    // In a move, a skipped item is a source that was kept: not a plain success.
    if (status === 'COMPLETED' && job.op_type === 'move' && job.skipped_items > 0) {
        map.COMPLETED = ['#d97706', `⚠️ ${escapeHtml(tf('relay_status_completed_kept', 'Bitti: {count} kaynak silinmedi', { count: job.skipped_items }))}`];
    }
    const [color, label] = map[status] || ['#64748b', escapeHtml(status || '?')];
    return `<span style="background:${color};color:#fff;padding:2px 7px;border-radius:999px;font-size:10.5px;font-weight:600;white-space:nowrap;">${label}</span>`;
}

function formatRate(bps) {
    if (!bps || bps <= 0 || !Number.isFinite(bps)) return '';
    if (bps >= 1024 * 1024 * 1024) return `${(bps / (1024 * 1024 * 1024)).toFixed(2)} GB/s`;
    if (bps >= 1024 * 1024) return `${(bps / (1024 * 1024)).toFixed(1)} MB/s`;
    if (bps >= 1024) return `${Math.round(bps / 1024)} KB/s`;
    return `${Math.round(bps)} B/s`;
}

function formatETA(seconds) {
    if (!seconds || seconds <= 0 || !Number.isFinite(seconds)) return '';
    const sec = Math.round(seconds);
    if (sec < 60) return `~${sec}s`;
    const mins = Math.floor(sec / 60);
    if (mins < 60) return `~${mins}m`;
    const hrs = Math.floor(mins / 60);
    const remMins = mins % 60;
    return remMins > 0 ? `~${hrs}h ${remMins}m` : `~${hrs}h`;
}

function computeSpeedAndETA(j, nowMs) {
    if (j.status !== 'RUNNING') {
        jobSpeedMap.delete(j.id);
        return { speedText: '', etaText: '' };
    }
    const bytes = Number(j.transferred_bytes || 0);
    const prev = jobSpeedMap.get(j.id);
    let speedBps = prev?.speedBps || 0;
    if (prev && nowMs > prev.ts) {
        const dt = (nowMs - prev.ts) / 1000;
        const db = bytes - prev.bytes;
        if (dt >= 0.5 && db >= 0) {
            const inst = db / dt;
            if (inst > 0) {
                speedBps = speedBps > 0 ? (speedBps * 0.65 + inst * 0.35) : inst;
            }
            jobSpeedMap.set(j.id, { bytes, ts: nowMs, speedBps });
        }
    } else {
        jobSpeedMap.set(j.id, { bytes, ts: nowMs, speedBps: 0 });
    }
    const speedText = formatRate(speedBps);
    let etaText = '';
    const remaining = Number(j.total_bytes || 0) - bytes;
    if (speedBps > 0 && remaining > 0) {
        etaText = formatETA(remaining / speedBps);
    }
    return { speedText, etaText };
}

function formatJobTitle(j, opLabel) {
    if (j.source_label && j.target_label) {
        return `${opLabel}: ${j.source_label} → ${j.target_label}`;
    }
    if (j.target_label) {
        return `${opLabel} → ${j.target_label}`;
    }
    return `${opLabel} → ${j.target_dir || '/'}`;
}

function formatItemBytes(done, total) {
    if (!total || total <= 0) return '';
    return formatBytesProgress(done || 0, total);
}

function renderJobLiveLinesHTML(j) {
    const lines = [];
    if (j.status === 'SCANNING') {
        const countLabel = `${j.total_items || 0}`;
        const scanPath = j.last_scanned_path ? ` — ${j.last_scanned_path}` : '';
        lines.push(
            `<div title="${escapeHtml(j.last_scanned_path || '')}" style="font-size:11px;color:#2563eb;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;">` +
            `🔎 ${escapeHtml(t('relay_jobs_scanning', 'Taranıyor'))}: ${escapeHtml(countLabel)}${escapeHtml(scanPath)}</div>`
        );
    }
    if (Array.isArray(j.active_items) && j.active_items.length > 0) {
        j.active_items.slice(0, 2).forEach(it => {
            const p = it.src_rel_path || it.name || '';
            const pct = it.size > 0 ? Math.min(100, Math.round((it.bytes_transferred || 0) * 100 / it.size)) : 0;
            const bText = it.size > 0 ? ` (${formatItemBytes(it.bytes_transferred || 0, it.size)})` : '';
            lines.push(
                `<div title="${escapeHtml(p)}" style="font-size:11px;color:var(--text-main,#1e293b);white-space:nowrap;overflow:hidden;text-overflow:ellipsis;">` +
                `▶️ <span style="font-weight:500;">${escapeHtml(t('relay_jobs_active_now', 'Aktif'))}:</span> ${escapeHtml(p)} ${it.size > 0 ? `— ${pct}%` : ''}${escapeHtml(bText)}</div>`
            );
        });
    }
    if (j.last_completed_path) {
        lines.push(
            `<div title="${escapeHtml(j.last_completed_path)}" style="font-size:10.5px;color:var(--text-muted);white-space:nowrap;overflow:hidden;text-overflow:ellipsis;">` +
            `✓ ${escapeHtml(t('relay_jobs_last_done', 'Son biten'))}: ${escapeHtml(j.last_completed_path)}</div>`
        );
    }
    if (lines.length === 0) return '';
    return `<div style="margin-top:5px;display:flex;flex-direction:column;gap:2px;">${lines.join('')}</div>`;
}

function renderSummaryGroup(title, count, items, emptyText, renderRow) {
    const body = (!items || items.length === 0)
        ? `<div style="font-size:11px;color:var(--text-muted);padding:2px 0;">${escapeHtml(emptyText)}</div>`
        : items.map(renderRow).join('');
    const more = (count > (items ? items.length : 0))
        ? `<div style="font-size:10.5px;color:var(--text-muted);margin-top:2px;">… +${count - items.length}</div>`
        : '';
    return `
    <div style="background:rgba(148,163,184,0.08);border:1px solid var(--border-color);border-radius:6px;padding:7px 9px;">
        <div style="font-size:11px;font-weight:700;margin-bottom:4px;display:flex;justify-content:space-between;">
            <span>${title}</span>
            <span style="color:var(--text-muted);">${count}</span>
        </div>
        <div style="display:flex;flex-direction:column;gap:3px;">${body}${more}</div>
    </div>`;
}

function renderDrawerContentHTML(summary) {
    const emptyText = t('relay_jobs_no_items_group', 'Kayıt yok');
    if (!summary) {
        return `<div style="font-size:11.5px;color:var(--text-muted);padding:6px 0;">⏳ ${escapeHtml(t('nc_status_loading', 'Yükleniyor...'))}</div>`;
    }
    if (summary.__error) {
        return `<div style="font-size:11.5px;color:#dc2626;padding:6px 0;">❌ ${escapeHtml(summary.__error)}</div>`;
    }
    const c = summary.counts || {};
    const activeSec = renderSummaryGroup(
        `▶️ ${escapeHtml(t('relay_jobs_sec_active', 'Aktif Aktarımlar'))}`,
        c.running || 0,
        summary.active || [],
        emptyText,
        it => {
            const pct = it.size > 0 ? Math.min(100, Math.round((it.bytes_transferred || 0) * 100 / it.size)) : 0;
            const bText = it.size > 0 ? formatItemBytes(it.bytes_transferred || 0, it.size) : '';
            const p = it.src_rel_path || it.name || '';
            return `
            <div title="${escapeHtml(p)}" style="font-size:11px;">
                <div style="display:flex;justify-content:space-between;gap:8px;">
                    <span style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap;">${escapeHtml(p)}</span>
                    <span style="white-space:nowrap;color:var(--text-muted);">${pct}% ${escapeHtml(bText)}</span>
                </div>
                <div style="height:4px;background:rgba(100,116,139,0.2);border-radius:999px;overflow:hidden;margin-top:2px;">
                    <div style="width:${pct}%;height:100%;background:#2563eb;"></div>
                </div>
            </div>`;
        }
    );
    const doneSec = renderSummaryGroup(
        `✅ ${escapeHtml(t('relay_jobs_sec_done', 'Son Tamamlananlar'))}`,
        (c.completed || 0) + (c.skipped || 0),
        summary.recent_completed || [],
        emptyText,
        it => {
            const p = it.src_rel_path || it.name || '';
            const badge = it.status === 'SKIPPED' ? '⏭ ' : '✓ ';
            const note = it.status === 'SKIPPED' && it.error ? it.error : '';
            const title = note ? `${p} — ${note}` : p;
            const noteLine = note ? `<div style="font-size:10px;color:var(--text-muted);white-space:normal;overflow-wrap:anywhere;">${escapeHtml(note)}</div>` : '';
            return `<div title="${escapeHtml(title)}" style="font-size:11px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;">${badge}${escapeHtml(p)}${noteLine}</div>`;
        }
    );
    const upcomingSec = renderSummaryGroup(
        `⏳ ${escapeHtml(t('relay_jobs_sec_upcoming', 'Sıradakiler'))}`,
        c.pending || 0,
        summary.upcoming || [],
        emptyText,
        it => {
            const p = it.src_rel_path || it.name || '';
            return `<div title="${escapeHtml(p)}" style="font-size:11px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;">• ${escapeHtml(p)}</div>`;
        }
    );
    const failedSec = (c.failed > 0 || (summary.failed && summary.failed.length > 0))
        ? renderSummaryGroup(
            `❌ ${escapeHtml(t('relay_jobs_sec_failed', 'Hatalılar'))}`,
            c.failed || 0,
            summary.failed || [],
            emptyText,
            it => {
                const p = it.src_rel_path || it.name || '';
                const err = it.error ? ` — ${it.error}` : '';
                return `<div title="${escapeHtml(p + err)}" style="font-size:11px;color:#dc2626;overflow-wrap:anywhere;"><strong>${escapeHtml(p)}</strong>${escapeHtml(err)}</div>`;
            }
        )
        : '';

    return `<div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(240px,1fr));gap:8px;">${activeSec}${doneSec}${upcomingSec}${failedSec}</div>`;
}

async function loadJobSummaryIntoDrawer(jobId) {
    if (!jobId || !window.go?.main?.App?.RelayGetJobSummary) return;
    try {
        const sum = await window.go.main.App.RelayGetJobSummary(jobId);
        summaryCache.set(jobId, sum);
    } catch (err) {
        summaryCache.set(jobId, { __error: err?.message || String(err) });
    }
    if (expandedJobId !== jobId) return;
    const drawer = document.querySelector(`.relay-job-drawer[data-id="${CSS.escape(jobId)}"]`);
    if (drawer) {
        drawer.innerHTML = renderDrawerContentHTML(summaryCache.get(jobId));
    }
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
            const seqVal = st.last_seq ?? 0;
            syncEl.textContent = st.connected
                ? `🟢 ${t('relay_jobs_live', 'Canlı')}`
                : `⚪ ${t('relay_jobs_offline_mirror', 'Yerel önbellek')}`;
            syncEl.title = `seq=${seqVal}`;
        }
        if (!jobs || jobs.length === 0) {
            expandedJobId = null;
            summaryCache.clear();
            listEl.innerHTML = `<div style="padding:24px;text-align:center;color:var(--text-muted);font-size:13px;">${escapeHtml(t('relay_jobs_empty', 'Gösterilecek bulut aktarım işi yok.'))}</div>`;
            return;
        }
        if (expandedJobId && !jobs.some(j => j.id === expandedJobId)) {
            expandedJobId = null;
        }

        const nowMs = Date.now();
        listEl.innerHTML = jobs.map(j => {
            // A finished job is at 100% even if proven files transferred no bytes.
            const pct = j.status === 'COMPLETED' ? 100 : j.total_bytes > 0
                ? Math.min(100, Math.round((j.transferred_bytes || 0) * 100 / j.total_bytes))
                : (j.total_items > 0 ? Math.min(100, Math.round(((j.completed_items || 0) + (j.skipped_items || 0)) * 100 / j.total_items)) : 0);
            const deviceLabel = j.client_name || j.client_id || '?';
            const opLabel = j.op_type === 'move'
                ? t('relay_op_move', 'F6 Taşı')
                : t('relay_op_copy', 'F5 Kopyala');
            const titleText = formatJobTitle(j, opLabel);
            const { speedText, etaText } = computeSpeedAndETA(j, nowMs);
            const canPause = ['PENDING', 'SCANNING', 'RUNNING'].includes(j.status);
            const canResume = ['PAUSED', 'PAUSED_QUOTA'].includes(j.status);
            const canRetry = ['FAILED', 'PAUSED_QUOTA'].includes(j.status) && (j.failed_items || 0) > 0;
            const canCancel = ['PENDING', 'SCANNING', 'RUNNING', 'PAUSED', 'PAUSED_QUOTA'].includes(j.status);
            const progText = j.total_bytes > 0 ? formatBytesProgress(j.transferred_bytes || 0, j.total_bytes) : '';
            const metaSpeed = [speedText, etaText ? `ETA ${etaText}` : ''].filter(Boolean).join(' • ');
            const errLine = j.last_error ? `<div style="font-size:11px;color:#dc2626;margin-top:4px;overflow-wrap:anywhere;">${escapeHtml(j.last_error)}</div>` : '';
            const isExpanded = expandedJobId === j.id;
            const chevron = isExpanded ? '▾' : '▸';
            const drawerHTML = isExpanded
                ? `<div class="relay-job-drawer" data-id="${escapeHtml(j.id)}" style="margin-top:8px;padding-top:8px;border-top:1px dashed var(--border-color);">${renderDrawerContentHTML(summaryCache.get(j.id))}</div>`
                : '';

            return `
            <div class="relay-job-card" data-id="${escapeHtml(j.id)}" style="border:1px solid ${isExpanded ? 'rgba(37,99,235,0.45)' : 'var(--border-color)'};border-radius:8px;padding:10px 12px;background:var(--bg-card,#fff);cursor:pointer;" title="${escapeHtml(t('relay_jobs_click_details', 'Detaylar için tıklayın'))}">
                <div style="display:flex;justify-content:space-between;align-items:center;gap:8px;flex-wrap:wrap;">
                    <div style="display:flex;align-items:center;gap:8px;min-width:0;flex:1;">
                        <span style="font-size:11px;color:var(--text-muted);">${chevron}</span>
                        ${statusBadgeHTML(j)}
                        <strong title="${escapeHtml(titleText)}" style="font-size:12.5px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;">${escapeHtml(titleText)}</strong>
                        <span style="font-size:11px;color:var(--text-muted);white-space:nowrap;">💻 ${escapeHtml(deviceLabel)}</span>
                    </div>
                    <div style="display:flex;gap:5px;flex-wrap:wrap;">
                        ${canPause ? `<button type="button" class="btn btn-outline btn-sm relay-job-act" data-id="${escapeHtml(j.id)}" data-act="pause">⏸</button>` : ''}
                        ${canResume ? `<button type="button" class="btn btn-outline btn-sm relay-job-act" data-id="${escapeHtml(j.id)}" data-act="resume">▶️</button>` : ''}
                        ${canRetry ? `<button type="button" class="btn btn-outline btn-sm relay-job-act" data-id="${escapeHtml(j.id)}" data-act="retry">🔁</button>` : ''}
                        ${canCancel ? `<button type="button" class="btn btn-outline btn-sm relay-job-act" data-id="${escapeHtml(j.id)}" data-act="cancel">⛔</button>` : ''}
                        <button type="button" class="btn btn-outline btn-sm relay-job-act" data-id="${escapeHtml(j.id)}" data-act="delete" style="color:#dc2626;">🗑️</button>
                    </div>
                </div>
                <div style="margin-top:6px;display:flex;align-items:center;gap:10px;font-size:11px;color:var(--text-muted);flex-wrap:wrap;">
                    <div style="flex:1;min-width:120px;height:6px;background:rgba(100,116,139,0.2);border-radius:999px;overflow:hidden;">
                        <div style="width:${pct}%;height:100%;background:#2563eb;transition:width 0.2s;"></div>
                    </div>
                    <span style="white-space:nowrap;">${pct}% (${j.completed_items || 0}/${j.total_items || 0}${j.failed_items ? `, ❌${j.failed_items}` : ''}${j.skipped_items ? `, ⏭${j.skipped_items}` : ''})</span>
                    ${progText ? `<span style="white-space:nowrap;">${escapeHtml(progText)}</span>` : ''}
                    ${metaSpeed ? `<span style="white-space:nowrap;color:#2563eb;font-weight:600;">${escapeHtml(metaSpeed)}</span>` : ''}
                </div>
                ${renderJobLiveLinesHTML(j)}
                ${errLine}
                ${drawerHTML}
            </div>`;
        }).join('');

        listEl.querySelectorAll('.relay-job-card').forEach(card => {
            card.addEventListener('click', (e) => {
                if (e.target.closest('.relay-job-act') || e.target.closest('.relay-job-drawer')) return;
                const jobId = card.dataset.id;
                if (expandedJobId === jobId) {
                    expandedJobId = null;
                } else {
                    expandedJobId = jobId;
                    loadJobSummaryIntoDrawer(jobId);
                }
                refreshRelayJobsModal();
            });
        });

        listEl.querySelectorAll('.relay-job-act').forEach(btn => {
            btn.addEventListener('click', async (e) => {
                e.stopPropagation();
                const jobId = btn.dataset.id;
                const act = btn.dataset.act;
                if (act === 'delete') {
                    const ok = await showAppConfirm(
                        t('relay_jobs_confirm_delete', 'Bu bulut aktarım işi sunucudan silinecek. Devam edilsin mi?'),
                        t('relay_jobs_title', '⚡ Bulut Röle Merkezi (7/24)'),
                        { dangerous: true }
                    );
                    if (!ok) return;
                }
                btn.disabled = true;
                try {
                    await window.go.main.App.RelayJobAction(jobId, act, 0);
                    if (act === 'delete' && expandedJobId === jobId) {
                        expandedJobId = null;
                        summaryCache.delete(jobId);
                    }
                    await refreshRelayJobsModal();
                } catch (err) {
                    showAppAlert(err?.message || String(err), t('title_error', 'Hata'), { type: 'error' });
                } finally {
                    btn.disabled = false;
                }
            });
        });

        if (expandedJobId) {
            loadJobSummaryIntoDrawer(expandedJobId);
        }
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
