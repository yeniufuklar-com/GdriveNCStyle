import { GetLanguageFile } from '../../wailsjs/go/main/App.js';
import { WindowSetTitle } from '../../wailsjs/runtime/runtime.js';
import { state, APP_VERSION } from './state.js';

export const fallbackTranslations = {
    tr: {
        app_title: "GDrive Araçları",
        tab_download: "GDrive'dan Lokale",
        tab_upload: "Lokalden GDrive'a",
        tab_compare: "🔍 Karşılaştır & Fark Analizi",
        btn_change_root: "Drive Kökünü Değiştir...",
        btn_refresh_tree: "Klasörleri Yenile",
        btn_select_all: "Tümünü Seç",
        btn_deselect_all: "Seçimleri Kaldır",
        btn_remove: "Kaldır",
        btn_inspect: "İçeriği Seç...",
        status_ready: "Hazır",
        status_loading_folders: "Klasörler yükleniyor...",
        status_folder_list_loaded: "Klasör listesi yüklendi.",
        status_folder_list_failed: "Klasörler yüklenemedi.",
        panel_header_drive_tree: "Google Drive Klasör Yapısı (İndirmek için kutucuğa tıklayın)",
        panel_header_download_list: "İndirilecek Klasörler ve Dosyalar Listesi",
        msg_no_download_targets: "Henüz indirmek için bir klasör veya dosya seçilmedi. Yukarıdaki Drive ağacından veya arama kutusundan istediğiniz öğeleri işaretleyin.",
        label_local_sync_path: "Yerel Hedef Senkronizasyon Yolu (Diskiniz):",
        btn_browse: "Gözat...",
        btn_start_sync: "Seçilenleri İndir (GDrive -> Lokal)",
        label_target_drive_folder: "Google Drive Hedef Klasörü:",
        selected_target_drive_folder: "Seçilen Hedef Klasör: 📂 {name}",
        btn_browse_target_drive: "Drive'dan Değiştir / Seç...",
        btn_clear_compare: "🧹 Ekranı Temizle",
        panel_header_target_tree: "Canlı Drive Klasör Ağacı (Yüklenecek hedef klasörün ismine tıklayın)",
        btn_close: "Kapat ✕",
        label_upload_local_folders: "Yüklenecek Klasörler ve Dosyalar:",
        btn_add_local_folder: "Yerel Klasör Ekle...",
        drop_zone_title: "Klasör veya Dosyaları Buraya Sürükleyip Bırakın",
        drop_zone_subtitle: "Windows Gezgini'nden sürükleyin veya 'Yerel Klasör Ekle' butonunu kullanın",
        log_items_dropped: "Sürükle & Bırak ile {count} adet öğe listeye eklendi.",
        panel_header_upload_list: "Yüklenecek Klasörler ve Dosyalar Listesi",
        btn_clear_list: "Listeyi Temizle",
        msg_no_local_folders: "Henüz yerel klasör eklenmedi. \"Yerel Klasör Ekle\" butonuna basarak klasör seçin.",
        btn_start_upload: "Seçilenleri Drive'a Yükle (Lokal -> GDrive)",
        label_minimize_to_tray: "Simge Durumuna Küçültüldüğünde Sistem Tepsisine (Saatin Yanına) Gizle",
        label_enable_notifications: "Masaüstü Bildirimleri Göster (İşlem bitiminde bildirim balonu)",
        label_enable_file_logging: "Dosya Log Kaydı Tut (Çalışma dizinindeki logs/ klasörüne)",
        btn_settings: "⚙️ Ayarlar",
        modal_title_settings: "⚙️ Uygulama Ayarları & Seçenekler",
        settings_log_level_title: "Log Kayıt Derinliği (Seviyesi):",
        settings_log_level_normal: "Normal (Önemli dosya/klasör olayları, uyarılar ve hatalar)",
        settings_log_level_debug: "Ayrıntılı / Debug (Tüm detaylar, API çağrıları, tanılama)",
        btn_save_and_close: "Tamam / Kaydet",
        settings_log_section_title: "İşlem Günlüğü Logları",
        settings_log_section_desc: "Ekranda görünen log konsolunu temizler",
        btn_save_settings: "Ayarları Kaydet",
        btn_pause: "Duraklat",
        btn_resume: "Devam Et",
        btn_stop: "Durdur",
        btn_clear_log: "Logları Temizle",
        panel_header_log_console: "İşlem Günlüğü (Live Console)",
        status_idle: "Durum: Beklemede",
        status_download: "Durum: İndirme",
        status_upload: "Durum: Yükleme",
        msg_app_started: "Uygulama başlatıldı.",
        msg_config_saved: "Tüm yapılandırma ayarları ve klasör seçimleri kaydedildi!",
        msg_select_at_least_one_folder: "Lütfen senkronize etmek için en az bir klasör seçin.",
        msg_specify_local_path: "Lütfen yerel senkronizasyon yolunu belirtin.",
        msg_confirm_stop: "İşlemi durdurmak istediğinize emin misiniz?",
        msg_sync_finished: "Senkronizasyon başarıyla tamamlandı!",
        msg_sync_stopped: "Senkronizasyon durduruldu.",
        msg_upload_finished: "Google Drive yükleme işlemi başarıyla tamamlandı!",
        msg_upload_stopped: "Yükleme işlemi durduruldu.",
        log_mode_changed: "Ekran moduna geçildi: {mode}",
        log_lang_changed: "Dil değiştirildi: {lang}",
        log_tree_refreshing: "Drive klasör ağacı yenileniyor...",
        log_root_changed: "Yeni başlangıç klasör ID belirlendi: {id}",
        log_all_selected: "Tüm görünen klasörler seçildi.",
        log_all_deselected: "Tüm seçimler kaldırıldı.",
        log_download_starting: "{count} klasör hedefli indirme senkronizasyonu başlatılıyor...",
        log_target_folder_selected: "Hedef Drive yükleme klasörü seçildi: {name}",
        log_local_folder_added: "Yüklenecek yerel klasör eklendi: {path}",
        log_list_cleared: "Yüklenecek klasörler listesi temizlendi.",
        log_upload_starting: "{count} yerel klasör için Drive'a yükleme başlatılıyor...",
        log_log_cleared: "Log ekranı temizlendi.",
        modal_title_inspector: "Klasör ve Dosya Seçici",
        btn_confirm_selection: "Seçimi Uygula",
        progress_title: "İşlem İlerlemesi",
        progress_processing: "İşleniyor:",
        ctx_select_all: "Hepsini Seç",
        ctx_deselect_all: "Seçimleri Kaldır",
        ctx_toggle_select: "Seçimleri Tersine Çevir",
        modal_shortcut_hint: "Kısayollar: Ctrl+A: Tümünü Seç | Shift+A: Seçimleri Kaldır",
        tab_gmail: "📧 Gmail Ek Kaydedici",
        label_gmail_target_folder: "📁 Hedef Google Drive Klasörü:",
        label_gmail_grouping_type: "📂 Klasörleme / Gruplama Şekli:",
        opt_gmail_group_by_subject: "Konu Başlığına Göre ([YYYY-MM-DD] Konu / Dosyalar)",
        opt_gmail_group_by_date: "Mail Tarihine Göre (YYYY-MM-DD / Konu / Dosyalar)",
        label_gmail_start_date: "📅 Başlangıç Tarihi (YYYY-MM-DD):",
        label_gmail_end_date: "📅 Bitiş Tarihi (YYYY-MM-DD):",
        label_gmail_ndays_before: "⏳ Son N Gün (Tarih boşsa):",
        label_gmail_sender_filter: "✉️ Gönderen Filtresi (Noktalı virgül ';' ile ayırın):",
        label_gmail_allowed_ext: "📎 İzin Verilen Ek Uzantıları:",
        label_gmail_process_label: "🏷️ İşlendi Gmail Etiketi (Tekrar işlenmemesi için eklenir):",
        btn_start_gmail_save: "🚀 Ekleri Drive'a Kaydetmeye Başla",
        panel_header_gmail_tree: "Drive Klasör Yapısı (Eklerin kaydedileceği hedef klasörü seçin)",
        label_gmail_save_body_as_image: "🖼️ Mail İçeriğini ve Tüm Yanıtları Görsel (Resim - PNG) Olarak da Kaydet",
        label_sort_by: "Sırala:",
        sort_name_desc: "📅 İsim (Z ➔ A / Yeni Tarih Üstte)",
        sort_name_asc: "📅 İsim (A ➔ Z / Eski Tarih Üstte)",
        sort_date_desc: "🕒 Değiştirilme (En Yeni Üstte)",
        sort_date_asc: "🕒 Değiştirilme (En Eski Üstte)",
        panel_header_compare_tree: "Drive Klasör Yapısı (Karşılaştırılacak hedef klasörü seçin)",
        caution_file_extension: "dikkat",
        ctx_drive_new_folder: "📁 Yeni Klasör Aç...",
        ctx_drive_rename_folder: "✏️ Klasör İsmini Değiştir...",
        ctx_drive_properties: "⚙️ Özellikler...",
        label_concurrent_workers: "⚡ Eşzamanlı İş Parçacığı (Worker):",
        label_max_speed: "🚀 Maksimum Hız Limiti (MB/s):",
        unit_workers: "İş Parçacığı",
        speed_unlimited_badge: "Sınırsız (Maksimum)",
        opt_speed_unlimited: "0 (Sınırsız)",
        nc_theme_btn: "🎨 Tema (F10)",
        nc_compare_btn: "🔍 Karşılaştır (F9)",
        nc_active_left: "Aktif: Sol Panel",
        nc_active_right: "Aktif: Sağ Panel",
        nc_hint_switch: "Geçiş",
        nc_source_local: "💻 Yerel Disk",
        nc_source_gdrive: "☁️ Google Drive",
        nc_btn_up_title: "Üst Klasöre Çık (Backspace)",
        nc_btn_refresh_title: "Yenile",
        nc_placeholder_path: "Yol...",
        nc_placeholder_filter: "🔍 Filtrele (örn: *.txt; *.jpg)...",
        nc_btn_go: "Git",
        nc_col_name: "Ad",
        nc_col_ext: "Tür",
        nc_col_size: "Boyut",
        nc_col_date: "Tarih",
        nc_status_loading: "Yükleniyor...",
        nc_empty_folder: "(Boş klasör)",
        nc_footer_items_unit: "öğe",
        nc_footer_selected_unit: "seçili",
        nc_op_title: "İşlem Yapılıyor...",
        nc_op_file: "Dosya:",
        nc_btn_cancel: "🛑 İptal Et",
        nc_f1: "Yardım",
        nc_f2: "İsim Değiştir",
        nc_f3: "Görüntüle",
        nc_f4: "Düzenle",
        nc_f5: "Kopyala",
        nc_f6: "Taşı",
        nc_f7: "Yeni Klasör",
        nc_f8: "Sil",
        nc_f9: "Karşılaştır",
        nc_f10: "Tema",
        nc_ctx_open: "📂 Dosya Aç / Gir",
        nc_ctx_view: "👁️ Görüntüle",
        nc_ctx_edit: "✏️ Düzenle",
        nc_ctx_rename: "🏷️ İsim Değiştir",
        nc_ctx_copy: "📋 Kopyala",
        nc_ctx_move: "📦 Taşı",
        nc_ctx_mkdir: "📁 Yeni Klasör",
        nc_ctx_delete: "🗑️ Sil",
        nc_ctx_compare: "🔍 Dizinleri Karşılaştır",
        nc_ctx_merge_folders: "🗂️ Klasörleri Birleştir",
        nc_ctx_dedup_files: "📑 Mükerrer Dosyaları Birleştir",
        nc_merge_folders_confirm: "Aynı isimdeki mükerrer klasörler en eski klasörde birleştirilecek ve diğer boşalan klasörler silinecektir. Devam etmek istiyor musunuz?",
        nc_dedup_files_confirm: "Aynı isim ve boyuttaki mükerrer dosyalar taranacak; tarihi yeni olan korunacak, tarihleri aynı ise MD5 kontrolü ile birebir aynı olanlar temizlenecektir. Devam etmek istiyor musunuz?",
        nc_merge_folders_done: "Klasör birleştirme tamamlandı. Birleştirilen klasör: {merged}, Taşınan dosya: {moved}",
        nc_dedup_files_done: "Mükerrer dosya temizleme tamamlandı. Silinen: {deleted}, Yeniden adlandırılan: {renamed}",
        nc_ctx_refresh: "🔄 Yenile",
        nc_ctx_select_all: "✅ Tümünü Seç",
        nc_ctx_clear_selection: "❌ Seçimleri Kaldır",
        nc_ctx_invert_selection: "🔄 Seçimleri Tersine Çevir",
        nc_ctx_theme: "🎨 Tema Değiştir",
        nc_ctx_help: "📖 Yardım",
        nc_help_title: "📖 NCommander Kısayol ve Yardım Kılavuzu",
        nc_help_understood: "Anladım",
        nc_help_tab: "Sol ve Sağ paneller arasında geçiş yap",
        nc_help_arrows: "Dosya listesinde yukarı / aşağı hareket et",
        nc_help_enter: "Klasöre gir veya dosyayı varsayılan uygulamayla aç",
        nc_help_backspace: "Bir üst klasöre çık (..)",
        nc_help_space_ins: "Dosyayı seç / seçimi kaldır (Çoklu seçim)",
        nc_help_shift: "Aralık seçimi (Range selection)",
        nc_help_ctrl_click: "Öğeyi çoklu seçime ekle veya çıkar",
        nc_help_ctrl_a: "Listedeki tüm dosyaları seç",
        nc_help_ctrl_d: "Tüm seçimleri kaldır",
        nc_help_rclick: "Sağ tuş bağlam menüsünü aç",
        nc_help_f3: "Seçili dosyayı dahili görüntüleyicide aç",
        nc_help_f4: "Seçili metin dosyasını dahili düzenleyicide aç / kaydet",
        nc_help_f5: "Seçili dosya/klasörleri karşı panele kopyala",
        nc_help_f6: "Seçili dosya/klasörleri karşı panele taşı",
        nc_help_f7: "Aktif panelde yeni klasör oluştur",
        nc_help_f8: "Seçili dosya/klasörleri sil",
        nc_help_f9: "İki paneli karşılaştır ve farklı olanları seç",
        nc_help_f10: "Klasik NC Mavi ve Modern tema arasında geçiş yap",
        nc_view_title: "👁️ Dosya Görüntüleyici (F3)",
        nc_view_external: "🚀 Harici Uygulamada Aç",
        nc_view_close: "Kapat (ESC)",
        nc_edit_title: "✏️ Dosya Düzenleyici (F4)",
        nc_edit_status_hint: "Değişiklikleri kaydetmek için 'Kaydet' butonuna basın.",
        nc_edit_cancel: "Vazgeç (ESC)",
        nc_edit_save: "💾 Kaydet",
        nc_rename_title: "🏷️ Yeniden Adlandır / İsim Değiştir (F2)",
        nc_rename_label: "Yeni İsim:",
        nc_rename_placeholder: "Yeni İsim",
        nc_rename_cancel: "İptal",
        nc_rename_btn: "Değiştir",
        nc_select_item_to_rename: "İsim değiştirmek için geçerli bir dosya veya klasör seçin.",
        nc_mkdir_title: "📁 Yeni Klasör Oluştur (F7)",
        nc_mkdir_label: "Klasör Adı:",
        nc_mkdir_placeholder: "Yeni Klasör",
        nc_mkdir_cancel: "İptal",
        nc_mkdir_create: "Oluştur",
        nc_theme_title: "🎨 NCommander Renk & Tema Ayarları",
        nc_theme_presets: "Hazır Temalar:",
        nc_preset_classic: "Klasik NC",
        nc_preset_default: "Varsayılan (Açık)",
        nc_preset_dark: "Koyu (Dark)",
        nc_preset_midnight: "Gece Mavisi",
        nc_theme_custom_roles: "Özelleştirilebilir Renk Rolleri (Canlı Önizleme):",
        nc_theme_slots_title: "Kayıtlı Temalarım (5 Slot Saklama Alanı)",
        nc_theme_reset: "Varsayılana Sıfırla",
        nc_theme_ok: "Tamam",
        nc_slot: "Slot",
        nc_slot_empty: "Boş",
        nc_slot_load: "Yükle",
        nc_slot_save: "Kaydet",
        nc_slot_update_title: "Mevcut ayarları bu slota güncelle",
        nc_slot_del_title: "Slotu temizle",
        nc_role_panel_bg: "Panel Arka Planı",
        nc_role_panel_fg: "Panel Yazı Rengi",
        nc_role_selected_bg: "Seçili Öğe Arka Planı",
        nc_role_selected_fg: "Seçili Öğe Yazı Rengi",
        nc_role_active_border: "Aktif Panel Çerçevesi",
        nc_role_inactive_border: "Pasif Panel Çerçevesi",
        nc_role_window_bg: "Genel / Dış Arka Plan",
        nc_role_window_fg: "Genel Yazı Rengi",
        nc_confirm_delete: "Seçilen {count} öğeyi silmek istediğinize emin misiniz?",
        nc_confirm_delete_nonempty_single: "'{name}' klasörü dolu: {files} dosya, {dirs} alt klasör ({size}). İçindekilerle birlikte KALICI olarak silinecek. Devam edilsin mi?",
        nc_confirm_delete_nonempty_single_trash: "'{name}' klasörü dolu: {files} dosya, {dirs} alt klasör ({size}). İçindekilerle birlikte çöp kutusuna taşınacak. Devam edilsin mi?",
        nc_confirm_delete_nonempty_multi: "{count} öğe seçildi; bunlardan {nonEmpty} klasör dolu. Toplam {files} dosya, {dirs} alt klasör ({size}) KALICI olarak silinecek. Devam edilsin mi?",
        nc_confirm_delete_nonempty_multi_trash: "{count} öğe seçildi; bunlardan {nonEmpty} klasör dolu. Toplam {files} dosya, {dirs} alt klasör ({size}) çöp kutusuna taşınacak. Devam edilsin mi?",
        nc_confirm_delete_trash: "Seçilen {count} öğeyi çöp kutusuna taşımak istediğinize emin misiniz?",
        nc_delete_scanning: "Klasör içeriği denetleniyor…",
        nc_delete_summary_failed: "Seçilen klasörlerin içeriği tam olarak denetlenemedi ({count} öğe). Klasörler dolu olabilir ve içindekilerle birlikte silinecektir. Devam edilsin mi?",
        nc_delete_protected_path: "Korunan sistem klasörü silinemez: {path}",
        nc_confirm_delete_title: "Silme Onayı",
        nc_confirm_copy: "Seçilen {count} öğeyi karşı panele kopyalamak istiyor musunuz?",
        nc_confirm_copy_title: "Kopyalama Onayı",
        nc_confirm_move: "Seçilen {count} öğeyi karşı panele taşımak istiyor musunuz?",
        nc_confirm_move_title: "Taşıma Onayı",
        nc_prompt_select_pattern: "Dosya Seç (Desen)",
        nc_prompt_deselect_pattern: "Seçimi Kaldır (Desen)",
        nc_prompt_pattern_desc: "Desen belirtin (ör. *.txt, *.jpg, dosya*):",
        nc_alert_enter_folder_name: "Lütfen geçerli bir klasör adı girin.",
        nc_alert_user_menu: "Kullanıcı Menüsü: Hızlı komutlar ve araçlar bu menüden tetiklenecektir.",
        nc_alert_compare_equal: "Her iki panel de tamamen aynı içeriğe sahip!",
        nc_alert_compare_diff: "Karşılaştırma tamamlandı: {diffCount} farklı dosya tespit edildi ve seçildi.",
        nc_compare_title: "Karşılaştır (F9)",
        nc_my_computer: "Bu Bilgisayar",
        nc_local_disk: "Yerel Disk",
        nc_drive_suffix: "Sürücü",
        nc_col_menu_columns: "Kolonları Göster / Gizle",
        nc_col_menu_sort_by: "Sıralama Ölçütü",
        nc_col_menu_sort_asc: "Artan Sıralama (A-Z, Küçük-Büyük)",
        nc_col_menu_sort_desc: "Azalan Sıralama (Z-A, Büyük-Küçük)",
        nc_sort_name: "İsme Göre (Ctrl+F3)",
        nc_sort_ext: "Türe/Uzantıya Göre (Ctrl+F4)",
        nc_sort_date: "Tarihe Göre (Ctrl+F5)",
        nc_sort_size: "Boyuta Göre (Ctrl+F6)",
        btn_compare_favorites: "⭐ Favori Karşılaştırmalar",
        btn_compare_add_favorite: "➕ Favorilere Ekle",
        compare_history_title: "🕒 Son 10 Karşılaştırma Geçmişi",
        tooltip_compare_input_history: "Geçmiş 10 karşılaştırmayı açmak için çift tıklayın",
        modal_title_compare_favorites: "⭐ Favori Karşılaştırma Çiftleri",
        compare_favorites_hint: "💡 Karşılaştırma yapmak için bir çifte tıklayın. Silmek için sağ tıklayın veya sil butonunu kullanın.",
        compare_favorites_empty: "Henüz kaydedilmiş favori karşılaştırma çifti bulunmuyor.",
        btn_clear_all_favorites: "Tümünü Temizle",
        compare_fav_added_success: "⭐ Klasör çifti favorilere eklendi.",
        compare_fav_already_exists: "Bu klasör çifti zaten favorilerinizde ekli.",
        compare_fav_confirm_delete: "Bu favori karşılaştırma çifti silinsin mi?",
        compare_fav_confirm_clear_all: "Tüm favori karşılaştırmalar silinsin mi?",
        compare_history_empty: "Henüz karşılaştırma geçmişi kaydedilmedi.",
        compare_select_local_first: "Lütfen önce bir yerel klasör seçin.",
        nc_ctx_properties: "⚙️ Özellikler",
        nc_prop_title: "Özellikler: {name}",
        nc_prop_tab_general: "Genel",
        nc_prop_tab_details: "Ayrıntılar",
        nc_prop_tab_cloud: "Bulut Bilgileri",
        nc_prop_type: "Dosya Türü:",
        nc_prop_location: "Konum:",
        nc_prop_size: "Boyut:",
        nc_prop_size_on_disk: "Diskteki Boyut:",
        nc_prop_contains: "İçerik:",
        nc_prop_created: "Oluşturulma:",
        nc_prop_modified: "Değiştirilme:",
        nc_prop_accessed: "Son Erişim:",
        nc_prop_attributes: "Nitelikler:",
        nc_prop_permissions: "İzinler / Mod:",
        nc_prop_owner_group: "Sahip / Grup:",
        nc_prop_symlink_target: "Bağlantı Hedefi:",
        nc_prop_dimensions: "Piksel Boyutları:",
        nc_prop_md5: "MD5 Sağlama:",
        nc_prop_btn_calculate_hash: "Hesapla",
        nc_prop_drive_id: "Google Drive ID:",
        nc_prop_mime_type: "MIME Türü:",
        nc_prop_drive_owner: "Drive Sahibi:",
        nc_prop_drive_version: "Sürüm (Revision):",
        nc_prop_in_trash: "Çöp Kutusunda:",
        nc_prop_btn_open_web: "🌐 Tarayıcıda Aç",
        nc_prop_btn_copy: "Kopyala",
        nc_prop_copied: "Kopyalandı!",
        nc_prop_counting: "Hesaplanıyor...",
        nc_prop_items_selected: "{count} Öğe Seçildi",
        nc_prop_files_folders_summary: "{files} Dosya, {folders} Klasör",
        nc_ctx_share: "🔗 Paylaş",
        nc_ctx_share_open: "Paylaş…",
        nc_ctx_copy_link: "Bağlantıyı kopyala",
        ctx_drive_share: "🔗 Paylaş…",
        ctx_drive_copy_link: "🔗 Bağlantıyı kopyala",
        nc_share_title_single: "“{name}” öğesini paylaş",
        nc_share_title_multi: "{count} öğeyi paylaş",
        nc_share_close: "Kapat",
        nc_share_loading: "Paylaşım bilgileri yükleniyor…",
        nc_share_load_failed: "Paylaşım bilgileri alınamadı.",
        nc_share_working: "İşleniyor…",
        nc_share_folder_note: "Bu klasörün içindeki her şey de paylaşılır.",
        nc_share_multi_note: "Seçilen öğelerin hepsine aynı ayar uygulanır.",
        nc_share_no_permission: "Bu öğeyi paylaşma yetkiniz yok. Yalnızca bağlantıyı kopyalayabilirsiniz.",
        nc_share_add_title: "Kişi ekle",
        nc_share_emails_placeholder: "E-posta adresleri (virgül, noktalı virgül veya boşlukla ayırın)",
        nc_share_role_label: "Rol",
        nc_share_role_reader: "Görüntüleyen",
        nc_share_role_commenter: "Yorumcu",
        nc_share_role_writer: "Düzenleyen",
        nc_share_role_owner: "Sahip",
        nc_share_role_organizer: "Yönetici",
        nc_share_role_file_organizer: "İçerik yöneticisi",
        nc_share_notify: "Bildirim gönder",
        nc_share_message_placeholder: "İsteğe bağlı mesaj",
        nc_share_btn_add: "Paylaş",
        nc_share_no_emails: "En az bir e-posta adresi girin.",
        nc_share_invalid_emails: "Geçersiz e-posta adresi: {emails}",
        nc_share_people_title: "Erişimi olan kişiler",
        nc_share_no_people: "Henüz kimseyle paylaşılmadı.",
        nc_share_inherited: "devralınan erişim",
        nc_share_you: "siz",
        nc_share_group: "grup",
        nc_share_remove: "Erişimi kaldır",
        nc_share_remove_title: "Erişimi kaldır",
        nc_share_remove_confirm: "{who} kişisinin erişimi kaldırılsın mı?",
        nc_share_general_title: "Genel erişim",
        nc_share_ga_unselected: "Seçin…",
        nc_share_ga_restricted: "Kısıtlanmış",
        nc_share_ga_anyone: "Bağlantıya sahip herkes",
        nc_share_ga_domain: "{domain} alanındaki herkes",
        nc_share_ga_restricted_hint: "Yalnızca eklenen kişiler açabilir.",
        nc_share_ga_anyone_hint: "Bağlantıya sahip olan herkes açabilir.",
        nc_share_ga_domain_hint: "Alandaki herkes bağlantıyla açabilir.",
        nc_share_anyone_confirm: "Bağlantıya sahip olan herkes bu öğeye erişebilecek. Devam etmek istiyor musunuz?",
        nc_share_anyone_confirm_title: "Herkese açık paylaşım",
        nc_share_apply: "Uygula",
        nc_share_pick_access: "Lütfen bir genel erişim seçeneği seçin.",
        nc_share_btn_copy_link: "🔗 Bağlantıyı kopyala",
        nc_share_btn_done: "Bitti",
        nc_share_link_copied: "Bağlantı kopyalandı",
        nc_share_links_copied: "{count} bağlantı kopyalandı",
        nc_share_links_failed: "{count} öğenin bağlantısı alınamadı: {error}",
        nc_share_no_links: "Kopyalanacak bağlantı alınamadı.",
        nc_share_copy_failed: "Bağlantı panoya kopyalanamadı.",
        nc_share_results_title: "Sonuç",
        nc_share_result_ok: "✅ Tamam",
        nc_share_error_title: "Paylaşım hatası",
        nc_share_err_not_allowed: "Bu öğeyi paylaşma yetkiniz yok.",
        nc_share_err_invalid_sharing_request: "Paylaşım isteği geçersiz. Google hesabı olmayan adreslere bildirim göndermeden paylaşılamaz.",
        nc_share_err_policy_blocked: "Kuruluşunuzun politikası bu paylaşımı engelliyor.",
        nc_share_err_rate_limited: "Çok fazla istek gönderildi. Lütfen biraz sonra tekrar deneyin.",
        nc_share_err_not_found: "Öğe bulunamadı.",
        nc_share_err_invalid_email: "Geçersiz e-posta adresi.",
        nc_share_err_invalid_role: "Geçersiz rol.",
        nc_share_err_unsupported_source: "Paylaşım yalnızca Google Drive öğeleri için kullanılabilir.",
        nc_share_err_unknown: "Beklenmeyen bir hata oluştu.",
        nc_share_ga_foreign_hint: "Bu erişim başka bir alana ({domain}) ait. Başka bir seçenek seçmek bu alanın erişimini değiştirir.",
        nc_share_role_confirm: "Bağlantıya sahip olan herkes bu öğeyi \"{role}\" yetkisiyle kullanabilecek. Devam etmek istiyor musunuz?",
        nc_share_discoverable_warning: "Bu öğe şu anda herkese açık olarak (veya alan içinde) aranıp bulunabiliyor. Ayarı yeniden uygulamak öğeyi yalnızca bağlantıyla erişilebilir yapar."
    }
};

