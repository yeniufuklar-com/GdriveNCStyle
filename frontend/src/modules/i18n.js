import { GetLanguageFile } from '../../wailsjs/go/main/App.js';
import { WindowSetTitle } from '../../wailsjs/runtime/runtime.js';
import { state, APP_VERSION } from './state.js';

export const fallbackTranslations = {
    tr: {
        app_title: "Google Drive Senkronize Aracı",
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
        btn_settings: "⚙️ Ayarla",
        modal_title_settings: "⚙️ Uygulama Ayarları & Seçenekler",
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
        label_concurrent_workers: "⚡ Eşzamanlı İş Parçacığı (Worker):",
        label_max_speed: "🚀 Maksimum Hız Limiti (MB/s):",
        unit_workers: "İş Parçacığı",
        speed_unlimited_badge: "Sınırsız (Maksimum)",
        opt_speed_unlimited: "0 (Sınırsız)"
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
                    el.textContent = `${val} v${APP_VERSION}`;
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

    const newTitle = `${t('app_title', 'Google Drive Senkronize Aracı')} v${APP_VERSION}`;
    document.title = newTitle;
    try {
        WindowSetTitle(newTitle);
    } catch (e) {}
}
