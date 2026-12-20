// frontend/src/modules/serviceSettings.js
// 24/7 Background Share Service, Security, Service Logs & SMTP Reporting UI

import {
    GetShareServiceStatus,
    InstallShareService,
    UninstallShareService,
    StartShareService,
    StopShareService,
    RestartShareService,
    GetShareServiceLogs,
    OpenShareServiceLogsFolder,
    TestShareServiceMail,
    SendShareServiceReportNow
} from '../../wailsjs/go/main/App.js';
import { t, tf } from './i18n.js';
import { showAppAlert, showAppConfirm } from './dialogs.js';
import { escapeHtml } from './state.js';
import { logAction } from './logger.js';

let svcPollTimer = null;
let smtpPasswordClearRequested = false;
let smtpPasswordWasSet = false;
let activeSettingsTab = 'general';
let lastServiceStatus = null;

function parseLinesToArray(raw) {
    return String(raw || '')
        .split(/[\r\n,;]+/)
        .map(s => s.trim())
        .filter(Boolean);
}

function arrayToLines(arr) {
    if (!Array.isArray(arr) || arr.length === 0) return '';
    return arr.join('\n');
}

function clampNum(val, min, max, def) {
    const n = parseInt(val, 10);
    if (!Number.isFinite(n)) return def;
    if (n < min) return min;
    if (n > max) return max;
    return n;
}

function formatDurationSec(totalSec) {
    const s = Math.max(0, parseInt(totalSec, 10) || 0);
    const d = Math.floor(s / 86400);
    const h = Math.floor((s % 86400) / 3600);
    const m = Math.floor((s % 3600) / 60);
    const rem = s % 60;
    if (d > 0) return `${d}g ${h}s ${m}dk`;
    if (h > 0) return `${h}s ${m}dk`;
    if (m > 0) return `${m}dk ${rem}sn`;
    return `${rem}sn`;
}

export function switchSettingsTab(tabKey) {
    const valid = ['general', 'network', 'service', 'cloudrelay'].includes(tabKey) ? tabKey : 'general';
    activeSettingsTab = valid;
    ['general', 'network', 'service', 'cloudrelay'].forEach(k => {
        const btn = document.getElementById(`settings-tab-${k}`);
        const pane = document.getElementById(`settings-pane-${k}`);
        if (btn) btn.classList.toggle('active', k === valid);
        if (pane) pane.style.display = k === valid ? 'flex' : 'none';
    });
    if (valid === 'service') {
        refreshShareServiceStatusUI();
        refreshServiceLogsUI();
        startServiceStatusPolling();
    } else {
        stopServiceStatusPolling();
    }
}

export function openSettingsServiceTab() {
    const settingsModal = document.getElementById('settings-modal');
    if (settingsModal) {
        settingsModal.style.display = 'flex';
    }
    switchSettingsTab('service');
}

export function startServiceStatusPolling() {
    stopServiceStatusPolling();
    svcPollTimer = setInterval(() => {
        const modal = document.getElementById('settings-modal');
        if (!modal || modal.style.display === 'none' || activeSettingsTab !== 'service') {
            stopServiceStatusPolling();
            return;
        }
        refreshShareServiceStatusUI();
    }, 5000);
}

export function stopServiceStatusPolling() {
    if (svcPollTimer) {
        clearInterval(svcPollTimer);
        svcPollTimer = null;
    }
}

