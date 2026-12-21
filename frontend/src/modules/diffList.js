// Shared diff list module (NCommander + Compare tab): backend bindings, change
// events, and the confirm dialog. Pure helpers live in diffListCore.js.
import {
    NCDiffCompare, NCDiffCancel, NCDiffCurrent, NCDiffClear,
    NCDiffDirMarks, NCDiffPreview, NCDiffStartJob, NCCheckCloudRelay
} from '../../wailsjs/go/main/App.js';
import { EventsOn } from '../../wailsjs/runtime/runtime.js';
import { showAppConfirm } from './dialogs.js';
import { t, tf } from './i18n.js';
import { getEffectiveMaxSpeedMBps } from './settings.js';
import { openRelayJobsModal } from './cloudRelayJobs.js';
import {
    defaultCategories, buildSummaryText, statusClass, categoryDefsFor, categoryCountFor, makeSeq,
    panelSideForDiff, relPathInRoot, skipReasonText,
    migrateCompareHistoryEntry, compareHistoryKey, compareBadgeCounts, sourceKindClass,
    contentVerifyAllowed, driveDedupSide, diffStatusLabel, encodeCompareFavorite, compareFavoriteToDisk,
    failedListRetryState
} from './diffListCore.js';

export {
    defaultCategories, buildSummaryText, statusClass, panelSideForDiff, relPathInRoot, skipReasonText,
    migrateCompareHistoryEntry, compareHistoryKey, compareBadgeCounts, sourceKindClass,
    contentVerifyAllowed, driveDedupSide, diffStatusLabel, encodeCompareFavorite, compareFavoriteToDisk,
    failedListRetryState
};

export const diffState = { current: null };
const listeners = new Set();
const marksCache = new Map();

export function onDiffChanged(cb) {
    listeners.add(cb);
    return () => listeners.delete(cb);
}

let subscribed = false;
function ensureSubscribed() {
    if (subscribed) return;
    subscribed = true;
    try {
        EventsOn('nc:diff_changed', async (data) => {
            marksCache.clear();
            try {
                diffState.current = (data && data.state === 'cleared') ? null : await NCDiffCurrent();
            } catch (_) { /* keep previous state */ }
            listeners.forEach((cb) => { try { cb(diffState.current, data); } catch (_) { /* ignore */ } });
        });
    } catch (e) { console.warn('diffList: nc:diff_changed subscription failed', e); }
}
ensureSubscribed();

export async function runDiffCompare(req) {
    marksCache.clear();
    const view = await NCDiffCompare(req);
    diffState.current = view || null;
    return diffState.current;
}

export function cancelDiffCompare() { return NCDiffCancel(); }

export async function clearDiff() {
    marksCache.clear();
    await NCDiffClear();
    diffState.current = null;
}

export async function getDirMarks(side, dirPath) {
    const key = side + '\u0000' + (dirPath || '');
    if (marksCache.has(key)) return marksCache.get(key);
    const p = NCDiffDirMarks(side, dirPath || '').then((m) => m || {}).catch((e) => {
        marksCache.delete(key);
        throw e;
    });
    marksCache.set(key, p);
    return p;
}

// The NC tab registers its worker-count getter (the slider lives there).
let workerCountProvider = null;
export function setDiffWorkerCountProvider(fn) { workerCountProvider = fn; }
function currentWorkerCount() {
    if (workerCountProvider) {
        const n = parseInt(workerCountProvider(), 10);
        if (!isNaN(n) && n >= 1) return n;
    }
    return 6; // same default as the NC tab's getWorkerCount()
}

// ---------------------------------------------------------------------------
// Toast (self-contained, reuses .nc-share-toast styles)
// ---------------------------------------------------------------------------
let toastTimer = null;
function toast(text, warn = false, ms = 3500) {
    let el = document.getElementById('nc-diff-toast');
    if (!el) {
        el = document.createElement('div');
        el.id = 'nc-diff-toast';
        el.setAttribute('role', 'status');
        document.body.appendChild(el);
    }
    el.className = 'nc-share-toast' + (warn ? ' warn' : '');
    el.textContent = text;
    el.style.display = 'block';
    if (toastTimer) clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { el.style.display = 'none'; }, ms);
}

