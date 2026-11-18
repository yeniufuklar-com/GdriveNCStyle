#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT_DIR"

export GDRIVE_E2E_OFFLINE=1
unset HTTP_PROXY HTTPS_PROXY ALL_PROXY http_proxy https_proxy all_proxy

REAL_USER_CFG="${HOME}/.config/GDriveTools"
snapshot_dir() {
  local target="$1"
  if [[ -d "$target" ]]; then
    find "$target" -maxdepth 3 -printf '%p:%T@:%s\n' 2>/dev/null | sort || ls -la "$target"
  else
    echo "ABSENT"
  fi
}

PRE_HOME_CFG="$(snapshot_dir "$REAL_USER_CFG")"
PRE_BUILD_BIN="$(snapshot_dir "$ROOT_DIR/build/bin")"
START_TS="$(date +%s)"

echo "=== NCShare E2E Suite (Tiers 1-4, F1-F14) ==="
echo "Branch: $(git branch --show-current 2>/dev/null || echo unknown)"

echo ""
echo "[Stage 1/3] Go Opaque-Box Package E2E (F1-F9, Tiers 1-4)..."
go test -v -race -count=1 -timeout=120s -tags=e2e_ncshare ./test/ncshare_e2e/...

echo ""
echo "[Stage 2/3] Go Wails App Integration E2E (F10-F11, Tiers 1-3)..."
go test -v -race -count=1 -timeout=60s -tags=e2e_ncshare -run '^TestE2E_NCShare_' .

echo ""
echo "[Stage 3/3] Node ESM Frontend, WailsJS, CSP & 9-Language i18n E2E (F11-F14, Tiers 1-4)..."
node ./test/ncshare_e2e/frontend_e2e.mjs

POST_HOME_CFG="$(snapshot_dir "$REAL_USER_CFG")"
POST_BUILD_BIN="$(snapshot_dir "$ROOT_DIR/build/bin")"

if [[ "$PRE_HOME_CFG" != "$POST_HOME_CFG" ]]; then
  echo "ERROR: $REAL_USER_CFG was modified during E2E run!" >&2
  exit 2
fi
if [[ "$PRE_BUILD_BIN" != "$POST_BUILD_BIN" ]]; then
  echo "ERROR: build/bin/ was modified during E2E run!" >&2
  exit 2
fi

END_TS="$(date +%s)"
echo ""
echo "=== ALL 3 E2E STAGES PASSED in $((END_TS - START_TS))s (Hermeticity Verified) ==="
