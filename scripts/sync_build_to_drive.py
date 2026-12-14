#!/usr/bin/env python3
"""
GDriveTools - Derlenen Programları Google Drive'a Senkronize Etme Betiği

Bu betik, yerel 'build/bin/' dizininde üretilen ikili dosyaları (binary) ve kurulum
paketlerini (.exe, .deb, .msi, .AppImage, .zip vb.) Google Drive üzerindeki
karşılık gelen 'GDriveTools/build/bin/' klasörüne senkronize eder.

Hedef Drive Klasörü: GDriveTools/build/bin/ (ID: GDT_DRIVE_BUILD_FOLDER_ID, bkz. scripts/drive_ids.local.env.example)
"""

import os
import sys
import json
import argparse
import subprocess
from pathlib import Path


def _load_local_drive_id(key):
    """Drive klasör kimliğini ortam değişkeninden ya da git'e girmeyen
    scripts/drive_ids.local.env dosyasından okur (bkz. drive_ids.local.env.example)."""
    val = os.environ.get(key, "").strip()
    if val:
        return val
    local = Path(__file__).resolve().parent / "drive_ids.local.env"
    if local.exists():
        for line in local.read_text(encoding="utf-8").splitlines():
            k, sep, v = line.strip().partition("=")
            if sep and k.strip() == key and v.strip():
                return v.strip().strip('"').strip("'")
    print(f"[HATA] {key} tanımlı değil: ortam değişkeni olarak verin ya da "
          f"scripts/drive_ids.local.env dosyasına ekleyin (örnek: scripts/drive_ids.local.env.example).",
          file=sys.stderr)
    sys.exit(2)

DRIVE_TARGET_FOLDER_ID = _load_local_drive_id("GDT_DRIVE_BUILD_FOLDER_ID")
DRIVE_TARGET_FOLDER_NAME = "GDriveTools/build/bin/"

# Senkronize edilecek derleme uzantıları ve ikili dosya adları
VALID_EXTENSIONS = {".exe", ".msi", ".deb", ".appimage", ".zip", ".pdf"}
VALID_BINARIES = {"GDriveTools", "gdrivetools-service"}
EXCLUDED_PATTERNS = {"~", ".tmp", ".bak", ".gsf-save-"}


def log(msg, prefix="[INFO]"):
    print(f"{prefix} {msg}", flush=True)


def get_project_root() -> Path:
    return Path(__file__).resolve().parent.parent


def check_gdrive_cli():
    try:
        res = subprocess.run(["gdrive", "--version"], capture_output=True, text=True)
        if res.returncode != 0:
            log("gdrive CLI komutu çalıştırılamadı.", "[HATA]")
            sys.exit(1)
    except FileNotFoundError:
        log("gdrive CLI sistemi PATH üzerinde bulunamadı!", "[HATA]")
        sys.exit(1)


def get_drive_remote_files(folder_id: str) -> dict:
    """Drive klasöründeki dosyaların ad -> ID eşlemesini döner."""
    log(f"Google Drive '{DRIVE_TARGET_FOLDER_NAME}' klasör içeriği sorgulanıyor...")
    cmd = ["gdrive", "readonly", "ls", folder_id, "--json", "--max", "0"]
    res = subprocess.run(cmd, capture_output=True, text=True)
    if res.returncode != 0:
        log(f"Drive klasörü listelenemedi: {res.stderr}", "[HATA]")
        return {}

    try:
        items = json.loads(res.stdout)
    except Exception as e:
        log(f"JSON çıktısı ayrıştırılamadı: {e}", "[HATA]")
        return {}

    file_map = {}
    for item in items:
        file_map[item["name"]] = item["id"]
    return file_map


def is_candidate_artifact(file_path: Path) -> bool:
    name = file_path.name
    # Hariç tutulan kalıplar
    for pat in EXCLUDED_PATTERNS:
        if pat in name:
            return False

    if name in VALID_BINARIES:
        return True

    ext = file_path.suffix.lower()
    if ext in VALID_EXTENSIONS:
        return True

    return False


