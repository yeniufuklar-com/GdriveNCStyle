# 📖 GDrive Araçları — Kullanım Kılavuzu

**GDrive Araçları**, Google Drive, yerel bilgisayarınız ve uzak sunucular (FTP / SFTP) arasında dosya transferi, yedekleme, senkronizasyon ve düzenleme işlemlerini kolaylaştıran hızlı ve güvenli bir masaüstü uygulamasıdır.

---

## 📌 İçindekiler
1. [Program Ne İşe Yarar?](#-program-ne-işe-yarar)
2. [İlk Açılış ve Kurulum Rehberi](#-ilk-açılış-ve-kurulum-rehberi)
3. [Ana Ekran ve Sekmeler](#-ana-ekran-ve-sekmeler)
   - [1. NCommander (Çift Panelli Dosya Yöneticisi)](#1-ncommander-çift-panelli-dosya-yöneticisi)
   - [2. GDrive'dan Lokale İndirme](#2-gdrivedan-lokale-indirme)
   - [3. Lokalden GDrive'a Yükleme](#3-lokalden-gdrivea-yükleme)
   - [4. Karşılaştır & Fark Analizi](#4-karşılaştır--fark-analizi)
   - [5. Gmail Ek Kaydedici](#5-gmail-ek-kaydedici)
4. [Klavye Kısayolları ve Pratik İpuçları](#-klavye-kısayolları-ve-pratik-ipuçları)
5. [Ayarlar, Tema ve Dil Seçenekleri](#-ayarlar-tema-ve-dil-seçenekleri)
6. [Sıkça Sorulan Sorular (SSS)](#-sıkça-sorulan-sorular-sss)

---

## 🚀 Program Ne İşe Yarar?

GDrive Araçları, karmaşık bulut ve sunucu işlemlerini tek bir sade arayüzde toplar:
- **Çift Panelli Hızlı Dosya Transferi:** Tıpkı klasik Norton Commander gibi sol ve sağ panel arasında bilgisayarınız, birden fazla Google Drive hesabı ve FTP/SFTP sunucularınız arasında sürüklemeden veya kısayollarla hızlı dosya kopyalama/taşıma.
- **Toplu İndirme & Yükleme:** Google Drive'daki büyük klasörleri tek tıkla bilgisayarınıza indirme veya bilgisayarınızdaki klasörleri Drive'a aktarma.
- **Fark Analizi (Senkronizasyon Kontrolü):** Hangi dosyaların Drive'da eksik veya yerelde güncel olmadığını tek bakışta görme.
- **Gmail Eklerini Yedekleme:** Gelen kutunuzdaki fatura, dekont, belge ve ekleri filtreleyerek otomatik olarak Drive klasörlerinize arşivleme.
- **Mükerrer Dosya ve Klasör Temizliği:** Aynı isimdeki veya aynı içerikteki çift dosyaları tespit edip birleştirme.

---

## 🛠️ İlk Açılış ve Kurulum Rehberi

Programı ilk açtığınızda ek bir kurulum veya veritabanı ayarı yapmanız gerekmez.

![NCommander Genel Görünüm](docs/img/ncommander_overview.png)

### 1. Dosyaların Otomatik Hazırlanması
Program ilk çalıştığında kendi klasöründe gereken `lang/` (diller), `logs/` (günlükler) ve `tokens/` (oturumlar) dizinlerini otomatik olarak oluşturur.

### 2. Google Drive Bağlantısı (3 Kolay Adım)
1. Sağ üstteki **"❓ Kurulum Rehberi"** butonuna veya açılışta çıkan sihirbaza tıklayın.
2. Google Cloud Konsolu'ndan indirdiğiniz `credentials.json` dosyasını **"Dosya Seç ve İçe Aktar"** butonu ile programa tanıtın.
3. **"Google Hesabı Ekle"** butonuna basarak tarayıcıda açılan ekranda Google hesabınıza onay verin.
4. İşlem tamam! Artık tüm Drive dosyalarınız listelenecektir.

---

## 🖥️ Ana Ekran ve Sekmeler

### 1. NCommander (Çift Panelli Dosya Yöneticisi)
Uygulamanın kalbi olan bu ekranda iki bağımsız panel yer alır:
- **Sol ve Sağ Panel Kaynakları:**
  - 💻 **Yerel Disk:** Bilgisayarınızdaki tüm sürücüler (`C:`, `D:`, Harici Diskler, Masaüstü).
  - ☁️ **Google Drive:** Bağlı olan Google Drive hesabınız (veya birden fazla hesap).
  - 🌐 **Uzak Sunucular:** Web sitenizin veya şirketinizin FTP / SFTP sunucuları.

```
+-------------------------------+-------------------------------+
| SOL PANEL (Yerel Disk D:\)    | SAĞ PANEL (Google Drive /)    |
| 📁 Resimler                   | 📁 Yedekler_2026              |
| 📁 Belgeler                   | 📁 Muhasebe                   |
| 📄 rapor.pdf       (1.2 MB)   | 📄 proje.zip        (45 MB)   |
+-------------------------------+-------------------------------+
| [F5 Kopyala]  [F6 Taşı]  [F7 Yeni Klasör]  [F8 Sil]  [F10 Tema]|
+-------------------------------+-------------------------------+
```

#### Öne Çıkan Özellikler:
- **Arşivleri Klasör Gibi Açma:** `.zip` arşivlerine çift tıklayarak içine bir klasör gibi girebilir, içindeki tek bir dosyayı kopyalayabilirsiniz.
- **Hızlı Arama & Filtreleme:** Arama çubuğuna `*.pdf` yazarak sadece PDF'leri filtreleyebilir veya `d:proje` yazarak sadece klasörleri süzebilirsiniz.
- **Çakışma Politikası:** Dosya kopyalarken hedefte aynı dosya varsa ne yapılacağını seçebilirsiniz:
  - *Akıllı Atla:* Boyut ve tarih aynıysa aktarımı atlar, zamandan tasarruf sağlar.
  - *Üzerine Yaz:* Hedefteki dosyanın üzerine yazar.
  - *Yeniyse Güncelle:* Sadece kaynak dosya daha güncelse kopyalar.
  - *İkisini de Koru:* Hedefteki dosyanın adını `(1)` olarak değiştirir.

---

### 2. GDrive'dan Lokale İndirme
Google Drive'ınızdaki tüm klasör ağacını tek bir ekranda görüntüler.

- İstediğiniz klasör ve dosyaların yanındaki kutucukları işaretleyin (sepet mantığı).
- Bilgisayarınızdaki hedef klasörü seçin.
- **"İndirmeyi Başlat"** butonuna basın. Arka planda çoklu iş parçacığıyla (hızlı bağlantı) tüm dosyalarınız hiyerarşisi korunarak iner.

---

### 3. Lokalden GDrive'a Yükleme
Bilgisayarınızdaki klasör veya dosyaları Google Drive'a yedeklemek için kullanılır.

- Yüklemek istediğiniz yerel dosya ve klasörleri seçin veya sürükleyip bırakın.
- Drive'daki hedef klasörü belirleyin.
- **"Yüklemeyi Başlat"** butonuna basarak aktarımı başlatın.

---

### 4. Karşılaştır & Fark Analizi
Yerel bir klasör ile Google Drive'daki bir klasörün birebir aynı olup olmadığını kontrol eder.

- Sol tarafta yerel klasörü, sağ tarafta Drive klasörünü seçin.
- **"Karşılaştır"** butonuna basın.
- Program şu durumları renkli olarak listeler:
  - 🟢 **Sadece Yerelde Var:** Drive'a henüz yüklenmemiş dosyalar.
  - 🔵 **Sadece Drive'da Var:** Bilgisayarınızda bulunmayan dosyalar.
  - 🟡 **Farklı Boyut / Tarih:** Değiştirilmiş veya güncellenmiş dosyalar.
  - ⚪ **Birebir Aynı:** Eşleşen dosyalar.
- İsterseniz tek tıkla eksik olanları diğer tarafa kopyalayabilirsiniz.

---

### 5. Gmail Ek Kaydedici
E-postalarınızdaki fatura, sözleşme, fotoğraf ve ekleri otomatik olarak ayıklayıp Drive'a kaydeder.

![Gmail ve Mobil Arayüz](docs/img/gmail_and_mobile.png)

- **Filtre Seçenekleri:**
  - *Tarih Aralığı:* Son 30 gün veya belirli iki tarih arası.
  - *Gönderen Filtresi:* Yalnızca belirli kişi veya şirketlerden gelenler (`muhasebe@firma.com`).
  - *Uzantı Filtresi:* Yalnızca seçili dosya türleri (`pdf, docx, xlsx, jpg`).
- **Görsel Olarak Kaydet:** İsteğe bağlı olarak e-postanın metnini de görsel (PNG) olarak eklerin yanına kaydeder.
- **İşlendi Etiketi:** Aynı maillerin tekrar işlenmemesi için işlenen maillere otomatik Gmail etiketi (`Drive'a Kaydedildi`) ekler.

---

## ⌨️ Klavye Kısayolları ve Pratik İpuçları

NCommander panelinde farenin yanı sıra klavye ile çok daha hızlı çalışabilirsiniz:

| Tuş | Görev | Açıklama |
|---|---|---|
| **Tab** | Panel Değiştir | Sol ve sağ panel arasında geçiş yapar. |
| **Space / Insert** | Öğe Seç / Bırak | Dosyayı seçili işaretler ve bir alt satıra geçer (Çoklu seçim). |
| **Shift + Tıklama** | Aralık Seç | İki dosya arasındaki tüm öğeleri topluca seçer. |
| **Enter** | Aç / Klasöre Gir | Klasörün veya `.zip` arşivinin içine girer; dosyayı varsayılan programla açar. |
| **Backspace / ..** | Üst Klasör | Bir üst dizine veya bilgisayarım kök dizinine döner. |
| **F1** | Yardım | Hızlı kısayol ve yardım penceresini açar. |
| **F2** | Yeniden Adlandır | Seçili dosya veya klasörün adını değiştirir. |
| **F3** | Görüntüle / Önizle | Metin, resim, ses veya PDF dosyasını önizler. |
| **F4** | Düzenle | Metin dosyasını yerleşik editörle düzenler. |
| **F5** | Kopyala | Seçili öğeleri diğer panele kopyalar. |
| **F6** | Taşı | Seçili öğeleri diğer panele taşır. |
| **F7** | Yeni Klasör | Bulunulan dizinde yeni klasör oluşturur. |
| **F8 / Delete** | Sil | Seçili dosya veya klasörleri siler (onay sorar). |
| **F9** | Karşılaştır | İki paneldeki klasörleri birbiriyle karşılaştırır. |
| **F10** | Tema Ayarı | Renk paletini ve görünüm temasını değiştirir. |

---

## 🎨 Ayarlar, Tema ve Dil Seçenekleri

- **Dil Seçeneği:** Sağ üstteki menüden 9 farklı dilden birini seçebilirsiniz:
  - 🇹🇷 Türkçe, 🇬🇧 English, 🇩🇪 Deutsch, 🇫🇷 Français, 🇪🇸 Español, 🇷🇺 Русский, 🇸🇦 العربية, 🇮🇷 فارسی, 🇬🇷 Ελληνικά.
- **Tema Seçenekleri:** F10 tuşuna basarak veya ayarlardan temanızı seçebilirsiniz:
  - 🔵 *Klasik NC:* Geleneksel mavi retro konsol teması.
  - ⚫ *Koyu (Dark):* Göz yormayan modern koyu tema.
  - ⚪ *Varsayılan (Açık):* Sade ve aydınlık arayüz.
  - 🌌 *Gece Mavisi:* Modern lacivert tema.
- **Hız ve İş Parçacığı Ayarı:** İnternet bağlantınıza göre aynı anda çalışacak aktarım sayısını (1-16 iş parçacığı) ve maksimum indirme/yükleme hız limitini (MB/s) dilediğiniz gibi sınırlayabilirsiniz.

---

## ❓ Sıkça Sorulan Sorular (SSS)

#### S: Google hesabıma bağlanırken "Uygulama doğrulanmadı" uyarısı alıyorum, ne yapmalıyım?
> **C:** Kendi oluşturduğunuz `credentials.json` dosyasını kullandığınız için Google bu ekranı güvenlik amaçlı gösterir. **"Gelişmiş" (Advanced)** linkine tıklayıp **"Uygulamaya Git (Güvensiz)"** seçeneğini tıklayarak izin verebilirsiniz. Bilgileriniz yalnızca kendi bilgisayarınızda saklanır.

#### S: Dosya aktarımı sırasında internetim kesilirse ne olur?
> **C:** GDrive Araçları akıllı devam ettirme ve tekrar deneme (exponential backoff) özelliğine sahiptir. Bağlantı tekrar sağlandığında veya transfer yeniden başlatıldığında **"Akıllı Atla"** modu sayesinde zaten inmiş olan dosyalar tekrar indirilmez, sadece kalanlar tamamlanır.

#### S: FTP sunucumdaki bir klasörü doğrudan Google Drive'a aktarabilir miyim?
> **C:** Evet. Sol panele FTP sunucunuzu, sağ panele Google Drive'ınızı açın. Dosyaları seçip **F5 (Kopyala)** tuşuna basmanız yeterlidir. Program aradaki aktarımı otomatik olarak yönetir.

---

**© 2026 GDrive Araçları. Tüm hakları saklıdır.**
