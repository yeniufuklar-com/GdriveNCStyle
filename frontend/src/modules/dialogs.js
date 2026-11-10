// In-App Custom Dialogs (Replaces native browser prompt/alert/confirm)

// options.dangerous === true (security-sensitive confirmations): Enter never
// confirms, the Cancel button gets the initial focus and the confirm button is
// styled as dangerous. Without options the behaviour is unchanged.
export function showAppConfirm(message, title = '', options = {}) {
    const dangerous = !!(options && options.dangerous === true);
    return new Promise((resolve) => {
        const modal = document.getElementById('app-dialog-modal');
        const titleEl = document.getElementById('app-dialog-title');
        const headerEl = document.getElementById('app-dialog-header');
        const msgEl = document.getElementById('app-dialog-message');
        const btnCancel = document.getElementById('btn-dialog-cancel');
        const btnConfirm = document.getElementById('btn-dialog-confirm');
        const btnClose = document.getElementById('btn-close-app-dialog');

        if (titleEl) titleEl.textContent = title;
        if (headerEl) headerEl.style.display = title ? 'flex' : 'none';

        if (msgEl) msgEl.textContent = message;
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

export function showAppAlert(message, title = '') {
    return new Promise((resolve) => {
        const modal = document.getElementById('app-dialog-modal');
        const titleEl = document.getElementById('app-dialog-title');
        const headerEl = document.getElementById('app-dialog-header');
        const msgEl = document.getElementById('app-dialog-message');
        const btnCancel = document.getElementById('btn-dialog-cancel');
        const btnConfirm = document.getElementById('btn-dialog-confirm');
        const btnClose = document.getElementById('btn-close-app-dialog');

        if (titleEl) titleEl.textContent = title;
        if (headerEl) headerEl.style.display = title ? 'flex' : 'none';

        if (msgEl) msgEl.textContent = message;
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
        const titleEl = document.getElementById('app-dialog-title');
        const headerEl = document.getElementById('app-dialog-header');
        const msgEl = document.getElementById('app-dialog-message');
        const inputContainer = document.getElementById('app-dialog-input-container');
        const inputEl = document.getElementById('app-dialog-input');
        const btnCancel = document.getElementById('btn-dialog-cancel');
        const btnConfirm = document.getElementById('btn-dialog-confirm');
        const btnClose = document.getElementById('btn-close-app-dialog');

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
