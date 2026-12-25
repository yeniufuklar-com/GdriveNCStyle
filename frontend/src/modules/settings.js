// frontend/src/modules/settings.js
// Settings, Configuration, Modals and Speed/Worker sliders module

import { GetConfig, SaveConfig } from '../../wailsjs/go/main/App.js';
import { Quit } from '../../wailsjs/runtime/runtime.js';
import { state } from './state.js';
import { t, tf } from './i18n.js';
import { providerIconHtml } from './sourceIdentity.js';
import { showAppAlert } from './dialogs.js';
import { logAction } from './logger.js';
import { normalizeAutoHideSec } from './progressAutoHideCore.js';
import {
    setupServiceSettingsUI,
    collectShareServiceConfigFromUI,
    refreshShareServiceStatusUI,
    refreshServiceLogsUI,
    stopServiceStatusPolling
} from './serviceSettings.js';
import {
    setupCloudRelaySettingsUI,
    collectCloudRelayConfigFromUI,
    refreshCloudRelaySupervisorStatusUI,
    resetCloudRelayAdminGate
} from './cloudRelaySettings.js';

let autoSaveTimer = null;
let tailscaleLoginPollTimer = null;
let lastTailscaleCaps = null;

// With the share service running, logging out also drops its Tailscale guests.
export function tailscaleLogoutConfirmText(caps) {
    const base = t('settings_ncshare_uninstall_ts_confirm') || 'Tailscale oturumunu kapatmak ve Funnel özelliğini devre dışı bırakmak istediğinize emin misiniz?';
    if (!caps?.tailscale_via_service) return base;
    return `${base}\n\n${t('settings_ncshare_uninstall_ts_service_note', 'Tailscale üzerinden bağlı misafirlerin bağlantısı kesilecek.')}`;
}

// States in which the login can neither be told nor changed.
const TAILSCALE_SERVICE_STATES = {
    busy: ['settings_ncshare_ts_busy', '⏳ Gömülü Tailscale şu anda başka bir süreçte kullanılıyor'],
    unavailable: ['settings_ncshare_ts_unavailable', '⚠️ Tailscale durumu alınamıyor (paylaşım servisi yanıt vermiyor)'],
    outdated: ['settings_ncshare_ts_service_outdated', "⚠️ Paylaşım servisi eski: Tailscale'i yönetmek için servisi güncelleyin"]
};

function stopTailscaleLoginPolling() {
    if (tailscaleLoginPollTimer) {
        clearInterval(tailscaleLoginPollTimer);
        tailscaleLoginPollTimer = null;
    }
}

function startTailscaleLoginPolling(waitForFunnel = false) {
    stopTailscaleLoginPolling();
    let attempts = 0;
    const maxAttempts = 45; // 90 seconds at 2s interval
    tailscaleLoginPollTimer = setInterval(async () => {
        attempts += 1;
        const settingsModal = document.getElementById('settings-modal');
        if (attempts > maxAttempts || (settingsModal && settingsModal.style.display === 'none')) {
            stopTailscaleLoginPolling();
            return;
        }
        const caps = await refreshNCShareTunnelCapabilities();
        if (caps && (waitForFunnel ? caps.tailscale_funnel_ready : caps.tailscale_logged_in)) {
            stopTailscaleLoginPolling();
        }
    }, 2000);
}

export function getVisibleTabsFromUI() {
    return {
        download: Boolean(document.getElementById('show-tab-download-checkbox')?.checked),
        upload: Boolean(document.getElementById('show-tab-upload-checkbox')?.checked),
        compare: Boolean(document.getElementById('show-tab-compare-checkbox')?.checked),
        gmail: Boolean(document.getElementById('show-tab-gmail-checkbox')?.checked)
    };
}

export function isTabVisible(tabName, visibleTabs = state.visibleTabs) {
    if (tabName === 'ncommander') return true;
    if (!visibleTabs || typeof visibleTabs !== 'object') return false;
    return Boolean(visibleTabs[tabName]);
}

export function applyVisibleTabs(visibleTabs, switchTabFn = null) {
    const vt = {
        download: Boolean(visibleTabs?.download),
        upload: Boolean(visibleTabs?.upload),
        compare: Boolean(visibleTabs?.compare),
        gmail: Boolean(visibleTabs?.gmail)
    };
    state.visibleTabs = vt;

    const checkboxes = {
        download: document.getElementById('show-tab-download-checkbox'),
        upload: document.getElementById('show-tab-upload-checkbox'),
        compare: document.getElementById('show-tab-compare-checkbox'),
        gmail: document.getElementById('show-tab-gmail-checkbox')
    };
    Object.entries(checkboxes).forEach(([key, el]) => {
        if (el) el.checked = vt[key];
    });

    const buttons = {
        download: document.getElementById('tab-btn-download'),
        upload: document.getElementById('tab-btn-upload'),
        compare: document.getElementById('tab-btn-compare'),
        gmail: document.getElementById('tab-btn-gmail')
    };
    Object.entries(buttons).forEach(([key, btn]) => {
        if (btn) btn.style.display = vt[key] ? '' : 'none';
    });

    const navEl = document.getElementById('main-tab-nav') || document.querySelector('.tab-nav');
    const anyOptionalVisible = vt.download || vt.upload || vt.compare || vt.gmail;
    if (navEl) {
        navEl.style.display = anyOptionalVisible ? '' : 'none';
    }
    const ncBadgeEl = document.getElementById('nc-toolbar-app-badge') || document.querySelector('.nc-app-badge');
    if (ncBadgeEl) {
        ncBadgeEl.style.display = anyOptionalVisible ? 'none' : '';
    }

    if (state.activeTab && state.activeTab !== 'ncommander' && !vt[state.activeTab]) {
        if (typeof switchTabFn === 'function') {
            switchTabFn('ncommander', true);
        } else {
            state.activeTab = 'ncommander';
        }
    }

    return vt;
}

export function autoSaveConfig(immediate = false) {
    if (autoSaveTimer) {
        clearTimeout(autoSaveTimer);
        autoSaveTimer = null;
    }

    if (immediate) {
        return executeSaveConfig();
    }

    return new Promise((resolve) => {
        autoSaveTimer = setTimeout(async () => {
            await executeSaveConfig();
            resolve();
        }, 300);
    });
}

// Converts slider position (0..100) to speed in MB/s (0..10000)
export function sliderPosToSpeedMBps(pos) {
    const p = parseInt(pos, 10) || 0;
    if (p <= 0) return 0; // Unlimited
    if (p <= 40) {
        // Tier 1: 1..40 -> 1..100 MB/s
        return Math.max(1, Math.round((p / 40) * 100));
    }
    if (p <= 76) {
        // Tier 2: 41..76 -> 125..1000 MB/s (25 MB/s steps)
        return 100 + (p - 40) * 25;
    }
    // Tier 3: 77..100 -> 1000..10000 MB/s (375 MB/s steps, rounded to 250 MB/s)
    const raw = 1000 + ((p - 76) / 24) * 9000;
    return Math.min(10000, Math.round(raw / 250) * 250);
}

// Converts speed in MB/s (0..10000) to slider position (0..100)
export function speedMBpsToSliderPos(mbps) {
    const m = parseInt(mbps, 10) || 0;
    if (m <= 0) return 0;
    if (m <= 100) {
        return Math.max(1, Math.min(40, Math.round((m / 100) * 40)));
    }
    if (m <= 1000) {
        return Math.min(76, 40 + Math.round((m - 100) / 25));
    }
    const clamped = Math.min(10000, m);
    return Math.min(100, 76 + Math.round(((clamped - 1000) / 9000) * 24));
}

export function getEffectiveMaxSpeedMBps() {
    const maxSpeedSlider = document.getElementById('max-speed-slider');
    if (!maxSpeedSlider) return 0;
    if (maxSpeedSlider.dataset && typeof maxSpeedSlider.dataset.mbps !== 'undefined') {
        const dVal = parseInt(maxSpeedSlider.dataset.mbps, 10);
        if (!isNaN(dVal) && dVal >= 0) return Math.min(10000, dVal);
    }
    return sliderPosToSpeedMBps(maxSpeedSlider.value);
}

