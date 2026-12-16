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
# "Çalıştır" kutusu uygulamayı YÖNETİCİ OLMADAN başlatır (LaunchAppAsUser):
# kurulum yönetici olarak çalışır; doğrudan başlatılan uygulama da yükseltilmiş
# olur ve kullanıcı verisini taşıyamaz (uygulama bu durumda taşımayı atlar).
!define MUI_FINISHPAGE_RUN
!define MUI_FINISHPAGE_RUN_FUNCTION LaunchAppAsUser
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

# 1 = $INSTDIR is this app's own folder: it did not exist before this
# install, or it holds GDriveTools.exe, or it equals the InstallLocation our
# uninstall key recorded. (uninstall.exe proves nothing: every NSIS app has
# one.) Only then are folder ACLs touched (both branches). Set at the start
# of the install section.
Var InstDirOurs
# 1 = the uninstaller runs in this app's own folder (not a root/system
# folder, GDriveTools.exe present): only then are generic names (logs,
# backup, lang, tokens, config.json ...) deleted from $INSTDIR.
Var UninstDirOurs
# 1 = kurulum/güncelleme başlangıcında paylaşım servisi çalışıyordu (bitişte yeniden başlatılır).
Var ShareServiceWasRunning

# Directory page: the "Next" button stays disabled for a forbidden folder
# (drive/volume root, Program Files itself, Windows/system/user folders).
Function .onVerifyInstDir
    Call ClassifyInstDir
    ${If} $R0 == 2
        Abort
    ${EndIf}
FunctionEnd

# ---------------------------------------------------------------------------
# Eski MSI ("GDrive Tools") kurulumlarının temizliği
#
# MSI paketi aynı klasöre ($PROGRAMFILES64\GDriveTools) ayrı bir ürün olarak
# kuruluyordu ve ikonsuz "advertised" kısayollar bırakıyordu. Windows aynı
# exe'yi gösteren bu kısayolları görev çubuğu/Başlat ikonu için kullandığından
# uygulama boş sayfa ikonuyla görünüyordu. Ayrıca bu kısayollar tıklandığında
# Windows Installer "onarım" yapıp güncel exe'yi eski sürümle ezebiliyordu.
# ---------------------------------------------------------------------------
!define LEGACY_MSI_UPGRADE_CODE "{B6C81234-A71B-4C91-9EF3-E2D851F79A11}"
!define LEGACY_MSI_DISPLAYNAME  "GDrive Tools"
!define UNINSTALL_ROOT_KEY      "Software\Microsoft\Windows\CurrentVersion\Uninstall"

# $R0 = MSI ürün kodu ({GUID}). Çıkış kodu $R1'e yazılır.
Function RemoveLegacyMsiProduct
    DetailPrint "Eski MSI kurulumu kaldırılıyor: $R0"
    ExecWait '"$SYSDIR\msiexec.exe" /x $R0 /qn /norestart' $R1
    DetailPrint "msiexec çıkış kodu: $R1"
FunctionEnd

# Uninstall anahtarında DisplayName="GDrive Tools" olan MSI kayıtlarını bulur ve kaldırır.
!macro RemoveLegacyMsiByRegistry ROOT
    StrCpy $R4 0
    StrCpy $R5 0
    ${Do}
        EnumRegKey $R0 ${ROOT} "${UNINSTALL_ROOT_KEY}" $R4
        ${If} $R0 == ""
            ${ExitDo}
        ${EndIf}
        IntOp $R4 $R4 + 1
        StrCpy $R6 $R0 1
        ${If} $R6 == "{"
            ReadRegStr $R7 ${ROOT} "${UNINSTALL_ROOT_KEY}\$R0" "DisplayName"
            ReadRegDWORD $R8 ${ROOT} "${UNINSTALL_ROOT_KEY}\$R0" "WindowsInstaller"
            ${If} $R7 == "${LEGACY_MSI_DISPLAYNAME}"
            ${AndIf} $R8 == 1
                Call RemoveLegacyMsiProduct
                IntOp $R5 $R5 + 1
                ${If} $R5 >= 10
                    ${ExitDo}
                ${EndIf}
                # Başarılı kaldırmada anahtar silinir; numaralandırmayı baştan başlat.
                ${If} $R1 == 0
                    StrCpy $R4 0
                ${EndIf}
            ${EndIf}
        ${EndIf}
    ${Loop}
!macroend