export function applyShareServiceConfigToUI(svcCfg) {
    const c = svcCfg || {};
    const setChk = (id, v) => {
        const el = document.getElementById(id);
        if (el) el.checked = Boolean(v);
    };
    const setVal = (id, v) => {
        const el = document.getElementById(id);
        if (el) el.value = v !== undefined && v !== null ? String(v) : '';
    };

    setChk('svc-autostart-checkbox', c.auto_start_on_boot);
    setChk('svc-autorestart-checkbox', c.auto_restart_on_crash !== false);
    setVal('svc-restart-delay-input', c.restart_delay_sec || 5);
    setVal('svc-drain-sec-input', c.graceful_drain_sec || 15);
    setVal('svc-rate-limit-input', typeof c.rate_limit_per_min === 'number' ? c.rate_limit_per_min : 120);
    setVal('svc-bf-threshold-input', c.brute_force_threshold || 10);
    setVal('svc-bf-ban-min-input', c.brute_force_ban_min || 15);
    setVal('svc-watchdog-sec-input', c.tunnel_watchdog_sec || 30);
    setVal('svc-ip-allowlist-textarea', arrayToLines(c.ip_allowlist));
    setVal('svc-ip-blocklist-textarea', arrayToLines(c.ip_blocklist));

    setVal('svc-log-level-select', c.log_level || 'info');
    setVal('svc-log-retention-input', c.log_retention_days || 30);
    setVal('svc-log-max-size-input', c.log_max_size_mb || 10);

    setChk('svc-mail-enabled-checkbox', c.mail_enabled);
    setVal('svc-smtp-host-input', c.smtp_host || '');
    setVal('svc-smtp-port-input', c.smtp_port || 587);
    setVal('svc-smtp-security-select', c.smtp_security || 'starttls');
    setVal('svc-smtp-user-input', c.smtp_username || '');

    smtpPasswordClearRequested = false;
    smtpPasswordWasSet = Boolean(c.smtp_password_set);
    const pwdInp = document.getElementById('svc-smtp-pass-input');
    const pwdHint = document.getElementById('svc-smtp-pass-hint');
    const pwdClearBtn = document.getElementById('btn-svc-smtp-pass-clear');
    if (pwdInp) {
        pwdInp.value = '';
        pwdInp.placeholder = smtpPasswordWasSet
            ? t('settings_svc_smtp_pass_saved_ph', '•••••••• (kayıtlı — değiştirmek için yazın)')
            : t('settings_svc_smtp_pass_ph', 'Uygulama şifresi / parola');
    }
    if (pwdHint) {
        pwdHint.textContent = smtpPasswordWasSet
            ? t('settings_svc_smtp_pass_saved_hint', 'Şifre AES-256-GCM ile şifreli saklanıyor.')
            : '';
    }
    if (pwdClearBtn) {
        pwdClearBtn.style.display = smtpPasswordWasSet ? 'inline-flex' : 'none';
    }

    setVal('svc-mail-from-input', c.mail_from || '');
    setVal('svc-mail-recipients-input', c.mail_recipients || '');
    setVal('svc-report-schedule-select', c.report_schedule || 'daily');
    setVal('svc-report-time-input', c.report_time_hhmm || '09:00');
    setVal('svc-report-weekday-select', typeof c.report_weekday === 'number' ? c.report_weekday : 1);
    setVal('svc-report-interval-input', c.report_interval_hours || 24);
    setChk('svc-attach-log-checkbox', c.attach_log_file);
    setVal('svc-attach-log-maxkb-input', c.attach_log_max_kb || 2048);

    setChk('svc-alert-security-checkbox', c.alert_on_security !== false);
    setChk('svc-alert-lifecycle-checkbox', c.alert_on_service_lifecycle !== false);
    setChk('svc-alert-tunnel-checkbox', c.alert_on_tunnel_drop !== false);
    setChk('svc-alert-exhausted-checkbox', c.alert_on_share_exhausted !== false);
    setVal('svc-alert-cooldown-input', c.alert_cooldown_min || 15);

    updateMailScheduleVisibility();
}