async function executeSaveConfig() {
    const localPathInput = document.getElementById('local-path-input');
    const enableLoggingCheckbox = document.getElementById('enable-logging-checkbox');
    const logLevelSelect = document.getElementById('log-level-select');
    const minimizeToTrayCheckbox = document.getElementById('minimize-to-tray-checkbox');
    const enableNotificationsCheckbox = document.getElementById('enable-notifications-checkbox');
    const uploadTargetDriveIDInput = document.getElementById('upload-target-drive-id');
    const downloadConflictModeSelect = document.getElementById('download-conflict-mode-select');
    const uploadConflictModeSelect = document.getElementById('upload-conflict-mode-select');
    const concurrentWorkersSlider = document.getElementById('concurrent-workers-slider');
    const concurrencyModeSelect = document.getElementById('concurrency-mode-select');
    const maxSpeedSlider = document.getElementById('max-speed-slider');
    const gmailTargetFolderIDInput = document.getElementById('gmail-target-folder-id');
    const gmailTargetFolderInput = document.getElementById('gmail-target-folder-input');
    const gmailAllowedExt = document.getElementById('gmail-allowed-ext');
    const gmailStartDate = document.getElementById('gmail-start-date');
    const gmailEndDate = document.getElementById('gmail-end-date');
    const gmailNDaysBefore = document.getElementById('gmail-ndays-before');
    const gmailSenderFilter = document.getElementById('gmail-sender-filter');
    const gmailProcessLabel = document.getElementById('gmail-process-label');
    const gmailSaveBodyAsImage = document.getElementById('gmail-save-body-as-image');

    const localSyncPath = localPathInput ? localPathInput.value.trim() : '';
    const enableLogging = enableLoggingCheckbox ? enableLoggingCheckbox.checked : true;
    const minimizeToTray = minimizeToTrayCheckbox ? minimizeToTrayCheckbox.checked : true;
    const enableNotifications = enableNotificationsCheckbox ? enableNotificationsCheckbox.checked : true;
    const autoHideInput = document.getElementById('progress-autohide-sec-input');
    const progressAutoHideSec = normalizeAutoHideSec(autoHideInput ? autoHideInput.value : undefined);
    if (autoHideInput) autoHideInput.value = String(progressAutoHideSec);
    const uploadTargetDriveID = (uploadTargetDriveIDInput && uploadTargetDriveIDInput.value.trim()) || 'root';

    const groupingRadio = document.querySelector('input[name="gmail-grouping-type"]:checked');
    const groupingType = groupingRadio ? groupingRadio.value : 'subject_grouped';
    const vt = state.visibleTabs || getVisibleTabsFromUI();

    const cfgObj = {
        drive_folder_id: state.configuredRootID || 'root',
        local_sync_path: localSyncPath,
        download_selected_targets: state.downloadSelectedTargets || {},
        enable_file_logging: enableLogging,
        log_level: logLevelSelect ? logLevelSelect.value : 'normal',
        minimize_to_tray: minimizeToTray,
        enable_notifications: enableNotifications,
        progress_auto_hide_sec: progressAutoHideSec,
        upload_target_drive_id: uploadTargetDriveID,
        upload_target_drive_name: state.uploadTargetDriveName || 'Google Drive Kök (root)',
        upload_local_paths: state.uploadLocalPaths || [],
        upload_item_custom_states: state.uploadItemCustomStates || {},
        upload_path_selections: state.uploadPathSelections || {},
        active_tab: state.activeTab || 'ncommander',
        show_tab_download: Boolean(vt.download),
        show_tab_upload: Boolean(vt.upload),
        show_tab_compare: Boolean(vt.compare),
        show_tab_gmail: Boolean(vt.gmail),
        selected_language: state.currentLang || 'tr',
        download_conflict_mode: downloadConflictModeSelect ? downloadConflictModeSelect.value : 'smart_skip',
        upload_conflict_mode: uploadConflictModeSelect ? uploadConflictModeSelect.value : 'smart_skip',
        concurrent_workers: concurrentWorkersSlider ? parseInt(concurrentWorkersSlider.value) || 6 : 6,
        concurrency_mode: normalizeConcurrencyMode(concurrencyModeSelect ? concurrencyModeSelect.value : 'fixed'),
        max_speed_mbps: getEffectiveMaxSpeedMBps(),
        gmail_target_drive_folder_id: gmailTargetFolderIDInput ? gmailTargetFolderIDInput.value.trim() : '',
        gmail_target_drive_folder_name: (gmailTargetFolderInput && gmailTargetFolderInput.value.trim()) || 'Gelen Maillerim',
        gmail_grouping_type: groupingType,
        gmail_allowed_extensions: gmailAllowedExt ? gmailAllowedExt.value.trim() : '',
        gmail_start_date: gmailStartDate ? gmailStartDate.value.trim() : '',
        gmail_end_date: gmailEndDate ? gmailEndDate.value.trim() : '',
        gmail_ndays_before: gmailNDaysBefore ? parseInt(gmailNDaysBefore.value) || 30 : 30,
        gmail_email_filter: gmailSenderFilter ? gmailSenderFilter.value.trim() : '',
        gmail_process_label_name: (gmailProcessLabel && gmailProcessLabel.value.trim()) || "Drive'a Kaydedildi",
        gmail_save_body_as_image: gmailSaveBodyAsImage ? gmailSaveBodyAsImage.checked : false,
        nc_theme: state.config?.nc_theme || (typeof localStorage !== 'undefined' && localStorage.getItem('nc_current_theme') ? (() => { try { return JSON.parse(localStorage.getItem('nc_current_theme')); } catch(_) { return null; } })() : null),
        nc_theme_slots: state.config?.nc_theme_slots || (typeof localStorage !== 'undefined' && localStorage.getItem('nc_theme_slots') ? (() => { try { return JSON.parse(localStorage.getItem('nc_theme_slots')); } catch(_) { return null; } })() : null),
        nc_column_config: state.config?.nc_column_config || null,
        nc_conflict_mode: state.config?.nc_conflict_mode || 'smart_skip',
        drive_tree_sort_order: state.driveTreeSortOrder || 'name_desc',
        log_height: state.logHeight || (typeof localStorage !== 'undefined' ? parseInt(localStorage.getItem('gdrive_log_height'), 10) || 180 : 180),
        ncshare_public_host: (document.getElementById('ncshare-public-host')?.value || '').trim(),
        ncshare_fixed_port: (() => {
            const raw = document.getElementById('ncshare-fixed-port')?.value;
            if (raw === undefined || raw === null || String(raw).trim() === '') return 49821;
            const parsed = parseInt(raw, 10);
            if (isNaN(parsed) || parsed < 0 || parsed > 65535) return 0;
            return parsed;
        })(),
        ncshare_include_public_ip: document.getElementById('ncshare-include-public-ip')?.checked ?? true,
        ncshare_enable_upnp: document.getElementById('ncshare-enable-upnp')?.checked ?? true,
        ncshare_tunnel_provider: document.getElementById('ncshare-tunnel-provider')?.value || 'auto',
        ncshare_tailscale_auth_key: (document.getElementById('ncshare-tailscale-auth-key')?.value || '').trim(),
        ncshare_cloudflare_token: (document.getElementById('ncshare-cloudflare-token')?.value || '').trim(),
        share_service: collectShareServiceConfigFromUI(),
        cloud_relay: collectCloudRelayConfigFromUI()
    };

    if (state.config) {
        Object.assign(state.config, cfgObj);
    }

    try {
        await SaveConfig(cfgObj);
    } catch (err) {
        console.error("AutoSaveConfig hatası:", err);
    }
}

// WP3: "fixed" (default) or "auto" concurrency; anything else is "fixed".
export function normalizeConcurrencyMode(mode) {
    return String(mode || '').trim().toLowerCase() === 'auto' ? 'auto' : 'fixed';
}

export function getConcurrencyMode() {
    const sel = document.getElementById('concurrency-mode-select');
    return normalizeConcurrencyMode(sel ? sel.value : 'fixed');
}

// WP3: running auto-mode status from a progress payload, e.g. "Otomatik: 5/12";
// '' in fixed mode or for malformed values (only integers reach the text).
export function formatConcurrencyStatus(p) {
    if (!p || p.concurrency_mode !== 'auto') return '';
    const cur = parseInt(p.concurrency_limit, 10);
    const max = parseInt(p.concurrency_max, 10);
    if (!Number.isFinite(cur) || !Number.isFinite(max) || cur < 1 || max < 1 || cur > max) return '';
    const tpl = t('concurrency_auto_status') || 'Otomatik: {current}/{max}';
    return String(tpl).replace('{current}', String(cur)).replace('{max}', String(max));
}

export function updateConcurrentWorkersDisplay(val) {
    const concurrentWorkersVal = document.getElementById('concurrent-workers-val');
    if (!concurrentWorkersVal) return;
    const count = parseInt(val) || 6;
    const unit = t('unit_workers', 'İş Parçacığı');
    // Auto mode: the slider is the upper bound ("up to 12 workers").
    const prefix = getConcurrencyMode() === 'auto' ? `${t('concurrency_upto', 'en fazla')} ` : '';
    concurrentWorkersVal.textContent = `${prefix}${count} ${unit}`;
}

