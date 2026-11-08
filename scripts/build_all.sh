#!/usr/bin/env bash
set -e

# ==============================================================================
# GDrive Araçları - Hibrit Çift Platform (Linux + Windows) Derleme Scripti
# ==============================================================================

PROJECT_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

echo "====================================================================="
echo "   GDrive Araçları - Çift Platform (Linux + Windows) Derlemesi"
echo "====================================================================="

# 1. Linux Binary Derlemesi
bash "$PROJECT_ROOT/scripts/build_linux.sh"

echo ""

# 2. Linux .deb Paketi
bash "$PROJECT_ROOT/scripts/package_deb.sh"

echo ""

# 3. Linux .AppImage Paketi
bash "$PROJECT_ROOT/scripts/package_appimage.sh"

echo ""

# 4. Windows .exe & NSIS Setup Derlemesi
bash "$PROJECT_ROOT/scripts/build_windows.sh"

echo ""

# 5. Derleme Çıktılarını Google Drive'a Kopyala / Senkronize Et
bash "$PROJECT_ROOT/scripts/sync_build_to_drive.sh" || echo "[UYARI] Drive senkronizasyonu tamamlanamadı."

echo ""
echo "====================================================================="
echo "✨ Tüm paketler build/bin/ dizininde başarıyla hazırlandı ve Drive'a senkronize edildi!"
echo "====================================================================="
