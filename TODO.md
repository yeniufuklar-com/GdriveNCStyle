# TODO: Linux ve Çapraz Platform Gereksinimleri

Bu dosya, uygulamanın Windows dışı ortamlarda (Linux, macOS) derlenmesi ve test edilmesi için ileride yapılacak geliştirmeleri listeler.

---

## 1. `pkg/tray` Paketi Linux / POSIX Desteği
- [ ] `pkg/tray/tray_test.go` dosyasının başına `//go:build windows` derleme kısıtlaması eklenmeli.
- [ ] `pkg/tray/tray_stub.go` içine `TrayManager` mock/stub fonksiyonları ve testleri için `tray_stub_test.go` (`//go:build !windows`) eklenmeli.
- [ ] Linux masaüstü ortamları için gerekirse `libappindicator` veya D-Bus tabanlı sistem tepsisi kütüphanesi entegrasyonu araştırılmalı.

## 2. Headless Linux Tarayıcı & Webview Bağımlılıkları
- [ ] Gmail ek görselleştirme (`pkg/gmail`) tarafında Linux için Chrome/Chromium tespit yolları test edilmeli (`/usr/bin/google-chrome`, `/usr/bin/chromium-browser`).
- [ ] Wails Linux derlemesi için `libgtk-3-dev` ve `libwebkit2gtk-4.0-dev` paketlerinin kurulum adımları dokümante edilmeli.

## 3. Çoklu Platform CI/CD Matrisi
- [ ] Windows derlemesi stabil olduktan sonra GitHub Actions üzerinde Ubuntu/macOS derleme adımları aktif edilmeli.