export function updateMaxSpeedDisplay(mbps) {
    const maxSpeedVal = document.getElementById('max-speed-val');
    if (!maxSpeedVal) return;
    const speed = parseInt(mbps, 10) || 0;
    if (speed <= 0) {
        maxSpeedVal.textContent = t('opt_speed_unlimited') || 'Sınırsız';
        maxSpeedVal.style.color = '#0d9488';
    } else if (speed >= 1000) {
        const gbps = Number((speed / 1000).toFixed(2));
        maxSpeedVal.textContent = `${speed} MB/s (${gbps} GB/s)`;
        maxSpeedVal.style.color = '#2563eb';
    } else {
        maxSpeedVal.textContent = `${speed} MB/s`;
        maxSpeedVal.style.color = '#2563eb';
    }
}

export function setupSortControls(onSortChanged) {
    const sortSelects = document.querySelectorAll('.drive-tree-sort-select');
    sortSelects.forEach(select => {
        select.value = state.driveTreeSortOrder;
        select.addEventListener('change', (e) => {
            state.driveTreeSortOrder = e.target.value;
            localStorage.setItem('drive_tree_sort_order', state.driveTreeSortOrder);
            sortSelects.forEach(s => s.value = state.driveTreeSortOrder);
            if (typeof onSortChanged === 'function') {
                onSortChanged();
            }
        });
    });
}

