// frontend/src/modules/filterUtils.js
// i18n.js pulls in the Wails runtime, so the translator is injected (see main.js) to keep this module importable in Node tests.
let t = (key, fallback) => fallback;
export function setFilterTranslator(fn) {
    if (typeof fn === 'function') t = fn;
}
// Quick search and filtering utilities for tree views and list views

/**
 * Normalizes string for Turkish case-insensitive search
 * Handles Turkish characters: İ, ı, I, i, Ş, ş, Ğ, ğ, Ü, ü, Ö, ö, Ç, ç
 */
export function normalizeTr(text) {
    if (!text) return '';
    return text.toString().trim().toLocaleLowerCase('tr');
}

const SEARCH_ALIAS_MAX_DEPTH = 8;

function makeSearchError(code, message) {
    const err = new Error(message);
    err.code = code;
    return err;
}

function foldSearchText(s) {
    if (s === null || s === undefined) return '';
    return String(s).normalize('NFC').toLocaleLowerCase('tr').replace(/ı/g, 'i');
}

/**
 * Parses a comma-separated search query into structured terms.
 * Mirrors pkg/ncommander/search_filter.go ParseSearchTerms.
 *
 * @param {string} query
 * @returns {Array<{text: string, quoted: boolean, exclude: boolean}>}
 */
export function parseSearchTerms(query) {
    const raws = [];
    let cur = '';
    let inQuote = false;
    const rs = Array.from(String(query ?? ''));

    for (let i = 0; i < rs.length; i++) {
        const r = rs[i];
        if (r === '"') {
            if (inQuote && i + 1 < rs.length && rs[i + 1] === '"') {
                cur += '""';
                i++;
                continue;
            }
            inQuote = !inQuote;
            cur += r;
        } else if (r === ',' && !inQuote) {
            raws.push(cur);
            cur = '';
        } else {
            cur += r;
        }
    }

    if (inQuote) {
        throw makeSearchError('unclosed_quote', 'kapanmamış tırnak');
    }
    raws.push(cur);

    const terms = [];
    for (const raw of raws) {
        let s = raw.trim();
        let exclude = false;
        let quoted = false;
        if (s.startsWith('!')) {
            exclude = true;
            s = s.slice(1).trim();
        }
        if (s.length >= 2 && s.startsWith('"') && s.endsWith('"')) {
            quoted = true;
            s = s.slice(1, -1).replace(/""/g, '"');
        }
        if (s === '') {
            continue;
        }
        terms.push({ text: s, quoted, exclude });
    }
    return terms;
}

function compileSearchPattern(text, quoted) {
    const p = foldSearchText(text);
    if (quoted || (!p.includes('*') && !p.includes('?') && !p.includes('%'))) {
        return (folded) => folded.includes(p);
    }

    let reStr = '^';
    for (const ch of p) {
        if (ch === '*' || ch === '%') {
            reStr += '.*';
        } else if (ch === '?') {
            reStr += '.';
        } else {
            reStr += ch.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
        }
    }
    reStr += '$';

    const re = new RegExp(reStr, 's');
    const alsoBase = !p.includes('.');

    return (folded) => {
        if (re.test(folded)) return true;
        if (alsoBase) {
            const dot = folded.lastIndexOf('.');
            if (dot > 0) {
                return re.test(folded.slice(0, dot));
            }
        }
        return false;
    };
}

/**
 * Compiles a search query with optional alias expansion.
 * Mirrors pkg/ncommander/search_filter.go CompileSearchQuery.
 *
 * @param {string} query
 * @param {Array<{name: string, patterns: string[]}>} [aliases]
 * @returns {{match: (name: string) => boolean}}
 */
