# Gelecekte Yapılacaklar (TODO / Cilama Aşaması)

## ✅ Tamamlananlar

### 📌 Windows Dosya/Klasör Adı Uyumlaştırması (Sanitizer İyileştirmesi)
* **Durum:** Tamamlandı ✅
* **Detay:** `pkg/gdrive/sync.go`, `pkg/gdrive/compare.go` ve `pkg/gmail/attachments.go` içerisinde dosya/klasör adlarının sonundaki nokta (`.`) ve boşluk (` `) karakterleri `strings.TrimRight(clean, ". ")` ile otomatik olarak temizlenmekte ve `sanitizePath` ile yol hiyerarşisi korunarak Windows `os.MkdirAll` hatası tamamen önlenmektedir.
