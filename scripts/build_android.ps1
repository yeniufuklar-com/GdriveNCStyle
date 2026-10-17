# scripts/build_android.ps1
# GDrive Araclar - Android APK Derleme ve Hazirlama Betigi (Windows PowerShell)

$OutputEncoding = [System.Text.Encoding]::UTF8
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8

Write-Host "==========================================" -ForegroundColor Cyan
Write-Host "   GDrive Araclari - Android Build (APK)  " -ForegroundColor Cyan
Write-Host "==========================================" -ForegroundColor Cyan

$RootDir = Split-Path -Parent $PSScriptRoot
$FrontendDir = Join-Path $RootDir "frontend"
$AndroidDir = Join-Path $FrontendDir "android"
$BinDir = Join-Path $RootDir "build\bin"

if (-not (Test-Path $BinDir)) {
    New-Item -ItemType Directory -Path $BinDir -Force | Out-Null
}

# 1. Frontend Web Varliklarini Derle
Write-Host "`n[1/3] Frontend statik varliklari derleniyor (Vite)..." -ForegroundColor Yellow
Push-Location $FrontendDir
try {
    npm run build
    if ($LASTEXITCODE -ne 0) {
        Write-Error "Frontend derlemesi basarisiz oldu!"
        Pop-Location
        exit 1
    }
} finally {
    Pop-Location
}

# 2. Capacitor Android Senkronizasyonu
Write-Host "`n[2/3] Capacitor Android varliklari senkronize ediliyor (cap sync)..." -ForegroundColor Yellow
Push-Location $FrontendDir
try {
    npx cap sync android
    if ($LASTEXITCODE -ne 0) {
        Write-Error "Capacitor senkronizasyonu basarisiz oldu!"
        Pop-Location
        exit 1
    }
} finally {
    Pop-Location
}

# 3. Android Gradle Derlemesi (APK)
Write-Host "`n[3/3] Android APK derleme kontrolu yapiliyor..." -ForegroundColor Yellow
$GradleBat = Join-Path $AndroidDir "gradlew.bat"

if (Test-Path $GradleBat) {
    if (-not $env:JAVA_HOME) {
        $jbrCandidates = @(
            "C:\Program Files\JetBrains\PyCharm Community Edition 2024.3.2\jbr",
            "C:\Program Files\Android\Android Studio\jbr"
        )
        foreach ($cand in $jbrCandidates) {
            if (Test-Path (Join-Path $cand "bin\java.exe")) {
                $env:JAVA_HOME = $cand
                $env:Path = "$cand\bin;" + $env:Path
                Write-Host "[BILGI] JDK otomatik algilandi: $cand" -ForegroundColor DarkCyan
                break
            }
        }
    }

    $hasJava = Get-Command "java" -ErrorAction SilentlyContinue
    $hasAndroidHome = $env:ANDROID_HOME -or $env:ANDROID_SDK_ROOT

    if ($hasJava -and $hasAndroidHome) {
        Write-Host "Gradle assembleDebug baslatiliyor..." -ForegroundColor Cyan
        Push-Location $AndroidDir
        try {
            .\gradlew.bat assembleDebug
            $ApkSource = Join-Path $AndroidDir "app\build\outputs\apk\debug\app-debug.apk"
            if (Test-Path $ApkSource) {
                $ApkDest = Join-Path $BinDir "GDriveTools-debug.apk"
                Copy-Item -Path $ApkSource -Destination $ApkDest -Force
                Write-Host "`n[BASARILI] Android APK uretildi -> $ApkDest" -ForegroundColor Green
            } else {
                Write-Host "`n[UYARI] Gradle tamamlandi ancak beklenen APK ciktisi bulunamadi." -ForegroundColor Yellow
            }
        } catch {
            Write-Warning "Gradle derleme sirasinda hata olustu: $_"
        } finally {
            Pop-Location
        }
    } else {
        Write-Host "`n[BILGI] Android SDK / JDK 17 dogrudan PATH ortam degiskeninde tanimli degil." -ForegroundColor Magenta
        Write-Host "[TAMAM] Tum web varliklari ve Android projesi basariyla hazirlandi ve esitlendi:" -ForegroundColor Green
        Write-Host "   -> Proje konumu: $AndroidDir" -ForegroundColor Cyan
        Write-Host "[IPUCU] Projeyi Android Studio ile acip tek tikla calistirmak veya APK almak icin:" -ForegroundColor Yellow
        Write-Host "   cd frontend; npx cap open android" -ForegroundColor White
    }
} else {
    Write-Warning "Android Gradle projesi ($AndroidDir) bulunamadi."
}

Write-Host "`nIslem tamamlandi." -ForegroundColor Cyan
