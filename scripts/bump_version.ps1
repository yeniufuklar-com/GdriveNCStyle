<#
.SYNOPSIS
    Google Drive Senkronize Araci (GDriveMirror) - Surum Artirma Otomasyonu

.DESCRIPTION
    Bu script, verilen yeni SemVer surum numarasini (orn: 1.1.0) projedeki
    tum ilgili dosyalarda (app.go, wails.json, frontend/package.json, main.go)
    tek seferde ve senkronize olarak gunceller.

.EXAMPLE
    .\scripts\bump_version.ps1 1.1.0
#>

param (
    [Parameter(Mandatory = $true, Position = 0)]
    [string]$NewVersion
)

# SemVer Dogrulamasi (X.Y.Z)
if ($NewVersion -notmatch '^\d+\.\d+\.\d+$') {
    Write-Error "Gecersiz surum formati: '$NewVersion'. Lutfen SemVer formatinda girin (orn: 1.0.1, 1.1.0, 2.0.0)."
    exit 1
}

$rootDir = Split-Path -Parent $PSScriptRoot
$utf8NoBom = New-Object System.Text.UTF8Encoding $false

Write-Host "GDriveMirror surumu '$NewVersion' olarak guncelleniyor..." -ForegroundColor Cyan

# 1. app.go guncelleme (const AppVersion = "X.Y.Z")
$appGoPath = Join-Path $rootDir "app.go"
if (Test-Path $appGoPath) {
    $content = [System.IO.File]::ReadAllText($appGoPath, [System.Text.Encoding]::UTF8)
    $content = $content -replace 'const AppVersion = "[^"]+"', "const AppVersion = `"$NewVersion`""
    [System.IO.File]::WriteAllText($appGoPath, $content, $utf8NoBom)
    Write-Host "  app.go guncellendi -> const AppVersion = `"$NewVersion`"" -ForegroundColor Green
} else {
    Write-Warning "app.go bulunamadi: $appGoPath"
}

# 2. wails.json guncelleme
$wailsJsonPath = Join-Path $rootDir "wails.json"
if (Test-Path $wailsJsonPath) {
    $content = [System.IO.File]::ReadAllText($wailsJsonPath, [System.Text.Encoding]::UTF8)
    $content = $content -replace '"productVersion":\s*"[^"]+"', "`"productVersion`": `"$NewVersion`""
    $content = $content -replace '"productName":\s*"Google Drive Senkronize Aracı v[^"]+"', "`"productName`": `"Google Drive Senkronize Aracı v$NewVersion`""
    $content = $content -replace '"comments":\s*"Google Drive Senkronize Aracı v[^"]+"', "`"comments`": `"Google Drive Senkronize Aracı v$NewVersion`""
    [System.IO.File]::WriteAllText($wailsJsonPath, $content, $utf8NoBom)
    Write-Host "  wails.json guncellendi -> productVersion = `"$NewVersion`"" -ForegroundColor Green
} else {
    Write-Warning "wails.json bulunamadi: $wailsJsonPath"
}

# 3. frontend/package.json guncelleme (BOM-suz UTF-8)
$pkgJsonPath = Join-Path $rootDir "frontend\package.json"
if (Test-Path $pkgJsonPath) {
    $content = [System.IO.File]::ReadAllText($pkgJsonPath, [System.Text.Encoding]::UTF8)
    $content = $content -replace '"version":\s*"[^"]+"', "`"version`": `"$NewVersion`""
    [System.IO.File]::WriteAllText($pkgJsonPath, $content, $utf8NoBom)
    Write-Host "  frontend/package.json guncellendi -> version = `"$NewVersion`"" -ForegroundColor Green
} else {
    Write-Warning "frontend/package.json bulunamadi: $pkgJsonPath"
}

# 4. main.go guncelleme
$mainGoPath = Join-Path $rootDir "main.go"
if (Test-Path $mainGoPath) {
    $content = [System.IO.File]::ReadAllText($mainGoPath, [System.Text.Encoding]::UTF8)
    $content = $content -replace 'Title:\s*"Google Drive Senkronize Aracı v[^"]+"', "Title:  `"Google Drive Senkronize Aracı v$NewVersion`""
    [System.IO.File]::WriteAllText($mainGoPath, $content, $utf8NoBom)
    Write-Host "  main.go guncellendi -> Title = `"Google Drive Senkronize Aracı v$NewVersion`"" -ForegroundColor Green
} else {
    Write-Warning "main.go bulunamadi: $mainGoPath"
}

Write-Host "Tum dosyalar basariyla v$NewVersion surumune esitlendi!" -ForegroundColor Cyan
Write-Host "Onerilen sonraki adimlar:" -ForegroundColor Yellow
Write-Host "   1. CHANGELOG.md dosyasina [$NewVersion] basligi altinda degisiklikleri ekleyin."
Write-Host "   2. Testleri calistirin: make test"
Write-Host "   3. Commit olusturun: git commit -am 'chore(release): v$NewVersion'"
Write-Host "   4. Tag olusturun: git tag -a v$NewVersion -m 'Release v$NewVersion'"
