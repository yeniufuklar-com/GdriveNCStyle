# Google Drive & Gmail Senkronizasyon Aracı (GDriveMirror)

Wails v2 ve Go tabanlı, Google Drive ve Gmail ile yerel disk arasında yüksek performanslı, iki yönlü senkronizasyon ve yedekleme sağlayan masaüstü uygulaması.

---

## Özellikler

- **GDrive'dan Lokale İndirme:** Drive klasör yapısını dinamik olarak gezinme, hiyerarşik seçim sepeti, özyinelemeli indirme ve çakışma yönetimi (`smart_skip`, `newer_only`, `always_overwrite`, `keep_both`, `md5_verify`).
- **Lokalden GDrive'a Yükleme:** Dosya/klasör seçimi, sürükle-bırak (Drag & Drop), otomatik MIME tipi belirleme, Google Workspace doküman dönüşümleri.
- **Karşılaştırma & Fark Analizi:** Yerel dizin ile Drive klasörü arasında boyut, MD5 ve tarih bazlı fark analizi.
- **Gmail Ek Kaydedici:** E-posta eklerini tarih, gönderen ve konu bazlı klasörleyerek yerel diske arşivleme, e-posta gövdesi görselleştirme.
- **Sistem Tepsisi (Tray):** Arka planda sessiz çalışma, küçültme ve masaüstü bildirimleri.

---

## Platform Desteği (Hibrit: Linux Mint & Windows)

Uygulama **Linux Mint (Cinnamon/XFCE/MATE, Ubuntu tabanlı)** ve **Windows (10/11)** platformlarında tam uyumlu ve yerel entegrasyonla çalışacak şekilde tasarlanmıştır:
- **Linux Mint:** `xdg-open` dosya ve bağlantı açıcıları, `notify-send` masaüstü bildirimleri, Linux kök ve `/media/$USER` harici disk bağlama noktaları, `.desktop` masaüstü başlatıcı entegrasyonu.
- **Windows:** Win32 API Sistem Tepsisi (Tray), Windows mantıksal sürücüleri (`C:\`, `D:\`), yerel Windows dosya protokolleri ve bildirimleri.

---

## Geliştirme ve Kurulum

### Linux Mint / Ubuntu Tek Komutla Otomatik Kurulum
Tüm sistem kütüphanelerini (`libgtk-3-dev`, `libwebkit2gtk`, `build-essential`), Go ve Wails ortamını tek komutla kurmak için:
```bash
make setup-linux
# veya
bash ./scripts/setup_linux.sh
```

### Gereksinimler
- **Go:** 1.22+
- **Node.js:** 18+ (Node.js & NPM)
- **Wails CLI:** v2.14.0+ (`go install github.com/wailsapp/wails/v2/cmd/wails@latest`)
- **Linux Bağımlılıkları:** `libgtk-3-dev`, `libwebkit2gtk-4.1-dev` (veya `4.0`), `libnotify-bin`

### Testleri Çalıştırma
```bash
# Tüm backend birim testleri (Go)
go test -v -count=1 ./...

# Frontend regresyon testleri
cd frontend && npm run test:regression

# Sandbox simülasyon ve kaos testleri
make test-simulation

# Makefile ile tüm testler
make test
```

### Derleme (Build)
```bash
# Linux Mint / Ubuntu üzerinde derleme
make build-linux
# veya
wails build

# Windows üzerinde derleme
wails build -platform windows/amd64
```


---

## CI / CD
GitHub Actions iş akışı (`.github/workflows/ci.yml`) her push ve PR işleminde:
1. `ubuntu-latest` üzerinde Go birim testlerini, frontend regresyon testlerini ve Vite derlemesini koşturur.
2. `windows-latest` üzerinde `wails build` derleme doğrulaması gerçekleştirir.

---

## Lisans ve Telif Hakkı
Tüm hakları saklıdır. Copyright 2026.
