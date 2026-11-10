#!/usr/bin/env bash
set -e

# ==============================================================================
# GDrive Araçları - Windows MSI (Microsoft Installer) Paket Scripti
# ==============================================================================

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

VERSION=$(grep -oP 'const AppVersion = "\K[0-9]+\.[0-9]+\.[0-9]+' app.go || echo "2.0.19")
OUTPUT_MSI="build/bin/GDriveTools_${VERSION}_x64.msi"
SYMLINK_MSI="build/bin/GDriveTools-x64-installer.msi"

WIXL_BIN="build/tools/wixl/bin/wixl"
if ! command -v "$WIXL_BIN" >/dev/null 2>&1; then
    if command -v wixl >/dev/null 2>&1; then
        WIXL_BIN="wixl"
    else
        echo "Bilgi: 'wixl' aracı bulunamadı, MSI paketleme adımı atlanıyor."
        exit 0
    fi
fi

if [ ! -f "build/bin/GDriveTools.exe" ]; then
    echo "Hata: build/bin/GDriveTools.exe bulunamadı!" >&2
    exit 1
fi

echo "=== Windows MSI Kurulum Paketi Hazırlanıyor (v$VERSION) ==="

WXS_FILE=$(mktemp /tmp/gdrive_wix_XXXXXX.wxs)

# Dil dosyası bileşenlerini dinamik oluştur
LANG_COMPONENTS=""
LANG_REFS=""
if [ -d "lang" ]; then
    idx=1
    for f in lang/*.json; do
        [ -f "$f" ] || continue
        base=$(basename "$f")
        LANG_COMPONENTS="${LANG_COMPONENTS}
            <Component Id='LangFile${idx}' Guid='*' Win64='yes'>
              <File Id='LangF_${idx}' Name='${base}' Source='${f}' KeyPath='yes' />
            </Component>"
        LANG_REFS="${LANG_REFS}
      <ComponentRef Id='LangFile${idx}' />"
        idx=$((idx + 1))
    done
fi

if [ ! -f "build/bin/Uninstall.exe" ] && command -v makensis >/dev/null 2>&1; then
    echo "Bağımsız Uninstall.exe derleniyor..."
    (cd build/windows/installer && makensis build_uninstaller.nsi)
fi

cat << EOF > "$WXS_FILE"
<?xml version='1.0' encoding='utf-8'?>
<Wix xmlns='http://schemas.microsoft.com/wix/2006/wi'>
  <Product Name='GDrive Tools' 
           Id='*' 
           UpgradeCode='B6C81234-A71B-4C91-9EF3-E2D851F79A11' 
           Language='1033' 
           Codepage='1252' 
           Version='${VERSION}' 
           Manufacturer='Yeni Ufuklar Bilgisayar Bilisim Teknolojileri'>
             
    <Package Id='*' 
             Keywords='Installer' 
             Description="GDrive Tools Kurulum Paketi" 
             Comments="Google Drive Sync and Dual-Panel File Manager" 
             Manufacturer='Yeni Ufuklar Bilgisayar Bilisim Teknolojileri' 
             InstallerVersion='200' 
             Compressed='yes' 
             SummaryCodepage='1252' />

    <!-- Per-Machine (Tüm Kullanıcılar) Kurulum Ayarı -->
    <Property Id='ALLUSERS' Value='1' />

    <!-- Mükerrer kayıtları önleme ve eski sürümü/aynı sürümü otomatik güncelleme -->
    <MajorUpgrade 
        AllowSameVersionUpgrades="yes" 
        DowngradeErrorMessage="Daha yeni bir surum zaten yuklu." />

    <Media Id='1' Cabinet='product.cab' EmbedCab='yes' />

    <!-- Kısayol ve Programlar ve Özellikler ikonu (advertised kısayollar Icon olmadan boş sayfa gösterir) -->
    <Icon Id='AppIcon.ico' SourceFile='build/windows/icon.ico' />
    <Property Id='ARPPRODUCTICON' Value='AppIcon.ico' />

    <Directory Id='TARGETDIR' Name='SourceDir'>
      <Directory Id='ProgramFiles64Folder'>
        <Directory Id='INSTALLDIR' Name='GDriveTools'>
          <Component Id='MainExecutable' Guid='*' Win64='yes'>
            <File Id='AppExe' Name='GDriveTools.exe' Source='build/bin/GDriveTools.exe' KeyPath='yes'>
              <Shortcut Id='StartMenuShortcut' Directory='ProgramMenuFolder' Name='GDrive Tools' WorkingDirectory='INSTALLDIR' Advertise='yes' Icon='AppIcon.ico' IconIndex='0' />
              <Shortcut Id='DesktopShortcut' Directory='DesktopFolder' Name='GDrive Tools' WorkingDirectory='INSTALLDIR' Advertise='yes' Icon='AppIcon.ico' IconIndex='0' />
            </File>
          </Component>
          <Component Id='UninstallerComponent' Guid='*' Win64='yes'>
            <File Id='UninstExe' Name='Uninstall.exe' Source='build/bin/Uninstall.exe' KeyPath='yes'>
              <Shortcut Id='StartMenuUninstall' Directory='ProgramMenuFolder' Name='GDrive Tools Kaldir' WorkingDirectory='INSTALLDIR' Advertise='yes' Icon='AppIcon.ico' IconIndex='0' />
            </File>
          </Component>
          <Directory Id='LANGDIR' Name='lang'>
            ${LANG_COMPONENTS}
          </Directory>
        </Directory>
      </Directory>
      <Directory Id='ProgramMenuFolder' />
      <Directory Id='DesktopFolder' />
    </Directory>

    <Feature Id='Complete' Level='1' Title='GDrive Tools' Description='All application files, language packs, and uninstaller'>
      <ComponentRef Id='MainExecutable' />
      <ComponentRef Id='UninstallerComponent' />
      ${LANG_REFS}
    </Feature>
  </Product>
</Wix>
EOF

"$WIXL_BIN" -a x64 "$WXS_FILE" -o "$OUTPUT_MSI"
cp -f "$OUTPUT_MSI" "$SYMLINK_MSI"
rm -f "$WXS_FILE"

echo "=== Windows MSI Başarıyla Oluşturuldu: $OUTPUT_MSI ==="
ls -lh "$OUTPUT_MSI" "$SYMLINK_MSI"
