Unicode true
RequestExecutionLevel admin

####
## GDrive Araçları - Bağımsız Kaldırma Programı (Uninstall.exe)
####

!define INFO_PRODUCTNAME    "GDrive Araçları"
!define INFO_COMPANYNAME    "Yeni Ufuklar Bilgisayar Bilişim Teknolojileri"
!define PRODUCT_EXECUTABLE  "GDriveTools.exe"
!define MSI_UPGRADE_CODE    "{B6C81234-A71B-4C91-9EF3-E2D851F79A11}"

Name "${INFO_PRODUCTNAME} Kaldır"
OutFile "..\..\bin\Uninstall.exe"
SilentInstall silent
AutoCloseWindow true

!ifndef INFO_PRODUCTVERSION
    !define INFO_PRODUCTVERSION "2.0.20"
!endif

VIProductVersion "${INFO_PRODUCTVERSION}.0"
VIFileVersion    "${INFO_PRODUCTVERSION}.0"
VIAddVersionKey "CompanyName"     "${INFO_COMPANYNAME}"
VIAddVersionKey "FileDescription" "${INFO_PRODUCTNAME} Kaldırma Sihirbazı"
VIAddVersionKey "ProductName"     "${INFO_PRODUCTNAME}"
VIAddVersionKey "ProductVersion"  "${INFO_PRODUCTVERSION}"
VIAddVersionKey "FileVersion"     "${INFO_PRODUCTVERSION}"
VIAddVersionKey "LegalCopyright"  "Copyright 2026 ${INFO_COMPANYNAME}"

!include "LogicLib.nsh"

Section
    # Kullanıcıya onay ve ayar koruma seçeneğini sor:
    # IDYES: Ayarlar korunsun (Sadece program kaldırılsın)
    # IDNO:  Ayarlar silinsin (Tam kazıma yapılsın)
    MessageBox MB_YESNO|MB_ICONQUESTION \
        "${INFO_PRODUCTNAME} uygulamasını kaldırmak istediğinizden emin misiniz?$\n$\nMevcut kullanıcı ayarlarınız, hesaplarınız ve favorileriniz korunsun mu?$\n$\n• EVET: Ayarlar, hesaplar, favoriler ve tokenler korunur (Sadece uygulama kaldırılır).$\n• HAYIR: Tüm ayarlar, hesaplar, tokenler ve favori dizinler TAMAMEN silinir (Tam Kazıma)." \
        IDYES keep_settings IDNO clean_all

    clean_all:
        # Tam Kazıma (Full Wipe):
        # 1. Çalışma dizinindeki tüm yapılandırma dosyalarını ve tokenleri sil
        Delete "$EXEDIR\config.json"
        Delete "$EXEDIR\token.json"
        Delete "$EXEDIR\credentials.json"
        Delete "$EXEDIR\accounts.json"
        Delete "$EXEDIR\remote_profiles.json"
        Delete "$EXEDIR\favorites.json"
        Delete "$EXEDIR\.master_key"
        RMDir /r "$EXEDIR\tokens"
        RMDir /r "$EXEDIR\logs"
        RMDir /r "$EXEDIR\backup"

        # 2. WebView2 / LocalStorage / Favori dizinler / Önbellek sil
        RMDir /r "$APPDATA\${PRODUCT_EXECUTABLE}"
        RMDir /r "$LOCALAPPDATA\${PRODUCT_EXECUTABLE}"
        RMDir /r "$APPDATA\GDriveTools"
        RMDir /r "$LOCALAPPDATA\GDriveTools"
        RMDir /r "$APPDATA\GDrive Araçları"
        RMDir /r "$LOCALAPPDATA\GDrive Araçları"

        # 3. MSI paketini kaldır
        ExecWait 'msiexec.exe /x ${MSI_UPGRADE_CODE} /qn'

        # 4. NSIS uninstaller varsa sessizce çalıştır
        ${If} ${FileExists} "$EXEDIR\uninstall.exe"
            ExecWait '"$EXEDIR\uninstall.exe" /S _?=$EXEDIR'
        ${EndIf}

        # 5. Kalan program dosyalarını ve kısayollarını sil
        Delete "$EXEDIR\${PRODUCT_EXECUTABLE}"
        Delete "$EXEDIR\uninstall.exe"
        RMDir /r "$EXEDIR\lang"

        SetShellVarContext all
        Delete "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk"
        Delete "$SMPROGRAMS\GDrive Tools.lnk"
        Delete "$SMPROGRAMS\GDrive Tools Kaldır.lnk"
        Delete "$DESKTOP\${INFO_PRODUCTNAME}.lnk"
        Delete "$DESKTOP\GDrive Tools.lnk"

        SetShellVarContext current
        Delete "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk"
        Delete "$SMPROGRAMS\GDrive Tools.lnk"
        Delete "$SMPROGRAMS\GDrive Tools Kaldır.lnk"
        Delete "$DESKTOP\${INFO_PRODUCTNAME}.lnk"
        Delete "$DESKTOP\GDrive Tools.lnk"

        # 6. Kendini sil ve dizini tamamen kaldır
        Exec 'cmd.exe /c ping 127.0.0.1 -n 2 >nul & del /f /q "$EXEDIR\Uninstall.exe" & del /f /q "$EXEDIR\uninstall.exe" & rmdir /s /q "$EXEDIR"'

        MessageBox MB_OK|MB_ICONINFORMATION "${INFO_PRODUCTNAME} ve tüm kullanıcı verileri başarıyla kaldırıldı."
        Quit

    keep_settings:
        # Ayarlar korunuyor: Sadece program dosyaları kaldırılır
        # 1. MSI paketini kaldır
        ExecWait 'msiexec.exe /x ${MSI_UPGRADE_CODE} /qn'

        # 2. NSIS uninstaller varsa çalıştır
        ${If} ${FileExists} "$EXEDIR\uninstall.exe"
            ExecWait '"$EXEDIR\uninstall.exe" /S _?=$EXEDIR'
        ${EndIf}

        # 3. Program dosyalarını sil
        Delete "$EXEDIR\${PRODUCT_EXECUTABLE}"
        Delete "$EXEDIR\uninstall.exe"
        RMDir /r "$EXEDIR\lang"

        SetShellVarContext all
        Delete "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk"
        Delete "$SMPROGRAMS\GDrive Tools.lnk"
        Delete "$SMPROGRAMS\GDrive Tools Kaldır.lnk"
        Delete "$DESKTOP\${INFO_PRODUCTNAME}.lnk"
        Delete "$DESKTOP\GDrive Tools.lnk"

        SetShellVarContext current
        Delete "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk"
        Delete "$SMPROGRAMS\GDrive Tools.lnk"
        Delete "$SMPROGRAMS\GDrive Tools Kaldır.lnk"
        Delete "$DESKTOP\${INFO_PRODUCTNAME}.lnk"
        Delete "$DESKTOP\GDrive Tools.lnk"

        # 4. Kendini sil (Ayar dosyaları dizinde kalır)
        Exec 'cmd.exe /c ping 127.0.0.1 -n 2 >nul & del /f /q "$EXEDIR\Uninstall.exe" & rmdir "$EXEDIR"'

        MessageBox MB_OK|MB_ICONINFORMATION "${INFO_PRODUCTNAME} kaldırıldı. Mevcut kullanıcı ayarlarınız ve yapılandırmalarınız korundu."
        Quit
SectionEnd
