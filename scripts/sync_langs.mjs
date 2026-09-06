import fs from 'fs';
import path from 'path';
import { fileURLToPath } from 'url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const rootDir = path.resolve(__dirname, '..');

const dicts = {
  de: {
    panel_header_download_list: 'Liste der herunterzuladenden Ordner und Dateien',
    msg_no_download_targets: 'Noch kein Ordner oder keine Datei zum Herunterladen ausgewählt. Wählen Sie Elemente aus dem Drive-Baum oder der Suche oben aus.',
    drop_zone_title: '📁 Ordner oder Dateien hierher ziehen und ablegen',
    drop_zone_subtitle: 'oder die Schaltfläche \'Lokalen Ordner hinzufügen...\' oben verwenden',
    log_items_dropped: '{count} Element(e) per Drag & Drop zur Upload-Liste hinzugefügt.',
    btn_settings: '⚙️ Einstellungen',
    modal_title_settings: '⚙️ Anwendungseinstellungen & Optionen',
    btn_save_and_close: 'Speichern & Schließen',
    settings_log_section_title: 'Protokolldateiverwaltung (logs/)',
    settings_log_section_desc: 'Protokolldateien werden maximal 14 Tage aufbewahrt und automatisch rotiert, wenn sie 10 MB überschreiten.',
    ctx_drive_new_folder: '📁 Neuer Ordner hier...',
    ctx_drive_rename_folder: '✏️ Ordner umbenennen...'
  },
  es: {
    panel_header_download_list: 'Lista de carpetas y archivos para descargar',
    msg_no_download_targets: 'Aún no se ha seleccionado ninguna carpeta o archivo para descargar. Seleccione elementos del árbol de Drive o use la búsqueda de arriba.',
    drop_zone_title: '📁 Arrastre y suelte carpetas o archivos aquí',
    drop_zone_subtitle: 'o use el botón \'Agregar carpeta local...\' de arriba',
    log_items_dropped: '{count} elemento(s) agregado(s) a la lista de subida mediante arrastrar y soltar.',
    btn_settings: '⚙️ Configuración',
    modal_title_settings: '⚙️ Configuración y Opciones de la Aplicación',
    btn_save_and_close: 'Guardar y Cerrar',
    settings_log_section_title: 'Gestión de Archivos de Registro (logs/)',
    settings_log_section_desc: 'Los archivos de registro se conservan hasta 14 días y rotan automáticamente cuando superan los 10 MB.',
    ctx_drive_new_folder: '📁 Nueva carpeta aquí...',
    ctx_drive_rename_folder: '✏️ Renombrar carpeta...'
  },
  fr: {
    panel_header_download_list: 'Liste des dossiers et fichiers à télécharger',
    msg_no_download_targets: 'Aucun dossier ou fichier sélectionné pour le téléchargement. Sélectionnez des éléments dans l\'arborescence Drive ou la recherche ci-dessus.',
    drop_zone_title: '📁 Glissez-déposez des dossiers ou des fichiers ici',
    drop_zone_subtitle: 'ou utilisez le bouton \'Ajouter un dossier local...\' ci-dessus',
    log_items_dropped: '{count} élément(s) ajouté(s) à la liste de téléversement par glisser-déposer.',
    btn_settings: '⚙️ Paramètres',
    modal_title_settings: '⚙️ Paramètres et Options de l\'Application',
    btn_save_and_close: 'Enregistrer et Fermer',
    settings_log_section_title: 'Gestion des Journaux (logs/)',
    settings_log_section_desc: 'Les fichiers journaux sont conservés pendant 14 jours maximum et pivotent automatiquement lorsqu\'ils dépassent 10 Mo.',
    ctx_drive_new_folder: '📁 Nouveau dossier ici...',
    ctx_drive_rename_folder: '✏️ Renommer le dossier...'
  },
  ru: {
    panel_header_download_list: 'Список папок и файлов для скачивания',
    msg_no_download_targets: 'Папка или файл для скачивания пока не выбраны. Выберите элементы из дерева Drive или используйте поиск выше.',
    drop_zone_title: '📁 Перетащите папки или файлы сюда',
    drop_zone_subtitle: 'или используйте кнопку «Добавить локальную папку...» выше',
    log_items_dropped: '{count} элемент(ов) добавлено в список загрузки перетаскиванием.',
    btn_settings: '⚙️ Настройки',
    modal_title_settings: '⚙️ Настройки и параметры приложения',
    btn_save_and_close: 'Сохранить и закрыть',
    settings_log_section_title: 'Управление файлами логов (logs/)',
    settings_log_section_desc: 'Лог-файлы хранятся до 14 дней и автоматически ротируются при превышении 10 МБ.',
    ctx_drive_new_folder: '📁 Создать папку здесь...',
    ctx_drive_rename_folder: '✏️ Переименовать папку...'
  },
  ar: {
    panel_header_download_list: 'قائمة المجلدات والملفات المراد تنزيلها',
    msg_no_download_targets: 'لم يتم تحديد أي مجلد أو ملف للتنزيل بعد. حدد العناصر من شجرة Drive أو استخدم مربع البحث أعلاه.',
    drop_zone_title: '📁 اسحب وأفلت المجلدات أو الملفات هنا',
    drop_zone_subtitle: 'أو استخدم زر \'إضافة مجلد محلي...\' أعلاه',
    log_items_dropped: 'تمت إضافة {count} عنصر/عناصر إلى قائمة الرفع عبر السحب والإفلات.',
    btn_settings: '⚙️ الإعدادات',
    modal_title_settings: '⚙️ إعدادات وخيارات التطبيق',
    btn_save_and_close: 'حفظ وإغلاق',
    settings_log_section_title: 'إدارة ملفات السجلات (logs/)',
    settings_log_section_desc: 'يتم الاحتفاظ بملفات السجلات لمدة تصل إلى 14 يومًا ويتم تدويرها تلقائيًا عند تجاوز 10 ميغابايت.',
    ctx_drive_new_folder: '📁 إنشاء مجلد جديد هنا...',
    ctx_drive_rename_folder: '✏️ إعادة تسمية المجلد...'
  },
  el: {
    panel_header_download_list: 'Λίστα φακέλων και αρχείων προς λήψη',
    msg_no_download_targets: 'Δεν έχει επιλεγεί ακόμη φάκελος ή αρχείο για λήψη. Επιλέξτε στοιχεία από το δέντρο του Drive ή την αναζήτηση παραπάνω.',
    drop_zone_title: '📁 Σύρετε και αποθέστε φακέλους ή αρχεία εδώ',
    drop_zone_subtitle: 'ή χρησιμοποιήστε το κουμπί \'Προσθήκη τοπικού φακέλου...\' παραπάνω',
    log_items_dropped: '{count} στοιχείο(α) προστέθηκε(αν) στη λίστα μεταφόρτωσης με μεταφορά και απόθεση.',
    btn_settings: '⚙️ Ρυθμίσεις',
    modal_title_settings: '⚙️ Ρυθμίσεις & Επιλογές Εφαρμογής',
    btn_save_and_close: 'Αποθήκευση & Κλείσιμο',
    settings_log_section_title: 'Διαχείριση Αρχείων Καταγραφής (logs/)',
    settings_log_section_desc: 'Τα αρχεία καταγραφής διατηρούνται για έως 14 ημέρες και εναλλάσσονται αυτόματα όταν υπερβαίνουν τα 10MB.',
    ctx_drive_new_folder: '📁 Δημιουργία νέου φακέλου εδώ...',
    ctx_drive_rename_folder: '✏️ Μετονομασία φακέλου...'
  },
  fa: {
    panel_header_download_list: 'فهرست پوشه‌ها و پرونده‌ها برای بارگیری',
    msg_no_download_targets: 'هنوز هیچ پوشه یا فایلی برای دانلود انتخاب نشده است. از درخت درایو یا جعبه جستجو موارد دلخواه را انتخاب کنید.',
    drop_zone_title: '📁 پوشه‌ها یا فایل‌ها را اینجا بکشید و رها کنید',
    drop_zone_subtitle: 'یا از دکمه \'افزودن پوشه محلی...\' در بالا استفاده کنید',
    log_items_dropped: '{count} مورد از طریق کشیدن و رها کردن به فهرست بارگذاری اضافه شد.',
    btn_settings: '⚙️ تنظیمات',
    modal_title_settings: '⚙️ تنظیمات و گزینه‌های برنامه',
    btn_save_and_close: 'ذخیره و بستن',
    settings_log_section_title: 'مدیریت لاگ‌ها و گزارش‌ها (logs/)',
    settings_log_section_desc: 'فایل‌های گزارش تا ۱۴ روز نگهداری می‌شوند و در صورت عبور از ۱۰ مگابایت به طور خودکار چرخش می‌یابند.',
    ctx_drive_new_folder: '📁 ایجاد پوشه جدید در اینجا...',
    ctx_drive_rename_folder: '✏️ تغییر نام پوشه...'
  }
};

for (const [lang, additions] of Object.entries(dicts)) {
  const filePath = path.join(rootDir, 'lang', `lang_${lang}.json`);
  const data = JSON.parse(fs.readFileSync(filePath, 'utf8'));
  Object.assign(data, additions);
  fs.writeFileSync(filePath, JSON.stringify(data, null, 2), 'utf8');
  console.log(`Updated ${filePath}, total keys:`, Object.keys(data).length);
}
