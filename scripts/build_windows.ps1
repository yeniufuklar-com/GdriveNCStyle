<#
.SYNOPSIS
    GDrive Araçları & NCommander - Windows Derleme ve Paketleme Betiği
.DESCRIPTION
    Bu script, Windows ortamında Frontend (Vite), Wails EXE ve NSIS Setup Installer
    dosyalarını otomatik olarak derler ve build\bin dizininde hazırlar.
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

Write-Host "=====================================================================" -ForegroundColor Cyan
Write-Host "   GDrive Araçları - Windows Derleme Scripti (PowerShell)            " -ForegroundColor Cyan
Write-Host "=====================================================================" -ForegroundColor Cyan

# 1. Gereksinim Kontrolleri
Write-Host "`n[1/5] Geliştirme araçları kontrol ediliyor..." -ForegroundColor Yellow

if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    Write-Error "Go derleyicisi bulunamadı! Lütfen Go yükleyin: https://go.dev/dl/"
}

if (-not (Get-Command node -ErrorAction SilentlyContinue)) {
    Write-Error "Node.js bulunamadı! Lütfen Node.js yükleyin: https://nodejs.org/"
}

if (-not (Get-Command wails -ErrorAction SilentlyContinue)) {
    Write-Host "Wails CLI doğrudan PATH üzerinde bulunamadı. Go bin kontrol ediliyor..." -ForegroundColor Yellow
    $goBin = Join-Path (go env GOPATH) "bin"
    if (Test-Path (Join-Path $goBin "wails.exe")) {
        $env:PATH = "$goBin;$env:PATH"
    } else {
        Write-Host "Wails CLI otomatik yükleniyor..." -ForegroundColor Cyan
        go install github.com/wailsapp/wails/v2/cmd/wails@latest
        $env:PATH = "$goBin;$env:PATH"
    }
}

# NSIS kontrolü
$hasNSIS = $false
if (-not $NoSetup) {
    if (Get-Command makensis -ErrorAction SilentlyContinue) {
        $hasNSIS = $true
    } elseif (Test-Path "${env:ProgramFiles(x86)}\NSIS\makensis.exe") {
        $env:PATH = "${env:ProgramFiles(x86)}\NSIS;$env:PATH"
        $hasNSIS = $true
    } elseif (Test-Path "$env:ProgramFiles\NSIS\makensis.exe") {
        $env:PATH = "$env:ProgramFiles\NSIS;$env:PATH"
        $hasNSIS = $true
    }
    if ($hasNSIS) {
        Write-Host "✓ NSIS bulundu. Kurulum dosyası (Setup Installer) üretilecek." -ForegroundColor Green
    } else {
        Write-Host "! NSIS bulunamadı. Yalnızca taşınabilir GDriveTools.exe üretilecek." -ForegroundColor DarkYellow
        Write-Host "  (Setup dosyası üretmek için: https://nsis.sourceforge.io veya choco install nsis)" -ForegroundColor Gray
    }
}

# 2. Mevcut Yapılandırma Dosyalarını Yedekle
Write-Host "`n[2/5] Kullanıcı ayarları güvenceye alınıyor..." -ForegroundColor Yellow
$backupDir = [System.IO.Path]::Combine([System.IO.Path]::GetTempPath(), [System.IO.Path]::GetRandomFileName())
New-Item -ItemType Directory -Path $backupDir -Force | Out-Null
$configFiles = @("config.json", "token.json", "credentials.json", "remote_profiles.json", "favorites.json", "accounts.json")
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
    Write-Host "`n[3/5] Frontend derleniyor (Vite Production Build)..." -ForegroundColor Yellow
    Set-Location (Join-Path $ProjectRoot "frontend")
    if (-not (Test-Path "node_modules")) {
        Write-Host "node_modules bulunamadı, bağımlılıklar yükleniyor (npm install)..." -ForegroundColor Cyan
        npm install
    }
    npm run build
    Set-Location $ProjectRoot
}

# 4. Wails Derlemesi
Write-Host "`n[4/5] Windows Binary derleniyor..." -ForegroundColor Yellow
$exePath = "build\bin\GDriveTools.exe"
if (Test-Path $exePath) {
    try {
        Rename-Item -Path $exePath -NewName "GDriveTools.exe~" -Force -ErrorAction SilentlyContinue
    } catch {}
}

if ($hasNSIS) {
    wails build -platform windows/amd64 -nsis
} else {
    wails build -platform windows/amd64
}

# Setup adlandırma düzeltmesi
if (Test-Path "build\bin\GDriveTools-amd64-installer.exe") {
    Move-Item -Path "build\bin\GDriveTools-amd64-installer.exe" -Destination "build\bin\GDriveTools-x64-setup.exe" -Force
}

# 5. Dil ve Yapılandırma Dosyalarını Geri Yükle
Write-Host "`n[5/5] Dil ve ayar dosyaları kopyalanıyor..." -ForegroundColor Yellow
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

Write-Host "`n=====================================================================" -ForegroundColor Green
Write-Host "🎉 Windows Derlemesi Başarıyla Tamamlandı!" -ForegroundColor Green
Write-Host "=====================================================================" -ForegroundColor Green
Write-Host " - Taşınabilir EXE : build\bin\GDriveTools.exe" -ForegroundColor White
if (Test-Path "build\bin\GDriveTools-x64-setup.exe") {
    Write-Host " - Setup Installer : build\bin\GDriveTools-x64-setup.exe" -ForegroundColor White
}
Write-Host "=====================================================================" -ForegroundColor Green
