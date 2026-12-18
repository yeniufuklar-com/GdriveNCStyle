// Regression tests for search query parser and compiler (filterUtils.js).
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { compileSearchQuery, parseSearchTerms, matchWildcard } from './src/modules/filterUtils.js';

const here = path.dirname(fileURLToPath(import.meta.url));
const vectorsPath = path.resolve(here, '../pkg/ncommander/testdata/search_filter_vectors.json');
const vectors = JSON.parse(fs.readFileSync(vectorsPath, 'utf8'));

let total = 0;
let passed = 0;

for (const vec of vectors) {
    total++;
    try {
        if (vec.error) {
            let caught = null;
            try {
                compileSearchQuery(vec.query, vec.aliases || []);
            } catch (err) {
                caught = err;
            }
            assert.ok(caught, `expected error "${vec.error}", got no error`);
            assert.equal(caught.code, vec.error, `expected error code "${vec.error}", got "${caught.code}"`);
        } else {
            const compiled = compileSearchQuery(vec.query, vec.aliases || []);
            for (const m of vec.matches || []) {
                assert.equal(compiled.match(m), true, `expected match for "${m}"`);
            }
            for (const r of vec.rejects || []) {
                assert.equal(compiled.match(r), false, `expected reject for "${r}"`);
            }
        }
        passed++;
    } catch (err) {
        process.exitCode = 1;
        console.error(`FAIL [${vec.name}]: ${err.message}`);
    }
}

total++;
try {
    assert.equal(matchWildcard('ara1bad.com', 'ara%bad.com'), true, 'expected matchWildcard to treat % as *');
    passed++;
} catch (err) {
    process.exitCode = 1;
    console.error(`FAIL [matchWildcard_percent]: ${err.message}`);
}

total++;
try {
    assert.deepEqual(
        parseSearchTerms(' a, "b, c" , !d, !"e""f" ,, '),
        [
            { text: 'a', quoted: false, exclude: false },
            { text: 'b, c', quoted: true, exclude: false },
            { text: 'd', quoted: false, exclude: true },
            { text: 'e"f', quoted: true, exclude: true },
        ],
    );
    passed++;
} catch (err) {
    process.exitCode = 1;
    console.error(`FAIL [parseSearchTerms_complex]: ${err.message}`);
}

console.log(`${passed}/${total} passed`);
