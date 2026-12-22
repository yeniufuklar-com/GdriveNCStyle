// frontend/src/modules/cloudRelaySettings.js
// Cloud Transfer Relay (Rclone RC Daemon & 24/7 Relay Server + Supervisor) Settings UI

import { t, tf } from './i18n.js';
import { showAppAlert, showAppConfirm } from './dialogs.js';

let relayPasswordWasSet = false;
let relayPasswordClearRequested = false;
let relaySupervisorActive = false;
let relaySupervisorRemember = false;
let relayAdminSameAsSupervisor = false;
let relayAdminVerified = false;
let relayStatusEnabled = false;
let relayStatusTestStatus = null;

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

export function updateSupervisorUI(active, message = '', isError = false, remember = relaySupervisorRemember, adminSame = undefined) {
    relaySupervisorActive = Boolean(active);
    relaySupervisorRemember = Boolean(remember);
    if (typeof adminSame === 'boolean') {
        relayAdminSameAsSupervisor = adminSame;
    }
    const badge = document.getElementById('cloudrelay-supervisor-badge');
    const loginRow = document.getElementById('cloudrelay-sup-login-row');
    const activePanel = document.getElementById('cloudrelay-sup-active-panel');
    const noteEl = document.getElementById('cloudrelay-sup-session-note');
    const resEl = document.getElementById('cloudrelay-sup-result');

    if (badge) {
        // NOTE: no static data-i18n on this badge; text always reflects the real state.
        if (relaySupervisorActive) {
            const relayEnabled = Boolean(document.getElementById('cloudrelay-enabled-checkbox')?.checked);
            if (!relayEnabled) {
                badge.className = 'svc-badge svc-badge-stopped';
                badge.textContent = `🛡️ ${t('settings_cloudrelay_sup_badge_relay_off', 'Aktif (Röle Kapalı)')}`;
            } else {
                badge.className = 'svc-badge svc-badge-running';
                badge.textContent = `🛡️ ${relaySupervisorRemember
                    ? t('settings_cloudrelay_sup_badge_remembered', 'Aktif (Kayıtlı)')
                    : t('settings_cloudrelay_sup_badge_temp', 'Aktif (Geçici)')}`;
            }
        } else {
            badge.className = 'svc-badge svc-badge-uninstalled';
            badge.textContent = `⚪ ${t('settings_cloudrelay_sup_inactive', 'Pasif')}`;
        }
    }
    if (noteEl) {
        noteEl.textContent = relaySupervisorRemember
            ? t('settings_cloudrelay_sup_session_remembered_note', 'Kayıtlı oturum — 30 gün veya Çıkış / Admin iptali olana kadar geçerli.')
            : t('settings_cloudrelay_sup_session_temp_note', 'Geçici oturum — uygulama kapanınca otomatik düşer.');
    }
    if (loginRow) loginRow.style.display = relaySupervisorActive ? 'none' : 'flex';
    if (activePanel) activePanel.style.display = relaySupervisorActive ? 'flex' : 'none';
    if (resEl && message !== '') {
        resEl.textContent = message;
        resEl.style.color = isError ? '#dc2626' : '#16a34a';
    }
    const sameHint = document.getElementById('cloudrelay-admin-same-hint');
    if (sameHint) sameHint.style.display = relayAdminSameAsSupervisor ? '' : 'none';
}

/** Re-checks the real session state on the server (works even while the relay checkbox is off). */
export async function refreshCloudRelaySupervisorStatusUI() {
    if (!window.go?.main?.App?.RelaySupervisorStatus) return;
    try {
        const st = await window.go.main.App.RelaySupervisorStatus();
        updateSupervisorUI(Boolean(st?.active), '', false, Boolean(st?.remember), Boolean(st?.admin_same_as_supervisor));
    } catch (err) {
        // Server unreachable: keep the last known state, only surface the reason.
        const resEl = document.getElementById('cloudrelay-sup-result');
        if (resEl) {
            resEl.textContent = `⚠️ ${err?.message || err}`;
            resEl.style.color = '#d97706';
        }
    }
}

