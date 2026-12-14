#!/usr/bin/env bash
set -e

# ==============================================================================
# GDrive Araçları - Derlenen Programları Google Drive'a Kopyalama / Senkronize Etme
# Hedef Klasör: GDriveTools/build/bin/ (ID: scripts/drive_ids.local.env içindeki GDT_DRIVE_BUILD_FOLDER_ID)
# ==============================================================================

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

echo "====================================================================="
echo "   GDrive Araçları - Drive Senkronizasyon (build/bin -> Drive)"
echo "   Hedef Drive Klasörü: GDriveTools/build/bin/"
echo "====================================================================="

python3 "$SCRIPT_DIR/sync_build_to_drive.py" "$@"
