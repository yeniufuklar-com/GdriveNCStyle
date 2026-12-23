<#
.SYNOPSIS
    GDrive Araclari & NCommander - Windows Derleme ve Paketleme Betigi
.DESCRIPTION
    Bu script, Windows ortaminda Frontend (Vite), Wails EXE ve NSIS Setup Installer
    dosyalarini otomatik olarak derler ve build\\bin dizininde hazirlar.
#>

[CmdletBinding()]
param(
    [switch]$SkipFrontend = $false,
    [switch]$NoSetup = $false
)

$ErrorActionPreference = "Stop"
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8

$ProjectRoot = Resolve-Path "$PSScriptRoot\.."
Set-Location $ProjectRoot

# Dropbox app keys are not embedded by default: every user enters or imports
# their own in the program. Set GDT_EMBED_DROPBOX_KEYS=1 to embed them (read
# from the process environment, then scripts\dropbox_app_keys.local.env).
$dropboxLdFlags = @()
if ($env:GDT_EMBED_DROPBOX_KEYS -eq "1") {
    $dropboxFullKey = $env:DROPBOX_FULL_APP_KEY
    $dropboxAppFolderKey = $env:DROPBOX_APP_FOLDER_APP_KEY
    $dropboxKeysFile = Join-Path $ProjectRoot "scripts\dropbox_app_keys.local.env"
    if (Test-Path $dropboxKeysFile) {
        foreach ($line in Get-Content $dropboxKeysFile) {
            if ($line -match '^\s*DROPBOX_FULL_APP_KEY\s*=\s*(.*?)\s*$') {
                $dropboxFullKey = $Matches[1].Trim('"').Trim("'")
            }
            if ($line -match '^\s*DROPBOX_APP_FOLDER_APP_KEY\s*=\s*(.*?)\s*$') {
                $dropboxAppFolderKey = $Matches[1].Trim('"').Trim("'")
            }
        }
    }
    if (-not [string]::IsNullOrWhiteSpace($dropboxFullKey)) {
        $dropboxLdFlags += "-X gdrive_mirror_wails/pkg/dropbox.FullDropboxAppKey=$dropboxFullKey"
    }
    if (-not [string]::IsNullOrWhiteSpace($dropboxAppFolderKey)) {
        $dropboxLdFlags += "-X gdrive_mirror_wails/pkg/dropbox.AppFolderDropboxAppKey=$dropboxAppFolderKey"
    }
    Write-Host ("Dropbox App Keys: gomuluyor (Full=" + $(if ($dropboxFullKey) { "yes" } else { "no" }) + ", App Folder=" + $(if ($dropboxAppFolderKey) { "yes" } else { "no" }) + ")") -ForegroundColor DarkGray
} else {
    Write-Host "Dropbox App Keys: gomulmuyor" -ForegroundColor DarkGray
}
$wailsExtraArgs = @()
if ($dropboxLdFlags.Count -gt 0) {
    $wailsExtraArgs = @("-ldflags", ($dropboxLdFlags -join " "))
}

Write-Host "=====================================================================" -ForegroundColor Cyan
Write-Host "   GDrive Araclari - Windows Derleme Scripti (PowerShell)            " -ForegroundColor Cyan
Write-Host "=====================================================================" -ForegroundColor Cyan

# 1. Gereksinim Kontrolleri
Write-Host ""
Write-Host "[1/5] Gelistirme araclari kontrol ediliyor..." -ForegroundColor Yellow

if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    Write-Error "Go derleyicisi bulunamadi! Lutfen Go yukleyin: https://go.dev/dl/"
}

if (-not (Get-Command node -ErrorAction SilentlyContinue)) {
    Write-Error "Node.js bulunamadi! Lutfen Node.js yukleyin: https://nodejs.org/"
}

if (-not (Get-Command wails -ErrorAction SilentlyContinue)) {
    Write-Host "Wails CLI dogrudan PATH uzerinde bulunamadi. Go bin kontrol ediliyor..." -ForegroundColor Yellow
    $goBin = Join-Path (go env GOPATH) "bin"
    if (Test-Path (Join-Path $goBin "wails.exe")) {
        $env:PATH = "$goBin;$env:PATH"
    } else {
        Write-Host "Wails CLI otomatik yukleniyor..." -ForegroundColor Cyan
        go install github.com/wailsapp/wails/v2/cmd/wails@latest
        $env:PATH = "$goBin;$env:PATH"
    }
}