def sync_artifacts(dry_run: bool = False, specific_file: str = None):
    project_root = get_project_root()
    build_bin_dir = project_root / "build" / "bin"

    if not build_bin_dir.exists():
        log(f"Derleme dizini bulunamadı: {build_bin_dir}", "[UYARI]")
        log("Lütfen önce derleme işlemini gerçekleştirin.", "[BİLGİ]")
        return

    # Aday dosyaları topla
    candidates = []
    if specific_file:
        target_path = Path(specific_file)
        if not target_path.is_absolute():
            target_path = build_bin_dir / specific_file
        if target_path.exists() and is_candidate_artifact(target_path):
            candidates.append(target_path)
        else:
            log(f"Belirtilen dosya bulunamadı veya geçerli bir derleme çıktısı değil: {specific_file}", "[HATA]")
            return
    else:
        for p in build_bin_dir.iterdir():
            if p.is_file() and is_candidate_artifact(p):
                candidates.append(p)

    if not candidates:
        log(f"{build_bin_dir} içinde senkronize edilecek derleme çıktısı bulunamadı.", "[BİLGİ]")
        return

    log(f"Senkronizasyon için {len(candidates)} adet derleme çıktısı tespit edildi.")
    remote_files = get_drive_remote_files(DRIVE_TARGET_FOLDER_ID)

    uploaded_count = 0
    updated_count = 0
    failed_count = 0

    for local_file in sorted(candidates, key=lambda x: x.name):
        name = local_file.name
        size_mb = local_file.stat().st_size / (1024 * 1024)
        
        if name in remote_files:
            file_id = remote_files[name]
            log(f"Güncelleniyor (Mevcut Dosya): {name} ({size_mb:.2f} MB) -> Drive ID: {file_id}")
            if not dry_run:
                cmd = ["gdrive", "mutate", "update", file_id, str(local_file)]
                res = subprocess.run(cmd, capture_output=True, text=True)
                if res.returncode == 0:
                    log(f"✓ Başarıyla güncellendi: {name}", "[OK]")
                    updated_count += 1
                else:
                    log(f"✗ Güncelleme hatası ({name}): {res.stderr.strip()}", "[HATA]")
                    failed_count += 1
            else:
                updated_count += 1
        else:
            log(f"Yeni Yükleniyor: {name} ({size_mb:.2f} MB) -> Drive Klasörü: {DRIVE_TARGET_FOLDER_NAME}")
            if not dry_run:
                cmd = ["gdrive", "mutate", "upload", str(local_file), "--parent", DRIVE_TARGET_FOLDER_ID]
                res = subprocess.run(cmd, capture_output=True, text=True)
                if res.returncode == 0:
                    log(f"✓ Başarıyla yüklendi: {name}", "[OK]")
                    uploaded_count += 1
                else:
                    log(f"✗ Yükleme hatası ({name}): {res.stderr.strip()}", "[HATA]")
                    failed_count += 1
            else:
                uploaded_count += 1

    log("=" * 60)
    mode_str = " (DRY-RUN / SİMÜLASYON)" if dry_run else ""
    log(f"Senkronizasyon Özeti{mode_str}:")
    log(f"  - Yüklenen Yeni Dosya : {uploaded_count}")
    log(f"  - Güncellenen Dosya   : {updated_count}")
    log(f"  - Hatalı İşlem       : {failed_count}")
    log(f"  - Hedef Drive Klasörü : {DRIVE_TARGET_FOLDER_NAME} (ID: {DRIVE_TARGET_FOLDER_ID})")
    log("=" * 60)


def main():
    parser = argparse.ArgumentParser(description="GDriveTools derleme çıktılarını Drive klasörüne senkronize eder.")
    parser.add_argument("--dry-run", action="store_true", help="Gerçek yükleme yapmadan nelerin aktarılacağını gösterir.")
    parser.add_argument("--file", type=str, help="Yalnızca belirtilen derleme dosyasını senkronize eder.")
    args = parser.parse_args()

    check_gdrive_cli()
    sync_artifacts(dry_run=args.dry_run, specific_file=args.file)


if __name__ == "__main__":
    main()