export function setupSettingsUI(switchTabFn = null) {
    const btnOpenSettings = document.getElementById('btn-open-settings');
    const settingsModal = document.getElementById('settings-modal');
    const btnCloseSettingsModal = document.getElementById('btn-close-settings-modal');
    const btnSaveAndCloseSettings = document.getElementById('btn-save-and-close-settings');
    const btnSaveSettings = document.getElementById('btn-save-settings');
    const btnClearLog = document.getElementById('btn-clear-log');
    const logConsole = document.getElementById('log-console');

    const concurrentWorkersSlider = document.getElementById('concurrent-workers-slider');
    const minimizeToTrayCheckbox = document.getElementById('minimize-to-tray-checkbox');
    const enableNotificationsCheckbox = document.getElementById('enable-notifications-checkbox');
    const enableLoggingCheckbox = document.getElementById('enable-logging-checkbox');
    const downloadConflictModeSelect = document.getElementById('download-conflict-mode-select');
    const uploadConflictModeSelect = document.getElementById('upload-conflict-mode-select');

    if (btnOpenSettings && settingsModal) {
        btnOpenSettings.addEventListener('click', () => {
            settingsModal.style.display = 'flex';
            loadAndRenderGDriveAccounts();
            loadAndRenderDropboxAccounts();
            refreshNCShareTunnelCapabilities();
            refreshShareServiceStatusUI();
            refreshServiceLogsUI();
            resetCloudRelayAdminGate();
            refreshCloudRelaySupervisorStatusUI();
        });
    }
    setupServiceSettingsUI(autoSaveConfig);
    setupCloudRelaySettingsUI(autoSaveConfig);

    const btnInstallCf = document.getElementById('btn-install-cloudflared');
    if (btnInstallCf) {
        btnInstallCf.addEventListener('click', async () => {
            const origText = btnInstallCf.textContent;
            btnInstallCf.disabled = true;
            btnInstallCf.textContent = t('settings_ncshare_installing_cf') || '⏳ Kuruluyor...';
            try {
                if (window.go?.main?.App?.NCInstallCloudflared) {
                    const installedPath = await window.go.main.App.NCInstallCloudflared();
                    await refreshNCShareTunnelCapabilities();
                    showAppAlert(`${t('settings_ncshare_cf_installed_msg') || 'cloudflared başarıyla kuruldu:'} ${installedPath}`, t('title_success') || 'Başarılı');
                }
            } catch (err) {
                showAppAlert(`${t('cf_install_failed', 'cloudflared kurulumu başarısız')}: ${err?.message || String(err)}`, t('title_error') || 'Hata');
            } finally {
                btnInstallCf.disabled = false;
                if (origText) btnInstallCf.textContent = origText;
            }
        });
    }

    const btnUninstallCf = document.getElementById('btn-uninstall-cloudflared');
    if (btnUninstallCf) {
        btnUninstallCf.addEventListener('click', async () => {
            if (!confirm(t('settings_ncshare_uninstall_cf_confirm') || 'cloudflared dosyasını kaldırmak istediğinize emin misiniz?')) {
                return;
            }
            btnUninstallCf.disabled = true;
            try {
                if (window.go?.main?.App?.NCUninstallCloudflared) {
                    await window.go.main.App.NCUninstallCloudflared();
                    await refreshNCShareTunnelCapabilities();
                    showAppAlert(t('settings_ncshare_cf_uninstalled_msg') || 'cloudflared başarıyla kaldırıldı.', t('title_success') || 'Başarılı');
                }
            } catch (err) {
                showAppAlert(err?.message || String(err), t('title_error') || 'Hata');
            } finally {
                btnUninstallCf.disabled = false;
            }
        });
    }

    const btnLoginTs = document.getElementById('btn-login-tailscale');
    if (btnLoginTs) {
        btnLoginTs.addEventListener('click', async () => {
            const origText = btnLoginTs.textContent;
            btnLoginTs.disabled = true;
            btnLoginTs.textContent = t('settings_ncshare_installing_ts') || '⏳ Bağlanılıyor...';
            try {
                const authKey = (document.getElementById('ncshare-tailscale-auth-key')?.value || '').trim();
                if (window.go?.main?.App?.NCLoginTailscale) {
                    const res = await window.go.main.App.NCLoginTailscale(authKey);
                    const caps = await refreshNCShareTunnelCapabilities();
                    if (res && res.startsWith('http') && (!caps || !caps.tailscale_logged_in)) {
                        startTailscaleLoginPolling();
                        showAppAlert(tf('ts_login_opened', 'Tarayıcıda Tailscale giriş sayfası açıldı:\n{url}\n\nTarayıcıdan girişi onayladığınızda buradaki durum otomatik olarak güncellenecektir.', { url: res }), t('ts_login_title', 'Tailscale Girişi'));
                    } else {
                        stopTailscaleLoginPolling();
                        showAppAlert(`${t('ts_embedded_active', 'Gömülü Tailscale bağlantısı aktif')}: ${res}`, t('title_success') || 'Başarılı');
                    }
                }
            } catch (err) {
                showAppAlert(`${t('ts_login_failed', 'Tailscale girişi başarısız')}: ${err?.message || String(err)}`, t('title_error') || 'Hata');
            } finally {
                btnLoginTs.disabled = false;
                if (origText) btnLoginTs.textContent = origText;
            }
        });
    }

    const btnEnableFunnel = document.getElementById('btn-enable-tailscale-funnel');
    if (btnEnableFunnel) {
        btnEnableFunnel.addEventListener('click', async () => {
            btnEnableFunnel.disabled = true;
            try {
                if (window.go?.main?.App?.NCEnableTailscaleFunnel) {
                    const res = await window.go.main.App.NCEnableTailscaleFunnel();
                    const caps = await refreshNCShareTunnelCapabilities();
                    if (res === 'enabled' || (caps && caps.tailscale_funnel_ready)) {
                        stopTailscaleLoginPolling();
                        showAppAlert(t('ts_funnel_enabled', 'Tailscale Funnel ve HTTPS etkinleştirildi!'), t('title_success') || 'Başarılı');
                    } else if (res && res.startsWith('http')) {
                        startTailscaleLoginPolling(true);
                        showAppAlert(tf('ts_funnel_page_opened', 'Tarayıcıda Tailscale Funnel / HTTPS ayar sayfası açıldı:\n{url}\n\nSayfada "Enable HTTPS" ve Funnel iznini onayladıktan sonra buradaki durum otomatik güncellenecektir.', { url: res }), t('ts_funnel_enable_title', 'Tailscale Funnel Etkinleştir'));
                    }
                }
            } catch (err) {
                showAppAlert(`${t('ts_funnel_failed', 'Tailscale Funnel etkinleştirilemedi')}: ${err?.message || String(err)}`, t('title_error') || 'Hata');
            } finally {
                btnEnableFunnel.disabled = false;
            }
        });
    }

    const btnLogoutTs = document.getElementById('btn-uninstall-tailscale');
    if (btnLogoutTs) {
        btnLogoutTs.addEventListener('click', async () => {
            if (!confirm(tailscaleLogoutConfirmText(lastTailscaleCaps))) {
                return;
            }
            btnLogoutTs.disabled = true;
            stopTailscaleLoginPolling();
            try {
                const logoutFn = window.go?.main?.App?.NCLogoutTailscale || window.go?.main?.App?.NCUninstallTailscale;
                if (logoutFn) {
                    await logoutFn();
                    const authInp = document.getElementById('ncshare-tailscale-auth-key');
                    if (authInp && authInp.value) {
                        authInp.value = '';
                        await executeSaveConfig();
                    }
                    await refreshNCShareTunnelCapabilities();
                    showAppAlert(t('settings_ncshare_ts_uninstalled_msg') || 'Tailscale oturumu kapatıldı ve Funnel devre dışı bırakıldı.', t('title_success') || 'Başarılı');
                }
            } catch (err) {
                showAppAlert(err?.message || String(err), t('title_error') || 'Hata');
            } finally {
                btnLogoutTs.disabled = false;
            }
        });
    }

    ['ncshare-public-host', 'ncshare-fixed-port', 'ncshare-include-public-ip', 'ncshare-enable-upnp', 'ncshare-tunnel-provider', 'ncshare-tailscale-auth-key', 'ncshare-cloudflare-token'].forEach(id => {
        const el = document.getElementById(id);
        if (el) {
            el.addEventListener('change', () => autoSaveConfig());
        }
    });

    ['show-tab-download-checkbox', 'show-tab-upload-checkbox', 'show-tab-compare-checkbox', 'show-tab-gmail-checkbox'].forEach(id => {
        const el = document.getElementById(id);
        if (el) {
            el.addEventListener('change', () => {
                const nextVisible = getVisibleTabsFromUI();
                applyVisibleTabs(nextVisible, switchTabFn);
                autoSaveConfig();
            });
        }
    });

    const tabCtxMenu = document.getElementById('tab-header-context-menu');
    const tabCtxHideItem = document.getElementById('ctx-tab-hide');
    if (tabCtxMenu && tabCtxHideItem) {
        let ctxTargetTabKey = null;
        const hideTabHeaderMenu = () => {
            tabCtxMenu.style.display = 'none';
            ctxTargetTabKey = null;
        };

        const optionalTabButtons = [
            { key: 'download', id: 'tab-btn-download' },
            { key: 'upload', id: 'tab-btn-upload' },
            { key: 'compare', id: 'tab-btn-compare' },
            { key: 'gmail', id: 'tab-btn-gmail' }
        ];

        optionalTabButtons.forEach(({ key, id }) => {
            const btn = document.getElementById(id);
            if (!btn) return;
            btn.addEventListener('contextmenu', (e) => {
                e.preventDefault();
                e.stopPropagation();
                ctxTargetTabKey = key;
                const maxX = Math.max(8, (window.innerWidth || 800) - 180);
                const maxY = Math.max(8, (window.innerHeight || 600) - 60);
                tabCtxMenu.style.left = `${Math.min(e.clientX, maxX)}px`;
                tabCtxMenu.style.top = `${Math.min(e.clientY, maxY)}px`;
                tabCtxMenu.style.display = 'block';
            });
        });

        tabCtxHideItem.addEventListener('click', (e) => {
            e.stopPropagation();
            if (!ctxTargetTabKey) {
                hideTabHeaderMenu();
                return;
            }
            const nextVisible = {
                ...(state.visibleTabs || getVisibleTabsFromUI()),
                [ctxTargetTabKey]: false
            };
            applyVisibleTabs(nextVisible, switchTabFn);
            autoSaveConfig();
            hideTabHeaderMenu();
        });

        document.addEventListener('click', (e) => {
            if (tabCtxMenu.style.display !== 'none' && !tabCtxMenu.contains(e.target)) {
                hideTabHeaderMenu();
            }
        });
        document.addEventListener('contextmenu', (e) => {
            if (tabCtxMenu.style.display !== 'none' && !optionalTabButtons.some(({ id }) => e.target?.closest?.(`#${id}`))) {
                hideTabHeaderMenu();
            }
        });
        document.addEventListener('keydown', (e) => {
            if (e.key === 'Escape' && tabCtxMenu.style.display !== 'none') {
                hideTabHeaderMenu();
            }
        });
    }

    const btnAddAcc = document.getElementById('btn-add-gdrive-account');
    if (btnAddAcc) {
        btnAddAcc.onclick = async () => {
            try {
                showAppAlert(t('acc_add_browser_opening', 'Tarayıcı açılıyor. Lütfen eklemek istediğiniz Google hesabına giriş yapıp izin verin...'), t('google_login_title', 'Google Girişi'));
                if (window.go?.main?.App?.AddNewGDriveAccount) {
                    const newAcc = await window.go.main.App.AddNewGDriveAccount();
                    if (newAcc) {
                        await loadAndRenderGDriveAccounts();
                        if (window.ncReloadGDriveAccounts) window.ncReloadGDriveAccounts();
                        showAppAlert(`${t('acc_added', 'Yeni hesap başarıyla eklendi')}: ${newAcc.email || newAcc.display_name}`, t('title_success', 'Başarılı'));
                    }
                }
            } catch (err) {
                showAppAlert(`${t('acc_add_failed', 'Hesap eklenemedi')}: ${err.message || String(err)}`, t('title_error', 'Hata'));
            }
        };
    }

    ['btn-add-dropbox-full', 'guide-dbx-add-full'].forEach(id => {
        const btn = document.getElementById(id);
        if (btn) btn.onclick = () => addDropboxAccount('full');
    });
    ['btn-add-dropbox-appfolder', 'guide-dbx-add-appfolder'].forEach(id => {
        const btn = document.getElementById(id);
        if (btn) btn.onclick = () => addDropboxAccount('app_folder');
    });
    setupDropboxGuide();

    if (btnCloseSettingsModal && settingsModal) {
        btnCloseSettingsModal.addEventListener('click', () => {
            stopTailscaleLoginPolling();
            stopServiceStatusPolling();
            settingsModal.style.display = 'none';
            resetCloudRelayAdminGate();
        });
    }

    if (btnSaveAndCloseSettings && settingsModal) {
        btnSaveAndCloseSettings.addEventListener('click', async () => {
            try {
                await autoSaveConfig(true);
                stopTailscaleLoginPolling();
                stopServiceStatusPolling();
                settingsModal.style.display = 'none';
                resetCloudRelayAdminGate();
                logAction('INFO', t('msg_config_saved') || 'Ayarlar kaydedildi.');
                await showAppAlert(t('msg_config_saved') || 'Ayarlar başarıyla kaydedildi!');
            } catch (err) {
                logAction('ERROR', tf('log_ui_settings_01', 'Ayarlar kaydedilemedi: {p0}', { p0: err }));
            }
        });
    }

    if (settingsModal) {
        settingsModal.addEventListener('click', (e) => {
            if (e.target === settingsModal) {
                stopTailscaleLoginPolling();
                stopServiceStatusPolling();
                settingsModal.style.display = 'none';
                resetCloudRelayAdminGate();
            }
        });
    }

    if (btnSaveSettings) {
        btnSaveSettings.addEventListener('click', async () => {
            try {
                await autoSaveConfig();
                logAction('INFO', t('msg_config_saved') || 'Ayarlar kaydedildi.');
                await showAppAlert(t('msg_config_saved') || 'Ayarlar başarıyla kaydedildi!');
            } catch (err) {
                logAction('ERROR', tf('log_ui_settings_01', 'Ayarlar kaydedilemedi: {p0}', { p0: err }));
            }
        });
    }

    if (btnClearLog && logConsole) {
        btnClearLog.addEventListener('click', () => {
            const consoleEl = document.getElementById('log-console');
            if (consoleEl) consoleEl.innerHTML = '';
            logAction('INFO', t('log_log_cleared'));
        });
    }

    if (concurrentWorkersSlider) {
        concurrentWorkersSlider.addEventListener('input', (e) => {
            updateConcurrentWorkersDisplay(e.target.value);
        });
        concurrentWorkersSlider.addEventListener('change', autoSaveConfig);
    }
    const concurrencyModeSelect = document.getElementById('concurrency-mode-select');
    if (concurrencyModeSelect) {
        concurrencyModeSelect.addEventListener('change', () => {
            if (concurrentWorkersSlider) updateConcurrentWorkersDisplay(concurrentWorkersSlider.value);
            autoSaveConfig();
        });
    }

    if (minimizeToTrayCheckbox) {
        minimizeToTrayCheckbox.addEventListener('change', autoSaveConfig);
    }
    const progressAutoHideInput = document.getElementById('progress-autohide-sec-input');
    if (progressAutoHideInput) {
        progressAutoHideInput.addEventListener('change', autoSaveConfig);
    }
    if (enableNotificationsCheckbox) {
        enableNotificationsCheckbox.addEventListener('change', autoSaveConfig);
    }
    if (enableLoggingCheckbox) {
        enableLoggingCheckbox.addEventListener('change', autoSaveConfig);
    }
    const logLevelSelect = document.getElementById('log-level-select');
    if (logLevelSelect) {
        logLevelSelect.addEventListener('change', autoSaveConfig);
    }
    const btnOpenLogsFolder = document.getElementById('btn-open-logs-folder');
    if (btnOpenLogsFolder) {
        btnOpenLogsFolder.addEventListener('click', async () => {
            try {
                if (window.go?.main?.App?.OpenWorkingFolder) {
                    await window.go.main.App.OpenWorkingFolder('logs');
                }
            } catch (err) {
                console.error('Failed to open logs folder:', err);
            }
        });
    }
    if (downloadConflictModeSelect) {
        downloadConflictModeSelect.addEventListener('change', autoSaveConfig);
    }
    if (uploadConflictModeSelect) {
        uploadConflictModeSelect.addEventListener('change', autoSaveConfig);
    }

    // Setup Guide Modal Trigger Handlers
    const btnOpenGuideHeader = document.getElementById('btn-open-setup-guide');
    if (btnOpenGuideHeader) {
        btnOpenGuideHeader.addEventListener('click', () => {
            showSetupGuideModal();
        });
    }

    const btnSettingsOpenGuide = document.getElementById('btn-settings-open-guide');
    if (btnSettingsOpenGuide) {
        btnSettingsOpenGuide.addEventListener('click', () => {
            showSetupGuideModal();
        });
    }

    const guideCloseX = document.getElementById('guide-btn-close-x');
    if (guideCloseX) guideCloseX.addEventListener('click', hideSetupGuideModal);
    const guideSkip = document.getElementById('guide-btn-skip');
    if (guideSkip) guideSkip.addEventListener('click', hideSetupGuideModal);
    const guideDone = document.getElementById('guide-btn-done');
    if (guideDone) guideDone.addEventListener('click', hideSetupGuideModal);

    const guideModal = document.getElementById('modal-credentials-guide');
    if (guideModal) {
        guideModal.addEventListener('click', (e) => {
            if (e.target === guideModal) {
                hideSetupGuideModal();
            }
        });
    }

    const guideConsole = document.getElementById('guide-btn-open-console');
    if (guideConsole) {
        guideConsole.addEventListener('click', async () => {
            if (window.go?.main?.App?.OpenGoogleCloudConsole) {
                await window.go.main.App.OpenGoogleCloudConsole();
            }
        });
    }

    const guideSelectCreds = document.getElementById('guide-btn-select-credentials');
    if (guideSelectCreds) {
        guideSelectCreds.addEventListener('click', async () => {
            try {
                if (!window.go?.main?.App?.SelectAndImportCredentialsFile) return;
                const ok = await window.go.main.App.SelectAndImportCredentialsFile();
                if (ok) {
                    await updateGuideStatusUI();
                    showAppAlert(t('guide_credentials_imported_msg') || 'credentials.json dosyası başarıyla içe aktarıldı ve doğrulandı!', t('title_success', 'Başarılı'));
                }
            } catch (err) {
                showAppAlert(`${t('import_failed', 'Dosya içe aktarılamadı')}: ${err.message || String(err)}`, t('title_error', 'Hata'));
            }
        });
    }

    const guideOpenFolder = document.getElementById('guide-btn-open-folder');
    if (guideOpenFolder) {
        guideOpenFolder.addEventListener('click', async () => {
            if (window.go?.main?.App?.OpenWorkingFolder) {
                await window.go.main.App.OpenWorkingFolder('');
            }
        });
    }

    const guideAddAccount = document.getElementById('guide-btn-add-account');
    if (guideAddAccount) {
        guideAddAccount.addEventListener('click', async () => {
            try {
                const addFn = window.go?.main?.App?.AddNewAccount || window.go?.main?.App?.AddNewGDriveAccount;
                if (!addFn) return;
                showAppAlert(t('google_browser_opening', 'Tarayıcı açılıyor. Lütfen Google hesabınıza giriş yapıp izin verin...'), t('google_login_title', 'Google Girişi'));
                const prof = await addFn();
                if (prof) {
                    showAppAlert(`${t('google_connected', 'Google Hesabı başarıyla bağlandı')}: ${prof.email || prof.display_name}`, t('title_success', 'Başarılı'));
                    await loadAndRenderGDriveAccounts();
                    await updateGuideStatusUI();
                    if (window.ncReloadGDriveAccounts) window.ncReloadGDriveAccounts();
                }
            } catch (err) {
                showAppAlert(`${t('acc_add_failed2', 'Hesap ekleme başarısız')}: ${err.message || String(err)}`, t('title_error', 'Hata'));
            }
        });
    }
}

