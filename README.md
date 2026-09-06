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

## Geliştirme ve Test Komutları

### Gereksinimler
- **Go:** 1.22+
- **Node.js:** 20+
- **Wails CLI:** `go install github.com/wailsapp/wails/v2/cmd/wails@v2.14.0`

### Testleri Çalıştırma
```bash
# Tüm backend birim testleri (Go)
go test -v -count=1 ./...

# Frontend regresyon testleri
cd frontend && npm run test:regression

# Makefile ile tek komutla tüm testler
make test
```

### Derleme (Build)
```bash
# Frontend üretim varlıklarını derleme
cd frontend && npm run build

# Masaüstü uygulamasını derleme (Wails)
wails build

# Makefile kullanarak derleme
make build
```

---

## CI / CD
GitHub Actions iş akışı (`.github/workflows/ci.yml`) her push ve PR işleminde:
1. `ubuntu-latest` üzerinde Go birim testlerini, frontend regresyon testlerini ve Vite derlemesini koşturur.
2. `windows-latest` üzerinde `wails build` derleme doğrulaması gerçekleştirir.

---

## Lisans ve Telif Hakkı
Tüm hakları saklıdır. Copyright 2026.