# NSIS kontrolu
$hasNSIS = $false
if (-not $NoSetup) {
    $pfX86 = [Environment]::GetEnvironmentVariable("ProgramFiles(x86)")
    $pf = [Environment]::GetEnvironmentVariable("ProgramFiles")

    if (Get-Command makensis -ErrorAction SilentlyContinue) {
        $hasNSIS = $true
    } elseif ($pfX86 -and (Test-Path (Join-Path $pfX86 "NSIS\makensis.exe"))) {
        $nsisDir = Join-Path $pfX86 "NSIS"
        $env:PATH = "$nsisDir;$env:PATH"
        $hasNSIS = $true
    } elseif ($pf -and (Test-Path (Join-Path $pf "NSIS\makensis.exe"))) {
        $nsisDir = Join-Path $pf "NSIS"
        $env:PATH = "$nsisDir;$env:PATH"
        $hasNSIS = $true
    }

    if ($hasNSIS) {
        Write-Host "[OK] NSIS bulundu. Kurulum dosyasi (Setup Installer) uretilecek." -ForegroundColor Green
    } else {
        Write-Host "[BILGI] NSIS bulunamadi. Yalnizca tasinabilir GDriveTools.exe uretilecek." -ForegroundColor DarkYellow
        Write-Host "  (Setup dosyasi uretmek icin: https://nsis.sourceforge.io)" -ForegroundColor Gray
    }
}

# 2. Mevcut Yapilandirma Dosyalarini Yedekle
Write-Host ""
Write-Host "[2/5] Kullanici ayarlari guvenceye aliniyor..." -ForegroundColor Yellow
$backupDir = [System.IO.Path]::Combine([System.IO.Path]::GetTempPath(), [System.IO.Path]::GetRandomFileName())
New-Item -ItemType Directory -Path $backupDir -Force | Out-Null
$configFiles = @("config.json", "token.json", "credentials.json", "remote_profiles.json", "favorites.json", "accounts.json", "dropbox_accounts.json", "dropbox_app_keys.json")
foreach ($f in $configFiles) {
    $src = Join-Path "build\bin" $f
    if (Test-Path $src) {
        Copy-Item $src (Join-Path $backupDir $f) -Force
    } elseif (Test-Path $f) {
        Copy-Item $f (Join-Path $backupDir $f) -Force
    }
}

# 3. Frontend Derlemesi
if (-not $SkipFrontend) {
    Write-Host ""
    Write-Host "[3/5] Frontend derleniyor (Vite Production Build - WASM Rollup)..." -ForegroundColor Yellow
    Set-Location (Join-Path $ProjectRoot "frontend")

    # node_modules yoksa standart kurulum yap
    if (-not (Test-Path "node_modules")) {
        Write-Host "Bagimliliklar kuruluyor (npm install)..." -ForegroundColor Cyan
        npm install
    }

    # Vite build calistir
    npm run build
    if ($LASTEXITCODE -ne 0) {
        Write-Host "Vite derlemesi basarisiz oldu, bagimliliklar yenilenerek tekrar deneniyor..." -ForegroundColor Yellow
        cmd.exe /c "if exist node_modules rd /s /q node_modules"
        cmd.exe /c "if exist package-lock.json del /f /q package-lock.json"
        npm install
        npm run build
        if ($LASTEXITCODE -ne 0) {
            throw "Frontend derlemesi basarisiz oldu! Lutfen onceki hatalari kontrol edin."
        }
    }
    Set-Location $ProjectRoot
}

# 4. Wails Derlemesi (Frontend zaten derlendi, cift derlemeyi onlemek icin -s eklenir)
Write-Host ""
Write-Host "[4/5] Windows Binary derleniyor..." -ForegroundColor Yellow
$exePath = "build\bin\GDriveTools.exe"
if (Test-Path $exePath) {
    try {
        Rename-Item -Path $exePath -NewName "GDriveTools.exe.old" -Force -ErrorAction SilentlyContinue
    } catch {}
}

if ($hasNSIS) {
    wails build -platform windows/amd64 -nsis -s @wailsExtraArgs
} else {
    wails build -platform windows/amd64 -s @wailsExtraArgs
}

# Setup adlandirma duzeltmesi
if (Test-Path "build\bin\GDriveTools-amd64-installer.exe") {
    Move-Item -Path "build\bin\GDriveTools-amd64-installer.exe" -Destination "build\bin\GDriveTools-x64-setup.exe" -Force
}

# 5. Dil ve Yapilandirma Dosyalarini Geri Yukle
Write-Host ""
Write-Host "[5/5] Dil ve ayar dosyalari kopyalaniyor..." -ForegroundColor Yellow
$langDest = "build\bin\lang"
New-Item -ItemType Directory -Path $langDest -Force | Out-Null
if (Test-Path "lang") {
    Copy-Item "lang\*.json" $langDest -Force -ErrorAction SilentlyContinue
}

foreach ($f in $configFiles) {
    $bak = Join-Path $backupDir $f
    if (Test-Path $bak) {
        Copy-Item $bak (Join-Path "build\bin" $f) -Force
    }
}
Remove-Item -Recurse -Force $backupDir -ErrorAction SilentlyContinue

Write-Host ""
Write-Host "=====================================================================" -ForegroundColor Green
Write-Host "[OK] Windows Derlemesi Basariyla Tamamlandi!" -ForegroundColor Green
Write-Host "=====================================================================" -ForegroundColor Green
Write-Host " - Tasinabilir EXE : build\bin\GDriveTools.exe" -ForegroundColor White
if (Test-Path "build\bin\GDriveTools-x64-setup.exe") {
    Write-Host " - Setup Installer : build\bin\GDriveTools-x64-setup.exe" -ForegroundColor White
}
Write-Host "=====================================================================" -ForegroundColor Green
