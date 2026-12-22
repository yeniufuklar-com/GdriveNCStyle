#!/usr/bin/env bash
set -e

# Google Drive Senkronize Aracı (GDriveMirror) - Sürüm Güncelleme Betiği (Linux / POSIX)
# Kullanım: ./scripts/bump_version.sh [auto|patch|minor|major|X.Y.Z]

TARGET="${1:-auto}"
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

APP_GO="$ROOT_DIR/app.go"
if [ ! -f "$APP_GO" ]; then
    echo "Hata: app.go bulunamadı: $APP_GO" >&2
    exit 1
fi

# 1. Mevcut sürümü app.go'dan oku
CURRENT_VERSION=$(grep -oP 'const AppVersion = "\K[0-9]+\.[0-9]+\.[0-9]+' "$APP_GO" || true)
if [ -z "$CURRENT_VERSION" ]; then
    echo "Hata: app.go içinde const AppVersion tespit edilemedi." >&2
    exit 1
fi

IFS='.' read -r MAJOR MINOR PATCH <<< "$CURRENT_VERSION"
echo -e "\e[36mMevcut Sürüm: v$CURRENT_VERSION\e[0m"

# 2. Hedef Sürümü Belirle
NEW_VERSION=""
BUMP_TYPE=""
COMMITS_ADDED=()
COMMITS_FIXED=()
COMMITS_OTHER=()
COMMITS_BREAKING=()

