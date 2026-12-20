// frontend/src/modules/cloudRelaySettings.js
// Cloud Transfer Relay (Rclone RC Daemon & 24/7 Relay Server + Supervisor) Settings UI

import { t, tf } from './i18n.js';
import { showAppAlert } from './dialogs.js';

let relayPasswordWasSet = false;
let relayPasswordClearRequested = false;
let relaySupervisorActive = false;

function clampNum(val, min, max, def) {
    const n = parseInt(val, 10);
    if (!Number.isFinite(n)) return def;
    if (n < min) return min;
    if (n > max) return max;
    return n;
}

function updateRelayProviderSections() {
    const provSel = document.getElementById('cloudrelay-provider-select');
    const isRelayServer = (provSel?.value || 'rclone_daemon') === 'relay_server';
    const idCard = document.getElementById('cloudrelay-server-identity-card');
    const supCard = document.getElementById('cloudrelay-supervisor-card');
    if (idCard) idCard.style.display = isRelayServer ? '' : 'none';
    if (supCard) supCard.style.display = isRelayServer ? '' : 'none';
    const pill = document.getElementById('nc-relay-jobs-pill');
    const enabledChk = document.getElementById('cloudrelay-enabled-checkbox');
    if (pill) {
        pill.style.display = (isRelayServer && Boolean(enabledChk?.checked)) ? 'inline-flex' : 'none';
    }
}

export function updateSupervisorUI(active, message = '', isError = false) {
    relaySupervisorActive = Boolean(active);
    const badge = document.getElementById('cloudrelay-supervisor-badge');
    const loginRow = document.getElementById('cloudrelay-sup-login-row');
    const activePanel = document.getElementById('cloudrelay-sup-active-panel');
    const resEl = document.getElementById('cloudrelay-sup-result');

    if (badge) {
        if (relaySupervisorActive) {
            badge.className = 'svc-badge svc-badge-running';
            badge.textContent = `🛡️ ${t('settings_cloudrelay_sup_active', 'Aktif')}`;
        } else {
            badge.className = 'svc-badge svc-badge-uninstalled';
            badge.textContent = `⚪ ${t('settings_cloudrelay_sup_inactive', 'Pasif')}`;
        }
    }
    if (loginRow) loginRow.style.display = relaySupervisorActive ? 'none' : 'flex';
    if (activePanel) activePanel.style.display = relaySupervisorActive ? 'flex' : 'none';
    if (resEl && message !== '') {
        resEl.textContent = message;
        resEl.style.color = isError ? '#dc2626' : '#16a34a';
    }
}

export function isRelaySupervisorActive() {
    return relaySupervisorActive;
}

function updateRelayPasswordHint() {
    const passInput = document.getElementById('cloudrelay-password');
    const hintEl = document.getElementById('cloudrelay-password-hint');
    const clearBtn = document.getElementById('btn-cloudrelay-clear-pass');
    if (passInput) {
        passInput.placeholder = relayPasswordWasSet && !relayPasswordClearRequested
            ? t('settings_cloudrelay_pass_saved_ph', '•••••••• (kayıtlı — değiştirmek için yazın)')
            : t('settings_cloudrelay_pass_ph', 'RCLONE_RC_PASS / API Token');
    }
    if (hintEl) {
        if (relayPasswordClearRequested) {
            hintEl.textContent = t('settings_cloudrelay_pass_will_clear', 'Kaydedildiğinde mevcut parola temizlenecek.');
            hintEl.style.color = '#d97706';
        } else if (relayPasswordWasSet) {
            hintEl.textContent = t('settings_cloudrelay_pass_encrypted', 'Parola diskte şifreli saklanıyor.');
            hintEl.style.color = 'var(--text-muted)';
        } else {
            hintEl.textContent = '';
        }
    }
    if (clearBtn) {
        clearBtn.style.display = relayPasswordWasSet && !relayPasswordClearRequested ? 'inline-flex' : 'none';
    }
}

function updateRelayStatusBadge(enabled, testStatus = null) {
    const badge = document.getElementById('cloudrelay-status-badge');
    if (!badge) return;
    if (testStatus && testStatus.ok) {
        badge.className = 'svc-badge svc-badge-running';
        badge.textContent = `🟢 ${testStatus.version || 'OK'} (${testStatus.latency_ms ?? 0} ms)`;
        return;
    }
    if (testStatus && !testStatus.ok) {
        badge.className = 'svc-badge svc-badge-stopped';
        badge.textContent = `🔴 ${t('settings_cloudrelay_badge_err', 'Bağlantı Hatası')}`;
        return;
    }
    if (enabled) {
        badge.className = 'svc-badge svc-badge-running';
        badge.textContent = `🟡 ${t('settings_cloudrelay_badge_enabled', 'Etkin (Test Edilmedi)')}`;
    } else {
        badge.className = 'svc-badge svc-badge-uninstalled';
        badge.textContent = `⚪ ${t('settings_cloudrelay_badge_off', 'Kapalı')}`;
    }
}

