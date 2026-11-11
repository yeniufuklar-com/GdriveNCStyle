#!/usr/bin/env bash
# check_doc_refs.sh — WP9 (docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md):
# verifies that the code symbols and file paths named in backticks in the plan
# and in the correction notes ("Düzeltme notu") of the two summary documents
# exist in the repository.
#
#   - path-like tokens (contain "/" or end in a source extension; ":line"
#     suffixes are dropped) must exist as a file/directory, or as a tracked
#     file of that name somewhere in the repo (bare names such as `auth.go`);
#   - identifier tokens (`executeTask`, `TestXxx`, `gdrive.SetFoo`, `Foo()`,
#     `Prefix_*`) must occur as a word in the code (tracked and untracked,
#     non-ignored files; Markdown excluded so the docs never match themselves);
#   - anything else (prose, values, HTTP statuses, event names) is skipped.
#
# Only git-visible files are searched (build/, node_modules/ and other ignored
# paths are never read). Prints the missing references and exits 1 if any.
# Usage: scripts/check_doc_refs.sh   (from anywhere inside the repo)

set -u
# Byte-wise, locale-independent matching ([A-Za-z] ranges, sort order).
export LC_ALL=C

ROOT=$(git -C "$(dirname "$0")" rev-parse --show-toplevel) || exit 2
cd "$ROOT" || exit 2

PLAN=docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md
SUMMARIES="docs/TRANSFER_HARDENING_AND_SAFETY_EXECUTIVE_SUMMARY.md docs/LAZY_FOLDER_CREATION_AND_STREAMING_PIPELINE_SUMMARY.md"

# Names the documents mention on purpose although they are not in the code.
# Keep each entry justified.
ALLOW='
executeTransferTask
config.json
Lmax
runtime.NumGoroutine
cannotCopyFile
'
# executeTransferTask : LAZY summary correction note (F6) and plan §2.2 quote
#                       the old, wrong name; the real one is executeTask.
# config.json         : the runtime settings file in the data directory.
# Lmax                : notation for the AIMD upper bound (plan WP3), not code.
# runtime.NumGoroutine: Go standard library (plan WP8 test idea; WP8 skipped).
# cannotCopyFile      : Google API error reason observed on real Drive (plan
#                       S6.1b); the app does not name it.

TMP=$(mktemp -d) || exit 2
trap 'rm -rf "$TMP"' EXIT

# Backticked tokens: the whole plan + the correction note block of each
# summary (from the "Düzeltme notu" heading to the next "---" line).
{
	cat "$PLAN"
	for f in $SUMMARIES; do
		awk '/Düzeltme notu/ {on=1} on && /^---/ {exit} on' "$f"
	done
} | grep -o '`[^`]*`' | tr -d '`' | sort -u >"$TMP/tokens"

# Every word of the code base, once.
git ls-files --cached --others --exclude-standard >"$TMP/files"
# Markdown, the lock file and this script (its comments quote examples) are
# not searched for symbols.
grep -v -e '\.md$' -e '^frontend/package-lock.json$' -e '^scripts/check_doc_refs.sh$' "$TMP/files" |
	tr '\n' '\0' | xargs -0 grep -I -h -o -E '[A-Za-z_][A-Za-z0-9_]*' 2>/dev/null |
	sort -u >"$TMP/words"

allowed() { printf '%s\n' "$ALLOW" | grep -Fxq -- "$1"; }

missing=0
checked=0
report() {
	printf '  EKSİK: %-45s (%s)\n' "$1" "$2"
	missing=$((missing + 1))
}

while IFS= read -r tok; do
	[ -n "$tok" ] || continue
	if allowed "$tok"; then continue; fi
	case "$tok" in
	*' '* | :* | /*) continue ;; # prose, "409 fileIdInUse", ":1030", "/batchModify"
	esac

	# --- commit hashes -------------------------------------------------------
	if printf '%s' "$tok" | grep -Eq '^[0-9a-f]{7,40}$'; then
		checked=$((checked + 1))
		git cat-file -e "$tok^{commit}" 2>/dev/null || report "$tok" "commit yok"
		continue
	fi
	# Runtime account ids (acc_<unix ms>) are data, not code.
	if printf '%s' "$tok" | grep -Eq '^acc_[0-9]+$'; then continue; fi

	# --- path-like ---------------------------------------------------------
	# A token with "/" is a repo path only when its first component exists
	# at the repo root (so `cross/a/b`, `ChangeDir/List`, branch names and
	# Drive-side folders such as `tokens/` or `GDriveTools-TEST/` are skipped).
	path=${tok%%:*}
	first=${path%%/*}
	if { [ "$path" != "$first" ] && [ -e "$first" ]; } || printf '%s' "$path" | grep -Eq '\.(go|sh|py|js|ts|json|html|css|md|yml|yaml)$'; then
		case "$path" in
		*'*'* | *'<'* | *'{'* | http*) continue ;; # globs, placeholders, URLs
		esac
		checked=$((checked + 1))
		if [ -e "$path" ]; then continue; fi
		base=${path%/}
		base=${base##*/}
		if grep -Eq "(^|/)$(printf '%s' "$base" | sed 's/[.[\*^$]/\\&/g')(/|$)" "$TMP/files"; then
			continue
		fi
		report "$tok" "dosya/klasör yok"
		continue
	fi

	# --- identifier-like -----------------------------------------------------
	id=${tok%'()'}
	if ! printf '%s' "$id" | grep -Eq '^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*\*?$'; then
		continue
	fi
	last=${id##*.}
	checked=$((checked + 1))
	case "$last" in
	*_test) # test file stem: `backoff_test` -> backoff_test.go
		if grep -Eq "(^|/)$last\.go$" "$TMP/files"; then continue; fi
		;;
	_*) # suffix of a test name listed after its full form: `_NoBlock`
		if grep -q -- "$last\$" "$TMP/words"; then continue; fi
		;;
	*'*')
		prefix=${last%'*'}
		if grep -q -- "^$prefix" "$TMP/words"; then continue; fi
		;;
	*)
		if grep -Fxq -- "$last" "$TMP/words"; then continue; fi
		;;
	esac
	report "$tok" "kodda yok"
done <"$TMP/tokens"

echo "check_doc_refs: $checked başvuru denetlendi, $missing eksik."
[ "$missing" -eq 0 ]
