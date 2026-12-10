#!/usr/bin/env bash
set -e

# ==============================================================================
# GDrive Araçları - Windows Portable (Taşınabilir) Paket Scripti
# ==============================================================================

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

VERSION=$(grep -oP 'const AppVersion = "\K[0-9]+\.[0-9]+\.[0-9]+' app.go || echo "2.0.19")
PORTABLE_DIR="build/bin/GDriveTools-v${VERSION}-portable-windows-amd64"
ZIP_OUTPUT="build/bin/GDriveTools-v${VERSION}-portable-windows-amd64.zip"

if [ ! -f "build/bin/GDriveTools.exe" ]; then
    echo "Hata: build/bin/GDriveTools.exe bulunamadı!" >&2
    exit 1
fi

echo "=== Windows Taşınabilir (Portable) Dizin Hazırlanıyor (v$VERSION) ==="

rm -rf "$PORTABLE_DIR" "$ZIP_OUTPUT"
mkdir -p "$PORTABLE_DIR/lang"

# 1. Binary dosyasını kopyala
cp "build/bin/GDriveTools.exe" "$PORTABLE_DIR/GDriveTools.exe"
if [ -f "build/bin/GDriveToolsService.exe" ]; then
    cp "build/bin/GDriveToolsService.exe" "$PORTABLE_DIR/GDriveToolsService.exe"
fi

# 2. Dil dosyalarını kopyala
if [ -d "lang" ]; then
    cp -r lang/* "$PORTABLE_DIR/lang/"
fi

# 3. Örnek yapılandırma, ikon ve dokümantasyon
if [ -f "build/windows/icon.ico" ]; then
    cp "build/windows/icon.ico" "$PORTABLE_DIR/icon.ico"
fi
if [ -f "credentials.json.example" ]; then
    cp "credentials.json.example" "$PORTABLE_DIR/credentials.json.example"
fi

cat << EOF > "$PORTABLE_DIR/README.txt"
=====================================================================
GDrive Araçları & NCommander - Taşınabilir (Portable) Windows Sürümü
Sürüm: v${VERSION}
=====================================================================

Kullanım:
- GDriveTools.exe dosyasını doğrudan çalıştırabilirsiniz.
- Kurulum gerektirmez; USB bellekte veya herhangi bir dizinde çalışır.
- Ayarlarınız (config.json, remote_profiles.json vb.) programın
  bulunduğu dizinde veya %APPDATA% altında saklanır.
- Kısayollar:
  * Ctrl+D: NCommander Favoriler Hızlı Seçim
  * Ctrl+Shift+D: Aktif Dizini Favorilere Ekle
  * F1..F10: NCommander Dosya Yöneticisi Fonksiyonları
=====================================================================
EOF

# 4. ZIP Arşivi Oluştur
if command -v zip >/dev/null 2>&1; then
    (cd "build/bin" && zip -rq "GDriveTools-v${VERSION}-portable-windows-amd64.zip" "GDriveTools-v${VERSION}-portable-windows-amd64")
    echo "=== Windows Portable ZIP Arşivi Oluşturuldu: $ZIP_OUTPUT ==="
fi

echo "=== Windows Portable Dizin Hazır: $PORTABLE_DIR ==="
ls -lh "$PORTABLE_DIR"