export function applyCloudRelayConfigToUI(cfg) {
    const r = cfg || {};
    const enabledChk = document.getElementById('cloudrelay-enabled-checkbox');
    const provSel = document.getElementById('cloudrelay-provider-select');
    const urlInp = document.getElementById('cloudrelay-endpoint-url');
    const userInp = document.getElementById('cloudrelay-username');
    const passInp = document.getElementById('cloudrelay-password');
    const caInp = document.getElementById('cloudrelay-ca-cert');
    const maxConcInp = document.getElementById('cloudrelay-max-concurrent');
    const ftpsSelfChk = document.getElementById('cloudrelay-ftps-self-signed');
    const clientNameInp = document.getElementById('cloudrelay-client-name');
    const clientIdInp = document.getElementById('cloudrelay-client-id');

    if (enabledChk) enabledChk.checked = Boolean(r.enabled);
    if (provSel) provSel.value = r.provider || 'rclone_daemon';
    if (urlInp) urlInp.value = r.endpoint_url || '';
    if (userInp) userInp.value = r.username || '';
    if (passInp) passInp.value = '';
    if (caInp) caInp.value = r.ca_cert_pem || '';
    if (maxConcInp) maxConcInp.value = String(clampNum(r.max_concurrent_transfers, 1, 8, 2));
    if (ftpsSelfChk) ftpsSelfChk.checked = Boolean(r.ftps_allow_self_signed);
    if (clientNameInp) clientNameInp.value = r.client_name || '';
    if (clientIdInp) clientIdInp.value = r.client_id || '';

    relayPasswordWasSet = Boolean(r.password_set);
    relayPasswordClearRequested = false;
    updateRelayPasswordHint();
    updateRelayProviderSections();
    updateSupervisorUI(Boolean(r.supervisor_active), '');
    updateRelayStatusBadge(Boolean(r.enabled), null);
}

export function collectCloudRelayConfigFromUI() {
    const enabledChk = document.getElementById('cloudrelay-enabled-checkbox');
    const provSel = document.getElementById('cloudrelay-provider-select');
    const urlInp = document.getElementById('cloudrelay-endpoint-url');
    const userInp = document.getElementById('cloudrelay-username');
    const passInp = document.getElementById('cloudrelay-password');
    const caInp = document.getElementById('cloudrelay-ca-cert');
    const maxConcInp = document.getElementById('cloudrelay-max-concurrent');
    const ftpsSelfChk = document.getElementById('cloudrelay-ftps-self-signed');
    const clientNameInp = document.getElementById('cloudrelay-client-name');
    const clientIdInp = document.getElementById('cloudrelay-client-id');

    const rawPass = passInp ? passInp.value : '';
    const out = {
        enabled: Boolean(enabledChk?.checked),
        provider: provSel?.value || 'rclone_daemon',
        endpoint_url: (urlInp?.value || '').trim().replace(/\/+$/, ''),
        username: (userInp?.value || '').trim(),
        password: rawPass,
        clear_password: false,
        ca_cert_pem: (caInp?.value || '').trim(),
        max_concurrent_transfers: clampNum(maxConcInp?.value, 1, 8, 2),
        ftps_allow_self_signed: Boolean(ftpsSelfChk?.checked),
        client_id: (clientIdInp?.value || '').trim(),
        client_name: (clientNameInp?.value || '').trim()
    };

    if (relayPasswordClearRequested && !rawPass) {
        out.clear_password = true;
        out.password = '';
    }
    return out;
}