Function RemoveLegacyMsiInstalls
    # 1) Yükseltme koduna göre (tüm sürümler, makine ve kullanıcı kapsamı)
    StrCpy $R5 0
    StrCpy $R9 ""
    ${Do}
        StrCpy $R0 ""
        System::Call 'msi::MsiEnumRelatedProductsW(w "${LEGACY_MSI_UPGRADE_CODE}", i 0, i 0, w .R0) i .R3'
        ${If} $R3 != 0
        ${OrIf} $R0 == ""
        ${OrIf} $R0 == $R9
            ${ExitDo}
        ${EndIf}
        StrCpy $R9 $R0
        Call RemoveLegacyMsiProduct
        IntOp $R5 $R5 + 1
        ${If} $R5 >= 10
            ${ExitDo}
        ${EndIf}
    ${Loop}

    # 2) Yedek: kayıt defterindeki "GDrive Tools" MSI kayıtları
    SetRegView 64
    !insertmacro RemoveLegacyMsiByRegistry HKLM
    SetRegView 32
    !insertmacro RemoveLegacyMsiByRegistry HKLM
    !insertmacro RemoveLegacyMsiByRegistry HKCU
FunctionEnd

# MSI'ın ve Türkçe karakter düzeltmesinden önceki NSIS sürümlerinin bıraktığı kısayolları siler.
# (Bozuk adlar: UTF-8 "GDrive Araçları" metninin ANSI olarak yazılmış hali.)
!macro DeleteLegacyShortcuts
    Delete "$SMPROGRAMS\GDrive Tools.lnk"
    Delete "$SMPROGRAMS\GDrive Tools Kaldir.lnk"
    Delete "$DESKTOP\GDrive Tools.lnk"
    Delete "$SMPROGRAMS\GDrive AraÃ§larÄ±.lnk"
    Delete "$SMPROGRAMS\GDrive AraÃ§larÄ± KaldÄ±r.lnk"
    Delete "$DESKTOP\GDrive AraÃ§larÄ±.lnk"
!macroend

# ---------------------------------------------------------------------------
# Eski veri öğeleri (v2.0 – v2.7.0 verisini exe'nin yanında, $INSTDIR içinde
# tutuyordu). Liste pkg/datamigrate.Items ile aynıdır; logs\ ve backup\
# taşınmaz, yalnızca kaldırmada silinir.
# ---------------------------------------------------------------------------

# Bulunan eski veri öğesine Users:(M) verir (yalnızca o öğe; /T bir klasörün
# mevcut içeriğini de kapsar). Kullanıcı düzeyinde çalışan uygulama ilk
# açılışta öğeyi okuyup kendi %LOCALAPPDATA%\GDriveTools klasörüne taşır ve
# doğruladıktan sonra buradan siler; bunun için silme (DELETE) hakkı gerekir.
!macro GrantLegacyDataItem NAME
    ${If} ${FileExists} "$INSTDIR\${NAME}"
    ${OrIf} ${FileExists} "$INSTDIR\${NAME}\*.*"
        DetailPrint "Eski veri öğesine taşıma izni veriliyor: ${NAME}"
        ExecWait 'icacls "$INSTDIR\${NAME}" /grant *S-1-5-32-545:(M) /T /C /Q'
    ${EndIf}
!macroend

!macro GrantLegacyDataItems
    !insertmacro GrantLegacyDataItem "config.json"
    !insertmacro GrantLegacyDataItem "accounts.json"
    !insertmacro GrantLegacyDataItem "credentials.json"
    !insertmacro GrantLegacyDataItem "tokens"
    !insertmacro GrantLegacyDataItem "token.json"
    !insertmacro GrantLegacyDataItem ".master_key"
    !insertmacro GrantLegacyDataItem "favorites.json"
    !insertmacro GrantLegacyDataItem "remote_profiles.json"
    !insertmacro GrantLegacyDataItem "known_hosts.json"
    !insertmacro GrantLegacyDataItem "nc_shares.json"
    !insertmacro GrantLegacyDataItem "nc_weblink_archive.json"
    !insertmacro GrantLegacyDataItem "ncshare_cert.pem"
    !insertmacro GrantLegacyDataItem "ncshare_key.pem"
    !insertmacro GrantLegacyDataItem "tsnet-state"
    !insertmacro GrantLegacyDataItem "queue.db"
    !insertmacro GrantLegacyDataItem "queue.db-wal"
    !insertmacro GrantLegacyDataItem "queue.db-shm"
!macroend

# Program klasöründe kalmış eski veri öğelerini siler.
!macro DeleteLegacyDataItems
    Delete "$INSTDIR\config.json"
    Delete "$INSTDIR\token.json"
    Delete "$INSTDIR\credentials.json"
    Delete "$INSTDIR\accounts.json"
    Delete "$INSTDIR\remote_profiles.json"
    Delete "$INSTDIR\favorites.json"
    Delete "$INSTDIR\known_hosts.json"
    Delete "$INSTDIR\nc_shares.json"
    Delete "$INSTDIR\nc_weblink_archive.json"
    Delete "$INSTDIR\ncshare_cert.pem"
    Delete "$INSTDIR\ncshare_key.pem"
    Delete "$INSTDIR\.master_key"
    Delete "$INSTDIR\queue.db"
    Delete "$INSTDIR\queue.db-wal"
    Delete "$INSTDIR\queue.db-shm"
    RMDir /r "$INSTDIR\tokens"
    RMDir /r "$INSTDIR\tsnet-state"
    RMDir /r "$INSTDIR\logs"
    RMDir /r "$INSTDIR\backup"