if [[ "$TARGET" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    NEW_VERSION="$TARGET"
    BUMP_TYPE="manual ($NEW_VERSION)"
elif [ "$TARGET" = "major" ]; then
    NEW_VERSION="$((MAJOR + 1)).0.0"
    BUMP_TYPE="manual-major"
elif [ "$TARGET" = "minor" ]; then
    NEW_VERSION="$MAJOR.$((MINOR + 1)).0"
    BUMP_TYPE="manual-minor"
elif [ "$TARGET" = "patch" ]; then
    NEXT_PATCH=$((10#$PATCH + 1))
    FORMATTED_PATCH=$(printf "%02d" "$NEXT_PATCH")
    NEW_VERSION="$MAJOR.$MINOR.$FORMATTED_PATCH"
    BUMP_TYPE="manual-patch"
elif [ "$TARGET" = "auto" ] || [ -z "$TARGET" ]; then
    echo -e "\e[33mSon commit geçmişi analiz ediliyor (Conventional Commits)...\e[0m"
    LAST_REF=$(git describe --tags --abbrev=0 2>/dev/null || true)
    if [ -z "$LAST_REF" ]; then
        LAST_REF=$(git log --grep="chore(release): bump version" -n 1 --format="%H" 2>/dev/null || true)
    fi

    HAS_MAJOR=false
    HAS_MINOR=false
    HAS_PATCH=false

    if [ -n "$LAST_REF" ]; then
        LOG_RANGE="$LAST_REF..HEAD"
    else
        LOG_RANGE="-n 5"
    fi

    while IFS= read -r msg; do
        [ -z "$msg" ] && continue
        if [[ "$msg" =~ BREAKING[[:space:]-]CHANGE ]] || [[ "$msg" =~ ^[a-z]+(\([^\)]+\))?!: ]]; then
            HAS_MAJOR=true
            COMMITS_BREAKING+=("$msg")
        elif [[ "$msg" =~ ^feat(\([^\)]+\))?: ]]; then
            HAS_MINOR=true
            COMMITS_ADDED+=("$msg")
        elif [[ "$msg" =~ ^fix(\([^\)]+\))?: ]]; then
            HAS_PATCH=true
            COMMITS_FIXED+=("$msg")
        else
            COMMITS_OTHER+=("$msg")
        fi
    done < <(git log $LOG_RANGE --pretty=format:"%s" 2>/dev/null || true)

    if [ "$HAS_MAJOR" = true ]; then
        NEW_VERSION="$((MAJOR + 1)).0.0"
        BUMP_TYPE="auto-major (BREAKING CHANGE)"
    elif [ "$HAS_MINOR" = true ]; then
        NEW_VERSION="$MAJOR.$((MINOR + 1)).0"
        BUMP_TYPE="auto-minor (feat)"
    else
        NEXT_PATCH=$((10#$PATCH + 1))
        FORMATTED_PATCH=$(printf "%02d" "$NEXT_PATCH")
        NEW_VERSION="$MAJOR.$MINOR.$FORMATTED_PATCH"
        BUMP_TYPE="auto-patch (fix/chore varsayılan)"
    fi
else
    echo "Geçersiz parametre: '$TARGET'. Kabul edilenler: auto, patch, minor, major veya X.Y.Z" >&2
    exit 1
fi

echo -e "\e[32mHesaplanan Yeni Sürüm: v$NEW_VERSION [$BUMP_TYPE]\e[0m"

TR_TITLE="GDrive Araçları v$NEW_VERSION"

# 3. Dosyaları Güncelle
# A) app.go & cmd/gdrivetools-service/main.go
sed -i -E "s/const AppVersion = \"[^\"]+\"/const AppVersion = \"$NEW_VERSION\"/" "$APP_GO"
echo -e "  \e[32m[OK] app.go -> const AppVersion = \"$NEW_VERSION\"\e[0m"
SVC_MAIN_GO="$ROOT_DIR/cmd/gdrivetools-service/main.go"
if [ -f "$SVC_MAIN_GO" ]; then
    sed -i -E "s/const ServiceVersion = \"[^\"]+\"/const ServiceVersion = \"$NEW_VERSION\"/" "$SVC_MAIN_GO"
    echo -e "  \e[32m[OK] cmd/gdrivetools-service/main.go -> const ServiceVersion = \"$NEW_VERSION\"\e[0m"
fi

RELAY_MAIN_GO="$ROOT_DIR/cmd/gdrivetools-relay/main.go"
if [ -f "$RELAY_MAIN_GO" ]; then
    sed -i -E "s/const RelayServerVersion = \"[^\"]+\"/const RelayServerVersion = \"$NEW_VERSION\"/" "$RELAY_MAIN_GO"
    echo -e "  \e[32m[OK] cmd/gdrivetools-relay/main.go -> const RelayServerVersion = \"$NEW_VERSION\"\e[0m"
fi

# B) wails.json
WAILS_JSON="$ROOT_DIR/wails.json"
if [ -f "$WAILS_JSON" ]; then
    sed -i -E "s/\"productVersion\":\s*\"[^\"]+\"/\"productVersion\": \"$NEW_VERSION\"/" "$WAILS_JSON"
    sed -i -E "s/\"productName\":\s*\"[^\"]+\"/\"productName\": \"$TR_TITLE\"/" "$WAILS_JSON"
    sed -i -E "s/\"comments\":\s*\"[^\"]+\"/\"comments\": \"$TR_TITLE\"/" "$WAILS_JSON"
    echo -e "  \e[32m[OK] wails.json -> productVersion = \"$NEW_VERSION\"\e[0m"
fi

# B2) build/windows/installer/wails_tools.nsh
WAILS_NSH="$ROOT_DIR/build/windows/installer/wails_tools.nsh"
if [ -f "$WAILS_NSH" ]; then
    sed -i -E "s/!define INFO_PRODUCTVERSION \"[^\"]+\"/!define INFO_PRODUCTVERSION \"$NEW_VERSION\"/" "$WAILS_NSH"
    sed -i -E "s/!define INFO_PRODUCTNAME \"[^\"]+\"/!define INFO_PRODUCTNAME \"$TR_TITLE\"/" "$WAILS_NSH"
    echo -e "  \e[32m[OK] wails_tools.nsh -> INFO_PRODUCTVERSION = \"$NEW_VERSION\"\e[0m"
fi

# C) frontend/package.json
PKG_JSON="$ROOT_DIR/frontend/package.json"
if [ -f "$PKG_JSON" ]; then
    sed -i -E "s/\"version\":\s*\"[^\"]+\"/\"version\": \"$NEW_VERSION\"/" "$PKG_JSON"
    echo -e "  \e[32m[OK] frontend/package.json -> version = \"$NEW_VERSION\"\e[0m"
fi

# C2) frontend/package-lock.json: yalnızca iki kök sürüm alanı (bağımlılıklara dokunulmaz)
PKG_LOCK="$ROOT_DIR/frontend/package-lock.json"
if [ -f "$PKG_LOCK" ]; then
    sed -i -E \
        -e "1,/\"packages\":/ s/^(  \"version\": *\")[^\"]+\"/\1$NEW_VERSION\"/" \
        -e "/^    \"\": *\{/,/^    \}/ s/^(      \"version\": *\")[^\"]+\"/\1$NEW_VERSION\"/" \
        "$PKG_LOCK"
    echo -e "  \e[32m[OK] frontend/package-lock.json -> version = \"$NEW_VERSION\"\e[0m"
fi

# D) frontend/src/modules/state.js
STATE_JS="$ROOT_DIR/frontend/src/modules/state.js"
if [ -f "$STATE_JS" ]; then
    sed -i -E "s/export const APP_VERSION = '[^']+';/export const APP_VERSION = '$NEW_VERSION';/" "$STATE_JS"
    echo -e "  \e[32m[OK] frontend/src/modules/state.js -> APP_VERSION = '$NEW_VERSION'\e[0m"
fi

# E) frontend/index.html
INDEX_HTML="$ROOT_DIR/frontend/index.html"
if [ -f "$INDEX_HTML" ]; then
    sed -i -E "s/<title>[^<]+<\/title>/<title>$TR_TITLE<\/title>/" "$INDEX_HTML"
    sed -i -E "s/<h1\s+data-i18n=\"app_title\">[^<]+<\/h1>/<h1 data-i18n=\"app_title\">$TR_TITLE<\/h1>/" "$INDEX_HTML"
    echo -e "  \e[32m[OK] frontend/index.html -> v$NEW_VERSION\e[0m"
fi

# F) main.go
MAIN_GO="$ROOT_DIR/main.go"
if [ -f "$MAIN_GO" ]; then
    sed -i -E "s/Title:\s*\"[^\"]+\"/Title:  \"$TR_TITLE\"/" "$MAIN_GO"
    echo -e "  \e[32m[OK] main.go -> Title = \"$TR_TITLE\"\e[0m"
fi

# G) CHANGELOG.md
CHANGELOG="$ROOT_DIR/CHANGELOG.md"
if [ -f "$CHANGELOG" ]; then
    if ! grep -q "## \[$NEW_VERSION\]" "$CHANGELOG"; then
        TODAY=$(date +%Y-%m-%d)
        SECTION="## [$NEW_VERSION] - $TODAY\n"
        if [ ${#COMMITS_BREAKING[@]} -gt 0 ]; then
            SECTION+="\n### Breaking Changes\n"
            for c in "${COMMITS_BREAKING[@]}"; do SECTION+="- $c\n"; done
        fi
        if [ ${#COMMITS_ADDED[@]} -gt 0 ]; then
            SECTION+="\n### Added\n"
            for c in "${COMMITS_ADDED[@]}"; do SECTION+="- $c\n"; done
        fi
        if [ ${#COMMITS_FIXED[@]} -gt 0 ]; then
            SECTION+="\n### Fixed\n"
            for c in "${COMMITS_FIXED[@]}"; do SECTION+="- $c\n"; done
        fi
        if [ ${#COMMITS_BREAKING[@]} -eq 0 ] && [ ${#COMMITS_ADDED[@]} -eq 0 ] && [ ${#COMMITS_FIXED[@]} -eq 0 ]; then
            SECTION+="\n### Changed\n- Release v$NEW_VERSION.\n"
        fi
        sed -i "/## \[Unreleased\]/a \\n$SECTION" "$CHANGELOG"
        echo -e "  \e[32m[OK] CHANGELOG.md -> ## [$NEW_VERSION] eklendi.\e[0m"
    fi
fi

# H) PROJECT_STATE.md
STATE_MD="$ROOT_DIR/PROJECT_STATE.md"
if [ -f "$STATE_MD" ]; then
    sed -i -E "s/- \*\*Güncel Sürüm:\*\* \*\*[^\*]+\*\*/- \*\*Güncel Sürüm:\*\* \*\*v$NEW_VERSION\*\*/" "$STATE_MD"
    echo -e "  \e[32m[OK] PROJECT_STATE.md -> v$NEW_VERSION\e[0m"
fi

# 4. Otomatik Derleme ve Senkronizasyon (Linux + Windows + Android)
echo ""
echo -e "\e[33m4. Yeni sürüm (v$NEW_VERSION) için tüm platformlar ve dağıtım paketleri derleniyor...\e[0m"
bash "$ROOT_DIR/scripts/build_full_distribution.sh"

if [ -d "$ROOT_DIR/frontend/android" ] && command -v npx >/dev/null 2>&1; then
    echo -e "\n\e[33m5. Android varlıkları senkronize ediliyor...\e[0m"
    (cd "$ROOT_DIR/frontend" && npx cap sync android 2>/dev/null) || true
fi

echo ""
echo -e "\e[32m=====================================================================\e[0m"
echo -e "\e[32m🎉 GDrive Araçları başarıyla v$NEW_VERSION sürümüne yükseltildi ve derlendi!\e[0m"
echo -e " - Linux Binary:   build/bin/GDriveTools"
echo -e " - Windows (.exe): build/bin/GDriveTools.exe"
echo -e "\e[32m=====================================================================\e[0m"