export async function updateGuideStatusUI() {
    try {
        if (!window.go?.main?.App?.GetSetupStatus) return;
        const status = await window.go.main.App.GetSetupStatus();
        const statusBox = document.getElementById('guide-credentials-status-box');
        const statusIcon = document.getElementById('guide-credentials-status-icon');
        const statusText = document.getElementById('guide-credentials-status-text');

        if (status && status.has_credentials) {
            if (statusBox) statusBox.style.background = 'rgba(16, 185, 129, 0.1)';
            if (statusIcon) statusIcon.textContent = '✅';
            if (statusText) {
                statusText.textContent = t('guide_credentials_found') || 'credentials.json başarıyla doğrulandı ve hazır.';
                statusText.style.color = '#059669';
            }
        } else {
            if (statusBox) statusBox.style.background = 'rgba(239, 68, 68, 0.08)';
            if (statusIcon) statusIcon.textContent = '⚠️';
            if (statusText) {
                statusText.textContent = t('guide_credentials_missing') || 'credentials.json henüz bulunamadı. Lütfen içe aktarın.';
                statusText.style.color = '#dc2626';
            }
        }
    } catch (_) {}
}

export async function showSetupGuideModal(tab = 'google') {
    const modal = document.getElementById('modal-credentials-guide');
    if (!modal) return;
    showGuideTab(tab);
    await updateGuideStatusUI();
    await refreshDropboxGuide();
    modal.style.display = 'flex';
}

export function hideSetupGuideModal() {
    const modal = document.getElementById('modal-credentials-guide');
    if (modal) modal.style.display = 'none';
}

// Data directory states that must not be followed by the setup guide: the
// user's accounts exist but are not (yet) in the data directory, so adding
// accounts now would only create a second, unrelated set.
const MIGRATION_BLOCKING_STATUSES = ['failed', 'elevated', 'datadir_unusable', 'other_instance'];
let migrationNoticePromise = null;

export async function checkAndShowInitialSetupGuide() {
    try {
        if (!window.go?.main?.App?.GetSetupStatus) return;
        // Never open the guide over (or behind) the migration notice: wait
        // until it was dismissed, and skip the guide entirely while the
        // migration is pending.
        if (migrationNoticePromise) {
            const shown = await migrationNoticePromise;
            if (MIGRATION_BLOCKING_STATUSES.includes(shown)) return;
        }
        const status = await window.go.main.App.GetSetupStatus();
        if (status && MIGRATION_BLOCKING_STATUSES.includes(status.migration_status)) return;
        if (status && (!status.has_credentials || !status.has_accounts)) {
            await showSetupGuideModal();
        }
    } catch (_) {}
}

// Fills {source}, {target} and {error}. A function replacer inserts the
// values literally (paths and error texts may contain "$&", "$1", "$'").
export function fillMigrationPlaceholders(text, status) {
    const values = {
        source: (status && status.migration_source) || '',
        target: (status && status.base_dir) || '',
        error: (status && status.migration_error) || ''
    };
    return String(text || '').replace(/\{(source|target|error)\}/g, (_, key) => values[key]);
}

const MIGRATION_NOTICES = {
    failed: ['datadir_migration_failed', 'Ayarlarınız ve hesaplarınız eski program klasöründen ({source}) yeni veri klasörüne ({target}) taşınamadı. Eski verileriniz silinmedi; uygulama bir sonraki açılışta taşımayı yeniden deneyecek. Yeni hesap eklemeden önce uygulamayı kapatıp yeniden açın. Ayrıntı: {error}'],
    cleanup_failed: ['datadir_migration_cleanup_failed', 'Verileriniz yeni veri klasörüne ({target}) taşındı, ancak bazı eski kopyalar ({source}) silinmedi: yeni klasördeki karşılıkları doğrulanamadı ya da taşımadan sonra değişti. Bu kopyalar program kaldırılırken de varsayılan olarak silinmez. Uygulamanın yeni konumda düzgün çalıştığını doğruladıktan sonra listelenen öğeleri elle silebilirsiniz. Ayrıntı: {error}'],
    shelved: ['datadir_migration_shelved', 'Verileriniz yeni veri klasörüne ({target}) taşındı. Bu klasörde önceki başarısız bir denemeden kalan dosyalar silinmedi, kenara alındı (14 gün saklanır): {error}'],
    elevated: ['datadir_migration_elevated', 'Uygulama yönetici olarak çalışıyor; verileriniz bu açılışta taşınmadı ve hiçbir şey silinmedi. Uygulamayı kapatıp normal kullanıcı olarak (yönetici olarak değil) yeniden açın. Eski veriler: {source}'],
    datadir_unusable: ['datadir_unusable', 'Kullanıcı veri klasörü oluşturulamadı; ayarlar ve hesaplar kaydedilemez. Program klasörü ({source}) yazılabilir değil. %LOCALAPPDATA% klasörünün erişilebilir olduğunu denetleyin.'],
    other_instance: ['datadir_other_instance', 'Başka bir GDrive Araçları penceresi açık ve verilerinizin yeni klasöre taşınması gerekiyor. Bu pencere kapanacak. Tüm GDrive Araçları pencerelerini kapatın: uygulama sistem tepsisine küçültülmüş olabilir; saatin yanındaki GDrive Araçları simgesine sağ tıklayıp Çık\'ı seçin. Simge yoksa Görev Yöneticisi\'nden GDriveTools.exe işlemini sonlandırın. Ardından uygulamayı yeniden açın.'],
    datadir_roaming: ['datadir_roaming', 'Yerel uygulama veri klasörü kullanılamadığı için (ya da verileriniz zaten oradadır) ayarlar dolaşan profil klasöründe tutuluyor: {target}']
};

