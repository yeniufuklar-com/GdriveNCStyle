#!/usr/bin/env bash
set -e

# ==============================================================================
# GDrive Araçları - Linux Derleme Scripti
# ==============================================================================

PROJECT_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$PROJECT_ROOT"

echo "=== GDrive Araçları Linux Derlemesi Başlatılıyor ==="

# Dropbox App Key'leri varsayılan olarak pakete gömülmez: her kullanıcı kendi
# anahtarını programda girer veya içe aktarır. Gömmek için
# GDT_EMBED_DROPBOX_KEYS=1 verin (anahtarlar ortamdan ya da
# scripts/dropbox_app_keys.local.env dosyasından okunur).
DROPBOX_LDFLAGS=""
if [ "${GDT_EMBED_DROPBOX_KEYS:-}" = "1" ]; then
    if [ -f "scripts/dropbox_app_keys.local.env" ]; then
        set -a
        # shellcheck disable=SC1091
        . "scripts/dropbox_app_keys.local.env"
        set +a
    fi
    if [ -n "${DROPBOX_FULL_APP_KEY:-}" ]; then
        DROPBOX_LDFLAGS="$DROPBOX_LDFLAGS -X gdrive_mirror_wails/pkg/dropbox.FullDropboxAppKey=${DROPBOX_FULL_APP_KEY}"
    fi
    if [ -n "${DROPBOX_APP_FOLDER_APP_KEY:-}" ]; then
        DROPBOX_LDFLAGS="$DROPBOX_LDFLAGS -X gdrive_mirror_wails/pkg/dropbox.AppFolderDropboxAppKey=${DROPBOX_APP_FOLDER_APP_KEY}"
    fi
    echo "Dropbox App Keys: gömülüyor (Full=$([ -n "${DROPBOX_FULL_APP_KEY:-}" ] && echo yes || echo no), App Folder=$([ -n "${DROPBOX_APP_FOLDER_APP_KEY:-}" ] && echo yes || echo no))"
else
    echo "Dropbox App Keys: gömülmüyor"
fi
APP_LDFLAGS="-extldflags '-Wl,--allow-shlib-undefined'"
if [ -n "$DROPBOX_LDFLAGS" ]; then
    APP_LDFLAGS="$APP_LDFLAGS $DROPBOX_LDFLAGS"
fi

# 0. Mevcut JSON ve yapılandırma dosyalarını koruma altına al
BACKUP_DIR=$(mktemp -d 2>/dev/null || mktemp -d -t 'gdrive_bak')
for f in config.json token.json credentials.json remote_profiles.json dropbox_accounts.json dropbox_app_keys.json; do
    if [ -f "build/bin/$f" ]; then
        cp "build/bin/$f" "$BACKUP_DIR/$f"
    elif [ -f "$f" ]; then
        cp "$f" "$BACKUP_DIR/$f"
    fi
done

# Frontend derlemesi
echo "1. Frontend derleniyor..."
cd frontend
npm run build
cd ..

# Wails binary derlemesi (clean bayrağı olmadan, mevcut dosyaları ezmeden)
echo "2. Linux binary derleniyor..."

export PATH="$HOME/go/bin:$PATH"
if [ -d "/home/antigravity/local_root/usr/lib/x86_64-linux-gnu/pkgconfig" ]; then
    export PKG_CONFIG_PATH="/home/antigravity/local_root/usr/lib/x86_64-linux-gnu/pkgconfig:$PKG_CONFIG_PATH"
fi

if command -v wails >/dev/null 2>&1; then
    wails build -s -trimpath -platform linux/amd64 -tags webkit2_41 -ldflags "$APP_LDFLAGS"
elif [ -f "$HOME/go/bin/wails" ]; then
    "$HOME/go/bin/wails" build -s -trimpath -platform linux/amd64 -tags webkit2_41 -ldflags "$APP_LDFLAGS"
else
    echo "Wails CLI doğrudan bulunamadı, standart Go derleyicisi deneniyor..."
    go build -trimpath -tags desktop,production,webkit2_41 -ldflags "$APP_LDFLAGS" -o build/bin/GDriveTools .
fi

echo "2b. Linux 7/24 paylaşım servisi (gdrivetools-service) derleniyor..."
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o build/bin/gdrivetools-service ./cmd/gdrivetools-service
chmod +x build/bin/gdrivetools-service

echo "2c. Linux 7/24 bulut röle sunucusu (gdrivetools-relay) derleniyor..."
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o build/bin/gdrivetools-relay ./cmd/gdrivetools-relay
chmod +x build/bin/gdrivetools-relay

# Dil dosyalarını ve korunan JSON yapılandırmalarını geri yükle
echo "3. Yapılandırma ve dil dosyaları güvenceye alınıyor..."
mkdir -p build/bin/lang
cp -r lang/* build/bin/lang/ 2>/dev/null || true

for f in config.json token.json credentials.json remote_profiles.json dropbox_accounts.json dropbox_app_keys.json; do
    if [ -f "$BACKUP_DIR/$f" ]; then
        cp "$BACKUP_DIR/$f" "build/bin/$f"
    elif [ -f "$f" ]; then
        cp "$f" "build/bin/$f"
    fi
done
rm -rf "$BACKUP_DIR"

echo "=== Linux Derlemesi Tamamlandı: build/bin/GDriveTools ==="
echo ""
echo "Derlenen Linux programı Google Drive'a kopyalanıyor..."
bash "$PROJECT_ROOT/scripts/sync_build_to_drive.sh" --file GDriveTools || echo "[UYARI] Drive senkronizasyonu tamamlanamadı."
