# FTP: IPv6 takılırsa IPv4'e geçiş

**Durum:** onaylandı (2026-12-24).
**Hedef:** Alan adıyla tanımlı bir FTP/FTPS hesabı, IPv6 veri bağlantısı çalışmadığında kendiliğinden IPv4 ile devam etsin.

## Bulgular

- Sunucu 21 numaralı portta hem IPv4'ten hem IPv6'dan yanıt veriyor (giriş yapılmadan denendi). Takılan, liste ve dosya için açılan ikinci (veri) bağlantısı.
- Go, ilk bağlantıda IPv6 yanıt vermezse IPv4'ü zaten dener. Veri bağlantısı ise ilk bağlantının adresini kullandığı için IPv6'da kalır (`jlaffaye/ftp`, `openDataConn`). Eksik olan bu geçiş.
- Kutucuğun tiki kalkınca EPSV yerine PASV kullanılır. PASV IPv6'da tanımlı değildir; 425 hatası bundandır.
- VPS'te genel IPv6 adresi ve yönlendirmesi yok; aynı sunucuya yalnızca IPv4 ile bağlanıyor. Röle bu soruna takılamaz, değişiklik gerekmez. VPS'e ileride IPv6 eklenirse yeniden bakılmalı.

## Davranış

1. İlk bağlantı bugünkü gibi alan adıyla kurulur.
2. Bağlantı IPv6 üzerindeyse ve aşağıdakilerden biri olursa alan adının IPv4 adresi DNS'ten bulunur ve işlem **bir kez** IPv4 ile yinelenir:
   - veri bağlantısı zaman aşımına uğrar, reddedilir veya ulaşılamaz;
   - sunucu PASV/EPSV için 425 veya 522 verir;
   - liste okunurken zaman aşımı olur.
3. IPv4 işe yararsa o sunucu (alan adı + port) için **1 saat** doğrudan IPv4 kullanılır. Bilgi yalnızca bellekte durur; program kapanınca unutulur. Süre dolunca yeniden alan adı denenir.
4. Hesapta alan adı kalır. FTPS sertifikası ve kayıtlı parmak izi alan adıyla doğrulanır; yalnızca bağlanılan adres değişir.
5. Yeniden denenmeyenler: 530 dahil giriş hataları, sertifika hataları, iptal, IPv4 bağlantısındaki hatalar, IP ile tanımlı hesaplar, IPv4 adresi olmayan alan adları. IPv4 de başarısız olursa iki hata birlikte gösterilir.
6. İşlem Günlüğü'ne geçiş başına bir satır: "FTP: ftp.ornek.com IPv6 üzerinden yanıt vermedi, IPv4 ile devam ediliyor."

## Dosya güvenliği

- İndirme yalnızca hiç bayt gelmeden, yükleme yalnızca kaynaktan hiç bayt okunmadan yinelenir. Ortada kopan aktarım bugünkü gibi hata verir.
- Yükleme önce `.part` adıyla yazılır; hedefteki dosya bu yeniden denemeden etkilenmez.

## Görevler

### 1. Bağlantı ve hatırlama
- Yeni: `pkg/ncommander/ftp_ipv4.go` (sunucu başına tercih, süre, DNS A kaydı, hata sınıflandırma), `ftp_ipv4_test.go`.
- Değişen: `ftp_source.go` `dialNewConn` (IPv4 tercihliyse IP'ye bağlanır, `ServerName` alan adı kalır). Geçişte havuzdaki IPv6 bağlantıları kapatılır.
- DNS, saat ve bağlantı açma testte değiştirilebilir olur.

### 2. Tüm FTP işlemleri
- `List`, `Stat`, `Exists`, `Download`, `Upload`, klasör silme ve bağlantı testi aynı tek geçiş işlevini kullanır.
- Sunucudan sunucuya FXP (`ftp_fxp.go`) zaten IPv4 adresi taşıyan PASV/PORT kullanır; alan adının IPv4 adresi varsa doğrudan onunla bağlanır.

### 3. Günlük ve diller
- Günlük metni 9 dil dosyasında; `CHANGELOG.md`.

## Testler

IPv6'da girişi kabul edip veri bağlantısını yanıtsız bırakan, IPv4'te çalışan sahte bir FTP sunucusuyla:
- liste, indirme, yükleme ve bağlantı testi IPv4 ile tamamlanır; ikinci işlem IPv6'yı hiç denemez;
- 425 yanıtı da geçişi başlatır (tik kapalıyken);
- 530'da tek giriş denemesi yapılır;
- aktarım ortasında kopunca yineleme olmaz, hedef değişmez;
- FTPS'te alan adı doğrulanır, yanlış sertifika IPv4'te de reddedilir;
- süre dolunca alan adı yeniden denenir; IPv4 adresi yoksa ilk hata görünür;
- kayıtlı profil değişmez; aynı anda birden çok aktarımda `-race` temizdir.

Otomatik testlerin yanında gerçek sunucuda son denemeyi kullanıcı yapar.

## Bilinen sınır

IPv6'nın takıldığı, 1 saatte bir ilk işlemde yaklaşık 15 saniyelik zaman aşımı beklenir. Sonraki işlemler beklemez.