export function collectShareServiceConfigFromUI() {
    const getChk = (id, def = false) => {
        const el = document.getElementById(id);
        return el ? Boolean(el.checked) : def;
    };
    const getVal = (id, def = '') => {
        const el = document.getElementById(id);
        return el ? String(el.value || '').trim() : def;
    };

    const rateRaw = parseInt(getVal('svc-rate-limit-input', '120'), 10);
    const rateLimit = Number.isFinite(rateRaw) ? Math.max(0, Math.min(10000, rateRaw)) : 120;

    return {
        enabled: getChk('svc-autostart-checkbox', false),
        auto_start_on_boot: getChk('svc-autostart-checkbox', false),
        auto_restart_on_crash: getChk('svc-autorestart-checkbox', true),
        restart_delay_sec: clampNum(getVal('svc-restart-delay-input', '5'), 1, 300, 5),
        graceful_drain_sec: clampNum(getVal('svc-drain-sec-input', '15'), 2, 120, 15),
        rate_limit_per_min: rateLimit,
        brute_force_threshold: clampNum(getVal('svc-bf-threshold-input', '10'), 3, 100, 10),
        brute_force_ban_min: clampNum(getVal('svc-bf-ban-min-input', '15'), 1, 1440, 15),
        ip_allowlist: parseLinesToArray(getVal('svc-ip-allowlist-textarea', '')),
        ip_blocklist: parseLinesToArray(getVal('svc-ip-blocklist-textarea', '')),
        tunnel_watchdog_sec: clampNum(getVal('svc-watchdog-sec-input', '30'), 10, 600, 30),

        log_level: getVal('svc-log-level-select', 'info') || 'info',
        log_retention_days: clampNum(getVal('svc-log-retention-input', '30'), 1, 365, 30),
        log_max_size_mb: clampNum(getVal('svc-log-max-size-input', '10'), 1, 200, 10),

        mail_enabled: getChk('svc-mail-enabled-checkbox', false),
        smtp_host: getVal('svc-smtp-host-input', ''),
        smtp_port: clampNum(getVal('svc-smtp-port-input', '587'), 1, 65535, 587),
        smtp_security: getVal('svc-smtp-security-select', 'starttls') || 'starttls',
        smtp_username: getVal('svc-smtp-user-input', ''),
        smtp_password: getVal('svc-smtp-pass-input', ''),
        smtp_password_set: smtpPasswordWasSet,
        clear_smtp_password: smtpPasswordClearRequested,
        mail_from: getVal('svc-mail-from-input', ''),
        mail_recipients: getVal('svc-mail-recipients-input', ''),
        report_schedule: getVal('svc-report-schedule-select', 'daily') || 'daily',
        report_time_hhmm: getVal('svc-report-time-input', '09:00') || '09:00',
        report_weekday: clampNum(getVal('svc-report-weekday-select', '1'), 0, 6, 1),
        report_interval_hours: clampNum(getVal('svc-report-interval-input', '24'), 1, 168, 24),
        attach_log_file: getChk('svc-attach-log-checkbox', false),
        attach_log_max_kb: clampNum(getVal('svc-attach-log-maxkb-input', '2048'), 64, 10240, 2048),
        alert_on_security: getChk('svc-alert-security-checkbox', true),
        alert_on_service_lifecycle: getChk('svc-alert-lifecycle-checkbox', true),
        alert_on_tunnel_drop: getChk('svc-alert-tunnel-checkbox', true),
        alert_on_share_exhausted: getChk('svc-alert-exhausted-checkbox', true),
        alert_cooldown_min: clampNum(getVal('svc-alert-cooldown-input', '15'), 1, 1440, 15)
    };
}

function updateMailScheduleVisibility() {
    const sched = document.getElementById('svc-report-schedule-select')?.value || 'daily';
    const timeWrap = document.getElementById('svc-report-time-wrap');
    const weekdayWrap = document.getElementById('svc-report-weekday-wrap');
    const intervalWrap = document.getElementById('svc-report-interval-wrap');
    if (timeWrap) timeWrap.style.display = (sched === 'daily' || sched === 'weekly') ? '' : 'none';
    if (weekdayWrap) weekdayWrap.style.display = sched === 'weekly' ? '' : 'none';
    if (intervalWrap) intervalWrap.style.display = sched === 'interval' ? '' : 'none';
}