!macroend

# Kullanıcı verisi ve WebView2 önbellek klasörleri. Kaldırıcı yönetici olarak
# "all" bağlamında çalışır; orada $APPDATA/$LOCALAPPDATA = C:\ProgramData olur.
# Bu yüzden makro hem "current" (kaldırıcıyı çalıştıran kullanıcının
# %LOCALAPPDATA%\GDriveTools klasörü) hem "all" bağlamında çağrılır.
!macro DeleteUserDataDirs
    RMDir /r "$APPDATA\${PRODUCT_EXECUTABLE}"
    RMDir /r "$LOCALAPPDATA\${PRODUCT_EXECUTABLE}"
    RMDir /r "$APPDATA\GDriveTools"
    RMDir /r "$LOCALAPPDATA\GDriveTools"
    RMDir /r "$APPDATA\GDrive Araçları"
    RMDir /r "$LOCALAPPDATA\GDrive Araçları"
!macroend

!macro DeleteLegacyShortcutsAllContexts
    SetShellVarContext current
    !insertmacro DeleteLegacyShortcuts
    SetShellVarContext all
    !insertmacro DeleteLegacyShortcuts
    !insertmacro wails.setShellContext
!macroend

!define SHARE_SERVICE_NAME "GDriveToolsShareService"

# QueryShareServiceState: $R0 = dwCurrentState (0=yok/hata, 1=STOPPED, 2=START_PENDING, 3=STOP_PENDING, 4=RUNNING)
Function QueryShareServiceState
    StrCpy $R0 0
    System::Call 'advapi32::OpenSCManagerW(p 0, p 0, i 0x0001) p .r1'
    ${If} $1 != 0
        System::Call 'advapi32::OpenServiceW(p r1, w "${SHARE_SERVICE_NAME}", i 0x0004) p .r2'
        ${If} $2 != 0
            System::Call '*(i 0, i 0, i 0, i 0, i 0, i 0, i 0) p .r3'
            ${If} $3 != 0
                System::Call 'advapi32::QueryServiceStatus(p r2, p r3) i .r4'
                ${If} $4 != 0
                    System::Call '*$3(i, i .r5)'
                    StrCpy $R0 $5
                ${EndIf}
                System::Free $3
            ${EndIf}
            System::Call 'advapi32::CloseServiceHandle(p r2)'
        ${EndIf}
        System::Call 'advapi32::CloseServiceHandle(p r1)'
    ${EndIf}
FunctionEnd

# Kurulum / yeniden kurulum sırasında çalışan servisi ve açık masaüstü uygulamasını kapatır.
# Servis önceden çalışıyorsa kurulum bitiminde tekrar başlatılmak üzere $ShareServiceWasRunning = 1 işaretlenir.
Function StopRunningAppsForUpgrade
    StrCpy $ShareServiceWasRunning 0
    Call QueryShareServiceState
    ${If} $R0 == 4
    ${OrIf} $R0 == 2
        StrCpy $ShareServiceWasRunning 1
        DetailPrint "Çalışan paylaşım servisi (${SHARE_SERVICE_NAME}) güncelleme için durduruluyor..."
        nsExec::ExecToLog '"$SYSDIR\sc.exe" stop ${SHARE_SERVICE_NAME}'
        Pop $R7
    ${EndIf}

    ${If} $R0 == 4
    ${OrIf} $R0 == 2
    ${OrIf} $R0 == 3
        StrCpy $R8 0
        ${Do}
            Call QueryShareServiceState
            ${If} $R0 == 1
            ${OrIf} $R0 == 0
                ${ExitDo}
            ${EndIf}
            IntOp $R8 $R8 + 1
            ${If} $R8 >= 30
                DetailPrint "Paylaşım servisi durdurma süresi doldu, işlem zorla sonlandırılıyor..."
                nsExec::ExecToLog '"$SYSDIR\taskkill.exe" /F /IM GDriveToolsService.exe'
                Pop $R7
                Sleep 500
                ${ExitDo}
            ${EndIf}
            Sleep 500
        ${Loop}
    ${EndIf}

    # Açık veya sistem tepsisinde çalışan masaüstü uygulamasını kapat (dosya kilidini kaldır).
    # taskkill çıktısı günlüğe yazılmaz: uygulama kapalıyken "ERROR: ... not found" yazıp
    # kullanıcıyı korkutuyordu. Çıkış kodu 128 = böyle bir işlem yok.
    nsExec::Exec '"$SYSDIR\taskkill.exe" /IM ${PRODUCT_EXECUTABLE}'
    Pop $R7
    ${If} $R7 == 128
        DetailPrint "GDriveTools uygulaması açık değil; kapatma adımı atlandı."
    ${Else}
        DetailPrint "Açık GDriveTools uygulaması kapatılıyor..."
        Sleep 800
        # Düzgün kapanmadıysa (ör. yalnızca sistem tepsisinde) zorla kapat; zaten kapandıysa 128 döner.
        nsExec::Exec '"$SYSDIR\taskkill.exe" /F /IM ${PRODUCT_EXECUTABLE}'
        Pop $R7
        Sleep 500
        DetailPrint "GDriveTools uygulaması kapatıldı."
    ${EndIf}
