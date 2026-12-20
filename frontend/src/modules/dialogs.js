// In-App Custom Dialogs (Replaces native browser prompt/alert/confirm)
import { t } from './i18n.js';

const DIALOG_ICONS = {
    error: `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"></circle><line x1="12" y1="8" x2="12" y2="12"></line><line x1="12" y1="16" x2="12.01" y2="16"></line></svg>`,
    warning: `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M10.29 3.86L1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0z"></path><line x1="12" y1="9" x2="12" y2="13"></line><line x1="12" y1="17" x2="12.01" y2="17"></line></svg>`,
    info: `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"></circle><line x1="12" y1="16" x2="12" y2="12"></line><line x1="12" y1="8" x2="12.01" y2="8"></line></svg>`,
    success: `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M22 11.08V12a10 10 0 1 1-5.93-9.14"></path><polyline points="22 4 12 14.01 9 11.01"></polyline></svg>`
};

const TYPE_CLASSES = ['is-error', 'is-warning', 'is-info', 'is-success'];

function inferDialogType(title, explicitType) {
    if (explicitType && DIALOG_ICONS[explicitType]) return explicitType;
    const lower = String(title || '').toLowerCase();
    if (!lower) return '';
    if (lower.includes('hata') || lower.includes('error') || lower.includes('fehler') || lower.includes('erreur') || lower.includes('ошиб') || lower.includes('خطأ') || lower.includes('σφάλμα') || lower.includes('خطا')) {
        return 'error';
    }
    if (lower.includes('uyarı') || lower.includes('warning') || lower.includes('warnung') || lower.includes('advertencia') || lower.includes('avertissement') || lower.includes('предупреж') || lower.includes('تحذير') || lower.includes('προειδοπ') || lower.includes('هشدار')) {
        return 'warning';
    }
    if (lower.includes('başarı') || lower.includes('success') || lower.includes('erfolg') || lower.includes('éxito') || lower.includes('succès') || lower.includes('успех') || lower.includes('نجاح') || lower.includes('επιτυχ') || lower.includes('موفق')) {
        return 'success';
    }
    if (lower.includes('bilgi') || lower.includes('info') || lower.includes('معلومات') || lower.includes('πληροφορ') || lower.includes('اطلاعات')) {
        return 'info';
    }
    return '';
}

function applyDialogChrome({ cardEl, iconEl, detailsEl, detailsSummaryEl, detailsTextEl, btnCancel, btnConfirm, type, details }) {
    if (cardEl) {
        cardEl.classList.remove(...TYPE_CLASSES);
        if (type) cardEl.classList.add(`is-${type}`);
    }
    if (iconEl) {
        iconEl.innerHTML = type && DIALOG_ICONS[type] ? DIALOG_ICONS[type] : '';
    }
    if (detailsEl && detailsTextEl) {
        if (details && String(details).trim()) {
            detailsEl.style.display = 'block';
            detailsEl.open = false;
            if (detailsSummaryEl) detailsSummaryEl.textContent = t('dialog_tech_details', 'Teknik Detaylar');
            detailsTextEl.textContent = String(details).trim();
        } else {
            detailsEl.style.display = 'none';
            detailsEl.open = false;
            detailsTextEl.textContent = '';
        }
    }
    if (btnCancel) btnCancel.textContent = t('dialog_cancel', 'İptal');
    if (btnConfirm) btnConfirm.textContent = t('dialog_ok', 'Tamam');
}

