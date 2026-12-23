#!/usr/bin/env bash
set -e

# ==============================================================================
# GDrive Araçları - Full Dağıtım Derleme Betiği (Linux + Windows)
#
# Kapsam:
# 1- Windows: Taşınabilir (Portable) Dizin ve .zip
# 2- Windows: Setup Programı (.exe, NSIS). MSI artık dağıtılmaz: aynı klasöre ayrı ürün olarak
#    kurulup ikonsuz kısayollar bırakıyordu (kurulum programı eski MSI kurulumlarını kaldırır).
# 3- Windows: Klasik Derleme Dizininde .exe (build/bin/GDriveTools.exe)
# 4- Linux: Debian/Ubuntu .deb paketi
# 5- Linux: Taşınabilir .AppImage paketi
# 6- Linux: Doğrudan çalıştırılabilir binary (build/bin/GDriveTools)
# ==============================================================================

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

VERSION=$(grep -oP 'const AppVersion = "\K[0-9]+\.[0-9]+\.[0-9]+' app.go || echo "2.0.19")

echo "====================================================================="
echo "   GDrive Araçları - Full Dağıtım Derlemesi (v$VERSION)"
echo "====================================================================="
echo "Hedef Çıktılar:"
echo " 1. Windows Portable Dizin & ZIP"
echo " 2. Windows Setup Programı (EXE)"
echo " 3. Windows Derleme Dizininde EXE (build/bin/GDriveTools.exe)"
echo " 4. Linux DEB Paketi (.deb)"
echo " 5. Linux AppImage Paketi (.AppImage)"
echo " 6. Linux Çalıştırılabilir Dosya (build/bin/GDriveTools)"
echo "====================================================================="
echo ""

# 0. Ayar ve Yapılandırma Dosyalarını Güvenceye Al
BACKUP_DIR=$(mktemp -d /tmp/gdrive_cfg_bak_XXXXXX)
for f in config.json credentials.json remote_profiles.json accounts.json dropbox_accounts.json token.json favorites.json dropbox_app_keys.json; do
    if [ -f "build/bin/$f" ]; then
        cp "build/bin/$f" "$BACKUP_DIR/$f"
    elif [ -f "$f" ]; then
        cp "$f" "$BACKUP_DIR/$f"
    fi
done
if [ -d "build/bin/tokens" ]; then
    cp -r "build/bin/tokens" "$BACKUP_DIR/tokens"
fi

# 1. Frontend Derlemesi
echo "[1/5] Frontend Derleniyor (Vite Production Build)..."
(cd frontend && npm run build)

# 2. Linux Çalıştırılabilir Dosyası (ELF Binary)
echo ""
echo "[2/5] Linux Çalıştırılabilir Dosyası Derleniyor..."
bash scripts/build_linux.sh

# 3. Linux .deb Paketi
echo ""
echo "[3/5] Linux Debian / Ubuntu (.deb) Paketi Paketleniyor..."
bash scripts/package_deb.sh

# 4. Linux .AppImage Paketi
echo ""
echo "[4/5] Linux Portable (.AppImage) Paketi Paketleniyor..."
bash scripts/package_appimage.sh

# 5. Windows EXE ve NSIS Setup Installer
echo ""
echo "[5/5] Windows EXE ve NSIS Setup (.exe) Derleniyor..."
bash scripts/build_windows.sh

# 7. Windows Portable Dizin ve ZIP
echo ""
echo "[+] Windows Taşınabilir (Portable) Dizin ve ZIP Arşivi Paketleniyor..."
bash scripts/package_portable_windows.sh

# 8. Kullanıcı Yapılandırmalarını Geri Yükle
echo ""
echo "[+] Kullanıcı ayar ve token dosyaları build/bin/ dizinine geri yükleniyor..."
for f in config.json credentials.json remote_profiles.json accounts.json dropbox_accounts.json token.json favorites.json dropbox_app_keys.json; do
    if [ -f "$BACKUP_DIR/$f" ]; then
        cp "$BACKUP_DIR/$f" "build/bin/$f"
    fi
done
if [ -d "$BACKUP_DIR/tokens" ]; then
    mkdir -p "build/bin/tokens"
    cp -r "$BACKUP_DIR/tokens"/* "build/bin/tokens/" 2>/dev/null || true
fi
rm -rf "$BACKUP_DIR"

# 9. Samba / Ağ Paylaşımı İzinleri (Windows üzerinden çalıştırabilmek için +x yetkisi)
chmod a+rx build/bin/*.exe build/bin/GDriveTools build/bin/gdrivetools-service build/bin/gdrivetools-relay build/bin/*.AppImage 2>/dev/null || true
chmod a+r build/bin/*.deb build/bin/*.zip 2>/dev/null || true

# 10. Derleme Çıktılarını Google Drive'a Kopyala / Senkronize Et
echo ""
echo "[+] Derleme çıktıları Google Drive'a (GDriveTools/build/bin/) senkronize ediliyor..."
bash "$ROOT_DIR/scripts/sync_build_to_drive.sh" || echo "[UYARI] Drive senkronizasyonu tamamlanamadı."

echo ""
echo "====================================================================="
echo "🎉 TEBRİKLER! TÜM 6 DAĞITIM PAKETİ BAŞARIYLA DERLENDİ VE HAZIRLANDI"
echo "====================================================================="
echo ""
echo "1. Windows Taşınabilir Dizin & ZIP:"
echo "   - Dizin: build/bin/GDriveTools-v${VERSION}-portable-windows-amd64/"
echo "   - ZIP:   build/bin/GDriveTools-v${VERSION}-portable-windows-amd64.zip ($(du -h build/bin/GDriveTools-v${VERSION}-portable-windows-amd64.zip 2>/dev/null | cut -f1))"
echo ""
echo "2. Windows Setup Programı (EXE):"
echo "   - NSIS Setup EXE: build/bin/GDriveTools-x64-setup.exe ($(du -h build/bin/GDriveTools-x64-setup.exe 2>/dev/null | cut -f1))"
echo ""
echo "3. Windows Derleme Dizininde Klasik EXE & 7/24 Servis:"
echo "   - build/bin/GDriveTools.exe ($(du -h build/bin/GDriveTools.exe 2>/dev/null | cut -f1))"
echo "   - build/bin/GDriveToolsService.exe ($(du -h build/bin/GDriveToolsService.exe 2>/dev/null | cut -f1))"
echo ""
echo "4. Linux Debian/Ubuntu Paketi:"
echo "   - build/bin/GDriveTools_${VERSION}_amd64.deb ($(du -h build/bin/GDriveTools_${VERSION}_amd64.deb 2>/dev/null | cut -f1))"
echo ""
echo "5. Linux Portable AppImage Paketi:"
echo "   - build/bin/GDriveTools_${VERSION}_x86_64.AppImage ($(du -h build/bin/GDriveTools_${VERSION}_x86_64.AppImage 2>/dev/null | cut -f1))"
echo ""
echo "6. Linux Çalıştırılabilir Dosyası (ELF Binary) & 7/24 Servis & Röle:"
echo "   - build/bin/GDriveTools ($(du -h build/bin/GDriveTools 2>/dev/null | cut -f1))"
echo "   - build/bin/gdrivetools-service ($(du -h build/bin/gdrivetools-service 2>/dev/null | cut -f1))"
echo "   - build/bin/gdrivetools-relay ($(du -h build/bin/gdrivetools-relay 2>/dev/null | cut -f1))"
echo "====================================================================="