FunctionEnd

Section
    # Kurulum klasörü denetimi (sessiz kurulum /D=... dahil): sürücü/birim
    # kökü, Program Files'ın kendisi, Windows/sistem ve kullanıcı klasörleri
    # reddedilir; özyinelemeli izin ve kaldırma işlemleri bu klasörleri
    # bozabilirdi.
    SetShellVarContext current
    Call ClassifyInstDir
    ${If} $R0 == 2
        MessageBox MB_OK|MB_ICONSTOP "Bu klasöre kurulum yapılamaz: $INSTDIR$\n$\nSürücü kökü, Program Files klasörünün kendisi, Windows/sistem klasörleri ve kullanıcı klasörleri (Belgeler, Masaüstü, Kullanıcılar, ProgramData, Temp) kurulum klasörü olarak kullanılamaz. Kısa ad (~), eğik çizgi (/) ya da \\?\ öneki içeren yollar da kabul edilmez. Lütfen tam yazılmış kendi alt klasörünü seçin (ör. $PROGRAMFILES64\GDriveTools)." /SD IDOK
        Abort
    ${EndIf}
    # Klasör bizim mi? Yalnızca: kurulumdan önce yoksa, GDriveTools.exe
    # içeriyorsa ya da kayıt defterindeki InstallLocation ile aynıysa.
    StrCpy $InstDirOurs 0
    ${IfNot} ${FileExists} "$INSTDIR\*.*"
        StrCpy $InstDirOurs 1
    ${ElseIf} ${FileExists} "$INSTDIR\${PRODUCT_EXECUTABLE}"
        StrCpy $InstDirOurs 1
    ${Else}
        Call IsRecordedInstallLocation
        ${If} $R0 == 1
            StrCpy $InstDirOurs 1
        ${EndIf}
    ${EndIf}

    !insertmacro wails.setShellContext

    # Dosyalar kopyalanmadan ÖNCE: MSI kaldırılırken exe ve dil dosyalarını siler,
    # ardından güncel dosyalar yazılır. Ayar/hesap/token dosyaları MSI'a ait değildir.
    Call RemoveLegacyMsiInstalls
    !insertmacro DeleteLegacyShortcutsAllContexts

    !insertmacro wails.webview2runtime

    # Dosyalar yazılmadan önce çalışan servisi durdur ve açık uygulamayı kapat
    Call StopRunningAppsForUpgrade

    SetOutPath $INSTDIR

    # Program binary dosyası (.exe)
    !insertmacro wails.files
    File /nonfatal "..\..\bin\GDriveToolsService.exe"

    # Dil dosyaları (lang/*.json)
    SetOutPath "$INSTDIR\lang"
    File /r "..\..\..\lang\*.*"

    SetOutPath $INSTDIR

    # Başlat Menüsü Kısayolu (Masaüstü kısayolu son ekrandaki onay tiki seçiliyse oluşturulur)
    # İkon açıkça verilir; Windows'un exe'den tahmin etmesine bırakılmaz.
    CreateShortcut "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}" "" "$INSTDIR\${PRODUCT_EXECUTABLE}" 0

    !insertmacro wails.associateFiles
    !insertmacro wails.associateCustomProtocols
    !insertmacro wails.writeUninstaller

    # Başlat Menüsü kaldırma kısayolu
    CreateShortcut "$SMPROGRAMS\${INFO_PRODUCTNAME} Kaldır.lnk" "$INSTDIR\uninstall.exe" "" "$INSTDIR\uninstall.exe" 0

    # InstallLocation değerini kayıt defterine yaz (Gelecek güncellemeler otomatik bulsun)
    SetRegView 64
    WriteRegStr HKLM "${UNINST_KEY}" "InstallLocation" "$INSTDIR"

    # -----------------------------------------------------------------------
    # Klasör izinleri
    #
    # ESKİ KURAL (v2.0 – v2.7.0): uygulama verisini (config.json,
    # accounts.json, credentials.json, tokens\, .master_key, queue.db,
    # logs\ ...) exe'nin yanında tuttuğu için kurulum 'Users' grubuna
    # (*S-1-5-32-545: tüm Windows dillerinde aynı SID) $INSTDIR üzerinde
    # özyinelemeli Değiştir izni veriyordu:
    #     icacls "$INSTDIR" /grant *S-1-5-32-545:(OI)(CI)M /T
    # Gerekçe: normal kullanıcı Program Files'a yazamaz; izin olmadan ayar,
    # hesap ve token kaydedilemezdi. Bedeli: (1) GDriveTools.exe ve
    # uninstall.exe yönetici olmayan her kullanıcı/süreç tarafından
    # değiştirilebiliyordu (bir yönetici o exe'yi çalıştırınca yetki
    # yükselmesi); (2) her kullanıcının token, hesap ve .master_key dosyası
    # makinedeki herkese açıktı; (3) kullanıcılar aynı hesapları paylaşıyordu.
    #
    # YENİ KURAL: Program Files altında kurulu kopya verisini
    # kullanıcıya özel %LOCALAPPDATA%\GDriveTools klasöründe tutar
    # (pkg/appdir) ve eski veriyi ilk açılışta oraya taşır (pkg/datamigrate:
    # kopyala -> boyut + SHA-256 doğrula -> günlüklü yerine alma -> yeniden
    # doğrula -> ancak sonra eskiyi sil). Veriyi uygulamayı İLK açan Windows
    # kullanıcısı alır ve veri yalnızca onun profilinde durur; makinedeki
    # diğer kullanıcılar boş başlar (hesaplar artık paylaşılmaz). Bu yüzden:
    #   * Geniş izin VERİLMEZ. Yeni kurulumda Program Files varsayılanı
    #     geçerlidir: yalnızca Yöneticiler yazar, Users okur/çalıştırır.
    #   * Eski kurulumun üzerine güncellemede eski geniş izin kaldırılır
    #     (yeni kurulumda kaldırılacak bir şey yoktur, komut zararsızdır).
    #   * Yalnızca BULUNAN eski veri öğelerine Users:(M) verilir; böylece
    #     kullanıcı düzeyindeki uygulama onları okuyup taşıma sonrası
    #     silebilir. Kök klasörde, GDriveTools.exe ve uninstall.exe üzerinde
    #     Users için yazma izni KALMAZ.
    #   * portable.flag (exe yanına elle konursa) uygulamayı eski exe-klasörü
    #     düzenine döndürür; kurulum bu dosyayı yazmaz ve yazma izni vermez.
    #   * KALAN RİSK: kurulum klasörü Program Files ($PROGRAMFILES64 /
    #     $PROGRAMFILES32) DIŞINDAYSA uygulama exe-klasörü düzenini kullanır
    #     (veri program klasöründe) ve yazabilmesi gerekir; bu özel kurulumlarda
    #     eski geniş izin bilerek KORUNUR (önceki sürümlerle aynı davranış).
    #   * Kurulum klasörü bir sürücü/birim kökü (C:\, \\sunucu\paylaşım) ya da
    #     Program Files klasörünün KENDİSİ ise hiçbir izin işlemi yapılmaz
    #     (özyinelemeli /remove:g veya /grant tüm sürücüyü / tüm Program
    #     Files'ı etkilerdi); kullanıcı uyarılır.
    #   * Uygulama exe yolunu bağlantılar (junction) üzerinden de çözer;
    #     NSIS bunu yapamaz. Bağlantı/8.3 kısa ad içeren kurulum yollarında
    #     kurulum ile uygulamanın kararı ayrışabilir (bilinen sınır).
    # -----------------------------------------------------------------------
    SetShellVarContext current
    Call ClassifyInstDir
    !insertmacro wails.setShellContext
    ${If} $R0 == 1
        # Program Files altında da yalnızca bizim klasörümüzde (ör. başka bir
        # uygulamanın klasörü ya da Common Files ise izinlere dokunulmaz).
        ${If} $InstDirOurs == 1
            ExecWait 'icacls "$INSTDIR" /remove:g *S-1-5-32-545 /T /C /Q'
            !insertmacro GrantLegacyDataItems
        ${Else}
            DetailPrint "Kurulum klasörü başka bir uygulamaya ait görünüyor: klasör izinlerine dokunulmadı."
            MessageBox MB_OK|MB_ICONEXCLAMATION "Kurulum klasörü ($INSTDIR) önceden vardı ve bu uygulamaya ait değil. Güvenlik için klasör izinleri değiştirilmedi. GDrive Araçları'nı kendi klasörüne (ör. $PROGRAMFILES64\GDriveTools) kurmanız önerilir." /SD IDOK
        ${EndIf}
    ${ElseIf} $R0 == 0
        # Yalnızca kurulumdan önce olmayan ya da zaten bu uygulamayı içeren
        # klasöre geniş izin; başka dosyalar içeren yabancı bir klasöre ASLA.
        ${If} $InstDirOurs == 1
            DetailPrint "Program Files dışı kurulum: program klasörüne Users yazma izni veriliyor (taşınabilir düzen)."
            ExecWait 'icacls "$INSTDIR" /grant *S-1-5-32-545:(OI)(CI)M /T'
        ${Else}
            DetailPrint "Kurulum klasörü önceden vardı ve başka dosyalar içeriyor: klasör izinlerine dokunulmadı."
            MessageBox MB_OK|MB_ICONEXCLAMATION "Kurulum klasörü ($INSTDIR) önceden vardı ve bu uygulamaya ait olmayan dosyalar içeriyor. Güvenlik için klasör izinleri değiştirilmedi; uygulama ayarlarını bu klasöre kaydedemeyebilir. Boş ya da yeni bir klasöre kurmanız önerilir." /SD IDOK
        ${EndIf}
    ${Else}
        DetailPrint "Kurulum klasörü bir sürücü kökü ya da Program Files'ın kendisi: klasör izinlerine dokunulmadı."
        MessageBox MB_OK|MB_ICONEXCLAMATION "Kurulum klasörü ($INSTDIR) bir sürücü kökü ya da Program Files klasörünün kendisi. Güvenlik için klasör izinleri değiştirilmedi. GDrive Araçları'nı kendi alt klasörüne (ör. $PROGRAMFILES64\GDriveTools) kurmanız önerilir." /SD IDOK
    ${EndIf}
