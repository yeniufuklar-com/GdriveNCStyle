#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
GDrive Araçları - Profesyonel Resimli PDF Kullanım Kılavuzu Oluşturucu
ReportLab Platypus kullanarak A4 boyutunda, sayfa taşması ve görsel bozulması olmayan PDF üretir.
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
            self.drawString(42, 810, "GDrive Araçları v2.0.16 — Kullanım Kılavuzu")
            self.setStrokeColor(colors.HexColor("#e2e8f0"))
            self.setLineWidth(0.75)
            self.line(42, 804, 553, 804)

        # Altbilgi (Tüm sayfalar)
        self.setStrokeColor(colors.HexColor("#e2e8f0"))
        self.setLineWidth(0.75)
        self.line(42, 45, 553, 45)

        page_str = f"Sayfa {self._pageNumber} / {page_count}"
        self.drawRightString(553, 32, page_str)
        self.drawString(42, 32, "© 2026 GDrive Araçları. Tüm hakları saklıdır.")
        self.restoreState()


# ----------------------------------------------------------------------
# Helper: Resim Ekleme (Taşmasız, Orantılı ve Çerçeveli)
# ----------------------------------------------------------------------
def create_scaled_image(img_path, max_w=470, max_h=380, caption=""):
    if not os.path.exists(img_path):
        return None

    try:
        with PILImage.open(img_path) as im:
            orig_w, orig_h = im.size

        scale = min(max_w / orig_w, max_h / orig_h, 1.0)
        final_w = orig_w * scale
        final_h = orig_h * scale

        flowables = []
        flowables.append(Spacer(1, 6))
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
                spaceAfter=8
            )
            flowables.append(Paragraph(f"{caption}", caption_style))
        else:
            flowables.append(Spacer(1, 6))

        return KeepTogether(flowables)
    except Exception as e:
        print(f"Görsel yüklenirken hata ({img_path}): {e}")
        return None