export function compileSearchQuery(query, aliases = []) {
    const byName = new Map();
    if (Array.isArray(aliases)) {
        for (const a of aliases) {
            if (!a) continue;
            byName.set(foldSearchText(String(a.name ?? '').trim()), a);
        }
    }

    const include = [];
    const exclude = [];

    function expand(terms, negate, stack) {
        for (const t of terms) {
            const ex = t.exclude !== negate;
            if (!t.quoted) {
                const key = foldSearchText(t.text);
                const a = byName.get(key);
                if (a) {
                    if (stack.includes(key)) {
                        throw makeSearchError('alias_cycle', 'rumuzlar birbirini döngüsel olarak çağırıyor');
                    }
                    if (stack.length >= SEARCH_ALIAS_MAX_DEPTH) {
                        throw makeSearchError('alias_depth', 'rumuzlar çok derin iç içe');
                    }
                    const sub = [];
                    const patterns = Array.isArray(a.patterns) ? a.patterns : [];
                    for (const p of patterns) {
                        sub.push(...parseSearchTerms(p));
                    }
                    expand(sub, ex, [...stack, key]);
                    continue;
                }
            }
            const m = compileSearchPattern(t.text, t.quoted);
            if (ex) {
                exclude.push(m);
            } else {
                include.push(m);
            }
        }
    }

    const terms = parseSearchTerms(query);
    if (terms.length === 0) {
        throw makeSearchError('empty', 'arama sorgusu boş');
    }

    expand(terms, false, []);

    if (include.length === 0 && exclude.length === 0) {
        throw makeSearchError('empty', 'arama sorgusu boş');
    }

    return {
        match(name) {
            const f = foldSearchText(name);
            for (const m of exclude) {
                if (m(f)) return false;
            }
            if (include.length === 0) return true;
            for (const m of include) {
                if (m(f)) return true;
            }
            return false;
        },
    };
}

/**
 * Checks if a filename matches a wildcard pattern (*, %, ?) or contains the substring.
 * Preserves Turkish case-insensitivity.
 * If term has no dot, tests against both full name and basename (without extension).
 * 
 * @param {string} name - File or folder name
 * @param {string} term - Search term or wildcard pattern
 * @returns {boolean}
 */
export function matchWildcard(name, term) {
    if (!name || !term) return false;

    const normName = normalizeTr(name);
    const normTerm = normalizeTr(term);

    const hasWildcard = normTerm.includes('*') || normTerm.includes('?') || normTerm.includes('%');

    if (!hasWildcard) {
        // Plain substring search: "contains" anywhere
        return normName.includes(normTerm);
    }

    // Wildcard pattern matching
    try {
        let reStr = normTerm.replace(/[.+^${}()|[\]\\]/g, '\\$&');
        reStr = reStr.replace(/[*%]/g, '.*').replace(/\?/g, '.');
        const regex = new RegExp('^' + reStr + '$');

        // Test full name
        if (regex.test(normName)) {
            return true;
        }

        // If pattern has no dot, also test against basename (without file extension)
        if (!normTerm.includes('.')) {
            const lastDot = normName.lastIndexOf('.');
            if (lastDot > 0) {
                const baseName = normName.slice(0, lastDot);
                if (regex.test(baseName)) {
                    return true;
                }
            }
        }
    } catch (_) {
        // Fallback to simple substring
        return normName.includes(normTerm.replace(/[*?%]/g, ''));
    }

    return false;
}

/**
 * Filters a hierarchical tree container (.tree-node elements)
 * - If a child node matches the query, its ancestor nodes are kept visible and expanded.
 * - Non-matching branches are hidden.
 * - If query is empty, all nodes are made visible.
 * 
 * @param {HTMLElement} container - Tree container element containing .tree-node elements
 * @param {string} query - Search text
 * @param {HTMLElement} [badgeElement] - Optional badge element to display match count
 * @returns {number} Number of matching items
 */