SectionEnd

Section "-RestartService"
    ${If} $ShareServiceWasRunning == 1
        DetailPrint "Paylaşım servisi (${SHARE_SERVICE_NAME}) yeniden başlatılıyor..."
        nsExec::ExecToLog '"$SYSDIR\sc.exe" start ${SHARE_SERVICE_NAME}'
        Pop $R7
        StrCpy $R8 0
        ${Do}
            Call QueryShareServiceState
            ${If} $R0 == 4
                DetailPrint "Paylaşım servisi başarıyla yeniden başlatıldı."
                ${ExitDo}
            ${EndIf}
            IntOp $R8 $R8 + 1
            ${If} $R8 >= 20
                DetailPrint "Uyarı: Paylaşım servisi başlatma zaman aşımına uğradı (arka planda açılmaya devam edebilir)."
                ${ExitDo}
            ${EndIf}
            Sleep 500
        ${Loop}
    ${EndIf}
SectionEnd

Section "uninstall"
    # Genel adlı öğeler (logs, backup, lang, tokens, config.json ...) yalnızca
    # bu uygulamanın kendi klasöründe silinir: kök/sistem klasörü değilse ve
    # GDriveTools.exe oradaysa (exe aşağıda silinmeden önce denetlenir).
    SetShellVarContext current
    Call un.ClassifyInstDir
    StrCpy $UninstDirOurs 0
    ${If} $R0 != 2
    ${AndIf} ${FileExists} "$INSTDIR\${PRODUCT_EXECUTABLE}"
        StrCpy $UninstDirOurs 1
    ${EndIf}
    !insertmacro wails.setShellContext

    # Kullanıcıya ayarların korunup korunmayacağını sor:
    # Evet: Ayarlar, hesaplar, favoriler ve tokenler korunur (sadece uygulama silinir)
    # Hayır: Tam kazıma (tüm ayarlar, tokenler, hesaplar ve favoriler silinir)
    MessageBox MB_YESNO|MB_ICONQUESTION \
        "GDrive Araçları uygulamasını kaldırmak istediğinizden emin misiniz?$\n$\nMevcut kullanıcı ayarlarınız, hesaplarınız ve favorileriniz korunsun mu?$\n$\n• EVET: Ayarlar, hesaplar, favoriler ve tokenler korunur (Sadece uygulama kaldırılır).$\n• HAYIR: Tüm ayarlar, hesaplar, tokenler ve favori dizinler TAMAMEN silinir (Tam Kazıma)." \
        /SD IDYES IDYES keep_settings IDNO clean_all
    # Sessiz kaldırma (/S) her zaman "ayarları koru" yolunu izler (/SD IDYES):
    # %LOCALAPPDATA%\GDriveTools artık verinin tek kopyasıdır.

    clean_all:
        # Tam Kazıma (Full Wipe):
        # 1. Program dizininde kalmış eski (v2.7.0 ve öncesi) veri öğelerini sil
        ${If} $UninstDirOurs == 1
            !insertmacro DeleteLegacyDataItems
            Delete "$INSTDIR\portable.flag"
        ${EndIf}

        # 2. Kullanıcı veri klasörü (%LOCALAPPDATA%\GDriveTools: ayarlar, hesaplar,
        #    tokenler, kuyruk), WebView2 / LocalStorage / önbellek klasörleri.
        #    Önce kaldırıcıyı çalıştıran kullanıcının klasörleri, sonra "all"
        #    bağlamındakiler (C:\ProgramData). Diğer Windows kullanıcılarının
        #    kendi %LOCALAPPDATA% klasörlerine dokunulmaz.
        SetShellVarContext current
        !insertmacro DeleteUserDataDirs
        !insertmacro wails.setShellContext
        !insertmacro DeleteUserDataDirs

        Goto remove_core_files

    keep_settings:
        # Ayarlar korunuyor: %LOCALAPPDATA%\GDriveTools klasörüne ve program
        # dizininde kalmış eski veri öğelerine dokunulmaz. Eski kopyaları silmek
        # uygulamanın işidir (yalnızca taşıma doğrulandıktan sonra ve yalnızca
        # taşınanla hâlâ aynı olanlar); kaldırıcı burada bilerek tutulmuş bir
        # dosyayı silebilirdi. Yalnızca program dosyaları ve diller silinir.
        Goto remove_core_files

    remove_core_files:
        # Kurulu arka plan paylaşım servisi varsa durdur ve SCM kaydını kaldır
        ${If} ${FileExists} "$INSTDIR\GDriveToolsService.exe"
            nsExec::ExecToLog '"$INSTDIR\GDriveToolsService.exe" uninstall'
            Delete "$INSTDIR\GDriveToolsService.exe"
        ${EndIf}

        # Temel program dosyalarını ve dilleri sil
        Delete "$INSTDIR\${PRODUCT_EXECUTABLE}"
        Delete "$INSTDIR\uninstall.exe"
        Delete "$INSTDIR\Uninstall.exe"
        ${If} $UninstDirOurs == 1
            RMDir /r "$INSTDIR\lang"
        ${EndIf}

        # Kısayolları sil
        Delete "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk"
        Delete "$SMPROGRAMS\${INFO_PRODUCTNAME} Kaldır.lnk"
        Delete "$DESKTOP\${INFO_PRODUCTNAME}.lnk"
        !insertmacro DeleteLegacyShortcutsAllContexts

        !insertmacro wails.unassociateFiles
        !insertmacro wails.unassociateCustomProtocols
        !insertmacro wails.deleteUninstaller

        # Eğer 'Hayır' seçildiyse veya dizin tamamen boşaldıysa dizini de kaldır
        RMDir "$INSTDIR"
