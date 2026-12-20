// frontend/src/modules/cloudRelaySettings.js
// Cloud Transfer Relay (Rclone RC Daemon & extensible providers) Settings UI

import { t, tf } from './i18n.js';
import { showAppAlert } from './dialogs.js';

let relayPasswordWasSet = false;
let relayPasswordClearRequested = false;

function clampNum(val, min, max, def) {
    const n = parseInt(val, 10);
    if (!Number.isFinite(n)) return def;
    if (n < min) return min;
    if (n > max) return max;
    return n;
}

function updateRelayPasswordHint() {
    const passInput = document.getElementById('cloudrelay-password');
    const hintEl = document.getElementById('cloudrelay-password-hint');
    const clearBtn = document.getElementById('btn-cloudrelay-clear-pass');
    if (passInput) {
        passInput.placeholder = relayPasswordWasSet && !relayPasswordClearRequested
            ? t('settings_cloudrelay_pass_saved_ph', '•••••••• (kayıtlı — değiştirmek için yazın)')
            : t('settings_cloudrelay_pass_ph', 'RCLONE_RC_PASS');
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

    if (enabledChk) enabledChk.checked = Boolean(r.enabled);
    if (provSel) provSel.value = r.provider || 'rclone_daemon';
    if (urlInp) urlInp.value = r.endpoint_url || '';
    if (userInp) userInp.value = r.username || '';
    if (passInp) passInp.value = '';
    if (caInp) caInp.value = r.ca_cert_pem || '';
    if (maxConcInp) maxConcInp.value = String(clampNum(r.max_concurrent_transfers, 1, 8, 2));
    if (ftpsSelfChk) ftpsSelfChk.checked = Boolean(r.ftps_allow_self_signed);

    relayPasswordWasSet = Boolean(r.password_set);
    relayPasswordClearRequested = false;
    updateRelayPasswordHint();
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
        ftps_allow_self_signed: Boolean(ftpsSelfChk?.checked)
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
            triggerSave();
        });
    }

    ['cloudrelay-provider-select', 'cloudrelay-endpoint-url', 'cloudrelay-username', 'cloudrelay-ca-cert', 'cloudrelay-max-concurrent', 'cloudrelay-ftps-self-signed'].forEach(id => {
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
                        resultEl.textContent = tf('settings_cloudrelay_test_ok', '✅ Bağlantı başarılı: rclone {ver} ({ms} ms)', {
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
}