// options.dangerous === true (security-sensitive confirmations): Enter never
// confirms, the Cancel button gets the initial focus and the confirm button is
// styled as dangerous. Without options the behaviour is unchanged.
export function showAppConfirm(message, title = '', options = {}) {
    const dangerous = !!(options && options.dangerous === true);
    return new Promise((resolve) => {
        const modal = document.getElementById('app-dialog-modal');
        const cardEl = document.getElementById('app-dialog-card');
        const iconEl = document.getElementById('app-dialog-icon');
        const titleEl = document.getElementById('app-dialog-title');
        const headerEl = document.getElementById('app-dialog-header');
        const msgEl = document.getElementById('app-dialog-message');
        const detailsEl = document.getElementById('app-dialog-details');
        const detailsSummaryEl = document.getElementById('app-dialog-details-summary');
        const detailsTextEl = document.getElementById('app-dialog-details-text');
        const btnCancel = document.getElementById('btn-dialog-cancel');
        const btnConfirm = document.getElementById('btn-dialog-confirm');
        const btnClose = document.getElementById('btn-close-app-dialog');

        const dialogType = options?.type || (dangerous ? 'warning' : 'info');
        applyDialogChrome({ cardEl, iconEl, detailsEl, detailsSummaryEl, detailsTextEl, btnCancel, btnConfirm, type: dialogType, details: options?.details });

        if (titleEl) titleEl.textContent = title;
        if (headerEl) headerEl.style.display = title ? 'flex' : 'none';

        if (msgEl) msgEl.textContent = message;
        const checkboxWrap = document.getElementById('app-dialog-checkbox-wrap');
        const checkboxEl = document.getElementById('app-dialog-checkbox');
        if (checkboxWrap) checkboxWrap.style.display = 'none';
        if (checkboxEl) checkboxEl.checked = false;
        if (btnCancel) btnCancel.style.display = 'inline-block';
        const swappedPrimary = dangerous && btnConfirm && btnConfirm.classList.contains('btn-primary');
        if (dangerous && btnConfirm) {
            btnConfirm.classList.add('btn-danger');
            if (swappedPrimary) btnConfirm.classList.remove('btn-primary');
        }
        if (modal) {
            modal.style.zIndex = '30000';
            modal.style.display = 'flex';
        }

        function cleanup() {
            if (modal) {
                modal.style.display = 'none';
                modal.removeEventListener('click', onBackdropClick);
            }
            if (cardEl) cardEl.classList.remove(...TYPE_CLASSES);
            if (detailsEl) detailsEl.style.display = 'none';
            if (btnConfirm) btnConfirm.removeEventListener('click', onConfirm);
            if (btnCancel) btnCancel.removeEventListener('click', onCancel);
            if (btnClose) btnClose.removeEventListener('click', onCancel);
            document.removeEventListener('keydown', onKeyDown);
            if (dangerous && btnConfirm) {
                btnConfirm.classList.remove('btn-danger');
                if (swappedPrimary) btnConfirm.classList.add('btn-primary');
            }
        }

        function onConfirm() {
            cleanup();
            resolve(true);
        }

        function onCancel() {
            cleanup();
            resolve(false);
        }

        function onKeyDown(e) {
            if (e.key === 'Escape') onCancel();
            if (e.key === 'Enter') {
                if (dangerous) {
                    // Never confirm (nor click the focused button) with Enter.
                    e.preventDefault();
                    return;
                }
                onConfirm();
            }
        }

        function onBackdropClick(e) {
            if (e.target === modal) onCancel();
        }

        if (btnConfirm) btnConfirm.addEventListener('click', onConfirm);
        if (btnCancel) btnCancel.addEventListener('click', onCancel);
        if (btnClose) btnClose.addEventListener('click', onCancel);
        if (modal) modal.addEventListener('click', onBackdropClick);
        document.addEventListener('keydown', onKeyDown);

        const initialFocus = dangerous ? btnCancel : btnConfirm;
        if (initialFocus) setTimeout(() => initialFocus.focus(), 50);
    });
}

