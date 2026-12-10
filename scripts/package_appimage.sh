#!/usr/bin/env bash
set -e

# ==============================================================================
# GDrive Araçları - Linux AppImage Paketleme Scripti
# ==============================================================================

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

VERSION=$(grep -oP 'const AppVersion = "\K[0-9]+\.[0-9]+\.[0-9]+' app.go || echo "2.0.18")
APPDIR=$(mktemp -d /tmp/gdrive_appdir_XXXXXX)
BIN_SRC="build/bin/GDriveTools"
OUTPUT_APPIMAGE="build/bin/GDriveTools_${VERSION}_x86_64.AppImage"

if [ ! -f "$BIN_SRC" ]; then
    echo "Hata: $BIN_SRC bulunamadı. Lütfen önce derleyin: bash ./scripts/build_linux.sh" >&2
    exit 1
fi

echo "=== GDrive Araçları AppImage Paketi Hazırlanıyor (v$VERSION) ==="

# 1. Dizin Yapısı
mkdir -p "$APPDIR/usr/bin"
mkdir -p "$APPDIR/usr/share/gdrive-tools/lang"
mkdir -p "$APPDIR/usr/share/icons/hicolor/512x512/apps"

# 2. Binary kopyala
cp "$BIN_SRC" "$APPDIR/usr/bin/GDriveTools"
chmod 755 "$APPDIR/usr/bin/GDriveTools"
if [ -f "build/bin/gdrivetools-service" ]; then
    cp "build/bin/gdrivetools-service" "$APPDIR/usr/bin/gdrivetools-service"
    chmod 755 "$APPDIR/usr/bin/gdrivetools-service"
fi

# 3. İkon ve Desktop Dosyaları
cp "build/appicon.png" "$APPDIR/gdrive-tools.png"
cp "build/appicon.png" "$APPDIR/.DirIcon"
cp "build/linux/GDriveTools.desktop" "$APPDIR/GDriveTools.desktop"
chmod 644 "$APPDIR/GDriveTools.desktop"

# 4. Dil Dosyaları
if [ -d "lang" ]; then
    cp -r lang/* "$APPDIR/usr/share/gdrive-tools/lang/" 2>/dev/null || true
    # İkili dosyanın yanında da lang/ klasörü bulundur
    mkdir -p "$APPDIR/usr/bin/lang"
    cp -r lang/* "$APPDIR/usr/bin/lang/" 2>/dev/null || true
fi

# 5. AppRun Scripti
cat << 'EOF' > "$APPDIR/AppRun"
#!/bin/sh
SELF=$(readlink -f "$0")
HERE=${SELF%/*}
export PATH="${HERE}/usr/bin:${PATH}"
export LD_LIBRARY_PATH="${HERE}/usr/lib:${LD_LIBRARY_PATH}"
cd "${HERE}/usr/bin"
exec "${HERE}/usr/bin/GDriveTools" "$@"
EOF
chmod 755 "$APPDIR/AppRun"

# 6. appimagetool Kontrolü
TOOL="/tmp/appimagetool"
if [ ! -x "$TOOL" ]; then
    if command -v appimagetool >/dev/null 2>&1; then
        TOOL="$(command -v appimagetool)"
    else
        echo "appimagetool kontrol ediliyor..."
        if ! curl -sSL --connect-timeout 5 "https://github.com/AppImage/AppImageKit/releases/download/continuous/appimagetool-x86_64.AppImage" -o "$TOOL" 2>/dev/null; then
            echo "Uyarı: appimagetool indirilemedi veya ağ erişimi yok. AppImage paketi atlanıyor."
            rm -rf "$APPDIR"
            exit 0
        fi
        chmod +x "$TOOL" 2>/dev/null || true
    fi
fi

# 7. AppImage Oluştur
export ARCH=x86_64
export APPIMAGE_EXTRACT_AND_RUN=1
if ! "$TOOL" "$APPDIR" "$OUTPUT_APPIMAGE"; then
    echo "Uyarı: AppImage oluşturulamadı. Adım atlanıyor."
    rm -rf "$APPDIR"
    exit 0
fi

chmod +x "$OUTPUT_APPIMAGE"
rm -rf "$APPDIR"

echo "=== AppImage Başarıyla Oluşturuldu: $OUTPUT_APPIMAGE ==="
ls -lh "$OUTPUT_APPIMAGE"