export function t(key, fallback = '') {
    if (state.translations && state.translations[key]) return state.translations[key];
    if (fallbackTranslations[state.currentLang] && fallbackTranslations[state.currentLang][key]) return fallbackTranslations[state.currentLang][key];
    if (fallbackTranslations['tr'] && fallbackTranslations['tr'][key]) return fallbackTranslations['tr'][key];
    return fallback || key;
}

export async function loadLanguage(langCode, onLangApplied) {
    state.currentLang = langCode || 'tr';
    const langSelector = document.getElementById('lang-selector');
    if (langSelector) langSelector.value = state.currentLang;

    if (state.currentLang === 'ar' || state.currentLang === 'fa') {
        document.body.setAttribute('dir', 'rtl');
    } else {
        document.body.removeAttribute('dir');
    }

    try {
        const jsonStr = await GetLanguageFile(state.currentLang);
        if (jsonStr) {
            state.translations = JSON.parse(jsonStr);
        } else {
            state.translations = fallbackTranslations[state.currentLang] || fallbackTranslations['tr'];
        }
    } catch (err) {
        state.translations = fallbackTranslations[state.currentLang] || fallbackTranslations['tr'];
    }

    applyTranslations();
    if (typeof onLangApplied === 'function') {
        onLangApplied();
    }
}