export function renderServiceStatusInfo(st) {
    const badgeEl = document.getElementById('svc-status-badge');
    const scopeEl = document.getElementById('svc-status-scope');
    const pidEl = document.getElementById('svc-status-pid');
    const uptimeEl = document.getElementById('svc-status-uptime');
    const sharesEl = document.getElementById('svc-status-shares');
    const guestsEl = document.getElementById('svc-status-guests');
    const portEl = document.getElementById('svc-status-port');
    const quickWarnEl = document.getElementById('svc-quick-tunnel-warning');
    const binWarnEl = document.getElementById('svc-binary-missing-warning');
    const lastReportEl = document.getElementById('svc-mail-last-status');

    const btnInstall = document.getElementById('btn-svc-install');
    const btnUninstall = document.getElementById('btn-svc-uninstall');
    const btnStart = document.getElementById('btn-svc-start');
    const btnStop = document.getElementById('btn-svc-stop');
    const btnRestart = document.getElementById('btn-svc-restart');

    if (!st) return;

    if (badgeEl) {
        badgeEl.className = 'svc-badge';
        if (st.running) {
            badgeEl.classList.add('svc-badge-running');
            badgeEl.textContent = t('settings_svc_state_running', '🟢 Çalışıyor');
        } else if (st.installed) {
            badgeEl.classList.add('svc-badge-stopped');
            badgeEl.textContent = t('settings_svc_state_stopped', '🟡 Kurulu (Durduruldu)');
        } else {
            badgeEl.classList.add('svc-badge-uninstalled');
            badgeEl.textContent = t('settings_svc_state_not_installed', '⚪ Kurulu Değil');
        }
    }
    if (scopeEl) scopeEl.textContent = st.os_service_type || '-';
    if (pidEl) pidEl.textContent = st.pid ? String(st.pid) : '-';
    if (uptimeEl) uptimeEl.textContent = st.running ? formatDurationSec(st.uptime_sec) : '-';
    if (sharesEl) sharesEl.textContent = `${st.active_shares || 0} (${st.active_weblinks || 0} Web / ${st.active_magnet_shares || 0} Magnet)`;
    if (guestsEl) guestsEl.textContent = `${st.active_guests || 0} / ${st.active_transfers || 0}`;
    if (portEl) portEl.textContent = st.listening_port ? String(st.listening_port) : '-';

    if (quickWarnEl) quickWarnEl.style.display = st.quick_tunnel_warning ? 'block' : 'none';
    if (binWarnEl) binWarnEl.style.display = st.binary_available === false ? 'block' : 'none';

    if (btnInstall) btnInstall.style.display = st.installed ? 'none' : 'inline-flex';
    if (btnUninstall) btnUninstall.style.display = st.installed ? 'inline-flex' : 'none';
    if (btnStart) {
        btnStart.style.display = !st.running ? 'inline-flex' : 'none';
        btnStart.disabled = !st.installed;
    }
    if (btnStop) btnStop.style.display = st.running ? 'inline-flex' : 'none';
    if (btnRestart) btnRestart.style.display = st.running ? 'inline-flex' : 'none';

    if (lastReportEl) {
        if (st.last_report_at) {
            const dt = new Date(st.last_report_at).toLocaleString();
            if (st.last_report_status === 'error') {
                lastReportEl.textContent = `${t('settings_svc_mail_last_err', 'Son rapor hatası')}: ${dt} — ${st.last_report_error || ''}`;
                lastReportEl.style.color = '#dc2626';
            } else {
                lastReportEl.textContent = `${t('settings_svc_mail_last_ok', 'Son rapor')}: ${dt} (${tf('svc_mail_totals', 'Toplam: {reports} rapor, {alerts} uyarı', { reports: st.total_reports_sent || 0, alerts: st.total_alerts_sent || 0 })})`;
                lastReportEl.style.color = '#059669';
            }
        } else {
            lastReportEl.textContent = t('settings_svc_mail_last_none', 'Henüz e-posta raporu gönderilmedi.');
            lastReportEl.style.color = 'var(--text-muted)';
        }
    }

    updateToolbarPillFromStatus(st);
}

