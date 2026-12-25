# Değişiklik Günlüğü (Changelog)

Bu projedeki tüm önemli değişiklikler bu dosyada belgelenecektir.
Format [Keep a Changelog](https://keepachangelog.com/tr/1.0.0/) standardına ve [SemVer](https://semver.org/lang/tr/) sürümleme modeline dayanır.

## [Unreleased]

## [3.12.5] - 2026-12-25

### Fixed
- Gömülü Tailscale'i aynı anda yalnızca bir program çalıştırır. Paylaşım servisi çalışırken uygulama aynı kimlikle ikinci bir bağlantı açmaz; servis sonradan başlarsa uygulama kendi bağlantısını ona bırakır.
- Gömülü Tailscale üzerinden (`100.x` ve `*.ts.net`) gelen NCShare misafirleri artık kendi IP adresleriyle görünür; yanlış PIN yalnızca onu gireni engeller.

### Security
- Gömülü Tailscale üzerinden gelen misafir, istek başlıklarıyla IP adresini sahte gösterip engelden veya IP listesinden kaçamaz.

### Changed
- Servis çalışırken Ayarlar'daki Tailscale durumu, girişi, Funnel'ı ve çıkışı servis üzerinden yönetilir; servis eskiyse güncellenmesi istenir.
- IP izin listesine Tailscale misafirleri için `127.0.0.1` yazdıysanız yerine `100.64.0.0/10` yazın.
- Servis çalışırken başkasının çıplak `100.x` adresli paylaşımını uygulamadan açmak için bilgisayarda kurulu Tailscale gerekir; `*.ts.net` adresleri etkilenmez.

## [3.12.4] - 2026-12-24

### Fixed
- NCShare'de misafiri atmak ve paylaşımı durdurmak artık yalnızca son başlayanı değil, süren tüm indirme ve yüklemeleri keser (web bağlantısı dosya ve ZIP indirmeleri dahil); veri almayı veya göndermeyi bırakan karşı taraf da beklenmez.
- Kesilen yükleme asıl adıyla kaydedilmez ve geçici dosya bırakmaz; üzerine yazılacak eski dosya korunur.
- Misafiri atma sorusu, bağlantıyı bilen misafirin yeniden bağlanabileceğini ve kalıcı engellemenin yolunu belirtir.

## [3.12.3] - 2026-12-24

### Fixed
- Yanıt vermeyen bekleyen bir FTP bağlantısı kopyalamayı artık süresiz bekletmiyor: bağlantı en çok 3 saniye yoklanır, 1 dakikadan uzun boşta kalan yoklanmadan yenilenir.
- FXP başlamıyorsa 30 yerine 10 saniye sonra normal aktarıma geçilir; olmayan sunucu çifti program kapanana kadar denenmez (alan adı ve IP adresi aynı sunucu sayılır).
- Tek iş parçacığıyla FXP denenmez ve her FTP hesabına en çok 2 bağlantı açılır (paylaşımlı sunucular çok bağlantıda engelleyebiliyor). FXP için 2 veya daha fazla iş parçacığı seçin.
- 5 saniyeden uzun süren FTP bağlanma, boş bağlantı bekleme, klasör listeleme ve oluşturma adımları İşlem Günlüğü'ne yazılır.

## [3.12.2] - 2026-12-24

### Fixed
- Alan adıyla tanımlı FTP/FTPS hesabında IPv6 veri bağlantısı çalışmazsa program bir kez IPv4 ile yeniden dener ve o sunucuda 1 saat IPv4 kullanır. Hesapta alan adı kalır, FTPS sertifikası alan adıyla doğrulanır; geçiş İşlem Günlüğü'ne yazılır.
- FTP → FTP doğrudan aktarım (FXP) bazı sunucularda artık kilitlenmiyor; Durdur birkaç saniyede sonuç veriyor, yanıt vermeyen sunucuda süre sınırıyla normal aktarıma geçiliyor.
- FXP hedefe geçici `.part` dosyasıyla yazar ve boyutu doğruladıktan sonra asıl ada geçirir; yarıda kalan üzerine yazmada eski dosya korunur.
- FXP sırasında işlem çubuğu ilerler; boyut okunamıyorsa "Sunucudan sunucuya aktarılıyor" yazar. Durdur'a basılınca hemen "Durduruluyor…" görünür.
- FTPS hesaplarında FXP denenmez (veri şifresiz giderdi); FXP'ye izin vermeyen sunucu çifti 1 saat denenmez.
- Windows: aktarım sürerken kapatma sorusunda "Evet" artık programı kapatıyor; varsayılan yanıt "Hayır".

## [3.12.1] - 2026-12-24

> Aşağıdaki röle düzeltmeleri için **röle sunucusunun da güncellenmesi** gerekir.

### Fixed
- F6 + Akıllı Atla: FTP/SFTP gibi MD5 bildirmeyen bir tarafta aynı boyutlu dosya varsa röle içeriği indirip karşılaştırır. Aynıysa kaynak **artık gerçekten silinir**; farklıysa numaralı adla kopyalanır. Karşılaştırılamazsa kaynak eskisi gibi korunur. Bu karşılaştırma büyük dosyalarda zaman ve bant genişliği harcar.
- İçeriği doğrulanıp kaynağı silinen dosyalar "atlandı" değil "tamamlandı" sayılır; boşalan kaynak klasörleri temizlenir.
- İş kartında klasörler dosya sayısına katılmaz, biten iş %100 görünür ve kaynak silinmeden biten taşıma sarı "Bitti: N kaynak silinmedi" rozetiyle gösterilir.
- App Key'i olmayan bir Dropbox hesabı panelde açıldığında "kaynak doğrulanamadı" yerine anahtarın eksik olduğu yazılır ve **Kurulumu Aç** düğmesi Dropbox kurulum sekmesini açar.

## [3.12.0] - 2026-12-23

### ⚠️ Yükseltmeden önce okuyun
- **Dropbox kullananlar:** Paketlerde artık Dropbox App Key bulunmuyor. Yükseltmeden sonra anahtarınızı bir kez girin veya `dropbox_app_keys.json` dosyasından içe aktarın (Yardım > Dropbox Kurulumu). Bağlı hesaplar silinmez; anahtar girilince yeniden giriş yapmadan çalışır. Daha önce bağlanan hesaplar için aynı Dropbox uygulamasının anahtarını kullanın.

### Added
- Kurulum rehberine **Dropbox** sekmesi: App Key girme, dosyadan içe aktarma, dışa aktarma ve hesap bağlama.

### Changed
- Her Dropbox hesabı bağlandığı App Key'i hatırlar; anahtarı sonradan değiştirmek eski hesapları bozmaz.
- Derleme betikleri App Key'i yalnızca `GDT_EMBED_DROPBOX_KEYS=1` verilirse gömer.
- GitHub artık `v*` etiketlerinde sürüm derleyip yayımlamaz (`release.yml` kaldırıldı). Paketler yerelde derlenir; PR ve `master` testleri çalışmaya devam eder.

## [3.11.22] - 2026-12-23

### Fixed
- **Windows, iş kimliği:** Aynı anda başlatılan iki aktarım aynı kimliği alabiliyordu; ikinci iş kayıtsız çalışıyor veya reddediliyordu. Aynı düzeltme geçici dosya, sunucu profili ve hesap kimliklerini de kapsar.
- **Windows, ayarları kaydetme:** Ayar, kimlik bilgisi veya token dosyası o an başka bir programda açıksa kayıt kısa süre yeniden denenir; yine olmazsa eski dosya korunur ve hata bildirilir.
- **Windows, Dropbox'tan taşıma:** Korunması gereken boş kaynak klasörü artık silinmez.
- **Windows, NCShare sabit portu:** Portu yalnızca bu bilgisayarda (127.0.0.1) kullanan başka bir program artık fark edilir; dolu veya Windows'un ayırdığı portta ne yapılacağı açıkça yazılır.

### Internal
- Go testleri artık Windows'ta da çalışıyor; GitHub Actions Windows, Linux, frontend ve `govulncheck` kontrolleri geçti.
- Bulut Röle: yalnızca Windows yollarında görülen `preflight` hatası düzeltildi. Sunucudaki 3.11.21 rölesinin güncellenmesi gerekmez.

## [3.11.21] - 2026-12-23

### ⚠️ Yükseltmeden önce okuyun
- **Bulut Röle sunucusunu da güncelleyin:** Akıllı Atla ile taşımadaki dosya kaybı sunucu tarafındadır. Yalnızca masaüstünü güncellemek eski röledeki hatayı gidermez.
- **Röle artık parolasız dışa açılmaz:** Loopback dışındaki bir adreste `RELAY_API_PASS` veya `RELAY_API_TOKEN` yoksa sunucu başlamaz. `RELAY_API_USER` tanımlı, parolası boşsa token olsa bile başlamaz.
- **3.11.20'ye geri dönecekseniz** önce NCommander'daki başarısız işler listesini temizleyin; eski sürüm yeni koruma kayıtlarını tanımaz.

### Fixed
- **Bulut Röle, dosya kaybı:** Akıllı Atla ile taşımada içeriği farklı bir dosya "aynı" sayılıp kaynağı silinebiliyordu. Kaynak artık yalnızca hedefteki içerik doğrulandığında silinir; doğrulanamazsa dosya notla atlanır ve kaynak kalır.
- **Bulut Röle, aynı hedefe yazan dosyalar:** İki öğe aynı hedef dosyayı aynı anda yazamaz; yazılan hedefler kopyadan önce kalıcı kaydedilir ve sunucu yeniden başlasa da korunur. Durdurulan bir kopyanın gerçekten bittiği doğrulanmadan hedef serbest kalmaz (iptal/duraklatma en çok 15 saniye sürebilir).
- **Bulut Röle, atlanan kopyalar:** rclone'un boyut ve tarih aynı diye atladığı kopya artık başarı sayılmaz; "Üzerine yaz" içeriği gerçekten yeniler.
- **NCommander, dosya kaybı:** Hedefte aynı ada dönüşen iki dosyanın birbirinin üzerine yazması, klasör taşımasında "Başarısızları yeniden dene"nin dosyaları yanlış klasöre koyması veya ezmesi ve bir dosyanın kendi üzerine taşınması artık kayba yol açmaz. Koruma işin yeniden denemelerini ve devamlarını da kapsar.
- **NCommander, yeniden deneme sonucu:** Yeniden deneme bir dosyayı yalnızca yolu aynı diye "tamamlandı" saymaz; değişen dosya aktarılır, aynı kalan atlanır, aktarılamayan bildirilir. Drive'da `(1)`, `(2)` kopyaları birikmez; geçmişi temizlemek süren aktarımı bozmaz.
- **NCommander, Drive'da aynı adlı dosyalar:** Aynı klasördeki aynı adlı dosyalar ayrı ayrı aktarılır (önceden biri atlanıp iş başarılı görünüyordu). F5, F6 ve F8 yalnızca seçilen dosyaya uygulanır; F8 diğer dosyayı çöpe atmaz.
- **NCommander, boyutu bilinmeyen kaynaklar:** Google Dokümanlar gibi boyutu bilinmeyen kaynaklar taşımada silinmez.
- **Dropbox:** Türkçe karakterli adlarda yükleme/indirme başlığı, büyük dosya oturumlarının kopma sonrası sürdürülmesi, hız sınırı beklemesi, tarih ve içerik karşılaştırması düzeltildi.
- **E-posta:** İleti kodlaması ve başlıkları düzeltildi; Bulut Röle iş sonuçları ve uyarıları gönderilir, aynı anda biten işler tek iletide toplanır.
- **Tünel yedeği:** Otomatik modda çalışmayan tünelden sonrakine geçilir.

### Changed
- **MD5 vermeyen FTP/SFTP hedefleri:** Akıllı Atla aynı boyuttaki dosyayı tarihi farklı olsa da atlar; içerik değiştiyse "Üzerine yaz" seçin.
- **Bulut Röle politikaları:** "Yalnızca yeniyse" ve "MD5 doğrula" rölede desteklenmez; sessizce başka politika uygulanmaz, yerel aktarım önerilir.
- **Yeniden dene:** Özgün klasörü belirlenemeyen dosya yeniden denenmez, nedeni bildirilir.
- **Drive'da aynı adlı klasörler:** Hangisinin kastedildiği bilinemediği için kopyalanmaz ve taşınmaz; hata olarak bildirilir, klasörler kaynakta kalır. Birinin adını değiştirip üst klasörü yeniden aktarın.
- **Adlandırılmış Cloudflare tüneli:** Otomatik modda genel adresi (public host) girilmemişse durdurulur ve sıradaki tünel denenir.

- **`scripts/relay_vps.sh deploy`:** Kurmadan önce sürümü, sunucu ayarını ve süren işleri denetler, ikiliyi ve veritabanını yedekler, yeni sürüm sağlıklı açılmazsa eskisine döner. `rollback` komutu eklendi. Ayarlar git'e girmeyen `scripts/relay_vps.local.env` dosyasından okunur.
- **`gdrivetools-relay`:** `version` ve salt okunur `preflight` komutları eklendi.

### Security
- Go 1.27.5 ve bağımlılık güncellemeleri; `govulncheck` CI zincirine eklendi.

### Internal
- GitHub Actions CI ve sürüm akışları tüm Go ve frontend testlerini çalıştırır; tünel testleri dış ağa çıkmaz. Dropbox App Key'leri depo **secret**'larından okunur (`DROPBOX_FULL_APP_KEY`, `DROPBOX_APP_FOLDER_APP_KEY`).

### Bilinen sınırlar
- Aynı fiziksel klasöre iki ayrı profil, protokol veya adresle ulaşılırsa aynı hedef olduğu anlaşılmaz; büyük/küçük harf ayırmayan FTP/SFTP/NCShare hedefleri de tanınmaz. Böyle bir klasöre aynı anda iki aktarım göndermeyin.
- MD5 vermeyen hedeflerde "Yeniden adlandır" ile yeniden denenen taşıma `(1)`, `(2)` kopyaları ekleyebilir; dosya kaybolmaz.
- Bulut Röle sunucusuna gönderilen klasör işleri, klasörün içindeki aynı adlı Drive dosyalarını denetlemez; böyle klasörlerde röle yerine normal aktarımı kullanın.
- `relay_vps.sh deploy` sunucudaki servis dosyalarını değiştirmez; rclone'un `--max-stats-groups` ayarı yalnızca `install_relay_server.sh` yeniden çalıştırılınca eklenir.

## [3.11.20] - 2026-12-22

### Changed
- **Kurumsal e-posta kimliği:** Paylaşım servisi test, rapor ve uyarı e-postaları artık `GDrive Araçları Rapor Servis Hizmeti` kimliğiyle gönderiliyor. Mesajlara `Message-ID`, `Organization`, `Reply-To`, `X-Mailer` ve `Auto-Submitted` başlıkları eklendi; gönderen görünen adı ve gövde altbilgisi kurumsallaştırıldı. Test e-postasındaki “Test” ifadesi kaldırıldı ve konu başlıkları sistem bildirimi formatına getirildi.

## [3.11.19] - 2026-12-22

### Changed
- **NCommander sağlayıcı etiketleri:** Kaynak seçici, panel başlığı, breadcrumb, iş/kuyruk ve karşılaştırma/favori etiketleri Google Drive / Dropbox sağlayıcı adı ve hesabı birlikte gösterir; Dropbox erişim modu (Full Dropbox / App Folder) korunur. Kaynak seçicide iki sağlayıcı için ortak bulut ikonu yerine sağlayıcıya özel ikonlar kullanılır.

## [3.11.17] - 2026-12-22

### Added
- **Dropbox hesapları (NCommander):** Ayarlar → Hesap bölümünde Google Drive hesaplarının yanında Dropbox hesapları eklendi. **Full Dropbox** ve **App Folder** erişim modları ayrı Dropbox uygulamalarıyla desteklenir; OAuth 2.0 PKCE ile bağlanır, yenileme token'ı saklanır, kota yenilenebilir ve hesap kaldırılabilir. Dropbox hesapları NCommander'da kaynak/hedef olarak seçilebilir; listeleme, indirme, yükleme (büyük dosyalar için oturumlu yükleme), klasör oluşturma, yeniden adlandırma, kopyalama, taşıma, silme (Dropbox silinen dosyalar), arama, karşılaştırma ve kuyruk işlemleri desteklenir. Birden fazla Dropbox hesabı ve aynı e-postanın iki erişim modu ayrı hesaplar olarak tutulur.
- **Bulut Hesapları bölümü:** Hesap bölümü sağlayıcı gruplarına ayrıldı (Google Drive / Dropbox); Dropbox hesap kartları e-posta, erişim modu rozeti, kota çubuğu, kota yenileme ve kaldırma işlemlerini gösterir. NCommander kaynak seçicisi ve karşılaştırma kaynak listesi Dropbox hesaplarını da içerir.
- **Dropbox App Key derleme entegrasyonu:** `scripts/dropbox_app_keys.local.env` üzerinden `DROPBOX_FULL_APP_KEY` ve `DROPBOX_APP_FOLDER_APP_KEY` değerleri derlemeye `-ldflags -X` ile gömülür; App Secret gerekmez. Anahtarlar yoksa Dropbox ekleme devre dışı kalır ve arayüzde yapılandırma uyarısı gösterilir.

### Fixed
- **`gdrivetools-relay` Pause → Resume / Retry:** `ResumeJob` ve `RetryFailedItems` artık `cred_envelope_enc` alanını `sql.RawBytes` ile `QueryRow().Scan` yapmıyor; kimlik bilgisi varlığı SQL içinde `0/1` olarak kontrol ediliyor. Bu, duraklatılmış bir işi devam ettirirken veya başarısız öğeleri yeniden denerken oluşan `HTTP 500: sql: RawBytes isn't allowed on RowScan` hatasını giderir.
- **NCommander USB sürücü algılama:** Yerel panelde **Yenile** artık sürücü listesini de yeniler; NCommander görünürken yaklaşık 2,5 saniyelik hafif bir kontrol, pencere odağı ve sekme geri gelişi sürücü listesini tazeler. Eklenen/çıkarılan USB sürücüleri sürücü düğmelerine ve "Bu Bilgisayar" kök listesine otomatik yansır.

## [3.11.16] - 2026-12-22

### Fixed
- **`gdrivetools-relay` parola sıfırlama:** `reset-supervisor-password` ve `reset-admin-password` artık kurulu `/etc/gdrivetools-relay/relay.env` içindeki `RELAY_DATA_DIR` değerini otomatik kullanır; olmayan veritabanında yeni DB oluşturmaz, parolaları kırpmaz ve kullandığı veritabanı yolunu yazar.
- Eski bir Supervisor token'ı, Admin parolasıyla yetkilendirilen doğrulama ve parola değiştirme uç noktalarını artık engellemez.
- Supervisor parola sürümü artırılırken parola hash'i yeniden yazılmaz (eşzamanlı parola değişimiyle yarış önlenir).

### Added
- **Admin parola doğrulama ucu:** `POST /api/v1/admin/verify` ve `GET /api/v1/supervisor/status` yanıtında `admin_same_as_supervisor` bilgisi.
- **Masaüstü Admin doğrulama kilidi:** Ana Yönetici işlemleri, mevcut Admin parolası `/api/v1/admin/verify` ile doğrulanmadan pasif kalır; parola diske yazılmaz, panel kapanınca veya mevcut parola alanı değişince kilitlenir.
- **Bellek içi geçici Supervisor oturumu:** “Bu cihazda hatırla” işaretsizken token yalnızca uygulama belleğinde tutulur; işaretliyken 30 gün şifreli saklanır. Eski sürümlerden kalan geçici disk token’ları açılışta temizlenir.
- **İlk geçiş uyarısı:** Admin ve Supervisor parolasının aynı olduğu durumlar için `admin_same_as_supervisor` bilgisi kullanılarak uyarı gösterilir.

### Changed
- Supervisor oturum rozetleri “Aktif (Röle Kapalı)” durumunu gösterir ve dil değişiminde dinamik olarak yenilenir.
- 9 dilde Supervisor açıklaması güncellendi; Supervisor’ın parola değiştirebildiği ifadesi kaldırıldı.
## [3.11.15] - 2026-12-22

### Added
- **2 seviyeli yetki modeli (Admin + çoklu Supervisor):** `gdrivetools-relay` artık ayrı Admin parolası tutar. Supervisor parolasını değiştirmek (`POST /api/v1/supervisor/password`), tüm Supervisor oturumlarını sonlandırmak (`POST /api/v1/supervisor/revoke-all`) ve Admin parolasını değiştirmek (`POST /api/v1/admin/password`) yalnızca Admin parolasıyla yapılabilir; Supervisor token'ı tek başına yetki vermez. Birden fazla PC aynı anda Supervisor olabilir. Mevcut kurulumlarda ilk Admin parolası mevcut Supervisor parolasıyla aynı başlar; `reset-admin-password` CLI, `RELAY_ADMIN_INIT_PASSWORD` ve kurulum betiğinde `--admin-pass` / `ADMIN_INIT_PASS` eklendi.
- **"Bu cihazda hatırla (30 gün)" oturum seçeneği:** işaretsizse Supervisor oturumu uygulama açılış/kapanışında silinir.
- **👑 Ana Yönetici (Admin) İşlemleri paneli:** Admin parolası saklanmaz, her işlemde istenir ve onay diyaloğu gösterilir (9 dil, 2164 anahtar).

### Fixed
- Ayarlar'da Supervisor rozeti aktifken yeşil renkte "Pasif" yazıyordu (statik `data-i18n` dil yenilemede metni eziyordu); rozet artık sunucudan canlı doğrulanan gerçek durumu gösterir ("Aktif (Kayıtlı)", "Aktif (Geçici)", "Pasif").
- Parola kutusuna yazılan her değerin mevcut parola doğrulanmadan Supervisor parolasını değiştirmesi engellendi.
- "Bulut Rölesini kullan" işareti kaldırılsa da Supervisor oturumu korunur ve durum doğru gösterilir.

## [3.11.14] - 2026-12-21

### Fixed
- **Bulut Röle Sunucusu (`gdrivetools-relay`) içi boş klasörlerin kopyalanması:** `pkg/relayserver` artık `operations/mkdir` (`MakeDir`) ile dosya içermeyen tüm boş klasörleri (iç içe boş klasörler dahil, sığdan derine sıralı) hedefte oluşturur ve yalnızca boş klasör içeren işleri de (`NextEmptyDirOnlyJob`) eksiksiz tamamlar. Dolu klasörlerde gereksiz `mkdir` çağrısı yapılmaz; `mkdir` hatası durumunda `F6` modunda kaynak boş klasör silinmez.

## [3.11.13] - 2026-12-21

### Changed
- **9 dilde ⚡ Röle Merkezi rozet ve işlem etiketi yerelleştirmesi (`2140` anahtar):** 8 durum rozeti (`relay_status_*`) ve `F5`/`F6` işlem etiketleri (`relay_op_copy`, `relay_op_move`) tüm 9 dil dosyasına eklendi ve `cloudRelayJobs.js` içinde bağlandı; `README.md` ve `README.tr.md` son özelliklerle güncellendi.

## [3.11.12] - 2026-12-21

### Added
- **⚡ Röle Merkezi (`⚡ Relay Hub`) canlı dosya görünürlüğü & açılır özet çekmece:**
  - `pkg/relayserver/`: `source_label`, `target_label` (geriye uyumlu `ALTER TABLE`), `active_items`, `last_completed_path`, `last_scanned_path` alanları ve hafif `GET /api/v1/jobs/{id}/summary` endpoint'i (Aktif / Son 5 Biten / Sıradaki 5 / ilk 20 Hatalı + durum sayıları, cihaz izolasyonu ve Supervisor yetkili).
  - `pkg/cloudrelay/` & `pkg/ncommander/cloud_relay_bridge.go` & `app_cloudrelay.go`: `GetJobSummary` / `RelayGetJobSummary` ve Google Drive hedefinde gerçek klasör yolunu koruyan okunaklı `SourceLabel` / `TargetLabel`.
  - `frontend/src/modules/cloudRelayJobs.js`: sol üstte **`🟢 Canlı`** / **`⚪ Yerel önbellek`** (`seq=...` fare ipucu), kart üzerinde `SCANNING` sayacı ve son taranan yol, aktif dosya(lar) + dosya içi yüzde, son biten dosya, istemci tarafı yumuşatılmış **anlık hız (MB/s) + ETA** ve tıklanabilir 4 gruplu özet çekmece (yalnızca açık kart 3 sn'de bir yenilenir).
  - Üst düğme **`⚡ Röle Merkezi`**, pencere başlığı **`⚡ Bulut Röle Merkezi (7/24)`** olarak yenilendi; tüm 9 dil **2130** simetrik anahtara güncellendi.

## [3.11.11] - 2026-12-21

### Fixed
- **Bulut Röle Sunucusu (`gdrivetools-relay`) FTP/uzak klasör taramasında çift yol hatası:** `pkg/relayserver/backend.go` (`parseRCEntry`) içinde Rclone `operations/list` yanıtındaki `item.Path` zaten `rootPath` ile başlamışken `rootPath` tekrar öne ekleniyordu (`Windows/NETSISERP/9_0_72_0/Windows/NETSISERP/9_0_72_0/...`). Yol zaten `root` ile başlıyorsa tekrar birleştirilmeyecek şekilde düzeltildi; birim testi (`TestParseRCEntry_AvoidsDoubleRootPrefix`) eklendi.

## [3.11.10] - 2026-12-21

### Fixed
- **NCommander sütun genişliği normalizasyonu:** Bazı sütunlar (`Tür`, `Boyut`, `Paylaşan`) gizlendiğinde kalan görünür sütunların yüzdesi `%100`'e tamamlanmadığı için `Tarih` sütununun tüm boşluğu kaplaması ve `Ad` sütununun daralması giderildi (`computeEffectiveColumnWidths`). Gizlenen sütunların alanı otomatik olarak `Ad` sütununa aktarılır (toplam her zaman `%100`, `Ad` en az `%25`; sürükleme sırasında `Ad` en az `%20`, diğer sütunlar en az `%8`).
- **Frontend regresyon Suite 18:** `performCopy` / `performMove` içindeki `NCCheckCloudRelay` ön kontrolü sonrası `confirmDriveQuota` sıra testi `callApp('NCStart` ile düzeltildi.

### Added
- **F9 (Fark Listesi) & Alt+F7 (Dosya Arama) `manifest` modu:** Seçili dosya listeleri `SubmitManifestJob` üzerinden 1000'li batch halinde `gdrivetools-relay` sunucusuna teslim edilir; onay pencerelerinde Bulut Röle bilgisi ve **"Bu işlemde yerel bilgisayar üzerinden aktar"** (`force_local`) seçeneği eklendi.
- **Servis kapalıyken doğrudan arka plan SSE + delta senkronizasyonu:** `gdrivetools-service` bağlı değilken masaüstü uygulaması açılışta delta eşitleme ve canlı SSE dinleme yaparak yerel `queue.db` aynasını ve `☁️ Bulut İşleri` görünümünü güncel tutar.
- **7 dil çevirisi & README:** `ar`, `de`, `el`, `es`, `fa`, `fr`, `ru` dil dosyalarındaki eksik/fallback Bulut Röle anahtarları tamamlanarak 9 dil × **2120** simetrik anahtar sağlandı; `README.md` ve `README.tr.md` güncellendi.

## [3.11.1] - 2026-12-21

### Fixed
- **7/24 Bulut Röle Sunucusu (`relay_server`) iş teslimi & UI barı:**
  - `pkg/ncommander/cloud_relay_bridge.go` (`SubmitServerJob`): NCommander ön yüzünün JSON dizesi olarak gönderdiği seçili öğeler artık `ParseQueueItemsJSON` ile ayrıştırılarak gerçek dosya/klasör yolu çıkarılır (`kaynak dosya bulunamadı: {"path":...}` hatası giderildi).
  - Hedef Google Drive iken `dstSpec` zaten `root_folder_id` ile hedef klasöre kilitli olduğundan `reqTargetDir` boş gönderilerek çift klasör oluşması önlendi; kaynak Google Drive olduğunda kök yol güvenli oluşturuldu.
  - `frontend/src/modules/tabNCommander.js`: `relay_server` modunda yerel alt işlem barı (`showOperationProgress`) artık açılıp takılı kalmaz; teslim sonrası otomatik **`☁️ Bulut İşleri`** penceresi açılır.

## [3.11.0] - 2026-12-21

### Added
- **7/24 Bağımsız Bulut Röle Sunucusu (`gdrivetools-relay` & `pkg/relayserver/`):** Uygulama veya bilgisayar kapansa dahi FTP/FTPS/SFTP ⇄ Google Drive aktarımlarını sürdüren merkezi Go orkestratörü (`relay_queue.db` SQLite WAL + loopback `rclone rcd`).
  - **Çoklu istemci & adil sıralama:** `client_id` / `client_name`, `idempotency_key`, `global_max_concurrent` (varsayılan 2), `max_per_host` (varsayılan 2) ve istemciler arası round-robin seçim.
  - **Büyük klasörler & güvenlik:** `server_scan` akışlı tarama (`202 Accepted`) + 1000'erli `manifest` yükleme; `RELAY_MASTER_KEY` ile iş bazlı AES-256-GCM şifreli kimlik zarfı (tamamlanma/iptalde anında imha, hatalı/kota işlerde 7 gün TTL).
  - **F6 & Kota:** Hedef boyut/MD5 doğrulamalı otonom kaynak silme (hata/atlama olan klasör silinmez), çakışma politikaları (`smart_skip`/`overwrite`/`rename`/`skip`) ve Google Drive hesap bazlı `PAUSED_QUOTA`.
  - **Supervisor Yetki Sistemi:** Argon2id parola doğrulama, 5 hatalı denemede 15 dk IP ban (`429`), `password_version` destekli HMAC-SHA256 oturum tokenı (yerelde şifreli hatırlama; parola değişince diğer cihazların oturumları düşer), tüm cihazların işlerini izleme/durdurma/iptal/silme/yönetme.
  - **Çift Modlu Senkron Köprüsü (`gdrivetools-service` + `queue.db` v2):** `gdrivetools-service` çalışıyorsa `since_seq` delta sync + canlı SSE + SMTP bildirimlerini servis yürütüp yerel IPC ile paylaşır; servis kapalıysa masaüstü doğrudan bağlanır.
  - **Arayüz & 9 Dil:** Ayarlar → Bulut Aktarım'a `relay_server` seçeneği, cihaz kimliği ve **🛡️ Supervisor Yetkisi** kartı; NCommander'a **`☁️ Bulut İşleri`** paneli ve 9 dilde `+26` anahtar.
  - **Sıfır-Kesinti VPS Kurulum Betiği (`scripts/install_relay_server.sh`):** Mevcut `5572` Rclone servisiyle çakışmaması için loopback `127.0.0.1:15572` (`--rclone-port`), `systemd` birimleri, SAN'lı TLS/CA üretimi ve `scripts/build_linux.sh` entegrasyonu.

## [3.10.02] - 2026-12-20

### Fixed
- **Anonim FTP parola hatası (Rclone Bulut Rölesi ve normal FTP):** Kullanıcı adı profilde açıkça `anonymous` veya `ftp` (büyük/küçük harf duyarsız) olarak yazılıp parola boş bırakıldığında `pass` alanı boş kalıyor ve Rclone `NewFS decrypt password: input too short when revealing password - is it obscured?` hatasıyla duruyordu. `pkg/cloudrelay/adapters.go` ve `pkg/ncommander/ftp_source.go` içinde bu durumda otomatik `"anonymous"` parolası atanacak şekilde düzeltildi; birim testi eklendi (`TestBuildFTPSpec_AnonymousPasswordDefaults`).

## [3.10.01] - 2026-12-20

### Added
- **NCommander Bulut Aktarım Rölesi (Rclone RC):** Çift yönlü `FTP/FTPS/SFTP ⇄ Google Drive` aktarımlarını yerel bilgisayara uğramadan (0 KB yerel internet kullanımı) uzak Rclone sunucusu üzerinden gerçekleştiren genişletilebilir röle altyapısı (`pkg/cloudrelay`, `pkg/ncommander/cloud_relay_bridge.go`).
  - **Genişletilebilir sağlayıcı ve adaptör mimarisi:** `CloudRelayProvider` arayüzü (`RcloneDaemonProvider` aktif, `CloudRunJobProvider` ilerideki Google Cloud Run Jobs fazı için hazır iskelet) ve `RelayEndpointAdapter` kayıt yapısı (`FTP/FTPS`, `SFTP`, `Google Drive`; ileride Dropbox/S3 adaptörlerine hazır).
  - **Güvenlik ve kimlik doğrulama:** `rclone.conf` yazımı olmadan stateless JSON remote (RAM'de tam OAuth token ve önbellekli `/core/obscure`), satır kırılımlı Base64/PEM destekli katı CA sabitleme (TLS 1.2+), HTTP Basic Auth ve diskte `EncryptPassword` ile şifreli parola saklama.
  - **Ayarlar 4. sekme (`☁️ Bulut Aktarım (Rclone)`):** Aç/kapa anahtarı, sağlayıcı seçimi, URL/kullanıcı/parola/CA alanları, canlı **Bağlantıyı Test Et** butonu, `e2-micro` (1 GB RAM) koruması için ayrı eşzamanlı transfer limiti (varsayılan `2`, aralık `1–8`) ve FTPS kendi imzalı sertifika izni.
  - **F5/F6 onay akışı ve 0 KB yerel doğrulamalı F6 Taşıma:** Uygun çiftlerde `NCCheckCloudRelay` ön kontrolü; bağlantı hazırsa isteğe bağlı *"Bu işlemde Rclone yerine yerel bilgisayar üzerinden aktar"* kutucuğu, erişilemezse uyarı ve yerel devam onayı. F6 Taşıma'da `TargetFs.Stat` boyut (ve mevcutsa MD5) doğrulamasıyla yerel indirme yapmadan kaynak silinir; ara hatada yerel kotayı korumak için sessiz yerel düşüş yapılmaz.
  - **Çoklu dil:** Yeni UI anahtarları `tr`/`en` ve 7 yeni backend `log_*` anahtarı tüm 9 dil dosyasında eklendi.

## [3.9.1] - 2026-12-18

### Fixed
- **Arama sonuçlarından kopyalama/taşıma hedefi:** Hedef, pencerenin son açıldığı panelin karşısındaki panel sayılıyordu. Arama sağ panelden yapılıp pencere sol panelden yeniden açılınca hedef arama klasörünün kendisi oluyordu; klasör yapısı korunduğunda her dosya "zaten hedefte" sayılıp liste boş geliyordu. Hedef artık sonuçların arandığı panelin karşısındaki paneldir (sayfa yenilendiyse arama klasörünün açık olduğu panel esas alınır).
- **Yol kolonu filtresi tam yola uygulanır:** `d:`, `d:\users`, `d:/users` gibi sürücü harfli yollar artık eşleşir; `\` ve `/` aynı sayılır. Önceden yalnızca arama klasörüne göre yol karşılaştırıldığı için `d:` hiçbir şey bulmuyordu.
- Karşı panelde klasör açık değilken (sürücü listesi) Kopyala/Taşı, "Hedef panel bulunamadı" yerine hangi panelde klasör açılması gerektiğini söyler.

### Added
- Kopyala/Taşı onay penceresinde hedef seçimi: "Sol panel: …" ve "Sağ panel: …". Klasör açık olmayan panel seçilemez. Hedef arama klasörünün kendisiyse ve klasör yapısı korunuyorsa pencere bunu uyarı olarak gösterir.
- Arama penceresinde "Temizle" düğmesi: sonuçları, kolon filtrelerini, grup filtresini ve seçimi sıfırlar; "🔍 N sonuç" göstergesi kaybolur. Arama metni kalır.
- Sonuç kolonları başlık kenarından sürüklenerek genişletilebilir; genişlik kaydedilir, kenara çift tıklamak varsayılana döndürür.
- 11 yeni metin, 9 dil.

## [3.9.0] - 2026-12-18

### Added
- **NCommander dosya arama (Alt+F7):** Etkin panelin klasöründen en alt klasöre kadar arar. Tüm kaynaklarda çalışır: yerel, Google Drive (paylaşım bağlantıları dahil), FTP, SFTP, NCShare. Sonuçlar ayrı bir pencerede listelenir; pencere kapatılıp araç çubuğundaki "🔍 N sonuç" göstergesiyle yeniden açılabilir, sayfa yenilense de sonuçlar kalır.
  - Sorgu: `*`, `?` ve `%` joker karakterleri, virgülle birden fazla terim, `!` ile hariç tutma, tırnaklı terim. Türkçe I/ı/İ/i aramada eşit sayılır.
  - Rumuzlar: filtre listeleri ad vererek kaydedilir (ör. `medya`, `video`) ve virgülle birlikte çağrılabilir (`medya, video, !*_tmp*`).
  - Sonuç listesi: tam yol kolonu; ad, yol, uzantı, boyut, tarih ve "Aynı mı?" kolonlarında filtre; artan/azalan sıralama. Hatalı yazılmış bir kolon filtresi kırmızı çerçeveyle gösterilir ve hiçbir sonuç listelenmez.
  - Kopyala (F5), Taşı (F6), Sil (F8): seçili ya da görünen sonuçlar normal aktarım kuyruğuyla işlenir. Klasör yapısı varsayılan olarak korunur; istenirse dosyalar tek klasörde toplanır (çakışan adlar `a (2).jpg` olur). Onay penceresi işlenecek dosyaları ve atlananları gösterir; iş, önizlemede görünen dosyalarla başlar.
  - Aynıları bul: adı ve boyutu aynı dosyalar MD5 ile karşılaştırılır (yerel MD5 değerleri önbelleğe alınır, Drive kendi `md5Checksum` değerini kullanır). "Gruptan biri hariç seç" her gruptan bir dosyayı bırakıp gerisini seçer.
  - Enter, dosyanın klasörünü açar ve dosyayı seçili getirir. Klasör sağ tık menüsünde "Burada ara…" vardır.
  - Hızlı Drive araması: klasörler seviye seviye, 40 klasör tek sorguda listelenir; bir sorgu başarısız olursa klasör klasör taramaya dönülür ve loga yazılır.
  - 9 dil.

### Fixed
- **Windows'ta sürücüye göreli yolla silme engellendi:** `C:` veya `C:klasör` gibi sürücü harfinden sonra `\` olmayan bir yol, o sürücünün o anki çalışma klasörü anlamına geliyordu ve kök korumasından geçip o klasörün içini özyinelemeli siliyordu. Bu tür yollar artık "sürücüye göreli yol silinemez" hatasıyla reddedilir.

### Notes
- Aynı Drive klasöründe aynı adı taşıyan iki öğe, kuyruk öğeleri yol ile çözüldüğü için arama sonuçlarından kopyalama/taşıma/silme işlerine alınmaz; onay penceresi bunu belirtir.

## [3.8.2] - 2026-12-17

### Added
- **Biten görev barı kendiliğinden kapanır:** NCommander, İndirme, Yükleme, Gmail ve Mükerrer Temizleme barları, iş hatasız bittiyse ayarlanan süre sonunda (varsayılan 8 sn) kendi ✕ düğmesiyle kapanır; kalan süre ✕'in yanında görünür. Sayaç yalnızca kullanıcı barı görebiliyorken işler: pencere öndeyken, bar etkin sekmedeyken, açık bir pencere (uyarı, ayarlar, görüntüleyici) yokken, fare barın üzerinde değilken ve iş bittiğinden beri fare/klavye kullanıldıysa. Pencere küçültülür veya başka bir yere geçilirse sayaç durur ve dönüşte tam süreden başlar. Hatalı, kalıcı hatayla durmuş, kota nedeniyle duraklatılmış veya atlanan öğesi olan işlerin barı açık kalır. Ayarlar → Genel: "Biten görev barını otomatik gizle (saniye)"; -1 = kapalı (eskisi gibi yalnızca ✕ ile kapanır). 9 dil.

### Fixed
- Diff list confirm dialog (F5/F6/F8) now says when the job is limited to the selected item or the current folder, shows the category counts for that scope, and offers a "Whole difference list" button. When the scope has nothing to process it says so, and the disabled Confirm button now looks disabled.
- Windows installer no longer prints `ERROR: The process "GDriveTools.exe" not found.` when the app is not running; it logs that the close step was skipped instead.

## [3.8.1] - 2026-12-16

### Added
- **NCommander fark listesini temizleme:** Araç çubuğunda "Karşılaştır (F9)" düğmesinin yanına, fark listesi varken görünen "🧹 Karşılaştırmayı temizle" düğmesi eklendi. "Karşılaştırma eski" uyarı şeridinin sağ ucundaki ✕ da listeyi temizler; şeridin yazısına tıklamak yine yeniden karşılaştırır.

### Fixed
- **Fark listesi işi sonu logu:** Karşılaştırmadan sonra değiştiği için atlanan öğe olan bir iş, logda artık "başarıyla tamamlandı" demiyor; "işlem tamamlandı; N öğe atlandı" uyarısı yazıyor (9 dil).
- **Hedefi değişen öğenin logu:** Karşılaştırmadan sonra hedef taraftaki dosya değiştiği için atlanan öğede log artık değişen hedef yolunu gösteriyor (önceden dokunulmamış kaynağın yolu yazıyordu).

## [3.8.0] - 2026-12-16

### Added
- **Ortak özyinelemeli fark listesi (NCommander F9 ve Karşılaştırma sekmesi):**
  - İki ekran da artık alt klasörler dahil tek bir arka uç fark motoru kullanır; sonuç tek etkin fark kümesinde tutulur ve iki sekme aynı listeyi/onay penceresini paylaşır.
  - Herhangi iki kaynak (yerel, Google Drive, FTP/SFTP, NCShare) iki yönlü karşılaştırılabilir; Drive kısayolları, mükerrerler ve Google Doküman türleri güvenli biçimde işaretlenir.
  - F5 (kopyala), F6 (taşı) ve F8 (sil) yalnızca listelenen farklara işler; onay penceresi "aynı olan dosyalara dokunulmaz" bilgisini ve kategori sayılarını gösterir.
  - Yerel ve Drive silme çöp kutusuna gider; FTP/SFTP/NCShare silme kalıcıdır ve kırmızı uyarıyla gösterilir.
  - Kopyalama, taşıma, silme ve üzerine yazmadan önce kaynak (ve üzerine yazılacak hedef) yeniden doğrulanır; karşılaştırmadan sonra değişen veya kaybolan öğeler atlanır ve nedeniyle raporlanır. Böylece karşılaştırmadan sonra değişen (ör. yanlışlıkla boşaltılan) bir kaynak, karşı taraftaki sağlam dosyanın üzerine kopyalanmaz.
  - Yalnızca fark listesinden başlatılan silmeler (F8, fark listesi kipinde) transfer kuyruğunda (SQLite) çalışır, kalıcıdır ve uygulama yeniden açıldığında devam ettirilebilir; normal Del/Shift+Del silmeleri eskisi gibi hemen çalışır.
  - Fark listesi işinin "yeniden dene"si yalnızca başarısız (HATA) öğeleri yeniden çalıştırır ve kayıtlı anlık görüntüyle yeniden doğrular; karşılaştırmadan sonra değiştiği için atlanan (ATLANDI) öğeler yeniden denenmez, onlar için yeniden karşılaştırılır (F9).
  - Karşılaştırma kökleri kaynak türünün kurallarıyla normalize edilir (ör. FTP'de `pub` → `/pub`); yanlış adreslenen ya da bulunamayan bir kök boş taranmak yerine hata verir; yalnızca sürücü harfi (`C:`) kök olarak kabul edilmez (`C:\` kullanın).
  - Karşılaştırılan bir kökün içinde Shift+Del (kalıcı silme) fark listesini dikkate almaz; öncesinde ek bir uyarı gösterilir.
  - Ad karşılaştırmaları Unicode NFC ile yapılır (macOS/NCShare NFD adları ile Türkçe `İ/ı` büyük/küçük harf farkları doğru ele alınır); okunamayan klasörler "bilinmiyor" sayılır ve karşı taraf silme adayı olmaz.
  - Karşılaştırma favorileri `favorites.json` içinde yeni çift alanlarıyla (`left_kind`, `left_path`, `right_kind`, `right_path`, `left_drive_id`, `right_drive_id`) saklanır; eski `label: "pair:{json}"` biçimi okunmaya devam eder.

### Upgrade notes
- **Sürüm düşürme:** Eski sürümler kuyruktaki bir silme işini devam ettirirken onu kopyalama işi sanar. Daha eski bir sürüme dönmeden önce kuyruktaki silme işlerini bitirin ya da kuyruğu temizleyin.

### Removed
- Eski Karşılaştırma yolları kaldırıldı: `NCComparePanels`, `NCCompare`, `CompareFolders`, `SyncCompareUpload`, `SyncCompareDownload`, `pkg/gdrive/compare.go`, `pkg/ncommander/compare.go` ve 31 kullanılmayan dil anahtarı.

## [3.7.1] - 2026-12-15

### Changed
- **Yeniden derleme sürümü:** 3.7.0'daki log ve arayüz çevirileri (9 dil) tüm dağıtım paketlerinde (Linux ikili, `.deb`, `.AppImage`, Windows `.exe`, kurulum ve taşınabilir ZIP) 3.7.1 sürüm numarasıyla yeniden derlendi. Kod değişikliği yoktur.

## [3.7.0] - 2026-12-14

### Added
- **Loglar Seçili Arayüz Dilinde (`pkg/i18n`, `app.go`, `frontend/src/modules/i18n.js`, `lang/lang_*.json`):**
  - Yeni `pkg/i18n` paketi seçili dil dosyasını açılışta ve dil değiştiğinde (`SetLogLanguage`) yükler; 506 Go log mesajı ve 62 arayüz `logAction` mesajı çeviri anahtarlarına taşındı ve 9 dile çevrildi (her dil dosyasında 1778 anahtar).
  - `Tf` bir çeviriyi yalnızca fmt yer tutucuları Türkçe metinle aynıysa kullanır; aksi hâlde Türkçe metne döner. `langfiles_test.go` tüm dillerin log anahtarlarını bu açıdan denetler.
  - Bilinen sınırlar: `%v` ile eklenen iç hata metinleri, arka plan paylaşım servisinin kendi logları ve dil değişmeden önce panelde olan satırlar çevrilmez.

### Fixed
- **Arayüzde kalan Türkçe sabit metinler 9 dile çevrildi (397 yeni anahtar).**

## [3.6.5] - 2026-12-11

### Fixed
- **NCommander: Windows'ta geçersiz karakterli Drive dosya adlarının yerel klasöre kopyalanamaması (`pkg/ncommander/target_name.go`, `operations.go`):**
  - Google Drive / FTP / SFTP kaynağından Windows yerel hedefe aktarımda adında `: * ? " < > |` vb. bulunan dosya ve klasörler (örn. `[2026-12-11 00:28] E-Posta İçeriği.png`) son `rename` adımında "The filename, directory name, or volume label syntax is incorrect" hatasıyla kopyalanamıyordu. Hedef adlar artık bu karakterler `_` ile değiştirilerek, sondaki nokta/boşluklar kırpılarak ve Windows'a ayrılmış aygıt adları (`CON`, `NUL`, ...) öneklenerek yazılır; çakışma denetimi de temizlenmiş adla yapılır. Linux ve uzak hedeflerde adlar değişmez.
  - Hata içeren aktarımların özet satırı artık "başarıyla tamamlandı" yerine "X hata ile tamamlandı" uyarısı verir.

## [3.6.4] - 2026-11-29

### Fixed
- **Windows Kurulum & Linux `.deb` Yükseltmesinde Çalışan Servis Yönetimi (`build/windows/installer/project.nsi`, `scripts/deb/postinst`):**
  - Windows NSIS kurulum sihirbazı dosya kopyalamaya başlamadan önce (`StopRunningAppsForUpgrade`) Win32 SCM üzerinden çalışan `GDriveToolsShareService` durumunu denetler; çalışıyorsa `$ShareServiceWasRunning = 1` olarak işaretleyip servisi zarifçe durdurur (zaman aşımında kilidi kaldırır) ve açık/tepsideki `GDriveTools.exe` süreçlerini kapatır.
  - Dosyalar güncellendikten sonra yalnızca kurulumdan önce çalışıyor olan (`$ShareServiceWasRunning == 1`) `GDriveToolsShareService` otomatik yeniden başlatılır (`Section "-RestartService"`).
  - Linux `.deb` paket yükseltmesinde (`postinst configure <eski-sürüm>`), sistem genelinde veya oturum açmış kullanıcı altında zaten aktif olan `gdrivetools-share.service` yeni ikiliyle otomatik yeniden başlatılır.

## [3.6.3] - 2026-11-29

### Added
- **7/24 Servis Modu Paylaşım Rozetleri & Sade İkon Görünümü (`models.go`, `ncshare_server.go`, `app.go`, `tabNCommander.js`, `style.css`):**
  - `AnnotateEntriesFromShares()` (Windows'ta büyük/küçük harf duyarsız yol eşleştirmesiyle) eklendi ve `NCListEntries()` üzerinden 7/24 arka plan servisi aktifken de yerel klasör ve dosyaların servisin canlı paylaşım listesiyle işaretlenmesi sağlandı.
  - Magnet ile paylaşılan klasörlerin yanında yazısız sade **`🧲`** rozeti (aktif bağlı misafir varsa yeşil vurgulu, detaylar tooltip'te; tıklayınca Canlı Monitör açılır) eklendi.
  - Web Link (`/d/...`) ile paylaşılan dosya ve klasörlerin yanında yazısız sade **`🔗`** rozeti (tıklayınca Web Link Yöneticisi `Canlı Linkler` açılır) ve Retro/Modern tema stilleri ile 9 dilde (`813` simetrik anahtar) `nc_weblink_badge_hint` çevirisi eklendi.

### Fixed
- **Açılışta & Dil Değişiminde `nc_service_pill_active` Anahtar Sızıntısı (`main.js`, `serviceSettings.js`, `i18n.js`):**
  - Başlangıçta `refreshServiceToolbarBadge()` çağrısı `await loadLanguage(state.currentLang)` sonrasına taşındı ve dil seçici değiştiğinde servis rozeti anında yeniden çevrilecek şekilde güncellendi; `serviceSettings.js` içindeki tüm `t('key') || 'yedek'` ifadeleri iki parametreli `t('key', 'yedek')` biçimine çevrilerek ham anahtar metinlerinin görünmesi önlendi.

## [3.6.2] - 2026-11-28

### Fixed
- **Windows Paylaşım Servisi `0xc0000005` Çökmesi, SCM Başlatma Zaman Aşımı & IPC Güvenilirliği (`pkg/shareservice/os_service_windows.go`, `daemon.go`, `app_shareservice.go`, `cmd/gdrivetools-service/main.go`):**
  - `QueryOSStatus()` içinde stack tamponu (`var cfgBuf [4096]byte`) üzerinden `unsafe.Pointer` ile `windows.QueryServiceConfig()` çağrılmasının servis kurulduktan hemen sonra ve sonraki her uygulama açılışında yol açtığı `ACCESS_VIOLATION (0xc0000005)` çökmesi giderildi; durum/PID sorgusu standart `mgr.Service.Query()` ile, otomatik başlatma (`AutoStartEnabled`) ise `unsafe` ve yönetici yetkisi gerektirmeyen `golang.org/x/sys/windows/registry` (`HKLM\SYSTEM\CurrentControlSet\Services\GDriveToolsShareService\Start`) okumasıyla değiştirildi.
  - `Daemon.Start()` içinde IPC sunucusu, watchdog, zamanlayıcı ve süresi dolmuş link temizleyicisi anında başlatılıp `LoadPersistentShares()` takip edilen arka plan goroutine'ine (`WaitSharesLoaded` + SSE `nc:shares-changed`) taşındı; böylece Windows SCM servisi 30 saniyelik başlatma zaman aşımına (`Error 1053`) takılmadan 1 saniyenin altında `Running` durumuna geçer.
  - Servis modundaki gereksiz `hostMgr.SetUseTLS(true)` zorlaması kaldırılarak masaüstü uygulamasıyla birebir aynı HTTP + harici tünel (Tailscale Funnel / Cloudflare Tunnel) HTTPS sonlandırma davranışı sağlandı.
  - `StartShareService()` içinde servis başlatılmadan önce `.service_ipc_token` dosyasının kullanıcı izinleriyle ön-oluşturulması eklendi; UAC yardımcısı (`ShellExecuteExW("runas")`) artık `--data-dir` parametresini konum bağımsız tüm alt komutlara iletiyor ve hata durumunda `service_logs/helper-last-error.txt` üzerinden gerçek hata metnini arayüze aktarıyor.

## [3.6.1] - 2026-11-28

### Fixed
- **NCShare Kalıcı Paylaşım Yükleme, Tünel Kilidi & Veri Taşıma Dayanıklılığı (`app.go`, `ncshare_server.go`, `ncshare_tailscale.go`, `pkg/datamigrate/`, `project.nsi`, `ncshareDialog.js`):**
  - Açılışta `LoadPersistentShares()` artık Wails UI akışını bloke etmeden çalıştırılıyor (`ctx != nil`), yüklenen/atlanan tüm kayıtlar ve hatalar açıkça loglanıyor ve işlem tamamlandığında ön yüz araç çubuğunu anında güncellemek için `nc:shares-changed` olayı yayınlanıyor.
  - Yapılandırılmış sabit port yeniden başlatma sırasında geçici olarak meşgulse kısa yeniden denemenin ardından otomatik boş porta (`0.0.0.0:0`) yedek geçiş eklendi ve `savePersistentSharesLocked()` yazma hataları loglanır hale getirildi.
  - Çoklu paylaşımlarda `acquireSharedTsnetFunnelCtx` single-flight başlatması ile `tsnetFunnelMu` kilidinin uzun süren `ListenFunnel` çağrıları sırasında diğer paylaşımları veya zaman aşımını kilitlemesi giderildi.
  - Windows `pkg/datamigrate.Items` ve NSIS `GrantLegacyDataItems` / `DeleteLegacyDataItems` listelerine `nc_shares.json`, `nc_weblink_archive.json`, `ncshare_cert.pem`, `ncshare_key.pem` ve `tsnet-state` eklendi.
  - Süreli Magnet klasör paylaşımları (`1 Saat`, `24 Saat`) da artık `persistent: true` olarak kaydediliyor (yalnızca açıkça `Geçici` seçilenler geçici kalır).

## [3.6.0] - 2026-11-28

### Added
- **7/24 Çapraz Platform Arka Plan Paylaşım Servisi (`pkg/shareservice/`, `cmd/gdrivetools-service/`):**
  - Masaüstü uygulaması kapatılsa dahi NCShare Web Link ve Magnet klasör/dosya paylaşımlarının tüm kurallarıyla (süre, indirme limiti, 2 saatlik klasör oturum pasaportu, PIN, `ro`/`drop`/`rw` yetkileri) kesintisiz devam etmesini sağlayan saf Go başsız servis ikilisi (`gdrivetools-service` / `GDriveToolsService.exe`).
  - Linux (`systemd --user` + `loginctl enable-linger` ve `/etc/systemd/system` + `pkexec` yedeği) ve Windows SCM (`GDriveToolsShareService` + `ShellExecuteExW("runas")` UAC yükseltmesi) kurulum, kaldırma, başlatma, durdurma, yeniden başlatma ve açılışta otomatik başlatma desteği; servis kaldırılırken paylaşım yapılandırmaları ve `service_logs/` korunur.
  - Başlatma sırasında masaüstü uygulamasındaki aktif paylaşımları `nc_shares.json` ile devralan seamless handoff, port çakışması önleme (`ResetHostManager`) ve kimlik doğrulamalı yerel IPC + SSE olay akışı (`service.sock` / `127.0.0.1` + `service_ipc.json`, `.service_ipc_token`, `Origin`/`Host` DNS-rebinding koruması).
- **Güvenlik Duvarı & Dayanıklılık (`pkg/ncommander/ncshare_guard.go`, `pkg/shareservice/watchdog.go`):**
  - CIDR IP izin/engel listeleri (`allow_cidrs`/`block_cidrs`), IP başına hız sınırlama (rate limit), brute-force otomatik geçici IP engelleme, yalnızca loopback reverse-proxy başlıklarına güvenen istemci IP çıkarımı (`ExtractTrustedClientIP`), tünel sağlık watchdog'u ve zarif HTTP kapatma (`CloseWithTimeout`).
- **Ayrılmış Servis Günlükleri & SMTP E-posta Raporlama (`pkg/shareservice/logger.go`, `mailer.go`, `reporter.go`):**
  - `<data_dir>/service_logs/` (`0700`/`0600`) altında günlük rotasyonlu `service-YYYY-MM-DD.log` ve `audit-YYYY-MM-DD.jsonl` denetim izleri; token/PIN/parola maskelemesi (`RedactSensitive`) ve saklama temizliği.
  - `.master_key` ile AES-256-GCM şifreli SMTP parolası, zamanlanmış özet raporlar (`off`/`daily`/`weekly`/`interval`), spam önleyici bekleme süreli kritik güvenlik uyarıları ve Test Mail / Şimdi Rapor Gönder işlemleri.
- **3 Sekmeli Servis Ayarları Arayüzü, 9 Dil & Paketleme:**
  - Ayarlar penceresine Servis Kontrolü, Güvenlik/Log Politikası + canlı filtrelenebilir log görüntüleyici ve SMTP E-posta Raporlama sekmeleri ile araç çubuğu `#nc-service-status-pill` eklendi; 9 dil dosyası `812` simetrik anahtar ile güncellendi.
  - `scripts/build_linux.sh`, `scripts/build_windows.sh`, `scripts/package_deb.sh`, `scripts/package_appimage.sh`, `scripts/package_portable_windows.sh` ve `build/windows/installer/project.nsi` servis ikililerini paketleyip kaldırma sırasında SCM kaydını temizleyecek şekilde güncellendi.

## [3.5.0] - 2026-11-24

### Added
- **Configurable Tab Visibility in Settings (`pkg/config/config.go`, `settings.js`, `main.js`, `index.html`):**
  - Added `📑 Görünür Sekmeler (Ana Ekran)` (`#settings-visible-tabs-list`) to the Settings modal allowing users to toggle visibility of **GDrive'dan Lokale** (`show_tab_download`), **Lokalden GDrive'a** (`show_tab_upload`), **🔍 Karşılaştır & Fark Analizi** (`show_tab_compare`), and **📧 Gmail Ek Kaydedici** (`show_tab_gmail`).
  - All 4 optional tabs default to **OFF** (`false`), hiding the top `<nav id="main-tab-nav">` bar completely until at least one optional tab is enabled; **📁 NCommander** is always visible, is positioned first (leftmost) when the tab bar is shown, and serves as the default startup screen (`active_tab: "ncommander"`). When optional tabs are shown, the duplicate NCommander toolbar badge (`#nc-toolbar-app-badge`) automatically hides.
  - Toggling any tab checkbox in Settings or right-clicking any visible optional tab header (`🙈 Sekmeyi Gizle` / `#tab-header-context-menu`) applies immediately, syncs the Settings checkboxes, and persists via `SaveConfig`; disabling the currently open tab smoothly returns focus to NCommander while background tasks keep running, and Drive tree loading for `GDrive'dan Lokale` defers lazily until the tab is enabled and opened.
  - Added symmetric 9-language i18n keys (`settings_visible_tabs_title`, `settings_visible_tabs_desc`, `tab_ctx_hide`, 730 keys per language).

## [3.4.3] - 2026-11-23

### Added
- **NCommander / NCShare (Folder Web Link 2-Hour Session Pass):**
  - Shared folders now issue a 2-hour browser session pass (`DefaultWebLinkSessionPassTTL = 2 * time.Hour`, `ncw_sid_<shareID>` HttpOnly cookie) on the visitor's first file or ZIP download: subsequent individual files or ZIP downloads in the same session do not consume extra download credits (`same_session: true` in `NCWebLinkDownloadEvent`), while single-file Web Links continue to count each new download individually.
  - When a folder link reaches `MaxDownloads`, new visitors without a pass are blocked immediately (`410 Gone`), while active pass holders can continue downloading until their 2-hour window ends, after which `SweepExpiredWebLinks` archives the link (`limit_reached`); active `SessionPasses` persist across restarts in `nc_shares.json`.
  - Updated the Web Link Manager UI with `+1 Hak` / `Oturum` tags per download history row, an `⏳ Aktif oturum ({time})` card badge (`ActivePassUntil`), and symmetric 9-language i18n translations (727 keys per language).

### Fixed
- **NCShare Web Link (Chunked `Range` Credit Counting & Reverse-Proxy Real Client IP):**
  - Updated `isCreditableDownloadRequest` so multi-chunk/parallel downloads starting at `Range: bytes=0-N` are properly credited once (while tiny prefix probes `endVal <= 1024 && endVal < fileSize-1`, `HEAD` requests, and continuation chunks `start > 0` consume 0 extra credits).
  - Added `extractWebClientIP` to extract the real client IP from `CF-Connecting-IP`, `X-Forwarded-For`, or `X-Real-IP` when requests arrive via loopback reverse proxies (Tailscale Funnel / Cloudflare Tunnel) while ignoring spoofed headers from direct peers, and forwarded `X-Forwarded-Proto: https` + `X-Real-IP` in `sharedTsnetFunnel`.

## [3.4.2] - 2026-11-22

### Added
- **NCommander / NCShare (Web Link Live Tracker & Archive Manager):**
  - Added a dedicated toolbar pill (`#nc-weblink-global-pill`: `🔗 X Canlı Link` when live links exist, muted `🔗 Link Arşivi (Y)` when only archive entries exist) separate from the Magnet share pill (`#nc-share-global-pill`).
  - Added `#nc-weblink-manager-modal` with two tabs: **Canlı Linkler** (live count/remaining time, copy URL, extend time `+1h/+6h/+24h/+7d/Unlimited`, increase download limit `+1/+4/+10/Unlimited`, stop link, and per-download history table with IP, timestamp, item, size, and browser/OS summary) and **Arşiv** (auto-archived expired, exhausted, and manually stopped links capped at 200 entries in `nc_weblink_archive.json`, one-click `🔄 Yeniden Canlıya Al` preserving original ShareID/Token with fresh 24h & 4-download limits, delete entry, and clear archive).
  - Added persistent download event history (`NCWebLinkDownloadEvent` in `nc_shares.json` & `nc_weblink_archive.json`), automatic archive-on-completion/expiry (`finishWebLinkDownload`, `SweepExpiredWebLinks`), and Wails IPC methods (`NCGetWebLinkDashboard`, `NCExtendWebLink`, `NCReactivateWebLink`, `NCDeleteWebLinkArchiveEntry`, `NCClearWebLinkArchive`) with 9-language symmetric i18n (724 keys).

## [3.4.1] - 2026-11-22

### Fixed
- **NCShare / Tailscale Funnel & Web Link Public URL Resolution:**
  - Replaced per-share `:443` `tsnet.ListenFunnel` binding with a shared reference-counted `:443` reverse proxy (`sharedTsnetFunnel` in `pkg/ncommander/ncshare_tailscale.go`), preventing second and subsequent concurrent shares from colliding on `:443` and falling back to private `100.x.x.x` Tailnet IPs.
  - Added `WithRequirePublic(true)` for Web Link shares (`setupShareNetworkingEx` / `buildWebShareURL` in `pkg/ncommander/ncshare_server.go`) so that if Tailscale Funnel is unavailable or disabled, Web Links fall back to Cloudflare / SSH public HTTPS tunnels instead of emitting an unreachable `100.x.x.x` Tailnet IP.
  - Updated LAN-only Web Link mode (`EnableTunnel: false`) to skip external WAN IP discovery, UPnP mapping, and Tailscale CGNAT (`100.64.0.0/10`) injection, strictly selecting the host's private RFC1918 LAN IP (with `127.0.0.1` fallback if offline).

## [3.4.0] - 2026-11-22

### Added
- **NCommander / NCShare (Browser Download Links / Web Link `/d/<shareID>`):**
  - Added browser-accessible sharing (`ShareKind: "weblink"`) for single local files and folders over the existing `NCShareHostManager` HTTP/TLS & Cloud Tunnel (`Cloudflare` / `Tailscale` / `UPnP` / `LAN`) infrastructure (`pkg/ncommander/ncshare_weblink.go`).
  - Defaults to **24 hours** validity (`DefaultWebLinkExpiresMin = 1440`) and **4 downloads** limit (`DefaultWebLinkMaxDownloads = 4`), customizable in the creation modal (`1h / 6h / 24h / 7d / Unlimited`, `1 / 4 / 10 / Unlimited`) with optional PIN protection (`HttpOnly` HMAC cookie session + rate limiting).
  - Self-contained responsive HTML5 download page (`GET /d/<shareID>`): displays file/folder metadata, remaining time, remaining download count, direct download for single files (`/raw`), and on-the-fly streaming `archive/zip` download (`/zip`) plus subfolder browsing & single-file downloads for folders.
  - Exempts `HEAD` and `Range` resume/probe requests from double-charging download credits (`isCreditableDownloadRequest`), persists download counts and expiration across restarts in `nc_shares.json`, and coexists with `magnet` shares on the same folder without `sharesByPath` collisions.
  - Added `#nc-ctx-weblink-create` to the NCommander local context menu, `#nc-weblink-create-modal`, Live Monitor integration (`🔗 Web Link` badge, `count/max` status, copy browser link), and 9-language symmetric i18n keys (687 total keys per language).

## [3.3.0] - 2026-11-20

### Added
- **NCommander (Local Recycle Bin / Trash by Default & Permanent Delete `Shift+Del`):**
  - Default deletion (`Del` / `F8` / context menu `🗑️ Sil`) on local panels now moves files and folders into the OS Trash / Recycle Bin (`SHFileOperationW` via `shell32.dll` on Windows; `gio trash` + Freedesktop `.trashinfo` fallback on Linux; `~/.Trash` on macOS) instead of bypassing Trash, while never silently falling back to permanent deletion if Trash fails.
  - Added `🔥 Kalıcı Olarak Sil` (`Shift+Del` / `Shift+F8` / context menu `#nc-ctx-delete-permanent`, calling `NCDeletePermanent`) strictly scoped to `local` panels; hidden and blocked on both frontend and backend for Google Drive and shared Drive links (`gdrive`, `gdrive:*`, `gdrive_link`).
- **NCommander (Parallel Local Delete & Progressive Status Pill UX):**
  - Accelerated `LocalFileSource.DeleteWithProgress` leaf-file removal using a 6-worker concurrent pool with context cancellation (`NCCancelDelete`) and throttled `nc:delete-progress` updates.
  - Added a 700ms delayed toolbar status pill (`#nc-delete-status-pill`) with live item count and an isolated `[✕]` stop button (so fast deletes show zero flicker), an Option B busy-warning toast if another delete is triggered mid-operation, and 9-language translations across 661 symmetric keys.

## [3.2.1] - 2026-11-20

### Fixed
- **NCommander / NCShare (Immediate Delete & Stop Refresh):**
  - Eliminated stale remote profile aliases (`ncshare`, `ncshare:<shareID>`, etc.) inside `Manager.RemoveRemoteProfile`, refreshed remote profile lists synchronously & asynchronously on modal open/delete, immediately transitioned panels pointing to a deleted Magnet profile back to `local`, and fixed favorite item deletion (`showAppConfirm` + missing `fav` reference).
  - Updated `NCShareHostManager.StopShare` to match both share IDs and canonicalized local folder paths, paused background monitor polling and disabled stop buttons cleanly during `stopNCShare` / `stopAllNCShares`, and auto-switched/closed stale monitor modals.
- **NCommander (Panel Row Selection Clearing):**
  - Cleared panel row cursor & selection state cleanly (`selectedIndex = -1`) on folder entry (`loadPanel`), on `clearSelection`, when clicking empty space inside `.nc-table-container`, when clicking `..`, and when single-clicking an already solely-selected row (preserving double-click navigation via non-destructive `syncRowSelectionUI`).

## [3.2.0] - 2026-11-20

### Added
- NCShare (Host & Client): Added an editable "Paylaşım Domain İsmi" (`nc-ncshare-create-domain`) input above the folder path in the Magnet share modal, defaulted to `os.Hostname()` on first use (`NCGetDefaultShareDomain`) and remembering the user's last custom domain (`AppConfig.NCShareDomainName`), embedded into the magnet payload (`HostName`) and displayed consistently across breadcrumbs (`🧲 [NCSHARE] Domain\ShareName`), dropdowns, saved profiles, and labels.
- NCommander (`gdrive_link` Display): Added persistent `drive_owner_email` metadata (with connected account email fallback) and formatted Google Drive share links consistently as `[DRIVE-LINK] owner@domain.com\ShareName` across breadcrumbs, dropdowns, saved profiles, and labels, along with 9-language i18n translations (652 keys).

## [3.1.4] - 2026-11-19

### Fixed
- NCShare (Client `*.ts.net` Public DNS Fallback): When system DNS returns `no such host` / `net.DNSError` for a `*.ts.net` Funnel endpoint (e.g. stale Linux `systemd-resolved` Split-DNS search rules), automatically fall back in-process via Go `net.Resolver` to `1.1.1.1:53` / `8.8.8.8:53` without touching OS DNS configuration (`dialOSOrPublicDNSForTsNet` / `lookupPublicDNSForHost`), while leaving TLS SNI intact.

## [3.1.3] - 2026-11-19

### Fixed
- NCShare (Host Funnel & TLS Pre-warming): Raised `TailscaleFunnelProvider` reverse-proxy `ReadHeaderTimeout` from 10s to 60s so first-time Let's Encrypt ACME DNS-01 certificate provisioning via `GetCertificate` is never interrupted mid-handshake, and added background `lc.CertPair` pre-warming + UI log integration (`SetTailscaleLogFunc`) when logged into embedded Tailscale.
- NCShare (Client TLS & Diagnostics): Verified intermediate CA certificate chains (`rawCerts[1:]` in `x509.VerifyOptions.Intermediates`) inside `verifyNCSharePeerCertificates`, extended `TLSHandshakeTimeout` to 30s and `ncshareEndpointProbeTimeout` to 35s, validated peer visibility in `dialEmbeddedTailscaleReal`, and preserved transparent `tsnet` + OS dial errors in `dialNCShareEndpoint`.
- NCShare (Funnel Readiness & Settings UI): Evaluated real `ipn.CheckFunnelAccess(443, st.Self)` and `st.CertDomains` in `extractTailscaleStatusFromIPN`, eliminated duplicate `StartLoginInteractive` calls in `LoginTailscale`, added a one-click `NCEnableTailscaleFunnel` button (`lc.QueryFeature("funnel")`) in Settings with 9-language i18n translations (651 keys), and extended browser approval polling.

## [3.1.2] - 2026-11-19

### Fixed
- NCShare (Host): Always start embedded Tailnet TCP port forwarding (`EnsureEmbeddedTailnetForwarder` on `srv.Listen(":<port>")`) when logged into embedded `tsnet`, and allow `TailscaleFunnelProvider.Start` to fall back gracefully from `ListenFunnel(":443")` to `ListenTLS(":443")` or Tailnet P2P (`http(s)://<100.x.x.x>:<port>`) when Funnel ACL/HTTPS certs are not enabled in the Tailscale admin panel.
- NCShare (Client): Route outbound HTTP dials for Tailscale CGNAT IPs (`100.64.0.0/10`) and `*.ts.net` domains through embedded `tsnet.Server.Dial` (`dialNCShareEndpoint` / `DialEmbeddedTailscale`) when an embedded Tailscale session is active (falling back to OS dialer if unavailable), enabling P2P connections between machines without system-wide Tailscale installed.
- NCShare (Status & Settings UI): Validate real session state keys (`_current-profile` / `_machinekey`) in `hasSavedTsnetState()`, wait briefly for `"Starting"` -> `"Running"` transition in `GetTailscaleStatus()`, and automatically poll Tailscale login completion every 2 seconds after browser sign-in in Settings.

## [3.1.1] - 2026-11-19

### Changed
- NCShare: Switched Tailscale & Funnel integration to pure in-process embedded `tailscale.com/tsnet` (`tsnet.Server` + `ListenFunnel`), eliminating external Tailscale CLI installation/download steps and replacing the Settings controls with direct Sign In / Disconnect & Disable actions across all 9 languages.

## [3.1.0] - 2026-11-19

### Added
- NCShare: Hybrid Tailscale & Tailscale Funnel (`https://*.ts.net`) integration with configurable tunnel provider selection (`auto`, `tailscale`, `cloudflare`, `both`), optional Tailscale Auth Key (`tskey-auth-...`), browser login button, and one-click managed userspace installation/removal in Settings across all 9 languages.
- NCShare: Automatic fixed port guarantee (`49821`) and saved port restoration for persistent shares, preserving Tailscale Funnel forwarding across app restarts while tearing down on explicit stop.

## [3.0.3] - 2026-11-19

### Fixed
- NCShare: reject invalid/unauthorized ShareID responses during concurrent endpoint probing (`probeEndpoint`) and deprioritize loopback endpoints behind LAN/Tailscale CGNAT (`100.64.0.0/10`) and WAN/tunnel addresses, fixing `unauthorized: invalid or missing share identifier` when both peers run NCShare on the same fixed port.

n## [3.0.2] - 2026-11-19

### Changed
- Release v3.0.2.

n## [3.0.1] - 2026-11-19

### Changed
- Release v3.0.1.

n## [3.0.0] - 2026-11-19

### Changed
- Release v3.0.0.

n## [2.12.02] - 2026-11-19

### Changed
- Release v2.12.02.

n## [2.12.01] - 2026-11-19

### Changed
- Release v2.12.01.

n## [2.12.0] - 2026-11-18

### Changed
- Release v2.12.0.


## [2.11.03] - 2026-11-17

### Added
- **NCShare Ağ, Dinamik DNS (DDNS), UPnP & Bulut Tüneli Güçlendirmesi**:
  - **Ayarlar Ekranı & 9 Dilli i18n**: Dinamik DNS / Genel Adres (`ncshare_public_host`), Sabit Dinleme Portu (`ncshare_fixed_port`), Harici WAN IP Algılama (`ncshare_include_public_ip`), Modemde Otomatik Port Açma (`ncshare_enable_upnp` - saf Go SSDP/SOAP UPnP IGD), opsiyonel Cloudflare Tunnel Token (`ncshare_cloudflare_token`) ve tek tıkla `cloudflared` kurulum butonu eklendi.
  - **Bulut Tüneli & Güvenlik**: Kalıcı TLS sertifikası (`ncshare_cert.pem`/`ncshare_key.pem`), bellek içi geçici Ed25519 SSH anahtarlı ters tünel (`localhost.run`/`lhr.life`), `cloudflared` Named & Quick Tunnel sağlayıcıları, akıllı `Endpoints` sıralaması ve kilitsiz ağ işlemleri eklendi.

## [2.10.0] - 2026-11-17

### Added
- **NCommander NCShare (Magnet Kısayol ile Doğrudan & Bulut Tüneli Klasör Paylaşımı)**: Yerel klasörler `ncshare://v1/...` magnet bağlantısı ile paylaşılabilir. Gömülü TLS HTTP REST + ikili stream sunucusu (`pkg/ncommander/ncshare_server.go`), chroot dizin hapsi ve `ro`/`drop`/`rw` izin matrisi (`pkg/ncommander/ncshare_security.go`), sıfır ayarlı bulut ters tüneli (`localhost.run`/`lhr.life` SSH reverse tunnel & `cloudflared` Quick Tunnel - `pkg/ncommander/ncshare_tunnel.go`), `FileSource` arayüzünün 13 metodunu uygulayan istemci (`pkg/ncommander/ncshare_source.go`), canlı misafir oturumu/aktivite izleme ve anlık oturum sonlandırma (Kick), yerel klasör rozetleri (`🧲`/`🟢 N`), Uzak Sunucu Bağlantısı magnet otomatik algılama ve 9 dilde tam i18n desteği eklendi.

## [2.9.1] - 2026-11-16

### Added
- **NCommander Dolu Klasör Silme Uyarısı ve İçerik Özeti**: Yerel panel, Google Drive, SFTP ve FTP kaynaklarında silme işleminden önce `NCDeleteSummary` ile klasör içeriği denetlenir (`totalFiles`, `totalDirs`, `totalBytes`, `truncated`). Dolu klasörler tespit edildiğinde silme onay iletişim kutusu tehlike stilinde (`dangerous: true`) ve ayrıntılı içerik özetiyle (dosya sayısı, alt klasör sayısı, biçimlendirilmiş boyut) gösterilir. 10.000 limit aşıldığında sayılarda `+` işareti yer alır. Tarama başarısız olursa güvenli varsayımla silinecek klasörler dolu kabul edilir.
- **Wails JS/TS Bağlamaları**: `App.js` ve `App.d.ts` içine `NCDeleteSummary`, `models.ts` içine `DeleteSummary` ve `DeleteItemSummary` sınıfları eklendi.
- **Frontend Test Paketi**: `frontend/test_delete_nonempty.mjs` ile 4 silme senaryosu (boş klasör/dosya, tek dolu klasör, çoklu seçim + truncated, özet hatası), eşzamanlılık kilidi (`isDeleting`), Wails bağlamaları ve korunan sistem klasörü akışları doğrulandı.

### Changed
- **NCommander Silme Akışı (`performDelete`)**: Çift tıklama ve eşzamanlı silme tetiklemelerini önlemek için `ncState.isDeleting` eşzamanlılık kilidi eklendi. Google Drive paneli için çöp kutusu metinleri (`nc_confirm_delete_trash`, `nc_confirm_delete_nonempty_*_trash`), yerel/uzak paneller için kalıcı silme uyarıları kullanıldı.

### Fixed
- **Yerel Panelde Dolu Klasör Silme**: Yerel dosya kaynağında dolu klasörlerin silinebilmesi sağlandı; korunan sistem klasörleri (Windows sistem dizinleri, Linux kök/sistem yolları) için silme engeli ve arayüzde bilgilendirici hata mesajı (`nc_delete_protected_path`) eklendi.

## [2.9.0] - 2026-11-16

### Added
- **Google Drive "Paylaş" menüsü (NCommander ve Drive ağacı)**: Drive öğelerine sağ tıklayınca "🔗 Paylaş ▶" alt menüsü çıkar: **Paylaş…** (uygulama içi paylaşım penceresi) ve **Bağlantıyı kopyala** (tek veya çoklu seçimde bağlantıları panoya yazar; bağlantı Drive'ın verdiği `webViewLink` alanından alınır). Yerel/FTP/SFTP panellerinde, arşiv içinde, `..` satırında ve Drive kök klasöründe görünmez. Drive ağacı menüsünde klasörler için aynı iki öğe vardır.
- **Paylaşım penceresi**: kişi ekleme (birden çok e-posta, Görüntüleyen/Yorumcu/Düzenleyen rolü, bildirim ve isteğe bağlı mesaj), erişimi olanlar listesi (rol değiştirme, kaldırma), genel erişim (Kısıtlanmış / Bağlantıya sahip herkes / Workspace alan adı), klasörlerde "içindeki her şey de paylaşılır" uyarısı, paylaşma yetkisi yoksa salt okunur görünüm. Çoklu seçimde sadeleştirilmiş kip (kişi ekleme ve genel erişim tüm öğelere uygulanır, öğe bazlı sonuç özeti).
- **Güvenlik önlemleri**: "Bağlantıya sahip herkes" ve herkese açık bağlantının rolünü yükseltme onay ister; erişim daraltılırken önce geniş izin silinir (hata durumunda öğenin hâlâ paylaşıldığı söylenir); aranabilir (discoverable) izin yeniden oluşturularak yalnızca bağlantıyla erişilebilir yapılır; devralınan (üst klasör/ortak drive) izinlere dokunulmaz; sahiplik/yönetici rolü verilemez; kendi ve sahip izni değiştirilemez; e-posta adresleri günlüğe maskelenerek yazılır, mesaj metni yazılmaz.
- **Go bağlamaları**: `NCGetShareLinks`, `NCGetShareInfo`, `NCShareAddPeople`, `NCShareUpdateRole`, `NCShareRemove`, `NCShareSetGeneralAccess`, `NCCopyToClipboard`. Yeni Drive izni gerektirmez (mevcut `drive` kapsamı yeterlidir).
- 9 dilde 69 yeni arayüz metni (`nc_share_*`, `nc_ctx_share*`, `nc_ctx_copy_link`, `ctx_drive_share`, `ctx_drive_copy_link`).

### Changed
- **Bağlantı katmanı**: `permissions` POST isteği yalnızca `sendNotificationEmail=false` iken "yinelenebilir" sayılır; bildirimli paylaşım belirsiz bir ağ/5xx hatasında otomatik yeniden denenmez (davet e-postasının birden çok gitmesini önler). Hız sınırı yeniden denemeleri aynı kaldı.
- NCommander sağ tık Favoriler alt menüsünün konumlandırma kodu, yeni Paylaş alt menüsüyle ortak bir işleve taşındı (davranış aynı).

### Notes
- **Doğrulama Notu**: Tüm Go testleri, `go vet` ve ön yüz regresyon testleri (21/21) geçti; Drive davranışı sahte (httptest) sunucuyla doğrulandı. Gerçek Drive hesabıyla ve arayüzde (alt menü konumu, pano, temalar, Esc/klavye) elle denenmedi.

## [2.8.0] - 2026-11-16

### Added
- **API Yeniden Deneme Ayarları**: `api_max_retries` (varsayılan 5, 0–10) ve `api_max_backoff_seconds` (varsayılan 32, 1–300) yalnızca `config.json`'dan ayarlanır (arayüzsüz). Drive ve Gmail istemcilerinin ortak bağlantı katmanına uygulanır; varsayılanlarda davranış değişmez. Paylaşılan `Retry-After` üst sınırı (5 dk) ve hız sınırı bekleme bütçesi (60 sn) bu ayarlardan etkilenmez.
- **Belge Başvuru Denetimi**: `scripts/check_doc_refs.sh` plan ve özet belgelerinde adı geçen dosya, kod simgesi, test ve commit başvurularının var olduğunu denetler.
- **Devir Teslim Raporu**: `docs/HANDOVER_2026-11.md`.
- **Content-Security-Policy**: Arayüz artık bir CSP `<meta>` etiketiyle çalışır: betikler yalnızca uygulama paketinden yüklenir; satır içi betik, `eval` ve uzak kaynaklar engellenir (stil öznitelikleri ve önizleme görselleri için `data:` izinli). Arayüze bir şekilde HTML enjekte edilse bile kod çalıştıramaz. Ayrıntı: `docs/HANDOVER_2026-11.md` §4.1.

### Changed
- **Windows kurulu sürümde veri klasörü**: `C:\Program Files` altına kurulan uygulama ayarlarını, hesaplarını, token'larını, şifreleme anahtarını ve kuyruğunu artık kullanıcıya özel `%LOCALAPPDATA%\GDriveTools` klasöründe tutar. Bu klasör kullanılamazsa `%APPDATA%\GDriveTools` kullanılır ve uygulama bunu bir uyarıyla bildirir; veriler bir kez bir klasöre yerleştikten sonra hep orada kalır (geçici bir sorun verileri iki klasöre bölmez). Hiçbir kullanıcı klasörü kullanılamazsa uygulama açık bir hata gösterir.
- **Eski verilerin otomatik taşınması**: Eski sürümün program klasöründeki veriler ilk açılışta taşınır: kopyalanır, boyut ve SHA-256 ile doğrulanır, bir taşıma günlüğüyle yerine alınır, yeniden doğrulanır ve ancak ondan sonra eski kopyalar silinir. Bir eski kopya yalnızca yeni klasördeki karşılığı taşınan içerikle birebir aynıysa (SHA-256) silinir; yeni klasörde eksik, bozuk ya da sonradan değişmiş bir dosyanın eski kopyası hiçbir zaman silinmez ve kullanıcı bir kez bilgilendirilir (uygulamanın sonradan değiştirdiği ya da sildiği dosyaların, ör. geçersizleşmiş bir token'ın, eski kopyaları bu yüzden kalabilir; yeni konum çalıştıktan sonra elle silinebilir). Taşıma yarıda kesilirse (elektrik kesintisi, çökme) bir sonraki açılış günlüğe bakarak taşımayı tamamlar ya da geri alıp baştan yapar; geri alınan dosyalar silinmez, saklanır. Taşıma başarısız olursa eski veriler silinmez, uygulama uyarı gösterir ve yeniden dener.
- **Birden fazla pencere**: Taşıma gerekiyorken başka bir GDrive Araçları penceresi açıksa yeni pencere hiçbir şey yapmadan bir uyarı gösterip kapanır (açık pencere eski verileri bellekte tutuyor olabilir ve taşınanların üzerine yazabilirdi). Uygulama sistem tepsisine küçültülmüş olabilir: saatin yanındaki simgeye sağ tıklayıp Çık'ı seçin, gerekirse Görev Yöneticisi'nden kapatın, sonra yeniden açın. Taşıma gerekmiyorsa birden fazla pencere eskisi gibi açılabilir.
- **Paylaşılan bilgisayarlar**: Veriyi uygulamayı güncellemeden sonra ilk açan Windows kullanıcısı alır ve veri yalnızca onun profilinde durur. Aynı bilgisayardaki diğer Windows kullanıcıları boş başlar; hesaplar ve token'lar artık kullanıcılar arasında paylaşılmaz.
- **Yönetici olarak çalıştırma**: Uygulama "Yönetici olarak çalıştır" ile açılırsa veri taşımaz ve hiçbir şey silmez; taşınacak veri varsa nedenini gösterir. Taşıma uygulama normal açıldığında yapılır. UAC'si kapalı ya da yerleşik Administrator hesabında taşıma normal yapılır. Kurulum sonundaki "Çalıştır" seçeneği uygulamayı yönetici olmadan başlatır.
- **Taşınabilir (portable) Windows sürümü değişmedi**: ZIP'ten veya Program Files dışındaki herhangi bir klasörden çalışan uygulama verisini eskisi gibi kendi klasörüne yazar. Program Files altındaki bir kopyanın da kendi klasörünü kullanması isteniyorsa exe'nin yanına `portable.flag` adlı boş bir dosya konabilir (o klasöre yazma izni gerekir). Linux ve macOS davranışı değişmedi.

### Security
- **Kurulum programı Program Files kurulumlarında artık tüm kullanıcılara yazma izni vermiyor**: Önceki sürümler `C:\Program Files\GDriveTools` klasörüne "Users" grubu için özyinelemeli değiştirme izni veriyordu; bu, program dosyalarının yönetici olmayan kullanıcılarca değiştirilebilmesine ve her kullanıcının token'larının makinedeki herkese açık olmasına yol açıyordu. Program Files'ın bir alt klasörüne kurulumda bu izin verilmez; eski bir kurulumun üzerine güncellemede kaldırılır ve yalnızca taşınacak eski veri dosyalarına, uygulamanın onları taşıyıp silebilmesi için değiştirme izni bırakılır. Kurulum artık sürücü köküne, Program Files klasörünün kendisine, Windows/sistem klasörlerine ve kullanıcı klasörlerine (Belgeler, Masaüstü, Kullanıcılar, ProgramData, Temp vb.) yapılamaz. **Kalan risk:** Program Files dışındaki özel bir klasöre kurulumda uygulama verisini program klasöründe tuttuğu için eski geniş izin bilerek korunur; Kurulum, klasör izinlerine yalnızca klasör bu uygulamaya aitse (yeni oluşturulduysa, GDriveTools.exe içeriyorsa ya da önceki kurulumun kayıtlı klasörüyse) dokunur; Program Files altında da olsa başka bir uygulamanın mevcut klasörüne izin işlemi yapılmaz, uyarı gösterilir. Kısa ad (~), eğik çizgi (/) ya da \\?\ öneki içeren kurulum yolları reddedilir.
- **Kaldırma**: "Ayarları koru" seçeneği hiçbir veriyi silmez (yeni veri klasörü de, program klasöründe kalmış eski kopyalar da korunur); sessiz kaldırma (`/S`) her zaman bu seçeneği kullanır. "Tam kazıma" kaldırmayı yapan kullanıcının `%LOCALAPPDATA%\GDriveTools` klasörünü ve program klasöründeki eski verileri siler (`logs`, `lang`, `tokens` gibi genel adlı öğeler yalnızca klasörde GDriveTools.exe varsa silinir) (önceki kaldırıcı, tüm kullanıcılar bağlamında çalıştığı için bu klasör yerine `C:\ProgramData` altını hedefliyordu); diğer Windows kullanıcılarının klasörlerine dokunmaz.
- **Arşiv önizleme ve inceleme sınırları (NCommander)**: Çok büyük ya da bozuk arşivler artık belleği ve süreyi tüketemez. Arşiv içinden önizlenen tek bir öğe en fazla 25 MB (görsel), 15 MB (metin) ve 10 MB (düzenleme önizlemesi) olabilir; aşılırsa "Arşivi açarak görüntüleyin" uyarısı gösterilir. Bir arşivde en çok 100.000 girdi/klasör gezilir, arayüze en çok 2.000 örnek dosya gönderilir, harici araçların (7z/unrar) çıktısı 32 MB ile sınırlanır, tar/tar.gz/tar.bz2 taraması 2 GB veya 30 saniyede durur. Sınır aşıldığında toplamlar alt sınırdır ve arayüz "… ve N dosya daha" ya da "en az N" biçiminde gösterir. Arşiv dosyasının kendi boyutu sınırlanmaz.
- **`credentials.json` atomik içe aktarma**: İçe aktarma geçici dosya + yeniden adlandırma ile yapılır; yarıda kesilen içe aktarma artık yarım bir `credentials.json` bırakmaz. (Klasörün yazılabilir olması gerekir; Windows'ta virüs yazılımı dosyayı tutuyorsa içe aktarma hata verebilir; sembolik bağ olan dosya normal dosyayla değiştirilir.)
- **Göreli token yolunda veri klasörü önceliği**: Kayıtlı `tokens/<ad>` ya da `<ad>` biçimindeki göreli token yolları önce uygulama veri klasöründe aranır; çalışma klasöründeki başıboş bir `tokens/` klasörü gerçek token'ın yerine geçemez. Başka biçimdeki göreli yollar ve mutlak yollar eskisi gibi çalışır.
- **Bağımlılık güvenliği**: Derleme Go sürümü 1.26.11'e yükseltildi (`go.mod`'da `toolchain go1.26.11` satırı; yeni Go sürümü ilk derlemede otomatik indirilir). `golang.org/x/net` v0.60.0, `golang.org/x/crypto` v0.57.0 ve `google.golang.org/grpc` v1.83.1 sürümlerine yükseltildi. `govulncheck` sonucunda ulaşılabilir zafiyet sayısı 43'ten 0'a indi (Linux ve Windows). Kalan 9 bulgu çağrılmıyor/ulaşılamıyor (x/image, x/net, grpc, x/crypto için daha yeni düzeltmeler bekliyor); `npm audit` bulguları yalnızca derleme/geliştirme araçlarında (Vite, `@capacitor/cli`/tar) ve çalışan uygulamaya girmez. Ayrıntı: `docs/SECURITY_SCAN_2026-11.md`.

### Notes
- **Doğrulama Notu**: Klasör seçimi, taşıma, kesinti/çökme kurtarma, eşzamanlı açılış, yönetici türleri ve hata durumları Linux'ta otomatik testlerle doğrulandı; kurulum betiğinin derlendiği `makensis` ile denendi. Kurulum programının gerçek Windows'taki izin değişiklikleri, oturum kilidi (mutex), yönetici tespiti, güncelleme ve kaldırma akışları henüz gerçek bir Windows makinesinde denenmedi.
- **Güncelleme Notları**: (1) Windows veri klasörü değişikliği YALNIZCA `Program Files` altına kurulu kopyaları etkiler; taşınabilir ZIP ve diğer klasörlerdeki kopyalar aynen çalışır. (2) Güncellemeden sonraki ilk açılışta veri taşıma yapılır; tamamlanana kadar uygulamayı kapatmayın. (3) Güncellemeden önce `C:\Program Files\GDriveTools` klasörünün yedeğini almanız önerilir. (4) UAC kapalı ya da uygulamayı hep yönetici olarak çalıştıranlar için bkz. `docs/HANDOVER_2026-11.md` §7.5. (5) İlk derlemede Go 1.26.11 araç zinciri internetten indirilir.
- **Doğrulama sınırı**: Kurulum programı, izin (ACL) ve WebView2 ile ilgili her şey yalnızca Linux'ta testler ve incelemelerle doğrulandı; henüz gerçek bir Windows makinesinde denenmedi.

## [2.7.0] - 2026-11-11

### Added
- **Çift dosya/klasör önleme**: Google Drive'daki her klasör oluşturma, dosya yükleme ve sunucu tarafı kopyalama artık önceden üretilmiş bir Drive kimliğiyle yapılır ve bu kimlik yeniden denemelerde aynen kullanılır. Sunucu öğeyi oluşturduktan sonra yanıt kaybolsa bile çift dosya ya da klasör oluşmaz. Kimlik zaten kullanılıyorsa (409) mevcut öğe yalnızca ad, üst klasör, tür ve boyut/MD5 eşleşirse benimsenir. NCommander, "Lokalden GDrive'a" sekmesi ve Gmail ek kaydedici bu korumadan yararlanır.
- **Ayar `strict_idempotent_create`** (`config.json`, arayüzde yok): varsayılan açık; `false` yapılırsa önceki davranış aynen geri gelir.

### Changed
- **Kimliksiz POST artık körlemesine yeniden denenmez**: 5xx veya sonucu belirsiz ağ hatasından sonra uygulama önce ad/üst klasör (dosyada ayrıca MD5) ile öğenin oluşup oluşmadığını doğrular. Aynı adlı birden fazla öğe varsa sessizce birini seçmek yerine log'a "Mükerrer klasörleri birleştir" aracını öneren bir mesaj yazar.
- **Ortak klasör çözümleyici**: "Lokalden GDrive'a" sekmesi ve NCommander hesap başına tek bir klasör çözümleyici kullanır; iki motor aynı hedef yolu oluşturduğunda tek klasör oluşur.

### Fixed
- **Günlük yükleme yumuşak limiti**: Aynı anda başlayan birkaç dosya limiti birlikte aşabiliyordu; kontrol ve rezervasyon artık tek adımda (atomik) yapılır.

### Notes
- **Doğrulama Notu**: Koruma, gerçek bir Google Drive test hesabında uygulamanın kendi kod yollarıyla doğrulandı: normal akış, klasör/yükleme/kopyada kayıp yanıt, iki motorun aynı klasörü eşzamanlı oluşturması ve ayar kapalıyken eski çift klasör davranışının yeniden üretilmesi (kontrol). Henüz doğrulanmadı: paylaşılan sürücüler, parça ortasında kesilen çok büyük (resumable) yüklemeler, saatler sonra kullanılan kimlikler ve aynı klasörü aynı anda oluşturan iki ayrı uygulama süreci. Koruma süreç başınadır (süreçler arası ortak önbellek yok).
- **Bilinen sınır**: Günlük limit için uçuştaki baytlar iş başına tutulur; aynı hesaba aynı anda yazan iki ayrı iş limiti, eşzamanlı dosya sayısı kadar aşabilir.

## [2.6.2] - 2026-11-11

### Fixed
- **Kuyruk çekmecesinde "🔍 Göz At" düğmesi**: Bekleyen iş kartlarındaki düğme tüm kart genişliğine yayılıyordu; artık yalnızca içeriği kadar yer kaplar.
- **Aktarım durum çubuğunda uzun duraklatma/durdurma mesajı**: Uzun mesaj tek satırda sözcüğün ortasında kesiliyordu; artık en fazla iki satıra sarılır, sığmayan kısım üç nokta ile gösterilir ve metnin tamamı fare ipucunda (tooltip) okunur.

### Notes
- **Doğrulama Notu**: Düzeltmeler başsız (headless) Chrome ve otomatik testlerle doğrulandı; gerçek Windows penceresinde henüz denenmedi.

## [2.6.1] - 2026-11-11

### Fixed
- **Linux .deb ve AppImage'de ayarlar kaydedilemiyordu**: Program klasörü salt okunur olduğundan (`/usr/bin`, AppImage bağlama noktası) ayarlar, hesaplar, jetonlar ve kuyruk (`queue.db`) saklanamıyordu. Program klasörü yazılabilir değilse veri artık `~/.config/GDriveTools/` altına yazılır (`XDG_CONFIG_HOME` dikkate alınır, izin 0700); AppImage içinde her zaman bu klasör kullanılır. Windows, taşınabilir zip ve yazılabilir program klasörü (geliştirici düzeni, `build/bin`) değişmedi; içinde zaten uygulama verisi bulunan program klasörü kullanılmaya devam eder. Kurulu düzende uygulama artık çalışma klasöründeki `credentials.json`, `accounts.json`, `token.json`, `tokens/` ve `lang/` dosyalarını kullanmaz. Başlangıç logu veri klasörünü yazar; "çalışma klasörünü aç" bu klasörü açar.
- **Kuyruk çekmecesinde duraklatılmış iş kartı**: Kota nedeniyle duraklatılmış işin kartı sıfır genişliğe sıkışıyordu (durum metni satırda tek karakter, "Devam et" düğmesi görünmüyordu); giderildi.
- **Duraklatma metinleri ve sayımlar**: Kota duraklatması artık "kalıcı hata" olarak gösterilmez ve loglanmaz (iş duraklatıldı, kaldığı yerden devam ettirilebilir). Uygulamanın kendi günlük yumuşak limiti, Google'ın bildirdiği limitten ayrı bir mesaj alır: son 24 saatlik kullanım, limit, devam zamanı ve limitin nasıl değiştirileceği (`daily_upload_soft_limit_gb`) yazılır; Google'ın bir yüklemeyi reddetmediği belirtilir. Hiçbir iş çalışmıyorken "AKTİF İŞLEM" kartı boş görünmez. "Durdur" ile yarıda kesilen dosya tamamlanmış sayılmaz ve ERROR olarak loglanmaz (WARNING olarak yazılır; hata listesinde ve kuyrukta başarısız öğe olarak kalmaya devam eder).
- Dokuz dilde yeni arayüz metinleri; arayüz regresyon paketi genişletildi.

### Notes
- **Veri taşınmaz**: Kurulu bir Linux kopyası `~/.config/GDriveTools` içinde sıfırdan başlar; program klasöründeki eski veriler (varsa) kopyalanmaz.
- Kurulu düzende "lang klasörünü aç" boş bir klasör gösterir: sözlükler programın içinden okunur; isteyen kendi `lang_xx.json` dosyasını bu klasöre koyarak geçersiz kılabilir.
- Kurulu kopyayı `sudo` ile çalıştırmak, program klasörü yazılabilir olacağından verileri yine `/usr/bin` içine yazar.
- Günlük yumuşak limit her dosya başlamadan önce denetlenir ve dosya tamamlanınca sayılır: yüklenmekte olan dosya biter, limit uçuştaki dosyalar kadar aşılabilir.
- **Doğrulama Notu**: Arayüz düzeltmeleri başsız (headless) Chrome ve otomatik testlerle doğrulandı; gerçek Windows/Linux penceresinde henüz denenmedi.

## [2.6.0] - 2026-11-11

### Added
- **Kalıcı Hatada Dur**: Google hataları tek bir sınıflandırmayla ayrıştırılır (hız sınırı, geçici, günlük limit, Drive dolu, yetki, kimlik doğrulama, ağ). Drive dolduğunda, günlük limite ulaşıldığında, kimlik bilgisi geçersiz olduğunda veya art arda 5 yetki hatası alındığında NCommander, yükleme ve indirme işleri her dosyayı tek tek başarısızlığa düşürmek ya da sonsuz yeniden denemeye girmek yerine temiz biçimde durur. Durdurulan iş, nedeni açıklayan tek bir son mesajla gösterilir ("başarıyla tamamlandı" denmez); NCommander'da kalan öğeler başarısız değil beklemede kalır. Tek bir HTTP 401 işi durdurmaz (art arda iki kez gerekir); kesin `invalid_grant` anında durdurur.
- **Hesap Bazlı Hız Sınırı Koordinasyonu**: Bir hesabın 429 veya 403 hız sınırı yanıtı, o hesabın tüm isteklerini (motorlar ve işçiler arası) ortak olarak duraklatır. `Retry-After` (saniye ve HTTP tarihi biçimleri) paylaşılır ve en fazla 5 dakikayla sınırlanır; yeniden başlarken tek bir deneme isteği ve rastgele gecikme sürü etkisini önler. Kısa hız sınırı dönemlerinde yeniden deneme hakkı 60 saniyeye kadar tüketilmez; yükleme ve indirme sekmeleri bu yüzden dosyaları başarısız saymaz. NCommander devre kesicileri hesap/kaynak başınadır: bir hesabın sınırı diğer hesabı veya yerel/FTP aktarımlarını durdurmaz. Gmail ayrı bir kısıtlayıcı kullanır.
- **Otomatik Eşzamanlılık (isteğe bağlı)**: İşçi kaydırıcısının yanındaki yeni "Otomatik" kipi (`concurrency_mode`, varsayılan `fixed`) işçi sayısını [1, kaydırıcı üst sınırı] aralığında AIMD ile ayarlar: hız sınırında yarıya iner, art arda 20 başarılı dosyadan sonra bir artar; çalışan aktarımlar kesilmez. Canlı "Otomatik: 5/12" göstergesi vardır. Sabit kip mevcut davranışın aynısıdır.
- **Kota Ön Kontrolü ve Boş Alan Koruması**: Drive hedefli kopyalama/taşıma/yüklemeden önce boş alan uyarısı verilir; iş sırasında Drive dolmadan önce iş temizce durur. Ayar: `storage_space_guard` (varsayılan açık). Paylaşılan sürücü hedeflerinde (dosyalar kullanıcı kotasına sayılmadığı için) kapalıdır.
- **Günlük Yükleme Sayacı ve Duraklat-Devam Et**: Hesap başına kalıcı, kayan 24 saatlik yükleme sayacı ve ayarlanabilir yumuşak limit (`daily_upload_soft_limit_gb`, varsayılan 700 GB, 0 = kapalı). Günlük limitte iş 24 saat için, Drive dolduğunda siz devam ettirene kadar duraklatılır (yeni durum: `PAUSED_QUOTA`). Devam eden iş tamamlanan dosyaları atlar; özgün işçi sayısı, hız sınırı ve çakışma kuralını korur. Uygulama süre dolunca devam edilsin mi diye sorar, hiçbir şey sessizce yeniden başlamaz. Kuyruk çekmecesi duraklatılmış işleri gösterir.
- **İstek İstatistikleri ve Bekleme Göstergesi**: NCommander, yükleme ve indirme işlerinin sonunda logda özet yazılır (Drive istekleri, hız sınırı olayları, yeniden denemeler, hesap başına bekleme süresi; otomatik kipte eşzamanlılık özeti). Arayüzde hangi hesabın ne kadar süredir hız sınırında beklediğini gösteren satır eklendi.
- **Yetim Boş Klasör Temizliği**: İş iptal edilir, durdurulur veya hatayla biterse yalnızca işin kendi yarattığı ve hâlâ boş olan hedef klasörler (en derinden başlayarak) kaldırılır; Drive'da kalıcı silme yerine çöp kutusuna taşınır. Önceden var olan, dosya almış, boş-klasör görevi ile yaratılmış klasörlere ve hedef köküne dokunulmaz. Ayar: `cleanup_empty_created_dirs` (varsayılan açık, yalnızca `config.json`).
- Dokuz dilde yeni arayüz metinleri; arayüz regresyon paketi 19'a çıktı.

### Changed
- **Hedef Klasör İşlemleri İş Ömürlü**: Hedef klasör (ve üst klasörleri) iş başına bir kez garanti edilir (tekil uçuşla); başarısız denemeler önbelleğe yazılmaz. Drive klasör indeksi çalışan iş boyunca sabittir (uzun işlerde periyodik yeniden listeleme yok; boşta gezinmede 10 dakikalık süre aynen kalır). Ölçüm (mock): 5.000 dosya / 500 klasör için `CreateDirectory` 5.000 → 500.
- **FTP/SFTP Klasör Oluşturma**: Dosya başına `MKD`/`MkdirAll` gönderilmez; FTP'de hatalar artık yutulmaz ("zaten var", yetki yok ve geçici hata ayrılır), SFTP'de üst klasör gerektiğinde bir kez oluşturulur.
- **İşçi Sayısı Üst Sınırı 32**: Yapılandırma, yükleme ve eşitleme motorlarında 32'yi aşan değer 32'ye sınırlanır; eski "16'dan büyükse 6'ya sıfırla" davranışı kaldırıldı (arayüz kaydırıcısıyla uyumlu). Yükleme parçası bellek bütçesi artık gerçek eşzamanlılık ipucuna göre boyutlanır.
- **Backoff ve Devre Kesici**: Kalıcı hata sınıfları (Drive dolu, günlük limit, yetki) yeniden denenmez; devre kesiciyi yalnızca hız sınırı ve ağ hataları açar (Drive dolu artık kesiciyi sonsuz döngüye sokup işi asmaz). `Retry-After` 403 hız sınırlarında da dikkate alınır.
- **Notlar**: `queue.db` şeması ilk açılışta otomatik yükseltilir (sürüm 1); eski dosyanın yedeği yanına `queue.db.v0-<zaman>.bak` olarak yazılır ve otomatik silinmez. Eski uygulama sürümleri duraklatılmış (`PAUSED_QUOTA`) işleri göstermez.
- **Doğrulama Notu**: Bu değişiklikler yalnızca sahte (mock) Drive sunucusu ve otomatik testlerle doğrulandı; gerçek Google Drive üzerinde henüz denenmedi (günlük limit rakamı, 24 saat bekleme ve ayar sabitleri dahil).

### Fixed
- **"Başarısız Olanları Yeniden Dene"**: Düğme işlem başarılı olsa bile hata gösteriyordu (tanımsız `showToast`); giderildi.

## [2.5.3] - 2026-11-10

### Added
- **Linux (.deb) Masaüstü Kısayolu**: `.deb` ilk kurulumda, ev dizini olan her gerçek kullanıcının masaüstüne (yerelleştirilmiş `XDG_DESKTOP_DIR`, yoksa `~/Desktop`) başlatıcı kısayolunu koyar. Kısayol kullanıcı olarak (`runuser`) oluşturulur, çalıştırılabilir işaretlenir ve mümkünse `gio` ile güvenilir yapılır. Yalnızca ilk kurulumda oluşur (güncellemede geri gelmez), var olan dosyanın üzerine yazılmaz; paket kaldırılırken yalnızca paketle birebir aynı olan kısayollar silinir. Menü ve ikon önbellekleri yenilenir. Betikler: `scripts/deb/postinst`, `prerm`, `desktop-shortcut.sh`; testler: `scripts/deb/test_desktop_shortcut.sh`.

## [2.5.2] - 2026-11-10

### Fixed
- **Görev Çubuğu / Başlat İkonu (Eski MSI Kurulumları)**: Aynı klasöre ayrı ürün olarak kurulmuş eski "GDrive Tools" MSI kurulumları (v2.1.x), ikonsuz "advertised" kısayollar bırakıyor ve Windows uygulama ikonunu bu kısayollardan aldığı için görev çubuğunda boş sayfa görünüyordu. NSIS kurulum programı artık dosyaları kopyalamadan önce eski MSI kurulumlarını (yükseltme koduna göre, yedek olarak kayıt defteri taramasıyla) sessizce kaldırır. Ayar, hesap ve token dosyalarına dokunulmaz.
- **Bozuk Adlı Kısayollar**: Türkçe karakter düzeltmesinden önceki kurulumların bıraktığı "GDrive AraÃ§larÄ±" kısayolları ve "GDrive Tools" kısayolları kurulumda ve kaldırmada temizlenir.
- **Kısayol İkonu**: Başlat menüsü, kaldırma ve masaüstü kısayollarına uygulama ikonu açıkça atanır.

### Changed
- **MSI Paketi Dağıtımdan Çıkarıldı**: `build_full_distribution.sh` artık MSI üretmez (aynı klasöre ayrı ürün olarak kurulup çakışmaya yol açıyordu). Dağıtım: NSIS kurulum programı (`GDriveTools-x64-setup.exe`), taşınabilir ZIP, `.deb`, `.AppImage` ve Linux/Windows ikilileri. `scripts/package_msi.sh` isteğe bağlı elle kullanım için duruyor.

## [2.5.1] - 2026-11-10

### Fixed
- **Windows Görev Çubuğu İkonu**: Görev çubuğunda uygulama ikonu yerine boş sayfa görünmesi giderildi. `build/windows/icon.ico` yeniden üretildi: 16–128 boyutları klasik BMP (Windows Explorer/görev çubuğu uyumlu), yalnızca 256x256 PNG; eksik 48x48 ve 20/40 (ölçekleme) boyutları eklendi.
- **MSI Kısayol İkonları**: Advertised Başlat menüsü ve masaüstü kısayollarına `Icon` atanmadığı için boş sayfa ikonu görünüyordu; kısayollara uygulama ikonu ve Programlar ve Özellikler için `ARPPRODUCTICON` eklendi.

## [2.5.0] - 2026-11-10

### Added
- **SFTP/FTPS Sunucu Kimliği Sabitleme (TOFU)**: İlk bağlantıda SFTP sunucu anahtarı veya FTPS sertifikası `known_hosts.json` dosyasına kaydedilir (uyarı loglanır); sonradan değişirse bağlantı `[HOSTKEY_MISMATCH]` ile reddedilir. CA ile doğrulanan FTPS sunucuları da kaydedilir; sonradan self-signed sertifikaya düşüş saldırı olarak işaretlenir. SSH anahtar türü kayıtlı türe sabitlenir.
- **Anahtar Değişti Uyarısı**: Arayüzde eski/yeni parmak izini gösteren onay penceresi; Enter onaylamaz, odak İptal'dedir ve yalnızca kullanıcının gördüğü parmak izi kaydedilir. Yeni bağlı metotlar: `NCGetKnownHost`, `NCForgetKnownHost`, `NCTrustKnownHost`. 9 dil güncellendi.

### Changed
- **Taşımada MD5 Zorunluluğu**: NCommander taşıma işleminde kaynak dosya yalnızca hedefle MD5 eşitliği kanıtlandıktan sonra silinir (akıllı atla, akış, tampon, FXP ve hesaplar arası Drive taşıma dahil). Ek maliyet: Drive hedefte ~0, yerel hedefte bir kez yeniden okuma, FTP/SFTP hedefte dosyanın geri indirilmesi; FXP taşımada "0 KB internet" avantajı kalmaz. Kopyalama etkilenmez.
- **Google Docs Hesaplar Arası Taşıma**: MD5 değeri olmayan Google yerel dosyaları hesaplar arası taşınırken kopyalanır, kaynak silinmez (uyarı loglanır).
- **Mükerrer Dosya Temizliği**: Tarihleri farklı olsa da yalnızca MD5'i aynı olan kopyalar silinir; içerik farklıysa dosya numaralandırılır.
- **Motor Başlatma**: Tüm aktarım motorları uygulama açılışında oluşturulur; hesap değişiminde ve yeniden yetkilendirmede yeni servise geçirilir.

### Fixed
- **Token Kaybı**: OAuth token dosyası yalnızca kesin `invalid_grant` yanıtında ve yalnızca varsayılan hesabın kendi token'ı için silinir. Ağ hatası, 5xx, 400/401 istemci hataları, dosya bazlı yetki hataları ve eksik Gmail izni artık token silmez. Okunamayan veya bozuk `accounts.json` üzerine yazılmaz (bozuk dosya yedeklenir); eski token taşıma işlemi taşınmamış token'ları silmez.
- **Yanlış Hesaba Aktarım**: Varsayılan hesap değiştirildiğinde indirme/yükleme/birleştirme/Gmail motorları eski hesabın servisini kullanmaya devam ediyordu.
- **Sahipsiz Çalışan Motor**: Kimlik doğrulama sırasında çalışan bir aktarım motoru yenisiyle değiştirilebiliyor, durdurulamaz hale geliyordu.
- **Veri Yarışları**: Kimlik doğrulama ve servis/motor alanları kilitlerle korundu (`authMu → engineMu → stateMu`); `ctx` boşken olay gönderimi çökmez.
- **Klasör Birleştirme**: Drive mükerrer klasörü yalnızca gerçekten boşaldıysa çöpe atılır; yazma yetkisi olmayan alt klasöre gidecek dosya artık sessizce üst klasöre yüklenmez.
- **Eksik İndirme**: Uzak→yerel indirmede yazılan bayt beyan edilen boyutla eşleşmezse (yeniden stat sonrası) dosya hedefe konmaz.
- **Windows Yeniden Adlandırma**: Rename öncesi hedef silinmesi kaldırıldı; FTP/SFTP üzerine yazmada başarısız rename sonrası yeni veri (`.part`) silinmez.
- **Uzak Profiller**: `remote_profiles.json` okunamazsa kayıt sırasında tüm profillerin üzerine yazılması engellendi.
- **Atomik Yazım**: `config.json`, `remote_profiles.json`, `favorites.json`, `.master_key`, `accounts.json`, token dosyaları ve F4 düzenleme kaydı atomik yazılır (0600). Şifreleme başarısız olursa parola düz metin kaydedilmez; bozuk `.master_key` üzerine yazılmaz.

### Security
- OAuth geri dönüş adresi yalnızca doğru `state` ile `/` isteğini işler, hata parametresi HTML'e kaçışlanır, sunucu kapanışı zaman aşımlıdır.
- Yol doğrulama: dil kodu (`GetLanguageFile`), karşılaştırma indirme hedefleri (kök dışına çıkış) ve yeniden adlandırma adları.
- Boyut sınırları: FTP/SFTP/Drive önizleme 10 MB, zip girişleri 8 MB (zip bombası koruması).
- Uzak dosya açma özel geçici klasörde yapılır; arşiv aracı çağrılarında `--` ayracı ve 30 sn zaman aşımı.
- `tokens/` dizini 0700 ile oluşturulur.

### Repository
- `build/deb_package/usr/bin/GDriveTools` ikilisi git takibinden çıkarıldı (paketlemede yeniden üretilir); `known_hosts.json` yok sayılır.

## [2.4.2] - 2026-11-09

### Fixed & Hardened (NCommander Architecture & Concurrency)
- **LocalFileSource Güvenli Silme (Task 1)**: `LocalFileSource.Delete` içindeki `os.RemoveAll` kaldırılarak `isRootOrVolume` sınır koruması ve güvenli `os.Remove` mekanizmasına geçildi.
- **Drive Sunucu Tarafı Kopya/Taşıma Mükerrer Önleme (Task 2)**: Overwrite durumlarında yanına dosya kopyalama engellendi; isim rezervasyonu ve `ErrSourceCleanupFailed` hata izolasyonu sağlandı.
- **Google Native Dosyaları Çöp Kutusu Garantisi (Task 3)**: Google Docs, Sheets, Slides dosyaları taşınırken kalıcı silinmek yerine `Trashed: true` ile Drive çöp kutusuna taşınması sağlandı.
- **StartTransfer Defer Yarış Durumunun Kapatılması (Task 4)**: Normal çıkışlarda durum temizliği `finishLocked()` ile atomik yapıldı; `defer` sadece panik kurtarma durumuna sınırlandı.
- **Önizleme Akışı Senkronizasyonu (Task 5)**: `recordStreamPreviewItem` fonksiyonundaki kilitsiz okuma kaldırılarak tüm senkronizasyon `streamPreviewMu` altına alındı.
- **Thread-Safe Servis Erişimi (Task 6)**: `gdrive_source.go` içerisindeki tüm `s.srv` doğrudan erişimleri thread-safe `s.Service()` snapshot metoduna geçirildi.
- **Atomik Listeleme İndeksi (Task 7)**: Sayfalama tamamlanmadan indeks kaydedilmiyor; yarım kalan sayfalarda önbelleğin ezilmesi ve bekleyen rezervasyonların silinmesi önlendi.
- **Case-Sensitive Drive İndeksi (Task 8)**: `strings.ToLower` kaldırılarak Drive standardına uygun tam harf duyarlı eşlemeye geçildi; belirsizliklerde `ErrAmbiguous` fırlatılıyor.
- **Benzersiz İsim Rezervasyonu (Task 9)**: `NameReserver` arayüzü tanımlandı; `generateUniqueName` aday adları atomik rezerve ederek eşzamanlı worker çarpışmalarını sıfırladı.

## [2.3.0] - 2026-11-08

### Added
- **NCommander FIFO Job Queue (İş Kuyruğu)**: Aktif bir F5 (Kopyala) veya F6 (Taşı) işlemi devam ederken yeni bir aktarım tetiklendiğinde işlemi reddetmek yerine kuyruğa alma ve sırayla (`FIFO`) otomatik çalıştırma mimarisi.
- **Kuyruk Göstergesi & UI İlerlemesi**: NCommander ilerleme kartı, hız rozeti ve durum çubuğunda anlık kuyruk sayısının (`[📋 Kuyrukta: +N]`) gösterilmesi, sekmeler arası panel yenilenmesi (`nc:job_completed`).
- **Paylaşımlı Global RateLimiter**: `App` seviyesinde merkezi `globalRateLimiter` oluşturularak `SyncEngine`, `UploadEngine` ve `TransferEngine` ile paylaşıldı; dinamik hız limiti değişiklikleri tüm sekmelerde anında ve tek elden geçerli hale getirildi.
- **Sekmeler Arası Önbellek İptali**: Diğer sekmelerdeki yükleme (`upload:finished`), mükerrer temizleme (`dedup:finished`) ve Gmail ekleri kaydetme (`gmail:finished`) tamamlandığında `NCommander` Drive önbelleklerinin otomatik temizlenmesi (`InvalidateAllGDriveCaches`).

### Fixed & Hardened
- **Merge & Deduplicate Güvenliği**: `MergeDuplicateFolders` ve `DeduplicateFilesInDirectory` işlemlerine `CompareAndSwap` atomik meşguliyet kilidi eklendi.
- **MD5 Hata Yönetimi**: Mükerrer temizliğinde MD5 hesaplama hatası oluştuğunda dosyanın silinmesi engellendi (dosya güvenliği sağlandı).
- **Atomik İndirme (Remote ➔ Local)**: `operations.go` indirme akışında `.gdrivetools-tmp-*` geçici dosyası ve atomik `os.Rename` kullanılarak hedef dosyanın erken ezilmesi ve veri kaybı önlendi.
- **Hesap Değişimi Koruması**: Arka planda herhangi bir işlem sürerken varsayılan Google Drive hesabının değiştirilmesi engellendi (`IsAnyOperationRunning` guard).
- **Alt Durum Çubuğu (#sync-status)**: Sekmeler arası işlemler bittiğinde durum çubuğunun diğer aktif sekmelerin durumunu ezmesi önlendi.

## [2.2.2] - 2026-11-07

### Changed
- Release v2.2.2.

n## [2.2.1] - 2026-11-07

### Changed
- Release v2.2.1.

n## [2.2.0] - 2026-11-07

### Changed
- Release v2.2.0.

n## [2.1.1] - 2026-10-21

### Changed
- Release v2.1.1.

n## [2.1.0] - 2026-10-21

### Changed
- Release v2.1.0.

n## [2.0.21] - 2026-10-21

### Changed
- Release v2.0.21.

n## [2.0.20] - 2026-10-17

### Changed
- Release v2.0.20.

n## [2.0.19] - 2026-10-17

### Changed
- Release v2.0.19.

n## [2.0.18] - 2026-10-17

### Changed
- Release v2.0.18.

n## [2.0.17] - 2026-10-17

### Changed
- Release v2.0.17.


### Added
- **NCommander Panel Favorileri (Directory Hotlist / Bookmarks):**
  - Sol ve sağ paneller için ayrı ayrı favori klasör havuzu ve `localStorage` tabanlı kalıcılık.
  - **Frecency Tabanlı Akıllı Sıralama:** Yeni eklenen favoriler listenin en altına eklenirken, tıklandıkça kullanım frekansına göre listenin en üstüne doğru dinamik tırmanır.
  - **Sağ Tık Bağlam Menüsü Entegrasyonu:** `⭐ Favorilere Ekle` seçeneği ve hemen altında açılan `⭐ Favoriler ▶` dinamik alt menüsü.
  - **Klavye Kısayolları:** Sol panel için `Ctrl+D`, Sağ panel için `Ctrl+Shift+D` ve `Shift+D`.
  - **Kısayol Optimizasyonu:** Çakışmayı önlemek için "Tüm Seçimleri Kaldır" kısayolu endüstri standardı `Ctrl+Shift+A` olarak güncellendi.
  - **Klavye Dostu Quick-Pick Popup:** Favorilerde gerçek zamanlı arama, ok tuşlarıyla gezinme ve Enter ile anında ilgili panele gitme.
  - **Çoklu Kaynak Desteği:** Yerel disk, Google Drive hesabı, FTP ve SFTP bağlantı yollarını ve protokollerini otomatik algılama ve panele geçiş yapma desteği.
  - **Favorileri Düzenle Modalı:** Takma ad (alias) verme, kullanım sayaçlarını inceleme ve tek tek kaldırma yönetimi.
  - 9 dilde 390 i18n anahtarı eşitlendi ve regresyon testleri doğrulandı.

## [2.0.05] - 2026-09-15

### Added
- NCommander Özellikler (Alt+Enter / Sağ Tık) penceresine zengin dosya ayrıştırma yetenekleri eklendi:
  - **Multimedya:** `.mp3`, `.wav`, `.mp4`, `.mkv` dosyalarında Süre, Video Çözünürlüğü, Bit Hızı, Örnekleme Frekansı ve ID3 Müzik Etiketleri (Başlık, Sanatçı, Albüm, Yıl, Tür).
  - **Sıkıştırılmış Paketler:** `.zip`, `.rar`, `.7z`, `.tar`, `.tar.gz` arşivlerinde toplam dosya/klasör sayısı, açılmış boyut, sıkıştırma oranı ve ilk 10 dosyanın listesi.
  - **Dokümanlar:** PDF sayfa sayısı; Word (`.docx`) sayfa/kelime sayısı; Excel (`.xlsx`) çalışma sayfası sayısı ve isimleri; PowerPoint (`.pptx`) slayt sayısı.
  - **Sağlama Toplamı:** Ayrıntılar sekmesine SHA-256 sağlama toplamı hesaplama ve panoya kopyalama desteği.

## [2.0.04] - 2026-09-14

### Fixed
- Google Drive klasörlerinde gezinirken (özellikle tek kelimelik veya kök klasörlerde) ortaya çıkan `Drive listeleme hatası: googleapi: Error 404: File not found: ., notFound` hatası giderildi.
- Klasör yollarının Drive ID gibi algılanmasına neden olan hatalı sezgisel kontrol kaldırıldı, klasör ID önbelleklemesi (caching) eklendi ve `.` / `..` / boş yol korumaları güçlendirildi.

## [2.0.003] - 2026-09-14

### Fixed
- NCommander modülünde `formatFileSize` fonksiyonunun eksik import edilmesi nedeniyle Google Drive ve uzak FTP/SFTP sağ tık özellikler penceresinde oluşan `formatfilesize is not defined` JavaScript hatası giderildi.

## [2.0.002] - 2026-09-14

### Fixed
- NCommander paneli boş alanlarına sağ tık menüsü açma desteği (.nc-table-container ve tbody) sağlandı.
- Google Drive öğelerinde ve ağaç yapısında Alt+Enter özellikler menüsü doğrudan Drive ID çözümlemesi ile hatasız ve hızlı hale getirildi.
- Klasör disk boyutu (size on disk) POSIX blok ve Windows kümeleme hesabı ile optimize edildi.
- Mükerrer dosya birleştirmede Windows ortamı çakışma önleyici `...(2)`, `...(3)` adlandırma kuralı uygulandı.

## [2.0.1] - 2026-09-13

### Changed
- Release v2.0.1.

n## [2.0.0] - 2026-09-13

### Changed
- Release v2.0.0.


## [1.6.3] - 2026-09-13

### Added
- Çoklu Google Drive hesapları arası doğrudan bulut içi kopyalama (F5) ve taşıma (F6).
- Sessiz bulut içi paylaşım (`SendNotificationEmail(false)`) ile e-posta kirliliğinin önlenmesi.
- Standart `token_acc_<id>.json` token saklama ve çapraz platform taşınabilir yol çözümleme.

### Fixed
- Favori karşılaştırmalar modalının açılmama ve onay diyaloglarının arkada kalma sorunu giderildi.
- Linux başlangıcında Windows UNC token yolundan kaynaklanan tarayıcı açılma sorunu giderildi.

## [1.6.2] - 2026-09-13

### Changed
- Release v1.6.2.

n## [1.6.1] - 2026-09-12

### Changed
- Release v1.6.1.

n## [1.6.0] - 2026-09-12

### Changed
- Release v1.6.0.


## [1.5.10] - 2026-09-10

### Changed
- **Yeniden Markalama (Rebranding):** Uygulama ismi "Google Drive Senkronize Aracı"ndan "GDrive Araçları" olarak değiştirildi.
- **Çalıştırılabilir Dosya Adı:** Derlenen ikili dosya adı `GDriveTools.exe` olarak güncellendi.
- **Sürüm Numaralandırması:** SemVer standardında v1.5.9 ardılı olarak `v1.5.10` sürümüne geçildi.

### Fixed
- **Çift Versiyon Numarası Düzeltmesi:** Başlık ve pencere çubuğunda mükerrer gösterilen sürüm takısı dinamik temizleme ile tekil hale getirildi.
- **NCommander Çift İkon Düzeltmesi:** Kaynak seçimi açılır menüsündeki mükerrer ikonlar tekil hale getirildi.


### Fixed
- **NCommander Sekme Aktivasyonu Düzeltmesi:** NCommander sekmesine tıklandığında panellerin açılmaması sorunu giderildi; sekme buton olayı doğrudan başlatıcıya bağlandı ve `onNCommanderTabActivated` kancasıyla dinamik panel yüklemesi güvenceye alındı.

## [1.5.3] - 2026-09-09

### Added
- **FTP / FTPS / SFTP Uzak Sunucu Entegrasyonu:** NCommander panellerine uzak FTP, FTPS (TLS) ve SFTP (SSH) sunucularını doğrudan bağlayabilme özelliği eklendi.
- **Uzak Sunucu Bağlantı Yöneticisi:** Kayıtlı sunucu profillerini saklama, düzenleme, silme ve sunucu bağlantısını canlı test etme (`NCTestRemoteConnection`) modal penceresi eklendi.
- **SSH Private Key Kimlik Doğrulama:** SFTP bağlantılarında hem parola hem de SSH özel anahtarı (`.pem`, `.id_rsa`) ile güvenli kimlik doğrulama desteği sağlandı.
- **NCommander Çoklu Worker Aktarım & İşlem Barı:** Yerel Disk, Google Drive, FTP ve SFTP kaynakları arasında çok kanallı eşzamanlı kopyalama ve taşıma (`TransferEngine`), anlık hız ölçümü, dosya bazlı canlı ilerleme ve duraklatma/durdurma kontrolleri entegre edildi.
- **9 Dilde Uzak Sunucu Çevirileri:** FTP/SFTP arayüz metinleri, hata uyarıları ve işlem bildirimleri 9 dilde (`tr`, `en`, `de`, `fr`, `es`, `ru`, `ar`, `fa`, `el`) eksiksiz olarak yerelleştirildi.

## [1.5.1] - 2026-09-09

### Added
- **NCommander Çift Panelli Dosya Yöneticisi:** Yerel disk ve Google Drive arasında bağımsız çift panelli (Dual-Panel) Norton Commander benzeri dosya yöneticisi modülü eklendi.
- **F1-F10 Fonksiyon Tuşları & Kısayollar:** F1 (Yardım), F3 (Görüntüle/Önizleme), F4 (Düzenle), F5 (Kopyala), F6 (Taşı), F7 (Yeni Klasör), F8 (Sil), F9 (Karşılaştır), F10 (Tema) kısayolları ve bağlam menüsü entegrasyonu.
- **Kolon Başlıkları Yönetimi:** Kolon genişliklerinin fareyle sürüklenerek ayarlanması, çift tıklamayla sıfırlanması, kolon başlıklarına tıklayarak artan/azalan (▲ / ▼) sıralama yapılması.
- **Kolon Sağ Tık Görünürlük Menüsü:** Kolon başlıklarına sağ tıklayarak istenen kolonların (Tür, Boyut, Tarih) gizlenip açılabilmesi ve sıralama ölçütünün seçilmesi.
- **9 Dilde Tam Yerelleştirme (i18n):** NCommander arayüzünün, pencerelerinin, hata mesajlarının ve kolon yapısının 9 dilde (`tr`, `en`, `de`, `fr`, `es`, `ru`, `ar`, `fa`, `el`) anlık ve eksiksiz dil değişimi desteği.
- **Kalıcı Ayarlar:** Kolon genişlikleri, görünürlük tercihleri ve tema slotlarının `localStorage` üzerinde oturumlar arası kalıcılığı.

## [1.5.0] - 2026-09-08

### Added
- **Doğrudan Fark Senkronizasyonu (Compare & Diff Direct Sync):** Karşılaştır & Fark Analizi modülünde "Lokalden Drive'a Yükle" ve "Drive'dan Lokale İndir" işlemleri sekme atlamadan (tab jump olmadan) doğrudan karşılaştırma ekranında gerçek zamanlı ilerleme ile çalışır hale getirildi.
- **Boş Klasör Senkronizasyonu (Empty Directory Sync):** Fark listesinde tespit edilen boş klasörlerin (`is_dir: true`) Google Drive'da `CreateFolder` ve yerel diskte `os.MkdirAll` ile eksiksiz oluşturulması sağlandı.
- **Karşılaştırma Ekranını Temizleme Butonu:** "Drive'dan Değiştir / Seç..." butonunun sağına eklenen "Ekranı Temizle" butonu ile mevcut analiz sonuçları, dosya ağacı ve sayaçlar anında sıfırlanabilir.
- **Otomatik Karşılaştırma Sıfırlaması:** "Karşılaştır & Fark Bul" butonuna basıldığında ekranda eski bir analiz varsa otomatik olarak sıfırlanıp temiz bir tarama başlatılması güvenceye alındı.
- **Kapatılabilir İlerleme Kartları (Dismissible Progress Bars):** İndirme, Yükleme ve Gmail Ek Kaydedici ilerleme bölümlerine, yalnızca işlem başarıyla tamamlandığında veya durdurulduğunda sağ üstte beliren şık bir kapatma butonu (`✕`) eklendi.
- **Regresyon Test Paketi Genişletmesi (Suite 7):** Karşılaştırma ekranı temizleme, otomatik sıfırlama, boş klasör fark yönetimi ve kapatılabilir işlem barı mekanizmalarını doğrulayan 12 yeni otomatik test eklendi.

### Changed
- **Çok Dilli Destek Genişletmesi:** 9 dilde (`tr`, `en`, `de`, `fr`, `es`, `ru`, `ar`, `fa`, `el`) `btn_clear_compare` ve ilgili arayüz çevirileri %100 simetrik olarak güncellendi.
- **İlerleme Kartı Durum Yönetimi:** İşlem yürütülürken kapatma butonunun gizlenmesi, işlem bittiğinde görünür olması ve tıklandığında DOM temizliğiyle birlikte kartın gizlenmesi sağlandı.



## [1.4.0] - 2026-09-08

### Added
- **İşlem Günlüğü Üst Ayırıcı Çubuğu (Top Splitter / Drag Handle):** Canlı konsol paneline boydan boya uzanan yukarı/aşağı boyutlandırma tutamacı eklendi ve seçilen yükseklik `localStorage` ile oturumlar arasında kalıcı hale getirildi.
- **Hızlı Boyutlandırma Butonları & Başlık Etkileşimi:** Konsol başlığına 5 satırlık mini (`▼`), 15 satırlık orta (`▲`) ve tam genişletme (`⤢`) butonları ile başlığa çift tıklayarak geçiş yapma desteği eklendi.
- **In-Memory Mock Google Drive v3 API & Kaos Simülasyon Test Paketi:** Ağ kesintileri (429 Rate-Limit, 503 Retry), derin klasör ağaçları, Google Workspace ihracı ve yüksek eşzamanlılık durum makinesi stres testlerini içeren bağımsız simülasyon motoru (`scripts/run_simulation.ps1`) eklendi.
- **Regresyon Test Paketi Genişletmesi (Suite 6):** Yeni arayüz bileşenleri, CSS kuralları, slider ve boyutlandırma sözleşmelerini doğrulayan otomatik testler eklendi.

### Changed
- **Düşük Çözünürlük ve Küçük Ekran Uyumluluğu:** 768p ve düşük çözünürlüklü ekranlarda menü ve kontrollerin üst üste binmesini önlemek için pencerelerin asgari boyutları `840x540` ve varsayılan boyut `980x760` olarak optimize edildi.
- **Kompakt Kontrol Düzeni:** Eşzamanlı İş Parçacığı ve Hız Limiti kaydırıcıları Ayar butonlarıyla aynı yatay satıra eşit paylaşılacak şekilde yerleştirildi.
- **Slider İkon Çakışma Düzeltmesi:** 🚀 ve ⚡ simgeleri ile slider başparmak dairesinin çakışması CSS marjin ve boyut optimizasyonuyla giderildi.
- **Kompakt İlerleme Bölümleri:** Duraklat ve Durdur butonları sol sütuna dikey hizalanarak dikey ekran alanından tasarruf sağlandı.
- **Yeniden Boyutlandırılabilir Hedef Kartları:** Yüklenecek ve İndirilecek hedef listeleri kullanıcı tarafından dikey boyutlandırılabilir hale getirildi.



## [1.3.1] - 2026-09-07

### Fixed
- **Eşzamanlılık & Data Race Önleme:** `app.go` içindeki `isAppMinimized` alanı `atomic.Bool` yapılarak thread-safe hale getirildi.
- **i18n Fallback Tamamlama:** `i18n.js` yerel `fallbackTranslations.tr` sözlüğü 108 anahtarla eşitlendi, olası IPC gecikmelerinde ham anahtar render riski giderildi.
- **Disk I/O Debounce:** `autoSaveConfig()` fonksiyonuna 300ms debounce eklenerek klavye ile dil ve ayar seçimlerinde diske gereksiz ardışık yazma baskısı önlendi.
- **Sürüm Regex Standartlaştırma:** `bump_version.ps1` regex arama ve yazma kalıpları Unicode uyumlu hale getirilerek `index.html` ve `wails.json` başlık senkronizasyonu güvenceye alındı.
- **Çapraz Platform Test Uyumluluğu:** `pkg/tray/tray_stub.go` alanları Linux/Ubuntu CI testleriyle tam uyumlu hale getirildi.

## [1.3.0] - 2026-09-06
### Eklendi (Added)
- feat(release): Conventional Commits akilli surumleme ve hibrit yukseltme komutlari eklendi
- feat(release): SemVer surum yonetimi, CHANGELOG ve GitHub Actions release is akisi eklendi
- feat(logger): add log rotation, 14-day retention, 10MB size capping, and level filtering
- feat(download): add persistent download targets basket list
- feat(ui): implement TODO-3.4 quick search and filter boxes for trees and lists

### Düzeltildi (Fixed)
- fix(i18n): dil secim kutusuna anlik degisim dinleyicisi eklendi ve tum dil sozlukleri 108 anahtara esitlendi
- fix(ui): frontend state.js ve index.html icindeki surum basligini senkronize et
- fix(frontend): implement deterministic topmost-checked tree selection architecture and align window title
- fix(frontend): resolve tree selector class typo and keep direct children in download targets
- fix(frontend): harmonize folder selection in download tree to keep only parent folder in targets
- fix(security): address OWASP vulnerabilities (OAuth CSRF, XSS, query injection, symlink loop, file permissions)
- fix(ui): use full names with dynamic width and CSS text-overflow ellipsis
- fix(search): implement deep recursive search for Drive trees, upload paths, and modal


## [1.2.041] - 2026-09-06

### Değiştirildi (Changed)
- Sürüm v1.2.041 yayınlandı.

## [1.0.0] - 2026-09-06

### Eklendi (Added)
- **Google Drive İndirme Motoru:** Çok seviyeli klasör ağacı, "Topmost Checked Node" hiyerarşik hedef seçimi, özyinelemeli (recursive) indirme ve sayfalama optimizasyonu (`PageSize=1000`).
- **5 Seviyeli Çakışma Yönetimi:** `smart_skip`, `newer_only`, `always_overwrite`, `keep_both` ve `md5_verify` indirme/yükleme politikaları.
- **Lokalden Drive'a Yükleme:** Sürükle-bırak (Drag & Drop) desteği, klasör yapısını koruyarak Drive'a yükleme, Google Workspace doküman türü dönüşümleri.
- **Karşılaştırma & Fark Analizi:** Yerel dizin ile Drive klasörü arasında boyut, MD5 hash ve tarih bazlı fark analizi.
- **Gmail Ek Kaydedici:** E-posta eklerini yerel diske otomatik indirme, e-posta gövdesi görselleştirme ve dinamik CPU iş parçacığı (worker) havuzu.
- **Sistem Tepsisi (Tray):** Arka planda sessiz çalışma, küçültme ve Windows bildirim entegrasyonu.
- **Sürüm ve Dağıtım Otomasyonu:** Conventional Commits tabanlı akıllı sürüm hesaplama ve tek komutla sürüm artırma (`scripts/bump_version.ps1`), otomatik GitHub Actions Windows derleme ve release iş akışı (`.github/workflows/release.yml`).

### Güvenlik ve Kararlılık
- OAuth 2.0 PKCE / Rastgele CSRF State token güvenliği ve dinamik yerel port seçimi.
- Google Drive sorgularında tek tırnak ve ters eğik çizgi enjeksiyon koruması (`EscapeDriveQueryLiteral`).
- Göreli yol (`..`) traversal koruması ve Windows yasaklı karakter temizleme (`SanitizeFileName`, `SanitizePath`).
- Bellek içi atomik durum yönetimi (`sync/atomic`) ile sıfır disk I/O tepsi döngüsü.
- DOM manipülasyonlarında XSS koruması (`escapeHtml`).
