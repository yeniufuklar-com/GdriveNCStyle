# Biten Görev Barını Otomatik Gizleme — Kısa Tasarım

## Amaç
Bir iş bittiğinde ilerleme barı ✕'e basılana kadar ekranda kalıyor. İş başarıyla
bittiyse bar, kullanıcı sonucu görebildikten belli bir süre sonra kendiliğinden
kaybolsun. Kullanıcı pencereyi küçültmüş veya tepsiye gizlemişse süre işlemesin.

## Hedefler
- 5 barın tamamı: NCommander, İndirme, Yükleme, Gmail, Mükerrer Temizleme.
- Ayar: "Biten görev barını otomatik gizle (sn)". Varsayılan 8, -1 = kapalı
  (bugünkü davranış: sadece ✕ ile kapanır), en düşük değer 5.
- Sayaç yalnızca kullanıcı pencereye bakabiliyorken çalışır.

## Hedef dışı / olmaması gerekenler
- Hatalı, kalıcı hatayla durdurulmuş (halt) veya kota nedeniyle duraklatılmış
  (PAUSED_QUOTA) işlerin barı otomatik kapanmaz, ✕ ile kapanır (kullanıcı kararı).
- Kullanıcı sonucu görmeden barın kaybolması bir başarısızlıktır.

## Kurallar
1. Otomatik gizleme yalnızca hatasız biten işler için. Kullanıcının durdurduğu
   (stopped) işler de hatasız sayılır ve otomatik kapanır (benim kararım).
   İstisna: Mükerrer Temizleme'de Go hatayı da `Stopped: true` ile bildiriyor;
   kullanıcı durdurmasından ayırt edilemediği için durdurulan dedup barı açık kalır.
2. "Dikkat var" = `document.hasFocus()` ve `document.visibilityState === 'visible'`
   ve iş bittikten sonra (ya da bitişten önceki son 5 sn içinde) pencerede fare
   veya klavye hareketi görülmüş olması. Küçültülmüş veya tepsiye gizlenmiş
   pencere odakta olamaz. Başka bir program öndeyse de sayaç çalışmaz. Hareket
   şartı, pencere öndeyken kullanıcının masadan kalkmış olduğu durumu yakalar.
3. Dikkat kaybolursa sayaç durur. Dikkat geri gelince tam süreden yeniden başlar.
4. Fare barın üzerindeyken sayaç durur. Fare çıkınca tam süreden yeniden başlar.
5. Uygulama içi bir uyarı penceresi (app-dialog-modal) açıksa sayaç başlamaz.
   Pencere kapanınca başlar.
6. O bar için yeni bir iş başlarsa sayaç iptal olur.
7. Kalan süre ✕'in yanında küçük bir "8 sn" yazısıyla görünür.
8. Mükerrer Temizleme ve Gmail barlarının ortak kart (sync-progress-card) gizleme
   mantığı bozulmaz: süre dolunca ✕ ile aynı kod yolu çağrılır
   (bölümü gizle + checkAndHideProgressCard / hideOperationProgress).

## Yaklaşımlar
- **A (seçilen): Yalnızca arayüzde odak ve görünürlük kontrolü.** Go tarafında
  değişiklik yok, tüm platformlarda (Android dahil) aynı kod çalışır.
- **B: Go'daki tepsi izleyicisinden `window:attention` olayı göndermek.** Pencerenin
  küçültüldüğünü kesin biliriz, ama Go'da değişiklik gerekir ve başka bir program
  öndeyken durumu yakalamaz. Ancak A, Windows WebView2 veya Linux WebKitGTK'da
  odak kaybını doğru bildirmezse yedek olarak eklenir.

## Ayar
- `pkg/config`: `ProgressAutoHideSec int  json:"progress_auto_hide_sec"`. Arayüz bu
  alanı her kayıtta gönderdiği için işaretçiye gerek yok; saklanan 0 = alan yok.
  Normalizasyon ön yüzde: 0, boş veya geçersiz değer → 8 (Atlassian'ın otomatik kapanan mesaj süresi;
  Material snackbar için 4–10 sn öneriyor). Kısa süre, ancak 2. kuraldaki hareket
  şartıyla güvenli hale geliyor. Eksi her değer (-1, -7...) kapalı demektir.
  1–4 arası değerler 5'e yükseltilir, 3600'den büyükler 3600'e indirilir.
- Arayüz: Genel ayarlara, bildirim satırının yanına sayı kutusu, tr/en çevirileri.

## Kurucuya kalanlar
- Ortak bir `progressAutoHide` modülü (zamanlayıcı ve dikkat takibi). Tüm barlar
  bu modülü kullanır.
- Saf (pure) karar fonksiyonları için birim testleri. Gerçek pencerede küçültme
  ve geri getirme testi Windows'ta ve Linux'ta yapılır.
