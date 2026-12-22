# Kod Denetim Raporu — 22.12.2026

Kapsam: `docs/GDriveTools_Konsultasyon_Ozeti_2026-12-22.md` maddeleri, commit edilmemiş 3.11.17–3.11.20 değişiklikleri ve röle sunucusu.
Yöntem: kod okuma, tam test paketi, geçici kanıt testleri, `govulncheck`, resmi Dropbox belgeleri. Uygulama kodu değiştirilmedi.
Canlı Dropbox, VPS veya SMTP hesabı üzerinde deneme yapılmadı.

Kanıt düzeyi: **Test** = hatayı gösteren test yazıldı ve çalıştırıldı. **Kod** = kod okunarak saptandı.

## 1. Bulgular

### P0 — Veri kaybı (röle sunucusu)

| # | Bulgu | Yer | Kanıt |
|---|---|---|---|
| B1 | F6 Taşıma + Akıllı Atla: boyut ve tarih aynıysa, **MD5'ler farklı olsa bile kaynak siliniyor**. Masaüstü motoru bunu özellikle engelliyor, röle engellemiyor. | `pkg/relayserver/engine.go` `executeItem`, `sameTime \|\| sameMD5` | Test |
| B2 | Akıllı Atla: hedefte aynı adlı dosya **farklı boyuttaysa** ya da boyut aynı ama tarih farklı ve MD5 yoksa **hedefin üzerine yazılıyor**. Masaüstü ilk durumda numaralandırıyor, ikincisinde atlıyor. Akıllı Atla varsayılan politika. | aynı `switch` | Test |

VPS'teki 3.11.17 ile çalışma ağacındaki röle kodu bu bölümde aynı kabul edildi (3.11.17'den sonra röle değişikliği kaydı yok). Düzeltme ancak **röle yeniden kurulunca** etkili olur.

### P1 — Yanlış çalışan özellikler

| # | Bulgu | Yer | Kanıt |
|---|---|---|---|
| B3 | Türkçe (ASCII dışı) dosya adları `Dropbox-API-Arg` başlığında kaçışsız gönderiliyor. Dropbox `\uXXXX` kaçışını şart koşuyor. Canlı sunucunun tepkisi denenmedi. | `pkg/dropbox/client.go` `doContent`, `doDownload` | Test + belge |
| B4 | Yükleme parçası sunucuya ulaşıp yanıt kaybolursa yeniden deneme `incorrect_offset` alıyor ve **tüm yükleme düşüyor**. Dropbox `correct_offset` ile devam edilmesini istiyor. | `uploadSession` | Test |
| B5 | Dropbox dosya tarihi `server_modified` (yükleme anı) olarak okunuyor. Yeni yüklenen aynı dosya karşılaştırmada **"değişmiş"** çıkıyor; Yalnızca Yeni ve Akıllı Atla kararları da bozuluyor. | `dropboxEntryToFileEntry` | Test |
| B6 | Bulut röle uyarı mailleri (tamamlandı, hata, kota) **hiç gönderilmiyor**: `cloudrelay` kategorisi izin listesinde yok. 3.11.20'de konuları yenilendi ama kod yolu ölü. | `reporter.go` `AlertDispatcher.Notify` | Test |
| B7 | Tailscale başarısız, Cloudflare hazır, SSH tüneli takılı ise çalışan genel adres **zamanlamaya bağlı olarak kayboluyor** ve her durumda tüm süre bekleniyor. "Ortam kaynaklı" denen iki tünel testi bunu yakalıyor. | `ncshare_tunnel.go` `TunnelManager.Start` | Test (takılan sağlayıcıyla 20 denemede 2 kayıp) |

### P2 — Sağlamlık

