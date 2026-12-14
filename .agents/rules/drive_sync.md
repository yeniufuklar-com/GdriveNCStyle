# Drive Senkronizasyon Kuralı

Her derleme sonrasında derlenen tüm programlar ve dağıtım paketleri Google Drive üzerindeki karşılık gelen klasöre senkronize edilmelidir:
- Drive Klasör Yolu: GDriveTools/build/bin/
- Drive Klasör ID: scripts/drive_ids.local.env içindeki GDT_DRIVE_BUILD_FOLDER_ID (git'e girmez)
- Komut: scripts/sync_build_to_drive.sh veya make sync-drive