// Statuses after whose notice this instance must close (another instance
// holds the old data in memory and would overwrite the migrated files).
const MIGRATION_QUIT_STATUSES = ['other_instance'];

// Windows installed layout: tells the user once per start about the data
// directory (migration failed / old copy not removed / elevated process /
// no usable per-user folder). Resolves with the status that was shown.
export function showDataDirMigrationNotice() {
    migrationNoticePromise = (async () => {
        try {
            if (!window.go?.main?.App?.GetSetupStatus) return '';
            const status = await window.go.main.App.GetSetupStatus();
            const kind = status && status.migration_status;
            const notice = kind && MIGRATION_NOTICES[kind];
            if (!notice) return kind || '';
            await showAppAlert(
                fillMigrationPlaceholders(t(notice[0]) || notice[1], status),
                t('datadir_migration_title') || 'Veri taşıma'
            );
            if (MIGRATION_QUIT_STATUSES.includes(kind)) {
                try { Quit(); } catch (_) {}
            }
            return kind;
        } catch (_) {
            return '';
        }
    })();
    return migrationNoticePromise;
}

function escapeHtml(str) {
    if (!str) return '';
    return String(str).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
}

export async function loadAndRenderGDriveAccounts() {
    const listEl = document.getElementById('gdrive-accounts-list');
    if (!listEl) return;

    try {
        if (!window.go?.main?.App?.GetGDriveAccounts) return;
        const accounts = await window.go.main.App.GetGDriveAccounts() || [];

        if (accounts.length === 0) {
            listEl.innerHTML = `<div style="font-size: 12px; color: var(--text-muted); text-align: center; padding: 10px;">${escapeHtml(t('acc_google_none', 'Bağlı Google Drive hesabı bulunmuyor. "➕ Google Hesabı Ekle" butonuna basarak bağlayabilirsiniz.'))}</div>`;
            return;
        }

        let html = '';
        accounts.forEach(acc => {
            const isDef = acc.is_default;
            const email = acc.email || acc.display_name || t('acc_google_generic', 'Google Hesabı');
            const name = acc.display_name && acc.display_name !== email ? ` (${acc.display_name})` : '';

            let quotaStr = '';
            let percent = 0;
            if (acc.storage_total > 0) {
                const usedGB = (acc.storage_used / (1024 * 1024 * 1024)).toFixed(1);
                const totalGB = (acc.storage_total / (1024 * 1024 * 1024)).toFixed(1);
                percent = Math.min(100, Math.round((acc.storage_used / acc.storage_total) * 100));
                quotaStr = `${usedGB} GB / ${totalGB} GB (%${percent})`;
            }

            html += `
                <div class="gdrive-account-card" style="display: flex; align-items: center; justify-content: space-between; padding: 7px 10px; background: var(--bg-card); border: 1px solid var(--border-color); border-radius: 6px; gap: 8px;">
                    <div style="flex: 1; min-width: 0;">
                        <div style="display: flex; align-items: center; gap: 6px; font-size: 12.5px; font-weight: 600; color: var(--text-color);">
                            <span class="cloud-account-provider-icon provider-gdrive" aria-hidden="true">${providerIconHtml('gdrive')}</span>
                            <span style="white-space: nowrap; overflow: hidden; text-overflow: ellipsis;">${escapeHtml(email)}${escapeHtml(name)}</span>
                            ${isDef ? '<span style="font-size: 10px; background: #2563eb; color: #fff; padding: 1px 6px; border-radius: 10px; font-weight: 600;">' + escapeHtml(t('acc_main_badge', 'ANA HESAP')) + '</span>' : ''}
                        </div>
                        ${acc.storage_total > 0 ? `
                            <div style="margin-top: 3px; display: flex; align-items: center; gap: 8px;">
                                <div style="flex: 1; height: 5px; background: #e2e8f0; border-radius: 3px; overflow: hidden;">
                                    <div style="width: ${percent}%; height: 100%; background: ${percent > 90 ? '#ef4444' : percent > 75 ? '#f59e0b' : '#10b981'};"></div>
                                </div>
                                <span style="font-size: 10.5px; color: var(--text-muted);">${quotaStr}</span>
                            </div>
                        ` : ''}
                    </div>
                    <div style="display: flex; align-items: center; gap: 4px; flex-shrink: 0;">
                        ${!isDef ? `
                            <button type="button" class="btn btn-outline btn-sm btn-set-default-acc" data-id="${escapeHtml(acc.id)}" style="font-size: 11px; padding: 2px 6px;" title="${escapeHtml(t('acc_make_main_title', 'Ana Hesap Yap'))}">${escapeHtml(t('acc_make_main', 'Ana Yap'))}</button>
                        ` : ''}
                        <button type="button" class="btn btn-outline btn-sm btn-refresh-acc-quota" data-id="${escapeHtml(acc.id)}" style="font-size: 11px; padding: 2px 6px;" title="${escapeHtml(t('acc_refresh_quota_title', 'Kotayı Yenile'))}">🔄</button>
                        ${accounts.length > 1 ? `
                            <button type="button" class="btn btn-outline-danger btn-sm btn-remove-acc" data-id="${escapeHtml(acc.id)}" data-email="${escapeHtml(email)}" style="font-size: 11px; padding: 2px 6px;" title="${escapeHtml(t('acc_remove_title', 'Hesabı Kaldır'))}">🗑️</button>
                        ` : ''}
                    </div>
                </div>
            `;
        });

        listEl.innerHTML = html;

        listEl.querySelectorAll('.btn-set-default-acc').forEach(btn => {
            btn.onclick = async (e) => {
                e.stopPropagation();
                const id = btn.dataset.id;
                try {
                    await window.go.main.App.SetDefaultGDriveAccount(id);
                    await loadAndRenderGDriveAccounts();
                    if (window.ncReloadGDriveAccounts) window.ncReloadGDriveAccounts();
                } catch (err) {
                    showAppAlert(`${t('acc_set_main_failed', 'Ana hesap değiştirilemedi')}: ${err.message || String(err)}`, t('title_error', 'Hata'));
                }
            };
        });

        listEl.querySelectorAll('.btn-refresh-acc-quota').forEach(btn => {
            btn.onclick = async (e) => {
                e.stopPropagation();
                const id = btn.dataset.id;
                btn.textContent = '⏳';
                try {
                    await window.go.main.App.RefreshGDriveAccountQuota(id);
                    await loadAndRenderGDriveAccounts();
                } catch (err) {
                    showAppAlert(`${t('acc_quota_failed', 'Kota güncellenemedi')}: ${err.message || String(err)}`, t('title_error', 'Hata'));
                }
            };
        });

        listEl.querySelectorAll('.btn-remove-acc').forEach(btn => {
            btn.onclick = async (e) => {
                e.stopPropagation();
                const id = btn.dataset.id;
                const email = btn.dataset.email;
                const confirmed = confirm(tf('acc_remove_confirm', '"{email}" hesabını uygulamadan kaldırmak istiyor musunuz?', { email }));
                if (confirmed) {
                    try {
                        await window.go.main.App.RemoveGDriveAccount(id);
                        await loadAndRenderGDriveAccounts();
                        if (window.ncReloadGDriveAccounts) window.ncReloadGDriveAccounts();
                    } catch (err) {
                        showAppAlert(`${t('acc_remove_failed', 'Hesap kaldırılamadı')}: ${err.message || String(err)}`, t('title_error', 'Hata'));
                    }
                }
            };
        });

    } catch (err) {
        listEl.innerHTML = `<div style="font-size: 12px; color: #ef4444; padding: 10px;">${escapeHtml(t('acc_load_failed', 'Hesaplar yüklenirken hata'))}: ${escapeHtml(err.message || String(err))}</div>`;
    }
}

