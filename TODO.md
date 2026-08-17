# Gelecekte Yapılacaklar (TODO / Cilama Aşaması)

## 📌 Windows Dosya/Klasör Adı Uyumlaştırması (Sanitizer İyileştirmesi)

* **Konu:** Windows işletim sisteminde klasör veya dosya adlarının sonundaki nokta (`.`) ve boşluk (` `) karakterlerinin kırpılması.
* **Detay:** Drive'dan indirilen klasör isimleri sonlandırıcı nokta içerdiğinde (`örnek...`), Windows `os.MkdirAll` esnasında noktaları otomatik kaldırır. Ardından alt dosyalar indirilmek istendiğinde yol eşleşmediği için `The system cannot find the path specified` hatası alınmaktadır.
* **Çözüm (İleride Cilama Aşamasında Yapılacak):** 
  `pkg/gdrive/sync.go` ve `pkg/gdrive/compare.go` (veya ortak `sanitizeFileName` fonksiyonunda) dosya/klasör adlarının sonundaki noktaları ve boşlukları temizlemek:
  ```go
  clean = strings.TrimRight(clean, ". ")
  ```
