@echo off
chcp 65001 >nul
setlocal EnableDelayedExpansion

echo =====================================================================
echo    GDrive Araçları - Full Dağıtım Derleme Betiği (Windows / Batch)
echo =====================================================================
echo.

set ROOT_DIR=%~dp0
cd /d "%ROOT_DIR%"

REM 1. Frontend Derlemesi
echo [1/4] Frontend Derleniyor (Vite Production Build)...
cd frontend
call npm run build
if %ERRORLEVEL% neq 0 (
    echo [HATA] Frontend derlemesi başarısız oldu!
    cd ..
    pause
    exit /b %ERRORLEVEL%
)
cd ..

REM 2. Windows EXE ve NSIS Setup Derlemesi
echo.
echo [2/4] Windows Binary (GDriveTools.exe) ve Setup Derleniyor...
REM NSIS makensis PATH tespiti
if exist "%ProgramFiles(x86)%\NSIS\makensis.exe" set "PATH=%ProgramFiles(x86)%\NSIS;%PATH%"
if exist "%ProgramFiles%\NSIS\makensis.exe" set "PATH=%ProgramFiles%\NSIS;%PATH%"
where makensis >nul 2>&1
if %ERRORLEVEL% equ 0 (
    wails build -platform windows/amd64 -tags native_webview2loader -nsis
    makensis build\windows\installer\build_uninstaller.nsi
) else (
    echo [UYARI] makensis bulunamadı, sadece taşınabilir exe derleniyor...
    wails build -platform windows/amd64 -tags native_webview2loader
)

REM İsim düzeltmesi: GDriveTools-amd64-installer.exe -> GDriveTools-x64-setup.exe
if exist "build\bin\GDriveTools-amd64-installer.exe" (
    move /Y "build\bin\GDriveTools-amd64-installer.exe" "build\bin\GDriveTools-x64-setup.exe" >nul
)

REM 3. Dil Dosyaları
echo.
echo [3/4] Dil Dosyaları Güvenceye Alınıyor...
if not exist "build\bin\lang" mkdir "build\bin\lang"
copy /Y lang\*.json "build\bin\lang\" >nul

REM 4. Windows Portable Dizin
echo.
echo [4/4] Windows Portable (Taşınabilir) Dizin Hazırlanıyor...
set PORTABLE_DIR=build\bin\GDriveTools-portable-windows-amd64
if exist "%PORTABLE_DIR%" rmdir /S /Q "%PORTABLE_DIR%"
mkdir "%PORTABLE_DIR%"
mkdir "%PORTABLE_DIR%\lang"
copy /Y "build\bin\GDriveTools.exe" "%PORTABLE_DIR%\" >nul
copy /Y "lang\*.json" "%PORTABLE_DIR%\lang\" >nul
if exist "credentials.json.example" copy /Y "credentials.json.example" "%PORTABLE_DIR%\" >nul

echo.
echo =====================================================================
echo ✨ Windows derleme işlemi başarıyla tamamlandı!
echo  - Taşınabilir EXE:  build\bin\GDriveTools.exe
echo  - Setup Kurulum:    build\bin\GDriveTools-x64-setup.exe
echo  - Portable Klasör:  build\bin\GDriveTools-portable-windows-amd64\
echo =====================================================================
pause