// showAppConfirmWithOption displays the shared confirm dialog with an optional
// checkbox (e.g. "Use local transfer instead of cloud relay for this job") and
// resolves { confirmed: boolean, checked: boolean }.
export function showAppConfirmWithOption(message, title = '', options = {}) {
    const dangerous = !!(options && options.dangerous === true);
    const checkboxLabel = options?.checkboxLabel ? String(options.checkboxLabel) : '';
    const defaultChecked = Boolean(options?.checked);
    return new Promise((resolve) => {
        const modal = document.getElementById('app-dialog-modal');
        const cardEl = document.getElementById('app-dialog-card');
        const iconEl = document.getElementById('app-dialog-icon');
        const titleEl = document.getElementById('app-dialog-title');
        const headerEl = document.getElementById('app-dialog-header');
        const msgEl = document.getElementById('app-dialog-message');
        const checkboxWrap = document.getElementById('app-dialog-checkbox-wrap');
        const checkboxEl = document.getElementById('app-dialog-checkbox');
        const checkboxLabelEl = document.getElementById('app-dialog-checkbox-label');
        const detailsEl = document.getElementById('app-dialog-details');
        const detailsSummaryEl = document.getElementById('app-dialog-details-summary');
        const detailsTextEl = document.getElementById('app-dialog-details-text');
        const btnCancel = document.getElementById('btn-dialog-cancel');
        const btnConfirm = document.getElementById('btn-dialog-confirm');
        const btnClose = document.getElementById('btn-close-app-dialog');

        const dialogType = options?.type || (dangerous ? 'warning' : 'info');
        applyDialogChrome({ cardEl, iconEl, detailsEl, detailsSummaryEl, detailsTextEl, btnCancel, btnConfirm, type: dialogType, details: options?.details });

        if (titleEl) titleEl.textContent = title;
        if (headerEl) headerEl.style.display = title ? 'flex' : 'none';
        if (msgEl) msgEl.textContent = message;

        if (checkboxWrap && checkboxEl && checkboxLabelEl && checkboxLabel) {
            checkboxLabelEl.textContent = checkboxLabel;
            checkboxEl.checked = defaultChecked;
            checkboxWrap.style.display = 'flex';
        } else if (checkboxWrap) {
            checkboxWrap.style.display = 'none';
        }

        if (btnCancel) btnCancel.style.display = 'inline-block';
        const swappedPrimary = dangerous && btnConfirm && btnConfirm.classList.contains('btn-primary');
        if (dangerous && btnConfirm) {
            btnConfirm.classList.add('btn-danger');
            if (swappedPrimary) btnConfirm.classList.remove('btn-primary');
        }
        if (modal) {
            modal.style.zIndex = '30000';
            modal.style.display = 'flex';
        }

        function cleanup() {
            const checked = Boolean(checkboxEl?.checked);
            if (modal) {
                modal.style.display = 'none';
                modal.removeEventListener('click', onBackdropClick);
            }
            if (checkboxWrap) checkboxWrap.style.display = 'none';
            if (checkboxEl) checkboxEl.checked = false;
            if (cardEl) cardEl.classList.remove(...TYPE_CLASSES);
            if (detailsEl) detailsEl.style.display = 'none';
            if (btnConfirm) btnConfirm.removeEventListener('click', onConfirm);
            if (btnCancel) btnCancel.removeEventListener('click', onCancel);
            if (btnClose) btnClose.removeEventListener('click', onCancel);
            document.removeEventListener('keydown', onKeyDown);
            if (dangerous && btnConfirm) {
                btnConfirm.classList.remove('btn-danger');
                if (swappedPrimary) btnConfirm.classList.add('btn-primary');
            }
            return checked;
        }

        function onConfirm() {
            const checked = cleanup();
            resolve({ confirmed: true, checked });
        }

        function onCancel() {
            const checked = cleanup();
            resolve({ confirmed: false, checked });
        }

        function onKeyDown(e) {
            if (e.key === 'Escape') onCancel();
            if (e.key === 'Enter') {
                if (dangerous) {
                    e.preventDefault();
                    return;
                }
                onConfirm();
            }
        }

        function onBackdropClick(e) {
            if (e.target === modal) onCancel();
        }

        if (btnConfirm) btnConfirm.addEventListener('click', onConfirm);
        if (btnCancel) btnCancel.addEventListener('click', onCancel);
        if (btnClose) btnClose.addEventListener('click', onCancel);
        if (modal) modal.addEventListener('click', onBackdropClick);
        document.addEventListener('keydown', onKeyDown);

        const initialFocus = dangerous ? btnCancel : btnConfirm;
        if (initialFocus) setTimeout(() => initialFocus.focus(), 50);
    });
}

export function showAppAlert(message, title = '', options = {}) {
    return new Promise((resolve) => {
        const modal = document.getElementById('app-dialog-modal');
        const cardEl = document.getElementById('app-dialog-card');
        const iconEl = document.getElementById('app-dialog-icon');
        const titleEl = document.getElementById('app-dialog-title');
        const headerEl = document.getElementById('app-dialog-header');
        const msgEl = document.getElementById('app-dialog-message');
        const detailsEl = document.getElementById('app-dialog-details');
        const detailsSummaryEl = document.getElementById('app-dialog-details-summary');
        const detailsTextEl = document.getElementById('app-dialog-details-text');
        const btnCancel = document.getElementById('btn-dialog-cancel');
        const btnConfirm = document.getElementById('btn-dialog-confirm');
        const btnClose = document.getElementById('btn-close-app-dialog');

        const normalizedMessage = (message && typeof message === 'object' && 'message' in message)
            ? message.message
            : message;
        const details = options?.details || (message && typeof message === 'object' && message.details ? message.details : '');
        const dialogType = inferDialogType(title, options?.type);

        applyDialogChrome({ cardEl, iconEl, detailsEl, detailsSummaryEl, detailsTextEl, btnCancel, btnConfirm, type: dialogType, details });

        if (titleEl) titleEl.textContent = title;
        if (headerEl) headerEl.style.display = title ? 'flex' : 'none';

        if (msgEl) msgEl.textContent = normalizedMessage;
        if (btnCancel) btnCancel.style.display = 'none';
        if (modal) {
            modal.style.zIndex = '30000';
            modal.style.display = 'flex';
        }

        function cleanup() {
            if (modal) {
                modal.style.display = 'none';
                modal.removeEventListener('click', onBackdropClick);
            }
            if (cardEl) cardEl.classList.remove(...TYPE_CLASSES);
            if (detailsEl) detailsEl.style.display = 'none';
            if (btnConfirm) btnConfirm.removeEventListener('click', onConfirm);
            if (btnClose) btnClose.removeEventListener('click', onCancel);
            document.removeEventListener('keydown', onKeyDown);
        }

        function onConfirm() {
            cleanup();
            resolve(true);
        }

        function onCancel() {
            cleanup();
            resolve(false);
        }

        function onKeyDown(e) {
            if (e.key === 'Escape' || e.key === 'Enter') onConfirm();
        }

        function onBackdropClick(e) {
            if (e.target === modal) onConfirm();
        }

        if (btnConfirm) btnConfirm.addEventListener('click', onConfirm);
        if (btnClose) btnClose.addEventListener('click', onCancel);
        if (modal) modal.addEventListener('click', onBackdropClick);
        document.addEventListener('keydown', onKeyDown);

        if (btnConfirm) setTimeout(() => btnConfirm.focus(), 50);
    });
}

