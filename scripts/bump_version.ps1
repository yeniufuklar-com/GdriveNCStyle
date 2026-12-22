<#
.SYNOPSIS
    Google Drive Senkronize Aracı (GDriveMirror) - Akıllı Sürümleme ve Senkronizasyon Betiği

.DESCRIPTION
    Bu script; Conventional Commits (feat, fix, BREAKING CHANGE vb.) analizine göre
    veya manuel parametrelerle (patch, minor, major veya doğrudan 1.2.0) sürümü hesaplar,
    ilgili dosyalarda (app.go, wails.json, frontend/package.json, main.go) ve CHANGELOG.md'de
    senkronize güncellemeleri gerçekleştirir.

.EXAMPLE
    .\scripts\bump_version.ps1 auto
    .\scripts\bump_version.ps1 patch
    .\scripts\bump_version.ps1 minor
    .\scripts\bump_version.ps1 major
    .\scripts\bump_version.ps1 1.2.0
#>

param (
    [Parameter(Position = 0)]
    [string]$Target = "auto"
)

$rootDir = Split-Path -Parent $PSScriptRoot
$utf8NoBom = New-Object System.Text.UTF8Encoding $false

# 1. Mevcut sürümü app.go dosyasından oku
$appGoPath = Join-Path $rootDir "app.go"
if (-not (Test-Path $appGoPath)) {
    Write-Error "app.go dosyası bulunamadı: $appGoPath"
    exit 1
}

