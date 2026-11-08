Unicode true

####
## GDrive Araçları - Windows NSIS Setup Script
####

!define INFO_PROJECTNAME    "GDriveTools"
!define INFO_COMPANYNAME    "Yeni Ufuklar Bilgisayar Bilişim Teknolojileri"
!define INFO_PRODUCTNAME    "GDrive Araçları"
!define PRODUCT_EXECUTABLE  "GDriveTools.exe"
!define UNINST_KEY_NAME     "YeniUfuklarGDriveTools"
!define REQUEST_EXECUTION_LEVEL "admin"

# Yol Güvenliği (Wine / Linux POSIX Mutlak Yol Uyumluluğu):
# Eğer Wails tarafından geçilen ARG_WAILS_AMD64_BINARY yolu mevcut değilse (Wine Z: sürücüsü veya göreli yol uyuşmazlığı)
# Doğrudan göreli yola (..\..\bin\${PRODUCT_EXECUTABLE}) geç:
!ifdef ARG_WAILS_AMD64_BINARY
    !if /FileExists "${ARG_WAILS_AMD64_BINARY}"
        # Yol doğrudan bulundu
    !else
        !undef ARG_WAILS_AMD64_BINARY
        !define ARG_WAILS_AMD64_BINARY "..\..\bin\${PRODUCT_EXECUTABLE}"
    !endif
!endif

!include "wails_tools.nsh"

# Sürüm bilgileri
VIProductVersion "${INFO_PRODUCTVERSION}.0"
VIFileVersion    "${INFO_PRODUCTVERSION}.0"

VIAddVersionKey "CompanyName"     "${INFO_COMPANYNAME}"
VIAddVersionKey "FileDescription" "${INFO_PRODUCTNAME} Kurulum Sihirbazı"
VIAddVersionKey "ProductVersion"  "${INFO_PRODUCTVERSION}"
VIAddVersionKey "FileVersion"     "${INFO_PRODUCTVERSION}"
VIAddVersionKey "LegalCopyright"  "${INFO_COPYRIGHT}"
VIAddVersionKey "ProductName"     "${INFO_PRODUCTNAME}"

ManifestDPIAware true

!include "LogicLib.nsh"
!include "MUI2.nsh"

!define MUI_ICON "..\icon.ico"
!define MUI_UNICON "..\icon.ico"
!define MUI_FINISHPAGE_NOAUTOCLOSE
!define MUI_ABORTWARNING
!define MUI_FINISHPAGE_RUN "$INSTDIR\${PRODUCT_EXECUTABLE}"
!define MUI_FINISHPAGE_SHOWREADME ""
!define MUI_FINISHPAGE_SHOWREADME_TEXT "$(DESC_CreateDesktopShortcut)"
!define MUI_FINISHPAGE_SHOWREADME_FUNCTION "CreateDesktopShortcut"

# Kurulum Sayfaları
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH

# Kaldırma Sayfaları
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

# Çoklu Dil Desteği - Varsayılan İngilizce (English)
!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "Turkish"
!insertmacro MUI_LANGUAGE "German"
!insertmacro MUI_LANGUAGE "Spanish"
!insertmacro MUI_LANGUAGE "French"
!insertmacro MUI_LANGUAGE "Russian"
!insertmacro MUI_LANGUAGE "Arabic"
!insertmacro MUI_LANGUAGE "Greek"
!insertmacro MUI_LANGUAGE "Farsi"

# Masaüstü Kısayolu Onay Kutusu Dil Çevirileri
LangString DESC_CreateDesktopShortcut 1033 "Create Desktop Shortcut"
LangString DESC_CreateDesktopShortcut 1055 "Masaüstüne kısayol oluştur"
LangString DESC_CreateDesktopShortcut 1031 "Desktop-Verknüpfung erstellen"
LangString DESC_CreateDesktopShortcut 1034 "Crear acceso directo en el escritorio"
LangString DESC_CreateDesktopShortcut 1036 "Créer un raccourci sur le bureau"
LangString DESC_CreateDesktopShortcut 1049 "Создать ярлык на рабочем столе"
LangString DESC_CreateDesktopShortcut 1025 "إنشاء اختصار على سطح المكتب"
LangString DESC_CreateDesktopShortcut 1032 "Δημιουργία συντόμευσης στην επιφάνεια εργασίας"
LangString DESC_CreateDesktopShortcut 1065 "ایجاد میانبر در دسکتاپ"

Name "${INFO_PRODUCTNAME}"
OutFile "..\..\bin\${INFO_PROJECTNAME}-x64-setup.exe"

# Kurulum Dizini: Versiyon numarasız temiz Program Files dizini
InstallDir "$PROGRAMFILES64\GDriveTools"

# Önceden bir kurulum varsa kayıt defterinden otomatik oku ve orayı güncelle
InstallDirRegKey HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${UNINST_KEY_NAME}" "InstallLocation"

ShowInstDetails show