export function setupLanguageSelector(onLangChanged) {
    const langSelector = document.getElementById('lang-selector');
    if (!langSelector) return;

    langSelector.addEventListener('change', async (e) => {
        const selectedLang = e.target.value;
        await loadLanguage(selectedLang, onLangChanged);
    });
}

export function applyTranslations() {
    const elements = document.querySelectorAll('[data-i18n]');
    const langFallback = fallbackTranslations[state.currentLang] || {};
    const trFallback = fallbackTranslations['tr'] || {};

    elements.forEach(el => {
        const key = el.getAttribute('data-i18n');
        if (key) {
            const val = (state.translations && state.translations[key]) || langFallback[key] || trFallback[key];
            if (val) {
                if (key === 'app_title') {
                    const cleanVal = String(val).replace(/\s+v\d+(\.\d+)*$/i, '').trim();
                    el.textContent = `${cleanVal} v${APP_VERSION}`;
                } else {
                    el.textContent = val;
                }
            }
        }
    });

    // Translate placeholders if data-i18n-placeholder is used
    document.querySelectorAll('[data-i18n-placeholder]').forEach(el => {
        const key = el.getAttribute('data-i18n-placeholder');
        if (key) {
            const val = (state.translations && state.translations[key]) || langFallback[key] || trFallback[key];
            if (val) el.setAttribute('placeholder', val);
        }
    });

    // Translate titles if data-i18n-title is used
    document.querySelectorAll('[data-i18n-title]').forEach(el => {
        const key = el.getAttribute('data-i18n-title');
        if (key) {
            const val = (state.translations && state.translations[key]) || langFallback[key] || trFallback[key];
            if (val) el.setAttribute('title', val);
        }
    });

    const rawTitle = t('app_title', 'GDrive Araçları');
    const cleanTitle = String(rawTitle).replace(/\s+v\d+(\.\d+)*$/i, '').trim();
    const newTitle = `${cleanTitle} v${APP_VERSION}`;
    document.title = newTitle;
    try {
        WindowSetTitle(newTitle);
    } catch (e) {}
}