export function showGuideTab(tab) {
    // The subtitle describes the Google steps only.
    const subtitle = document.getElementById('guide-subtitle');
    if (subtitle) subtitle.style.display = tab === 'google' ? '' : 'none';
    ['google', 'dropbox'].forEach(name => {
        const active = name === tab;
        const pane = document.getElementById(`guide-pane-${name}`);
        if (pane) pane.style.display = active ? 'flex' : 'none';
        const button = document.getElementById(`guide-tab-${name}`);
        if (button) {
            button.classList.toggle('btn-primary', active);
            button.classList.toggle('btn-outline', !active);
            button.setAttribute('aria-selected', String(active));
        }
    });
}

function dropboxKeySourceText(source) {
    if (source === 'user') return t('dbx_guide_key_user', 'kendi anahtarınız');
    if (source === 'builtin') return t('dbx_guide_key_builtin', 'programla gelen anahtar');
    return t('dbx_guide_key_none', 'anahtar yok');
}

function dropboxKeysErrorText(error) {
    return tf('dbx_guide_keys_error', 'Kayıtlı anahtar dosyası okunamadı. Anahtarı yeniden kaydedin. Ayrıntı: {error}', { error });
}

async function dropboxIntegrationStatus() {
    try {
        return await window.go?.main?.App?.GetDropboxIntegrationStatus?.() || null;
    } catch (_) {
        return null;
    }
}

// Fills the Dropbox tab of the guide from the backend.
export async function refreshDropboxGuide() {
    const status = await dropboxIntegrationStatus();
    if (!status) return;
    const set = (id, prop, value) => {
        const el = document.getElementById(id);
        if (el) el[prop] = value;
    };
    set('guide-dbx-redirect-url', 'textContent', status.redirect_url || '');
    set('guide-dbx-scopes', 'textContent', (status.scopes || []).join(', '));
    set('guide-dbx-full-key', 'value', status.full_key || '');
    set('guide-dbx-folder-key', 'value', status.app_folder_key || '');
    const lines = [
        `${t('acc_dropbox_access_full', 'Full Dropbox')}: ${dropboxKeySourceText(status.full_source)}`,
        `${t('acc_dropbox_access_appfolder', 'App Folder')}: ${dropboxKeySourceText(status.app_folder_source)}`
    ];
    if (status.keys_error) lines.push(dropboxKeysErrorText(status.keys_error));
    set('guide-dbx-status', 'textContent', lines.join('\n'));
}

async function reloadDropboxViews() {
    await refreshDropboxGuide();
    await loadAndRenderDropboxAccounts();
    if (window.ncReloadDropboxAccounts) await window.ncReloadDropboxAccounts();
}

function showDropboxKeyError(title, err) {
    showAppAlert(`${title}: ${err.message || String(err)}`, t('title_error', 'Hata'));
}

export async function saveDropboxKeys() {
    try {
        const full = document.getElementById('guide-dbx-full-key')?.value || '';
        const appFolder = document.getElementById('guide-dbx-folder-key')?.value || '';
        await window.go.main.App.SaveDropboxAppKeys(full, appFolder);
        await reloadDropboxViews();
        showAppAlert(t('dbx_guide_saved_msg', 'Dropbox App Key kaydedildi.'), t('title_success', 'Başarılı'));
    } catch (err) {
        showDropboxKeyError(t('dbx_guide_save_failed', 'App Key kaydedilemedi'), err);
    }
}

export async function importDropboxKeys() {
    try {
        if (!await window.go.main.App.ImportDropboxAppKeysFile()) return;
        await reloadDropboxViews();
        showAppAlert(t('dbx_guide_saved_msg', 'Dropbox App Key kaydedildi.'), t('title_success', 'Başarılı'));
    } catch (err) {
        showDropboxKeyError(t('import_failed', 'Dosya içe aktarılamadı'), err);
    }
}

export async function exportDropboxKeys() {
    try {
        if (!await window.go.main.App.ExportDropboxAppKeysFile()) return;
        showAppAlert(t('dbx_guide_exported_msg', 'App Key dosyası kaydedildi.'), t('title_success', 'Başarılı'));
    } catch (err) {
        showDropboxKeyError(t('dbx_guide_export_failed', 'App Key dosyası kaydedilemedi'), err);
    }
}

// Signs in to Dropbox; without an app key for mode it opens the guide instead.
export async function addDropboxAccount(mode) {
    try {
        const status = await dropboxIntegrationStatus();
        const configured = !status || (mode === 'app_folder' ? status.app_folder_configured : status.full_configured);
        if (!configured) {
            await showSetupGuideModal('dropbox');
            document.getElementById(mode === 'app_folder' ? 'guide-dbx-folder-key' : 'guide-dbx-full-key')?.focus();
            return;
        }
        showAppAlert(t('acc_dropbox_browser_opening', 'Tarayıcı açılıyor. Lütfen eklemek istediğiniz Dropbox hesabına giriş yapıp izin verin...'), t('acc_dropbox_login_title', 'Dropbox Girişi'));
        if (!window.go?.main?.App?.AddNewDropboxAccount) return;
        const newAcc = await window.go.main.App.AddNewDropboxAccount(mode);
        if (newAcc) {
            await loadAndRenderDropboxAccounts();
            if (window.ncReloadDropboxAccounts) window.ncReloadDropboxAccounts();
            showAppAlert(`${t('acc_dropbox_added', 'Dropbox hesabı başarıyla bağlandı')}: ${newAcc.email || newAcc.display_name}`, t('title_success', 'Başarılı'));
        }
    } catch (err) {
        showAppAlert(`${t('acc_add_failed', 'Hesap eklenemedi')}: ${err.message || String(err)}`, t('title_error', 'Hata'));
    }
}

function setupDropboxGuide() {
    const on = (id, handler) => document.getElementById(id)?.addEventListener('click', handler);
    on('guide-tab-google', () => showGuideTab('google'));
    on('guide-tab-dropbox', () => showGuideTab('dropbox'));
    on('guide-dbx-open-console', () => window.go?.main?.App?.OpenDropboxAppConsole?.());
    on('guide-dbx-copy-redirect', async () => {
        const url = document.getElementById('guide-dbx-redirect-url')?.textContent || '';
        if (!url) return;
        try {
            if (window.runtime?.ClipboardSetText) await window.runtime.ClipboardSetText(url);
            else await navigator.clipboard.writeText(url);
        } catch (_) { /* the address stays selectable */ }
    });
    on('guide-dbx-save', saveDropboxKeys);
    on('guide-dbx-import', importDropboxKeys);
    on('guide-dbx-export', exportDropboxKeys);
    window.openDropboxSetupGuide = () => showSetupGuideModal('dropbox');
}

function dropboxAccessModeLabel(mode) {
    return String(mode || '').toLowerCase() === 'app_folder'
        ? t('acc_dropbox_access_appfolder', 'App Folder')
        : t('acc_dropbox_access_full', 'Full Dropbox');
}

