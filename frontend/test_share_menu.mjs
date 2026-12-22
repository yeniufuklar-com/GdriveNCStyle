// frontend/test_share_menu.mjs
// Static + pure-helper checks for the Google Drive "Paylaş" feature.

import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const rootDir = path.resolve(__dirname, '..');
const read = (p) => fs.readFileSync(path.join(rootDir, p), 'utf8');

const html = read('frontend/index.html');
const dialogSrc = read('frontend/src/modules/shareDialog.js');
const ncSrc = read('frontend/src/modules/tabNCommander.js');
const treeSrc = read('frontend/src/modules/driveTreeContextMenu.js');
const i18nSrc = read('frontend/src/modules/i18n.js');
const lang = JSON.parse(read('lang/lang_tr.json'));

// shareDialog.js imports i18n.js (Wails runtime, not loadable in Node): load it
// with its three imports replaced by tiny stubs so the pure helpers can be tested.
const stubbed = dialogSrc.replace(/^import .*$/gm, '') +
    '\n';
const stubHeader = "const t = (k, f) => f || k; const state = {}; const showAppAlert = async () => true; const showAppConfirm = async () => true;\n";
const mod = await import('data:text/javascript;base64,' + Buffer.from(stubHeader + stubbed).toString('base64'));
const { parseEmails, isValidEmail, parseShareError, describeShareError, effectivePath, effectivePaths,
    isForeignDomain, pickDomainLabel, shouldOfferDomain, needsPublicRoleConfirm } = mod;

console.log('🧪 Running Share menu tests...\n');

