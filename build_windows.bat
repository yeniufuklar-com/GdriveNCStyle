@echo off
chcp 65001 >nul
title GDrive Araçları - Windows Derleyici
echo =====================================================================
echo    GDrive Araçları - Windows Derleme Başlatılıyor...
echo =====================================================================
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0scripts\build_windows.ps1" %*
if %ERRORLEVEL% NEQ 0 (
    echo.
    echo [HATA] Derleme sırasında bir hata oluştu! Hata Kodu: %ERRORLEVEL%
    pause
    exit /b %ERRORLEVEL%
)
echo.
pause