function updateToolbarPillFromStatus(st) {
    if (st) {
        lastServiceStatus = st;
    }
    const pill = document.getElementById('nc-service-status-pill');
    const txt = document.getElementById('nc-service-status-pill-text');
    if (!pill) return;
    if (st && st.running) {
        pill.style.display = 'inline-flex';
        if (txt) {
            const label = t('nc_service_pill_active', 'Servis 7/24 Aktif');
            txt.textContent = st.active_shares > 0 ? `🟢 ${label} (${st.active_shares})` : `🟢 ${label}`;
        }
    } else {
        pill.style.display = 'none';
    }
}

export async function refreshServiceToolbarBadge() {
    if (lastServiceStatus) {
        updateToolbarPillFromStatus(lastServiceStatus);
    }
    try {
        const fn = window.go?.main?.App?.GetShareServiceStatus || GetShareServiceStatus;
        if (!fn) return;
        const st = await fn();
        updateToolbarPillFromStatus(st);
    } catch (_) {}
}

export async function refreshShareServiceStatusUI() {
    try {
        const fn = window.go?.main?.App?.GetShareServiceStatus || GetShareServiceStatus;
        if (!fn) return null;
        const st = await fn();
        renderServiceStatusInfo(st);
        return st;
    } catch (_) {
        return null;
    }
}

export async function refreshServiceLogsUI() {
    const container = document.getElementById('svc-logs-viewer');
    if (!container) return;

    const level = document.getElementById('svc-logs-level-filter')?.value || 'ALL';
    const query = (document.getElementById('svc-logs-search-input')?.value || '').trim();
    try {
        const fn = window.go?.main?.App?.GetShareServiceLogs || GetShareServiceLogs;
        if (!fn) return;
        const res = await fn({ level, query, limit: 150 });
        const entries = (res && Array.isArray(res.entries)) ? res.entries : [];
        if (entries.length === 0) {
            container.innerHTML = `<div class="svc-logs-empty">${escapeHtml(t('settings_svc_logs_empty', 'Kayıt bulunamadı.'))}</div>`;
            return;
        }
        const html = entries.map(ent => {
            const ts = ent.ts ? new Date(ent.ts).toLocaleString() : '';
            const lvl = escapeHtml(ent.level || 'INFO');
            const cat = escapeHtml(ent.category || 'service');
            const ev = escapeHtml(ent.event || '');
            const meta = [
                ent.share_id ? `share=${ent.share_id}` : '',
                ent.remote_ip ? `ip=${ent.remote_ip}` : '',
                ent.path ? `path=${ent.path}` : '',
                ent.status ? `status=${ent.status}` : '',
                ent.detail || ''
            ].filter(Boolean).join(' · ');
            return `<div class="svc-log-row svc-log-${lvl.toLowerCase()}">
                <span class="svc-log-ts">${escapeHtml(ts)}</span>
                <span class="svc-log-lvl">[${lvl}]</span>
                <span class="svc-log-cat">[${cat}]</span>
                <span class="svc-log-msg">${ev}${meta ? ' — ' + escapeHtml(meta) : ''}</span>
            </div>`;
        }).join('');
        container.innerHTML = html;
    } catch (err) {
        container.innerHTML = `<div class="svc-logs-empty">${escapeHtml(err?.message || String(err))}</div>`;
    }
}

