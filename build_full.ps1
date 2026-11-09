# GDrive Araçları - Full Dağıtım Derleme Betiği (Windows / PowerShell)
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8

Write-Host "=====================================================================" -ForegroundColor Cyan
Write-Host "   GDrive Araçları - Full Dağıtım Derleme Betiği (Windows / PowerShell)" -ForegroundColor Cyan
Write-Host "=====================================================================" -ForegroundColor Cyan
Write-Host ""

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $ScriptDir

# 1. Frontend Derlemesi
Write-Host "[1/4] Frontend Derleniyor (Vite Production Build)..." -ForegroundColor Yellow
Set-Location "frontend"
npm run build
if ($LASTEXITCODE -ne 0) {
    Write-Host "[HATA] Frontend derlemesi başarısız oldu!" -ForegroundColor Red
    Set-Location $ScriptDir
    pause
    exit $LASTEXITCODE
}
Set-Location $ScriptDir

# 2. Windows EXE ve NSIS Setup Derlemesi
Write-Host ""
Write-Host "[2/4] Windows Binary (GDriveTools.exe) ve Setup Derleniyor..." -ForegroundColor Yellow
# NSIS makensis PATH tespiti
$pfX86 = [Environment]::GetEnvironmentVariable("ProgramFiles(x86)")
$pf = [Environment]::GetEnvironmentVariable("ProgramFiles")
if (-not (Get-Command makensis -ErrorAction SilentlyContinue)) {
    if ($pfX86 -and (Test-Path (Join-Path $pfX86 "NSIS\makensis.exe"))) { $env:PATH = "$pfX86\NSIS;$env:PATH" }
    elseif ($pf -and (Test-Path (Join-Path $pf "NSIS\makensis.exe"))) { $env:PATH = "$pf\NSIS;$env:PATH" }
}
$hasMakensis = Get-Command makensis -ErrorAction SilentlyContinue
if ($hasMakensis) {
    wails build -platform windows/amd64 -tags native_webview2loader -nsis
    & makensis build\windows\installer\build_uninstaller.nsi
} else {
    Write-Host "[UYARI] makensis bulunamadı, sadece taşınabilir exe derleniyor..." -ForegroundColor Yellow
    wails build -platform windows/amd64 -tags native_webview2loader
}

# İsim düzeltmesi: GDriveTools-amd64-installer.exe -> GDriveTools-x64-setup.exe
if (Test-Path "build\bin\GDriveTools-amd64-installer.exe") {
    Move-Item -Path "build\bin\GDriveTools-amd64-installer.exe" -Destination "build\bin\GDriveTools-x64-setup.exe" -Force
}

# 3. Dil Dosyaları
Write-Host ""
Write-Host "[3/4] Dil Dosyaları Güvenceye Alınıyor..." -ForegroundColor Yellow
if (-not (Test-Path "build\bin\lang")) {
    New-Item -ItemType Directory -Path "build\bin\lang" -Force | Out-Null
}
Copy-Item -Path "lang\*.json" -Destination "build\bin\lang\" -Force

# 4. Windows Portable Dizin
Write-Host ""
Write-Host "[4/4] Windows Portable (Taşınabilir) Dizin Hazırlanıyor..." -ForegroundColor Yellow
$PortableDir = "build\bin\GDriveTools-portable-windows-amd64"
if (Test-Path $PortableDir) {
    Remove-Item -Path $PortableDir -Recurse -Force
}
New-Item -ItemType Directory -Path "$PortableDir\lang" -Force | Out-Null
Copy-Item -Path "build\bin\GDriveTools.exe" -Destination "$PortableDir\" -Force
Copy-Item -Path "lang\*.json" -Destination "$PortableDir\lang\" -Force
if (Test-Path "credentials.json.example") {
    Copy-Item -Path "credentials.json.example" -Destination "$PortableDir\" -Force
}

Write-Host ""
Write-Host "=====================================================================" -ForegroundColor Green
Write-Host "✨ Windows derleme işlemi başarıyla tamamlandı!" -ForegroundColor Green
Write-Host "  - Taşınabilir EXE:  build\bin\GDriveTools.exe"
Write-Host "  - Setup Kurulum:    build\bin\GDriveTools-x64-setup.exe"
Write-Host "  - Portable Klasör:  $PortableDir"
Write-Host "=====================================================================" -ForegroundColor Green