SectionEnd

# ClassifyInstDir / un.ClassifyInstDir set $R0:
#   1 = $INSTDIR lies strictly inside $PROGRAMFILES64 / $PROGRAMFILES32 (at
#       least one folder below it; case-insensitive, whole folder names:
#       "$INSTDIR\" must start with "<root>\", so "Program Files2" does not
#       match). Same rule as the app (pkg/appdir, known folders first).
#   0 = any other folder (custom install outside Program Files).
#   2 = forbidden: a drive or volume root (C:\, \\server\share), a Program
#       Files root itself, the Windows folder or anything inside it, the
#       system folder, and user/system folders (C:\Users, the profile,
#       Documents, Desktop, ProgramData, Temp, AppData).
# Call it with SetShellVarContext current (user folders of the caller).
# $R4 holds $INSTDIR without a trailing backslash; $R1-$R9 are scratch.
!macro CheckInstDirUnderRoot ROOT
    ${If} $R0 == 0
        ${If} $R4 == "${ROOT}"
            StrCpy $R0 2
        ${Else}
            StrCpy $R1 "${ROOT}\"
            StrLen $R2 $R1
            StrCpy $R3 "$R4\" $R2
            ${If} $R3 == $R1
                StrCpy $R0 1
            ${EndIf}
        ${EndIf}
    ${EndIf}