export function setupServiceSettingsUI(autoSaveFn) {
    ['general', 'network', 'service', 'cloudrelay'].forEach(key => {
        const tabBtn = document.getElementById(`settings-tab-${key}`);
        if (tabBtn) {
            tabBtn.addEventListener('click', () => switchSettingsTab(key));
        }
    });

    const toolbarPill = document.getElementById('nc-service-status-pill');
    if (toolbarPill) {
        toolbarPill.addEventListener('click', openSettingsServiceTab);
    }

    const schedSelect = document.getElementById('svc-report-schedule-select');
    if (schedSelect) {
        schedSelect.addEventListener('change', () => {
            updateMailScheduleVisibility();
            if (autoSaveFn) autoSaveFn();
        });
    }

    const pwdInp = document.getElementById('svc-smtp-pass-input');
    const pwdClearBtn = document.getElementById('btn-svc-smtp-pass-clear');
    const pwdHint = document.getElementById('svc-smtp-pass-hint');
    if (pwdInp) {
        pwdInp.addEventListener('input', () => {
            if (pwdInp.value.trim() !== '') {
                smtpPasswordClearRequested = false;
            }
        });
        pwdInp.addEventListener('change', () => {
            if (autoSaveFn) autoSaveFn();
        });
    }
    if (pwdClearBtn) {
        pwdClearBtn.addEventListener('click', () => {
            smtpPasswordClearRequested = true;
            smtpPasswordWasSet = false;
            if (pwdInp) {
                pwdInp.value = '';
                pwdInp.placeholder = t('settings_svc_smtp_pass_ph', 'Uygulama şifresi / parola');
            }
            if (pwdHint) pwdHint.textContent = t('settings_svc_smtp_pass_cleared', 'Kayıtlı şifre temizlendi (kaydedilince silinir).');
            pwdClearBtn.style.display = 'none';
            if (autoSaveFn) autoSaveFn();
        });
    }

    // Auto-save service & mail inputs
    [
        'svc-autostart-checkbox', 'svc-autorestart-checkbox', 'svc-restart-delay-input',
        'svc-drain-sec-input', 'svc-rate-limit-input', 'svc-bf-threshold-input',
        'svc-bf-ban-min-input', 'svc-watchdog-sec-input', 'svc-ip-allowlist-textarea',
        'svc-ip-blocklist-textarea', 'svc-log-level-select', 'svc-log-retention-input',
        'svc-log-max-size-input', 'svc-mail-enabled-checkbox', 'svc-smtp-host-input',
        'svc-smtp-port-input', 'svc-smtp-security-select', 'svc-smtp-user-input',
        'svc-mail-from-input', 'svc-mail-recipients-input', 'svc-report-time-input',
        'svc-report-weekday-select', 'svc-report-interval-input', 'svc-attach-log-checkbox',
        'svc-attach-log-maxkb-input', 'svc-alert-security-checkbox', 'svc-alert-lifecycle-checkbox',
        'svc-alert-tunnel-checkbox', 'svc-alert-exhausted-checkbox', 'svc-alert-cooldown-input'
    ].forEach(id => {
        const el = document.getElementById(id);
        if (el) {
            el.addEventListener('change', () => {
                if (autoSaveFn) autoSaveFn();
            });
        }
    });

    const wrapLifecycleAction = (btnId, fnName, confirmMsg = null) => {
        const btn = document.getElementById(btnId);
        if (!btn) return;
        btn.addEventListener('click', async () => {
            if (confirmMsg) {
                const ok = await showAppConfirm(confirmMsg, t('settings_svc_confirm_title', 'Servis İşlemi'));
                if (!ok) return;
            }
            btn.disabled = true;
            try {
                if (autoSaveFn) await autoSaveFn(true);
                const fn = window.go?.main?.App?.[fnName];
                if (fn) {
                    const st = await fn();
                    renderServiceStatusInfo(st);
                    await refreshServiceLogsUI();
                }
            } catch (err) {
                logAction('ERROR', `${fnName}: ${err?.message || String(err)}`);
                await showAppAlert(err?.message || String(err), t('title_error', 'Hata'));
            } finally {
                btn.disabled = false;
            }
        });
    };

    wrapLifecycleAction('btn-svc-install', 'InstallShareService');
    wrapLifecycleAction('btn-svc-start', 'StartShareService');
    wrapLifecycleAction('btn-svc-stop', 'StopShareService', t('settings_svc_stop_confirm', 'Arka plan paylaşım servisini durdurmak istiyor musunuz? Aktif dış bağlantılar kesilecektir.'));
    wrapLifecycleAction('btn-svc-restart', 'RestartShareService');

    const btnUninstall = document.getElementById('btn-svc-uninstall');
    if (btnUninstall) {
        btnUninstall.addEventListener('click', async () => {
            const ok = await showAppConfirm(
                t('settings_svc_uninstall_confirm', 'Arka plan paylaşım servisini sistemden kaldırmak istiyor musunuz? Paylaşım ayarlarınız ve servis loglarınız korunacaktır.'),
                t('settings_svc_confirm_title', 'Servis İşlemi')
            );
            if (!ok) return;
            btnUninstall.disabled = true;
            try {
                const fn = window.go?.main?.App?.UninstallShareService || UninstallShareService;
                const st = await fn(false);
                renderServiceStatusInfo(st);
            } catch (err) {
                await showAppAlert(err?.message || String(err), t('title_error', 'Hata'));
            } finally {
                btnUninstall.disabled = false;
            }
        });
    }

    const btnRefresh = document.getElementById('btn-svc-refresh');
    if (btnRefresh) {
        btnRefresh.addEventListener('click', async () => {
            await refreshShareServiceStatusUI();
            await refreshServiceLogsUI();
        });
    }

    const btnOpenLogs = document.getElementById('btn-open-svc-logs-folder');
    if (btnOpenLogs) {
        btnOpenLogs.addEventListener('click', async () => {
            try {
                const fn = window.go?.main?.App?.OpenShareServiceLogsFolder || OpenShareServiceLogsFolder;
                if (fn) await fn();
            } catch (err) {
                await showAppAlert(err?.message || String(err), t('title_error', 'Hata'));
            }
        });
    }

    const btnLogsRefresh = document.getElementById('btn-svc-logs-refresh');
    const logsLvl = document.getElementById('svc-logs-level-filter');
    const logsSearch = document.getElementById('svc-logs-search-input');
    if (btnLogsRefresh) btnLogsRefresh.addEventListener('click', refreshServiceLogsUI);
    if (logsLvl) logsLvl.addEventListener('change', refreshServiceLogsUI);
    if (logsSearch) {
        logsSearch.addEventListener('keydown', (e) => {
            if (e.key === 'Enter') {
                e.preventDefault();
                refreshServiceLogsUI();
            }
        });
    }

    const btnTestMail = document.getElementById('btn-svc-mail-test');
    if (btnTestMail) {
        btnTestMail.addEventListener('click', async () => {
            btnTestMail.disabled = true;
            try {
                if (autoSaveFn) await autoSaveFn(true);
                const fn = window.go?.main?.App?.TestShareServiceMail || TestShareServiceMail;
                await fn(collectShareServiceConfigFromUI());
                await showAppAlert(t('settings_svc_mail_test_ok', 'Test e-postası başarıyla gönderildi!'), t('title_success', 'Başarılı'));
            } catch (err) {
                await showAppAlert(err?.message || String(err), t('title_error', 'Hata'));
            } finally {
                btnTestMail.disabled = false;
            }
        });
    }

    const btnSendNow = document.getElementById('btn-svc-mail-send-now');
    if (btnSendNow) {
        btnSendNow.addEventListener('click', async () => {
            btnSendNow.disabled = true;
            try {
                if (autoSaveFn) await autoSaveFn(true);
                const fn = window.go?.main?.App?.SendShareServiceReportNow || SendShareServiceReportNow;
                await fn();
                await refreshShareServiceStatusUI();
                await showAppAlert(t('settings_svc_mail_send_ok', 'Paylaşım raporu başarıyla gönderildi!'), t('title_success', 'Başarılı'));
            } catch (err) {
                await showAppAlert(err?.message || String(err), t('title_error', 'Hata'));
            } finally {
                btnSendNow.disabled = false;
            }
        });
    }
}
