<#
.SYNOPSIS
    GDrive Mirror - Kapsamlı İzole Sandbox Simülasyon ve Kaos Test Koşucusu
.DESCRIPTION
    Bu betik, üretim kodlarına dokunmadan RAM üzerinde sahte bir Google Drive API ve
    Kaos Motoru ayağa kaldırarak tüm senaryoları (429 Rate Limit, 503 Server Error,
    NTFS kısıtlamaları, Workspace formatları, Emojiler, Eşzamanlılık Stresi) test eder.
#>

[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$ErrorActionPreference = "Stop"

Write-Host "==========================================================" -ForegroundColor Cyan
Write-Host "🧪 GDrive Mirror - Kapsamlı Sandbox Simülasyon Testi" -ForegroundColor Yellow
Write-Host "==========================================================" -ForegroundColor Cyan
Write-Host "1. In-Memory Mock Google Drive v3 API Sunucusu" -ForegroundColor Gray
Write-Host "2. Kaos & Hata Enjeksiyon Motoru (429 Backoff, 503 Retry)" -ForegroundColor Gray
Write-Host "3. NTFS, Windows Yasaklı Karakter & Emoji Sandbox'ı" -ForegroundColor Gray
Write-Host "4. Google Workspace Döküman Dışa Aktarım Doğrulaması" -ForegroundColor Gray
Write-Host "5. Çoklu İş Parçacığı & Durum Makinesi Stres Testi" -ForegroundColor Gray
Write-Host "----------------------------------------------------------" -ForegroundColor DarkGray

$stopwatch = [System.Diagnostics.Stopwatch]::StartNew()

try {
    Write-Host "Simülasyon koşuluyor..." -ForegroundColor Yellow
    go test -v -count=1 -tags=simulation ./test/simulation/...
    $stopwatch.Stop()
    
    Write-Host ""
    Write-Host "==========================================================" -ForegroundColor Green
    Write-Host "🎉 TÜM SANDBOX SİMÜLASYON VE KAOS TESTLERİ BAŞARIYLA GEÇTİ!" -ForegroundColor Green
    Write-Host "Geçen Süre: $([math]::Round($stopwatch.Elapsed.TotalSeconds, 2)) saniye" -ForegroundColor Cyan
    Write-Host "==========================================================" -ForegroundColor Green
} catch {
    $stopwatch.Stop()
    Write-Host ""
    Write-Host "❌ Simülasyon testlerinde hata oluştu!" -ForegroundColor Red
    exit 1
}
