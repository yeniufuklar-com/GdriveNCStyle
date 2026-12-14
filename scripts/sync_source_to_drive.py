#!/usr/bin/env python3
"""
GDriveTools - Kaynak Kod Değişikliklerini Google Drive Aynasına Senkronize Etme Betiği
"""

import os
import sys
import json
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

ROOT_FOLDER_ID = _load_local_drive_id("GDT_DRIVE_SOURCE_FOLDER_ID")

def log(msg, prefix="[SYNC-SRC]"):
    print(f"{prefix} {msg}", flush=True)

def run_cmd(cmd):
    return subprocess.run(cmd, capture_output=True, text=True)

def get_folder_contents(folder_id):
    res = run_cmd(["gdrive", "readonly", "ls", folder_id, "--json", "--max", "100"])
    if res.returncode != 0:
        log(f"Hata: {res.stderr}", "[ERR]")
        return {}
    try:
        items = json.loads(res.stdout)
        return {item["name"]: item for item in items}
    except Exception as e:
        log(f"JSON parse hatası: {e}", "[ERR]")
        return {}

def ensure_drive_folder(parent_id, folder_name, cache):
    if (parent_id, folder_name) in cache:
        return cache[(parent_id, folder_name)]
    contents = get_folder_contents(parent_id)
    if folder_name in contents and contents[folder_name].get("mimeType") == "application/vnd.google-apps.folder":
        folder_id = contents[folder_name]["id"]
        cache[(parent_id, folder_name)] = folder_id
        return folder_id
    # Create folder
    res = run_cmd(["gdrive", "mutate", "mkdir", folder_name, "--parent", parent_id, "--json"])
    if res.returncode == 0:
        try:
            info = json.loads(res.stdout)
            folder_id = info.get("id")
            cache[(parent_id, folder_name)] = folder_id
            log(f"Klasör oluşturuldu: {folder_name} (ID: {folder_id})")
            return folder_id
        except Exception:
            pass
    return None

def sync_file_to_drive(local_path: Path, rel_path: Path, folder_cache: dict):
    parts = list(rel_path.parts)
    filename = parts[-1]
    curr_folder_id = ROOT_FOLDER_ID
    
    # Traverse directories
    for dir_name in parts[:-1]:
        curr_folder_id = ensure_drive_folder(curr_folder_id, dir_name, folder_cache)
        if not curr_folder_id:
            log(f"Hedef klasör çözülemedi: {dir_name}", "[ERR]")
            return False

    contents = get_folder_contents(curr_folder_id)
    if filename in contents:
        file_id = contents[filename]["id"]
        # Update in-place
        res = run_cmd(["gdrive", "mutate", "update", file_id, str(local_path)])
        if res.returncode == 0:
            log(f"Güncellendi: {rel_path} (ID: {file_id})")
            return True
        else:
            log(f"Güncelleme başarısız ({rel_path}): {res.stderr}", "[ERR]")
            return False
    else:
        # Upload new
        res = run_cmd(["gdrive", "mutate", "upload", str(local_path), "--parent", curr_folder_id])
        if res.returncode == 0:
            log(f"Yüklendi: {rel_path}")
            return True
        else:
            log(f"Yükleme başarısız ({rel_path}): {res.stderr}", "[ERR]")
            return False

def main():
    root = Path(__file__).resolve().parent.parent
    os.chdir(root)
    
    diff_range = sys.argv[1] if len(sys.argv) > 1 else "HEAD~1..HEAD"
    log(f"İncelenen commit aralığı: {diff_range}")
    res = run_cmd(["git", "diff", "--name-only", diff_range])
    if res.returncode != 0:
        log("Git diff alınamadı", "[ERR]")
        return 1
    
    files = [f.strip() for f in res.stdout.strip().splitlines() if f.strip()]
    files.append(".git/refs/heads/master")
    
    folder_cache = {}
    log(f"Senkronize edilecek {len(files)} dosya bulundu.")
    success_count = 0
    
    for f in files:
        p = root / f
        if not p.is_file():
            continue
        if sync_file_to_drive(p, Path(f), folder_cache):
            success_count += 1
            
    log(f"Senkronizasyon tamamlandı: {success_count}/{len(files)} dosya başarıyla aktarıldı.")
    return 0

if __name__ == "__main__":
    sys.exit(main())
