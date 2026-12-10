#!/usr/bin/env bash
set -e

# ==============================================================================
# GDrive Araçları - Debian / Ubuntu (.deb) Paketleme Scripti
# ==============================================================================

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

VERSION=$(grep -oP 'const AppVersion = "\K[0-9]+\.[0-9]+\.[0-9]+' app.go || echo "2.0.17")
DEB_DIR=$(mktemp -d /tmp/gdrive_deb_XXXXXX)
chmod 755 "$DEB_DIR"
BIN_SRC="build/bin/GDriveTools"
OUTPUT_DEB="build/bin/GDriveTools_${VERSION}_amd64.deb"

if [ ! -f "$BIN_SRC" ]; then
    echo "Hata: $BIN_SRC bulunamadı. Lütfen önce derleyin: bash ./scripts/build_linux.sh" >&2
    exit 1
fi

echo "=== GDrive Araçları .deb Paketi Hazırlanıyor (v$VERSION) ==="

mkdir -p "$DEB_DIR/DEBIAN"
chmod 755 "$DEB_DIR/DEBIAN"
mkdir -p "$DEB_DIR/usr/bin"
mkdir -p "$DEB_DIR/usr/share/applications"
mkdir -p "$DEB_DIR/usr/share/icons/hicolor/512x512/apps"
mkdir -p "$DEB_DIR/usr/share/gdrive-tools/lang"

# 1. Binary kopyala
cp "$BIN_SRC" "$DEB_DIR/usr/bin/GDriveTools"
chmod 755 "$DEB_DIR/usr/bin/GDriveTools"
if [ -f "build/bin/gdrivetools-service" ]; then
    cp "build/bin/gdrivetools-service" "$DEB_DIR/usr/bin/gdrivetools-service"
    chmod 755 "$DEB_DIR/usr/bin/gdrivetools-service"
fi

# 2. Desktop kısayolunu kopyala
cp "build/linux/GDriveTools.desktop" "$DEB_DIR/usr/share/applications/GDriveTools.desktop"
chmod 644 "$DEB_DIR/usr/share/applications/GDriveTools.desktop"

# 3. İkon kopyala
cp "build/appicon.png" "$DEB_DIR/usr/share/icons/hicolor/512x512/apps/gdrive-tools.png"
chmod 644 "$DEB_DIR/usr/share/icons/hicolor/512x512/apps/gdrive-tools.png"

# 4. Dil dosyalarını kopyala
if [ -d "lang" ]; then
    cp -r lang/* "$DEB_DIR/usr/share/gdrive-tools/lang/" 2>/dev/null || true
fi

# 5. DEBIAN/control dosyası oluştur
cat <<EOF > "$DEB_DIR/DEBIAN/control"
Package: gdrive-tools
Version: $VERSION
Section: utils
Priority: optional
Architecture: amd64
Maintainer: Antigravity <developer@antigravity.ai>
Depends: libc6, libgtk-3-0, libwebkit2gtk-4.1-0 | libwebkit2gtk-4.0-37
Description: GDrive Tools & NCommander Dual-Panel File Manager
 Google Drive Senkronizasyon, İndirme, Yükleme ve NCommander Çift Panelli Dosya Yöneticisi.
EOF

# 5b. Kurulum betikleri ve masaüstü kısayolu yardımcısı (scripts/deb/)
install -m 755 scripts/deb/postinst "$DEB_DIR/DEBIAN/postinst"
install -m 755 scripts/deb/prerm "$DEB_DIR/DEBIAN/prerm"
install -m 755 scripts/deb/desktop-shortcut.sh "$DEB_DIR/usr/share/gdrive-tools/desktop-shortcut.sh"

# 6. Paketi oluştur
dpkg-deb --build --root-owner-group "$DEB_DIR" "$OUTPUT_DEB"
rm -rf "$DEB_DIR"

echo "=== .deb Paketi Başarıyla Oluşturuldu: $OUTPUT_DEB ==="
ls -lh "$OUTPUT_DEB"