// 1. Element ids
console.log('--- Suite 1: markup ids ---');
const ids = [
    'nc-ctx-share-menu', 'nc-ctx-share-submenu', 'nc-ctx-share', 'nc-ctx-copy-link',
    'ctx-drive-share', 'ctx-drive-copy-link',
    'nc-share-modal', 'nc-share-title', 'btn-nc-share-close', 'nc-share-emails', 'nc-share-add-role',
    'nc-share-notify', 'nc-share-message', 'btn-nc-share-add', 'nc-share-people-list',
    'nc-share-ga-type', 'nc-share-ga-role', 'btn-nc-share-ga-apply', 'btn-nc-share-copy-link', 'btn-nc-share-done',
];
for (const id of ids) {
    assert.ok(html.includes(`id="${id}"`), `index.html must contain id="${id}"`);
    if (id !== 'nc-share-modal' && !id.startsWith('nc-share-') && !id.startsWith('btn-nc-share-')) continue;
}
// every id the dialog looks up must exist in the markup
for (const m of dialogSrc.matchAll(/\$\('([\w-]+)'\)|show\('([\w-]+)'/g)) {
    const id = m[1] || m[2];
    assert.ok(html.includes(`id="${id}"`), `shareDialog.js references #${id} which is missing in index.html`);
}
assert.ok(ncSrc.includes("getElementById('nc-ctx-share')") && ncSrc.includes("getElementById('nc-ctx-copy-link')"), 'NCommander handlers must be wired');
assert.ok(treeSrc.includes("getElementById('ctx-drive-share')") && treeSrc.includes("getElementById('ctx-drive-copy-link')"), 'Drive tree handlers must be wired');
// share item sits after delete and before the separator preceding compare
const iDel = html.indexOf('id="nc-ctx-delete"');
const iShare = html.indexOf('id="nc-ctx-share-menu"');
const iCmp = html.indexOf('id="nc-ctx-compare"');
assert.ok(iDel < iShare && iShare < iCmp, 'share menu must sit between delete and compare');
assert.ok(/class="context-menu-item nc-has-submenu" id="nc-ctx-share-menu"/.test(html), 'share menu must use nc-has-submenu');
console.log('✅ Suite 1 passed.');

// 2. No inline handlers in new markup / module
console.log('\n--- Suite 2: CSP-safe markup ---');
const modalStart = html.indexOf('<!-- NCommander Share Modal -->');
const modalEnd = html.indexOf('<!-- NCommander Properties Modal -->');
assert.ok(modalStart > 0 && modalEnd > modalStart, 'share modal block must exist');
const newMarkup = [
    html.slice(modalStart, modalEnd),
    html.slice(iShare - 200, iCmp),
    html.slice(html.indexOf('id="ctx-drive-share"') - 60, html.indexOf('id="ctx-drive-properties"')),
].join('\n');
assert.equal(newMarkup.match(/\son[a-z]+\s*=/i), null, 'new markup must not use inline on* handlers');
assert.ok(!/javascript:/i.test(newMarkup) && !/<script\b/i.test(newMarkup), 'no javascript: URLs or scripts in new markup');
assert.equal(dialogSrc.match(/\son[a-z]+\s*=\s*["'\\]/i), null, 'shareDialog.js must not build inline handlers');
assert.ok(!/\binnerHTML\b/.test(dialogSrc), 'shareDialog.js must not use innerHTML (Drive values are untrusted)');
assert.ok(!/\beval\s*\(|new Function\s*\(/.test(dialogSrc), 'no eval in shareDialog.js');
console.log('✅ Suite 2 passed.');

// 3. i18n keys
console.log('\n--- Suite 3: i18n keys ---');
const keyRe = /\b(nc_share_[a-z0-9_]+|nc_ctx_share[a-z0-9_]*|nc_ctx_copy_link|ctx_drive_share|ctx_drive_copy_link)\b/g;
const used = new Set();
const fallbackKeys = new Set([...i18nSrc.matchAll(/^\s*([A-Za-z0-9_]+)\s*:\s*["'`]/gm)].map((m) => m[1]));
for (const src of [html, dialogSrc]) for (const m of src.matchAll(keyRe)) used.add(m[1]);
used.delete('nc_share_err_');
for (const k of ['nc_share_ga_foreign_hint', 'nc_share_role_confirm', 'nc_share_discoverable_warning']) used.add(k); // dynamic prefix; concrete codes are added below
for (const code of ['not_allowed', 'invalid_sharing_request', 'policy_blocked', 'rate_limited', 'not_found', 'invalid_email', 'invalid_role', 'unsupported_source', 'unknown']) {
    used.add(`nc_share_err_${code}`);
}
assert.ok(used.size > 40, `expected many share keys, found ${used.size}`);
for (const k of used) {
    assert.ok(typeof lang[k] === 'string' && lang[k].length > 0, `lang_tr.json must define ${k}`);
    assert.ok(fallbackKeys.has(k), `i18n.js fallback must define ${k}`);
}
// All nine languages carry every share key with identical placeholder sets.
const placeholders = (v) => (String(v).match(/\{\w+\}/g) || []).sort().join(',');
for (const code of ['tr', 'en', 'de', 'es', 'fr', 'ru', 'ar', 'el', 'fa']) {
    const dict = JSON.parse(read(`lang/lang_${code}.json`));
    for (const k of used) {
        assert.ok(typeof dict[k] === 'string' && dict[k].length > 0, `lang_${code}.json must define ${k}`);
        assert.equal(placeholders(dict[k]), placeholders(lang[k]), `lang_${code}.json ${k} must keep placeholders ${placeholders(lang[k])}`);
    }
}
console.log(`✅ Suite 3 passed (${used.size} keys).`);

// 4. Backend function names
console.log('\n--- Suite 4: backend calls ---');
for (const fn of ['NCGetShareLinks', 'NCGetShareInfo', 'NCShareAddPeople', 'NCShareUpdateRole', 'NCShareRemove', 'NCShareSetGeneralAccess', 'NCCopyToClipboard']) {
    assert.ok(dialogSrc.includes(`'${fn}'`), `shareDialog.js must call ${fn}`);
}
console.log('✅ Suite 4 passed.');

// 5. Pure helpers
console.log('\n--- Suite 5: helpers ---');
assert.ok(isValidEmail('a.b+c@example.com'));
assert.ok(!isValidEmail('a@b') && !isValidEmail('a b@c.com') && !isValidEmail('@x.com') && !isValidEmail('a@@x.com') && !isValidEmail(''));
let r = parseEmails('A@x.com, b@y.org; c@z.net  a@x.com\nbad@, d@@e.com');
assert.deepEqual(r.valid, ['a@x.com', 'b@y.org', 'c@z.net']);
assert.deepEqual(r.invalid, ['bad@', 'd@@e.com']);
assert.deepEqual(parseEmails('  ').valid, []);
assert.deepEqual(parseEmails(null), { valid: [], invalid: [] });
assert.deepEqual(parseShareError(new Error('rpc: share_error:policy_blocked: Kuruluş engelledi')), { code: 'policy_blocked', message: 'Kuruluş engelledi' });
assert.deepEqual(parseShareError('share_error:not_allowed: Yetki yok'), { code: 'not_allowed', message: 'Yetki yok' });
assert.deepEqual(parseShareError('boom'), { code: 'unknown', message: 'boom' });
assert.deepEqual(parseShareError(undefined), { code: 'unknown', message: '' });
assert.equal(describeShareError('not_allowed', 'Yetki yok'), 'Yetki yok');
console.log('✅ Suite 5 passed.');

// 6. F1: follow-up calls target the resolved file
console.log('\n--- Suite 6: resolved path & decision helpers ---');
const items = [{ path: '/My Drive/shortcut', name: 's', is_dir: false }];
assert.equal(effectivePath({ multi: false, items, info: null }), '/My Drive/shortcut');
assert.equal(effectivePath({ multi: false, items, info: { drive_id: 'T1' } }), 'id:T1');
assert.equal(effectivePath({ multi: false, items, info: { drive_id: '' } }), '/My Drive/shortcut');
assert.deepEqual(effectivePaths({ multi: true, items: [{ path: 'a' }, { path: 'b' }], info: { drive_id: 'X' } }), ['a', 'b']);
assert.deepEqual(effectivePaths({ multi: false, items, info: { drive_id: 'T1' } }), ['id:T1']);
for (const fn of ['NCShareAddPeople', 'NCShareUpdateRole', 'NCShareRemove', 'NCShareSetGeneralAccess']) {
    const call = dialogSrc.match(new RegExp(`callApp\\('${fn}'[^\\n]*`));
    assert.ok(call, `${fn} call must exist`);
    assert.ok(/effectivePaths?\(ctx\)/.test(call[0]), `${fn} must use effectivePath(s)(ctx): ${call[0]}`);
    assert.ok(!/items\[0\]\.path|ctx\.items\.map/.test(call[0]), `${fn} must not pass the original item path`);
}
assert.ok(/NCGetShareInfo', ctx\.sourceKind, effectivePath\(ctx\)/.test(dialogSrc), 're-fetch must use effectivePath');
assert.ok(/copyShareLinks\(ctx\.sourceKind, effectiveItems\(\)\)/.test(dialogSrc), 'dialog copy-link must use resolved items');

// F2
const wsInfo = { account_is_workspace: true, account_domain: 'corp.com' };
assert.equal(pickDomainLabel({ type: 'domain', domain: 'other.org' }, wsInfo), 'other.org');
assert.equal(pickDomainLabel({ type: 'restricted' }, wsInfo), 'corp.com');
assert.equal(pickDomainLabel({ type: 'restricted' }, { account_is_workspace: false, account_domain: 'gmail.com' }), '');
assert.equal(shouldOfferDomain({ type: 'restricted' }, wsInfo), true);
assert.equal(shouldOfferDomain({ type: 'restricted' }, { account_is_workspace: false }), false);
assert.equal(shouldOfferDomain({ type: 'domain', domain: 'x.org' }, { account_is_workspace: false }), true);
assert.equal(isForeignDomain({ type: 'domain', domain: 'corp.com' }, wsInfo), false);
assert.equal(isForeignDomain({ type: 'domain', domain: 'CORP.com' }, wsInfo), false);
assert.equal(isForeignDomain({ type: 'domain', domain: 'other.org' }, wsInfo), true);
assert.equal(isForeignDomain({ type: 'domain', domain: 'corp.com' }, { account_is_workspace: false, account_domain: 'gmail.com' }), true);
assert.equal(isForeignDomain({ type: 'anyone' }, wsInfo), false);
// F3
assert.equal(needsPublicRoleConfirm('anyone', 'writer'), true);
assert.equal(needsPublicRoleConfirm('anyone', 'commenter'), true);
assert.equal(needsPublicRoleConfirm('anyone', 'reader'), false);
assert.equal(needsPublicRoleConfirm('domain', 'writer'), false);
// F5: NC keyboard handler yields to the share dialog; its Esc stops propagation
const kdStart = ncSrc.indexOf('function handleGlobalKeydown(e) {');
assert.ok(kdStart >= 0, 'handleGlobalKeydown must exist');
// Everything before the first read of the event: only owner checks may run there.
const kdBody = ncSrc.slice(kdStart);
const kdGuards = kdBody.slice(0, kdBody.search(/\be\.(key|code|ctrlKey|altKey|shiftKey|metaKey)\b/));
assert.ok(
    /getElementById\('nc-share-modal'\);\s*if \(shareModalEl && shareModalEl\.style\.display && shareModalEl\.style\.display !== 'none'\) return;/.test(kdGuards),
    'handleGlobalKeydown must return early while the share modal is open'
);
assert.ok(/e\.key !== 'Escape'[\s\S]{0,400}e\.stopPropagation\(\)/.test(dialogSrc), 'share Esc handler must stop propagation');
console.log('✅ Suite 6 passed.');

console.log('\n🎉 SHARE MENU TESTS PASSED');