export function setupCloudRelaySettingsUI(onAutoSave) {
    const triggerSave = () => {
        if (typeof onAutoSave === 'function') onAutoSave();
    };

    const enabledChk = document.getElementById('cloudrelay-enabled-checkbox');
    if (enabledChk) {
        enabledChk.addEventListener('change', () => {
            updateRelayStatusBadge(enabledChk.checked, null);
            updateRelayProviderSections();
            triggerSave();
        });
    }

    const provSel = document.getElementById('cloudrelay-provider-select');
    if (provSel) {
        provSel.addEventListener('change', () => {
            updateRelayProviderSections();
            triggerSave();
        });
    }

    ['cloudrelay-endpoint-url', 'cloudrelay-username', 'cloudrelay-ca-cert', 'cloudrelay-max-concurrent', 'cloudrelay-ftps-self-signed', 'cloudrelay-client-name'].forEach(id => {
        const el = document.getElementById(id);
        if (!el) return;
        const evt = (el.tagName === 'SELECT' || el.type === 'checkbox') ? 'change' : 'input';
        el.addEventListener(evt, triggerSave);
    });

    const passInp = document.getElementById('cloudrelay-password');
    if (passInp) {
        passInp.addEventListener('input', () => {
            if (passInp.value) {
                relayPasswordClearRequested = false;
                updateRelayPasswordHint();
            }
            triggerSave();
        });
    }

    const clearBtn = document.getElementById('btn-cloudrelay-clear-pass');
    if (clearBtn) {
        clearBtn.addEventListener('click', () => {
            relayPasswordClearRequested = true;
            if (passInp) passInp.value = '';
            updateRelayPasswordHint();
            triggerSave();
        });
    }

    const testBtn = document.getElementById('btn-cloudrelay-test');
    const resultEl = document.getElementById('cloudrelay-test-result');
    if (testBtn) {
        testBtn.addEventListener('click', async () => {
            const origText = testBtn.textContent;
            testBtn.disabled = true;
            testBtn.textContent = t('settings_cloudrelay_testing', '⏳ Test ediliyor...');
            if (resultEl) {
                resultEl.textContent = t('status_checking', 'Kontrol ediliyor...');
                resultEl.style.color = 'var(--text-muted)';
            }
            try {
                const payload = collectCloudRelayConfigFromUI();
                if (!window.go?.main?.App?.TestCloudRelayConnection) {
                    throw new Error('TestCloudRelayConnection API mevcut değil');
                }
                const res = await window.go.main.App.TestCloudRelayConnection(payload);
                if (res && res.ok) {
                    updateRelayStatusBadge(payload.enabled, res);
                    if (resultEl) {
                        resultEl.textContent = tf('settings_cloudrelay_test_ok', '✅ Bağlantı başarılı: {ver} ({ms} ms)', {
                            ver: res.version || '?',
                            ms: res.latency_ms ?? 0
                        });
                        resultEl.style.color = '#16a34a';
                    }
                } else {
                    const msg = res?.error || 'Bilinmeyen hata';
                    updateRelayStatusBadge(payload.enabled, { ok: false });
                    if (resultEl) {
                        resultEl.textContent = `❌ ${msg}`;
                        resultEl.style.color = '#dc2626';
                    }
                }
            } catch (err) {
                const msg = err?.message || String(err);
                updateRelayStatusBadge(Boolean(enabledChk?.checked), { ok: false });
                if (resultEl) {
                    resultEl.textContent = `❌ ${msg}`;
                    resultEl.style.color = '#dc2626';
                }
                showAppAlert(msg, t('title_error', 'Hata'), { type: 'error' });
            } finally {
                testBtn.disabled = false;
                if (origText) testBtn.textContent = origText;
            }
        });
    }

    // Supervisor controls
    const supLoginBtn = document.getElementById('btn-cloudrelay-sup-login');
    const supPassInp = document.getElementById('cloudrelay-sup-password');
    if (supLoginBtn) {
        supLoginBtn.addEventListener('click', async () => {
            const pw = supPassInp?.value || '';
            if (!pw) return;
            supLoginBtn.disabled = true;
            try {
                const res = await window.go.main.App.RelaySupervisorAuth(pw);
                if (supPassInp) supPassInp.value = '';
                updateSupervisorUI(Boolean(res?.active), t('settings_cloudrelay_sup_login_ok', '✅ Supervisor oturumu onaylandı.'), false);
            } catch (err) {
                updateSupervisorUI(false, `❌ ${err?.message || err}`, true);
            } finally {
                supLoginBtn.disabled = false;
            }
        });
    }

    const supChangeBtn = document.getElementById('btn-cloudrelay-sup-change-pass');
    const supNewPassInp = document.getElementById('cloudrelay-sup-new-password');
    if (supChangeBtn) {
        supChangeBtn.addEventListener('click', async () => {
            const newPw = supNewPassInp?.value || '';
            if (newPw.length < 8) {
                updateSupervisorUI(true, t('settings_cloudrelay_sup_weak_pass', '❌ Yeni parola en az 8 karakter olmalıdır.'), true);
                return;
            }
            supChangeBtn.disabled = true;
            try {
                const res = await window.go.main.App.RelaySupervisorChangePassword('', newPw);
                if (supNewPassInp) supNewPassInp.value = '';
                updateSupervisorUI(Boolean(res?.active), t('settings_cloudrelay_sup_change_ok', '✅ Supervisor parolası değiştirildi; diğer cihazların oturumları düşürüldü.'), false);
            } catch (err) {
                updateSupervisorUI(relaySupervisorActive, `❌ ${err?.message || err}`, true);
            } finally {
                supChangeBtn.disabled = false;
            }
        });
    }

    const supLogoutBtn = document.getElementById('btn-cloudrelay-sup-logout');
    if (supLogoutBtn) {
        supLogoutBtn.addEventListener('click', async () => {
            try {
                await window.go.main.App.RelaySupervisorLogout();
                updateSupervisorUI(false, t('settings_cloudrelay_sup_logout_ok', 'Supervisor oturumu kapatıldı.'), false);
            } catch (err) {
                updateSupervisorUI(relaySupervisorActive, `❌ ${err?.message || err}`, true);
            }
        });
    }
}