Function .onInit
    # Kurulum başında dil seçim penceresini göster (Varsayılan English seçili)
    !insertmacro MUI_LANGDLL_DISPLAY

    # Güncelleme Kontrolü: Önceden kuruluysa kullanıcı dizinini koru
    ReadRegStr $0 HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${UNINST_KEY_NAME}" "InstallLocation"
    ${If} $0 != ""
        StrCpy $INSTDIR $0
    ${EndIf}
FunctionEnd

Section
    !insertmacro wails.setShellContext
    !insertmacro wails.webview2runtime

    SetOutPath $INSTDIR

    # Program binary dosyası (.exe)
    !insertmacro wails.files

    # Dil dosyaları (lang/*.json)
    SetOutPath "$INSTDIR\lang"
    File /r "..\..\..\lang\*.*"

    SetOutPath $INSTDIR

    # Başlat Menüsü Kısayolu (Masaüstü kısayolu son ekrandaki onay tiki seçiliyse oluşturulur)
    CreateShortcut "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}"

    !insertmacro wails.associateFiles
    !insertmacro wails.associateCustomProtocols
    !insertmacro wails.writeUninstaller

    # Başlat Menüsü kaldırma kısayolu
    CreateShortcut "$SMPROGRAMS\${INFO_PRODUCTNAME} Kaldır.lnk" "$INSTDIR\uninstall.exe"

    # InstallLocation değerini kayıt defterine yaz (Gelecek güncellemeler otomatik bulsun)
    SetRegView 64
    WriteRegStr HKLM "${UNINST_KEY}" "InstallLocation" "$INSTDIR"

    # Kullanıcıların ayar, hesap, token ve log dosyalarını kaydedebilmesi için klasöre yazma izni ver:
    # (*S-1-5-32-545: Tüm dillerde standart 'Users' grubunun SID karşılığıdır)
    ExecWait 'icacls "$INSTDIR" /grant *S-1-5-32-545:(OI)(CI)M /T'
SectionEnd

Section "uninstall"
    !insertmacro wails.setShellContext

    # Kullanıcıya ayarların korunup korunmayacağını sor:
    # Evet: Ayarlar, hesaplar, favoriler ve tokenler korunur (sadece uygulama silinir)
    # Hayır: Tam kazıma (tüm ayarlar, tokenler, hesaplar ve favoriler silinir)
    MessageBox MB_YESNO|MB_ICONQUESTION \
        "GDrive Araçları uygulamasını kaldırmak istediğinizden emin misiniz?$\n$\nMevcut kullanıcı ayarlarınız, hesaplarınız ve favorileriniz korunsun mu?$\n$\n• EVET: Ayarlar, hesaplar, favoriler ve tokenler korunur (Sadece uygulama kaldırılır).$\n• HAYIR: Tüm ayarlar, hesaplar, tokenler ve favori dizinler TAMAMEN silinir (Tam Kazıma)." \
        IDYES keep_settings IDNO clean_all

    clean_all:
        # Tam Kazıma (Full Wipe):
        # 1. Program dizinindeki ayar, token ve veri dosyalarını sil
        Delete "$INSTDIR\config.json"
        Delete "$INSTDIR\token.json"
        Delete "$INSTDIR\credentials.json"
        Delete "$INSTDIR\accounts.json"
        Delete "$INSTDIR\remote_profiles.json"
        Delete "$INSTDIR\favorites.json"
        Delete "$INSTDIR\.master_key"
        RMDir /r "$INSTDIR\tokens"
        RMDir /r "$INSTDIR\logs"
        RMDir /r "$INSTDIR\backup"

        # 2. WebView2 / LocalStorage / Favori dizinler / Önbellek sil
        RMDir /r "$APPDATA\${PRODUCT_EXECUTABLE}"
        RMDir /r "$LOCALAPPDATA\${PRODUCT_EXECUTABLE}"
        RMDir /r "$APPDATA\GDriveTools"
        RMDir /r "$LOCALAPPDATA\GDriveTools"
        RMDir /r "$APPDATA\GDrive Araçları"
        RMDir /r "$LOCALAPPDATA\GDrive Araçları"

        Goto remove_core_files

    keep_settings:
        # Ayarlar korunuyor, ayar ve veri dosyalarına dokunulmaz.
        Goto remove_core_files

    remove_core_files:
        # Temel program dosyalarını ve dilleri sil
        Delete "$INSTDIR\${PRODUCT_EXECUTABLE}"
        Delete "$INSTDIR\uninstall.exe"
        Delete "$INSTDIR\Uninstall.exe"
        RMDir /r "$INSTDIR\lang"

        # Kısayolları sil
        Delete "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk"
        Delete "$SMPROGRAMS\GDrive Tools.lnk"
        Delete "$DESKTOP\${INFO_PRODUCTNAME}.lnk"
        Delete "$DESKTOP\GDrive Tools.lnk"

        !insertmacro wails.unassociateFiles
        !insertmacro wails.unassociateCustomProtocols
        !insertmacro wails.deleteUninstaller

        # Eğer 'Hayır' seçildiyse veya dizin tamamen boşaldıysa dizini de kaldır
        RMDir "$INSTDIR"
SectionEnd

Function CreateDesktopShortcut
    CreateShortCut "$DESKTOP\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}"
FunctionEnd