# ----------------------------------------------------------------------
# Helper: Callout Kutusu (Bilgi / Uyarı)
# ----------------------------------------------------------------------
def create_callout(text, title="İPUCU / NOT", bg_hex="#f0f9ff", border_hex="#0284c7"):
    title_style = ParagraphStyle(
        'CalloutTitle',
        fontName='AppFont-Bold',
        fontSize=9.5,
        leading=12,
        textColor=colors.HexColor(border_hex),
        spaceAfter=3
    )
    body_style = ParagraphStyle(
        'CalloutBody',
        fontName='AppFont',
        fontSize=9,
        leading=13,
        textColor=colors.HexColor('#334155')
    )

    content = [
        Paragraph(f"<b>{title}</b>", title_style),
        Paragraph(text, body_style)
    ]

    t = Table([[content]], colWidths=[500])
    t.setStyle(TableStyle([
        ('BACKGROUND', (0, 0), (-1, -1), colors.HexColor(bg_hex)),
        ('LEFTPADDING', (0, 0), (-1, -1), 12),
        ('RIGHTPADDING', (0, 0), (-1, -1), 12),
        ('TOPPADDING', (0, 0), (-1, -1), 8),
        ('BOTTOMPADDING', (0, 0), (-1, -1), 8),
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
        leftMargin=42,
        rightMargin=42,
        topMargin=48,
        bottomMargin=48
    )

    styles = getSampleStyleSheet()

    # Özel Stiller
    title_style = ParagraphStyle(
        'DocTitle',
        fontName='AppFont-Bold',
        fontSize=20,
        leading=24,
        textColor=colors.HexColor('#1e3a8a'),
        alignment=TA_LEFT,
        spaceAfter=4
    )
    subtitle_style = ParagraphStyle(
        'DocSubTitle',
        fontName='AppFont',
        fontSize=11,
        leading=15,
        textColor=colors.HexColor('#475569'),
        alignment=TA_LEFT,
        spaceAfter=14
    )
    h1_style = ParagraphStyle(
        'H1',
        fontName='AppFont-Bold',
        fontSize=13.5,
        leading=17,
        textColor=colors.HexColor('#1d4ed8'),
        spaceBefore=14,
        spaceAfter=6,
        keepWithNext=True
    )
    h2_style = ParagraphStyle(
        'H2',
        fontName='AppFont-Bold',
        fontSize=11,
        leading=14,
        textColor=colors.HexColor('#0f766e'),
        spaceBefore=10,
        spaceAfter=4,
        keepWithNext=True
    )
    body_style = ParagraphStyle(
        'Body',
        fontName='AppFont',
        fontSize=9.5,
        leading=14,
        textColor=colors.HexColor('#1e293b'),
        spaceAfter=6,
        alignment=TA_JUSTIFY
    )
    bullet_style = ParagraphStyle(
        'Bullet',
        fontName='AppFont',
        fontSize=9.5,
        leading=13.5,
        textColor=colors.HexColor('#1e293b'),
        leftIndent=14,
        spaceAfter=3
    )
    table_cell_style = ParagraphStyle(
        'TableCell',
        fontName='AppFont',
        fontSize=8.5,
        leading=11.5,
        textColor=colors.HexColor('#1e293b')
    )
    table_hdr_style = ParagraphStyle(
        'TableHdr',
        fontName='AppFont-Bold',
        fontSize=9,
        leading=12,
        textColor=colors.white
    )

    story = []

    # ------------------------------------------------------------------
    # Başlık Alanı
    # ------------------------------------------------------------------
    story.append(Paragraph("📖 GDrive Araçları — Kullanım Kılavuzu", title_style))
    story.append(Paragraph("Google Drive, Yerel Disk ve FTP/SFTP Çift Panelli Dosya Yönetim ve Yedekleme Aracı • Sürüm v2.0.16", subtitle_style))
    story.append(HRFlowable(width="100%", thickness=1.5, color=colors.HexColor('#2563eb'), spaceBefore=0, spaceAfter=12))

    # ------------------------------------------------------------------
    # 1. Program Ne İşe Yarar?
    # ------------------------------------------------------------------
    story.append(Paragraph("1. Program Ne İşe Yarar?", h1_style))
    story.append(Paragraph(
        "<b>GDrive Araçları</b>, bulut depolama, yerel bilgisayarınız ve uzak sunucular arasındaki tüm transfer ve yönetim işlemlerini tek bir sade arayüzde toplayan gelişmiş bir masaüstü uygulamasıdır:",
        body_style
    ))
    story.append(Paragraph("• <b>Çift Panelli NCommander Yönetimi:</b> Bilgisayarınız (C:, D:, USB), Google Drive hesaplarınız ve FTP/SFTP web sunucularınız arasında hızlı dosya kopyalama/taşıma.", bullet_style))
    story.append(Paragraph("• <b>Toplu İndirme ve Yükleme:</b> Klasör hiyerarşisini ve dosya tarihlerini bozmadan çok kanallı (Multi-worker) yüksek hızlı senkronizasyon.", bullet_style))
    story.append(Paragraph("• <b>Fark Analizi (Karşılaştırma):</b> Yerel klasör ile bulut klasörünü boyut, MD5 ve tarih bazlı karşılaştırıp eksik/farklı dosyaları renklerle gösterme.", bullet_style))
    story.append(Paragraph("• <b>Gmail Eklerini Otomatik Arşivleme:</b> Fatura, dekont ve ekleri filtreleyip e-posta metnini görsel olarak kaydederek Google Drive'a arşivleme.", bullet_style))
    story.append(Paragraph("• <b>Mükerrer Temizliği:</b> Çift kopyalanmış klasörleri ve aynı içerikli dosyaları güvenle birleştirme.", bullet_style))

    story.append(Spacer(1, 8))

    # ------------------------------------------------------------------
    # 2. İlk Açılış ve Kurulum Rehberi (Görselli)
    # ------------------------------------------------------------------
    story.append(Paragraph("2. İlk Açılış ve Kolay Kurulum", h1_style))
    story.append(Paragraph(
        "Program taşınabilir (standalone) yapıdadır; ek bir kurulum veya veritabanı gerektirmez. İlk çalıştırmada <code>lang/</code> (diller), <code>logs/</code> (günlükler) ve <code>tokens/</code> (oturumlar) klasörlerini kendisi hazırlar.",
        body_style
    ))

    story.append(Paragraph("Google Hesabı Bağlama (3 Adım):", h2_style))
    story.append(Paragraph("1. Sağ üstteki <b>'❓ Kurulum Rehberi'</b> butonuna tıklayın.", bullet_style))
    story.append(Paragraph("2. Google Cloud Konsolu'ndan indirdiğiniz <code>credentials.json</code> dosyasını <b>'Dosya Seç ve İçe Aktar'</b> butonuyla programa tanıtın.", bullet_style))
    story.append(Paragraph("3. <b>'Google Hesabı Ekle'</b> butonuna basarak tarayıcınızda açılan ekranda Google hesabınıza onay verin.", bullet_style))

    story.append(create_callout(
        "Kendi OAuth <code>credentials.json</code> dosyanızı kullandığınız için Google ilk girişte <i>'Uygulama doğrulanmadı'</i> uyarısı gösterebilir. <b>'Gelişmiş'</b> linkine basıp <b>'Uygulamaya Git'</b> seçeneğiyle güvenle onaylayabilirsiniz. Şifreleriniz ve anahtarlarınız tamamen kendi cihazınızda (0600 izinli) saklanır.",
        title="GÜVENLİK NOTU",
        bg_hex="#f8fafc",
        border_hex="#3b82f6"
    ))

    # NCommander Genel Ekran Görüntüsü
    img1 = create_scaled_image(
        os.path.join(workspace_dir, "docs/img/ncommander_overview.png"),
        max_w=470,
        max_h=320,
        caption="Şekil 1: NCommander Çift Panelli Ana Ekranı (Sol: Yerel Disk, Sağ: FTP Sunucusu)"
    )
    if img1:
        story.append(img1)

    story.append(PageBreak())

    # ------------------------------------------------------------------
    # 3. NCommander (Çift Panelli Dosya Yöneticisi)
    # ------------------------------------------------------------------
    story.append(Paragraph("3. NCommander — Çift Panelli Dosya Yöneticisi", h1_style))
    story.append(Paragraph(
        "Klasik Norton Commander mantığını modern bulut teknolojileriyle birleştiren bu ekranda bağımsız iki panel yer alır. Her iki panelde de şu kaynakları açabilirsiniz:",
        body_style
    ))
    story.append(Paragraph("• 💻 <b>Yerel Disk:</b> Bilgisayarınızdaki sürücüler (C:\\, D:\\, Harici Diskler, Masaüstü).", bullet_style))
    story.append(Paragraph("• ☁️ <b>Google Drive:</b> Bağlı olan Google Drive hesabınız veya birden çok hesabınız.", bullet_style))
    story.append(Paragraph("• 🌐 <b>Uzak Sunucular (FTP / SFTP):</b> Web sitenizin veya şirketinizin sunucuları.", bullet_style))

    story.append(Paragraph("Öne Çıkan NCommander Özellikleri:", h2_style))
    story.append(Paragraph("• <b>.ZIP Arşivlerini Klasör Gibi Açma:</b> Sıkıştırılmış zip dosyalarına çift tıklayarak içine sanal klasör gibi girebilir, içindeki tek bir dosyayı diğer panele çıkarabilirsiniz.", bullet_style))
    story.append(Paragraph("• <b>Akıllı Filtreleme:</b> Arama kutusuna <code>*.pdf</code> yazarak yalnızca belgeleri listeleyebilir, <code>d:proje</code> yazarak sadece klasörleri süzebilirsiniz.", bullet_style))
    story.append(Paragraph("• <b>Çakışma Politikaları:</b> Kopyalama sırasında hedefte aynı dosya varsa: <i>Akıllı Atla (boyut/tarih aynıysa geç)</i>, <i>Üzerine Yaz</i>, <i>Yeniyse Güncelle</i> veya <i>İkisini de Koru (numaralandır)</i> seçeneklerinden birini kullanabilirsiniz.", bullet_style))
    story.append(Paragraph("• <b>Hız ve İş Parçacığı (Worker):</b> Ağ hızınıza göre 1 ile 16 iş parçacığı arasında eşzamanlı aktarım ve MB/s hız sınırı belirleyebilirsiniz.", bullet_style))

    story.append(Spacer(1, 10))

    # ------------------------------------------------------------------
    # 4. GDrive'dan Lokale İndirme ve Yükleme
    # ------------------------------------------------------------------
    story.append(Paragraph("4. Toplu İndirme ve Yükleme Sekmeleri", h1_style))
    story.append(Paragraph(
        "<b>GDrive'dan Lokale:</b> Google Drive klasör ağacını hiyerarşik olarak gezinip indirmek istediğiniz klasör ve dosyaların yanındaki kutucukları işaretleyin. <b>'İndirmeyi Başlat'</b> butonuna bastığınızda tüm seçimleriniz arka planda yüksek hızda bilgisayarınıza indirilir.",
        body_style
    ))
    story.append(Paragraph(
        "<b>Lokalden GDrive'a:</b> Bilgisayarınızdaki klasörleri veya dosyaları sürükle-bırak yöntemiyle listeye ekleyin. Drive'daki hedef klasörü seçip <b>'Yüklemeyi Başlat'</b> demeniz yeterlidir.",
        body_style
    ))

    story.append(Spacer(1, 10))

    # ------------------------------------------------------------------
    # 5. Karşılaştır & Fark Analizi
    # ------------------------------------------------------------------
    story.append(Paragraph("5. Karşılaştır & Fark Analizi", h1_style))
    story.append(Paragraph(
        "Yerel klasör ile Google Drive klasörünü eşitleyip denetlemek için kullanılır. Karşılaştırma sonucunda öğeler şu renklerle listelenir:",
        body_style
    ))
    story.append(Paragraph("• 🟢 <b>Sadece Yerelde Var:</b> Buluta henüz yüklenmemiş yeni dosyalarınız.", bullet_style))
    story.append(Paragraph("• 🔵 <b>Sadece Drive'da Var:</b> Bilgisayarınızda eksik olan dosyalar.", bullet_style))
    story.append(Paragraph("• 🟡 <b>Farklı Boyut / Tarih:</b> İki tarafta da bulunan ancak içeriği değişmiş dosyalar.", bullet_style))
    story.append(Paragraph("• ⚪ <b>Birebir Aynı:</b> Her iki tarafta da tam eşleşen dosyalar.", bullet_style))

    story.append(PageBreak())

    # ------------------------------------------------------------------
    # 6. Gmail Ek Kaydedici (Görselli)
    # ------------------------------------------------------------------
    story.append(Paragraph("6. Gmail Ek Kaydedici", h1_style))
    story.append(Paragraph(
        "Gelen kutunuzdaki faturaları, sözleşmeleri ve iş eklerini filtreleyerek doğrudan Google Drive klasörlerinize arşivler:",
        body_style
    ))
    story.append(Paragraph("• <b>Filtreler:</b> Son 30 gün, belirli tarih aralığı, belirli gönderici (örn: <code>fatura@sirket.com</code>) veya belirli dosya uzantıları (<code>pdf, xlsx, docx, jpg</code>).", bullet_style))
    story.append(Paragraph("• <b>E-posta Görseli:</b> İsteğe bağlı olarak e-postanın gövde metnini ve yanıtlarını da görsel (PNG) olarak eklerin yanına kaydeder.", bullet_style))
    story.append(Paragraph("• <b>İşlendi Etiketi:</b> Aynı e-postanın tekrar tekrar işlenmesini önlemek için işlenen maillere otomatik olarak <i>'Drive'a Kaydedildi'</i> Gmail etiketi uygulanır.", bullet_style))

    # Gmail Ekran Görüntüsü
    img2 = create_scaled_image(
        os.path.join(workspace_dir, "docs/img/gmail_tab_hd.png"),
        max_w=470,
        max_h=300,
        caption="Şekil 2: Gmail Ek Kaydedici Yapılandırma Ekranı"
    )
    if img2:
        story.append(img2)

    story.append(Spacer(1, 10))

    # ------------------------------------------------------------------
    # 7. Klavye Kısayolları Tablosu
    # ------------------------------------------------------------------
    story.append(Paragraph("7. Klavye Kısayolları Referans Tablosu", h1_style))
    story.append(Paragraph("NCommander panelinde farenin yanı sıra klavye ile çok daha hızlı çalışabilirsiniz:", body_style))

    table_data = [
        [Paragraph("Kısayol", table_hdr_style), Paragraph("İşlem", table_hdr_style), Paragraph("Açıklama", table_hdr_style)],
        [Paragraph("<b>Tab</b>", table_cell_style), Paragraph("Panel Değiştir", table_cell_style), Paragraph("Sol ve sağ panel arasında odak geçişi yapar.", table_cell_style)],
        [Paragraph("<b>Space / Insert</b>", table_cell_style), Paragraph("Öğe Seç / Kaldır", table_cell_style), Paragraph("İmleçteki dosyayı seçer ve bir alt satıra geçer.", table_cell_style)],
        [Paragraph("<b>Shift + Click</b>", table_cell_style), Paragraph("Aralık Seç", table_cell_style), Paragraph("İki dosya arasındaki tüm öğeleri topluca seçer.", table_cell_style)],
        [Paragraph("<b>Enter</b>", table_cell_style), Paragraph("Aç / Klasöre Gir", table_cell_style), Paragraph("Klasöre veya zip içine girer; dosyayı varsayılan programla açar.", table_cell_style)],
        [Paragraph("<b>Backspace / ..</b>", table_cell_style), Paragraph("Üst Klasör", table_cell_style), Paragraph("Bir üst dizine veya sürücü listesine döner.", table_cell_style)],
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

    t_shortcuts = Table(table_data, colWidths=[80, 110, 310])
    t_shortcuts.setStyle(TableStyle([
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

    story.append(t_shortcuts)

    story.append(Spacer(1, 14))

    # ------------------------------------------------------------------
    # 8. Dil, Tema ve SSS
    # ------------------------------------------------------------------
    story.append(Paragraph("8. Dil ve Tema Seçenekleri", h1_style))
    story.append(Paragraph("• <b>9 Dil Desteği:</b> Türkçe (Varsayılan), English, Deutsch, Français, Español, Русский, العربية, فارسی, Ελληνικά.", bullet_style))
    story.append(Paragraph("• <b>Temalar:</b> F10 tuşuyla <i>Klasik NC (Mavi)</i>, <i>Koyu (Dark)</i>, <i>Varsayılan (Açık)</i> ve <i>Gece Mavisi</i> temaları arasında geçiş yapabilir, renkleri dilediğiniz gibi slotlara kaydedebilirsiniz.", bullet_style))

    story.append(Paragraph("9. Sıkça Sorulan Sorular (SSS)", h1_style))
    story.append(Paragraph("<b>S: İnternet kesilirse dosya aktarımı ne olur?</b><br/>C: Program otomatik yeniden deneme özelliğine sahiptir. Yeniden başlattığınızda 'Akıllı Atla' modu sayesinde tamamlanmış dosyalar tekrar indirilmez, sadece kalanlar aktarılır.", body_style))
    story.append(Paragraph("<b>S: FTP sunucusundan doğrudan Google Drive'a kopyalama yapabilir miyim?</b><br/>C: Evet. Sol panele FTP sunucunuzu, sağ panele Google Drive'ınızı açıp F5 (Kopyala) tuşuna basarak doğrudan transfer edebilirsiniz.", body_style))

    # Belgeyi Oluştur
    print(f"PDF derleniyor: {output_pdf}")
    doc.build(story, canvasmaker=NumberedCanvas)
    print("✅ Profesyonel PDF başarıyla oluşturuldu!")

if __name__ == "__main__":
    workspace = "/media/user/DATA/-=AIProjects=-/Projects/GDriveAynalama"
    build_manual_pdf(workspace)
