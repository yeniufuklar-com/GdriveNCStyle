#!/usr/bin/env bash
set -e

# ==============================================================================
# GDrive Araçları - Windows Çapraz Derleme Scripti (Linux Üzerinden)
# ==============================================================================

PROJECT_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$PROJECT_ROOT"

echo "=== GDrive Araçları Windows (.exe) Derlemesi Başlatılıyor ==="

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

# 0. Mevcut JSON ve yapılandırma dosyalarını koruma altına al
BACKUP_DIR=$(mktemp -d 2>/dev/null || mktemp -d -t 'gdrive_bak')
for f in config.json token.json credentials.json remote_profiles.json favorites.json dropbox_accounts.json dropbox_app_keys.json; do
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

# Windows .exe binary derlemesi
echo "2. Windows .exe derleniyor..."
# Eğer mevcut .exe çalışıyor/kilitli ise tilda (~) ile geçici olarak yeniden adlandır
if [ -f "build/bin/GDriveTools.exe" ]; then
    mv -f "build/bin/GDriveTools.exe" "build/bin/GDriveTools.exe~" 2>/dev/null || true
fi

if ! command -v x86_64-w64-mingw32-gcc >/dev/null 2>&1; then
    echo "Uyarı: 'x86_64-w64-mingw32-gcc' bulunamadı. Gerekirse yükleyin: sudo apt install mingw-w64"
fi

NSIS_FLAG=""
if command -v makensis >/dev/null 2>&1; then
    echo "NSIS (makensis) bulundu, Windows Setup (.exe installer) derlenecek."
    NSIS_FLAG="-nsis"
else
    echo "Bilgi: 'makensis' bulunamadı. Sadece taşınabilir GDriveTools.exe derlenecek."
    echo "Setup Installer üretmek için: sudo apt install nsis"
fi

export PATH="$HOME/go/bin:$PATH"

WAILS_LDFLAGS=()
if [ -n "$DROPBOX_LDFLAGS" ]; then
    WAILS_LDFLAGS=(-ldflags "$DROPBOX_LDFLAGS")
fi

echo "2a. Windows 7/24 paylaşım servisi (GDriveToolsService.exe) derleniyor..."
mkdir -p build/bin
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o build/bin/GDriveToolsService.exe ./cmd/gdrivetools-service

if command -v wails >/dev/null 2>&1; then
    LC_ALL=C wails build -s -trimpath -platform windows/amd64 ${NSIS_FLAG} "${WAILS_LDFLAGS[@]}"
elif [ -f "$HOME/go/bin/wails" ]; then
    LC_ALL=C "$HOME/go/bin/wails" build -s -trimpath -platform windows/amd64 ${NSIS_FLAG} "${WAILS_LDFLAGS[@]}"
else
    echo "Wails CLI doğrudan bulunamadı, standart Go GUI derleyicisi kullanılıyor..."
    GOOS=windows go build -trimpath -tags desktop,wv2runtime.download,production -ldflags "-H windowsgui -s -w $DROPBOX_LDFLAGS" -o build/bin/GDriveTools.exe .
fi

if [ -f "build/bin/GDriveTools-amd64-installer.exe" ]; then
    mv -f "build/bin/GDriveTools-amd64-installer.exe" "build/bin/GDriveTools-x64-setup.exe"
fi

if [ ! -f "build/bin/GDriveTools-x64-setup.exe" ] && command -v makensis >/dev/null 2>&1; then
    echo "NSIS Setup doğrudan derleniyor..."
    (cd build/windows/installer && LC_ALL=C makensis -INPUTCHARSET UTF8 -DARG_WAILS_AMD64_BINARY="../../bin/GDriveTools.exe" project.nsi)
fi

if command -v makensis >/dev/null 2>&1; then
    echo "Bağımsız Uninstall.exe derleniyor..."
    (cd build/windows/installer && LC_ALL=C makensis -INPUTCHARSET UTF8 build_uninstaller.nsi)
fi

# Samba / Ağ paylaşımında Windows'un .exe'yi çalıştırabilmesi için çalıştırma yetkisi ver
chmod +x build/bin/*.exe 2>/dev/null || true

# Dil dosyalarını ve korunan JSON yapılandırmalarını geri yükle
echo "3. Yapılandırma ve dil dosyaları güvenceye alınıyor..."
mkdir -p build/bin/lang
cp -r lang/* build/bin/lang/ 2>/dev/null || true

for f in config.json token.json credentials.json remote_profiles.json favorites.json dropbox_accounts.json dropbox_app_keys.json; do
    if [ -f "$BACKUP_DIR/$f" ]; then
        cp "$BACKUP_DIR/$f" "build/bin/$f"
    elif [ -f "$f" ]; then
        cp "$f" "build/bin/$f"
    fi
done
rm -rf "$BACKUP_DIR"

echo "=== Windows Derlemesi Tamamlandı: build/bin/GDriveTools.exe ==="
echo ""
echo "Derlenen Windows programları Google Drive'a kopyalanıyor..."
bash "$PROJECT_ROOT/scripts/sync_build_to_drive.sh" || echo "[UYARI] Drive senkronizasyonu tamamlanamadı."