!macroend

# $R0 = 2 when $R4 equals PATH (trailing backslash ignored).
!macro RefuseIfInstDirIs PATH
    StrCpy $R1 "${PATH}"
    ${If} $R1 != ""
        StrCpy $R2 $R1 1 -1
        ${If} $R2 == "\"
            StrCpy $R1 $R1 -1
        ${EndIf}
        ${If} $R4 == $R1
            StrCpy $R0 2
        ${EndIf}
    ${EndIf}
!macroend

# $R0 = 2 when $R4 is PATH or inside it.
!macro RefuseIfInstDirUnder PATH
    StrCpy $R1 "${PATH}"
    ${If} $R1 != ""
        ${If} $R4 == $R1
            StrCpy $R0 2
        ${Else}
            StrCpy $R1 "$R1\"
            StrLen $R2 $R1
            StrCpy $R3 "$R4\" $R2
            ${If} $R3 == $R1
                StrCpy $R0 2
            ${EndIf}
        ${EndIf}
    ${EndIf}
!macroend

# $R0 = 1 when $INSTDIR equals the InstallLocation recorded under our
# uninstall key (64- or 32-bit registry view; trailing backslash ignored).
Function IsRecordedInstallLocation
    StrCpy $R0 0
    StrCpy $R4 "$INSTDIR"
    StrCpy $R5 $R4 1 -1
    ${If} $R5 == "\"
        StrCpy $R4 $R4 -1
    ${EndIf}
    SetRegView 64
    ReadRegStr $R1 HKLM "${UNINST_KEY}" "InstallLocation"
    ${If} $R1 == ""
        ReadRegStr $R1 HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${UNINST_KEY_NAME}" "InstallLocation"
    ${EndIf}
    SetRegView 32
    ${If} $R1 == ""
        ReadRegStr $R1 HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${UNINST_KEY_NAME}" "InstallLocation"
    ${EndIf}
    SetRegView default
    ${If} $R1 != ""
        StrCpy $R5 $R1 1 -1
        ${If} $R5 == "\"
            StrCpy $R1 $R1 -1
        ${EndIf}
        ${If} $R4 == $R1
            StrCpy $R0 1
        ${EndIf}
    ${EndIf}