function fmtBytes(n) {
    if (!n) return '0 B';
    const u = ['B', 'KB', 'MB', 'GB', 'TB'];
    let i = 0, v = n;
    while (v >= 1024 && i < u.length - 1) { v /= 1024; i++; }
    return (i === 0 ? v : v.toFixed(1)) + ' ' + u[i];
}

const OP_TITLES = {
    delete: ['diff_dlg_title_delete', 'Fark listesinden sil'],
    move: ['diff_dlg_title_move', 'Fark listesinden taşı'],
    copy: ['diff_dlg_title_copy', 'Fark listesinden kopyala'],
    sync: ['diff_dlg_title_sync', 'Fark listesinden eşitle']
};

const MAX_LIST = 500;

// Confirm dialog. Resolves job ids, {legacy:true} or null (cancel).
// allowLegacy=false hides the "apply without the diff list" option (callers
// with no legacy flow, e.g. the Compare tab); queuedText replaces the success
// toast text. scopeLabel describes a narrowed scopePaths (selection or
// sub-folder); the dialog shows it with a button that widens the job to the
// whole diff list.
export function openDiffJobDialog({ op, side, scopePaths = [], scopeLabel = '', allowLegacy = true, queuedText = '' }) {
    return new Promise((resolve) => {
        const diffId = diffState.current ? diffState.current.id : '';
        const selected = new Set(defaultCategories(op));
        const seq = makeSeq();
        let preview = null;
        let debounce = null;
        let busy = false;
        let closed = false;
        let relayUnavailableForceLocal = false;
        let scope = Array.isArray(scopePaths) ? scopePaths.slice() : [];
        const narrowed = () => scope.length > 0;
        const catLabels = new Map();

        const overlay = document.createElement('div');
        overlay.className = 'modal-overlay nc-diff-dialog-overlay';
        const [tk, tfb] = OP_TITLES[op] || OP_TITLES.sync;
        overlay.innerHTML = `
            <div class="nc-diff-dialog" role="dialog" aria-modal="true">
                <h3 class="nc-diff-dlg-title"></h3>
                <div class="nc-diff-dlg-scope"><span class="nc-diff-dlg-scope-text"></span><button type="button" class="btn-secondary nc-diff-dlg-scope-all"></button></div>
                <div class="nc-diff-dlg-cats"></div>
                <div class="nc-diff-dlg-summary"></div>
                <div class="nc-diff-dlg-target"></div>
                <div class="nc-diff-dlg-list"></div>
                <div class="nc-diff-dlg-excluded"></div>
                <div class="nc-diff-dlg-empty"></div>
                <div class="nc-diff-dlg-warning"></div>
                <div class="nc-diff-dlg-relay" style="display:none;margin:8px 0;padding:8px 10px;border-radius:6px;border:1px solid var(--border-color);font-size:12px;">
                    <div class="nc-diff-dlg-relay-msg"></div>
                    <label class="nc-diff-dlg-relay-local" style="display:none;margin-top:6px;gap:6px;align-items:center;cursor:pointer;">
                        <input type="checkbox" class="nc-diff-dlg-relay-local-cb"> <span></span>
                    </label>
                </div>
                <label class="nc-diff-dlg-legacy"><input type="checkbox"> <span></span></label>
                <div class="nc-diff-dlg-error"></div>
                <div class="nc-diff-dlg-buttons">
                    <button type="button" class="btn-secondary nc-diff-dlg-cancel"></button>
                    <button type="button" class="btn-primary nc-diff-dlg-ok"></button>
                </div>
            </div>`;
        const q = (s) => overlay.querySelector(s);
        const relayBox = q('.nc-diff-dlg-relay');
        const relayMsg = q('.nc-diff-dlg-relay-msg');
        const relayLocalLabel = q('.nc-diff-dlg-relay-local');
        const relayLocalCb = q('.nc-diff-dlg-relay-local-cb');
        q('.nc-diff-dlg-relay-local span').textContent =
            t('nc_relay_use_local_instead', 'Bu işlemde Rclone yerine yerel bilgisayar üzerinden aktar');

        async function checkRelay() {
            if (op === 'delete' || !diffState.current) return;
            const leftKind = diffState.current.left && diffState.current.left.source_kind;
            const rightKind = diffState.current.right && diffState.current.right.source_kind;
            if (!leftKind || !rightKind) return;
            const pairs = op === 'sync'
                ? [[leftKind, rightKind], [rightKind, leftKind]]
                : (side === 'right' ? [[rightKind, leftKind]] : [[leftKind, rightKind]]);
            try {
                let matched = null;
                for (const [sk, tk] of pairs) {
                    const rc = await NCCheckCloudRelay(sk, tk);
                    if (closed) return;
                    if (rc && rc.enabled && rc.eligible && rc.provider === 'relay_server') {
                        matched = rc;
                        if (!rc.available) break;
                    }
                }
                if (!matched || closed) return;
                relayBox.style.display = '';
                if (matched.available) {
                    relayUnavailableForceLocal = false;
                    relayBox.style.background = 'rgba(37,99,235,0.08)';
                    relayBox.style.borderColor = 'rgba(37,99,235,0.35)';
                    relayMsg.textContent = `⚡ ${t('settings_cloudrelay_provider_relay_server', 'GDriveTools Cloud Relay Server (24/7)')}${matched.version ? ' — ' + matched.version : ''}`;
                    relayLocalLabel.style.display = 'flex';
                    relayLocalCb.checked = false;
                } else {
                    relayUnavailableForceLocal = true;
                    relayBox.style.background = 'rgba(217,119,6,0.10)';
                    relayBox.style.borderColor = 'rgba(217,119,6,0.45)';
                    const reason = matched.error || t('nc_relay_err_unknown', 'Bilinmeyen bağlantı hatası');
                    relayMsg.textContent = `⚠️ ${t('settings_cloudrelay_badge_err', 'Bağlantı Hatası')}: ${reason}`;
                    relayLocalLabel.style.display = 'none';
                    relayLocalCb.checked = true;
                }
            } catch {
                // Ignore precheck failure; backend handles normal path.
            }
        }
        q('.nc-diff-dlg-title').textContent = t(tk, tfb);
        q('.nc-diff-dlg-legacy span').textContent =
            t('diff_dlg_legacy', 'Fark listesini kullanmadan uygula');
        const btnCancel = q('.nc-diff-dlg-cancel');
        const btnOk = q('.nc-diff-dlg-ok');
        btnCancel.textContent = t('btn_cancel', 'İptal');
        btnOk.textContent = t('diff_dlg_confirm', 'Onayla');
        const legacyCb = q('.nc-diff-dlg-legacy input');
        if (!allowLegacy) q('.nc-diff-dlg-legacy').remove();
        const scopeRow = q('.nc-diff-dlg-scope');
        const btnScopeAll = q('.nc-diff-dlg-scope-all');
        btnScopeAll.textContent = t('diff_dlg_scope_all', 'Tüm fark listesi');
        function renderScope() {
            if (!narrowed()) { scopeRow.style.display = 'none'; return; }
            scopeRow.style.display = '';
            q('.nc-diff-dlg-scope-text').textContent = scopeLabel ||
                tf('diff_dlg_scope_many', 'Kapsam: seçili {n} öğe', { n: scope.length });
        }

        const summary = (diffState.current && diffState.current.summary) || {};
        const counts = summary.counts || {};

        // Narrowed scope: counts inside the scope from the preview (unknown
        // until it arrives). Whole list: the diff summary, only categories it
        // can answer exactly.
        function categoryCount(key) {
            if (narrowed()) {
                const sc = preview && preview.scope_counts;
                return (sc && typeof sc[key] === 'number') ? sc[key] : null;
            }
            return categoryCountFor(op, side, key, counts, summary);
        }

        function updateCatCounts() {
            for (const [key, { sp, base }] of catLabels) {
                const c = categoryCount(key);
                sp.textContent = base + (c === null ? '' : ' (' + c + ')');
            }
        }

        function renderCats() {
            const box = q('.nc-diff-dlg-cats');
            box.innerHTML = '';
            catLabels.clear();
            for (const [key, tkey, fb] of categoryDefsFor(op)) {
                const lab = document.createElement('label');
                lab.className = 'nc-diff-dlg-cat';
                const cb = document.createElement('input');
                cb.type = 'checkbox';
                cb.checked = selected.has(key);
                cb.addEventListener('change', () => {
                    if (cb.checked) selected.add(key); else selected.delete(key);
                    schedulePreview();
                });
                const sp = document.createElement('span');
                catLabels.set(key, { sp, base: t(tkey, fb) });
                lab.append(cb, sp);
                box.appendChild(lab);
            }
            updateCatCounts();
        }

        function renderPreview() {
            const p = preview;
            const sumEl = q('.nc-diff-dlg-summary');
            const listEl = q('.nc-diff-dlg-list');
            const tgtEl = q('.nc-diff-dlg-target');
            const exEl = q('.nc-diff-dlg-excluded');
            const warnEl = q('.nc-diff-dlg-warning');
            const emptyEl = q('.nc-diff-dlg-empty');
            updateCatCounts();
            if (!p) {
                emptyEl.textContent = '';
                sumEl.textContent = q('.nc-diff-dlg-error').textContent
                    ? '' : t('diff_dlg_loading', 'Yükleniyor...');
                listEl.innerHTML = ''; tgtEl.textContent = ''; exEl.textContent = ''; warnEl.textContent = '';
                btnOk.disabled = true;
                return;
            }
            sumEl.textContent = buildSummaryText(p, op, tf) +
                (p.bytes ? ' (' + fmtBytes(p.bytes) + ')' : '');
            const tgt = p.target && (p.target.display || p.target.root_path);
            tgtEl.textContent = (op === 'delete' || !tgt) ? '' :
                tf('diff_dlg_target', 'Hedef: {target}', { target: tgt });
            listEl.innerHTML = '';
            const items = p.items || [];
            for (const it of items.slice(0, MAX_LIST)) {
                const row = document.createElement('div');
                row.className = 'nc-diff-dlg-row ' + statusClass(it.status);
                row.textContent = (it.is_dir ? '📁 ' : '') + it.rel_path;
                listEl.appendChild(row);
            }
            const more = (p.total_items || items.length) - Math.min(items.length, MAX_LIST);
            if (more > 0) {
                const row = document.createElement('div');
                row.className = 'nc-diff-dlg-more';
                row.textContent = tf('diff_dlg_more', 've {n} öğe daha', { n: more });
                listEl.appendChild(row);
            }
            const parts = [];
            if (p.excluded_blocked) parts.push(tf('diff_dlg_excl_blocked',
                '{n} öğe karşılaştırılamadığı için dışarıda bırakıldı.', { n: p.excluded_blocked }));
            if (p.excluded_locked) parts.push(tf('diff_dlg_excl_locked',
                '{n} öğe başka bir işte olduğu için dışarıda bırakıldı.', { n: p.excluded_locked }));
            exEl.textContent = parts.join(' ');
            warnEl.className = 'nc-diff-dlg-warning';
            if (op === 'delete') {
                if (p.permanent_delete) {
                    warnEl.classList.add('nc-diff-dlg-danger');
                    warnEl.textContent = t('diff_dlg_permanent',
                        'DİKKAT: Bu kaynakta silme KALICIDIR; öğeler geri alınamaz.');
                } else {
                    warnEl.textContent = t('diff_dlg_trash',
                        'Öğeler Çöp Kutusu\'na taşınacak; oradan geri alınabilir.');
                }
            } else {
                warnEl.textContent = '';
            }
            const empty = !(p.total_items > 0 || items.length > 0);
            emptyEl.textContent = (!empty || legacyCb.checked) ? '' : (narrowed()
                ? t('diff_dlg_empty_scope', 'Kapsamda işlenecek fark yok. Tüm listeye uygulamak için "Tüm fark listesi" düğmesini kullanın.')
                : t('diff_dlg_empty', 'Seçili kategorilerde işlenecek fark yok.'));
            btnOk.disabled = busy || (empty && !legacyCb.checked);
            btnOk.classList.toggle('btn-danger', op === 'delete' && !!p.permanent_delete);
            btnOk.classList.toggle('btn-primary', !(op === 'delete' && p.permanent_delete));
        }

        function request() {
            return {
                diff_id: diffId, op, side,
                categories: Array.from(selected),
                scope_paths: scope,
                worker_count: currentWorkerCount(),
                max_speed_mbps: getEffectiveMaxSpeedMBps() || 0,
                force_local: Boolean(relayUnavailableForceLocal || (relayLocalCb && relayLocalCb.checked))
            };
        }

        async function loadPreview() {
            const my = seq.next();
            try {
                const p = await NCDiffPreview(request());
                if (!seq.isCurrent(my)) return; // stale response
                preview = p;
                q('.nc-diff-dlg-error').textContent = '';
            } catch (e) {
                if (!seq.isCurrent(my)) return;
                preview = null;
                q('.nc-diff-dlg-error').textContent = String((e && e.message) || e);
            }
            renderPreview();
        }

        function schedulePreview() {
            if (debounce) clearTimeout(debounce);
            preview = null;
            renderPreview();
            debounce = setTimeout(loadPreview, 150);
        }

        function close(result) {
            closed = true;
            if (debounce) clearTimeout(debounce);
            seq.next(); // invalidate in-flight previews
            document.removeEventListener('keydown', onKey, true);
            overlay.remove();
            resolve(result);
        }

        function onKey(e) {
            if (e.key === 'Escape') {
                e.stopPropagation();
                if (!busy) close(null);
            }
        }

        legacyCb.addEventListener('change', renderPreview);
        btnScopeAll.addEventListener('click', () => {
            if (busy) return;
            scope = [];
            renderScope();
            updateCatCounts();
            schedulePreview();
        });
        btnCancel.addEventListener('click', () => { if (!busy) close(null); });
        overlay.addEventListener('mousedown', (e) => { if (e.target === overlay && !busy) close(null); });
        btnOk.addEventListener('click', async () => {
            if (busy) return;
            if (allowLegacy && legacyCb.checked) { close({ legacy: true }); return; }
            if (op === 'delete' && preview && preview.permanent_delete) {
                const ok = await showAppConfirm(
                    tf('diff_dlg_permanent_confirm',
                        '{n} öğe KALICI olarak silinecek ve geri alınamaz. Devam edilsin mi?',
                        { n: (preview.files || 0) + (preview.dirs || 0) }),
                    t('diff_dlg_permanent_title', 'Kalıcı Silme'),
                    { dangerous: true });
                if (!ok) return;
            }
            busy = true;
            btnOk.disabled = true;
            btnCancel.disabled = true;
            try {
                const res = await NCDiffStartJob(request());
                const ids = (res && res.job_ids) || [];
                const err = (res && res.error) || '';
                if (ids.length === 0) {
                    q('.nc-diff-dlg-error').textContent = err ||
                        t('diff_dlg_no_job', 'İş oluşturulamadı.');
                    busy = false;
                    btnCancel.disabled = false;
                    renderPreview();
                    return;
                }
                if (err) {
                    toast(tf('diff_dlg_partial',
                        '{n} iş kuyruğa eklendi, ancak hata oluştu: {err}',
                        { n: ids.length, err }), true, 8000);
                } else {
                    toast(queuedText || tf('diff_dlg_queued',
                        'İş kuyruğa eklendi ({n} iş).', { n: ids.length }), false, queuedText ? 6000 : 3500);
                }
                close(ids);
                if (ids.some((id) => typeof id === 'string' && id.startsWith('relay:'))) {
                    openRelayJobsModal();
                }
            } catch (e) {
                q('.nc-diff-dlg-error').textContent = String((e && e.message) || e);
                busy = false;
                btnCancel.disabled = false;
                renderPreview();
            }
        });

        document.addEventListener('keydown', onKey, true);
        document.body.appendChild(overlay);
        renderScope();
        renderCats();
        renderPreview();
        loadPreview();
        checkRelay();
        setTimeout(() => btnCancel.focus(), 30);
    });
}
