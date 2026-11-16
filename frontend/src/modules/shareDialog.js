// Google Drive sharing UI: "Paylaş…" dialog and "Bağlantıyı kopyala" action.
// All Drive-originated values (names, emails, display names) are rendered via
// textContent only; the markup lives in index.html (#nc-share-modal).

import { showAppAlert, showAppConfirm } from './dialogs.js';
import { t } from './i18n.js';
import { state } from './state.js';

// Safe wrapper for Wails App methods (same mechanism as tabNCommander.js)
const callApp = (method, ...args) => {
    if (typeof window !== 'undefined' && window?.go?.main?.App?.[method]) {
        return window.go.main.App[method](...args);
    }
    return Promise.reject(new Error(`Wails metodu bulunamadı: ${method}`));
};

// ---------------------------------------------------------------------------
// Pure helpers (no DOM; exported for tests)
// ---------------------------------------------------------------------------

const EMAIL_RE = /^[^\s@<>(),;:"\\]+@[^\s@<>(),;:"\\.]+(\.[^\s@<>(),;:"\\.]+)+$/;

export function isValidEmail(s) {
    return typeof s === 'string' && s.length <= 254 && EMAIL_RE.test(s);
}

/**
 * Split free text on comma / semicolon / whitespace. Lower-cases, trims and
 * de-duplicates. Returns { valid: string[], invalid: string[] }.
 */
export function parseEmails(text) {
    const seen = new Set();
    const valid = [];
    const invalid = [];
    String(text ?? '')
        .split(/[\s,;]+/)
        .map((x) => x.trim())
        .filter(Boolean)
        .forEach((raw) => {
            const e = raw.toLowerCase();
            if (seen.has(e)) return;
            seen.add(e);
            (isValidEmail(e) ? valid : invalid).push(e);
        });
    return { valid, invalid };
}

/**
 * Parse backend errors of the form `share_error:<code>: <Turkish message>`,
 * possibly wrapped by other text. Returns { code, message }.
 */
export function parseShareError(err) {
    const raw = String(err && err.message !== undefined ? err.message : err ?? '');
    const m = raw.match(/share_error:([a-z_]+):\s*([\s\S]*)$/);
    if (m) return { code: m[1], message: m[2].trim() };
    return { code: 'unknown', message: raw.trim() };
}

const KNOWN_CODES = ['not_allowed', 'invalid_sharing_request', 'policy_blocked', 'rate_limited',
    'not_found', 'invalid_email', 'invalid_role', 'unsupported_source', 'unknown'];

/**
 * User-facing text for an error code + backend message. Turkish UI shows the
 * backend message (more specific); other languages use the translated key.
 */
export function describeShareError(code, message) {
    const key = KNOWN_CODES.includes(code) ? `nc_share_err_${code}` : 'nc_share_err_unknown';
    const lang = (state && state.currentLang) || 'tr';
    if (lang !== 'tr' || !message) return t(key, message || '');
    return message;
}

/**
 * Path every follow-up call must use. In single-item mode, once
 * NCGetShareInfo resolved the item (shortcut targets etc.), use its drive_id.
 */
export function effectivePath(c) {
    if (!c.multi && c.info && c.info.drive_id) return `id:${c.info.drive_id}`;
    return c.items[0].path;
}

export function effectivePaths(c) {
    return c.multi ? c.items.map((i) => i.path) : [effectivePath(c)];
}

/** True when the current domain access belongs to a domain that is not the user's own Workspace domain. */
export function isForeignDomain(ga, info) {
    if (!ga || ga.type !== 'domain') return false;
    const own = String((info && info.account_domain) || '').toLowerCase();
    if (!info || !info.account_is_workspace || !own) return true;
    return Boolean(ga.domain) && String(ga.domain).toLowerCase() !== own;
}

/** Label domain for the "domain" option: the item's current domain first, then the account's. May be ''. */
export function pickDomainLabel(ga, info) {
    if (ga && ga.type === 'domain' && ga.domain) return ga.domain;
    return (info && info.account_is_workspace && info.account_domain) || '';
}

/** Whether the "domain" option should be listed at all. */
export function shouldOfferDomain(ga, info) {
    if (ga && ga.type === 'domain') return true;
    return Boolean(info && info.account_is_workspace && info.account_domain);
}

/** Public ("anyone") link with a role above reader needs an extra, role-naming confirmation. */
export function needsPublicRoleConfirm(type, role) {
    return type === 'anyone' && (role === 'writer' || role === 'commenter');
}

function errText(err) {
    const { code, message } = parseShareError(err);
    return describeShareError(code, message);
}

async function showShareError(err) {
    await showAppAlert(errText(err), t('nc_share_error_title', 'Paylaşım hatası'));
}

function fmt(template, values) {
    return String(template).replace(/\{(\w+)\}/g, (_, k) => (k in values ? String(values[k]) : `{${k}}`));
}

// ---------------------------------------------------------------------------
// Toast
// ---------------------------------------------------------------------------

let toastTimer = null;

function showToast(text, warn = false, ms = 2500) {
    if (typeof document === 'undefined') return;
    let el = document.getElementById('nc-share-toast');
    if (!el) {
        el = document.createElement('div');
        el.id = 'nc-share-toast';
        el.setAttribute('role', 'status');
        document.body.appendChild(el);
    }
    el.className = 'nc-share-toast' + (warn ? ' warn' : '');
    el.textContent = text;
    el.style.display = 'block';
    if (toastTimer) clearTimeout(toastTimer);
    toastTimer = setTimeout(() => {
        el.style.display = 'none';
        toastTimer = null;
    }, ms);
}

// ---------------------------------------------------------------------------
// Copy link(s)
// ---------------------------------------------------------------------------

async function writeClipboard(text) {
    try {
        await navigator.clipboard.writeText(text);
        return true;
    } catch (_) {
        try {
            await callApp('NCCopyToClipboard', text);
            return true;
        } catch (err) {
            console.error('[Share] clipboard failed:', err);
            return false;
        }
    }
}

export async function copyShareLinks(sourceKind, items) {
    const paths = (items || []).map((i) => i.path);
    if (paths.length === 0) return;
    let results;
    try {
        results = await callApp('NCGetShareLinks', sourceKind, paths);
    } catch (err) {
        await showShareError(err);
        return;
    }
    results = Array.isArray(results) ? results : [];
    const okLinks = results.filter((r) => r && r.link && !r.error_code).map((r) => r.link);
    const failed = results.filter((r) => !r || !r.link || r.error_code);

    if (okLinks.length === 0) {
        const first = failed.find((r) => r && (r.error || r.error_code));
        const msg = first ? describeShareError(first.error_code || 'unknown', first.error) : t('nc_share_no_links', 'Kopyalanacak bağlantı alınamadı.');
        await showAppAlert(msg, t('nc_share_error_title', 'Paylaşım hatası'));
        return;
    }
    if (!(await writeClipboard(okLinks.join('\n')))) {
        await showAppAlert(t('nc_share_copy_failed', 'Bağlantı panoya kopyalanamadı.'), t('nc_share_error_title', 'Paylaşım hatası'));
        return;
    }
    let text = okLinks.length === 1
        ? t('nc_share_link_copied', 'Bağlantı kopyalandı')
        : fmt(t('nc_share_links_copied', '{count} bağlantı kopyalandı'), { count: okLinks.length });
    if (failed.length > 0) {
        const first = failed.find((r) => r && (r.error || r.error_code));
        const why = first ? describeShareError(first.error_code || 'unknown', first.error) : '';
        text += '. ' + fmt(t('nc_share_links_failed', '{count} öğenin bağlantısı alınamadı: {error}'), { count: failed.length, error: why });
    }
    showToast(text, failed.length > 0, failed.length > 0 ? 7000 : 2500);
}

// ---------------------------------------------------------------------------
// Share dialog
// ---------------------------------------------------------------------------

const ctx = {
    sourceKind: '',
    items: [],
    multi: false,
    info: null,
    busy: false,
    loading: false,
    seq: 0,          // guards against stale async results after close/reopen
    prevGA: 'restricted',
    prevGARole: 'reader',
    foreignDomain: false,
    wired: false,
    escHandler: null,
};

const $ = (id) => document.getElementById(id);

function roleLabel(role) {
    switch (role) {
        case 'owner': return t('nc_share_role_owner', 'Sahip');
        case 'organizer': return t('nc_share_role_organizer', 'Yönetici');
        case 'fileOrganizer': return t('nc_share_role_file_organizer', 'İçerik yöneticisi');
        case 'writer': return t('nc_share_role_writer', 'Düzenleyen');
        case 'commenter': return t('nc_share_role_commenter', 'Yorumcu');
        case 'reader': return t('nc_share_role_reader', 'Görüntüleyen');
        default: return String(role || '');
    }
}

function canShare() {
    return ctx.multi || !ctx.info || ctx.info.can_share !== false;
}

/** Enable/disable every mutating control according to busy / can_share state. */
function applyDisabled() {
    const modal = $('nc-share-modal');
    if (!modal) return;
    const off = ctx.busy || ctx.loading || !canShare();
    modal.querySelectorAll('.nc-share-mut').forEach((el) => { el.disabled = off; });
    const copyBtn = $('btn-nc-share-copy-link');
    if (copyBtn) copyBtn.disabled = ctx.busy;
    // Role of a foreign domain's access is not the user's to edit as "own domain"
    const gaType = $('nc-share-ga-type');
    const gaRole = $('nc-share-ga-role');
    if (ctx.foreignDomain && !ctx.multi && gaType && gaRole && gaType.value === 'domain') gaRole.disabled = true;
}

function renderDiscoverable(on) {
    let el = document.getElementById('nc-share-ga-discoverable');
    if (!el) {
        const hint = $('nc-share-ga-hint');
        if (!hint || !hint.parentNode) return;
        el = document.createElement('div');
        el.id = 'nc-share-ga-discoverable';
        el.className = 'nc-share-notice';
        hint.parentNode.insertBefore(el, hint.nextSibling);
    }
    el.textContent = t('nc_share_discoverable_warning', 'Bu öğe şu anda herkese açık olarak (veya alan içinde) aranıp bulunabiliyor. Ayarı yeniden uygulamak öğeyi yalnızca bağlantıyla erişilebilir yapar.');
    el.style.display = on ? '' : 'none';
}

function setBusy(b) {
    ctx.busy = b;
    applyDisabled();
}

function show(id, on) {
    const el = $(id);
    if (el) el.style.display = on ? '' : 'none';
}

function setTitle() {
    const el = $('nc-share-title');
    if (!el) return;
    if (ctx.multi) {
        el.textContent = fmt(t('nc_share_title_multi', '{count} öğeyi paylaş'), { count: ctx.items.length });
    } else {
        const name = (ctx.info && ctx.info.name) || ctx.items[0].name || '';
        el.textContent = fmt(t('nc_share_title_single', '“{name}” öğesini paylaş'), { name });
    }
    el.title = el.textContent;
}

function makeOption(value, text) {
    const o = document.createElement('option');
    o.value = value;
    o.textContent = text;
    return o;
}

function makeRoleSelect(current) {
    const sel = document.createElement('select');
    sel.className = 'nc-share-select nc-share-mut';
    ['reader', 'commenter', 'writer'].forEach((r) => sel.appendChild(makeOption(r, roleLabel(r))));
    if (!['reader', 'commenter', 'writer'].includes(current)) sel.appendChild(makeOption(current, roleLabel(current)));
    sel.value = current;
    return sel;
}

// ----- general access -----

function buildGAOptions(domainLabel, includeUnselected, offerDomain) {
    const sel = $('nc-share-ga-type');
    sel.textContent = '';
    if (includeUnselected) sel.appendChild(makeOption('', t('nc_share_ga_unselected', 'Seçin…')));
    sel.appendChild(makeOption('restricted', t('nc_share_ga_restricted', 'Kısıtlanmış')));
    sel.appendChild(makeOption('anyone', t('nc_share_ga_anyone', 'Bağlantıya sahip herkes')));
    if (offerDomain) {
        sel.appendChild(makeOption('domain', fmt(t('nc_share_ga_domain', '{domain} alanındaki herkes'), { domain: domainLabel })));
    }
}

function updateGAUi() {
    const type = $('nc-share-ga-type').value;
    show('nc-share-ga-role', type === 'anyone' || type === 'domain');
    const hint = $('nc-share-ga-hint');
    if (hint) {
        if (ctx.multi || !type) hint.textContent = '';
        else if (ctx.foreignDomain && type === 'domain') {
            hint.textContent = fmt(t('nc_share_ga_foreign_hint', 'Bu erişim başka bir alana ({domain}) ait. Başka bir seçenek seçmek bu alanın erişimini değiştirir.'),
                { domain: pickDomainLabel(ctx.info && ctx.info.general_access, ctx.info) });
        }
        else if (type === 'restricted') hint.textContent = t('nc_share_ga_restricted_hint', 'Yalnızca eklenen kişiler açabilir.');
        else if (type === 'anyone') hint.textContent = t('nc_share_ga_anyone_hint', 'Bağlantıya sahip olan herkes açabilir.');
        else hint.textContent = t('nc_share_ga_domain_hint', 'Alandaki herkes bağlantıyla açabilir.');
    }
}

async function confirmAnyone() {
    return showAppConfirm(
        t('nc_share_anyone_confirm', 'Bağlantıya sahip olan herkes bu öğeye erişebilecek. Devam etmek istiyor musunuz?'),
        t('nc_share_anyone_confirm_title', 'Herkese açık paylaşım'),
        { dangerous: true }
    );
}

// ----- rendering -----

function renderPeople() {
    const list = $('nc-share-people-list');
    list.textContent = '';
    const perms = (ctx.info && ctx.info.permissions) || [];
    if (perms.length === 0) {
        const empty = document.createElement('div');
        empty.className = 'nc-share-note';
        empty.textContent = t('nc_share_no_people', 'Henüz kimseyle paylaşılmadı.');
        list.appendChild(empty);
        return;
    }
    perms.forEach((p) => {
        const row = document.createElement('div');
        row.className = 'nc-share-person';

        const info = document.createElement('div');
        info.className = 'nc-share-person-info';
        const nameEl = document.createElement('div');
        nameEl.className = 'nc-share-person-name';
        let primary = p.display_name || p.email || p.domain || p.id || '';
        if (p.is_me) primary += ` (${t('nc_share_you', 'siz')})`;
        nameEl.textContent = primary;
        info.appendChild(nameEl);
        const subParts = [];
        if (p.email && p.email !== primary) subParts.push(p.email);
        if (p.type === 'group') subParts.push(t('nc_share_group', 'grup'));
        if (p.inherited) subParts.push(t('nc_share_inherited', 'devralınan erişim'));
        if (subParts.length) {
            const sub = document.createElement('div');
            sub.className = 'nc-share-person-sub';
            sub.textContent = subParts.join(' · ');
            info.appendChild(sub);
        }
        row.appendChild(info);

        if (p.is_owner || p.role === 'owner') {
            const r = document.createElement('span');
            r.className = 'nc-share-role-text';
            r.textContent = t('nc_share_role_owner', 'Sahip');
            row.appendChild(r);
        } else if (p.editable && canShare()) {
            const sel = makeRoleSelect(p.role);
            sel.addEventListener('change', () => onUpdateRole(p, sel));
            row.appendChild(sel);
            const rm = document.createElement('button');
            rm.className = 'btn btn-sm btn-outline nc-share-mut';
            rm.textContent = '✕';
            rm.title = t('nc_share_remove', 'Erişimi kaldır');
            rm.addEventListener('click', () => onRemove(p));
            row.appendChild(rm);
        } else {
            const r = document.createElement('span');
            r.className = 'nc-share-role-text';
            r.textContent = roleLabel(p.role);
            row.appendChild(r);
        }
        list.appendChild(row);
    });
}

function renderSingle() {
    const info = ctx.info;
    setTitle();
    show('nc-share-folder-note', Boolean(info.is_dir));
    const notice = $('nc-share-notice');
    if (info.can_share === false) {
        notice.textContent = t('nc_share_no_permission', 'Bu öğeyi paylaşma yetkiniz yok. Yalnızca bağlantıyı kopyalayabilirsiniz.');
        notice.style.display = '';
    } else {
        notice.style.display = 'none';
    }
    show('nc-share-add-section', true);
    show('nc-share-people-section', true);
    show('nc-share-general-section', true);
    show('btn-nc-share-ga-apply', false);

    renderPeople();

    const ga = info.general_access || { type: 'restricted' };
    const type = ['restricted', 'anyone', 'domain'].includes(ga.type) ? ga.type : 'restricted';
    const domainLabel = pickDomainLabel(ga, info);
    buildGAOptions(domainLabel, false, Boolean(domainLabel) && shouldOfferDomain(ga, info));
    $('nc-share-ga-type').value = type;
    $('nc-share-ga-role').value = ga.role && ['reader', 'commenter', 'writer'].includes(ga.role) ? ga.role : 'reader';
    ctx.prevGA = type;
    ctx.prevGARole = $('nc-share-ga-role').value;
    ctx.foreignDomain = isForeignDomain(ga, info);
    renderDiscoverable(Boolean(ga.discoverable) && type !== 'restricted');
    updateGAUi();
    applyDisabled();
}

function effectiveItems() {
    if (ctx.multi) return ctx.items;
    return [{ ...ctx.items[0], path: effectivePath(ctx) }];
}

async function loadInfo() {
    const seq = ctx.seq;
    ctx.loading = true;
    show('nc-share-loading', true);
    applyDisabled();
    try {
        const info = await callApp('NCGetShareInfo', ctx.sourceKind, ctx.items[0].path);
        if (seq !== ctx.seq) return;
        ctx.info = info;
        renderSingle();
    } catch (err) {
        if (seq !== ctx.seq) return;
        const notice = $('nc-share-notice');
        notice.textContent = `${t('nc_share_load_failed', 'Paylaşım bilgileri alınamadı.')} ${errText(err)}`;
        notice.style.display = '';
        showShareError(err);
    } finally {
        if (seq === ctx.seq) {
            ctx.loading = false;
            show('nc-share-loading', false);
            applyDisabled();
        }
    }
}

// ----- actions -----

function firstFailure(results) {
    return (results || []).find((r) => r && !r.ok);
}

function renderResults(results) {
    const list = $('nc-share-results-list');
    list.textContent = '';
    (results || []).forEach((r) => {
        const row = document.createElement('div');
        row.className = 'nc-share-person';
        if (!r.ok) {
            row.style.flexWrap = 'wrap';
            row.style.borderLeft = '3px solid var(--danger, #ef4444)';
            row.style.paddingLeft = '8px';
            row.style.background = 'rgba(239, 68, 68, 0.08)';
        }
        const info = document.createElement('div');
        info.className = 'nc-share-person-info';
        const n = document.createElement('div');
        n.className = 'nc-share-person-name';
        n.textContent = r.name || r.path || '';
        info.appendChild(n);
        row.appendChild(info);
        const st = document.createElement('span');
        if (r.ok) {
            st.className = 'nc-share-role-text';
            st.textContent = t('nc_share_result_ok', '✅ Tamam');
        } else {
            st.className = 'nc-share-role-text nc-share-result-err';
            st.textContent = '⚠️ ' + describeShareError(r.error_code || 'unknown', r.error);
            st.style.flexShrink = '1';
            st.style.flexBasis = '100%';
            st.style.whiteSpace = 'normal';
            st.style.wordBreak = 'break-word';
            st.style.fontWeight = '600';
        }
        row.appendChild(st);
        list.appendChild(row);
    });
    show('nc-share-results', true);
}

async function onAddPeople() {
    if (ctx.busy || !canShare()) return;
    const input = $('nc-share-emails');
    const errEl = $('nc-share-add-error');
    const { valid, invalid } = parseEmails(input.value);
    input.classList.remove('nc-share-invalid');
    errEl.style.display = 'none';
    if (valid.length === 0 && invalid.length === 0) {
        input.classList.add('nc-share-invalid');
        errEl.textContent = t('nc_share_no_emails', 'En az bir e-posta adresi girin.');
        errEl.style.display = '';
        input.focus();
        return;
    }
    if (invalid.length > 0) {
        input.classList.add('nc-share-invalid');
        errEl.textContent = fmt(t('nc_share_invalid_emails', 'Geçersiz e-posta adresi: {emails}'), { emails: invalid.join(', ') });
        errEl.style.display = '';
        input.focus();
        return;
    }
    const notify = $('nc-share-notify').checked;
    const req = {
        emails: valid,
        role: $('nc-share-add-role').value,
        notify,
        message: notify ? $('nc-share-message').value.trim() : '',
    };
    const seq = ctx.seq;
    setBusy(true);
    try {
        const results = await callApp('NCShareAddPeople', ctx.sourceKind, effectivePaths(ctx), req);
        if (seq !== ctx.seq) return;
        if (ctx.multi) {
            renderResults(results);
        } else {
            const bad = firstFailure(results);
            if (bad) {
                await showAppAlert(describeShareError(bad.error_code || 'unknown', bad.error), t('nc_share_error_title', 'Paylaşım hatası'));
            } else {
                input.value = '';
            }
        }
        if (!ctx.multi && seq === ctx.seq) await refreshInfo(seq);
    } catch (err) {
        if (seq === ctx.seq) await showShareError(err);
    } finally {
        if (seq === ctx.seq) setBusy(false);
    }
}

/** Re-fetch share info after a mutation (busy stays held by the caller). */
async function refreshInfo(seq) {
    try {
        const info = await callApp('NCGetShareInfo', ctx.sourceKind, effectivePath(ctx));
        if (seq !== ctx.seq) return;
        ctx.info = info;
        renderSingle();
    } catch (err) {
        if (seq === ctx.seq) await showShareError(err);
    }
}

async function onUpdateRole(p, sel) {
    if (ctx.busy) return;
    const seq = ctx.seq;
    setBusy(true);
    try {
        await callApp('NCShareUpdateRole', ctx.sourceKind, effectivePath(ctx), p.id, sel.value);
    } catch (err) {
        if (seq === ctx.seq) await showShareError(err);
    }
    if (seq === ctx.seq) {
        await refreshInfo(seq);
        setBusy(false);
    }
}

async function onRemove(p) {
    if (ctx.busy) return;
    const who = p.display_name || p.email || p.domain || '';
    const ok = await showAppConfirm(
        fmt(t('nc_share_remove_confirm', '{who} kişisinin erişimi kaldırılsın mı?'), { who }),
        t('nc_share_remove_title', 'Erişimi kaldır')
    );
    if (!ok || ctx.busy) return;
    const seq = ctx.seq;
    setBusy(true);
    try {
        await callApp('NCShareRemove', ctx.sourceKind, effectivePath(ctx), p.id);
    } catch (err) {
        if (seq === ctx.seq) await showShareError(err);
    }
    if (seq === ctx.seq) {
        await refreshInfo(seq);
        setBusy(false);
    }
}

async function applyGeneralAccess(type, role) {
    const seq = ctx.seq;
    setBusy(true);
    try {
        const results = await callApp('NCShareSetGeneralAccess', ctx.sourceKind, effectivePaths(ctx), type, type === 'restricted' ? '' : role);
        if (seq !== ctx.seq) return;
        if (ctx.multi) {
            renderResults(results);
        } else {
            const bad = firstFailure(results);
            if (bad) await showAppAlert(describeShareError(bad.error_code || 'unknown', bad.error), t('nc_share_error_title', 'Paylaşım hatası'));
        }
    } catch (err) {
        if (seq === ctx.seq) await showShareError(err);
    }
    if (seq === ctx.seq) {
        if (!ctx.multi) await refreshInfo(seq);
        setBusy(false);
    }
}

function confirmPublicRole(role) {
    return showAppConfirm(
        fmt(t('nc_share_role_confirm', 'Bağlantıya sahip olan herkes bu öğeyi "{role}" yetkisiyle kullanabilecek. Devam etmek istiyor musunuz?'), { role: roleLabel(role) }),
        t('nc_share_anyone_confirm_title', 'Herkese açık paylaşım'),
        { dangerous: true }
    );
}

async function onGAChange() {
    if (ctx.busy) return;
    const typeSel = $('nc-share-ga-type');
    const roleSel = $('nc-share-ga-role');
    const type = typeSel.value;
    if (ctx.multi) {
        updateGAUi();
        return;
    }
    if (type === ctx.prevGA) {
        updateGAUi();
        return;
    }
    // Switching to a public link always starts at the safest role
    if (type === 'anyone' || !roleSel.value) roleSel.value = 'reader';
    if (type === 'anyone' && !(await confirmAnyone())) {
        typeSel.value = ctx.prevGA;
        roleSel.value = ctx.prevGARole;
        updateGAUi();
        applyDisabled();
        return;
    }
    updateGAUi();
    await applyGeneralAccess(type, roleSel.value);
}

async function onGARoleChange() {
    if (ctx.busy || ctx.multi) return;
    const type = $('nc-share-ga-type').value;
    if (type !== 'anyone' && type !== 'domain') return;
    const roleSel = $('nc-share-ga-role');
    if (ctx.foreignDomain && type === 'domain') { roleSel.value = ctx.prevGARole; return; }
    if (needsPublicRoleConfirm(type, roleSel.value) && !(await confirmPublicRole(roleSel.value))) {
        roleSel.value = ctx.prevGARole;
        return;
    }
    await applyGeneralAccess(type, roleSel.value);
}

async function onGAApplyMulti() {
    if (ctx.busy || !ctx.multi) return;
    const type = $('nc-share-ga-type').value;
    if (!type) {
        await showAppAlert(t('nc_share_pick_access', 'Lütfen bir genel erişim seçeneği seçin.'), t('nc_share_error_title', 'Paylaşım hatası'));
        return;
    }
    const role = $('nc-share-ga-role').value;
    if (type === 'anyone') {
        const ok = needsPublicRoleConfirm(type, role) ? await confirmPublicRole(role) : await confirmAnyone();
        if (!ok) return;
    }
    await applyGeneralAccess(type, role);
}

// ----- open / close -----

function closeShareDialog() {
    const modal = $('nc-share-modal');
    if (modal) modal.style.display = 'none';
    ctx.seq++;
    ctx.busy = false;
    ctx.loading = false;
    if (ctx.escHandler) {
        document.removeEventListener('keydown', ctx.escHandler, true);
        ctx.escHandler = null;
    }
}

function wireOnce() {
    if (ctx.wired) return;
    ctx.wired = true;
    $('btn-nc-share-close')?.addEventListener('click', closeShareDialog);
    $('btn-nc-share-done')?.addEventListener('click', closeShareDialog);
    $('btn-nc-share-copy-link')?.addEventListener('click', async () => {
        if (ctx.busy) return;
        setBusy(true);
        try {
            await copyShareLinks(ctx.sourceKind, effectiveItems());
        } finally {
            setBusy(false);
        }
    });
    $('btn-nc-share-add')?.addEventListener('click', onAddPeople);
    $('nc-share-emails')?.addEventListener('keydown', (e) => {
        if (e.key === 'Enter') {
            e.preventDefault();
            onAddPeople();
        }
    });
    $('nc-share-emails')?.addEventListener('input', () => {
        $('nc-share-emails').classList.remove('nc-share-invalid');
        show('nc-share-add-error', false);
    });
    $('nc-share-notify')?.addEventListener('change', () => {
        show('nc-share-message', $('nc-share-notify').checked);
    });
    $('nc-share-ga-type')?.addEventListener('change', onGAChange);
    $('nc-share-ga-role')?.addEventListener('change', onGARoleChange);
    $('btn-nc-share-ga-apply')?.addEventListener('click', onGAApplyMulti);
}

/**
 * Open the share dialog. items = [{ path, name, is_dir }]. One item: full
 * dialog; several: simplified bulk mode (add people + general access).
 */
export async function openShareDialog(sourceKind, items) {
    const list = Array.isArray(items) ? items.filter((i) => i && i.path) : [];
    const modal = $('nc-share-modal');
    if (!modal || list.length === 0) return;
    wireOnce();

    ctx.seq++;
    ctx.sourceKind = sourceKind;
    ctx.items = list;
    ctx.multi = list.length > 1;
    ctx.info = null;
    ctx.busy = false;
    ctx.loading = false;
    ctx.prevGA = 'restricted';
    ctx.prevGARole = 'reader';
    ctx.foreignDomain = false;
    renderDiscoverable(false);

    // Reset UI
    $('nc-share-emails').value = '';
    $('nc-share-emails').classList.remove('nc-share-invalid');
    $('nc-share-message').value = '';
    $('nc-share-notify').checked = true;
    show('nc-share-message', true);
    show('nc-share-add-error', false);
    $('nc-share-add-role').value = 'reader';
    $('nc-share-people-list').textContent = '';
    $('nc-share-results-list').textContent = '';
    show('nc-share-results', false);
    show('nc-share-notice', false);
    show('nc-share-folder-note', false);
    show('nc-share-add-section', false);
    show('nc-share-people-section', false);
    show('nc-share-general-section', false);
    show('btn-nc-share-ga-apply', false);
    $('nc-share-ga-role').value = 'reader';
    setTitle();

    modal.style.display = 'flex';

    if (ctx.escHandler) document.removeEventListener('keydown', ctx.escHandler, true);
    ctx.escHandler = (e) => {
        if (e.key !== 'Escape') return;
        // A nested app dialog (confirm/alert) handles its own Escape.
        const dlg = $('app-dialog-modal');
        if (dlg && dlg.style.display && dlg.style.display !== 'none') return;
        e.preventDefault();
        e.stopPropagation();
        closeShareDialog();
    };
    document.addEventListener('keydown', ctx.escHandler, true);

    if (ctx.multi) {
        const seq = ctx.seq;
        show('nc-share-notice', true);
        $('nc-share-notice').textContent = t('nc_share_multi_note', 'Seçilen öğelerin hepsine aynı ayar uygulanır.');
        show('nc-share-folder-note', list.some((i) => i.is_dir));
        show('nc-share-add-section', true);
        show('nc-share-general-section', true);
        show('btn-nc-share-ga-apply', true);
        buildGAOptions('', true, false);
        $('nc-share-ga-type').value = '';
        updateGAUi();
        applyDisabled();
        // Best effort: learn whether the account is Workspace to offer the domain option.
        try {
            const probe = await callApp('NCGetShareInfo', sourceKind, list[0].path);
            if (seq === ctx.seq && probe && probe.account_is_workspace && probe.account_domain) {
                const keep = $('nc-share-ga-type').value;
                buildGAOptions(probe.account_domain, true, true);
                $('nc-share-ga-type').value = keep;
            }
        } catch (_) { /* optional */ }
        return;
    }

    await loadInfo();
}