export function showAppPrompt(message, defaultValue = '', title = '') {
    return new Promise((resolve) => {
        const modal = document.getElementById('app-dialog-modal');
        const cardEl = document.getElementById('app-dialog-card');
        const iconEl = document.getElementById('app-dialog-icon');
        const titleEl = document.getElementById('app-dialog-title');
        const headerEl = document.getElementById('app-dialog-header');
        const msgEl = document.getElementById('app-dialog-message');
        const detailsEl = document.getElementById('app-dialog-details');
        const detailsSummaryEl = document.getElementById('app-dialog-details-summary');
        const detailsTextEl = document.getElementById('app-dialog-details-text');
        const inputContainer = document.getElementById('app-dialog-input-container');
        const inputEl = document.getElementById('app-dialog-input');
        const btnCancel = document.getElementById('btn-dialog-cancel');
        const btnConfirm = document.getElementById('btn-dialog-confirm');
        const btnClose = document.getElementById('btn-close-app-dialog');

        applyDialogChrome({ cardEl, iconEl, detailsEl, detailsSummaryEl, detailsTextEl, btnCancel, btnConfirm, type: 'info', details: '' });

        if (titleEl) titleEl.textContent = title;
        if (headerEl) headerEl.style.display = title ? 'flex' : 'none';

        if (msgEl) msgEl.textContent = message;
        if (inputContainer) inputContainer.style.display = 'block';
        if (inputEl) {
            inputEl.value = defaultValue;
        }
        if (btnCancel) btnCancel.style.display = 'inline-block';
        if (modal) {
            modal.style.zIndex = '30000';
            modal.style.display = 'flex';
        }

        function cleanup() {
            if (modal) {
                modal.style.display = 'none';
                modal.removeEventListener('click', onBackdropClick);
            }
            if (cardEl) cardEl.classList.remove(...TYPE_CLASSES);
            if (detailsEl) detailsEl.style.display = 'none';
            if (inputContainer) inputContainer.style.display = 'none';
            if (btnConfirm) btnConfirm.removeEventListener('click', onConfirm);
            if (btnCancel) btnCancel.removeEventListener('click', onCancel);
            if (btnClose) btnClose.removeEventListener('click', onCancel);
            document.removeEventListener('keydown', onKeyDown);
        }

        function onConfirm() {
            const val = inputEl ? inputEl.value.trim() : '';
            cleanup();
            resolve(val);
        }

        function onCancel() {
            cleanup();
            resolve(null);
        }

        function onKeyDown(e) {
            if (e.key === 'Escape') onCancel();
            if (e.key === 'Enter') onConfirm();
        }

        function onBackdropClick(e) {
            if (e.target === modal) onCancel();
        }

        if (btnConfirm) btnConfirm.addEventListener('click', onConfirm);
        if (btnCancel) btnCancel.addEventListener('click', onCancel);
        if (btnClose) btnClose.addEventListener('click', onCancel);
        if (modal) modal.addEventListener('click', onBackdropClick);
        document.addEventListener('keydown', onKeyDown);

        if (inputEl) {
            setTimeout(() => {
                inputEl.focus();
                inputEl.select();
            }, 50);
        }
    });
}