FunctionEnd

!macro DefineClassifyInstDir UN
Function ${UN}ClassifyInstDir
    StrCpy $R0 0
    StrCpy $R4 "$INSTDIR"
    # Paths the app and the installer could read differently are refused:
    # 8.3 short names (~), forward slashes and \\?\ prefixes. (NSIS cannot
    # resolve junctions either; documented.)
    StrCpy $R5 $R4 4
    ${If} $R5 == "\\?\"
        StrCpy $R0 2
        Return
    ${EndIf}
    StrCpy $R8 0
    ${Do}
        StrCpy $R9 $R4 1 $R8
        ${If} $R9 == ""
            ${ExitDo}
        ${EndIf}
        ${If} $R9 == "~"
        ${OrIf} $R9 == "/"
            StrCpy $R0 2
            Return
        ${EndIf}
        IntOp $R8 $R8 + 1
    ${Loop}
    StrCpy $R5 $R4 1 -1
    ${If} $R5 == "\"
        StrCpy $R4 $R4 -1
    ${EndIf}
    # Drive root ("C:" / "C:\").
    StrLen $R5 $R4
    ${If} $R5 <= 2
        StrCpy $R0 2
        Return
    ${EndIf}
    # UNC share root ("\\server\share": at most three backslashes).
    StrCpy $R6 $R4 2
    ${If} $R6 == "\\"
        StrCpy $R7 0
        StrCpy $R8 0
        ${Do}
            StrCpy $R9 $R4 1 $R8
            ${If} $R9 == ""
                ${ExitDo}
            ${EndIf}
            ${If} $R9 == "\"
                IntOp $R7 $R7 + 1
            ${EndIf}
            IntOp $R8 $R8 + 1
        ${Loop}
        ${If} $R7 <= 3
            StrCpy $R0 2
            Return
        ${EndIf}
    ${EndIf}
    # Windows and system/user folders.
    !insertmacro RefuseIfInstDirUnder "$WINDIR"
    !insertmacro RefuseIfInstDirIs "$SYSDIR"
    !insertmacro RefuseIfInstDirIs "$PROFILE"
    ${GetParent} "$PROFILE" $R9
    !insertmacro RefuseIfInstDirIs "$R9"
    !insertmacro RefuseIfInstDirIs "$DOCUMENTS"
    !insertmacro RefuseIfInstDirIs "$DESKTOP"
    !insertmacro RefuseIfInstDirIs "$APPDATA"
    !insertmacro RefuseIfInstDirIs "$LOCALAPPDATA"
    !insertmacro RefuseIfInstDirIs "$TEMP"
    ReadEnvStr $R9 "ProgramData"
    !insertmacro RefuseIfInstDirIs "$R9"
    ReadEnvStr $R9 "SystemDrive"
    !insertmacro RefuseIfInstDirIs "$R9"
    ${If} $R0 == 2
        Return
    ${EndIf}
    !insertmacro CheckInstDirUnderRoot "$PROGRAMFILES64"
    !insertmacro CheckInstDirUnderRoot "$PROGRAMFILES32"
FunctionEnd
!macroend
!insertmacro DefineClassifyInstDir ""
!insertmacro DefineClassifyInstDir "un."

# Finish page "run": started through the already running (non-elevated)
# Explorer so the app does not inherit the installer's administrator token.
Function LaunchAppAsUser
    Exec '"$WINDIR\explorer.exe" "$INSTDIR\${PRODUCT_EXECUTABLE}"'
FunctionEnd

Function CreateDesktopShortcut
    CreateShortCut "$DESKTOP\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}" "" "$INSTDIR\${PRODUCT_EXECUTABLE}" 0
FunctionEnd