| # | Bulgu | Kanıt |
|---|---|---|
| B8 | 1000'den fazla öğeli Dropbox klasöründe 2. sayfadaki klasörler önceki sayfadan tarih/boyut/hash devralıyor (`ListFolder` aynı yapıya çözümlüyor). | Test |
| B9 | `Retry-After` 30 sn'ye kırpılıyor; Dropbox belirtilen süre kadar beklenmesini istiyor. | Test |
| B10 | Boyutu aynı, içeriği farklı dosya Dropbox'a kopyalanırken yalnızca bilgi satırıyla atlanıyor; Dropbox `content_hash` hiç kullanılmıyor. | Kod |
| B11 | Rapor mailinde altbilgi `</html>` sonrasına ekleniyor; konu satırı 112 karakterlik tek kodlu sözcük (RFC 2047 sınırı 75). İkisi de filtre puanını kötüleştirebilir. | Test |
| B12 | Aynı Dropbox hesabı içinde kopyalama/taşıma dosyayı indirip yeniden yüklüyor; sunucu taraflı kopyalama yok. | Kod |
| B13 | Röle, API kimlik bilgisi tanımsızsa herkese açık çalışıyor (kurulum betiği parola üretiyor; risk elle kurulumda). İstek gövdesi okuma süresi sınırsız. Parola değişince açık canlı olay akışı kapanmıyor. `X-Client-ID` istemcinin beyanı; ortak API parolasını bilen biri başka cihazın kimliğini kullanabilir. | Kod |
| B14 | `govulncheck`: koda ulaşan **8 açık** (Go 1.27.4 standart kütüphanesi, `x/net`, `otel/trace`, `klauspost/compress`). Hepsinin düzeltilmiş sürümü var. | Araç |

### Test ve süreç

| # | Bulgu |
|---|---|
| B15 | Frontend "26/26" yalnızca **ilk** test dosyası. `npm run test:regression` ikinci dosyada `exit 1` veriyor: `cloudRelayJobs.js` içindeki `runtime` import'unda `.js` eksik. HEAD'de de var; CI bu adımda durur. Kalan beş dosya tek tek geçiyor. |
| B16 | NSIS testi ortam sorunu değil: `6ae7dd8` kurulum komutunu bilerek değiştirmiş, test eski metni arıyor. |
| B17 | `TestNCShareSource_EndpointFallback`: sunucu yalnızca `127.0.0.1` dinliyor, test LAN adresine bağlanıyor. Test hatası. |
| B18 | `release.yml` Dropbox App Key gömmüyor; GitHub sürümünde Dropbox ekleme kapalı olur. CI yalnızca Windows'ta çalışıyor. |
| B19 | 3.11.17–3.11.20 commit'siz: 56 değişmiş dosya, artı izlenmeyen Dropbox paketi. Tek disk arızası üç sürümü götürür. |

B15, B16, B17 ve B7'nin testleri HEAD'de de başarısız; bunlar 3.11.20 regresyonu değil.

### Özetle uyuşan noktalar
`go vet` temiz. 9 dilde 2191 anahtar eksiksiz. OAuth PKCE/state, 0600 token dosyaları, hesap ayrımı, `delete_v2`, Argon2id, IP engeli, kimlik zarfı ve `RawBytes` düzeltmesi özette anlatıldığı gibi. Sır içeren dosyalar git dışında.

## 2. Konsültasyon sorularına yanıtlar

1. **E-posta:** Tek alıcı yeterli kanıt değil. Google tüm gönderenlerden SPF veya DKIM, toplu gönderenlerden SPF + DKIM + DMARC istiyor. Gmail'de "Orijinali göster" ile üçünün `PASS` olduğu görülmeli; Outlook ve Yahoo da denenmeli. Kod tarafında B6 ve B11 düzeltilmeli.
2. **Dropbox hızı:** Sıralı 8 MB parça tek büyük dosyada gidiş-dönüş süresine takılır. Dropbox eşzamanlı oturumu destekliyor: parçalar 4 MiB katı, start/finish veri taşımaz, istek başına en fazla 150 MB. Önce ölçüm, sonra 4 paralel parça önerilir. Ekrandaki yarı hız ayrı bir gösterim sorunu.
3. **Röleye Dropbox:** Şimdilik eklenmemeli. B1/B2 varken yeni sağlayıcı riski büyütür. rclone Dropbox'ı desteklediği için ileride yapılabilir; karar hız ölçümünden sonra verilmeli.
4. **Röle güvenliği:** Yapı sağlam. Asıl ek riskler B1, B2 ve B13.
5. **Süreç:** Önce çalışma ağacı bir dalda commit edilmeli, sonra düzeltmeler küçük commit'lerle gelmeli. Drive senkronu için `gdrive` CLI kurulmalı ya da betik `rclone`'a uyarlanmalı.

## 3. Kaynaklar
- [Dropbox JSON kodlama](https://www.dropbox.com/developers/reference/json-encoding)
- [Dropbox performans kılavuzu](https://docs.dropboxapi.com/dropbox-api/docs/performance)
- [upload_session/start](https://docs.dropboxapi.com/dropbox-api/api-reference/user-endpoints/files/upload-session-start) · [append_v2](https://docs.dropboxapi.com/dropbox-api/api-reference/user-endpoints/files/upload-session-append-v-2)
- [Google gönderen kuralları](https://support.google.com/mail/answer/81126?hl=en)