export function isRelaySupervisorActive() {
    return relaySupervisorActive;
}

/** Re-renders the dynamic badge texts after a UI language change. */
export function refreshCloudRelayBadgeTexts() {
    updateSupervisorUI(relaySupervisorActive, '', false, relaySupervisorRemember);
    updateRelayStatusBadge(relayStatusEnabled, relayStatusTestStatus);
}

function setCloudRelayAdminLocked(locked) {
    relayAdminVerified = !locked;
    const protectedEl = document.getElementById('cloudrelay-admin-protected');
    if (protectedEl) protectedEl.disabled = Boolean(locked);
    const gateHint = document.getElementById('cloudrelay-admin-gate-hint');
    if (gateHint) gateHint.style.display = relayAdminVerified ? 'none' : '';
}

function clearCloudRelayAdminNewPasswords() {
    ['cloudrelay-admin-new-sup', 'cloudrelay-admin-new-sup2',
        'cloudrelay-admin-new-admin', 'cloudrelay-admin-new-admin2'].forEach(id => {
        const el = document.getElementById(id);
        if (el) el.value = '';
    });
}

export function resetCloudRelayAdminGate(options = {}) {
    setCloudRelayAdminLocked(true);
    clearCloudRelayAdminNewPasswords();
    const adminPassInp = document.getElementById('cloudrelay-admin-password');
    if (adminPassInp) adminPassInp.value = '';
    if (options.keepResult !== true) {
        const resultEl = document.getElementById('cloudrelay-admin-result');
        if (resultEl) {
            resultEl.textContent = '';
            resultEl.style.color = 'var(--text-muted)';
        }
    }
}

