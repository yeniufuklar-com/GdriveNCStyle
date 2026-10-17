#!/usr/bin/env bash
set -e

# ==============================================================================
# GDrive Mirror - Kapsamlı İzole Sandbox Simülasyon ve Kaos Test Koşucusu (Linux)
# ==============================================================================

echo -e "\033[0;36m==========================================================\033[0m"
echo -e "\033[1;33m🧪 GDrive Mirror - Kapsamlı Sandbox Simülasyon Testi\033[0m"
echo -e "\033[0;36m==========================================================\033[0m"
echo "1. In-Memory Mock Google Drive v3 API Sunucusu"
echo "2. Kaos & Hata Enjeksiyon Motoru (429 Backoff, 503 Retry)"
echo "3. Dosya Sistemi Kısıtlamaları, Özel Karakter & Emoji Sandbox'ı"
echo "4. Google Workspace Döküman Dışa Aktarım Doğrulaması"
echo "5. Çoklu İş Parçacığı & Durum Makinesi Stres Testi"
echo "----------------------------------------------------------"

START_TIME=$(date +%s)

echo -e "\033[1;33mSimülasyon koşuluyor...\033[0m"
go test -v -count=1 -tags=simulation ./test/simulation/...

END_TIME=$(date +%s)
DURATION=$((END_TIME - START_TIME))

echo ""
echo -e "\033[0;32m==========================================================\033[0m"
echo -e "\033[0;32m🎉 TÜM SANDBOX SİMÜLASYON VE KAOS TESTLERİ BAŞARIYLA GEÇTİ!\033[0m"
echo -e "\033[0;36mGeçen Süre: ${DURATION} saniye\033[0m"
echo -e "\033[0;32m==========================================================\033[0m"