export async function loadAndRenderDropboxAccounts() {
    const listEl = document.getElementById('dropbox-accounts-list');
    if (!listEl) return;
    const hintEl = document.getElementById('dropbox-integration-hint');

    try {
        if (!window.go?.main?.App?.GetDropboxAccounts) return;

        const status = await dropboxIntegrationStatus();
        // The add buttons stay enabled: without a key they open the guide.
        if (hintEl) {
            let hint = '';
            if (status && status.keys_error) {
                hint = dropboxKeysErrorText(status.keys_error);
            } else if (status && !status.full_configured && !status.app_folder_configured) {
                hint = t('acc_dropbox_not_configured', 'Dropbox App Key tanımlı değil. Ekle düğmesine basınca kurulum ekranı açılır.');
            }
            hintEl.textContent = hint;
            hintEl.style.display = hint ? 'block' : 'none';
        }

        const accounts = await window.go.main.App.GetDropboxAccounts() || [];
        if (accounts.length === 0) {
            listEl.innerHTML = `<div style="font-size: 12px; color: var(--text-muted); text-align: center; padding: 10px;">${escapeHtml(t('acc_dropbox_none', 'Bağlı Dropbox hesabı bulunmuyor. "➕ Full Dropbox Ekle" veya "➕ App Folder Ekle" butonuyla bağlayabilirsiniz.'))}</div>`;
            return;
        }

        let html = '';
        accounts.forEach(acc => {
            const email = acc.email || acc.display_name || t('acc_dropbox_generic', 'Dropbox Hesabı');
            const name = acc.display_name && acc.display_name !== email ? ` (${acc.display_name})` : '';
            const modeLabel = dropboxAccessModeLabel(acc.access_mode);

            let quotaStr = '';
            let percent = 0;
            if (acc.storage_total > 0) {
                const usedGB = (acc.storage_used / (1024 * 1024 * 1024)).toFixed(1);
                const totalGB = (acc.storage_total / (1024 * 1024 * 1024)).toFixed(1);
                percent = Math.min(100, Math.round((acc.storage_used / acc.storage_total) * 100));
                quotaStr = `${usedGB} GB / ${totalGB} GB (%${percent})`;
            }

            html += `
                <div class="gdrive-account-card" style="display: flex; align-items: center; justify-content: space-between; padding: 7px 10px; background: var(--bg-card); border: 1px solid var(--border-color); border-radius: 6px; gap: 8px;">
                    <div style="flex: 1; min-width: 0;">
                        <div style="display: flex; align-items: center; gap: 6px; font-size: 12.5px; font-weight: 600; color: var(--text-color);">
                            <span class="cloud-account-provider-icon provider-dropbox" aria-hidden="true">${providerIconHtml('dropbox')}</span>
                            <span style="white-space: nowrap; overflow: hidden; text-overflow: ellipsis;">${escapeHtml(email)}${escapeHtml(name)}</span>
                            <span style="font-size: 10px; background: #0ea5e9; color: #fff; padding: 1px 6px; border-radius: 10px; font-weight: 600;">${escapeHtml(modeLabel)}</span>
                        </div>
                        ${acc.storage_total > 0 ? `
                            <div style="margin-top: 3px; display: flex; align-items: center; gap: 8px;">
                                <div style="flex: 1; height: 5px; background: #e2e8f0; border-radius: 3px; overflow: hidden;">
                                    <div style="width: ${percent}%; height: 100%; background: ${percent > 90 ? '#ef4444' : percent > 75 ? '#f59e0b' : '#10b981'};"></div>
                                </div>
                                <span style="font-size: 10.5px; color: var(--text-muted);">${quotaStr}</span>
                            </div>
                        ` : ''}
                    </div>
                    <div style="display: flex; align-items: center; gap: 4px; flex-shrink: 0;">
                        <button type="button" class="btn btn-outline btn-sm btn-refresh-dropbox-acc-quota" data-id="${escapeHtml(acc.id)}" style="font-size: 11px; padding: 2px 6px;" title="${escapeHtml(t('acc_refresh_quota_title', 'Kotayı Yenile'))}">🔄</button>
                        <button type="button" class="btn btn-outline-danger btn-sm btn-remove-dropbox-acc" data-id="${escapeHtml(acc.id)}" data-email="${escapeHtml(email)}" style="font-size: 11px; padding: 2px 6px;" title="${escapeHtml(t('acc_remove_title', 'Hesabı Kaldır'))}">🗑️</button>
                    </div>
                </div>
            `;
        });
        listEl.innerHTML = html;

        listEl.querySelectorAll('.btn-refresh-dropbox-acc-quota').forEach(btn => {
            btn.onclick = async (e) => {
                e.stopPropagation();
                btn.textContent = '⏳';
                try {
                    await window.go.main.App.RefreshDropboxAccountQuota(btn.dataset.id);
                    await loadAndRenderDropboxAccounts();
                } catch (err) {
                    showAppAlert(`${t('acc_quota_failed', 'Kota güncellenemedi')}: ${err.message || String(err)}`, t('title_error', 'Hata'));
                }
            };
        });

        listEl.querySelectorAll('.btn-remove-dropbox-acc').forEach(btn => {
            btn.onclick = async (e) => {
                e.stopPropagation();
                const email = btn.dataset.email;
                const confirmed = confirm(tf('acc_dropbox_remove_confirm', '"{email}" Dropbox hesabını uygulamadan kaldırmak istiyor musunuz?', { email }));
                if (!confirmed) return;
                try {
                    await window.go.main.App.RemoveDropboxAccount(btn.dataset.id);
                    await loadAndRenderDropboxAccounts();
                    if (window.ncReloadDropboxAccounts) window.ncReloadDropboxAccounts();
                } catch (err) {
                    showAppAlert(`${t('acc_remove_failed', 'Hesap kaldırılamadı')}: ${err.message || String(err)}`, t('title_error', 'Hata'));
                }
            };
        });
    } catch (err) {
        listEl.innerHTML = `<div style="font-size: 12px; color: #ef4444; padding: 10px;">${escapeHtml(t('acc_load_failed', 'Hesaplar yüklenirken hata'))}: ${escapeHtml(err.message || String(err))}</div>`;
    }
}

export async function refreshNCShareTunnelCapabilities() {
    const statusEl = document.getElementById('ncshare-cloudflared-status');
    const installBtn = document.getElementById('btn-install-cloudflared');
    const uninstallBtn = document.getElementById('btn-uninstall-cloudflared');

    const tsStatusEl = document.getElementById('ncshare-tailscale-status');
    const tsLoginBtn = document.getElementById('btn-login-tailscale');
    const tsEnableFunnelBtn = document.getElementById('btn-enable-tailscale-funnel');
    const tsLogoutBtn = document.getElementById('btn-uninstall-tailscale');

    const updateTailscaleUI = (caps) => {
        lastTailscaleCaps = caps;
        if (!tsStatusEl) return;
        const serviceState = TAILSCALE_SERVICE_STATES[caps?.tailscale_service_state];
        if (serviceState) {
            tsStatusEl.textContent = t(serviceState[0], serviceState[1]);
            tsStatusEl.style.color = '#d97706';
            tsStatusEl.title = '';
            [tsLoginBtn, tsEnableFunnelBtn, tsLogoutBtn].forEach(btn => { if (btn) btn.style.display = 'none'; });
            return;
        }
        if (caps && caps.tailscale_logged_in) {
            if (caps.tailscale_funnel_ready) {
                const details = [caps.tailscale_ip, caps.tailscale_funnel_url].filter(Boolean).join(' · ');
                tsStatusEl.textContent = `${t('settings_ncshare_ts_funnel_ready') || t('settings_ncshare_ts_ready') || '✅ Funnel Aktif'}${details ? ` (${details})` : ''}`;
                tsStatusEl.style.color = '#16a34a';
                tsStatusEl.title = '';
                if (tsEnableFunnelBtn) tsEnableFunnelBtn.style.display = 'none';
            } else {
                const details = [caps.tailscale_ip].filter(Boolean).join(' · ');
                tsStatusEl.textContent = `${t('settings_ncshare_ts_funnel_disabled') || '⚠️ Tailscale Bağlı (Funnel/HTTPS Kapalı)'}${details ? ` (${details})` : ''}`;
                tsStatusEl.style.color = '#d97706';
                tsStatusEl.title = caps.tailscale_funnel_reason || '';
                if (tsEnableFunnelBtn) tsEnableFunnelBtn.style.display = 'inline-flex';
            }
            if (tsLoginBtn) tsLoginBtn.style.display = 'none';
            if (tsLogoutBtn) tsLogoutBtn.style.display = 'inline-flex';
        } else {
            tsStatusEl.textContent = t('settings_ncshare_ts_needs_login') || '⚪ Devre Dışı (Oturum Açılmadı)';
            tsStatusEl.style.color = '#d97706';
            tsStatusEl.title = '';
            if (tsLoginBtn) tsLoginBtn.style.display = 'inline-flex';
            if (tsEnableFunnelBtn) tsEnableFunnelBtn.style.display = 'none';
            if (tsLogoutBtn) tsLogoutBtn.style.display = 'none';
        }
    };

    try {
        if (!window.go?.main?.App?.NCGetTunnelCapabilities) {
            if (statusEl) statusEl.textContent = t('settings_ncshare_cf_missing') || '⚠️ Kurulu değil (SSH tüneli aktif)';
            if (installBtn) installBtn.style.display = 'inline-flex';
            if (uninstallBtn) uninstallBtn.style.display = 'none';
            updateTailscaleUI(null);
            return null;
        }
        const caps = await window.go.main.App.NCGetTunnelCapabilities();
        if (statusEl) {
            if (caps && caps.cloudflared_installed) {
                statusEl.textContent = `${t('settings_ncshare_cf_ready') || '✅ Kurulu'} (${caps.cloudflared_path || 'PATH'})`;
                statusEl.style.color = '#16a34a';
                if (installBtn) installBtn.style.display = 'none';
                if (uninstallBtn) uninstallBtn.style.display = caps.cloudflared_managed ? 'inline-flex' : 'none';
            } else {
                statusEl.textContent = t('settings_ncshare_cf_missing') || '⚠️ Kurulu değil (SSH tüneli aktif)';
                statusEl.style.color = '#d97706';
                if (installBtn) installBtn.style.display = 'inline-flex';
                if (uninstallBtn) uninstallBtn.style.display = 'none';
            }
        }
        updateTailscaleUI(caps);
        return caps;
    } catch (_) {
        if (statusEl) statusEl.textContent = t('settings_ncshare_cf_missing') || '⚠️ Kurulu değil';
        if (installBtn) installBtn.style.display = 'inline-flex';
        if (uninstallBtn) uninstallBtn.style.display = 'none';
        updateTailscaleUI(null);
        return null;
    }
}