function isAdminAuthFailure(err) {
    const msg = String(err?.message || err || '').toLowerCase();
    return msg.includes('invalid_admin_password') || msg.includes('admin parolası hatalı');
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
    relayStatusEnabled = Boolean(enabled);
    relayStatusTestStatus = testStatus;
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
    updateSupervisorUI(Boolean(r.supervisor_active), '', false, Boolean(r.supervisor_remember));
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
    resetCloudRelayAdminGate();

    const enabledChk = document.getElementById('cloudrelay-enabled-checkbox');
    if (enabledChk) {
        enabledChk.addEventListener('change', () => {
            updateRelayStatusBadge(enabledChk.checked, null);
            updateRelayProviderSections();
            updateSupervisorUI(relaySupervisorActive, '', false, relaySupervisorRemember);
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

    // Supervisor session controls (login / logout only)
    const supLoginBtn = document.getElementById('btn-cloudrelay-sup-login');
    const supPassInp = document.getElementById('cloudrelay-sup-password');
    const supRememberChk = document.getElementById('cloudrelay-sup-remember');
    const doSupLogin = async () => {
        const pw = supPassInp?.value || '';
        if (!pw) return;
        supLoginBtn.disabled = true;
        try {
            const res = await window.go.main.App.RelaySupervisorAuth(pw, Boolean(supRememberChk?.checked));
            if (supPassInp) supPassInp.value = '';
            updateSupervisorUI(Boolean(res?.active), t('settings_cloudrelay_sup_login_ok', '✅ Supervisor oturumu onaylandı.'), false, Boolean(res?.remember));
            refreshCloudRelaySupervisorStatusUI();
        } catch (err) {
            updateSupervisorUI(false, `❌ ${err?.message || err}`, true);
        } finally {
            supLoginBtn.disabled = false;
        }
    };
    if (supLoginBtn) supLoginBtn.addEventListener('click', doSupLogin);
    if (supPassInp) supPassInp.addEventListener('keydown', (e) => { if (e.key === 'Enter') doSupLogin(); });

    const supLogoutBtn = document.getElementById('btn-cloudrelay-sup-logout');
    if (supLogoutBtn) {
        supLogoutBtn.addEventListener('click', async () => {
            try {
                await window.go.main.App.RelaySupervisorLogout();
                updateSupervisorUI(false, t('settings_cloudrelay_sup_logout_ok', 'Supervisor oturumu kapatıldı.'), false, false);
            } catch (err) {
                updateSupervisorUI(relaySupervisorActive, `❌ ${err?.message || err}`, true);
            }
        });
    }

    // Admin operations: the Admin password is entered per action and never stored.
    const adminPassInp = document.getElementById('cloudrelay-admin-password');
    const adminVerifyBtn = document.getElementById('btn-cloudrelay-admin-verify');
    const adminResEl = document.getElementById('cloudrelay-admin-result');
    const showAdminResult = (msg, isError) => {
        if (!adminResEl) return;
        adminResEl.textContent = msg;
        adminResEl.style.color = isError ? '#dc2626' : '#16a34a';
    };
    const ensureAdminVerified = () => {
        if (relayAdminVerified) return true;
        showAdminResult(t('settings_cloudrelay_admin_verify_required',
            'Diğer işlemler için önce mevcut Admin parolasını doğrulayın.'), true);
        return false;
    };
    const needAdminPass = () => {
        const v = adminPassInp?.value || '';
        if (!v) showAdminResult(t('settings_cloudrelay_admin_need_pass', '❌ Mevcut Admin parolasını girin.'), true);
        return v;
    };
    const validateNewPair = (id1, id2) => {
        const p1 = document.getElementById(id1)?.value || '';
        const p2 = document.getElementById(id2)?.value || '';
        if (p1.length < 8) {
            showAdminResult(t('settings_cloudrelay_sup_weak_pass', '❌ Yeni parola en az 8 karakter olmalıdır.'), true);
            return '';
        }
        if (p1 !== p2) {
            showAdminResult(t('settings_cloudrelay_admin_mismatch', '❌ Yeni parolalar eşleşmiyor.'), true);
            return '';
        }
        return p1;
    };
    const runAdminAction = async (btn, confirmKey, confirmFallback, fn) => {
        if (!ensureAdminVerified()) return;
        const ok = await showAppConfirm(t(confirmKey, confirmFallback), t('settings_cloudrelay_admin_title', '👑 Ana Yönetici (Admin) İşlemleri'), { dangerous: true });
        if (!ok) return;
        btn.disabled = true;
        try {
            await fn();
        } catch (err) {
            if (isAdminAuthFailure(err)) {
                resetCloudRelayAdminGate({ keepResult: true });
                showAdminResult(t('settings_cloudrelay_admin_verify_bad', '❌ Admin parolası hatalı.'), true);
            } else {
                showAdminResult(`❌ ${err?.message || err}`, true);
            }
        } finally {
            btn.disabled = false;
        }
    };

    const doVerifyAdmin = async () => {
        const pw = adminPassInp?.value || '';
        if (!pw) {
            showAdminResult(t('settings_cloudrelay_admin_need_pass', '❌ Mevcut Admin parolasını girin.'), true);
            return;
        }
        if (!window.go?.main?.App?.RelayVerifyAdminPassword) {
            showAdminResult('❌ RelayVerifyAdminPassword API mevcut değil', true);
            return;
        }
        const originalText = adminVerifyBtn ? adminVerifyBtn.textContent : '';
        if (adminVerifyBtn) {
            adminVerifyBtn.disabled = true;
            adminVerifyBtn.textContent = t('settings_cloudrelay_admin_verifying', 'Doğrulanıyor...');
        }
        try {
            await window.go.main.App.RelayVerifyAdminPassword(pw);
            setCloudRelayAdminLocked(false);
            showAdminResult(t('settings_cloudrelay_admin_verify_ok', '✅ Admin parolası doğrulandı.'), false);
            refreshCloudRelaySupervisorStatusUI();
        } catch (err) {
            setCloudRelayAdminLocked(true);
            clearCloudRelayAdminNewPasswords();
            showAdminResult(isAdminAuthFailure(err)
                ? t('settings_cloudrelay_admin_verify_bad', '❌ Admin parolası hatalı.')
                : `❌ ${err?.message || err}`, true);
        } finally {
            if (adminVerifyBtn) {
                adminVerifyBtn.disabled = false;
                if (originalText) adminVerifyBtn.textContent = originalText;
            }
        }
    };
    if (adminVerifyBtn) adminVerifyBtn.addEventListener('click', doVerifyAdmin);
    if (adminPassInp) {
        adminPassInp.addEventListener('input', () => {
            if (relayAdminVerified) {
                setCloudRelayAdminLocked(true);
                clearCloudRelayAdminNewPasswords();
                showAdminResult(t('settings_cloudrelay_admin_verify_required',
                    'Diğer işlemler için önce mevcut Admin parolasını doğrulayın.'), false);
            }
        });
        adminPassInp.addEventListener('keydown', (e) => {
            if (e.key === 'Enter') {
                e.preventDefault();
                doVerifyAdmin();
            }
        });
    }
    const adminDetails = document.getElementById('cloudrelay-admin-details');
    if (adminDetails) {
        adminDetails.addEventListener('toggle', () => {
            if (!adminDetails.open) resetCloudRelayAdminGate();
        });
    }

    const changeSupBtn = document.getElementById('btn-cloudrelay-admin-change-sup');
    if (changeSupBtn) {
        changeSupBtn.addEventListener('click', async () => {
            const adminPw = needAdminPass();
            if (!adminPw) return;
            const newPw = validateNewPair('cloudrelay-admin-new-sup', 'cloudrelay-admin-new-sup2');
            if (!newPw) return;
            const keep = Boolean(document.getElementById('cloudrelay-admin-keep-session')?.checked);
            await runAdminAction(changeSupBtn, 'settings_cloudrelay_admin_confirm_sup',
                'Supervisor parolası değiştirilecek ve diğer tüm cihazların Supervisor oturumları sonlandırılacak. Devam edilsin mi?', async () => {
                    const res = await window.go.main.App.RelaySupervisorChangePassword(adminPw, newPw, keep);
                    clearCloudRelayAdminNewPasswords();
                    updateSupervisorUI(Boolean(res?.active), '', false, Boolean(res?.remember));
                    refreshCloudRelaySupervisorStatusUI();
                    showAdminResult(t('settings_cloudrelay_admin_ok_sup', '✅ Supervisor parolası değiştirildi; diğer cihazların oturumları sonlandırıldı.'), false);
                });
        });
    }

    const revokeBtn = document.getElementById('btn-cloudrelay-admin-revoke');
    if (revokeBtn) {
        revokeBtn.addEventListener('click', async () => {
            const adminPw = needAdminPass();
            if (!adminPw) return;
            await runAdminAction(revokeBtn, 'settings_cloudrelay_admin_confirm_revoke',
                'Tüm cihazlardaki Supervisor oturumları (bu cihaz dahil) sonlandırılacak. Devam edilsin mi?', async () => {
                    await window.go.main.App.RelaySupervisorRevokeAll(adminPw);
                    clearCloudRelayAdminNewPasswords();
                    updateSupervisorUI(false, '', false, false);
                    refreshCloudRelaySupervisorStatusUI();
                    showAdminResult(t('settings_cloudrelay_admin_ok_revoke', '✅ Tüm Supervisor oturumları sonlandırıldı.'), false);
                });
        });
    }

    const changeAdminBtn = document.getElementById('btn-cloudrelay-admin-change-admin');
    if (changeAdminBtn) {
        changeAdminBtn.addEventListener('click', async () => {
            const adminPw = needAdminPass();
            if (!adminPw) return;
            const newPw = validateNewPair('cloudrelay-admin-new-admin', 'cloudrelay-admin-new-admin2');
            if (!newPw) return;
            await runAdminAction(changeAdminBtn, 'settings_cloudrelay_admin_confirm_admin',
                'Admin parolası değiştirilecek. Devam edilsin mi?', async () => {
                    await window.go.main.App.RelayAdminChangePassword(adminPw, newPw);
                    resetCloudRelayAdminGate({ keepResult: true });
                    updateSupervisorUI(relaySupervisorActive, '', false, relaySupervisorRemember, false);
                    showAdminResult(t('settings_cloudrelay_admin_ok_admin', '✅ Admin parolası değiştirildi.'), false);
                });
        });
    }
}