$appGoContent = [System.IO.File]::ReadAllText($appGoPath, [System.Text.Encoding]::UTF8)
if ($appGoContent -match 'const AppVersion = "(\d+)\.(\d+)\.(\d+)"') {
    $currentMajor = [int]$matches[1]
    $currentMinor = [int]$matches[2]
    $currentPatch = [int]$matches[3]
    $currentVersion = "$currentMajor.$currentMinor.$currentPatch"
} else {
    Write-Error "app.go içinde geçerli bir 'const AppVersion = `"X.Y.Z`"' bulunamadı."
    exit 1
}

Write-Host "Mevcut Sürüm: v$currentVersion" -ForegroundColor Cyan

# 2. Hedef Sürümü Belirle (Akıllı / Manuel)
$newVersion = ""
$bumpType = ""
$commitsAdded = @()
$commitsFixed = @()
$commitsOther = @()
$commitsBreaking = @()

if ($Target -match '^\d+\.\d+\.\d+$') {
    # Doğrudan tam sürüm verilmiş (Örn: 1.2.0)
    $newVersion = $Target
    $bumpType = "manual ($newVersion)"
} elseif ($Target -eq "major") {
    $newVersion = "$($currentMajor + 1).0.0"
    $bumpType = "manual-major"
} elseif ($Target -eq "minor") {
    $newVersion = "$currentMajor.$($currentMinor + 1).0"
    $bumpType = "manual-minor"
} elseif ($Target -eq "patch") {
    $newVersion = "$currentMajor.$currentMinor.$($currentPatch + 1)"
    $bumpType = "manual-patch"
} elseif ($Target -eq "auto" -or [string]::IsNullOrWhiteSpace($Target)) {
    # Conventional Commits Analizi
    Write-Host "Son commit geçmişi analiz ediliyor (Conventional Commits)..." -ForegroundColor Yellow

    # Son tag'i veya son release commit'ini bul
    $lastRef = ""
    try {
        $lastRef = (git describe --tags --abbrev=0 2>$null)
    } catch {}

    if ([string]::IsNullOrWhiteSpace($lastRef)) {
        try {
            $lastReleaseCommit = (git log --grep="chore(release): bump version" -n 1 --format="%H" 2>$null)
            if (-not [string]::IsNullOrWhiteSpace($lastReleaseCommit)) {
                $lastRef = $lastReleaseCommit.Trim()
            }
        } catch {}
    }

    $commitLogs = @()
    try {
        if (-not [string]::IsNullOrWhiteSpace($lastRef)) {
            Write-Host "Son sürüm/etiket ($lastRef) sonrasındaki commit'ler inceleniyor." -ForegroundColor Gray
            $commitLogs = git log "$lastRef..HEAD" --pretty=format:"%s" 2>$null
        } else {
            Write-Host "İlk sürüm taranıyor." -ForegroundColor Gray
            $commitLogs = git log -n 5 --pretty=format:"%s" 2>$null
        }
    } catch {}

    $hasMajor = $false
    $hasMinor = $false
    $hasPatch = $false

    if ($commitLogs) {
        foreach ($msg in $commitLogs) {
            $msgTrimmed = $msg.Trim()
            if ([string]::IsNullOrWhiteSpace($msgTrimmed)) { continue }

            if ($msgTrimmed -match 'BREAKING[ -]CHANGE' -or $msgTrimmed -match '^[a-z]+(\([^\)]+\))?!:') {
                $hasMajor = $true
                $commitsBreaking += $msgTrimmed
            } elseif ($msgTrimmed -match '^feat(\([^\)]+\))?:') {
                $hasMinor = $true
                $commitsAdded += $msgTrimmed
            } elseif ($msgTrimmed -match '^fix(\([^\)]+\))?:') {
                $hasPatch = $true
                $commitsFixed += $msgTrimmed
            } else {
                $commitsOther += $msgTrimmed
            }
        }
    }

    if ($hasMajor) {
        $newVersion = "$($currentMajor + 1).0.0"
        $bumpType = "auto-major (BREAKING CHANGE tespit edildi)"
    } elseif ($hasMinor) {
        $newVersion = "$currentMajor.$($currentMinor + 1).0"
        $bumpType = "auto-minor (feat: tespit edildi)"
    } else {
        # Varsayılan hata düzeltmesi/yama artışı
        $newVersion = "$currentMajor.$currentMinor.$($currentPatch + 1)"
        $bumpType = "auto-patch (fix/refactor/chore tespiti veya varsayılan)"
    }
} else {
    Write-Error "Geçersiz parametre: '$Target'. Kabul edilenler: auto, patch, minor, major veya X.Y.Z (örn: 1.1.0)"
    exit 1
}

Write-Host "Hesaplanan Yeni Sürüm: v$newVersion [$bumpType]" -ForegroundColor Green

# 3. Dosyaları Güncelle

# A) app.go
$appGoContent = $appGoContent -replace 'const AppVersion = "[^"]+"', "const AppVersion = `"$newVersion`""
[System.IO.File]::WriteAllText($appGoPath, $appGoContent, $utf8NoBom)
Write-Host "  [OK] app.go -> const AppVersion = `"$newVersion`"" -ForegroundColor Green

$trTitle = "Google Drive Senkronize Arac$([char]0x0131) v$newVersion"

$relayMainPath = Join-Path $rootDir "cmd\gdrivetools-relay\main.go"
if (Test-Path $relayMainPath) {
    $relayContent = [System.IO.File]::ReadAllText($relayMainPath, [System.Text.Encoding]::UTF8)
    $relayContent = $relayContent -replace 'const RelayServerVersion = "[^"]+"', "const RelayServerVersion = `"$newVersion`""
    [System.IO.File]::WriteAllText($relayMainPath, $relayContent, $utf8NoBom)
    Write-Host "  [OK] cmd/gdrivetools-relay/main.go -> const RelayServerVersion = `"$newVersion`"" -ForegroundColor Green
}

# B) wails.json
$wailsJsonPath = Join-Path $rootDir "wails.json"
if (Test-Path $wailsJsonPath) {
    $wailsContent = [System.IO.File]::ReadAllText($wailsJsonPath, [System.Text.Encoding]::UTF8)
    $wailsContent = $wailsContent -replace '"productVersion":\s*"[^"]+"', "`"productVersion`": `"$newVersion`""
    $wailsContent = $wailsContent -replace '"productName":\s*"[^"]+"', "`"productName`": `"$trTitle`""
    $wailsContent = $wailsContent -replace '"comments":\s*"[^"]+"', "`"comments`": `"$trTitle`""
    [System.IO.File]::WriteAllText($wailsJsonPath, $wailsContent, $utf8NoBom)
    Write-Host "  [OK] wails.json -> productVersion = `"$newVersion`"" -ForegroundColor Green
}

# C) frontend/package.json
$pkgJsonPath = Join-Path $rootDir "frontend\package.json"
if (Test-Path $pkgJsonPath) {
    $pkgContent = [System.IO.File]::ReadAllText($pkgJsonPath, [System.Text.Encoding]::UTF8)
    $pkgContent = $pkgContent -replace '"version":\s*"[^"]+"', "`"version`": `"$newVersion`""
    [System.IO.File]::WriteAllText($pkgJsonPath, $pkgContent, $utf8NoBom)
    Write-Host "  [OK] frontend/package.json -> version = `"$newVersion`"" -ForegroundColor Green
}

# D) frontend/src/modules/state.js
$stateJsPath = Join-Path $rootDir "frontend\src\modules\state.js"
if (Test-Path $stateJsPath) {
    $stateContent = [System.IO.File]::ReadAllText($stateJsPath, [System.Text.Encoding]::UTF8)
    $stateContent = $stateContent -replace "export const APP_VERSION = '[^']+';", "export const APP_VERSION = '$newVersion';"
    [System.IO.File]::WriteAllText($stateJsPath, $stateContent, $utf8NoBom)
    Write-Host "  [OK] frontend/src/modules/state.js -> APP_VERSION = '$newVersion'" -ForegroundColor Green
}

# E) frontend/index.html
$indexHtmlPath = Join-Path $rootDir "frontend\index.html"
if (Test-Path $indexHtmlPath) {
    $indexContent = [System.IO.File]::ReadAllText($indexHtmlPath, [System.Text.Encoding]::UTF8)
    $indexContent = $indexContent -replace '<title>[^<]+</title>', "<title>$trTitle</title>"
    $indexContent = $indexContent -replace '<h1\s+data-i18n="app_title">[^<]+</h1>', "<h1 data-i18n=`"app_title`">$trTitle</h1>"
    [System.IO.File]::WriteAllText($indexHtmlPath, $indexContent, $utf8NoBom)
    Write-Host "  [OK] frontend/index.html -> v$newVersion" -ForegroundColor Green
}

