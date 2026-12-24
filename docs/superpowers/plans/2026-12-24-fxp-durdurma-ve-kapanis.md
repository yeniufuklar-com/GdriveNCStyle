# FXP: durdurma, ilerleme ve programın kapanması

**Durum:** onaylandı (2026-12-24).
**Hedef:** FTP → FTP doğrudan aktarım (FXP) kilitlenmesin, Durdur birkaç saniyede sonuç versin, işlem çubuğu gerçeği göstersin, Windows'ta program kapansın.

## Bulgular

1. **Kilitlenme** (`ftp_fxp.go`, `TryFXPTransfer`): Hedefe `STOR` gönderilip "150" yanıtı bekleniyor, kaynağa `RETR` ancak ondan sonra gönderiliyor. Bazı sunucular 150'yi veri bağlantısı gelince verir; o bağlantı da `RETR` ile açılır. İki taraf birbirini bekler. Sahte iki sunucuyla üretildi.
2. **Durdur etkisiz:** Yanıt beklerken iptal dinlenmiyor ve süre sınırı yok. İptal görülse bile kapanışta gönderilen `QUIT`, bekleyen yanıtın arkasında yeniden takılıyor. İş, tüm worker'lar bitmeden bitmiş sayılmıyor.
3. **İlerleme:** Baytlar bilgisayardan geçmiyor; çubuk yalnızca dosya bitince ilerliyor.
4. **Yarım dosya:** FXP doğrudan asıl adla yazıyor ve kopyadan sonra boyutu denetlemiyor. Kesilirse hedefte yarım dosya kalır; üzerine yazmada eski dosya bozulabilir.
5. **Şifresiz veri:** FTPS hesaplarında FXP veri kanalını şifrelemiyor. Dosya iki sunucu arasında açık gidebilir.
6. **Kapanmama** (`app.go`, `beforeClose`): Kod "Kapat" yanıtını bekliyor. Wails, Windows'ta özel düğmeleri yok sayıp "Yes"/"No" döndürüyor. Bu yüzden "Evet" de "Vazgeç" sayılıyor.

## Değişiklikler

### 1. FXP akışı
- `STOR`, ardından yanıt beklemeden `RETR` gönderilir; iki sunucunun yanıtı birlikte beklenir.
- İptalde iki kontrol bağlantısı hemen kapatılır, `QUIT` beklenmez.
- Süre sınırı: komut yanıtları 20 sn, veri aktarımının başlaması 30 sn. Aktarım başladıktan sonra hedef dosya 60 sn hiç büyümezse iptal edilir; hedefin boyutu okunamıyorsa bu denetim yapılmaz.
- Hedefe `.part` adıyla yazılır, boyut doğrulanınca asıl ada geçirilir. Kesilirse `.part` silinir. Boyut doğrulanamazsa dosya bilgisayar üzerinden aktarılır.
- Taraflardan biri FTPS ise FXP denenmez.
- Bir sunucu çiftinde FXP olmuyorsa 1 saat denenmez; her dosyada yeniden beklenmez.

### 2. İşlem çubuğu
- FXP sırasında hedefteki `.part` dosyasının boyutu 2 saniyede bir okunur ve çubuk buna göre ilerler. FXP başarısız olup normal aktarıma geçilirse sayılan baytlar geri alınır.
- Boyut okunamıyorsa çubuk "Sunucudan sunucuya aktarılıyor" yazar, geçen süreyi ve çalışan dosya sayısını gösterir.
- Durdur'a basılınca çubuk hemen "Durduruluyor…" olur.

### 3. Kapanış
- Windows'un "Yes" yanıtı kabul edilir; pencere metni Evet/Hayır'a uyar ve varsayılan "Hayır" olur.
- Kapanışta çalışan işler için bugünkü 3 saniyelik sınır korunur.

## Testler

- 150'yi veri bağlantısından önce ve sonra veren sahte sunucularla aktarım tamamlanır.
- Her adımda yanıt vermeyen sunucuda iptal 2 saniye içinde döner; süre sınırı normal aktarıma geçirir.
- Altı worker çalışırken Durdur işi bitirir, sıradaki iş başlayabilir.
- Yarıda kesilen üzerine yazmada eski dosya aynen kalır, `.part` kalmaz.
- Taşımada doğrulanmayan dosyanın kaynağı silinmez.
- FTPS'te FXP denenmez; başarısız çift yeniden denenmez.
- İlerleme bayt sayısı toplamı aşmaz.
- Kapanış kararı "Yes", "Kapat", "No", "Vazgeç", boş yanıt ve hata için ayrı sınanır.

Gerçek sunucularda ve Windows penceresinde son denemeyi kullanıcı yapar.
