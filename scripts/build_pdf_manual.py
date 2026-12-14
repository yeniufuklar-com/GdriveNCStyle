#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
GDrive Araçları - Kapsamlı ve Profesyonel PDF Kullanım Kılavuzu Oluşturucu
ReportLab Platypus kullanarak A4 boyutunda, Türkçe karakter uyumlu,
menüleri, özellikleri, kısayolları ve ayarları detaylı anlatan PDF üretir.
"""

import os
import sys
from PIL import Image as PILImage

from reportlab.lib.pagesizes import A4
from reportlab.lib import colors
from reportlab.platypus import (
    SimpleDocTemplate, Paragraph, Spacer, Image, Table, TableStyle, PageBreak, KeepTogether, HRFlowable
)
from reportlab.lib.styles import getSampleStyleSheet, ParagraphStyle
from reportlab.lib.enums import TA_CENTER, TA_LEFT, TA_RIGHT, TA_JUSTIFY
from reportlab.pdfbase import pdfmetrics
from reportlab.pdfbase.ttfonts import TTFont
from reportlab.pdfgen import canvas

# ----------------------------------------------------------------------
# Font Registration (Türkçe UTF-8 Desteği)
# ----------------------------------------------------------------------
def register_fonts():
    font_candidates = [
        ('/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf', 'AppFont'),
        ('/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf', 'AppFont-Bold'),
        ('/usr/share/fonts/truetype/dejavu/DejaVuSans-Oblique.ttf', 'AppFont-Italic'),
        ('/usr/share/fonts/truetype/liberation/LiberationSans-Regular.ttf', 'AppFont'),
        ('/usr/share/fonts/truetype/liberation/LiberationSans-Bold.ttf', 'AppFont-Bold'),
        ('/usr/share/fonts/truetype/liberation/LiberationSans-Italic.ttf', 'AppFont-Italic'),
    ]
    registered = set()
    for p, name in font_candidates:
        if os.path.exists(p) and name not in registered:
            pdfmetrics.registerFont(TTFont(name, p))
            registered.add(name)

# ----------------------------------------------------------------------
# Numbered Canvas (Sayfa X / Y ve Başlık/Altbilgi)
# ----------------------------------------------------------------------
class NumberedCanvas(canvas.Canvas):
    def __init__(self, *args, **kwargs):
        super(NumberedCanvas, self).__init__(*args, **kwargs)
        self._saved_page_states = []

    def showPage(self):
        self._saved_page_states.append(dict(self.__dict__))
        self._startPage()

    def save(self):
        num_pages = len(self._saved_page_states)
        for state in self._saved_page_states:
            self.__dict__.update(state)
            self.draw_page_decorations(num_pages)
            canvas.Canvas.showPage(self)
        canvas.Canvas.save(self)

    def draw_page_decorations(self, page_count):
        self.saveState()
        self.setFont("AppFont", 8.5)
        self.setFillColor(colors.HexColor("#64748b"))

        # Sayfa 1 (Kapak) hariç üstbilgi çiz
        if self._pageNumber > 1:
            self.drawString(42, 810, "GDrive Araçları v2.0.20 — Kapsamlı Kullanım Kılavuzu")
            self.setStrokeColor(colors.HexColor("#e2e8f0"))
            self.setLineWidth(0.75)
            self.line(42, 804, 553, 804)

        # Altbilgi (Tüm sayfalar)
        self.setStrokeColor(colors.HexColor("#e2e8f0"))
        self.setLineWidth(0.75)
        self.line(42, 45, 553, 45)

        page_str = f"Sayfa {self._pageNumber} / {page_count}"
        self.drawRightString(553, 32, page_str)
        self.drawString(42, 32, "© 2026 Yeni Ufuklar Bilgisayar Bilişim Teknolojileri. Tüm hakları saklıdır.")
        self.restoreState()


# ----------------------------------------------------------------------
# Helper: Resim Ekleme (Taşmasız, Orantılı ve Çerçeveli)
# ----------------------------------------------------------------------
def create_scaled_image(img_path, max_w=470, max_h=280, caption=""):
    if not os.path.exists(img_path):
        return None

    try:
        with PILImage.open(img_path) as im:
            orig_w, orig_h = im.size

        scale = min(max_w / orig_w, max_h / orig_h, 1.0)
        final_w = orig_w * scale
        final_h = orig_h * scale

        flowables = []
        flowables.append(Spacer(1, 4))
        flowables.append(Image(img_path, width=final_w, height=final_h))
        if caption:
            caption_style = ParagraphStyle(
                'ImgCaption',
                fontName='AppFont-Italic',
                fontSize=8.5,
                leading=11,
                alignment=TA_CENTER,
                textColor=colors.HexColor('#64748b'),
                spaceBefore=4,
                spaceAfter=6
            )
            flowables.append(Paragraph(f"{caption}", caption_style))
        else:
            flowables.append(Spacer(1, 4))

        return KeepTogether(flowables)
    except Exception as e:
        print(f"Görsel yüklenirken hata ({img_path}): {e}")
        return None

# ----------------------------------------------------------------------
# Helper: Callout Kutusu (Bilgi / Uyarı)
# ----------------------------------------------------------------------
def create_callout(text, title="BİLGİ / NOT", bg_hex="#f0f9ff", border_hex="#0284c7"):
    title_style = ParagraphStyle(
        'CalloutTitle',
        fontName='AppFont-Bold',
        fontSize=9,
        leading=12,
        textColor=colors.HexColor(border_hex),
        spaceAfter=2
    )
    body_style = ParagraphStyle(
        'CalloutBody',
        fontName='AppFont',
        fontSize=8.5,
        leading=12.5,
        textColor=colors.HexColor('#334155')
    )

    content = [
        Paragraph(f"<b>{title}</b>", title_style),
        Paragraph(text, body_style)
    ]

    t = Table([[content]], colWidths=[510])
    t.setStyle(TableStyle([
        ('BACKGROUND', (0, 0), (-1, -1), colors.HexColor(bg_hex)),
        ('LEFTPADDING', (0, 0), (-1, -1), 10),
        ('RIGHTPADDING', (0, 0), (-1, -1), 10),
        ('TOPPADDING', (0, 0), (-1, -1), 6),
        ('BOTTOMPADDING', (0, 0), (-1, -1), 6),
        ('LINEBEFORE', (0, 0), (0, -1), 3.5, colors.HexColor(border_hex)),
        ('BOX', (0, 0), (-1, -1), 0.5, colors.HexColor("#e2e8f0")),
    ]))
    return t

# ----------------------------------------------------------------------
# Ana Belge Oluşturucu
# ----------------------------------------------------------------------
def build_manual_pdf(workspace_dir):
    register_fonts()

    output_pdf = os.path.join(workspace_dir, "KULLANIM_KILAVUZU.pdf")
    doc = SimpleDocTemplate(
        output_pdf,
        pagesize=A4,
        leftMargin=38,
        rightMargin=38,
        topMargin=44,
        bottomMargin=44
    )

    # Özel Stiller
    title_style = ParagraphStyle(
        'DocTitle',
        fontName='AppFont-Bold',
        fontSize=18,
        leading=22,
        textColor=colors.HexColor('#1e3a8a'),
        alignment=TA_LEFT,
        spaceAfter=3
    )
    subtitle_style = ParagraphStyle(
        'DocSubTitle',
        fontName='AppFont',
        fontSize=10,
        leading=14,
        textColor=colors.HexColor('#475569'),
        alignment=TA_LEFT,
        spaceAfter=10
    )
    h1_style = ParagraphStyle(
        'H1',
        fontName='AppFont-Bold',
        fontSize=12.5,
        leading=16,
        textColor=colors.HexColor('#1d4ed8'),
        spaceBefore=10,
        spaceAfter=5,
        keepWithNext=True
    )
    h2_style = ParagraphStyle(
        'H2',
        fontName='AppFont-Bold',
        fontSize=10.5,
        leading=13.5,
        textColor=colors.HexColor('#0f766e'),
        spaceBefore=8,
        spaceAfter=3,
        keepWithNext=True
    )
    body_style = ParagraphStyle(
        'Body',
        fontName='AppFont',
        fontSize=9,
        leading=13,
        textColor=colors.HexColor('#1e293b'),
        spaceAfter=5,
        alignment=TA_JUSTIFY
    )
    bullet_style = ParagraphStyle(
        'Bullet',
        fontName='AppFont',
        fontSize=9,
        leading=12.5,
        textColor=colors.HexColor('#1e293b'),
        leftIndent=12,
        spaceAfter=2.5
    )
    table_cell_style = ParagraphStyle(
        'TableCell',
        fontName='AppFont',
        fontSize=8,
        leading=11,
        textColor=colors.HexColor('#1e293b')
    )
    table_hdr_style = ParagraphStyle(
        'TableHdr',
        fontName='AppFont-Bold',
        fontSize=8.5,
        leading=11.5,
        textColor=colors.white
    )

    story = []

    # ------------------------------------------------------------------
    # Başlık Alanı
    # ------------------------------------------------------------------
    story.append(Paragraph("📖 GDrive Araçları — Kapsamlı Kullanım Kılavuzu", title_style))
    story.append(Paragraph("Google Drive, Yerel Disk ve FTP/SFTP Çift Panelli Dosya Yönetim ve Aynalama Aracı • Sürüm v2.0.20", subtitle_style))
    story.append(HRFlowable(width="100%", thickness=1.5, color=colors.HexColor('#2563eb'), spaceBefore=0, spaceAfter=8))

    # ------------------------------------------------------------------
    # 1. Programın Amacı ve Temel Yetenekleri
    # ------------------------------------------------------------------
    story.append(Paragraph("1. Program Ne İşe Yarar?", h1_style))
    story.append(Paragraph(
        "<b>GDrive Araçları</b>, bulut depolama (Google Drive), yerel bilgisayarınız ve uzak sunucular (FTP/SFTP) arasındaki transfer, yedekleme ve yönetim işlemlerini tek bir güvenli, sade ve performanslı arayüzde bir araya getiren profesyonel bir masaüstü uygulamasıdır:",
        body_style
    ))
    story.append(Paragraph("• <b>Çift Panelli NCommander:</b> Yerel diskleriniz (C:, D:, USB), birden fazla Google Drive hesabı ve FTP/SFTP sunucuları arasında sürükle-bırak veya tek tuşla (F5/F6) hızlı transfer.", bullet_style))
    story.append(Paragraph("• <b>Toplu İndirme ve Yükleme:</b> Klasör yapısını ve orijinal dosya değiştirilme tarihlerini birebir koruyarak çok iş parçacıklı (Multi-worker) aktarım.", bullet_style))
    story.append(Paragraph("• <b>Karşılaştırma ve Fark Analizi:</b> Yerel klasör ile bulut klasörünü boyut, MD5 ve tarih bazlı karşılaştırıp eksik/farklı dosyaları renklerle listeleme.", bullet_style))
    story.append(Paragraph("• <b>Gmail Ek Arşivleyici:</b> Gelen kutusundaki fatura ve belgeleri filtreleyip görsel e-posta gövdesiyle birlikte doğrudan Drive'a yedekleme.", bullet_style))
    story.append(Paragraph("• <b>Mükerrer Dosya ve Klasör Temizliği:</b> Çift kopyalanmış klasörleri ve aynı içerikli dosyaları güvenle tespit edip tek klasörde birleştirme.", bullet_style))

    story.append(Spacer(1, 4))

    # ------------------------------------------------------------------
    # 2. Kurulum ve İlk Açılış
    # ------------------------------------------------------------------
    story.append(Paragraph("2. Kurulum ve İlk Çalıştırma", h1_style))
    story.append(Paragraph(
        "Program taşınabilir mimaridedir ve harici bir veritabanı gerektirmez. İlk çalıştığında çalışma dizininde <code>lang/</code> (9 dil dosyası), <code>logs/</code> (işlem kayıtları) ve <code>tokens/</code> (şifrelenmiş oturumlar) klasörlerini otomatik hazırlar.",
        body_style
    ))

    story.append(Paragraph("Google Drive Bağlantısı (3 Kolay Adım):", h2_style))
    story.append(Paragraph("1. Sağ üst menüdeki <b>'❓ Kurulum Rehberi'</b> butonuna tıklayın.", bullet_style))
    story.append(Paragraph("2. Google Cloud Konsolu'ndan aldığınız <code>credentials.json</code> dosyasını <b>'Dosya Seç ve İçe Aktar'</b> ile programa tanıtın.", bullet_style))
    story.append(Paragraph("3. <b>'Google Hesabı Ekle'</b> butonuna basarak tarayıcıda açılan ekranda onay verin.", bullet_style))

    story.append(create_callout(
        "Kendi OAuth <code>credentials.json</code> dosyanızı kullandığınız için Google ilk girişte <i>'Uygulama doğrulanmadı'</i> uyarısı gösterebilir. <b>'Gelişmiş'</b> linkine tıklayıp <b>'Uygulamaya Git'</b> seçeneğiyle güvenle onaylayabilirsiniz. Kimlik ve oturum verileriniz AES-256 ile yalnızca kendi cihazınızda saklanır; hiçbir 3. taraf sunucuya gönderilmez.",
        title="GÜVENLİK VE GİZLİLİK",
        bg_hex="#f8fafc",
        border_hex="#3b82f6"
    ))

    # NCommander Ekran Görüntüsü
    img1 = create_scaled_image(
        os.path.join(workspace_dir, "docs/img/ncommander_overview.png"),
        max_w=480,
        max_h=240,
        caption="Şekil 1: NCommander Çift Panelli Arayüzü (Sol: Yerel Disk, Sağ: FTP Sunucusu)"
    )
    if img1:
        story.append(img1)

    story.append(PageBreak())

    # ------------------------------------------------------------------
    # 3. Üst Menü Çubuğu ve Genel Menüler
    # ------------------------------------------------------------------
    story.append(Paragraph("3. Üst Menü Çubuğu ve Ekranlar", h1_style))
    story.append(Paragraph(
        "Uygulamanın en üstünde ana sekmeler ve global ayar butonları yer alır. Buradaki her bir butonun işlevi aşağıda özetlenmiştir:",
        body_style
    ))

    menu_table_data = [
        [Paragraph("Menü / Buton", table_hdr_style), Paragraph("İşlev ve Açıklama", table_hdr_style)],
        [Paragraph("<b>📂 NCommander</b>", table_cell_style), Paragraph("Klasik iki panelli ana dosya yöneticisi. Yerel disk, Drive ve FTP/SFTP arasında doğrudan aktarım sağlar.", table_cell_style)],
        [Paragraph("<b>⬇️ GDrive'dan Lokale</b>", table_cell_style), Paragraph("Drive klasör ağacından seçtiğiniz klasör ve dosyaları bilgisayarınıza topluca indirir.", table_cell_style)],
        [Paragraph("<b>⬆️ Lokalden GDrive'a</b>", table_cell_style), Paragraph("Bilgisayarınızdaki dosya veya klasörleri sürükle-bırak ile Drive'a topluca yükler.", table_cell_style)],
        [Paragraph("<b>⚖️ Karşılaştır</b>", table_cell_style), Paragraph("Yerel klasör ile Drive klasörünü boyut, tarih ve içerik olarak karşılaştırıp farkları renkli listeler.", table_cell_style)],
        [Paragraph("<b>✉️ Gmail Ekleri</b>", table_cell_style), Paragraph("Gelen kutusundaki e-posta eklerini ve e-posta görsellerini otomatik filtreleyip Drive'a arşivler.", table_cell_style)],
        [Paragraph("<b>🌐 Dil Seçimi</b>", table_cell_style), Paragraph("9 farklı dil arasında anında geçiş yapar (Türkçe, İngilizce, Almanca, Fransızca vb.).", table_cell_style)],
        [Paragraph("<b>⚙️ Ayarlar</b>", table_cell_style), Paragraph("Eşzamanlı iş parçacığı (worker) sayısı, hız limiti, günlük klasörü açma ve anahtar sıfırlama ayarları.", table_cell_style)],
        [Paragraph("<b>❓ Kurulum Rehberi</b>", table_cell_style), Paragraph("Google API credentials yükleme, hesap bağlama ve yetkilendirme adımları sihirbazı.", table_cell_style)],
    ]

    t_menus = Table(menu_table_data, colWidths=[120, 390])
    t_menus.setStyle(TableStyle([
        ('BACKGROUND', (0, 0), (-1, 0), colors.HexColor("#1e3a8a")),
        ('ALIGN', (0, 0), (-1, -1), 'LEFT'),
        ('VALIGN', (0, 0), (-1, -1), 'MIDDLE'),
        ('TOPPADDING', (0, 0), (-1, -1), 4),
        ('BOTTOMPADDING', (0, 0), (-1, -1), 4),
        ('LEFTPADDING', (0, 0), (-1, -1), 6),
        ('RIGHTPADDING', (0, 0), (-1, -1), 6),
        ('ROWBACKGROUNDS', (0, 1), (-1, -1), [colors.white, colors.HexColor("#f8fafc")]),
        ('GRID', (0, 0), (-1, -1), 0.5, colors.HexColor("#cbd5e1")),
    ]))
    story.append(t_menus)

    story.append(Spacer(1, 8))

    # ------------------------------------------------------------------
    # 4. NCommander Özellikleri ve Detayları
    # ------------------------------------------------------------------
    story.append(Paragraph("4. NCommander (Dosya Yöneticisi) Ayrıntıları", h1_style))
    story.append(Paragraph(
        "NCommander, klasik Norton Commander konseptini modern bulut API'leriyle birleştirir. Her iki panel de bağımsız kaynak seçicisine sahiptir:",
        body_style
    ))
    story.append(Paragraph("• <b>Kaynak Seçimi:</b> Panel başlığındaki açılır menüden <i>Yerel Disk</i>, <i>Google Drive (Hesap Seçimli)</i> veya <i>Uzak Sunucu (FTP/SFTP Profili)</i> seçilebilir.", bullet_style))
    story.append(Paragraph("• <b>★ Favoriler Menüsü:</b> Sık kullandığınız yerel veya uzak klasörleri favorilere ekleyerek tek tıkla o dizine geçebilirsiniz (Veriler <code>favorites.json</code> dosyasında saklanır).", bullet_style))
    story.append(Paragraph("• <b>.ZIP Arşiv Gezgini:</b> ZIP dosyalarına klasör gibi çift tıklayıp içine girebilir, tek bir dosyayı diğer panele çıkarabilirsiniz.", bullet_style))
    story.append(Paragraph("• <b>Akıllı Arama ve Filtreleme:</b> Arama çubuğuna <code>*.pdf</code> yazarak sadece belgeleri listeleyebilir, <code>d:foto</code> yazarak sadece klasörleri süzebilirsiniz.", bullet_style))
    story.append(Paragraph("• <b>Çakışma Politikaları:</b> Kopyalama penceresinde aynı isimde dosya varsa: <i>Akıllı Atla (boyut/tarih aynıysa geç)</i>, <i>Üzerine Yaz</i>, <i>Yeniyse Güncelle</i> veya <i>İkisini de Koru (numaralandır)</i> seçilebilir.", bullet_style))

    story.append(Spacer(1, 8))

    # ------------------------------------------------------------------
    # 5. İndirme, Yükleme ve Karşılaştırma Sekmeleri
    # ------------------------------------------------------------------
    story.append(Paragraph("5. İndirme, Yükleme ve Karşılaştırma", h1_style))
    story.append(Paragraph(
        "<b>GDrive'dan Lokale:</b> Klasör ağacını hiyerarşik olarak gezip kutucukları işaretleyin. 'İndirmeyi Başlat' butonuna bastığınızda seçilen tüm öğeler klasör yapısı korunarak arka planda indirilir.",
        body_style
    ))
    story.append(Paragraph(
        "<b>Lokalden GDrive'a:</b> Bilgisayarınızdaki dosya veya klasörleri ekleyin veya sürükleyip bırakın. Drive'daki hedef klasörü seçip 'Yüklemeyi Başlat' diyerek güvenle aktarın.",
        body_style
    ))
    story.append(Paragraph(
        "<b>Karşılaştır & Fark Analizi:</b> Yerel klasör ile Drive klasörünü eşleştirdiğinizde dosya durumları renk kodlarıyla listelenir:",
        body_style
    ))
    story.append(Paragraph("• 🟢 <b>Sadece Yerelde Var:</b> Buluta henüz yüklenmemiş yeni dosyalar.", bullet_style))
    story.append(Paragraph("• 🔵 <b>Sadece Drive'da Var:</b> Bilgisayarınızda eksik olan dosyalar.", bullet_style))
    story.append(Paragraph("• 🟡 <b>Farklı Boyut / Tarih:</b> İki tarafta da bulunan ancak içeriği değişmiş dosyalar.", bullet_style))
    story.append(Paragraph("• ⚪ <b>Birebir Aynı:</b> Her iki tarafta da tam eşleşen dosyalar.", bullet_style))

    story.append(PageBreak())

    # ------------------------------------------------------------------
    # 6. Gmail Ek Kaydedici
    # ------------------------------------------------------------------
    story.append(Paragraph("6. Gmail Ek Kaydedici", h1_style))
    story.append(Paragraph(
        "Gelen kutunuzdaki fatura, dekont, sözleşme ve fotoğrafları otomatik olarak ayıklayıp Drive klasörünüze arşivler:",
        body_style
    ))
    story.append(Paragraph("• <b>Esnek Filtreler:</b> Son 30 gün veya özel tarih aralığı, belirli gönderici (örn: <code>fatura@firma.com</code>) veya belirli dosya uzantıları (<code>pdf, xlsx, docx, jpg</code>).", bullet_style))
    story.append(Paragraph("• <b>E-posta Görseli:</b> E-postanın gövde metnini görsel (PNG) olarak kaydederek eklerin yanına yerleştirir.", bullet_style))
    story.append(Paragraph("• <b>Etiketleme:</b> Mükerrer işlemeyi engellemek için işlenen e-postalara otomatik <i>'Drive'a Kaydedildi'</i> Gmail etiketi uygulanır.", bullet_style))

    # Gmail Ekran Görüntüsü
    img2 = create_scaled_image(
        os.path.join(workspace_dir, "docs/img/gmail_tab_hd.png"),
        max_w=480,
        max_h=230,
        caption="Şekil 2: Gmail Ek Kaydedici Filtreleme ve Yapılandırma Ekranı"
    )
    if img2:
        story.append(img2)

    story.append(Spacer(1, 6))

    # ------------------------------------------------------------------
    # 7. Klavye Kısayolları Tablosu
    # ------------------------------------------------------------------
    story.append(Paragraph("7. Klavye Kısayolları Referans Tablosu", h1_style))
    story.append(Paragraph("NCommander panelinde farenin yanı sıra klavye ile çok daha hızlı çalışabilirsiniz:", body_style))

    table_data = [
        [Paragraph("Kısayol", table_hdr_style), Paragraph("İşlem", table_hdr_style), Paragraph("Açıklama", table_hdr_style)],
        [Paragraph("<b>Tab</b>", table_cell_style), Paragraph("Panel Değiştir", table_cell_style), Paragraph("Sol ve sağ panel arasında odak geçişi yapar.", table_cell_style)],
        [Paragraph("<b>Space / Ins</b>", table_cell_style), Paragraph("Öğe Seç / Kaldır", table_cell_style), Paragraph("İmleçteki dosyayı seçer ve bir alt satıra geçer.", table_cell_style)],
        [Paragraph("<b>Shift + Click</b>", table_cell_style), Paragraph("Aralık Seç", table_cell_style), Paragraph("İki dosya arasındaki tüm öğeleri topluca seçer.", table_cell_style)],
        [Paragraph("<b>Enter</b>", table_cell_style), Paragraph("Aç / Klasöre Gir", table_cell_style), Paragraph("Klasöre veya zip içine girer; dosyayı varsayılan programla açar.", table_cell_style)],
        [Paragraph("<b>Backspace</b>", table_cell_style), Paragraph("Üst Klasör", table_cell_style), Paragraph("Bir üst dizine veya sürücü listesine döner.", table_cell_style)],
        [Paragraph("<b>F1</b>", table_cell_style), Paragraph("Yardım", table_cell_style), Paragraph("Kısayol ve yardım penceresini açar.", table_cell_style)],
        [Paragraph("<b>F2</b>", table_cell_style), Paragraph("Yeniden Adlandır", table_cell_style), Paragraph("Seçili dosya veya klasörün adını değiştirir.", table_cell_style)],
        [Paragraph("<b>F3</b>", table_cell_style), Paragraph("Önizle", table_cell_style), Paragraph("Metin, resim, ses ve PDF dosyalarını görüntüler.", table_cell_style)],
        [Paragraph("<b>F4</b>", table_cell_style), Paragraph("Düzenle", table_cell_style), Paragraph("Metin dosyasını yerleşik editör ile düzenler.", table_cell_style)],
        [Paragraph("<b>F5</b>", table_cell_style), Paragraph("Kopyala", table_cell_style), Paragraph("Seçili öğeleri aktif olmayan diğer panele kopyalar.", table_cell_style)],
        [Paragraph("<b>F6</b>", table_cell_style), Paragraph("Taşı", table_cell_style), Paragraph("Seçili öğeleri diğer panele taşır (kaynaktan siler).", table_cell_style)],
        [Paragraph("<b>F7</b>", table_cell_style), Paragraph("Yeni Klasör", table_cell_style), Paragraph("Geçerli dizinde yeni klasör oluşturur.", table_cell_style)],
        [Paragraph("<b>F8 / Delete</b>", table_cell_style), Paragraph("Sil", table_cell_style), Paragraph("Seçili öğeleri siler (onay penceresi açılır).", table_cell_style)],
        [Paragraph("<b>F9</b>", table_cell_style), Paragraph("Karşılaştır", table_cell_style), Paragraph("İki paneldeki klasörleri birbiriyle karşılaştırır.", table_cell_style)],
        [Paragraph("<b>F10</b>", table_cell_style), Paragraph("Tema Ayarı", table_cell_style), Paragraph("Renk paletini ve tema slotlarını özelleştirir.", table_cell_style)],
    ]

    t_shortcuts = Table(table_data, colWidths=[75, 105, 330])
    t_shortcuts.setStyle(TableStyle([
        ('BACKGROUND', (0, 0), (-1, 0), colors.HexColor("#1e3a8a")),
        ('ALIGN', (0, 0), (-1, -1), 'LEFT'),
        ('VALIGN', (0, 0), (-1, -1), 'MIDDLE'),
        ('TOPPADDING', (0, 0), (-1, -1), 3),
        ('BOTTOMPADDING', (0, 0), (-1, -1), 3),
        ('LEFTPADDING', (0, 0), (-1, -1), 5),
        ('RIGHTPADDING', (0, 0), (-1, -1), 5),
        ('ROWBACKGROUNDS', (0, 1), (-1, -1), [colors.white, colors.HexColor("#f8fafc")]),
        ('GRID', (0, 0), (-1, -1), 0.5, colors.HexColor("#cbd5e1")),
    ]))
    story.append(t_shortcuts)

    story.append(Spacer(1, 8))

    # ------------------------------------------------------------------
    # 8. Ayarlar, Dosya Yapısı ve SSS
    # ------------------------------------------------------------------
    story.append(Paragraph("8. Yapılandırma Dosyaları ve Ayarlar", h1_style))
    story.append(Paragraph(
        "Program tüm yapılandırma ve durum bilgilerini uygulama dizininde JSON formatında tutar:",
        body_style
    ))
    story.append(Paragraph("• <code>config.json</code>: Genel uygulama ayarları (hız sınırı, worker sayısı, aktif dil).", bullet_style))
    story.append(Paragraph("• <code>accounts.json</code>: Bağlı Google Drive hesaplarının profilleri.", bullet_style))
    story.append(Paragraph("• <code>remote_profiles.json</code>: Kayıtlı FTP / SFTP sunucu bağlantı profilleri.", bullet_style))
    story.append(Paragraph("• <code>favorites.json</code>: NCommander hızlı erişim favorileri (<code>nc_favorites</code>) ve Karşılaştırma çiftleri (<code>compare_favorites</code>).", bullet_style))
    story.append(Paragraph("• <code>logs/</code>: Günlük bazlı detaylı işlem ve hata kayıtları (Ayarlar menüsünden tek tıkla açılabilir).", bullet_style))

    story.append(Spacer(1, 6))

    story.append(Paragraph("9. Sıkça Sorulan Sorular (SSS)", h1_style))
    story.append(Paragraph("<b>S: İnternet kesilirse dosya aktarımı ne olur?</b><br/>C: Program otomatik yeniden deneme (exponential backoff) özelliğine sahiptir. Bağlantı tekrar sağlandığında 'Akıllı Atla' modu sayesinde tamamlanmış dosyalar tekrar aktarılmaz, sadece eksik kalanlar tamamlanır.", body_style))
    story.append(Paragraph("<b>S: FTP sunucusundan doğrudan Google Drive'a kopyalama yapabilir miyim?</b><br/>C: Evet. Sol panele FTP sunucunuzu, sağ panele Google Drive hesabınızı açıp F5 (Kopyala) tuşuna basarak doğrudan sunucudan buluta aktarım gerçekleştirebilirsiniz.", body_style))

    # Belgeyi Oluştur
    print(f"PDF derleniyor: {output_pdf}")
    doc.build(story, canvasmaker=NumberedCanvas)
    print("✅ Profesyonel PDF başarıyla oluşturuldu!")

if __name__ == "__main__":
    workspace = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
    build_manual_pdf(workspace)