# F) main.go
$mainGoPath = Join-Path $rootDir "main.go"
if (Test-Path $mainGoPath) {
    $mainContent = [System.IO.File]::ReadAllText($mainGoPath, [System.Text.Encoding]::UTF8)
    $mainContent = $mainContent -replace 'Title:\s*"[^"]+"', "Title:  `"$trTitle`""
    [System.IO.File]::WriteAllText($mainGoPath, $mainContent, $utf8NoBom)
    Write-Host "  [OK] main.go -> Title = `"$trTitle`"" -ForegroundColor Green
}

# E) CHANGELOG.md Güncellemesi
$changelogPath = Join-Path $rootDir "CHANGELOG.md"
if (Test-Path $changelogPath) {
    $clContent = [System.IO.File]::ReadAllText($changelogPath, [System.Text.Encoding]::UTF8)
    $today = (Get-Date).ToString("yyyy-MM-dd")
    $headerMarker = "## [Unreleased]"
    
    if (-not $clContent.Contains("## [$newVersion]")) {
        $newSection = @"
## [$newVersion] - $today
"@
        if ($commitsBreaking.Count -gt 0) {
            $newSection += "`n### Breaking Changes`n"
            foreach ($c in $commitsBreaking) { $newSection += "- $c`n" }
        }
        if ($commitsAdded.Count -gt 0) {
            $newSection += "`n### Added`n"
            foreach ($c in $commitsAdded) { $newSection += "- $c`n" }
        }
        if ($commitsFixed.Count -gt 0) {
            $newSection += "`n### Fixed`n"
            foreach ($c in $commitsFixed) { $newSection += "- $c`n" }
        }
        if ($commitsOther.Count -gt 0 -and ($commitsAdded.Count -eq 0 -and $commitsFixed.Count -eq 0)) {
            $newSection += "`n### Changed`n"
            foreach ($c in $commitsOther) { $newSection += "- $c`n" }
        }
        if ($commitsBreaking.Count -eq 0 -and $commitsAdded.Count -eq 0 -and $commitsFixed.Count -eq 0 -and $commitsOther.Count -eq 0) {
            $newSection += "`n### Changed`n- Release v$newVersion.`n"
        }

        if ($clContent.Contains($headerMarker)) {
            $clContent = $clContent.Replace($headerMarker, "$headerMarker`n`n$newSection")
        } else {
            $clContent = "$clContent`n`n$newSection"
        }

        [System.IO.File]::WriteAllText($changelogPath, $clContent, $utf8NoBom)
        Write-Host "  [OK] CHANGELOG.md -> ## [$newVersion] bölümü eklendi." -ForegroundColor Green
    }
}

Write-Host ""
Write-Host "🎉 GDriveMirror başarıyla v$newVersion sürümüne yükseltildi!" -ForegroundColor Cyan