export function filterTreeNodes(container, query, badgeElement = null) {
    if (!container) return 0;

    const trimmedQuery = normalizeTr(query);
    const allNodes = container.querySelectorAll('.tree-node');

    if (!trimmedQuery) {
        // Reset all nodes
        allNodes.forEach(node => {
            node.style.display = '';
            delete node.dataset.treeMatched;
            delete node.dataset.hasMatchingChild;
        });

        if (badgeElement) {
            badgeElement.style.display = 'none';
            badgeElement.textContent = '';
        }
        return 0;
    }

    let matchCount = 0;

    // Phase 1: Determine direct matches
    allNodes.forEach(node => {
        delete node.dataset.hasMatchingChild;
        const name = node.dataset.name || '';
        const labelElem = node.querySelector('.tree-label');
        const labelText = labelElem ? labelElem.textContent : '';

        const normalizedName = normalizeTr(name);
        const normalizedLabel = normalizeTr(labelText);

        const isMatch = normalizedName.includes(trimmedQuery) || normalizedLabel.includes(trimmedQuery);
        if (isMatch) {
            node.dataset.treeMatched = 'true';
            matchCount++;
        } else {
            node.dataset.treeMatched = 'false';
        }
    });

    // Phase 2: Traverse upwards from matched nodes to mark ancestors and expand them
    allNodes.forEach(node => {
        if (node.dataset.treeMatched === 'true') {
            let parent = node.parentElement;
            while (parent && parent !== container) {
                if (parent.classList.contains('tree-children')) {
                    parent.style.display = 'block'; // Expand parent container
                    const parentNode = parent.closest('.tree-node');
                    if (parentNode) {
                        parentNode.dataset.hasMatchingChild = 'true';
                        const toggler = parentNode.querySelector(':scope > .tree-node-content .tree-toggler');
                        if (toggler && toggler.textContent === '▶') {
                            toggler.textContent = '▼';
                        }
                    }
                }
                parent = parent.parentElement;
            }
        }
    });

    // Phase 3: Apply visibility
    allNodes.forEach(node => {
        if (node.dataset.treeMatched === 'true' || node.dataset.hasMatchingChild === 'true') {
            node.style.display = '';
        } else {
            node.style.display = 'none';
        }
    });

    // Update match badge
    if (badgeElement) {
        badgeElement.style.display = 'inline-flex';
        if (matchCount > 0) {
            badgeElement.textContent = `${matchCount} bulundu`;
            badgeElement.className = 'search-match-badge badge-found';
        } else {
            badgeElement.textContent = t('filter_no_results', 'Sonuç bulunamadı');
            badgeElement.className = 'search-match-badge badge-empty';
        }
    }

    return matchCount;
}

/**
 * Filters a list of items (e.g. #upload-paths-list)
 * 
 * @param {HTMLElement} listContainer - Container holding <li> items
 * @param {string} query - Search text
 * @param {HTMLElement} [badgeElement] - Optional badge element
 * @param {string} [itemSelector='li:not(.empty-list-msg)'] - Item CSS selector
 * @returns {number} Number of matching items
 */
export function filterListItems(listContainer, query, badgeElement = null, itemSelector = 'li:not(.empty-list-msg)') {
    if (!listContainer) return 0;

    const trimmedQuery = normalizeTr(query);
    const items = listContainer.querySelectorAll(itemSelector);

    if (!trimmedQuery) {
        items.forEach(item => {
            item.style.display = '';
        });
        if (badgeElement) {
            badgeElement.style.display = 'none';
            badgeElement.textContent = '';
        }
        return items.length;
    }

    let matchCount = 0;
    items.forEach(item => {
        const text = normalizeTr(item.textContent || '');
        if (text.includes(trimmedQuery)) {
            item.style.display = '';
            matchCount++;
        } else {
            item.style.display = 'none';
        }
    });

    if (badgeElement) {
        badgeElement.style.display = 'inline-flex';
        if (matchCount > 0) {
            badgeElement.textContent = `${matchCount} / ${items.length}`;
            badgeElement.className = 'search-match-badge badge-found';
        } else {
            badgeElement.textContent = t('filter_no_results_short', 'Sonuç yok');
            badgeElement.className = 'search-match-badge badge-empty';
        }
    }

    return matchCount;
}

/**
 * Creates a debounced input listener
 */
export function debounce(func, wait = 150) {
    let timeout;
    return function executedFunction(...args) {
        const later = () => {
            clearTimeout(timeout);
            func(...args);
        };
        clearTimeout(timeout);
        timeout = setTimeout(later, wait);
    };
}
